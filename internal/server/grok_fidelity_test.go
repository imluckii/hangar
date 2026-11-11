package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/usage"
)

const grokNativeCatalog = `{"object":"list","data":[{"id":"grok-4.7","object":"model","owned_by":"xAI","model":"grok-4.7","model_family":"xai","name":"Grok 4.7","description":"SpaceXAI's latest frontier model","context_window":256000,"context_windows":[256000,500000],"auto_compact_threshold_percent":80,"system_prompt_label":"Grok 4.7","api_backend":"responses","reasoning_effort":"high","supports_reasoning_effort":true,"reasoning_efforts":[{"id":"xhigh","value":"xhigh","label":"Extra High","description":"Maximum reasoning for the hardest tasks.","default":false},{"id":"high","value":"high","label":"High","description":"Thorough reasoning and quality. Recommended.","default":true}],"supports_backend_search":true,"compactions_remaining":1,"compaction_at_tokens":true,"future_metadata":{"keep":true}},{"id":"grok-4.6","object":"model","owned_by":"xAI","name":"Grok 4.6"}]}`
const grokNativeSSE = ": native comment\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\r\n\r\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":2,\"total_tokens\":11}}\r\n\r\ndata: [DONE]\r\n\r\n"

type fidelityCatalogProvider struct {
	relayProvider
	ids []string
}

func (p fidelityCatalogProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	var out []provider.Model
	for _, id := range p.ids {
		out = append(out, provider.Model{ID: id})
	}
	return out, nil
}

type grokFidelityHarness struct {
	server        *Server
	sink          *usage.MemorySink
	nativeCalls   atomic.Int32
	otherCalls    atomic.Int32
	failInference atomic.Bool
	failCatalog   atomic.Bool
}

func newGrokFidelityHarness(t *testing.T) *grokFidelityHarness {
	t.Helper()
	h := &grokFidelityHarness{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer grok-account-token" || r.Header.Get("x-grok-client-version") != "1.0.77" {
			t.Error("native authorization/version missing")
		}
		if r.URL.Path == "/models" {
			if h.failCatalog.Load() {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, grokNativeCatalog)
			return
		}
		h.nativeCalls.Add(1)
		if r.URL.Path != "/chat/completions" && r.URL.Path != "/responses" {
			t.Errorf("unexpected native path %s", r.URL.Path)
		}
		if h.failInference.Load() {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"code":"invalid-argument","error":"native failure"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w, grokNativeSSE)
	}))
	t.Cleanup(up.Close)
	dir := t.TempDir()
	authFile := filepath.Join(dir, "grok-auth.json")
	raw, _ := json.Marshal(map[string]any{grok.StoreKey("https://auth.x.ai", "client"): map[string]any{
		"key": "grok-account-token", "refresh_token": "private-refresh-token", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339Nano), "email": "grok@example.com", "oidc_issuer": "https://auth.x.ai", "oidc_client_id": "client",
	}})
	if err := os.WriteFile(authFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.Providers.Grok = config.GrokSettings{BaseURL: up.URL, AuthURL: "https://auth.x.ai", ClientID: "client", ClientVersion: "1.0.77", AuthFile: authFile}
	for _, name := range []string{"codex", "claude", "grok", "opencode-go"} {
		cfg.Accounts = append(cfg.Accounts, config.Account{ID: name + "-account", Provider: name, AuthFile: authFile})
	}
	cfg.APIKeys = []config.APIKey{
		{Name: "grok", KeyHash: auth.HashKey("grok-key"), Accounts: []string{"grok-account"}},
		{Name: "codex", KeyHash: auth.HashKey("codex-key"), Accounts: []string{"codex-account"}},
		{Name: "go", KeyHash: auth.HashKey("go-key"), Accounts: []string{"opencode-go-account"}},
		{Name: "all", KeyHash: auth.HashKey("all-key")},
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	gc := grok.New(cfg.Providers.Grok, dir)
	provs := map[string]provider.Provider{"grok": gc}
	for name, ids := range map[string][]string{"codex": {"gpt-fixture"}, "claude": {"claude-fixture"}, "opencode-go": {"go-fixture", "grok-4.7"}} {
		provs[name] = fidelityCatalogProvider{relayProvider: relayProvider{name: name, exec: func(provider.Account, *provider.Request) (*provider.Response, error) {
			h.otherCalls.Add(1)
			return nil, &provider.StatusError{Code: 400, Body: `{"error":{"message":"wrong provider"}}`}
		}}, ids: ids}
	}
	h.sink = usage.NewMemorySink(10)
	h.server = New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs, Usage: h.sink, GrokServesModel: gc.ServesModel, CodexServesModel: func(id string) bool { return id == "gpt-fixture" }})
	return h
}

