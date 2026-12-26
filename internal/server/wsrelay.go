package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/usage"
)

// Responses-over-websocket relay (M2).
//
// Ships DARK: nothing changes until a client actually sends
// `Upgrade: websocket` on /v1/responses. codex CLI only does that when its
// provider config declares supports_websockets (a per-box config.toml flip
// the owner makes after review); until then every request takes the plain
// HTTP/SSE path byte for byte.
//
// Semantics, deliberately narrower than the HTTP face:
//   - ONE account is selected via the normal pool selection at connect time
//     (cooldown applies; affinity cannot — the upgrade request carries no
//     body, so there is no session key to pin). The connection then stays
//     pinned to that account for its lifetime: NO mid-connection failover.
//     A failover would have to re-emit opaque frames a different backend
//     never saw, which cannot be done faithfully.
//   - Frames are relayed verbatim both ways — the verbatim rule applies to
//     frames exactly as it does to HTTP bodies. Model visibility is checked
//     on client response.create frames; hidden models close with 1008.
//     There is no token accounting on this path.
//   - Ping/pong control frames are answered by the websocket library while
//     a read is active (both directions read continuously), plus a generous
//     idle timeout (wsIdleTimeout >= 120s) so idle turns don't die.
//   - Close codes are forwarded faithfully end to end.

// wsIdleTimeout bounds how long either side may stay silent before the
// relay gives up. Generous by design: long thinking turns pause frames for
// minutes, and the codex transport relies on its own app-level keepalives.
const wsIdleTimeout = 5 * time.Minute

// wsDialTimeout bounds the upstream connect (handshake included).
const wsDialTimeout = 30 * time.Second

// wsDialer is implemented by providers that can carry the responses face
// over a websocket (the codex driver today).
type wsDialer interface {
	DialResponsesWebsocket(ctx context.Context, acct provider.Account, clientHeader http.Header) (*websocket.Conn, http.Header, error)
}

// isUpgradeRequest reports whether r asks for a websocket upgrade: the
// Connection header carries the "upgrade" token AND Upgrade names
// "websocket" (both case-insensitive, Connection is a comma list).
func isUpgradeRequest(r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	for _, tok := range strings.Split(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
			return true
		}
	}
	return false
}

// maybeResponsesWebsocket takes the websocket path when the client asked
// for an upgrade. It reports whether the request was handled; on upstream
// dial failure it answers nothing and returns false so the caller falls
// through to the ordinary HTTP/SSE path (the codex CLI probes ws and falls
// back on its own — the fallback must keep working).
//
// The request body is intentionally untouched: the HTTP fall-through still
// needs it.
func (s *Server) maybeResponsesWebsocket(w http.ResponseWriter, r *http.Request) bool {
	// Account selection at connect time only (see the header comment).
	scope, scopeErr := s.providerScope("codex", auth.KeyScope(r),
		"no codex account configured; run `hangar login codex` first")
	if scopeErr != "" {
		return false
	}
	pick, err := s.pool.Pick("", "", scope)
	if err != nil {
		return false // let the normal path answer 503 with its own shape
	}
	dialer, ok := pick.Provider.(wsDialer)
	if !ok {
		return false // provider cannot do ws: HTTP path serves the request
	}

	dialCtx, cancel := context.WithTimeout(r.Context(), wsDialTimeout)
	dialStart := time.Now()
	up, handshake, err := dialer.DialResponsesWebsocket(dialCtx, pick.Account, r.Header)
	cancel()
	if err != nil {
		// Upstream refused the upgrade (or connect failed): nothing has
		// been written to the client yet, so the request can still be
		// served over plain HTTP. Error handling/cooldown stays with the
		// pool's normal per-request flow on that path.
		s.logger.Debug("ws_dial_fallback",
			"request_id", requestIDFromContext(r.Context()),
			"account_id", pick.Account.ID,
			"provider", pick.Provider.Name(),
			"duration_ms", time.Since(dialStart).Milliseconds())
		return false
	}

	// The usage-window headers ride the ws handshake head like any 200.
	if handshake != nil {
		if limits := codex.RateLimitsFromHeader(handshake); limits != nil {
			s.recordLimits(pick.Account.ID, limits)
		}
	}

	head := handshake.Clone()
	for name := range head {
		if strings.HasPrefix(strings.ToLower(name), "sec-websocket-") {
			head.Del(name)
		}
	}
	copyUpstreamHeaders(w.Header(), head, requestIDFromContext(r.Context()))
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The codex CLI dials without an Origin; no cross-origin check.
		OriginPatterns: []string{"*"},
	})
	if err != nil {
		// The client asked for an upgrade but the handshake broke on our
		// side; the connection is unusable either way.
		_ = up.Close(websocket.StatusInternalError, "accept failed")
		s.logger.Warn("ws_accept_failed",
			"request_id", requestIDFromContext(r.Context()),
			"account_id", pick.Account.ID,
			"provider", pick.Provider.Name())
		return true
	}
	if t := telemetryFrom(r.Context()); t != nil {
		t.markWebsocket(auth.KeyName(r))
	}

	s.relayWebsocket(r, client, up, pick)
	return true
}

