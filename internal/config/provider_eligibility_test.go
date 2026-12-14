package config

import (
	"fmt"
	"strings"
	"testing"
)

func hasString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestProviderEligibilityDefaults(t *testing.T) {
	cfg := mustParse(t, "{}")
	// Codex and Claude run unless the operator turns them off.
	for _, id := range []string{"codex", "claude"} {
		if !cfg.ProviderEnabled(id) {
			t.Errorf("%s is off without a flag, want on by default", id)
		}
	}
	// The rest wait for an explicit opt-in.
	got := cfg.DisabledProviders()
	want := []string{"grok", "opencode-go", "zai"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("DisabledProviders = %v, want %v", got, want)
	}

	// An old YAML that mentions provider settings but no enabled key
	// follows the same defaults.
	legacy := mustParse(t, `
providers:
  codex:
    base_url: "https://codex.example.com"
  zai:
    base_url: "https://zai.example.com"
`)
	if !legacy.ProviderEnabled("codex") {
		t.Error("codex is off in a legacy config, want on by default")
	}
	if legacy.ProviderEnabled("zai") {
		t.Error("zai enabled by a legacy config")
	}

	// An explicit false is still the word that turns a default-on provider off.
	off := mustParse(t, "providers:\n  codex:\n    enabled: false\n  claude:\n    enabled: false\n")
	if off.ProviderEnabled("codex") || off.ProviderEnabled("claude") {
		t.Errorf("enabled: false ignored: DisabledProviders = %v", off.DisabledProviders())
	}
}

func TestProviderEligibilityMatrix(t *testing.T) {
	for _, id := range builtinEligibility {
		for _, tt := range []struct {
			name string
			yaml string
			want bool
		}{
			{"missing", "providers:\n  " + id + ":\n    base_url: \"https://example.com\"\n", defaultOnProviders[id]},
			{"false", "providers:\n  " + id + ":\n    enabled: false\n", false},
			{"true", "providers:\n  " + id + ":\n    enabled: true\n", true},
		} {
			t.Run(fmt.Sprintf("%s/%s", id, tt.name), func(t *testing.T) {
				cfg := mustParse(t, tt.yaml)
				if got := cfg.ProviderEnabled(id); got != tt.want {
					t.Errorf("ProviderEnabled(%q) = %v, want %v", id, got, tt.want)
				}
				disabled := cfg.DisabledProviders()
				contains := false
				for _, got := range disabled {
					if got == id {
						contains = true
					}
				}
				if contains == tt.want {
					t.Errorf("DisabledProviders = %v for enabled=%v", disabled, tt.want)
				}
			})
		}
	}
}

func TestProviderEligibilityMixedAndCustom(t *testing.T) {
	cfg := mustParse(t, `
providers:
  codex:
    enabled: true
  claude:
    enabled: true
  grok:
    enabled: false
  opencode-go:
    enabled: true
  zai:
    enabled: false
custom_providers:
  alpha:
    base_url: "https://alpha.example.com/v1"
`)
	if !cfg.ProviderEnabled("codex") || !cfg.ProviderEnabled("claude") || !cfg.ProviderEnabled("opencode-go") {
		t.Errorf("approved built-ins read as disabled: %v", cfg.DisabledProviders())
	}
	if cfg.ProviderEnabled("grok") || cfg.ProviderEnabled("zai") {
		t.Errorf("explicitly disabled built-ins read as enabled")
	}
	if got := cfg.DisabledProviders(); strings.Join(got, ",") != "grok,zai" {
		t.Errorf("DisabledProviders = %v, want [grok zai]", got)
	}
	if !cfg.ProviderEnabled("alpha") {
		t.Errorf("configured custom provider should be eligible")
	}
	if cfg.ProviderEnabled("missing") {
		t.Errorf("unknown provider read as enabled")
	}
}

func TestProviderEligibilityIsRestartOnly(t *testing.T) {
	before := mustParse(t, "{}")
	after := before.Clone()
	enabled := true
	after.Providers.Codex.Enabled = &enabled
	reasons := RestartReasons(before, after)
	if !hasString(reasons, "providers") {
		t.Errorf("RestartReasons = %v, missing providers", reasons)
	}
}
