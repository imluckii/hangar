package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	mux.Handle("POST /api/admin/accounts/{id}/pause", wrap(s.handleAdminAccountPause))
	mux.Handle("POST /api/admin/accounts/{id}/resume", wrap(s.handleAdminAccountResume))
	mux.Handle("DELETE /api/admin/accounts/{id}", wrap(s.handleAdminAccountRemove))
	mux.Handle("POST /api/admin/accounts/login/start", wrap(s.handleAdminLoginStart))
	mux.Handle("POST /api/admin/accounts/login/poll", wrap(s.handleAdminLoginPoll))
	mux.Handle("POST /api/admin/accounts/login/cancel", wrap(s.handleAdminLoginCancel))
	mux.Handle("GET /api/admin/settings", wrap(s.handleAdminSettingsGet))
	mux.Handle("PUT /api/admin/settings", wrap(s.handleAdminSettingsPut))
	mux.Handle("POST /api/admin/settings/auth", wrap(s.handleAdminSettingsAuthPost))
	mux.Handle("GET /api/admin/routing", wrap(s.handleAdminRoutingGet))
	mux.Handle("PUT /api/admin/routing", wrap(s.handleAdminRoutingPut))
	mux.Handle("GET /api/admin/models", wrap(s.handleAdminModels))
	mux.Handle("PUT /api/admin/models/visibility", wrap(s.handleAdminModelsVisibility))
	mux.Handle("GET /api/admin/keys", wrap(s.handleAdminKeysList))
	mux.Handle("POST /api/admin/keys", wrap(s.handleAdminKeysCreate))
	mux.Handle("PATCH /api/admin/keys/{name}", wrap(s.handleAdminKeysPatch))
	mux.Handle("DELETE /api/admin/keys/{name}", wrap(s.handleAdminKeysDelete))
	mux.Handle("GET /api/admin/usage", wrap(s.handleAdminUsage))
	mux.Handle("GET /api/admin/events/recent", wrap(s.handleAdminEventsRecent))
	mux.Handle("GET /api/admin/events/stream", wrap(s.handleAdminEventsStream))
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

// failedLoginDelay blunts brute force on the single admin password.
const failedLoginDelay = 500 * time.Millisecond

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	if cfg.Admin.AuthMode == config.AuthModeGateway {
		// A reverse proxy owns human auth in this mode; the panel shows
		// this message as a notice instead of the password form.
		writeError(w, http.StatusForbidden, "admin sign-in is handled by the reverse proxy in front of the panel", "authentication_error")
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
		time.Sleep(failedLoginDelay)
		writeError(w, http.StatusUnauthorized, "invalid password", "authentication_error")
		return
	}
	token, err := s.sessions.Create()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session", "server_error")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.AdminSessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil {
		s.sessions.Revoke(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.AdminSessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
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
		next = body.Next
		if !auth.VerifyAdminPassword(cfg, body.Current) {
			time.Sleep(failedLoginDelay)
			writeError(w, http.StatusUnauthorized, "current password is wrong", "authentication_error")
			return
		}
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
		s.logger.Info("admin password set; panel and admin API now require it")
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "bootstrap": true})
		return
	}
	// Rotation: keep this browser signed in, drop every other session.
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil {
		s.sessions.RevokeAllExcept(cookie.Value)
	} else {
		s.sessions.RevokeAllExcept("")
	}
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
// (atomically) and reports whether the account existed.
func (s *Server) setAccountEnabled(id string, enabled bool) error {
	var found bool
	_, err := s.cfg.Edit(func(c *config.Config) {
		for i := range c.Accounts {
			if c.Accounts[i].ID != id {
				continue
			}
			found = true
			if enabled {
				c.Accounts[i].Enabled = nil // yaml drops the key; default true
			} else {
				v := false
				c.Accounts[i].Enabled = &v
			}
		}
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w %q", errUnknownAccount, id)
	}
	return nil
}

// errUnknownAccount marks pause/resume calls for ids not in config.
var errUnknownAccount = errors.New("unknown account")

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
	for _, st := range s.pool.Statuses() {
		if st.ID == id {
			writeJSON(w, http.StatusOK, st)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

// ---- routing ----

type failoverDTO struct {
	MaxAttempts       int    `json:"max_attempts"`
	Cooldown          string `json:"cooldown"`
	TransientStatuses []int  `json:"transient_statuses"`
}

type routingDTO struct {
	Strategy        string            `json:"strategy"`
	SessionAffinity bool              `json:"session_affinity"`
	AffinityTTL     string            `json:"affinity_ttl"`
	Failover        failoverDTO       `json:"failover"`
	ModelProviders  map[string]string `json:"model_providers,omitempty"`
}

func routingToDTO(rt config.Routing) routingDTO {
	return routingDTO{
		Strategy:        rt.Strategy,
		SessionAffinity: rt.SessionAffinity,
		AffinityTTL:     rt.AffinityTTL.D().String(),
		ModelProviders:  rt.ModelProviders,
		Failover: failoverDTO{
			MaxAttempts:       rt.Failover.MaxAttempts,
			Cooldown:          rt.Failover.Cooldown.D().String(),
			TransientStatuses: rt.Failover.TransientStatuses,
		},
	}
}

func (s *Server) handleAdminRoutingGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, routingToDTO(s.cfg.Current().Routing))
}

func (s *Server) handleAdminRoutingPut(w http.ResponseWriter, r *http.Request) {
	var in routingDTO
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	ttl, err := time.ParseDuration(in.AffinityTTL)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("affinity_ttl: %v", err), "invalid_request_error")
		return
	}
	cooldown, err := time.ParseDuration(in.Failover.Cooldown)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("failover.cooldown: %v", err), "invalid_request_error")
		return
	}
	rt := config.Routing{
		Strategy:        in.Strategy,
		SessionAffinity: in.SessionAffinity,
		AffinityTTL:     config.Duration(ttl),
		Failover: config.Failover{
			MaxAttempts:       in.Failover.MaxAttempts,
			Cooldown:          config.Duration(cooldown),
			TransientStatuses: in.Failover.TransientStatuses,
		},
	}
	// Edit validates before saving: a bad strategy never reaches the file.
	cfg, err := s.cfg.Edit(func(c *config.Config) {
		// Older clients omit overrides; saving unrelated controls must not
		// silently remove model routing pins. An explicit {} clears them.
		rt.ModelProviders = c.Routing.ModelProviders
		if in.ModelProviders != nil {
			rt.ModelProviders = in.ModelProviders
		}
		c.Routing = rt
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, routingToDTO(cfg.Routing))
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
}

