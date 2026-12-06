package usage

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A stream with one stall and one burst produces the gap percentiles, stall
// count and median throughput the tracking panel reports.
func TestStreamQualityGapsStallsAndThroughput(t *testing.T) {
	var q StreamQuality
	q.Observe(0, 10)
	q.Observe(500*time.Millisecond, 20)
	q.Observe(600*time.Millisecond, 30) // inside the sample cadence
	q.Observe(1100*time.Millisecond, 40)
	q.Observe(4100*time.Millisecond, 50) // 3s gap: a stall

	res := q.Result()
	if res.GapP50MS != 500 || res.GapMaxMS != 3000 {
		t.Errorf("gap p50/max = %d/%d, want 500/3000", res.GapP50MS, res.GapMaxMS)
	}
	if res.Stalls != 1 {
		t.Errorf("stalls = %d, want 1", res.Stalls)
	}
	if res.TPSP50 != 9.76 {
		t.Errorf("tps p50 = %v, want 9.76 (40 tokens over the 4.1s observed span)", res.TPSP50)
	}
	samples := q.Samples()
	want := []StreamSample{{0, 10}, {600, 30}, {1100, 40}, {4100, 50}}
	if len(samples) != len(want) {
		t.Fatalf("samples = %+v, want %+v", samples, want)
	}
	for i := range want {
		if samples[i] != want[i] {
			t.Errorf("sample %d = %+v, want %+v", i, samples[i], want[i])
		}
	}
	if got := q.Result().SampleCount; got != 4 {
		t.Errorf("sample count = %d, want 4", got)
	}
}

// A stream with fewer than two token-bearing observations has no gap and no
// throughput: a single point is not a rate.
func TestStreamQualitySingleObservation(t *testing.T) {
	var q StreamQuality
	q.Observe(0, 0) // no tokens yet: ignored
	q.Observe(250*time.Millisecond, 7)
	res := q.Result()
	if res.GapP50MS != 0 || res.GapMaxMS != 0 || res.Stalls != 0 || res.TPSP50 != 0 {
		t.Errorf("single observation = %+v, want zeroes", res)
	}
	if len(q.Samples()) != 1 {
		t.Errorf("samples = %+v, want one point", q.Samples())
	}
}

// A repeated or lower cumulative count is not progress and must not create a
// gap sample.
func TestStreamQualityIgnoresRepeats(t *testing.T) {
	var q StreamQuality
	q.Observe(0, 10)
	q.Observe(time.Second, 10)
	q.Observe(2*time.Second, 5)
	res := q.Result()
	if res.GapMaxMS != 0 {
		t.Errorf("repeat counted as progress: %+v", res)
	}
}

// Multi-tool streaming: a repeated index is one call, the same name at a new
// index is a new call, and a name that only appears on a later delta still
// attaches to its call.
func TestToolCounterStreamDeltas(t *testing.T) {
	var c ToolCounter
	c.Observe([]ToolDelta{{Index: 0, Name: "read"}, {Index: 1, Name: "grep"}})
	c.Observe([]ToolDelta{{Index: 0}}) // argument delta: same call
	c.Observe([]ToolDelta{{Index: 2, Name: "read"}})
	calls, uses := c.Result()
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	if len(uses) != 2 || uses[0].Name != "read" || uses[0].Calls != 2 ||
		uses[1].Name != "grep" || uses[1].Calls != 1 {
		t.Errorf("uses = %+v, want read=2 grep=1", uses)
	}
}

func TestToolCounterNameCap(t *testing.T) {
	var c ToolCounter
	for i := 0; i < ToolNameCap+8; i++ {
		c.Observe([]ToolDelta{{Index: i, Name: strings.Repeat("t", 1) + string(rune('a'+i%26)) + string(rune('a'+i/26))}})
	}
	calls, uses := c.Result()
	if calls != ToolNameCap+8 {
		t.Errorf("calls = %d, want %d", calls, ToolNameCap+8)
	}
	if len(uses) != ToolNameCap {
		t.Errorf("distinct names = %d, want %d", len(uses), ToolNameCap)
	}
}

