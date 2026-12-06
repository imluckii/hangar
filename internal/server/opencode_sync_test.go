package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

const fullOpencodeRaw = `{
	"name": "Beam Contributor", "type": "chat",
	"limit": {"context": 1048576, "input": 800000, "output": 131072},
	"cost": {"text": {"input": {"price": 0, "cache": {"read": 0.003}}, "output": {"price": 0.6}}},
	"capabilities": {"tools": {"supported": true}, "temperature": false,
	                 "reasoning": {"supported": true, "effort": ["low", "max"]}}
}`

const fullOpencodeEntry = `{"name":"Beam Contributor","limit":{"context":1048576,"output":131072},
	"cost":{"input":0,"output":0.6,"cache_read":0.003},"tool_call":true,
	"temperature":false,"reasoning":true,"variants":{"low":{"reasoningEffort":"low"},"max":{"reasoningEffort":"max"}}}`

func TestDeriveOpencodeModel(t *testing.T) {
	for _, tt := range []struct {
		name, raw, want string
	}{
		{"full", fullOpencodeRaw, fullOpencodeEntry},
		{"bare", `{"id":"glm-5.4","object":"model"}`, `{"name":"glm-5.4","variants":{}}`},
		{"supported without efforts", `{"capabilities":{"reasoning":{"supported":true}}}`, `{"name":"glm-5.4","reasoning":true,"variants":{}}`},
		{"unsupported", `{"name":"Chat","capabilities":{"reasoning":{"supported":false,"effort":["high"]},"tools":{"supported":false}}}`, `{"name":"Chat","reasoning":false,"tool_call":false}`},
		{"no raw", "", `{"name":"glm-5.4","variants":{}}`},
		{"embedding", `{"type":"embedding"}`, ""},
		{"explicit empty type", `{"type":""}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := deriveOpencodeModel(provider.Model{ID: "glm-5.4", Raw: json.RawMessage(tt.raw)}, false, false)
			if tt.want == "" {
				if ok {
					t.Fatalf("unexpected model: %+v", got)
				}
				return
			}
			if !ok || !equalOpencodeJSON([]byte(mustJSON(got)), []byte(tt.want)) {
				t.Fatalf("got %s, want %s", mustJSON(got), tt.want)
			}
		})
	}
}

// CP-08: a definition that serves Responses only through the legacy chat
// translation must not advertise tools, reasoning or effort variants, even
// when the upstream catalog claims them. The native Chat face keeps working;
// only the advertised metadata changes.
func TestDeriveOpencodeModelGatesResponsesCompat(t *testing.T) {
	full := json.RawMessage(`{"name":"Tiny","capabilities":{"tools":{"supported":true},"temperature":true,"reasoning":{"supported":true,"effort":["low","high"]}}}`)
	got, ok := deriveOpencodeModel(provider.Model{ID: "tiny", Raw: full}, false, true)
	if !ok {
		t.Fatal("gated model was dropped")
	}
	if got.ToolCall == nil || *got.ToolCall || got.Reasoning == nil || *got.Reasoning {
		t.Fatalf("gated model advertises tools/reasoning: %s", mustJSON(got))
	}
	if got.Variants == nil || len(*got.Variants) != 0 {
		t.Fatalf("gated model advertises effort variants: %s", mustJSON(got))
	}
	if got.Temperature == nil || !*got.Temperature {
		t.Errorf("temperature is forwarded on both faces and should stay advertised: %s", mustJSON(got))
	}
	// A bare entry would otherwise inherit models.dev capabilities; gating
	// must be explicit rather than an omission.
	bare, ok := deriveOpencodeModel(provider.Model{ID: "bare"}, false, true)
	if !ok || bare.ToolCall == nil || *bare.ToolCall || bare.Reasoning == nil || *bare.Reasoning {
		t.Fatalf("gated bare model = %s", mustJSON(bare))
	}
}

func TestEditOpencodeModels(t *testing.T) {
	const raw = `{
  // file comment
  "provider": {
    "opencode-go-relay": {
      "options": {"baseURL": "https://example.test/a//b"},
      "models": {
        "deepseek": {"variants": {"high": {"chat_template_kwargs": {"thinking":true}}}}, // keep custom
        "hide": {"name": "Hide"},
        "stale": {"name": "Stale"}, // absent from catalog
        "deprecated": {"status": "deprecated"},
        "disabled": {"disabled": true},
        "false-marker": {"disabled": false},
        "null-marker": {"status": null},
      },
      "npm": "custom"
    },
    "unrelated": {"models": {"hide": {}}},
    "broken-upstream": {"models": {"hide": {}}},
    "without-models": {"name": "Works"},
  },
}
`
	cfg := strings.ReplaceAll(raw, "\n", "\r\n")
	model := t3Model{ID: "bare", opencodeModel: opencodeModel{Name: "Bare", Variants: &map[string]opencodeVariant{}}}
	blocks := []t3Block{
		{Prefix: "opencode-go-relay/", Hidden: []string{"hide", "deprecated", "disabled", "false-marker", "null-marker"},
			Models: []t3Model{model, {ID: "deepseek", opencodeModel: opencodeModel{Name: "Overwrite?"}}, {ID: "hide"}}},
		{Prefix: "tinygrad/", Models: []t3Model{model}},
		{Prefix: "without-models/", Models: []t3Model{model}},
		{Prefix: "broken-upstream/", Hidden: []string{"hide"}, Models: []t3Model{model}, CatalogUnavailable: true},
	}
	want := strings.Replace(raw, "        \"hide\": {\"name\": \"Hide\"},\n", "", 1)
	want = strings.Replace(want, "      },\n      \"npm\"", `        "bare": {
          "name": "Bare",
          "variants": {}
        },
      },
      "npm"`, 1)
	want = strings.Replace(want, `"without-models": {"name": "Works"}`, `"without-models": {"name": "Works","models":{"bare":{"name":"Bare","variants":{}}}}`, 1)
	want = strings.ReplaceAll(want, "\n", "\r\n")
	got, changes, missing, err := editOpencodeModels([]byte(cfg), blocks)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if !reflect.DeepEqual(missing, []string{"tinygrad"}) ||
		!reflect.DeepEqual(changes, []opencodeModelChange{
			{block: "opencode-go-relay", added: []string{"bare"}, removed: []string{"hide"}},
			{block: "without-models", added: []string{"bare"}, removed: []string{}},
		}) {
		t.Fatalf("changes = %+v, missing = %v", changes, missing)
	}
	next, changes, _, err := editOpencodeModels(got, blocks)
	if err != nil || len(changes) != 0 || string(next) != string(got) {
		t.Fatalf("second run = %s, %+v, %v", next, changes, err)
	}
}

func TestOpencodeModelSyncStartupReloadAndCatalogGain(t *testing.T) {
	s, _ := relayHarness(t, "opencode-go", nil)
	initial := []provider.Model{{ID: "first"}}
	s.providers["opencode-go"] = parityCatalogProvider{relayProvider: relayProvider{name: "opencode-go"}, models: initial}
	s.pool = pool.New(s.cfg, s.providers, nil)
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(path, []byte(`{"provider":{"relay":{"models":{}}}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.T3.OpencodeConfig = path
		c.T3.OpencodeBlocks = map[string]string{"opencode-go": "relay"}
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchOpencodeCatalog(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	check := func(want string) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if equalOpencodeJSON(raw, []byte(want)) {
				return
			}
			select {
			case <-tick.C:
			case <-timer.C:
				t.Fatalf("got %s, want %s", raw, want)
			}
		}
	}
	check(`{"provider":{"relay":{"models":{"first":{"name":"first","variants":{}}}}}}`)
	s.cacheProviderModels("opencode-go", []provider.Model{{ID: "first"}, {ID: "second"}})
	check(`{"provider":{"relay":{"models":{"first":{"name":"first","variants":{}},"second":{"name":"second","variants":{}}}}}}`)
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"opencode-go/first"}}
	}); err != nil {
		t.Fatal(err)
	}
	check(`{"provider":{"relay":{"models":{"second":{"name":"second","variants":{}}}}}}`)
	if _, err := s.cfg.Edit(func(c *config.Config) { c.Models = nil }); err != nil {
		t.Fatal(err)
	}
	check(`{"provider":{"relay":{"models":{"first":{"name":"first","variants":{}},"second":{"name":"second","variants":{}}}}}}`)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("file mode changed: %v, %v", info, err)
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Fatalf("temp files left behind: %v, %v", entries, err)
	}
}

