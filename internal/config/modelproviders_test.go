package config

import (
	"strings"
	"testing"
)

// M17: routing.model_providers pins models to providers; providers.opencode-go
// carries the gateway base_url.

func TestModelProvidersParseAndValidate(t *testing.T) {
	cfg := mustParse(t, `
routing:
  model_providers:
    glm-5.3: opencode-go
    gpt-5.5: codex
`)
	if got := cfg.Routing.ModelProviders["glm-5.3"]; got != "opencode-go" {
		t.Errorf("glm-5.3 pinned to %q", got)
	}
	if got := cfg.Routing.ModelProviders["gpt-5.5"]; got != "codex" {
		t.Errorf("gpt-5.5 pinned to %q", got)
	}

	_, err := Parse([]byte(strings.TrimSpace(`
routing:
  model_providers:
    glm-5.3: anthropic
`)))
	if err == nil || !strings.Contains(err.Error(), "routing.model_providers") {
		t.Errorf("unknown provider should fail validation, got %v", err)
	}
}

func TestOpencodeGoProviderDefaults(t *testing.T) {
	cfg := mustParse(t, "{}")
	if got := cfg.Providers.OpencodeGo.BaseURL; got != "https://opencode.ai/zen/v1" {
		t.Errorf("providers.opencode-go.base_url default = %q", got)
	}
	cfg = mustParse(t, `
providers:
  opencode-go:
    base_url: http://gateway.internal/zen/v1
`)
	if got := cfg.Providers.OpencodeGo.BaseURL; got != "http://gateway.internal/zen/v1" {
		t.Errorf("providers.opencode-go.base_url override = %q", got)
	}
}
