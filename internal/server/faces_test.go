package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

// The /v1/messages face: anthropic auth, claude-preferred routing, native
// passthrough, and cross-provider service when no claude account exists.

const messagesSSE = "event: message_start\n" +
	`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_start\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Salut."}}` + "\n\n" +
	"event: content_block_stop\n" +
	`data: {"type":"content_block_stop","index":0}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}` + "\n\n" +
	"event: message_stop\n" +
	`data: {"type":"message_stop"}` + "\n\n"

// fakeAnthropic serves the Anthropic API surface for the face tests.
type fakeAnthropic struct {
	srv        *httptest.Server
	mu         sync.Mutex
	seenPath   string
	seenAuth   string
	seenBeta   string
	seenStream any
}

func newFakeAnthropic(t *testing.T, status int, contentType, reply string) *fakeAnthropic {
	t.Helper()
	f := &fakeAnthropic{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.seenPath = r.URL.Path
		f.seenAuth = r.Header.Get("Authorization")
		f.seenBeta = r.Header.Get("anthropic-beta")
		f.seenStream = body["stream"]
		f.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

type facesHarness struct {
	srv  *httptest.Server
	api  *fakeAnthropic
	sink *usage.MemorySink
}

// newFacesHarness builds a server with one claude account wired to the
// fake anthropic upstream (mutate adjusts the config first).
func newFacesHarness(t *testing.T, mutate func(*config.Config)) *facesHarness {
	t.Helper()
	api := newFakeAnthropic(t, http.StatusOK, "text/event-stream", messagesSSE)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{
		ID:       "claude-main",
		Provider: "claude",
		Label:    "main",
		AuthFile: filepath.Join(dataDir, "claude-main.json"),
	}}
	cfg.Providers.Claude.BaseURL = api.srv.URL
	cfg.Providers.Claude.TokenURL = api.srv.URL + "/v1/oauth/token"
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, a := range cfg.Accounts {
		switch a.Provider {
		case "claude":
			if err := claude.SaveToken(a.AuthFile, &claude.Token{
				AccessToken:  "sk-ant-oat-live",
				RefreshToken: "sk-ant-oar",
				Email:        "pilot@anthropic.test",
				ExpiresAt:    time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
		case "codex":
			if err := codex.SaveToken(a.AuthFile, &codex.Token{
				AccessToken: "tok",
				AccountID:   "acct",
				Email:       "p@x.test",
				ExpiresAt:   time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]provider.Provider{
		"claude": claude.New(cfg.Providers.Claude, dataDir),
	}
	// codex accounts in tests ride a dummy upstream; only registered when
	// the config actually has a codex account.
	if providerPresent(cfg.Accounts, "codex") {
		providers["codex"] = codex.New(cfg.Providers.Codex, dataDir)
	}
	if providerPresent(cfg.Accounts, "opencode-go") || cfg.ProviderEnabled("opencode-go") {
		providers["opencode-go"] = opencodego.New(cfg.Providers.OpencodeGo, dataDir)
	}
	p := pool.New(mgr, providers, nil)
	sink := usage.NewMemorySink(100)
	var goServes func(context.Context, string) (bool, error)
	if client, ok := providers["opencode-go"].(*opencodego.Client); ok {
		goServes = client.ServesModel
	}
	s := server.New(server.Options{Config: mgr, Pool: p, Version: "t", Usage: sink, OpencodeGoServesModel: goServes})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &facesHarness{srv: hs, api: api, sink: sink}
}

// hasProvider is a tiny helper on the test side.
func providerPresent(accounts []config.Account, name string) bool {
	for _, a := range accounts {
		if a.Provider == name {
			return true
		}
	}
	return false
}

func postMessages(t *testing.T, url, body string, header map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("POST", url+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	_, _ = fmt.Fprint(buf, readAll(t, resp.Body))
	return resp, buf.String()
}

func TestMessagesFaceNativePassthrough(t *testing.T) {
	h := newFacesHarness(t, nil)
	resp, body := postMessages(t, h.srv.URL,
		`{"model":"claude-sonnet-5-5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"salut"}],"metadata":{"user_id":"session_abc"}}`,
		map[string]string{"x-api-key": "ignored-in-open-mode"})

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type = %q", ct)
	}
	if !strings.Contains(body, "message_stop") || !strings.Contains(body, "Salut.") {
		t.Errorf("native events lost: %s", body)
	}
	if up := resp.Header.Get("X-Hangar-Upstream"); up != "" {
		t.Errorf("upstream = %q", up)
	}

	h.api.mu.Lock()
	auth, beta, stream := h.api.seenAuth, h.api.seenBeta, h.api.seenStream
	h.api.mu.Unlock()
	if auth != "Bearer sk-ant-oat-live" {
		t.Errorf("upstream auth = %q", auth)
	}
	if !strings.Contains(beta, "oauth-2025-04-20") {
		t.Errorf("anthropic-beta = %q", beta)
	}
	if stream != true {
		t.Errorf("stream flag = %v", stream)
	}

	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].Face != "messages" || events[0].Provider != "claude" {
		t.Errorf("usage events = %+v", events)
	}
}

func TestMessagesFaceNonStreamJSON(t *testing.T) {
	reply := `{"id":"msg_2","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"Bonjour."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":9,"output_tokens":4}}`
	api := newFakeAnthropic(t, http.StatusOK, "application/json", reply)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{ID: "claude-main", Provider: "claude", AuthFile: filepath.Join(dataDir, "claude-main.json")}}
	cfg.Providers.Claude.BaseURL = api.srv.URL
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := claude.SaveToken(cfg.Accounts[0].AuthFile, &claude.Token{
		AccessToken: "sk-ant-oat-live", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(mgr, map[string]provider.Provider{
		"claude": claude.New(cfg.Providers.Claude, dataDir),
	}, nil)
	s := server.New(server.Options{Config: mgr, Pool: p, Version: "t"})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)

	resp, body := postMessages(t, hs.URL, `{"model":"claude-sonnet-5-5","max_tokens":32,"messages":[{"role":"user","content":"bonjour"}]}`, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	if !strings.Contains(body, `"type":"message"`) || !strings.Contains(body, "Bonjour.") {
		t.Errorf("json passthrough wrong: %s", body)
	}
}

func TestMessagesFaceUnauthorizedWithoutKey(t *testing.T) {
	h := newFacesHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: auth.HashKey("hk-fleet")}}
	})
	// no key at all
	resp, body := postMessages(t, h.srv.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no key: status = %d, want 401 (%s)", resp.StatusCode, body)
	}

	// x-api-key spelling must satisfy the consumer-key gate
	resp2, body2 := postMessages(t, h.srv.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`,
		map[string]string{"x-api-key": "hk-fleet"})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("x-api-key: status = %d (%s)", resp2.StatusCode, body2)
	}

	// Bearer spelling keeps working too
	resp3, body3 := postMessages(t, h.srv.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`,
		map[string]string{"Authorization": "Bearer hk-fleet"})
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("bearer: status = %d (%s)", resp3.StatusCode, body3)
	}
}

func TestMessagesFaceNoClaudeAccount(t *testing.T) {
	h := newFacesHarness(t, func(c *config.Config) { c.Accounts = nil })
	resp, body := postMessages(t, h.srv.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", resp.StatusCode, body)
	}
	var doc struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("error shape: %v (%s)", err, body)
	}
	if doc.Type != "error" || doc.Error.Type != "overloaded_error" {
		t.Errorf("error doc = %+v", doc)
	}
	if !strings.Contains(doc.Error.Message, "add or resume an account in the panel") {
		t.Errorf("message not actionable: %q", doc.Error.Message)
	}
}

