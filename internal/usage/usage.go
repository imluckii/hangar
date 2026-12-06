// Package usage records per-request usage events: one row per served
// request in SQLite (WAL) plus an in-memory sink for tests and early live
// feeds. Aggregation queries feed the admin usage endpoint and dashboards.
package usage

import (
	"sync"
	"time"
)

// Event is one served request.
//
// v7 adds stable identity and outcome evidence. RequestID is the
// server-minted correlation id; EventID is the identity the live feed, the
// SSE cursor and the database agree on (the same request id for v7 rows,
// "db_<rowid>" for legacy rows). FirstTokenMS/GenerationMS are verified relay
// measurements and nil when the reply was not a supported SSE dialect.
// AttemptCount is the number of real pool executions and nil for rows that
// never reached the pool (and for WebSocket connections).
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
	// TTFTMS is the deprecated pre-v7 measurement. Nothing writes it any
	// more; compatibility reads alias FirstTokenMS into it.
	TTFTMS    int64 `json:"ttft_ms"`
	InputTok  int64 `json:"input_tokens"`
	OutputTok int64 `json:"output_tokens"`
	TotalTok  int64 `json:"total_tokens"`
	CachedTok int64 `json:"cached_tokens"`
	// Deep capture (v2 schema): the rest of what the relay sees.
	ReasoningTok  int64  `json:"reasoning_tokens,omitempty"`
	CacheWriteTok int64  `json:"cache_write_tokens,omitempty"`
	Finish        string `json:"finish,omitempty"` // stop|length|tool_calls|...
	// BytesIn/BytesOut are legacy read-only fields: v7 records no raw byte
	// counts in usage rows (the relay logs them separately).
	BytesIn  int64 `json:"bytes_in,omitempty"`
	BytesOut int64 `json:"bytes_out,omitempty"`
	// Attempts is the deprecated pre-v7 attempt count. v7 rows carry
	// AttemptCount instead and compatibility reads alias it here.
	Attempts int `json:"attempts,omitempty"`
	// Session and UserAgent are legacy read-only fields. v7 scrubs them on
	// migration and never records new values: neither is content-free.
	Session   string `json:"session,omitempty"` // affinity/session key
	UserAgent string `json:"user_agent,omitempty"`
	Effort    string `json:"effort,omitempty"`     // requested reasoning effort
	ErrorKind string `json:"error_kind,omitempty"` // transient|quota|auth|client|unknown
	// Error is bounded fixed text (see ErrorMessage) or empty. Raw upstream
	// error strings are never stored.
	Error string `json:"error,omitempty"`

	// v7 identity and outcome evidence.
	RequestID string `json:"request_id,omitempty"`
	EventID   string `json:"event_id,omitempty"`
	// AttemptCount, FirstTokenMS and GenerationMS are explicitly nullable:
	// null means "not measured", not zero.
	AttemptCount *int   `json:"attempt_count"`
	FirstTokenMS *int64 `json:"first_token_ms"`
	GenerationMS *int64 `json:"generation_ms"`
	UsageState   string `json:"usage_state,omitempty"` // reported|unknown|not_applicable
	Outcome      string `json:"outcome,omitempty"`     // ok|error|cancelled|rejected|interrupted
	ErrorCode    string `json:"error_code,omitempty"`

	// Streaming quality (v6): gaps between token-bearing observations,
	// stall count and median throughput. All zero for non-streamed replies.
	GapP50MS int64   `json:"gap_p50_ms,omitempty"`
	GapMaxMS int64   `json:"gap_max_ms,omitempty"`
	Stalls   int     `json:"stalls,omitempty"`
	TPSP50   float64 `json:"tps_p50,omitempty"`

	// Tool calls (v6): total calls and deduped names. Arguments and any
	// other content are never captured. Samples is the legacy raw streaming
	// curve: v7 no longer persists it, and the field stays only so old
	// callers keep compiling.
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
