package usage

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Streaming quality + tool-call capture. Both are observed from the same SSE
// data lines the relay already sniffs for usage; nothing here keeps prompt or
// tool argument content, only sizes and tool names.

// Dialect identifies the client-face SSE protocol shape of a streamed reply.
// First-token, generation and terminal evidence are only recognized inside a
// known dialect: an opaque native protocol cannot be judged by another
// dialect's grammar.
type Dialect string

const (
	DialectUnknown   Dialect = ""
	DialectChat      Dialect = "chat"
	DialectResponses Dialect = "responses"
	DialectAnthropic Dialect = "anthropic"
)

// Known reports whether the dialect has a tracked SSE grammar.
func (d Dialect) Known() bool {
	switch d {
	case DialectChat, DialectResponses, DialectAnthropic:
		return true
	}
	return false
}

// DialectForFace maps a client face name to its SSE dialect. Unrecognized
// faces stay DialectUnknown and get null timings and no terminal inference.
func DialectForFace(face string) Dialect {
	switch face {
	case "chat/completions", "chat":
		return DialectChat
	case "responses":
		return DialectResponses
	case "messages", "anthropic":
		return DialectAnthropic
	}
	return DialectUnknown
}

// streamMonitorPendingCap bounds the partial SSE line a monitor carries
// between writes. A line longer than this is not a practical delta and is
// dropped rather than retained.
const streamMonitorPendingCap = 1 << 20

// StreamMonitor observes the bytes of one inference reply as the relay writes
// them to the client. It is the only place first-token timing, generation
// duration and terminal evidence are derived, so the proxy worker never
// parses SSE twice.
//
// ObserveWrite must be called after the bytes were written successfully: a
// measurement is committed only once its bytes reached the client, and a
// payload split across two writes is timed at the write that completes its
// line. Non-streamed bodies and unknown dialects simply never produce a
// measurement.
type StreamMonitor struct {
	start   time.Time
	dialect Dialect
	pending []byte

	firstMS   int64
	lastMS    int64
	emissions int

	observed       bool
	terminal       TerminalKind
	terminalReason string
	pendingReason  string
	usageReported  bool
}

// NewStreamMonitor starts observing one reply. start is the middleware entry
// instant (monotonic), the origin every elapsed measurement uses.
func NewStreamMonitor(start time.Time, dialect Dialect) *StreamMonitor {
	return &StreamMonitor{start: start, dialect: dialect}
}

// ObserveWrite folds the bytes of one successful client write into the
// monitor. at is the write completion instant; it must come from the same
// monotonic clock as start.
func (m *StreamMonitor) ObserveWrite(p []byte, at time.Time) {
	if len(p) == 0 {
		return
	}
	m.pending = append(m.pending, p...)
	if len(m.pending) > streamMonitorPendingCap {
		m.pending = nil
		return
	}
	for {
		i := bytes.IndexByte(m.pending, '\n')
		if i < 0 {
			return
		}
		line := m.pending[:i]
		m.pending = m.pending[i+1:]
		m.observeLine(line, at)
	}
}

// observeLine handles one complete SSE line.
func (m *StreamMonitor) observeLine(line []byte, at time.Time) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 {
		return
	}
	done := bytes.Equal(payload, []byte("[DONE]"))
	known := m.dialect.Known()
	if known && !done && payload[0] == '{' {
		if recognizedDataEvent(m.dialect, payload) {
			m.observed = true
		}
		if reason := ParseFinish(payload); reason != "" {
			m.pendingReason = NormalizeFinishReason(reason)
		}
		if ev := ParseTerminal(m.dialect, payload, false); ev.Kind != TerminalNone {
			m.terminal = ev.Kind
			if ev.Reason != "" {
				m.terminalReason = ev.Reason
			} else {
				m.terminalReason = m.pendingReason
			}
		}
		if !m.usageReported && UsageEvidence(payload) {
			m.usageReported = true
		}
	} else if known && done {
		ev := ParseTerminal(m.dialect, nil, true)
		if ev.Kind != TerminalNone {
			m.terminal = ev.Kind
			m.terminalReason = m.pendingReason
		}
		m.observed = true
	}
	if delta := ParseStreamDelta(payload); known && delta.Chars > 0 {
		ms := at.Sub(m.start).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		if m.emissions == 0 {
			m.firstMS = ms
		}
		m.lastMS = ms
		m.emissions++
	}
}

