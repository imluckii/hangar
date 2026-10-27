package claude

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// ---- openai chat completions request → anthropic messages request ----

func TestChatToMessagesRequest(t *testing.T) {
	tests := []struct {
		name    string
		model   string
		chat    string
		want    map[string]any
		wantErr string
	}{
		{
			name:  "simple user turn with defaults",
			model: "claude-sonnet-5-5",
			chat:  `{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"Hello"}]}`,
			want: map[string]any{
				"model":      "claude-sonnet-5-5",
				"stream":     false,
				"max_tokens": float64(8192),
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "Hello"},
					}},
				},
			},
		},
		{
			name:  "system + developer lift to top-level system",
			model: "claude-sonnet-5-5",
			chat:  `{"messages":[{"role":"system","content":"You are terse."},{"role":"developer","content":"Prefer Go."},{"role":"user","content":"Hi"}]}`,
			want: map[string]any{
				"system":     "You are terse.\n\nPrefer Go.",
				"max_tokens": float64(8192),
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "Hi"},
					}},
				},
			},
		},
		{
			name:  "tool round trip: tool_calls to tool_use, tool to tool_result",
			model: "claude-sonnet-5-5",
			chat: `{"messages":[` +
				`{"role":"user","content":"weather in Paris?"},` +
				`{"role":"assistant","content":null,"tool_calls":[{"id":"call_abc123","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},` +
				`{"role":"tool","tool_call_id":"call_abc123","content":"15C sunny"}` +
				`],` +
				`"tools":[{"type":"function","function":{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],` +
				`"tool_choice":"required","max_tokens":1024,"temperature":0.2,"top_p":0.9,"stop":["\n\n"]}`,
			want: map[string]any{
				"max_tokens":     float64(1024),
				"temperature":    0.2,
				"top_p":          0.9,
				"stop_sequences": []any{"\n\n"},
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "weather in Paris?"},
					}},
					map[string]any{"role": "assistant", "content": []any{
						map[string]any{"type": "tool_use", "id": "call_abc123", "name": "get_weather",
							"input": map[string]any{"city": "Paris"}},
					}},
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "tool_result", "tool_use_id": "call_abc123", "content": "15C sunny"},
					}},
				},
				"tools": []any{
					map[string]any{
						"name":         "get_weather",
						"description":  "Get weather",
						"input_schema": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}, "required": []any{"city"}},
					},
				},
				"tool_choice": map[string]any{"type": "any"},
			},
		},
		{
			name:  "multimodal user turn with data url image",
			model: "claude-sonnet-5-5",
			chat:  `{"messages":[{"role":"user","content":[{"type":"text","text":"what is this?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`,
			want: map[string]any{
				"max_tokens": float64(8192),
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "what is this?"},
						map[string]any{"type": "image", "source": map[string]any{
							"type": "base64", "media_type": "image/png", "data": "aGVsbG8=",
						}},
					}},
				},
			},
		},
		{
			name:  "named tool choice",
			model: "claude-sonnet-5-5",
			chat:  `{"messages":[{"role":"user","content":"x"}],"tools":[{"type":"function","function":{"name":"get_weather"}}],"tool_choice":{"type":"function","function":{"name":"get_weather"}}}`,
			want: map[string]any{
				"max_tokens": float64(8192),
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "x"},
					}},
				},
				"tools": []any{
					map[string]any{"name": "get_weather", "input_schema": map[string]any{"type": "object"}},
				},
				"tool_choice": map[string]any{"type": "tool", "name": "get_weather"},
			},
		},
		{
			name:    "empty messages rejected",
			model:   "claude-sonnet-5-5",
			chat:    `{"messages":[]}`,
			wantErr: "messages must not be empty",
		},
		{
			name:    "bad role rejected",
			model:   "claude-sonnet-5-5",
			chat:    `{"messages":[{"role":"walrus","content":"x"}]}`,
			wantErr: `unsupported role "walrus"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatToMessagesRequest(tt.model, []byte(tt.chat))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(got, &doc); err != nil {
				t.Fatalf("output not json: %v\n%s", err, got)
			}
			for key, want := range tt.want {
				if !reflect.DeepEqual(doc[key], want) {
					t.Errorf("%s =\n  got  %#v\n  want %#v", key, doc[key], want)
				}
			}
		})
	}
}

// ---- anthropic messages request → openai chat completions request ----

func TestMessagesToChatRequest(t *testing.T) {
	tests := []struct {
		name    string
		model   string
		body    string
		want    map[string]any
		wantErr string
	}{
		{
			name:  "system blocks flatten to system role",
			model: "gpt-5.5",
			body:  `{"model":"claude-sonnet-5-5","max_tokens":2048,"system":[{"type":"text","text":"You are terse."}],"messages":[{"role":"user","content":[{"type":"text","text":"Hi"}]}]}`,
			want: map[string]any{
				"model":      "gpt-5.5",
				"stream":     false,
				"max_tokens": float64(2048),
				"messages": []any{
					map[string]any{"role": "system", "content": "You are terse."},
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "Hi"},
					}},
				},
			},
		},
		{
			name:    "malformed body surfaces the parse error",
			model:   "gpt-5.5",
			body:    `{"messages":[{"role":"user","content":"x"}],`,
			wantErr: "claude: messages body:",
		},
		{
			name:  "string content, thinking and knobs",
			model: "gpt-5.5",
			body:  `{"model":"claude-sonnet-5-5","max_tokens":64,"messages":[{"role":"user","content":"plain string"},{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"answer"}]}],"stop_sequences":["END"],"stream":true}`,
			want: map[string]any{
				"model":      "gpt-5.5",
				"stream":     true,
				"max_tokens": float64(64),
				"stop":       []any{"END"},
				"messages": []any{
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "plain string"}}},
					map[string]any{"role": "assistant", "content": "hmm\nanswer"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MessagesToChatRequest(tt.model, []byte(tt.body))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(got, &doc); err != nil {
				t.Fatalf("output not json: %v\n%s", err, got)
			}
			for key, want := range tt.want {
				if !reflect.DeepEqual(doc[key], want) {
					t.Errorf("%s =\n  got  %#v\n  want %#v", key, doc[key], want)
				}
			}
		})
	}
}

// The tool loop deserves full-fidelity assertions of its own.
func TestMessagesToChatRequestToolLoop(t *testing.T) {
	body := `{"model":"claude-sonnet-5-5","max_tokens":1024,"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"weather in Paris?"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01","name":"get_weather","input":{"city":"Paris"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01","content":[{"type":"text","text":"15C sunny"}]}]}` +
		`],` +
		`"tools":[{"name":"get_weather","description":"Get weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}],` +
		`"tool_choice":{"type":"any"}}`
	got, err := MessagesToChatRequest("gpt-5.5", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	wantMessages := []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "weather in Paris?"}}},
		map[string]any{
			"role": "assistant",
			"tool_calls": []any{
				map[string]any{
					"id":   "toolu_01",
					"type": "function",
					"function": map[string]any{
						"name":      "get_weather",
						"arguments": `{"city":"Paris"}`,
					},
				},
			},
		},
		map[string]any{"role": "tool", "tool_call_id": "toolu_01", "content": "15C sunny"},
	}
	if !reflect.DeepEqual(doc["messages"], wantMessages) {
		t.Errorf("messages =\n  got  %#v\n  want %#v", doc["messages"], wantMessages)
	}
	wantTools := []any{
		map[string]any{"type": "function", "function": map[string]any{
			"name":        "get_weather",
			"description": "Get weather",
			"parameters":  map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
		}},
	}
	if !reflect.DeepEqual(doc["tools"], wantTools) {
		t.Errorf("tools = %#v, want %#v", doc["tools"], wantTools)
	}
	if !reflect.DeepEqual(doc["tool_choice"], "required") {
		t.Errorf("tool_choice = %#v, want \"required\"", doc["tool_choice"])
	}
}

