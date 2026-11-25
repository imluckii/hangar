package server

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// pacedBody yields one chunk per Read after a delay, so the relay sees a
// stream that takes measurable time instead of one instant blob.
type pacedBody struct {
	chunks [][]byte
	delay  time.Duration
}

func (b *pacedBody) Read(p []byte) (int, error) {
	if len(b.chunks) == 0 {
		return 0, io.EOF
	}
	if b.delay > 0 {
		time.Sleep(b.delay)
	}
	n := copy(p, b.chunks[0])
	b.chunks = b.chunks[1:]
	return n, nil
}

func (b *pacedBody) Close() error { return nil }

func sseLine(payload string) []byte {
	return []byte("data: " + payload + "\n\n")
}

// A streamed chat reply with two tools (one repeated index) records the
// tool-call count, the deduped names and a streaming-quality curve on the
// usage event.
func TestRelayStreamTracking(t *testing.T) {
	chunks := [][]byte{
		sseLine(`{"choices":[{"delta":{"content":"Hello"}}]}`),
		sseLine(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{\"pa"}}]}}]}`),
		sseLine(`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"grep","arguments":"{}"}}]}}]}`),
		sseLine(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"x\"}"}}]}}]}`),
		// The same tool again at a new index: a second real read call.
		sseLine(`{"choices":[{"delta":{"tool_calls":[{"index":2,"function":{"name":"read","arguments":"{}"}}]}}]}`),
		sseLine(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`),
	}
	s, sink := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return &provider.Response{
			StatusCode:  200,
			ContentType: "text/event-stream",
			Body:        &pacedBody{chunks: chunks, delay: 30 * time.Millisecond},
		}, nil
	})

	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("events = %+v, want 1", events)
	}
	ev := events[0]
	if ev.ToolCalls != 3 {
		t.Errorf("tool calls = %d, want 3", ev.ToolCalls)
	}
	if len(ev.Tools) != 2 || ev.Tools[0].Name != "read" || ev.Tools[0].Calls != 2 ||
		ev.Tools[1].Name != "grep" || ev.Tools[1].Calls != 1 {
		t.Errorf("tools = %+v, want read=2 grep=1 (repeated same tool at a new index counts)", ev.Tools)
	}
	if ev.GapMaxMS < 20 || ev.Stalls != 0 {
		t.Errorf("stream quality = %+v, want a measurable gap and no stalls", ev)
	}
	if len(ev.Samples) != 1 {
		t.Errorf("stream samples = %+v, want the single cadence point", ev.Samples)
	} else if ev.Samples[0].OutTokens <= 0 {
		t.Errorf("sample has no tokens: %+v", ev.Samples[0])
	}
	if ev.Finish != "tool_calls" || ev.OutputTok != 5 {
		t.Errorf("finish/output = %q/%d", ev.Finish, ev.OutputTok)
	}
}

// A non-streamed reply counts tools from the completed document and reports
// no streaming quality.
func TestRelayNonStreamToolCounting(t *testing.T) {
	body := `{"id":"x","choices":[{"message":{"role":"assistant","tool_calls":[` +
		`{"function":{"name":"read","arguments":"{}"}},` +
		`{"function":{"name":"read","arguments":"{}"}}]}}],` +
		`"usage":{"prompt_tokens":8,"completion_tokens":3}}`
	s, sink := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return &provider.Response{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != 200 || w.Body.String() != body {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	ev := sink.Snapshot()[0]
	if ev.ToolCalls != 2 || len(ev.Tools) != 1 || ev.Tools[0].Name != "read" || ev.Tools[0].Calls != 2 {
		t.Errorf("tools = %+v (calls %d), want read=2", ev.Tools, ev.ToolCalls)
	}
	if ev.GapMaxMS != 0 || len(ev.Samples) != 0 {
		t.Errorf("non-stream quality = %+v", ev)
	}
	if ev.OutputTok != 3 {
		t.Errorf("output tokens = %d, want 3", ev.OutputTok)
	}
}