// ParseStreamDelta understands the three client faces and returns only sizes
// and tool names, never content.
func TestParseStreamDelta(t *testing.T) {
	cases := []struct {
		name  string
		line  string
		chars int
		tools []ToolDelta
	}{
		{
			name:  "chat content",
			line:  `{"choices":[{"delta":{"content":"héllo"}}]}`,
			chars: 5,
		},
		{
			name:  "chat reasoning",
			line:  `{"choices":[{"delta":{"reasoning_content":"ab"}}]}`,
			chars: 2,
		},
		{
			name:  "chat tool delta",
			line:  `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{\"p"}}]}}]}`,
			chars: 3,
			tools: []ToolDelta{{Index: 0, Name: "read"}},
		},
		{
			name:  "anthropic tool start",
			line:  `{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","name":"Bash"}}`,
			tools: []ToolDelta{{Index: 3, Name: "Bash"}},
		},
		{
			name:  "anthropic text delta",
			line:  `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"abc"}}`,
			chars: 3,
		},
		{
			name:  "responses text delta",
			line:  `{"type":"response.output_text.delta","delta":"abcd"}`,
			chars: 4,
		},
		{
			name:  "responses function item",
			line:  `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","name":"shell"}}`,
			tools: []ToolDelta{{Index: 2, Name: "shell"}},
		},
		{name: "not json", line: `[DONE]`},
	}
	for _, tc := range cases {
		got := ParseStreamDelta([]byte(tc.line))
		if got.Chars != tc.chars {
			t.Errorf("%s: chars = %d, want %d", tc.name, got.Chars, tc.chars)
		}
		if len(got.Tools) != len(tc.tools) {
			t.Errorf("%s: tools = %+v, want %+v", tc.name, got.Tools, tc.tools)
			continue
		}
		for i := range tc.tools {
			if got.Tools[i] != tc.tools[i] {
				t.Errorf("%s: tool %d = %+v, want %+v", tc.name, i, got.Tools[i], tc.tools[i])
			}
		}
	}
}

// Non-streamed replies count tool calls the same way, across the chat,
// Anthropic and responses shapes; arguments never reach the result.
func TestParseToolUsesNonStream(t *testing.T) {
	chat := `{"choices":[{"message":{"tool_calls":[
		{"function":{"name":"read","arguments":"{\"path\":\"secret.txt\"}"}},
		{"function":{"name":"read","arguments":"{}"}},
		{"function":{"name":"grep","arguments":"{}"}}]}}]}`
	calls, uses := ParseToolUses([]byte(chat))
	if calls != 3 || len(uses) != 2 || uses[0].Name != "read" || uses[0].Calls != 2 || uses[1].Name != "grep" {
		t.Errorf("chat: calls=%d uses=%+v", calls, uses)
	}
	raw, _ := json.Marshal(ToolNames(uses))
	if strings.Contains(string(raw), "secret") {
		t.Errorf("arguments leaked into tool names: %s", raw)
	}

	anthropic := `{"type":"message","content":[{"type":"text","text":"x"},{"type":"tool_use","name":"Bash","input":{"cmd":"rm"}}]}`
	if calls, uses := ParseToolUses([]byte(anthropic)); calls != 1 || len(uses) != 1 || uses[0].Name != "Bash" {
		t.Errorf("anthropic: calls=%d uses=%+v", calls, uses)
	}

	responses := `{"output":[{"type":"function_call","name":"shell"},{"type":"message"},{"type":"function_call","name":"shell"}]}`
	if calls, uses := ParseToolUses([]byte(responses)); calls != 2 || len(uses) != 1 || uses[0].Calls != 2 {
		t.Errorf("responses: calls=%d uses=%+v", calls, uses)
	}

	if calls, uses := ParseToolUses([]byte(`{"choices":[{"message":{"role":"assistant"}}]}`)); calls != 0 || uses != nil {
		t.Errorf("no tools: calls=%d uses=%+v", calls, uses)
	}
}

func TestApproximateOutputTokens(t *testing.T) {
	for chars, want := range map[int]int64{0: 0, 1: 1, 2: 1, 4: 1, 5: 2, 400: 100} {
		if got := ApproximateOutputTokens(chars); got != want {
			t.Errorf("ApproximateOutputTokens(%d) = %d, want %d", chars, got, want)
		}
	}
}

func TestDialectForFace(t *testing.T) {
	for face, want := range map[string]Dialect{
		"chat/completions": DialectChat,
		"chat":             DialectChat,
		"responses":        DialectResponses,
		"messages":         DialectAnthropic,
		"anthropic":        DialectAnthropic,
		"responses-ws":     DialectUnknown,
		"":                 DialectUnknown,
	} {
		if got := DialectForFace(face); got != want {
			t.Errorf("DialectForFace(%q) = %q, want %q", face, got, want)
		}
	}
}

