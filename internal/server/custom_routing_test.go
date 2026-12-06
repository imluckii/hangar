package server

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
	"sync/atomic"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/usage"
)

// customGateway is a minimal OpenAI-compatible gateway: one model in its
// catalog and one chat completion endpoint.
type customGateway struct {
	srv       *httptest.Server
	chats     atomic.Int32
	models    atomic.Int32
	wsDials   atomic.Int32
	stale     atomic.Bool
	lastAuth  atomic.Value // string
	catalogBy atomic.Value // map[string][]string keyed by Authorization
}

func (g *customGateway) setCatalog(byAuth map[string][]string) {
	g.catalogBy.Store(byAuth)
}

func (g *customGateway) catalogFor(auth string) []string {
	if v := g.catalogBy.Load(); v != nil {
		if byAuth := v.(map[string][]string); byAuth != nil {
			if models, ok := byAuth[auth]; ok {
				return models
			}
		}
	}
	return []string{"acme-model"}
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
		var data []map[string]string
		for _, id := range g.catalogFor(r.Header.Get("Authorization")) {
			data = append(data, map[string]string{"id": id, "object": "model"})
		}
		body, _ := json.Marshal(map[string]any{"object": "list", "data": data})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		g.chats.Add(1)
		g.lastAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from acme"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			g.wsDials.Add(1)
		}
		w.WriteHeader(http.StatusNotFound)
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

// fleetGateway is a credential-aware OpenAI-compatible gateway. Its catalog
// depends on the bearer token, which models two credentials of one provider
// holding disjoint listings.
type fleetGateway struct {
	srv      *httptest.Server
	mu       sync.Mutex
	catalogs map[string][]string // bearer token -> ids; "" is the default
	chats    int
	models   int
	wsDials  int
	lastAuth string
}

func newFleetGateway(t *testing.T, catalogs map[string][]string) *fleetGateway {
	t.Helper()
	g := &fleetGateway{catalogs: catalogs}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.models++
		ids := g.catalogs[bearerToken(r)]
		g.mu.Unlock()
		if ids == nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		data := make([]map[string]string, 0, len(ids))
		for _, id := range ids {
			data = append(data, map[string]string{"id": id, "object": "model"})
		}
		body, _ := json.Marshal(map[string]any{"object": "list", "data": data})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.chats++
		g.lastAuth = r.Header.Get("Authorization")
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from fleet"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			g.mu.Lock()
			g.wsDials++
			g.mu.Unlock()
		}
		w.WriteHeader(http.StatusNotFound)
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fleetGateway) counts() (chats, models, wsDials int, lastAuth string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.chats, g.models, g.wsDials, g.lastAuth
}

func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

type fleetAccountSpec struct {
	id      string
	token   string
	catalog []string
}

type fleetCustomSpec struct {
	id       string
	accounts []fleetAccountSpec
}

type fleetHarness struct {
	srv     *Server
	gws     map[string]*fleetGateway
	codex   *atomic.Int32
	acctIDs map[string]string
}

