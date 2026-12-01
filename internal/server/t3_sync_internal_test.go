package server

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

func t3TestServer(t *testing.T, yaml string, providers ...string) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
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
		got := s.t3ModelPreferences()["opencode"]
		if len(got.Blocks) != 3 {
			t.Fatalf("expected 3 fronted blocks, got %s", mustJSON(got))
		}
		byPrefix := map[string]t3Block{}
		for _, b := range got.Blocks {
			byPrefix[b.Prefix] = b
		}
		if zai := byPrefix["zai-coding-plan/"]; !jsonEq(zai.Hidden, []string{"glm-5.3", "glm-5.3-flashx"}) || zai.Allowed != nil {
			t.Fatalf("zai block: %+v", zai)
		}
		if goBlock := byPrefix["opencode-go-relay/"]; !jsonEq(goBlock.Hidden, []string{"glm-5.3-flashx", "muse-ember-1.0"}) || goBlock.Allowed != nil {
			t.Fatalf("opencode-go block: %+v", goBlock)
		}
		if tiny := byPrefix["tinygrad/"]; !jsonEq(tiny.Hidden, []string{"glm-5.3-flashx"}) {
			t.Fatalf("tinygrad block: %+v", tiny)
		}
		codex := s.t3ModelPreferences()["codex"]
		if len(codex.Blocks) != 1 || codex.Blocks[0].Prefix != "" || !jsonEq(codex.Blocks[0].Hidden, []string{"glm-5.3-flashx", "gpt-6.1-sol"}) {
			t.Fatalf("codex: %s", mustJSON(codex))
		}
	})

	t.Run("loaded catalog becomes the allowed set", func(t *testing.T) {
		s := t3TestServer(t, base, provs...)
		s.modelsCache.put("zai", []provider.Model{{ID: "glm-5.3"}, {ID: "glm-5.3-flash"}, {ID: "glm-5.4"}, {ID: "glm-5.3-flashx"}}, time.Now())
		for _, b := range s.t3ModelPreferences()["opencode"].Blocks {
			if b.Prefix == "zai-coding-plan/" {
				if !jsonEq(b.Allowed, []string{"glm-5.3-flash", "glm-5.4"}) {
					t.Fatalf("zai allowed: %v", b.Allowed)
				}
				return
			}
		}
		t.Fatal("zai block missing")
	})

	t.Run("opencode_blocks override and passthrough normalization", func(t *testing.T) {
		s := t3TestServer(t, base+"\nt3:\n  opencode_blocks:\n    zai: zai\n  opencode_passthrough: [\"ollama\", \"local/\"]\n", provs...)
		got := s.t3ModelPreferences()["opencode"]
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
		got := s.t3ModelPreferences()
		if len(got["opencode"].Blocks) != 0 || len(got["codex"].Blocks) != 1 || len(got["codex"].Blocks[0].Hidden) != 0 {
			t.Fatalf("expected empty preferences, got %s", mustJSON(got))
		}
	})
}

func TestComputeT3Hidden(t *testing.T) {
	opencode := t3InstancePreferences{Blocks: []t3Block{
		{Prefix: "zai-coding-plan/", Hidden: []string{"glm-5.3"}, Allowed: []string{"glm-5.3-flash", "glm-5.4"}},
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
	want := []string{"opencode-go-relay/muse-ember-1.0", "opencode-go/glm-5.3", "opencode/zen-free", "zai-coding-plan/glm-5.2-highspeed", "zai-coding-plan/glm-5.3"}
	if !jsonEq(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}

	t.Run("bare-id driver hides what the CLI lists but hangar does not serve", func(t *testing.T) {
		codex := t3InstancePreferences{Blocks: []t3Block{{Hidden: []string{"gpt-6.1-sol"}, Allowed: []string{"gpt-6.2-sol", "gpt-6.1-terra"}}}}
		got := computeT3Hidden(codex, []string{"gpt-5.5", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra"})
		if !jsonEq(got, []string{"gpt-5.5", "gpt-6.1-sol"}) {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("unknown catalog hides only the hidden list", func(t *testing.T) {
		oc := t3InstancePreferences{Blocks: []t3Block{{Prefix: "zai-coding-plan/", Hidden: []string{"glm-5.3"}}}}
		got := computeT3Hidden(oc, []string{"zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.9"})
		if !jsonEq(got, []string{"zai-coding-plan/glm-5.3"}) {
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
		// codex: catalog not loaded -> only the hidden list decides.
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

	t.Run("a loaded catalog hides the CLI's built-in leftovers", func(t *testing.T) {
		s, path := newEnv(t, settings, true)
		s.modelsCache.put("codex", []provider.Model{{ID: "gpt-6.2-sol"}, {ID: "gpt-6.1-sol"}, {ID: "gpt-6.1-terra"}}, time.Now())
		s.modelsCache.put("opencode-go", []provider.Model{{ID: "deepseek-v4.1-flash"}, {ID: "muse-ember-1.0"}}, time.Now())
		s.modelsCache.put("zai", []provider.Model{{ID: "glm-5.3"}, {ID: "glm-5.3-flash"}, {ID: "glm-5.4"}}, time.Now())
		s.syncT3Preferences("test")
		prefs := readPrefs(t, path)
		if !jsonEq(prefs["codex-work"]["hiddenModels"], []any{"gpt-5.5", "gpt-6.1-sol"}) {
			t.Fatalf("codex hiddenModels: %v", prefs["codex-work"]["hiddenModels"])
		}
		if !jsonEq(prefs["opencode"]["hiddenModels"], []any{"opencode-go/deepseek-v4.1-flash", "opencode-go/glm-5.3", "zai-coding-plan/glm-5.2-highspeed", "zai-coding-plan/glm-5.3"}) {
			t.Fatalf("opencode hiddenModels: %v", prefs["opencode"]["hiddenModels"])
		}
		for _, slug := range prefs["opencode"]["hiddenModels"].([]any) {
			if slug == "opencode-go-relay/deepseek-v4.1-flash" {
				t.Fatalf("a served relay model was hidden: %v", prefs["opencode"]["hiddenModels"])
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
