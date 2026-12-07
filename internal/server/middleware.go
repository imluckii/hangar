package server

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/pool"
)

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
	// telemetry receives every successful body write so the stream monitor
	// measures the bytes the client actually got.
	telemetry *requestTelemetry
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	if n > 0 && w.telemetry != nil {
		w.telemetry.observeWrite(b[:n], time.Now())
	}
	return n, err
}

// Flush lets SSE pass through wrapped writers.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack passes the connection through for websocket upgrades: the relay
// needs the raw conn after the 101. Without this promotion the wrapped
// writer hides the underlying http.Hijacker and upgrades would fail.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("server: underlying response writer does not support hijack")
	}
	return hj.Hijack()
}

// withMiddleware mints the request id, attaches the request telemetry, guards
// against panics and records the single completion event.
func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		reqID := newRequestID()
		upgrade := isUpgradeRequest(r)
		face, inference := inferenceFace(r.Method, r.URL.Path, upgrade)
		tel := newRequestTelemetry(reqID, face, inference)

		// Correlate locally: the id minted here is authoritative, and the
		// caller's spelling never reaches a provider request.
		ctx := pool.WithRequestID(r.Context(), reqID)
		r = r.WithContext(withTelemetry(ctx, tel))
		r.Header.Del("X-Request-Id")
		w.Header().Set("X-Request-Id", reqID)
		sw := &statusWriter{ResponseWriter: w, telemetry: tel}
		if upgrade {
			// Count upgrade-capable handlers before they can hijack: the
			// graceful drain waits for them because http.Server.Shutdown
			// does not track hijacked connections.
			s.wsWG.Add(1)
			defer s.wsWG.Done()
		}

		defer func() {
			if rec := recover(); rec != nil {
				// Never render or log the panic value: it can carry request
				// content.
				tel.mu.Lock()
				tel.panicked = true
				tel.mu.Unlock()
				s.logger.Error("panic serving request",
					"request_id", reqID,
					"route", matchedRoute(r),
					"method", r.Method)
				if sw.status == 0 {
					writeError(sw, http.StatusInternalServerError, "internal error", "server_error")
				}
			}
			if cause := shutdownCause(r.Context()); cause != nil && errors.Is(cause, errServerShutdown) {
				tel.markShutdown()
			}
			s.finishRequest(sw, r, tel, started)
		}()

		next.ServeHTTP(sw, r)
	})
}

// loggerWithDefaults keeps a nil logger from panicking in tests that build a
// Server without one.
func (s *Server) logDebug(msg string, attrs ...any) {
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Debug(msg, attrs...)
}
