package codex

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// Usage-window headers observed on chatgpt.com/backend-api/codex replies.
// They ride every 200 response head — streaming included, since headers
// precede the body — and each one is optional: the backend omits any it
// has no data for.
//
// Two dialects have been seen in the wild. Current production sends
// Used-Percent / Window-Minutes / Reset-After-Seconds plus the absolute
// Reset-At epoch; the Window-*-Seconds spelling is kept as a fallback so
// either upstream captures. Percent and reset headers accept either
// spelling, first present wins.
const (
	primaryPercentNames    = "X-Codex-Primary-Used-Percent,X-Codex-Primary-Window-Percent-Used"
	primaryMinutesName     = "X-Codex-Primary-Window-Minutes"
	primarySecondsNames    = "X-Codex-Primary-Window-Limit-Window-Seconds"
	primaryResetSecNames   = "X-Codex-Primary-Reset-After-Seconds,X-Codex-Primary-Window-Resets-In-Seconds"
	primaryResetAtName     = "X-Codex-Primary-Reset-At"
	secondaryPercentNames  = "X-Codex-Secondary-Used-Percent,X-Codex-Secondary-Window-Percent-Used"
	secondaryMinutesName   = "X-Codex-Secondary-Window-Minutes"
	secondarySecondsNames  = "X-Codex-Secondary-Window-Limit-Window-Seconds"
	secondaryResetSecNames = "X-Codex-Secondary-Reset-After-Seconds,X-Codex-Secondary-Window-Resets-In-Seconds"
	secondaryResetAtName   = "X-Codex-Secondary-Reset-At"
)

// windowHeaders names every header one window can ride.
type windowHeaders struct {
	percent  string // comma list, either dialect
	minutes  string // window length in minutes (production dialect)
	seconds  string // comma list, window length in seconds (fallback dialect)
	resetSec string // comma list, seconds until reset
	resetAt  string // absolute reset epoch (authoritative when present)
}

var (
	primaryWindow   = windowHeaders{primaryPercentNames, primaryMinutesName, primarySecondsNames, primaryResetSecNames, primaryResetAtName}
	secondaryWindow = windowHeaders{secondaryPercentNames, secondaryMinutesName, secondarySecondsNames, secondaryResetSecNames, secondaryResetAtName}
)

// rateLimitsFromHeaders reads the codex usage-window headers off a
// response head. A window is captured only when its used-percent header is
// present and numeric; its other fields tolerate absence (they stay zero).
// Returns nil when neither window is reported, so callers can tell "no
// data" apart from a 0% window.
func rateLimitsFromHeaders(h http.Header) *provider.RateLimitSnapshot {
	now := time.Now().UTC()
	primary := windowFromHeaders(h, now, primaryWindow)
	secondary := windowFromHeaders(h, now, secondaryWindow)
	if primary == nil && secondary == nil {
		return nil
	}
	return &provider.RateLimitSnapshot{
		Primary:    primary,
		Secondary:  secondary,
		CapturedAt: now,
	}
}

func windowFromHeaders(h http.Header, now time.Time, names windowHeaders) *provider.WindowLimit {
	pct, ok := firstFloatHeader(h, names.percent)
	if !ok {
		return nil
	}
	w := &provider.WindowLimit{PercentUsed: pct}
	// Window length: the minutes dialect first, the seconds spelling as
	// fallback — exactly one is ever present.
	if mins, ok := firstIntHeader(h, names.minutes); ok {
		w.WindowSeconds = mins * 60
	} else if secs, ok := firstIntHeader(h, names.seconds); ok {
		w.WindowSeconds = secs
	}
	if v, ok := firstIntHeader(h, names.resetSec); ok {
		w.ResetsInSeconds = v
	}
	// The absolute reset epoch, when present, is authoritative: deriving
	// the relative seconds from it survives capture latency.
	if at, ok := firstIntHeader(h, names.resetAt); ok && at > 0 {
		if d := time.Unix(int64(at), 0).Sub(now); d > 0 {
			w.ResetsInSeconds = int((d + time.Second - 1) / time.Second) // ceil
		} else {
			w.ResetsInSeconds = 0
		}
	}
	return w
}

// firstFloatHeader returns the first parseable float among the
// comma-separated header names.
func firstFloatHeader(h http.Header, names string) (float64, bool) {
	for _, name := range strings.Split(names, ",") {
		v := strings.TrimSpace(h.Get(strings.TrimSpace(name)))
		if v == "" {
			continue
		}
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// firstIntHeader returns the first parseable integer among the
// comma-separated header names.
func firstIntHeader(h http.Header, names string) (int, bool) {
	for _, name := range strings.Split(names, ",") {
		v := strings.TrimSpace(h.Get(strings.TrimSpace(name)))
		if v == "" {
			continue
		}
		if n, err := strconv.Atoi(v); err == nil {
			return n, true
		}
	}
	return 0, false
}
