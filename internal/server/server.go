// Package server exposes Hangar's HTTP surface: /health, the OpenAI
// compatible proxy faces (/v1/chat/completions, /v1/responses, /v1/models)
// and the admin API group /api/admin/* reserved for the panel.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// Options wires the server together.
type Options struct {
	Config *config.Manager
	Pool   *pool.Pool
	// Keys owns consumer-key state (rate limits, last_used). Nil builds a
	// default store over Config.
	Keys *auth.KeyStore
	// AdminSessions mints/validates admin sessions. Nil builds one.
	AdminSessions *auth.SessionStore
	// UsageQuery feeds the admin usage endpoints. Nil disables them.
	UsageQuery usage.Query
	Version    string
	Logger     *slog.Logger
	Usage      usage.Sink // optional; nil disables event recording
}

// Server is the Hangar HTTP handler plus lifecycle helpers.
type Server struct {
	cfg      *config.Manager
	pool     *pool.Pool
	keys     *auth.KeyStore
	sessions *auth.SessionStore
	usageQ   usage.Query
	version  string
	logger   *slog.Logger
	usage    usage.Sink
	handler  http.Handler
}

// New builds the server (an http.Handler).
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Usage == nil {
		opts.Usage = usage.NoopSink{}
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Keys == nil {
		opts.Keys = auth.NewKeyStore(opts.Config, opts.Logger)
	}
	if opts.AdminSessions == nil {
		opts.AdminSessions = auth.NewSessionStore(24 * time.Hour)
	}
	s := &Server{
		cfg:      opts.Config,
		pool:     opts.Pool,
		keys:     opts.Keys,
		sessions: opts.AdminSessions,
		usageQ:   opts.UsageQuery,
		version:  opts.Version,
		logger:   opts.Logger,
		usage:    opts.Usage,
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", s.handleHealth)

	// Proxy faces (consumer API key auth when keys are configured).
	proxy := auth.ConsumerKeyAuth(s.keys)(http.HandlerFunc(s.handleProxy))
	mux.Handle("GET /v1/models", proxy)
	mux.Handle("GET /models", proxy) // codex CLI hits {base}/models directly
	mux.Handle("POST /v1/chat/completions", proxy)
	mux.Handle("POST /v1/responses", proxy)

	// Provider-native faces (anthropic /v1/messages) own their dialect:
	// anthropic auth spelling, routing preference and error shape.
	s.registerFaces(mux)

	// Admin API group: password-session gated.
	admin := auth.AdminAuth(opts.Config, s.sessions)(http.HandlerFunc(s.handleAdmin))
	mux.Handle("/api/admin/", admin)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
	})

	s.handler = s.withMiddleware(mux)
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Run serves on the configured bind address until ctx is done, then
// gracefully drains in-flight requests (streams included).
func (s *Server) Run(ctx context.Context) error {
	cfg := s.cfg.Current()
	bind := cfg.Server.Bind

	httpServer := &http.Server{
		Addr:              bind,
		Handler:           s.handler,
		ReadHeaderTimeout: 30 * time.Second,
	}

	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return fmt.Errorf("server: listen %s: %w", bind, err)
	}
	s.logger.Info("hangar listening", "addr", ln.Addr().String(), "version", s.version)

	errCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		s.logger.Error("graceful shutdown failed", "error", err)
		return err
	}
	s.logger.Info("server stopped")
	return nil
}

// ---- shared handlers ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
	})
}

// handleAdmin is the reserved /api/admin/* group. Only the version endpoint
// exists in M0; M4 fills in the panel API.
func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/admin/version":
		writeJSON(w, http.StatusOK, map[string]any{
			"version":  s.version,
			"accounts": len(s.cfg.Current().Accounts),
		})
	default:
		writeError(w, http.StatusNotFound, "admin endpoint not implemented yet", "invalid_request_error")
	}
}

// handleProxy routes the /v1 faces through the pool to a provider.
func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/models" || r.URL.Path == "/models":
		s.handleModels(w, r)
	case r.URL.Path == "/v1/chat/completions":
		s.handleCompletion(w, r, provider.FaceChatCompletions)
	case r.URL.Path == "/v1/responses":
		s.handleCompletion(w, r, provider.FaceResponses)
	default:
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
	}
}

