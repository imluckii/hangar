package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	if cfg.Server.Bind != "127.0.0.1:8080" {
		t.Errorf("server.bind default = %q, want 127.0.0.1:8080", cfg.Server.Bind)
	}
	if cfg.DataDir != "data" {
		t.Errorf("data_dir default = %q, want data", cfg.DataDir)
	}
	if cfg.Routing.Strategy != StrategyFillFirst {
		t.Errorf("routing.strategy default = %q, want fill-first", cfg.Routing.Strategy)
	}
	if cfg.Routing.AffinityTTL.D() != 24*time.Hour {
		t.Errorf("affinity_ttl default = %v, want 24h", cfg.Routing.AffinityTTL.D())
	}
	if cfg.Routing.Failover.MaxAttempts != 2 {
		t.Errorf("max_attempts default = %d, want 2", cfg.Routing.Failover.MaxAttempts)
	}
	if got := cfg.Routing.Failover.Cooldown.D(); got != 5*time.Minute {
		t.Errorf("cooldown default = %v, want 5m", got)
	}
	if !cfg.Routing.ReportsEarliestReset() {
		t.Error("earliest_limit_reset default = off, want on")
	}
	if got := cfg.Usage.Retention.D(); got != 30*24*time.Hour {
		t.Errorf("usage.retention default = %v, want 720h", got)
	}
	if !strings.HasPrefix(cfg.Providers.Codex.BaseURL, "https://chatgpt.com/backend-api/codex") {
		t.Errorf("codex base_url default = %q", cfg.Providers.Codex.BaseURL)
	}
}

