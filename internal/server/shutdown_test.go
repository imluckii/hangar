package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// TestShutdownMarksInterrupted: a request whose context carries the drain
// cause records "interrupted / server_shutdown", never a client cancel,
// even though the provider returned context.Canceled.
func TestShutdownMarksInterrupted(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	s, sink := relayHarness(t, "codex", func(_ provider.Account, _ *provider.Request) (*provider.Response, error) {
		once.Do(func() { close(entered) })
		<-release
		return nil, context.Canceled
	})
	ctx, cancel := context.WithCancelCause(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(httptest.NewRecorder(), req)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider was never invoked")
	}
	cancel(errServerShutdown)
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not return after the drain")
	}

	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want one", len(events))
	}
	ev := events[0]
	if ev.Outcome != string(usage.OutcomeInterrupted) || ev.ErrorCode != usage.CodeServerShutdown {
		t.Fatalf("drain event outcome=%q code=%q, want interrupted/server_shutdown", ev.Outcome, ev.ErrorCode)
	}
}

// TestShutdownCloseSSEIdempotent: the drain hook can run twice (OnShutdown
// plus Run) without panicking or closing twice.
func TestShutdownCloseSSEIdempotent(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	s.closeSSESubscribers()
	s.closeSSESubscribers() // sync.Once must absorb the repeat
	select {
	case <-s.sseDone:
	default:
		t.Fatal("sseDone was not closed")
	}
}

// TestShutdownBudgetConstant pins the E4 drain window.
func TestShutdownBudgetConstant(t *testing.T) {
	if shutdownDrainBudget != 5*time.Second {
		t.Fatalf("shutdownDrainBudget = %v, want 5s", shutdownDrainBudget)
	}
}
