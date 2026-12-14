package provider

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

var resetNow = time.Unix(1_760_000_000, 0).UTC()

// absoluteLimitError is a usage-limit 429 that names its reset absolutely:
// error.resets_at with a relative twin, and the window headers beside it.
func absoluteLimitError(orig, now time.Time) *StatusError {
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

// windowLimitError is the shape the backend was seen sending: the reset
// lives under rate_limits.<window>.reset_after_seconds, with no absolute
// field anywhere.
func windowLimitError(until int64) *StatusError {
	other := until + 200000
	return &StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"type":"usage_limit_reached","message":"You've hit your usage limit","rate_limits":{"primary_window":{"limit_used_percent":100,"window_minutes":300,"reset_after_seconds":` +
			strconv.FormatInt(until, 10) + `},"secondary_window":{"limit_used_percent":31.5,"window_minutes":10080,"reset_after_seconds":` + strconv.FormatInt(other, 10) + `}}}}`,
		Headers: http.Header{
			"Retry-After": {"4210"},
			"X-Codex-Primary-Window-Resets-In-Seconds": {strconv.FormatInt(until, 10)},
		},
	}
}

func absoluteResetOf(t *testing.T, body string) (resetsAt int64, resetsIn int64) {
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

func windowResetsOf(t *testing.T, body string) (primary, secondary float64) {
	t.Helper()
	var doc struct {
		Error struct {
			Type       string `json:"type"`
			RateLimits struct {
				Primary struct {
					ResetAfter float64 `json:"reset_after_seconds"`
				} `json:"primary_window"`
				Secondary struct {
					ResetAfter float64 `json:"reset_after_seconds"`
				} `json:"secondary_window"`
			} `json:"rate_limits"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || doc.Error.Type != "usage_limit_reached" {
		t.Fatalf("body lost its shape: %v\n%s", err, body)
	}
	return doc.Error.RateLimits.Primary.ResetAfter, doc.Error.RateLimits.Secondary.ResetAfter
}

func TestRewriteQuotaResetMovesAnAbsoluteReset(t *testing.T) {
	now := resetNow
	orig, earlier := now.Add(3*time.Hour), now.Add(time.Hour)
	se := absoluteLimitError(orig, now)

	out, changed := RewriteQuotaReset(se, earlier, now)
	if !changed || out == se {
		t.Fatalf("changed = %v, want a rewritten copy", changed)
	}
	if out.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", out.Code)
	}
	if at, in := absoluteResetOf(t, out.Body); at != earlier.Unix() || in != 3600 {
		t.Fatalf("advertised reset = %d / %d, want %d / 3600", at, in, earlier.Unix())
	}
	want := map[string]string{
		"X-Codex-Primary-Reset-At":            strconv.FormatInt(earlier.Unix(), 10),
		"X-Codex-Primary-Reset-After-Seconds": "3600",
		"Retry-After":                         "3600",
		"X-Codex-Secondary-Reset-At":          strconv.FormatInt(now.Add(72*time.Hour).Unix(), 10),
		"X-Request-Id":                        "req-1",
	}
	for name, w := range want {
		if got := out.Headers.Get(name); got != w {
			t.Errorf("%s = %q, want %q", name, got, w)
		}
	}

	// The upstream's own error is history: it stays as received.
	if at, _ := absoluteResetOf(t, se.Body); at != orig.Unix() {
		t.Fatalf("original body was mutated: %s", se.Body)
	}
	if got := se.Headers.Get("X-Codex-Primary-Reset-At"); got != strconv.FormatInt(orig.Unix(), 10) {
		t.Fatalf("original headers were mutated: %q", got)
	}
}

func TestRewriteQuotaResetMovesARelativeWindowReset(t *testing.T) {
	now := resetNow
	se := windowLimitError(4210)
	out, changed := RewriteQuotaReset(se, now.Add(600*time.Second), now)
	if !changed {
		t.Fatal("the relative reset was not moved")
	}
	if primary, secondary := windowResetsOf(t, out.Body); primary != 600 || secondary != 204210 {
		t.Fatalf("window resets = %v / %v, want 600 for the spent window and the other one untouched", primary, secondary)
	}
	if got := out.Headers.Get("X-Codex-Primary-Window-Resets-In-Seconds"); got != "600" {
		t.Errorf("window header = %q, want 600", got)
	}
	if got := out.Headers.Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want 600", got)
	}
	if primary, _ := windowResetsOf(t, se.Body); primary != 4210 {
		t.Fatalf("original body was mutated: %s", se.Body)
	}
}

