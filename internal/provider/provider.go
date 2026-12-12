// Package provider defines the contract every subscription protocol
// implements for Hangar. Each provider owns its login flow, token refresh,
// model list and wire translation to and from its native protocol; the pool
// sees only accounts, picks one per request, and hands it to the provider.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Face identifies the client-facing API dialect of a request.
type Face string

const (
	// FaceChatCompletions is the OpenAI /v1/chat/completions dialect.
	FaceChatCompletions Face = "chat/completions"
	// FaceResponses is the OpenAI /v1/responses dialect (used by codex CLI).
	FaceResponses Face = "responses"
	// FaceMessages is the Anthropic /v1/messages dialect.
	FaceMessages Face = "messages"
)

// Account is the pool-facing identity of one logged-in subscription account.
type Account struct {
	ID       string // unique id in config
	Provider string // "codex", "claude", ...
	Label    string
	AuthFile string // credentials file inside DataDir
}

// Request is one client request in the client's own wire format. Providers
// translate Body to their native protocol and translate the reply back to
// the same face.
type Request struct {
	Face   Face
	Model  string
	Stream bool
	Body   []byte
	Header http.Header
}

// WindowLimit is one upstream usage-limit window (e.g. the 5h rolling
// window or the weekly cap) as reported in response headers.
type WindowLimit struct {
	PercentUsed     float64 `json:"percent_used"`
	WindowSeconds   int     `json:"window_seconds"`
	ResetsInSeconds int     `json:"resets_in_seconds"`
}

// UsageWindow is one normalized provider usage-limit window. Unlike the
// legacy Primary/Secondary pair it is named and variable in count: OpenCode
// Go reports rolling + weekly + monthly, ZAI reports a 5-hour token window
// (plus a weekly one on plans that have it), Grok reports a weekly billing
// period, and Codex keeps its 5-hour + weekly pair.
//
// ResetsAt is the absolute rollover time when the upstream reports one;
// ResetsInSeconds remains the fallback for header-captured windows (Codex)
// that only carry a relative reset.
type UsageWindow struct {
	Key             string     `json:"key"`   // stable id: rolling, weekly, monthly, 5-hour, ...
	Label           string     `json:"label"` // human name: Rolling, Weekly, 5-hour window
	PercentUsed     float64    `json:"percent_used"`
	WindowSeconds   int        `json:"window_seconds,omitempty"`
	ResetsAt        *time.Time `json:"resets_at,omitempty"`
	ResetsInSeconds int        `json:"resets_in_seconds,omitempty"`
}

// RateLimitSnapshot captures the usage-limit windows an upstream reported
// on one response head. Upstreams send these headers on every 200 (not
// just 429s), so a fresh snapshot rides each request; nil until the first
// capture.
//
// Windows is the normalized multi-window view used by the panel's Quota
// card. Primary/Secondary stay exactly as captured so existing history
// records and codex clients keep their contract.
type RateLimitSnapshot struct {
	Primary    *WindowLimit  `json:"primary,omitempty"`   // e.g. the 5h window
	Secondary  *WindowLimit  `json:"secondary,omitempty"` // e.g. the weekly window
	CapturedAt time.Time     `json:"captured_at"`
	Windows    []UsageWindow `json:"windows,omitempty"`
}

// Response is a provider reply already translated back to the client's face.
// Body is either a complete JSON document or an SSE stream, matching
// ContentType. The caller must close Body. RateLimits carries the upstream
// usage-window headers when the provider captured them. Header carries the
// upstream response head (200 replies included) so the server can relay the
// usage-window header set to clients: drivers like the codex CLI track their
// rate-limit windows — and the reset time they resume after — from these
// headers on every reply, not only errors.
type Response struct {
	Native      bool // opaque native wire: never append gateway SSE events
	Stream      bool // native endpoints may omit a Content-Type header
	StatusCode  int
	ContentType string
	Body        io.ReadCloser
	RateLimits  *RateLimitSnapshot
	Header      http.Header
}

// LoginUI surfaces human-in-the-loop login steps to whichever front-end
// (terminal or panel) is driving the login.
type LoginUI interface {
	// DeviceCode shows a verification URL and the code the user must enter
	// there. The user must approve; the provider only polls.
	DeviceCode(verificationURL, userCode string) error
	// Progress reports non-fatal progress such as "waiting for approval".
	Progress(msg string)
}

