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

// zaiBalanceBody is the exact reply that benched a whole z.ai account for
// five minutes: the model had no balance or package, the account was fine.
const zaiBalanceBody = `Insufficient balance or no resource package. Please recharge.`

// cloudflare1010 is the HTML a Cloudflare user-agent ban answers with. It
// is an edge block on the account's path, not a statement about its key.
const cloudflare1010 = `<!DOCTYPE html><html><head><title>api.z.ai | 403 Forbidden</title></head>` +
	`<body><h1>Error <span class="cf-error-code">1010</span></h1><p>Access denied</p></body></html>`

func TestClassifyModelDenied(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want ErrorClass
		hint QuotaClass // ParseQuotaHint's answer for the same error
	}{
		{"zai balance text, 429", &StatusError{Code: http.StatusTooManyRequests, Body: zaiBalanceBody}, ClassModelDenied, QuotaNone},
		{"zai balance json, 429", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"code":"1211","message":"Insufficient balance or no resource package. Please recharge."}}`}, ClassModelDenied, QuotaNone},
		{"no resource package, 429", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"message":"no resource package available for this model"}}`}, ClassModelDenied, QuotaNone},
		{"model_not_found, 400", &StatusError{Code: http.StatusBadRequest, Body: `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model 'x' does not exist"}}`}, ClassModelDenied, QuotaNone},
		{"does not exist, 400", &StatusError{Code: http.StatusBadRequest, Body: `{"error":{"message":"model ` + "`mystery-9`" + ` does not exist","type":"invalid_request_error"}}`}, ClassModelDenied, QuotaNone},
		{"codex catalog scope, 400", &StatusError{Code: http.StatusBadRequest, Body: `{"detail":"The 'gpt-nope' model is not supported when using Codex with a ChatGPT account.","error":{"type":"invalid_request_error","code":"model_not_found","message":"The 'gpt-nope' model is not supported when using Codex with a ChatGPT account."}}`}, ClassModelDenied, QuotaNone},
		{"a spent window is still quota", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":1760003600}}`}, ClassQuota, QuotaWindow},
		{"zai 1308 is still quota", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"code":"1308","message":"Usage limit reached for glm-5.4"}}`}, ClassQuota, QuotaWindow},
		{"unmarked 429 is still quota", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"message":"slow down"}}`}, ClassQuota, QuotaGeneric},
		{"a long prompt is the caller's fault", &StatusError{Code: http.StatusBadRequest, Body: `{"error":{"message":"prompt has 1052896 tokens, but the model context is 524288","type":"invalid_request_error","code":"context_length_exceeded"}}`}, ClassClient, QuotaNone},
		{"a request-scoped capability note is not a model denial", &StatusError{Code: http.StatusBadRequest, Body: `{"error":{"message":"tools are not supported when using streaming"}}`}, ClassClient, QuotaNone},
		{"invalid_grant stays auth", &StatusError{Code: http.StatusBadRequest, Body: `{"error":{"error":"invalid_grant","error_description":"The refresh token is invalid"}}`}, ClassAuth, QuotaNone},
	}
	now := time.Unix(1_760_000_000, 0).UTC()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got != tc.want {
				t.Fatalf("Classify = %v, want %v", got, tc.want)
			}
			if got := ParseQuotaHint(tc.err, now).Class; got != tc.hint {
				t.Fatalf("ParseQuotaHint class = %v, want %v", got, tc.hint)
			}
		})
	}
	// The plain-error path is untouched: a denial is not a credential failure.
	if AuthFailure(&StatusError{Code: http.StatusTooManyRequests, Body: zaiBalanceBody}) {
		t.Fatal("a model denial read as a credential failure")
	}
}