type failedOpencodeCatalog struct{ relayProvider }

func (p failedOpencodeCatalog) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return nil, errors.New("catalog unavailable")
}

func TestOpencodeSyncKeepsBlockOnCatalogFailure(t *testing.T) {
	s, _ := relayHarness(t, "zai", nil)
	s.providers["zai"] = failedOpencodeCatalog{relayProvider{name: "zai"}}
	s.pool = pool.New(s.cfg, s.providers, nil)
	path := filepath.Join(t.TempDir(), "opencode.json")
	const before = `{"provider":{"zai-coding-plan":{"models":{"hidden":{}}}}}`
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.T3.OpencodeConfig = path
		c.Models = &config.Models{Hidden: []string{"zai/hidden"}}
	}); err != nil {
		t.Fatal(err)
	}
	s.modelsCache.put("zai", []provider.Model{{ID: "old"}}, time.Now().Add(-2*modelsCatalogTTL))
	s.syncOpencodeModels(t.Context(), "test")
	after, err := os.ReadFile(path)
	if err != nil || string(after) != before {
		t.Fatalf("on failure, got %s, %v", after, err)
	}
	if next, err := os.Stat(path); err != nil || !os.SameFile(info, next) {
		t.Fatalf("unchanged file was replaced: %v", err)
	}
	blocks := requestT3OpencodeBlocks(t, s)
	want := `{"prefix":"zai-coding-plan/","hidden":["hidden"],"models":[{"id":"old","name":"old"}],"catalog_unavailable":true}`
	if len(blocks) != 1 || !equalOpencodeJSON(blocks[0], []byte(want)) {
		t.Fatalf("fallback payload = %s, want %s", blocks, want)
	}
}

