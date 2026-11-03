// faces.go wires the provider-native API faces that own their client
// dialect. Today that is the Anthropic /v1/messages face: anthropic-native
// auth (x-api-key or Bearer), anthropic routing preference (a claude
// account serves natively when one exists; otherwise the pool may route to
// any provider and the request rides the cross-dialect translation), and
// anthropic-shaped errors.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// registerFaces mounts the native faces on mux.
func (s *Server) registerFaces(mux *http.ServeMux) {
	// xAPIKeyAuth must wrap the key check so anthropic clients that only
	// send x-api-key pass the consumer-key gate.
	messages := xAPIKeyAuth(auth.ConsumerKeyAuth(s.keys)(http.HandlerFunc(s.handleMessages)))
	mux.Handle("POST /v1/messages", messages)
}

// xAPIKeyAuth copies a missing Authorization header from x-api-key so the
// consumer-key middleware sees one token spelling. Anthropic clients send
// x-api-key; OpenAI clients send Bearer; both stay valid.
func xAPIKeyAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			if key := r.Header.Get("x-api-key"); key != "" {
				r2 := r.Clone(r.Context())
				r2.Header.Set("Authorization", "Bearer "+key)
				next.ServeHTTP(w, r2)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// handleMessages serves POST /v1/messages: anthropic-native requests
// routed through the pool. Claude accounts execute natively; any other
// provider executes via the anthropic translation chain.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	started := time.Now()

	body, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBody+1))
	if err != nil {
		writeMessagesError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	if len(body) > maxProxyBody {
		writeMessagesError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("request body exceeds %d MB limit", maxProxyBody>>20))
		return
	}
	if len(body) == 0 {
		writeMessagesError(w, http.StatusBadRequest, "invalid_request_error", "empty request body")
		return
	}
	model, stream := probeModelStream(body)

	req := &provider.Request{
		Face:   provider.FaceMessages,
		Model:  model,
		Stream: stream,
		Body:   body,
		Header: r.Header,
	}

	sessionKey := messagesSessionKey(r, body)
	scope, scopeErr := s.messagesScope(r)
	if scopeErr != "" {
		writeMessagesError(w, http.StatusServiceUnavailable, "overloaded_error", scopeErr)
		return
	}
	// Same visibility rule as the OpenAI faces: hidden models never reach
	// the pool (checked after scope resolution, before account pick).
	if s.modelVisibility().idHidden(model) {
		writeMessagesError(w, http.StatusNotFound, anthropicErrorType(http.StatusNotFound),
			fmt.Sprintf("model '%s' is hidden", model))
		return
	}
	pick, err := s.pool.Pick(model, sessionKey, scope)
	if err != nil {
		if errors.Is(err, pool.ErrNoAccounts) && len(scope) == 0 {
			writeMessagesError(w, http.StatusServiceUnavailable, "overloaded_error",
				"no claude account logged in; run `hangar login claude` to add one (requests may also ride codex accounts once logged in)")
			return
		}
		writeMessagesError(w, http.StatusServiceUnavailable, "overloaded_error", "no accounts configured; run `hangar login claude` first")
		return
	}

	resp, err := pick.Provider.Execute(r.Context(), pick.Account, req)
	ev := usage.Event{
		Time:      started,
		AccountID: pick.Account.ID,
		Provider:  pick.Provider.Name(),
		Model:     model,
		Face:      string(provider.FaceMessages),
		Stream:    stream,
		Status:    http.StatusOK,
		LatencyMS: time.Since(started).Milliseconds(),
	}
	if err != nil {
		s.pool.Report(pick.Account.ID, err)
		ev.Status = errorStatus(err)
		ev.Error = err.Error()
		s.usage.Record(ev)
		s.writeMessagesUpstreamError(w, err)
		return
	}
	defer resp.Body.Close()

	s.copyMessagesResponse(w, resp, pick.Provider.Name())
	s.usage.Record(ev)
}

// messagesScope resolves which account ids may serve this anthropic
// request: claude accounts are preferred (native execution, prompt caching
// and thinking blocks survive verbatim); with none available the request
// falls through to the pool's normal scope so other providers can serve it
// through translation. The consumer key's account scope always applies.
func (s *Server) messagesScope(r *http.Request) ([]string, string) {
	keyScope := auth.KeyScope(r)
	cfg := s.cfg.Current()

	var claudeIDs []string
	for _, a := range cfg.EnabledAccounts() {
		if a.Provider == "claude" {
			claudeIDs = append(claudeIDs, a.ID)
		}
	}
	if len(claudeIDs) == 0 {
		return keyScope, "" // cross-translation: any provider may serve
	}
	if len(keyScope) == 0 {
		return claudeIDs, ""
	}
	both := make([]string, 0, len(claudeIDs))
	for _, id := range claudeIDs {
		for _, allowed := range keyScope {
			if id == allowed {
				both = append(both, id)
				break
			}
		}
	}
	if len(both) == 0 {
		return nil, "no claude account is inside this API key's account scope"
	}
	return both, ""
}

// messagesSessionKey extracts the affinity key for anthropic traffic:
// explicit session headers first, then metadata.user_id (claude code's
// per-conversation id), then prompt_cache_key.
func messagesSessionKey(r *http.Request, body []byte) string {
	for _, h := range []string{"X-Session-Id", "Session-Id", "X-Hangar-Session", "Conversation-Id"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	var probe struct {
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
		PromptCacheKey string `json:"prompt_cache_key"`
	}
	if err := json.Unmarshal(body, &probe); err == nil {
		if probe.Metadata.UserID != "" {
			return probe.Metadata.UserID
		}
		if probe.PromptCacheKey != "" {
			return probe.PromptCacheKey
		}
	}
	return ""
}

// copyMessagesResponse streams provider bytes to the client with the
// upstream provider named, flushing SSE chunks as they arrive.
func (s *Server) copyMessagesResponse(w http.ResponseWriter, resp *provider.Response, upstream string) {
	header := w.Header()
	header.Set("Content-Type", resp.ContentType)
	header.Set("X-Hangar-Upstream", upstream)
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

// writeMessagesUpstreamError shapes provider failures as anthropic errors.
func (s *Server) writeMessagesUpstreamError(w http.ResponseWriter, err error) {
	var se *provider.StatusError
	if errors.As(err, &se) {
		writeMessagesError(w, se.Code, anthropicErrorType(se.Code), se.Error())
		return
	}
	writeMessagesError(w, http.StatusBadGateway, "api_error", err.Error())
}

// anthropicErrorType maps an HTTP status to the anthropic error type.
func anthropicErrorType(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusPaymentRequired:
		return "billing_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusConflict:
		return "conflict_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "timeout_error"
	case 529:
		return "overloaded_error"
	default:
		if status >= 500 {
			return "api_error"
		}
		return "invalid_request_error"
	}
}

// writeMessagesError writes an anthropic-shaped error document.
func writeMessagesError(w http.ResponseWriter, code int, errType, msg string) {
	writeJSON(w, code, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}
