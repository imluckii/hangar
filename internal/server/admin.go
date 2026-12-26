package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/usage"
)

// registerAdminRoutes mounts the admin API. Everything except login sits
// behind the admin session guard (first-run instances with no password set
// stay open for the setup wizard).
func (s *Server) registerAdminRoutes(mux *http.ServeMux) {
	guard := auth.AdminAuth(s.cfg, s.sessions)
	wrap := func(h http.HandlerFunc) http.Handler { return guard(h) }

	// Login mints the session; intentionally unguarded.
	mux.Handle("POST /api/admin/login", http.HandlerFunc(s.handleAdminLogin))
	mux.Handle("POST /api/admin/logout", wrap(s.handleAdminLogout))
	// Panel bootstrap state (unguarded: it says whether a password is needed).
	mux.Handle("GET /api/admin/auth/status", http.HandlerFunc(s.handleAdminAuthStatus))
	// While no password exists the group is open (first-run setup wizard);
	// once set, the guard requires a session and the handler checks `current`.
	mux.Handle("POST /api/admin/password", wrap(s.handleAdminPassword))
	mux.Handle("GET /api/admin/version", wrap(s.handleAdminVersion))
	mux.Handle("GET /api/admin/summary", wrap(s.handleAdminSummary))
	mux.Handle("GET /api/admin/accounts", wrap(s.handleAdminAccountsDetail))
	mux.Handle("GET /api/admin/quota-history", wrap(s.handleAdminQuotaHistory))
	mux.Handle("GET /api/admin/forecast", wrap(s.handleAdminForecast))
	mux.Handle("POST /api/admin/accounts/{id}/pause", wrap(s.handleAdminAccountPause))
	mux.Handle("POST /api/admin/accounts/{id}/resume", wrap(s.handleAdminAccountResume))
	mux.Handle("POST /api/admin/accounts/{id}/reauth/start", wrap(s.handleAdminAccountReauthStart))
	mux.Handle("POST /api/admin/accounts/{id}/reauth/key", wrap(s.handleAdminAccountReauthKey))
	mux.Handle("PATCH /api/admin/accounts/{id}", wrap(s.handleAdminAccountPatch))
	mux.Handle("DELETE /api/admin/accounts/{id}", wrap(s.handleAdminAccountRemove))
	mux.Handle("POST /api/admin/accounts/login/start", wrap(s.handleAdminLoginStart))
	mux.Handle("POST /api/admin/accounts/login/poll", wrap(s.handleAdminLoginPoll))
	mux.Handle("POST /api/admin/accounts/login/cancel", wrap(s.handleAdminLoginCancel))
	mux.Handle("POST /api/admin/accounts/key", wrap(s.handleAdminAccountKey))
	mux.Handle("GET /api/admin/settings", wrap(s.handleAdminSettingsGet))
	mux.Handle("PUT /api/admin/settings", wrap(s.handleAdminSettingsPut))
	mux.Handle("POST /api/admin/settings/auth", wrap(s.handleAdminSettingsAuthPost))
	mux.Handle("GET /api/admin/routing", wrap(s.handleAdminRoutingGet))
	mux.Handle("PUT /api/admin/routing", wrap(s.handleAdminRoutingPut))
	mux.Handle("GET /api/admin/models", wrap(s.handleAdminModels))
	mux.Handle("PUT /api/admin/models/visibility", wrap(s.handleAdminModelsVisibility))
	mux.Handle("DELETE /api/admin/models/relay-strays", wrap(s.handleAdminModelsRelayStrays))
	mux.Handle("GET /api/admin/providers", wrap(s.handleAdminProviders))
	mux.Handle("POST /api/admin/providers/custom", wrap(s.handleAdminCustomProviderCreate))
	mux.Handle("GET /api/admin/keys", wrap(s.handleAdminKeysList))
	mux.Handle("POST /api/admin/keys", wrap(s.handleAdminKeysCreate))
	mux.Handle("PATCH /api/admin/keys/{name}", wrap(s.handleAdminKeysPatch))
	mux.Handle("DELETE /api/admin/keys/{name}", wrap(s.handleAdminKeysDelete))
	mux.Handle("GET /api/admin/usage", wrap(s.handleAdminUsage))
	mux.Handle("GET /api/admin/insights", wrap(s.handleAdminInsights))
	s.registerInsightSections(mux, wrap)
	mux.Handle("GET /api/admin/events/recent", wrap(s.handleAdminEventsRecent))
	mux.Handle("GET /api/admin/events/stream", wrap(s.handleAdminEventsStream))
	// The panel's release check and Update button (update.go).
	s.registerUpdateRoutes(mux, wrap)
	mux.Handle("/api/admin/", wrap(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "unknown admin endpoint", "invalid_request_error")
	}))
}

func (s *Server) handleAdminVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  s.version,
		"accounts": len(s.cfg.Current().Accounts),
	})
}

// ---- auth ----

// clientAddr is the rate-limit key: the transport peer address only (no
// forwarded-for header — it is spoofable and behind the fleet gateway every
// request shares the gateway's peer anyway).
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// requestIsHTTPS reports whether the client's leg is TLS: either terminated
// here or by the reverse proxy in front (X-Forwarded-Proto).
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// setAdminSessionCookie mints the panel cookie. Secure is set whenever the
// client leg is HTTPS (direct TLS or the reverse proxy's X-Forwarded-Proto),
// so a plain-HTTP first run still works while a proxied deployment gets a
// cookie that never leaks over cleartext.
func setAdminSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.AdminSessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((24 * time.Hour).Seconds()),
	})
}

