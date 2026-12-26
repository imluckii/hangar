package server

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

func t3TestServer(t *testing.T, yaml string, providers ...string) *Server {
	t.Helper()
	return t3TestServerLogged(t, slog.New(slog.NewTextHandler(os.Stderr, nil)), yaml, providers...)
}

// t3TestServerLogged is t3TestServer with a caller-owned log sink.
func t3TestServerLogged(t *testing.T, logger *slog.Logger, yaml string, providers ...string) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	provs := make(map[string]provider.Provider, len(providers))
	for _, p := range providers {
		provs[p] = nil
	}
	// Subscribe is only wired in New, so config edits here never sync.
	return &Server{cfg: mgr, providers: provs, logger: logger}
}

func TestT3ModelPreferences(t *testing.T) {
	const base = `
models:
  hidden:
    - codex/gpt-6.1-sol
    - zai/glm-5.3
    - opencode-go/muse-ember-1.0
    - glm-5.3-flashx
`
	provs := []string{"zai", "codex", "opencode-go", "tinygrad"}

	t.Run("blocks, hidden ids, no catalog loaded", func(t *testing.T) {
		s := t3TestServer(t, base, provs...)
		got := s.t3ModelPreferences(s.cfg.Current(), nil)["opencode"]
		if len(got.Blocks) != 2 {
			t.Fatalf("expected 2 fronted blocks, got %s", mustJSON(got))
		}
		byPrefix := map[string]t3Block{}
		for _, b := range got.Blocks {
			byPrefix[b.Prefix] = b
		}
		if zai := byPrefix["zai-coding-plan/"]; !jsonEq(zai.Hidden, []string{"glm-5.3", "glm-5.3-flashx"}) {
			t.Fatalf("zai block: %+v", zai)
		}
		if goBlock := byPrefix["opencode-go-relay/"]; !jsonEq(goBlock.Hidden, []string{"glm-5.3-flashx", "muse-ember-1.0"}) {
			t.Fatalf("opencode-go block: %+v", goBlock)
		}
		if _, fronted := byPrefix["tinygrad/"]; fronted {
			t.Fatalf("unmapped tinygrad must not be fronted: %s", mustJSON(got))
		}
		codex := s.t3ModelPreferences(s.cfg.Current(), nil)["codex"]
		if len(codex.Blocks) != 1 || codex.Blocks[0].Prefix != "" || !jsonEq(codex.Blocks[0].Hidden, []string{"glm-5.3-flashx", "gpt-6.1-sol"}) {
			t.Fatalf("codex: %s", mustJSON(codex))
		}
	})

	t.Run("a cached catalog never decides", func(t *testing.T) {
		// One account's listing is not the truth about what hangar serves;
		// the mirror must ignore it entirely.
		s := t3TestServer(t, base, provs...)
		s.modelsCache.put("zai", []provider.Model{{ID: "glm-5.3"}}, time.Now())
		for _, b := range s.t3ModelPreferences(s.cfg.Current(), nil)["opencode"].Blocks {
			if b.Prefix == "zai-coding-plan/" && !jsonEq(b.Hidden, []string{"glm-5.3", "glm-5.3-flashx"}) {
				t.Fatalf("zai block: %+v", b)
			}
		}
	})

	t.Run("legacy tinygrad mapping is explicit", func(t *testing.T) {
		// The migration writes t3.opencode_blocks.tinygrad: tinygrad. Only that
		// entry fronts the historical block; the id itself never does.
		s := t3TestServer(t, base+"\nt3:\n  opencode_blocks:\n    tinygrad: tinygrad\n", provs...)
		got := s.t3ModelPreferences(s.cfg.Current(), nil)["opencode"]
		byPrefix := map[string]t3Block{}
		for _, b := range got.Blocks {
			byPrefix[b.Prefix] = b
		}
		if tiny, ok := byPrefix["tinygrad/"]; !ok || !jsonEq(tiny.Hidden, []string{"glm-5.3-flashx"}) {
			t.Fatalf("legacy tinygrad block: %s", mustJSON(got))
		}
	})

	t.Run("opencode_blocks override and passthrough normalization", func(t *testing.T) {
		s := t3TestServer(t, base+"\nt3:\n  opencode_blocks:\n    zai: zai\n  opencode_passthrough: [\"ollama\", \"local/\"]\n", provs...)
		got := s.t3ModelPreferences(s.cfg.Current(), nil)["opencode"]
		for _, b := range got.Blocks {
			if b.Prefix == "zai-coding-plan/" {
				t.Fatalf("default prefix leaked through override: %+v", got.Blocks)
			}
		}
		if !contains(got.Passthrough, "ollama/") || !contains(got.Passthrough, "local/") {
			t.Fatalf("passthrough: %v", got.Passthrough)
		}
	})

	t.Run("no providers and no hidden list", func(t *testing.T) {
		s := t3TestServer(t, "{}\n")
		got := s.t3ModelPreferences(s.cfg.Current(), nil)
		if len(got["opencode"].Blocks) != 0 || len(got["codex"].Blocks) != 1 || len(got["codex"].Blocks[0].Hidden) != 0 {
			t.Fatalf("expected empty preferences, got %s", mustJSON(got))
		}
	})
}

