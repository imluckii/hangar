// Model details are a projection of catalog facts for the operator panel.
// They never participate in visibility, catalog ownership or request routing.
package server

import (
	"encoding/json"

	"github.com/imluckii/hangar/internal/config"
)

type modelDetails struct {
	DisplayName     string   `json:"display_name,omitempty"`
	ContextWindow   int64    `json:"context_window,omitempty"`
	ReasoningLevels []string `json:"reasoning_levels,omitempty"`
}

// detailsFromCatalog projects the panel's facts. gateCapabilities suppresses
// reasoning levels for a provider whose Responses face is the legacy chat
// translation, because that path refuses reasoning controls; the context
// figure still follows the shared precedence.
func detailsFromCatalog(raw json.RawMessage, gateCapabilities bool) modelDetails {
	var source struct {
		DisplayName   string `json:"display_name"`
		ContextWindow int64  `json:"context_window"`
		Reasoning     []struct {
			Effort string `json:"effort"`
		} `json:"supported_reasoning_levels"`
	}
	if json.Unmarshal(raw, &source) != nil {
		return modelDetails{}
	}
	details := modelDetails{DisplayName: source.DisplayName}
	if source.ContextWindow > 0 {
		details.ContextWindow = source.ContextWindow
	}
	if gateCapabilities {
		return details
	}
	seen := make(map[string]bool)
	for _, level := range source.Reasoning {
		if level.Effort != "" && !seen[level.Effort] {
			details.ReasoningLevels = append(details.ReasoningLevels, level.Effort)
			seen[level.Effort] = true
		}
	}
	return details
}

// Provider directory facts for admin model rows. This is the projection of
// the same metadata GET /api/admin/providers serves, so the panel renders a
// custom provider's configured label and its real activation state instead
// of guessing from the id. It is the seam E5's provider-directory accessor
// replaces once that endpoint is live: keep the field names and the values.
const (
	providerKindBuiltin = "builtin"
	providerKindCustom  = "custom"

	activationActive          = "active"
	activationRestartRequired = "restart_required"
	activationUnavailable     = "unavailable"
)

// builtinProviderLabels are the display names of the first-class providers.
// A custom provider's configured label wins over these; the legacy tinygrad
// identity keeps its historical label through the resolver.
var builtinProviderLabels = map[string]string{
	"codex":       "Codex",
	"claude":      "Claude",
	"grok":        "Grok",
	"opencode-go": "OpenCode Go",
	"zai":         "Z.ai",
	"cursor":      "Cursor",
}

// providerMeta is one provider's display identity.
type providerMeta struct {
	Label      string
	Kind       string
	Activation string
}

// providerMetaFor resolves one provider's label, kind and activation from
// the live snapshot. Activation is honest about this process: a provider the
// operator enabled but that has no runtime client yet needs a restart, not a
// registry error.
func (s *Server) providerMetaFor(cfg *config.Config, id string) providerMeta {
	meta := providerMeta{Label: id, Kind: providerKindBuiltin}
	if label, ok := builtinProviderLabels[id]; ok {
		meta.Label = label
	}
	if definition, ok := cfg.EffectiveCustomProviders()[id]; ok {
		meta.Kind = providerKindCustom
		if definition.Label != "" {
			meta.Label = definition.Label
		}
	}
	switch {
	case id == "" || !cfg.ProviderEnabled(id):
		meta.Activation = activationUnavailable
	default:
		if _, registered := s.providers[id]; registered {
			meta.Activation = activationActive
		} else {
			meta.Activation = activationRestartRequired
		}
	}
	return meta
}

// modelVisibilityFromConfig indexes the hidden set with the shared selector
// grammar in config.ParseModelSelector: a recognized first segment names one
// provider's row, "*/model" names the id globally even when its first
// segment looks like a provider, and an unknown first segment is part of a
// bare id. The server's request path uses the same rule; this constructor is
// the one every surface reads so they cannot disagree.
func modelVisibilityFromConfig(cfg *config.Config) modelVisibility {
	if cfg == nil {
		return modelVisibility{}
	}
	entries := cfg.HiddenModels()
	if len(entries) == 0 {
		return modelVisibility{}
	}
	view := modelVisibility{
		bare:      make(map[string]bool, len(entries)),
		qualified: make(map[string]bool, len(entries)),
	}
	for _, entry := range entries {
		selector, err := cfg.ParseModelSelector(entry)
		if err != nil {
			continue // unreachable for a validated config
		}
		if selector.Qualified() {
			view.qualified[selector.Provider+"/"+selector.Model] = true
			continue
		}
		view.bare[selector.Model] = true
	}
	return view
}
