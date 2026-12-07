package server_test

import (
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

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

// M17 routing: the pool is model-blind, so the server scopes /v1 face
// requests by provider. glm-5.3 (opencode-go only) must route to the
// opencode-go gateway; gpt-6.1-sol (served by BOTH codex and the
// gateway) must stay on codex; unknown models stay unscoped.

const goChatSSE = "data: " + `{"id":"c1","object":"chat.completion.chunk","model":"glm-5.3","choices":[{"index":0,"delta":{"role":"assistant","content":"Hola."},"finish_reason":null}]}` + "\n\n" +
	"data: " + `{"id":"c1","object":"chat.completion.chunk","model":"glm-5.3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}` + "\n\n" +
	"data: [DONE]\n\n"

// The fake gateway's catalog: glm-5.3 + claude-opus-5-5 are opencode-go
// only; gpt-6.1-sol exists on both (must stay codex); gpt-5.5 collides
// with the codex listing (dedupe must credit codex).
const goCatalog = `{"object":"list","data":[{"id":"glm-5.3"},{"id":"claude-opus-5-5"},{"id":"gpt-6.1-sol"},{"id":"gpt-5.5"}]}`

// fakeGoGateway is the opencode-go upstream: public /models, recorded
// /chat/completions.
type fakeGoGateway struct {
	srv      *httptest.Server
	mu       sync.Mutex
	attempts int
	catalogs int
	auth     string
	session  string
	seenBody string
}

func newFakeGoGateway(t *testing.T) *fakeGoGateway {
	t.Helper()
	f := &fakeGoGateway{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.catalogs++
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(goCatalog))
	})
	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(goChatSSE))
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.attempts++
		f.auth = r.Header.Get("Authorization")
		f.session = r.Header.Get("x-opencode-session")
		f.seenBody = string(body)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(goChatSSE))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

type routingHarness struct {
	srv   *httptest.Server
	codex *fakeUpstream
	goAPI *fakeGoGateway
	pool  *pool.Pool
	sink  *usage.MemorySink
}

