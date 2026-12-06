package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// Request telemetry and lifecycle.
//
// One inference request is traced end to end: the outer middleware mints the
// correlation id, handlers fill the request-scoped state below and record
// their usage event through recordEvent, and the middleware completes that
// event exactly once (outcome, usage state, error code, attempt count) before
// emitting one request_completed line. Non-inference traffic gets one
// http_request line instead.
//
// The same middleware owns the request id rules: the id is generated locally
// (a caller-supplied X-Request-Id is never trusted or correlated), echoed on
// every response, and kept away from provider requests. A vendor
// X-Request-Id on the reply is preserved as X-Upstream-Request-Id.

// errServerShutdown is the cancellation cause carried by every request whose
// context the server root cancelled during a drain. It is distinct from a
// client disconnect so the relay can record "interrupted" instead of
// "cancelled".
var errServerShutdown = errors.New("server: shutdown")

// nonStreamDeadline bounds one non-streaming inference request end to end
// (upstream execution plus reading the response body). Streaming replies are
// governed by client and serve cancellation once the head is committed.
const nonStreamDeadline = 120 * time.Second

// requestIDBytes is the entropy behind one request id: 16 bytes -> 32 hex.
const requestIDBytes = 16

// newRequestID mints "req_" plus 32 lowercase hex characters.
func newRequestID() string {
	var buf [requestIDBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand failing is unrecoverable in practice; a monotonic
		// fallback still gives every request a distinct correlation id.
		return "req_" + hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405.000000000")))
	}
	return "req_" + hex.EncodeToString(buf[:])
}

// telemetryKey scopes the one requestTelemetry of a request.
type telemetryKey struct{}

// withTelemetry attaches t to the request context.
func withTelemetry(ctx context.Context, t *requestTelemetry) context.Context {
	return context.WithValue(ctx, telemetryKey{}, t)
}

// telemetryFrom returns the request telemetry, or nil outside the middleware.
func telemetryFrom(ctx context.Context) *requestTelemetry {
	t, _ := ctx.Value(telemetryKey{}).(*requestTelemetry)
	return t
}

// requestIDFromContext is the one correlation id accessor: admin audit events,
// SSE logs and handlers all read it here.
func requestIDFromContext(ctx context.Context) string {
	if t := telemetryFrom(ctx); t != nil {
		return t.ID()
	}
	return ""
}

// inferenceFace maps one request to the proxy face it targets. It reports
// whether the request is an in-scope inference attempt (the only traffic that
// produces a usage event) and the face name recorded with it.
func inferenceFace(method, path string, upgrade bool) (string, bool) {
	if method == http.MethodPost {
		switch path {
		case "/v1/chat/completions":
			return string(provider.FaceChatCompletions), true
		case "/v1/responses":
			return string(provider.FaceResponses), true
		case "/v1/messages":
			return string(provider.FaceMessages), true
		}
	}
	if method == http.MethodGet && path == "/v1/responses" && upgrade {
		return string(provider.FaceResponses), true
	}
	return "", false
}

// requestTelemetry is the request-scoped state the middleware records at
// completion. Handlers fill it; the mutex keeps the websocket relay's writes
// safe against the middleware's final read.
type requestTelemetry struct {
	mu sync.Mutex

	id        string
	started   time.Time
	face      string
	inference bool

	model  string
	stream bool
	ws     bool

	keyName string

	rejectCode string
	cancelled  bool
	shutdown   bool
	panicked   bool
	recorded   bool

	httpStatus int

	attemptCount *int

	event         usage.Event
	tokensPresent bool

	// monitor derives first-token/generation timing and terminal evidence
	// from the bytes actually written to the client.
	monitor *usage.StreamMonitor
}

// newRequestTelemetry starts the trace for one request.
func newRequestTelemetry(id string, face string, inference bool) *requestTelemetry {
	t := &requestTelemetry{id: id, started: time.Now(), face: face, inference: inference}
	if inference {
		// HTTP inference counts executions; a websocket connection does not.
		zero := 0
		t.attemptCount = &zero
	}
	return t
}

