package provider

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIsRequestThrottle(t *testing.T) {
	zai1302 := `{"error":{"code":"1302","message":"Rate limit reached for requests"}}`
	spaced := `{"error": {"code": "1302", "message": "Rate limit reached for requests"}}`
	quota := `{"error":{"code":"1308","message":"Usage limit reached for glm-5.4"}}`
	codex := `{"error":{"message":"Usage limit reached","type":"usage_limit_error"}}`
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"zai 1302 body", &StatusError{Code: http.StatusTooManyRequests, Body: zai1302}, true},
		{"zai 1302 body, spaced json", &StatusError{Code: http.StatusTooManyRequests, Body: spaced}, true},
		{"zai 1302 message only", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"message":"Rate limit reached for requests"}}`}, true},
		{"zai quota 1308", &StatusError{Code: http.StatusTooManyRequests, Body: quota}, false},
		{"codex usage limit", &StatusError{Code: http.StatusTooManyRequests, Body: codex}, false},
		{"wrong status", &StatusError{Code: http.StatusForbidden, Body: zai1302}, false},
		{"plain error", errors.New("upstream broke"), false},
	}
	for _, tc := range cases {
		if got := IsRequestThrottle(tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if IsRequestThrottle(nil) {
		t.Error("nil error must not read as a throttle")
	}
}

func TestParseQuotaHintWindowVsThrottle(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	cases := []struct {
		name    string
		body    string
		headers http.Header
		class   QuotaClass
		retry   time.Duration // relative to now; 0 = zero RetryAt expected
	}{
		{
			name:  "zai 1302 throttle, no reset",
			body:  `{"error":{"code":"1302","message":"Rate limit reached for requests"}}`,
			class: QuotaThrottle, retry: DefaultThrottleWait,
		},
		{
			name:  "zai 1308 window, no reset",
			body:  `{"error":{"code":"1308","message":"Usage limit reached for glm-5.4"}}`,
			class: QuotaWindow,
		},
		{
			name:  "codex usage_limit_reached body reset",
			body:  `{"error":{"type":"usage_limit_reached","resets_at":1760003600}}`,
			class: QuotaWindow, retry: time.Hour,
		},
		{
			name:    "codex absolute reset header",
			body:    `{"error":{"type":"usage_limit_reached"}}`,
			headers: http.Header{"X-Codex-Primary-Reset-At": {"1760003600"}},
			class:   QuotaWindow, retry: time.Hour,
		},
		{
			name:    "codex relative reset header",
			body:    `{"error":{"type":"usage_limit_reached"}}`,
			headers: http.Header{"X-Codex-Primary-Window-Resets-In-Seconds": {"4210"}},
			class:   QuotaWindow, retry: 4210 * time.Second,
		},
		{
			name:    "retry-after delta on a throttle",
			body:    `{"error":{"type":"rate_limit_error"}}`,
			headers: http.Header{"Retry-After": {"90"}},
			class:   QuotaThrottle, retry: 90 * time.Second,
		},
		{
			name:    "openai token reset on a throttle",
			body:    `{"error":{"type":"rate_limit_error"}}`,
			headers: http.Header{"X-Ratelimit-Reset-Tokens": {"6m0s"}},
			class:   QuotaThrottle, retry: 6 * time.Minute,
		},
		{
			name:    "request reset on a throttle",
			body:    `{"error":{"type":"rate_limit_error"}}`,
			headers: http.Header{"X-Ratelimit-Reset-Requests": {"12s"}},
			class:   QuotaThrottle, retry: 12 * time.Second,
		},
		{
			name:    "body relative reset on a throttle",
			body:    `{"error":{"message":"rate limit exceeded","reset_after_seconds":45}}`,
			class:   QuotaThrottle,
			retry:   45 * time.Second,
			headers: nil,
		},
		{
			name:    "unmarked 429 with a short retry-after is shaping",
			body:    `{"error":{"message":"slow down"}}`,
			class:   QuotaThrottle,
			retry:   90 * time.Second,
			headers: http.Header{"Retry-After": {"90"}},
		},
		{
			name:    "unmarked 429 with a long retry-after stays generic",
			body:    `{"error":{"message":"slow down"}}`,
			headers: http.Header{"Retry-After": {"1200"}},
			class:   QuotaGeneric,
		},
		{
			name:  "unmarked 429 without a hint stays generic",
			body:  `{"error":{"message":"slow down"}}`,
			class: QuotaGeneric,
		},
		{
			name:    "retry-after http date",
			body:    `{"error":{"type":"rate_limit_error"}}`,
			headers: http.Header{"Retry-After": {now.Add(2 * time.Minute).Format(http.TimeFormat)}},
			class:   QuotaThrottle, retry: 2 * time.Minute,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hint := ParseQuotaHint(&StatusError{Code: http.StatusTooManyRequests, Body: tc.body, Headers: tc.headers}, now)
			if hint.Class != tc.class {
				t.Fatalf("class = %v, want %v", hint.Class, tc.class)
			}
			if tc.retry == 0 {
				if !hint.RetryAt.IsZero() {
					t.Fatalf("RetryAt = %v, want zero", hint.RetryAt)
				}
				return
			}
			if got := hint.RetryAt.Sub(now); got != tc.retry {
				t.Fatalf("RetryAt in %v, want %v", got, tc.retry)
			}
		})
	}
}

func TestParseQuotaHintBounds(t *testing.T) {
	now := time.Unix(1_760_000_000, 0).UTC()
	tooFar := now.Add(40 * 24 * time.Hour).Unix()
	past := now.Add(-time.Hour).Unix()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"past reset", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":` + strconv.FormatInt(past, 10) + `}}`}},
		{"reset beyond the window horizon", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":` + strconv.FormatInt(tooFar, 10) + `}}`}},
		{"garbage reset", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":"soon"}}`}},
	} {
		hint := ParseQuotaHint(tc.err, now)
		if hint.RetryAt.After(now) {
			t.Errorf("%s: accepted RetryAt %v", tc.name, hint.RetryAt)
		}
	}

	// A non-429 is never a quota hint.
	if hint := ParseQuotaHint(&StatusError{Code: http.StatusBadRequest}, now); hint.Class != QuotaNone {
		t.Errorf("400 class = %v", hint.Class)
	}
	if hint := ParseQuotaHint(errors.New("boom"), now); hint.Class != QuotaNone {
		t.Errorf("plain error class = %v", hint.Class)
	}
	if hint := ParseQuotaHint(nil, now); hint.Class != QuotaNone {
		t.Errorf("nil class = %v", hint.Class)
	}
}

