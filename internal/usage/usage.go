// Package usage records per-request usage events: one row per served
// request in SQLite (WAL) plus an in-memory sink for tests and early live
// feeds. Aggregation queries feed the admin usage endpoint and dashboards.
package usage

import (
	"sync"
	"time"
)

// Event is one served request.
type Event struct {
	Time      time.Time `json:"time"`
	AccountID string    `json:"account_id"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	KeyName   string    `json:"key_name,omitempty"`
	Face      string    `json:"face"` // chat/completions | responses | ...
	Stream    bool      `json:"stream"`
	Status    int       `json:"status"`
	LatencyMS int64     `json:"latency_ms"`
	TTFTMS    int64     `json:"ttft_ms"` // time to first byte streamed to the client
	InputTok  int64     `json:"input_tokens"`
	OutputTok int64     `json:"output_tokens"`
	TotalTok  int64     `json:"total_tokens"`
	CachedTok int64     `json:"cached_tokens"`
	// Deep capture (v2 schema): the rest of what the relay sees.
	ReasoningTok  int64  `json:"reasoning_tokens,omitempty"`
	CacheWriteTok int64  `json:"cache_write_tokens,omitempty"`
	Finish        string `json:"finish,omitempty"` // stop|length|tool_calls|...
	BytesIn       int64  `json:"bytes_in,omitempty"`
	BytesOut      int64  `json:"bytes_out,omitempty"`
	Attempts      int    `json:"attempts,omitempty"` // pool failover attempts (1 = clean)
	Session       string `json:"session,omitempty"`  // affinity/session key
	UserAgent     string `json:"user_agent,omitempty"`
	Effort        string `json:"effort,omitempty"` // requested reasoning effort
	ErrorKind     string `json:"error_kind,omitempty"` // transient|quota|auth|client|unknown
	Error         string `json:"error,omitempty"`

	// Streaming quality (v6): gaps between token-bearing observations,
	// stall count and median throughput. All zero for non-streamed replies.
	GapP50MS int64   `json:"gap_p50_ms,omitempty"`
	GapMaxMS int64   `json:"gap_max_ms,omitempty"`
	Stalls   int     `json:"stalls,omitempty"`
	TPSP50   float64 `json:"tps_p50,omitempty"`

	// Tool calls (v6): total calls and deduped names. Arguments and any
	// other content are never captured. Samples holds the raw streaming
	// curve for the stream_samples ring; it is not part of the event feed.
	ToolCalls int            `json:"tool_calls,omitempty"`
	Tools     []ToolUse      `json:"tools,omitempty"`
	Samples   []StreamSample `json:"-"`
}

// Sink receives events. Record must not block: implementations buffer.
type Sink interface {
	Record(Event)
}

// NoopSink discards events (used until M3 wires the store).
type NoopSink struct{}

func (NoopSink) Record(Event) {}

// MemorySink keeps the last N events in memory; useful for tests and for
// the panel's early live feed.
type MemorySink struct {
	mu     sync.Mutex
	events []Event
	max    int
}

// NewMemorySink builds a ring of capacity max.
func NewMemorySink(max int) *MemorySink {
	if max <= 0 {
		max = 1000
	}
	return &MemorySink{events: make([]Event, 0, max), max: max}
}

func (m *MemorySink) Record(e Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.events) == m.max {
		copy(m.events, m.events[1:])
		m.events[len(m.events)-1] = e
		return
	}
	m.events = append(m.events, e)
}

// Snapshot returns a copy of the buffered events.
func (m *MemorySink) Snapshot() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Event, len(m.events))
	copy(out, m.events)
	return out
}