// ID returns the server-minted request id.
func (t *requestTelemetry) ID() string {
	if t == nil {
		return ""
	}
	return t.id
}

// Started is the middleware entry instant (monotonic): the origin every
// timing measurement uses.
func (t *requestTelemetry) Started() time.Time { return t.started }

// Face returns the recorded face name.
func (t *requestTelemetry) Face() string { return t.face }

// prepare records the decoded request shape once the handler has read the
// body. A supported streaming dialect starts the write monitor.
func (t *requestTelemetry) prepare(model string, stream bool, keyName string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.model = model
	t.stream = stream
	if keyName != "" {
		t.keyName = keyName
	}
	if stream && t.monitor == nil {
		if dialect := usage.DialectForFace(t.face); dialect.Known() {
			t.monitor = usage.NewStreamMonitor(t.started, dialect)
		}
	}
}

// observeWrite folds one successful client write into the stream monitor.
func (t *requestTelemetry) observeWrite(p []byte, at time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	monitor := t.monitor
	t.mu.Unlock()
	if monitor != nil {
		monitor.ObserveWrite(p, at)
	}
}

// markWebsocket records that the request was accepted as a websocket relay.
func (t *requestTelemetry) markWebsocket(keyName string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ws = true
	t.face = "responses-ws"
	t.stream = true
	t.keyName = keyName
	t.attemptCount = nil // connection-level event: no inference executions
	t.httpStatus = http.StatusSwitchingProtocols
}

// markRejected records a pre-pool refusal with its usage error code.
func (t *requestTelemetry) markRejected(code string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rejectCode == "" {
		t.rejectCode = code
	}
}

// markCancelled records a client abort.
func (t *requestTelemetry) markCancelled() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.cancelled = true
	t.mu.Unlock()
}

// markShutdown records a server drain that interrupted the request.
func (t *requestTelemetry) markShutdown() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.shutdown = true
	t.mu.Unlock()
}

// setAttempts records the actual number of pool executions.
func (t *requestTelemetry) setAttempts(n int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if n < 0 {
		n = 0
	}
	value := n
	t.attemptCount = &value
}

// record stores the usage event a handler assembled. The middleware completes
// and records it once, so handlers must call this instead of recording.
func (t *requestTelemetry) record(ev usage.Event, tokensPresent bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.event = ev
	t.recorded = true
	t.tokensPresent = tokensPresent || ev.InputTok > 0 || ev.OutputTok > 0 ||
		ev.CachedTok > 0 || ev.ReasoningTok > 0 || ev.CacheWriteTok > 0
}

