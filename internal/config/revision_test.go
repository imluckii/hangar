package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

// A revision moves for every edit a draft could clobber and stays put for
// everything else (traffic, secrets, the round trip a Clone does).
func TestRevisionTracksMeaningfulChanges(t *testing.T) {
	base := &config.Config{}
	base.ApplyDefaults()
	base.Accounts = []config.Account{{ID: "a", Provider: "codex", Label: "Codex", AuthFile: "data/a.json"}}
	keyHash := strings.Repeat("ab", 32)
	base.APIKeys = []config.APIKey{{Name: "k", KeyHash: keyHash}}
	base.Admin.AuthMode = "gateway"
	base.Admin.GatewaySecret = strings.Repeat("ef", 16)
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	rev := config.Revision(base)
	if len(rev) != 16 {
		t.Fatalf("revision = %q, want 16 hex chars", rev)
	}

	// Stable: the same snapshot, and its Clone (the Edit pipeline's draft).
	if config.Revision(base) != rev || config.Revision(base.Clone()) != rev {
		t.Error("revision is not stable across the same snapshot and its clone")
	}

	// Traffic alone (last_used) is not a change.
	used := base.Clone()
	used.APIKeys[0].LastUsed = time.Now()
	if got := config.Revision(used); got != rev {
		t.Errorf("last_used moved the revision: %s -> %s", rev, got)
	}

	// A rotated secret is restored on save, so it does not count either.
	rotated := base.Clone()
	rotated.APIKeys[0].KeyHash = strings.Repeat("cd", 32)
	rotated.Admin.GatewaySecret = strings.Repeat("9a", 16)
	if got := config.Revision(rotated); got != rev {
		t.Errorf("a secret rotation moved the revision: %s -> %s", rev, got)
	}

	// Everything a draft overwrites does count.
	renamed := base.Clone()
	renamed.Accounts[0].Label = "Codex 2"
	added := base.Clone()
	added.Accounts = append(added.Accounts, config.Account{ID: "b", Provider: "codex", Label: "B", AuthFile: "data/b.json"})
	keyed := base.Clone()
	keyed.APIKeys = append(keyed.APIKeys, config.APIKey{Name: "k2", KeyHash: strings.Repeat("01", 32)})
	scoped := base.Clone()
	scoped.APIKeys[0].Accounts = []string{"a"}
	routed := base.Clone()
	routed.Routing.Strategy = config.StrategyRoundRobin
	for name, c := range map[string]*config.Config{
		"label": renamed, "account": added, "key": keyed, "scope": scoped, "routing": routed,
	} {
		if got := config.Revision(c); got == rev {
			t.Errorf("%s change kept the revision %s", name, rev)
		}
	}
}
