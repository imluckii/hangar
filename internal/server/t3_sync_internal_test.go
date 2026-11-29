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
	mgr, err := config.NewManager(path, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		t.Fatal(err)
	}
	provs := make(map[string]provider.Provider, len(providers))
	for _, p := range providers {
		provs[p] = nil
	}
	return &Server{cfg: mgr, providers: provs, logger: slog.New(slog.NewTextHandler(os.Stderr, nil))}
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

	t.Run("defaults map every provider", func(t *testing.T) {
		s := t3TestServer(t, base, provs...)
		got := s.t3ModelPreferences()
		want := t3Preferences{
			"opencode": {
				Hidden:        []string{"opencode-go-relay/glm-5.3-flashx", "opencode-go-relay/muse-ember-1.0", "tinygrad/glm-5.3-flashx", "zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.3-flashx"},
				OwnedPrefixes: []string{"opencode-go-relay/", "tinygrad/", "zai-coding-plan/"},
			},
			"codex":       {Hidden: []string{"glm-5.3-flashx", "gpt-6.1-sol"}},
			"grok":        {Hidden: []string{"glm-5.3-flashx"}},
			"claudeAgent": {Hidden: []string{"glm-5.3-flashx"}},
		}
		if !jsonEq(got, want) {
			t.Fatalf("preferences:\n got %s\nwant %s", mustJSON(got), mustJSON(want))
		}
	})

	t.Run("opencode_blocks override", func(t *testing.T) {
		s := t3TestServer(t, base+"\nt3:\n  opencode_blocks:\n    zai: zai\n", provs...)
		got := s.t3ModelPreferences()["opencode"]
		if !contains(got.Hidden, "zai/glm-5.3") {
			t.Fatalf("zai override not applied: %v", got.Hidden)
		}
		if contains(got.Hidden, "zai-coding-plan/glm-5.3") {
			t.Fatalf("default prefix leaked through override: %v", got.Hidden)
		}
		if !contains(got.OwnedPrefixes, "zai/") || contains(got.OwnedPrefixes, "zai-coding-plan/") {
			t.Fatalf("owned prefixes: %v", got.OwnedPrefixes)
		}
	})

	t.Run("no providers and no hidden list", func(t *testing.T) {
		s := t3TestServer(t, "{}\n")
		got := s.t3ModelPreferences()
		if len(got["opencode"].Hidden) != 0 || len(got["opencode"].OwnedPrefixes) != 0 || len(got["codex"].Hidden) != 0 {
			t.Fatalf("expected empty preferences, got %s", mustJSON(got))
		}
	})
}