// wsResult is one pipe direction's outcome.
type wsResult struct {
	// closeCode is the websocket close status code when one was observed.
	closeCode websocket.StatusCode
	reason    string
	err       error
	messages  int // data messages successfully relayed
}

// relayWebsocket pipes frames verbatim in both directions until either side
// closes or stalls, forwards the close code, and records one usage event
// (face responses-ws) for the connection.
func (s *Server) relayWebsocket(r *http.Request, client, up *websocket.Conn, pick pool.Pick) {
	started := time.Now()
	// Tying the pipe to the request context lets the server's graceful
	// shutdown drain live websocket connections too.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	done := make(chan wsResult, 2)
	capture := &wsCapture{
		hidden:    func(model string) bool { return s.modelVisibility().rowHidden("codex", model) },
		resolve:   s.parseRequestModel,
		rowHidden: func(provider, id string) bool { return s.modelVisibility().rowHidden(provider, id) },
	}
	go func() { done <- pumpWebsocket(ctx, up, client, nil) }()           // upstream -> client
	go func() { done <- pumpWebsocket(ctx, client, up, capture.check) }() // client -> upstream

	// Whatever finishes first closes both ends so the other direction's
	// blocked read unblocks; then collect its result for the close code.
	first := <-done
	code, reason := wsCloseOf(first)
	shutdown := false
	if cause := shutdownCause(r.Context()); cause != nil && errors.Is(cause, errServerShutdown) {
		// A server drain owns the close: tell the peer to go away and say
		// so in the logs instead of forwarding a transport error.
		shutdown = true
		code, reason = websocket.StatusGoingAway, "server shutdown"
	}
	_ = up.Close(code, reason)
	_ = client.Close(code, reason)
	second := <-done
	cancel()

	ev := usage.Event{
		Time:      started,
		AccountID: pick.Account.ID,
		Provider:  pick.Provider.Name(),
		KeyName:   auth.KeyName(r),
		Face:      "responses-ws",
		Stream:    true,
		Status:    http.StatusOK,
		Model:     capture.modelName(),
		Effort:    capture.effortValue(),
	}
	status, cerr := wsEventStatus(first, second)
	ev.Status = status
	switch {
	case shutdown:
		ev.Status, ev.ErrorKind = http.StatusServiceUnavailable, "shutdown"
		if t := telemetryFrom(r.Context()); t != nil {
			t.markShutdown()
		}
	case cerr == nil:
	case isClientCancel(r, cerr) || r.Context().Err() != nil:
		ev.Status, ev.Error, ev.ErrorKind = statusClientClosed, "client canceled", "cancel"
		if t := telemetryFrom(r.Context()); t != nil {
			t.markCancelled()
		}
	default:
		ev.Error = cerr.Error()
		ev.ErrorKind = "transient"
	}
	ev.LatencyMS = time.Since(started).Milliseconds()
	s.recordEvent(r, ev, false)

	// One close event per connection: normal/go-away is INFO, everything
	// else is WARN. The peer's raw close text is never logged.
	logReason := wsCloseReason(code)
	if shutdown {
		logReason = "server_shutdown"
	} else if cerr != nil && isClientCancel(r, cerr) {
		logReason = "client_closed"
	} else if cerr != nil && errors.Is(cerr, context.DeadlineExceeded) {
		logReason = "timeout"
	}
	level := slog.LevelInfo
	if logReason != "normal" && logReason != "going_away" && logReason != "client_closed" {
		level = slog.LevelWarn
	}
	s.logger.Log(context.Background(), level, "ws_close",
		"request_id", requestIDFromContext(r.Context()),
		"account_id", pick.Account.ID,
		"provider", pick.Provider.Name(),
		"duration_ms", time.Since(started).Milliseconds(),
		"close_code", int(code),
		"reason", logReason,
		"messages_up", first.messages,
		"messages_down", second.messages)
}