// LoginOptions parameterize a login run.
type LoginOptions struct {
	Label string
	// NoReuse marks a caller that starts a NEW login for a human (the
	// panel wizard): a usable credential already sitting in the auth
	// store must not silently answer for it, the provider has to run its
	// real interactive flow.
	NoReuse bool
	// AccountID and AuthFile, when set, target an existing account for
	// re-authentication. Key-based providers overwrite AuthFile in place
	// under AccountID instead of deriving a new id from Label; OAuth
	// providers verify the signed-in account matches the target before
	// overwriting AuthFile.
	AccountID string
	AuthFile  string
}

// LoginResult describes a freshly logged-in account so the caller can
// register it in config.yaml (the file is the truth).
type LoginResult struct {
	Provider string
	ID       string // suggested unique account id
	Label    string
	AuthFile string // credentials file, already persisted by the provider
	Email    string
	PlanType string
}

// Model is one model served by a provider account.
type Model struct {
	ID  string
	Raw json.RawMessage // provider-native model entry when available
}

// Provider is one subscription protocol (codex today, claude in M3).
type Provider interface {
	// Name returns the provider identifier used in config ("codex").
	Name() string

	// Login runs an interactive, human-approved login and persists the
	// credentials under the caller's data directory.
	Login(ctx context.Context, ui LoginUI, opts LoginOptions) (*LoginResult, error)

	// Refresh makes sure the account's stored credentials are usable,
	// refreshing tokens before they expire.
	Refresh(ctx context.Context, acct Account) error

	// Models lists the models available to the account.
	Models(ctx context.Context, acct Account) ([]Model, error)

	// Execute translates req to the native protocol, runs it on acct and
	// returns the reply translated back to req.Face.
	Execute(ctx context.Context, acct Account, req *Request) (*Response, error)
}

// TokenSource is an optional Provider capability: handing out a usable
// OAuth bearer token for one of its accounts. The cliproxy-compatible
// management surface (see internal/server/management.go) uses it to call
// provider usage endpoints as the account. Implementers back it with their
// existing per-account token cache + refresh machinery — it introduces no
// separate token storage.
type TokenSource interface {
	// AccessToken returns a ready-to-use bearer token plus the account-id
	// claim riding the credential (codex: the chatgpt workspace id; ""
	// when the provider has no such notion), refreshing first when the
	// stored token is near expiry.
	AccessToken(ctx context.Context, acct Account) (token, accountID string, err error)
}

// CredentialInvalidator is an optional Provider capability for clients that
// cache per-account credentials or auth-dependent catalog entries in memory.
// The server invokes it after re-authenticating an account so subsequent
// requests immediately use the refreshed credential.
type CredentialInvalidator interface {
	InvalidateCredentials(authFile string)
}

// StatusError is an upstream HTTP failure. Body is the upstream's raw reply
// and is relayed to the client unchanged; it is never used as telemetry.
type StatusError struct {
	Code    int
	Body    string
	Headers http.Header
}

// Error is a bounded summary safe for logs and stored error text: the
// status and the fixed error code, never any part of the upstream body.
func (e *StatusError) Error() string {
	return fmt.Sprintf("upstream status %d (%s)", e.Code, ErrorCode(e))
}

// StatusCode returns the upstream HTTP status carried by err, or 0 when
// err is not an upstream status failure.
func StatusCode(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// ---- error taxonomy ----

// Fixed error codes, bounded and safe for telemetry. They are the only
// strings Hangar records for a failure; upstream bodies, wrapped error text
// and provider names never reach a log or a stored row.
const (
	ErrorCodeInvalidKey          = "invalid_key"
	ErrorCodeKeyRateLimited      = "key_rate_limited"
	ErrorCodeModelHidden         = "model_hidden"
	ErrorCodeModelOutOfScope     = "model_out_of_scope"
	ErrorCodeInvalidRequest      = "invalid_request"
	ErrorCodeNoAccounts          = "no_accounts"
	ErrorCodeUpstreamRejected    = "upstream_rejected"
	ErrorCodeUpstreamUnavailable = "upstream_unavailable"
	ErrorCodeUpstreamStream      = "upstream_stream_failed"
	ErrorCodeMissingTerminal     = "missing_terminal"
	ErrorCodeClientCancelled     = "client_cancelled"
	ErrorCodeServerShutdown      = "server_shutdown"
	ErrorCodeInternal            = "internal_error"
)

// ErrorCode maps an error to one of the fixed telemetry codes above. It is
// total: unknown errors become ErrorCodeInternal.
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ErrorCodeClientCancelled
	}
	if errors.Is(err, ErrEmptyStream) {
		return ErrorCodeUpstreamStream
	}
	var te *TransientError
	if errors.As(err, &te) {
		return ErrorCodeUpstreamUnavailable
	}
	var se *StatusError
	if errors.As(err, &se) {
		if se.Code >= 500 {
			return ErrorCodeUpstreamUnavailable
		}
		return ErrorCodeUpstreamRejected
	}
	var network net.Error
	if errors.As(err, &network) {
		return ErrorCodeUpstreamUnavailable
	}
	if AuthFailure(err) {
		return ErrorCodeUpstreamRejected
	}
	return ErrorCodeInternal
}

