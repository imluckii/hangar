package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

// freeAddr reserves an ephemeral loopback port and releases it so Run can
// bind it. The window is tiny and only local tests use it.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// TestRunServesThenDrains: Run serves until ctx is cancelled, returns nil and
// stops accepting connections.
func TestRunServesThenDrains(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, addr) }()

	deadline := time.Now().Add(5 * time.Second)
	var ready bool
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatal("Run never started serving")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v, want nil on a clean drain", err)
		}
	case <-time.After(shutdownDrainBudget + 2*time.Second):
		t.Fatal("Run did not return within the drain budget")
	}

	resp, err := http.Get("http://" + addr + "/health")
	if err == nil {
		resp.Body.Close()
		t.Fatal("Run still accepting connections after shutdown")
	}
}

// TestRunListenError: a bind failure is reported instead of blocking.
func TestRunListenError(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	err := s.Run(context.Background(), "256.256.256.256:1")
	if err == nil {
		t.Fatal("Run with an invalid bind returned nil")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned a cancellation instead of the listen error: %v", err)
	}
}