// wsCloseOf picks the close code/reason to forward to the surviving side:
// an observed code verbatim (faithful forwarding), else a generic 1011.
func wsCloseOf(res wsResult) (websocket.StatusCode, string) {
	if res.closeCode != 0 {
		return res.closeCode, res.reason
	}
	return websocket.StatusInternalError, res.err.Error()
}

// wsEventStatus folds the two pipe outcomes into the usage event status.
// A clean close (1000 normal, 1001 going away) is a success no matter what
// the read error attached to it says — the read returns an error carrying
// the close code, and comparing codes numerically would put 1000 in the
// >=400 error band. Any other observed code is reported as-is; no code at
// all means 502 with the first transport error attached.
func wsEventStatus(a, b wsResult) (int, error) {
	for _, res := range []wsResult{a, b} {
		if res.closeCode == websocket.StatusNormalClosure || res.closeCode == websocket.StatusGoingAway {
			continue // clean close: the attached read error is the close itself
		}
		if res.closeCode != 0 {
			if res.reason != "" {
				return int(res.closeCode), errors.New(res.reason)
			}
			if res.err != nil {
				return int(res.closeCode), res.err
			}
			return int(res.closeCode), fmt.Errorf("websocket closed with status %d", res.closeCode)
		}
		if res.err != nil {
			return http.StatusBadGateway, res.err
		}
	}
	return http.StatusOK, nil
}

// pumpWebsocket copies every data frame from src to dst verbatim until the
// connection ends. Control frames (ping/pong) are answered by the library
// because a read is always active; the idle timeout keeps a dead
// connection from parking forever. Any frame resets the clock.
func pumpWebsocket(ctx context.Context, src, dst *websocket.Conn, check func([]byte) ([]byte, error)) wsResult {
	messages := 0
	for {
		readCtx, cancel := context.WithTimeout(ctx, wsIdleTimeout)
		typ, data, err := src.Read(readCtx)
		cancel()
		if err != nil {
			res := classifyWsErr(err)
			res.messages = messages
			return res
		}
		if check != nil {
			checked, err := check(data)
			if err != nil {
				return wsResult{closeCode: websocket.StatusPolicyViolation, reason: err.Error(), err: err, messages: messages}
			}
			data = checked
		}
		writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = dst.Write(writeCtx, typ, data)
		cancel()
		if err != nil {
			res := classifyWsErr(err)
			res.messages = messages
			return res
		}
		messages++
	}
}

// wsCapture reads the first client response.create frame: it applies the
// same provider-qualified visibility as the HTTP responses face (without
// changing allowed frame bytes) and records the model + requested reasoning
// effort for the usage event. The websocket handshake carries no body, so
// this frame is the only place the relay ever learns what was asked for.
// Only the client->upstream pump calls check, and the relay reads the
// captured values after both pumps finish (channel-ordered).
type wsCapture struct {
	model  string
	effort string
	// hidden reports whether codex's row for the model is hidden; nil
	// disables the check (unit tests).
	hidden func(model string) bool
	// resolve reads a frame's model the way the HTTP faces do (nil in unit
	// tests): a qualified "provider/id" is gated on that provider's row and,
	// for codex, rewritten to the bare id before the frame is forwarded.
	resolve func(model string) (requestModel, error)
	// rowHidden reports one provider-qualified row's visibility.
	rowHidden func(provider, id string) bool
}

