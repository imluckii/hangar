package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/imluckii/hangar/internal/provider"
)

// ---- SSE scanning ----

// sseScanner yields the JSON payload of each `data:` line in an SSE body.
type sseScanner struct {
	scanner *bufio.Scanner
	payload []byte
	err     error
}

func newSSEScanner(r io.Reader) *sseScanner {
	s := &sseScanner{
		scanner: bufio.NewScanner(bufio.NewReaderSize(r, 64<<10)),
	}
	s.scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)
	return s
}

// next advances to the next data event; false when the stream ends.
func (s *sseScanner) next() bool {
	if s.err != nil {
		return false
	}
	for s.scanner.Scan() {
		line := bytes.TrimSpace(s.scanner.Bytes())
		if len(line) == 0 || line[0] == ':' {
			continue // keep-alive comment or separator
		}
		const dataPrefix = "data:"
		if !bytes.HasPrefix(line, []byte(dataPrefix)) {
			continue // event:/id:/retry: carry nothing we need
		}
		payload := bytes.TrimSpace(line[len(dataPrefix):])
		if bytes.Equal(payload, []byte("[DONE]")) {
			return false
		}
		s.payload = payload
		return true
	}
	s.err = s.scanner.Err()
	return false
}

// event decodes the current data payload as a JSON object; nil when invalid.
func (s *sseScanner) event() map[string]any {
	var ev map[string]any
	if err := json.Unmarshal(s.payload, &ev); err != nil {
		return nil
	}

	typ, _ := ev["type"].(string)
	if typ == "error" || typ == "response.failed" {
		detail, _ := ev["error"].(map[string]any)
		if response, ok := ev["response"].(map[string]any); ok {
			detail, _ = response["error"].(map[string]any)
		}
		if detail == nil {
			detail = ev
		}
		status := http.StatusBadGateway
		if n, ok := ev["status_code"].(float64); ok && n >= 400 && n <= 599 {
			status = int(n)
		}
		if n, ok := detail["status_code"].(float64); ok && n >= 400 && n <= 599 {
			status = int(n)
		}
		code, _ := detail["code"].(string)
		switch code {
		case "rate_limit_exceeded", "usage_limit_reached", "rate_limit_error":
			status = http.StatusTooManyRequests
		case "invalid_api_key", "authentication_error":
			status = http.StatusUnauthorized
		}
		s.err = &provider.StatusError{Code: status, Body: string(s.payload)}
		return nil
	}
	return ev
}

// ---- codex → chat completions ----

// chatAggregate folds codex SSE events into chat-completions state. observe
// returns the chat.completion.chunk payloads (if any) the event translates
// to, so streaming and aggregated views share one state machine.
type chatAggregate struct {
	id      string
	created int64
	model   string

	content   strings.Builder
	reasoning strings.Builder
	usage     map[string]any

	toolCalls   []aggregatedToolCall
	toolByItem  map[string]int // item_id -> tool index
	argsEmitted map[int]bool   // tool index -> arguments streamed
	sawToolCall bool

	terminalType  string // "" | response.completed | response.incomplete
	incompleteWhy string
	terminalResp  map[string]any // response object of the terminal event
}

type aggregatedToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

func newChatAggregate(model string) *chatAggregate {
	return &chatAggregate{
		model:       model,
		toolByItem:  make(map[string]int),
		argsEmitted: make(map[int]bool),
	}
}

