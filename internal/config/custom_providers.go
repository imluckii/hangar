package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Custom provider vocabulary. These are the only values the config accepts
// today; a future capability gets a new value here rather than a free-form
// string.
const (
	CustomProviderAuthBearer    = "bearer"
	CustomProviderAuthXAPIKey   = "x-api-key"
	CustomProviderQuotaNone     = "none"
	CustomProviderQuotaHeaders  = "openai-headers"
	ResponsesCompatChatPassthru = "chat-passthrough"
	// ResponsesCompatNative forwards the Responses API to an upstream
	// that serves it itself, untouched, instead of translating to chat.
	ResponsesCompatNative = "native"

	// LegacyTinygradProvider is the old first-class tinygrad identity. It is
	// no longer a built-in, but it remains a known selector qualifier and can
	// be used as a custom provider id.
	LegacyTinygradProvider = "tinygrad"
	// LegacyTinygradBaseURL is the old compiled-in gateway default, applied
	// only when the legacy identity is in use and its base is omitted.
	LegacyTinygradBaseURL = "https://llm.tinygrad.win/v1"

	maxCustomProviderLabelRunes = 80
)

// builtinProviderIDs is the release's first-class provider set, sorted for
// help output. Picker order is an API concern; this list is the data source.
var builtinProviderIDs = []string{"claude", "codex", "grok", "opencode-go", "zai"}

var builtinProviderSet = func() map[string]bool {
	out := make(map[string]bool, len(builtinProviderIDs))
	for _, id := range builtinProviderIDs {
		out[id] = true
	}
	return out
}()

// reservedCustomProviderIDs cannot be used for an operator-defined provider.
// tinygrad is deliberately absent: it stays usable as a custom id for the
// compatibility migration.
var reservedCustomProviderIDs = func() map[string]bool {
	out := make(map[string]bool, len(builtinProviderIDs)+6)
	for _, id := range builtinProviderIDs {
		out[id] = true
	}
	for _, id := range []string{"cursor", "custom", "other", "opencode", "openai", "anthropic"} {
		out[id] = true
	}
	return out
}()

var customProviderIDPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)

// BuiltinProviderIDs returns the first-class provider ids in sorted order.
// Callers must not mutate the returned slice.
func BuiltinProviderIDs() []string {
	return append([]string(nil), builtinProviderIDs...)
}

// IsKnownProvider reports whether name is a built-in provider or the legacy
// tinygrad identity. A config-aware caller uses Config.KnownProvider so
// configured custom ids count too.
func IsKnownProvider(name string) bool {
	return builtinProviderSet[name] || name == LegacyTinygradProvider
}

// CustomProvider is one operator-defined OpenAI-compatible gateway.
type CustomProvider struct {
	// Label is the display name; empty defaults to the id.
	Label string `yaml:"label,omitempty"`
	// BaseURL is the full API prefix, including any version segment. One
	// trailing slash is stripped on load.
	BaseURL string `yaml:"base_url"`
	// Auth selects the credential header. Empty defaults to bearer.
	Auth string `yaml:"auth,omitempty"`
	// AllowPrivate permits trusted private HTTPS endpoints and loopback
	// HTTP. It is YAML-only: the panel add flow cannot set it.
	AllowPrivate bool `yaml:"allow_private,omitempty"`
	// Models is an exact, case-sensitive allowlist intersected with the
	// gateway's own /models response. Empty means the full catalog.
	Models []string `yaml:"models,omitempty"`
	// ContextWindows pins token counts per exact model id for catalogs that
	// publish none. Values must be positive.
	ContextWindows map[string]int64 `yaml:"context_windows,omitempty"`
	// Quota is none or openai-headers. Empty defaults to none.
	Quota string `yaml:"quota,omitempty"`
	// ResponsesCompat is empty (chat completions only), native (the
	// upstream serves the Responses API itself and receives it untouched)
	// or chat-passthrough (the tinygrad compatibility translation, accepted
	// for the tinygrad identity alone).
	ResponsesCompat string `yaml:"responses_compat,omitempty"`
	// ResponsesBaseURL is the API prefix of the gateway's Responses
	// endpoint when it does not live under the chat base. Neon AI Gateway
	// serves chat under /v1 and Responses under /openai/v1. Empty means
	// Responses forwards to base_url/responses. Read only with
	// responses_compat: native, and YAML-only like it.
	ResponsesBaseURL string `yaml:"responses_base_url,omitempty"`
}

// Normalized returns a copy with display defaults and canonical base/model
// forms applied. It does not validate; Validate does that with the id.
func (p CustomProvider) Normalized(id string) CustomProvider {
	out := p
	out.Label = strings.TrimSpace(out.Label)
	if out.Label == "" {
		out.Label = id
	}
	out.BaseURL = strings.TrimSuffix(strings.TrimSpace(out.BaseURL), "/")
	out.ResponsesBaseURL = strings.TrimSuffix(strings.TrimSpace(out.ResponsesBaseURL), "/")
	if out.Auth == "" {
		out.Auth = CustomProviderAuthBearer
	}
	if out.Quota == "" {
		out.Quota = CustomProviderQuotaNone
	}
	out.Models = normalizeCustomModels(out.Models)
	out.ContextWindows = normalizeCustomProviderContextWindows(out.ContextWindows)
	return out
}

