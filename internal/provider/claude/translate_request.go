package claude

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ChatToMessagesRequest translates an OpenAI chat completions request body
// to the Anthropic messages wire: system/developer turns lift into the
// top-level system field, content parts become blocks, tool_calls become
// tool_use blocks and tool replies become tool_result blocks.
func ChatToMessagesRequest(model string, chatBody []byte) ([]byte, error) {
	var req struct {
		Messages            []chatMessage     `json:"messages"`
		Tools               []json.RawMessage `json:"tools"`
		ToolChoice          json.RawMessage   `json:"tool_choice"`
		MaxTokens           *int              `json:"max_tokens"`
		MaxCompletionTokens *int              `json:"max_completion_tokens"`
		Temperature         *float64          `json:"temperature"`
		TopP                *float64          `json:"top_p"`
		Stop                json.RawMessage   `json:"stop"`
		Stream              bool              `json:"stream"`
	}
	if err := json.Unmarshal(chatBody, &req); err != nil {
		return nil, fmt.Errorf("claude: chat body: %w", err)
	}
	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("claude: chat body: messages must not be empty")
	}

	out := map[string]any{"model": model, "stream": req.Stream}

	// max_tokens is required by Anthropic; accept both OpenAI spellings.
	maxTokens := defaultMaxTokens
	if req.MaxCompletionTokens != nil {
		maxTokens = *req.MaxCompletionTokens
	} else if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	out["max_tokens"] = maxTokens
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if stops := stopSequences(req.Stop); len(stops) > 0 {
		out["stop_sequences"] = stops
	}

	var systemParts []string
	messages := make([]any, 0, len(req.Messages))

	for i, msg := range req.Messages {
		switch msg.Role {
		case "system", "developer":
			if text := contentText(msg.Content); text != "" {
				systemParts = append(systemParts, text)
			}

		case "user":
			blocks := userBlocks(msg.Content)
			if len(blocks) > 0 {
				messages = append(messages, map[string]any{"role": "user", "content": blocks})
			}

		case "assistant":
			blocks := assistantBlocks(msg)
			if len(blocks) > 0 {
				messages = append(messages, map[string]any{"role": "assistant", "content": blocks})
			}

		case "tool":
			messages = append(messages, map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type":        "tool_result",
					"tool_use_id": msg.ToolCallID,
					"content":     toolResultContent(msg.Content),
				}},
			})

		default:
			return nil, fmt.Errorf("claude: chat body: messages[%d]: unsupported role %q", i, msg.Role)
		}
	}
	if len(systemParts) > 0 {
		out["system"] = strings.Join(systemParts, "\n\n")
	}
	out["messages"] = messages

	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, raw := range req.Tools {
			t, ok, err := chatToolToMessagesTool(raw)
			if err != nil {
				return nil, err
			}
			if ok {
				tools = append(tools, t)
			}
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if tc, ok := chatToolChoiceToMessages(req.ToolChoice); ok {
		out["tool_choice"] = tc
	}

	return json.Marshal(out)
}