func (h *grokFidelityHarness) request(method, path, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.server.ServeHTTP(w, r)
	return w
}

func TestGrokModelsNativePassthroughAndKeyScope(t *testing.T) {
	h := newGrokFidelityHarness(t)
	var native struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(grokNativeCatalog), &native); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"grok-key", "all-key", "codex-key", "go-key"} {
		w := h.request("GET", "/v1/models", key, "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("models head = %d %v", w.Code, w.Header())
		}
		var out struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if key == "grok-key" {
			if !reflect.DeepEqual(out.Data, native.Data) {
				t.Fatalf("Grok metadata/order changed: %s", w.Body.String())
			}
		} else if key == "all-key" {
			if len(out.Data) != 5 {
				t.Fatalf("unrestricted key lost models: %s", w.Body.String())
			}
			if !reflect.DeepEqual(out.Data[len(out.Data)-2:], native.Data) {
				t.Fatalf("native catalog lost in merge: %s", w.Body.String())
			}
		} else {
			if strings.Contains(w.Body.String(), `"owned_by":"xAI"`) {
				t.Fatalf("Grok leaked into %s", key)
			}
			if !strings.Contains(w.Body.String(), `"owned_by":"hangar/`) {
				t.Fatal("existing provider model shape changed")
			}
		}
	}
}