// ValidateCustomProviderID enforces the stable id grammar and the reserved
// names.
func ValidateCustomProviderID(id string) error {
	if !customProviderIDPattern.MatchString(id) {
		return fmt.Errorf("id %q must match %s", id, customProviderIDPattern.String())
	}
	if reservedCustomProviderIDs[id] {
		return fmt.Errorf("id %q is reserved", id)
	}
	return nil
}

// Validate checks one provider's label, base URL, capability values and
// per-model pins. id is needed for the tinygrad-only compatibility setting.
func (p CustomProvider) Validate(id string) error {
	if err := validateCustomProviderLabel(p.Label); err != nil {
		return err
	}
	if err := validateCustomProviderBaseURL(p.BaseURL, p.AllowPrivate); err != nil {
		return err
	}
	switch p.Auth {
	case "", CustomProviderAuthBearer, CustomProviderAuthXAPIKey:
	default:
		return fmt.Errorf("auth %q: want %q or %q", p.Auth, CustomProviderAuthBearer, CustomProviderAuthXAPIKey)
	}
	switch p.Quota {
	case "", CustomProviderQuotaNone, CustomProviderQuotaHeaders:
	default:
		return fmt.Errorf("quota %q: want %q or %q", p.Quota, CustomProviderQuotaNone, CustomProviderQuotaHeaders)
	}
	switch p.ResponsesCompat {
	case "", ResponsesCompatNative:
	case ResponsesCompatChatPassthru:
		if id != LegacyTinygradProvider {
			return fmt.Errorf("responses_compat %q is only accepted for the %s migration; use %q for an upstream that serves the Responses API itself",
				ResponsesCompatChatPassthru, LegacyTinygradProvider, ResponsesCompatNative)
		}
	default:
		return fmt.Errorf("responses_compat %q: want %q or %q (or leave it unset)", p.ResponsesCompat, ResponsesCompatNative, ResponsesCompatChatPassthru)
	}
	if p.ResponsesBaseURL != "" {
		if p.ResponsesCompat != ResponsesCompatNative {
			return fmt.Errorf("responses_base_url is only read with responses_compat: %q", ResponsesCompatNative)
		}
		if err := validateCustomProviderBaseURL(p.ResponsesBaseURL, p.AllowPrivate); err != nil {
			return fmt.Errorf("responses_%w", err)
		}
	}
	for i, model := range p.Models {
		model = strings.TrimSpace(model)
		if model == "" || hasControl(model) {
			return fmt.Errorf("models[%d]: invalid model id", i)
		}
	}
	for key, window := range p.ContextWindows {
		key = strings.TrimSpace(key)
		if key == "" || hasControl(key) {
			return fmt.Errorf("context_windows: invalid model id %q", key)
		}
		if window <= 0 {
			return fmt.Errorf("context_windows[%s]: must be a positive number of tokens", key)
		}
	}
	return nil
}

// KnownProvider reports whether id is a built-in provider, a configured
// custom provider or the legacy tinygrad identity.
func (c *Config) KnownProvider(id string) bool {
	if IsKnownProvider(id) {
		return true
	}
	if c == nil {
		return false
	}
	_, ok := c.CustomProviders[id]
	return ok
}

// EffectiveCustomProvider looks up one definition without building the whole
// directory. An explicit definition takes precedence over legacy configuration.
func (c *Config) EffectiveCustomProvider(id string) (CustomProvider, bool) {
	if c != nil {
		if p, ok := c.CustomProviders[id]; ok {
			return p.Normalized(id), true
		}
		if id == LegacyTinygradProvider && c.legacyTinygradReferenced() {
			return c.legacyTinygradProvider(), true
		}
	}
	return CustomProvider{}, false
}