// ---- shared chat wire types (mirrors codex's, local to avoid dependency) ----

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []chatToolCall  `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// contentText flattens a content field (string or parts) to plain text.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		texts := make([]string, 0, len(parts))
		for _, p := range parts {
			if p.Text != "" {
				texts = append(texts, p.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return string(raw)
}

// userBlocks turns a user content field into anthropic blocks: text parts
// stay text, image_url parts become image blocks (data URLs unwrap into
// base64 sources, http(s) URLs into url sources).
func userBlocks(raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	if s := asString(raw); s != "" {
		return []any{map[string]any{"type": "text", "text": s}}
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return []any{map[string]any{"type": "text", "text": string(raw)}}
	}
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, map[string]any{"type": "text", "text": p.Text})
			}
		case "image_url":
			if p.ImageURL != nil && p.ImageURL.URL != "" {
				if img := imageBlock(p.ImageURL.URL); img != nil {
					out = append(out, img)
				}
			}
		}
	}
	return out
}

// imageBlock maps an OpenAI image_url to an anthropic image block: data
// URLs unwrap into base64 sources, http(s) URLs into url sources.
func imageBlock(imageURL string) map[string]any {
	if mediaType, data, ok := splitDataURL(imageURL); ok {
		return map[string]any{
			"type":   "image",
			"source": map[string]any{"type": "base64", "media_type": mediaType, "data": data},
		}
	}
	if u, err := url.Parse(imageURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return map[string]any{
			"type":   "image",
			"source": map[string]any{"type": "url", "url": imageURL},
		}
	}
	return nil
}

func splitDataURL(s string) (mediaType, data string, ok bool) {
	const prefix = "data:"
	if !strings.HasPrefix(s, prefix) {
		return "", "", false
	}
	rest := s[len(prefix):]
	semi := strings.Index(rest, ";")
	if semi < 0 {
		return "", "", false
	}
	const b64 = "base64,"
	tail := rest[semi+1:]
	if !strings.HasPrefix(tail, b64) {
		return "", "", false
	}
	return rest[:semi], tail[len(b64):], true
}

// assistantBlocks builds the assistant turn: text/reasoning plus tool_use
// blocks for each tool call.
func assistantBlocks(msg chatMessage) []any {
	blocks := make([]any, 0)
	if text := contentText(msg.Content); text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for i, tc := range msg.ToolCalls {
		if tc.Type != "" && tc.Type != "function" {
			continue
		}
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", i, tc.Index)
		}
		var input any = map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			var parsed any
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &parsed); err == nil {
				input = parsed
			}
		}
		blocks = append(blocks, map[string]any{
			"type":  "tool_use",
			"id":    id,
			"name":  tc.Function.Name,
			"input": input,
		})
	}
	return blocks
}

// toolResultContent maps a tool message's content into tool_result content:
// plain strings stay strings, structured parts become blocks.
func toolResultContent(raw json.RawMessage) any {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		blocks := make([]any, 0, len(parts))
		for _, p := range parts {
			if p.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
			}
		}
		if len(blocks) > 0 {
			return blocks
		}
	}
	return string(raw)
}

// chatToolToMessagesTool maps one chat completions tool to the anthropic
// {name, description, input_schema} shape; non-function tools are dropped.
func chatToolToMessagesTool(raw json.RawMessage) (any, bool, error) {
	var probe struct {
		Type     string `json:"type"`
		Function *struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, false, fmt.Errorf("claude: chat body: tool: %w", err)
	}
	if probe.Function == nil || probe.Function.Name == "" {
		return nil, false, nil
	}
	tool := map[string]any{"name": probe.Function.Name}
	if probe.Function.Description != "" {
		tool["description"] = probe.Function.Description
	}
	var schema any
	if len(probe.Function.Parameters) > 0 && json.Unmarshal(probe.Function.Parameters, &schema) == nil {
		tool["input_schema"] = schema
	} else {
		tool["input_schema"] = map[string]any{"type": "object"}
	}
	return tool, true, nil
}

// chatToolChoiceToMessages maps tool_choice: "none" disables tools (handled
// by the caller dropping them is unnecessary — anthropic accepts none),
// "auto"/"required" become auto/any, and named functions become tool.
func chatToolChoiceToMessages(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch s {
		case "auto":
			return map[string]any{"type": "auto"}, true
		case "required", "any":
			return map[string]any{"type": "any"}, true
		case "none":
			return map[string]any{"type": "none"}, true
		default:
			return nil, false
		}
	}
	var obj struct {
		Type     string `json:"type"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false
	}
	name := obj.Name
	if obj.Function != nil && obj.Function.Name != "" {
		name = obj.Function.Name
	}
	switch obj.Type {
	case "function":
		if name == "" {
			return nil, false
		}
		return map[string]any{"type": "tool", "name": name}, true
	case "auto", "required", "none", "any":
		return map[string]any{"type": mapToAnthropicToolChoice(obj.Type)}, true
	}
	return nil, false
}

func mapToAnthropicToolChoice(openai string) string {
	switch openai {
	case "required":
		return "any"
	case "none":
		return "none"
	default:
		return "auto"
	}
}

// stopSequences accepts the OpenAI stop field as string or array.
func stopSequences(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		return []string{s}
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		out := arr[:0]
		for _, v := range arr {
			if v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	return nil
}

func asString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return ""
}