func keyToDTO(k config.APIKey) keyDTO {
	var last, created *string
	if !k.LastUsed.IsZero() {
		v := k.LastUsed.UTC().Format(time.RFC3339)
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

func (s *Server) handleAdminKeysList(w http.ResponseWriter, r *http.Request) {
	keys := s.cfg.Current().APIKeys
	out := make([]keyDTO, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyToDTO(k))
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
	dto := keyToDTO(stored)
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
	cfg, err := s.cfg.Edit(func(c *config.Config) {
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
		}
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	for _, k := range cfg.APIKeys {
		if k.Name == name {
			writeJSON(w, http.StatusOK, keyToDTO(k))
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("unknown key %q", name), "invalid_request_error")
}

func (s *Server) handleAdminKeysDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	found := false
	_, err := s.cfg.Edit(func(c *config.Config) {
		out := c.APIKeys[:0]
		for _, k := range c.APIKeys {
			if k.Name == name {
				found = true
				continue
			}
			out = append(out, k)
		}
		c.APIKeys = out
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown key %q", name), "invalid_request_error")
		return
	}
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
		since = t
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		t, err := parseTimeParam(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "to: must be unix seconds or RFC3339", "invalid_request_error")
			return
		}
		until = t
	}
	if since.IsZero() {
		window, err := time.ParseDuration(strings.TrimSpace(q.Get("window")))
		if err != nil || window <= 0 {
			window = 24 * time.Hour
		}
		if window > 366*24*time.Hour {
			window = 366 * 24 * time.Hour
		}
		since = time.Now().Add(-window)
	}
	if !until.IsZero() && until.Before(since) {
		writeError(w, http.StatusBadRequest, "to: must not be before from", "invalid_request_error")
		return
	}
	if time.Since(since) > 366*24*time.Hour {
		since = time.Now().Add(-366 * 24 * time.Hour)
	}
	if until.IsZero() {
		until = time.Now()
	}
	groupBy := usage.GroupBy(strings.TrimSpace(q.Get("group_by")))
	if groupBy == "" {
		groupBy = usage.GroupNone
	}
	bucket := usage.Bucket(strings.TrimSpace(q.Get("bucket")))
	if bucket == "" {
		bucket = autoBucket(until.Sub(since))
	}
	rows, err := s.usageQ.Aggregate(r.Context(), usage.AggregateQuery{
		Since:   since,
		Until:   until,
		Bucket:  bucket,
		GroupBy: groupBy,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":   until.Sub(since).Round(time.Second).String(),
		"from":     since.UTC().Format(time.RFC3339),
		"to":       until.UTC().Format(time.RFC3339),
		"bucket":   string(bucket),
		"group_by": string(groupBy),
		"rows":     rows,
	})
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
		if n, err := fmt.Sscanf(v, "%d", &limit); err != nil || n != 1 {
			writeError(w, http.StatusBadRequest, "limit: must be an integer", "invalid_request_error")
			return
		}
	}
	events, err := s.usageQ.Recent(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// handleAdminEventsStream is the live feed: one SSE line per served
// request, plus heartbeats so proxies keep the connection open.
func (s *Server) handleAdminEventsStream(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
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
	w.WriteHeader(http.StatusOK)

	events := make(chan usage.Event, 16)
	cancel := s.usageQ.Subscribe(func(e usage.Event) {
		select {
		case events <- e:
		default: // slow consumer: drop rather than block request serving
		}
	})
	defer cancel()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case e := <-events:
			payload, err := json.Marshal(e)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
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