// QuotaClass normalizes the meaning of an upstream 429.
type QuotaClass int

const (
	// QuotaNone marks a failure that is not an upstream 429.
	QuotaNone QuotaClass = iota
	// QuotaWindow marks an explicitly spent usage window (codex
	// usage_limit_reached, z.ai 1308, insufficient_quota).
	QuotaWindow
	// QuotaThrottle marks short request shaping (rate_limit_error, z.ai
	// 1302, documented request-limit text, or a reset within 15 minutes).
	QuotaThrottle
	// QuotaGeneric marks a 429 with no usable meaning.
	QuotaGeneric
)

// String renders the class for errors and logs.
func (q QuotaClass) String() string {
	switch q {
	case QuotaWindow:
		return "window"
	case QuotaThrottle:
		return "throttle"
	case QuotaGeneric:
		return "generic"
	default:
		return "none"
	}
}

// Quota timing policy shared by the pool and the provider clients.
const (
	// ShortThrottleMax is the longest upstream-announced wait still read as
	// request shaping rather than a spent window.
	ShortThrottleMax = 15 * time.Minute
	// MaxResetHorizon bounds an accepted absolute reset. Anything further
	// out is treated as an unusable hint.
	MaxResetHorizon = 31 * 24 * time.Hour
	// DefaultThrottleWait is the throttle bench when the upstream names no
	// reset of its own.
	DefaultThrottleWait = 30 * time.Second
)

// QuotaHint is the normalized meaning of an upstream 429: whether a usage
// window is exhausted or the account is merely being throttled, and when
// the constraint clears.
type QuotaHint struct {
	Class   QuotaClass
	RetryAt time.Time // zero = the upstream gave no usable reset
}

// IsRequestThrottle reports whether an upstream error is a short-lived
// request-cap rejection rather than a spent quota window: the account sent
// too many requests and the cap clears on its own. A spent window (codex
// usage_limit_reached, z.ai 1308) never matches.
func IsRequestThrottle(err error) bool {
	return ParseQuotaHint(err, time.Now()).Class == QuotaThrottle
}

// ParseQuotaHint classifies an upstream 429 and extracts the reset it
// advertises. A non-429 error returns QuotaNone. Past, malformed and
// too-distant hints are rejected; the caller falls back to its configured
// cooldown when RetryAt is zero.
func ParseQuotaHint(err error, now time.Time) QuotaHint {
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusTooManyRequests {
		return QuotaHint{}
	}
	body := strings.ToLower(se.Body)
	window := containsAny(body, windowMarkers)
	throttle := containsAny(body, throttleMarkers)

	retryAfter := retryAfterHint(se.Headers, now)
	absAt, relAt := scanResetHints(se.Body, now)
	bodyAbs := usableReset(now, absAt)
	bodyRel := usableReset(now, relAt)
	headerWindow := usableReset(now, epochResetAt(se.Headers, codexResetAtNames...))
	if headerWindow.IsZero() {
		headerWindow = usableReset(now, relativeResetAt(se.Headers, now, codexResetSecondsNames...))
	}
	if headerWindow.IsZero() {
		headerWindow = usableReset(now, relativeResetAt(se.Headers, now, tokenResetNames...))
	}
	requestReset := relativeResetAt(se.Headers, now, requestResetNames...)
	tokenReset := usableReset(now, relativeResetAt(se.Headers, now, tokenResetNames...))

	switch {
	case window:
		// Explicit window reset, then Retry-After, then any other known
		// exhausted-window reset; the pool supplies the configured
		// cooldown when all are absent.
		return QuotaHint{Class: QuotaWindow, RetryAt: firstReset(now, bodyAbs, headerWindow, retryAfter, bodyRel)}
	case throttle:
		at := firstReset(now, retryAfter, requestReset, tokenReset, bodyRel)
		if at.IsZero() {
			at = now.Add(DefaultThrottleWait)
		}
		return QuotaHint{Class: QuotaThrottle, RetryAt: at}
	default:
		// Unmarked 429: only a short hint reclassifies it as shaping.
		at := firstReset(now, retryAfter, requestReset, bodyRel)
		if !at.IsZero() && at.Sub(now) <= ShortThrottleMax {
			return QuotaHint{Class: QuotaThrottle, RetryAt: at}
		}
		return QuotaHint{Class: QuotaGeneric}
	}
}

