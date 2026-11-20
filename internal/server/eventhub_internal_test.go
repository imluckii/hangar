package server

import (
	"testing"

	"github.com/imluckii/hangar/internal/usage"
)

// hubTestQuery satisfies just the Subscribe half newEventHub uses.
type hubTestQuery struct{ usage.Query }

func (hubTestQuery) Subscribe(func(usage.Event)) func() { return func() {} }

func TestEventHubSeqAndReplay(t *testing.T) {
	h := newEventHub(hubTestQuery{}, nil)
	for i := 0; i < 3; i++ {
		h.publish(usage.Event{Model: "m"})
	}
	events, complete := h.replay(1)
	if !complete {
		t.Fatal("replay(1) reported an incomplete ring")
	}
	if len(events) != 2 || events[0].Seq != 2 || events[1].Seq != 3 {
		t.Fatalf("replay(1) = %+v, want seq 2,3", events)
	}
	if events2, complete2 := h.replay(3); !complete2 || len(events2) != 0 {
		t.Fatalf("replay(3) = %+v complete=%v, want empty", events2, complete2)
	}
}

// TestEventHubRingReportsIncompleteGap: an event older than the ring cannot
// be replayed, and the stream must say so with a gap sentinel instead of
// silently starting mid-sequence.
func TestEventHubRingReportsIncompleteGap(t *testing.T) {
	h := newEventHub(hubTestQuery{}, nil)
	for i := 0; i < eventHubRingSize+5; i++ {
		h.publish(usage.Event{})
	}
	if _, complete := h.replay(1); complete {
		t.Fatal("replay past the ring reported complete coverage")
	}
}

// TestEventHubSlowConsumerDrops: a subscriber that never drains loses events
// (counted for the gap sentinel) and never blocks publish.
func TestEventHubSlowConsumerDrops(t *testing.T) {
	h := newEventHub(hubTestQuery{}, nil)
	sub, unsub := h.subscribe()
	defer unsub()
	total := eventHubBroadcastBuffer + 10
	for i := 0; i < total; i++ {
		h.publish(usage.Event{})
	}
	if got := sub.dropped.Load(); got != 10 {
		t.Fatalf("dropped = %d, want 10", got)
	}
	if got := len(sub.ch); got != eventHubBroadcastBuffer {
		t.Fatalf("buffered = %d, want %d", got, eventHubBroadcastBuffer)
	}
	if h.seq.Load() != uint64(total) {
		t.Fatalf("seq = %d, want %d", h.seq.Load(), total)
	}
}