// newFleetHarness builds built-in codex plus the given custom providers.
// builtinCatalog is the codex catalog advertised through the ServesModel hook;
// nil keeps codex model-blind.
func newFleetHarness(t *testing.T, customs []fleetCustomSpec, builtinCatalog []string) *fleetHarness {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.CustomProviders = map[string]config.CustomProvider{}
	providers := map[string]provider.Provider{}

	codexAuth := filepath.Join(dataDir, "codex-a.json")
	if err := os.WriteFile(codexAuth, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = append(cfg.Accounts, config.Account{ID: "codex-a", Provider: "codex", AuthFile: codexAuth})
	var codexCalls atomic.Int32
	providers["codex"] = relayProvider{"codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		codexCalls.Add(1)
		return &provider.Response{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"from codex"}}]}`)),
		}, nil
	}}

	gws := map[string]*fleetGateway{}
	acctIDs := map[string]string{}
	for _, spec := range customs {
		byToken := map[string][]string{}
		for _, acct := range spec.accounts {
			byToken[acct.token] = acct.catalog
			acctIDs[acct.id] = spec.id
			authPath := filepath.Join(dataDir, acct.id+".json")
			if err := custom.SaveAuth(authPath, custom.NewAuth(spec.id, acct.token, acct.id)); err != nil {
				t.Fatal(err)
			}
			cfg.Accounts = append(cfg.Accounts, config.Account{ID: acct.id, Provider: spec.id, Label: acct.id, AuthFile: authPath})
		}
		gw := newFleetGateway(t, byToken)
		gws[spec.id] = gw
		def := config.CustomProvider{
			Label:        spec.id,
			BaseURL:      gw.srv.URL,
			Auth:         config.CustomProviderAuthBearer,
			AllowPrivate: true,
		}
		cfg.CustomProviders[spec.id] = def
		providers[spec.id] = custom.New(spec.id, def, dataDir)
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
	var serves func(string) bool
	if builtinCatalog != nil {
		serves = func(model string) bool {
			for _, id := range builtinCatalog {
				if id == model {
					return true
				}
			}
			return false
		}
	}
	s := New(Options{
		Config:           mgr,
		Pool:             pool.New(mgr, providers, logger),
		Providers:        providers,
		Usage:            usage.NewMemorySink(50),
		Logger:           logger,
		CodexServesModel: serves,
	})
	return &fleetHarness{srv: s, gws: gws, codex: &codexCalls, acctIDs: acctIDs}
}

func (h *fleetHarness) post(t *testing.T, path, body, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, req)
	return w
}

func (h *fleetHarness) edit(t *testing.T, fn func(*config.Config)) {
	t.Helper()
	if _, err := h.srv.cfg.Edit(fn); err != nil {
		t.Fatal(err)
	}
}

// TestCustomDisjointCredentialCatalogs: two credentials of one provider hold
// different listings, and each request is proven against the credential that
// actually owns the model.
func TestCustomDisjointCredentialCatalogs(t *testing.T) {
	h := newFleetHarness(t, []fleetCustomSpec{{
		id: "acme",
		accounts: []fleetAccountSpec{
			{id: "acme-a", token: "sk-a", catalog: []string{"alpha-model"}},
			{id: "acme-b", token: "sk-b", catalog: []string{"beta-model"}},
		},
	}}, nil)
	gw := h.gws["acme"]

	w := h.post(t, "/v1/chat/completions", `{"model":"beta-model","messages":[{"role":"user","content":"hi"}]}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("beta chat = %d %s", w.Code, w.Body.String())
	}
	if chats, _, _, auth := gw.counts(); chats != 1 || auth != "Bearer sk-b" {
		t.Fatalf("beta chat chats=%d auth=%q, want the sk-b credential", chats, auth)
	}

	w = h.post(t, "/v1/chat/completions", `{"model":"alpha-model","messages":[{"role":"user","content":"hi"}]}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("alpha chat = %d %s", w.Code, w.Body.String())
	}
	if _, _, _, auth := gw.counts(); auth != "Bearer sk-a" {
		t.Fatalf("alpha chat auth = %q, want the sk-a credential", auth)
	}

	// A key scoped to the other credential cannot borrow its catalog row.
	h.edit(t, func(c *config.Config) {
		c.APIKeys = append(c.APIKeys, config.APIKey{Name: "a-only", KeyHash: auth.HashKey("a-key"), Accounts: []string{"acme-a"}})
	})
	before, _, _, _ := gw.counts()
	w = h.post(t, "/v1/chat/completions", `{"model":"beta-model","messages":[{"role":"user","content":"hi"}]}`, "a-key")
	if w.Code == http.StatusOK {
		t.Fatalf("scoped key executed another credential's model: %d %s", w.Code, w.Body.String())
	}
	if after, _, _, _ := gw.counts(); after != before {
		t.Fatalf("scoped refusal reached the upstream (%d -> %d)", before, after)
	}
}

// TestCustomSameIDBuiltinWins: with two custom providers claiming one model,
// the built-in catalog that also serves it keeps the row and the traffic.
func TestCustomSameIDBuiltinWins(t *testing.T) {
	customs := []fleetCustomSpec{
		{id: "acme", accounts: []fleetAccountSpec{{id: "acme-1", token: "sk-acme", catalog: []string{"shared-model"}}}},
		{id: "zeta", accounts: []fleetAccountSpec{{id: "zeta-1", token: "sk-zeta", catalog: []string{"shared-model"}}}},
	}

	t.Run("builtin wins", func(t *testing.T) {
		h := newFleetHarness(t, customs, []string{"shared-model"})
		w := h.post(t, "/v1/chat/completions", `{"model":"shared-model","messages":[{"role":"user","content":"hi"}]}`, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
			t.Fatalf("shared chat = %d %s, want the builtin", w.Code, w.Body.String())
		}
		for id, gw := range h.gws {
			if chats, _, _, _ := gw.counts(); chats != 0 {
				t.Fatalf("custom provider %s executed a builtin-owned model (%d calls)", id, chats)
			}
		}
	})

	t.Run("stable custom order", func(t *testing.T) {
		h := newFleetHarness(t, customs, nil)
		w := h.post(t, "/v1/chat/completions", `{"model":"shared-model","messages":[{"role":"user","content":"hi"}]}`, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from fleet") {
			t.Fatalf("shared chat = %d %s", w.Code, w.Body.String())
		}
		if chats, _, _, _ := h.gws["acme"].counts(); chats != 1 {
			t.Fatalf("first custom provider chats = %d, want 1", chats)
		}
		if chats, _, _, _ := h.gws["zeta"].counts(); chats != 0 {
			t.Fatalf("second custom provider chats = %d, want 0", chats)
		}
	})
}

// TestCustomScopedKeyOnly: a key scoped to a custom account reaches its
// model and never executes on a built-in outside the scope.
func TestCustomScopedKeyOnly(t *testing.T) {
	h := newFleetHarness(t, []fleetCustomSpec{{
		id:       "acme",
		accounts: []fleetAccountSpec{{id: "acme-1", token: "sk-acme", catalog: []string{"acme-model"}}},
	}}, []string{"gpt-5.5"})
	h.edit(t, func(c *config.Config) {
		c.APIKeys = append(c.APIKeys, config.APIKey{Name: "acme-only", KeyHash: auth.HashKey("acme-key"), Accounts: []string{"acme-1"}})
	})

	w := h.post(t, "/v1/chat/completions", `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`, "acme-key")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from fleet") {
		t.Fatalf("scoped custom chat = %d %s", w.Code, w.Body.String())
	}
	if codex := h.codex.Load(); codex != 0 {
		t.Fatalf("scoped key executed on the built-in (%d calls)", codex)
	}

	w = h.post(t, "/v1/chat/completions", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`, "acme-key")
	if w.Code == http.StatusOK {
		t.Fatalf("scoped key reached an out-of-scope builtin model: %d %s", w.Code, w.Body.String())
	}
	if codex := h.codex.Load(); codex != 0 {
		t.Fatalf("out-of-scope builtin executed (%d calls)", codex)
	}
}