// Markers are matched against a lowercased body. They are deliberately
// narrow: a 429 that matches neither stays generic.
var (
	windowMarkers = []string{
		"usage_limit_reached",
		"usage limit reached",
		"insufficient_quota",
		`"code":"1308"`,
		`"code": "1308"`,
	}
	throttleMarkers = []string{
		"rate_limit_error",
		"rate limit reached for requests",
		"rate limit exceeded",
		"too many requests",
		"requests per minute",
		`"code":"1302"`,
		`"code": "1302"`,
	}
)

// Reset header dialects: codex absolute/relative window resets, the
// OpenAI-compatible request/token reset durations.
var (
	codexResetAtNames = []string{
		"X-Codex-Primary-Reset-At",
		"X-Codex-Secondary-Reset-At",
	}
	codexResetSecondsNames = []string{
		"X-Codex-Primary-Reset-After-Seconds",
		"X-Codex-Primary-Window-Resets-In-Seconds",
		"X-Codex-Secondary-Reset-After-Seconds",
		"X-Codex-Secondary-Window-Resets-In-Seconds",
	}
	requestResetNames = []string{"X-Ratelimit-Reset-Requests"}
	tokenResetNames   = []string{"X-Ratelimit-Reset-Tokens"}
)

func containsAny(body string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(body, m) {
			return true
		}
	}
	return false
}

// usableReset rejects a hint that is unset, already past (allowing one
// second of clock skew) or further out than MaxResetHorizon.
func usableReset(now, at time.Time) time.Time {
	if at.IsZero() || at.Before(now.Add(-time.Second)) || at.Sub(now) > MaxResetHorizon {
		return time.Time{}
	}
	return at
}

// firstReset returns the first usable instant among the candidates.
func firstReset(now time.Time, candidates ...time.Time) time.Time {
	for _, at := range candidates {
		if at = usableReset(now, at); !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

// scanResetHints walks a bounded JSON body for reset keys and returns the
// first absolute instant and the first relative duration it finds.
// Absolute values are epoch seconds (numbers or numeric strings) or
// RFC3339; relative values are seconds.
func scanResetHints(body string, now time.Time) (abs, rel time.Time) {
	if body == "" || (body[0] != '{' && body[0] != '[') {
		return time.Time{}, time.Time{}
	}
	var doc any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return time.Time{}, time.Time{}
	}
	nodes := 0
	walkResetHints(doc, 0, &nodes, now, &abs, &rel)
	return abs, rel
}

func walkResetHints(v any, depth int, nodes *int, now time.Time, abs, rel *time.Time) {
	if depth > 5 || *nodes > 256 {
		return
	}
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			if *nodes++; *nodes > 256 {
				return
			}
			switch strings.ToLower(key) {
			case "resets_at", "reset_at":
				if abs.IsZero() {
					*abs = absoluteReset(child)
				}
			case "reset_after_seconds", "resets_in_seconds":
				if rel.IsZero() {
					*rel = relativeReset(child, now)
				}
			}
			walkResetHints(child, depth+1, nodes, now, abs, rel)
		}
	case []any:
		for _, child := range value {
			if *nodes++; *nodes > 256 {
				return
			}
			walkResetHints(child, depth+1, nodes, now, abs, rel)
		}
	}
}

