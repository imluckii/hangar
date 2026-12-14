package provider

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// resetMatchSlack is how far a relative reset hint may sit from the instant
// the 429 advertised and still count as the same window: upstreams round the
// relative forms and a reply takes a moment to arrive.
const resetMatchSlack = 2 * time.Minute

// RewriteQuotaReset points a relayed quota error at the instant the pool can
// serve again instead of the failing account's own reset. A client reads the
// advertised reset to decide when to resume, and when another account opens
// first that is the instant worth waiting for.
//
// The instant the 429 advertised is whatever the pool would wait for
// (ParseQuotaHint). The rewrite moves every body key and header that carried
// it, absolute or relative, and leaves a hint for another window alone.
// Everything else stays the upstream's. It returns se untouched when the
// error names no reset or the new instant is not earlier; the original is
// never mutated.
func RewriteQuotaReset(se *StatusError, resetAt, now time.Time) (*StatusError, bool) {
	if se == nil || resetAt.IsZero() {
		return se, false
	}
	orig := ParseQuotaHint(se, now).RetryAt
	if orig.IsZero() {
		return se, false
	}
	resetAt = resetAt.Truncate(time.Second)
	// Whole seconds decide: the same second is the same answer, and the
	// upstream's own figures then stay exactly as they arrived.
	if !resetAt.Before(orig.Truncate(time.Second)) {
		return se, false
	}
	out := *se
	waited := int64(orig.Sub(now).Seconds())
	wait := secondsUntil(now, resetAt)
	if body, moved := rewriteQuotaBody(se.Body, orig.Unix(), waited, resetAt.Unix(), wait); moved {
		out.Body = body
	}
	if se.Headers != nil {
		out.Headers = rewriteResetHeaders(se.Headers, orig.Unix(), waited, resetAt.Unix(), wait)
	}
	return &out, true
}

// rewriteQuotaBody moves the advertised instant wherever the body carries
// it: an absolute resets_at / reset_at, or a relative reset_after_seconds /
// resets_in_seconds. It reports whether anything matched, so a body without
// a matching hint keeps its exact bytes.
func rewriteQuotaBody(body string, origUnix, waited, newUnix, wait int64) (string, bool) {
	if body == "" || (body[0] != '{' && body[0] != '[') {
		return body, false
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return body, false
	}
	if !rewriteResetHints(doc, origUnix, waited, newUnix, wait) {
		return body, false
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body, false
	}
	return string(out), true
}

// resetHintNames are the key spellings a 429 body uses for a reset, matched
// case-insensitively.
var (
	absoluteHintNames = map[string]bool{"resets_at": true, "reset_at": true}
	relativeHintNames = map[string]bool{"reset_after_seconds": true, "resets_in_seconds": true}
)

// rewriteResetHints walks decoded JSON and replaces the reset hints that
// named the advertised instant.
func rewriteResetHints(v any, origUnix, waited, newUnix, wait int64) bool {
	moved := false
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			name := strings.ToLower(key)
			n, ok := wholeNumber(child)
			switch {
			case ok && absoluteHintNames[name] && abs64(n-origUnix) <= 2:
				value[key] = json.Number(strconv.FormatInt(newUnix, 10))
				moved = true
			case ok && absoluteHintNames[name] && millisEpoch(n) && abs64(n/1000-origUnix) <= 2:
				// Codex repeats a window reset in milliseconds under
				// rate_limits.<window>.resets_at. A driver reads that copy
				// to schedule its resume, so it moves with the seconds.
				value[key] = json.Number(strconv.FormatInt(newUnix*1000+n%1000, 10))
				moved = true
			case ok && relativeHintNames[name] && abs64(n-waited) <= int64(resetMatchSlack/time.Second):
				value[key] = json.Number(strconv.FormatInt(wait, 10))
				moved = true
			}
			if rewriteResetHints(child, origUnix, waited, newUnix, wait) {
				moved = true
			}
		}
	case []any:
		for _, child := range value {
			if rewriteResetHints(child, origUnix, waited, newUnix, wait) {
				moved = true
			}
		}
	}
	return moved
}

// wholeNumber reads a JSON number that carries no fraction.
func wholeNumber(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	f, err := n.Float64()
	if err != nil || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

// millisEpoch reports whether a reset value counts milliseconds since the
// epoch instead of seconds: a seconds epoch only reaches 1e11 in the year
// 5138, far past any window a provider advertises.
func millisEpoch(n int64) bool {
	return n >= 100_000_000_000
}

// rewriteResetHeaders moves each reset header that named the advertised
// instant to the new one. A header for another window is left alone: it
// still describes that window truthfully.
func rewriteResetHeaders(h http.Header, origUnix, waited, newUnix, wait int64) http.Header {
	out := h.Clone()
	for _, name := range codexResetAtNames {
		if v, err := strconv.ParseInt(out.Get(name), 10, 64); err == nil && abs64(v-origUnix) <= 2 {
			out.Set(name, strconv.FormatInt(newUnix, 10))
		}
	}
	for _, name := range codexResetSecondsNames {
		if v, err := strconv.ParseInt(out.Get(name), 10, 64); err == nil && abs64(v-waited) <= int64(resetMatchSlack/time.Second) {
			out.Set(name, strconv.FormatInt(wait, 10))
		}
	}
	if v, err := strconv.ParseInt(out.Get("Retry-After"), 10, 64); err == nil && abs64(v-waited) <= int64(resetMatchSlack/time.Second) {
		out.Set("Retry-After", strconv.FormatInt(wait, 10))
	}
	return out
}

// secondsUntil is the whole seconds from now to at, never negative.
func secondsUntil(now, at time.Time) int64 {
	d := at.Sub(now).Round(time.Second).Seconds()
	if d < 0 {
		return 0
	}
	return int64(d)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
