package config

import (
	"strings"
	"testing"
)

// The updates block is optional: absent means on, and a saved config must
// not gain one until an operator writes it.

func TestUpdatesDefaultsAndAbsence(t *testing.T) {
	def := Default()
	if !def.UpdateCheckEnabled() || def.UpdateRepo() != "imluckii/hangar" || def.Updates != nil {
		t.Fatalf("defaults: enabled=%v repo=%q block=%+v", def.UpdateCheckEnabled(), def.UpdateRepo(), def.Updates)
	}
	// a config without the block parses, is on, and saves without it
	for _, raw := range []string{"server:\n  bind: 127.0.0.1:8080\n", "{}\n"} {
		cfg, err := Parse([]byte(raw))
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if !cfg.UpdateCheckEnabled() {
			t.Errorf("parse %q: the check must be on by default", raw)
		}
		out, err := Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "updates") {
			t.Errorf("parse %q: a saved config gained an updates block:\n%s", raw, out)
		}
	}
	// defaults applied twice change nothing about it
	cfg, _ := Parse([]byte("server:\n  bind: 127.0.0.1:8080\n"))
	cfg.ApplyDefaults()
	if cfg.Updates != nil {
		t.Error("ApplyDefaults must not materialize the block")
	}
	// a nil config answers the defaults too
	var none *Config
	if !none.UpdateCheckEnabled() || none.UpdateRepo() != "imluckii/hangar" {
		t.Error("a nil config must answer the defaults")
	}
}

func TestUpdatesParseAndRoundTrip(t *testing.T) {
	raw := "server:\n  bind: 127.0.0.1:8080\nupdates:\n  check: false\n  repo: someone/fork\n"
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UpdateCheckEnabled() {
		t.Error("check: false must turn the check off")
	}
	if cfg.UpdateRepo() != "someone/fork" {
		t.Errorf("repo = %q", cfg.UpdateRepo())
	}
	out, err := Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "updates:\n  check: false\n  repo: someone/fork\n") {
		t.Errorf("round trip lost the block:\n%s", out)
	}
	// the clone keeps it (Clone is a YAML round trip)
	clone := cfg.Clone()
	if clone.UpdateCheckEnabled() || clone.UpdateRepo() != "someone/fork" {
		t.Errorf("clone lost the block: %+v", clone.Updates)
	}
	// an explicit true is kept as written
	cfg, err = Parse([]byte("updates:\n  check: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UpdateCheckEnabled() {
		t.Error("check: true must be on")
	}
	// strict decoding: a typo inside the block is refused like any other
	for _, bad := range []string{"updates:\n  chek: false\n", "updates: false\n", "updates:\n  repo: [a]\n"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q must not parse", bad)
		}
	}
	// only owner/name
	for _, bad := range []string{"fork", "https://github.com/someone/fork", "someone/", "/fork", "a/b/c"} {
		if _, err := Parse([]byte("updates:\n  repo: " + bad + "\n")); err == nil || !strings.Contains(err.Error(), "updates.repo") {
			t.Errorf("repo %q must be refused by name, got %v", bad, err)
		}
	}
	if _, err := Parse([]byte("updates:\n  repo: someone/fork.git\n")); err != nil {
		t.Errorf("a dotted name is a repository: %v", err)
	}
}

func TestSetUpdateCheckWritesOnlyWhatIsNeeded(t *testing.T) {
	cfg := Default()
	cfg.SetUpdateCheck(false)
	out, _ := Marshal(cfg)
	if !strings.Contains(string(out), "updates:\n  check: false\n") {
		t.Errorf("turning it off writes the key:\n%s", out)
	}
	if cfg.UpdateCheckEnabled() {
		t.Error("off is off")
	}
	cfg.SetUpdateCheck(true)
	out, _ = Marshal(cfg)
	if strings.Contains(string(out), "updates") {
		t.Errorf("turning it back on drops the block again:\n%s", out)
	}
	// a repository of the operator's stays through both flips
	cfg.Updates = &Updates{Repo: "someone/fork"}
	cfg.SetUpdateCheck(false)
	if cfg.Updates.Repo != "someone/fork" || cfg.UpdateCheckEnabled() {
		t.Errorf("repo must survive: %+v", cfg.Updates)
	}
	cfg.SetUpdateCheck(true)
	if cfg.Updates == nil || cfg.Updates.Repo != "someone/fork" || !cfg.UpdateCheckEnabled() {
		t.Errorf("repo must survive: %+v", cfg.Updates)
	}
	// the reload audit names the section when it changes
	before := Default()
	after := Default()
	after.SetUpdateCheck(false)
	diff := DiffReloads(before, after)
	if !contains(diff.ChangedSections, "updates") || len(diff.RestartRequired) != 0 {
		t.Errorf("a check toggle is a hot change of the updates section: %+v", diff)
	}
	if d := DiffReloads(after, after.Clone()); contains(d.ChangedSections, "updates") {
		t.Errorf("an unchanged block must not read as changed: %+v", d)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
