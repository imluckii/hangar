package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// This file implements the reverse translation pair: an Anthropic messages
// request becomes an OpenAI chat completions request, and chat completions
// replies (aggregated or streamed as chunks) become anthropic messages
// replies. Providers whose native protocol is OpenAI-compatible use it to
// serve /v1/messages clients (the pool routes freely across providers).

// MessagesToChatRequest translates an Anthropic messages request body into
// an OpenAI chat completions request body: the system field becomes a
// leading system turn, content blocks flatten to strings/parts, tool_use
// becomes tool_calls and tool_result becomes tool messages.
func MessagesToChatRequest(model string, anthropicBody []byte) ([]byte, error) {
	var req struct {
		System   json.RawMessage `json:"system"` // string or blocks
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"` // string or blocks
		} `json:"messages"`
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
		ToolChoice struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tool_choice"`
		MaxTokens     *int     `json:"max_tokens"`
		Temperature   *float64 `json:"temperature"`
		TopP          *float64 `json:"top_p"`
		StopSequences []string `json:"stop_sequences"`
		Stream        bool     `json:"stream"`
	}
	if err := json.Unmarshal(anthropicBody, &req); err != nil {
		return nil, fmt.Errorf("claude: messages body: %w", err)
	}
	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("claude: messages body: messages must not be empty")
	}

	out := map[string]any{"model": model, "stream": req.Stream}
	if req.MaxTokens != nil {
		out["max_tokens"] = *req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 {
		out["stop"] = req.StopSequences
	}

	messages := make([]any, 0, len(req.Messages)+1)
	if text := systemText(req.System); text != "" {
		messages = append(messages, map[string]any{"role": "system", "content": text})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "user":
			blocks := parseBlocks(m.Content)
			// tool_result blocks arrive in user turns; each becomes its own
			// chat tool message so replies pair with their tool_call ids.
			var userParts []any
			for _, b := range blocks {
				if b.Kind == "tool_result" {
					messages = append(messages, map[string]any{
						"role":         "tool",
						"tool_call_id": b.ToolUseID,
						"content":      b.Text,
					})
					continue
				}
				if part := b.chatPart(); part != nil {
					userParts = append(userParts, part)
				}
			}
			if len(userParts) > 0 {
				messages = append(messages, map[string]any{"role": "user", "content": userParts})
			}
		case "assistant":
			var textParts []string
			var calls []any
			for _, b := range parseBlocks(m.Content) {
				switch b.Kind {
				case "text", "thinking":
					if b.Text != "" {
						textParts = append(textParts, b.Text)
					}
				case "tool_use":
					calls = append(calls, map[string]any{
						"id":   b.ToolUseID,
						"type": "function",
						"function": map[string]any{
							"name":      b.Name,
							"arguments": orJSONEmpty(b.InputJSON),
						},
					})
				}
			}
			msg := map[string]any{"role": "assistant"}
			if len(textParts) > 0 {
				msg["content"] = strings.Join(textParts, "\n")
			}
			if len(calls) > 0 {
				msg["tool_calls"] = calls
			}
			if _, hasContent := msg["content"]; !hasContent && len(calls) == 0 {
				msg["content"] = ""
			}
			messages = append(messages, msg)
		default:
			return nil, fmt.Errorf("claude: messages body: unsupported role %q", m.Role)
		}
	}
	out["messages"] = messages

	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.Name == "" {
				continue
			}
			fn := map[string]any{"name": t.Name, "parameters": rawOrObject(t.InputSchema)}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if tc, ok := messagesToolChoiceToChat(req.ToolChoice); ok {
		out["tool_choice"] = tc
	}

	return json.Marshal(out)
}

// systemText flattens the anthropic system field (string or block array).
func systemText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		texts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		}
		return strings.Join(texts, "\n\n")
	}
	return ""
}

// block is one flattened anthropic content block.
type block struct {
	Kind      string
	Text      string
	ToolUseID string
	Name      string
	InputJSON string
	ImageURL  string
}

// parseBlocks accepts a content field that is a string or a block array.
func parseBlocks(raw json.RawMessage) []block {
	if len(raw) == 0 {
		return nil
	}
	if s := asString(raw); s != "" {
		return []block{{Kind: "text", Text: s}}
	}
	var arr []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		Source    *struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
			URL       string `json:"url"`
		} `json:"source"`
	}
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	out := make([]block, 0, len(arr))
	for _, b := range arr {
		switch b.Type {
		case "text":
			out = append(out, block{Kind: "text", Text: b.Text})
		case "thinking":
			out = append(out, block{Kind: "thinking", Text: b.Thinking})
		case "tool_use":
			input := "{}"
			if len(b.Input) > 0 {
				input = string(b.Input)
			}
			out = append(out, block{Kind: "tool_use", ToolUseID: b.ID, Name: b.Name, InputJSON: input})
		case "tool_result":
			// tool_result content is a plain string or a nested block array;
			// both flatten to text for the chat tool message.
			out = append(out, block{Kind: "tool_result", ToolUseID: b.ToolUseID, Text: toolResultText(b.Content)})
		case "image":
			if b.Source != nil {
				if b.Source.Type == "url" && b.Source.URL != "" {
					out = append(out, block{Kind: "image", ImageURL: b.Source.URL})
				} else if b.Source.Type == "base64" && b.Source.Data != "" {
					out = append(out, block{Kind: "image", ImageURL: "data:" + b.Source.MediaType + ";base64," + b.Source.Data})
				}
			}
		}
	}
	return out
}

