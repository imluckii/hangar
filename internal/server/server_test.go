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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

const sseFixture = "testdata/sse_text.txt"

// behavior scripts how the fake upstream treats one account's token.
type behavior int

const (
	behaveOK            behavior = iota // serve the SSE fixture
	behave500                           // transient upstream failure
	behave429                           // quota upstream failure
	behaveEmpty                         // 200 with an empty stream body
	behaveNoWS                          // refuse the websocket upgrade (GET /responses)
	behaveContextLength                 // 400: the prompt exceeded the model's context window
)

type fakeUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen map[string]any
	// per-token counters and scripted behaviors (token without "Bearer ")
	attempts map[string]int
	behavior map[string]behavior
	accID    string // chatgpt-account-id of the last /responses call
	// websocket endpoint state (GET /responses)
	wsHeaders   http.Header
	wsCloseCode websocket.StatusCode
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{
		seen:     map[string]any{},
		attempts: map[string]int{},
		behavior: map[string]behavior{},
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = map[string]any{}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{
			map[string]any{"slug": "gpt-5.5", "visibility": "list"},
		}})
	})

	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		f.attempts[token]++
		f.accID = r.Header.Get("chatgpt-account-id")
		f.seen = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&f.seen)
		b := f.behavior[token]
		f.mu.Unlock()

		switch b {
		case behave500:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream exploded"}`))
			return
		case behave429:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "4210")
			w.Header().Set("X-Codex-Primary-Window-Resets-In-Seconds", "4210")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"usage_limit_reached","message":"You've hit your usage limit","rate_limits":{"primary_window":{"limit_used_percent":100,"window_minutes":300,"reset_after_seconds":4210}}}}`))
			return
		case behaveEmpty:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			return // zero bytes: an empty stream
		case behaveContextLength:
			// tinygrad's own phrasing: the window is named in the message.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"prompt has 1052896 tokens, but the model context is 524288","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`))
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		// The real backend ships usage-window headers on every 200 (these
		// are the names production actually sends).
		w.Header().Set("X-Codex-Primary-Used-Percent", "31.5")
		w.Header().Set("X-Codex-Primary-Window-Minutes", "300")
		w.Header().Set("X-Codex-Primary-Reset-After-Seconds", "5400")
		w.Header().Set("X-Codex-Secondary-Used-Percent", "4.2")
		w.Header().Set("X-Codex-Secondary-Window-Minutes", "10080")
		w.Header().Set("X-Codex-Secondary-Reset-After-Seconds", "200000")
		data, err := os.ReadFile(sseFixture)
		if err != nil {
			t.Errorf("fixture: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(data)
	})

	mux.HandleFunc("GET /responses", func(w http.ResponseWriter, r *http.Request) {
		// Websocket upgrade endpoint for the responses-ws relay tests:
		// echoes every frame back verbatim and records the handshake
		// headers + the close code it observed. Scripted "no ws" behavior
		// refuses the upgrade so the relay's HTTP fallback gets exercised.
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		f.attempts[token]++
		f.wsHeaders = r.Header.Clone()
		b := f.behavior[token]
		f.mu.Unlock()
		if b == behaveNoWS {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"no websockets here"}`))
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("fake ws accept: %v", err)
			return
		}
		defer conn.Close(websocket.StatusInternalError, "fake done")
		for {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			typ, data, err := conn.Read(ctx)
			cancel()
			if err != nil {
				f.mu.Lock()
				f.wsCloseCode = websocket.CloseStatus(err)
				f.mu.Unlock()
				return
			}
			wctx, wcancel := context.WithTimeout(r.Context(), 5*time.Second)
			werr := conn.Write(wctx, typ, data)
			wcancel()
			if werr != nil {
				return
			}
		}
	})

	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// setBehavior scripts the upstream reply for one account token.
func (f *fakeUpstream) setBehavior(token string, b behavior) {
	f.mu.Lock()
	f.behavior[token] = b
	f.mu.Unlock()
}

// attemptsFor counts upstream requests served to one token.
func (f *fakeUpstream) attemptsFor(token string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[token]
}

// fixture builds the stack: config file + token + pool + server.
type harness struct {
	srv    *httptest.Server
	cfgDir string
	cfgMgr *config.Manager
	pool   *pool.Pool
	fake   *fakeUpstream
	sink   *usage.MemorySink
	store  *usage.Store // non-nil when the sqlite store backs the server
}

// newHarness builds the default single-account ("main") stack.
func newHarness(t *testing.T, mutate func(*config.Config)) *harness {
	t.Helper()
	return newHarnessN(t, []string{"main"}, mutate, false)
}

// newHarnessN builds a multi-account stack; account ids get token "tok-<id>"
// so the fake upstream can script behavior per account. useDB wires the
// sqlite usage store in as the event sink.
func newHarnessN(t *testing.T, ids []string, mutate func(*config.Config), useDB bool) *harness {
	t.Helper()
	upstream := newFakeUpstream(t)
	dir := t.TempDir()

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Accounts = nil
	for _, id := range ids {
		cfg.Accounts = append(cfg.Accounts, config.Account{
			ID:       id,
			Provider: "codex",
			Label:    "acct-" + id,
			AuthFile: filepath.Join(dir, "data", "codex-"+id+".json"),
		})
	}
	cfg.Providers.Codex.BaseURL = upstream.srv.URL
	cfg.Providers.Codex.AuthBaseURL = upstream.srv.URL
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, acct := range cfg.Accounts {
		if acct.Provider != "codex" {
			continue
		}
		claim := "acct_" + acct.ID
		if acct.ID == "main" {
			claim = "acct_test" // legacy assertion in stream test
		}
		if err := codex.SaveToken(acct.AuthFile, &codex.Token{
			AccessToken:  "tok-" + acct.ID,
			RefreshToken: "refresh-" + acct.ID,
			AccountID:    claim,
			Email:        acct.ID + "@hangar.dev",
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
	providers := map[string]provider.Provider{"codex": codexClient}
	p := pool.New(mgr, providers, logger)

	sink := usage.NewMemorySink(100)
	var store *usage.Store
	recorder := usage.Sink(sink)
	opts := server.Options{
		Config:    mgr,
		Pool:      p,
		Providers: providers,
		Version:   "test-1",
		Logger:    logger,
		Usage:     recorder,
	}
	if useDB {
		store, err = usage.Open(filepath.Join(dir, "data", "usage.db"), usage.Options{Logger: logger})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		recorder = store
		opts.Usage = store
		opts.UsageQuery = store
		opts.QuotaStore = store
		opts.EnvStore = store
	}
	s := server.New(opts)
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &harness{srv: hs, cfgDir: dir, cfgMgr: mgr, pool: p, fake: upstream, sink: sink, store: store}
}

// postChat fires one chat/completions request with optional session header
// and api key, returning status + body.
func (h *harness) postChat(t *testing.T, apiKey, sessionHeader, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if sessionHeader != "" {
		req.Header.Set("X-Session-Id", sessionHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(buf)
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

	// Native streaming bytes are not reconstructed or terminated by Hangar.
	native, err := os.ReadFile(sseFixture)
	if err != nil {
		t.Fatal(err)
	}
	if body != string(native) {
		t.Fatalf("native SSE changed: %s", body)
	}

}

func TestModelsBothShapes(t *testing.T) {
	h := newHarness(t, nil)

	resp, err := http.Get(h.srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var first struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&first); err != nil {
		t.Fatal(err)
	}
	if len(first.Models) != 1 || first.Models[0].Slug != "gpt-5.5" {
		t.Fatalf("native catalog = %+v", first)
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
