package server

import (
	"context"
	"encoding/json"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCatalogDetailsProjectSuppliedFactsOnly(t *testing.T) {
	tests := []struct {
		name, raw string
		want      modelDetails
	}{
		{"codex catalog", `{"display_name":"Coding model","context_window":500000,"supported_reasoning_levels":[{"effort":"low"},{"effort":"max"},{"effort":"max"},{"effort":""}],"secret":"never exposed"}`, modelDetails{DisplayName: "Coding model", ContextWindow: 500000, ReasoningLevels: []string{"low", "max"}}},
		{"claude fallback", `{"display_name":"Writing model","context_window":200000}`, modelDetails{DisplayName: "Writing model", ContextWindow: 200000}},
		{"unknown facts", `{"name":"not a display name","context_window":-1,"price":5}`, modelDetails{}},
		{"invalid source", `{`, modelDetails{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := detailsFromCatalog(json.RawMessage(tt.raw), false)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("details = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCatalogDetailsGateResponsesCapabilities(t *testing.T) {
	raw := json.RawMessage(`{"display_name":"Legacy","context_window":100000,"supported_reasoning_levels":[{"effort":"high"}]}`)
	got := detailsFromCatalog(raw, true)
	if !reflect.DeepEqual(got, modelDetails{DisplayName: "Legacy", ContextWindow: 100000}) {
		t.Fatalf("gated details = %+v, want no reasoning levels", got)
	}
}

func TestAdminCatalogFactsKeepProviderOwnership(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	if _, err := s.cfg.Edit(func(c *config.Config) { c.Models = &config.Models{Hidden: []string{"codex/shared"}} }); err != nil {
		t.Fatal(err)
	}
	rows := []mergedModel{
		{ID: "shared", Provider: "codex", Raw: json.RawMessage(`{"display_name":"Coding","context_window":500000}`)},
		{ID: "shared", Provider: "claude", Raw: json.RawMessage(`{"display_name":"Writing","context_window":200000}`)},
	}
	got := s.modelsState(rows)
	if got.Models[0].Visible || !got.Models[1].Visible {
		t.Fatalf("provider visibility changed: %+v", got.Models)
	}
	if got.Models[0].DisplayName != "Coding" || got.Models[1].ContextWindow != 200000 {
		t.Fatalf("provider facts crossed rows: %+v", got.Models)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"display_name":"Coding"`) {
		t.Fatalf("admin facts missing: %s", encoded)
	}
}

// TestResponsesChatPassthruFromConfig pins the CP-08 gate trigger: only a
// definition that serves Responses through the legacy chat translation (the
// tinygrad compatibility identity) suppresses advertised capabilities.
func TestResponsesChatPassthruFromConfig(t *testing.T) {
	s := t3TestServer(t, `
custom_providers:
  tinygrad:
    base_url: https://acme.test/v1
    responses_compat: chat-passthrough
`)
	if !responsesChatPassthru(s.cfg.Current(), "tinygrad") {
		t.Error("tinygrad passthrough definition did not gate capabilities")
	}
	if responsesChatPassthru(s.cfg.Current(), "codex") {
		t.Error("built-in provider was gated as passthrough")
	}
	if responsesChatPassthru(nil, "tinygrad") {
		t.Error("nil config must not gate")
	}
}

// TestModelVisibilityFromConfigSelectors pins the shared grammar the admin
// list, the panel rows and both syncs read: a known first segment qualifies
// one provider, "*/model" forces a global id, an unknown first segment is
// part of a bare id, and the same id on two providers is independent.
func TestModelVisibilityFromConfigSelectors(t *testing.T) {
	s := t3TestServer(t, `
models:
  hidden:
    - codex/gpt-5.5
    - "*/codex/alias-id"
    - anthropic/claude-4
`)
	cfg := s.cfg.Current()
	vis := modelVisibilityFromConfig(cfg)

	if !vis.rowHidden("codex", "gpt-5.5") {
		t.Error("direct qualifier did not hide codex's row")
	}
	if vis.rowHidden("opencode-go", "gpt-5.5") {
		t.Error("direct qualifier leaked to another provider's same id")
	}
	// The forced-global form hides an id whose first segment is a provider.
	if !vis.rowHidden("opencode-go", "codex/alias-id") {
		t.Error("*/ selector did not hide the id globally")
	}
	// An unknown first segment is part of a bare id, hidden everywhere.
	if !vis.rowHidden("codex", "anthropic/claude-4") || !vis.rowHidden("claude", "anthropic/claude-4") {
		t.Error("bare slashed id was not treated globally")
	}
}

type catalogFactsProvider struct{ relayProvider }

func (p catalogFactsProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return []provider.Model{{ID: "sample", Raw: json.RawMessage(`{"slug":"sample","display_name":"Catalog name","context_window":200000,"supported_reasoning_levels":[{"effort":"high"}]}`)}}, nil
}
func TestProviderCatalogPreservesFactsOnWire(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	s.providers["codex"] = catalogFactsProvider{relayProvider{name: "codex"}}
	s.pool = pool.New(s.cfg, s.providers, nil)
	rows, err := s.providerCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	state := s.modelsState(rows)
	if len(state.Models) != 1 || state.Models[0].DisplayName != "Catalog name" || state.Models[0].ContextWindow != 200000 || !reflect.DeepEqual(state.Models[0].ReasoningLevels, []string{"high"}) {
		t.Fatalf("catalog facts lost: %+v", state)
	}
	w := httptest.NewRecorder()
	s.handleModels(w, httptest.NewRequest("GET", "/v1/models", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "context_window") || !strings.Contains(w.Body.String(), "display_name") || !strings.Contains(w.Body.String(), `"slug":"sample"`) {
		t.Fatalf("wire listing changed: %d %s", w.Code, w.Body.String())
	}
}
