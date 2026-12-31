package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func productionShape(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "config-production-shape.yaml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(raw)
}

func TestProductionShapeFixtureParses(t *testing.T) {
	cfg := mustParse(t, productionShape(t))
	if len(cfg.Accounts) != 6 {
		t.Fatalf("accounts = %d, want 6", len(cfg.Accounts))
	}
	if cfg.Providers.Tinygrad.BaseURL != LegacyTinygradBaseURL {
		t.Errorf("legacy tinygrad base = %q", cfg.Providers.Tinygrad.BaseURL)
	}
	if got := cfg.HiddenModels(); len(got) != 3 {
		t.Errorf("hidden = %v, want 3 entries", got)
	}
	if got := cfg.ModelContextWindows()["tinygrad/qwen/Qwen3.8-Flash-Next"]; got != 262144 {
		t.Errorf("context pin = %d", got)
	}
	effective := cfg.EffectiveCustomProviders()
	tiny, ok := effective[LegacyTinygradProvider]
	if !ok {
		t.Fatalf("legacy identity missing from %v", effective)
	}
	if tiny.Label != "Tinygrad" || tiny.BaseURL != LegacyTinygradBaseURL ||
		tiny.Auth != CustomProviderAuthBearer || tiny.Quota != CustomProviderQuotaNone ||
		tiny.ResponsesCompat != ResponsesCompatChatPassthru {
		t.Errorf("synthesized tinygrad = %+v", tiny)
	}
	if !cfg.KnownProvider("tinygrad") || !cfg.KnownProvider("codex") || cfg.KnownProvider("nope") {
		t.Errorf("KnownProvider grammar wrong")
	}
	for _, id := range []string{"codex", "claude", "grok", "opencode-go", "zai"} {
		if !cfg.ProviderEnabled(id) {
			t.Errorf("production shape should opt %s in", id)
		}
	}
	if got := cfg.DisabledProviders(); len(got) != 0 {
		t.Errorf("production shape disabled = %v", got)
	}
}

func TestEffectiveCustomProviderMatchesDirectory(t *testing.T) {
	legacy := mustParse(t, productionShape(t))
	custom := mustParse(t, productionShape(t))
	custom.CustomProviders = map[string]CustomProvider{
		"acme":                 {BaseURL: "https://acme.example/v1"},
		LegacyTinygradProvider: {BaseURL: "https://explicit.example/v1"},
	}
	for _, cfg := range []*Config{nil, {}, legacy, custom} {
		directory := cfg.EffectiveCustomProviders()
		for _, id := range []string{"acme", LegacyTinygradProvider, "codex", "missing"} {
			got, ok := cfg.EffectiveCustomProvider(id)
			want, exists := directory[id]
			if ok != exists || !reflect.DeepEqual(got, want) {
				t.Errorf("lookup %q = %+v, %v, want %+v, %v", id, got, ok, want, exists)
			}
		}
	}
}

func TestProductionShapeDualSchemaExplicitWins(t *testing.T) {
	raw := strings.Replace(productionShape(t),
		"  tinygrad:\n    base_url: \"https://llm.tinygrad.win/v1\"\n",
		"  tinygrad:\n    base_url: \"https://legacy.example.com/v1\"\n",
		1,
	)
	raw = strings.Replace(raw, "providers:\n",
		"custom_providers:\n  tinygrad:\n    label: Migrated Tinygrad\n    base_url: \"https://custom.example.com/v1\"\n    auth: x-api-key\n    quota: openai-headers\nproviders:\n",
		1,
	)
	cfg := mustParse(t, raw)
	if cfg.Providers.Tinygrad.BaseURL != "https://legacy.example.com/v1" {
		t.Errorf("legacy block no longer parses: %+v", cfg.Providers.Tinygrad)
	}
	tiny := cfg.EffectiveCustomProviders()["tinygrad"]
	if tiny.Label != "Migrated Tinygrad" || tiny.BaseURL != "https://custom.example.com/v1" ||
		tiny.Auth != CustomProviderAuthXAPIKey || tiny.Quota != CustomProviderQuotaHeaders {
		t.Errorf("explicit custom entry did not win: %+v", tiny)
	}

	// Both schemas survive a save while the legacy block is still present.
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if disk.EffectiveCustomProviders()["tinygrad"].BaseURL != "https://custom.example.com/v1" {
		t.Errorf("round trip lost the explicit entry: %+v", disk.CustomProviders)
	}
}

