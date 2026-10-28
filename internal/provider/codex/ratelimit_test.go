package codex

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// ratelimitUpstream serves one /responses 200 with the given usage-window
// headers ahead of the SSE fixture, mimicking the real backend's habit of
// shipping limit state on every reply.
func ratelimitUpstream(t *testing.T, headers map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fixture, err := os.ReadFile(filepath.Join("testdata", "sse_text.txt"))
		if err != nil {
			t.Errorf("fixture: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(fixture)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func executeOnce(t *testing.T, srv *httptest.Server, stream bool) *provider.Response {
	t.Helper()
	dataDir := t.TempDir()
	c := New(config.CodexSettings{BaseURL: srv.URL, AuthBaseURL: srv.URL}, dataDir)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "gpt-5.5",
		Stream: stream,
		Body:   []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp
}

func TestExecuteCapturesRateLimitsOn200(t *testing.T) {
	srv := ratelimitUpstream(t, map[string]string{
		"X-Codex-Primary-Window-Percent-Used":           "42.5",
		"X-Codex-Primary-Window-Limit-Window-Seconds":   "18000",
		"X-Codex-Primary-Window-Resets-In-Seconds":      "9000",
		"X-Codex-Secondary-Window-Percent-Used":         "7.25",
		"X-Codex-Secondary-Window-Limit-Window-Seconds": "604800",
		"X-Codex-Secondary-Window-Resets-In-Seconds":    "345600",
	})

	for _, stream := range []bool{true, false} {
		resp := executeOnce(t, srv, stream)
		rl := resp.RateLimits
		if rl == nil {
			t.Fatalf("stream=%v: no rate-limit snapshot captured", stream)
		}
		if rl.Primary == nil || rl.Secondary == nil {
			t.Fatalf("stream=%v: windows = %+v", stream, rl)
		}
		if rl.Primary.PercentUsed != 42.5 || rl.Primary.WindowSeconds != 18000 || rl.Primary.ResetsInSeconds != 9000 {
			t.Errorf("stream=%v: primary = %+v", stream, rl.Primary)
		}
		if rl.Secondary.PercentUsed != 7.25 || rl.Secondary.WindowSeconds != 604800 || rl.Secondary.ResetsInSeconds != 345600 {
			t.Errorf("stream=%v: secondary = %+v", stream, rl.Secondary)
		}
		if rl.CapturedAt.IsZero() || time.Since(rl.CapturedAt) > time.Minute {
			t.Errorf("stream=%v: captured_at = %v", stream, rl.CapturedAt)
		}
	}
}

func TestExecuteRateLimitsToleratePartialHeaders(t *testing.T) {
	// Only the 5h percent is reported; the rest of the headers are absent.
	srv := ratelimitUpstream(t, map[string]string{
		"X-Codex-Primary-Window-Percent-Used": "88",
	})
	resp := executeOnce(t, srv, true)
	rl := resp.RateLimits
	if rl == nil || rl.Primary == nil {
		t.Fatalf("snapshot = %+v, want primary only", rl)
	}
	if rl.Primary.PercentUsed != 88 || rl.Primary.WindowSeconds != 0 || rl.Primary.ResetsInSeconds != 0 {
		t.Errorf("primary = %+v", rl.Primary)
	}
	if rl.Secondary != nil {
		t.Errorf("secondary = %+v, want nil (header absent)", rl.Secondary)
	}
}

func TestExecuteRateLimitsNilWithoutHeaders(t *testing.T) {
	// The standard fake backend ships no limit headers: no snapshot, and
	// streaming still works end to end.
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}
	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "gpt-5.5",
		Stream: true,
		Body:   []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "Hello") {
		t.Errorf("stream broken: %s", body)
	}
	if resp.RateLimits != nil {
		t.Errorf("snapshot = %+v, want nil without headers", resp.RateLimits)
	}
}