// clearAdminSessionCookie expires the panel cookie.
func clearAdminSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.AdminSessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// loginThrottled answers a rate-limited auth attempt and reports true when
// the caller should stop.
func (s *Server) loginThrottled(w http.ResponseWriter, r *http.Request) bool {
	wait, ok := s.loginLimit.Allow(clientAddr(r))
	if ok {
		return false
	}
	secs := int(wait.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeError(w, http.StatusTooManyRequests,
		fmt.Sprintf("too many failed attempts; try again in %ds", secs),
		"authentication_error")
	return true
}

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	if cfg.Admin.AuthMode == config.AuthModeGateway {
		// A reverse proxy owns human auth in this mode; the panel shows
		// this message as a notice instead of the password form.
		writeError(w, http.StatusForbidden, "admin sign-in is handled by the reverse proxy in front of the panel", "authentication_error")
		return
	}
	if s.loginThrottled(w, r) {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &body); err != nil {
		return
	}
	if cfg.Admin.PasswordHash == "" {
		writeError(w, http.StatusConflict, "admin password not configured yet (first run)", "invalid_request_error")
		return
	}
	if !auth.VerifyAdminPassword(cfg, body.Password) {
		s.loginLimit.Fail(clientAddr(r))
		writeError(w, http.StatusUnauthorized, "invalid password", "authentication_error")
		return
	}
	s.loginLimit.Reset(clientAddr(r))
	token, err := s.sessions.Create()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session", "server_error")
		return
	}
	setAdminSessionCookie(w, r, token)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil {
		s.sessions.Revoke(cookie.Value)
	}
	clearAdminSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAdminAuthStatus answers the panel's first question on load: is this
// a first run (no password yet), how is admin auth configured, and do we
// already hold access? It is intentionally unguarded — it leaks no secrets
// and the login screen needs it before any session exists. A valid gateway
// trust header counts as authed so the panel boots straight in when fronted
// by the auth-gateway (no login wall, no redirect loop).
func (s *Server) handleAdminAuthStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	authed := false
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil {
		authed = s.sessions.Valid(cookie.Value)
	}
	if !authed && auth.GatewayTrusted(cfg, r) {
		authed = true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"password_set": cfg.Admin.PasswordHash != "",
		"auth_mode":    cfg.Admin.AuthMode,
		"authed":       authed,
		"version":      s.version,
	})
}

// adminAuthenticated reports whether the caller presents admin access
// directly: a live session cookie or the gateway trust header. The route
// guard already enforces this; flip endpoints re-check explicitly so even
// the open first-run state can never let a caller without either lock the
// owner out.
func (s *Server) adminAuthenticated(r *http.Request) bool {
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil && s.sessions.Valid(cookie.Value) {
		return true
	}
	return auth.GatewayTrusted(s.cfg.Current(), r)
}

// minAdminPassword is the floor for bootstrap and rotated passwords.
const minAdminPassword = auth.MinAdminPassword

// handleAdminPassword sets or rotates the admin password (bcrypt, exactly as
// auth.HashPassword does).
//
// Bootstrap — no password configured yet: the body is {"password": "..."}.
// The endpoint is reachable only from loopback in that state (serve forces
// the loopback bind until a password exists).
//
// Rotation — a password exists: a valid admin session plus
// {"current": "...", "next": "..."} is required. Other sessions are revoked.
func (s *Server) handleAdminPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"` // bootstrap: the new password
		Current  string `json:"current"`  // rotation: the existing password
		Next     string `json:"next"`     // rotation: the new password
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &body); err != nil {
		return
	}
	cfg := s.cfg.Current()
	bootstrap := cfg.Admin.PasswordHash == ""
	next := body.Password
	if !bootstrap {
		if s.loginThrottled(w, r) {
			return
		}
		next = body.Next
		if !auth.VerifyAdminPassword(cfg, body.Current) {
			s.loginLimit.Fail(clientAddr(r))
			writeError(w, http.StatusUnauthorized, "current password is wrong", "authentication_error")
			return
		}
		s.loginLimit.Reset(clientAddr(r))
	}
	if len(next) < minAdminPassword {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("password must be at least %d characters", minAdminPassword),
			"invalid_request_error")
		return
	}
	hash, err := auth.HashPassword(next)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not hash password", "server_error")
		return
	}
	if _, err := s.cfg.Edit(func(c *config.Config) { c.Admin.PasswordHash = hash }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	if bootstrap {
		s.auditAdminChangeAs(auditActorBootstrap, r, auditObjectPassword, auditActionCreate, "", "password")
		// Mint the session right here: the setup screen walks straight into
		// the panel instead of bouncing through the login form.
		if token, err := s.sessions.Create(); err == nil {
			setAdminSessionCookie(w, r, token)
		} else {
			s.logger.Warn("admin password set but session mint failed", "error", err)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "bootstrap": true, "authed": true})
		return
	}
	// Rotation: keep this browser signed in, drop every other session.
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil {
		s.sessions.RevokeAllExcept(cookie.Value)
	} else {
		s.sessions.RevokeAllExcept("")
	}
	s.auditAdminChange(r, auditObjectPassword, auditActionRotate, "", "password")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- dashboard summary ----

// rpmSeries builds a stable 60-point per-minute series from minute buckets,
// zero-filling gaps so the chart shows a true timeline.
func rpmSeries(rows []usage.AggRow) []map[string]any {
	byMinute := make(map[string]usage.AggRow, len(rows))
	for _, r := range rows {
		byMinute[r.Bucket.UTC().Format(time.RFC3339)] = r
	}
	out := make([]map[string]any, 0, 60)
	now := time.Now().UTC().Truncate(time.Minute)
	for i := 59; i >= 0; i-- {
		t := now.Add(-time.Duration(i) * time.Minute)
		key := t.Format(time.RFC3339)
		r := byMinute[key]
		out = append(out, map[string]any{
			"t":        key,
			"requests": r.Requests,
			"errors":   r.Errors,
		})
	}
	return out
}

