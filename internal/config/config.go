// Package config loads, validates, hot-reloads and writes back Hangar's
// YAML configuration. The config file is the single source of truth: the
// admin panel edits the file through the write-back helper, and a watcher
// picks up every change without a restart.
package config

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/release"
)

// Strategy names for routing between accounts.
const (
	StrategyFillFirst  = "fill-first"  // primary/backup: use first healthy account
	StrategyRoundRobin = "round-robin" // spread load across accounts
)

// Admin auth modes. "password" is today's behavior (sessions minted by
// POST /api/admin/login); "gateway" disables that login and trusts the
// fleet's auth-gateway instead, via the X-Hangar-Trust header.
const (
	AuthModePassword = "password"
	AuthModeGateway  = "gateway"
)

// defaultZenBaseURL is the pay-per-token inference gate. The Go-plan
// gateway (zen/go/v1) only carries subscription models; the same oc_sk
// key reaches the rest of the catalog here, billed per token.
const defaultZenBaseURL = "https://opencode.ai/inference/openai/v1"

// Config is the root of config.yaml.
type Config struct {
	Server   Server `yaml:"server"`
	Admin    Admin  `yaml:"admin"`
	DataDir  string `yaml:"data_dir"`
	LogLevel string `yaml:"log_level"`

	Accounts []Account `yaml:"accounts"`
	Routing  Routing   `yaml:"routing"`
	APIKeys  []APIKey  `yaml:"api_keys"`
	Usage    Usage     `yaml:"usage"`

	Providers Providers `yaml:"providers"`
	// CustomProviders holds operator-defined OpenAI-compatible gateways,
	// keyed by their stable provider id. Accounts, model selectors and
	// usage history all join on that id. The legacy providers.tinygrad
	// block is still accepted and resolved as an implicit entry; see
	// EffectiveCustomProviders.
	CustomProviders map[string]CustomProvider `yaml:"custom_providers,omitempty"`
	Models          *Models                   `yaml:"models,omitempty"`
	// Updates configures the panel's update check. Nil (no block in
	// config.yaml) means the defaults: the check is on and the repository
	// is imluckii/hangar. The block stays out of a saved config until an
	// operator writes one.
	Updates *Updates `yaml:"updates,omitempty"`

	T3 T3 `yaml:"t3"`
}

// Updates is the `updates` block: whether the engine asks GitHub whether a
// newer release exists, and of which repository. One anonymous read of the
// release list, every six hours, cached; nothing about this install goes
// with it. The update itself (what the panel's Update button installs) is
// not set here: the root helper reads its release from its own unit file.
type Updates struct {
	// Check turns the release check off when false. Nil or true is on.
	Check *bool `yaml:"check,omitempty"`
	// Repo is the GitHub repository the release list is read from
	// (owner/name). Empty is DefaultUpdateRepo.
	Repo string `yaml:"repo,omitempty"`
}

// DefaultUpdateRepo is the repository releases are read from.
const DefaultUpdateRepo = release.DefaultRepo

var repoSlugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// UpdateCheckEnabled reports whether the engine asks GitHub about newer
// releases: on unless updates.check is false.
func (c *Config) UpdateCheckEnabled() bool {
	return c == nil || c.Updates == nil || c.Updates.Check == nil || *c.Updates.Check
}

// UpdateRepo is the repository the release check reads.
func (c *Config) UpdateRepo() string {
	if c != nil && c.Updates != nil && c.Updates.Repo != "" {
		return c.Updates.Repo
	}
	return DefaultUpdateRepo
}

// SetUpdateCheck turns the release check on or off. Turning it on drops the
// key again (absent is on), and the block with it when nothing else is in
// it, so a config nobody customized never gains one.
func (c *Config) SetUpdateCheck(enabled bool) {
	if enabled {
		if c.Updates == nil {
			return
		}
		c.Updates.Check = nil
		if c.Updates.Repo == "" {
			c.Updates = nil
		}
		return
	}
	v := false
	if c.Updates == nil {
		c.Updates = &Updates{}
	}
	c.Updates.Check = &v
}

func sameUpdates(a, b *Updates) bool {
	if a == nil || b == nil {
		return a == b
	}
	if (a.Check == nil) != (b.Check == nil) {
		return false
	}
	return (a.Check == nil || *a.Check == *b.Check) && a.Repo == b.Repo
}

