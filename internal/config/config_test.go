package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustParse(t *testing.T, yaml string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return cfg
}

func TestParseDefaults(t *testing.T) {
	cfg := mustParse(t, "{}")
	if cfg.Server.Bind != ":8080" {
		t.Errorf("server.bind default = %q, want :8080", cfg.Server.Bind)
	}
	if cfg.DataDir != "data" {
		t.Errorf("data_dir default = %q, want data", cfg.DataDir)
	}
	if cfg.Routing.Strategy != StrategyFillFirst {
		t.Errorf("routing.strategy default = %q, want fill-first", cfg.Routing.Strategy)
	}
	if cfg.Routing.AffinityTTL.D() != 30*time.Minute {
		t.Errorf("affinity_ttl default = %v, want 30m", cfg.Routing.AffinityTTL.D())
	}
	if cfg.Routing.Failover.MaxAttempts != 2 {
		t.Errorf("max_attempts default = %d, want 2", cfg.Routing.Failover.MaxAttempts)
	}
	if got := cfg.Routing.Failover.Cooldown.D(); got != 5*time.Minute {
		t.Errorf("cooldown default = %v, want 5m", got)
	}
	if !strings.HasPrefix(cfg.Providers.Codex.BaseURL, "https://chatgpt.com/backend-api/codex") {
		t.Errorf("codex base_url default = %q", cfg.Providers.Codex.BaseURL)
	}
}

func TestParseFullSurface(t *testing.T) {
	cfg := mustParse(t, `
server:
  bind: "127.0.0.1:9000"
  base_url: "https://hangar.example"
admin:
  password_hash: "$2a$10$examplehashexamplehashexamplehash"
data_dir: "/var/lib/hangar"
log_level: "debug"
accounts:
  - id: main
    provider: codex
    label: "Work"
    auth_file: data/codex-main.json
  - id: backup
    provider: codex
    auth_file: data/codex-backup.json
    enabled: false
routing:
  strategy: round-robin
  session_affinity: true
  affinity_ttl: 45m
  failover:
    max_attempts: 3
    cooldown: 2m
    transient_statuses: [408, 500, 502]
api_keys:
  - name: fleet
    key: hk-fleet-secret
    accounts: [main]
providers:
  codex:
    base_url: "https://example.internal/codex"
    client_version: "0.1.0"
`)
	if cfg.Server.Bind != "127.0.0.1:9000" {
		t.Errorf("bind = %q", cfg.Server.Bind)
	}
	if len(cfg.Accounts) != 2 {
		t.Fatalf("accounts = %d, want 2", len(cfg.Accounts))
	}
	if cfg.Accounts[0].IsEnabled() != true || cfg.Accounts[1].IsEnabled() != false {
		t.Errorf("enabled flags = %v,%v want true,false", cfg.Accounts[0].IsEnabled(), cfg.Accounts[1].IsEnabled())
	}
	if cfg.Routing.Strategy != StrategyRoundRobin {
		t.Errorf("strategy = %q", cfg.Routing.Strategy)
	}
	if cfg.Routing.AffinityTTL.D() != 45*time.Minute {
		t.Errorf("affinity_ttl = %v", cfg.Routing.AffinityTTL.D())
	}
	if len(cfg.Routing.Failover.TransientStatuses) != 3 {
		t.Errorf("transient statuses = %v", cfg.Routing.Failover.TransientStatuses)
	}
	if cfg.APIKeys[0].Accounts[0] != "main" {
		t.Errorf("api key accounts = %v", cfg.APIKeys[0].Accounts)
	}
	if cfg.Providers.Codex.BaseURL != "https://example.internal/codex" {
		t.Errorf("codex base override lost: %q", cfg.Providers.Codex.BaseURL)
	}
	if cfg.Providers.Codex.ClientVersion != "0.1.0" {
		t.Errorf("codex client_version override lost: %q", cfg.Providers.Codex.ClientVersion)
	}
	// AuthBaseURL and ClientID keep defaults when unset.
	if cfg.Providers.Codex.AuthBaseURL != "https://auth.openai.com" {
		t.Errorf("codex auth_base_url default = %q", cfg.Providers.Codex.AuthBaseURL)
	}
}

func TestValidateErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string // substring of the expected error
	}{
		{"bad strategy", "routing:\n  strategy: random", "routing.strategy"},
		{"negative ttl", "routing:\n  affinity_ttl: -5m", "affinity_ttl"},
		{"negative attempts", "routing:\n  failover:\n    max_attempts: -1", "max_attempts"},
		{"account no id", "accounts:\n  - provider: codex\n    auth_file: x.json", "accounts[0].id"},
		{"account no provider", "accounts:\n  - id: a\n    auth_file: x.json", "accounts[0].provider"},
		{"account no auth file", "accounts:\n  - id: a\n    provider: codex", "auth_file"},
		{"duplicate account ids", `
accounts:
  - {id: a, provider: codex, auth_file: x.json}
  - {id: a, provider: codex, auth_file: y.json}
`, "duplicate account id"},
		{"api key no name", "api_keys:\n  - key: k", "api_keys[0].name"},
		{"api key no value", "api_keys:\n  - name: n", "api_keys[0].key"},
		{"duplicate api keys", `
api_keys:
  - {name: a, key: same}
  - {name: b, key: same}
`, "duplicate key value"},
		{"api key unknown account", `
accounts:
  - {id: real, provider: codex, auth_file: x.json}
api_keys:
  - {name: a, key: k, accounts: [ghost]}
`, "unknown account id"},
		{"bad bind", `server: {bind: "not an addr:port"}`, "server.bind"},
		{"unknown field", "bogus_field: 1\n", "field bogus_field"},
		{"bad duration", "routing:\n  affinity_ttl: soonish", "invalid duration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tt.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := Load(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load(missing) err = %v, want os.ErrNotExist", err)
	}
	cfg, err := LoadOrDefault(path)
	if err != nil {
		t.Fatalf("LoadOrDefault(missing): %v", err)
	}
	if cfg.Server.Bind != ":8080" {
		t.Fatalf("LoadOrDefault(missing) did not return defaults")
	}
}

func TestSaveRoundTripAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg := Default()
	cfg.Accounts = []Account{{ID: "main", Provider: "codex", AuthFile: "data/codex-main.json"}}
	cfg.Routing.Strategy = StrategyRoundRobin

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config file perms = %v, want 0600", info.Mode().Perm())
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("dir has %d entries after save, want 1", len(entries))
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Routing.Strategy != StrategyRoundRobin || len(loaded.Accounts) != 1 {
		t.Errorf("round trip mismatch: %+v", loaded)
	}
	if loaded.Routing.Failover.Cooldown.D() != 5*time.Minute {
		t.Errorf("cooldown did not survive round trip: %v", loaded.Routing.Failover.Cooldown.D())
	}
}

func TestEnabledAccounts(t *testing.T) {
	f := false
	cfg := &Config{Accounts: []Account{
		{ID: "on"},
		{ID: "off", Enabled: &f},
		{ID: "default"},
	}}
	got := cfg.EnabledAccounts()
	if len(got) != 2 || got[0].ID != "on" || got[1].ID != "default" {
		t.Errorf("EnabledAccounts = %+v", got)
	}
}

// TestHotReload exercises the real fsnotify path: edit the file on disk and
// expect the manager to swap snapshots and notify subscribers.
func TestHotReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	logger := newTestLogger(t)

	cfg := Default()
	cfg.APIKeys = []APIKey{{Name: "first", Key: "hk-one"}}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	mgr, err := NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := contextWithCancel(t)
	defer cancel()
	go func() { _ = mgr.Watch(ctx) }()

	reloaded := make(chan *Config, 4)
	unsub := mgr.Subscribe(func(c *Config) { reloaded <- c })
	defer unsub()

	// Edit through the atomic write-back helper (the panel path).
	if _, err := mgr.Edit(func(c *Config) {
		c.APIKeys = []APIKey{{Name: "second", Key: "hk-two"}}
		c.Routing.Strategy = StrategyRoundRobin
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case c := <-reloaded:
		if len(c.APIKeys) != 1 || c.APIKeys[0].Name != "second" {
			t.Errorf("reloaded snapshot has stale api keys: %+v", c.APIKeys)
		}
		if c.Routing.Strategy != StrategyRoundRobin {
			t.Errorf("reloaded snapshot strategy = %q", c.Routing.Strategy)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hot reload did not fire after atomic save")
	}

	// A plain in-place write (some editors) must also reload.
	plain := Default()
	plain.APIKeys = []APIKey{{Name: "third", Key: "hk-three"}}
	raw, _ := yamlMarshal(plain)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-reloaded:
		if c.APIKeys[0].Name != "third" {
			t.Errorf("plain write reload got %q", c.APIKeys[0].Name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hot reload did not fire after plain write")
	}

	// An invalid edit keeps the last good snapshot.
	if err := os.WriteFile(path, []byte("routing:\n  strategy: nonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Current().APIKeys[0].Name == "third" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if mgr.Current().APIKeys[0].Name != "third" {
		t.Errorf("invalid edit replaced snapshot: %+v", mgr.Current().APIKeys)
	}
}
