package config

import (
	"strings"
	"testing"
)

// M18: models.hidden — qualified "provider/model" hides one owner's row,
// a bare id hides that id everywhere; the list loads normalized.

func TestModelsHiddenParse(t *testing.T) {
	cfg := mustParse(t, `
models:
  hidden:
    - "gpt-6.1-sol"
    - "opencode-go/pulse-alpha-free"
`)
	want := []string{"gpt-6.1-sol", "opencode-go/pulse-alpha-free"}
	if got := cfg.HiddenModels(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("hidden = %v, want %v", got, want)
	}

	cfg = mustParse(t, "{}")
	if got := cfg.HiddenModels(); got != nil {
		t.Errorf("no models block should hide nothing, got %v", got)
	}
}

func TestModelsHiddenNormalizes(t *testing.T) {
	cfg := mustParse(t, `
models:
  hidden: ["  glm-5.3 ", "", "glm-5.3", "codex/gpt-5.5", "codex/gpt-5.5", ""]
`)
	want := []string{"codex/gpt-5.5", "glm-5.3"}
	if got := cfg.HiddenModels(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("normalized = %v, want %v", got, want)
	}

	// Only blanks and duplicates collapse to an empty (nil) list.
	cfg = mustParse(t, `
models:
  hidden: ["", "  "]
`)
	if got := cfg.HiddenModels(); got != nil {
		t.Errorf("blank list should normalize to nil, got %v", got)
	}
}

func TestModelsHiddenValidation(t *testing.T) {
	for name, yaml := range map[string]string{
		"missing model id": `
models:
  hidden: ["codex/"]
`,
		"empty segment after known provider": `
models:
  hidden: ["codex//gpt-5.5"]
`,
		"empty global model": `
models:
  hidden: ["*/"]
`,
	} {
		if _, err := Parse([]byte(strings.TrimSpace(yaml))); err == nil || !strings.Contains(err.Error(), "models.hidden") {
			t.Errorf("%s: want models.hidden validation error, got %v", name, err)
		}
	}
}

func TestModelsHiddenSlashGrammar(t *testing.T) {
	// An unknown first segment is part of a bare model id, not a provider.
	cfg := mustParse(t, `
models:
  hidden:
    - "qwen/Qwen3.8-Flash-Next"
    - "*/codex/gpt-5.5"
    - "anthropic/claude-4"
`)
	want := []string{"*/codex/gpt-5.5", "anthropic/claude-4", "qwen/Qwen3.8-Flash-Next"}
	if got := cfg.HiddenModels(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("hidden = %v, want %v", got, want)
	}
}

func TestModelsHiddenSurvivesClone(t *testing.T) {
	cfg := mustParse(t, `
models:
  hidden: ["opencode-go/pulse-alpha-free"]
`)
	clone := cfg.Clone()
	if got := clone.HiddenModels(); len(got) != 1 || got[0] != "opencode-go/pulse-alpha-free" {
		t.Errorf("clone lost hidden entries: %v", got)
	}
}

func TestIsKnownProvider(t *testing.T) {
	for _, name := range []string{"codex", "claude", "opencode-go", "tinygrad"} {
		if !IsKnownProvider(name) {
			t.Errorf("%q should be a known provider", name)
		}
	}
	for _, name := range []string{"", "anthropic", "openai", "gemini"} {
		if IsKnownProvider(name) {
			t.Errorf("%q should not be a known provider", name)
		}
	}
}

func TestBuiltinProviderIDsSorted(t *testing.T) {
	got := BuiltinProviderIDs()
	want := []string{"claude", "codex", "grok", "opencode-go", "zai"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("built-ins = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if BuiltinProviderIDs()[0] != "claude" {
		t.Errorf("BuiltinProviderIDs exposed its backing slice")
	}
}
