package codex

import (
	"encoding/json"
	"fmt"
	"strings"
)

// translateResponsesRequest adapts an OpenAI /v1/responses request to the
// codex backend wire. The dialects are nearly identical; the codex backend
// is stricter, so: unsupported knobs are stripped, stream is forced on (we
// aggregate for non-stream clients), store is forced off, and system roles
// become developer.
func translateResponsesRequest(model string, body []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("codex: responses body: %w", err)
	}

	// String input becomes a single user message, matching the API contract.
	if raw, ok := doc["input"]; ok {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			wrapped, _ := json.Marshal([]any{map[string]any{
				"type":    "message",
				"role":    "user",
				"content": []any{map[string]any{"type": "input_text", "text": s}},
			}})
			doc["input"] = wrapped
		}
	}

	setBool := func(key string, v bool) {
		enc, _ := json.Marshal(v)
		doc[key] = enc
	}
	setBool("stream", true) // backend always streams; aggregation is ours
	setBool("store", false)
	if raw, ok := doc["parallel_tool_calls"]; ok {
		var b bool
		if err := json.Unmarshal(raw, &b); err == nil && !b {
			setBool("parallel_tool_calls", false)
		} else {
			setBool("parallel_tool_calls", true)
		}
	} else {
		setBool("parallel_tool_calls", true)
	}

	// The backend requires encrypted reasoning for ChatGPT-plan accounts;
	// preserve any extra include values the client asked for.
	ensureInclude := []string{"reasoning.encrypted_content"}
	if raw, ok := doc["include"]; ok {
		var list []string
		if json.Unmarshal(raw, &list) == nil {
			seen := map[string]bool{"reasoning.encrypted_content": true}
			for _, v := range list {
				v = strings.TrimSpace(v)
				if v != "" && !seen[v] {
					seen[v] = true
					ensureInclude = append(ensureInclude, v)
				}
			}
		}
	}
	enc, _ := json.Marshal(ensureInclude)
	doc["include"] = enc

	// Fields the codex backend rejects outright.
	for _, key := range []string{
		"max_output_tokens", "max_completion_tokens", "temperature", "top_p",
		"truncation", "prompt_cache_options", "prompt_cache_retention",
		"previous_response_id", "user", "context_management", "metadata",
	} {
		delete(doc, key)
	}

	if raw, ok := doc["service_tier"]; ok {
		var tier string
		if err := json.Unmarshal(raw, &tier); err == nil {
			if normalized := normalizeServiceTier(tier); normalized != "" {
				enc, _ := json.Marshal(normalized)
				doc["service_tier"] = enc
			} else {
				delete(doc, "service_tier")
			}
		} else {
			delete(doc, "service_tier")
		}
	}

	if m := strings.TrimSpace(model); m != "" {
		enc, _ := json.Marshal(m)
		doc["model"] = enc
	}

	normalizeInputRoles(doc)
	normalizeBuiltinTools(doc)
	normalizeEmptyCallArguments(doc)
	stripCacheBreakpoints(doc)

	return json.Marshal(doc)
}

// normalizeInputRoles rewrites system roles to developer inside input items.
func normalizeInputRoles(doc map[string]json.RawMessage) {
	raw, ok := doc["input"]
	if !ok {
		return
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	changed := false
	for i, item := range items {
		var role string
		if rawRole, ok := item["role"]; ok {
			_ = json.Unmarshal(rawRole, &role)
			if role == "system" {
				enc, _ := json.Marshal("developer")
				item["role"] = enc
				items[i] = item
				changed = true
			}
		}
	}
	if !changed {
		return
	}
	enc, err := json.Marshal(items)
	if err == nil {
		doc["input"] = enc
	}
}

// normalizeBuiltinTools rewrites legacy built-in tool type aliases to the
// stable names the backend expects.
func normalizeBuiltinTools(doc map[string]json.RawMessage) {
	rewrite := func(raw json.RawMessage) json.RawMessage {
		var list []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			return raw
		}
		changed := false
		for i, t := range list {
			var tt string
			if rawType, ok := t["type"]; ok {
				_ = json.Unmarshal(rawType, &tt)
				if stable := normalizeBuiltinToolType(tt); stable != "" {
					enc, _ := json.Marshal(stable)
					t["type"] = enc
					list[i] = t
					changed = true
				}
			}
		}
		if !changed {
			return raw
		}
		enc, err := json.Marshal(list)
		if err != nil {
			return raw
		}
		return enc
	}
	if raw, ok := doc["tools"]; ok {
		doc["tools"] = rewrite(raw)
	}
}

func normalizeBuiltinToolType(t string) string {
	switch t {
	case "web_search_preview", "web_search_preview_2025_03_11":
		return "web_search"
	}
	return ""
}

// normalizeEmptyCallArguments rewrites blank function_call arguments to "{}";
// the backend requires valid JSON there.
func normalizeEmptyCallArguments(doc map[string]json.RawMessage) {
	raw, ok := doc["input"]
	if !ok {
		return
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	changed := false
	for i, item := range items {
		var itemType string
		if rawType, ok := item["type"]; ok {
			_ = json.Unmarshal(rawType, &itemType)
		}
		if itemType != "function_call" {
			continue
		}
		var args string
		if rawArgs, ok := item["arguments"]; ok {
			_ = json.Unmarshal(rawArgs, &args)
		}
		if strings.TrimSpace(args) == "" {
			enc, _ := json.Marshal("{}")
			item["arguments"] = enc
			items[i] = item
			changed = true
		}
	}
	if !changed {
		return
	}
	enc, err := json.Marshal(items)
	if err == nil {
		doc["input"] = enc
	}
}

// stripCacheBreakpoints removes prompt_cache_breakpoint hints the backend
// rejects, both on input items and nested content/output parts.
func stripCacheBreakpoints(doc map[string]json.RawMessage) {
	raw, ok := doc["input"]
	if !ok {
		return
	}
	rawStr := string(raw)
	if !strings.Contains(rawStr, "prompt_cache_breakpoint") {
		return
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	stripItem := func(m map[string]any) {
		delete(m, "prompt_cache_breakpoint")
		for _, key := range []string{"content", "output"} {
			if arr, ok := m[key].([]any); ok {
				for _, part := range arr {
					if pm, ok := part.(map[string]any); ok {
						delete(pm, "prompt_cache_breakpoint")
					}
				}
			}
		}
	}
	for _, item := range items {
		stripItem(item)
	}
	enc, err := json.Marshal(items)
	if err == nil {
		doc["input"] = enc
	}
}
