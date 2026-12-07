package server

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// Live-feed fan-out.
//
// The usage store's Subscribe tap feeds one server-wide hub; every open
// /api/admin/events/stream connection gets its own buffered channel. That
// gives the feed three things the per-connection tap could not:
//
//   - a monotonic sequence number per event, emitted as the SSE `id:` and
//     used as the Last-Event-ID replay cursor (reconnect no longer loses
//     events);
//   - a small replay ring so a reconnecting client can be caught up without
//     re-reading the database;
//   - a drop counter per subscriber: a slow consumer loses events instead
//     of blocking request serving, and the stream says so explicitly with
//     a `gap` sentinel instead of silently skipping rows.

// liveEvent is one broadcast event plus its sequence number.
type liveEvent struct {
	Seq   uint64
	Event usage.Event
}

// eventWire is the SSE / recent payload: the stored event plus its
// completion timestamp. `time` is the request start (the DB column and the
// ordering key); `completed_at` is start + latency, so a log sorted by
// completion has a real clock value for every row without changing the
// store schema.
type eventWire struct {
	usage.Event
	CompletedAt time.Time `json:"completed_at"`
}

func wireEvent(e usage.Event) eventWire {
	return eventWire{
		Event:       e,
		CompletedAt: e.Time.Add(time.Duration(e.LatencyMS) * time.Millisecond),
	}
}

// eventHubBroadcastBuffer is the per-subscriber channel depth.
const eventHubBroadcastBuffer = 256

// eventHubRingSize bounds the replay ring (~a few minutes of busy traffic).
const eventHubRingSize = 512

// eventSub is one open feed connection's queue.
type eventSub struct {
	id      int
	ch      chan liveEvent
	dropped atomic.Int64
	// lastGapLogNS holds the unix-nano time of the last slow-consumer
	// sse_gap log, so a saturated subscriber cannot flood the journal.
	lastGapLogNS atomic.Int64
}

// eventHub owns the single store subscription and fans it out.
type eventHub struct {
	logger *slog.Logger
	seq    atomic.Uint64

	mu      sync.Mutex
	subs    map[int]*eventSub
	nextID  int
	ring    []liveEvent
	started bool
	cancel  func()
}

// newEventHub subscribes to the store tap. q must be non-nil.
func newEventHub(q usage.Query, logger *slog.Logger) *eventHub {
	h := &eventHub{
		logger: logger,
		subs:   make(map[int]*eventSub),
		ring:   make([]liveEvent, 0, eventHubRingSize),
	}
	h.cancel = q.Subscribe(h.publish)
	return h
}

// publish numbers and fans out one event. Sequence assignment, ring append
// and the nonblocking subscriber sends all happen under the same lock, so
// concurrent publishers can never deliver out of sequence order. It runs on
// the store's broadcast goroutine and must not block: a full subscriber is
// counted and skipped.
func (h *eventHub) publish(e usage.Event) {
	h.mu.Lock()
	seq := h.seq.Add(1)
	h.ring = append(h.ring, liveEvent{Seq: seq, Event: e})
	if len(h.ring) > eventHubRingSize {
		h.ring = append(h.ring[:0], h.ring[len(h.ring)-eventHubRingSize:]...)
	}
	for _, sub := range h.subs {
		select {
		case sub.ch <- liveEvent{Seq: seq, Event: e}:
		default:
			sub.dropped.Add(1)
		}
	}
	h.mu.Unlock()
}

// subscribe registers a new feed connection.
func (h *eventHub) subscribe() (*eventSub, func()) {
	sub := &eventSub{ch: make(chan liveEvent, eventHubBroadcastBuffer)}
	h.mu.Lock()
	id := h.nextID
	h.nextID++
	sub.id = id
	h.subs[id] = sub
	h.mu.Unlock()
	return sub, func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

// subscriberCount reports open feed connections (for the lifecycle logs).
func (h *eventHub) subscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// currentSeq is the latest sequence number the hub has assigned.
func (h *eventHub) currentSeq() uint64 { return h.seq.Load() }

// replay returns the buffered events after lastID, ascending, and reports
// whether the ring could still cover the requested gap.
func (h *eventHub) replay(lastID uint64) (events []liveEvent, complete bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.ring) == 0 {
		return nil, true
	}
	complete = lastID+1 >= h.ring[0].Seq
	for _, ev := range h.ring {
		if ev.Seq > lastID {
			events = append(events, ev)
		}
	}
	return events, complete
}

// close cancels the store subscription (server shutdown).
func (h *eventHub) close() {
	if h.cancel != nil {
		h.cancel()
	}
}

// closeSSESubscribers ends every open SSE loop and drops the store tap
// (callable more than once).
func (s *Server) closeSSESubscribers() {
	s.sseDoneOnce.Do(func() {
		close(s.sseDone)
		if s.hub != nil {
			s.hub.close()
		}
	})
}
