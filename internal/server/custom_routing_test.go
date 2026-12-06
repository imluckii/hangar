package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/usage"
)

// customGateway is a minimal OpenAI-compatible gateway: one model in its
// catalog and one chat completion endpoint.
type customGateway struct {
	srv      *httptest.Server
	chats    atomic.Int32
	models   atomic.Int32
	stale    atomic.Bool
	lastAuth atomic.Value // string
}

func newCustomGateway(t *testing.T) *customGateway {
	t.Helper()
	g := &customGateway{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		g.models.Add(1)
		if g.stale.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"acme-model","object":"model"}]}`))
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		g.chats.Add(1)
		g.lastAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from acme"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

type customHarness struct {
	srv   *Server
	sink  *usage.MemorySink
	gw    *customGateway
	codex *atomic.Int32
}

// newCustomHarness builds a server whose fleet is one codex account (served
// by a stub) and one custom provider account pointed at the fake gateway.
func newCustomHarness(t *testing.T, id string, extra func(*config.CustomProvider)) *customHarness {
	t.Helper()
	gw := newCustomGateway(t)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	def := config.CustomProvider{
		Label:        id,
		BaseURL:      gw.srv.URL,
		Auth:         config.CustomProviderAuthBearer,
		AllowPrivate: true,
	}
	if extra != nil {
		extra(&def)
	}
	authPath := filepath.Join(dataDir, id+".json")
	auth := custom.NewAuth(id, "sk-acme", id)
	if err := custom.SaveAuth(authPath, auth); err != nil {
		t.Fatal(err)
	}
	codexAuth := filepath.Join(dataDir, "codex-a.json")
	if err := os.WriteFile(codexAuth, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.CustomProviders = map[string]config.CustomProvider{id: def}
	cfg.Accounts = []config.Account{
		{ID: "codex-a", Provider: "codex", Label: "a-codex", AuthFile: codexAuth},
		{ID: id + "-1", Provider: id, Label: id, AuthFile: authPath},
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}

	var codexCalls atomic.Int32
	providers := map[string]provider.Provider{
		"codex": relayProvider{"codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
			codexCalls.Add(1)
			return &provider.Response{
				StatusCode:  200,
				ContentType: "application/json",
				Body:        io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"from codex"}}]}`)),
			}, nil
		}},
		id: custom.New(id, def, dataDir),
	}
	sink := usage.NewMemorySink(50)
	s := New(Options{
		Config:    mgr,
		Pool:      pool.New(mgr, providers, logger),
		Providers: providers,
		Usage:     sink,
		Logger:    logger,
	})
	return &customHarness{srv: s, sink: sink, gw: gw, codex: &codexCalls}
}

func (h *customHarness) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
	return w
}