// observe folds ev and returns chunk payloads to emit to a streaming client.
func (c *chatAggregate) observe(ev map[string]any) []map[string]any {
	evType, _ := ev["type"].(string)
	switch evType {
	case "response.created":
		if resp, ok := ev["response"].(map[string]any); ok {
			c.id, _ = resp["id"].(string)
			if v, ok := resp["created_at"].(float64); ok {
				c.created = int64(v)
			}
			if m, _ := resp["model"].(string); m != "" {
				c.model = m
			}
		}
		return nil

	case "response.output_text.delta":
		if d, ok := ev["delta"].(string); ok && d != "" {
			c.content.WriteString(d)
			return []map[string]any{c.chunk(map[string]any{"role": "assistant", "content": d})}
		}
		return nil

	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if d, ok := ev["delta"].(string); ok && d != "" {
			c.reasoning.WriteString(d)
			return []map[string]any{c.chunk(map[string]any{"role": "assistant", "reasoning_content": d})}
		}
		return nil

	case "response.output_item.added":
		item, _ := ev["item"].(map[string]any)
		switch t, _ := item["type"].(string); t {
		case "function_call", "custom_tool_call":
			idx := c.addToolCall(item)
			tc := c.toolCalls[idx]
			return []map[string]any{c.chunk(map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"index": idx,
					"id":    tc.ID,
					"type":  "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": "",
					},
				}},
			})}
		}
		return nil

	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if d, ok := ev["delta"].(string); ok && d != "" {
			if idx, ok := c.toolByItem[itemID(ev)]; ok {
				c.toolCalls[idx].Arguments.WriteString(d)
				c.argsEmitted[idx] = true
				return []map[string]any{c.chunk(map[string]any{
					"tool_calls": []any{map[string]any{
						"index":    idx,
						"function": map[string]any{"arguments": d},
					}},
				})}
			}
		}
		return nil

	case "response.output_item.done":
		item, _ := ev["item"].(map[string]any)
		switch t, _ := item["type"].(string); t {
		case "function_call", "custom_tool_call":
			return c.finishToolCall(item)
		}
		return nil

	case "response.completed", "response.incomplete":
		c.terminalType = evType
		if resp, ok := ev["response"].(map[string]any); ok {
			c.terminalResp = resp
			if c.id == "" {
				c.id, _ = resp["id"].(string)
			}
			if c.created == 0 {
				if v, ok := resp["created_at"].(float64); ok {
					c.created = int64(v)
				}
			}
			if m, _ := resp["model"].(string); m != "" {
				c.model = m
			}
			if usage, ok := resp["usage"].(map[string]any); ok {
				c.usage = chatUsage(usage)
			}
			if det, ok := resp["incomplete_details"].(map[string]any); ok {
				c.incompleteWhy, _ = det["reason"].(string)
			}
		}
		final := c.chunk(map[string]any{})
		final["choices"].([]any)[0].(map[string]any)["finish_reason"] = c.finishReason()
		if c.usage != nil {
			final["usage"] = c.usage
		}
		return []map[string]any{final}
	}
	return nil
}

// addToolCall registers a tool call item and returns its chat index.
func (c *chatAggregate) addToolCall(item map[string]any) int {
	callID, _ := item["call_id"].(string)
	name, _ := item["name"].(string)
	idx := len(c.toolCalls)
	c.sawToolCall = true
	c.toolCalls = append(c.toolCalls, aggregatedToolCall{ID: callID, Name: name})
	if id, _ := item["id"].(string); id != "" {
		c.toolByItem[id] = idx
	}
	return idx
}

// finishToolCall closes a tool call from an output_item.done event: when no
// argument deltas were streamed, the completed arguments are emitted whole.
func (c *chatAggregate) finishToolCall(item map[string]any) []map[string]any {
	id, _ := item["id"].(string)
	idx, seen := c.toolByItem[id]
	if !seen {
		// Model skipped output_item.added: announce the call now.
		idx = c.addToolCall(item)
		args, _ := item["arguments"].(string)
		c.toolCalls[idx].Arguments.WriteString(args)
		return []map[string]any{c.chunk(map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"index": idx,
				"id":    c.toolCalls[idx].ID,
				"type":  "function",
				"function": map[string]any{
					"name":      c.toolCalls[idx].Name,
					"arguments": args,
				},
			}},
		})}
	}
	if c.argsEmitted[idx] {
		return nil
	}
	args, _ := item["arguments"].(string)
	if args == "" {
		return nil
	}
	c.toolCalls[idx].Arguments.Reset()
	c.toolCalls[idx].Arguments.WriteString(args)
	c.argsEmitted[idx] = true
	return []map[string]any{c.chunk(map[string]any{
		"tool_calls": []any{map[string]any{
			"index":    idx,
			"function": map[string]any{"arguments": args},
		}},
	})}
}

func (c *chatAggregate) itemIndex(ev map[string]any) (int, bool) {
	id, _ := ev["item_id"].(string)
	idx, ok := c.toolByItem[id]
	return idx, ok
}

func itemID(ev map[string]any) string {
	id, _ := ev["item_id"].(string)
	return id
}

// finishReason derives the chat completions finish_reason.
func (c *chatAggregate) finishReason() string {
	if c.terminalType == "response.incomplete" {
		switch c.incompleteWhy {
		case "max_tokens", "max_output_tokens":
			return "length"
		case "content_filter":
			return "content_filter"
		}
		return "stop"
	}
	if c.sawToolCall {
		return "tool_calls"
	}
	return "stop"
}

// chunk builds a chat.completion.chunk frame around delta.
func (c *chatAggregate) chunk(delta map[string]any) map[string]any {
	return map[string]any{
		"id":      c.id,
		"object":  "chat.completion.chunk",
		"created": c.created,
		"model":   c.model,
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         delta,
			"finish_reason": nil,
		}},
	}
}

