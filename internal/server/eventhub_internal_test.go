package server

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/usage"
)

// hubTestQuery satisfies just the Subscribe half newEventHub uses.
type hubTestQuery struct{ usage.Query }

func (hubTestQuery) Subscribe(func(usage.Event)) func() { return func() {} }

// sseTestServer builds a server whose live feed is backed by a fake store
// tap, so the stream can be exercised without a database.
func sseTestServer(t *testing.T, capture *auditCapture) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	if capture != nil {
		logger = slog.New(capture)
	}
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	return New(Options{Config: mgr, UsageQuery: hubTestQuery{}, Logger: logger})
}

// readGap reads SSE lines until the data line of the named event arrives.
func readGap(t *testing.T, body *bufio.Reader, want string) string {
	t.Helper()
	inEvent := false
	for i := 0; i < 4000; i++ {
		line, err := body.ReadString('\n')
		if err != nil {
			t.Fatalf("reading SSE stream: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "event: "+want {
			inEvent = true
			continue
		}
		if inEvent && strings.HasPrefix(line, "data: ") {
			return strings.TrimPrefix(line, "data: ")
		}
	}
	t.Fatalf("never saw %q on the stream", want)
	return ""
}

func TestEventHubSeqAndReplay(t *testing.T) {
	h := newEventHub(hubTestQuery{})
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
	h := newEventHub(hubTestQuery{})
	for i := 0; i < eventHubRingSize+5; i++ {
		h.publish(usage.Event{})
	}
	for _, cursor := range []uint64{1, 5, 6, eventHubRingSize - 1, eventHubRingSize + 4} {
		got, complete := h.replay(cursor)
		first := max(cursor+1, 6)
		if complete != (cursor >= 5) || len(got) != int(eventHubRingSize+6-first) {
			t.Fatalf("replay(%d): complete=%t, count=%d", cursor, complete, len(got))
		}
		for i, ev := range got {
			if ev.Seq != first+uint64(i) {
				t.Fatalf("replay(%d)[%d] = %d", cursor, i, ev.Seq)
			}
		}
	}
}

// TestEventHubSlowConsumerDrops: a subscriber that never drains loses events
// (counted for the gap sentinel) and never blocks publish.
func TestEventHubSlowConsumerDrops(t *testing.T) {
	h := newEventHub(hubTestQuery{})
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

// TestEventHubSubscriberIDsAreUnique: every open feed gets its own numeric
// id, so a log line names exactly one connection, and the count tracks the
// map.
func TestEventHubSubscriberIDsAreUnique(t *testing.T) {
	h := newEventHub(hubTestQuery{})
	seen := map[int]bool{}
	unsubs := make([]func(), 0, 3)
	for i := 0; i < 3; i++ {
		sub, unsub := h.subscribe()
		if seen[sub.id] {
			t.Fatalf("duplicate subscriber id %d", sub.id)
		}
		seen[sub.id] = true
		unsubs = append(unsubs, unsub)
	}
	if got := h.subscriberCount(); got != 3 {
		t.Fatalf("count = %d, want 3", got)
	}
	unsubs[0]()
	if got := h.subscriberCount(); got != 2 {
		t.Fatalf("count after unsubscribe = %d, want 2", got)
	}
	// Double unsubscribe must not decrement twice.
	unsubs[0]()
	if got := h.subscriberCount(); got != 2 {
		t.Fatalf("count after double unsubscribe = %d, want 2", got)
	}
}

// TestEventsStreamReplayGap: a reconnect whose cursor predates the ring gets
// an explicit gap frame rather than a silently truncated replay, and the
// subscribe/close lines carry the connection's id.
func TestEventsStreamReplayGap(t *testing.T) {
	capture := &auditCapture{}
	srv := sseTestServer(t, capture)
	for i := 0; i < eventHubRingSize+5; i++ {
		srv.hub.publish(usage.Event{})
	}

	ts := httptest.NewServer(srv.handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/admin/events/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Last-Event-ID", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	body := bufio.NewReader(resp.Body)
	data := readGap(t, body, "gap")
	if !strings.Contains(data, `"reason":"replay_window_exceeded"`) {
		t.Fatalf("gap frame = %s", data)
	}

	capture.mu.Lock()
	var subscribed, closed bool
	for _, rec := range capture.records {
		switch rec.msg {
		case "sse_subscribe":
			subscribed = true
			if rec.attrs["subscriber_id"] == nil || rec.attrs["subscribers"] == nil {
				t.Errorf("sse_subscribe = %+v", rec.attrs)
			}
		case "sse_gap":
			if rec.attrs["reason"] != "replay_window_exceeded" {
				t.Errorf("sse_gap reason = %v", rec.attrs["reason"])
			}
		}
	}
	capture.mu.Unlock()
	if !subscribed {
		t.Error("no sse_subscribe line")
	}
	// The close line runs when the handler returns; cancelling the request
	// and draining close the connection.
	cancel()
	_, _ = body.ReadString('\n')
	for i := 0; i < 100; i++ {
		capture.mu.Lock()
		for _, rec := range capture.records {
			if rec.msg == "sse_close" {
				closed = true
			}
		}
		capture.mu.Unlock()
		if closed {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !closed {
		t.Error("no sse_close line")
	}
}

// Publish on the connected flush, before the handler can drain the queue.
// Relying on socket backpressure made this test scheduler-dependent.
type slowConsumer struct {
	*httptest.ResponseRecorder
	hub    *eventHub
	cancel context.CancelFunc
}

func (w *slowConsumer) Flush() {
	if !w.Flushed {
		for range eventHubBroadcastBuffer + 40 {
			w.hub.publish(usage.Event{Model: "m"})
		}
	} else {
		w.cancel()
	}
	w.ResponseRecorder.Flush()
}

func TestEventsStreamSlowConsumerGap(t *testing.T) {
	srv := sseTestServer(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w := &slowConsumer{httptest.NewRecorder(), srv.hub, cancel}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/admin/events/stream", nil)
	srv.handleAdminEventsStream(w, r)
	body := bufio.NewReader(w.Body)
	data := readGap(t, body, "gap")
	if !strings.Contains(data, `"reason":"slow_consumer"`) || !strings.Contains(data, `"dropped":40,`) {
		t.Fatalf("gap frame = %s", data)
	}
}
