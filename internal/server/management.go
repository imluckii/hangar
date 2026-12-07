// This file holds the cliproxy-compatible management surface: the exact
// route trio a T3 "usage limit source" expects from its hub
// (GET /v0/management/auth-files, POST /v0/management/api-call,
// POST /v0/management/reset-quota). The group is guarded by the same
// consumer API keys as /v1/* and stays out of the panel's admin session
// machinery — these are key-authed machine endpoints.
//
// api-call is deliberately NOT a general proxy: the upstream URL must
// exact-match one of the whitelisted provider usage endpoints, redirects
// are never followed, and the only credential that ever leaves is the
// named account's own token substituted for the literal "$TOKEN$"
// placeholder in a header value (the cliproxy convention).
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// registerManagementRoutes mounts /v0/management/* behind the consumer
// key guard (the same store and middleware pattern as the /v1/* faces;
// with no keys configured the group stays open in lab mode, exactly like
// the proxy faces).
func (s *Server) registerManagementRoutes(mux *http.ServeMux) {
	guard := auth.ConsumerKeyAuth(s.keys)
	mux.Handle("GET /v0/management/auth-files", guard(http.HandlerFunc(s.handleManagementAuthFiles)))
	mux.Handle("POST /v0/management/api-call", guard(http.HandlerFunc(s.handleManagementAPICall)))
	mux.Handle("POST /v0/management/reset-quota", guard(http.HandlerFunc(s.handleManagementResetQuota)))
}

// ---- auth-files ----

// mgmtIDToken mirrors the id_token claims T3 reads off each auth file:
// the chatgpt workspace id (workspace grouping AND the key for per-account
// credit redemption) plus the plan labels.
type mgmtIDToken struct {
	ChatGPTAccountID string `json:"chatgpt_account_id,omitempty"`
	ChatGPTPlanType  string `json:"chatgpt_plan_type,omitempty"`
	PlanType         string `json:"plan_type,omitempty"`
}

// mgmtAuthFile is one pooled account in cliproxy's auth-files shape. id
// and auth_index are both the hangar account id (stable; auth_index is the
// opaque handle T3 echoes back on api-call / reset-quota).
type mgmtAuthFile struct {
	ID        string       `json:"id"`
	AuthIndex string       `json:"auth_index"`
	Provider  string       `json:"provider"`
	Email     string       `json:"email,omitempty"`
	Disabled  bool         `json:"disabled,omitempty"`
	IDToken   *mgmtIDToken `json:"id_token,omitempty"`
}

// authFileMeta is the display subset of a provider auth file. Credentials
// are deliberately not modeled — this read path must never leak tokens.
type authFileMeta struct {
	Email     string `json:"email"`
	AccountID string `json:"account_id"` // codex: the chatgpt workspace id
	PlanType  string `json:"plan_type"`
}

// readAuthMeta pulls the identity fields out of an account's auth file; a
// missing or unreadable file simply yields empties (the card degrades
// honestly, same rule as the panel's accountMeta).
func readAuthMeta(path string) authFileMeta {
	raw, err := os.ReadFile(path)
	if err != nil {
		return authFileMeta{}
	}
	var meta authFileMeta
	_ = json.Unmarshal(raw, &meta)
	return meta
}

