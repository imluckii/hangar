package provider

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// limitedError is a codex usage-limit 429 as the upstream shapes it: the
// body's absolute reset, its relative twin, and the window headers.
func limitedError(orig, now time.Time) *StatusError {
	until := int64(orig.Sub(now).Seconds())
	return &StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached.","plan_type":"plus","resets_at":` +
			strconv.FormatInt(orig.Unix(), 10) + `,"resets_in_seconds":` + strconv.FormatInt(until, 10) + `},"path":"codex/responses"}`,
		Headers: http.Header{
			"X-Codex-Primary-Reset-At":            {strconv.FormatInt(orig.Unix(), 10)},
			"X-Codex-Primary-Reset-After-Seconds": {strconv.FormatInt(until, 10)},
			"X-Codex-Secondary-Reset-At":          {strconv.FormatInt(now.Add(72*time.Hour).Unix(), 10)},
			"Retry-After":                         {strconv.FormatInt(until, 10)},
			"X-Request-Id":                        {"req-1"},
		},
	}
}

func advertisedReset(t *testing.T, body string) (resetsAt int64, resetsIn int64) {
	t.Helper()
	var doc struct {
		Error struct {
			Type            string `json:"type"`
			Plan            string `json:"plan_type"`
			ResetsAt        int64  `json:"resets_at"`
			ResetsInSeconds int64  `json:"resets_in_seconds"`
		} `json:"error"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, body)
	}
	if doc.Error.Type != "usage_limit_reached" || doc.Error.Plan != "plus" || doc.Path != "codex/responses" {
		t.Fatalf("rewrite lost the rest of the body: %s", body)
	}
	return doc.Error.ResetsAt, doc.Error.ResetsInSeconds
}

func TestRewriteQuotaResetMovesTheAdvertisedInstant(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	orig, earlier := now.Add(3*time.Hour), now.Add(time.Hour)
	se := limitedError(orig, now)

	out, changed := RewriteQuotaReset(se, earlier, now)
	if !changed || out == se {
		t.Fatalf("changed = %v, want a rewritten copy", changed)
	}
	if out.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", out.Code)
	}
	if at, in := advertisedReset(t, out.Body); at != earlier.Unix() || in != 3600 {
		t.Fatalf("advertised reset = %d / %d, want %d / 3600", at, in, earlier.Unix())
	}
	h := map[string]string{
		"X-Codex-Primary-Reset-At":            strconv.FormatInt(earlier.Unix(), 10),
		"X-Codex-Primary-Reset-After-Seconds": "3600",
		"Retry-After":                         "3600",
		"X-Codex-Secondary-Reset-At":          strconv.FormatInt(now.Add(72*time.Hour).Unix(), 10),
		"X-Request-Id":                        "req-1",
	}
	for name, want := range h {
		if got := out.Headers.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// The upstream's own error is history: it stays as received.
	if at, _ := advertisedReset(t, se.Body); at != orig.Unix() {
		t.Fatalf("original body was mutated: %s", se.Body)
	}
	if got := se.Headers.Get("X-Codex-Primary-Reset-At"); got != strconv.FormatInt(orig.Unix(), 10) {
		t.Fatalf("original headers were mutated: %q", got)
	}
}

func TestRewriteQuotaResetSaysNowWhenAnotherAccountIsFree(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	out, changed := RewriteQuotaReset(limitedError(now.Add(3*time.Hour), now), now, now)
	if !changed {
		t.Fatal("a free account now is an earlier reset")
	}
	if at, in := advertisedReset(t, out.Body); at != now.Unix() || in != 0 {
		t.Fatalf("advertised reset = %d / %d, want %d / 0", at, in, now.Unix())
	}
	if got := out.Headers.Get("Retry-After"); got != "0" {
		t.Fatalf("Retry-After = %q, want 0", got)
	}
}

func TestRewriteQuotaResetLeavesLaterOrEqualResetsAlone(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	orig := now.Add(3 * time.Hour)
	for name, reset := range map[string]time.Time{
		"same":                              orig,
		"later":                             now.Add(4 * time.Hour),
		"same once truncated to the second": orig.Add(500 * time.Millisecond),
	} {
		se := limitedError(orig, now)
		out, changed := RewriteQuotaReset(se, reset, now)
		if changed || out != se {
			t.Fatalf("reset %s (%v): changed = %v, want the error untouched", name, reset, changed)
		}
	}
	// A full second earlier is earlier.
	if out, changed := RewriteQuotaReset(limitedError(orig, now), orig.Add(-time.Second), now); !changed || out == nil {
		t.Fatal("a reset one second earlier was not rewritten")
	}
}

func TestRewriteQuotaResetNeedsAnAbsoluteReset(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	cases := map[string]*StatusError{
		"throttle":  {Code: http.StatusTooManyRequests, Body: `{"error":{"type":"rate_limit_error","message":"too many requests"}}`},
		"not json":  {Code: http.StatusTooManyRequests, Body: `slow down`},
		"other top": {Code: http.StatusTooManyRequests, Body: `{"resets_at":1760010800}`},
		"not 429":   {Code: http.StatusForbidden, Body: `{"error":{"type":"usage_limit_reached","resets_at":1760010800}}`},
	}
	for name, se := range cases {
		if out, changed := RewriteQuotaReset(se, now.Add(time.Hour), now); changed || out != se {
			t.Errorf("%s: changed = %v, want untouched", name, changed)
		}
	}
	if out, changed := RewriteQuotaReset(nil, now.Add(time.Hour), now); changed || out != nil {
		t.Fatal("a nil error was rewritten")
	}
}

func TestRewriteQuotaResetKeepsHeadersForOtherWindows(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	// A body without resets_in_seconds must not gain one.
	se := &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":` + strconv.FormatInt(now.Add(2*time.Hour).Unix(), 10) + `}}`}
	out, changed := RewriteQuotaReset(se, now.Add(time.Hour), now)
	if !changed || strings.Contains(out.Body, "resets_in_seconds") {
		t.Fatalf("body = %s, want only resets_at moved", out.Body)
	}
	if out.Headers != nil {
		t.Fatalf("headers = %v, want none invented", out.Headers)
	}
}