// recognizedDataEvent reports whether an SSE data payload looks like a frame
// of its dialect rather than a keep-alive or foreign object.
func recognizedDataEvent(d Dialect, payload []byte) bool {
	switch d {
	case DialectChat:
		return bytes.Contains(payload, []byte(`"choices"`)) ||
			bytes.Contains(payload, []byte(`"object"`)) ||
			bytes.Contains(payload, []byte(`"usage"`)) ||
			bytes.Contains(payload, []byte(`"error"`))
	case DialectResponses:
		return bytes.Contains(payload, []byte(`"type"`)) ||
			bytes.Contains(payload, []byte(`"response"`))
	case DialectAnthropic:
		return bytes.Contains(payload, []byte(`"type"`))
	}
	return false
}

// Dialect returns the grammar the monitor was created for.
func (m *StreamMonitor) Dialect() Dialect { return m.dialect }

// Observed reports at least one recognized dialect data event.
func (m *StreamMonitor) Observed() bool { return m.observed }

// Terminal reports protocol completion evidence.
func (m *StreamMonitor) Terminal() bool { return m.terminal == TerminalComplete }

// TerminalFailed reports an explicit provider failure frame.
func (m *StreamMonitor) TerminalFailed() bool { return m.terminal == TerminalFailure }

// TerminalReason returns the bounded terminal reason, empty when none.
func (m *StreamMonitor) TerminalReason() string { return m.terminalReason }

// UsageReported reports a recognized usage object with numeric token
// evidence, an explicit zero included.
func (m *StreamMonitor) UsageReported() bool { return m.usageReported }

// FirstTokenMS returns the verified first-token elapsed time, nil when no
// qualifying generated-content emission was observed. A measured zero is a
// real observation.
func (m *StreamMonitor) FirstTokenMS() *int64 {
	if m.emissions == 0 {
		return nil
	}
	ms := m.firstMS
	return &ms
}

// GenerationMS returns the elapsed time between the first and last qualifying
// emissions. It requires at least two emissions and may be zero.
func (m *StreamMonitor) GenerationMS() *int64 {
	if m.emissions < 2 {
		return nil
	}
	ms := m.lastMS - m.firstMS
	if ms < 0 {
		ms = 0
	}
	return &ms
}

const (
	// StreamSampleInterval is the raw ring cadence: at most one persisted
	// (t_ms, out_tokens) point per this interval, so a long stream is a
	// readable curve instead of one row per delta.
	StreamSampleInterval = 500 * time.Millisecond
	// StreamStallMS is the gap that counts as a stall between token-bearing
	// observations.
	StreamStallMS = 2000
	// streamSampleCap bounds one request's raw points (~5 minutes at the
	// 500ms cadence); the last observation is always represented.
	streamSampleCap = 600
	// ToolNameCap bounds the distinct tool names stored per request.
	ToolNameCap = 32
	// toolNameLen bounds one stored tool name.
	toolNameLen = 128
)

// StreamSample is one raw point of a streamed response: milliseconds since
// the request started and the cumulative output tokens observed so far.
type StreamSample struct {
	TMS       int64 `json:"t_ms"`
	OutTokens int64 `json:"out_tokens"`
}

// StreamResult is the per-request streaming quality summary.
type StreamResult struct {
	GapP50MS    int64   `json:"gap_p50_ms"`
	GapMaxMS    int64   `json:"gap_max_ms"`
	Stalls      int     `json:"stalls"`
	TPSP50      float64 `json:"tps_p50"`
	SampleCount int     `json:"sample_count"`
}

