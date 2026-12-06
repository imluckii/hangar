package config

import (
	"strings"
	"testing"
)

// models.context_windows: a window in tokens per catalog row, for vendors
// whose /models publishes none. Keys follow the hidden-list grammar
// (qualified "provider/model" pins one owner's row, a bare id every
// provider serving it); blanks and non-positive values are dropped on load.

func TestModelsContextWindowsParseAndNormalize(t *testing.T) {
	cfg := mustParse(t, `
models:
  context_windows:
    "tinygrad/zai-org/GLM-5.3-Flash": 524288
    " tinygrad/qwen/Qwen3.8-Flash-Next ": 262144
    "gpt-5.5": 272000
    "": 1000
    "codex/gpt-zero": 0
`)
	want := map[string]int64{
		"tinygrad/zai-org/GLM-5.3-Flash":   524288,
		"tinygrad/qwen/Qwen3.8-Flash-Next": 262144,
		"gpt-5.5":                          272000,
	}
	got := cfg.ModelContextWindows()
	if len(got) != len(want) {
		t.Fatalf("context_windows = %v, want %v", got, want)
	}
	for key, n := range want {
		if got[key] != n {
			t.Errorf("context_windows[%s] = %d, want %d", key, got[key], n)
		}
	}

	// No models block, no pins, no panic.
	if cfg := mustParse(t, "{}"); cfg.ModelContextWindows() != nil {
		t.Errorf("no models block should pin nothing, got %v", cfg.ModelContextWindows())
	}
	// Only droppable entries collapse to nil so Save drops the block.
	if cfg := mustParse(t, "models:\n  context_windows: {\"\": 1000, \"codex/x\": 0}\n"); cfg.ModelContextWindows() != nil {
		t.Errorf("dropped-only map should normalize to nil, got %v", cfg.ModelContextWindows())
	}
}

func TestModelsContextWindowsValidation(t *testing.T) {
	// An unknown first segment is a bare global id under the shared grammar.
	cfg := mustParse(t, "models:\n  context_windows:\n    \"anthropic/claude-4\": 200000\n")
	if got := cfg.ModelContextWindows()["anthropic/claude-4"]; got != 200000 {
		t.Errorf("bare slashed pin = %d, want 200000", got)
	}

	for _, raw := range []string{
		"models:\n  context_windows:\n    \"codex/\": 200000\n",
		"models:\n  context_windows:\n    \"codex//gpt\": 200000\n",
	} {
		if _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), "models.context_windows") {
			t.Errorf("want models.context_windows validation error, got %v", err)
		}
	}
}

func TestModelsContextWindowsSurviveClone(t *testing.T) {
	cfg := mustParse(t, "models:\n  context_windows: {\"tinygrad/zai-org/GLM-5.3-Flash\": 524288}\n")
	clone := cfg.Clone()
	if clone.ModelContextWindows()["tinygrad/zai-org/GLM-5.3-Flash"] != 524288 {
		t.Fatalf("clone lost the pin: %v", clone.ModelContextWindows())
	}
	clone.ModelContextWindows()["tinygrad/zai-org/GLM-5.3-Flash"] = 1
	if cfg.ModelContextWindows()["tinygrad/zai-org/GLM-5.3-Flash"] != 524288 {
		t.Errorf("clone shares the map with the original: %v", cfg.ModelContextWindows())
	}
}
