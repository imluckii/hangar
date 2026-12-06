package provider

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// OpenAI-compatible rate-limit headers — the convention zai's coding
// endpoint and most OpenAI-compatible gateways follow:
//
//	x-ratelimit-limit-requests      window capacity (requests or tokens)
//	x-ratelimit-remaining-requests  what is left in the window
//	x-ratelimit-reset-requests      time to the window rollover
//
// (and the -tokens variant). The coding-plan quota semantic maps cleanly:
// used percent = 1 − remaining/limit, reset = the window rollover.
//
// Header presence is optional, exactly like the codex dialect: a window is
// captured only when limit and remaining are both present and numeric, so
// upstreams that ship no limit headers stay "reports nothing". Per-minute
// rate limiting is refused on purpose — a reset under 15 minutes is RPM
// shaping, not a usage window, and would render as a sawtooth the panel
// cannot read.
const minWindowSeconds = 15 * 60

// RateLimitsFromOpenAIHeaders reads usage-window limits off an
// OpenAI-compatible response head. Returns nil when no usable window is
// reported, so callers can tell "no data" apart from a 0% window.
func RateLimitsFromOpenAIHeaders(h http.Header) *RateLimitSnapshot {
	if len(h) == 0 {
		return nil
	}
	now := time.Now().UTC()
	primary := openAIWindowFromHeaders(h, "requests")
	if primary == nil {
		primary = openAIWindowFromHeaders(h, "tokens")
	}
	if primary == nil {
		return nil
	}
	return &RateLimitSnapshot{Primary: primary, CapturedAt: now}
}

func openAIWindowFromHeaders(h http.Header, kind string) *WindowLimit {
	limit, hasLimit := headerFloat(h, "X-Ratelimit-Limit-"+kind)
	remaining, hasRemaining := headerFloat(h, "X-Ratelimit-Remaining-"+kind)
	if !hasLimit || !hasRemaining || limit <= 0 || remaining < 0 || remaining > limit {
		return nil
	}
	used := (1 - remaining/limit) * 100
	w := &WindowLimit{PercentUsed: used}
	if reset, ok := headerString(h, "X-Ratelimit-Reset-"+kind); ok {
		if secs, ok := headerDurationSeconds(reset); ok {
			w.WindowSeconds = int(secs)
		}
	}
	// RPM shaping guard: a real usage window rolls over in hours; a reset
	// measured in seconds is per-minute limiting, which is not quota.
	if w.WindowSeconds > 0 && w.WindowSeconds < minWindowSeconds {
		return nil
	}
	return w
}

func headerFloat(h http.Header, name string) (float64, bool) {
	v, ok := headerString(h, name)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func headerString(h http.Header, name string) (string, bool) {
	v := strings.TrimSpace(h.Get(name))
	return v, v != ""
}

// headerDurationSeconds reads a reset value in the shapes these headers
// use: Go-style durations ("1s", "6m0s", "1h2m"), bare seconds ("60"), or
// a fractional form ("1.5s"). HTTP dates are not supported — every
// observed dialect ships a relative duration.
func headerDurationSeconds(v string) (int64, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		return int64(secs), true
	}
	// Go duration: split the compound form ("1h2m30s") and sum the parts.
	var total float64
	var num strings.Builder
	var unit strings.Builder
	flush := func() bool {
		n, err := strconv.ParseFloat(num.String(), 64)
		if err != nil || num.Len() == 0 {
			return false
		}
		var mult float64
		switch unit.String() {
		case "ms":
			mult = 0.001
		case "s":
			mult = 1
		case "m":
			mult = 60
		case "h":
			mult = 3600
		case "d":
			mult = 86400
		default:
			return false
		}
		total += n * mult
		num.Reset()
		unit.Reset()
		return true
	}
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9', r == '.':
			if unit.Len() > 0 && !flush() {
				return 0, false
			}
			num.WriteRune(r)
		case r >= 'a' && r <= 'z':
			unit.WriteRune(r)
		default:
			return 0, false
		}
	}
	if num.Len() > 0 && !flush() {
		return 0, false
	}
	if total <= 0 {
		return 0, false
	}
	return int64(total), true
}

// retryAfterHint reads a Retry-After head as either delta seconds or an
// HTTP date. Unparseable, zero and past values return the zero time so the
// caller keeps its own fallback.
func retryAfterHint(h http.Header, now time.Time) time.Time {
	v, ok := headerString(h, "Retry-After")
	if !ok {
		return time.Time{}
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		if secs <= 0 {
			return time.Time{}
		}
		return now.Add(time.Duration(secs * float64(time.Second)))
	}
	if at, err := http.ParseTime(v); err == nil {
		return at
	}
	return time.Time{}
}

// relativeResetAt returns the first parseable seconds-until-reset among the
// named headers, resolved against now.
func relativeResetAt(h http.Header, now time.Time, names ...string) time.Time {
	for _, name := range names {
		v, ok := headerString(h, name)
		if !ok {
			continue
		}
		if secs, ok := headerDurationSeconds(v); ok && secs > 0 {
			return now.Add(time.Duration(secs) * time.Second)
		}
	}
	return time.Time{}
}

// epochResetAt returns the first parseable absolute reset epoch among the
// named headers.
func epochResetAt(h http.Header, names ...string) time.Time {
	for _, name := range names {
		v, ok := headerString(h, name)
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n <= 0 {
			continue
		}
		return time.Unix(int64(n), 0).UTC()
	}
	return time.Time{}
}