// T3 configures the optional settings and OpenCode catalog mirrors for T3 Code.
type T3 struct {
	// Settings is the t3 settings.json path, e.g. /root/.t3/userdata/settings.json.
	Settings string `yaml:"settings"`
	// CacheDir holds t3's per-provider model caches (<driver>.json), read
	// to learn what t3 currently lists. Defaults to the "caches" directory
	// next to the settings file's parent (t3's own layout).
	CacheDir string `yaml:"cache_dir,omitempty"`
	// OpencodeConfig is the OpenCode JSON or JSONC config path. An empty path
	// disables syncing the static model maps under Hangar's provider blocks.
	OpencodeConfig string `yaml:"opencode_config,omitempty"`
	// OpencodeBlocks maps a hangar provider to the opencode provider block
	// (slug prefix) t3's opencode instance lists it under. Only an explicit
	// mapping fronts a block: this map first, then the built-in defaults
	// (zai -> zai-coding-plan, opencode-go -> opencode-go-relay), plus the
	// legacy tinygrad identity while no custom_providers.tinygrad entry
	// exists. No other provider is fronted under its own name: the sync
	// edits a block's static model map, and an unmapped id may belong to an
	// unrelated provider in the operator's OpenCode config.
	OpencodeBlocks map[string]string `yaml:"opencode_blocks,omitempty"`
	// OpencodeModelsDevBlocks names OpenCode blocks that inherit model
	// variants from models.dev. Nil selects zai-coding-plan at sync time;
	// an explicit empty list selects no blocks.
	OpencodeModelsDevBlocks *[]string `yaml:"opencode_models_dev_blocks,omitempty"`
	// OpencodePassthrough lists slug prefixes of opencode blocks hangar does
	// not front but must leave alone (a local ollama, say). Every other
	// non-hangar block t3 lists is hidden: the picker shows what hangar
	// serves, nothing else.
	OpencodePassthrough []string `yaml:"opencode_passthrough,omitempty"`
}

// Server holds HTTP listen settings.
type Server struct {
	// Bind is the host:port to listen on, e.g. "127.0.0.1:8080" (default,
	// loopback-only) or ":8080" (every interface — an explicit opt-in to
	// LAN exposure).
	Bind string `yaml:"bind"`
	// BaseURL is the public URL the panel is reached at (optional; used for
	// display and future links).
	BaseURL string `yaml:"base_url"`
}

// Admin holds the single-admin credentials and auth mode.
type Admin struct {
	// PasswordHash is a bcrypt hash of the admin password. Empty until the
	// first-run wizard sets it; the admin API refuses to authenticate then.
	PasswordHash string `yaml:"password_hash"`
	// AuthMode selects how the admin surface authenticates: "password"
	// (default) or "gateway" (login disabled; the auth-gateway injects
	// X-Hangar-Trust with GatewaySecret when proxying authenticated users).
	AuthMode string `yaml:"auth_mode"`
	// GatewaySecret is the shared secret accepted in the X-Hangar-Trust
	// header while AuthMode is "gateway". Cleared when flipping back to
	// password mode, so no dormant credential sits in the file.
	GatewaySecret string `yaml:"gateway_secret"`
}

// Account references one logged-in provider account. Credentials live in
// AuthFile (inside DataDir), never in config.yaml.
type Account struct {
	ID string `yaml:"id"`
	// Provider names a built-in id, a configured custom_providers id or
	// the legacy tinygrad identity. A typo stays boot-readable; startup
	// warns and only that account is unavailable.
	Provider string `yaml:"provider"`
	Label    string `yaml:"label"`
	AuthFile string `yaml:"auth_file"`
	Enabled  *bool  `yaml:"enabled"` // defaults to true when nil
}

// IsEnabled reports whether the account participates in routing.
func (a Account) IsEnabled() bool { return a.Enabled == nil || *a.Enabled }

// Routing controls how the pool picks an account per request.
type Routing struct {
	Strategy        string   `yaml:"strategy"` // fill-first | round-robin
	SessionAffinity bool     `yaml:"session_affinity"`
	AffinityTTL     Duration `yaml:"affinity_ttl"`
	// EarliestLimitReset makes a limited request report when any eligible
	// account is free again instead of when the failing account's own
	// window resets. Nil means on.
	EarliestLimitReset *bool    `yaml:"earliest_limit_reset,omitempty" json:"earliest_limit_reset,omitempty"`
	Failover           Failover `yaml:"failover"`
	// AccountOrder is the fill-first order by account id, as arranged by
	// hand in the panel (drag and drop). Accounts it does not name follow
	// in name order, so an account added later still has a place.
	AccountOrder []string `yaml:"account_order,omitempty" json:"account_order"`
}

// ReportsEarliestReset reports whether a quota failure advertises the
// pool's earliest free instant rather than the failing account's own reset.
func (r Routing) ReportsEarliestReset() bool {
	return r.EarliestLimitReset == nil || *r.EarliestLimitReset
}

// HoldThrottle holds a request that tripped a short-lived per-minute
// request cap (z.ai 429 code 1302) and retries it in place, so clients
// that give up on fast 429s (opencode/t3 turns) never see the failure.
type HoldThrottle struct {
	// Enabled turns the hold on; off relays the 429 as before.
	Enabled bool `yaml:"enabled" json:"enabled"`
	// MaxWait bounds how long one request may be held while retrying.
	MaxWait Duration `yaml:"max_wait" json:"max_wait"`
}

