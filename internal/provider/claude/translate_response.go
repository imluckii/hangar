package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// ---- SSE scanning (anthropic events use `event:` + `data:` lines) ----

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
	return ev
}

// ---- anthropic messages → openai chat completions ----

// messagesAggregate folds anthropic messages state (one message or one SSE
// stream) into chat-completions state. observe returns the chat chunk
// payloads (if any) an event translates to, so streaming and aggregated
// views share one state machine.
type messagesAggregate struct {
	id      string
	created int64
	model   string

	content   strings.Builder
	reasoning strings.Builder

	toolCalls []aggregatedToolCall
	blockKind map[int]string // content block index -> kind (text|thinking|tool_use)
	blockTool map[int]int    // content block index -> tool call index

	stopReason   string
	inputTokens  int
	outputTokens int
	cacheRead    int
	sawStop      bool
	streamErr    *provider.StatusError
}

type aggregatedToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

func newMessagesAggregate(model string) *messagesAggregate {
	return &messagesAggregate{
		model:     model,
		created:   nowUnix(),
		blockKind: make(map[int]string),
		blockTool: make(map[int]int),
	}
}

// observe folds one anthropic SSE event and returns chat chunk payloads to
// emit to a streaming client.
func (a *messagesAggregate) observe(ev map[string]any) []map[string]any {
	t, _ := ev["type"].(string)
	switch t {
	case "message_start":
		if msg, ok := ev["message"].(map[string]any); ok {
			a.id, _ = msg["id"].(string)
			if m, _ := msg["model"].(string); m != "" {
				a.model = m
			}
			if usage, ok := msg["usage"].(map[string]any); ok {
				a.observeUsage(usage)
			}
		}
		return nil

	case "content_block_start":
		idx, block := blockOf(ev)
		kind, _ := block["type"].(string)
		a.blockKind[idx] = kind
		if kind == "tool_use" {
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			tIdx := len(a.toolCalls)
			a.toolCalls = append(a.toolCalls, aggregatedToolCall{ID: id, Name: name})
			a.blockTool[idx] = tIdx
			return []map[string]any{a.chunk(map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"index": tIdx,
					"id":    id,
					"type":  "function",
					"function": map[string]any{
						"name":      name,
						"arguments": "",
					},
				}},
			})}
		}
		return nil

	case "content_block_delta":
		idx := intFrom(ev["index"])
		delta, _ := ev["delta"].(map[string]any)
		kind, _ := delta["type"].(string)
		switch kind {
		case "text_delta":
			if d, _ := delta["text"].(string); d != "" {
				a.content.WriteString(d)
				return []map[string]any{a.chunk(map[string]any{"role": "assistant", "content": d})}
			}
		case "thinking_delta":
			if d, _ := delta["thinking"].(string); d != "" {
				a.reasoning.WriteString(d)
				return []map[string]any{a.chunk(map[string]any{"role": "assistant", "reasoning_content": d})}
			}
		case "input_json_delta":
			if d, _ := delta["partial_json"].(string); d != "" {
				if tIdx, ok := a.blockTool[idx]; ok {
					a.toolCalls[tIdx].Arguments.WriteString(d)
					return []map[string]any{a.chunk(map[string]any{
						"tool_calls": []any{map[string]any{
							"index":    tIdx,
							"function": map[string]any{"arguments": d},
						}},
					})}
				}
			}
		}
		return nil

	case "content_block_stop":
		delete(a.blockKind, intFrom(ev["index"]))
		return nil

	case "message_delta":
		if delta, ok := ev["delta"].(map[string]any); ok {
			if sr, _ := delta["stop_reason"].(string); sr != "" {
				a.stopReason = sr
			}
		}
		if usage, ok := ev["usage"].(map[string]any); ok {
			a.observeUsage(usage)
		}
		return nil

	case "message_stop":
		a.sawStop = true
		final := a.chunk(map[string]any{})
		final["choices"].([]any)[0].(map[string]any)["finish_reason"] = a.finishReason()
		if usage := a.chatUsage(); usage != nil {
			final["usage"] = usage
		}
		return []map[string]any{final}

	case "error":
		errObj, _ := ev["error"].(map[string]any)
		msg, _ := errObj["message"].(string)
		errType, _ := errObj["type"].(string)
		a.streamErr = &provider.StatusError{Code: anthropicErrorStatus(errType), Body: msg}
		return nil
	}
	return nil
}

func (a *messagesAggregate) observeUsage(usage map[string]any) {
	if v := intFrom(usage["input_tokens"]); v > 0 {
		a.inputTokens = v
	}
	if v := intFrom(usage["output_tokens"]); v > 0 {
		a.outputTokens = v
	}
	if v := intFrom(usage["cache_read_input_tokens"]); v > 0 {
		a.cacheRead = v
	}
}

// observeMessage folds a complete (non-stream) anthropic message object.
func (a *messagesAggregate) observeMessage(msg map[string]any) {
	a.id, _ = msg["id"].(string)
	if m, _ := msg["model"].(string); m != "" {
		a.model = m
	}
	a.stopReason, _ = msg["stop_reason"].(string)
	if usage, ok := msg["usage"].(map[string]any); ok {
		a.observeUsage(usage)
	}
	if blocks, ok := msg["content"].([]any); ok {
		for _, raw := range blocks {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			kind, _ := block["type"].(string)
			switch kind {
			case "text":
				if text, _ := block["text"].(string); text != "" {
					a.content.WriteString(text)
				}
			case "thinking":
				if text, _ := block["thinking"].(string); text != "" {
					a.reasoning.WriteString(text)
				}
			case "tool_use":
				id, _ := block["id"].(string)
				name, _ := block["name"].(string)
				input, _ := block["input"].(map[string]any)
				args, err := json.Marshal(input)
				if err != nil || input == nil {
					args = []byte("{}")
				}
				var ab strings.Builder
				ab.Write(args)
				a.toolCalls = append(a.toolCalls, aggregatedToolCall{
					ID:        id,
					Name:      name,
					Arguments: ab,
				})
			}
		}
	}
	a.sawStop = true
}