// chatUsage maps a codex usage object to the chat completions shape.
func chatUsage(u map[string]any) map[string]any {
	if len(u) == 0 {
		return nil
	}
	out := map[string]any{}
	copyF := func(src, dst string) {
		if v, ok := u[src].(float64); ok {
			out[dst] = int(v)
		}
	}
	copyF("input_tokens", "prompt_tokens")
	copyF("output_tokens", "completion_tokens")
	copyF("total_tokens", "total_tokens")
	if det, ok := u["input_tokens_details"].(map[string]any); ok {
		if v, ok := det["cached_tokens"].(float64); ok {
			out["prompt_tokens_details"] = map[string]any{"cached_tokens": int(v)}
		}
	}
	if det, ok := u["output_tokens_details"].(map[string]any); ok {
		if v, ok := det["reasoning_tokens"].(float64); ok {
			out["completion_tokens_details"] = map[string]any{"reasoning_tokens": int(v)}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// aggregatedMessage builds the assistant message for a non-stream reply.
func (c *chatAggregate) aggregatedMessage() map[string]any {
	msg := map[string]any{"role": "assistant"}
	if c.content.Len() > 0 {
		msg["content"] = c.content.String()
	}
	if c.reasoning.Len() > 0 {
		msg["reasoning_content"] = c.reasoning.String()
	}
	if len(c.toolCalls) > 0 {
		calls := make([]any, 0, len(c.toolCalls))
		for _, tc := range c.toolCalls {
			calls = append(calls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": orJSONEmpty(tc.Arguments.String()),
				},
			})
		}
		msg["tool_calls"] = calls
	}
	if c.content.Len() == 0 && len(c.toolCalls) == 0 {
		msg["content"] = ""
	}
	return msg
}

// ---- streaming emitters ----

// writeSSEFrame writes one data frame.
func writeSSEFrame(w io.Writer, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", data)
	return err
}

// streamChat reads a codex SSE stream and writes chat.completion.chunk
// frames incrementally. Returns nil after writing [DONE].
func streamChat(src io.Reader, dst io.Writer, model string) error {
	c := newChatAggregate(model)
	sc := newSSEScanner(src)
	for sc.next() {
		ev := sc.event()
		if ev == nil {
			continue
		}
		for _, chunkPayload := range c.observe(ev) {
			if err := writeSSEFrame(dst, chunkPayload); err != nil {
				return err
			}
		}
		if c.terminalType != "" {
			_, err := io.WriteString(dst, "data: [DONE]\n\n")
			return err
		}
	}
	if err := sc.err; err != nil {
		return fmt.Errorf("codex: read upstream stream: %w", err)
	}
	if c.terminalType == "" {
		// Empty/truncated upstream stream: the pool treats this as
		// transient and fails the request over to another account.
		return fmt.Errorf("codex: upstream stream ended without a terminal event: %w", provider.ErrEmptyStream)
	}
	return nil
}

// aggregateChat drains a codex SSE stream and returns the folded state.
func aggregateChat(src io.Reader, model string) (*chatAggregate, error) {
	c := newChatAggregate(model)
	sc := newSSEScanner(src)
	for sc.next() {
		ev := sc.event()
		if ev == nil {
			continue
		}
		c.observe(ev)
		if c.terminalType != "" {
			return c, nil
		}
	}
	if err := sc.err; err != nil {
		return nil, fmt.Errorf("codex: read upstream stream: %w", err)
	}
	return nil, fmt.Errorf("codex: upstream stream ended without a terminal event: %w", provider.ErrEmptyStream)
}

// streamResponses passes codex SSE events through to a responses-face
// client, only filling response.model on opening events when the backend
// omitted it (clients key on the model they requested).
func streamResponses(src io.Reader, dst io.Writer, model string) error {
	sc := newSSEScanner(src)
	for sc.next() {
		ev := sc.event()
		if ev == nil {
			continue
		}
		t, _ := ev["type"].(string)
		if (t == "response.created" || t == "response.in_progress") && model != "" {
			if resp, ok := ev["response"].(map[string]any); ok {
				if m, _ := resp["model"].(string); m == "" {
					resp["model"] = model
				}
			}
		}
		if err := writeSSEFrame(dst, ev); err != nil {
			return err
		}
		if t == "response.completed" || t == "response.incomplete" {
			_, err := io.WriteString(dst, "data: [DONE]\n\n")
			return err
		}
	}
	if err := sc.err; err != nil {
		return fmt.Errorf("codex: read upstream stream: %w", err)
	}
	return fmt.Errorf("codex: upstream stream ended without a terminal event: %w", provider.ErrEmptyStream)
}