// Failover controls retry and cooldown behaviour on upstream errors.
type Failover struct {
	// MaxAttempts is the total attempts per client request (>=1).
	MaxAttempts int `yaml:"max_attempts"`
	// Cooldown is how long an account sits out after a quota/auth error.
	Cooldown Duration `yaml:"cooldown"`
	// TransientStatuses are upstream HTTP statuses that fail over per
	// request without a cooldown.
	TransientStatuses []int `yaml:"transient_statuses"`
	// HoldThrottle waits out short-lived per-minute request caps.
	HoldThrottle HoldThrottle `yaml:"hold_throttle"`
}

// APIKey is a consumer key for the /v1/* proxy faces. Only the SHA-256 of
// the raw key is stored (the yaml is the truth but never holds plaintext
// credentials); the raw key is shown exactly once when minted.
type APIKey struct {
	Name     string    `yaml:"name"`
	KeyHash  string    `yaml:"key_hash"` // sha256 hex of the raw key
	Accounts []string  `yaml:"accounts"` // account IDs this key may use; empty = all
	Disabled bool      `yaml:"disabled,omitempty"`
	RPM      int       `yaml:"rpm,omitempty"` // max requests per minute; 0 = unlimited
	Created  time.Time `yaml:"created,omitempty"`

	// LastUsed is parse-only. A key's last accepted use is runtime state and
	// lives in the key store (internal/auth), never in config.yaml: a config
	// write has to mean a config change. An older config.yaml still carries
	// the line, so the strict decoder keeps accepting it; decode drops the
	// value on read and MarshalYAML never emits it. Remove the field with the
	// next release, once live configs no longer carry the line.
	LastUsed time.Time `yaml:"last_used,omitempty"`
}

// apiKeyYAML is the stored shape of APIKey. Field order and tags mirror
// APIKey, so the file is unchanged apart from the line that is gone for good.
type apiKeyYAML struct {
	Name     string    `yaml:"name"`
	KeyHash  string    `yaml:"key_hash"`
	Accounts []string  `yaml:"accounts"`
	Disabled bool      `yaml:"disabled,omitempty"`
	RPM      int       `yaml:"rpm,omitempty"`
	Created  time.Time `yaml:"created,omitempty"`
}

// MarshalYAML implements yaml.Marshaler: last_used is never written, whatever
// the field holds.
func (k APIKey) MarshalYAML() (any, error) {
	return apiKeyYAML{
		Name:     k.Name,
		KeyHash:  k.KeyHash,
		Accounts: k.Accounts,
		Disabled: k.Disabled,
		RPM:      k.RPM,
		Created:  k.Created,
	}, nil
}

// Usage configures the usage event store.
type Usage struct {
	// Retention drops usage rows older than this on boot and daily after.
	// Zero and omitted both mean the 720h (30d) default; a positive value
	// overrides it; negative is invalid.
	Retention Duration `yaml:"retention"`
}

// Providers groups per-provider settings.
type Providers struct {
	Codex      CodexSettings      `yaml:"codex"`
	Claude     ClaudeSettings     `yaml:"claude"`
	Grok       GrokSettings       `yaml:"grok"`
	OpencodeGo OpencodeGoSettings `yaml:"opencode-go"`
	Zai        ZaiSettings        `yaml:"zai"`
	// Tinygrad is the deprecated pre-custom-provider block. It stays
	// parseable for one release so an old YAML keeps booting; the runtime
	// resolves it through EffectiveCustomProviders. Saves omit it when
	// empty so a migrated config does not resurrect the legacy block.
	Tinygrad TinygradSettings `yaml:"tinygrad"`
	Cursor   CursorSettings   `yaml:"cursor"`
}

// providersYAML is the on-disk shape of Providers. Tinygrad is a pointer so
// an empty legacy block disappears from saves without changing the Go field
// callers already use.
type providersYAML struct {
	Codex      CodexSettings      `yaml:"codex"`
	Claude     ClaudeSettings     `yaml:"claude"`
	Grok       GrokSettings       `yaml:"grok"`
	OpencodeGo OpencodeGoSettings `yaml:"opencode-go"`
	Zai        ZaiSettings        `yaml:"zai"`
	Tinygrad   *TinygradSettings  `yaml:"tinygrad,omitempty"`
	Cursor     CursorSettings     `yaml:"cursor"`
}

// MarshalYAML implements yaml.Marshaler.
func (p Providers) MarshalYAML() (any, error) {
	out := providersYAML{
		Codex:      p.Codex,
		Claude:     p.Claude,
		Grok:       p.Grok,
		OpencodeGo: p.OpencodeGo,
		Zai:        p.Zai,
		Cursor:     p.Cursor,
	}
	if p.Tinygrad != (TinygradSettings{}) {
		tiny := p.Tinygrad
		out.Tinygrad = &tiny
	}
	return out, nil
}

// CursorSettings is the deprecated, parse-only Cursor usage reporter setting.
// The reporter no longer polls Cursor (see the release's E6 retirement), but
// an existing file keeps parsing so an upgrade does not fail boot.
//
// Deprecated: parse-only for this release; the field is removed once old
// configs have been migrated.
type CursorSettings struct {
	// AuthFile is the explicit Cursor session JSON path. Empty disables the
	// reporter; the panel then shows Cursor as not connected.
	AuthFile string `yaml:"auth_file,omitempty"`
	// BaseURL overrides the Cursor API origin
	// (default https://api2.cursor.sh).
	BaseURL string `yaml:"base_url,omitempty"`
}

