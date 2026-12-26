// faces.go wires the provider-native API faces that own their client
// dialect. Today that is the Anthropic /v1/messages face: anthropic-native
// auth (x-api-key or Bearer), anthropic routing preference (a claude
// account serves natively when one exists; otherwise the pool may route to
// any provider and the request rides the cross-dialect translation), and
// anthropic-shaped errors.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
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
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeMessagesError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	if len(body) > maxProxyBody {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeMessagesError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("request body exceeds %d MB limit", maxProxyBody>>20))
		return
	}
	if len(body) == 0 {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeMessagesError(w, http.StatusBadRequest, "invalid_request_error", "empty request body")
		return
	}
	probe := probeBody(body)
	model, stream := probe.Model, probe.Stream

	// "provider/id" names one provider's row and reaches it as the bare id,
	// the same selector grammar and byte-preserving rewrite as the OpenAI
	// faces.
	asked, err := s.parseRequestModel(model)
	if err != nil {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeMessagesError(w, http.StatusNotFound, "not_found_error", notServedMessage(model))
		return
	}
	forward := body
	if asked.id != model {
		if forward, err = rewriteModelField(body, asked.id); err != nil {
			s.rejectRequest(r, usage.CodeInvalidRequest)
			writeMessagesError(w, http.StatusInternalServerError, "api_error", "failed to rewrite the request model")
			return
		}
	}
	if t := telemetryFrom(r.Context()); t != nil {
		t.prepare(asked.id, stream, auth.KeyName(r))
	}
	if !stream {
		ctx, cancel := context.WithTimeout(r.Context(), nonStreamDeadline)
		defer cancel()
		r = r.WithContext(ctx)
	}

	req := &provider.Request{
		Face:   provider.FaceMessages,
		Model:  asked.id,
		Stream: stream,
		Body:   forward,
		Header: r.Header,
	}

	sessionKey := messagesSessionKey(r, probe)
	scope, refusal := s.messagesScope(r, asked)
	if refusal != nil {
		s.rejectRequest(r, refusal.usage)
		writeMessagesError(w, refusal.status, anthropicRefusalType(refusal.status), refusal.message)
		return
	}
	// Same visibility rule as the OpenAI faces: hidden models never reach
	// the pool (checked after scope resolution, before account pick).
	scope, hidden := s.visibleScope(asked, scope)
	if hidden {
		s.rejectRequest(r, usage.CodeModelHidden)
		writeMessagesError(w, http.StatusNotFound, anthropicErrorType(http.StatusNotFound),
			fmt.Sprintf("model '%s' is hidden", model))
		return
	}
	res, err := pool.Do(s.pool, r.Context(), asked.id, sessionKey, scope,
		func(ctx context.Context, prov provider.Provider, acct provider.Account) (*provider.Response, error) {
			resp, err := prov.Execute(ctx, acct, req)
			if err != nil {
				return nil, err
			}
			return ensureNonEmpty(resp)
		})
	ev := usage.Event{
		Time:      started,
		AccountID: res.Account.ID,
		Provider:  res.ProviderName,
		KeyName:   auth.KeyName(r),
		Model:     asked.id,
		Face:      string(provider.FaceMessages),
		Stream:    stream,
		Status:    http.StatusOK,
		BytesIn:   int64(len(body)),
		Session:   sessionKey,
		UserAgent: r.UserAgent(),
		Attempts:  res.AttemptCount,
		Effort:    probe.requestEffort(),
	}
	if t := telemetryFrom(r.Context()); t != nil {
		t.setAttempts(res.AttemptCount)
	}
	ev.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		if isClientCancel(r, err) {
			ev.Status, ev.Error, ev.ErrorKind = statusClientClosed, "client canceled", "cancel"
			s.recordEvent(r, ev, false)
			return
		}
		ev.Status = errorStatus(err)
		ev.ErrorKind = provider.Classify(err).String()
		ev.Error = err.Error()
		s.recordEvent(r, ev, false)
		s.writeMessagesUpstreamError(w, r, err)
		return
	}
	if res.Value.RateLimits != nil {
		s.recordLimits(res.Account.ID, res.Value.RateLimits)
	}
	stats := s.copyResponse(w, r, res.Value)
	ev.Status, ev.LatencyMS, ev.TTFTMS = stats.status, time.Since(started).Milliseconds(), stats.ttftMS
	ev.InputTok, ev.OutputTok, ev.CachedTok = stats.tokens.Input, stats.tokens.Output, stats.tokens.Cached
	ev.ReasoningTok, ev.CacheWriteTok = stats.tokens.Reasoning, stats.tokens.CacheWrite
	ev.Finish, ev.BytesOut = stats.finish, stats.bytesOut
	ev.GapP50MS, ev.GapMaxMS = stats.quality.GapP50MS, stats.quality.GapMaxMS
	ev.Stalls, ev.TPSP50 = stats.quality.Stalls, stats.quality.TPSP50
	ev.ToolCalls, ev.Tools, ev.Samples = stats.toolCalls, stats.tools, stats.samples
	switch {
	case stats.cancelled:
		ev.Status, ev.Error, ev.ErrorKind = statusClientClosed, "client canceled", "cancel"
		if t := telemetryFrom(r.Context()); t != nil {
			if cause := shutdownCause(r.Context()); cause != nil && errors.Is(cause, errServerShutdown) {
				t.markShutdown()
			} else {
				t.markCancelled()
			}
		}
	case stats.err != nil:
		ev.Error, ev.ErrorKind = stats.err.Error(), "stream"
		s.pool.Report(res.Account.ID, stats.err)
	}
	s.recordEvent(r, ev, stats.usageSeen)
}

