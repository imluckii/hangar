package usage

import (
	"bytes"
	"encoding/json"
)

// Tokens is the normalized token tuple extracted from a provider reply.
type Tokens struct {
	Input      int64
	Output     int64
	Cached     int64
	Reasoning  int64 // the thinking share of output, when the face reports it
	CacheWrite int64 // anthropic-style cache_creation_input_tokens
}

// rawUsage covers the field spellings seen across faces: OpenAI
// chat/completions (prompt_tokens/completion_tokens,
// prompt_tokens_details.cached_tokens), the responses dialect
// (input_tokens/output_tokens, input_tokens_details.cached_tokens,
// output_tokens_details.reasoning_tokens), and the Anthropic face
// (cache_read_input_tokens/cache_creation_input_tokens).
type rawUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
	PromptDetails       *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	CompletionDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	OutputDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u *rawUsage) tokens() (Tokens, bool) {
	if u == nil {
		return Tokens{}, false
	}
	in, out := u.PromptTokens, u.CompletionTokens
	if in == 0 && out == 0 {
		in, out = u.InputTokens, u.OutputTokens
	}
	cached := int64(0)
	if u.PromptDetails != nil {
		cached = u.PromptDetails.CachedTokens
	}
	if cached == 0 && u.InputDetails != nil {
		cached = u.InputDetails.CachedTokens
	}
	t := Tokens{Input: in, Output: out, Cached: cached}
	if u.CompletionDetails != nil {
		t.Reasoning = u.CompletionDetails.ReasoningTokens
	}
	if t.Reasoning == 0 && u.OutputDetails != nil {
		t.Reasoning = u.OutputDetails.ReasoningTokens
	}
	if u.CacheReadTokens > 0 || u.CacheCreationTokens > 0 {
		t.Input += u.CacheReadTokens + u.CacheCreationTokens
		t.Cached = u.CacheReadTokens
		t.CacheWrite = u.CacheCreationTokens
	}
	return t, true
}

// ParseUsage pulls token counts out of a client-face JSON document or SSE
// data payload: {"usage":{...}} or {"response":{"usage":{...}}}. It reports
// false when the payload carries no usage object (most stream deltas).
func ParseUsage(raw []byte) (Tokens, bool) {
	if !bytes.Contains(raw, []byte("usage")) {
		return Tokens{}, false
	}
	var shapes struct {
		Usage    *rawUsage `json:"usage"`
		Response *struct {
			Usage *rawUsage `json:"usage"`
		} `json:"response"`
		Message *struct {
			Usage *rawUsage `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &shapes); err != nil {
		return Tokens{}, false
	}
	if t, ok := shapes.Usage.tokens(); ok {
		return t, true
	}
	if shapes.Response != nil {
		return shapes.Response.Usage.tokens()
	}
	if shapes.Message != nil {
		return shapes.Message.Usage.tokens()
	}
	return Tokens{}, false
}

// usageEvidence mirrors rawUsage with presence, so an explicit zero can be
// told apart from an omitted field: v7 usage_state is "reported" only when at
// least one numeric count actually arrived.
type usageEvidence struct {
	PromptTokens        *float64 `json:"prompt_tokens"`
	CompletionTokens    *float64 `json:"completion_tokens"`
	InputTokens         *float64 `json:"input_tokens"`
	OutputTokens        *float64 `json:"output_tokens"`
	CacheReadTokens     *float64 `json:"cache_read_input_tokens"`
	CacheCreationTokens *float64 `json:"cache_creation_input_tokens"`
	PromptDetails       *struct {
		CachedTokens *float64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputDetails *struct {
		CachedTokens *float64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	CompletionDetails *struct {
		ReasoningTokens *float64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	OutputDetails *struct {
		ReasoningTokens *float64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// present reports at least one numeric token field.
func (u *usageEvidence) present() bool {
	if u == nil {
		return false
	}
	if u.PromptTokens != nil || u.CompletionTokens != nil ||
		u.InputTokens != nil || u.OutputTokens != nil ||
		u.CacheReadTokens != nil || u.CacheCreationTokens != nil {
		return true
	}
	if u.PromptDetails != nil && u.PromptDetails.CachedTokens != nil {
		return true
	}
	if u.InputDetails != nil && u.InputDetails.CachedTokens != nil {
		return true
	}
	if u.CompletionDetails != nil && u.CompletionDetails.ReasoningTokens != nil {
		return true
	}
	if u.OutputDetails != nil && u.OutputDetails.ReasoningTokens != nil {
		return true
	}
	return false
}

// UsageEvidence reports whether raw carries a recognized usage object with at
// least one numeric token count. An explicit 0 counts: the provider said
// "zero", which is an observation, not missing data.
func UsageEvidence(raw []byte) bool {
	if !bytes.Contains(raw, []byte("usage")) {
		return false
	}
	var shapes struct {
		Usage    *usageEvidence `json:"usage"`
		Response *struct {
			Usage *usageEvidence `json:"usage"`
		} `json:"response"`
		Message *struct {
			Usage *usageEvidence `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &shapes); err != nil {
		return false
	}
	if shapes.Usage.present() {
		return true
	}
	if shapes.Response != nil && shapes.Response.Usage.present() {
		return true
	}
	if shapes.Message != nil && shapes.Message.Usage.present() {
		return true
	}
	return false
}