func TestMessagesFaceKeyScopeExcludesClaude(t *testing.T) {
	h := newFacesHarness(t, func(c *config.Config) {
		c.Accounts = append(c.Accounts, config.Account{
			ID: "codex-backup", Provider: "codex",
			AuthFile: filepath.Join(c.DataDir, "codex-backup.json"),
		})
		c.APIKeys = []config.APIKey{{Name: "codex-only", KeyHash: auth.HashKey("hk-codex"), Accounts: []string{"codex-backup"}}}
	})
	resp, body := postMessages(t, h.srv.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`,
		map[string]string{"x-api-key": "hk-codex"})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", resp.StatusCode, body)
	}
	if !strings.Contains(body, "key's account scope") {
		t.Errorf("scope error missing: %s", body)
	}
}

func TestMessagesFaceUpstreamErrorAnthropicShape(t *testing.T) {
	api := newFakeAnthropic(t, http.StatusTooManyRequests, "application/json",
		`{"type":"error","error":{"type":"rate_limit_error","message":"limit hit"}}`)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{ID: "claude-main", Provider: "claude", AuthFile: filepath.Join(dataDir, "claude-main.json")}}
	cfg.Providers.Claude.BaseURL = api.srv.URL
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := claude.SaveToken(cfg.Accounts[0].AuthFile, &claude.Token{
		AccessToken: "t", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(mgr, map[string]provider.Provider{"claude": claude.New(cfg.Providers.Claude, dataDir)}, nil)
	s := server.New(server.Options{Config: mgr, Pool: p, Version: "t"})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)

	resp, body := postMessages(t, hs.URL, `{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d (%s)", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"rate_limit_error"`) || !strings.Contains(body, "limit hit") {
		t.Errorf("anthropic error shape lost: %s", body)
	}
}

func TestMessagesFaceServesCodexWhenNoClaude(t *testing.T) {
	// A codex-only pool must still answer /v1/messages via translation.
	codexUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		sse := "event: response.created\n" +
			`data: {"type":"response.created","response":{"id":"resp_1","created_at":1,"model":"gpt-5.5"}}` + "\n\n" +
			"event: response.output_text.delta\n" +
			`data: {"type":"response.output_text.delta","delta":"Hello"}` + "\n\n" +
			"event: response.output_text.delta\n" +
			`data: {"type":"response.output_text.delta","delta":" there"}` + "\n\n" +
			"event: response.completed\n" +
			`data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.5","usage":{"input_tokens":7,"output_tokens":2,"total_tokens":9}}}` + "\n\n"
		_, _ = w.Write([]byte(sse))
	}))
	t.Cleanup(codexUpstream.Close)

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{ID: "codex-main", Provider: "codex", AuthFile: filepath.Join(dataDir, "codex-main.json")}}
	cfg.Providers.Codex.BaseURL = codexUpstream.URL
	cfg.Providers.Codex.AuthBaseURL = codexUpstream.URL
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := codex.SaveToken(cfg.Accounts[0].AuthFile, &codex.Token{
		AccessToken: "tok", RefreshToken: "ref", AccountID: "acct", Email: "p@x.test",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(mgr, map[string]provider.Provider{
		"codex": codex.New(cfg.Providers.Codex, dataDir),
	}, nil)
	s := server.New(server.Options{Config: mgr, Pool: p, Version: "t"})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)

	// streaming: anthropic events synthesized from codex events
	resp, body := postMessages(t, hs.URL,
		`{"model":"gpt-5.5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d (%s)", resp.StatusCode, body)
	}
	for _, want := range []string{"event: message_start", `"type":"text_delta"`, "event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Errorf("translated stream missing %q: %s", want, body)
		}
	}

	// non-stream: anthropic message json
	resp2, body2 := postMessages(t, hs.URL,
		`{"model":"gpt-5.5","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("json status = %d (%s)", resp2.StatusCode, body2)
	}
	if !strings.Contains(body2, `"type":"message"`) || !strings.Contains(body2, "Hello") {
		t.Errorf("translated json wrong: %s", body2)
	}
}

func TestMessagesFaceBadBody(t *testing.T) {
	h := newFacesHarness(t, nil)
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-5-5"`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// malformed json still reaches upstream which rejects it; here we only
	// assert the server does not 5xx.
	if resp.StatusCode >= 500 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// TestChatClaudeOnlyCollisionDoesNotProbeOpencodeGo: on a Claude-only install
// the eligible-but-empty opencode-go gateway must not claim an id it also
// lists. No Go catalog call and no Go completion may happen; the built-in
// account serves the request.
func TestChatClaudeOnlyCollisionDoesNotProbeOpencodeGo(t *testing.T) {
	goAPI := newFakeGoGateway(t)
	enabled := true
	h := newFacesHarness(t, func(c *config.Config) {
		c.Providers.OpencodeGo.Enabled = &enabled
		c.Providers.OpencodeGo.BaseURL = goAPI.srv.URL
	})

	req, err := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"claude-opus-5-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Salut.") {
		t.Fatalf("chat = %d %s, want the claude upstream", resp.StatusCode, body)
	}
	goAPI.mu.Lock()
	catalogs, attempts := goAPI.catalogs, goAPI.attempts
	goAPI.mu.Unlock()
	if catalogs != 0 || attempts != 0 {
		t.Fatalf("claude-only install probed opencode-go: catalogs=%d attempts=%d", catalogs, attempts)
	}
}