// TestCustomPausedAndHidden: a paused custom account claims nothing (no
// catalog probe) and a hidden custom row is refused before execution.
func TestCustomPausedAndHidden(t *testing.T) {
	t.Run("paused account", func(t *testing.T) {
		h := newFleetHarness(t, []fleetCustomSpec{{
			id:       "acme",
			accounts: []fleetAccountSpec{{id: "acme-1", token: "sk-acme", catalog: []string{"acme-model"}}},
		}}, nil)
		h.edit(t, func(c *config.Config) {
			disabled := false
			c.Accounts[1].Enabled = &disabled
		})
		w := h.post(t, "/v1/chat/completions", `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
			t.Fatalf("paused chat = %d %s, want the builtin", w.Code, w.Body.String())
		}
		if chats, models, _, _ := h.gws["acme"].counts(); chats != 0 || models != 0 {
			t.Fatalf("paused account was probed: chats=%d models=%d", chats, models)
		}
	})

	t.Run("hidden row", func(t *testing.T) {
		h := newFleetHarness(t, []fleetCustomSpec{{
			id:       "acme",
			accounts: []fleetAccountSpec{{id: "acme-1", token: "sk-acme", catalog: []string{"acme-model"}}},
		}}, nil)
		h.edit(t, func(c *config.Config) {
			c.Models = &config.Models{Hidden: []string{"acme/acme-model"}}
		})
		w := h.post(t, "/v1/chat/completions", `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`, "")
		if w.Code != http.StatusNotFound {
			t.Fatalf("hidden custom chat = %d %s, want 404", w.Code, w.Body.String())
		}
		if chats, _, _, _ := h.gws["acme"].counts(); chats != 0 {
			t.Fatalf("hidden model executed on the custom gateway (%d calls)", chats)
		}
	})
}

// TestCustomNeverDialsWebsocket: the Responses upgrade face is not offered to
// a custom provider without chat passthrough, so no arbitrary upstream dial
// happens.
func TestCustomNeverDialsWebsocket(t *testing.T) {
	h := newFleetHarness(t, []fleetCustomSpec{{
		id:       "acme",
		accounts: []fleetAccountSpec{{id: "acme-1", token: "sk-acme", catalog: []string{"acme-model"}}},
	}}, nil)
	req := httptest.NewRequest("GET", "/v1/responses", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, req)
	if w.Code == http.StatusSwitchingProtocols {
		t.Fatal("custom provider accepted a websocket upgrade")
	}
	if _, _, wsDials, _ := h.gws["acme"].counts(); wsDials != 0 {
		t.Fatalf("custom provider was dialed over websocket (%d dials)", wsDials)
	}
}

// TestZaiAccountAddedToLiveManager: a provider registered at boot with no
// account claims nothing; adding the account through the live manager makes
// its native catalog own the model without a restart.
func TestZaiAccountAddedToLiveManager(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexAuth := filepath.Join(dataDir, "codex-a.json")
	if err := os.WriteFile(codexAuth, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{ID: "codex-a", Provider: "codex", AuthFile: codexAuth}}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}

	var codexCalls, zaiCalls atomic.Int32
	providers := map[string]provider.Provider{
		"codex": relayProvider{"codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
			codexCalls.Add(1)
			return &provider.Response{StatusCode: 200, ContentType: "application/json",
				Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"from codex"}}]}`))}, nil
		}},
		"zai": relayProvider{"zai", func(provider.Account, *provider.Request) (*provider.Response, error) {
			zaiCalls.Add(1)
			return &provider.Response{StatusCode: 200, ContentType: "application/json",
				Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"from zai"}}]}`))}, nil
		}},
	}
	s := New(Options{
		Config:    mgr,
		Pool:      pool.New(mgr, providers, logger),
		Providers: providers,
		Usage:     usage.NewMemorySink(10),
		Logger:    logger,
		ZaiServesModel: func(_ context.Context, model string) (bool, error) {
			return model == "glm-5.3", nil
		},
	})
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
			strings.NewReader(`{"model":"glm-5.3","messages":[{"role":"user","content":"hi"}]}`)))
		return w
	}

	if w := post(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
		t.Fatalf("before account = %d %s, want the codex fallback", w.Code, w.Body.String())
	}
	if zaiCalls.Load() != 0 {
		t.Fatalf("zai executed before an account existed (%d calls)", zaiCalls.Load())
	}

	zaiAuth := filepath.Join(dataDir, "zai-1.json")
	if err := os.WriteFile(zaiAuth, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Edit(func(c *config.Config) {
		c.Accounts = append(c.Accounts, config.Account{ID: "zai-1", Provider: "zai", Label: "live", AuthFile: zaiAuth})
	}); err != nil {
		t.Fatal(err)
	}
	if w := post(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from zai") {
		t.Fatalf("after account = %d %s, want the zai owner", w.Code, w.Body.String())
	}
	if zaiCalls.Load() != 1 || codexCalls.Load() != 1 {
		t.Fatalf("calls zai=%d codex=%d, want one each", zaiCalls.Load(), codexCalls.Load())
	}
}
