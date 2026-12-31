// Model details are a projection of catalog facts for the operator panel.
// They never participate in visibility, catalog ownership or request routing.
package server

import (
	"encoding/json"
	"slices"

	"github.com/imluckii/hangar/internal/config"
)

// Model kinds, read from the catalog entry's `type`.
const (
	modelKindChat      = "chat"
	modelKindEmbedding = "embedding"
	modelKindDecision  = "decision"
	modelKindOther     = "other"
)

type modelDetails struct {
	DisplayName     string   `json:"display_name,omitempty"`
	ContextWindow   int64    `json:"context_window,omitempty"`
	ReasoningLevels []string `json:"reasoning_levels,omitempty"`
}

// detailsFromCatalog projects the panel's facts. It reads both catalog
// dialects Hangar serves: the codex native entry (display_name,
// supported_reasoning_levels, context_window) and the OpenAI-compatible one
// (name, capabilities.reasoning.effort, limit.context), so every row carries
// the name a picker shows and the figures the relay already publishes.
// Reasoning levels come from catalogReasoning, the one reader every surface
// shares. gateCapabilities suppresses them for a provider whose Responses
// face is the legacy chat translation, because that path refuses reasoning
// controls; the context figure still follows the shared precedence.
func detailsFromCatalog(raw json.RawMessage, gateCapabilities bool) modelDetails {
	var source struct {
		DisplayName string `json:"display_name"`
		Name        string `json:"name"`
	}
	if json.Unmarshal(raw, &source) != nil {
		return modelDetails{}
	}
	details := modelDetails{DisplayName: source.DisplayName}
	if details.DisplayName == "" {
		details.DisplayName = source.Name
	}
	details.ContextWindow = nativeContextWindow(raw)
	if gateCapabilities {
		return details
	}
	details.ReasoningLevels = catalogReasoning(raw).Efforts
	return details
}

// catalogReasoningFacts is what one catalog entry says about reasoning.
type catalogReasoningFacts struct {
	// Efforts lists the published effort values in catalog order, without
	// blanks or repeats. nil when the entry offers none.
	Efforts []string
	// Stated is true when the entry answered the reasoning question in some
	// dialect, including an explicit "supported": false. A caller that
	// falls back to another source (models.dev inheritance) must not do so
	// for a stated entry.
	Stated bool
	// Supported is the explicit capabilities.reasoning.supported flag, nil
	// when the dialect does not publish one.
	Supported *bool
}

// catalogReasoning reads the reasoning controls a catalog entry publishes, in
// every dialect Hangar serves, so the panel projection and the picker sync
// read one answer and cannot disagree:
//
//   - codex native:     supported_reasoning_levels[].effort
//   - models.dev / Go:  capabilities.reasoning.{supported, effort[]}
//   - OpenRouter-style (Neon AI Gateway): reasoning.supported_efforts[]
//     and reasoning_options[] entries of type "effort"
//
// Precedence follows specificity: codex levels, then capabilities.effort,
// then the OpenRouter fields. An explicit "supported": false publishes no
// efforts but still counts as stated. A reasoning_options entry of type
// "toggle" says reasoning can be switched off; it names no effort, so it
// adds no variant: the sync publishes exactly the listed efforts.
func catalogReasoning(raw json.RawMessage) catalogReasoningFacts {
	var source struct {
		Levels       []json.RawMessage `json:"supported_reasoning_levels"`
		Capabilities *struct {
			Reasoning struct {
				Supported *bool    `json:"supported"`
				Effort    []string `json:"effort"`
			} `json:"reasoning"`
		} `json:"capabilities"`
		Reasoning struct {
			SupportedEfforts []string `json:"supported_efforts"`
		} `json:"reasoning"`
		ReasoningOptions []struct {
			Type   string   `json:"type"`
			Values []string `json:"values"`
		} `json:"reasoning_options"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &source) != nil {
		return catalogReasoningFacts{}
	}
	facts := catalogReasoningFacts{}
	add := func(efforts ...string) {
		for _, effort := range efforts {
			if effort == "" || slices.Contains(facts.Efforts, effort) {
				continue
			}
			facts.Efforts = append(facts.Efforts, effort)
		}
	}
	for _, level := range source.Levels {
		var effort string
		if json.Unmarshal(level, &effort) == nil {
			add(effort)
			continue
		}
		var entry struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(level, &entry) == nil {
			add(entry.Effort)
		}
	}
	if facts.Stated = len(source.Levels) > 0; len(facts.Efforts) > 0 {
		return facts
	}
	if source.Capabilities != nil {
		capabilities := source.Capabilities.Reasoning
		facts.Stated = capabilities.Supported != nil || len(capabilities.Effort) > 0
		facts.Supported = capabilities.Supported
		if capabilities.Supported != nil && !*capabilities.Supported {
			return facts
		}
		add(capabilities.Effort...)
		if len(facts.Efforts) > 0 {
			return facts
		}
	}
	if len(source.Reasoning.SupportedEfforts) > 0 {
		facts.Stated = true
		add(source.Reasoning.SupportedEfforts...)
	}
	for _, option := range source.ReasoningOptions {
		if option.Type != "effort" {
			continue
		}
		facts.Stated = true
		add(option.Values...)
	}
	return facts
}

// catalogKind reads what a catalog entry is: chat, embedding, decision, or
// other for anything else. An entry that publishes no type is a chat model
// (every provider that predates the field); an empty, null or unknown type
// is not, which is the same line the relay sync draws: only a chat row is
// ever offered to a picker.
//
// An OpenAI-standard catalog (Neon AI Gateway, OpenRouter) types every entry
// "model" and says what it is under model_type ("language", "embedding").
// There "model" is a chat row unless model_type names another kind; without
// this every row of such a gateway read as "other" and never reached a picker.
func catalogKind(raw json.RawMessage) string {
	if len(raw) == 0 {
		return modelKindChat
	}
	var source struct {
		Type      json.RawMessage `json:"type"`
		ModelType json.RawMessage `json:"model_type"`
	}
	if json.Unmarshal(raw, &source) != nil || len(source.Type) == 0 {
		return modelKindChat
	}
	var kind string
	if json.Unmarshal(source.Type, &kind) != nil || kind == "" {
		return modelKindOther
	}
	if kind == "model" {
		kind = ""
		if len(source.ModelType) != 0 && json.Unmarshal(source.ModelType, &kind) != nil {
			return modelKindOther
		}
		if kind == "" {
			return modelKindChat
		}
	}
	switch kind {
	case modelKindChat, "language":
		return modelKindChat
	case modelKindEmbedding:
		return modelKindEmbedding
	case modelKindDecision:
		return modelKindDecision
	}
	return modelKindOther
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
	if definition, ok := cfg.EffectiveCustomProvider(id); ok {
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