func (s *Server) handleAdminSummary(w http.ResponseWriter, r *http.Request) {
	health := s.pool.Health()
	resp := map[string]any{
		"pool":            health,
		"uptime_seconds":  int64(time.Since(s.startedAt).Seconds()),
		"active_sessions": health.ActiveAffinities,
	}
	keys := s.cfg.Current().APIKeys
	enabled := 0
	for _, k := range keys {
		if !k.Disabled {
			enabled++
		}
	}
	resp["keys"] = map[string]int{"total": len(keys), "enabled": enabled}

	if s.usageQ != nil {
		ctx := r.Context()
		now := time.Now()
		rpm, _ := s.usageQ.StatsSince(ctx, now.Add(-time.Minute))
		five, _ := s.usageQ.StatsSince(ctx, now.Add(-5*time.Minute))
		rate := 0.0
		if five.Requests > 0 {
			rate = float64(five.Errors) / float64(five.Requests)
		}
		resp["requests_per_minute"] = rpm.Requests
		resp["window_5m"] = map[string]any{
			"requests":   five.Requests,
			"errors":     five.Errors,
			"error_rate": rate,
		}
		// 60-minute chart series + today's totals (UTC day).
		if rows, err := s.usageQ.Aggregate(ctx, usage.AggregateQuery{
			Since: now.Add(-60 * time.Minute), Bucket: usage.BucketMinute, GroupBy: usage.GroupNone,
		}); err == nil {
			resp["rpm_series"] = rpmSeries(rows)
		}
		if rows, err := s.usageQ.Aggregate(ctx, usage.AggregateQuery{
			Since: now.UTC().Truncate(24 * time.Hour), Bucket: usage.BucketDay, GroupBy: usage.GroupNone,
		}); err == nil && len(rows) == 1 {
			resp["today"] = map[string]any{
				"requests":   rows[0].Requests,
				"errors":     rows[0].Errors,
				"tokens_in":  rows[0].InputTokens,
				"tokens_out": rows[0].OutputTokens,
				"cached":     rows[0].CachedTokens,
			}
		}
	} else {
		resp["requests_per_minute"] = 0
		resp["window_5m"] = nil
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- accounts ----

// setAccountEnabled flips one account's enabled flag in config.yaml
// (atomically). An unknown id aborts from inside the edit, before anything
// is written.
func (s *Server) setAccountEnabled(id string, enabled bool) error {
	_, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.Accounts {
			if c.Accounts[i].ID != id {
				continue
			}
			if enabled {
				c.Accounts[i].Enabled = nil // yaml drops the key; default true
			} else {
				v := false
				c.Accounts[i].Enabled = &v
			}
			return nil
		}
		return fmt.Errorf("%w %q", errUnknownAccount, id)
	})
	return err
}

// errUnknownAccount and errUnknownKey are returned from inside a config edit
// when the id or name a request names is not in the config. The handler maps
// them to 404; because they come back out of the edit, the refusal never
// rewrites config.yaml or its backup.
var (
	errUnknownAccount = errors.New("unknown account")
	errUnknownKey     = errors.New("unknown key")
)

func (s *Server) handleAdminAccountPause(w http.ResponseWriter, r *http.Request) {
	s.handleAccountEnable(w, r, false)
}

func (s *Server) handleAdminAccountResume(w http.ResponseWriter, r *http.Request) {
	s.handleAccountEnable(w, r, true)
}

