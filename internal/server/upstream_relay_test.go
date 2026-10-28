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