// toolResultText flattens a tool_result content field.
func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if s := asString(raw); s != "" {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		texts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return ""
}

// chatPart renders the block as an OpenAI chat content part.
func (b block) chatPart() any {
	switch b.Kind {
	case "text":
		return map[string]any{"type": "text", "text": b.Text}
	case "image":
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": b.ImageURL}}
	}
	return nil
}

func rawOrObject(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{"type": "object"}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{"type": "object"}
	}
	return v
}

// messagesToolChoiceToChat maps the anthropic tool_choice to OpenAI's.
func messagesToolChoiceToChat(tc struct {
	Type string `json:"type"`
	Name string `json:"name"`
}) (any, bool) {
	switch tc.Type {
	case "auto":
		return "auto", true
	case "any":
		return "required", true
	case "none":
		return "none", true
	case "tool":
		if tc.Name == "" {
			return nil, false
		}
		return map[string]any{
			"type":     "function",
			"function": map[string]any{"name": tc.Name},
		}, true
	}
	return nil, false
}

// ---- chat completions → anthropic messages replies ----

// chatFinishToStopReason maps OpenAI finish_reason to anthropic stop_reason.
func chatFinishToStopReason(finish string, hasToolCalls bool) string {
	if hasToolCalls && finish != "length" && finish != "content_filter" {
		return "tool_use"
	}
	switch finish {
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	case "tool_calls", "function_call":
		return "tool_use"
	default:
		return "end_turn"
	}
}