// handleModels serves the model list in the dialect the client expects:
// codex CLI (client_version query or codex originator) gets the codex
// {models:[...]} shape, everyone else gets the OpenAI list shape.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	pick, err := s.pool.Pick("", "", auth.KeyScope(r))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "no accounts configured; run `hangar login codex` first", "server_error")
		return
	}
	models, err := pick.Provider.Models(r.Context(), pick.Account)
	if err != nil {
		s.pool.Report(pick.Account.ID, err)
		s.writeUpstreamError(w, err)
		return
	}

	if r.URL.Query().Get("client_version") != "" || strings.Contains(strings.ToLower(r.Header.Get("Originator")), "codex") {
		list := make([]json.RawMessage, 0, len(models))
		for _, m := range models {
			list = append(list, json.RawMessage(m.Raw))
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": list})
		return
	}

	data := make([]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{
			"id":       m.ID,
			"object":   "model",
			"owned_by": "hangar/" + pick.Provider.Name(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// handleCompletion serves POST /v1/chat/completions and POST /v1/responses.
func (s *Server) handleCompletion(w http.ResponseWriter, r *http.Request, face provider.Face) {
	started := time.Now()

	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read request body", "invalid_request_error")
		return
	}
	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "empty request body", "invalid_request_error")
		return
	}
	model, stream := probeModelStream(body)

	req := &provider.Request{
		Face:   face,
		Model:  model,
		Stream: stream,
		Body:   body,
		Header: r.Header,
	}

	sessionKey := sessionKeyFor(r, body)
	pick, err := s.pool.Pick(model, sessionKey, auth.KeyScope(r))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "no accounts configured; run `hangar login codex` first", "server_error")
		return
	}

	resp, err := pick.Provider.Execute(r.Context(), pick.Account, req)
	ev := usage.Event{
		Time:      started,
		AccountID: pick.Account.ID,
		Provider:  pick.Provider.Name(),
		Model:     model,
		Face:      string(face),
		Stream:    stream,
		Status:    http.StatusOK,
		LatencyMS: time.Since(started).Milliseconds(),
	}
	if err != nil {
		s.pool.Report(pick.Account.ID, err)
		ev.Status = errorStatus(err)
		ev.Error = err.Error()
		s.usage.Record(ev)
		s.writeUpstreamError(w, err)
		return
	}
	defer resp.Body.Close()

	s.copyResponse(w, r, resp)
	s.usage.Record(ev)
}

// copyResponse streams provider bytes to the client, flushing SSE chunks as
// they arrive.
func (s *Server) copyResponse(w http.ResponseWriter, r *http.Request, resp *provider.Response) {
	header := w.Header()
	header.Set("Content-Type", resp.ContentType)
	header.Set("X-Hangar-Upstream", "codex")
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// sessionKeyFor extracts the affinity key: explicit session headers first,
// then prompt_cache_key from the body.
func sessionKeyFor(r *http.Request, body []byte) string {
	for _, h := range []string{"X-Session-Id", "Session-Id", "X-Hangar-Session", "Conversation-Id"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	var probe struct {
		PromptCacheKey string `json:"prompt_cache_key"`
	}
	if err := json.Unmarshal(body, &probe); err == nil && probe.PromptCacheKey != "" {
		return probe.PromptCacheKey
	}
	return ""
}

// probeModelStream pulls model + stream cheaply from the client body.
func probeModelStream(body []byte) (model string, stream bool) {
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	_ = json.Unmarshal(body, &probe)
	return probe.Model, probe.Stream
}

// errorStatus maps upstream failures to client statuses for events.
func errorStatus(err error) int {
	var se *provider.StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return http.StatusBadGateway
}

// writeUpstreamError shapes provider failures as OpenAI-style errors.
func (s *Server) writeUpstreamError(w http.ResponseWriter, err error) {
	var se *provider.StatusError
	if errors.As(err, &se) {
		writeError(w, se.Code, se.Error(), "upstream_error")
		return
	}
	writeError(w, http.StatusBadGateway, err.Error(), "upstream_error")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg, typ string) {
	writeJSON(w, code, map[string]any{
		"error": map[string]any{"message": msg, "type": typ},
	})
}
