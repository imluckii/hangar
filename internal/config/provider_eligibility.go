package config

import "sort"

// builtinEligibility lists the built-in subscription providers that carry
// an enabled flag.
var builtinEligibility = []string{"claude", "codex", "grok", "opencode-go", "zai"}

// defaultOnProviders run unless the operator writes enabled: false. Every
// other built-in provider stays off until the operator opts in.
var defaultOnProviders = map[string]bool{"codex": true, "claude": true}

// ProviderEnabled reports whether id is eligible in this configuration.
//
// The five built-in subscription providers follow their optional enabled
// flag. Codex and Claude are on when the flag is missing (the zero value, an
// old YAML with no key); grok, opencode-go and zai are off until an explicit
// true. A configured custom provider (including the legacy tinygrad
// identity) is enabled by definition here; the runtime's activation state
// decides whether its client has been built yet. Unknown ids are false.
//
// This is a boot-time registry predicate: changing a built-in flag reports a
// restart reason of "providers". Server-side code must still block a live
// flip to false immediately.
func (c *Config) ProviderEnabled(id string) bool {
	if c == nil {
		return false
	}
	switch id {
	case "claude":
		return flagEnabled(c.Providers.Claude.Enabled, id)
	case "codex":
		return flagEnabled(c.Providers.Codex.Enabled, id)
	case "grok":
		return flagEnabled(c.Providers.Grok.Enabled, id)
	case "opencode-go":
		return flagEnabled(c.Providers.OpencodeGo.Enabled, id)
	case "zai":
		return flagEnabled(c.Providers.Zai.Enabled, id)
	}
	_, ok := c.EffectiveCustomProviders()[id]
	return ok
}

// flagEnabled reads a provider's enabled flag: an explicit value decides,
// a missing one falls back to the provider's default.
func flagEnabled(v *bool, id string) bool {
	if v != nil {
		return *v
	}
	return defaultOnProviders[id]
}

// DisabledProviders returns the built-in subscription providers that are not
// explicitly enabled, sorted. Custom providers are not part of this matrix.
func (c *Config) DisabledProviders() []string {
	out := make([]string, 0, len(builtinEligibility))
	for _, id := range builtinEligibility {
		if !c.ProviderEnabled(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func boolEnabled(v *bool) bool { return v != nil && *v }