// TestResponsesCompatNativeAcceptedForAnyID pins the two Responses modes:
// native is any operator's to declare and survives a save, while the
// chat-passthrough translation stays closed to the tinygrad migration.
func TestResponsesCompatNativeAcceptedForAnyID(t *testing.T) {
	raw := strings.Replace(productionShape(t), "models:\n",
		"custom_providers:\n  acme:\n    label: Acme\n    base_url: \"https://gateway.example/v1\"\n    auth: bearer\n    responses_compat: native\n    models:\n      - gpt-x\nmodels:\n", 1)
	cfg := mustParse(t, raw)
	acme := cfg.EffectiveCustomProviders()["acme"]
	if acme.ResponsesCompat != ResponsesCompatNative {
		t.Fatalf("native lost: %q", acme.ResponsesCompat)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := disk.EffectiveCustomProviders()["acme"].ResponsesCompat; got != ResponsesCompatNative {
		t.Errorf("round trip: responses_compat = %q, want native", got)
	}
	bad := strings.Replace(raw, "responses_compat: native", "responses_compat: chat-passthrough", 1)
	if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), "tinygrad") {
		t.Errorf("chat-passthrough on acme should be refused with the migration hint, got %v", err)
	}
	// A gateway may keep its Responses API under another prefix (Neon AI
	// Gateway: chat /v1, Responses /openai/v1); the prefix is read only in
	// native mode and must be a destination like base_url.
	split := strings.Replace(raw, "    responses_compat: native\n",
		"    responses_compat: native\n    responses_base_url: \"https://gateway.example/openai/v1/\"\n", 1)
	splitCfg := mustParse(t, split)
	if got := splitCfg.EffectiveCustomProviders()["acme"].ResponsesBaseURL; got != "https://gateway.example/openai/v1" {
		t.Errorf("responses_base_url = %q, want the trimmed prefix", got)
	}
	splitPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(splitPath, splitCfg); err != nil {
		t.Fatal(err)
	}
	splitDisk, err := Load(splitPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := splitDisk.EffectiveCustomProviders()["acme"].ResponsesBaseURL; got != "https://gateway.example/openai/v1" {
		t.Errorf("round trip: responses_base_url = %q", got)
	}
	plain := strings.Replace(split, "    responses_compat: native\n", "", 1)
	if _, err := Parse([]byte(plain)); err == nil || !strings.Contains(err.Error(), "only read with responses_compat") {
		t.Errorf("responses_base_url without native should be refused, got %v", err)
	}
	insecure := strings.Replace(split, "https://gateway.example/openai/v1/", "http://gateway.example/openai/v1/", 1)
	if _, err := Parse([]byte(insecure)); err == nil || !strings.Contains(err.Error(), "responses_base_url") {
		t.Errorf("plain http responses_base_url should be refused as responses_base_url, got %v", err)
	}
}

