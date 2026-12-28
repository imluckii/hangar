package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/usage"
)

// customGateway is a minimal OpenAI-compatible gateway: one model in its
// catalog and one chat completion endpoint.
type customGateway struct {
	srv        *httptest.Server
	chats      atomic.Int32
	responses  atomic.Int32
	models     atomic.Int32
	wsDials    atomic.Int32
	stale      atomic.Bool
	lastAuth   atomic.Value // string
	lastBody   atomic.Value // string
	catalogBy  atomic.Value // map[string][]string keyed by Authorization
	lastRespIn atomic.Value // the /responses request body, verbatim
}

func (g *customGateway) setCatalog(byAuth map[string][]string) {
	g.catalogBy.Store(byAuth)
}

// lastModel is the model id the gateway last received in a chat body.
func (g *customGateway) lastModel() string {
	body, _ := g.lastBody.Load().(string)
	var doc struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal([]byte(body), &doc)
	return doc.Model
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
		body, _ := io.ReadAll(r.Body)
		g.lastBody.Store(string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from acme"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	})
	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		g.responses.Add(1)
		g.lastAuth.Store(r.Header.Get("Authorization"))
		body, _ := io.ReadAll(r.Body)
		g.lastRespIn.Store(string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","model":"acme-model","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from acme"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`))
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
	srv    *Server
	sink   *usage.MemorySink
	gw     *customGateway
	client *custom.Client
	codex  *atomic.Int32
}

// newCustomHarness builds a server whose fleet is one codex account (served
// by a stub with no ownership catalog of its own) and one custom provider
// account pointed at the fake gateway.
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
	customClient := custom.New(id, def, dataDir)
	providers := map[string]provider.Provider{
		"codex": relayProvider{"codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
			codexCalls.Add(1)
			return &provider.Response{
				StatusCode:  200,
				ContentType: "application/json",
				Body:        io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"from codex"}}]}`)),
			}, nil
		}},
		id: customClient,
	}
	sink := usage.NewMemorySink(50)
	s := New(Options{
		Config:    mgr,
		Pool:      pool.New(mgr, providers, logger),
		Providers: providers,
		Usage:     sink,
		Logger:    logger,
	})
	return &customHarness{srv: s, sink: sink, gw: gw, client: customClient, codex: &codexCalls}
}

func (h *customHarness) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return h.postAs(t, path, body, "")
}

// postAs is post with a consumer key.
func (h *customHarness) postAs(t *testing.T, path, body, apiKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, req)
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
	t.Run("plain custom is refused on responses", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		w := h.post(t, "/v1/responses", `{"model":"acme-model","input":"hi"}`)
		var doc struct {
			Error struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusNotFound || doc.Error.Message != `provider "acme" cannot serve this API face` || doc.Error.Code != "model_not_served" {
			t.Fatalf("responses = %d %s (want a local 404 naming the face)", w.Code, w.Body.String())
		}
		// A model its owner cannot serve on this face is not handed to a
		// provider that never listed it.
		if h.codex.Load() != 0 {
			t.Fatalf("the builtin executed a model it does not serve (%d calls)", h.codex.Load())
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

	t.Run("native compat forwards responses untouched", func(t *testing.T) {
		h := newCustomHarness(t, "acme", func(c *config.CustomProvider) {
			c.ResponsesCompat = config.ResponsesCompatNative
		})
		body := `{"model":"acme-model","input":[{"role":"developer","content":[{"type":"input_text","text":"You are acme's agent."}]},{"role":"user","content":"hi"}],"tools":[{"type":"function","name":"ls","parameters":{"type":"object"}}],"reasoning":{"effort":"high"}}`
		w := h.post(t, "/v1/responses", body)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"object":"response"`) {
			t.Fatalf("responses = %d %s", w.Code, w.Body.String())
		}
		if h.gw.responses.Load() != 1 || h.gw.chats.Load() != 0 || h.codex.Load() != 0 {
			t.Fatalf("gateway responses=%d chats=%d codex=%d, want one untouched responses call", h.gw.responses.Load(), h.gw.chats.Load(), h.codex.Load())
		}
		if got, _ := h.gw.lastRespIn.Load().(string); got != body {
			t.Fatalf("upstream body rewritten:\n got %s\nwant %s", got, body)
		}
		if got, _ := h.gw.lastAuth.Load().(string); got != "Bearer sk-acme" {
			t.Fatalf("upstream auth = %q", got)
		}
	})
}

// TestCustomNeverClaimsUnlistedModel: a chat request no catalog claims
// never executes on the custom gateway. Once the custom catalog has
// answered fresh, no configured provider serves the id and the gateway
// refuses it locally; only while that catalog cannot be read does the
// built-in fallback stand.
func TestCustomNeverClaimsUnlistedModel(t *testing.T) {
	t.Run("fresh catalog lacks it", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		w := h.post(t, "/v1/chat/completions", `{"model":"nobody-owns-this","messages":[{"role":"user","content":"hi"}]}`)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "model 'nobody-owns-this' is not served by any configured provider") {
			t.Fatalf("unclaimed chat = %d %s, want 404 model_not_served", w.Code, w.Body.String())
		}
		if h.codex.Load() != 0 || h.gw.chats.Load() != 0 {
			t.Fatalf("unclaimed model reached an executor: codex=%d gateway=%d", h.codex.Load(), h.gw.chats.Load())
		}
	})

	t.Run("catalog down falls back to the builtin", func(t *testing.T) {
		h := newCustomHarness(t, "acme", nil)
		h.gw.stale.Store(true)
		w := h.post(t, "/v1/chat/completions", `{"model":"nobody-owns-this","messages":[{"role":"user","content":"hi"}]}`)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from codex") {
			t.Fatalf("catalog-down unclaimed chat = %d %s, want the builtin fallback", w.Code, w.Body.String())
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
		if w.Code != http.StatusNotFound {
			t.Fatalf("unclaimed chat with custom only = %d, want 404", w.Code)
		}
		if h.gw.chats.Load() != 0 {
			t.Fatalf("custom gateway served an unclaimed model")
		}
	})
}