// StreamQuality accumulates token-bearing observations while a response
// streams. It tracks every observation for gap/throughput percentiles and
// separately keeps raw points at StreamSampleInterval for the ring table.
type StreamQuality struct {
	lastTokenMS int64
	lastTokens  int64
	hasToken    bool

	lastSampleMS int64
	hasSample    bool
	samples      []StreamSample

	gaps []int64

	// Throughput is measured over the whole observed span, not per chunk:
	// per-chunk rates explode when the upstream delivers a burst between two
	// observations, which hijacked the old median on short streams.
	hasRate      bool
	firstTokenMS int64
	firstTokens  int64
}

// Observe records that the stream has produced tokens cumulative output
// tokens by elapsed. A repeated or lower cumulative count is ignored: those
// lines are not token-bearing progress.
func (q *StreamQuality) Observe(elapsed time.Duration, tokens int64) {
	ms := elapsed.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	if q.hasToken {
		if tokens <= q.lastTokens {
			return
		}
		gap := ms - q.lastTokenMS
		if gap < 0 {
			gap = 0
		}
		q.gaps = append(q.gaps, gap)
		if gap > 0 {
			q.hasRate = true
		}
	} else if tokens <= 0 {
		return
	}
	if !q.hasToken {
		q.firstTokenMS = ms
		q.firstTokens = tokens
	}
	q.hasToken = true
	q.lastTokenMS = ms
	q.lastTokens = tokens

	if !q.hasSample || ms-q.lastSampleMS >= StreamSampleInterval.Milliseconds() {
		if len(q.samples) < streamSampleCap {
			q.samples = append(q.samples, StreamSample{TMS: ms, OutTokens: tokens})
		}
		q.lastSampleMS = ms
		q.hasSample = true
		return
	}
	// Inside the cadence: move the trailing point forward so the raw curve
	// ends at the latest observation without adding a row.
	if n := len(q.samples); n > 0 {
		q.samples[n-1] = StreamSample{TMS: ms, OutTokens: tokens}
	}
}

// finalize makes sure the last observation has a raw point, even when it
// arrived inside the last sample interval.
func (q *StreamQuality) finalize() {
	if !q.hasToken {
		return
	}
	if len(q.samples) == 0 {
		q.samples = append(q.samples, StreamSample{TMS: q.lastTokenMS, OutTokens: q.lastTokens})
		q.lastSampleMS = q.lastTokenMS
		return
	}
	last := &q.samples[len(q.samples)-1]
	if last.TMS == q.lastSampleMS && q.lastSampleMS == q.lastTokenMS {
		last.OutTokens = q.lastTokens
		return
	}
	if last.TMS == q.lastTokenMS {
		last.OutTokens = q.lastTokens
		return
	}
	if len(q.samples) < streamSampleCap {
		q.samples = append(q.samples, StreamSample{TMS: q.lastTokenMS, OutTokens: q.lastTokens})
		return
	}
	last.TMS, last.OutTokens = q.lastTokenMS, q.lastTokens
}

// Samples returns a copy of the raw points, oldest first.
func (q *StreamQuality) Samples() []StreamSample {
	q.finalize()
	out := make([]StreamSample, len(q.samples))
	copy(out, q.samples)
	return out
}