// A weekly-capped account answered with both spellings: the top-level
// resets_at in seconds and the spent window's resets_at in milliseconds.
// Moving only the seconds left a driver that reads the window five days
// out, so it snoozed a thread until then while the pool opened hours
// earlier.
func TestRewriteQuotaResetMovesAMillisecondWindowReset(t *testing.T) {
	now := resetNow
	orig := now.Add(5 * 24 * time.Hour)
	free := now.Add(2 * time.Hour)
	other := now.Add(72 * time.Hour).Unix()*1000 + 7
	se := &StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"type":"usage_limit_reached","plan_type":"plus","resets_at":` + strconv.FormatInt(orig.Unix(), 10) +
			`,"rate_limits":{"primary_window":{"used_percent":12,"resets_at":` + strconv.FormatInt(other, 10) +
			`},"secondary_window":{"used_percent":100,"resets_at":` + strconv.FormatInt(orig.Unix()*1000+250, 10) + `}}}}`,
	}
	out, changed := RewriteQuotaReset(se, free, now)
	if !changed {
		t.Fatal("the millisecond reset was not moved")
	}
	var doc struct {
		Error struct {
			ResetsAt int64 `json:"resets_at"`
			Limits   struct {
				Primary   struct {
					ResetsAt int64 `json:"resets_at"`
				} `json:"primary_window"`
				Secondary struct {
					ResetsAt int64 `json:"resets_at"`
				} `json:"secondary_window"`
			} `json:"rate_limits"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out.Body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Error.ResetsAt != free.Unix() {
		t.Errorf("resets_at = %d, want %d", doc.Error.ResetsAt, free.Unix())
	}
	if got, want := doc.Error.Limits.Secondary.ResetsAt, free.Unix()*1000+250; got != want {
		t.Errorf("spent window resets_at = %d, want %d", got, want)
	}
	if got := doc.Error.Limits.Primary.ResetsAt; got != other {
		t.Errorf("the other window moved: %d, want %d", got, other)
	}
}

func TestRewriteQuotaResetSaysNowWhenAnotherAccountIsFree(t *testing.T) {
	now := resetNow
	out, changed := RewriteQuotaReset(absoluteLimitError(now.Add(3*time.Hour), now), now, now)
	if !changed {
		t.Fatal("a free account now is an earlier reset")
	}
	if at, in := absoluteResetOf(t, out.Body); at != now.Unix() || in != 0 {
		t.Fatalf("advertised reset = %d / %d, want %d / 0", at, in, now.Unix())
	}
	if got := out.Headers.Get("Retry-After"); got != "0" {
		t.Fatalf("Retry-After = %q, want 0", got)
	}
}

func TestRewriteQuotaResetLeavesLaterOrEqualResetsAlone(t *testing.T) {
	now := resetNow
	orig := now.Add(3 * time.Hour)
	shapes := map[string]*StatusError{"absolute": absoluteLimitError(orig, now), "window": windowLimitError(3 * 3600)}
	for name, se := range shapes {
		for label, reset := range map[string]time.Time{
			"same":                              orig,
			"later":                             now.Add(4 * time.Hour),
			"same once truncated to the second": orig.Add(500 * time.Millisecond),
		} {
			out, changed := RewriteQuotaReset(se, reset, now)
			if changed || out != se {
				t.Fatalf("%s reset %s (%v): changed = %v, want the error untouched", name, label, reset, changed)
			}
		}
		// A full second earlier is earlier.
		if out, changed := RewriteQuotaReset(se, orig.Add(-time.Second), now); !changed || out == se {
			t.Fatalf("%s: a reset one second earlier was not rewritten", name)
		}
	}
}

func TestRewriteQuotaResetNeedsAResetToMove(t *testing.T) {
	now := resetNow
	cases := map[string]*StatusError{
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

func TestRewriteQuotaResetKeepsABodyWithoutAMatchingHint(t *testing.T) {
	now := resetNow
	// The instant came from a header: the body keeps its exact bytes and
	// gains no field.
	se := &StatusError{
		Code:    http.StatusTooManyRequests,
		Body:    `{"error":{"type":"usage_limit_reached","message":"You've hit your usage limit"}}`,
		Headers: http.Header{"X-Codex-Primary-Reset-At": {strconv.FormatInt(now.Add(2*time.Hour).Unix(), 10)}},
	}
	out, changed := RewriteQuotaReset(se, now.Add(time.Hour), now)
	if !changed {
		t.Fatal("a header-advertised reset was not moved")
	}
	if out.Body != se.Body {
		t.Fatalf("body = %s, want the exact upstream bytes", out.Body)
	}
	if got := out.Headers.Get("X-Codex-Primary-Reset-At"); got != strconv.FormatInt(now.Add(time.Hour).Unix(), 10) {
		t.Fatalf("header = %q, want the earlier reset", got)
	}
	if strings.Contains(out.Body, "resets_in_seconds") {
		t.Fatal("a field was invented")
	}
}

func TestRewriteQuotaResetKeepsTheUpstreamBytesForTheSameSecond(t *testing.T) {
	now := resetNow
	se := windowLimitError(4210)
	// The pool's own bench for the failing account is the instant the
	// upstream named, a fraction of a second later on the pool's clock.
	// Same second, same answer: the client keeps the exact relay.
	for _, reset := range []time.Time{now.Add(4210 * time.Second), now.Add(4210*time.Second + 700*time.Millisecond)} {
		if out, changed := RewriteQuotaReset(se, reset, now); changed || out != se {
			t.Fatalf("reset %v: changed = %v, want the error untouched", reset, changed)
		}
	}
}