func TestProductionShapeCustomOnlyMigrationOmitsLegacy(t *testing.T) {
	// The operator rewrote providers.tinygrad into custom_providers.tinygrad
	// while keeping every account, key pin, hidden entry and context pin.
	raw := strings.Replace(productionShape(t),
		"  tinygrad:\n    base_url: \"https://llm.tinygrad.win/v1\"\n",
		"",
		1,
	)
	raw = strings.Replace(raw, "models:\n",
		"custom_providers:\n  tinygrad:\n    label: Tinygrad\n    base_url: \"https://llm.tinygrad.win/v1\"\n    auth: bearer\n    quota: none\n    responses_compat: chat-passthrough\nmodels:\n",
		1,
	)
	cfg := mustParse(t, raw)
	if cfg.Providers.Tinygrad != (TinygradSettings{}) {
		t.Fatalf("legacy block should be absent, got %+v", cfg.Providers.Tinygrad)
	}
	if cfg.EffectiveCustomProviders()["tinygrad"].ResponsesCompat != ResponsesCompatChatPassthru {
		t.Errorf("explicit tinygrad lost responses compat")
	}

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(disk, &doc); err != nil {
		t.Fatal(err)
	}
	providers, _ := doc["providers"].(map[string]any)
	if _, present := providers["tinygrad"]; present {
		t.Errorf("migrated save resurrected providers.tinygrad:\n%s", disk)
	}
	custom, _ := doc["custom_providers"].(map[string]any)
	if _, present := custom["tinygrad"]; !present {
		t.Errorf("migrated save dropped custom_providers.tinygrad:\n%s", disk)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reloaded migrated config: %v", err)
	}
	if reloaded.EffectiveCustomProviders()["tinygrad"].BaseURL != LegacyTinygradBaseURL {
		t.Errorf("reloaded explicit tinygrad = %+v", reloaded.CustomProviders)
	}
}

func TestLegacyTinygradSynthesis(t *testing.T) {
	// An empty legacy block still means "the old tinygrad identity is in
	// use"; the base falls back to the compiled default.
	cfg := mustParse(t, "providers:\n  tinygrad: {}\n")
	tiny, ok := cfg.EffectiveCustomProviders()[LegacyTinygradProvider]
	if !ok {
		t.Fatalf("empty legacy block did not synthesize tinygrad: %+v", cfg.EffectiveCustomProviders())
	}
	if tiny.BaseURL != LegacyTinygradBaseURL || tiny.Label != "Tinygrad" {
		t.Errorf("synthesized = %+v", tiny)
	}

	// Nothing legacy and no custom providers means an empty resolver, not a
	// phantom tinygrad.
	if got := mustParse(t, "{}").EffectiveCustomProviders(); got != nil {
		t.Errorf("empty config custom providers = %+v", got)
	}

	// A custom-only tinygrad entry with an omitted label gets the id.
	explicit := mustParse(t, "custom_providers:\n  tinygrad:\n    base_url: \"https://llm.tinygrad.win/v1\"\n")
	if got := explicit.EffectiveCustomProviders()["tinygrad"].Label; got != "tinygrad" {
		t.Errorf("explicit tinygrad label = %q, want id", got)
	}

	// Saving a config with no legacy block must not add one back.
	out, err := Marshal(mustParse(t, "{}"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if providers, _ := doc["providers"].(map[string]any); providers != nil {
		if _, present := providers["tinygrad"]; present {
			t.Errorf("empty config marshal wrote providers.tinygrad:\n%s", out)
		}
	}
}

func TestCustomProviderDefaultsAndTwoProviderRoundTrip(t *testing.T) {
	cfg := mustParse(t, `
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1/"
  beta:
    label: Beta Gateway
    base_url: "https://beta.example.com/openai/v1"
    auth: x-api-key
    models: ["beta-large", "beta-small"]
    context_windows:
      beta-large: 200000
    quota: openai-headers
`)
	alpha := cfg.CustomProviders["alpha"]
	if alpha.Label != "alpha" || alpha.Auth != CustomProviderAuthBearer ||
		alpha.Quota != CustomProviderQuotaNone || alpha.BaseURL != "https://alpha.example.com/v1" {
		t.Errorf("alpha defaults = %+v", alpha)
	}
	beta := cfg.CustomProviders["beta"]
	if beta.Label != "Beta Gateway" || beta.Auth != CustomProviderAuthXAPIKey ||
		beta.Quota != CustomProviderQuotaHeaders || beta.BaseURL != "https://beta.example.com/openai/v1" {
		t.Errorf("beta explicit values = %+v", beta)
	}
	if !cfg.KnownProvider("alpha") || !cfg.KnownProvider("beta") {
		t.Errorf("custom ids are not known providers")
	}

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.CustomProviders, loaded.CustomProviders) {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", loaded.CustomProviders, cfg.CustomProviders)
	}
}

func TestCustomProviderValidation(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{"reserved builtin", `
custom_providers:
  codex: {base_url: "https://x.example.com/v1"}
`, "reserved"},
		{"reserved anthropic", `
custom_providers:
  anthropic: {base_url: "https://x.example.com/v1"}
`, "reserved"},
		{"invalid id case", `
custom_providers:
  Bad_ID: {base_url: "https://x.example.com/v1"}
`, "must match"},
		{"leading hyphen", `
custom_providers:
  -bad: {base_url: "https://x.example.com/v1"}
`, "must match"},
		{"missing base", `
custom_providers:
  alpha: {}
`, "base_url"},
		{"userinfo", `
custom_providers:
  alpha: {base_url: "https://user:pass@example.com/v1"}
`, "userinfo"},
		{"query", `
custom_providers:
  alpha: {base_url: "https://example.com/v1?x=1"}
`, "query"},
		{"fragment", `
custom_providers:
  alpha: {base_url: "https://example.com/v1#frag"}
`, "fragment"},
		{"non http", `
custom_providers:
  alpha: {base_url: "ftp://example.com/v1"}
`, "scheme"},
		{"bad port", `
custom_providers:
  alpha: {base_url: "https://example.com:99999/v1"}
`, "port"},
		{"public http", `
custom_providers:
  alpha: {base_url: "http://example.com/v1"}
`, "https"},
		{"private https without opt in", `
custom_providers:
  alpha: {base_url: "https://10.0.0.2/v1"}
`, "allow_private"},
		{"loopback https without opt in", `
custom_providers:
  alpha: {base_url: "https://127.0.0.1:8443/v1"}
`, "allow_private"},
		{"private http with opt in", `
custom_providers:
  alpha:
    base_url: "http://10.0.0.2/v1"
    allow_private: true
`, "loopback"},
		{"bad auth", `
custom_providers:
  alpha:
    base_url: "https://example.com/v1"
    auth: basic
`, "auth"},
		{"bad quota", `
custom_providers:
  alpha:
    base_url: "https://example.com/v1"
    quota: widgets
`, "quota"},
		{"responses compat on other id", `
custom_providers:
  alpha:
    base_url: "https://example.com/v1"
    responses_compat: chat-passthrough
`, "tinygrad"},
		{"bad responses compat", `
custom_providers:
  tinygrad:
    base_url: "https://example.com/v1"
    responses_compat: full
`, "responses_compat"},
		{"long label", `
custom_providers:
  alpha:
    label: "` + strings.Repeat("x", 81) + `"
    base_url: "https://example.com/v1"
`, "label"},
		{"nonpositive context window", `
custom_providers:
  alpha:
    base_url: "https://example.com/v1"
    context_windows: {model-a: 0}
`, "positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(strings.TrimSpace(tt.yaml)))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tt.want)
			}
		})
	}
}