// ZaiSettings tunes the zai coding plan integration (GLM models served over
// an OpenAI-compatible chat API with a static plan key).
type ZaiSettings struct {
	// BaseURL overrides the plan API base
	// (default https://api.z.ai/api/coding/paas/v4).
	BaseURL string `yaml:"base_url"`
	// Enabled opts this provider into the release's eligibility matrix.
	// Missing or false leaves it unavailable; true is an operator
	// approval. Boot-time registry setting (restart required).
	Enabled *bool `yaml:"enabled,omitempty"`
}

// TinygradSettings is the legacy tiny corp LLM gateway block. New configs
// describe it as a custom provider instead; this stays parseable for one
// release and is resolved through EffectiveCustomProviders.
//
// Deprecated: migrate to custom_providers.tinygrad.
type TinygradSettings struct {
	// BaseURL overrides the gateway API base. Empty resolves to
	// https://llm.tinygrad.win/v1 when the legacy identity is in use.
	BaseURL string `yaml:"base_url"`

	// present records that the legacy block appeared in YAML, so a save
	// can preserve it even with an omitted base. An absent block stays
	// absent.
	present bool
}

// UnmarshalYAML keeps the deprecated block strict: only base_url is
// accepted, and the block's mere presence is remembered for
// EffectiveCustomProviders and round trips.
func (t *TinygradSettings) UnmarshalYAML(value *yamlNode) error {
	var raw struct {
		BaseURL string `yaml:"base_url"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	for i := 0; i < len(value.Content); i += 2 {
		if key := value.Content[i].Value; key != "base_url" {
			return fmt.Errorf("field %s not found in type config.TinygradSettings", key)
		}
	}
	t.BaseURL = raw.BaseURL
	t.present = true
	return nil
}

// CodexSettings tunes the ChatGPT-plan codex backend integration.
type CodexSettings struct {
	// BaseURL overrides the codex backend base
	// (default https://chatgpt.com/backend-api/codex).
	BaseURL string `yaml:"base_url"`
	// AuthBaseURL overrides the OAuth base (default https://auth.openai.com).
	AuthBaseURL string `yaml:"auth_base_url"`
	// ClientID overrides the OAuth client id (default: codex CLI's public id).
	ClientID string `yaml:"client_id"`
	// ClientVersion is sent as ?client_version= when listing models. It
	// must be a version the codex backend accepts (see clientVersionRe);
	// Validate refuses anything else, because the backend answers a bad pin
	// with 400 and the catalog comes up empty.
	ClientVersion string `yaml:"client_version"`
	// Enabled opts this provider into the release's eligibility matrix.
	// Missing or false leaves it unavailable; true is an operator
	// approval. Boot-time registry setting (restart required).
	Enabled *bool `yaml:"enabled,omitempty"`
}

// ClaudeSettings tunes the Claude Pro/Max (claude.ai OAuth) integration.
type ClaudeSettings struct {
	// BaseURL overrides the Anthropic API base (default https://api.anthropic.com).
	BaseURL string `yaml:"base_url"`
	// AuthorizeURL overrides the OAuth authorize page (default
	// https://claude.ai/oauth/authorize).
	AuthorizeURL string `yaml:"authorize_url"`
	// TokenURL overrides the OAuth token endpoint (default
	// https://platform.claude.com/v1/oauth/token).
	TokenURL string `yaml:"token_url"`
	// ClientID overrides the OAuth client id (default: claude CLI's public id).
	ClientID string `yaml:"client_id"`
	// RedirectURI is the OAuth redirect target; the login flow serves the
	// callback locally on its port (default http://localhost:54545/callback).
	RedirectURI string `yaml:"redirect_uri"`
	// Enabled opts this provider into the release's eligibility matrix.
	// Missing or false leaves it unavailable; true is an operator
	// approval. Boot-time registry setting (restart required).
	Enabled *bool `yaml:"enabled,omitempty"`
}

// GrokSettings tunes the Grok CLI subscription integration.
type GrokSettings struct {
	// BaseURL overrides the subscription-backed Grok CLI proxy base
	// (default https://cli-chat-proxy.grok.com/v1).
	BaseURL string `yaml:"base_url"`
	// AuthURL overrides the OIDC issuer used for refresh and device login
	// (default https://auth.x.ai).
	AuthURL string `yaml:"auth_url"`
	// ClientID overrides the OAuth client id (default: the Grok CLI's
	// public id).
	ClientID string `yaml:"client_id"`
	// ClientVersion is sent as x-grok-client-version. The proxy rejects
	// inference calls without it (default 1.0.106).
	ClientVersion string `yaml:"client_version"`
	// AuthFile points at the Grok CLI auth store. Empty resolves to
	// ~/.grok/auth.json so Hangar reuses the CLI login and refreshes the
	// same tokens in place.
	AuthFile string `yaml:"auth_file,omitempty"`
	// Enabled opts this provider into the release's eligibility matrix.
	// Missing or false leaves it unavailable; true is an operator
	// approval. Boot-time registry setting (restart required).
	Enabled *bool `yaml:"enabled,omitempty"`
}

// OpencodeGoSettings tunes the opencode-go gateway integration.
type OpencodeGoSettings struct {
	// BaseURL overrides the opencode-go gateway base
	// (default https://opencode.ai/zen/v1).
	BaseURL string `yaml:"base_url"`
	// ZenBaseURL is the pay-per-token gateway base used for the
	// ZenModels list. Omitted (and zero) selects the documented default
	// https://opencode.ai/inference/openai/v1 whenever ZenModels is
	// nonempty; an empty ZenModels list serves no pay-per-token models.
	ZenBaseURL string `yaml:"zen_base_url,omitempty"`
	// ZenModels lists model ids the Go plan does not carry but the same
	// oc_sk key can reach on the pay-per-token gateway (e.g.
	// muse-ember-1.0). They join /v1/models and route to ZenBaseURL;
	// every other id keeps riding BaseURL.
	ZenModels []string `yaml:"zen_models,omitempty"`
	// Enabled opts this provider into the release's eligibility matrix.
	// Missing or false leaves it unavailable; true is an operator
	// approval. Boot-time registry setting (restart required).
	Enabled *bool `yaml:"enabled,omitempty"`
}

// Models controls which models hangar lists and serves. Nil (no block in
// config.yaml) means every catalog model is visible.
type Models struct {
	// Hidden lists models excluded from /v1/models and rejected on
	// request. Entries use ParseModelSelector: a known first segment
	// (built-in, custom or legacy tinygrad) qualifies "provider/model"
	// as one owner's row; any other first segment is part of a bare
	// model id that hides that id on every provider serving it;
	// "*/model" explicitly names a global id. Load normalizes the list
	// (trim, dedupe, sort) and the panel reads and writes qualified ids
	// only.
	Hidden []string `yaml:"hidden,omitempty"`

	// ContextWindows names a model's context window in tokens for
	// catalogs whose native /models publishes none. Keys follow the
	// hidden-list selector grammar, including "*/model" for an explicit
	// global pin. The listing adds context_length and context_window to
	// such an entry; an entry that names its own window is left
	// untouched. Load trims the keys and drops empty keys and
	// non-positive values.
	ContextWindows map[string]int64 `yaml:"context_windows,omitempty"`
}

// HiddenModels returns the hidden model entries, nil-safe for configs
// without a models block.
func (c *Config) HiddenModels() []string {
	if c.Models == nil {
		return nil
	}
	return c.Models.Hidden
}

// ModelContextWindows returns the pinned context windows, nil-safe for
// configs without a models block.
func (c *Config) ModelContextWindows() map[string]int64 {
	if c == nil || c.Models == nil {
		return nil
	}
	return c.Models.ContextWindows
}

// Duration is a time.Duration that marshals to/from YAML as "30m", "1h30m", ...
type Duration time.Duration

// MarshalYAML implements yaml.Marshaler.
func (d Duration) MarshalYAML() (any, error) {
	return time.Duration(d).String(), nil
}

// UnmarshalYAML implements yaml.Unmarshaler; accepts both "30m" strings and
// bare second counts.
func (d *Duration) UnmarshalYAML(value *yamlNode) error {
	var s string
	if err := value.Decode(&s); err == nil {
		parsed, perr := time.ParseDuration(strings.TrimSpace(s))
		if perr != nil {
			return fmt.Errorf("invalid duration %q: %w", s, perr)
		}
		*d = Duration(parsed)
		return nil
	}
	var secs int64
	if err := value.Decode(&secs); err != nil {
		return fmt.Errorf("duration must be a string like \"30m\" or a number of seconds")
	}
	*d = Duration(time.Duration(secs) * time.Second)
	return nil
}

// D converts to time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// Default returns a Config with every default filled in.
//
// The default bind is loopback-only. While admin.password_hash is empty
// (first run) the panel and API stay reachable only from the machine itself;
// the boot log prints how to set the password. Deliberately binding on every
// interface means writing ":8080" (or any non-loopback host) in config.yaml.
func Default() *Config {
	return &Config{
		Server:   Server{Bind: "127.0.0.1:8080"},
		Admin:    Admin{AuthMode: AuthModePassword},
		DataDir:  "data",
		LogLevel: "info",
		Routing: Routing{
			Strategy:        StrategyFillFirst,
			SessionAffinity: true,
			AffinityTTL:     Duration(24 * time.Hour),
			Failover: Failover{
				MaxAttempts:       2,
				Cooldown:          Duration(5 * time.Minute),
				TransientStatuses: []int{408, 500, 502, 503, 504},
			},
		},
		Usage: Usage{Retention: Duration(30 * 24 * time.Hour)},
		Providers: Providers{
			Codex: CodexSettings{
				BaseURL:       "https://chatgpt.com/backend-api/codex",
				AuthBaseURL:   "https://auth.openai.com",
				ClientID:      "app_EMoamEEZ73f0CkXaXp7hrann",
				ClientVersion: "0.177.3",
			},
			Claude: ClaudeSettings{
				BaseURL:      "https://api.anthropic.com",
				AuthorizeURL: "https://claude.ai/oauth/authorize",
				TokenURL:     "https://platform.claude.com/v1/oauth/token",
				ClientID:     "9d1c250a-e61b-44d9-88ed-5944d1962f5e",
				RedirectURI:  "http://localhost:54545/callback",
			},
			Grok: GrokSettings{
				BaseURL:       "https://cli-chat-proxy.grok.com/v1",
				AuthURL:       "https://auth.x.ai",
				ClientID:      "b1a00492-073a-47ea-816f-4c329264a828",
				ClientVersion: "1.0.106",
			},
			OpencodeGo: OpencodeGoSettings{
				BaseURL: "https://opencode.ai/zen/v1",
			},
			Cursor: CursorSettings{
				BaseURL: "https://api2.cursor.sh",
			},
		},
	}
}

// semverPart is one dot-separated identifier of a pre-release or build
// suffix (the codex CLI ships alpha builds as 0.178.0-alpha.3).
const semverPart = `[0-9A-Za-z-]+`

// clientVersionRe is the shape the codex backend accepts for
// providers.codex.client_version: the version the codex CLI reports,
// major.minor.patch with an optional pre-release and build suffix. The
// backend answers anything else with 400 "Invalid client_version format",
// and an empty or failed catalog read leaves codex out of every picker.
// Four parts (0.177.10.159.0, a rewrite that appended the old pin to the
// new one) and non-numeric parts are the shapes that shipped that way.
var clientVersionRe = regexp.MustCompile(
	`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)` + // major.minor.patch
		`(-` + semverPart + `(\.` + semverPart + `)*)?` + // -pre.release
		`(\+` + semverPart + `(\.` + semverPart + `)*)?$`, // +build.metadata
)

// Validate checks semantic constraints and returns a useful error naming the
// offending field. ApplyDefaults must have run first (Load does it).
func (c *Config) Validate() error {
	if c.Server.Bind == "" {
		return fmt.Errorf("server.bind: must not be empty")
	}
	if _, err := net.ResolveTCPAddr("tcp", c.Server.Bind); err != nil {
		return fmt.Errorf("server.bind: invalid listen address %q: %w", c.Server.Bind, err)
	}
	if !clientVersionRe.MatchString(c.Providers.Codex.ClientVersion) {
		return fmt.Errorf("providers.codex.client_version: %q is not a version the codex backend accepts; use the codex CLI's version (major.minor.patch, e.g. 0.177.3)", c.Providers.Codex.ClientVersion)
	}

	switch c.Routing.Strategy {
	case StrategyFillFirst, StrategyRoundRobin:
	default:
		return fmt.Errorf("routing.strategy: unknown strategy %q (want %q or %q)",
			c.Routing.Strategy, StrategyFillFirst, StrategyRoundRobin)
	}

	switch c.Admin.AuthMode {
	case "", AuthModePassword:
		// default (filled by ApplyDefaults) — today's behavior
	case AuthModeGateway:
		// Gateway mode without a secret would trust nothing but stale
		// session cookies and lock the public URL out; refuse at parse
		// time so a hand-edited config cannot brick the panel.
		if n := len(c.Admin.GatewaySecret); n < 16 {
			return fmt.Errorf("admin.gateway_secret: must be at least 16 characters in gateway mode, got %d", n)
		}
	default:
		return fmt.Errorf("admin.auth_mode: unknown mode %q (want %q or %q)",
			c.Admin.AuthMode, AuthModePassword, AuthModeGateway)
	}

	if c.Routing.AffinityTTL.D() < 0 {
		return fmt.Errorf("routing.affinity_ttl: must not be negative")
	}
	if c.Routing.Failover.MaxAttempts < 0 {
		return fmt.Errorf("routing.failover.max_attempts: must not be negative, got %d", c.Routing.Failover.MaxAttempts)
	}
	if c.Routing.Failover.Cooldown.D() < 0 {
		return fmt.Errorf("routing.failover.cooldown: must not be negative")
	}
	if c.Routing.Failover.HoldThrottle.MaxWait.D() < 0 {
		return fmt.Errorf("routing.failover.hold_throttle.max_wait: must not be negative")
	}
	if c.Routing.Failover.HoldThrottle.MaxWait.D() > 10*time.Minute {
		return fmt.Errorf("routing.failover.hold_throttle.max_wait: must be 10m or less")
	}
	for i, id := range c.Providers.OpencodeGo.ZenModels {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("providers.opencode-go.zen_models[%d]: must not be empty", i)
		}
	}
	for i, entry := range c.HiddenModels() {
		if _, err := c.ParseModelSelector(entry); err != nil {
			return fmt.Errorf("models.hidden[%d]: %w", i, err)
		}
	}
	for key, window := range c.ModelContextWindows() {
		if _, err := c.ParseModelSelector(key); err != nil {
			return fmt.Errorf("models.context_windows[%s]: %w", key, err)
		}
		if window <= 0 {
			return fmt.Errorf("models.context_windows[%s]: must be a positive number of tokens", key)
		}
	}
	if c.Updates != nil && c.Updates.Repo != "" && !repoSlugRe.MatchString(c.Updates.Repo) {
		return fmt.Errorf("updates.repo: %q is not a GitHub repository (owner/name)", c.Updates.Repo)
	}

	customIDs := make([]string, 0, len(c.CustomProviders))
	for id := range c.CustomProviders {
		customIDs = append(customIDs, id)
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		if err := ValidateCustomProviderID(id); err != nil {
			return fmt.Errorf("custom_providers[%s]: %w", id, err)
		}
		if err := c.CustomProviders[id].Validate(id); err != nil {
			return fmt.Errorf("custom_providers[%s]: %w", id, err)
		}
	}

	seenAccount := map[string]string{}
	for i := range c.Accounts {
		a := &c.Accounts[i]
		path := fmt.Sprintf("accounts[%d]", i)
		if a.ID == "" {
			return fmt.Errorf("%s.id: must not be empty", path)
		}
		if a.Provider == "" {
			return fmt.Errorf("%s.provider: must not be empty", path)
		}
		if a.AuthFile == "" {
			return fmt.Errorf("%s.auth_file: must not be empty (credentials never live in config.yaml)", path)
		}
		if prev, dup := seenAccount[a.ID]; dup {
			return fmt.Errorf("%s.id: duplicate account id %q (also used by %s)", path, a.ID, prev)
		}
		seenAccount[a.ID] = path
	}

	seenKey := map[string]string{}
	seenKeyName := map[string]bool{}
	for i := range c.APIKeys {
		k := &c.APIKeys[i]
		path := fmt.Sprintf("api_keys[%d]", i)
		if k.Name == "" {
			return fmt.Errorf("%s.name: must not be empty", path)
		}
		if seenKeyName[k.Name] {
			return fmt.Errorf("%s.name: duplicate name %q (also used by another api key entry)", path, k.Name)
		}
		seenKeyName[k.Name] = true
		if err := validateKeyHash(k.KeyHash); err != nil {
			return fmt.Errorf("%s.key_hash: %w", path, err)
		}
		if prev, dup := seenKey[k.KeyHash]; dup {
			return fmt.Errorf("%s.key_hash: duplicate key hash (also used by %s)", path, prev)
		}
		seenKey[k.KeyHash] = path
		if k.RPM < 0 {
			return fmt.Errorf("%s.rpm: must not be negative, got %d", path, k.RPM)
		}
		for j, id := range k.Accounts {
			if _, ok := seenAccount[id]; !ok {
				return fmt.Errorf("%s.accounts[%d]: unknown account id %q", path, j, id)
			}
		}
	}
	seenOrder := map[string]bool{}
	for i, id := range c.Routing.AccountOrder {
		if _, ok := seenAccount[id]; !ok {
			return fmt.Errorf("routing.account_order[%d]: unknown account id %q", i, id)
		}
		if seenOrder[id] {
			return fmt.Errorf("routing.account_order[%d]: duplicate account id %q", i, id)
		}
		seenOrder[id] = true
	}

	if c.Usage.Retention.D() < 0 {
		return fmt.Errorf("usage.retention: must not be negative (0 or omitted uses the 720h default)")
	}

	if c.DataDir == "" {
		return fmt.Errorf("data_dir: must not be empty")
	}
	return nil
}

// validateKeyHash enforces the stored form: 64 lowercase hex chars (sha256).
// A malformed hash would silently never match any presented key, so configs
// get a precise error instead.
func validateKeyHash(h string) error {
	if h == "" {
		return fmt.Errorf("must not be empty")
	}
	if len(h) != 64 {
		return fmt.Errorf("must be 64 hex characters (sha256), got %d", len(h))
	}
	for _, r := range h {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		default:
			return fmt.Errorf("must be lowercase hex, got %q", r)
		}
	}
	return nil
}

// AccountByID returns the account with the given id.
func (c *Config) AccountByID(id string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// Clone returns a deep copy of c (via a YAML round trip). Callers mutating a
// snapshot before Save must clone first: Current() hands out the shared
// snapshot.
func (c *Config) Clone() *Config {
	raw, err := yamlMarshal(c)
	if err != nil {
		// Round-trip of a validated config cannot fail; fall back to shallow.
		out := *c
		return &out
	}
	out, err := Parse(raw)
	if err != nil {
		out := *c
		return &out
	}
	return out
}

// EnabledAccounts returns accounts that participate in routing, in config order.
func (c *Config) EnabledAccounts() []Account {
	out := make([]Account, 0, len(c.Accounts))
	for _, a := range c.Accounts {
		if a.IsEnabled() {
			out = append(out, a)
		}
	}
	return out
}

// ApplyDefaults fills every empty field with its default and returns the
// config for chaining.
func (c *Config) ApplyDefaults() *Config {
	def := Default()
	if c.Server.Bind == "" {
		c.Server.Bind = def.Server.Bind
	}
	if c.Admin.AuthMode == "" {
		c.Admin.AuthMode = AuthModePassword
	}
	if c.DataDir == "" {
		c.DataDir = def.DataDir
	}
	if c.LogLevel == "" {
		c.LogLevel = def.LogLevel
	}
	if c.Routing.Strategy == "" {
		c.Routing.Strategy = def.Routing.Strategy
	}
	if c.Routing.AffinityTTL == 0 {
		c.Routing.AffinityTTL = def.Routing.AffinityTTL
	}
	if c.Routing.Failover.MaxAttempts == 0 {
		c.Routing.Failover.MaxAttempts = def.Routing.Failover.MaxAttempts
	}
	if c.Routing.Failover.Cooldown == 0 {
		c.Routing.Failover.Cooldown = def.Routing.Failover.Cooldown
	}
	if c.Routing.Failover.TransientStatuses == nil {
		c.Routing.Failover.TransientStatuses = def.Routing.Failover.TransientStatuses
	}
	if c.Usage.Retention == 0 {
		c.Usage.Retention = def.Usage.Retention
	}
	if c.Providers.Codex.BaseURL == "" {
		c.Providers.Codex.BaseURL = def.Providers.Codex.BaseURL
	}
	if c.Providers.Codex.AuthBaseURL == "" {
		c.Providers.Codex.AuthBaseURL = def.Providers.Codex.AuthBaseURL
	}
	if c.Providers.Codex.ClientID == "" {
		c.Providers.Codex.ClientID = def.Providers.Codex.ClientID
	}
	if c.Providers.Codex.ClientVersion == "" {
		c.Providers.Codex.ClientVersion = def.Providers.Codex.ClientVersion
	}
	if c.Providers.Claude.BaseURL == "" {
		c.Providers.Claude.BaseURL = def.Providers.Claude.BaseURL
	}
	if c.Providers.Claude.AuthorizeURL == "" {
		c.Providers.Claude.AuthorizeURL = def.Providers.Claude.AuthorizeURL
	}
	if c.Providers.Claude.TokenURL == "" {
		c.Providers.Claude.TokenURL = def.Providers.Claude.TokenURL
	}
	if c.Providers.Claude.ClientID == "" {
		c.Providers.Claude.ClientID = def.Providers.Claude.ClientID
	}
	if c.Providers.Claude.RedirectURI == "" {
		c.Providers.Claude.RedirectURI = def.Providers.Claude.RedirectURI
	}
	if c.Providers.Grok.BaseURL == "" {
		c.Providers.Grok.BaseURL = def.Providers.Grok.BaseURL
	}
	if c.Providers.Grok.AuthURL == "" {
		c.Providers.Grok.AuthURL = def.Providers.Grok.AuthURL
	}
	if c.Providers.Grok.ClientID == "" {
		c.Providers.Grok.ClientID = def.Providers.Grok.ClientID
	}
	if c.Providers.Grok.ClientVersion == "" {
		c.Providers.Grok.ClientVersion = def.Providers.Grok.ClientVersion
	}
	if c.Providers.OpencodeGo.BaseURL == "" {
		c.Providers.OpencodeGo.BaseURL = def.Providers.OpencodeGo.BaseURL
	}
	if c.Providers.Cursor.BaseURL == "" {
		c.Providers.Cursor.BaseURL = "https://api2.cursor.sh"
	}
	if len(c.Providers.OpencodeGo.ZenModels) > 0 {
		c.Providers.OpencodeGo.ZenModels = normalizeZenModels(c.Providers.OpencodeGo.ZenModels)
		if c.Providers.OpencodeGo.ZenBaseURL == "" {
			c.Providers.OpencodeGo.ZenBaseURL = defaultZenBaseURL
		}
	}
	if c.Models != nil {
		c.Models.Hidden = normalizeHiddenModels(c.Models.Hidden)
		c.Models.ContextWindows = normalizeContextWindows(c.Models.ContextWindows)
	}
	c.CustomProviders = normalizeCustomProviders(c.CustomProviders)
	return c
}

// normalizeContextWindows trims the keys and drops empty keys and
// non-positive values; an emptied map collapses to nil so Save drops it.
func normalizeContextWindows(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, window := range in {
		key = strings.TrimSpace(key)
		if key == "" || window <= 0 {
			continue
		}
		out[key] = window
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeZenModels trims and dedupes providers.opencode-go.zen_models,
// keeping the operator's order (it reads as an allowlist, so order is
// meaningful to humans even though routing does not use it).
func normalizeZenModels(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeHiddenModels trims, drops empties, dedupes and sorts the hidden
// model list so config.yaml and the panel always see one canonical form.
// An emptied list collapses to nil so Save drops the block entirely.
func normalizeHiddenModels(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, entry := range in {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		out = append(out, entry)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}
