// Package usage records per-request usage events. M0 ships the event shape
// and an in-memory sink so the engine can emit events from day one; M3
// persists them into SQLite and streams them to the panel's live feed.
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
	InputTok  int64     `json:"input_tokens"`
	OutputTok int64     `json:"output_tokens"`
	TotalTok  int64     `json:"total_tokens"`
	CachedTok int64     `json:"cached_tokens"`
	Error     string    `json:"error,omitempty"`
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