// check reads the first client response.create frame and returns the bytes
// to forward: unchanged, or with a qualified codex model rewritten to its
// bare id. The websocket handshake carries no model, so the connection is
// pinned to codex at connect; another provider's qualified model cannot run
// here and closes with 1008 instead of reaching the wrong upstream.
func (c *wsCapture) check(data []byte) ([]byte, error) {
	var frame struct {
		Type      string `json:"type"`
		Model     string `json:"model"`
		Effort    string `json:"reasoning_effort"`
		Reasoning *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if json.Unmarshal(data, &frame) != nil || frame.Type != "response.create" {
		return data, nil
	}
	model := frame.Model
	if model != "" && c.resolve != nil {
		asked, err := c.resolve(model)
		if err != nil {
			return nil, fmt.Errorf("model '%s' is not served by any configured provider", model)
		}
		if asked.provider != "" && asked.provider != "codex" {
			return nil, fmt.Errorf("model '%s' runs on %s; this websocket serves codex", model, asked.provider)
		}
		if asked.id != "" && c.rowHidden != nil && c.rowHidden("codex", asked.id) {
			return nil, fmt.Errorf("model is hidden; choose a visible model")
		}
		if asked.provider == "codex" && asked.id != "" && asked.id != model {
			if data, err = rewriteModelField(data, asked.id); err != nil {
				return nil, err
			}
			model = asked.id
		}
	}
	if c.model == "" {
		c.model = model
		effort := frame.Effort
		if effort == "" && frame.Reasoning != nil {
			effort = frame.Reasoning.Effort
		}
		c.effort = normalizeEffort(effort)
	}
	if model != "" && c.rowHiddenModel(model) {
		return nil, fmt.Errorf("model is hidden; choose a visible model")
	}
	return data, nil
}

// rowHiddenModel is bound to the server via wsCaptureFor; see checkWSModel
// below. The indirection keeps the per-frame parse allocation-free.
func (c *wsCapture) rowHiddenModel(model string) bool { return c.hidden != nil && c.hidden(model) }

// modelName is the recorded model, "unknown" when the client never sent a
// response.create (a bare probe or an immediately-closed socket): the DB
// must not grow a phantom empty-model group.
func (c *wsCapture) modelName() string {
	if c.model == "" {
		return "unknown"
	}
	return c.model
}

// effortValue is the normalized effort captured from the first frame.
func (c *wsCapture) effortValue() string { return c.effort }

// wsCloseReason maps a close code to the bounded logging enum. Raw peer
// close text never reaches the log.
func wsCloseReason(code websocket.StatusCode) string {
	switch code {
	case websocket.StatusNormalClosure:
		return "normal"
	case websocket.StatusGoingAway:
		return "going_away"
	case websocket.StatusPolicyViolation:
		return "policy"
	case websocket.StatusServiceRestart:
		return "server_shutdown"
	case websocket.StatusNoStatusRcvd, websocket.StatusAbnormalClosure,
		websocket.StatusInternalError, websocket.StatusProtocolError,
		websocket.StatusUnsupportedData, websocket.StatusInvalidFramePayloadData,
		websocket.StatusMessageTooBig, websocket.StatusMandatoryExtension:
		return "transport"
	default:
		return "transport"
	}
}

// classifyWsErr normalizes a websocket error into a close code + reason.
func classifyWsErr(err error) wsResult {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return wsResult{closeCode: ce.Code, reason: ce.Reason}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return wsResult{
			closeCode: websocket.StatusPolicyViolation,
			reason:    "idle timeout",
			err:       err,
		}
	}
	return wsResult{err: err}
}
