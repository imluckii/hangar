package config

import "sort"

// builtinEligibility is the release's opt-in matrix: every first-class
// subscription provider is unavailable unless the operator writes
// providers.<id>.enabled: true. The zero value (an old YAML with no key) is
// deliberately "off".
var builtinEligibility = []string{"claude", "codex", "grok", "opencode-go", "zai"}

// ProviderEnabled reports whether id is eligible in this configuration.
//
// The five built-in subscription providers follow their optional enabled
// flag: missing, nil or false means unavailable; only explicit true is
// enabled. A configured custom provider (including the legacy tinygrad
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
		return boolEnabled(c.Providers.Claude.Enabled)
	case "codex":
		return boolEnabled(c.Providers.Codex.Enabled)
	case "grok":
		return boolEnabled(c.Providers.Grok.Enabled)
	case "opencode-go":
		return boolEnabled(c.Providers.OpencodeGo.Enabled)
	case "zai":
		return boolEnabled(c.Providers.Zai.Enabled)
	}
	_, ok := c.EffectiveCustomProviders()[id]
	return ok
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
