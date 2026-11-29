// Context windows for catalog rows whose native /models publishes none
// (tinygrad today: id, object, created, owned_by and nothing else).
//
// Three sources, most trusted first: the operator's models.context_windows
// pin, a window learned from the provider's own "prompt too long" reply,
// then the native entry's own figure. A learned window outranks the
// catalog claim because a deployment can serve a smaller window than the
// model family advertises. The merged /v1/models listing adds
// context_length and context_window to such an entry; an entry that
// names its own window is passed through untouched.
package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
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
// under any of the names vendors use; 0 when it publishes none.
func nativeContextWindow(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var m struct {
		ContextWindow  int64 `json:"context_window"`
		ContextLength  int64 `json:"context_length"`
		MaxInputTokens int64 `json:"max_input_tokens"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	for _, n := range []int64{m.ContextWindow, m.ContextLength, m.MaxInputTokens} {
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

// pinnedContextWindow is the operator's models.context_windows value for
// one row: the qualified "provider/model" entry, else the bare model id.
func (s *Server) pinnedContextWindow(providerName, id string) int64 {
	pins := s.cfg.Current().ModelContextWindows()
	if n := pins[providerName+"/"+id]; n > 0 {
		return n
	}
	return pins[id]
}

// effectiveContextWindow is the window to publish for one catalog row.
func (s *Server) effectiveContextWindow(providerName, id string, native int64) int64 {
	if pin := s.pinnedContextWindow(providerName, id); pin > 0 {
		return pin
	}
	if learned, ok := s.learnedContext.Load(providerName + "/" + id); ok {
		if n, ok := learned.(int64); ok && n > 0 {
			return n
		}
	}
	return native
}

// catalogEntry is a merged-listing row with its context window added when
// the vendor's catalog publishes none.
func (s *Server) catalogEntry(m mergedModel) json.RawMessage {
	return withContextWindow(m.Raw, s.effectiveContextWindow(m.Provider, m.ID, nativeContextWindow(m.Raw)))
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
}