func TestGrokKeyRefusesModelsOutsideAccountCatalog(t *testing.T) {
	for _, model := range []string{"gpt-fixture", "go-fixture", "claude-fixture", "unknown"} {
		for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
			t.Run(model+path, func(t *testing.T) {
				h := newGrokFidelityHarness(t)
				body := `{"model":"` + model + `","messages":[{"role":"user","content":"hello"}]}`
				w := h.request("POST", path, "grok-key", body)
				var out struct {
					Error struct {
						Message string `json:"message"`
						Type    string `json:"type"`
					} `json:"error"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if w.Code != 404 || out.Error.Type != "invalid_request_error" || !strings.Contains(out.Error.Message, "account scope") || w.Header().Get("Content-Type") != "application/json" {
					t.Fatalf("scope rejection = %d %s", w.Code, w.Body.String())
				}
				if h.nativeCalls.Load() != 0 || h.otherCalls.Load() != 0 {
					t.Fatal("out-of-scope model reached executor")
				}
			})
		}
	}
}

func TestGrokSSEAndNativeErrorsPassThroughBothFaces(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		for _, key := range []string{"grok-key", "all-key"} {
			for _, fail := range []bool{false, true} {
				t.Run(path+key+fmt.Sprint(fail), func(t *testing.T) {
					h := newGrokFidelityHarness(t)
					h.failInference.Store(fail)
					w := h.request("POST", path, key, `{"model":"grok-4.7","stream":true,"messages":[{"role":"user","content":"hello"}],"input":"hello"}`)
					want, code, contentType := grokNativeSSE, 200, "text/event-stream; charset=utf-8"
					if fail {
						want, code, contentType = `{"code":"invalid-argument","error":"native failure"}`, 400, "application/json; charset=utf-8"
					}
					if w.Code != code || w.Body.String() != want || w.Header().Get("Content-Type") != contentType {
						t.Fatalf("passthrough changed: %d %v %q", w.Code, w.Header(), w.Body.String())
					}
					if h.nativeCalls.Load() != 1 || h.otherCalls.Load() != 0 {
						t.Fatal("Grok request failed over to another provider")
					}
					if !fail {
						ev := h.sink.Snapshot()[0]
						if ev.InputTok != 9 || ev.OutputTok != 2 {
							t.Fatalf("usage chunk lost: %+v", ev)
						}
					}
				})
			}
		}
	}
}

func TestGrokManagementAuthFilesAndBilling(t *testing.T) {
	h := newGrokFidelityHarness(t)
	w := h.request("GET", "/v0/management/auth-files", "all-key", "")
	var files struct {
		Files []mgmtAuthFile `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &files); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files.Files {
		if f.ID == "grok-account" {
			found = f.Provider == "grok" && f.AuthIndex == "grok-account" && f.Email == "grok@example.com" && f.IDToken == nil
		}
	}
	if w.Code != 200 || !found || strings.Contains(w.Body.String(), "grok-account-token") || strings.Contains(w.Body.String(), "private-refresh-token") {
		t.Fatalf("auth-files = %d %s", w.Code, w.Body.String())
	}
	oldClient := mgmtHTTPClient
	t.Cleanup(func() { mgmtHTTPClient = oldClient })
	const billing = `{"config":{"creditUsagePercent":5,"productUsage":[{"product":"GrokBot","usagePercent":5}],"prepaidBalance":{"val":0}}}`
	calls := 0
	mgmtHTTPClient = &http.Client{Transport: fidelityRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != "https://cli-chat-proxy.grok.com/v1/billing?format=credits" {
			t.Fatalf("wrong billing target: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer grok-account-token" || r.Header.Get("x-grok-client-version") != "1.0.77" {
			t.Fatalf("billing headers = %v", r.Header)
		}
		if r.Header.Get("Chatgpt-Account-Id") != "" {
			t.Fatal("invented codex header for grok")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(billing))}, nil
	})}
	for _, url := range []string{"https://cli-chat-proxy.grok.com/v1/models", "https://cli-chat-proxy.grok.com/v1/billing", "https://cli-chat-proxy.grok.com/v1/billing?format=credits&extra=1", "https://chatgpt.com/backend-api/wham/usage"} {
		body, _ := json.Marshal(mgmtAPICallRequest{AuthIndex: "grok-account", Method: "GET", URL: url})
		w = h.request("POST", "/v0/management/api-call", "all-key", string(body))
		if w.Code != 403 || calls != 0 {
			t.Fatalf("non-billing URL allowed: %d %s", w.Code, w.Body.String())
		}
	}
	body, _ := json.Marshal(mgmtAPICallRequest{AuthIndex: "grok-account", Method: "GET", URL: "https://cli-chat-proxy.grok.com/v1/billing?format=credits", Header: map[string]string{"Authorization": "Bearer $TOKEN$"}})
	w = h.request("POST", "/v0/management/api-call", "all-key", string(body))
	var out mgmtAPICallResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || out.StatusCode != 200 || out.Body != billing || calls != 1 {
		t.Fatalf("billing envelope = %d %s", w.Code, w.Body.String())
	}
}

type fidelityRoundTripper func(*http.Request) (*http.Response, error)

func (f fidelityRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGrokScopedCatalogFailureNeverFailsOver(t *testing.T) {
	h := newGrokFidelityHarness(t)
	h.failCatalog.Store(true)
	w := h.request("GET", "/v1/models", "grok-key", "")
	if w.Code != 503 || strings.Contains(w.Body.String(), `"data"`) {
		t.Fatalf("cold catalog failure = %d %s", w.Code, w.Body.String())
	}
	w = h.request("POST", "/v1/chat/completions", "grok-key", `{"model":"go-fixture","messages":[{"role":"user","content":"hello"}]}`)
	if w.Code != 404 || h.nativeCalls.Load() != 0 || h.otherCalls.Load() != 0 {
		t.Fatalf("catalog failure escaped scope: %d %s", w.Code, w.Body.String())
	}
}

func TestScopedSharedModelUsesAnAllowedOwner(t *testing.T) {
	h := newGrokFidelityHarness(t)
	// Grok also lists this ID, but the Go-only key must stay on its own account.
	w := h.request("POST", "/v1/chat/completions", "go-key", `{"model":"grok-4.7","messages":[{"role":"user","content":"hello"}]}`)
	if w.Code != 400 || h.nativeCalls.Load() != 0 || h.otherCalls.Load() != 1 {
		t.Fatalf("shared model escaped scope: %d %s", w.Code, w.Body.String())
	}
}

func TestScopedSharedModelCanUseVisibleAllowedOwner(t *testing.T) {
	h := newGrokFidelityHarness(t)
	if _, err := h.server.cfg.Edit(func(c *config.Config) {
		c.APIKeys = append(c.APIKeys, config.APIKey{Name: "mixed", KeyHash: auth.HashKey("mixed-key"), Accounts: []string{"grok-account", "opencode-go-account"}})
		c.Models = &config.Models{Hidden: []string{"grok/grok-4.7"}}
	}); err != nil {
		t.Fatal(err)
	}
	w := h.request("POST", "/v1/chat/completions", "mixed-key", `{"model":"grok-4.7","messages":[{"role":"user","content":"hello"}]}`)
	if w.Code != 400 || h.nativeCalls.Load() != 0 || h.otherCalls.Load() != 1 {
		t.Fatalf("visible owner blocked by hidden Grok row: %d %s", w.Code, w.Body.String())
	}
}