// ---- anthropic message JSON → chat completion JSON ----

func TestMessagesToChatCompletion(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantMsg    map[string]any
		wantFinish string
		wantUsage  map[string]any
	}{
		{
			name:       "text reply",
			body:       `{"id":"msg_01","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"Hello, world."}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":6}}`,
			wantMsg:    map[string]any{"role": "assistant", "content": "Hello, world."},
			wantFinish: "stop",
			wantUsage:  map[string]any{"prompt_tokens": float64(12), "completion_tokens": float64(6), "total_tokens": float64(18)},
		},
		{
			name: "tool_use reply",
			body: `{"id":"msg_02","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"Let me check."},{"type":"tool_use","id":"toolu_09","name":"get_weather","input":{"city":"Paris"}}],"stop_reason":"tool_use","usage":{"input_tokens":20,"output_tokens":10,"cache_read_input_tokens":8}}`,
			wantMsg: map[string]any{
				"role":    "assistant",
				"content": "Let me check.",
				"tool_calls": []any{
					map[string]any{"id": "toolu_09", "type": "function", "function": map[string]any{
						"name": "get_weather", "arguments": `{"city":"Paris"}`,
					}},
				},
			},
			wantFinish: "tool_calls",
			wantUsage:  map[string]any{"prompt_tokens": float64(20), "completion_tokens": float64(10), "total_tokens": float64(30), "prompt_tokens_details": map[string]any{"cached_tokens": float64(8)}},
		},
		{
			name:       "thinking and max_tokens",
			body:       `{"id":"msg_03","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"thinking","thinking":"deep thought"},{"type":"text","text":"cut off"}],"stop_reason":"max_tokens","usage":{"input_tokens":5,"output_tokens":99}}`,
			wantMsg:    map[string]any{"role": "assistant", "content": "cut off", "reasoning_content": "deep thought"},
			wantFinish: "length",
			wantUsage:  map[string]any{"prompt_tokens": float64(5), "completion_tokens": float64(99), "total_tokens": float64(104)},
		},
		{
			name:       "refusal maps to content_filter",
			body:       `{"id":"msg_04","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":"refusal","usage":{"input_tokens":1,"output_tokens":1}}`,
			wantMsg:    map[string]any{"role": "assistant", "content": ""},
			wantFinish: "content_filter",
			wantUsage:  map[string]any{"prompt_tokens": float64(1), "completion_tokens": float64(1), "total_tokens": float64(2)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MessagesToChatCompletion([]byte(tt.body), "claude-sonnet-5-5")
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Object  string `json:"object"`
				Choices []struct {
					Message      map[string]any `json:"message"`
					FinishReason string         `json:"finish_reason"`
				} `json:"choices"`
				Usage map[string]any `json:"usage"`
			}
			if err := json.Unmarshal(got, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Object != "chat.completion" || len(doc.Choices) != 1 {
				t.Fatalf("doc = %s", got)
			}
			if !reflect.DeepEqual(doc.Choices[0].Message, tt.wantMsg) {
				t.Errorf("message =\n  got  %#v\n  want %#v", doc.Choices[0].Message, tt.wantMsg)
			}
			if doc.Choices[0].FinishReason != tt.wantFinish {
				t.Errorf("finish = %q, want %q", doc.Choices[0].FinishReason, tt.wantFinish)
			}
			if !reflect.DeepEqual(doc.Usage, tt.wantUsage) {
				t.Errorf("usage =\n  got  %#v\n  want %#v", doc.Usage, tt.wantUsage)
			}
		})
	}
}