// TestCustomCatalogColdFailureFallsBack: a gateway whose catalog has never
// been read cannot claim traffic; the request falls back to the built-in
// account instead of executing on unverified ownership. This is the one
// case the model-blind fallback is kept for: a lookup that could not
// answer.
func TestCustomCatalogColdFailureFallsBack(t *testing.T) {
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

// TestCustomCatalogOutageKeepsOwnershipWithinGrace: after one good read, a
// catalog outage keeps the provider's models on the provider for the
// ownership grace, on an unrestricted key and on a key scoped to the
// provider's own account alike. Nothing is handed to the built-in.
func TestCustomCatalogOutageKeepsOwnershipWithinGrace(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	clock := time.Now()
	h.client.SetClock(func() time.Time { return clock })
	if _, err := h.srv.cfg.Edit(func(c *config.Config) {
		c.APIKeys = append(c.APIKeys,
			config.APIKey{Name: "owner", KeyHash: auth.HashKey("owner-key")},
			config.APIKey{Name: "acme-only", KeyHash: auth.HashKey("acme-key"), Accounts: []string{"acme-1"}})
	}); err != nil {
		t.Fatal(err)
	}
	const body = `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`
	if w := h.postAs(t, "/v1/chat/completions", body, "owner-key"); w.Code != http.StatusOK {
		t.Fatalf("healthy chat = %d %s", w.Code, w.Body.String())
	}
	if w := h.postAs(t, "/v1/chat/completions", body, "acme-key"); w.Code != http.StatusOK {
		t.Fatalf("healthy scoped chat = %d %s", w.Code, w.Body.String())
	}

	// The catalog goes down; the next lookup falls past the TTL onto the
	// failed refresh while the last good read is still young.
	h.gw.stale.Store(true)
	clock = clock.Add(4 * time.Minute)
	for name, key := range map[string]string{"unscoped": "owner-key", "scoped": "acme-key"} {
		w := h.postAs(t, "/v1/chat/completions", body, key)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from acme") {
			t.Fatalf("%s chat inside the grace = %d %s, want the custom gateway", name, w.Code, w.Body.String())
		}
	}
	if chats := h.gw.chats.Load(); chats != 4 || h.codex.Load() != 0 {
		t.Fatalf("gateway chats=%d codex=%d, want 4/0", chats, h.codex.Load())
	}
}

// TestCustomCatalogOutagePastGraceIsUnavailable: once the last good read
// is older than the grace it can no longer vouch for the model. The
// request is then refused as unverifiable (503), never executed on the
// custom gateway, never handed to the built-in, and a key scoped to the
// provider's own account hears the same instead of a scope 404.
func TestCustomCatalogOutagePastGraceIsUnavailable(t *testing.T) {
	h := newCustomHarness(t, "acme", nil)
	clock := time.Now()
	h.client.SetClock(func() time.Time { return clock })
	if _, err := h.srv.cfg.Edit(func(c *config.Config) {
		c.APIKeys = append(c.APIKeys,
			config.APIKey{Name: "owner", KeyHash: auth.HashKey("owner-key")},
			config.APIKey{Name: "acme-only", KeyHash: auth.HashKey("acme-key"), Accounts: []string{"acme-1"}})
	}); err != nil {
		t.Fatal(err)
	}
	const body = `{"model":"acme-model","messages":[{"role":"user","content":"hi"}]}`
	if w := h.postAs(t, "/v1/chat/completions", body, "owner-key"); w.Code != http.StatusOK {
		t.Fatalf("healthy chat = %d %s", w.Code, w.Body.String())
	}
	h.gw.stale.Store(true)
	clock = clock.Add(4 * time.Minute)
	if w := h.postAs(t, "/v1/chat/completions", body, "owner-key"); w.Code != http.StatusOK {
		t.Fatalf("chat inside the grace = %d %s", w.Code, w.Body.String())
	}

	clock = clock.Add(12 * time.Minute)
	for name, key := range map[string]string{"unscoped": "owner-key", "scoped": "acme-key"} {
		w := h.postAs(t, "/v1/chat/completions", body, key)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "provider catalog unavailable; retry shortly") {
			t.Fatalf("%s chat past the grace = %d %s, want 503 provider catalog unavailable", name, w.Code, w.Body.String())
		}
	}
	// A qualified request for the same model is refused the same way.
	if w := h.postAs(t, "/v1/chat/completions", `{"model":"acme/acme-model","messages":[{"role":"user","content":"hi"}]}`, "owner-key"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "provider catalog unavailable; retry shortly") {
		t.Fatalf("qualified chat past the grace = %d %s", w.Code, w.Body.String())
	}
	if chats := h.gw.chats.Load(); chats != 2 || h.codex.Load() != 0 {
		t.Fatalf("gateway chats=%d codex=%d, want 2/0", chats, h.codex.Load())
	}
}

