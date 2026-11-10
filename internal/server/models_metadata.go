// Model details are a projection of catalog facts for the operator panel.
// They never participate in visibility, catalog ownership or request routing.
package server

import "encoding/json"

type modelDetails struct {
	DisplayName     string   `json:"display_name,omitempty"`
	ContextWindow   int64    `json:"context_window,omitempty"`
	ReasoningLevels []string `json:"reasoning_levels,omitempty"`
}

func detailsFromCatalog(raw json.RawMessage) modelDetails {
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
	seen := make(map[string]bool)
	for _, level := range source.Reasoning {
		if level.Effort != "" && !seen[level.Effort] {
			details.ReasoningLevels = append(details.ReasoningLevels, level.Effort)
			seen[level.Effort] = true
		}
	}
	return details
}