// A split SSE line is timed at the write that completes it, and only after
// the bytes reached the client. Terminal evidence and generation duration come
// from the same stream.
func TestStreamMonitorFirstTokenAndTerminal(t *testing.T) {
	start := time.Unix(1000, 0)
	m := NewStreamMonitor(start, DialectChat)
	// A role-only frame does not qualify as generated content.
	m.ObserveWrite([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"), start.Add(50*time.Millisecond))
	// Payload split over two writes: the line completes on the second.
	m.ObserveWrite([]byte("data: {\"choices\":[{\"delta\":{\"cont"), start.Add(80*time.Millisecond))
	m.ObserveWrite([]byte("ent\":\"Hi\"}}]}\n\n"), start.Add(120*time.Millisecond))
	m.ObserveWrite([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"!\"},\"finish_reason\":null}]}\n\n"), start.Add(420*time.Millisecond))
	m.ObserveWrite([]byte("data: [DONE]\n\n"), start.Add(430*time.Millisecond))

	if !m.Observed() || !m.Terminal() {
		t.Fatalf("observed/terminal = %v/%v", m.Observed(), m.Terminal())
	}
	first := m.FirstTokenMS()
	if first == nil || *first != 120 {
		t.Errorf("first token = %v, want 120 (the write completing the split line)", first)
	}
	gen := m.GenerationMS()
	if gen == nil || *gen != 300 {
		t.Errorf("generation = %v, want 300", gen)
	}
	if m.UsageReported() {
		t.Errorf("usage reported without a usage object")
	}
}

// Pings, metadata and usage frames carry no content and never set a timing;
// a usage object with an explicit zero still counts as evidence.
func TestStreamMonitorNonContentFrames(t *testing.T) {
	start := time.Unix(1000, 0)
	m := NewStreamMonitor(start, DialectResponses)
	m.ObserveWrite([]byte("event: ping\ndata: {}\n\n"), start.Add(10*time.Millisecond))
	m.ObserveWrite([]byte("data: {\"type\":\"response.created\",\"response\":{}}\n\n"), start.Add(20*time.Millisecond))
	m.ObserveWrite([]byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n"), start.Add(30*time.Millisecond))
	if m.FirstTokenMS() != nil || m.GenerationMS() != nil {
		t.Errorf("non-content frames produced timings: %v/%v", m.FirstTokenMS(), m.GenerationMS())
	}
	if !m.Terminal() || !m.Observed() || !m.UsageReported() {
		t.Errorf("terminal/observed/usage = %v/%v/%v", m.Terminal(), m.Observed(), m.UsageReported())
	}
}

// An unrecognized dialect gets null timings even when the payload looks like a
// known grammar, and reports no terminal evidence.
func TestStreamMonitorUnknownDialect(t *testing.T) {
	start := time.Unix(1000, 0)
	m := NewStreamMonitor(start, DialectForFace("native-opaque"))
	m.ObserveWrite([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"), start.Add(time.Second))
	if m.FirstTokenMS() != nil || m.GenerationMS() != nil || m.Terminal() || m.Observed() {
		t.Errorf("unknown dialect = first %v gen %v terminal %v observed %v",
			m.FirstTokenMS(), m.GenerationMS(), m.Terminal(), m.Observed())
	}
}

// Partial usage on an abort still counts as reported evidence; malformed and
// non-numeric usage does not.
func TestUsageEvidencePresence(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"usage":{"input_tokens":0}}`, true},
		{`{"usage":{"prompt_tokens":3,"completion_tokens":0}}`, true},
		{`{"response":{"usage":{"output_tokens":1}}}`, true},
		{`{"usage":{"input_tokens":null}}`, false},
		{`{"usage":"n/a"}`, false},
		{`{"choices":[]}`, false},
	} {
		if got := UsageEvidence([]byte(tc.raw)); got != tc.want {
			t.Errorf("UsageEvidence(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestParseTerminalDialects(t *testing.T) {
	cases := []struct {
		dialect Dialect
		raw     string
		done    bool
		kind    TerminalKind
	}{
		{DialectChat, `{"choices":[{"finish_reason":"stop"}]}`, false, TerminalComplete},
		{DialectChat, ``, true, TerminalComplete},
		{DialectResponses, `{"type":"response.completed"}`, false, TerminalComplete},
		{DialectResponses, `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`, false, TerminalComplete},
		{DialectResponses, `{"type":"response.failed"}`, false, TerminalFailure},
		{DialectAnthropic, `{"type":"message_stop"}`, false, TerminalComplete},
		{DialectAnthropic, `{"type":"error","error":{"type":"overloaded_error"}}`, false, TerminalFailure},
		{DialectUnknown, `{"type":"response.completed"}`, false, TerminalNone},
		{DialectChat, `{"choices":[]}`, false, TerminalNone},
	}
	for _, tc := range cases {
		if got := ParseTerminal(tc.dialect, []byte(tc.raw), tc.done).Kind; got != tc.kind {
			t.Errorf("ParseTerminal(%s, %s) = %v, want %v", tc.dialect, tc.raw, got, tc.kind)
		}
	}
}
