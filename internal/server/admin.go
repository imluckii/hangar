package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	mux.Handle("GET /api/admin/version", wrap(s.handleAdminVersion))
	mux.Handle("GET /api/admin/summary", wrap(s.handleAdminSummary))
	mux.Handle("GET /api/admin/accounts", wrap(s.handleAdminAccounts))
	mux.Handle("POST /api/admin/accounts/{id}/pause", wrap(s.handleAdminAccountPause))
	mux.Handle("POST /api/admin/accounts/{id}/resume", wrap(s.handleAdminAccountResume))
	mux.Handle("GET /api/admin/routing", wrap(s.handleAdminRoutingGet))
	mux.Handle("PUT /api/admin/routing", wrap(s.handleAdminRoutingPut))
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
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &body); err != nil {
		return
	}
	cfg := s.cfg.Current()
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

// ---- dashboard summary ----

func (s *Server) handleAdminSummary(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"pool": s.pool.Health(),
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
		rpm, _ := s.usageQ.StatsSince(ctx, time.Now().Add(-time.Minute))
		five, _ := s.usageQ.StatsSince(ctx, time.Now().Add(-5*time.Minute))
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
	} else {
		resp["requests_per_minute"] = 0
		resp["window_5m"] = nil
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- accounts ----

func (s *Server) handleAdminAccounts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.pool.Statuses()})
}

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
	Strategy        string      `json:"strategy"`
	SessionAffinity bool        `json:"session_affinity"`
	AffinityTTL     string      `json:"affinity_ttl"`
	Failover        failoverDTO `json:"failover"`
}

func routingToDTO(rt config.Routing) routingDTO {
	return routingDTO{
		Strategy:        rt.Strategy,
		SessionAffinity: rt.SessionAffinity,
		AffinityTTL:     rt.AffinityTTL.D().String(),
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
	cfg, err := s.cfg.Edit(func(c *config.Config) { c.Routing = rt })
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
	window, err := time.ParseDuration(strings.TrimSpace(q.Get("window")))
	if err != nil || window <= 0 {
		window = 24 * time.Hour
	}
	if window > 30*24*time.Hour {
		window = 30 * 24 * time.Hour
	}
	groupBy := usage.GroupBy(strings.TrimSpace(q.Get("group_by")))
	if groupBy == "" {
		groupBy = usage.GroupNone
	}
	bucket := usage.Bucket(strings.TrimSpace(q.Get("bucket")))
	if bucket == "" {
		bucket = autoBucket(window)
	}
	rows, err := s.usageQ.Aggregate(r.Context(), usage.AggregateQuery{
		Since:   time.Now().Add(-window),
		Bucket:  bucket,
		GroupBy: groupBy,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":   window.String(),
		"bucket":   string(bucket),
		"group_by": string(groupBy),
		"rows":     rows,
	})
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
