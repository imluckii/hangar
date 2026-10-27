package codex

import (
	"encoding/json"
	"fmt"
	"strings"
)

// translateChatRequest converts an OpenAI chat completions request body to
// the codex responses wire. The backend rejects temperature/top_p/token
// limits, so those are dropped; sampling-knob passthrough can arrive with a
// backend that accepts them.
func translateChatRequest(model string, chatBody []byte) ([]byte, error) {
	var req struct {
		Messages []chatMessage     `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
		// kept only to validate shape; codex rejects these knobs
		ReasoningEffort string          `json:"reasoning_effort"`
		ServiceTier     string          `json:"service_tier"`
		ParallelTools   *bool           `json:"parallel_tool_calls"`
		ResponseFormat  *responseFormat `json:"response_format"`
		ToolChoice      json.RawMessage `json:"tool_choice"`
	}
	if err := json.Unmarshal(chatBody, &req); err != nil {
		return nil, fmt.Errorf("codex: chat body: %w", err)
	}
	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("codex: chat body: messages must not be empty")
	}

	effort := strings.TrimSpace(req.ReasoningEffort)
	if effort == "" {
		effort = "medium"
	}
	parallel := true
	if req.ParallelTools != nil {
		parallel = *req.ParallelTools
	}

	out := map[string]any{
		"model":               model,
		"stream":              true, // backend always streams; we aggregate for non-stream clients
		"store":               false,
		"instructions":        "",
		"parallel_tool_calls": parallel,
		"include":             []string{"reasoning.encrypted_content"},
		"reasoning":           map[string]any{"effort": effort},
	}
	if tier := normalizeServiceTier(req.ServiceTier); tier != "" {
		out["service_tier"] = tier
	}

	input := make([]any, 0, len(req.Messages))
	// callIDs of assistant tool calls still awaiting their function_call_output.
	pending := map[string]string{} // tool_call id -> call id used in input
	for i, msg := range req.Messages {
		switch msg.Role {
		case "system", "developer":
			input = append(input, messageItem("developer", contentParts(msg.Role, msg.Content)))
		case "user":
			input = append(input, messageItem("user", contentParts(msg.Role, msg.Content)))
		case "assistant":
			parts := contentParts(msg.Role, msg.Content)
			if len(parts) > 0 {
				input = append(input, messageItem("assistant", parts))
			}
			for _, tc := range msg.ToolCalls {
				callID := tc.ID
				if callID == "" {
					callID = fmt.Sprintf("call_%d_%d", i, tc.Index)
				}
				pending[callID] = callID
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   callID,
					"name":      tc.Function.Name,
					"arguments": orJSONEmpty(tc.Function.Arguments),
				})
			}
		case "tool":
			callID := pending[msg.ToolCallID]
			if callID == "" {
				callID = msg.ToolCallID
			}
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  toolOutput(msg.Content),
			})
		default:
			return nil, fmt.Errorf("codex: chat body: messages[%d]: unsupported role %q", i, msg.Role)
		}
	}
	out["input"] = input

	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, raw := range req.Tools {
			t, err := parseChatTool(raw)
			if err != nil {
				return nil, err
			}
			tools = append(tools, t)
		}
		out["tools"] = tools
	}
	if len(req.ToolChoice) > 0 {
		if tc, ok := translateToolChoice(req.ToolChoice); ok {
			out["tool_choice"] = tc
		}
	}
	if req.ResponseFormat != nil {
		if rf := req.ResponseFormat.toResponses(); rf != nil {
			out["text"] = rf
		}
	}

	return json.Marshal(out)
}

// ---- chat completions wire types ----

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

type chatToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      *bool           `json:"strict"`
}

// parseChatTool maps one chat completions tool to the Responses wire:
// function envelopes flatten, built-in tools pass through untouched.
func parseChatTool(raw json.RawMessage) (any, error) {
	var probe struct {
		Type     string            `json:"type"`
		Function *chatToolFunction `json:"function"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("codex: chat body: tool: %w", err)
	}
	if probe.Type == "function" && probe.Function != nil {
		item := map[string]any{
			"type": "function",
			"name": probe.Function.Name,
		}
		if probe.Function.Description != "" {
			item["description"] = probe.Function.Description
		}
		if len(probe.Function.Parameters) > 0 {
			var params any
			if json.Unmarshal(probe.Function.Parameters, &params) == nil {
				item["parameters"] = params
			}
		}
		// Chat Completions defaults strict to false while Responses defaults
		// to true: forward the explicit value.
		if probe.Function.Strict != nil {
			item["strict"] = *probe.Function.Strict
		} else {
			item["strict"] = false
		}
		return item, nil
	}
	var passthrough any
	if err := json.Unmarshal(raw, &passthrough); err != nil {
		return nil, fmt.Errorf("codex: chat body: tool: %w", err)
	}
	return passthrough, nil
}