// EffectiveCustomProviders returns the configured custom providers plus the
// synthesized legacy tinygrad entry, with defaults filled. An explicit
// custom_providers.tinygrad always wins over the old providers.tinygrad block.
func (c *Config) EffectiveCustomProviders() map[string]CustomProvider {
	if c == nil {
		return nil
	}
	out := make(map[string]CustomProvider, len(c.CustomProviders)+1)
	for id, p := range c.CustomProviders {
		out[id] = p.Normalized(id)
	}
	if _, explicit := out[LegacyTinygradProvider]; !explicit && c.legacyTinygradReferenced() {
		out[LegacyTinygradProvider] = c.legacyTinygradProvider()
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ModelSelector is the parsed form of a models.hidden or
// models.context_windows entry.
type ModelSelector struct {
	// Raw is the original entry (trimmed only for parsing).
	Raw string
	// Provider is set only for a qualified selector whose first segment is
	// a known provider id.
	Provider string
	// Model preserves case and every slash segment after the qualifier.
	Model string
	// Global is true for the explicit "*/model" form, which names a global
	// id even when its first segment looks like a provider.
	Global bool
}

// Qualified reports whether the selector pins one provider's row.
func (s ModelSelector) Qualified() bool { return s.Provider != "" }

// ParseModelSelector applies the shared model-selector grammar:
//
//   - "provider/model" where provider is built-in, configured custom or the
//     legacy tinygrad identity qualifies that provider's row.
//   - any other first segment belongs to the bare model id.
//   - "*/model" explicitly names a global id.
//
// Case and slash segments after a recognized qualifier are preserved. Empty
// selectors, an empty model after a recognized qualifier and empty segments
// after it are errors.
func (c *Config) ParseModelSelector(raw string) (ModelSelector, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ModelSelector{}, fmt.Errorf("model selector must not be empty")
	}

	if strings.HasPrefix(trimmed, "*/") {
		model := strings.TrimPrefix(trimmed, "*/")
		if err := validateSelectedModel(model); err != nil {
			return ModelSelector{}, fmt.Errorf("model selector %q: %w", trimmed, err)
		}
		return ModelSelector{Raw: raw, Model: model, Global: true}, nil
	}

	first, rest, qualified := strings.Cut(trimmed, "/")
	if !qualified {
		return ModelSelector{Raw: raw, Model: trimmed}, nil
	}
	if first == "" {
		return ModelSelector{}, fmt.Errorf("model selector %q: empty provider segment", trimmed)
	}
	if !c.KnownProvider(first) {
		// An unknown first segment is part of a bare, global model id.
		return ModelSelector{Raw: raw, Model: trimmed}, nil
	}
	if err := validateSelectedModel(rest); err != nil {
		return ModelSelector{}, fmt.Errorf("model selector %q: %w", trimmed, err)
	}
	return ModelSelector{Raw: raw, Provider: first, Model: rest}, nil
}

func validateSelectedModel(model string) error {
	if model == "" {
		return fmt.Errorf("missing model id after the qualifier")
	}
	for _, segment := range strings.Split(model, "/") {
		if segment == "" {
			return fmt.Errorf("empty model segment after the qualifier")
		}
	}
	return nil
}

func normalizeCustomProviders(in map[string]CustomProvider) map[string]CustomProvider {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]CustomProvider, len(in))
	for id, p := range in {
		out[id] = p.Normalized(id)
	}
	return out
}

func normalizeCustomModels(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, model := range in {
		model = strings.TrimSpace(model)
		if model == "" || seen[model] {
			continue
		}
		seen[model] = true
		out = append(out, model)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeCustomProviderContextWindows(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, window := range in {
		out[strings.TrimSpace(key)] = window
	}
	return out
}

func (c *Config) legacyTinygradReferenced() bool {
	if c.Providers.Tinygrad.present || strings.TrimSpace(c.Providers.Tinygrad.BaseURL) != "" {
		return true
	}
	for _, a := range c.Accounts {
		if a.Provider == LegacyTinygradProvider {
			return true
		}
	}
	return false
}

func (c *Config) legacyTinygradProvider() CustomProvider {
	base := strings.TrimSpace(c.Providers.Tinygrad.BaseURL)
	if base == "" {
		base = LegacyTinygradBaseURL
	}
	return CustomProvider{
		Label:           "Tinygrad",
		BaseURL:         strings.TrimSuffix(base, "/"),
		Auth:            CustomProviderAuthBearer,
		Quota:           CustomProviderQuotaNone,
		ResponsesCompat: ResponsesCompatChatPassthru,
	}
}

func validateCustomProviderLabel(label string) error {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil
	}
	if utf8.RuneCountInString(label) > maxCustomProviderLabelRunes {
		return fmt.Errorf("label: must be at most %d characters", maxCustomProviderLabelRunes)
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return fmt.Errorf("label: must not contain control characters")
		}
	}
	return nil
}

func validateCustomProviderBaseURL(raw string, allowPrivate bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("base_url: must not be empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("base_url: invalid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base_url: scheme must be http or https")
	}
	if u.User != nil {
		return fmt.Errorf("base_url: must not contain userinfo")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return fmt.Errorf("base_url: must not contain a query string")
	}
	if u.Fragment != "" {
		return fmt.Errorf("base_url: must not contain a fragment")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("base_url: must include a host")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("base_url: invalid port %q", port)
		}
	}

	loopback := isLoopbackHost(host)
	private := loopback || isPrivateHost(host)
	if !allowPrivate {
		if u.Scheme != "https" {
			return fmt.Errorf("base_url: public endpoints must use https (set allow_private for a trusted private endpoint)")
		}
		if private {
			return fmt.Errorf("base_url: private or loopback host requires allow_private: true")
		}
		return nil
	}
	if u.Scheme == "http" && !loopback {
		return fmt.Errorf("base_url: plain http is only allowed for loopback hosts")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := parseIPHost(host)
	return ip != nil && ip.IsLoopback()
}

func isPrivateHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := parseIPHost(host)
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified()
}

func parseIPHost(host string) net.IP {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	return net.ParseIP(host)
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