// ChatCompletionToMessages converts a chat.completion JSON document into an
// anthropic messages reply: content parts become blocks, tool_calls become
// tool_use blocks, usage and finish_reason are mapped across.
func ChatCompletionToMessages(body []byte, model string) ([]byte, error) {
	var completion struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role             string          `json:"role"`
				Content          json.RawMessage `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &completion); err != nil {
		return nil, fmt.Errorf("claude: chat completion: %w", err)
	}
	if len(completion.Choices) == 0 {
		return nil, fmt.Errorf("claude: chat completion carries no choices")
	}
	choice := completion.Choices[0]

	content := make([]any, 0, 2)
	if choice.Message.ReasoningContent != "" {
		content = append(content, map[string]any{
			"type":     "thinking",
			"thinking": choice.Message.ReasoningContent,
		})
	}
	if text := contentText(choice.Message.Content); text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	for _, tc := range choice.Message.ToolCalls {
		input := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &input)
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Function.Name,
			"input": input,
		})
	}

	outModel := completion.Model
	if outModel == "" {
		outModel = model
	}
	out := map[string]any{
		"id":            "msg_" + nonEmpty(completion.ID, "chatcmpl"),
		"type":          "message",
		"role":          "assistant",
		"model":         outModel,
		"content":       content,
		"stop_reason":   chatFinishToStopReason(choice.FinishReason, len(choice.Message.ToolCalls) > 0),
		"stop_sequence": nil,
	}
	usage := map[string]any{"input_tokens": 0, "output_tokens": 0}
	if completion.Usage != nil {
		usage["input_tokens"] = completion.Usage.PromptTokens
		usage["output_tokens"] = completion.Usage.CompletionTokens
		if d := completion.Usage.PromptTokensDetails; d != nil && d.CachedTokens > 0 {
			usage["cache_read_input_tokens"] = d.CachedTokens
		}
	}
	out["usage"] = usage
	return json.Marshal(out)
}

// ---- chat chunk stream → anthropic SSE ----

// chatToMessagesStreamer folds chat.completion.chunk frames into anthropic
// SSE events. Chunks arrive from any OpenAI-compatible upstream (including
// hangar's own codex translator).
type chatToMessagesStreamer struct {
	model    string
	id       string
	created  int64
	inputTok int

	open       bool   // message_start emitted
	blockIndex int    // next content block index
	blockKind  string // "" | text | thinking | tool_use
	toolCalls  int

	content   strings.Builder
	reasoning strings.Builder
	stopSent  bool
	sawDone   bool
	usage     struct{ output int }
	toolArgs  strings.Builder
}

func newChatToMessagesStreamer(model string) *chatToMessagesStreamer {
	return &chatToMessagesStreamer{model: model, created: nowUnix()}
}

// observe folds one chat chunk and returns anthropic SSE frames to emit.
func (s *chatToMessagesStreamer) observe(chunk map[string]any) []string {
	if id, _ := chunk["id"].(string); id != "" && s.id == "" {
		s.id = id
	}
	choices, _ := chunk["choices"].([]any)
	var delta map[string]any
	finish := ""
	if len(choices) > 0 {
		if c, ok := choices[0].(map[string]any); ok {
			delta, _ = c["delta"].(map[string]any)
			finish, _ = c["finish_reason"].(string)
		}
	}
	var out []string
	if !s.open {
		s.open = true
		out = append(out, s.frame("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":   "msg_" + nonEmpty(s.id, "chatcmpl"),
				"type": "message", "role": "assistant", "model": s.model,
				"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			},
		}))
	}

	if delta != nil {
		if text, _ := delta["content"].(string); text != "" {
			out = append(out, s.beginBlock("text", map[string]any{"type": "text", "text": ""})...)
			out = append(out, s.frame("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": s.blockIndex,
				"delta": map[string]any{"type": "text_delta", "text": text},
			}))
			s.content.WriteString(text)
		}
		if r, _ := delta["reasoning_content"].(string); r != "" {
			out = append(out, s.beginBlock("thinking", map[string]any{"type": "thinking", "thinking": ""})...)
			out = append(out, s.frame("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": s.blockIndex,
				"delta": map[string]any{"type": "thinking_delta", "thinking": r},
			}))
			s.reasoning.WriteString(r)
		}
		if calls, ok := delta["tool_calls"].([]any); ok {
			for _, raw := range calls {
				call, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				idx := intFrom(call["index"])
				fn, _ := call["function"].(map[string]any)
				name, _ := fn["name"].(string)
				args, _ := fn["arguments"].(string)
				id, _ := call["id"].(string)
				if idx == s.toolCalls { // first fragment of a new call
					s.toolCalls++
					out = append(out, s.endBlock()...)
					out = append(out, s.frame("content_block_start", map[string]any{
						"type":          "content_block_start",
						"index":         s.blockIndex,
						"content_block": map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}},
					}))
					s.blockKind = "tool_use"
				}
				if args != "" && s.blockKind == "tool_use" {
					s.toolArgs.WriteString(args)
					out = append(out, s.frame("content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": s.blockIndex,
						"delta": map[string]any{"type": "input_json_delta", "partial_json": args},
					}))
				}
			}
		}
	}

	if usage, ok := chunk["usage"].(map[string]any); ok {
		if v := intFrom(usage["completion_tokens"]); v > 0 {
			s.usage.output = v
		}
		if v := intFrom(usage["prompt_tokens"]); v > 0 {
			s.inputTok = v
		}
	}

	if finish != "" {
		out = append(out, s.endBlock()...)
		stop := chatFinishToStopReason(finish, s.toolCalls > 0)
		out = append(out, s.frame("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
			"usage": map[string]any{"output_tokens": s.usage.output, "input_tokens": s.inputTok},
		}))
		out = append(out, s.frame("message_stop", map[string]any{"type": "message_stop"}))
		s.stopSent = true
	}
	return out
}

// beginBlock opens a new content block when the kind changes.
func (s *chatToMessagesStreamer) beginBlock(kind string, block map[string]any) []string {
	if s.blockKind == kind {
		return nil
	}
	var out []string
	if s.blockKind != "" {
		out = append(out, s.endBlock()...)
	}
	s.blockKind = kind
	out = append(out, s.frame("content_block_start", map[string]any{
		"type": "content_block_start", "index": s.blockIndex, "content_block": block,
	}))
	return out
}

// endBlock closes the open content block, if any, and advances the index.
func (s *chatToMessagesStreamer) endBlock() []string {
	if s.blockKind == "" {
		return nil
	}
	out := []string{s.frame("content_block_stop", map[string]any{
		"type": "content_block_stop", "index": s.blockIndex,
	})}
	s.blockIndex++
	s.blockKind = ""
	return out
}

// frame renders one anthropic SSE event (event: + data: lines).
func (s *chatToMessagesStreamer) frame(event string, payload any) string {
	data, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return "event: " + event + "\ndata: " + string(data) + "\n\n"
}

// finalClose emits terminal events when the upstream stream ended without a
// finish_reason frame (defensive; SSE proxies must end with message_stop).
func (s *chatToMessagesStreamer) finalClose() []string {
	if s.stopSent {
		return nil
	}
	var out []string
	out = append(out, s.endBlock()...)
	stop := "end_turn"
	if s.toolCalls > 0 {
		stop = "tool_use"
	}
	out = append(out, s.frame("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": s.usage.output},
	}))
	out = append(out, s.frame("message_stop", map[string]any{"type": "message_stop"}))
	s.stopSent = true
	return out
}

// StreamChatToMessages reads a chat.completion.chunk SSE stream and writes
// the equivalent anthropic messages SSE stream.
func StreamChatToMessages(src io.Reader, dst io.Writer, model string) error {
	s := newChatToMessagesStreamer(model)
	sc := newSSEScanner(src)
	for sc.next() {
		chunk := sc.event()
		if chunk == nil {
			continue
		}
		for _, frame := range s.observe(chunk) {
			if _, err := io.WriteString(dst, frame); err != nil {
				return err
			}
		}
	}
	if err := sc.err; err != nil {
		return fmt.Errorf("claude: read chat stream: %w", err)
	}
	for _, frame := range s.finalClose() {
		if _, err := io.WriteString(dst, frame); err != nil {
			return err
		}
	}
	return nil
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