// ---- anthropic SSE → chat chunks ----

func TestStreamMessagesToChat(t *testing.T) {
	fixture := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":25,"output_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":", stream."}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_2","name":"get_weather","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"Paris\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var out bytes.Buffer
	if err := StreamMessagesToChat(strings.NewReader(fixture), &out, "claude-sonnet-5-5"); err != nil {
		t.Fatal(err)
	}
	got := out.String()

	if !strings.Contains(got, `"object":"chat.completion.chunk"`) {
		t.Errorf("missing chunk frames: %s", got)
	}
	if !strings.Contains(got, `"content":"Hello"`) || !strings.Contains(got, `"content":", stream."`) {
		t.Errorf("missing text deltas: %s", got)
	}
	if !strings.Contains(got, `"name":"get_weather"`) {
		t.Errorf("missing tool call announce: %s", got)
	}
	if !strings.Contains(got, `"arguments":"{\"city\":"`) || !strings.Contains(got, `"arguments":"\"Paris\"}"`) {
		t.Errorf("missing tool argument deltas: %s", got)
	}
	if !strings.Contains(got, `"finish_reason":"tool_calls"`) {
		t.Errorf("missing final finish_reason: %s", got)
	}
	if !strings.Contains(got, `"prompt_tokens":25`) || !strings.Contains(got, `"completion_tokens":42`) {
		t.Errorf("missing usage on final chunk: %s", got)
	}
	if !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Errorf("stream must end with [DONE]: %q", got[len(got)-40:])
	}

	frames := 0
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(line[6:]), &chunk); err != nil {
			t.Fatalf("bad frame %q: %v", line, err)
		}
		frames++
	}
	// role+text, second text delta, tool announce, two arg deltas, final
	if frames != 6 {
		t.Errorf("frames = %d, want 6", frames)
	}
}