func TestCustomProviderPrivateLoopbackHTTPAccepted(t *testing.T) {
	cfg := mustParse(t, `
custom_providers:
  alpha:
    base_url: "http://127.0.0.1:8081/v1"
    allow_private: true
  beta:
    base_url: "https://192.168.1.20/v1"
    allow_private: true
`)
	if len(cfg.CustomProviders) != 2 {
		t.Fatalf("custom providers = %+v", cfg.CustomProviders)
	}
}

func TestCustomProviderDuplicateYAMLKeysRejected(t *testing.T) {
	raw := `
custom_providers:
  alpha: {base_url: "https://a.example.com/v1"}
  alpha: {base_url: "https://b.example.com/v1"}
`
	if _, err := Parse([]byte(raw)); err == nil {
		t.Fatal("duplicate custom provider id was accepted")
	}
}

func TestCustomProviderStrictKeysAndClone(t *testing.T) {
	if _, err := Parse([]byte(`
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1"
    auth_header: Authorization
`)); err == nil || !strings.Contains(err.Error(), "auth_header") {
		t.Errorf("unknown custom provider field accepted: %v", err)
	}

	// The old providers.tinygrad key is still strict and still accepted.
	cfg := mustParse(t, "providers:\n  tinygrad:\n    base_url: \"https://old.example.com/v1\"\n")
	clone := cfg.Clone()
	clone.CustomProviders = map[string]CustomProvider{"alpha": {BaseURL: "https://alpha.example.com/v1"}}
	if cfg.CustomProviders != nil {
		t.Errorf("clone shares the custom provider map")
	}
	if cfg.Providers.Tinygrad.BaseURL != "https://old.example.com/v1" {
		t.Errorf("legacy block lost: %+v", cfg.Providers.Tinygrad)
	}
}