// TestCustomProviderOwnsItsChatModel: a model the custom catalog lists routes
// to that provider, with its own credential applied to the upstream call.
func TestCustomProviderOwnsItsChatModel(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	w := h.post(t, "/v1/chat/completions", `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from acme") {
		t.Fatalf("chat = %d %s", w.Code, w.Body.String())
	}
	if h.gw.chats.Load() != 1 || h.codex.Load() != 0 {
		t.Fatalf("gateway chats=%d codex=%d", h.gw.chats.Load(), h.codex.Load())
	}
	if got, _ := h.gw.lastAuth.Load().(string); got != "Bearer sk-acme" {
		t.Fatalf("upstream auth = %q, want the account credential", got)
	}
	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].Provider != "acme" || events[0].AccountID != "acme-1" {
		t.Fatalf("usage = %+v", events)
	}
}

// TestCustomProviderNeverServesMessages: the anthropic face excludes custom
// providers, so the request is refused before any upstream call.
func TestCustomProviderNeverServesMessages(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	// Custom only: no built-in can take the Messages face either.
	if _, err := h.srv.cfg.Edit(func(c *config.Config) {
		var kept []config.Account
		for _, a := range c.Accounts {
			if a.Provider != "codex" {
				kept = append(kept, a)
			}
		}
		c.Accounts = kept
	}); err != nil {
		t.Fatal(err)
	}
	w := h.post(t, "/v1/messages", `{"model":"acme-model","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)
	if w.Code == http.StatusOK {
		t.Fatalf("messages for a custom model = %d, want refusal", w.Code)
	}
	if h.gw.chats.Load() != 0 {
		t.Fatalf("custom upstream executed a messages request (%d calls)", h.gw.chats.Load())
	}
}

// TestCustomResponsesNeedsCompat: a plain custom provider cannot serve the
// Responses face; the legacy tinygrad identity with chat-passthrough can.
func TestCustomResponsesNeedsCompat(t *testing.T) {
	t.Run("plain custom falls back to a builtin", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		w := h.post(t, "/v1/responses", `{"model":"acme-model","input":"hi"}`)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
			t.Fatalf("responses = %d %s (want the codex fallback)", w.Code, w.Body.String())
		}
		if h.gw.chats.Load() != 0 {
			t.Fatalf("custom upstream executed a responses request")
		}
	})

	t.Run("tinygrad compat serves responses", func(t *testing.T) {
		h := newCustomHarness(t, "tinygrad", func(c *config.CustomProvider) {
			c.ResponsesCompat = config.ResponsesCompatChatPassthru
		})
		w := h.post(t, "/v1/responses", `{"model":"acme-model","input":"hi"}`)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from acme") {
			t.Fatalf("responses = %d %s", w.Code, w.Body.String())
		}
		if h.gw.chats.Load() != 1 {
			t.Fatalf("gateway chats = %d, want the translated call", h.gw.chats.Load())
		}
	})
}

// TestCustomNeverClaimsUnlistedModel: a chat request no catalog claims goes
// only to built-in accounts. With no built-in account it is refused instead
// of executing on the custom gateway.
func TestCustomNeverClaimsUnlistedModel(t *testing.T) {
	t.Run("builtin exists", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		w := h.post(t, "/v1/chat/completions", `{"model":"nobody-owns-this","messages":[{"role":"user","content":"hi"}]}`)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
			t.Fatalf("unclaimed chat = %d %s", w.Code, w.Body.String())
		}
		if h.gw.chats.Load() != 0 {
			t.Fatalf("custom gateway served an unclaimed model")
		}
	})

	t.Run("custom only", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		// Drop the built-in account, leaving only the custom one.
		if _, err := h.srv.cfg.Edit(func(c *config.Config) {
			var kept []config.Account
			for _, a := range c.Accounts {
				if a.Provider != "codex" {
					kept = append(kept, a)
				}
			}
			c.Accounts = kept
		}); err != nil {
			t.Fatal(err)
		}
		w := h.post(t, "/v1/chat/completions", `{"model":"nobody-owns-this","messages":[{"role":"user","content":"hi"}]}`)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("unclaimed chat with custom only = %d, want 503", w.Code)
		}
		if h.gw.chats.Load() != 0 {
			t.Fatalf("custom gateway served an unclaimed model")
		}
	})
}

// TestCustomCatalogFailureLosesOwnership: a gateway whose catalog cannot be
// read never claims traffic; the request falls back to the built-in account
// instead of executing on unverified ownership.
func TestCustomCatalogFailureLosesOwnership(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	h.gw.stale.Store(true)
	w := h.post(t, "/v1/chat/completions", `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
		t.Fatalf("catalog-down chat = %d %s, want the builtin fallback", w.Code, w.Body.String())
	}
	if h.gw.chats.Load() != 0 {
		t.Fatalf("catalog failure still executed on the custom gateway (%d calls)", h.gw.chats.Load())
	}
}

// TestCustomModelsListingShowsOwnedRows pins that the proxy listing includes
// the custom catalog row, which is what an unrestricted key sees.
func TestCustomModelsListingShowsOwnedRows(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, httptest.NewRequest("GET", "/v1/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("models = %d %s", w.Code, w.Body.String())
	}
	var listing struct {
		Data []struct {
			ID       string `json:"id"`
			OwnedBy  string `json:"owned_by"`
			Provider string `json:"provider"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil {
		t.Fatalf("models body: %v", err)
	}
	found := false
	for _, row := range listing.Data {
		if row.ID == "acme-model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom model missing from /v1/models: %s", w.Body.String())
	}
}
