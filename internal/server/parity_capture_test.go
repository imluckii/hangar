package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/server"
)

// TestCaptureProviderParity is an opt-in, live audit, never part of offline CI.
// It reads the operator config, writes only a temporary config, and invokes
// Hangar in-process: no service restart, listener, production key or usage DB.
// Native calls always precede their Hangar counterparts. OAuth refresh uses
// the provider's existing credential machinery; inference probes use quota.
func TestCaptureProviderParity(t *testing.T) {
	path := os.Getenv("HANGAR_PARITY_CONFIG")
	if path == "" {
		t.Skip("set HANGAR_PARITY_CONFIG and HANGAR_PARITY_CAPTURE to audit live accounts")
	}
	dest := os.Getenv("HANGAR_PARITY_CAPTURE")
	if dest == "" {
		t.Fatal("HANGAR_PARITY_CAPTURE is required")
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal("cannot load audit configuration")
	}
	resolve := func(p string) string {
		if !filepath.IsAbs(p) {
			return filepath.Join(filepath.Dir(path), p)
		}
		return p
	}
	cfg.DataDir = resolve(cfg.DataDir)
	for i := range cfg.Accounts {
		cfg.Accounts[i].AuthFile = resolve(cfg.Accounts[i].AuthFile)
	}
	if cfg.Providers.Grok.AuthFile != "" {
		cfg.Providers.Grok.AuthFile = resolve(cfg.Providers.Grok.AuthFile)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	provs := map[string]provider.Provider{
		"codex":       codex.New(cfg.Providers.Codex, cfg.DataDir),
		"grok":        grok.New(cfg.Providers.Grok, cfg.DataDir),
		"claude":      claude.New(cfg.Providers.Claude, cfg.DataDir),
		"opencode-go": opencodego.New(cfg.Providers.OpencodeGo, cfg.DataDir),
	}
	filter := regexp.MustCompile(os.Getenv("HANGAR_PARITY_CASE"))
	for _, a := range cfg.EnabledAccounts() {
		t.Run(a.Provider, func(t *testing.T) {
			prov := provs[a.Provider]
			acct := provider.Account{ID: a.ID, Provider: a.Provider, AuthFile: a.AuthFile}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			token, accountID := "", ""
			if src, ok := prov.(provider.TokenSource); ok {
				token, accountID, err = src.AccessToken(ctx, acct)
			} else {
				var cred *opencodego.Auth
				cred, err = opencodego.LoadAuth(a.AuthFile)
				if err == nil {
					token = cred.APIKey
				}
			}
			if err != nil {
				t.Fatal("account credential unavailable (details suppressed)")
			}
			// Scrub credentials and identity values without ever printing the file.
			scrub := parityScrubber(a.AuthFile, token, accountID)
			local := cfg.Clone()
			local.Accounts = []config.Account{a}
			local.Models = nil // operator hiding is policy, not a vendor discrepancy
			local.Routing.ModelProviders = nil
			local.Routing.Failover.MaxAttempts = 1
			local.APIKeys = []config.APIKey{{Name: "audit", KeyHash: auth.HashKey("parity-audit"), Accounts: []string{a.ID}}}
			localPath := filepath.Join(t.TempDir(), "audit.yaml")
			if err := config.Save(localPath, local); err != nil {
				t.Fatal(err)
			}
			mgr, err := config.NewManager(localPath, logger)
			if err != nil {
				t.Fatal(err)
			}
			p := pool.New(mgr, provs, logger)
			srv := server.New(server.Options{Config: mgr, Pool: p, Providers: provs, Logger: logger})
			nativeHeader := http.Header{"Authorization": {"Bearer " + token}, "Content-Type": {"application/json"}}
			base, model, endpoint := "", "", ""
			var body map[string]any
			switch a.Provider {
			case "codex":
				base, model, endpoint = cfg.Providers.Codex.BaseURL, "gpt-6.1-sol", "/responses"
				nativeHeader.Set("Chatgpt-Account-Id", accountID)
				nativeHeader.Set("Originator", "codex_cli_rs")
				nativeHeader.Set("User-Agent", "codex_cli_rs/0.159.0 (Mac OS 26.3.1; arm64) iTerm.app/3.6.9")
				nativeHeader.Set("OpenAI-Beta", "responses=experimental")
				body = map[string]any{"model": model, "input": []any{map[string]any{"role": "user", "content": "Reply only OK."}}, "instructions": "", "store": false, "stream": true, "reasoning": map[string]any{"effort": "low"}}
			case "grok":
				base, model, endpoint = cfg.Providers.Grok.BaseURL, "grok-4.7", "/chat/completions"
				nativeHeader.Set("X-Grok-Client-Version", cfg.Providers.Grok.ClientVersion)
			case "opencode-go":
				base, model, endpoint = cfg.Providers.OpencodeGo.BaseURL, "glm-5.3", "/chat/completions"
				nativeHeader.Set("X-Opencode-Session", "parity-audit")
			case "claude":
				base, model, endpoint = cfg.Providers.Claude.BaseURL, "claude-sonnet-5-5", "/v1/messages"
				nativeHeader.Set("Anthropic-Version", "2023-06-01")
				nativeHeader.Set("Anthropic-Beta", "oauth-2025-04-20")
			}
			if body == nil {
				body = map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": "Reply only OK."}}, "stream": true, "max_tokens": 16}
			}
			models := "/models"
			if a.Provider == "codex" {
				models += "?client_version=" + cfg.Providers.Codex.ClientVersion
			}
			if a.Provider == "claude" {
				models = "/v1/models"
			}
			cases := []parityProbe{{name: "models", method: "GET", url: base + models, path: "/v1" + strings.TrimPrefix(models, "/v1")}, {name: "models-alias", method: "GET", url: base + models, path: "/models" + strings.TrimPrefix(strings.TrimPrefix(models, "/v1"), "/models")}, {name: "stream", method: "POST", url: base + endpoint, path: "/v1" + strings.TrimPrefix(endpoint, "/v1"), body: body}}
			nonstream := map[string]any{}
			for k, v := range body {
				nonstream[k] = v
			}
			nonstream["stream"] = false
			cases = append(cases, parityProbe{name: "nonstream", method: "POST", url: base + endpoint, path: "/v1" + strings.TrimPrefix(endpoint, "/v1"), body: nonstream})
			toolBody := map[string]any{}
			for k, v := range body {
				toolBody[k] = v
			}
			toolBody["tool_choice"] = "required"
			function := map[string]any{"name": "parity_ping", "description": "Call this tool.", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}
			if a.Provider == "codex" {
				function["type"] = "function"
				toolBody["tools"] = []any{function}
			} else {
				toolBody["tools"] = []any{map[string]any{"type": "function", "function": function}}
			}
			cases = append(cases, parityProbe{name: "tool-stream", method: "POST", url: base + endpoint, path: "/v1" + strings.TrimPrefix(endpoint, "/v1"), body: toolBody})
			if a.Provider == "grok" || a.Provider == "opencode-go" {
				responses := map[string]any{"model": model, "input": []any{map[string]any{"role": "user", "content": "Reply only OK."}}, "stream": true}
				messages := map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": "Reply only OK."}}, "max_tokens": 16, "stream": true}
				cases = append(cases, parityProbe{name: "responses", method: "POST", url: base + "/responses", path: "/v1/responses", body: responses}, parityProbe{name: "messages", method: "POST", url: base + "/messages", path: "/v1/messages", body: messages})
			}
			fields := map[string]any{"reasoning_effort": "invalid", "service_tier": "invalid", "temperature": "invalid", "max_tokens": "invalid", "tools": "invalid", "tool_choice": "invalid", "parallel_tool_calls": "invalid", "stop": 42, "metadata": "invalid", "response_format": "invalid"}
			if a.Provider == "codex" {
				delete(fields, "reasoning_effort")
				delete(fields, "max_tokens")
				delete(fields, "response_format")
				fields["reasoning"] = map[string]any{"effort": "invalid"}
				fields["max_output_tokens"] = 16
				fields["text"] = map[string]any{"format": "invalid"}
				fields["store"] = true
				fields["stream"] = false
			}
			for field, value := range fields {
				probe := make(map[string]any, len(body)+1)
				for k, v := range body {
					probe[k] = v
				}
				probe[field] = value
				cases = append(cases, parityProbe{name: "field-" + field, method: "POST", url: base + endpoint, path: "/v1" + strings.TrimPrefix(endpoint, "/v1"), body: probe})
			}
			for _, extra := range append([]parityProbe(nil), cases...) {
				if extra.name != "messages" && extra.name != "responses" {
					continue
				}
				unknown := map[string]any{}
				for k, v := range extra.body {
					unknown[k] = v
				}
				unknown["model"] = "parity-model-does-not-exist"
				cases = append(cases, parityProbe{name: "unknown-" + extra.name, method: extra.method, url: extra.url, path: extra.path, body: unknown})
			}
			bad := map[string]any{}
			for k, v := range body {
				bad[k] = v
			}
			bad["model"] = "parity-model-does-not-exist"
			cases = append(cases, parityProbe{name: "unknown-model", method: "POST", url: base + endpoint, path: "/v1" + strings.TrimPrefix(endpoint, "/v1"), body: bad})
			usageURL := map[string]string{"codex": "https://chatgpt.com/backend-api/wham/usage", "grok": "https://cli-chat-proxy.grok.com/v1/billing?format=credits", "claude": "https://api.anthropic.com/api/oauth/usage", "opencode-go": "https://opencode.ai/zen/go/v1/usage"}[a.Provider]
			if a.Provider == "codex" {
				cases = append(cases, parityProbe{name: "usage-credits", method: "GET", url: "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits", path: "/v0/management/api-call"})
			}
			if usageURL != "" {
				cases = append(cases, parityProbe{name: "usage", method: "GET", url: usageURL, path: "/v0/management/api-call"})
			}
			if a.Provider == "opencode-go" {
				cases = append(cases, parityProbe{name: "zen-models", method: "GET", url: cfg.Providers.OpencodeGo.ZenBaseURL + "/models", path: "/v1/models"})
				for _, id := range cfg.Providers.OpencodeGo.ZenModels {
					probe := map[string]any{}
					for k, v := range body {
						probe[k] = v
					}
					probe["model"] = id
					cases = append(cases, parityProbe{name: "zen-stream", method: "POST", url: cfg.Providers.OpencodeGo.ZenBaseURL + endpoint, path: "/v1" + endpoint, body: probe})
				}
			}
			for _, probe := range cases {
				if !filter.MatchString(a.Provider + "/" + probe.name) {
					continue
				}
				t.Run(probe.name, func(t *testing.T) {
					payload, _ := json.Marshal(probe.body)
					if probe.body == nil {
						payload = nil
					}
					req, err := http.NewRequest(probe.method, probe.url, strings.NewReader(string(payload)))
					if err != nil {
						t.Fatal(err)
					}
					req.Header = nativeHeader.Clone()
					if strings.Contains(probe.name, "messages") && a.Provider == "opencode-go" {
						req.Header.Set("X-Api-Key", token)
					}
					client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
					native := parityCapture{URL: probe.url, Method: probe.method, Request: payload, CapturedAt: time.Now().UTC()}
					if resp, err := client.Do(req); err != nil {
						native.Error = "native transport failed"
					} else {
						raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
						resp.Body.Close()
						if err != nil {
							native.Error = "native body read failed"
						}
						native.Status, native.Header, native.Body = resp.StatusCode, resp.Header, string(raw)
					}
					p.ClearCooldown(a.ID)
					method, hangarPayload := probe.method, payload
					if strings.HasPrefix(probe.name, "usage") {
						method = "POST"
						hangarPayload, _ = json.Marshal(map[string]any{"auth_index": a.ID, "method": "GET", "url": probe.url})
					}
					hr := httptest.NewRequest(method, probe.path, strings.NewReader(string(hangarPayload)))
					hr.Header = nativeHeader.Clone()
					hr.Header.Set("Authorization", "Bearer parity-audit")
					hctx, hcancel := context.WithTimeout(hr.Context(), 60*time.Second)
					defer hcancel()
					hr = hr.WithContext(hctx)
					w := httptest.NewRecorder()
					srv.ServeHTTP(w, hr)
					hangar := parityCapture{Method: method, URL: probe.path, Request: payload, Status: w.Code, Header: w.Header(), Body: w.Body.String(), CapturedAt: time.Now().UTC()}
					for source, rec := range map[string]parityCapture{"native": native, "hangar": hangar} {
						rec.Header.Del("Set-Cookie")
						raw, err := json.MarshalIndent(rec, "", "  ")
						if err != nil {
							t.Fatal(err)
						}
						out := filepath.Join(dest, a.Provider, probe.name+"."+source+".json")
						if err := os.MkdirAll(filepath.Dir(out), 0700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(out, []byte(scrub(string(raw))+"\n"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					t.Logf("native=%d (%d bytes), hangar=%d (%d bytes), body_equal=%t", native.Status, len(native.Body), hangar.Status, len(hangar.Body), native.Body == hangar.Body)
				})
			}
		})
	}
}

type parityProbe struct {
	name, method, url, path string
	body                    map[string]any
}
type parityCapture struct {
	URL        string          `json:"url"`
	Method     string          `json:"method"`
	Request    json.RawMessage `json:"request,omitempty"`
	Status     int             `json:"status"`
	Header     http.Header     `json:"header"`
	Body       string          `json:"body"`
	Error      string          `json:"error,omitempty"`
	CapturedAt time.Time       `json:"captured_at"`
}

func parityScrubber(path string, secrets ...string) func(string) string {
	raw, _ := os.ReadFile(path)
	var doc any
	_ = json.Unmarshal(raw, &doc)
	var walk func(any)
	walk = func(v any) {
		if m, ok := v.(map[string]any); ok {
			for k, value := range m {
				if s, ok := value.(string); ok && (strings.Contains(k, "token") || k == "key" || k == "api_key" || k == "email" || strings.HasSuffix(k, "_id")) {
					secrets = append(secrets, s)
				}
				walk(value)
			}
		}
	}
	walk(doc)
	return func(s string) string {
		for _, secret := range secrets {
			if len(secret) > 3 {
				s = strings.ReplaceAll(s, secret, "REDACTED")
			}
		}
		return s
	}
}
