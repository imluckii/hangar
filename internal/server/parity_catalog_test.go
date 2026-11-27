package server

import (
	"context"
	"testing"

	"github.com/imluckii/hangar/internal/provider"
)

type parityCatalogProvider struct {
	relayProvider
	models []provider.Model
}

func (p parityCatalogProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return p.models, nil
}

// TestParityCatalogCollisionFollowsNativeOwnership: native rules own
// collisions with no config. grok-4.7 is listed by both the native grok
// subscription and the opencode-go relay, so the grok gateway must own the
// merged catalog row and execution alike — the listing preserves the
// owner's native entry on the wire, and no request detours through the
// relay.
func TestParityCatalogCollisionFollowsNativeOwnership(t *testing.T) {
	h := newGrokFidelityHarness(t)
	ctx := context.Background()

	if owner := h.server.preferredChatProvider(ctx, "grok-4.7"); owner != "grok" {
		t.Fatalf("native owner = %q, want grok", owner)
	}
	var account provider.Account
	for _, a := range h.server.cfg.Current().Accounts {
		if a.Provider == "grok" {
			account = provider.Account{ID: a.ID, Provider: a.Provider, Label: a.Label, AuthFile: a.AuthFile}
			break
		}
	}
	models, err := h.server.providers["grok"].Models(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	grokEntry := ""
	for _, m := range models {
		if m.ID == "grok-4.7" {
			grokEntry = string(m.Raw)
		}
	}
	if grokEntry == "" {
		t.Fatal("grok catalog lacks grok-4.7")
	}
	w := h.request("GET", "/v1/models", "all-key", "")
	got, err := provider.CatalogModels(w.Body.Bytes(), "data", "id")
	if err != nil {
		t.Fatal(err)
	}
	actual := ""
	for _, m := range got {
		if m.ID == "grok-4.7" {
			actual = string(m.Raw)
		}
	}
	if w.Code != 200 || actual == "" || actual != grokEntry {
		t.Fatal("listing does not preserve the native owner's entry")
	}
	for _, endpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
		h.request("POST", endpoint, "all-key", `{"model":"grok-4.7","messages":[{"role":"user","content":"hello"}]}`)
	}
	if h.nativeCalls.Load() != 3 || h.otherCalls.Load() != 0 {
		t.Fatal("catalog owner and executor disagree")
	}
}
