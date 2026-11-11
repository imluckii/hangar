package server

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

type parityCatalogProvider struct {
	relayProvider
	models []provider.Model
}

func (p parityCatalogProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return p.models, nil
}

func TestParityCatalogCollisionMatchesRoutingPin(t *testing.T) {
	h := newGrokFidelityHarness(t)
	raw, err := os.ReadFile("testdata/parity/opencode-go/models.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	models, err := provider.CatalogModels([]byte(fixture.Body), "data", "id")
	if err != nil {
		t.Fatal(err)
	}
	base := h.server.providers["opencode-go"].(fidelityCatalogProvider).relayProvider
	h.server.providers["opencode-go"] = parityCatalogProvider{base, models}
	h.server.pool = pool.New(h.server.cfg, h.server.providers, nil)
	if _, err := h.server.cfg.Edit(func(c *config.Config) { c.Routing.ModelProviders = map[string]string{"grok-4.7": "opencode-go"} }); err != nil {
		t.Fatal(err)
	}
	w := h.request("GET", "/v1/models", "all-key", "")
	got, err := provider.CatalogModels(w.Body.Bytes(), "data", "id")
	if err != nil {
		t.Fatal(err)
	}
	var want, actual string
	for _, m := range models {
		if m.ID == "grok-4.7" {
			want = string(m.Raw)
		}
	}
	for _, m := range got {
		if m.ID == "grok-4.7" {
			actual = string(m.Raw)
		}
	}
	if w.Code != 200 || want == "" || actual != want {
		t.Fatal("listing does not preserve the routed owner's native entry")
	}
	for _, endpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
		h.request("POST", endpoint, "all-key", `{"model":"grok-4.7","messages":[{"role":"user","content":"hello"}]}`)
	}
	if h.nativeCalls.Load() != 0 || h.otherCalls.Load() != 3 {
		t.Fatal("catalog owner and executor disagree")
	}
}