// TestCustomQualifiedModelRoutesToProvider: "provider/id" reaches the
// named custom provider with the bare id, including a slashed id whose
// first segment is no provider, and the hidden gate reads the qualified
// row.
func TestCustomQualifiedModelRoutesToProvider(t *testing.T) {
	h := newCustomHarness(t, "tinygrad", nil)
	h.gw.setCatalog(map[string][]string{"Bearer sk-acme": {"zai-org/GLM-5.3-Flash", "glm-5.3-flashx"}})
	for _, tc := range []struct{ asked, bare string }{
		{"tinygrad/zai-org/GLM-5.3-Flash", "zai-org/GLM-5.3-Flash"},
		{"tinygrad/glm-5.3-flashx", "glm-5.3-flashx"},
	} {
		w := h.post(t, "/v1/chat/completions", `{ "model" : "`+tc.asked+`" , "messages":[{"role":"user","content":"hi"}]}`)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "from acme") {
			t.Fatalf("%s = %d %s", tc.asked, w.Code, w.Body.String())
		}
		if got := h.gw.lastModel(); got != tc.bare {
			t.Fatalf("%s: upstream received model %q, want the bare id", tc.asked, got)
		}
	}
	// The bare slashed id is the same model and needs no rewrite.
	w := h.post(t, "/v1/chat/completions", `{"model":"zai-org/GLM-5.3-Flash","messages":[{"role":"user","content":"hi"}]}`)
	if w.Code != http.StatusOK || h.gw.lastModel() != "zai-org/GLM-5.3-Flash" {
		t.Fatalf("bare slashed id = %d %s model=%q", w.Code, w.Body.String(), h.gw.lastModel())
	}
	if h.codex.Load() != 0 {
		t.Fatalf("codex attempts = %d, want 0", h.codex.Load())
	}

	// A hidden qualified row refuses the bare id too, and names the asked form.
	if _, err := h.srv.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"tinygrad/glm-5.3-flashx"}}
	}); err != nil {
		t.Fatal(err)
	}
	for _, asked := range []string{"tinygrad/glm-5.3-flashx", "glm-5.3-flashx"} {
		if w := h.post(t, "/v1/chat/completions", `{"model":"`+asked+`","messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "model '"+asked+"' is hidden") {
			t.Fatalf("hidden %s = %d %s", asked, w.Code, w.Body.String())
		}
	}
	// A model the fresh catalog does not list is not routed on the name alone.
	w = h.post(t, "/v1/chat/completions", `{"model":"tinygrad/nope","messages":[{"role":"user","content":"hi"}]}`)
	if w.Code == http.StatusOK || h.gw.lastModel() == "nope" {
		t.Fatalf("unlisted qualified model reached the gateway: %d %s", w.Code, w.Body.String())
	}
	if h.codex.Load() != 0 {
		t.Fatalf("codex attempts = %d, want 0", h.codex.Load())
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

// ---- one ownership precedence: the listing's owner is the routed provider ----

// catalogRelayProvider is a built-in stand-in with a fixed catalog listing
// and an ownership hook, so it counts as an ownership catalog.
type catalogRelayProvider struct {
	relayProvider
	ids []string
}

func (p catalogRelayProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	out := make([]provider.Model, 0, len(p.ids))
	for _, id := range p.ids {
		out = append(out, provider.Model{ID: id})
	}
	return out, nil
}

func (p catalogRelayProvider) serves(model string) bool {
	return slices.Contains(p.ids, model)
}

type ownershipHarness struct {
	srv  *Server
	sink *usage.MemorySink
}

func newOwnershipHarness(t *testing.T) *ownershipHarness {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Every stand-in answers 200; the usage row names the provider that
	// executed, which is how the test reads routing for real clients too.
	h := &ownershipHarness{}
	ok := func(provider.Account, *provider.Request) (*provider.Response, error) {
		return &provider.Response{StatusCode: 200, ContentType: "application/json",
			Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
	}
	catalogs := map[string][]string{
		"codex":       {"gpt-5.5", "shared-all"},
		"claude":      {"claude-only", "shared-all"},
		"grok":        {"grok-4.7", "shared-all"},
		"zai":         {"glm-5.3", "shared-all"},
		"acme":        {"acme-model", "shared-all"},
		"tinygrad":    {"zai-org/GLM-5.3-Flash", "shared-all"},
		"opencode-go": {"glm-5.3", "gpt-5.5", "go-only", "shared-all"},
	}
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.CustomProviders = map[string]config.CustomProvider{}
	providers := map[string]provider.Provider{}
	builtins := map[string]func(context.Context, string) (bool, error){}
	codexHook := func(string) bool { return false }
	for name, ids := range catalogs {
		authPath := filepath.Join(dataDir, name+".json")
		cfg.Accounts = append(cfg.Accounts, config.Account{ID: name + "-1", Provider: name, Label: name, AuthFile: authPath})
		switch name {
		case "acme", "tinygrad":
			gw := newFleetGateway(t, map[string][]string{"sk-" + name: ids})
			def := config.CustomProvider{Label: name, BaseURL: gw.srv.URL, Auth: config.CustomProviderAuthBearer, AllowPrivate: true}
			if name == "tinygrad" {
				def.ResponsesCompat = config.ResponsesCompatChatPassthru
			}
			cfg.CustomProviders[name] = def
			if err := custom.SaveAuth(authPath, custom.NewAuth(name, "sk-"+name, name)); err != nil {
				t.Fatal(err)
			}
			providers[name] = custom.New(name, def, dataDir)
		default:
			p := catalogRelayProvider{relayProvider: relayProvider{name: name, exec: ok}, ids: ids}
			providers[name] = p
			if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			builtins[name] = func(_ context.Context, model string) (bool, error) { return p.serves(model), nil }
			if name == "codex" {
				codexHook = p.serves
			}
		}
	}
	// The account order decides fill-first; sort it so codex is first like
	// production, then prove precedence does not depend on it.
	slices.SortFunc(cfg.Accounts, func(a, b config.Account) int { return strings.Compare(a.ID, b.ID) })
	cfg.APIKeys = []config.APIKey{
		{Name: "owner", KeyHash: auth.HashKey("owner-key")},
		{Name: "all", KeyHash: auth.HashKey("all-key"), Accounts: []string{"zai-1", "opencode-go-1"}},
		{Name: "relay", KeyHash: auth.HashKey("relay-key"), Accounts: []string{"opencode-go-1"}},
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
	h.sink = usage.NewMemorySink(100)
	h.srv = New(Options{
		Config:                mgr,
		Pool:                  pool.New(mgr, providers, logger),
		Providers:             providers,
		Usage:                 h.sink,
		Logger:                logger,
		CodexServesModel:      codexHook,
		GrokServesModel:       builtins["grok"],
		ZaiServesModel:        builtins["zai"],
		OpencodeGoServesModel: builtins["opencode-go"],
	})
	return h
}

// listing returns the owner the merged listing credits to each id for a
// key, read from the same merge the HTTP listing renders (a native row
// keeps the vendor's entry on the wire, so the owner is not always
// visible there), and checks the HTTP listing renders exactly those rows.
func (h *ownershipHarness) listing(t *testing.T, key string, scope []string) map[string]string {
	t.Helper()
	merged, err := h.srv.mergedModels(t.Context(), scope)
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	owners := map[string]string{}
	for _, m := range merged {
		if _, dup := owners[m.ID]; dup {
			t.Errorf("duplicate id %q in the merged listing", m.ID)
		}
		owners[m.ID] = m.Provider
	}
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("listing = %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, m := range out.Data {
		listed[m.ID] = true
	}
	if len(listed) != len(owners) {
		t.Fatalf("HTTP listing %v does not match the merge %v", listed, owners)
	}
	for id := range owners {
		if !listed[id] {
			t.Errorf("id %q is in the merge but not in the HTTP listing", id)
		}
	}
	return owners
}

func (h *ownershipHarness) routes(t *testing.T, key, model string) string {
	t.Helper()
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("chat %q = %d %s", model, w.Code, w.Body.String())
	}
	events := h.sink.Snapshot()
	if len(events) == 0 {
		t.Fatalf("chat %q recorded no usage event", model)
	}
	last := events[len(events)-1]
	if last.Model != model || last.Attempts != 1 {
		t.Fatalf("chat %q usage = %+v", model, last)
	}
	return last.Provider
}

// TestListingOwnerIsTheRoutedProviderForEveryCollision: the merged listing
// and request routing read one ownership precedence. For every id in the
// listing, including each collision, the provider the listing credits is
// the provider that executes a request for it, on an unrestricted key and
// on a scoped key alike.
func TestListingOwnerIsTheRoutedProviderForEveryCollision(t *testing.T) {
	h := newOwnershipHarness(t)
	want := map[string]string{
		"gpt-5.5":               "codex",
		"shared-all":            "codex",
		"claude-only":           "claude",
		"grok-4.7":              "grok",
		"glm-5.3":               "zai",
		"acme-model":            "acme",
		"zai-org/GLM-5.3-Flash": "tinygrad",
		"go-only":               "opencode-go",
	}
	owners := h.listing(t, "owner-key", nil)
	if len(owners) != len(want) {
		t.Fatalf("listing = %v, want exactly %v", owners, want)
	}
	for id, owner := range owners {
		if owner != want[id] {
			t.Errorf("listing credits %q to %q, want %q", id, owner, want[id])
		}
		if got := h.routes(t, "owner-key", id); got != owner {
			t.Errorf("unrestricted request for %q ran on %q, listing says %q", id, got, owner)
		}
	}

	// A key scoped to the zai plan and the relay: the glm id is listed by
	// both and must be zai's row and zai's execution, not the relay's.
	scoped := h.listing(t, "all-key", []string{"zai-1", "opencode-go-1"})
	if scoped["glm-5.3"] != "zai" || scoped["shared-all"] != "zai" {
		t.Fatalf("scoped listing = %v, want zai to own the collisions it lists", scoped)
	}
	if len(scoped) != 4 {
		t.Fatalf("scoped listing = %v, want the four ids those two providers list", scoped)
	}
	for id, owner := range scoped {
		if got := h.routes(t, "all-key", id); got != owner {
			t.Errorf("scoped request for %q ran on %q, listing says %q", id, got, owner)
		}
	}
	// Scoped to the relay alone, the same ids are the relay's.
	for id, owner := range h.listing(t, "relay-key", []string{"opencode-go-1"}) {
		if owner != "opencode-go" {
			t.Errorf("relay-only listing credits %q to %q", id, owner)
		}
		if got := h.routes(t, "relay-key", id); got != owner {
			t.Errorf("relay-only request for %q ran on %q", id, got)
		}
	}
}

// TestOwnershipPrecedenceIsOneOrder pins the order itself: tinygrad and
// the other custom providers come before the relay, zai before both, and
// an unknown provider sorts after every configured one.
func TestOwnershipPrecedenceIsOneOrder(t *testing.T) {
	h := newOwnershipHarness(t)
	got := h.srv.completionPreference(provider.FaceChatCompletions)
	want := []string{"codex", "claude", "grok", "zai", "acme", "tinygrad", "opencode-go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("precedence = %v, want %v", got, want)
	}
	if got := h.srv.completionPreference(provider.FaceMessages); !reflect.DeepEqual(got, []string{"claude", "grok", "opencode-go", "codex", "zai", "acme", "tinygrad"}) {
		t.Fatalf("messages precedence = %v", got)
	}
	if h.srv.modelsRank("tinygrad") >= h.srv.modelsRank("opencode-go") || h.srv.modelsRank("zai") >= h.srv.modelsRank("tinygrad") {
		t.Fatal("merge rank disagrees with the ownership order")
	}
	if h.srv.modelsRank("unregistered") <= h.srv.modelsRank("opencode-go") {
		t.Fatal("an unregistered provider ranks among the configured ones")
	}
}

// ---- last-good catalogs: persistence and the relay sync wake ----

// TestCatalogSnapshotPersistsAndReloadsAtBoot: a fresh listing is written
// to <data_dir>/catalogs/<provider>.json (atomic, 0600, raw entries only)
// and read back by the next boot as that provider's stale last-good, for
// the listing cache and for a provider whose ownership is its own set.
func TestCatalogSnapshotPersistsAndReloadsAtBoot(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	authPath := filepath.Join(dir, "codex-a.json")
	if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = []config.Account{{ID: "codex-a", Provider: "codex", AuthFile: authPath}}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	models := []provider.Model{
		{ID: "gpt-5.5", Raw: json.RawMessage(`{"slug":"gpt-5.5","visibility":"list"}`)},
		{ID: "gpt-5.6-sol", Raw: json.RawMessage(`{ "slug" : "gpt-5.6-sol", "display_name":"GPT-5.6" }`)},
	}
	first := New(Options{Config: mgr, Pool: pool.New(mgr, map[string]provider.Provider{"codex": relayProvider{name: "codex"}}, logger), Logger: logger})
	first.cacheProviderModels("codex", models)

	snapshot := filepath.Join(dir, "catalogs", "codex.json")
	info, err := os.Stat(snapshot)
	if err != nil {
		t.Fatalf("snapshot not written: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode = %v, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Provider string `json:"provider"`
		Models   []struct {
			ID  string          `json:"id"`
			Raw json.RawMessage `json:"raw"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Provider != "codex" || len(doc.Models) != 2 {
		t.Fatalf("snapshot = %s (%v)", raw, err)
	}
	if doc.Models[1].ID != "gpt-5.6-sol" || !json.Valid(doc.Models[1].Raw) || !strings.Contains(string(doc.Models[1].Raw), "GPT-5.6") {
		t.Fatalf("snapshot lost a raw entry: %s", raw)
	}
	if strings.Contains(string(raw), "access_token") || strings.Contains(string(raw), "refresh_token") {
		t.Fatal("snapshot carries credential material")
	}
	entries, _ := os.ReadDir(filepath.Dir(snapshot))
	if len(entries) != 1 {
		t.Fatalf("snapshot write left files behind: %v", entries)
	}

	// Next boot, against an upstream that cannot be read: the snapshot is
	// the stale last-good for the listing cache and for codex ownership.
	codexClient := codex.New(cfg.Providers.Codex, dir)
	second := New(Options{Config: mgr, Pool: pool.New(mgr, map[string]provider.Provider{"codex": codexClient}, logger), Providers: map[string]provider.Provider{"codex": codexClient}, Logger: logger})
	if last := second.modelsCache.lastGood("codex"); len(last) != 2 || last[0].ID != "gpt-5.5" {
		t.Fatalf("boot did not load the snapshot: %+v", last)
	}
	if _, fresh := second.modelsCache.get("codex", time.Now()); fresh {
		t.Fatal("a snapshot loaded at boot counts as fresh")
	}
	// The read's own time survives the restart for whoever reports age.
	if at := second.modelsCache.fetchedAt("codex"); at.Before(time.Now().Add(-time.Minute)) || at.After(time.Now()) {
		t.Fatalf("fetchedAt after boot = %v, want the original read time", at)
	}
	if at := second.modelsCache.fetchedAt("grok"); !at.IsZero() {
		t.Fatalf("fetchedAt for a provider never read = %v, want zero", at)
	}
	// The seed does not know gpt-5.5; the restored catalog does.
	if !codexClient.ServesModel("gpt-5.5") || codexClient.ServesModel("gpt-6.1-sol") {
		t.Fatalf("codex ownership after boot = seed, want the restored catalog")
	}

	// An unreadable snapshot is logged and skipped, never fatal.
	if err := os.WriteFile(filepath.Join(dir, "catalogs", "grok.json"), []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	third := &modelsCatalogCache{}
	third.enablePersistence(dir, slog.New(slog.NewTextHandler(logs, nil)))
	if len(third.lastGood("grok")) != 0 || len(third.lastGood("codex")) != 2 {
		t.Fatalf("load with a corrupt snapshot: grok=%+v codex=%+v", third.lastGood("grok"), third.lastGood("codex"))
	}
	if !strings.Contains(logs.String(), "model catalog snapshot unreadable") {
		t.Fatalf("corrupt snapshot not logged: %s", logs.String())
	}
}

// TestCatalogRemovalWakesRelaySync: a listing that drops a model is news
// for the OpenCode relay sync exactly like one that adds a model; an
// unchanged listing wakes nobody.
func TestCatalogRemovalWakesRelaySync(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	authPath := filepath.Join(dir, "a.json")
	if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = []config.Account{{ID: "a", Provider: "opencode-go", AuthFile: authPath}}
	cfg.T3.OpencodeConfig = filepath.Join(dir, "opencode.json")
	cfg.T3.OpencodeBlocks = map[string]string{"opencode-go": "relay"}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{"opencode-go": relayProvider{name: "opencode-go"}}
	s := New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs})
	drain := func() []string {
		var reasons []string
		for {
			select {
			case reason := <-s.opencodeWake:
				reasons = append(reasons, reason)
			default:
				return reasons
			}
		}
	}
	s.cacheProviderModels("opencode-go", []provider.Model{{ID: "first"}, {ID: "second"}})
	if reasons := drain(); len(reasons) != 1 {
		t.Fatalf("an addition woke the sync %d times, want 1", len(reasons))
	}
	// The same listing again is not news.
	s.cacheProviderModels("opencode-go", []provider.Model{{ID: "first"}, {ID: "second"}})
	if reasons := drain(); len(reasons) != 0 {
		t.Fatalf("an unchanged listing woke the sync: %v", reasons)
	}
	// A removal is.
	s.cacheProviderModels("opencode-go", []provider.Model{{ID: "second"}})
	if reasons := drain(); len(reasons) != 1 || reasons[0] != "provider catalog changed" {
		t.Fatalf("a removal did not wake the sync: %v", reasons)
	}
	// An empty read never replaces the last-good catalog.
	s.cacheProviderModels("opencode-go", nil)
	if reasons := drain(); len(reasons) != 0 || len(s.modelsCache.lastGood("opencode-go")) != 1 {
		t.Fatalf("an empty listing changed something: %v %+v", reasons, s.modelsCache.lastGood("opencode-go"))
	}
	// A provider with no relay block never wakes the file sync.
	s.cacheProviderModels("codex", []provider.Model{{ID: "gpt-5.5"}})
	if reasons := drain(); len(reasons) != 0 {
		t.Fatalf("a provider without a block woke the sync: %v", reasons)
	}
	// One fronted by a default block still does.
	s.cacheProviderModels("zai", []provider.Model{{ID: "glm-5.3"}})
	if reasons := drain(); len(reasons) != 1 {
		t.Fatalf("a default-fronted provider did not wake the sync: %v", reasons)
	}
}