func TestT3OpencodeCatalogPayload(t *testing.T) {
	s, _ := relayHarness(t, "opencode-go", nil)
	s.modelsCache.put("opencode-go", []provider.Model{
		{ID: "beam", Raw: json.RawMessage(fullOpencodeRaw)},
		{ID: "hidden"},
		{ID: "qualified"},
		{ID: "embedding", Raw: json.RawMessage(`{"type":"embedding"}`)},
	}, time.Now())
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"hidden", "opencode-go/qualified"}}
	}); err != nil {
		t.Fatal(err)
	}
	block := requestT3OpencodeBlocks(t, s)
	want := json.RawMessage(`{"prefix":"opencode-go-relay/","hidden":["hidden","qualified"],"models":[{"id":"beam",` + fullOpencodeEntry[1:] + `]}`)
	if len(block) != 1 || !equalOpencodeJSON(block[0], want) {
		t.Fatalf("got %s, want %s", block, want)
	}
}

func TestT3OpencodeModelsDevVariants(t *testing.T) {
	const inherited = `{"id":"glm-5.4","name":"GLM-5.4"}`
	const suppressed = `{"id":"glm-5.4","name":"GLM-5.4","variants":{}}`
	const withEfforts = `{"id":"with-efforts","name":"with-efforts","reasoning":true,"variants":{"low":{"reasoningEffort":"low"},"max":{"reasoningEffort":"max"}}}`
	for _, tt := range []struct {
		name, provider, block string
		rename                string
		modelsDevBlocks       *[]string
		wantBare              string
	}{
		{name: "models.dev default", provider: "zai", block: "zai-coding-plan", wantBare: inherited},
		{name: "custom relay", provider: "opencode-go", block: "opencode-go-relay", wantBare: suppressed},
		{name: "renamed Z.AI block", provider: "zai", block: "custom-zai", rename: "custom-zai", wantBare: suppressed},
		{name: "configured models.dev block", provider: "zai", block: "custom-zai", rename: "custom-zai",
			modelsDevBlocks: &[]string{"custom-zai"}, wantBare: inherited},
		{name: "empty list overrides default", provider: "zai", block: "zai-coding-plan",
			modelsDevBlocks: &[]string{}, wantBare: suppressed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := relayHarness(t, tt.provider, nil)
			s.modelsCache.put(tt.provider, []provider.Model{
				{ID: "glm-5.4", Raw: json.RawMessage(`{"name":"GLM-5.4","object":"model"}`)},
				{ID: "with-efforts", Raw: json.RawMessage(`{"capabilities":{"reasoning":{"supported":true,"effort":["low","max"]}}}`)},
			}, time.Now())
			if _, err := s.cfg.Edit(func(c *config.Config) {
				if tt.rename != "" {
					c.T3.OpencodeBlocks = map[string]string{tt.provider: tt.rename}
				}
				c.T3.OpencodeModelsDevBlocks = tt.modelsDevBlocks
			}); err != nil {
				t.Fatal(err)
			}
			got := requestT3OpencodeBlocks(t, s)
			want := `{"prefix":` + mustJSON(tt.block+"/") + `,"hidden":[],"models":[` + tt.wantBare + `,` + withEfforts + `]}`
			if len(got) != 1 || !equalOpencodeJSON(got[0], []byte(want)) {
				t.Fatalf("got %s, want %s", got, want)
			}
		})
	}
}