func (s *Server) handleAccountEnable(w http.ResponseWriter, r *http.Request, enabled bool) {
	id := r.PathValue("id")
	if err := s.setAccountEnabled(id, enabled); err != nil {
		if errors.Is(err, errUnknownAccount) {
			writeError(w, http.StatusNotFound, err.Error(), "invalid_request_error")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	action := auditActionPause
	if enabled {
		action = auditActionResume
	}
	s.auditAdminChange(r, auditObjectAccount, action, id, "enabled")
	for _, st := range s.pool.Statuses() {
		if st.ID == id {
			writeJSON(w, http.StatusOK, st)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

// maxAccountLabel bounds an account's name: it is printed in list rows and
// sheet titles, and (lowercased) it is the fill-first order key.
const maxAccountLabel = 64

// handleAdminAccountPatch renames one account. The name is the config.yaml
// `label` — what the panel prints and the fill-first sort key. The id never
// changes: usage rows, quota windows and key pins all name an account by
// id, so a rename orphans nothing. The pool reads the new snapshot on its
// next pick; nothing to restart.
func (s *Server) handleAdminAccountPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Label *string `json:"label"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	if in.Label == nil {
		writeError(w, http.StatusBadRequest, "label is required", "invalid_request_error")
		return
	}
	label := strings.TrimSpace(*in.Label)
	if msg := accountLabelProblem(label); msg != "" {
		writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
		return
	}
	var beforeLabel string
	if a, ok := s.cfg.Current().AccountByID(id); ok {
		beforeLabel = a.Label
	}
	_, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.Accounts {
			if c.Accounts[i].ID != id {
				continue
			}
			c.Accounts[i].Label = label
			return nil
		}
		return fmt.Errorf("%w %q", errUnknownAccount, id)
	})
	if err != nil {
		if errors.Is(err, errUnknownAccount) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", id), "invalid_request_error")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.auditAdminChange(r, auditObjectAccount, auditActionUpdate, id,
		auditFields(auditPairOf("label", beforeLabel, label))...)
	for _, st := range s.pool.Statuses() {
		if st.ID == id {
			writeJSON(w, http.StatusOK, st)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "label": label})
}

// accountLabelProblem says why a name cannot be an account label, or "".
func accountLabelProblem(label string) string {
	switch {
	case label == "":
		return "label cannot be empty"
	case len(label) > maxAccountLabel:
		return fmt.Sprintf("label is %d characters; the limit is %d", len(label), maxAccountLabel)
	case strings.ContainsFunc(label, unicode.IsControl):
		return "label cannot contain control characters"
	}
	return ""
}

// ---- routing ----

// failoverDTO is the routing failover block. On the way in every field is
// optional: an omitted one keeps the stored value.
type failoverDTO struct {
	MaxAttempts       *int             `json:"max_attempts"`
	Cooldown          *string          `json:"cooldown"`
	TransientStatuses *[]int           `json:"transient_statuses"`
	HoldThrottle      *holdThrottleDTO `json:"hold_throttle"`
}

type holdThrottleDTO struct {
	Enabled *bool   `json:"enabled"`
	MaxWait *string `json:"max_wait"`
}

// routingDTO is the routing document. GET fills every field plus rev, the
// config revision it was read from. PUT requires that rev, so a document
// read before another save landed is refused (409) instead of overwriting
// it, and treats every other field as optional: an omitted field keeps the
// stored value, so a one-field edit never carries stale siblings from a tab
// opened hours ago.
type routingDTO struct {
	Rev string `json:"rev"`
	// Strategy, SessionAffinity, AffinityTTL and Failover are the routing
	// knobs; each is optional on the way in.
	Strategy        *string      `json:"strategy"`
	SessionAffinity *bool        `json:"session_affinity"`
	AffinityTTL     *string      `json:"affinity_ttl"`
	Failover        *failoverDTO `json:"failover"`
	// EarliestLimitReset is the effective setting on the way out (never
	// nil) and optional on the way in: left out keeps the stored value.
	EarliestLimitReset *bool `json:"earliest_limit_reset,omitempty"`
	// AccountOrder is the fill-first order by account id, as dragged in the
	// panel. Always a list on the way out (never null) so the panel can move
	// through it; on the way in an omitted order keeps the stored one.
	AccountOrder *[]string `json:"account_order"`
}

// routingToDTO renders the stored routing with the revision it was read from.
func routingToDTO(rev string, rt config.Routing) routingDTO {
	order := rt.AccountOrder
	if order == nil {
		order = []string{}
	}
	earliest := rt.ReportsEarliestReset()
	strategy := rt.Strategy
	affinity := rt.SessionAffinity
	ttl := rt.AffinityTTL.D().String()
	attempts := rt.Failover.MaxAttempts
	cooldown := rt.Failover.Cooldown.D().String()
	statuses := rt.Failover.TransientStatuses
	holdEnabled := rt.Failover.HoldThrottle.Enabled
	holdWait := rt.Failover.HoldThrottle.MaxWait.D().String()
	return routingDTO{
		Rev:                rev,
		Strategy:           &strategy,
		SessionAffinity:    &affinity,
		AffinityTTL:        &ttl,
		EarliestLimitReset: &earliest,
		AccountOrder:       &order,
		Failover: &failoverDTO{
			MaxAttempts:       &attempts,
			Cooldown:          &cooldown,
			TransientStatuses: &statuses,
			HoldThrottle:      &holdThrottleDTO{Enabled: &holdEnabled, MaxWait: &holdWait},
		},
	}
}

// applyRoutingDTO merges a routing document into rt. A field the document
// left out keeps the stored value, at every level; a duration that does not
// parse is refused before anything is written.
func applyRoutingDTO(rt *config.Routing, in routingDTO) error {
	if in.Strategy != nil {
		rt.Strategy = *in.Strategy
	}
	if in.SessionAffinity != nil {
		rt.SessionAffinity = *in.SessionAffinity
	}
	if in.AffinityTTL != nil {
		ttl, err := time.ParseDuration(*in.AffinityTTL)
		if err != nil {
			return fmt.Errorf("affinity_ttl: %v", err)
		}
		rt.AffinityTTL = config.Duration(ttl)
	}
	if in.EarliestLimitReset != nil {
		rt.EarliestLimitReset = in.EarliestLimitReset
	}
	if in.AccountOrder != nil {
		rt.AccountOrder = *in.AccountOrder
	}
	if f := in.Failover; f != nil {
		if f.MaxAttempts != nil {
			rt.Failover.MaxAttempts = *f.MaxAttempts
		}
		if f.Cooldown != nil {
			cooldown, err := time.ParseDuration(*f.Cooldown)
			if err != nil {
				return fmt.Errorf("failover.cooldown: %v", err)
			}
			rt.Failover.Cooldown = config.Duration(cooldown)
		}
		if f.TransientStatuses != nil {
			rt.Failover.TransientStatuses = *f.TransientStatuses
		}
		if h := f.HoldThrottle; h != nil {
			if h.Enabled != nil {
				rt.Failover.HoldThrottle.Enabled = *h.Enabled
			}
			if h.MaxWait != nil {
				holdWait, err := time.ParseDuration(*h.MaxWait)
				if err != nil {
					return fmt.Errorf("failover.hold_throttle.max_wait: %v", err)
				}
				rt.Failover.HoldThrottle.MaxWait = config.Duration(holdWait)
			}
		}
	}
	return nil
}

// errStaleRouting is the routing PUT reply for a document read before the
// config last changed. Same shape as the settings PUT's stale reply.
const errStaleRouting = "routing changed since it was loaded (another tab or device saved first). It was reloaded; apply the change to the new copy."

// errStaleRevision aborts an edit whose revision the client sent no longer
// matches the live config: the draft was read before another save landed.
var errStaleRevision = errors.New("stale revision")

func (s *Server) handleAdminRoutingGet(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	writeJSON(w, http.StatusOK, routingToDTO(config.Revision(cfg), cfg.Routing))
}

func (s *Server) handleAdminRoutingPut(w http.ResponseWriter, r *http.Request) {
	var in routingDTO
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	if strings.TrimSpace(in.Rev) == "" {
		writeError(w, http.StatusBadRequest, "rev: required; it is the rev GET /api/admin/routing returns", "invalid_request_error")
		return
	}
	// A document read before the config last changed would overwrite
	// whatever landed since with its stale copy. Checked before the edit so
	// a stale document never rewrites the file, and again inside it, on the
	// locked draft, so nothing can land between the two.
	before := s.cfg.Current()
	if in.Rev != config.Revision(before) {
		writeError(w, http.StatusConflict, errStaleRouting, "conflict_error")
		return
	}
	beforeRouting := before.Routing
	after, err := s.cfg.EditChecked(func(c *config.Config) error {
		if in.Rev != config.Revision(c) {
			return errStaleRevision
		}
		return applyRoutingDTO(&c.Routing, in)
	})
	if err != nil {
		if errors.Is(err, errStaleRevision) {
			writeError(w, http.StatusConflict, errStaleRouting, "conflict_error")
			return
		}
		// A duration that did not parse, or the validator's own words: a
		// bad strategy or an unknown account id in the order never reaches
		// the file.
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.auditAdminChange(r, auditObjectRouting, auditActionUpdate, "",
		routingAuditFields(beforeRouting, after.Routing)...)
	writeJSON(w, http.StatusOK, routingToDTO(config.Revision(after), after.Routing))
}

// ---- consumer keys ----

type keyDTO struct {
	Name     string   `json:"name"`
	KeyHash  string   `json:"key_hash"`
	Disabled bool     `json:"disabled"`
	RPM      int      `json:"rpm,omitempty"`
	Accounts []string `json:"accounts,omitempty"`
	LastUsed *string  `json:"last_used,omitempty"`
	Created  *string  `json:"created,omitempty"`
	// Environment names the environment owning this key (key_name join);
	// empty for a client key, so it is omitted from the JSON.
	Environment string `json:"environment,omitempty"`
}

// keyToDTO renders one key. lastUsed is the key store's stamp for it: the
// time is runtime state and lives there, not in the config entry.
func keyToDTO(k config.APIKey, lastUsed time.Time) keyDTO {
	var last, created *string
	if !lastUsed.IsZero() {
		v := lastUsed.UTC().Format(time.RFC3339)
		last = &v
	}
	if !k.Created.IsZero() {
		v := k.Created.UTC().Format(time.RFC3339)
		created = &v
	}
	return keyDTO{
		Name:     k.Name,
		KeyHash:  k.KeyHash,
		Disabled: k.Disabled,
		RPM:      k.RPM,
		Accounts: k.Accounts,
		LastUsed: last,
		Created:  created,
	}
}

// environmentKeyOwners maps every environment's consumer key name to the
// environment name. A nil EnvStore means no environments (empty map, no
// error); a store failure is the caller's to handle.
func (s *Server) environmentKeyOwners(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	if s.envs == nil {
		return out, nil
	}
	rows, err := s.envs.ListEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.KeyName] = row.Name
	}
	return out, nil
}

// envKeyReservedMsg is the create refusal for any env- name: those belong to
// environments, which own exactly one key each.
const envKeyReservedMsg = "key names starting with env- are reserved for environments; connect a machine instead"

func (s *Server) handleAdminKeysList(w http.ResponseWriter, r *http.Request) {
	keys := s.cfg.Current().APIKeys
	owners, err := s.environmentKeyOwners(r.Context())
	if err != nil {
		// The key list is the panel's primary view; a flaky environment read
		// must not blank it. Serve unjoined and log.
		s.logger.Warn("key list: environment join failed", "error", err)
		owners = nil
	}
	out := make([]keyDTO, 0, len(keys))
	for _, k := range keys {
		dto := keyToDTO(k, s.keys.LastUsed(k.Name))
		dto.Environment = owners[k.Name]
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

func (s *Server) handleAdminKeysCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string   `json:"name"`
		RPM      int      `json:"rpm"`
		Accounts []string `json:"accounts"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		writeError(w, http.StatusBadRequest, "name: must not be empty", "invalid_request_error")
		return
	}
	// One key per environment: env- names are minted by enroll only, never by
	// hand. The prefix check always holds; the join catches a name that is an
	// environment's key_name without the prefix (never minted that way, but
	// the store is the truth).
	if strings.HasPrefix(in.Name, envKeyPrefix) {
		writeError(w, http.StatusConflict, envKeyReservedMsg, "invalid_request_error")
		return
	}
	owners, err := s.environmentKeyOwners(r.Context())
	if err != nil {
		s.logger.Warn("key create: environment join failed", "error", err)
	} else if _, ok := owners[in.Name]; ok {
		writeError(w, http.StatusConflict, envKeyReservedMsg, "invalid_request_error")
		return
	}
	raw, hash, err := auth.GenerateKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	created := time.Now().UTC()
	cfg, err := s.cfg.Edit(func(c *config.Config) {
		c.APIKeys = append(c.APIKeys, config.APIKey{
			Name:     in.Name,
			KeyHash:  hash,
			RPM:      in.RPM,
			Accounts: in.Accounts,
			Created:  created,
		})
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	var stored config.APIKey
	for _, k := range cfg.APIKeys {
		if k.Name == in.Name {
			stored = k
		}
	}
	// A fresh key has never been used, whatever a retired key of the same
	// name did.
	s.keys.Forget(in.Name)
	dto := keyToDTO(stored, time.Time{})
	s.auditAdminChange(r, auditObjectKey, auditActionCreate, in.Name, "name", "rpm", "accounts")
	// The raw key is shown exactly once, on creation.
	writeJSONWithRawKey(w, http.StatusCreated, dto, raw)
}

func writeJSONWithRawKey(w http.ResponseWriter, code int, dto keyDTO, raw string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"key": dto,
		"raw": raw, // plaintext; store it now, it is never shown again
	})
}

func (s *Server) handleAdminKeysPatch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var in struct {
		Disabled *bool     `json:"disabled"`
		RPM      *int      `json:"rpm"`
		Accounts *[]string `json:"accounts"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	owners, ownerErr := s.environmentKeyOwners(r.Context())
	if ownerErr != nil {
		s.logger.Warn("key patch: environment join failed", "error", ownerErr)
	}
	// An environment's key is the machine's single secret and covers every
	// account by definition: scoping it would silently narrow that machine.
	// disabled and rpm stay adjustable (off-switch and throttle).
	if in.Accounts != nil {
		owned := false
		if ownerErr != nil {
			// Fall back to the reserved prefix: every enrolled key carries it,
			// so a flaky read never opens the scoping leak.
			owned = strings.HasPrefix(name, envKeyPrefix)
		} else {
			_, owned = owners[name]
		}
		if owned {
			writeError(w, http.StatusBadRequest,
				"an environment key covers every account; scope a client key instead",
				"invalid_request_error")
			return
		}
	}
	var beforeKey config.APIKey
	for _, k := range s.cfg.Current().APIKeys {
		if k.Name == name {
			beforeKey = k
			break
		}
	}
	// The lookup happens inside the edit, so an unknown name aborts it
	// before anything is written.
	cfg, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.APIKeys {
			if c.APIKeys[i].Name != name {
				continue
			}
			if in.Disabled != nil {
				c.APIKeys[i].Disabled = *in.Disabled
			}
			if in.RPM != nil {
				c.APIKeys[i].RPM = *in.RPM
			}
			if in.Accounts != nil {
				c.APIKeys[i].Accounts = *in.Accounts
			}
			return nil
		}
		return fmt.Errorf("%w %q", errUnknownKey, name)
	})
	if err != nil {
		if errors.Is(err, errUnknownKey) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown key %q", name), "invalid_request_error")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	for _, k := range cfg.APIKeys {
		if k.Name == name {
			dto := keyToDTO(k, s.keys.LastUsed(k.Name))
			dto.Environment = owners[k.Name]
			s.auditAdminChange(r, auditObjectKey, auditActionUpdate, name, keyAuditFields(beforeKey, k)...)
			writeJSON(w, http.StatusOK, dto)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("unknown key %q", name), "invalid_request_error")
}

func (s *Server) handleAdminKeysDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	// Resolve the environment set first: an environment's key must be removed
	// with its environment (the row would otherwise outlive its only secret).
	// A store error refuses the delete rather than risk that orphan.
	owners, err := s.environmentKeyOwners(r.Context())
	if err != nil {
		s.logger.Warn("key delete: environment lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "could not check environments; retry", "server_error")
		return
	}
	if envName, ok := owners[name]; ok {
		writeError(w, http.StatusConflict,
			fmt.Sprintf("this key belongs to the %s environment; remove the environment instead", envName),
			"invalid_request_error")
		return
	}
	if _, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.APIKeys {
			if c.APIKeys[i].Name != name {
				continue
			}
			c.APIKeys = append(c.APIKeys[:i], c.APIKeys[i+1:]...)
			return nil
		}
		return fmt.Errorf("%w %q", errUnknownKey, name)
	}); err != nil {
		if errors.Is(err, errUnknownKey) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown key %q", name), "invalid_request_error")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	// The stamp dies with the key, in memory and in the key store's state.
	s.keys.Forget(name)
	s.auditAdminChange(r, auditObjectKey, auditActionDelete, name)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
}

// ---- usage + live feed ----

// autoBucket picks a resolution for the requested window.
func autoBucket(window time.Duration) usage.Bucket {
	switch {
	case window <= 6*time.Hour:
		return usage.BucketMinute
	case window <= 14*24*time.Hour:
		return usage.BucketHour
	default:
		return usage.BucketDay
	}
}

// usageQueryTimeout bounds one admin aggregate: it shares the sqlite
// connection with the usage writer, so a pathological range must fail
// instead of starving request recording.
const usageQueryTimeout = 10 * time.Second

// maxUsageRows is the hard row cap on one aggregate reply. The panel never
// plots more; anything past this is truncated and flagged.
const maxUsageRows = 50000

// dataStarter is the store extension that reports the oldest retained
// request timestamp, which is what tells the panel how much of a requested
// window actually exists. The reply carries it as unix milliseconds
// (0 = empty store), matching the requests table's ts unit.
type dataStarter interface {
	DataStartMS(ctx context.Context) (int64, error)
}

// plausibleTime rejects epochs a client almost certainly sent in the wrong
// unit: before 2007-01-01 (all pre-Hangar history) or beyond 1e11 seconds
// (a millisecond timestamp read as seconds lands past year 5000).
func plausibleTime(name string, t time.Time) (int, string) {
	switch {
	case t.Before(time.Date(2007, 1, 1, 0, 0, 0, 0, time.UTC)):
		return http.StatusBadRequest, fmt.Sprintf("%s: %s is before 2007; use unix seconds or RFC3339", name, t.UTC().Format(time.RFC3339))
	case t.Unix() > 100_000_000_000:
		return http.StatusBadRequest, fmt.Sprintf("%s: %d looks like unix milliseconds; use unix seconds", name, t.Unix())
	}
	return 0, ""
}

func (s *Server) handleAdminUsage(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	q := r.URL.Query()
	var since time.Time
	var until time.Time
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		t, err := parseTimeParam(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "from: must be unix seconds or RFC3339", "invalid_request_error")
			return
		}
		if code, msg := plausibleTime("from", t); code != 0 {
			writeError(w, code, msg, "invalid_request_error")
			return
		}
		since = t
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		t, err := parseTimeParam(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "to: must be unix seconds or RFC3339", "invalid_request_error")
			return
		}
		if code, msg := plausibleTime("to", t); code != 0 {
			writeError(w, code, msg, "invalid_request_error")
			return
		}
		until = t
	}

	// Clamp BEFORE validating: a future "to" means "through now", which is
	// what every panel poll actually wants. Only a range that is still
	// inverted after the clamp is a genuine client error.
	now := time.Now().UTC()
	if until.IsZero() || until.After(now) {
		until = now
	}
	if since.IsZero() {
		window, err := parseWindow(q.Get("window"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
		if window <= 0 {
			window = 24 * time.Hour
		}
		if window > 366*24*time.Hour {
			window = 366 * 24 * time.Hour
		}
		since = until.Add(-window)
	}
	if !since.Before(until) {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("empty range: from (%s) must be before to (%s)", since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339)),
			"invalid_request_error")
		return
	}
	if until.Sub(since) > 366*24*time.Hour {
		since = until.Add(-366 * 24 * time.Hour)
	}

	groupBy := usage.GroupBy(strings.TrimSpace(q.Get("group_by")))
	if groupBy == "" {
		groupBy = usage.GroupNone
	}
	bucket := usage.Bucket(strings.TrimSpace(q.Get("bucket")))
	if bucket == "" {
		bucket = autoBucket(until.Sub(since))
	}
	if !usage.ValidBucket(bucket) {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("bucket: unknown resolution %q (want minute, hour or day)", bucket),
			"invalid_request_error")
		return
	}
	if !usage.ValidGroupBy(groupBy) {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("group_by: unknown dimension %q", groupBy),
			"invalid_request_error")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageQueryTimeout)
	defer cancel()
	rows, err := s.usageQ.Aggregate(ctx, usage.AggregateQuery{
		Since:   since,
		Until:   until,
		Bucket:  bucket,
		GroupBy: groupBy,
	})
	if err != nil {
		// Validation was done above; anything left (SQLITE_BUSY, I/O) is a
		// server fault, not an invalid request.
		if ctx.Err() != nil {
			writeError(w, http.StatusGatewayTimeout, "usage query timed out; narrow the range or raise bucket", "server_error")
			return
		}
		s.logger.Warn("admin usage aggregate failed", "error", err)
		writeError(w, http.StatusInternalServerError, "couldn’t read usage; retry", "server_error")
		return
	}
	// Account rows follow the live account list: historical groups whose
	// credentials/config were removed keep their raw rows in the store but
	// must not surface as accounts in the panel. Nothing is deleted.
	if groupBy == usage.GroupAccount {
		live := s.liveAccountIDs()
		kept := rows[:0]
		for _, row := range rows {
			if row.Group == "" || live[row.Group] {
				kept = append(kept, row)
			}
		}
		rows = kept
	}
	truncated := false
	if len(rows) > maxUsageRows {
		rows = rows[:maxUsageRows]
		truncated = true
	}
	if rows == nil {
		rows = []usage.AggRow{} // never `rows: null`
	}
	resp := map[string]any{
		"window":    until.Sub(since).Round(time.Second).String(),
		"from":      since.UTC().Format(time.RFC3339),
		"to":        until.UTC().Format(time.RFC3339),
		"bucket":    string(bucket),
		"group_by":  string(groupBy),
		"rows":      rows,
		"truncated": truncated,
	}
	// data_start is the oldest retained request in unix milliseconds (0 on
	// an empty store): the panel clamps compare windows to real coverage
	// instead of comparing a full month against a few retained days.
	resp["data_start"] = s.usageDataStartMS(ctx)
	writeJSON(w, http.StatusOK, resp)
}

// liveAccountIDs is the set of account ids present in the current config —
// the truth for what the panel should treat as an account. Historical usage
// rows for removed accounts stay in the store but never surface as accounts.
func (s *Server) liveAccountIDs() map[string]bool {
	cfg := s.cfg.Current()
	out := make(map[string]bool, len(cfg.Accounts))
	for _, a := range cfg.Accounts {
		out[a.ID] = true
	}
	return out
}

// usageDataStartMS reports the oldest retained request time as unix ms, 0
// when the store is empty or unreadable.
func (s *Server) usageDataStartMS(ctx context.Context) int64 {
	if s.usageQ == nil {
		return 0
	}
	ds, ok := s.usageQ.(dataStarter)
	if !ok {
		return 0
	}
	ms, err := ds.DataStartMS(ctx)
	if err != nil || ms < 0 {
		return 0
	}
	return ms
}

// parseWindow parses the window hint: Go durations plus the d/w suffixes
// the panel sends ("30d", "8w").
func parseWindow(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d, nil
	}
	if n, suffix, ok := cutDurationSuffix(v); ok {
		switch suffix {
		case "d":
			return time.Duration(n) * 24 * time.Hour, nil
		case "w":
			return time.Duration(n) * 7 * 24 * time.Hour, nil
		}
	}
	return 0, fmt.Errorf("window: must be a duration (24h, 30d, 8w)")
}

// cutDurationSuffix splits "30d"/"8w" into (30, "d").
func cutDurationSuffix(v string) (int, string, bool) {
	if len(v) < 2 {
		return 0, "", false
	}
	suffix := v[len(v)-1:]
	if suffix != "d" && suffix != "w" {
		return 0, "", false
	}
	n, err := strconv.Atoi(v[:len(v)-1])
	if err != nil {
		return 0, "", false
	}
	return n, suffix, true
}

// parseTimeParam accepts unix seconds or RFC3339.
func parseTimeParam(v string) (time.Time, error) {
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(secs, 0).UTC(), nil
	}
	return time.Parse(time.RFC3339, v)
}

func (s *Server) handleAdminEventsRecent(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	limit := 50
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "limit: must be an integer", "invalid_request_error")
			return
		}
		if n < 1 || n > 1000 {
			writeError(w, http.StatusBadRequest, "limit: must be 1-1000", "invalid_request_error")
			return
		}
		limit = n
	}
	events, err := s.usageQ.Recent(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	// Recent stays ascending (oldest first, the store's contract); every
	// row gains its completion timestamp without touching the schema.
	out := make([]eventWire, 0, len(events))
	for _, e := range events {
		out = append(out, wireEvent(e))
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

// sseEventBuffer is the per-connection queue depth: a burst of traffic must
// not drop rows a browser could still render.
const sseEventBuffer = 256

// ssePingInterval keeps proxies and load balancers from closing an idle
// feed. Pings are named events (not SSE comments), so JS sees a liveness
// signal it can act on.
const ssePingInterval = 15 * time.Second

// handleAdminEventsStream is the live feed: one SSE event per served
// request, numbered with a server-wide sequence id. A reconnecting client
// sends Last-Event-ID and is replayed from the hub's ring; a slow client
// gets an explicit `gap` event instead of silently missing rows. Pings are
// named `ping` events every 15s. The loop also exits on server shutdown so
// a graceful drain never waits for an open panel tab.
func (s *Server) handleAdminEventsStream(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil || s.hub == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported", "server_error")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	requestID := requestIDFromContext(r.Context())
	lastID := lastEventID(r)
	started := time.Now()
	closeReason := "client_closed"

	// Subscribe before replaying so no event can fall between the ring
	// snapshot and the live tap; the sequence filter drops the overlap.
	// The close log defer is registered first, so it runs after the
	// unsubscribe defer (LIFO) and reports the count this connection left
	// behind.
	var sub *eventSub
	var unsubscribe func()
	defer func() {
		if sub == nil {
			return
		}
		s.logger.Debug("sse_close",
			"request_id", requestID,
			"subscriber_id", sub.id,
			"subscribers", s.hub.subscriberCount(),
			"last_event_id", lastID,
			"duration_ms", time.Since(started).Milliseconds(),
			"reason", closeReason,
		)
	}()
	sub, unsubscribe = s.hub.subscribe()
	defer unsubscribe()
	s.logger.Debug("sse_subscribe",
		"request_id", requestID,
		"subscriber_id", sub.id,
		"subscribers", s.hub.subscriberCount(),
		"last_event_id", lastID,
	)

	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	// A cursor past the hub's latest sequence means the client reconnected
	// to a restarted process: say so with a gap frame, reset the cursor and
	// continue from the current stream instead of waiting for a sequence
	// that will never exist again.
	if lastID > s.hub.currentSeq() {
		s.logSSEGap(requestID, sub, lastID, -1, "server_restarted")
		if err := writeSSEGap(w, flusher, "server_restarted", -1, lastID); err != nil {
			closeReason = "write_error"
			return
		}
		lastID = s.hub.currentSeq()
	}
	if lastID > 0 {
		events, complete := s.hub.replay(lastID)
		if !complete {
			s.logSSEGap(requestID, sub, lastID, -1, "replay_window_exceeded")
			if err := writeSSEGap(w, flusher, "replay_window_exceeded", -1, lastID); err != nil {
				closeReason = "write_error"
				return
			}
		}
		for _, ev := range events {
			if err := writeSSEEvent(w, flusher, ev); err != nil {
				closeReason = "write_error"
				return
			}
			lastID = ev.Seq
		}
	}

	ctx := r.Context()
	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.sseDone:
			closeReason = "server_shutdown"
			return
		case <-ping.C:
			payload := fmt.Sprintf(`{"t":%q}`, time.Now().UTC().Format(time.RFC3339))
			if _, err := fmt.Fprintf(w, "event: ping\ndata: %s\n\n", payload); err != nil {
				closeReason = "write_error"
				return
			}
			flusher.Flush()
		case ev := <-sub.ch:
			if ev.Seq <= lastID {
				continue // already replayed
			}
			if dropped := sub.dropped.Swap(0); dropped > 0 {
				s.logSSEGap(requestID, sub, lastID, dropped, "slow_consumer")
				if err := writeSSEGap(w, flusher, "slow_consumer", dropped, lastID); err != nil {
					closeReason = "write_error"
					return
				}
			}
			if err := writeSSEEvent(w, flusher, ev); err != nil {
				closeReason = "write_error"
				return
			}
			lastID = ev.Seq
		}
	}
}

// sseGapLogInterval throttles the slow-consumer sse_gap WARN: a saturated
// browser must not turn every publish into a journal line.
const sseGapLogInterval = time.Minute

// logSSEGap records one gap. A slow consumer is a WARN at most once per
// subscriber per minute; restart and replay misses are DEBUG and unthrottled.
// The wire frame is always sent by the caller, even when the log is dropped.
func (s *Server) logSSEGap(requestID string, sub *eventSub, lastID uint64, dropped int64, reason string) {
	attrs := []any{
		"request_id", requestID,
		"subscriber_id", sub.id,
		"subscribers", s.hub.subscriberCount(),
		"last_event_id", lastID,
		"dropped", dropped,
		"reason", reason,
	}
	if reason != "slow_consumer" {
		s.logger.Debug("sse_gap", attrs...)
		return
	}
	now := time.Now()
	last := sub.lastGapLogNS.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < sseGapLogInterval {
		return
	}
	if !sub.lastGapLogNS.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	s.logger.Warn("sse_gap", attrs...)
}

// lastEventID reads the SSE reconnect cursor: the standard header, with a
// query parameter fallback for clients that cannot set headers.
func lastEventID(r *http.Request) uint64 {
	v := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if v == "" {
		v = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if v == "" {
		return 0
	}
	id, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// writeSSEEvent emits one numbered event.
func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, ev liveEvent) error {
	payload, err := json.Marshal(wireEvent(ev.Event))
	if err != nil {
		return nil // skip an unmarshalable row, keep the stream alive
	}
	if _, err := fmt.Fprintf(w, "id: %d\nevent: request\ndata: %s\n\n", ev.Seq, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// writeSSEGap tells the client that events were lost: it must re-fetch the
// backlog. dropped < 0 means "more than this buffer holds".
func writeSSEGap(w http.ResponseWriter, flusher http.Flusher, reason string, dropped int64, lastID uint64) error {
	payload := fmt.Sprintf(`{"reason":%q,"dropped":%d,"last_id":%d}`, reason, dropped, lastID)
	if _, err := fmt.Fprintf(w, "event: gap\ndata: %s\n\n", payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// decodeJSON reads at most limit bytes and decodes into v, answering the
// client on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, body io.Reader, v any) error {
	dec := json.NewDecoder(body)
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error(), "invalid_request_error")
		return err
	}
	return nil
}