func TestCustomProvidersShareModelNames(t *testing.T) {
	cfg := mustParse(t, `
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1"
    models: ["shared-model"]
    context_windows: {shared-model: 100000}
  beta:
    base_url: "https://beta.example.com/v1"
    models: ["shared-model"]
    context_windows: {shared-model: 200000}
`)
	for _, provider := range []string{"alpha", "beta"} {
		sel, err := cfg.ParseModelSelector(provider + "/shared-model")
		if err != nil || sel.Provider != provider || sel.Model != "shared-model" {
			t.Errorf("%s selector = %+v, %v", provider, sel, err)
		}
	}
	if got := cfg.CustomProviders["alpha"].ContextWindows["shared-model"]; got != 100000 {
		t.Errorf("alpha pin = %d", got)
	}
	if got := cfg.CustomProviders["beta"].ContextWindows["shared-model"]; got != 200000 {
		t.Errorf("beta pin = %d", got)
	}
	bare, err := cfg.ParseModelSelector("shared-model")
	if err != nil || bare.Provider != "" || bare.Model != "shared-model" {
		t.Errorf("bare selector = %+v, %v", bare, err)
	}
}

func TestParseModelSelector(t *testing.T) {
	cfg := mustParse(t, `
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1"
`)
	tests := []struct {
		raw      string
		provider string
		model    string
		global   bool
	}{
		{"codex/gpt-5.5", "codex", "gpt-5.5", false},
		{"tinygrad/qwen/Qwen3.8-Flash-Next", "tinygrad", "qwen/Qwen3.8-Flash-Next", false},
		{"alpha/beta/Model", "alpha", "beta/Model", false},
		{"qwen/Qwen3.8-Flash-Next", "", "qwen/Qwen3.8-Flash-Next", false},
		{"anthropic/claude-4", "", "anthropic/claude-4", false},
		{"*/codex/gpt-5.5", "", "codex/gpt-5.5", true},
		{"*/qwen/Qwen3", "", "qwen/Qwen3", true},
		{"GPT-5.5", "", "GPT-5.5", false},
	}
	for _, tt := range tests {
		got, err := cfg.ParseModelSelector(tt.raw)
		if err != nil {
			t.Errorf("ParseModelSelector(%q): %v", tt.raw, err)
			continue
		}
		if got.Provider != tt.provider || got.Model != tt.model || got.Global != tt.global {
			t.Errorf("ParseModelSelector(%q) = %+v, want provider=%q model=%q global=%v",
				tt.raw, got, tt.provider, tt.model, tt.global)
		}
		if got.Qualified() != (tt.provider != "") {
			t.Errorf("Qualified(%q) = %v", tt.raw, got.Qualified())
		}
	}

	for _, raw := range []string{"", "   ", "codex/", "*/", "codex//gpt", "/model", "*/codex//gpt", "codex/gpt/"} {
		if _, err := cfg.ParseModelSelector(raw); err == nil {
			t.Errorf("ParseModelSelector(%q) accepted an invalid selector", raw)
		}
	}
}

func TestCustomProviderContextSelectorValidation(t *testing.T) {
	cfg := mustParse(t, `
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1"
models:
  context_windows:
    "alpha/model-a": 100000
    "alpha/model-b": 200000
`)
	if cfg.ModelContextWindows()["alpha/model-a"] != 100000 {
		t.Errorf("custom qualified pin = %v", cfg.ModelContextWindows())
	}
}
