package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestUpstream429RelaysResetInfo proves a quota failure reaches the client
// verbatim: the codex driver parses the upstream body + headers for the
// usage-window reset time to schedule its auto-resume after reset. A generic
// wrapped error here breaks that feature.
func TestUpstream429RelaysResetInfo(t *testing.T) {
	h := newHarness(t, nil)
	h.fake.setBehavior("tok-main", behave429)

	req, err := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions", strings.NewReader(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp.StatusCode)
	}
	if !strings.Contains(string(body), "reset_after_seconds") {
		t.Fatalf("body lost the upstream rate-limit payload: %s", body)
	}
	if strings.Contains(string(body), "upstream_error") {
		t.Fatalf("body was rewrapped by hangar: %s", body)
	}
	if got := resp.Header.Get("Retry-After"); got != "4210" {
		t.Errorf("Retry-After = %q, want 4210", got)
	}
	if got := resp.Header.Get("X-Codex-Primary-Window-Resets-In-Seconds"); got != "4210" {
		t.Errorf("X-Codex-Primary-Window-Resets-In-Seconds = %q, want 4210", got)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want json", ct)
	}
}

// TestSuccessRelaysRateLimitHeaders proves 200 replies keep the upstream
// usage-window header set client-visible — streaming and non-streaming. The
// codex driver caches its rate-limit windows from these headers on every
// successful response head; when a later 429 drains the window, the reset
// time in that cache is what lets clients schedule an auto-resume. Hangar
// writing its own head here (dropping the headers) is what left drivers
// without a reset time to report.
func TestSuccessRelaysRateLimitHeadersStream(t *testing.T) {
	h := newHarness(t, nil)

	// The driver-true path: the codex CLI streams /v1/responses.
	req, err := http.NewRequest("POST", h.srv.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want sse", ct)
	}
	assertRateLimitHeaders(t, resp.Header)
}

func TestSuccessRelaysRateLimitHeadersNonStream(t *testing.T) {
	h := newHarness(t, nil)

	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want json", ct)
	}
	assertRateLimitHeaders(t, resp.Header)
}

// assertRateLimitHeaders checks the production usage-window dialect the
// fake upstream puts on every 200 head reaches the client unmodified.
func assertRateLimitHeaders(t *testing.T, h http.Header) {
	t.Helper()
	want := map[string]string{
		"X-Codex-Primary-Used-Percent":          "31.5",
		"X-Codex-Primary-Window-Minutes":        "300",
		"X-Codex-Primary-Reset-After-Seconds":   "5400",
		"X-Codex-Secondary-Used-Percent":        "4.2",
		"X-Codex-Secondary-Window-Minutes":      "10080",
		"X-Codex-Secondary-Reset-After-Seconds": "200000",
	}
	for name, wantVal := range want {
		if got := h.Get(name); got != wantVal {
			t.Errorf("%s = %q, want %q", name, got, wantVal)
		}
	}
}