func TestEarliestLimitResetSwitch(t *testing.T) {
	cfg := mustParse(t, "routing:\n  earliest_limit_reset: false\n")
	if cfg.Routing.ReportsEarliestReset() {
		t.Error("earliest_limit_reset: false parsed as on")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Routing.ReportsEarliestReset() {
		t.Error("earliest_limit_reset: false did not survive a save and load")
	}
}

func TestZenBaseAndRetentionDefaults(t *testing.T) {
	// An omitted zen_base_url with a nonempty ZenModels list selects the
	// documented inference base; the empty list serves no Zen models.
	zen := mustParse(t, `providers:
  opencode-go:
    zen_models: ["muse-ember-1.0"]
`)
	if got := zen.Providers.OpencodeGo.ZenBaseURL; got != "https://opencode.ai/inference/openai/v1" {
		t.Errorf("omitted zen_base_url = %q, want the documented default", got)
	}
	if got := mustParse(t, "{}").Providers.OpencodeGo.ZenBaseURL; got != "" {
		t.Errorf("empty zen_models resolved a Zen base: %q", got)
	}

	// Explicit zero retention keeps the 720h default instead of promising
	// eternal rows; negative stays invalid (covered above).
	if got := mustParse(t, "usage:\n  retention: 0\n").Usage.Retention.D(); got != 720*time.Hour {
		t.Errorf("retention 0 = %v, want 720h", got)
	}
}

func TestParseFullSurface(t *testing.T) {
	cfg := mustParse(t, fmt.Sprintf(`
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
    key_hash: %s
    accounts: [main]
    rpm: 60
    last_used: 2026-10-27T09:30:00Z
    created: 2026-10-01T08:00:00Z
  - name: paused
    key_hash: %s
    disabled: true
usage:
  retention: 168h
providers:
  codex:
    base_url: "https://example.internal/codex"
    client_version: "0.1.0"
`, hashA, hashB))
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
	if cfg.APIKeys[0].RPM != 60 {
		t.Errorf("api key rpm = %d, want 60", cfg.APIKeys[0].RPM)
	}
	if !cfg.APIKeys[1].Disabled {
		t.Errorf("api key disabled flag lost")
	}
	// last_used is parse-only: an older config.yaml's line is accepted and
	// dropped, since a key's last use is the key store's state.
	if !cfg.APIKeys[0].LastUsed.IsZero() {
		t.Errorf("api key last_used = %v, want the zero time (parse-only)", cfg.APIKeys[0].LastUsed)
	}
	if cfg.Usage.Retention.D() != 168*time.Hour {
		t.Errorf("usage.retention = %v, want 168h", cfg.Usage.Retention.D())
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
		{"api key no name", "api_keys:\n  - key_hash: k", "api_keys[0].name"},
		{"api key no hash", "api_keys:\n  - name: n", "api_keys[0].key_hash"},
		{"api key short hash", "api_keys:\n  - {name: a, key_hash: abc123}", "api_keys[0].key_hash"},
		{"api key non-hex hash", "api_keys:\n  - {name: a, key_hash: " + hashNonHex64 + "}", "api_keys[0].key_hash"},
		{"duplicate api keys", fmt.Sprintf("api_keys:\n  - {name: a, key_hash: %s}\n  - {name: b, key_hash: %s}\n", hashA, hashA), "duplicate key hash"},
		{"duplicate api key names", fmt.Sprintf("api_keys:\n  - {name: a, key_hash: %s}\n  - {name: a, key_hash: %s}\n", hashA, hashB), "duplicate name"},
		{"negative rpm", fmt.Sprintf("api_keys:\n  - {name: a, key_hash: %s, rpm: -5}\n", hashA), "rpm"},
		{"negative retention", "usage:\n  retention: -1h", "usage.retention"},
		{"api key unknown account", fmt.Sprintf("accounts:\n  - {id: real, provider: codex, auth_file: x.json}\napi_keys:\n  - {name: a, key_hash: %s, accounts: [ghost]}\n", hashA), "unknown account id"},
		{"bad bind", `server: {bind: "not an addr:port"}`, "server.bind"},
		{"unknown field", "bogus_field: 1\n", "field bogus_field"},
		{"bad duration", "routing:\n  affinity_ttl: soonish", "invalid duration"},
		{"bad auth mode", "admin:\n  auth_mode: sso\n", "admin.auth_mode"},
		{"gateway without secret", "admin:\n  auth_mode: gateway\n", "admin.gateway_secret"},
		{"gateway short secret", "admin:\n  auth_mode: gateway\n  gateway_secret: tooshort\n", "admin.gateway_secret"},
		{"bad codex client_version", "providers:\n  codex:\n    client_version: 0.177.10.159.0\n", "providers.codex.client_version"},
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

// gatewaySecret64 is a valid-shaped shared secret for round-trip tests.
const gatewaySecret64 = "5f4d3c2b1a0f9e8d7c6b5a4f3e2d1c0b5f4d3c2b1a0f9e8d7c6b5a4f3e2d1c0b"

func TestAdminAuthModeRoundTrip(t *testing.T) {
	// Default stays password mode, byte-for-byte today's behavior.
	def, err := Parse([]byte("server:\n  bind: 127.0.0.1:8080\n"))
	if err != nil {
		t.Fatal(err)
	}
	if def.Admin.AuthMode != AuthModePassword || def.Admin.GatewaySecret != "" {
		t.Errorf("default admin = %+v, want password mode with no secret", def.Admin)
	}

	// Gateway mode parses, survives a save/load round trip.
	cfg, err := Parse([]byte("admin:\n  auth_mode: gateway\n  gateway_secret: " + gatewaySecret64 + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.AuthMode != AuthModeGateway || cfg.Admin.GatewaySecret != gatewaySecret64 {
		t.Fatalf("parsed admin = %+v", cfg.Admin)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Admin.AuthMode != AuthModeGateway || disk.Admin.GatewaySecret != gatewaySecret64 {
		t.Errorf("round-tripped admin = %+v", disk.Admin)
	}
	// The file really holds the fields (the watcher reloads from bytes).
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "auth_mode: gateway") || !strings.Contains(string(raw), "gateway_secret: "+gatewaySecret64) {
		t.Errorf("yaml missing gateway fields:\n%s", raw)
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
	if cfg.Server.Bind != "127.0.0.1:8080" {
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

// hashHex builds a valid key_hash for tests.
func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

var (
	hashA        = hashHex("raw-a")
	hashB        = hashHex("raw-b")
	hashNonHex64 = "Z" + strings.Repeat("a", 63) // 64 chars, not hex
)

// TestRoundTripIdentity proves write-back then reload is an identity for the
// full config surface — every M2 field included. The panel edits config
// through Save, so a lossy field would silently reset on the next edit.
func TestRoundTripIdentity(t *testing.T) {
	enabled, disabled := true, false
	now := time.Now().UTC().Truncate(time.Second) // RFC3339 nanos survive, keep it boring
	cfg := Default()
	cfg.Server = Server{Bind: "127.0.0.1:9090", BaseURL: "https://hangar.example"}
	cfg.Admin.PasswordHash = "$2a$10$examplehashexamplehashexamplehash"
	cfg.DataDir = "/var/lib/hangar"
	cfg.LogLevel = "debug"
	cfg.Accounts = []Account{
		{ID: "main", Provider: "codex", Label: "Work", AuthFile: "data/codex-main.json", Enabled: &enabled},
		{ID: "backup", Provider: "codex", AuthFile: "data/codex-backup.json", Enabled: &disabled},
	}
	cfg.Routing = Routing{
		Strategy:        StrategyRoundRobin,
		SessionAffinity: true,
		AffinityTTL:     Duration(7 * time.Hour),
		Failover:        Failover{MaxAttempts: 4, Cooldown: Duration(90 * time.Second), TransientStatuses: []int{408, 503}},
	}
	cfg.APIKeys = []APIKey{
		{Name: "fleet", KeyHash: hashHex("raw-fleet"), Accounts: []string{"main"}, RPM: 120,
			LastUsed: now, Created: now},
		{Name: "lab", KeyHash: hashHex("raw-lab"), Disabled: true},
	}
	cfg.Usage = Usage{Retention: Duration(48 * time.Hour)}
	cfg.T3.OpencodeConfig = "/root/.config/opencode/opencode.jsonc"
	devBlocks := []string{}
	cfg.T3.OpencodeModelsDevBlocks = &devBlocks

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Second save from the loaded copy must be byte-identical: the yaml is
	// the truth, so write-back then reload (then write-back again) must be
	// a fixed point.
	first, _ := yamlMarshal(cfg)
	second, _ := yamlMarshal(loaded)
	if string(first) != string(second) {
		t.Fatalf("round trip is not identity:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	// last_used is not config state: a stamp set on a key is never written,
	// so it cannot survive a save, and its absence is what keeps the file a
	// fixed point.
	if !loaded.APIKeys[0].LastUsed.IsZero() || strings.Contains(string(first), "last_used") {
		t.Errorf("last_used reached the file: loaded %v\n%s", loaded.APIKeys[0].LastUsed, first)
	}
	if loaded.T3.OpencodeConfig != cfg.T3.OpencodeConfig {
		t.Errorf("opencode_config did not survive: %q", loaded.T3.OpencodeConfig)
	}
	if blocks := loaded.T3.OpencodeModelsDevBlocks; blocks == nil || len(*blocks) != 0 {
		t.Errorf("opencode_models_dev_blocks did not preserve the explicit empty list")
	}
}

// api_keys[].last_used left config.yaml for the key store. For one release
// the line is parse-only: an older file still boots, the strict decoder
// still checks everything around it, and nothing ever writes the line back.
func TestAPIKeyLastUsedIsParseOnly(t *testing.T) {
	older := fmt.Sprintf("api_keys:\n  - name: fleet\n    key_hash: %s\n    last_used: 2026-10-27T09:30:00Z\n", hashA)
	cfg, err := Parse([]byte(older))
	if err != nil {
		t.Fatalf("an older config.yaml with last_used no longer boots: %v", err)
	}
	if !cfg.APIKeys[0].LastUsed.IsZero() {
		t.Errorf("parsed last_used = %v, want it dropped on read", cfg.APIKeys[0].LastUsed)
	}

	// Save never emits the line, so the next real edit drops it for good.
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("last_used")) {
		t.Errorf("Save wrote a last_used line:\n%s", raw)
	}
	// Nor does a stamp someone set in memory.
	stamped := cfg.Clone()
	stamped.APIKeys[0].LastUsed = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if err := Save(path, stamped); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("last_used")) || bytes.Contains(raw, []byte("2026-12-25")) {
		t.Errorf("Save wrote an in-memory stamp:\n%s", raw)
	}

	// The strict decoder is intact around the line: a typo beside it is
	// still refused, and so is a value that is not a timestamp.
	_, err = Parse([]byte(fmt.Sprintf("api_keys:\n  - {name: fleet, key_hash: %s, last_used: 2026-10-27T09:30:00Z, acounts: []}\n", hashA)))
	if err == nil || !strings.Contains(err.Error(), "field acounts not found in type config.APIKey") {
		t.Errorf("a typo next to last_used was not refused: %v", err)
	}
	if _, err = Parse([]byte(fmt.Sprintf("api_keys:\n  - {name: fleet, key_hash: %s, last_used: someday}\n", hashA))); err == nil {
		t.Error("a malformed last_used was accepted")
	}
}

// providers.codex.client_version shapes the backend's catalog read, and a
// pin the backend refuses leaves codex out of every listing. It is checked
// where the config loads: the version the codex CLI reports, three numeric
// parts with the pre-release and build suffixes a CLI build may carry.
func TestCodexClientVersionIsValidated(t *testing.T) {
	for _, ok := range []string{"0.177.3", "0.159.0", "1.2.3", "10.20.30", "0.178.0-alpha.3", "0.178.0-alpha.3+build.7"} {
		cfg, err := Parse([]byte(fmt.Sprintf("providers:\n  codex:\n    client_version: %q\n", ok)))
		if err != nil {
			t.Errorf("client_version %q refused: %v", ok, err)
			continue
		}
		if cfg.Providers.Codex.ClientVersion != ok {
			t.Errorf("client_version = %q, want %q", cfg.Providers.Codex.ClientVersion, ok)
		}
	}
	// An empty pin is the default, as before.
	empty, err := Parse([]byte("providers:\n  codex:\n    client_version: \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if empty.Providers.Codex.ClientVersion != Default().Providers.Codex.ClientVersion {
		t.Errorf("empty client_version = %q, want the default", empty.Providers.Codex.ClientVersion)
	}

	for _, bad := range []string{"0.177.10.159.0", "0.177", "v0.177.3", "0.177.3 ", "latest", "0.177.03", "0.178.0-alpha..3"} {
		_, err := Parse([]byte(fmt.Sprintf("providers:\n  codex:\n    client_version: %q\n", bad)))
		if err == nil {
			t.Errorf("client_version %q accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), "providers.codex.client_version") || !strings.Contains(err.Error(), fmt.Sprintf("%q", bad)) {
			t.Errorf("client_version %q: error %q does not name the field and the value", bad, err)
		}
	}

	// A bad pin never reaches the disk: Save refuses it like any invalid
	// config, and an Edit that would write it is refused the same way.
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, mustParse(t, "providers:\n  codex:\n    client_version: 0.177.3\n")); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(path, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Edit(func(c *Config) { c.Providers.Codex.ClientVersion = "0.177.10.159.0" }); err == nil {
		t.Fatal("an Edit with a bad client_version was saved")
	}
	if disk, err := Load(path); err != nil || disk.Providers.Codex.ClientVersion != "0.177.3" {
		t.Errorf("a refused Edit changed the file: %q (%v)", disk.Providers.Codex.ClientVersion, err)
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
	cfg.APIKeys = []APIKey{{Name: "first", KeyHash: hashHex("hk-one")}}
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
		c.APIKeys = []APIKey{{Name: "second", KeyHash: hashHex("hk-two")}}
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
	plain.APIKeys = []APIKey{{Name: "third", KeyHash: hashHex("hk-three")}}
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

func TestMaskedCopyParsesBackWithStoredCredentials(t *testing.T) {
	cfg := Default()
	cfg.Admin.PasswordHash = "$2a$10$examplehashexamplehashexamplehash"
	cfg.Admin.AuthMode = AuthModeGateway
	cfg.Admin.GatewaySecret = gatewaySecret64
	cfg.APIKeys = []APIKey{{Name: "fleet", KeyHash: hashHex("raw-fleet")}}
	hash := cfg.APIKeys[0].KeyHash

	masked, err := Marshal(MaskedCopy(cfg))
	if err != nil {
		t.Fatal(err)
	}
	text := string(masked)
	for _, secret := range []string{gatewaySecret64, hash, cfg.Admin.PasswordHash} {
		if strings.Contains(text, secret) {
			t.Errorf("masked yaml leaked %q:\n%s", secret, text)
		}
	}
	if strings.Count(text, MaskedValue) != 3 {
		t.Errorf("masked yaml has %d placeholders, want 3:\n%s", strings.Count(text, MaskedValue), text)
	}
	// Masking must not mutate the live snapshot.
	if cfg.Admin.GatewaySecret != gatewaySecret64 || cfg.APIKeys[0].KeyHash != hash {
		t.Fatal("MaskedCopy mutated its input")
	}

	restored, err := ParseEditable(masked, cfg)
	if err != nil {
		t.Fatalf("ParseEditable: %v", err)
	}
	if restored.Admin.GatewaySecret != gatewaySecret64 ||
		restored.Admin.PasswordHash != cfg.Admin.PasswordHash ||
		len(restored.APIKeys) != 1 || restored.APIKeys[0].KeyHash != hash {
		t.Errorf("masked credentials were not restored: %+v", restored.Admin)
	}

	// A placeholder on an entry that does not exist in the snapshot has no
	// hash to restore: refuse instead of writing a bogus value.
	renamed := strings.Replace(text, "name: fleet", "name: intruder", 1)
	if _, err := ParseEditable([]byte(renamed), cfg); err == nil {
		t.Fatal("unrestorable masked key was accepted")
	}
}

func TestSaveKeepsPreviousConfigAsBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	first := Default()
	first.Routing.Strategy = StrategyFillFirst
	if err := Save(path, first); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first save wrote a backup: %v", err)
	}

	second := Default()
	second.Routing.Strategy = StrategyRoundRobin
	if err := Save(path, second); err != nil {
		t.Fatal(err)
	}
	bak, err := Load(path + ".bak")
	if err != nil {
		t.Fatalf("load backup: %v", err)
	}
	if bak.Routing.Strategy != StrategyFillFirst {
		t.Errorf("backup strategy = %q, want the previous file", bak.Routing.Strategy)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Routing.Strategy != StrategyRoundRobin {
		t.Errorf("saved strategy = %q", disk.Routing.Strategy)
	}
	info, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("backup perms = %v, want 0600", info.Mode().Perm())
	}
}

func TestSaveRefusesInvalidConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	bad := Default()
	bad.Server.Bind = "not an address"
	if err := Save(path, bad); err == nil {
		t.Fatal("Save accepted an invalid config")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid config was written: %v", err)
	}
}