func absoluteReset(v any) time.Time {
	switch value := v.(type) {
	case float64:
		if value > 1e9 {
			return time.Unix(int64(value), 0).UTC()
		}
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && n > 1e9 {
			return time.Unix(int64(n), 0).UTC()
		}
		if at, err := time.Parse(time.RFC3339, strings.TrimSpace(value)); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func relativeReset(v any, now time.Time) time.Time {
	var secs float64
	switch value := v.(type) {
	case float64:
		secs = value
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return time.Time{}
		}
		secs = n
	default:
		return time.Time{}
	}
	if secs <= 0 {
		return time.Time{}
	}
	return now.Add(time.Duration(secs * float64(time.Second)))
}

// ErrEmptyStream marks a 200 reply whose body carried zero bytes/events:
// upstream accepted the request but delivered nothing. Treated as transient
// (fail over per request; the serving account keeps its session binding).
var ErrEmptyStream = errors.New("upstream returned an empty stream")

// TransientError wraps a non-HTTP failure (e.g. connection reset before the
// first byte) so the pool fails over per request instead of 502-ing.
type TransientError struct{ Err error }

func (e *TransientError) Error() string { return e.Err.Error() }
func (e *TransientError) Unwrap() error { return e.Err }

// ErrorClass guides pool failover decisions.
type ErrorClass int

const (
	// ClassUnknown errors get no special handling.
	ClassUnknown ErrorClass = iota
	// ClassTransient errors (408/5xx/empty stream) fail over per request.
	ClassTransient
	// ClassQuota errors (429) cool the account down and rebind.
	ClassQuota
	// ClassAuth errors (401/403/invalid_grant) cool the account down and
	// require re-auth.
	ClassAuth
	// ClassClient errors (other 4xx) are the caller's fault; no failover.
	ClassClient
)

// Classify inspects an error and returns its failover class.
func Classify(err error) ErrorClass {
	if errors.Is(err, ErrEmptyStream) {
		return ClassTransient
	}
	var te *TransientError
	if errors.As(err, &te) {
		return ClassTransient
	}
	var se *StatusError
	if !errors.As(err, &se) {
		var network net.Error
		if errors.As(err, &network) {
			return ClassTransient
		}
		// OAuth failures from refresh paths arrive as plain errors; the
		// spec puts invalid_grant in the auth class (bench + rebind).
		if AuthFailure(err) {
			return ClassAuth
		}
		return ClassUnknown
	}
	// OAuth invalid_grant arrives as 400 with a JSON error body; it means the
	// account must re-auth, not that the caller sent a bad request.
	if se.Code == http.StatusBadRequest && strings.Contains(strings.ToLower(se.Body), "invalid_grant") {
		return ClassAuth
	}
	switch se.Code {
	case http.StatusTooManyRequests:
		return ClassQuota
	case http.StatusUnauthorized, http.StatusForbidden:
		return ClassAuth
	case http.StatusRequestTimeout:
		return ClassTransient
	}
	if se.Code >= 500 {
		return ClassTransient
	}
	if se.Code >= 400 {
		return ClassClient
	}
	return ClassUnknown
}

// String renders the class for logs.
func (c ErrorClass) String() string {
	switch c {
	case ClassTransient:
		return "transient"
	case ClassQuota:
		return "quota"
	case ClassAuth:
		return "auth"
	case ClassClient:
		return "client"
	default:
		return "unknown"
	}
}

// AuthFailure reports whether err indicates a credential failure rather
// than a request or upstream problem. Status errors are classified from
// their bounded fields and body; other errors (OAuth plain errors) are
// matched on their message.
func AuthFailure(err error) bool {
	if err == nil {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		return Classify(se) == ClassAuth
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid_grant") || strings.Contains(msg, "unauthorized")
}

// ---- credential lifecycle events ----

// Auth event names and their fixed codes. Both are logged at WARN with
// account_id, provider and error_code; nothing from the auth file or the
// vendor reply is attached.
const (
	AuthPersistFailed  = "auth_persist_failed"
	AuthRefreshFailed  = "auth_refresh_failed"
	AuthWriteErrorCode = "credential_write_failed"
	AuthRefreshErrCode = "credential_refresh_failed"

	authEventInterval = 5 * time.Minute
)

// AuthEventLog throttles identical credential failures to one WARN per
// account per event every five minutes; a later success re-arms it. It is
// safe for concurrent use and is embedded by the provider clients that
// refresh and persist OAuth tokens.
type AuthEventLog struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// Failed logs event (AuthPersistFailed or AuthRefreshFailed) unless the
// same account failed with the same event within the last five minutes.
// An empty account id still logs: the event itself is the signal.
func (l *AuthEventLog) Failed(logger *slog.Logger, providerID, accountID, event, code string) {
	if logger == nil {
		logger = slog.Default()
	}
	key := event + "\x00" + accountID
	now := time.Now()
	l.mu.Lock()
	if l.last == nil {
		l.last = make(map[string]time.Time)
	}
	if last, ok := l.last[key]; ok && now.Sub(last) < authEventInterval {
		l.mu.Unlock()
		return
	}
	l.last[key] = now
	l.mu.Unlock()

	attrs := []any{"provider", providerID, "error_code", code}
	if accountID != "" {
		attrs = append([]any{"account_id", accountID}, attrs...)
	}
	logger.Warn(event, attrs...)
}

// Cleared re-arms the throttle after a successful persist or refresh.
func (l *AuthEventLog) Cleared(accountID string, events ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, event := range events {
		delete(l.last, event+"\x00"+accountID)
	}
}

// AccountIDFromAuthFile derives the stable account id a provider client can
// attach to an auth event without config access: the auth file's base name
// without its extension. Hangar stores accounts as dataDir/<id>.json.
func AccountIDFromAuthFile(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}