// handleManagementAuthFiles serves one entry per active pool account
// (paused accounts are skipped — T3 filters disabled entries anyway), for
// all providers with a native account usage endpoint, within the caller's scope.
func (s *Server) handleManagementAuthFiles(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	files := make([]mgmtAuthFile, 0)
	for _, st := range s.pool.Statuses() {
		// Every known identity: the built-ins, the legacy tinygrad id and
		// configured custom providers. A custom account is a normal row
		// here; api-call stays whitelist-only, so it cannot reach a custom
		// upstream.
		if !cfg.KnownProvider(st.Provider) {
			continue
		}
		if scope := auth.KeyScope(r); len(scope) > 0 && !slices.Contains(scope, st.ID) {
			continue
		}
		if st.State == pool.StatePaused {
			continue
		}
		entry := mgmtAuthFile{ID: st.ID, AuthIndex: st.ID, Provider: st.Provider}
		meta := readAuthMeta(st.AuthFile)
		entry.Email = meta.Email
		if st.Provider == "grok" {
			if src, ok := s.providers[st.Provider].(interface {
				AccountEmail(provider.Account) (string, error)
			}); ok {
				entry.Email, _ = src.AccountEmail(provider.Account{AuthFile: st.AuthFile})
			}
		}
		if st.Provider == "codex" && (meta.AccountID != "" || meta.PlanType != "") {
			entry.IDToken = &mgmtIDToken{
				ChatGPTAccountID: meta.AccountID,
				ChatGPTPlanType:  meta.PlanType,
				PlanType:         meta.PlanType,
			}
		}
		files = append(files, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// ---- api-call ----

// mgmtAllowedCalls is the complete whitelist of upstream calls api-call
// will perform: exact URL (origin + path, nothing else) -> the one method
// that endpoint legitimately serves. Anything not in this map — different
// path, query string, http scheme, look-alike host — is refused with 403
// before any account or token work happens.
var mgmtAllowedCalls = map[string]string{
	"https://opencode.ai/zen/go/v1/usage":                                   http.MethodGet,
	"https://cli-chat-proxy.grok.com/v1/billing?format=credits":             http.MethodGet,
	"https://chatgpt.com/backend-api/wham/usage":                            http.MethodGet,
	"https://chatgpt.com/backend-api/wham/rate-limit-reset-credits":         http.MethodGet,
	"https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume": http.MethodPost,
	"https://api.anthropic.com/api/oauth/usage":                             http.MethodGet,
	"https://api.z.ai/api/coding/paas/v4/models":                            http.MethodGet,
}

func mgmtProviderForURL(url string) string {
	switch {
	case strings.HasPrefix(url, "https://chatgpt.com/"):
		return "codex"
	case strings.HasPrefix(url, "https://api.anthropic.com/"):
		return "claude"
	case strings.HasPrefix(url, "https://cli-chat-proxy.grok.com/"):
		return "grok"
	case url == "https://opencode.ai/zen/go/v1/usage":
		return "opencode-go"
	case url == "https://api.z.ai/api/coding/paas/v4/models":
		return "zai"
	}
	return ""
}

// mgmtCallAllowed reports whether (method, url) is one of the whitelisted
// usage-endpoint calls. Exact string match only — no prefixes, no query
// parsing, so the relay can never become a general-purpose token bearer.
func mgmtCallAllowed(method, url string) bool {
	m, ok := mgmtAllowedCalls[url]
	return ok && m == method
}

// tokenPlaceholder is the literal cliproxy-family clients put in header
// values ("Authorization": "Bearer $TOKEN$"); Hangar swaps in the
// account's own OAuth token, exactly like cliproxy's management api-call.
const tokenPlaceholder = "$TOKEN$"

type mgmtAPICallRequest struct {
	AuthIndex string            `json:"auth_index"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Header    map[string]string `json:"header"`
	Data      json.RawMessage   `json:"data"`
}

// mgmtAPICallResponse is the relay envelope: the upstream status plus the
// raw upstream body as a JSON-encoded STRING (T3 runs Schema.fromJsonString
// on it). Upstream error statuses ride the same envelope verbatim — T3
// surfaces the HTTP status itself — so hangar answers 200 whenever the
// call was placed, whatever the upstream said.
type mgmtAPICallResponse struct {
	StatusCode int    `json:"status_code"`
	Body       string `json:"body"`
}

// handleManagementAPICall performs one whitelisted upstream call as the
// account named by auth_index.
func (s *Server) handleManagementAPICall(w http.ResponseWriter, r *http.Request) {
	var in mgmtAPICallRequest
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 1<<20), &in); err != nil {
		return
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))

	// Whitelist first: a disallowed target 403s before anything leaves
	// the box, before any account lookup or token mint.
	if !mgmtCallAllowed(method, in.URL) {
		writeError(w, http.StatusForbidden,
			"url not allowed: only provider usage endpoints are relayed",
			"invalid_request_error")
		return
	}

	acct, prov, ok := s.mgmtAccount(in.AuthIndex)
	if !ok || !mgmtAccountInScope(r, acct.ID) {
		writeError(w, http.StatusNotFound, "unknown auth_index", "invalid_request_error")
		return
	}
	if acct.Provider != mgmtProviderForURL(in.URL) {
		writeError(w, http.StatusForbidden, "url not allowed for "+acct.Provider+" account", "invalid_request_error")
		return
	}
	src, ok := prov.(provider.TokenSource)
	if !ok {
		writeError(w, http.StatusBadGateway, "provider cannot mint account tokens", "server_error")
		return
	}
	// cliproxy clients send `data` as a JSON-encoded string ("raw request
	// body as string"); accept an object spelling too. Either way the
	// forwarded bytes are the decoded JSON.
	payload, err := decodeMgmtPayload(in.Data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "data: must be JSON (object or JSON-encoded string)", "invalid_request_error")
		return
	}
	token, accountID, err := src.AccessToken(r.Context(), acct)
	if err != nil {
		s.logger.Warn("management api-call: token unavailable",
			"account", acct.ID, "provider", acct.Provider, "error", err)
		writeError(w, http.StatusBadGateway, "account token unavailable", "server_error")
		return
	}

	if acct.Provider == "grok" {
		if in.Header == nil {
			in.Header = make(map[string]string)
		}
		// The billing endpoint speaks the same CLI protocol as inference.
		// Set the configured version after copying caller headers.
		for name := range in.Header {
			if strings.EqualFold(name, "x-grok-client-version") {
				delete(in.Header, name)
			}
		}
		in.Header["x-grok-client-version"] = s.cfg.Current().Providers.Grok.ClientVersion
	}
	res := doManagementUpstreamCall(r.Context(), mgmtHTTPClient, mgmtUpstreamCall{
		Method:    method,
		URL:       in.URL,
		Header:    in.Header,
		Body:      payload,
		Token:     token,
		AccountID: accountID,
		Provider:  acct.Provider,
	})
	if res.err != nil {
		s.logger.Warn("management api-call failed",
			"account", acct.ID, "url", in.URL, "error", res.err)
		writeError(w, http.StatusBadGateway, "upstream call failed", "server_error")
		return
	}
	s.logger.Info("management api-call",
		"key", auth.KeyName(r), "account", acct.ID,
		"provider", acct.Provider, "url", in.URL,
		"upstream_status", res.status)
	writeJSON(w, http.StatusOK, mgmtAPICallResponse{StatusCode: res.status, Body: res.body})
}

func mgmtAccountInScope(r *http.Request, id string) bool {
	scope := auth.KeyScope(r)
	return len(scope) == 0 || slices.Contains(scope, id)
}

// mgmtAccount resolves an auth_index to its pool account + provider.
// Paused accounts answer not-found: they never appear in auth-files, so
// their handle is dead to this surface too.
func (s *Server) mgmtAccount(id string) (provider.Account, provider.Provider, bool) {
	for _, st := range s.pool.Statuses() {
		if st.ID != id || st.State == pool.StatePaused {
			continue
		}
		prov, ok := s.providers[st.Provider]
		if !ok {
			continue
		}
		return provider.Account{
			ID:       st.ID,
			Provider: st.Provider,
			Label:    st.Label,
			AuthFile: st.AuthFile,
		}, prov, true
	}
	return provider.Account{}, nil, false
}

// decodeMgmtPayload normalizes the api-call body field: a JSON string is
// unwrapped to its contents, an object/array is forwarded as-is, absent or
// null means no body.
func decodeMgmtPayload(raw json.RawMessage) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if str, ok := v.(string); ok {
		return []byte(str), nil
	}
	return raw, nil
}

// ---- the whitelisted fetch itself ----

// mgmtUpstreamCall is one whitelisted upstream fetch performed as an
// account.
type mgmtUpstreamCall struct {
	Method    string
	URL       string
	Header    map[string]string
	Body      []byte
	Token     string
	AccountID string // codex chatgpt-account-id; "" when unknown
	Provider  string
}

type mgmtUpstreamResult struct {
	status int
	body   string
	err    error
}

// mgmtHTTPClient is the management relay's outbound client: 15s overall
// (T3's own client timeout is 15s), single attempt, no retries, and
// redirects are surfaced as their 3xx status instead of followed.
var mgmtHTTPClient = &http.Client{
	Timeout: 15 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// maxMgmtUpstreamBody caps how much of an upstream usage reply is read
// back; real usage payloads are a few KB.
const maxMgmtUpstreamBody = 4 << 20

// mgmtHopHeaders never cross the management relay (the transport owns
// them). Accept-encoding is dropped too, so the relayed body is never an
// opaque gzip blob T3 would have to decompress.
var mgmtHopHeaders = map[string]bool{
	"host":              true,
	"content-length":    true,
	"connection":        true,
	"transfer-encoding": true,
	"accept-encoding":   true,
}

// doManagementUpstreamCall builds and places the upstream request: forward
// the client's headers verbatim except for substituting the "$TOKEN$"
// placeholder with the account's own token, add the codex workspace header
// when the client didn't, then relay the upstream status + raw body.
func doManagementUpstreamCall(ctx context.Context, client *http.Client, call mgmtUpstreamCall) mgmtUpstreamResult {
	var body io.Reader
	if len(call.Body) > 0 {
		body = bytes.NewReader(call.Body)
	}
	req, err := http.NewRequestWithContext(ctx, call.Method, call.URL, body)
	if err != nil {
		return mgmtUpstreamResult{err: err}
	}

	hasContentType := false
	hasAuth := false
	hasAccountID := false
	for name, value := range call.Header {
		ln := strings.ToLower(name)
		if mgmtHopHeaders[ln] {
			continue
		}
		if strings.Contains(value, tokenPlaceholder) {
			value = strings.ReplaceAll(value, tokenPlaceholder, call.Token)
		}
		switch ln {
		case "content-type":
			hasContentType = value != ""
		case "authorization":
			hasAuth = value != ""
		case "chatgpt-account-id":
			hasAccountID = value != ""
		}
		req.Header.Set(name, value)
	}
	// The call is placed AS the account: when the client sent no
	// Authorization at all, attach the token ourselves. The whitelist
	// above is the guarantee this can only reach a usage endpoint.
	if !hasAuth && call.Token != "" {
		req.Header.Set("Authorization", "Bearer "+call.Token)
	}
	if len(call.Body) > 0 && !hasContentType {
		req.Header.Set("Content-Type", "application/json")
	}
	// The codex backend routes by the chatgpt workspace id; supply it when
	// the client didn't (hangar knows it from the account's credential).
	if call.Provider == "codex" && call.AccountID != "" && !hasAccountID {
		req.Header.Set("Chatgpt-Account-Id", call.AccountID)
	}

	resp, err := client.Do(req)
	if err != nil {
		return mgmtUpstreamResult{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMgmtUpstreamBody))
	if err != nil {
		return mgmtUpstreamResult{err: err}
	}
	return mgmtUpstreamResult{status: resp.StatusCode, body: string(raw)}
}

// ---- reset-quota ----

// handleManagementResetQuota clears hangar's cooldown bench for the named
// account (T3 calls it right after redeeming a rate-limit credit
// upstream). Clearing nothing is a success, and T3 tolerates failure with
// a warning — but an unknown handle still 404s so stale clients notice.
func (s *Server) handleManagementResetQuota(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AuthIndex string `json:"auth_index"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	acct, _, ok := s.mgmtAccount(in.AuthIndex)
	if !ok || !mgmtAccountInScope(r, acct.ID) {
		writeError(w, http.StatusNotFound, "unknown auth_index", "invalid_request_error")
		return
	}
	if s.pool.ClearCooldown(acct.ID) {
		s.auditAdminChange(r, auditObjectCooldown, auditActionClear, acct.ID, "cooldown")
	}
	writeJSON(w, http.StatusOK, mgmtAPICallResponse{StatusCode: http.StatusOK, Body: "{}"})
}