// flakyCatalogProvider is a stand-in whose catalog read can be switched to
// failing while it keeps a last-good listing in the server cache.
type flakyCatalogProvider struct {
	relayProvider
	mu   sync.Mutex
	ids  []string
	down bool
}

func (p *flakyCatalogProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		return nil, &provider.StatusError{Code: http.StatusBadGateway, Body: `{"error":"catalog down"}`}
	}
	out := make([]provider.Model, 0, len(p.ids))
	for _, id := range p.ids {
		out = append(out, provider.Model{ID: id})
	}
	return out, nil
}

func (p *flakyCatalogProvider) setDown(down bool) {
	p.mu.Lock()
	p.down = down
	p.mu.Unlock()
}

// TestMergedListingAnnouncesLastGood: the merged listing answers a failed
// refresh the way the native one does, with the provider's last-good rows
// and the stale warning, and stops announcing once the read is live again.
func TestMergedListingAnnouncesLastGood(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	codexP := &flakyCatalogProvider{relayProvider: relayProvider{name: "codex"}, ids: []string{"gpt-5.5"}}
	goP := &flakyCatalogProvider{relayProvider: relayProvider{name: "opencode-go"}, ids: []string{"glm-5.3"}}
	provs := map[string]provider.Provider{"codex": codexP, "opencode-go": goP}
	for _, prov := range []string{"codex", "opencode-go"} {
		file := filepath.Join(dir, prov+".json")
		if err := os.WriteFile(file, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.Accounts = append(cfg.Accounts, config.Account{ID: prov + "-1", Provider: prov, AuthFile: file})
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs})
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "/v1/models", nil))
		return w
	}
	w := get()
	if w.Code != http.StatusOK || w.Header().Get("Warning") != "" || !strings.Contains(w.Body.String(), `"gpt-5.5"`) || !strings.Contains(w.Body.String(), `"glm-5.3"`) {
		t.Fatalf("live listing = %d warning=%q %s", w.Code, w.Header().Get("Warning"), w.Body.String())
	}

	// The relay's listing ages out of the cache and its next read fails:
	// its last-good rows are served and announced, codex's live ones are not.
	s.modelsCache.put("opencode-go", []provider.Model{{ID: "glm-5.3"}}, time.Now().Add(-2*modelsCatalogTTL))
	goP.setDown(true)
	w = get()
	if w.Code != http.StatusOK || w.Header().Get("Warning") != staleCatalogWarning {
		t.Fatalf("listing during the outage = %d warning=%q", w.Code, w.Header().Get("Warning"))
	}
	if body := w.Body.String(); !strings.Contains(body, `"glm-5.3"`) || !strings.Contains(body, `"gpt-5.5"`) {
		t.Fatalf("listing during the outage lost a provider: %s", body)
	}

	// Live again: nothing is announced.
	goP.setDown(false)
	w = get()
	if w.Code != http.StatusOK || w.Header().Get("Warning") != "" || !strings.Contains(w.Body.String(), `"glm-5.3"`) {
		t.Fatalf("listing after recovery = %d warning=%q %s", w.Code, w.Header().Get("Warning"), w.Body.String())
	}
}

