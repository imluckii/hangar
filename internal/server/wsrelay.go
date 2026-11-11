package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	up, handshake, err := dialer.DialResponsesWebsocket(dialCtx, pick.Account, r.Header)
	cancel()
	if err != nil {
		// Upstream refused the upgrade (or connect failed): nothing has
		// been written to the client yet, so the request can still be
		// served over plain HTTP. Error handling/cooldown stays with the
		// pool's normal per-request flow on that path.
		s.logger.Info("ws dial failed; falling back to HTTP",
			"account", pick.Account.ID, "error", err)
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
	provider.CopyHeaders(w.Header(), head)
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The codex CLI dials without an Origin; no cross-origin check.
		OriginPatterns: []string{"*"},
	})
	if err != nil {
		// The client asked for an upgrade but the handshake broke on our
		// side; the connection is unusable either way.
		_ = up.Close(websocket.StatusInternalError, "accept failed")
		s.logger.Warn("ws accept failed", "error", err)
		return true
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
	go func() { done <- pumpWebsocket(ctx, up, client, nil) }()            // upstream -> client
	go func() { done <- pumpWebsocket(ctx, client, up, s.checkWSModel) }() // client -> upstream

	// Whatever finishes first closes both ends so the other direction's
	// blocked read unblocks; then collect its result for the close code.
	first := <-done
	code, reason := wsCloseOf(first)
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
	}
	status, cerr := wsEventStatus(first, second)
	ev.Status = status
	if cerr != nil {
		ev.Error = cerr.Error()
		ev.ErrorKind = "transient"
	}
	ev.LatencyMS = time.Since(started).Milliseconds()
	s.usage.Record(ev)
}

// wsCloseOf picks the close code/reason to forward to the surviving side:
// an observed code verbatim (faithful forwarding), else a generic 1011.
func wsCloseOf(res wsResult) (websocket.StatusCode, string) {
	if res.closeCode != 0 {
		return res.closeCode, res.reason
	}
	return websocket.StatusInternalError, res.err.Error()
}

// wsEventStatus folds the two pipe outcomes into the usage event status:
// the close status code when one was observed (1000/1001 stay < 400 and
// count as clean; 1005/1006/1011/4xxx land in the error band naturally),
// else 502 with the first error attached.
func wsEventStatus(a, b wsResult) (int, error) {
	for _, res := range []wsResult{a, b} {
		if res.err == nil {
			continue
		}
		if res.closeCode != 0 && res.closeCode != websocket.StatusNormalClosure && res.closeCode != websocket.StatusGoingAway {
			return int(res.closeCode), errors.New(res.reason)
		}
		if res.closeCode != 0 {
			return int(res.closeCode), nil // clean-ish close with a code
		}
		return http.StatusBadGateway, res.err
	}
	return http.StatusOK, nil
}

// pumpWebsocket copies every data frame from src to dst verbatim until the
// connection ends. Control frames (ping/pong) are answered by the library
// because a read is always active; the idle timeout keeps a dead
// connection from parking forever. Any frame resets the clock.
func pumpWebsocket(ctx context.Context, src, dst *websocket.Conn, check func([]byte) error) wsResult {
	for {
		readCtx, cancel := context.WithTimeout(ctx, wsIdleTimeout)
		typ, data, err := src.Read(readCtx)
		cancel()
		if err != nil {
			return classifyWsErr(err)
		}
		if check != nil {
			if err := check(data); err != nil {
				return wsResult{closeCode: websocket.StatusPolicyViolation, reason: err.Error(), err: err}
			}
		}
		writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = dst.Write(writeCtx, typ, data)
		cancel()
		if err != nil {
			return classifyWsErr(err)
		}
	}
}

// checkWSModel applies the same provider-qualified visibility as the HTTP
// responses face without changing allowed frame bytes.
func (s *Server) checkWSModel(data []byte) error {
	var frame struct {
		Type  string `json:"type"`
		Model string `json:"model"`
	}
	if json.Unmarshal(data, &frame) == nil && frame.Type == "response.create" && frame.Model != "" && s.modelVisibility().rowHidden("codex", frame.Model) {
		return fmt.Errorf("model is hidden; choose a visible model")
	}
	return nil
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