// finalize derives the v7 classification and the final usage event. committed
// is the response head the wrapper observed (0 when nothing was written).
func (t *requestTelemetry) finalize(committed int) (usage.Event, usage.Telemetry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	ev := t.event
	ev.Time = t.started
	if ev.Face == "" {
		ev.Face = t.face
	}
	if ev.Model == "" {
		ev.Model = t.model
	}
	if ev.KeyName == "" {
		ev.KeyName = t.keyName
	}
	ev.Stream = t.stream
	ev.RequestID = t.id
	ev.EventID = t.id

	if t.attemptCount != nil {
		ev.AttemptCount = t.attemptCount
		ev.Attempts = *t.attemptCount
	} else if ev.Attempts > 0 {
		n := ev.Attempts
		ev.AttemptCount = &n
	} else {
		ev.AttemptCount = nil
		ev.Attempts = 0
	}

	httpStatus := t.httpStatus
	if httpStatus == 0 {
		httpStatus = committed
	}
	status := ev.Status
	if status == 0 {
		status = httpStatus
	}
	if status == 0 && !t.cancelled && !t.shutdown && !t.panicked && t.rejectCode == "" {
		// A quiet normal handler with no header wrote nothing weird: 200.
		status = http.StatusOK
	}
	if httpStatus == 0 && !t.ws {
		httpStatus = status
	}

	cls := usage.Classification{
		Rejected:      t.rejectCode != "",
		RejectCode:    t.rejectCode,
		Cancelled:     t.cancelled || status == statusClientClosed,
		Shutdown:      t.shutdown,
		WS:            t.ws,
		Status:        status,
		HTTPStatus:    httpStatus,
		ErrorKind:     ev.ErrorKind,
		Streamed:      t.monitor != nil,
		UsageReported: t.tokensPresent,
	}
	if t.monitor != nil {
		cls.Dialect = t.monitor.Dialect()
		cls.Observed = t.monitor.Observed()
		cls.Terminal = t.monitor.Terminal()
		cls.TerminalFailed = t.monitor.TerminalFailed()
		cls.UsageReported = cls.UsageReported || t.monitor.UsageReported()
		if reason := t.monitor.TerminalReason(); reason != "" && ev.Finish == "" {
			ev.Finish = usage.NormalizeFinishReason(reason)
		}
	}
	if t.panicked {
		cls.ErrorKind = "unknown"
	}

	tel := usage.Classify(cls)
	ev.Status = tel.Status
	ev.Outcome = tel.Outcome
	ev.UsageState = tel.UsageState
	ev.ErrorKind = tel.ErrorKind
	ev.ErrorCode = tel.ErrorCode
	ev.Error = tel.Error
	if t.monitor != nil {
		ev.FirstTokenMS = t.monitor.FirstTokenMS()
		ev.GenerationMS = t.monitor.GenerationMS()
	} else {
		ev.FirstTokenMS = nil
		ev.GenerationMS = nil
	}
	ev.TTFTMS = 0
	if ev.FirstTokenMS != nil {
		ev.TTFTMS = *ev.FirstTokenMS
	}
	// Rejections carry zero executions by definition.
	if t.rejectCode != "" {
		zero := 0
		ev.AttemptCount = &zero
		ev.Attempts = 0
	}
	record := t.recorded || t.rejectCode != "" || committed != 0 || t.cancelled || t.shutdown || t.panicked
	return ev, tel, record
}

// shutdownCause reports the server drain cause carried by ctx, if any.
func shutdownCause(ctx context.Context) error {
	return context.Cause(ctx)
}

// copyUpstreamHeaders relays an upstream head onto the client response while
// keeping Hangar's own request id authoritative and preserving the vendor's
// X-Request-Id as X-Upstream-Request-Id.
func copyUpstreamHeaders(dst, src http.Header, reqID string) {
	if src != nil {
		if vendor := src.Get("X-Request-Id"); vendor != "" {
			clean := src.Clone()
			clean.Del("X-Request-Id")
			src = clean
			dst.Set("X-Upstream-Request-Id", vendor)
		}
		provider.CopyHeaders(dst, src)
	}
	if reqID != "" {
		dst.Set("X-Request-Id", reqID)
	}
}

// recordEvent is the one place a handler stores its assembled usage event.
// The middleware completes and records it; with no middleware (direct handler
// tests) it records immediately so no event is lost.
func (s *Server) recordEvent(r *http.Request, ev usage.Event, tokensPresent bool) {
	if t := telemetryFrom(r.Context()); t != nil {
		t.record(ev, tokensPresent)
		return
	}
	s.usage.Record(ev)
}

// rejectRequest marks a pre-pool refusal so the completion event records its
// fixed error code (and zero attempts).
func (s *Server) rejectRequest(r *http.Request, code string) {
	if t := telemetryFrom(r.Context()); t != nil {
		t.markRejected(code)
	}
}

// finishRequest is the middleware's completion hook: it completes and records
// the single usage event and the request_completed line for inference, or the
// http_request line for everything else.
func (s *Server) finishRequest(sw *statusWriter, r *http.Request, t *requestTelemetry, started time.Time) {
	if t == nil {
		return
	}
	route := matchedRoute(r)
	if t.inference {
		ev, tel, shouldRecord := t.finalize(sw.status)
		if shouldRecord {
			s.usage.Record(ev)
		}
		s.logRequestCompleted(ev, tel, route, r.Method, started)
		if ev.BytesIn > 0 || ev.BytesOut > 0 {
			s.logger.Debug("relay_bytes",
				"request_id", ev.RequestID,
				"bytes_in", ev.BytesIn,
				"bytes_out", ev.BytesOut)
		}
		return
	}
	if r.URL.Path == "/health" {
		return
	}
	if route == "api/admin/events/stream" {
		// The live feed has its own sse_subscribe/sse_close events.
		return
	}
	level := slog.LevelDebug
	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 500 {
		level = slog.LevelError
	}
	s.logger.Log(r.Context(), level, "http_request",
		"request_id", t.id,
		"route", route,
		"method", r.Method,
		"http_status", status,
		"duration_ms", time.Since(started).Milliseconds())
}

