package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// neonFlashRaw is the live Neon AI Gateway entry for DeepSeek V4.1 Flash
// (1017), trimmed to the fields the projections read. The dialect is
// OpenRouter's: no capabilities block, efforts under reasoning and
// reasoning_options. models.dev carries no row for this id.
const neonFlashRaw = `{"id":"deepseek-v4-1-flash-1017","object":"model","type":"model","model_type":"language","name":"DeepSeek V4.1 Flash (1017)","context_length":1048576,"supported_parameters":["include_reasoning","max_tokens","reasoning","reasoning_effort"],"reasoning":{"supported_efforts":["low","high","xhigh","max"],"mandatory":false},"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high","xhigh","max"]}],"features":{"chat":true,"tool_call":true}}`

// An OpenRouter-style entry states its own efforts, so a models.dev-backed
// block must publish them instead of relying on models.dev inheritance,
// which has no row for the id and would leave OpenCode's generic efforts
// (low, medium, high) in place. A bare entry keeps inheriting.
func TestDeriveOpencodeModelOpenRouterDialect(t *testing.T) {
	const want = `{"name":"DeepSeek V4.1 Flash (1017)","reasoning":true,"variants":{"low":{"reasoningEffort":"low"},"high":{"reasoningEffort":"high"},"xhigh":{"reasoningEffort":"xhigh"},"max":{"reasoningEffort":"max"}}}`
	for _, modelsDevBacked := range []bool{false, true} {
		got, ok := deriveOpencodeModel(provider.Model{ID: "deepseek-v4-1-flash-1017", Raw: json.RawMessage(neonFlashRaw)}, modelsDevBacked, false)
		if !ok || !equalOpencodeJSON([]byte(mustJSON(got)), []byte(want)) {
			t.Fatalf("modelsDevBacked=%v: got %s, want %s", modelsDevBacked, mustJSON(got), want)
		}
	}
	gated, ok := deriveOpencodeModel(provider.Model{ID: "deepseek-v4-1-flash-1017", Raw: json.RawMessage(neonFlashRaw)}, false, true)
	if !ok || gated.Reasoning == nil || *gated.Reasoning || gated.Variants == nil || len(*gated.Variants) != 0 {
		t.Fatalf("gated neon entry advertises reasoning: %s", mustJSON(gated))
	}
	bare, ok := deriveOpencodeModel(provider.Model{ID: "bare", Raw: json.RawMessage(`{"id":"bare","object":"model"}`)}, true, false)
	if !ok || bare.Variants != nil {
		t.Fatalf("models.dev-backed bare entry must keep inheriting: %s", mustJSON(bare))
	}
}

