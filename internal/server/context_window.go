// Context windows for catalog rows whose native /models publishes none (a
// gateway that serves id, object, created, owned_by and nothing else).
//
// One precedence serves the merged listing, the admin projection and the
// T3/OpenCode mirrors: the operator's global qualified pin, the global bare
// pin, the custom provider's own per-model pin, a window learned from the
// provider's "prompt too long" reply, then the native entry's own figure.
// A learned window outranks the catalog claim because a deployment can serve
// a smaller window than the model family advertises.
//
// The merged /v1/models listing adds context_length and context_window to an
// entry that publishes none. A Hangar pin overrides a custom provider's own
// native figure too (the operator configured that upstream and knows its
// real limit); a built-in provider's native bytes stay untouched.
package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/imluckii/hangar/internal/config"
)

// Vendor phrasings of "your prompt exceeded the window". Each names the
// window itself, which is the only fact worth keeping.
var contextLimitPatterns = []*regexp.Regexp{
	regexp.MustCompile(`model context is (\d{3,9})`),                 // tinygrad
	regexp.MustCompile(`maximum context length (?:is|of) (\d{3,9})`), // OpenAI-compatible, vLLM, SGLang
	regexp.MustCompile(`context window (?:is|of) (\d{3,9})`),         // generic
	regexp.MustCompile(`(\d{3,9})\s+maximum`),                        // Anthropic "prompt is too long: N tokens > M maximum"
}

// parseContextLimit reads the context window a provider names when it
// refuses a prompt for length; 0 when the body does not say. Windows
// outside 1K..100M are a misparse, not a window.
func parseContextLimit(body []byte) int64 {
	if len(body) == 0 || len(body) > 64<<10 {
		return 0
	}
	text := string(body)
	if !strings.Contains(strings.ToLower(text), "context") &&
		!strings.Contains(strings.ToLower(text), "prompt is too long") {
		return 0
	}
	for i, pattern := range contextLimitPatterns {
		match := pattern.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		if i == len(contextLimitPatterns)-1 && !strings.Contains(strings.ToLower(text), "prompt is too long") {
			continue // the bare "N maximum" phrase is Anthropic's; nowhere else
		}
		var n int64
		if _, err := fmt.Sscanf(match[1], "%d", &n); err != nil {
			continue
		}
		if n >= 1_024 && n <= 100_000_000 {
			return n
		}
	}
	return 0
}