// matchedRoute is the mux template without the method, or "unknown".
func matchedRoute(r *http.Request) string {
	pattern := r.Pattern
	if pattern == "" {
		return "unknown"
	}
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		pattern = pattern[i+1:]
	}
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return "/"
	}
	return pattern
}

// logRequestCompleted emits the one completion line per inference request at
// the level the outcome warrants.
func (s *Server) logRequestCompleted(ev usage.Event, tel usage.Telemetry, route, method string, started time.Time) {
	attrs := []any{
		"request_id", ev.RequestID,
		"route", route,
		"method", method,
		"face", ev.Face,
		"model", ev.Model,
		"provider", ev.Provider,
		"account_id", ev.AccountID,
		"key_name", ev.KeyName,
		"stream", ev.Stream,
		"status", ev.Status,
		"outcome", ev.Outcome,
		"duration_ms", time.Since(started).Milliseconds(),
	}
	if ev.Status != statusClientClosed {
		attrs = append(attrs, "http_status", ev.Status)
	} else {
		attrs = append(attrs, "http_status", nil)
	}
	if ev.ErrorKind != "" {
		attrs = append(attrs, "error_kind", ev.ErrorKind)
	}
	if ev.ErrorCode != "" {
		attrs = append(attrs, "error_code", ev.ErrorCode)
	}
	if ev.FirstTokenMS != nil {
		attrs = append(attrs, "first_token_ms", *ev.FirstTokenMS)
	}
	if ev.AttemptCount != nil {
		attrs = append(attrs, "attempt_count", *ev.AttemptCount)
	}

	level := slog.LevelDebug
	switch {
	case tel.Outcome == string(usage.OutcomeInterrupted):
		level = slog.LevelWarn
	case tel.Outcome == string(usage.OutcomeCancelled):
		level = slog.LevelInfo
	case tel.Outcome == string(usage.OutcomeOK):
		level = slog.LevelInfo
	case ev.Status >= 500 || tel.ErrorCode == usage.CodeInternalError:
		level = slog.LevelError
	case ev.ErrorKind == "stream":
		level = slog.LevelWarn
	case tel.Outcome == string(usage.OutcomeError):
		level = slog.LevelWarn
	}
	// Pre-pool refusals stay quiet but reproducible: the first event in each
	// one-second interval per code is a WARN, repeats are DEBUG with a
	// suppression count on the next WARN. No throttle key carries caller
	// content.
	if tel.Outcome == string(usage.OutcomeRejected) {
		var suppressed int
		level, suppressed = s.rejectionLevel(tel.ErrorCode)
		if suppressed > 0 {
			attrs = append(attrs, "suppressed", suppressed)
		}
	}
	s.logger.Log(context.Background(), level, "request_completed", attrs...)
}

// rejectionLevel returns the level for one local rejection and how many
// identical refusals since the previous WARN it suppressed.
func (s *Server) rejectionLevel(code string) (slog.Level, int) {
	if code != usage.CodeInvalidKey && code != usage.CodeKeyRateLimited {
		return slog.LevelDebug, 0
	}
	now := time.Now()
	s.rejectMu.Lock()
	defer s.rejectMu.Unlock()
	if s.rejections == nil {
		s.rejections = make(map[string]time.Time)
		s.rejectSuppressed = make(map[string]int)
	}
	if last, ok := s.rejections[code]; ok && now.Sub(last) < time.Second {
		s.rejectSuppressed[code]++
		return slog.LevelDebug, 0
	}
	suppressed := s.rejectSuppressed[code]
	s.rejections[code] = now
	s.rejectSuppressed[code] = 0
	return slog.LevelWarn, suppressed
}
