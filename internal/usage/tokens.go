package usage

import (
	"bytes"
	"encoding/json"
)

// Tokens is the normalized token triple extracted from a provider reply.
type Tokens struct {
	Input  int64
	Output int64
	Cached int64
}

// rawUsage covers the field spellings seen across faces: OpenAI
// chat/completions (prompt_tokens/completion_tokens,
// prompt_tokens_details.cached_tokens) and the responses dialect
// (input_tokens/output_tokens, input_tokens_details.cached_tokens).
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
	if u.CacheReadTokens > 0 || u.CacheCreationTokens > 0 {
		in += u.CacheReadTokens + u.CacheCreationTokens
		cached = u.CacheReadTokens
	}
	return Tokens{Input: in, Output: out, Cached: cached}, true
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