// messagesScope resolves which account ids may serve this anthropic
// request. A model a catalog claims goes to its owner in ownership
// precedence, anthropic-native speakers first; otherwise a request nobody
// can vouch for follows the shared verdict for unclaimed ids (hidden,
// unserved, unverifiable), and only when a catalog could not answer does
// it fall back as before: claude accounts (native execution, prompt
// caching and thinking blocks survive verbatim), else every provider that
// can serve the face through translation. Custom providers cannot serve
// Messages, so they never enter the scope. The consumer key's account
// scope always applies.
func (s *Server) messagesScope(r *http.Request, asked requestModel) ([]string, *routingRefusal) {
	keyScope := auth.KeyScope(r)
	if asked.raw == "" {
		return s.messagesFallback(keyScope)
	}
	if message := s.pausedScopeMessage(r); message != "" {
		return nil, pausedRefusal(message)
	}
	if asked.provider != "" {
		if !s.faceCapable(asked.provider, provider.FaceMessages) {
			return nil, notServed(asked.raw, fmt.Sprintf("provider %q cannot serve this API face", asked.provider))
		}
		scope, message := s.providerScope(asked.provider, keyScope, "")
		return scope, messagesScopeRefusal(message)
	}
	owner, evidence := s.chatOwner(r.Context(), provider.FaceMessages, asked.id, keyScope)
	if owner == "" {
		if refusal := refuseUnclaimed(asked, evidence, s.modelVisibility().bare[asked.id]); refusal != nil {
			return nil, refusal
		}
		return s.messagesFallback(keyScope)
	}
	if !isBuiltinProvider(owner) {
		return nil, notServed(asked.raw, fmt.Sprintf("provider %q cannot serve this API face", owner))
	}
	scope, message := s.providerScope(owner, keyScope, "no account available")
	return scope, messagesScopeRefusal(message)
}

// messagesScopeRefusal shapes an empty-scope explanation for the
// anthropic face: a 503, whatever the key's scope.
func messagesScopeRefusal(message string) *routingRefusal {
	if message == "" {
		return nil
	}
	return &routingRefusal{status: http.StatusServiceUnavailable, usage: usage.CodeNoAccounts, message: message}
}

// messagesFallback is the scope for a messages request no catalog could
// vouch for: claude accounts natively, else every face-capable account.
func (s *Server) messagesFallback(keyScope []string) ([]string, *routingRefusal) {
	cfg := s.cfg.Current()

	var claudeIDs []string
	for _, a := range cfg.EnabledAccounts() {
		if a.Provider == "claude" && providerRoutable(cfg, "claude") {
			claudeIDs = append(claudeIDs, a.ID)
		}
	}
	if len(claudeIDs) == 0 {
		scope, message := s.capableScope(provider.FaceMessages, keyScope)
		return scope, messagesScopeRefusal(message)
	}
	if len(keyScope) == 0 {
		return claudeIDs, nil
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
		return nil, messagesScopeRefusal("no claude account is inside this API key's account scope")
	}
	return both, nil
}

// capableScope returns every enabled registered account that may serve face,
// intersected with the key's account scope. It is the last-resort scope for
// a face no preferred provider can serve, and it never widens past
// capability: an unsupported custom account is excluded.
func (s *Server) capableScope(face provider.Face, keyScope []string) ([]string, string) {
	cfg := s.cfg.Current()
	var ids []string
	for _, a := range cfg.EnabledAccounts() {
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		if !providerRoutable(cfg, a.Provider) || !s.faceCapable(a.Provider, face) {
			continue
		}
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		return nil, fmt.Sprintf("no eligible account can serve the %s API; add or resume an account in the panel (hangar login --help)", face)
	}
	return ids, ""
}

// messagesSessionKey extracts the affinity key for anthropic traffic:
// explicit session headers first, then metadata.user_id (claude code's
// per-conversation id), then prompt_cache_key. It reads the shared probe so
// the body is decoded once per request.
func messagesSessionKey(r *http.Request, probe probeRequest) string {
	for _, h := range []string{"X-Session-Id", "Session-Id", "X-Hangar-Session", "Conversation-Id"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	if probe.Metadata != nil && probe.Metadata.UserID != "" {
		return probe.Metadata.UserID
	}
	return probe.PromptCacheKey
}

// writeMessagesUpstreamError shapes provider failures as anthropic errors.
func (s *Server) writeMessagesUpstreamError(w http.ResponseWriter, r *http.Request, err error) {
	var se *provider.StatusError
	if errors.As(err, &se) {
		s.writeUpstreamError(w, r, err)
		return
	}
	if errors.Is(err, pool.ErrNoAccounts) {
		writeMessagesError(w, http.StatusServiceUnavailable, "overloaded_error", noAccountsMessage)
		return
	}
	if status, retry, ok := coolingResponse(err); ok {
		if retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
		}
		writeMessagesError(w, status, anthropicErrorType(status), coolingMessage(status, retry))
		return
	}
	writeMessagesError(w, http.StatusBadGateway, "api_error", err.Error())
}

// anthropicRefusalType is the error type for a request Hangar itself
// refuses on this face: an unavailable scope reads as overloaded, as it
// always has; everything else keeps the status mapping.
func anthropicRefusalType(status int) string {
	if status == http.StatusServiceUnavailable {
		return "overloaded_error"
	}
	return anthropicErrorType(status)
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
