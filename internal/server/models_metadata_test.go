package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

func TestCatalogDetailsProjectSuppliedFactsOnly(t *testing.T) {
	tests := []struct {
		name, raw string
		want      modelDetails
	}{
		{"codex catalog", `{"display_name":"Coding model","context_window":500000,"supported_reasoning_levels":[{"effort":"low"},{"effort":"max"},{"effort":"max"},{"effort":""}],"secret":"never exposed"}`, modelDetails{DisplayName: "Coding model", ContextWindow: 500000, ReasoningLevels: []string{"low", "max"}}},
		{"claude fallback", `{"display_name":"Writing model","context_window":200000}`, modelDetails{DisplayName: "Writing model", ContextWindow: 200000}},
		{"name is the display name fallback", `{"name":"Fallback name","price":5}`, modelDetails{DisplayName: "Fallback name"}},
		{"display_name wins over name", `{"display_name":"Coding","name":"coding-model"}`, modelDetails{DisplayName: "Coding"}},
		{"unknown facts", `{"owned_by":"x","context_window":-1}`, modelDetails{}},
		{"invalid source", `{`, modelDetails{}},
		// The OpenAI-compatible dialect: name, capabilities.reasoning.effort
		// and limit.context, as the opencode-go gateway publishes them.
		{"opencode-go entry", hy4FlashRaw, modelDetails{DisplayName: "Hy4.1 flash", ContextWindow: 1048576, ReasoningLevels: []string{"low", "high", "max"}}},
		{"capabilities efforts deduplicated", `{"name":"N","capabilities":{"reasoning":{"supported":true,"effort":["high","low","high",""]}}}`, modelDetails{DisplayName: "N", ReasoningLevels: []string{"high", "low"}}},
		{"explicitly unsupported wins over a leftover effort list", `{"name":"N","capabilities":{"reasoning":{"supported":false,"effort":["high"]}}}`, modelDetails{DisplayName: "N"}},
		{"codex levels win over capabilities", `{"display_name":"C","supported_reasoning_levels":[{"effort":"low"}],"capabilities":{"reasoning":{"effort":["max"]}}}`, modelDetails{DisplayName: "C", ReasoningLevels: []string{"low"}}},
		{"limit.context is the window", `{"name":"L","limit":{"context":262144,"output":8192}}`, modelDetails{DisplayName: "L", ContextWindow: 262144}},
		// The OpenRouter-style dialect (Neon AI Gateway): efforts under
		// reasoning.supported_efforts and reasoning_options, no capabilities.
		{"neon entry", neonFlashRaw, modelDetails{DisplayName: "DeepSeek V4.1 Flash (1017)", ContextWindow: 1048576, ReasoningLevels: []string{"low", "high", "xhigh", "max"}}},
		{"reasoning_options only", `{"name":"O","reasoning_options":[{"type":"toggle"},{"type":"effort","values":["high","max","high"]}]}`, modelDetails{DisplayName: "O", ReasoningLevels: []string{"high", "max"}}},
		{"capabilities effort wins over supported_efforts", `{"name":"M","capabilities":{"reasoning":{"supported":true,"effort":["low"]}},"reasoning":{"supported_efforts":["max"]}}`, modelDetails{DisplayName: "M", ReasoningLevels: []string{"low"}}},
		{"toggle alone states no level", `{"name":"T","reasoning_options":[{"type":"toggle"}]}`, modelDetails{DisplayName: "T"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := detailsFromCatalog(json.RawMessage(tt.raw), false)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("details = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCatalogDetailsGateResponsesCapabilities(t *testing.T) {
	raw := json.RawMessage(`{"display_name":"Legacy","context_window":100000,"supported_reasoning_levels":[{"effort":"high"}],"capabilities":{"reasoning":{"effort":["low"]}}}`)
	got := detailsFromCatalog(raw, true)
	if !reflect.DeepEqual(got, modelDetails{DisplayName: "Legacy", ContextWindow: 100000}) {
		t.Fatalf("gated details = %+v, want no reasoning levels", got)
	}
}

// TestCatalogKind pins the one line every picker surface draws: an entry
// with no type is a chat model; a named non-chat type is itself; anything
// else (empty, null, unknown, non-string) is "other" and never pickable.
func TestCatalogKind(t *testing.T) {
	for raw, want := range map[string]string{
		``:                                  modelKindChat,
		`{"id":"glm-5.4","object":"model"}`: modelKindChat,
		`{"type":"chat"}`:                   modelKindChat,
		`{"type":"embedding"}`:              modelKindEmbedding,
		`{"type":"decision"}`:               modelKindDecision,
		`{"type":"moderation"}`:             modelKindOther,
		`{"type":""}`:                       modelKindOther,
		`{"type":null}`:                     modelKindOther,
		`{"type":7}`:                        modelKindOther,
		// OpenAI-standard catalogs type every entry "model" and say what it
		// is under model_type (Neon AI Gateway, OpenRouter).
		`{"type":"model"}`:                              modelKindChat,
		`{"type":"model","model_type":"language"}`:      modelKindChat,
		`{"type":"model","model_type":"embedding"}`:     modelKindEmbedding,
		`{"type":"model","model_type":"decision"}`:      modelKindDecision,
		`{"type":"model","model_type":"moderation"}`:    modelKindOther,
		`{"type":"model","model_type":""}`:              modelKindChat,
		`{"type":"model","model_type":null}`:            modelKindChat,
		`{"type":"model","model_type":7}`:               modelKindOther,
		`{"type":"moderation","model_type":"language"}`: modelKindOther,
		`not json`: modelKindChat,
	} {
		if got := catalogKind(json.RawMessage(raw)); got != want {
			t.Errorf("catalogKind(%s) = %q, want %q", raw, got, want)
		}
	}
	// The relay sync drops exactly the rows that are not chat.
	for _, raw := range []string{`{"type":""}`, `{"type":null}`} {
		if _, ok := deriveOpencodeModel(provider.Model{ID: "x", Raw: json.RawMessage(raw)}, false, false); ok {
			t.Errorf("a %s row reached the relay sync", raw)
		}
	}
}

func TestAdminCatalogFactsKeepProviderOwnership(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	if _, err := s.cfg.Edit(func(c *config.Config) { c.Models = &config.Models{Hidden: []string{"codex/shared"}} }); err != nil {
		t.Fatal(err)
	}
	listings := []providerListing{
		{provider: "codex", models: []provider.Model{{ID: "shared", Raw: json.RawMessage(`{"display_name":"Coding","context_window":500000}`)}}},
		{provider: "claude", models: []provider.Model{{ID: "shared", Raw: json.RawMessage(`{"display_name":"Writing","context_window":200000}`)}}},
	}
	got := s.modelsState(listings)
	if got.Models[0].Visible || !got.Models[1].Visible {
		t.Fatalf("provider visibility changed: %+v", got.Models)
	}
	if got.Models[0].DisplayName != "Coding" || got.Models[1].ContextWindow != 200000 {
		t.Fatalf("provider facts crossed rows: %+v", got.Models)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"display_name":"Coding"`) {
		t.Fatalf("admin facts missing: %s", encoded)
	}
}

// TestResponsesChatPassthruFromConfig pins the CP-08 gate trigger: only a
// definition that serves Responses through the legacy chat translation (the
// tinygrad compatibility identity) suppresses advertised capabilities.
func TestResponsesChatPassthruFromConfig(t *testing.T) {
	s := t3TestServer(t, `
custom_providers:
  tinygrad:
    base_url: https://acme.test/v1
    responses_compat: chat-passthrough
`)
	if !responsesChatPassthru(s.cfg.Current(), "tinygrad") {
		t.Error("tinygrad passthrough definition did not gate capabilities")
	}
	if responsesChatPassthru(s.cfg.Current(), "codex") {
		t.Error("built-in provider was gated as passthrough")
	}
	if responsesChatPassthru(nil, "tinygrad") {
		t.Error("nil config must not gate")
	}
}

// TestModelVisibilityFromConfigSelectors pins the shared grammar the admin
// list, the panel rows and both syncs read: a known first segment qualifies
// one provider, "*/model" forces a global id, an unknown first segment is
// part of a bare id, and the same id on two providers is independent.
func TestModelVisibilityFromConfigSelectors(t *testing.T) {
	s := t3TestServer(t, `
models:
  hidden:
    - codex/gpt-5.5
    - "*/codex/alias-id"
    - anthropic/claude-4
`)
	cfg := s.cfg.Current()
	vis := modelVisibilityFromConfig(cfg)

	if !vis.rowHidden("codex", "gpt-5.5") {
		t.Error("direct qualifier did not hide codex's row")
	}
	if vis.rowHidden("opencode-go", "gpt-5.5") {
		t.Error("direct qualifier leaked to another provider's same id")
	}
	// The forced-global form hides an id whose first segment is a provider.
	if !vis.rowHidden("opencode-go", "codex/alias-id") {
		t.Error("*/ selector did not hide the id globally")
	}
	// An unknown first segment is part of a bare id, hidden everywhere.
	if !vis.rowHidden("codex", "anthropic/claude-4") || !vis.rowHidden("claude", "anthropic/claude-4") {
		t.Error("bare slashed id was not treated globally")
	}
}

type catalogFactsProvider struct{ relayProvider }

func (p catalogFactsProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return []provider.Model{{ID: "sample", Raw: json.RawMessage(`{"slug":"sample","display_name":"Catalog name","context_window":200000,"supported_reasoning_levels":[{"effort":"high"}]}`)}}, nil
}
func TestProviderCatalogPreservesFactsOnWire(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	s.providers["codex"] = catalogFactsProvider{relayProvider{name: "codex"}}
	s.pool = pool.New(s.cfg, s.providers, nil)
	listings := s.fetchProviderModels(context.Background(), nil)
	state := s.modelsState(listings)
	if len(state.Models) != 1 || state.Models[0].DisplayName != "Catalog name" || state.Models[0].ContextWindow != 200000 || !reflect.DeepEqual(state.Models[0].ReasoningLevels, []string{"high"}) {
		t.Fatalf("catalog facts lost: %+v", state)
	}
	w := httptest.NewRecorder()
	s.handleModels(w, httptest.NewRequest("GET", "/v1/models", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "context_window") || !strings.Contains(w.Body.String(), "display_name") || !strings.Contains(w.Body.String(), `"slug":"sample"`) {
		t.Fatalf("wire listing changed: %d %s", w.Code, w.Body.String())
	}
}

// ---- the admin projection: rows, provider states, hidden split ----

// hy4FlashRaw mirrors the opencode-go gateway's recorded catalog entry for
// hy4-flash: the OpenAI-compatible dialect, with the picker name under
// `name`, the efforts under capabilities and the window under limit.
const hy4FlashRaw = `{"id":"hy4-flash","object":"model","created":1794365647,"owned_by":"opencode","name":"Hy4.1 flash","canonical_id":"hy/hy4-flash","type":"chat","capabilities":{"tools":{"supported":true},"reasoning":{"supported":true,"effort":["low","high","max"]},"structured_output":true,"temperature":true},"limit":{"context":1048576,"output":131072},"cost":{"text":{"input":{"price":0.2,"cache":{"read":0.004}},"output":{"price":0.8}}}}`

// catalogScript is a provider whose listing a test controls.
type catalogScript struct {
	relayProvider
	mu     sync.Mutex
	models []provider.Model
	fails  bool
	stale  bool
	hits   int
}

func (p *catalogScript) set(models []provider.Model, fails, stale bool) {
	p.mu.Lock()
	p.models, p.fails, p.stale = models, fails, stale
	p.mu.Unlock()
}

func (p *catalogScript) hitCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits
}

func (p *catalogScript) listing() ([]provider.Model, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hits++
	if p.fails {
		return nil, false, errors.New("catalog unreachable for test")
	}
	return p.models, !p.stale, nil
}

func (p *catalogScript) Models(context.Context, provider.Account) ([]provider.Model, error) {
	models, _, err := p.listing()
	return models, err
}

func (p *catalogScript) ModelsWithFreshness(context.Context, provider.Account) ([]provider.Model, bool, error) {
	return p.listing()
}

// newAdminHarness wires scripted providers behind a Server and an admin
// mux with the gateway trust guard, built the way registerAdminRoutes
// builds the model routes.
func newAdminHarness(t *testing.T, mutate func(*config.Config), names ...string) (*Server, http.Handler, map[string]*catalogScript) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.Admin.AuthMode = config.AuthModeGateway
	cfg.Admin.GatewaySecret = gatewayTestSecret
	for _, name := range names {
		file := filepath.Join(dir, name+".json")
		if err := os.WriteFile(file, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.Accounts = append(cfg.Accounts, config.Account{ID: name + "-a", Provider: name, AuthFile: file})
	}
	if mutate != nil {
		mutate(cfg)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{}
	scripts := map[string]*catalogScript{}
	for _, name := range names {
		scripts[name] = &catalogScript{relayProvider: relayProvider{name: name}}
		provs[name] = scripts[name]
	}
	s := New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return s, adminMux(s), scripts
}

// adminMux mounts the model routes behind the gateway trust guard, the way
// registerAdminRoutes mounts them.
func adminMux(s *Server) *http.ServeMux {
	guard := auth.AdminAuth(s.cfg, s.sessions)
	mux := http.NewServeMux()
	mux.Handle("GET /api/admin/models", guard(http.HandlerFunc(s.handleAdminModels)))
	mux.Handle("PUT /api/admin/models/visibility", guard(http.HandlerFunc(s.handleAdminModelsVisibility)))
	mux.Handle("DELETE /api/admin/models/relay-strays", guard(http.HandlerFunc(s.handleAdminModelsRelayStrays)))
	return mux
}

// doAdmin issues an admin request with the gateway trust header.
func doAdmin(t *testing.T, h http.Handler, trust, method, path, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if trust != "" {
		req.Header.Set(auth.TrustHeader, trust)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

const gatewayTestSecret = "trusty-secret-0123456789"

// adminReply decodes GET /api/admin/models with every field the panel reads.
type adminReply struct {
	Models []struct {
		DisplayName     string   `json:"display_name"`
		ContextWindow   int64    `json:"context_window"`
		ReasoningLevels []string `json:"reasoning_levels"`
		Provider        string   `json:"provider"`
		ID              string   `json:"id"`
		Visible         bool     `json:"visible"`
		Kind            string   `json:"kind"`
		Pickable        bool     `json:"pickable"`
		Relay           string   `json:"relay"`
		CatalogStale    bool     `json:"catalog_stale"`
	} `json:"models"`
	Providers []struct {
		Provider   string     `json:"provider"`
		State      string     `json:"state"`
		FetchedAt  *time.Time `json:"fetched_at"`
		AgeSeconds *int64     `json:"age_s"`
		ModelCount int        `json:"model_count"`
		Error      string     `json:"error"`
	} `json:"providers"`
	UnknownHidden    []string            `json:"unknown_hidden"`
	UnverifiedHidden []string            `json:"unverified_hidden"`
	RelayStrays      map[string][]string `json:"relay_strays"`
	Pickers          struct {
		ManagedBlocks       []string       `json:"managed_blocks"`
		Passthrough         []string       `json:"passthrough"`
		PassthroughImplicit []string       `json:"passthrough_implicit"`
		UnmanagedHidden     map[string]int `json:"unmanaged_hidden"`
	} `json:"pickers"`
	Sync struct {
		Blocks map[string]struct {
			Status      string     `json:"status"`
			Cause       string     `json:"cause"`
			LastAttempt *time.Time `json:"last_attempt"`
			LastWrite   *time.Time `json:"last_write"`
		} `json:"blocks"`
		T3 struct {
			PrefsWrittenAt *time.Time `json:"prefs_written_at"`
			CacheCheckedAt *time.Time `json:"cache_checked_at"`
		} `json:"t3"`
	} `json:"sync"`
	ConfigRev string `json:"config_rev"`
}

func getAdminModels(t *testing.T, h http.Handler) adminReply {
	t.Helper()
	code, body := doAdmin(t, h, gatewayTestSecret, http.MethodGet, "/api/admin/models", "")
	var reply adminReply
	if code != http.StatusOK || json.Unmarshal([]byte(body), &reply) != nil {
		t.Fatalf("GET /api/admin/models = %d %s", code, body)
	}
	return reply
}

func (r adminReply) row(t *testing.T, provider, id string) int {
	t.Helper()
	for i, m := range r.Models {
		if m.Provider == provider && m.ID == id {
			return i
		}
	}
	t.Fatalf("row %s/%s missing from %+v", provider, id, r.Models)
	return 0
}

// TestAdminModelsRowsKindPickableRelay pins C1 on the real hy4-flash entry
// and its neighbours: the picker name, the efforts and limit.context reach
// the row; kind comes from the catalog type; pickable needs a chat row
// under a fronted provider; relay says where the row stands in its block.
func TestAdminModelsRowsKindPickableRelay(t *testing.T) {
	opencode := filepath.Join(t.TempDir(), "opencode.jsonc")
	if err := os.WriteFile(opencode, []byte(`{"provider":{"opencode-go-relay":{"models":{"hy4-flash":{"name":"Hy4.1 flash"}}},"zai-coding-plan":{"models":{"glm-5.4":{}}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	newEnv := func(t *testing.T, attempted bool) (*Server, http.Handler, map[string]*catalogScript) {
		t.Helper()
		s, h, scripts := newAdminHarness(t, func(c *config.Config) {
			c.T3.OpencodeConfig = opencode
			c.Models = &config.Models{Hidden: []string{"opencode-go/beam"}}
		}, "opencode-go", "zai", "codex")
		scripts["opencode-go"].set([]provider.Model{
			{ID: "hy4-flash", Raw: json.RawMessage(hy4FlashRaw)},
			{ID: "beam"},
			{ID: "embed", Raw: json.RawMessage(`{"id":"text-embedding-3-small","type":"embedding","name":"Embedding"}`)},
		}, false, false)
		scripts["zai"].set([]provider.Model{{ID: "glm-5.4", Raw: json.RawMessage(`{"id":"glm-5.4","object":"model"}`)}}, false, false)
		scripts["codex"].set([]provider.Model{{ID: "gpt-5.5"}}, false, false)
		if attempted {
			s.pickerSync().recordBlock("opencode-go-relay", blockSyncRecord{status: opencodeSynced, lastAttempt: time.Now()})
		}
		return s, h, scripts
	}

	s, h, _ := newEnv(t, true)
	reply := getAdminModels(t, h)
	if len(reply.Models) != 5 {
		t.Fatalf("rows = %+v", reply.Models)
	}
	hy4 := reply.Models[reply.row(t, "opencode-go", "hy4-flash")]
	if hy4.DisplayName != "Hy4.1 flash" || hy4.ContextWindow != 1048576 ||
		!reflect.DeepEqual(hy4.ReasoningLevels, []string{"low", "high", "max"}) {
		t.Errorf("hy4-flash facts = %+v, want name 'Hy4.1 flash', window 1048576, efforts low/high/max", hy4)
	}
	if hy4.Kind != "chat" || !hy4.Pickable || hy4.Relay != relayInBlock || !hy4.Visible || hy4.CatalogStale {
		t.Errorf("hy4-flash picker state = %+v", hy4)
	}
	beam := reply.Models[reply.row(t, "opencode-go", "beam")]
	if beam.Visible || !beam.Pickable || beam.Relay != relayMissingFromBlock || beam.Kind != "chat" {
		t.Errorf("a hidden chat row absent from its block = %+v, want pickable, missing_from_block", beam)
	}
	embed := reply.Models[reply.row(t, "opencode-go", "embed")]
	if embed.Kind != "embedding" || embed.Pickable || embed.Relay != relayNotApplicable {
		t.Errorf("embedding row = %+v, want kind embedding, not pickable, not_applicable", embed)
	}
	codex := reply.Models[reply.row(t, "codex", "gpt-5.5")]
	if codex.Kind != "chat" || codex.Pickable || codex.Relay != relayNoBlock {
		t.Errorf("a provider opencode does not front = %+v, want no_block, not pickable", codex)
	}
	zai := reply.Models[reply.row(t, "zai", "glm-5.4")]
	if !zai.Pickable || zai.Relay != relayInBlock {
		t.Errorf("models.dev-backed row = %+v, want pickable, in_block", zai)
	}

	// Before any sync has run for a block, a row absent from it is "not
	// synced" rather than "missing".
	_, h, _ = newEnv(t, false)
	reply = getAdminModels(t, h)
	if got := reply.Models[reply.row(t, "opencode-go", "beam")].Relay; got != relayNotSynced {
		t.Errorf("before the first sync a row absent from the block = %s, want not_synced", got)
	}

	// A provider mapped to a block the config does not carry is not
	// fronted: no_block, not pickable; the sync record names the gap.
	s, h, _ = newAdminHarness(t, func(c *config.Config) {
		c.T3.OpencodeConfig = opencode
		c.T3.OpencodeBlocks = map[string]string{"codex": "codex-relay"}
	}, "codex")
	s.providers["codex"].(*catalogScript).set([]provider.Model{{ID: "gpt-5.5"}}, false, false)
	s.syncOpencodeModels(t.Context(), "test")
	reply = getAdminModels(t, h)
	if got := reply.Models[reply.row(t, "codex", "gpt-5.5")]; got.Pickable || got.Relay != relayNoBlock {
		t.Errorf("a provider whose block is missing = %+v, want no_block, not pickable", got)
	}
	if reply.Sync.Blocks["codex-relay"].Status != opencodeMissingBlock {
		t.Errorf("sync record for the missing block = %+v", reply.Sync.Blocks["codex-relay"])
	}

	// No relay config: nothing is pickable through opencode and every chat
	// row is no_block; the kind still reads.
	s, h, _ = newAdminHarness(t, func(c *config.Config) { c.T3.OpencodeConfig = "" }, "opencode-go")
	s.providers["opencode-go"].(*catalogScript).set([]provider.Model{{ID: "hy4-flash", Raw: json.RawMessage(hy4FlashRaw)}}, false, false)
	reply = getAdminModels(t, h)
	hy4 = reply.Models[reply.row(t, "opencode-go", "hy4-flash")]
	if hy4.Pickable || hy4.Relay != relayNoBlock || hy4.DisplayName != "Hy4.1 flash" {
		t.Errorf("without t3.opencode_config = %+v, want no_block, not pickable", hy4)
	}
	if reply.Sync.Blocks == nil || len(reply.Sync.Blocks) != 0 || reply.ConfigRev == "" || reply.RelayStrays == nil {
		t.Errorf("empty sync/pickers shape = %+v", reply.Sync)
	}
}

// TestAdminModelsProviderStates pins C2's providers[]: every provider that
// could list is graded, with the fetch time and a redacted error, and a
// provider that fails outright is reported instead of vanishing.
func TestAdminModelsProviderStates(t *testing.T) {
	s, h, scripts := newAdminHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"zai/glm-5.3", "grok/grok-4.7", "claude/opus", "opencode-go/gone", "nowhere"}}
	}, "opencode-go", "zai", "grok")
	scripts["opencode-go"].set([]provider.Model{{ID: "hy4-flash", Raw: json.RawMessage(hy4FlashRaw)}}, false, false)
	// zai listed once, then its upstream went away: the last good listing
	// serves and the row is marked stale.
	s.modelsCache.put("zai", []provider.Model{{ID: "glm-5.4"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["zai"].set(nil, true, false)
	// grok never answered: no rows, just the error.
	scripts["grok"].set(nil, true, false)
	// claude is registered but has no account: nothing was read.
	s.providers["claude"] = &catalogScript{relayProvider: relayProvider{name: "claude"}}

	reply := getAdminModels(t, h)
	byName := map[string]int{}
	for i, p := range reply.Providers {
		byName[p.Provider] = i
	}
	if len(reply.Providers) != 4 {
		t.Fatalf("providers = %+v", reply.Providers)
	}
	ok := reply.Providers[byName["opencode-go"]]
	if ok.State != catalogStateOK || ok.FetchedAt == nil || ok.AgeSeconds == nil || *ok.AgeSeconds != 0 || ok.ModelCount != 1 || ok.Error != "" {
		t.Errorf("fresh provider = %+v", ok)
	}
	stale := reply.Providers[byName["zai"]]
	if stale.State != catalogStateStale || stale.FetchedAt == nil || stale.AgeSeconds == nil || stale.ModelCount != 1 {
		t.Errorf("stale provider = %+v", stale)
	}
	failed := reply.Providers[byName["grok"]]
	if failed.State != catalogStateError || failed.Error == "" || failed.FetchedAt != nil || failed.AgeSeconds != nil || failed.ModelCount != 0 {
		t.Errorf("failed provider = %+v", failed)
	}
	none := reply.Providers[byName["claude"]]
	if none.State != catalogStateNone || none.FetchedAt != nil || none.ModelCount != 0 {
		t.Errorf("unlisted provider = %+v", none)
	}
	if zai := reply.Models[reply.row(t, "zai", "glm-5.4")]; !zai.CatalogStale {
		t.Errorf("a last-good row must carry catalog_stale: %+v", zai)
	}
	if hy4 := reply.Models[reply.row(t, "opencode-go", "hy4-flash")]; hy4.CatalogStale {
		t.Errorf("a fresh row must not carry catalog_stale: %+v", hy4)
	}

	// Only a fresh listing may call a hidden id gone. zai is stale, grok
	// failed and claude never listed: their entries are unverified, and so
	// is the bare id (any provider might still serve it).
	if !reflect.DeepEqual(reply.UnknownHidden, []string{"opencode-go/gone"}) {
		t.Errorf("unknown_hidden = %v, want only the fresh provider's entry", reply.UnknownHidden)
	}
	if !reflect.DeepEqual(reply.UnverifiedHidden, []string{"claude/opus", "grok/grok-4.7", "nowhere", "zai/glm-5.3"}) {
		t.Errorf("unverified_hidden = %v", reply.UnverifiedHidden)
	}

	// Once every listing answers fresh the bare id is truly gone, and an
	// entry that names a row again is in neither list.
	s.modelsCache.put("zai", []provider.Model{{ID: "glm-5.3"}}, time.Now())
	scripts["zai"].set([]provider.Model{{ID: "glm-5.3"}}, false, false)
	scripts["grok"].set([]provider.Model{{ID: "grok-4.7"}}, false, false)
	reply = getAdminModels(t, h)
	// claude never listed, so its entry stays unverified; the rest is
	// either a row again or truly gone.
	if !reflect.DeepEqual(reply.UnknownHidden, []string{"nowhere", "opencode-go/gone"}) {
		t.Errorf("with fresh listings unknown_hidden = %v", reply.UnknownHidden)
	}
	if !reflect.DeepEqual(reply.UnverifiedHidden, []string{"claude/opus"}) {
		t.Errorf("with fresh listings unverified_hidden = %v", reply.UnverifiedHidden)
	}
	for _, p := range reply.Providers {
		if p.State != catalogStateOK && p.Provider != "claude" {
			t.Errorf("provider %s = %s after recovery", p.Provider, p.State)
		}
	}
}

// TestAdminModelsFailureIsData: with every listing failing, the reply is
// still a 200 carrying the failure, so the panel can show the outage and
// cannot mistake it for a catalog that lost every row.
func TestAdminModelsFailureIsData(t *testing.T) {
	_, h, scripts := newAdminHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"codex/gpt-5.5"}}
	}, "codex")
	scripts["codex"].set(nil, true, false)
	code, body := doAdmin(t, h, gatewayTestSecret, http.MethodGet, "/api/admin/models", "")
	var reply adminReply
	if code != http.StatusOK || json.Unmarshal([]byte(body), &reply) != nil {
		t.Fatalf("GET = %d %s", code, body)
	}
	if len(reply.Models) != 0 || len(reply.Providers) != 1 || reply.Providers[0].State != catalogStateError {
		t.Fatalf("reply = %s", body)
	}
	if !reflect.DeepEqual(reply.UnknownHidden, []string{}) || !reflect.DeepEqual(reply.UnverifiedHidden, []string{"codex/gpt-5.5"}) {
		t.Errorf("an outage must not offer hidden entries as gone: %s", body)
	}
}

// TestAdminModelsSyncPickersAndStrays pins the rest of C2: the picker
// split, the stray report and the sync record.
func TestAdminModelsSyncPickersAndStrays(t *testing.T) {
	dir := t.TempDir()
	opencode := filepath.Join(dir, "opencode.jsonc")
	const configRaw = `{
  // operator wiring
  "provider": {
    "opencode-go-relay": {"models": {
      "deepseek-v4.1-flash": {"name": "DeepSeek"},
      "muse-ember-1.1-free": {"name": "Stray"}, // hand-placed
      "curated": {"status": "deprecated"}
    }},
    "zai-coding-plan": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:8080/v1"}, "models": {}},
    "openhands": {"npm": "@ai-sdk/openai", "options": {"baseURL": "https://proxy.test", "apiKey": "fixture"}, "models": {}},
    "xai": {"npm": "@ai-sdk/xai", "options": {"baseURL": "https://x.test"}, "models": {}}
  },
  "disabled_providers": ["xai"]
}
`
	if err := os.WriteFile(opencode, []byte(configRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"providerInstances":{"opencode":{"driver":"opencode"}},"providerModelPreferences":{"opencode":{"hiddenModels":["opencode/zen-free","opencode-go/glm-5.3","openhands/deepseek","zai-coding-plan/glm-5.3"],"modelOrder":[]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	caches := filepath.Join(dir, "caches")
	if err := os.MkdirAll(caches, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caches, "opencode.json"), []byte(`{"status":"ready","checkedAt":"2026-12-26T10:00:00Z","models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, h, scripts := newAdminHarness(t, func(c *config.Config) {
		c.T3.OpencodeConfig = opencode
		c.T3.Settings = settings
		c.T3.CacheDir = caches
		c.Models = &config.Models{Hidden: []string{"opencode-go/deepseek-v4.1-flash"}}
	}, "opencode-go", "zai")
	scripts["opencode-go"].set([]provider.Model{{ID: "deepseek-v4.1-flash"}}, false, false)
	scripts["zai"].set([]provider.Model{{ID: "glm-5.3"}, {ID: "glm-5.4"}}, false, false)

	now := time.Now()
	state := s.pickerSync()
	state.recordBlock("opencode-go-relay", blockSyncRecord{status: opencodeSynced, lastAttempt: now.Add(-2 * time.Second), lastWrite: now.Add(-2 * time.Second)})
	state.recordBlock("zai-coding-plan", blockSyncRecord{status: opencodePendingCatalog, lastAttempt: now.Add(-time.Second)})
	state.recordBlock("tinygrad", blockSyncRecord{status: opencodeMissingBlock, cause: "absent from the opencode config", lastAttempt: now})
	state.recordT3Write(now.Add(-time.Minute))

	reply := getAdminModels(t, h)
	if !reflect.DeepEqual(reply.Pickers.ManagedBlocks, []string{"opencode-go-relay", "zai-coding-plan"}) {
		t.Errorf("managed_blocks = %v", reply.Pickers.ManagedBlocks)
	}
	// A wired block is passed through unless disabled or already managed.
	if !reflect.DeepEqual(reply.Pickers.Passthrough, []string{"openhands/"}) || !reflect.DeepEqual(reply.Pickers.PassthroughImplicit, []string{"openhands"}) {
		t.Errorf("passthrough = %v / %v", reply.Pickers.Passthrough, reply.Pickers.PassthroughImplicit)
	}
	// Two keyless catalog providers are hidden (opencode, and opencode-go's
	// own catalog block, which is not the managed relay); the wired block
	// and the managed block are not.
	if !reflect.DeepEqual(reply.Pickers.UnmanagedHidden, map[string]int{"opencode": 1, "opencode-go": 1}) {
		t.Errorf("unmanaged_hidden = %v", reply.Pickers.UnmanagedHidden)
	}
	// deepseek is hidden, curated is marked: neither is a stray.
	if !reflect.DeepEqual(reply.RelayStrays, map[string][]string{"opencode-go-relay": {"muse-ember-1.1-free"}}) {
		t.Errorf("relay_strays = %v", reply.RelayStrays)
	}
	relay := reply.Sync.Blocks["opencode-go-relay"]
	if relay.Status != opencodeSynced || relay.LastAttempt == nil || relay.LastWrite == nil {
		t.Errorf("sync.blocks.opencode-go-relay = %+v", relay)
	}
	if zai := reply.Sync.Blocks["zai-coding-plan"]; zai.Status != opencodePendingCatalog || zai.LastWrite != nil {
		t.Errorf("sync.blocks.zai-coding-plan = %+v", zai)
	}
	if tiny := reply.Sync.Blocks["tinygrad"]; tiny.Status != opencodeMissingBlock || tiny.Cause == "" {
		t.Errorf("sync.blocks.tinygrad = %+v", tiny)
	}
	if reply.Sync.T3.PrefsWrittenAt == nil || reply.Sync.T3.CacheCheckedAt == nil || !reply.Sync.T3.CacheCheckedAt.Equal(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("sync.t3 = %+v", reply.Sync.T3)
	}

	// A stale listing reports no strays for its block: it cannot tell a
	// retired entry from a model the upstream just added.
	s.modelsCache.put("opencode-go", []provider.Model{{ID: "deepseek-v4.1-flash"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["opencode-go"].set(nil, true, false)
	reply = getAdminModels(t, h)
	if len(reply.RelayStrays) != 0 {
		t.Errorf("strays reported on a stale listing: %v", reply.RelayStrays)
	}
}

func TestRedactCatalogError(t *testing.T) {
	for in, want := range map[string]string{
		"catalog unreachable for test":                                   "catalog unreachable for test",
		`Get "https://opencode.ai/zen/v1/models": dial tcp: i/o timeout`: `Get "https://opencode.ai/zen/v1/models": dial tcp: i/o timeout`,
		"Authorization: Bearer sk-live-abcdefghijklmnop":                 "Authorization: Bearer [redacted]",
		`request failed for api_key=oc_sk_0123456789abcdef`:              `request failed for api_key=[redacted]`,
		`Get "https://user:hunter2@gw.test/v1/models": forbidden`:        `Get "[redacted]://gw.test/v1/models": forbidden`,
		"upstream said 0123456789abcdef0123456789abcdef":                 "upstream said [redacted]",
		"model context is 1048576 tokens":                                "model context is 1048576 tokens",
	} {
		if got := redactCatalogError(errors.New(in)); got != want {
			t.Errorf("redactCatalogError(%q) = %q, want %q", in, got, want)
		}
	}
	// An upstream status error is rendered as its code and message.
	err := &provider.StatusError{Code: 502, Body: `{"error":{"message":"bad gateway token=abc123def456"}}`}
	if got := redactCatalogError(err); got != "upstream answered HTTP 502: bad gateway token=[redacted]" {
		t.Errorf("status error = %q", got)
	}
	if got := redactCatalogError(errors.New(strings.Repeat("word ", 60))); len([]rune(got)) != len("word ")*40+1 {
		t.Errorf("long error not capped at 200 runes: %d", len([]rune(got)))
	}
	if redactCatalogError(nil) != "" {
		t.Error("nil error rendered as text")
	}
}

// TestHandleAdminModelsRelayStrays pins C4's on-demand prune: only a
// hangar-fronted block, only entries that are strays by the sync's own
// rule, only on a fresh listing, with the block's own outcome.
func TestHandleAdminModelsRelayStrays(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	const original = `{
  "provider": {
    "opencode-go-relay": {
      "models": {
        "deepseek-v4.1-flash": {"name": "DeepSeek"},
        // hand-placed
        "muse-ember-1.1-free": {"name": "Stray"},
        "curated": {"status": "deprecated"}
      }
    },
    "unrelated": {"models": {"muse-ember-1.1-free": {}}}
  }
}
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	s, h, scripts := newAdminHarness(t, func(c *config.Config) {
		c.T3.OpencodeConfig = path
		c.T3.OpencodeBlocks = map[string]string{"opencode-go": "opencode-go-relay"}
	}, "opencode-go")
	scripts["opencode-go"].set([]provider.Model{{ID: "deepseek-v4.1-flash"}}, false, false)

	if code, _ := doAdmin(t, h, "", http.MethodDelete, "/api/admin/models/relay-strays", `{"block":"opencode-go-relay","ids":["muse-ember-1.1-free"]}`); code != http.StatusUnauthorized {
		t.Fatalf("without trust = %d, want 401", code)
	}
	prune := func(body string) int {
		t.Helper()
		code, reply := doAdmin(t, h, gatewayTestSecret, http.MethodDelete, "/api/admin/models/relay-strays", body)
		if code != http.StatusBadRequest && code != http.StatusNotFound && code != http.StatusConflict {
			var state adminReply
			if json.Unmarshal([]byte(reply), &state) != nil || state.ConfigRev == "" {
				t.Errorf("prune reply is not the models state: %d %s", code, reply)
			}
		}
		return code
	}
	if code := prune(`{"block":"unrelated","ids":["muse-ember-1.1-free"]}`); code != http.StatusNotFound {
		t.Fatalf("a block hangar does not front = %d, want 404", code)
	}
	if code := prune(`{"block":"opencode-go-relay","ids":["deepseek-v4.1-flash"]}`); code != http.StatusBadRequest {
		t.Fatalf("a catalog row = %d, want 400", code)
	}
	if code := prune(`{"block":"opencode-go-relay","ids":["curated"]}`); code != http.StatusBadRequest {
		t.Fatalf("a marked entry = %d, want 400", code)
	}
	if raw, _ := os.ReadFile(path); string(raw) != original {
		t.Fatalf("a refused prune wrote the config:\n%s", raw)
	}
	if code := prune(`{"block":"opencode-go-relay","ids":["muse-ember-1.1-free"]}`); code != http.StatusOK {
		t.Fatalf("prune = %d, want 200", code)
	}
	raw, _ := os.ReadFile(path)
	// The member goes; the comment above it stays, like every other byte
	// outside the removed member.
	want := strings.Replace(original, "        \"muse-ember-1.1-free\": {\"name\": \"Stray\"},\n", "", 1)
	if string(raw) != want {
		t.Fatalf("pruned config:\n%s\nwant:\n%s", raw, want)
	}
	if reply := getAdminModels(t, h); len(reply.RelayStrays) != 0 {
		t.Errorf("strays after the prune = %v", reply.RelayStrays)
	}

	// A stale listing cannot verify strays.
	s.modelsCache.put("opencode-go", []provider.Model{{ID: "deepseek-v4.1-flash"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["opencode-go"].set(nil, true, false)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := prune(`{"block":"opencode-go-relay","ids":["muse-ember-1.1-free"]}`); code != http.StatusConflict {
		t.Fatalf("prune on a stale listing = %d, want 409", code)
	}
}

// TestHandleAdminModelsRelayStraysModelsDevBacked: under a models.dev-backed
// block the on-demand outcome is the deprecation marker, never deletion.
func TestHandleAdminModelsRelayStraysModelsDevBacked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	const original = `{"provider":{"zai-coding-plan":{"models":{"glm-5.3":{},"glm-5.2-highspeed":{"name":"Junk"}}},"other":{"models":{"glm-5.2-highspeed":{}}}}}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, h, scripts := newAdminHarness(t, func(c *config.Config) { c.T3.OpencodeConfig = path }, "zai")
	scripts["zai"].set([]provider.Model{{ID: "glm-5.3"}}, false, false)
	if code, body := doAdmin(t, h, gatewayTestSecret, http.MethodDelete, "/api/admin/models/relay-strays", `{"block":"zai-coding-plan","ids":["glm-5.2-highspeed"]}`); code != http.StatusOK {
		t.Fatalf("prune = %d %s", code, body)
	}
	raw, _ := os.ReadFile(path)
	want := `{"provider":{"zai-coding-plan":{"models":{"glm-5.3":{},"glm-5.2-highspeed":{"name":"Junk","status":"deprecated"}}},"other":{"models":{"glm-5.2-highspeed":{}}}}}`
	if string(raw) != want {
		t.Fatalf("deprecated config:\n%s\nwant:\n%s", raw, want)
	}
}
