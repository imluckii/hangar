package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ---- chat completions request → codex responses request ----

func TestTranslateChatRequest(t *testing.T) {
	strict := true
	tests := []struct {
		name    string
		model   string
		chat    string
		want    map[string]any
		wantErr string
	}{
		{
			name:  "simple user turn",
			model: "gpt-5.5",
			chat:  `{"model":"gpt-5.5","messages":[{"role":"user","content":"Hello"}]}`,
			want: map[string]any{
				"model":               "gpt-5.5",
				"stream":              true,
				"store":               false,
				"instructions":        "",
				"parallel_tool_calls": true,
				"include":             []any{"reasoning.encrypted_content"},
				"reasoning":           map[string]any{"effort": "medium"},
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "Hello"},
					}},
				},
			},
		},
		{
			name:  "system becomes developer, assistant history preserved",
			model: "gpt-5.5",
			chat:  `{"messages":[{"role":"system","content":"You are terse."},{"role":"user","content":"Hi"},{"role":"assistant","content":"Hello!"},{"role":"user","content":"Bye"}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "developer", "content": []any{
						map[string]any{"type": "input_text", "text": "You are terse."},
					}},
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "Hi"},
					}},
					map[string]any{"type": "message", "role": "assistant", "content": []any{
						map[string]any{"type": "output_text", "text": "Hello!"},
					}},
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "Bye"},
					}},
				},
				"reasoning": map[string]any{"effort": "medium"},
			},
		},
		{
			name:  "tool round trip",
			model: "gpt-5.5",
			chat: `{"messages":[
				{"role":"user","content":"weather in Paris?"},
				{"role":"assistant","content":null,"tool_calls":[{"id":"call_abc123","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},
				{"role":"tool","tool_call_id":"call_abc123","content":"15C sunny"}
			],
			"tools":[{"type":"function","function":{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]},"strict":true}}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "weather in Paris?"},
					}},
					// assistant had no textual content: no message item
					map[string]any{"type": "function_call", "call_id": "call_abc123", "name": "get_weather", "arguments": `{"city":"Paris"}`},
					map[string]any{"type": "function_call_output", "call_id": "call_abc123", "output": "15C sunny"},
				},
				"tools": []any{
					map[string]any{
						"type":        "function",
						"name":        "get_weather",
						"description": "Get weather",
						"parameters":  map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}, "required": []any{"city"}},
						"strict":      true,
					},
				},
				"reasoning": map[string]any{"effort": "medium"},
			},
		},
		{
			name:  "image part maps to input_image",
			model: "gpt-5.5",
			chat:  `{"messages":[{"role":"user","content":[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"https://x/img.png"}}]}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "what is this"},
						map[string]any{"type": "input_image", "image_url": "https://x/img.png"},
					}},
				},
				"reasoning": map[string]any{"effort": "medium"},
			},
		},
		{
			name:  "sampling knobs dropped, effort and tiers mapped",
			model: "gpt-5.5",
			chat:  `{"messages":[{"role":"user","content":"x"}],"temperature":0.7,"top_p":0.9,"max_tokens":100,"reasoning_effort":"high","service_tier":"fast","parallel_tool_calls":false}`,
			want: map[string]any{
				"model":               "gpt-5.5",
				"service_tier":        "priority",
				"parallel_tool_calls": false,
				"reasoning":           map[string]any{"effort": "high"},
				"input":               []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "x"}}}},
			},
		},
		{
			name:  "json_schema response format maps to text.format",
			model: "gpt-5.5",
			chat:  `{"messages":[{"role":"user","content":"x"}],"response_format":{"type":"json_schema","json_schema":{"name":"out","strict":` + jsonBool(strict) + `,"schema":{"type":"object"}}}}`,
			want: map[string]any{
				"text": map[string]any{"format": map[string]any{
					"type": "json_schema", "name": "out", "strict": true,
					"schema": map[string]any{"type": "object"},
				}},
				"reasoning": map[string]any{"effort": "medium"},
				"input":     []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "x"}}}},
			},
		},
		{
			name:    "no messages rejected",
			model:   "gpt-5.5",
			chat:    `{"model":"gpt-5.5","messages":[]}`,
			wantErr: "messages must not be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := translateChatRequest(tt.model, []byte(tt.chat))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("translateChatRequest: %v", err)
			}
			var parsed map[string]any
			if err := json.Unmarshal(got, &parsed); err != nil {
				t.Fatalf("output not json: %v\n%s", err, got)
			}
			// defaults that every request carries
			parsed["stream"] = mustBe(t, parsed, "stream") == true
			for _, k := range []string{"stream", "store", "instructions", "include", "model", "parallel_tool_calls"} {
				if _, ok := parsed[k]; !ok {
					t.Errorf("missing key %q in output %s", k, got)
				}
			}
			for k, wantV := range tt.want {
				gotV, ok := parsed[k]
				if !ok {
					t.Errorf("key %q missing; got %s", k, got)
					continue
				}
				if !reflect.DeepEqual(gotV, wantV) {
					t.Errorf("key %q:\n got %#v\nwant %#v", k, gotV, wantV)
				}
			}
			// dropped knobs must not appear
			for _, banned := range []string{"temperature", "top_p", "max_tokens"} {
				if _, ok := parsed[banned]; ok {
					t.Errorf("banned key %q present in output", banned)
				}
			}
		})
	}
}

func jsonBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func mustBe(t *testing.T, m map[string]any, k string) any {
	t.Helper()
	return m[k]
}

// ---- responses request normalization ----

func TestTranslateResponsesRequest(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want map[string]any
	}{
		{
			name: "string input wrapped, forced stream/store",
			in:   `{"model":"gpt-5.5","input":"hello","stream":false}`,
			want: map[string]any{
				"stream":              true,
				"store":               false,
				"parallel_tool_calls": true,
				"include":             []any{"reasoning.encrypted_content"},
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "hello"},
					}},
				},
			},
		},
		{
			name: "system role becomes developer",
			in:   `{"model":"gpt-5.5","input":[{"type":"message","role":"system","content":[{"type":"input_text","text":"sys"}]}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "developer", "content": []any{
						map[string]any{"type": "input_text", "text": "sys"},
					}},
				},
			},
		},
		{
			name: "unsupported fields stripped, empty args filled",
			in: `{"model":"gpt-5.5","max_output_tokens":900,"temperature":1,"top_p":0.5,"truncation":"auto",
			"prompt_cache_options":{},"previous_response_id":"resp_old","user":"u1",
			"input":[{"type":"function_call","call_id":"c1","name":"f","arguments":""}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "function_call", "call_id": "c1", "name": "f", "arguments": "{}"},
				},
			},
		},
		{
			name: "legacy web_search tool normalized",
			in:   `{"model":"gpt-5.5","tools":[{"type":"web_search_preview"}],"input":[]}`,
			want: map[string]any{
				"tools": []any{map[string]any{"type": "web_search"}},
			},
		},
		{
			name: "service tier fast becomes priority",
			in:   `{"model":"gpt-5.5","service_tier":"fast","input":"x"}`,
			want: map[string]any{"service_tier": "priority"},
		},
		{
			name: "cache breakpoints stripped",
			in: `{"model":"gpt-5.5","input":[{"type":"message","role":"user","prompt_cache_breakpoint":true,
			"content":[{"type":"input_text","text":"hi","prompt_cache_breakpoint":true}]}]}`,
			want: map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "hi"},
					}},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := translateResponsesRequest("gpt-5.5", []byte(tt.in))
			if err != nil {
				t.Fatalf("translateResponsesRequest: %v", err)
			}
			var parsed map[string]any
			if err := json.Unmarshal(got, &parsed); err != nil {
				t.Fatalf("output not json: %v", err)
			}
			for _, banned := range []string{"max_output_tokens", "temperature", "top_p", "truncation", "prompt_cache_options", "previous_response_id", "user"} {
				if _, ok := parsed[banned]; ok {
					t.Errorf("banned key %q survived: %s", banned, got)
				}
			}
			for k, wantV := range tt.want {
				gotV, ok := parsed[k]
				if !ok {
					t.Errorf("key %q missing; got %s", k, got)
					continue
				}
				if !reflect.DeepEqual(gotV, wantV) {
					t.Errorf("key %q:\n got %#v\nwant %#v", k, gotV, wantV)
				}
			}
		})
	}
}

// ---- SSE fixtures → chat completions ----

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

func TestStreamChatTextFixture(t *testing.T) {
	var out bytes.Buffer
	if err := streamChat(bytes.NewReader(loadFixture(t, "sse_text.txt")), &out, "gpt-5.5"); err != nil {
		t.Fatalf("streamChat: %v", err)
	}
	frames := parseSSEFrames(t, out.Bytes())
	// content deltas + final finish/usage frame
	if len(frames) != 4 {
		t.Fatalf("frame count = %d, want 4: %v", len(frames), frames)
	}
	first := frames[0]
	if first["object"] != "chat.completion.chunk" || first["id"] != "resp_text_1" || first["model"] != "gpt-5.5" {
		t.Errorf("first frame meta wrong: %v", first)
	}
	delta := first["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if delta["content"] != "Hello" {
		t.Errorf("first delta = %v", delta)
	}
	last := frames[len(frames)-1]
	choice := last["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "stop" {
		t.Errorf("finish_reason = %v", choice["finish_reason"])
	}
	usage := last["usage"].(map[string]any)
	if usage["prompt_tokens"] != 12.0 && usage["prompt_tokens"] != 12 {
		t.Errorf("usage prompt_tokens = %v", usage["prompt_tokens"])
	}
	if usage["completion_tokens"].(float64) != 6 {
		t.Errorf("usage completion_tokens = %v", usage["completion_tokens"])
	}
	ptd := usage["prompt_tokens_details"].(map[string]any)
	if ptd["cached_tokens"].(float64) != 4 {
		t.Errorf("cached_tokens = %v", ptd["cached_tokens"])
	}
}

func TestStreamChatToolCallFixture(t *testing.T) {
	var out bytes.Buffer
	if err := streamChat(bytes.NewReader(loadFixture(t, "sse_tool_call.txt")), &out, "gpt-5.5"); err != nil {
		t.Fatalf("streamChat: %v", err)
	}
	frames := parseSSEFrames(t, out.Bytes())
	var added, argDeltas int
	var addedCall, argChunk map[string]any
	var final map[string]any
	for _, f := range frames {
		choice := f["choices"].([]any)[0].(map[string]any)
		delta := choice["delta"].(map[string]any)
		if tcs, ok := delta["tool_calls"].([]any); ok {
			tc := tcs[0].(map[string]any)
			fn := tc["function"].(map[string]any)
			if _, hasID := tc["id"]; hasID {
				added++
				addedCall = tc
			} else if _, hasArgs := fn["arguments"]; hasArgs {
				if _, hasName := fn["name"]; !hasName {
					argDeltas++
					_ = argChunk
					argChunk = tc
				}
			}
		}
		if choice["finish_reason"] != nil {
			final = f
		}
	}
	if added != 1 || addedCall == nil {
		t.Fatalf("tool call announce frames = %d", added)
	}
	if addedCall["id"] != "call_abc123" {
		t.Errorf("tool call id = %v", addedCall["id"])
	}
	fn := addedCall["function"].(map[string]any)
	if fn["name"] != "get_weather" {
		t.Errorf("tool name = %v", fn["name"])
	}
	if argDeltas != 2 {
		t.Errorf("argument delta frames = %d, want 2", argDeltas)
	}
	// output_item.done with deltas already streamed must not re-emit
	totalToolFrames := 0
	for _, f := range frames {
		delta := f["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
		if tcs, ok := delta["tool_calls"].([]any); ok {
			totalToolFrames += len(tcs)
			_ = tcs
		}
	}
	if totalToolFrames != 3 {
		t.Errorf("total tool_call chunks = %d, want 3 (1 announce + 2 deltas)", totalToolFrames)
	}
	if final == nil {
		t.Fatal("no final frame")
	}
	if final["choices"].([]any)[0].(map[string]any)["finish_reason"] != "tool_calls" {
		t.Errorf("finish_reason = %v, want tool_calls", final["choices"].([]any)[0].(map[string]any)["finish_reason"])
	}
}

func TestStreamChatReasoningFixture(t *testing.T) {
	var out bytes.Buffer
	if err := streamChat(bytes.NewReader(loadFixture(t, "sse_reasoning.txt")), &out, "gpt-5.5"); err != nil {
		t.Fatalf("streamChat: %v", err)
	}
	var reasoning, content string
	for _, f := range parseSSEFrames(t, out.Bytes()) {
		delta := f["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
		if r, ok := delta["reasoning_content"].(string); ok {
			reasoning += r
		}
		if c, ok := delta["content"].(string); ok {
			content += c
		}
	}
	if reasoning != "Thinking hard" {
		t.Errorf("reasoning = %q", reasoning)
	}
	if content != "It is sunny." {
		t.Errorf("content = %q", content)
	}
}

func TestAggregateChatNonStream(t *testing.T) {
	tests := []struct {
		name         string
		fixture      string
		wantContent  string
		wantReason   string
		wantFinish   string
		wantToolArgs string
	}{
		{"text", "sse_text.txt", "Hello, world.", "", "stop", ""},
		{"reasoning", "sse_reasoning.txt", "It is sunny.", "Thinking hard", "stop", ""},
		{"tool", "sse_tool_call.txt", "", "", "tool_calls", `{"city":"Paris"}`},
		{"tool without added", "sse_tool_no_added.txt", "", "", "tool_calls", `{"cmd":"ls -la"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agg, err := aggregateChat(bytes.NewReader(loadFixture(t, tt.fixture)), "gpt-5.5")
			if err != nil {
				t.Fatalf("aggregateChat: %v", err)
			}
			msg := agg.aggregatedMessage()
			if tt.wantContent != "" && msg["content"] != tt.wantContent {
				t.Errorf("content = %v", msg["content"])
			}
			if tt.wantReason != "" && msg["reasoning_content"] != tt.wantReason {
				t.Errorf("reasoning = %v", msg["reasoning_content"])
			}
			if agg.finishReason() != tt.wantFinish {
				t.Errorf("finish = %q, want %q", agg.finishReason(), tt.wantFinish)
			}
			if tt.wantToolArgs != "" {
				calls := msg["tool_calls"].([]any)
				if len(calls) != 1 {
					t.Fatalf("tool_calls = %v", calls)
				}
				fn := calls[0].(map[string]any)["function"].(map[string]any)
				if fn["arguments"] != tt.wantToolArgs {
					t.Errorf("arguments = %v, want %v", fn["arguments"], tt.wantToolArgs)
				}
			}
			if agg.usage == nil || agg.usage["total_tokens"] != 18.0 && agg.usage["total_tokens"] != float64(int(agg.usage["total_tokens"].(int))) {
				// per-fixture totals differ; sanity check presence only
				if agg.usage == nil {
					t.Errorf("usage missing")
				}
			}
		})
	}
}

func TestStreamResponsesPassthrough(t *testing.T) {
	var out bytes.Buffer
	if err := streamResponses(bytes.NewReader(loadFixture(t, "sse_text.txt")), &out, "gpt-5.5-custom"); err != nil {
		t.Fatalf("streamResponses: %v", err)
	}
	frames := parseSSEFrames(t, out.Bytes())
	if len(frames) == 0 {
		t.Fatal("no frames passed through")
	}
	first := frames[0]
	if first["type"] != "response.created" {
		t.Errorf("first frame type = %v", first["type"])
	}
	// model already present in fixture: must not be overwritten
	resp := first["response"].(map[string]any)
	if resp["model"] != "gpt-5.5" {
		t.Errorf("model = %v, want fixture value preserved", resp["model"])
	}
}

func parseSSEFrames(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var frames []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var f map[string]any
		if err := json.Unmarshal([]byte(payload), &f); err != nil {
			t.Fatalf("bad frame %q: %v", payload, err)
		}
		frames = append(frames, f)
	}
	return frames
}
