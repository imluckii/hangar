package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// The two halves of a published context window: reading the one a provider
// names when it refuses a prompt, and adding it to a catalog entry that
// publishes none without disturbing the native bytes.

func TestParseContextLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int64
	}{
		{"tinygrad", `{"error":{"message":"prompt has 1052896 tokens, but the model context is 524288","code":"context_length_exceeded"}}`, 524288},
		{"openai-compatible", `{"error":{"message":"This model's maximum context length is 128000 tokens. However, you requested 150000 tokens.","type":"invalid_request_error","code":"context_length_exceeded"}}`, 128000},
		{"vllm", `{"object":"error","message":"maximum context length is 131072 tokens. However, you requested 132528 tokens","type":"BadRequestError"}`, 131072},
		{"sglang", `{"error":{"message":"maximum context length of 200000 tokens. You requested a total of 250000 tokens","type":"context_length_exceeded"}}`, 200000},
		{"anthropic", `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 250000 tokens > 200000 maximum"}}`, 200000},
		{"unrelated 400", `{"error":{"message":"Unexpected reasoning effort max.","type":"invalid_request_error"}}`, 0},
		{"context word but no window", `{"error":{"message":"context canceled","code":"context_canceled"}}`, 0},
		{"number maximum without the anthropic phrase", `{"error":{"message":"rate limit 200000 maximum per minute","code":"rate_limit"}}`, 0},
		{"absurd window", `{"error":{"message":"prompt has 9 tokens, but the model context is 50"}}`, 0},
		{"not json", "upstream exploded", 0},
		{"empty", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseContextLimit([]byte(tc.body)); got != tc.want {
				t.Errorf("parseContextLimit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestNativeContextWindow(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{`{"id":"m","context_window":200000}`, 200000},
		{`{"id":"m","context_length":262144}`, 262144},
		{`{"id":"m","max_input_tokens":131072}`, 131072},
		{`{"id":"m","context_window":0,"max_input_tokens":4096}`, 4096},
		{`{"id":"m","owned_by":"x"}`, 0},
		{`not json`, 0},
		{``, 0},
	} {
		if got := nativeContextWindow(json.RawMessage(tc.raw)); got != tc.want {
			t.Errorf("nativeContextWindow(%s) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}

func TestWithContextWindow(t *testing.T) {
	const native = `{"id":"zai-org/GLM-5.3-Flash","object":"model","created":0,"owned_by":"glm-flash-1"}`

	t.Run("appends to an entry that publishes none", func(t *testing.T) {
		got := string(withContextWindow(json.RawMessage(native), 524288))
		if !strings.HasPrefix(got, native[:len(native)-1]) {
			t.Errorf("native bytes or key order changed: %s", got)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(got), &m); err != nil {
			t.Fatalf("result is not JSON: %v (%s)", err, got)
		}
		if string(m["context_length"]) != "524288" || string(m["context_window"]) != "524288" {
			t.Errorf("context fields missing: %s", got)
		}
		if string(m["id"]) != `"zai-org/GLM-5.3-Flash"` {
			t.Errorf("native field lost: %s", got)
		}
	})

	t.Run("leaves an entry that names its own window untouched", func(t *testing.T) {
		raw := json.RawMessage(`{"id":"m","context_window":200000}`)
		if got := withContextWindow(raw, 524288); &got[0] != &raw[0] || string(got) != string(raw) {
			t.Errorf("native-window entry rewritten: %s", got)
		}
	})

	t.Run("nothing to add or nothing to add to", func(t *testing.T) {
		if got := withContextWindow(json.RawMessage(native), 0); string(got) != native {
			t.Errorf("zero window rewrote the entry: %s", got)
		}
		if got := withContextWindow(json.RawMessage(`[1,2]`), 5); string(got) != `[1,2]` {
			t.Errorf("non-object rewritten: %s", got)
		}
		if got := withContextWindow(json.RawMessage(`{"id":`), 5); string(got) != `{"id":` {
			t.Errorf("invalid entry rewritten: %s", got)
		}
	})

	t.Run("empty object needs no leading comma", func(t *testing.T) {
		if got := string(withContextWindow(json.RawMessage(`{}`), 1024)); got != `{"context_length":1024,"context_window":1024}` {
			t.Errorf("empty object: %s", got)
		}
	})

	t.Run("surrounding whitespace is dropped, inner bytes kept", func(t *testing.T) {
		got := string(withContextWindow(json.RawMessage("  "+native+"\n"), 1024))
		if !strings.HasPrefix(got, native[:len(native)-1]) || !strings.HasSuffix(got, `}`) {
			t.Errorf("whitespace handling: %s", got)
		}
	})
}