// TestT3VisibleModelsAddsConfiguredContext pins the sync half of the context
// precedence: the picker payload carries the operator's pin so OpenCode sees
// the same window as /v1/models.
func TestT3VisibleModelsAddsConfiguredContext(t *testing.T) {
	s, _ := relayHarness(t, "opencode-go", nil)
	s.modelsCache.put("opencode-go", []provider.Model{
		{ID: "beam", Raw: json.RawMessage(`{"name":"Beam"}`)},
	}, time.Now())
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{ContextWindows: map[string]int64{"opencode-go/beam": 524288}}
	}); err != nil {
		t.Fatal(err)
	}
	blocks := requestT3OpencodeBlocks(t, s)
	want := `{"prefix":"opencode-go-relay/","hidden":[],"models":[{"id":"beam","name":"Beam","limit":{"context":524288},"variants":{}}]}`
	if len(blocks) != 1 || !equalOpencodeJSON(blocks[0], []byte(want)) {
		t.Fatalf("got %s, want %s", blocks, want)
	}
}

// TestUnmappedCustomProviderIsNotFronted pins CP-06 for custom ids: a custom
// provider participates in the picker and the OpenCode model-map edits only
// through an explicit t3.opencode_blocks entry, never by defaulting to its own
// id. The native OpenCode block it might belong to stays untouched.
func TestUnmappedCustomProviderIsNotFronted(t *testing.T) {
	s, _ := relayHarness(t, "acme", nil)
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.CustomProviders = map[string]config.CustomProvider{"acme": {BaseURL: "https://acme.test/v1"}}
	}); err != nil {
		t.Fatal(err)
	}
	if blocks := requestT3OpencodeBlocks(t, s); len(blocks) != 0 {
		t.Fatalf("unmapped custom provider got a picker block: %s", blocks)
	}

	// An explicit mapping (the migration's shape) fronts exactly that block.
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.T3.OpencodeBlocks = map[string]string{"acme": "acme-block"}
	}); err != nil {
		t.Fatal(err)
	}
	blocks := requestT3OpencodeBlocks(t, s)
	if len(blocks) != 1 || !strings.Contains(string(blocks[0]), `"prefix":"acme-block/"`) {
		t.Fatalf("explicit mapping was not fronted: %s", blocks)
	}
}

func requestT3OpencodeBlocks(t *testing.T, s *Server) []json.RawMessage {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/t3-model-preferences", nil))
	var payload struct {
		Instances map[string]struct {
			Blocks []json.RawMessage `json:"blocks"`
		} `json:"instances"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &payload) != nil {
		t.Fatalf("bad payload: %d %s", w.Code, w.Body)
	}
	return payload.Instances["opencode"].Blocks
}

func equalOpencodeJSON(a, b []byte) bool {
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}