// newRoutingHarness builds the two-provider fleet: codex account "a"
// (label sorts first, so unscoped fill-first picks it) plus an enabled
// opencode-go account, with the ownership hooks wired like serve.go does.
func newRoutingHarness(t *testing.T, mutate func(*config.Config)) *routingHarness {
	t.Helper()
	codexAPI := newFakeUpstream(t)
	goAPI := newFakeGoGateway(t)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{
		{ID: "a", Provider: "codex", Label: "a-codex", AuthFile: filepath.Join(dataDir, "codex-a.json")},
		{ID: "opencode-go", Provider: "opencode-go", Label: "z-go", AuthFile: filepath.Join(dataDir, "opencode-go.json")},
	}
	cfg.Providers.Codex.BaseURL = codexAPI.srv.URL
	cfg.Providers.Codex.AuthBaseURL = codexAPI.srv.URL
	cfg.Providers.OpencodeGo.BaseURL = goAPI.srv.URL
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range cfg.Accounts {
		acct := cfg.Accounts[i]
		if acct.Provider != "codex" {
			continue
		}
		if err := codex.SaveToken(acct.AuthFile, &codex.Token{
			AccessToken:  "tok-" + acct.ID,
			RefreshToken: "refresh-" + acct.ID,
			AccountID:    "acct_" + acct.ID,
			Email:        acct.ID + "@hangar.dev",
			ExpiresAt:    time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := opencodego.SaveAuth(cfg.Accounts[1].AuthFile, &opencodego.Auth{
		Type: "opencode-go", APIKey: "oc_sk_test", Label: "z-go", Created: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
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
	goClient := opencodego.New(cfg.Providers.OpencodeGo, cfg.DataDir)
	providers := map[string]provider.Provider{
		"codex":       codexClient,
		"opencode-go": goClient,
	}
	p := pool.New(mgr, providers, logger)
	sink := usage.NewMemorySink(100)
	s := server.New(server.Options{
		Config:                mgr,
		Pool:                  p,
		Providers:             providers,
		Version:               "test-m17",
		Logger:                logger,
		Usage:                 usage.Sink(sink),
		CodexServesModel:      codexClient.ServesModel,
		OpencodeGoServesModel: goClient.ServesModel,
	})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &routingHarness{srv: hs, codex: codexAPI, goAPI: goAPI, pool: p, sink: sink}
}

// post returns status, body and the recorded provider of one
// proxied request.
func (h *routingHarness) post(t *testing.T, path, body string) (int, string, string) {
	t.Helper()
	resp, err := http.Post(h.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	events := h.sink.Snapshot()
	upstream := ""
	if len(events) > 0 {
		upstream = events[len(events)-1].Provider
	}
	return resp.StatusCode, string(buf), upstream
}

func TestChatOpencodeGoOwnedModelScopesThere(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`)
	if code != 200 || !strings.Contains(body, "Hola.") {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go", upstream)
	}
	h.goAPI.mu.Lock()
	auth, session := h.goAPI.auth, h.goAPI.session
	h.goAPI.mu.Unlock()
	if auth != "Bearer oc_sk_test" {
		t.Errorf("gateway auth = %q", auth)
	}
	if len(session) != 36 {
		t.Errorf("x-opencode-session = %q, want a UUID v4", session)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Errorf("codex attempts = %d, want 0", got)
	}
	// Usage row is provider-tagged for the opencode-go account.
	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].Provider != "opencode-go" || events[0].AccountID != "opencode-go" {
		t.Errorf("usage events = %+v", events)
	}
}

func TestChatModelServedByBothStaysCodex(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, _, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"gpt-6.1-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 {
		t.Fatal("request failed")
	}
	if upstream != "codex" {
		t.Fatalf("recorded provider = %q, want codex (model exists on both)", upstream)
	}
	h.goAPI.mu.Lock()
	attempts := h.goAPI.attempts
	h.goAPI.mu.Unlock()
	if attempts != 0 {
		t.Errorf("gateway attempts = %d, want 0", attempts)
	}
}

func TestResponsesFaceRoutesToNativeOwner(t *testing.T) {
	h := newRoutingHarness(t, nil)
	// A gateway-only model uses its native Responses endpoint.
	code, body, upstream := h.post(t, "/v1/responses",
		`{"model":"glm-5.3","stream":true,"input":"hello"}`)
	if code != 200 {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go", upstream)
	}

	// And the classic dual-owned slug behaves exactly as before.
	code, _, upstream = h.post(t, "/v1/responses",
		`{"model":"gpt-6.1-sol","stream":true,"input":"hello"}`)
	if code != 200 || upstream != "codex" {
		t.Fatalf("gpt-6.1-sol over responses: code=%d upstream=%q", code, upstream)
	}
}

func TestUnknownModelKeepsUnscopedBehavior(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"mystery-9","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	if code != 200 {
		t.Fatalf("code=%d body=%s", code, body)
	}
	// Unscoped fill-first: first account in label order (codex).
	if upstream != "codex" {
		t.Fatalf("recorded provider = %q, want codex (unscoped)", upstream)
	}
}

func TestDisabledGatewayAccountIsNotProbed(t *testing.T) {
	// With no eligible opencode-go account the gateway must not be asked
	// for its catalog, so its listing cannot claim the model. The id stays
	// unclaimed and the built-in unscoped fallback takes it.
	h := newRoutingHarness(t, func(c *config.Config) {
		off := false
		c.Accounts[1].Enabled = &off
	})
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`)
	if code != 200 {
		t.Fatalf("code=%d body=%s, want the unscoped fallback", code, body)
	}
	if upstream != "codex" {
		t.Fatalf("recorded provider = %q, want codex", upstream)
	}
	h.goAPI.mu.Lock()
	catalogs, attempts := h.goAPI.catalogs, h.goAPI.attempts
	h.goAPI.mu.Unlock()
	if catalogs != 0 || attempts != 0 {
		t.Fatalf("gateway catalogs=%d attempts=%d, want 0/0", catalogs, attempts)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 1 {
		t.Fatalf("codex attempts = %d, want 1", got)
	}
}

// TestScopedDuplicateBuiltinsExecuteOnTheScopedAccount: two built-in
// accounts of one provider are duplicate claims. A consumer key scoped to
// the second must execute there and never touch the first.
func TestScopedDuplicateBuiltinsExecuteOnTheScopedAccount(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "b",
			Provider: "codex",
			Label:    "a-codex-2",
			AuthFile: filepath.Join(c.DataDir, "codex-b.json"),
		})
		c.APIKeys = []config.APIKey{{
			Name:     "b-only",
			KeyHash:  auth.HashKey("hk-b"),
			Accounts: []string{"b"},
		}}
	})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer hk-b")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scoped chat = %d %s", resp.StatusCode, buf)
	}
	if got := h.codex.attemptsFor("tok-b"); got != 1 {
		t.Fatalf("scoped account attempts = %d, want 1", got)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("sibling account attempts = %d, want 0", got)
	}
}