type responseFormat struct {
	Type       string `json:"type"`
	JSONSchema *struct {
		Name   string          `json:"name"`
		Strict *bool           `json:"strict"`
		Schema json.RawMessage `json:"schema"`
	} `json:"json_schema"`
}

func (rf *responseFormat) toResponses() map[string]any {
	switch rf.Type {
	case "text":
		return map[string]any{"format": map[string]any{"type": "text"}}
	case "json_schema":
		if rf.JSONSchema != nil {
			format := map[string]any{"type": "json_schema"}
			if rf.JSONSchema.Name != "" {
				format["name"] = rf.JSONSchema.Name
			}
			if rf.JSONSchema.Strict != nil {
				format["strict"] = *rf.JSONSchema.Strict
			}
			if len(rf.JSONSchema.Schema) > 0 {
				var schema any
				if json.Unmarshal(rf.JSONSchema.Schema, &schema) == nil {
					format["schema"] = schema
				}
			}
			return map[string]any{"format": format}
		}
		fallthrough
	case "json_object":
		return map[string]any{"format": map[string]any{"type": "json_object"}}
	}
	return nil
}

// contentParts turns a chat content field (string or parts array) into
// Responses content parts. Assistant turns use output_text; user/system use
// input_text.
func contentParts(role string, raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	textType := "input_text"
	if role == "assistant" {
		textType = "output_text"
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if s == "" {
			return nil
		}
		return []any{map[string]any{"type": textType, "text": s}}
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		// Non-string, non-array: stringify the raw JSON.
		return []any{map[string]any{"type": textType, "text": string(raw)}}
	}
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, map[string]any{"type": textType, "text": p.Text})
			}
		case "image_url":
			// Responses images are user-input only.
			if role == "user" && p.ImageURL != nil && p.ImageURL.URL != "" {
				out = append(out, map[string]any{"type": "input_image", "image_url": p.ImageURL.URL})
			}
		}
	}
	return out
}

func messageItem(role string, content []any) map[string]any {
	if content == nil {
		content = []any{}
	}
	return map[string]any{"type": "message", "role": role, "content": content}
}

// toolOutput flattens a tool message content (string or parts) to the string
// Responses expects in function_call_output.
func toolOutput(raw json.RawMessage) string {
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

func orJSONEmpty(args string) string {
	if strings.TrimSpace(args) == "" {
		return "{}"
	}
	return args
}

func translateToolChoice(raw json.RawMessage) (any, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, true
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
	switch obj.Type {
	case "function":
		name := obj.Name
		if obj.Function != nil && obj.Function.Name != "" {
			name = obj.Function.Name
		}
		if name == "" {
			return nil, false
		}
		return map[string]any{"type": "function", "name": name}, true
	case "":
		return nil, false
	default:
		// built-in tool choices pass through
		return map[string]any{"type": obj.Type}, true
	}
}

func normalizeServiceTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "fast", "priority":
		return "priority"
	case "ultrafast":
		return "ultrafast"
	}
	return ""
}