// finishReason maps an anthropic stop_reason to the OpenAI finish_reason.
func (a *messagesAggregate) finishReason() string {
	if len(a.toolCalls) > 0 {
		return "tool_calls"
	}
	switch a.stopReason {
	case "max_tokens", "model_context_window_exceeded":
		return "length"
	case "refusal", "sensitive":
		return "content_filter"
	default:
		return "stop"
	}
}

// chatUsage maps anthropic usage fields to the chat completions shape.
func (a *messagesAggregate) chatUsage() map[string]any {
	if a.inputTokens == 0 && a.outputTokens == 0 && a.cacheRead == 0 {
		return nil
	}
	out := map[string]any{
		"prompt_tokens":     a.inputTokens,
		"completion_tokens": a.outputTokens,
		"total_tokens":      a.inputTokens + a.outputTokens,
	}
	if a.cacheRead > 0 {
		out["prompt_tokens_details"] = map[string]any{"cached_tokens": a.cacheRead}
	}
	return out
}

// chunk builds a chat.completion.chunk frame around delta.
func (a *messagesAggregate) chunk(delta map[string]any) map[string]any {
	return map[string]any{
		"id":      a.id,
		"object":  "chat.completion.chunk",
		"created": a.created,
		"model":   a.model,
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         delta,
			"finish_reason": nil,
		}},
	}
}

// message builds the assistant message for a non-stream reply.
func (a *messagesAggregate) message() map[string]any {
	msg := map[string]any{"role": "assistant"}
	if a.content.Len() > 0 {
		msg["content"] = a.content.String()
	}
	if a.reasoning.Len() > 0 {
		msg["reasoning_content"] = a.reasoning.String()
	}
	if len(a.toolCalls) > 0 {
		calls := make([]any, 0, len(a.toolCalls))
		for _, tc := range a.toolCalls {
			args := orJSONEmpty(tc.Arguments.String())
			calls = append(calls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": args,
				},
			})
		}
		msg["tool_calls"] = calls
	}
	if a.content.Len() == 0 && len(a.toolCalls) == 0 {
		msg["content"] = ""
	}
	return msg
}

// MessagesToChatCompletion converts a non-streaming anthropic messages JSON
// reply into a chat.completion document.
func MessagesToChatCompletion(body []byte, model string) ([]byte, error) {
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("claude: anthropic reply: %w", err)
	}
	if t, _ := msg["type"].(string); t == "error" {
		return nil, errorFromAnthropic(msg)
	}
	a := newMessagesAggregate(model)
	a.observeMessage(msg)
	out := map[string]any{
		"id":      a.id,
		"object":  "chat.completion",
		"created": a.created,
		"model":   a.model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       a.message(),
			"finish_reason": a.finishReason(),
		}},
	}
	if usage := a.chatUsage(); usage != nil {
		out["usage"] = usage
	}
	return json.Marshal(out)
}

// StreamMessagesToChat reads an anthropic SSE stream and writes
// chat.completion.chunk frames incrementally, ending with [DONE].
func StreamMessagesToChat(src io.Reader, dst io.Writer, model string) error {
	a := newMessagesAggregate(model)
	sc := newSSEScanner(src)
	for sc.next() {
		ev := sc.event()
		if ev == nil {
			continue
		}
		for _, payload := range a.observe(ev) {
			if err := writeSSEFrame(dst, payload); err != nil {
				return err
			}
		}
		if a.sawStop || a.streamErr != nil {
			break
		}
	}
	if err := sc.err; err != nil {
		return fmt.Errorf("claude: read upstream stream: %w", err)
	}
	if a.streamErr != nil {
		return a.streamErr
	}
	if !a.sawStop {
		return fmt.Errorf("claude: upstream stream ended without message_stop")
	}
	_, err := io.WriteString(dst, "data: [DONE]\n\n")
	return err
}

// writeSSEFrame writes one data frame.
func writeSSEFrame(w io.Writer, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", data)
	return err
}

func blockOf(ev map[string]any) (int, map[string]any) {
	idx := intFrom(ev["index"])
	block, _ := ev["content_block"].(map[string]any)
	if block == nil {
		block = map[string]any{}
	}
	return idx, block
}

func intFrom(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func nowUnix() int64 { return time.Now().Unix() }

func orJSONEmpty(args string) string {
	if strings.TrimSpace(args) == "" {
		return "{}"
	}
	return args
}

// errorFromAnthropic shapes an anthropic {"type":"error"} document into a
// StatusError with a mapped HTTP code.
func errorFromAnthropic(doc map[string]any) *provider.StatusError {
	errObj, _ := doc["error"].(map[string]any)
	msg, _ := errObj["message"].(string)
	errType, _ := errObj["type"].(string)
	return &provider.StatusError{Code: anthropicErrorStatus(errType), Body: msg}
}

// anthropicErrorStatus maps anthropic error types to HTTP statuses so pool
// classification (quota/auth/transient) keeps working on translated errors.
func anthropicErrorStatus(errType string) int {
	switch errType {
	case "authentication_error":
		return 401
	case "permission_error":
		return 403
	case "not_found_error":
		return 404
	case "rate_limit_error":
		return 429
	case "request_too_large":
		return 413
	case "overloaded_error":
		return 503
	default:
		return 400
	}
}