// TestParseRequestModel reads the request's model through the shared
// selector grammar: a known provider qualifies, an unknown first segment
// belongs to the id, the explicit global form names a bare id.
func TestParseRequestModel(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	for _, tc := range []struct {
		raw, id, provider string
		wantErr           bool
	}{
		{raw: "", id: "", provider: ""},
		{raw: "gpt-5.5", id: "gpt-5.5", provider: ""},
		{raw: "codex/gpt-5.5", id: "gpt-5.5", provider: "codex"},
		{raw: "opencode-go/glm-5.3", id: "glm-5.3", provider: "opencode-go"},
		{raw: "zai-org/GLM-5.3-Flash", id: "zai-org/GLM-5.3-Flash", provider: ""},
		// tinygrad stays a known qualifier (the legacy identity) even before
		// it is configured: the named provider decides, not the catalogs.
		{raw: "tinygrad/zai-org/GLM-5.3-Flash", id: "zai-org/GLM-5.3-Flash", provider: "tinygrad"},
		{raw: "*/gpt-5.5", id: "gpt-5.5", provider: ""},
		{raw: " gpt-5.5 ", id: "gpt-5.5", provider: ""},
		{raw: "codex/", wantErr: true},
		{raw: "codex//x", wantErr: true},
		{raw: "/x", wantErr: true},
	} {
		asked, err := s.parseRequestModel(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q parsed as %+v, want an error", tc.raw, asked)
			}
			continue
		}
		if err != nil || asked.raw != tc.raw || asked.id != tc.id || asked.provider != tc.provider {
			t.Errorf("%q = %+v, %v; want id %q provider %q", tc.raw, asked, err, tc.id, tc.provider)
		}
	}
}