func TestComputeT3Hidden(t *testing.T) {
	opencode := t3InstancePreferences{Blocks: []t3Block{
		{Prefix: "zai-coding-plan/", Hidden: []string{"glm-5.3"}},
		{Prefix: "opencode-go-relay/", Hidden: []string{"muse-ember-1.0"}},
	}, Passthrough: []string{"ollama/"}}
	listed := []string{
		"zai-coding-plan/glm-5.3",               // hidden on the panel
		"zai-coding-plan/glm-5.4",               // served
		"zai-coding-plan/glm-5.2-highspeed",     // models.dev junk hangar does not serve
		"opencode-go-relay/deepseek-v4.1-flash", // catalog unknown: untouched
		"opencode-go-relay/muse-ember-1.0",      // hidden on the panel
		"opencode-go/glm-5.3",                   // a catalog provider opencode grew: not hangar's
		"opencode/zen-free",                     // likewise
		"ollama/llama3",                         // passed through
	}
	got := computeT3Hidden(opencode, listed)
	want := []string{"opencode-go-relay/muse-ember-1.0", "opencode-go/glm-5.3", "opencode/zen-free", "zai-coding-plan/glm-5.3"}
	if !jsonEq(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}

	t.Run("bare-id driver: the whole instance is hangar's, only hidden ids go", func(t *testing.T) {
		codex := t3InstancePreferences{Blocks: []t3Block{{Hidden: []string{"gpt-6.1-sol"}}}}
		got := computeT3Hidden(codex, []string{"gpt-5.5", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra"})
		if !jsonEq(got, []string{"gpt-6.1-sol"}) {
			t.Fatalf("got %v", got)
		}
	})
}

func TestApplyT3HiddenFallback(t *testing.T) {
	t.Run("bare-id driver list is hangar's", func(t *testing.T) {
		got := applyT3HiddenFallback([]string{"gpt-user-hid"}, t3InstancePreferences{Blocks: []t3Block{{Hidden: []string{"gpt-6.1-sol"}}}})
		if !jsonEq(got, []string{"gpt-6.1-sol"}) {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("opencode keeps earlier verdicts on other blocks, reveals under its own", func(t *testing.T) {
		want := t3InstancePreferences{Blocks: []t3Block{{Prefix: "zai-coding-plan/", Hidden: []string{"glm-5.3"}}}}
		got := applyT3HiddenFallback([]string{"opencode-go/leak", "zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.4"}, want)
		if !jsonEq(got, []string{"opencode-go/leak", "zai-coding-plan/glm-5.3"}) {
			t.Fatalf("got %v", got)
		}
	})
}

func TestReadT3Listed(t *testing.T) {
	dir := t.TempDir()
	if readT3Listed(dir, "opencode") != nil {
		t.Fatal("missing cache must be unknown")
	}
	write := func(name, body string) { t.Helper(); os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600) }
	write("opencode.json", `{"status":"error","models":[{"slug":"a/b"}]}`)
	if readT3Listed(dir, "opencode") != nil {
		t.Fatal("a cache that is not ready must be unknown")
	}
	write("opencode.json", `{"status":"ready","models":[]}`)
	if readT3Listed(dir, "opencode") != nil {
		t.Fatal("an empty cache must be unknown")
	}
	write("opencode.json", `{"status":"ready","models":[{"slug":"a/b"},{"slug":"c/d"},{"slug":""}]}`)
	if got := readT3Listed(dir, "opencode"); !jsonEq(got, []string{"a/b", "c/d"}) {
		t.Fatalf("got %v", got)
	}
}

func TestSyncT3Preferences(t *testing.T) {
	const settings = `{
  "favorites": [{"provider": "opencode", "model": "zai-coding-plan/glm-5.4"}],
  "providerInstances": {
    "opencode": {"driver": "opencode", "enabled": true},
    "codex-work": {"driver": "codex", "enabled": true},
    "antigravity": {"driver": "antigravity", "enabled": true}
  },
  "providerModelPreferences": {
    "codex-work": {"hiddenModels": ["gpt-user-hid"], "modelOrder": ["gpt-6.2-sol"]},
    "opencode": {"hiddenModels": ["opencode/keepme", "zai-coding-plan/glm-5.4"], "modelOrder": []}
  },
  "pullRequestMergeMethod": "squash",
  "sidebarAutoSettleAfterDays": 7
}`
	const cfgYaml = `
models:
  hidden:
    - codex/gpt-6.1-sol
    - zai/glm-5.3
providers:
  tinygrad:
    base_url: https://llm.tinygrad.win/v1
t3:
  settings: SETTINGS_PATH
`
	// What t3 discovered: the curated five plus the catalog provider
	// opencode grew, and a models.dev model hangar does not serve.
	const opencodeCache = `{"status":"ready","checkedAt":"x","models":[
 {"slug":"opencode-go-relay/deepseek-v4.1-flash"},{"slug":"zai-coding-plan/glm-5.3-flash"},
 {"slug":"zai-coding-plan/glm-5.4"},{"slug":"tinygrad/qwen/Qwen3.8-Flash-Next"},
 {"slug":"zai-coding-plan/glm-5.3"},{"slug":"zai-coding-plan/glm-5.2-highspeed"},
 {"slug":"opencode-go/glm-5.3"},{"slug":"opencode-go/deepseek-v4.1-flash"}]}`
	const codexCache = `{"status":"ready","models":[{"slug":"gpt-5.5"},{"slug":"gpt-6.2-sol"},{"slug":"gpt-6.1-sol"},{"slug":"gpt-6.1-terra"}]}`

	newEnv := func(t *testing.T, content string, withCaches bool) (*Server, string) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "userdata", "settings.json")
		if content != "" {
			os.MkdirAll(filepath.Dir(path), 0o755)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s := t3TestServer(t, cfgYaml, "zai", "codex", "opencode-go", "tinygrad")
		caches := filepath.Join(dir, "caches")
		if withCaches {
			os.MkdirAll(caches, 0o755)
			os.WriteFile(filepath.Join(caches, "opencode.json"), []byte(opencodeCache), 0o600)
			os.WriteFile(filepath.Join(caches, "codex.json"), []byte(codexCache), 0o600)
		}
		if _, err := s.cfg.Edit(func(c *config.Config) { c.T3.Settings = path; c.T3.CacheDir = caches }); err != nil {
			t.Fatal(err)
		}
		return s, path
	}
	readPrefs := func(t *testing.T, path string) map[string]map[string]any {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("not valid JSON: %v\n%s", err, raw)
		}
		out := map[string]map[string]any{}
		for k, v := range got["providerModelPreferences"].(map[string]any) {
			out[k] = v.(map[string]any)
		}
		if got["pullRequestMergeMethod"] != "squash" || got["sidebarAutoSettleAfterDays"] != float64(7) || len(got["favorites"].([]any)) != 1 {
			t.Fatalf("unrelated settings changed: %v", got)
		}
		return out
	}

	t.Run("owns the picker: leaks and junk hidden, served models shown", func(t *testing.T) {
		s, path := newEnv(t, settings, true)
		s.syncT3Preferences("test")
		prefs := readPrefs(t, path)
		oc := prefs["opencode"]["hiddenModels"].([]any)
		// deepseek under the relay is listed but its catalog is not loaded,
		// so it is untouched and must NOT be hidden.
		// glm-5.2-highspeed is models.dev junk hangar does not serve, but with
		// no zai catalog loaded that cannot be judged, so it stays untouched.
		want := []any{"opencode-go/deepseek-v4.1-flash", "opencode-go/glm-5.3", "zai-coding-plan/glm-5.3"}
		if !jsonEq(oc, want) {
			t.Fatalf("opencode hiddenModels:\n got %v\nwant %v", oc, want)
		}
		if !jsonEq(prefs["opencode"]["modelOrder"], []any{}) {
			t.Fatalf("opencode modelOrder changed: %v", prefs["opencode"]["modelOrder"])
		}
		// codex: the CLI's built-in leftovers are not hangar's to judge.
		if !jsonEq(prefs["codex-work"]["hiddenModels"], []any{"gpt-6.1-sol"}) {
			t.Fatalf("codex hiddenModels: %v", prefs["codex-work"]["hiddenModels"])
		}
		if !jsonEq(prefs["codex-work"]["modelOrder"], []any{"gpt-6.2-sol"}) {
			t.Fatalf("codex modelOrder changed: %v", prefs["codex-work"]["modelOrder"])
		}
		if _, ok := prefs["antigravity"]; ok {
			t.Fatalf("unmanaged instance touched: %v", prefs)
		}
	})

	t.Run("a cached catalog never hides a served model", func(t *testing.T) {
		// Regression: a listing from a limited account once emptied the
		// picker of the main models. Cache contents must not matter.
		s, path := newEnv(t, settings, true)
		s.modelsCache.put("codex", []provider.Model{{ID: "gpt-6-luna"}}, time.Now())
		s.syncT3Preferences("test")
		prefs := readPrefs(t, path)
		for _, slug := range prefs["codex-work"]["hiddenModels"].([]any) {
			if slug == "gpt-6.2-sol" || slug == "gpt-6.2-astra" {
				t.Fatalf("a served model was hidden from a cached catalog: %v", prefs["codex-work"]["hiddenModels"])
			}
		}
	})

	t.Run("without a readable cache the fallback keeps earlier verdicts", func(t *testing.T) {
		s, path := newEnv(t, settings, false)
		s.syncT3Preferences("test")
		prefs := readPrefs(t, path)
		if !jsonEq(prefs["opencode"]["hiddenModels"], []any{"opencode/keepme", "zai-coding-plan/glm-5.3"}) {
			t.Fatalf("opencode hiddenModels: %v", prefs["opencode"]["hiddenModels"])
		}
	})

	t.Run("second sync is a no-op", func(t *testing.T) {
		s, path := newEnv(t, settings, true)
		s.syncT3Preferences("test")
		st1, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		s.syncT3Preferences("test")
		st2, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !st1.ModTime().Equal(st2.ModTime()) {
			t.Fatal("file rewritten on an unchanged sync")
		}
	})

	t.Run("revealing a model clears it", func(t *testing.T) {
		s, path := newEnv(t, settings, true)
		s.syncT3Preferences("test")
		if _, err := s.cfg.Edit(func(c *config.Config) { c.Models = nil }); err != nil {
			t.Fatal(err)
		}
		s.syncT3Preferences("test")
		prefs := readPrefs(t, path)
		if !jsonEq(prefs["opencode"]["hiddenModels"], []any{"opencode-go/deepseek-v4.1-flash", "opencode-go/glm-5.3"}) {
			t.Fatalf("opencode hiddenModels after reveal: %v", prefs["opencode"]["hiddenModels"])
		}
		if !jsonEq(prefs["codex-work"]["hiddenModels"], []any{}) {
			t.Fatalf("codex hiddenModels after reveal: %v", prefs["codex-work"]["hiddenModels"])
		}
	})

	t.Run("malformed settings file is left alone", func(t *testing.T) {
		s, path := newEnv(t, `{"providerInstances": [`, true)
		s.syncT3Preferences("test")
		raw, _ := os.ReadFile(path)
		if string(raw) != `{"providerInstances": [` {
			t.Fatalf("malformed file was modified: %s", raw)
		}
	})

	t.Run("missing settings file is skipped", func(t *testing.T) {
		s, path := newEnv(t, "", true)
		s.syncT3Preferences("test")
		if _, err := os.Stat(path); err == nil {
			t.Fatal("sync created a settings file")
		}
	})

	t.Run("disabled when no path configured", func(t *testing.T) {
		s := t3TestServer(t, "\nmodels:\n  hidden: [zai/glm-5.3]\n", "zai")
		s.syncT3Preferences("test") // must not panic or write
	})

	t.Run("creates a preferences record with modelOrder for a fresh instance", func(t *testing.T) {
		s, path := newEnv(t, `{"providerInstances": {"codex": {"driver": "codex"}}}`, true)
		s.syncT3Preferences("test")
		var got map[string]any
		raw, _ := os.ReadFile(path)
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		rec := got["providerModelPreferences"].(map[string]any)["codex"].(map[string]any)
		if !jsonEq(rec["hiddenModels"], []any{"gpt-6.1-sol"}) || !jsonEq(rec["modelOrder"], []any{}) {
			t.Fatalf("fresh record: %v", rec)
		}
	})
}

// TestOpencodePassthroughBlocks reads the operator's wiring: a block with a
// package or a base URL is passed through unless disabled_providers switches
// it off; a block that only curates model entries is not wiring.
func TestOpencodePassthroughBlocks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	const config = `{
  // the operator's own providers
  "provider": {
    "openhands": {"npm": "@ai-sdk/openai", "options": {"baseURL": "https://proxy.test", "apiKey": "fixture"}, "models": {}},
    "local": {"options": {"baseURL": "http://127.0.0.1:11434/v1"}},
    "sdk-only": {"npm": "@ai-sdk/openai-compatible"},
    "zai-coding-plan": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:8080/v1"}},
    "opencode": {"models": {"zen-free": {"status": "deprecated"}}},
    "empty-npm": {"npm": "", "options": {"baseURL": " "}},
    "xai": {"npm": "@ai-sdk/xai", "options": {"baseURL": "https://x.test"}}
  },
  "disabled_providers": ["xai"]
}
`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := opencodePassthroughBlocks(path); !jsonEq(got, []string{"local", "openhands", "sdk-only", "zai-coding-plan"}) {
		t.Fatalf("wired blocks = %v", got)
	}
	for name, content := range map[string]string{
		"absent":                   "",
		"malformed":                `{"provider": @}`,
		"no provider block":        `{"disabled_providers": []}`,
		"unreadable disabled list": `{"provider":{"a":{"npm":"x"}},"disabled_providers":["a", 7]}`,
		"no provider object":       `{"provider": 7}`,
	} {
		if name == "absent" {
			if opencodePassthroughBlocks(filepath.Join(dir, "missing.jsonc")) != nil {
				t.Errorf("a missing config implied passthrough blocks")
			}
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := opencodePassthroughBlocks(path); got != nil {
			t.Errorf("%s: implied %v", name, got)
		}
	}
	if opencodePassthroughBlocks("") != nil {
		t.Error("no path implied passthrough blocks")
	}
}

// TestSyncT3PreferencesImplicitPassthrough pins F1's root cause: a block the
// operator wired into the OpenCode config is passed through (not hidden)
// even though hangar does not front it, a keyless models.dev provider is
// still hidden and the hide is logged per block, and wiring a block later
// un-hides it with no edit to config.yaml - on the cache path and on the
// fallback path alike.
func TestSyncT3PreferencesImplicitPassthrough(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "userdata", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	// openhands/coder was hidden by an earlier hangar (before the wiring
	// was trusted); opencode/zen-free is a keyless leak a previous sync hid.
	writeSettings := func(hidden string) {
		t.Helper()
		if err := os.WriteFile(settings, []byte(`{"providerInstances":{"opencode":{"driver":"opencode"}},"providerModelPreferences":{"opencode":{"hiddenModels":[`+hidden+`],"modelOrder":[]}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(`"openhands/coder","opencode/zen-free","local/llama3"`)
	caches := filepath.Join(dir, "caches")
	if err := os.MkdirAll(caches, 0o755); err != nil {
		t.Fatal(err)
	}
	const cache = `{"status":"ready","checkedAt":"2026-12-26T10:00:00Z","models":[{"slug":"openhands/coder"},{"slug":"opencode/zen-free"},{"slug":"zai-coding-plan/glm-5.4"},{"slug":"local/llama3"}]}`
	if err := os.WriteFile(filepath.Join(caches, "opencode.json"), []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	opencode := filepath.Join(dir, "opencode.jsonc")
	// local is listed by t3 but not wired yet; openhands is wired.
	writeConfig := func(localWired bool) {
		t.Helper()
		local := `"local": {"models": {"llama3": {}}},`
		if localWired {
			local = `"local": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:11434/v1"}},`
		}
		raw := `{
  "provider": {
    "openhands": {"npm": "@ai-sdk/openai", "options": {"baseURL": "https://proxy.test", "apiKey": "fixture"}, "models": {}},
    ` + local + `
    "zai-coding-plan": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:8080/v1"}, "models": {}},
    "opencode": {"models": {"zen-free": {"status": "deprecated"}}}
  }
}
`
		if err := os.WriteFile(opencode, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(false)
	logs := &syncBuffer{}
	s := t3TestServerLogged(t, slog.New(slog.NewTextHandler(logs, nil)), "\nmodels:\n  hidden: [zai/glm-5.3]\nt3:\n  settings: "+settings+"\n  cache_dir: "+caches+"\n  opencode_config: "+opencode+"\n", "zai")
	s.syncT3Preferences("test")
	hidden := readT3Hidden(t, settings)
	// openhands is wired: passed through. opencode is keyless: hidden. local
	// is listed but not wired: hidden. zai's own block follows the hidden list.
	if !jsonEq(hidden, []any{"local/llama3", "opencode/zen-free", "zai-coding-plan/glm-5.3"}) {
		t.Fatalf("hiddenModels = %v", hidden)
	}
	logged := logs.String()
	for _, want := range []string{
		`msg="t3 picker: hid 1 slugs under unmanaged block opencode" block=opencode hidden=1`,
		`msg="t3 picker: hid 1 slugs under unmanaged block local" block=local hidden=1`,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("missing %q in:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "unmanaged block openhands") || strings.Contains(logged, "unmanaged block zai-coding-plan") {
		t.Errorf("a wired or fronted block was reported as unmanaged:\n%s", logged)
	}

	// An unchanged sync says nothing more and writes nothing.
	st, err := os.Stat(settings)
	if err != nil {
		t.Fatal(err)
	}
	s.syncT3Preferences("config reload")
	if again := logs.String(); strings.Count(again, "t3 picker:") != 2 {
		t.Errorf("an unchanged sync logged hides again:\n%s", again)
	}
	if next, _ := os.Stat(settings); !st.ModTime().Equal(next.ModTime()) {
		t.Error("an unchanged sync rewrote the settings file")
	}

	// The operator wires local: its slug is un-hidden on the next sync, with
	// no edit to config.yaml (the fingerprint covers the wiring).
	writeConfig(true)
	s.syncT3Preferences("t3 catalog changed")
	if hidden = readT3Hidden(t, settings); !jsonEq(hidden, []any{"opencode/zen-free", "zai-coding-plan/glm-5.3"}) {
		t.Fatalf("after wiring local, hiddenModels = %v", hidden)
	}

	// The fallback path (no readable cache) honors a passthrough too: a
	// slug under a passed-through block is un-hidden instead of keeping the
	// earlier verdict.
	writeSettings(`"ollama/llama3","opencode/zen-free"`)
	if err := os.Remove(filepath.Join(caches, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	s.syncT3Preferences("test")
	if hidden = readT3Hidden(t, settings); !jsonEq(hidden, []any{"ollama/llama3", "opencode/zen-free", "zai-coding-plan/glm-5.3"}) {
		t.Fatalf("fallback before the passthrough = %v", hidden)
	}
	if _, err := s.cfg.Edit(func(c *config.Config) { c.T3.OpencodePassthrough = []string{"ollama"} }); err != nil {
		t.Fatal(err)
	}
	s.syncT3Preferences("config reload")
	if hidden = readT3Hidden(t, settings); !jsonEq(hidden, []any{"opencode/zen-free", "zai-coding-plan/glm-5.3"}) {
		t.Fatalf("fallback after the passthrough = %v, want ollama/llama3 un-hidden", hidden)
	}
}

func readT3Hidden(t *testing.T, path string) []any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Prefs map[string]struct {
			Hidden []any `json:"hiddenModels"`
		} `json:"providerModelPreferences"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, raw)
	}
	if len(got.Prefs) == 0 {
		return []any{}
	}
	for _, rec := range got.Prefs {
		return rec.Hidden
	}
	return nil
}

func TestApplyT3HiddenFallbackPassthrough(t *testing.T) {
	want := t3InstancePreferences{Blocks: []t3Block{{Prefix: "zai-coding-plan/", Hidden: []string{"glm-5.3"}}}, Passthrough: []string{"ollama/"}}
	current := []string{"ollama/llama3", "opencode-go/leak", "zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.4"}
	if got := applyT3HiddenFallback(current, want); !jsonEq(got, []string{"opencode-go/leak", "zai-coding-plan/glm-5.3"}) {
		t.Fatalf("got %v, want the passed-through slug un-hidden and the rest kept", got)
	}
	// A bare-id driver is hangar's wholesale; passthrough does not apply.
	codex := t3InstancePreferences{Blocks: []t3Block{{Hidden: []string{"gpt-6.1-sol"}}}, Passthrough: []string{"ollama/"}}
	if got := applyT3HiddenFallback([]string{"gpt-user-hid", "ollama/x"}, codex); !jsonEq(got, []string{"gpt-6.1-sol"}) {
		t.Fatalf("bare-id driver = %v", got)
	}
}

func TestT3CacheCheckedAt(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "userdata", "settings.json")
	s := t3TestServer(t, "t3:\n  settings: "+settings+"\n  cache_dir: "+filepath.Join(dir, "caches")+"\n")
	cfg := s.cfg.Current()
	if !s.t3CacheCheckedAt(cfg).IsZero() {
		t.Fatal("no cache must read as never checked")
	}
	caches := s.t3CacheDir(cfg)
	if err := os.MkdirAll(caches, 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(caches, "opencode.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(cache, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"status":"ready","checkedAt":"2026-12-26T10:00:00Z","models":[]}`)
	if got := s.t3CacheCheckedAt(cfg); !got.Equal(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("checkedAt = %v", got)
	}
	write(`{"status":"ready","checkedAt":1793632800000,"models":[]}`)
	if got := s.t3CacheCheckedAt(cfg); !got.Equal(time.Unix(1793632800, 0)) {
		t.Fatalf("epoch milliseconds = %v", got)
	}
	write(`{"status":"ready","models":[]}`)
	info, err := os.Stat(cache)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.t3CacheCheckedAt(cfg); !got.Equal(info.ModTime()) {
		t.Fatalf("without checkedAt = %v, want the file's mtime %v", got, info.ModTime())
	}
}

func TestT3SameSet(t *testing.T) {
	if !t3SameSet([]string{"a", "b"}, []string{"b", "a"}) {
		t.Fatal("order must not matter")
	}
	if t3SameSet([]string{"a", "a"}, []string{"a"}) {
		t.Fatal("duplicates must matter")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonEq(a, b any) bool {
	return mustJSON(a) == mustJSON(b)
}