func TestClassifyForbiddenByBodyShape(t *testing.T) {
	cases := []struct {
		name string
		body string
		want ErrorClass
	}{
		{"cloudflare 1010 html", cloudflare1010, ClassTransient},
		{"bare 403 with no body", "", ClassTransient},
		{"plain unauthorized", "Unauthorized", ClassAuth},
		{"oauth unauthorized json", `{"error":"unauthorized","error_description":"Invalid access token"}`, ClassAuth},
		{"anthropic authentication_error", `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, ClassAuth},
		{"openai invalid_api_key", `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`, ClassAuth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := &StatusError{Code: http.StatusForbidden, Body: tc.body}
			if got := Classify(err); got != tc.want {
				t.Fatalf("Classify(403) = %v, want %v", got, tc.want)
			}
			if got := AuthFailure(err); got != (tc.want == ClassAuth) {
				t.Fatalf("AuthFailure = %v, want %v", got, tc.want == ClassAuth)
			}
		})
	}
	// A 401 is a credential failure whatever the body says; a 403 with a
	// quota body is neither auth nor quota.
	if got := Classify(&StatusError{Code: http.StatusUnauthorized}); got != ClassAuth {
		t.Fatalf("bare 401 = %v, want auth", got)
	}
	if got := Classify(&StatusError{Code: http.StatusForbidden, Body: `{"error":{"type":"usage_limit_reached"}}`}); got != ClassTransient {
		t.Fatalf("403 usage_limit body = %v, want transient", got)
	}
}

func TestClassifyPaymentRequiredIsQuota(t *testing.T) {
	err := &StatusError{Code: http.StatusPaymentRequired, Body: `{"error":{"code":"1113","message":"Balance is insufficient."}}`}
	if got := Classify(err); got != ClassQuota {
		t.Fatalf("Classify(402) = %v, want quota", got)
	}
	// A 402 carries no window: the pool benches the configured cooldown.
	if hint := ParseQuotaHint(err, time.Now()); hint.Class != QuotaNone || !hint.RetryAt.IsZero() {
		t.Fatalf("ParseQuotaHint(402) = %+v, want none", hint)
	}
	if got := ErrorCode(err); got != ErrorCodeUpstreamRejected {
		t.Fatalf("ErrorCode(402) = %q", got)
	}
}

// codexWeeklyLimitError is a weekly-capped account's 429: the spent
// window's reset in seconds on the error object, and a millisecond copy
// of every window under rate_limits. The primary window's copy names a
// reset five days earlier than the one that ran out.
func codexWeeklyLimitError(now time.Time) *StatusError {
	orig := now.Add(5 * 24 * time.Hour)
	other := now.Add(72*time.Hour).Unix()*1000 + 7
	return &StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"type":"usage_limit_reached","plan_type":"plus","resets_at":` + strconv.FormatInt(orig.Unix(), 10) +
			`,"rate_limits":{"primary_window":{"used_percent":12,"resets_at":` + strconv.FormatInt(other, 10) +
			`},"secondary_window":{"used_percent":100,"resets_at":` + strconv.FormatInt(orig.Unix()*1000+250, 10) + `}}}}`,
	}
}

// Map iteration order is random: run the same body many times and every
// answer must be the exhausted window's own reset.
func TestParseQuotaHintPrefersTheExhaustedWindowDeterministically(t *testing.T) {
	now := resetNow
	want := now.Add(5 * 24 * time.Hour)
	se := codexWeeklyLimitError(now)
	for i := 0; i < 200; i++ {
		hint := ParseQuotaHint(se, now)
		if hint.Class != QuotaWindow || !hint.RetryAt.Equal(want) {
			t.Fatalf("run %d: hint = %+v, want the weekly reset %v every time", i, hint, want)
		}
	}

	// A body with only a window copy still selects it: the walk answers
	// whenever the error object named no reset of its own.
	secondary := now.Add(3*time.Hour).Unix()*1000 + 250
	only := &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","rate_limits":{"secondary_window":{"used_percent":100,"resets_at":` +
		strconv.FormatInt(secondary, 10) + `}}}}`}
	if hint := ParseQuotaHint(only, now); !hint.RetryAt.Equal(now.Add(3*time.Hour + 250*time.Millisecond)) {
		t.Fatalf("only-secondary body: RetryAt = %v, want the secondary reset", hint.RetryAt)
	}

	// The error object's value decides even when it is unusable: the
	// window copies never replace it, or a just-rolled 5-hour window would
	// bench an account until its weekly reset.
	past := &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached","resets_at":"soon","rate_limits":{"secondary_window":{"resets_at":` +
		strconv.FormatInt(secondary, 10) + `}}}}`}
	if hint := ParseQuotaHint(past, now); !hint.RetryAt.IsZero() {
		t.Fatalf("an unusable primary reset fell back to a window copy: %v", hint.RetryAt)
	}
	garbage := `{"error":{"type":"usage_limit_reached","resets_at":"soon","rate_limits":{"secondary_window":{"resets_at":"soon"}}}}`
	if hint := ParseQuotaHint(&StatusError{Code: http.StatusTooManyRequests, Body: garbage}, now); !hint.RetryAt.IsZero() {
		t.Fatalf("garbage resets produced %v", hint.RetryAt)
	}
}

func TestAbsoluteResetReadsSecondsAndMilliseconds(t *testing.T) {
	at := time.Unix(1_760_000_000, 0).UTC()
	for _, tc := range []struct {
		name string
		v    any
		want time.Time
	}{
		{"seconds", float64(1_760_000_000), at},
		{"seconds string", "1760000000", at},
		{"milliseconds", float64(1_760_000_000_250), at.Add(250 * time.Millisecond)},
		{"milliseconds string", "1760000000250", at.Add(250 * time.Millisecond)},
		{"rfc3339", at.Format(time.RFC3339), at},
		{"a relative duration is not an instant", float64(4210), time.Time{}},
		{"zero", float64(0), time.Time{}},
	} {
		if got := absoluteReset(tc.v); !got.Equal(tc.want) && !(got.IsZero() && tc.want.IsZero()) {
			t.Errorf("%s: absoluteReset(%v) = %v, want %v", tc.name, tc.v, got, tc.want)
		}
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
		{"matching email case insensitive", "codex-a", "codex-a", "Dana@Example.com", "s1", "dana@example.com", "s2", false},
		{"different email rejected", "codex-a", "codex-b", "dana@example.com", "s1", "lee@example.com", "s1", true},
		{"matching subject when email absent", "codex-a", "codex-a", "", "acct_1", "", "acct_1", false},
		{"different subject when email absent", "codex-a", "codex-b", "", "acct_1", "", "acct_2", true},
		{"missing prior file matching slug", "codex-dana", "codex-dana", "", "", "dana@example.com", "acct_1", false},
		{"missing prior file wrong slug", "codex-dana", "codex-lee", "", "", "lee@example.com", "acct_2", true},
		{"missing prior file custom non-prefixed id", "work", "codex-dana", "", "", "dana@example.com", "acct_1", false},
		{"hand-named id matches existing email", "main", "codex-dana", "dana@example.com", "", "dana@example.com", "", false},
		{"hand-named id rejects wrong email", "main", "codex-lee", "dana@example.com", "", "lee@example.com", "", true},
		{"new login without identity claims allowed", "grok-lee", "grok", "lee@example.com", "u1", "", "", false},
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