func TestApplyT3Hidden(t *testing.T) {
	t.Run("opencode keeps user hides outside owned prefixes", func(t *testing.T) {
		current := []string{"opencode/zen-model", "zai-coding-plan/glm-5.3", "zai-coding-plan/glm-5.4"}
		got := applyT3Hidden(current, t3InstancePreferences{
			Hidden:        []string{"zai-coding-plan/glm-5.3"},
			OwnedPrefixes: []string{"zai-coding-plan/", "opencode-go-relay/"},
		})
		want := []string{"opencode/zen-model", "zai-coding-plan/glm-5.3"}
		if !jsonEq(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
	})
	t.Run("bare-id driver list is replaced wholesale", func(t *testing.T) {
		got := applyT3Hidden([]string{"gpt-user-hid"}, t3InstancePreferences{Hidden: []string{"gpt-6.1-sol"}})
		if !jsonEq(got, []string{"gpt-6.1-sol"}) {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("revealing a model drops it", func(t *testing.T) {
		got := applyT3Hidden([]string{"zai-coding-plan/glm-5.3"}, t3InstancePreferences{Hidden: nil, OwnedPrefixes: []string{"zai-coding-plan/"}})
		if len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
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
	newEnv := func(t *testing.T, content string) (*Server, string) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		if content != "" {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s := t3TestServer(t, cfgYaml, "zai", "codex", "opencode-go")
		// Point the t3 settings path at the temp file through a config edit
		// (Subscribe is only wired in New, so nothing runs behind our back).
		if _, err := s.cfg.Edit(func(c *config.Config) { c.T3.Settings = path }); err != nil {
			t.Fatal(err)
		}
		return s, path
	}

	t.Run("writes managed instances and preserves everything else", func(t *testing.T) {
		s, path := newEnv(t, settings)
		s.syncT3Preferences("test")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("not valid JSON: %v\n%s", err, raw)
		}
		prefs := got["providerModelPreferences"].(map[string]any)
		oc := prefs["opencode"].(map[string]any)
		if !jsonEq(oc["hiddenModels"], []any{"opencode/keepme", "zai-coding-plan/glm-5.3"}) {
			t.Fatalf("opencode hiddenModels: %v", oc["hiddenModels"])
		}
		if !jsonEq(oc["modelOrder"], []any{}) {
			t.Fatalf("opencode modelOrder changed: %v", oc["modelOrder"])
		}
		cw := prefs["codex-work"].(map[string]any)
		if !jsonEq(cw["hiddenModels"], []any{"gpt-6.1-sol"}) {
			t.Fatalf("codex hiddenModels: %v", cw["hiddenModels"])
		}
		if !jsonEq(cw["modelOrder"], []any{"gpt-6.2-sol"}) {
			t.Fatalf("codex modelOrder changed: %v", cw["modelOrder"])
		}
		if _, ok := prefs["antigravity"]; ok {
			t.Fatalf("unmanaged instance touched: %v", prefs)
		}
		if got["pullRequestMergeMethod"] != "squash" || got["sidebarAutoSettleAfterDays"] != float64(7) {
			t.Fatalf("unrelated settings changed: %v / %v", got["pullRequestMergeMethod"], got["sidebarAutoSettleAfterDays"])
		}
		if fav := got["favorites"].([]any); len(fav) != 1 {
			t.Fatalf("favorites changed: %v", fav)
		}
	})

	t.Run("second sync is a no-op", func(t *testing.T) {
		s, path := newEnv(t, settings)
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
			t.Fatalf("file rewritten on an unchanged sync")
		}
	})

	t.Run("revealing a model clears it", func(t *testing.T) {
		s, path := newEnv(t, settings)
		s.syncT3Preferences("test")
		if _, err := s.cfg.Edit(func(c *config.Config) { c.Models = nil }); err != nil {
			t.Fatal(err)
		}
		s.syncT3Preferences("test")
		raw, _ := os.ReadFile(path)
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		prefs := got["providerModelPreferences"].(map[string]any)
		oc := prefs["opencode"].(map[string]any)
		if !jsonEq(oc["hiddenModels"], []any{"opencode/keepme"}) {
			t.Fatalf("opencode hiddenModels after reveal: %v", oc["hiddenModels"])
		}
		cw := prefs["codex-work"].(map[string]any)
		if !jsonEq(cw["hiddenModels"], []any{}) {
			t.Fatalf("codex hiddenModels after reveal: %v", cw["hiddenModels"])
		}
	})

	t.Run("malformed settings file is left alone", func(t *testing.T) {
		s, path := newEnv(t, `{"providerInstances": [`)
		s.syncT3Preferences("test")
		raw, _ := os.ReadFile(path)
		if string(raw) != `{"providerInstances": [` {
			t.Fatalf("malformed file was modified: %s", raw)
		}
	})

	t.Run("missing settings file is skipped", func(t *testing.T) {
		s, path := newEnv(t, "")
		s.syncT3Preferences("test")
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("sync created a settings file")
		}
	})

	t.Run("disabled when no path configured", func(t *testing.T) {
		s := t3TestServer(t, "\nmodels:\n  hidden: [zai/glm-5.3]\n", "zai")
		s.syncT3Preferences("test") // must not panic or write
	})

	t.Run("creates a preferences record with modelOrder for a fresh instance", func(t *testing.T) {
		s, path := newEnv(t, `{"providerInstances": {"codex": {"driver": "codex"}}}`)
		s.syncT3Preferences("test")
		raw, _ := os.ReadFile(path)
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		prefs := got["providerModelPreferences"].(map[string]any)
		rec := prefs["codex"].(map[string]any)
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
