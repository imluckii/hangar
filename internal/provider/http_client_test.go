package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNewTransportCarriesUpstreamDeadlines(t *testing.T) {
	tr := NewTransport()
	if tr.TLSHandshakeTimeout != 10*time.Second {
		t.Errorf("TLS handshake timeout = %v", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout != 300*time.Second {
		t.Errorf("response header timeout = %v", tr.ResponseHeaderTimeout)
	}
	if tr.IdleConnTimeout != 90*time.Second {
		t.Errorf("idle conn timeout = %v", tr.IdleConnTimeout)
	}
	if tr.MaxIdleConnsPerHost != 16 {
		t.Errorf("max idle conns per host = %d", tr.MaxIdleConnsPerHost)
	}
	if tr.DialContext == nil {
		t.Error("dialer missing")
	}
	// Streaming clients keep no total timeout; the header deadline bounds a
	// stalled upstream instead.
	if c := NewHTTPClient(); c.Timeout != 0 {
		t.Errorf("client timeout = %v, want 0", c.Timeout)
	}
}

func TestNewTransportIsAnIndependentClone(t *testing.T) {
	first, second := NewTransport(), NewTransport()
	if first == second {
		t.Fatal("NewTransport returned the shared transport")
	}
	first.ResponseHeaderTimeout = time.Second
	first.MaxIdleConnsPerHost = 1
	if second.ResponseHeaderTimeout != UpstreamResponseHeaderTimeout {
		t.Errorf("clone shares response header timeout: %v", second.ResponseHeaderTimeout)
	}
	if third := NewTransport(); third.ResponseHeaderTimeout != UpstreamResponseHeaderTimeout {
		t.Errorf("shared base was mutated: %v", third.ResponseHeaderTimeout)
	}
	if second.MaxIdleConnsPerHost != 16 {
		t.Errorf("clone shares idle conn cap: %d", second.MaxIdleConnsPerHost)
	}
}

// A fake upstream that accepts and never answers must be cut at the header
// deadline, not held indefinitely.
func TestResponseHeaderDeadlineCutsStalledUpstream(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	tr := newTransport(upstreamTimeouts{
		dial:    time.Second,
		tls:     time.Second,
		headers: 100 * time.Millisecond,
	})
	client := &http.Client{Transport: tr, Timeout: 0}

	started := time.Now()
	resp, err := client.Get(srv.URL)
	elapsed := time.Since(started)
	if err == nil {
		resp.Body.Close()
		t.Fatal("stalled upstream answered")
	}
	if elapsed < 80*time.Millisecond {
		t.Fatalf("gave up after %v, before the header deadline", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("header deadline did not bound the wait: %v", elapsed)
	}
}

// The header deadline covers only the wait for the response head: an SSE
// body that starts late is still delivered whole.
func TestResponseHeaderDeadlineDoesNotCutEstablishedStream(t *testing.T) {
	const body = "data: hello\n\ndata: world\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(250 * time.Millisecond)
		_, _ = io.WriteString(w, body)
		w.(http.Flusher).Flush()
	}))
	defer srv.Close()

	tr := newTransport(upstreamTimeouts{
		dial:    time.Second,
		tls:     time.Second,
		headers: 50 * time.Millisecond,
	})
	client := &http.Client{Transport: tr, Timeout: 0}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("header deadline cut an established stream: %v", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("body = %q, want %q", got, body)
	}
}