// Result computes the per-request quality summary. With fewer than two
// token-bearing observations every derived field stays zero: a single point
// has no gap and no throughput.
func (q *StreamQuality) Result() StreamResult {
	q.finalize()
	res := StreamResult{SampleCount: len(q.samples)}
	if len(q.gaps) > 0 {
		sorted := append([]int64(nil), q.gaps...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		res.GapP50MS = sorted[len(sorted)/2]
		res.GapMaxMS = sorted[len(sorted)-1]
		for _, g := range q.gaps {
			if g > StreamStallMS {
				res.Stalls++
			}
		}
	}
	if q.hasRate {
		spanMS := q.lastTokenMS - q.firstTokenMS
		if spanMS > 0 {
			res.TPSP50 = round2(float64(q.lastTokens-q.firstTokens) / (float64(spanMS) / 1000))
		}
	}
	return res
}

// ToolUse is one tool called by a response: the name and how many calls the
// model made to it. Arguments and any other content are never captured.
type ToolUse struct {
	Name  string `json:"name"`
	Calls int    `json:"calls,omitempty"`
}

// ToolDelta is one tool-call increment observed in a stream.
type ToolDelta struct {
	Index int
	Name  string
}

// ToolCounter counts distinct tool-call indices in one streamed response and
// remembers the name of the first delta that carries one. A repeated index is
// one call; the same name at two indices is two calls.
type ToolCounter struct {
	names map[int]string
	seen  map[int]bool
}

// Observe folds one SSE data line's tool deltas into the counter.
func (t *ToolCounter) Observe(deltas []ToolDelta) {
	if len(deltas) == 0 {
		return
	}
	if t.names == nil {
		t.names = make(map[int]string, len(deltas))
		t.seen = make(map[int]bool, len(deltas))
	}
	for _, d := range deltas {
		if t.seen[d.Index] {
			if d.Name != "" && t.names[d.Index] == "" {
				t.names[d.Index] = d.Name
			}
			continue
		}
		t.seen[d.Index] = true
		t.names[d.Index] = d.Name
	}
}

// Result returns the total call count (distinct indices, including indices
// that never reported a name) and the deduped named uses, capped at
// ToolNameCap distinct names in first-seen index order.
func (t *ToolCounter) Result() (int, []ToolUse) {
	calls := len(t.seen)
	if calls == 0 {
		return 0, nil
	}
	indices := make([]int, 0, len(t.seen))
	for i := range t.seen {
		indices = append(indices, i)
	}
	sort.Ints(indices)

	order := make([]string, 0, len(indices))
	counts := make(map[string]int, len(indices))
	for _, i := range indices {
		name := cleanToolName(t.names[i])
		if name == "" {
			continue
		}
		if _, ok := counts[name]; !ok {
			if len(order) >= ToolNameCap {
				continue
			}
			order = append(order, name)
		}
		counts[name]++
	}
	uses := make([]ToolUse, 0, len(order))
	for _, name := range order {
		uses = append(uses, ToolUse{Name: name, Calls: counts[name]})
	}
	return calls, uses
}

// cleanToolName trims and bounds a model-supplied tool name. Names are the
// only tool-call content ever persisted.
func cleanToolName(name string) string {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > toolNameLen {
		name = string([]rune(name)[:toolNameLen])
	}
	return name
}

// StreamDelta is what one client-face SSE data line contributes to streaming
// quality: generated characters and any tool-call increments.
type StreamDelta struct {
	Chars int
	Tools []ToolDelta
}

// ParseStreamDelta pulls the progress fields out of one SSE data payload
// without retaining any of the content. It understands the chat/completions
// delta shape, the Anthropic content_block_* shape, and the responses
// output_text/reasoning delta shape.
func ParseStreamDelta(raw []byte) StreamDelta {
	if len(raw) == 0 || raw[0] != '{' {
		return StreamDelta{}
	}
	var doc struct {
		Type         string          `json:"type"`
		Delta        json.RawMessage `json:"delta"`
		ContentBlock *struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"content_block"`
		Item *struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"item"`
		OutputIndex *int `json:"output_index"`
		Index       *int `json:"index"`
		Choices     []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				ToolCalls        []struct {
					Index    *int `json:"index"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return StreamDelta{}
	}
	index := 0
	if doc.Index != nil {
		index = *doc.Index
	}
	if doc.OutputIndex != nil {
		index = *doc.OutputIndex
	}
	// Anthropic content_block_start is where a tool_use block announces its
	// name; the block's later argument deltas carry no name.
	if doc.Type == "content_block_start" {
		if doc.ContentBlock != nil && doc.ContentBlock.Type == "tool_use" {
			return StreamDelta{Tools: []ToolDelta{{Index: index, Name: doc.ContentBlock.Name}}}
		}
		return StreamDelta{}
	}
	// The responses face announces a tool call when its output item starts.
	if doc.Type == "response.output_item.added" && doc.Item != nil {
		switch doc.Item.Type {
		case "function_call", "custom_tool_call", "tool_use":
			return StreamDelta{Tools: []ToolDelta{{Index: index, Name: doc.Item.Name}}}
		}
		return StreamDelta{}
	}
	var out StreamDelta
	for _, c := range doc.Choices {
		out.Chars += utf8.RuneCountInString(c.Delta.Content)
		out.Chars += utf8.RuneCountInString(c.Delta.ReasoningContent)
		out.Chars += utf8.RuneCountInString(c.Delta.Reasoning)
		for _, tc := range c.Delta.ToolCalls {
			i := index
			if tc.Index != nil {
				i = *tc.Index
			}
			out.Chars += utf8.RuneCountInString(tc.Function.Arguments)
			out.Tools = append(out.Tools, ToolDelta{Index: i, Name: tc.Function.Name})
		}
	}
	if len(doc.Choices) > 0 {
		return out
	}
	if len(doc.Delta) == 0 {
		return out
	}
	switch doc.Delta[0] {
	case '"': // responses output_text.delta / reasoning delta
		var s string
		if json.Unmarshal(doc.Delta, &s) == nil {
			out.Chars += utf8.RuneCountInString(s)
		}
	case '{': // anthropic content_block_delta
		var obj struct {
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
		}
		if json.Unmarshal(doc.Delta, &obj) == nil {
			out.Chars += utf8.RuneCountInString(obj.Text)
			out.Chars += utf8.RuneCountInString(obj.Thinking)
			out.Chars += utf8.RuneCountInString(obj.PartialJSON)
		}
	}
	return out
}

// ApproximateOutputTokens estimates output tokens from generated characters.
// The four-characters-per-token rule is deliberately rough: the exact total
// still lands in requests.output_tokens from the response's usage object, and
// the estimate only drives intra-stream gap/throughput sampling.
func ApproximateOutputTokens(chars int) int64 {
	if chars <= 0 {
		return 0
	}
	t := int64((chars + 3) / 4)
	if t < 1 {
		t = 1
	}
	return t
}

// ParseToolUses counts tool calls in a complete (non-streamed) client-face
// JSON document: chat completions choices[].message.tool_calls, Anthropic
// content[].type=="tool_use" blocks, and responses output[] function calls.
// It returns the total call count and the named, deduped uses. Arguments are
// never read beyond the name field.
func ParseToolUses(raw []byte) (int, []ToolUse) {
	if len(raw) == 0 || (!bytes.Contains(raw, []byte("tool")) && !bytes.Contains(raw, []byte("function"))) {
		return 0, nil
	}
	var doc struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Content []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"content"`
		Output []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, nil
	}
	var (
		total int
		order []string
	)
	counts := make(map[string]int)
	add := func(name string) {
		total++
		name = cleanToolName(name)
		if name == "" {
			return
		}
		if _, ok := counts[name]; !ok {
			if len(order) >= ToolNameCap {
				return
			}
			order = append(order, name)
		}
		counts[name]++
	}
	for _, c := range doc.Choices {
		for _, tc := range c.Message.ToolCalls {
			add(tc.Function.Name)
		}
	}
	for _, b := range doc.Content {
		if b.Type == "tool_use" {
			add(b.Name)
		}
	}
	for _, o := range doc.Output {
		if o.Type == "function_call" || o.Type == "tool_use" {
			add(o.Name)
		}
	}
	if total == 0 {
		return 0, nil
	}
	uses := make([]ToolUse, 0, len(order))
	for _, name := range order {
		uses = append(uses, ToolUse{Name: name, Calls: counts[name]})
	}
	return total, uses
}

// ToolNames returns the deduped names of uses, in order.
func ToolNames(uses []ToolUse) []string {
	out := make([]string, 0, len(uses))
	for _, u := range uses {
		out = append(out, u.Name)
	}
	return out
}