func TestKeyScopeExcludingProviderUsesNativeError(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{
			Name:     "codex-only",
			KeyHash:  auth.HashKey("hk-codex"),
			Accounts: []string{"a"},
		}}
	})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`))
	req.Header.Set("Authorization", "Bearer hk-codex")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("code=%d body=%s, want native 400", resp.StatusCode, buf)
	}
	if !strings.Contains(string(buf), "model_not_found") {
		t.Errorf("body should name the scope problem: %s", buf)
	}
}

func TestModelsMergedAcrossProviders(t *testing.T) {
	h := newRoutingHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Slug    string `json:"slug"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Object != "list" {
		t.Fatalf("object = %q", out.Object)
	}
	byID := map[string]string{}
	for _, m := range out.Data {
		if m.ID == "" {
			m.ID = m.Slug
		}
		if _, dup := byID[m.ID]; dup {
			t.Errorf("duplicate id %q in merged listing", m.ID)
		}
		byID[m.ID] = m.OwnedBy
	}
	if byID["glm-5.3"] != "" {
		t.Errorf("glm-5.3 owned_by = %q", byID["glm-5.3"])
	}
	if byID["claude-opus-5-5"] != "" {
		t.Errorf("claude-opus-5-5 owned_by = %q", byID["claude-opus-5-5"])
	}
	if byID["gpt-5.5"] != "" {
		t.Errorf("collision gpt-5.5 owned_by = %q, want hangar/codex", byID["gpt-5.5"])
	}
	if _, ok := byID["gpt-6.1-sol"]; !ok {
		// codex's live listing (fake: gpt-5.5 only) ∪ gateway listing —
		// the gateway contributes it.
		t.Errorf("gpt-6.1-sol missing from merged listing: %v", byID)
	}
}

func TestModelsKeyScopeRestrictsProviders(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{
			Name:     "codex-only",
			KeyHash:  auth.HashKey("hk-codex"),
			Accounts: []string{"a"},
		}}
	})
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer hk-codex")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Models) != 1 || out.Models[0].Slug != "gpt-5.5" {
		t.Fatalf("scoped native listing = %+v", out)
	}

}

func TestModelsCodexShapeStaysCodexOnly(t *testing.T) {
	h := newRoutingHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/models?client_version=0.159.0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var codexShape struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&codexShape); err != nil {
		t.Fatal(err)
	}
	if len(codexShape.Models) != 1 || codexShape.Models[0].Slug != "gpt-5.5" {
		t.Errorf("codex shape = %+v, want exactly the codex listing", codexShape.Models)
	}
}