func TestStatusErrorIsBoundedAndFixed(t *testing.T) {
	marker := "body-marker-that-must-not-be-logged"
	err := &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":"` + marker + `"}`}
	if got := err.Error(); strings.Contains(got, marker) {
		t.Fatalf("Error() leaked the upstream body: %q", got)
	}
	if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), ErrorCodeUpstreamRejected) {
		t.Fatalf("Error() = %q, want status and fixed code", err.Error())
	}
	if StatusCode(err) != http.StatusTooManyRequests {
		t.Fatalf("StatusCode = %d", StatusCode(err))
	}
	if StatusCode(errors.New("boom")) != 0 {
		t.Fatal("StatusCode on a plain error must be 0")
	}

	fiveHundred := &StatusError{Code: http.StatusInternalServerError, Body: marker}
	if got := ErrorCode(fiveHundred); got != ErrorCodeUpstreamUnavailable {
		t.Errorf("500 code = %q", got)
	}
	if got := ErrorCode(&StatusError{Code: http.StatusUnauthorized}); got != ErrorCodeUpstreamRejected {
		t.Errorf("401 code = %q", got)
	}
	if got := ErrorCode(nil); got != "" {
		t.Errorf("nil code = %q", got)
	}
	if got := ErrorCode(errors.New(marker)); got != ErrorCodeInternal {
		t.Errorf("unknown code = %q", got)
	}
}

func TestAuthEventLogThrottlesPerAccount(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var events AuthEventLog

	events.Failed(logger, "codex", "acct-a", AuthPersistFailed, AuthWriteErrorCode)
	events.Failed(logger, "codex", "acct-a", AuthPersistFailed, AuthWriteErrorCode)
	events.Failed(logger, "codex", "acct-b", AuthPersistFailed, AuthWriteErrorCode)

	if got := strings.Count(buf.String(), AuthPersistFailed); got != 2 {
		t.Fatalf("persist events = %d, want one per account\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "error_code="+AuthWriteErrorCode) {
		t.Fatalf("error_code missing: %s", buf.String())
	}
	if strings.Contains(buf.String(), "auth_file") {
		t.Fatalf("auth file path leaked: %s", buf.String())
	}

	// A successful persist re-arms the throttle.
	buf.Reset()
	events.Cleared("acct-a", AuthPersistFailed)
	events.Failed(logger, "codex", "acct-a", AuthPersistFailed, AuthWriteErrorCode)
	if got := strings.Count(buf.String(), AuthPersistFailed); got != 1 {
		t.Fatalf("persist event after clear = %d, want 1", got)
	}
}

func TestVerifyReauthIdentity(t *testing.T) {
	cases := []struct {
		name            string
		targetID        string
		derivedID       string
		existingEmail   string
		existingSubject string
		newEmail        string
		newSubject      string
		wantErr         bool
	}{
		{"not targeted", "", "codex-other", "a@x.dev", "s1", "b@x.dev", "s2", false},
		{"matching email case insensitive", "codex-a", "codex-a", "Anchit@Example.com", "s1", "anchit@example.com", "s2", false},
		{"different email rejected", "codex-a", "codex-b", "anchit@example.com", "s1", "lucky@example.com", "s1", true},
		{"matching subject when email absent", "codex-a", "codex-a", "", "acct_1", "", "acct_1", false},
		{"different subject when email absent", "codex-a", "codex-b", "", "acct_1", "", "acct_2", true},
		{"missing prior file matching slug", "codex-anchit", "codex-anchit", "", "", "anchit@example.com", "acct_1", false},
		{"missing prior file wrong slug", "codex-anchit", "codex-lucky", "", "", "lucky@example.com", "acct_2", true},
		{"missing prior file custom non-prefixed id", "work", "codex-anchit", "", "", "anchit@example.com", "acct_1", false},
		{"hand-named id matches existing email", "main", "codex-anchit", "anchit@example.com", "", "anchit@example.com", "", false},
		{"hand-named id rejects wrong email", "main", "codex-lucky", "anchit@example.com", "", "lucky@example.com", "", true},
		{"new login without identity claims allowed", "grok-lucky", "grok", "lucky@example.com", "u1", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifyReauthIdentity("codex", tc.targetID, tc.derivedID, tc.existingEmail, tc.existingSubject, tc.newEmail, tc.newSubject)
			if tc.wantErr && err == nil {
				t.Fatalf("expected mismatch error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
