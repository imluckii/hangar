package server_test

import (
	"context"
	"encoding/json"
	"log/slog"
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
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

const sseFixture = "testdata/sse_text.txt"

type fakeUpstream struct {
	srv    *httptest.Server
	mu     sync.Mutex
	seen   map[string]any
	authed string
	accID  string
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{seen: map[string]any{}}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authed = r.Header.Get("Authorization")
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{
			map[string]any{"slug": "gpt-5.5", "visibility": "list"},
		}})
	})

	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authed = r.Header.Get("Authorization")
		f.accID = r.Header.Get("chatgpt-account-id")
		f.seen = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&f.seen)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		data, err := os.ReadFile(sseFixture)
		if err != nil {
			t.Errorf("fixture: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(data)
	})

	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// fixture builds the stack: config file + token + pool + server.
type harness struct {
	srv    *httptest.Server
	cfgDir string
	cfgMgr *config.Manager
	fake   *fakeUpstream
	sink   *usage.MemorySink
}

func newHarness(t *testing.T, mutate func(*config.Config)) *harness {
	t.Helper()
	upstream := newFakeUpstream(t)
	dir := t.TempDir()

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Accounts = []config.Account{{
		ID:       "main",
		Provider: "codex",
		AuthFile: filepath.Join(dir, "data", "codex-main.json"),
	}}
	cfg.Providers.Codex.BaseURL = upstream.srv.URL
	cfg.Providers.Codex.AuthBaseURL = upstream.srv.URL
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Accounts) > 0 && cfg.Accounts[0].Provider == "codex" {
		if err := codex.SaveToken(cfg.Accounts[0].AuthFile, &codex.Token{
			AccessToken:  "tok-live",
			RefreshToken: "tok-refresh",
			AccountID:    "acct_test",
			Email:        "pilot@hangar.dev",
			ExpiresAt:    time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	codexClient := codex.New(cfg.Providers.Codex, cfg.DataDir)
	p := pool.New(mgr, map[string]provider.Provider{"codex": codexClient}, logger)
	sink := usage.NewMemorySink(100)
	s := server.New(server.Options{
		Config:  mgr,
		Pool:    p,
		Version: "test-1",
		Logger:  logger,
		Usage:   sink,
	})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &harness{srv: hs, cfgDir: dir, cfgMgr: mgr, fake: upstream, sink: sink}
}

func TestHealth(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var out struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Status != "ok" || out.Version != "test-1" {
		t.Errorf("health = %+v", out)
	}
}

func TestNotFoundIsJSON(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/v1/nope")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
}

func TestChatCompletionsStreamEndToEnd(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}
	body := readAll(t, resp.Body)
	if !strings.Contains(body, `"chat.completion.chunk"`) {
		t.Errorf("body missing chunks: %s", body)
	}
	if !strings.Contains(body, "Hello") || !strings.Contains(body, "world") {
		t.Errorf("body missing content: %s", body)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Errorf("body missing DONE: %s", body)
	}

	h.fake.mu.Lock()
	sent := h.fake.seen
	acc := h.fake.accID
	h.fake.mu.Unlock()
	if sent["model"] != "gpt-5.5" {
		t.Errorf("upstream body = %v", sent)
	}
	if acc != "acct_test" {
		t.Errorf("chatgpt-account-id = %q", acc)
	}

	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].AccountID != "main" || !events[0].Stream {
		t.Errorf("usage events = %+v", events)
	}
}

func TestChatCompletionsNonStreamEndToEnd(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q", ct)
	}
	var out struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Object != "chat.completion" || len(out.Choices) != 1 {
		t.Fatalf("out = %+v", out)
	}
	if out.Choices[0].Message.Content != "Hello, world." {
		t.Errorf("content = %q", out.Choices[0].Message.Content)
	}
}

func TestResponsesFaceEndToEnd(t *testing.T) {
	h := newHarness(t, nil)

	// streaming: codex dialect passes through
	resp, err := http.Post(h.srv.URL+"/v1/responses", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readAll(t, resp.Body)
	if !strings.Contains(body, "response.output_text.delta") {
		t.Errorf("missing passthrough events: %s", body)
	}

	// non-stream: terminal response object returned as JSON
	resp2, err := http.Post(h.srv.URL+"/v1/responses", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "resp_text_1" {
		t.Errorf("responses id = %v", out["id"])
	}
	if _, ok := out["output"]; !ok {
		t.Errorf("responses output missing: %v", out)
	}
}

func TestModelsBothShapes(t *testing.T) {
	h := newHarness(t, nil)

	resp, err := http.Get(h.srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var openaiShape struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&openaiShape)
	if openaiShape.Object != "list" || len(openaiShape.Data) != 1 || openaiShape.Data[0].ID != "gpt-5.5" {
		t.Errorf("openai shape = %+v", openaiShape)
	}

	resp2, err := http.Get(h.srv.URL + "/models?client_version=0.159.0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var codexShape struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&codexShape)
	if len(codexShape.Models) != 1 || codexShape.Models[0].Slug != "gpt-5.5" {
		t.Errorf("codex shape = %+v", codexShape)
	}
}

func TestNoAccountsConfigured(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Accounts = nil })
	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestAPIKeyEnforcedOnV1(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: auth.HashKey("hk-fleet")}}
	})
	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no key: status = %d, want 401", resp.StatusCode)
	}

	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"x"}]}`))
	req.Header.Set("Authorization", "Bearer hk-fleet")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("good key: status = %d", resp2.StatusCode)
	}
}

func TestAdminGateOnServer(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.PasswordHash = "$2a$10$Kidasdfasdfasdfasdfasdfasdfasdfasdfasdfasdfasdf"
	})
	resp, err := http.Get(h.srv.URL + "/api/admin/version")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("admin locked: status = %d, want 401", resp.StatusCode)
	}

	h2 := newHarness(t, nil) // no hash: first-run, open
	resp2, err := http.Get(h2.srv.URL + "/api/admin/version")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var out struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&out)
	if resp2.StatusCode != http.StatusOK || out.Version != "test-1" {
		t.Fatalf("admin first-run: %d %+v", resp2.StatusCode, out)
	}
}

// TestHotReloadRemovesAccount proves the running server follows config
// edits live: removing the account turns the proxy to 503 without restart.
func TestHotReloadRemovesAccount(t *testing.T) {
	h := newHarness(t, nil)

	post := func() int {
		resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
			strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"x"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(); code != http.StatusOK {
		t.Fatalf("before reload: %d", code)
	}

	ctx, cancel := contextWithCancel(t)
	defer cancel()
	go func() { _ = h.cfgMgr.Watch(ctx) }()

	_, err := h.cfgMgr.Edit(func(c *config.Config) { c.Accounts = nil })
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if post() == http.StatusServiceUnavailable {
			return // reload observed
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("server never noticed the config change")
}

func readAll(t *testing.T, r interface{ Read([]byte) (int, error) }) string {
	t.Helper()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String()
		}
	}
}

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx, cancel
}