func TestStreamMessagesToChatTruncated(t *testing.T) {
	fixture := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"usage\":{\"input_tokens\":1}}}\n\n"
	err := StreamMessagesToChat(strings.NewReader(fixture), &bytes.Buffer{}, "m")
	if err == nil || !strings.Contains(err.Error(), "without message_stop") {
		t.Fatalf("err = %v, want truncated-stream error", err)
	}
}

// ---- chat completion JSON → anthropic message JSON ----

func TestChatCompletionToMessages(t *testing.T) {
	tests := []struct {
		name         string
		completion   string
		wantContent  []any
		wantStop     string
		wantInTokens float64
	}{
		{
			name:         "plain text",
			completion:   `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-5.5","choices":[{"index":0,"message":{"role":"assistant","content":"Hello!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3,"total_tokens":12}}`,
			wantContent:  []any{map[string]any{"type": "text", "text": "Hello!"}},
			wantStop:     "end_turn",
			wantInTokens: 9,
		},
		{
			name:       "reasoning + tool call",
			completion: `{"id":"chatcmpl-2","object":"chat.completion","model":"gpt-5.5","choices":[{"index":0,"message":{"role":"assistant","content":null,"reasoning_content":"pondering","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/tmp/a\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":100,"completion_tokens":7,"total_tokens":107}}`,
			wantContent: []any{
				map[string]any{"type": "thinking", "thinking": "pondering"},
				map[string]any{"type": "tool_use", "id": "call_1", "name": "read_file",
					"input": map[string]any{"path": "/tmp/a"}},
			},
			wantStop:     "tool_use",
			wantInTokens: 100,
		},
		{
			name:         "length finish maps to max_tokens",
			completion:   `{"id":"chatcmpl-3","object":"chat.completion","model":"gpt-5.5","choices":[{"index":0,"message":{"role":"assistant","content":"trunc"},"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":800}}`,
			wantContent:  []any{map[string]any{"type": "text", "text": "trunc"}},
			wantStop:     "max_tokens",
			wantInTokens: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionToMessages([]byte(tt.completion), "fallback-model")
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				ID         string         `json:"id"`
				Type       string         `json:"type"`
				Role       string         `json:"role"`
				Model      string         `json:"model"`
				Content    []any          `json:"content"`
				StopReason string         `json:"stop_reason"`
				Usage      map[string]any `json:"usage"`
			}
			if err := json.Unmarshal(got, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Type != "message" || doc.Role != "assistant" || !strings.HasPrefix(doc.ID, "msg_") {
				t.Errorf("doc header = %+v", doc)
			}
			if !reflect.DeepEqual(doc.Content, tt.wantContent) {
				t.Errorf("content =\n  got  %#v\n  want %#v", doc.Content, tt.wantContent)
			}
			if doc.StopReason != tt.wantStop {
				t.Errorf("stop_reason = %q, want %q", doc.StopReason, tt.wantStop)
			}
			if got := doc.Usage["input_tokens"].(float64); got != tt.wantInTokens {
				t.Errorf("input_tokens = %v, want %v", got, tt.wantInTokens)
			}
		})
	}
}

