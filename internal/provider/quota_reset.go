package provider

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// resetMatchSlack is how far a reset header may sit from the instant the body
// advertised and still count as the same window: upstreams round the relative
// forms and clock skew moves the epoch ones.
const resetMatchSlack = 2 * time.Minute

// RewriteQuotaReset points a relayed quota error at the instant the pool can
// serve again instead of the failing account's own reset. A client reads the
// advertised reset to decide when to resume, and when another account opens
// first that is the instant worth waiting for.
//
// The rewrite covers the body's resets_at and resets_in_seconds, a numeric
// Retry-After, and every codex reset header that carried the same instant
// (epoch or relative seconds). Everything else stays the upstream's. It
// returns se untouched when the body names no absolute reset or when the new
// instant is not earlier; the original is never mutated.
func RewriteQuotaReset(se *StatusError, resetAt, now time.Time) (*StatusError, bool) {
	if se == nil || se.Code != http.StatusTooManyRequests || resetAt.IsZero() {
		return se, false
	}
	orig, ok := quotaBodyReset(se.Body)
	if !ok {
		return se, false
	}
	resetAt = resetAt.Truncate(time.Second)
	if !resetAt.Before(orig) {
		return se, false
	}
	out := *se
	out.Body = rewriteQuotaBody(se.Body, resetAt, now)
	if se.Headers != nil {
		out.Headers = rewriteResetHeaders(se.Headers, orig, resetAt, now)
	}
	return &out, true
}

// quotaBodyReset reads the absolute reset a 429 body advertises at
// error.resets_at (epoch seconds). Any other shape, or a non-JSON body,
// carries nothing to rewrite.
func quotaBodyReset(body string) (time.Time, bool) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return time.Time{}, false
	}
	errObj, ok := doc["error"].(map[string]any)
	if !ok {
		return time.Time{}, false
	}
	n, ok := errObj["resets_at"].(json.Number)
	if !ok {
		return time.Time{}, false
	}
	secs, err := n.Int64()
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(secs, 0).UTC(), true
}

// rewriteQuotaBody puts the new instant in the body. resets_in_seconds is
// only touched when the upstream sent one; the field set is otherwise left
// exactly as received.
func rewriteQuotaBody(body string, resetAt, now time.Time) string {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return body
	}
	errObj, ok := doc["error"].(map[string]any)
	if !ok {
		return body
	}
	errObj["resets_at"] = resetAt.Unix()
	if _, sent := errObj["resets_in_seconds"]; sent {
		errObj["resets_in_seconds"] = secondsUntil(now, resetAt)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return string(out)
}

// rewriteResetHeaders moves each reset header that named the advertised
// instant to the new one. A header for another window is left alone: it still
// describes that window truthfully.
func rewriteResetHeaders(h http.Header, orig, resetAt, now time.Time) http.Header {
	out := h.Clone()
	waited := int64(orig.Sub(now).Seconds())
	for _, name := range codexResetAtNames {
		if v, err := strconv.ParseInt(out.Get(name), 10, 64); err == nil && abs64(v-orig.Unix()) <= int64(resetMatchSlack/time.Second) {
			out.Set(name, strconv.FormatInt(resetAt.Unix(), 10))
		}
	}
	for _, name := range codexResetSecondsNames {
		if v, err := strconv.ParseInt(out.Get(name), 10, 64); err == nil && abs64(v-waited) <= int64(resetMatchSlack/time.Second) {
			out.Set(name, strconv.FormatInt(secondsUntil(now, resetAt), 10))
		}
	}
	if v, err := strconv.ParseInt(out.Get("Retry-After"), 10, 64); err == nil && abs64(v-waited) <= int64(resetMatchSlack/time.Second) {
		out.Set("Retry-After", strconv.FormatInt(secondsUntil(now, resetAt), 10))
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