// nativeContextWindow reads the window a catalog entry publishes itself,
// under any of the names vendors use; 0 when it publishes none. The
// OpenAI-compatible catalogs (opencode-go) name it limit.context, the same
// figure their relay entries carry.
func nativeContextWindow(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var m struct {
		ContextWindow  int64 `json:"context_window"`
		ContextLength  int64 `json:"context_length"`
		MaxInputTokens int64 `json:"max_input_tokens"`
		Limit          struct {
			Context int64 `json:"context"`
		} `json:"limit"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	for _, n := range []int64{m.ContextWindow, m.ContextLength, m.MaxInputTokens, m.Limit.Context} {
		if n > 0 {
			return n
		}
	}
	return 0
}

// withContextWindow appends context_length and context_window to a native
// catalog entry that publishes none. The native bytes and their key order
// stay intact (the fields are appended before the closing brace), and an
// entry that names its own window, or a row with nothing to add, is
// returned untouched so passthrough stays byte-for-byte.
func withContextWindow(raw json.RawMessage, window int64) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' || window <= 0 {
		return raw
	}
	if nativeContextWindow(trimmed) > 0 {
		return raw
	}
	inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
	extra := []byte(fmt.Sprintf(`,"context_length":%d,"context_window":%d`, window, window))
	if len(inner) == 0 {
		extra = extra[1:]
	}
	out := make(json.RawMessage, 0, len(trimmed)+len(extra))
	out = append(out, '{')
	out = append(out, inner...)
	out = append(out, extra...)
	return append(out, '}')
}

// withPinnedContextWindow writes an operator's pin into an entry that may
// already publish its own window: context_length and context_window both
// carry the pin, and every other native byte and key keeps its place. A
// custom provider's definition is operator-owned, so its own claim does not
// outrank the pin.
func withPinnedContextWindow(raw json.RawMessage, window int64) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' || window <= 0 {
		return raw
	}
	doc, err := parseJSONC(trimmed)
	if err != nil || doc.kind != '{' {
		return raw
	}
	value := []byte(fmt.Sprintf("%d", window))
	missing := make(map[string]any, 2)
	var edits []jsoncEdit
	for _, key := range []string{"context_length", "context_window"} {
		field := doc.field(key)
		if field == nil {
			missing[key] = window
			continue
		}
		if string(trimmed[field.start:field.end]) != string(value) {
			edits = append(edits, jsoncEdit{start: field.start, end: field.end, text: value})
		}
	}
	if len(edits) > 0 {
		out := applyJSONCEdits(trimmed, edits)
		// Parse the result so the insert below lands on current offsets.
		if doc, err = parseJSONC(out); err != nil || doc.kind != '{' {
			return raw
		}
		trimmed = out
	}
	if len(missing) == 0 {
		return trimmed
	}
	insert, err := doc.insert(trimmed, missing)
	if err != nil {
		return raw
	}
	return applyJSONCEdits(trimmed, insert)
}

// pinnedContextWindow is the operator's models.context_windows value for one
// row, read with the shared selector grammar: a qualified pin names one
// provider's row, "*/model" and any bare id name the model globally. The
// qualified pin wins over the global one.
func pinnedContextWindow(cfg *config.Config, providerName, id string) int64 {
	pins := cfg.ModelContextWindows()
	if len(pins) == 0 {
		return 0
	}
	var bare, explicit int64
	for raw, window := range pins {
		if window <= 0 {
			continue
		}
		selector, err := cfg.ParseModelSelector(raw)
		if err != nil {
			continue // unreachable for a validated config
		}
		if selector.Qualified() {
			if selector.Provider == providerName && selector.Model == id {
				return window
			}
			continue
		}
		if selector.Model != id {
			continue
		}
		if selector.Global {
			explicit = window
		} else {
			bare = window
		}
	}
	if explicit > 0 {
		return explicit
	}
	return bare
}

// customContextWindow is the custom provider's own per-model pin, written
// under custom_providers.<id>.context_windows.
func customContextWindow(cfg *config.Config, providerName, id string) int64 {
	if cfg == nil {
		return 0
	}
	definition, ok := cfg.EffectiveCustomProviders()[providerName]
	if !ok {
		return 0
	}
	return definition.ContextWindows[id]
}

// isCustomProviderID reports whether the id resolves to a custom provider
// (including the legacy tinygrad compatibility identity).
func isCustomProviderID(cfg *config.Config, id string) bool {
	if cfg == nil {
		return false
	}
	_, ok := cfg.EffectiveCustomProviders()[id]
	return ok
}

// hasContextOverride reports whether an operator pinned this row, ignoring a
// learned or native value.
func hasContextOverride(cfg *config.Config, providerName, id string) bool {
	return pinnedContextWindow(cfg, providerName, id) > 0 || customContextWindow(cfg, providerName, id) > 0
}

// contextWindowFor applies the full precedence for one row. native is the
// figure the row's own catalog entry publishes, or 0 for a caller that only
// has the operator pins (the T3/OpenCode mirrors).
func (s *Server) contextWindowFor(cfg *config.Config, providerName, id string, native int64) int64 {
	if pin := pinnedContextWindow(cfg, providerName, id); pin > 0 {
		return pin
	}
	if pin := customContextWindow(cfg, providerName, id); pin > 0 {
		return pin
	}
	if learned, ok := s.learnedContext.Load(providerName + "/" + id); ok {
		if n, ok := learned.(int64); ok && n > 0 {
			return n
		}
	}
	return native
}

// effectiveContextWindow is the window to publish for one catalog row.
func (s *Server) effectiveContextWindow(providerName, id string, native int64) int64 {
	if s.cfg == nil {
		return native
	}
	return s.contextWindowFor(s.cfg.Current(), providerName, id, native)
}

// catalogEntry is a merged-listing row with its context window added when
// the vendor's catalog publishes none, or replaced when an operator pin owns
// a custom provider's row.
func (s *Server) catalogEntry(m mergedModel) json.RawMessage {
	if s.cfg == nil {
		return withContextWindow(m.Raw, nativeContextWindow(m.Raw))
	}
	cfg := s.cfg.Current()
	window := s.contextWindowFor(cfg, m.Provider, m.ID, nativeContextWindow(m.Raw))
	if window <= 0 {
		return m.Raw
	}
	if isCustomProviderID(cfg, m.Provider) && hasContextOverride(cfg, m.Provider, m.ID) {
		return withPinnedContextWindow(m.Raw, window)
	}
	return withContextWindow(m.Raw, window)
}

// learnContextWindow records the window a provider named when refusing a
// prompt for length, so the next catalog read publishes it. A value the
// provider already told us is not re-logged.
func (s *Server) learnContextWindow(providerName, id string, body []byte) {
	if providerName == "" || id == "" {
		return
	}
	n := parseContextLimit(body)
	if n == 0 {
		return
	}
	key := providerName + "/" + id
	if prev, ok := s.learnedContext.Load(key); ok && prev == n {
		return
	}
	s.learnedContext.Store(key, n)
	s.logger.Info("learned model context window", "provider", providerName, "model", id, "context_window", n)
	// A relay entry the sync wrote without a window gains it now rather than
	// at the next catalog cadence.
	s.queueOpencodeSync("learned context window")
}