// ---- chat chunk SSE → anthropic SSE ----

func TestStreamChatToMessages(t *testing.T) {
	chunks := []string{
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.5","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":18,"completion_tokens":9,"total_tokens":27}}`,
		`data: [DONE]`,
	}

	var out bytes.Buffer
	if err := StreamChatToMessages(strings.NewReader(strings.Join(chunks, "\n\n")), &out, "gpt-5.5"); err != nil {
		t.Fatal(err)
	}
	got := out.String()

	wantOrder := []string{
		"event: message_start",
		"event: content_block_start", // text
		"event: content_block_delta", // Hello
		"event: content_block_delta", // world
		"event: content_block_stop",
		"event: content_block_start", // tool_use
		"event: content_block_delta", // input_json_delta
		"event: content_block_stop",
		"event: message_delta",
		"event: message_stop",
	}
	pos := 0
	for _, want := range wantOrder {
		idx := strings.Index(got[pos:], want)
		if idx < 0 {
			t.Fatalf("missing %q after position %d in:\n%s", want, pos, got)
		}
		pos += idx + len(want)
	}

	if !strings.Contains(got, `"text":"Hello","type":"text_delta"`) {
		t.Errorf("missing text delta: %s", got)
	}
	if !strings.Contains(got, `"name":"get_weather","type":"tool_use"`) {
		t.Errorf("missing tool_use block start: %s", got)
	}
	if !strings.Contains(got, `"partial_json":"{\"city\":\"Paris\"}"`) {
		t.Errorf("missing tool args delta: %s", got)
	}
	if !strings.Contains(got, `"stop_reason":"tool_use"`) {
		t.Errorf("missing stop_reason: %s", got)
	}
	if !strings.Contains(got, `"input_tokens":18`) {
		t.Errorf("missing usage: %s", got)
	}
}

func TestStreamChatToMessagesClosesWithoutFinish(t *testing.T) {
	chunks := `data: {"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}`
	var out bytes.Buffer
	if err := StreamChatToMessages(strings.NewReader(chunks), &out, "m"); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "event: message_stop") || !strings.Contains(got, `"stop_reason":"end_turn"`) {
		t.Errorf("defensive close missing: %s", got)
	}
}

// ---- round trip: chat → anthropic → chat preserves the essentials ----

func TestTranslationRoundTripChatViaAnthropic(t *testing.T) {
	chatReq := `{"model":"claude-sonnet-5-5","messages":[` +
		`{"role":"system","content":"You are terse."},` +
		`{"role":"user","content":"weather in Paris?"},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},` +
		`{"role":"tool","tool_call_id":"call_1","content":"15C sunny"},` +
		`{"role":"user","content":"thanks"}` +
		`]}`

	anthropicReq, err := ChatToMessagesRequest("claude-sonnet-5-5", []byte(chatReq))
	if err != nil {
		t.Fatal(err)
	}
	back, err := MessagesToChatRequest("claude-sonnet-5-5", anthropicReq)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Messages []struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolCallID string          `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(back, &doc); err != nil {
		t.Fatal(err)
	}
	wantRoles := []string{"system", "user", "assistant", "tool", "user"}
	if len(doc.Messages) != len(wantRoles) {
		t.Fatalf("messages = %d, want %d (%s)", len(doc.Messages), len(wantRoles), back)
	}
	for i, want := range wantRoles {
		if doc.Messages[i].Role != want {
			t.Errorf("messages[%d].role = %q, want %q", i, doc.Messages[i].Role, want)
		}
	}
	tc := doc.Messages[2].ToolCalls
	if len(tc) != 1 || tc[0].ID != "call_1" || tc[0].Function.Name != "get_weather" {
		t.Errorf("assistant tool_calls lost: %s", back)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tc[0].Function.Arguments), &args); err != nil || args["city"] != "Paris" {
		t.Errorf("tool arguments lost: %s", back)
	}
	if doc.Messages[3].ToolCallID != "call_1" || asString(doc.Messages[3].Content) != "15C sunny" {
		t.Errorf("tool message lost: %s", back)
	}
}