// A block whose catalog rows state their own efforts (Neon AI Gateway)
// publishes them on existing entries too: an entry written before the
// catalog said so gains the flag and a variant per effort, the operator's
// variant and a listed variant's extra fields survive, a drifted
// reasoningEffort is corrected, a marked entry and a row that states
// nothing are left alone, and a second run is a no-op.
func TestEditOpencodeModelsStatesEfforts(t *testing.T) {
	const raw = `{
  "provider": {
    "neon": {
      "models": {
        "plain": {"name": "Plain", "limit": {"context": 1048576}},
        "custom": {"name": "Custom", "variants": {"high": {"chat_template_kwargs": {"thinking": true}}, "none": {"reasoningEffort": "none"}}},
        "drifted": {"name": "Drifted", "reasoning": true, "variants": {"high": {"reasoningEffort": "medium"}}},
        "marked": {"name": "Marked", "status": "deprecated"},
        "bare": {"name": "Bare"}
      }
    }
  }
}
`
	variants := func(efforts ...string) *map[string]opencodeVariant {
		m := map[string]opencodeVariant{}
		for _, effort := range efforts {
			m[effort] = opencodeVariant{ReasoningEffort: effort}
		}
		return &m
	}
	on := true
	stated := opencodeModel{Reasoning: &on, Variants: variants("low", "high", "xhigh", "max")}
	blocks := []t3Block{{Prefix: "neon/", ModelsDevBacked: true,
		Catalog: []string{"plain", "custom", "drifted", "marked", "bare"},
		Models: []t3Model{
			{ID: "plain", opencodeModel: stated}, {ID: "custom", opencodeModel: stated},
			{ID: "drifted", opencodeModel: stated}, {ID: "marked", opencodeModel: stated},
			{ID: "bare", opencodeModel: opencodeModel{Name: "Bare"}},
		}}}
	got, results, err := editOpencodeModels([]byte(raw), blocks)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].status != opencodeSynced || !reflect.DeepEqual(results[0].efforts, []string{"plain", "custom", "drifted"}) {
		t.Fatalf("results = %+v", results)
	}
	var doc struct {
		Provider struct {
			Neon struct {
				Models map[string]json.RawMessage `json:"models"`
			} `json:"neon"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	entry := func(id string) map[string]json.RawMessage {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(doc.Provider.Neon.Models[id], &fields); err != nil {
			t.Fatal(err)
		}
		return fields
	}
	check := func(id, field, want string) {
		t.Helper()
		if got := entry(id)[field]; !equalOpencodeJSON(got, []byte(want)) {
			t.Errorf("%s.%s = %s, want %s", id, field, got, want)
		}
	}
	check("plain", "reasoning", `true`)
	check("plain", "variants", `{"low":{"reasoningEffort":"low"},"high":{"reasoningEffort":"high"},"xhigh":{"reasoningEffort":"xhigh"},"max":{"reasoningEffort":"max"}}`)
	check("custom", "variants", `{"high":{"chat_template_kwargs":{"thinking":true},"reasoningEffort":"high"},"none":{"reasoningEffort":"none"},"low":{"reasoningEffort":"low"},"xhigh":{"reasoningEffort":"xhigh"},"max":{"reasoningEffort":"max"}}`)
	check("drifted", "variants", `{"high":{"reasoningEffort":"high"},"low":{"reasoningEffort":"low"},"xhigh":{"reasoningEffort":"xhigh"},"max":{"reasoningEffort":"max"}}`)
	for id, want := range map[string]string{
		"marked": `{"name":"Marked","status":"deprecated"}`,
		"bare":   `{"name":"Bare"}`,
	} {
		if !equalOpencodeJSON(doc.Provider.Neon.Models[id], []byte(want)) {
			t.Errorf("%s was touched: %s", id, doc.Provider.Neon.Models[id])
		}
	}
	next, results, err := editOpencodeModels(got, blocks)
	if err != nil || string(next) != string(got) {
		t.Fatalf("second run = %s, %v", next, err)
	}
	if results[0].changed() {
		t.Fatalf("second run changed the block: %+v", results[0])
	}
}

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
        // absent from catalog: a stray
        "stale": {"name": "Stale"},
        "stale-marked": {"status": "deprecated"},
        "deprecated": {"status": "deprecated"},
        "disabled": {"disabled": true},
        "false-marker": {"disabled": false},
        "null-marker": {"status": null},
        "unsized": {"name": "Unsized"},
      },
      "npm": "custom"
    },
    "zai-coding-plan": {
      "models": {
        "kept": {"name": "Kept"},
        "junk": {"name": "Junk"}
      }
    },
    "quiet-stale": {"models": {}},
    "unrelated": {"models": {"hide": {}}},
    "broken-upstream": {"models": {"hide": {}}},
    "without-models": {"name": "Works"},
    "not-object": "x",
    "bad-models": {"models": [1]},
  },
}
`
	cfg := strings.ReplaceAll(raw, "\n", "\r\n")
	context := func(n int64) *int64 { return &n }
	model := t3Model{ID: "bare", opencodeModel: opencodeModel{Name: "Bare", Variants: &map[string]opencodeVariant{}}}
	blocks := []t3Block{
		{Prefix: "opencode-go-relay/", Hidden: []string{"hide", "deprecated", "disabled", "false-marker", "null-marker"},
			Catalog: []string{"bare", "deepseek", "hide", "unsized"},
			Models: []t3Model{model,
				{ID: "deepseek", opencodeModel: opencodeModel{Name: "Overwrite?"}},
				{ID: "hide"},
				{ID: "unsized", opencodeModel: opencodeModel{Name: "Unsized", Limit: &opencodeLimit{Context: context(262144), Output: context(8192)}}}}},
		{Prefix: "tinygrad/", Catalog: []string{"bare"}, Models: []t3Model{model}},
		{Prefix: "without-models/", Catalog: []string{"bare"}, Models: []t3Model{model}},
		{Prefix: "broken-upstream/", Hidden: []string{"hide"}, Models: []t3Model{model}, CatalogUnavailable: true},
		{Prefix: "quiet-stale/", CatalogUnavailable: true},
		{Prefix: "zai-coding-plan/", Catalog: []string{"kept"}, ModelsDevBacked: true},
		{Prefix: "not-object/"},
		{Prefix: "bad-models/"},
	}
	want := strings.Replace(raw, "        \"hide\": {\"name\": \"Hide\"},\n", "", 1)
	want = strings.Replace(want, "        \"stale\": {\"name\": \"Stale\"},\n", "", 1)
	want = strings.Replace(want, `"unsized": {"name": "Unsized"}`, `"unsized": {"name": "Unsized","limit":{"context":262144,"output":8192}}`, 1)
	want = strings.Replace(want, "      },\n      \"npm\"", `        "bare": {
          "name": "Bare",
          "variants": {}
        },
      },
      "npm"`, 1)
	want = strings.Replace(want, `"without-models": {"name": "Works"}`, `"without-models": {"name": "Works","models":{"bare":{"name":"Bare","variants":{}}}}`, 1)
	// A models.dev-backed block keeps its stray, marked.
	want = strings.Replace(want, `"junk": {"name": "Junk"}`, `"junk": {"name": "Junk","status":"deprecated"}`, 1)
	want = strings.ReplaceAll(want, "\n", "\r\n")
	got, results, err := editOpencodeModels([]byte(cfg), blocks)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	byBlock := map[string]opencodeBlockEdit{}
	for _, res := range results {
		byBlock[res.block] = res
	}
	relay := byBlock["opencode-go-relay"]
	if relay.status != opencodeSynced || !reflect.DeepEqual(relay.added, []string{"bare"}) ||
		!reflect.DeepEqual(relay.removed, []string{"hide"}) || !reflect.DeepEqual(relay.notInCatalog, []string{"stale"}) ||
		!reflect.DeepEqual(relay.strays, []string{"stale"}) || !reflect.DeepEqual(relay.sized, []string{"unsized"}) {
		t.Errorf("opencode-go-relay = %+v", relay)
	}
	zai := byBlock["zai-coding-plan"]
	if zai.status != opencodeSynced || !reflect.DeepEqual(zai.deprecated, []string{"junk"}) || !reflect.DeepEqual(zai.notInCatalog, []string(nil)) || len(zai.removed) != 0 {
		t.Errorf("zai-coding-plan = %+v, want its stray deprecated, nothing removed", zai)
	}
	if r := byBlock["tinygrad"]; r.status != opencodeMissingBlock || r.cause == "" {
		t.Errorf("absent block = %+v", r)
	}
	if r := byBlock["not-object"]; r.status != opencodeMissingBlock || !strings.Contains(r.cause, "not an object") {
		t.Errorf("malformed block = %+v", r)
	}
	if r := byBlock["bad-models"]; r.status != opencodeMissingBlock || !strings.Contains(r.cause, "models is not an object") {
		t.Errorf("malformed models = %+v", r)
	}
	if r := byBlock["without-models"]; r.status != opencodeSynced || !reflect.DeepEqual(r.added, []string{"bare"}) {
		t.Errorf("without-models = %+v", r)
	}
	// A stale listing: edits the block needs are pending, nothing is touched.
	if r := byBlock["broken-upstream"]; r.status != opencodePendingCatalog || !reflect.DeepEqual(r.removed, []string{"hide"}) {
		t.Errorf("stale block with work = %+v", r)
	}
	if r := byBlock["quiet-stale"]; r.status != opencodeCatalogStale || r.changed() {
		t.Errorf("stale block with nothing to do = %+v", r)
	}
	// Second run: nothing left to do, byte for byte.
	next, results, err := editOpencodeModels(got, blocks)
	if err != nil || string(next) != string(got) {
		t.Fatalf("second run = %s, %v", next, err)
	}
	for _, res := range results {
		if res.changed() {
			t.Fatalf("second run changed %s: %+v", res.block, res)
		}
		if res.status == opencodeSynced && len(res.strays) != 0 {
			t.Fatalf("second run still finds strays in %s: %+v", res.block, res)
		}
	}
}

// TestEditOpencodeModelsStraysNeverOnLastGood: a listing that is not fresh
// authorizes nothing, however stray an entry looks.
func TestEditOpencodeModelsStraysNeverOnLastGood(t *testing.T) {
	const raw = `{"provider":{"relay":{"models":{"hand-placed":{"name":"Hand"},"gone":{"name":"Gone"}}},"zai-coding-plan":{"models":{"junk":{}}}}}`
	lastGood := []t3Block{
		{Prefix: "relay/", Catalog: []string{"hand-placed"}, Models: []t3Model{{ID: "hand-placed"}}, CatalogUnavailable: true},
		{Prefix: "zai-coding-plan/", Catalog: []string{"kept"}, CatalogUnavailable: true},
	}
	got, results, err := editOpencodeModels([]byte(raw), lastGood)
	if err != nil || string(got) != raw {
		t.Fatalf("a last-good listing edited the config: %s, %v", got, err)
	}
	for _, res := range results {
		if res.changed() || len(res.strays) != 0 || res.status != opencodeCatalogStale {
			t.Fatalf("%s = %+v on a last-good listing", res.block, res)
		}
	}
	// An empty listing (or a payload that carries no ids) authorizes
	// nothing either: every entry would otherwise read as a stray.
	empty := []t3Block{{Prefix: "relay/", Models: []t3Model{{ID: "hand-placed"}}}}
	got, results, _ = editOpencodeModels([]byte(raw), empty)
	if string(got) != raw || len(results[0].strays) != 0 || results[0].status != opencodeCatalogStale {
		t.Fatalf("an empty listing judged strays: %s %+v", got, results)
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
	want := `{"prefix":"zai-coding-plan/","hidden":["hidden"],"models":[{"id":"old","name":"old"}],"catalog":["old"],"catalog_unavailable":true,"models_dev_backed":true}`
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
	want := json.RawMessage(`{"prefix":"opencode-go-relay/","hidden":["hidden","qualified"],"models":[{"id":"beam",` + fullOpencodeEntry[1:] + `],"catalog":["beam","embedding","hidden","qualified"]}`)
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
		modelsDevBacked       bool
	}{
		{name: "models.dev default", provider: "zai", block: "zai-coding-plan", wantBare: inherited, modelsDevBacked: true},
		{name: "custom relay", provider: "opencode-go", block: "opencode-go-relay", wantBare: suppressed},
		{name: "renamed Z.AI block", provider: "zai", block: "custom-zai", rename: "custom-zai", wantBare: suppressed},
		{name: "configured models.dev block", provider: "zai", block: "custom-zai", rename: "custom-zai",
			modelsDevBlocks: &[]string{"custom-zai"}, wantBare: inherited, modelsDevBacked: true},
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
			want := `{"prefix":` + mustJSON(tt.block+"/") + `,"hidden":[],"models":[` + tt.wantBare + `,` + withEfforts + `],"catalog":["glm-5.4","with-efforts"]`
			if tt.modelsDevBacked {
				want += `,"models_dev_backed":true`
			}
			want += `}`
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
	want := `{"prefix":"opencode-go-relay/","hidden":[],"models":[{"id":"beam","name":"Beam","limit":{"context":524288},"variants":{}}],"catalog":["beam"]}`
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

// ---- relay strays, sizing and the deferred-sync retry ----

// syncBuffer is a log sink tests read while the worker writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newRelayEnv wires scripted providers behind a Server whose log is
// captured, with an OpenCode config already in place.
func newRelayEnv(t *testing.T, opencodeJSONC string, mutate func(*config.Config), names ...string) (*Server, map[string]*catalogScript, *syncBuffer, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	if err := os.WriteFile(path, []byte(opencodeJSONC), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.T3.OpencodeConfig = path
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
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{}
	scripts := map[string]*catalogScript{}
	for _, name := range names {
		scripts[name] = &catalogScript{relayProvider: relayProvider{name: name}}
		provs[name] = scripts[name]
	}
	logs := &syncBuffer{}
	s := New(Options{Config: mgr, Pool: pool.New(mgr, provs, nil), Providers: provs, Logger: slog.New(slog.NewTextHandler(logs, nil))})
	return s, scripts, logs, path
}

// logLine renders a log line the way slog's text handler does.
func logLine(msg string, kv ...string) string {
	line := `msg="` + msg + `"`
	for i := 0; i+1 < len(kv); i += 2 {
		value := kv[i+1]
		if strings.ContainsAny(value, " ") {
			value = `"` + value + `"`
		}
		line += " " + kv[i] + "=" + value
	}
	return line
}

func waitForLog(t *testing.T, logs *syncBuffer, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if text := logs.String(); strings.Contains(text, want) {
			return text
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in the log:\n%s", want, logs.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestOpencodeSyncStraysOnFreshCatalogNotOnLastGood pins C4 end to end: a
// stray is removed under a plain block and deprecated under a models.dev
// backed one when the listing is fresh, logged as such, and left exactly as
// written while the listing is last-good.
func TestOpencodeSyncStraysOnFreshCatalogNotOnLastGood(t *testing.T) {
	const original = `{
  "provider": {
    "opencode-go-relay": {"models": {"live": {"name": "Live"}, "hand-placed": {"name": "Hand"}}},
    "zai-coding-plan": {"models": {"glm-5.4": {"name": "GLM"}, "junk": {"name": "Junk"}}}
  }
}
`
	s, scripts, logs, path := newRelayEnv(t, original, nil, "opencode-go", "zai")
	scripts["opencode-go"].set([]provider.Model{{ID: "live"}}, false, false)
	scripts["zai"].set([]provider.Model{{ID: "glm-5.4"}}, false, false)

	if deferred := s.syncOpencodeModels(t.Context(), "test"); deferred {
		t.Fatal("a fresh listing deferred the sync")
	}
	raw, _ := os.ReadFile(path)
	want := `{
  "provider": {
    "opencode-go-relay": {"models": {"live": {"name": "Live"}}},
    "zai-coding-plan": {"models": {"glm-5.4": {"name": "GLM"}, "junk": {"name": "Junk","status":"deprecated"}}}
  }
}
`
	if string(raw) != want {
		t.Fatalf("fresh sync:\n%s\nwant:\n%s", raw, want)
	}
	logged := logs.String()
	for _, line := range []string{
		logLine("opencode models synced", "reason", "test", "block", "opencode-go-relay", "added", "[]", "removed", "[]", "removed_not_in_catalog", "[hand-placed]"),
		logLine("opencode models synced", "reason", "test", "block", "zai-coding-plan", "added", "[]", "removed", "[]", "deprecated", "[junk]"),
	} {
		if !strings.Contains(logged, line) {
			t.Errorf("missing log line %q in:\n%s", line, logged)
		}
	}
	if state := s.pickerSync().blockRecords()["zai-coding-plan"]; state.status != opencodeSynced || state.lastWrite.IsZero() || state.lastAttempt.IsZero() {
		t.Errorf("sync record = %+v", state)
	}

	// Second sync: nothing left to do, nothing written.
	s.syncOpencodeModels(t.Context(), "test")
	if again, _ := os.ReadFile(path); string(again) != want || strings.Count(logs.String(), "opencode models synced") != 2 {
		t.Fatalf("second sync was not a no-op:\n%s\n%s", again, logs.String())
	}

	// The upstream goes away: the listing is last-good, and a stray placed
	// by hand meanwhile stays exactly as written.
	s.modelsCache.put("opencode-go", []provider.Model{{ID: "live"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["opencode-go"].set(nil, true, false)
	withStray := strings.Replace(want, `{"name": "Live"}}`, `{"name": "Live"}, "newer-hand-placed": {"name": "Hand2"}}`, 1)
	if err := os.WriteFile(path, []byte(withStray), 0o600); err != nil {
		t.Fatal(err)
	}
	logs.buf.Reset()
	if deferred := s.syncOpencodeModels(t.Context(), "config reload"); !deferred {
		t.Fatal("a last-good listing did not defer the sync")
	}
	if after, _ := os.ReadFile(path); string(after) != withStray {
		t.Fatalf("a last-good listing edited the block:\n%s", after)
	}
	logged = logs.String()
	if !strings.Contains(logged, logLine("opencode models sync deferred", "reason", "config reload", "block", "opencode-go-relay", "cause", "catalog_stale")) {
		t.Errorf("the skip was not logged with its cause:\n%s", logged)
	}
	if strings.Contains(logged, "removed_not_in_catalog") {
		t.Errorf("a stray was removed on a last-good listing:\n%s", logged)
	}
	if state := s.pickerSync().blockRecords()["opencode-go-relay"]; state.status != opencodeCatalogStale {
		t.Errorf("sync record = %+v, want catalog_stale", state)
	}

	// The listing is fresh again: the retry removes the stray.
	scripts["opencode-go"].set([]provider.Model{{ID: "live"}}, false, false)
	s.syncOpencodeModels(t.Context(), "retry")
	if after, _ := os.ReadFile(path); string(after) != want {
		t.Fatalf("retry did not prune the stray:\n%s", after)
	}
	if logged := logs.String(); !strings.Contains(logged, logLine("opencode models synced", "reason", "retry", "block", "opencode-go-relay", "added", "[]", "removed", "[]", "removed_not_in_catalog", "[newer-hand-placed]")) {
		t.Errorf("retry log:\n%s", logged)
	}
}

// TestOpencodeSyncSizesEntries pins F7: an entry written without a window
// gains the limit as soon as hangar knows one (pin or learned), and an
// entry that already carries a context limit is left alone.
func TestOpencodeSyncSizesEntries(t *testing.T) {
	const original = `{"provider":{"opencode-go-relay":{"models":{
  "beam": {"name": "Beam"},
  "bare": {"name": "Bare", "limit": {"output": 4096}},
  "pinned": {"name": "Pinned", "limit": {"context": 1000}},
  "drifted": {"name": "Drifted", "limit": {"context": 131072, "output": 32000}}
}}}}`
	s, scripts, logs, path := newRelayEnv(t, original, nil, "opencode-go")
	// The catalog publishes a window for drifted only (the figure the entry
	// predates) and none for the others.
	scripts["opencode-go"].set([]provider.Model{
		{ID: "beam"}, {ID: "bare"}, {ID: "pinned"},
		{ID: "drifted", Raw: json.RawMessage(`{"id":"drifted","limit":{"context":1000000,"output":384000}}`)},
	}, false, false)
	s.syncOpencodeModels(t.Context(), "test")
	raw, _ := os.ReadFile(path)
	// The map is hangar's: the drifted entry follows the catalog's current
	// figure; the rows with no known window are left exactly as written.
	wantDrift := `{"provider":{"opencode-go-relay":{"models":{
  "beam": {"name": "Beam"},
  "bare": {"name": "Bare", "limit": {"output": 4096}},
  "pinned": {"name": "Pinned", "limit": {"context": 1000}},
  "drifted": {"name": "Drifted", "limit": {"context": 1000000, "output": 384000}}
}}}}`
	if string(raw) != wantDrift {
		t.Fatalf("first sync:\n%s\nwant:\n%s", raw, wantDrift)
	}
	if logged := logs.String(); !strings.Contains(logged, `sized=[drifted]`) {
		t.Errorf("the refreshed limit was not logged:\n%s", logged)
	}
	// A pin for beam, a learned window for bare, nothing for pinned.
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{ContextWindows: map[string]int64{"opencode-go/beam": 524288}}
	}); err != nil {
		t.Fatal(err)
	}
	s.learnedContext.Store("opencode-go/bare", int64(131072))
	s.syncOpencodeModels(t.Context(), "test")
	raw, _ = os.ReadFile(path)
	want := `{"provider":{"opencode-go-relay":{"models":{
  "beam": {"name": "Beam","limit":{"context":524288}},
  "bare": {"name": "Bare", "limit": {"output": 4096,"context":131072}},
  "pinned": {"name": "Pinned", "limit": {"context": 1000}},
  "drifted": {"name": "Drifted", "limit": {"context": 1000000, "output": 384000}}
}}}}`
	if string(raw) != want {
		t.Fatalf("sized config:\n%s\nwant:\n%s", raw, want)
	}
	if logged := logs.String(); !strings.Contains(logged, `msg="opencode models synced" reason=test block=opencode-go-relay added=[] removed=[] sized="[bare beam]"`) {
		t.Errorf("sizing not logged:\n%s", logged)
	}
	// The catalog's own figure reaches a new entry with no pin at all.
	s.cacheProviderModels("opencode-go", []provider.Model{
		{ID: "beam"}, {ID: "bare"}, {ID: "pinned"},
		{ID: "drifted", Raw: json.RawMessage(`{"id":"drifted","limit":{"context":1000000,"output":384000}}`)},
		{ID: "hy4-flash", Raw: json.RawMessage(hy4FlashRaw)},
	})
	s.syncOpencodeModels(t.Context(), "test")
	raw, _ = os.ReadFile(path)
	var doc struct {
		Provider map[string]struct {
			Models map[string]struct {
				Limit *opencodeLimit `json:"limit"`
			} `json:"models"`
		} `json:"provider"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatalf("config is not JSON:\n%s", raw)
	}
	if hy4 := doc.Provider["opencode-go-relay"].Models["hy4-flash"]; hy4.Limit == nil || hy4.Limit.Context == nil || *hy4.Limit.Context != 1048576 {
		t.Errorf("a catalog window did not reach the new entry:\n%s", raw)
	}
}

// TestOpencodeSyncDefersLogsAndRetriesWithBackoff pins F5: a block skipped
// on a stale catalog is logged with its cause and retried on the 5/15/30 s
// backoff on behalf of the edit, until a fresh listing lands the write.
func TestOpencodeSyncDefersLogsAndRetriesWithBackoff(t *testing.T) {
	const original = `{"provider":{"zai-coding-plan":{"models":{"old":{"name":"Old"}}}}}`
	s, scripts, logs, path := newRelayEnv(t, original, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"zai/old"}}
	}, "zai")
	s.modelsCache.put("zai", []provider.Model{{ID: "old"}, {ID: "new"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["zai"].set([]provider.Model{{ID: "old"}, {ID: "new"}}, false, true) // last-good serving, not fresh

	restore := opencodeRetryDelays
	opencodeRetryDelays = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}
	t.Cleanup(func() { opencodeRetryDelays = restore })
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

	// The startup sync defers, out loud, and arms the backoff.
	waitForLog(t, logs, logLine("opencode models sync deferred", "reason", "startup", "block", "zai-coding-plan", "cause", "catalog_stale", "pending", "true"))
	waitForLog(t, logs, logLine("opencode models sync retry scheduled", "in", "20ms"))
	if raw, _ := os.ReadFile(path); string(raw) != original {
		t.Fatalf("the block was edited on a stale listing:\n%s", raw)
	}
	if state := s.pickerSync().blockRecords()["zai-coding-plan"]; state.status != opencodePendingCatalog {
		t.Errorf("sync record = %+v, want pending_catalog", state)
	}

	// A new edit (a panel toggle) restarts the sequence on its behalf.
	s.queueOpencodeSync("config reload")
	waitForLog(t, logs, logLine("opencode models sync deferred", "reason", "config reload", "block", "zai-coding-plan", "cause", "catalog_stale", "pending", "true"))
	if n := strings.Count(logs.String(), `msg="opencode models sync retry scheduled" in=20ms`); n != 2 {
		t.Errorf("%d sequences started, want one for boot and one for the edit:\n%s", n, logs.String())
	}

	// The listing refreshes: the next retry lands the edit.
	scripts["zai"].set([]provider.Model{{ID: "old"}, {ID: "new"}}, false, false)
	logged := waitForLog(t, logs, logLine("opencode models synced", "reason", "retry", "block", "zai-coding-plan"))
	if !strings.Contains(logged, "removed=[old]") || !strings.Contains(logged, "added=[new]") {
		t.Errorf("retry log:\n%s", logged)
	}
	raw, _ := os.ReadFile(path)
	if want := `{"provider":{"zai-coding-plan":{"models":{"new":{"name":"new"}}}}}`; string(raw) != want {
		t.Fatalf("after the retry:\n%s\nwant:\n%s", raw, want)
	}
	if state := s.pickerSync().blockRecords()["zai-coding-plan"]; state.status != opencodeSynced || state.lastWrite.IsZero() {
		t.Errorf("sync record = %+v", state)
	}
}

// TestOpencodeSyncRetriesAreBounded: one edit buys three retries, then the
// cadence tick alone keeps trying.
func TestOpencodeSyncRetriesAreBounded(t *testing.T) {
	s, scripts, logs, path := newRelayEnv(t, `{"provider":{"zai-coding-plan":{"models":{"old":{"name":"Old"}}}}}`, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"zai/old"}}
	}, "zai")
	s.modelsCache.put("zai", []provider.Model{{ID: "old"}}, time.Now().Add(-2*modelsCatalogTTL))
	scripts["zai"].set([]provider.Model{{ID: "old"}}, false, true) // never fresh

	restore := opencodeRetryDelays
	opencodeRetryDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond}
	t.Cleanup(func() { opencodeRetryDelays = restore })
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

	// startup + three retries, then quiet: the tick alone continues
	waitForLog(t, logs, logLine("opencode models sync retry scheduled", "in", "30ms"))
	deadline := time.Now().Add(2 * time.Second)
	for scripts["zai"].hitCount() < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if got := scripts["zai"].hitCount(); got != 4 {
		t.Fatalf("catalog fetched %d times, want 4 (startup and three retries)", got)
	}
	if n := strings.Count(logs.String(), `msg="opencode models sync retry scheduled"`); n != 3 {
		t.Errorf("%d retries scheduled, want 3:\n%s", n, logs.String())
	}
	if n := strings.Count(logs.String(), `msg="opencode models sync deferred"`); n != 4 {
		t.Errorf("%d skips logged, want one per attempt:\n%s", n, logs.String())
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `"old":{"name":"Old"}`) {
		t.Fatalf("the block was edited on a stale listing:\n%s", raw)
	}
}

// TestOpencodeSyncWarnsAboutUnfrontedCustomProviders pins F9's warning: a
// custom provider with accounts and no relay block is named once, with the
// entry that fronts it.
func TestOpencodeSyncWarnsAboutUnfrontedCustomProviders(t *testing.T) {
	s, _, logs, _ := newRelayEnv(t, `{"provider":{}}`, func(c *config.Config) {
		c.CustomProviders = map[string]config.CustomProvider{"acme": {BaseURL: "https://acme.test/v1"}}
	}, "acme", "codex")
	s.syncOpencodeModels(t.Context(), "startup")
	s.syncOpencodeModels(t.Context(), "catalog refresh")
	logged := logs.String()
	if n := strings.Count(logged, logLine("relay block not fronted; set t3.opencode_blocks.acme", "provider", "acme")); n != 1 {
		t.Errorf("warning logged %d times, want once:\n%s", n, logged)
	}
	if strings.Contains(logged, "t3.opencode_blocks.codex") {
		t.Errorf("a provider opencode fronts through its own driver was named:\n%s", logged)
	}
	// Without a relay config there is nothing to front, so nothing is named.
	s, _, logs, _ = newRelayEnv(t, "", func(c *config.Config) {
		c.T3.OpencodeConfig = ""
		c.CustomProviders = map[string]config.CustomProvider{"acme": {BaseURL: "https://acme.test/v1"}}
	}, "acme")
	s.syncOpencodeModels(t.Context(), "startup")
	if logged := logs.String(); strings.Contains(logged, "relay block not fronted") {
		t.Errorf("warned without a relay config:\n%s", logged)
	}
}

// TestOpencodeSyncStraysNeedAWholeListing: a custom provider keeps a catalog
// per credential, so with several accounts the listing is one account's
// view. Absence from it proves nothing, and no entry is judged a stray on
// it - by the sync, by the report or by the on-demand prune.
func TestOpencodeSyncStraysNeedAWholeListing(t *testing.T) {
	const original = `{"provider":{"acme-block":{"models":{"live":{"name":"Live"},"hand-placed":{"name":"Hand"}}}}}`
	newEnv := func(t *testing.T, accounts int) (*Server, http.Handler, map[string]*catalogScript, string) {
		t.Helper()
		s, scripts, _, path := newRelayEnv(t, original, func(c *config.Config) {
			c.CustomProviders = map[string]config.CustomProvider{"acme": {BaseURL: "https://acme.test/v1"}}
			c.T3.OpencodeBlocks = map[string]string{"acme": "acme-block"}
			for i := 1; i < accounts; i++ {
				c.Accounts = append(c.Accounts, config.Account{ID: fmt.Sprintf("acme-%d", i), Provider: "acme", AuthFile: c.Accounts[0].AuthFile})
			}
		}, "acme")
		scripts["acme"].set([]provider.Model{{ID: "live"}}, false, false)
		return s, adminMux(s), scripts, path
	}

	s, h, _, path := newEnv(t, 2)
	s.syncOpencodeModels(t.Context(), "test")
	if raw, _ := os.ReadFile(path); string(raw) != original {
		t.Fatalf("a stray was judged on one account's view:\n%s", raw)
	}
	blocks := requestT3OpencodeBlocks(t, s)
	if len(blocks) != 1 || !strings.Contains(string(blocks[0]), `"catalog_partial":true`) {
		t.Fatalf("payload = %s, want catalog_partial", blocks)
	}
	if reply := getAdminModels(t, h); len(reply.RelayStrays) != 0 {
		t.Errorf("strays reported on a partial listing: %v", reply.RelayStrays)
	}
	if code, _ := doAdmin(t, h, gatewayTestSecret, http.MethodDelete, "/api/admin/models/relay-strays", `{"block":"acme-block","ids":["hand-placed"]}`); code != http.StatusConflict {
		t.Errorf("prune on a partial listing = %d, want 409", code)
	}

	// With the provider's only account the listing is the whole catalog.
	s, _, _, path = newEnv(t, 1)
	s.syncOpencodeModels(t.Context(), "test")
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "hand-placed") {
		t.Fatalf("the stray survived a whole listing:\n%s", raw)
	}
	if blocks := requestT3OpencodeBlocks(t, s); strings.Contains(string(blocks[0]), "catalog_partial") {
		t.Fatalf("a single-account listing is marked partial: %s", blocks)
	}
}