// TestRewriteModelField replaces only the top-level model value: member
// order, spacing, escapes, nested "model" members and every other byte
// stay as the client wrote them.
func TestRewriteModelField(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"compact", `{"model":"zai/glm-4.5","messages":[]}`, `{"model":"glm-4.5","messages":[]}`},
		{"spaced", `{ "stream":true , "model" : "zai/glm-4.5" , "x":1 }`, `{ "stream":true , "model" : "glm-4.5" , "x":1 }`},
		{"not first", `{"a":{"model":"zai/glm-4.5","deep":[{"model":"zai/glm-4.5"}]},"model":"zai/glm-4.5","b":"zai/glm-4.5"}`,
			`{"a":{"model":"zai/glm-4.5","deep":[{"model":"zai/glm-4.5"}]},"model":"glm-4.5","b":"zai/glm-4.5"}`},
		{"escaped key", `{"\u006dodel":"zai/glm-4.5"}`, `{"\u006dodel":"glm-4.5"}`},
		{"escaped value", `{"model":"zai/glm\u002d4.5"}`, `{"model":"glm-4.5"` + `}`},
		{"padded value", `{"model":  "zai/glm-4.5"}`, `{"model":  "glm-4.5"` + `}`},
		{"escaped braces in strings", `{"model":"zai/glm-4.5","s":"}\",: { [","n":-1.5e3}`, `{"model":"glm-4.5","s":"}\",: { [","n":-1.5e3}`},
		{"duplicate keys", `{"model":"zai/glm-4.5","model":"zai/glm-4.5"}`, `{"model":"glm-4.5","model":"glm-4.5"` + `}`},
		{"newline whitespace", "{\n	\"model\" : \"zai/glm-4.5\"\n}", "{\n	\"model\" : \"glm-4.5\"\n}"},
		// Pretty-printed clients put spaces inside nested values too; the
		// walker must step over them, not read them as a malformed scalar.
		{"spaced nested array", `{"model": "zai/glm-4.5", "messages": [{"role": "user", "content": "hi, there"}, {"role": "assistant", "content": [{"type": "text", "text": "x"}]}], "n": 1}`,
			`{"model": "glm-4.5", "messages": [{"role": "user", "content": "hi, there"}, {"role": "assistant", "content": [{"type": "text", "text": "x"}]}], "n": 1}`},
		{"spaced nested object", "{\n  \"input\": \"hi\",\n  \"model\": \"zai/glm-4.5\",\n  \"metadata\": { \"a\": [ 1, 2 ], \"b\": { \"c\": null } }\n}", "{\n  \"input\": \"hi\",\n  \"model\": \"glm-4.5\",\n  \"metadata\": { \"a\": [ 1, 2 ], \"b\": { \"c\": null } }\n}"},
	} {
		got, err := rewriteModelField([]byte(tc.body), "glm-4.5")
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	// A non-string model has nothing to rewrite and stays as written.
	if got, err := rewriteModelField([]byte(`{"model":1}`), "x"); err != nil || string(got) != `{"model":1}` {
		t.Fatalf("non-string model = %q, %v", got, err)
	}
	// A body that is not a complete JSON object is an error, never a
	// silently mis-rewritten request.
	for _, body := range []string{`[{"model":"x"}]`, `{"model":"a"`, ``, `{"model`} {
		if _, err := rewriteModelField([]byte(body), "x"); err == nil {
			t.Errorf("%q rewritten without error", body)
		}
	}
	// A model id that needs escaping is quoted as JSON, never spliced raw.
	got, err := rewriteModelField([]byte(`{"model":"a/b\"c"}`), "b\"c")
	if err != nil || string(got) != `{"model":"b\"c"}` {
		t.Fatalf("escaping id = %q, %v", got, err)
	}
}

