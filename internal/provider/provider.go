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
	"net"
	"net/http"
	"strings"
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

// StatusError is an upstream HTTP failure.
type StatusError struct {
	Code    int
	Body    string
	Headers http.Header
}

// IsRequestThrottle reports whether an upstream error is a short-lived
// per-minute request-cap rejection rather than a spent quota window: the
// account simply sent too many requests in one minute and the cap clears
// on its own. The known shape is z.ai's 429 code 1302 ("Rate limit
// reached for requests"); a spent 5h/weekly quota window (codex reset
// headers, z.ai 1308) never matches.
func IsRequestThrottle(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusTooManyRequests {
		return false
	}
	return strings.Contains(se.Body, `"1302"`) ||
		strings.Contains(se.Body, "Rate limit reached for requests")
}

func (e *StatusError) Error() string {
	summary := e.Body
	if len(summary) > 300 {
		summary = summary[:300] + "..."
	}
	return fmt.Sprintf("upstream status %d: %s", e.Code, summary)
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

// HasClass reports whether err (or its message) indicates a given class for
// non-StatusError failures such as OAuth invalid_grant.
func AuthFailure(err error) bool {
	if err == nil {
		return false
	}
	if se, ok := err.(*StatusError); ok {
		return Classify(se) == ClassAuth
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid_grant") || strings.Contains(msg, "unauthorized")
}
