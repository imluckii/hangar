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
const (
	primaryPercentHeader   = "X-Codex-Primary-Window-Percent-Used"
	primaryWindowHeader    = "X-Codex-Primary-Window-Limit-Window-Seconds"
	primaryResetsHeader    = "X-Codex-Primary-Window-Resets-In-Seconds"
	secondaryPercentHeader = "X-Codex-Secondary-Window-Percent-Used"
	secondaryWindowHeader  = "X-Codex-Secondary-Window-Limit-Window-Seconds"
	secondaryResetsHeader  = "X-Codex-Secondary-Window-Resets-In-Seconds"
)

// rateLimitsFromHeaders reads the codex usage-window headers off a
// response head. A window is captured only when its percent-used header is
// present and numeric; its other fields tolerate absence (they stay zero).
// Returns nil when neither window is reported, so callers can tell "no
// data" apart from a 0% window.
func rateLimitsFromHeaders(h http.Header) *provider.RateLimitSnapshot {
	primary := windowFromHeaders(h, primaryPercentHeader, primaryWindowHeader, primaryResetsHeader)
	secondary := windowFromHeaders(h, secondaryPercentHeader, secondaryWindowHeader, secondaryResetsHeader)
	if primary == nil && secondary == nil {
		return nil
	}
	return &provider.RateLimitSnapshot{
		Primary:    primary,
		Secondary:  secondary,
		CapturedAt: time.Now().UTC(),
	}
}

func windowFromHeaders(h http.Header, percent, windowSeconds, resetsIn string) *provider.WindowLimit {
	pct, ok := parseFloatHeader(h, percent)
	if !ok {
		return nil
	}
	w := &provider.WindowLimit{PercentUsed: pct}
	if v, ok := parseIntHeader(h, windowSeconds); ok {
		w.WindowSeconds = v
	}
	if v, ok := parseIntHeader(h, resetsIn); ok {
		w.ResetsInSeconds = v
	}
	return w
}

func parseFloatHeader(h http.Header, name string) (float64, bool) {
	v := strings.TrimSpace(h.Get(name))
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func parseIntHeader(h http.Header, name string) (int, bool) {
	v := strings.TrimSpace(h.Get(name))
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return n, true
}