// TestRoutingReadsCachedListings: a routing decision rides the shared
// cache. The first request lists a provider in line (nothing else can
// route for it); the next ones cost no catalog read, and once the listing
// ages out the request still routes on the last-good catalog without
// waiting for the refresh, which lands in the background.
func TestRoutingReadsCachedListings(t *testing.T) {
	codexP := &countingCatalogProvider{relayProvider: relayProvider{name: "codex", exec: func(provider.Account, *provider.Request) (*provider.Response, error) {
		return &provider.Response{StatusCode: 200, ContentType: "application/json",
			Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
	}}, ids: []string{"gpt-5.5"}}
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	authPath := filepath.Join(dir, "codex-a.json")
	if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = []config.Account{{ID: "codex-a", Provider: "codex", AuthFile: authPath}}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{"codex": codexP}
	sink := usage.NewMemorySink(10)
	s := New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs, Usage: sink,
		CodexServesModel: func(string) bool { return false }})
	chat := func(model string) int {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`)))
		return w.Code
	}
	if chat("gpt-5.5") != 200 {
		t.Fatal("first request failed")
	}
	if reads := codexP.reads(); reads != 1 {
		t.Fatalf("catalog reads after the first request = %d, want 1", reads)
	}
	for i := 0; i < 5; i++ {
		if chat("gpt-5.5") != 200 {
			t.Fatal("cached request failed")
		}
	}
	if reads := codexP.reads(); reads != 1 {
		t.Fatalf("a request inside the TTL read the catalog: %d reads", reads)
	}
	// An unknown id is refused on the fresh listing, still without a read.
	if chat("mystery-9") != 404 || codexP.reads() != 1 {
		t.Fatalf("unknown id inside the TTL: reads=%d", codexP.reads())
	}

	// The listing ages out and the upstream is slow: the request must
	// answer on last-good without waiting for the read it triggers.
	s.modelsCache.put("codex", []provider.Model{{ID: "gpt-5.5"}}, time.Now().Add(-2*modelsCatalogTTL))
	codexP.setIDs("gpt-5.5", "gpt-5.6")
	release := codexP.hold()
	done := make(chan int, 1)
	go func() { done <- chat("gpt-5.5") }()
	select {
	case code := <-done:
		if code != 200 {
			t.Fatalf("stale routing = %d, want 200 on the last-good catalog", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request waited on the catalog refresh")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for codexP.reads() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reads := codexP.reads(); reads != 2 {
		t.Fatalf("background refresh never ran: reads=%d", reads)
	}
	// The refreshed listing is what the next request routes on.
	if chat("gpt-5.6") != 200 {
		t.Fatal("request after the refresh did not route on the new listing")
	}
	if events := sink.Snapshot(); events[len(events)-1].Provider != "codex" || events[len(events)-1].Model != "gpt-5.6" {
		t.Fatalf("request after the refresh = %+v", events[len(events)-1])
	}
}

// countingCatalogProvider lists a switchable catalog, counts reads and
// can hold them on a gate.
type countingCatalogProvider struct {
	relayProvider
	mu    sync.Mutex
	ids   []string
	count int
	gate  chan struct{}
}

func (p *countingCatalogProvider) Models(ctx context.Context, _ provider.Account) ([]provider.Model, error) {
	p.mu.Lock()
	ids, gate := p.ids, p.gate
	p.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count++
	out := make([]provider.Model, 0, len(ids))
	for _, id := range ids {
		out = append(out, provider.Model{ID: id})
	}
	return out, nil
}

// hold makes the next catalog reads wait until the returned gate closes.
func (p *countingCatalogProvider) hold() chan struct{} {
	gate := make(chan struct{})
	p.mu.Lock()
	p.gate = gate
	p.mu.Unlock()
	return gate
}

func (p *countingCatalogProvider) setIDs(ids ...string) {
	p.mu.Lock()
	p.ids = ids
	p.mu.Unlock()
}

// reads is how many catalog reads the provider has served.
func (p *countingCatalogProvider) reads() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count
}
