package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// This file holds the admin endpoints that exist to feed the panel pages:
// account detail/removal, the raw settings editor and the in-panel login
// wizard. They are thin: config.yaml remains the truth (everything mutates
// through Manager.Edit) and the pool internals stay untouched.

// ---- accounts ----

// accountDTO is one fleet card: the pool's live state plus the identity
// fields parked in the account's auth file, its 24h burn from the usage
// store, and the latest upstream usage-window snapshot.
type accountDTO struct {
	pool.AccountStatus
	Email        string                      `json:"email,omitempty"`
	Plan         string                      `json:"plan,omitempty"`
	LastRefresh  *string                     `json:"last_refresh,omitempty"`
	LastSeen     *string                     `json:"last_seen,omitempty"`
	Requests24h  int64                       `json:"requests_24h"`
	TokensIn24h  int64                       `json:"tokens_in_24h"`
	TokensOut24h int64                       `json:"tokens_out_24h"`
	Limits       *provider.RateLimitSnapshot `json:"limits,omitempty"`
}

// accountMeta reads identity fields the provider keeps in the auth file.
// It never returns credentials — only the display fields — and a missing or
// unreadable file simply yields empties (the card degrades honestly).
func accountMeta(authFile string) (email, plan string, lastRefresh *string) {
	raw, err := os.ReadFile(authFile)
	if err != nil {
		return "", "", nil
	}
	var meta struct {
		Email       string    `json:"email"`
		PlanType    string    `json:"plan_type"`
		LastRefresh time.Time `json:"last_refresh"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", "", nil
	}
	if !meta.LastRefresh.IsZero() {
		v := meta.LastRefresh.UTC().Format(time.RFC3339)
		lastRefresh = &v
	}
	return meta.Email, meta.PlanType, lastRefresh
}

// accountsWithUsage joins pool statuses with per-account 24h aggregates.
func (s *Server) accountsWithUsage(ctx context.Context) []accountDTO {
	statuses := s.pool.Statuses()
	out := make([]accountDTO, 0, len(statuses))
	burn := map[string]struct{ req, in, out int64 }{}
	if s.usageQ != nil {
		rows, err := s.usageQ.Aggregate(ctx, usage.AggregateQuery{
			Since:   time.Now().Add(-24 * time.Hour),
			Bucket:  usage.BucketDay,
			GroupBy: usage.GroupAccount,
		})
		if err != nil {
			s.logger.Warn("accounts: usage aggregate failed", "error", err)
		}
		for _, r := range rows {
			b := burn[r.Group]
			b.req += r.Requests
			b.in += r.InputTokens
			b.out += r.OutputTokens
			burn[r.Group] = b
		}
	}
	// Last request time per account (cards' "last seen"); from the same
	// sqlite store, absent when the store is not wired.
	seen := map[string]time.Time{}
	if s.quota != nil {
		if m, err := s.quota.LastSeenByAccount(ctx); err == nil {
			seen = m
		} else {
			s.logger.Warn("accounts: last-seen lookup failed", "error", err)
		}
	}
	for _, st := range statuses {
		email, plan, lastRefresh := accountMeta(st.AuthFile)
		b := burn[st.ID]
		var lastSeen *string
		if t, ok := seen[st.ID]; ok && !t.IsZero() {
			v := t.UTC().Format(time.RFC3339)
			lastSeen = &v
		}
		out = append(out, accountDTO{
			AccountStatus: st,
			Email:         email,
			Plan:          plan,
			LastRefresh:   lastRefresh,
			LastSeen:      lastSeen,
			Requests24h:   b.req,
			TokensIn24h:   b.in,
			TokensOut24h:  b.out,
			Limits:        s.limitsFor(st.ID),
		})
	}
	return out
}

// recordLimits keeps the freshest usage-window snapshot per account and
// appends it to the quota history (deduped there: unchanged snapshots
// inside a minute are skipped). History survives restarts; the in-memory
// map still starts clean so cards say "not loaded yet" honestly.
func (s *Server) recordLimits(accountID string, snap *provider.RateLimitSnapshot) {
	if accountID == "" || snap == nil {
		return
	}
	s.limMu.Lock()
	s.limits[accountID] = snap
	s.limMu.Unlock()
	if s.quota != nil {
		s.quota.RecordQuota(quotaSnapshotFrom(accountID, snap, time.Now()))
	}
}

// limitsFor returns the latest captured snapshot for an account, or nil
// before the first capture.
func (s *Server) limitsFor(accountID string) *provider.RateLimitSnapshot {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	return s.limits[accountID]
}

// handleAdminAccountsDetail serves the fleet list (accounts page, dashboard).
func (s *Server) handleAdminAccountsDetail(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.accountsWithUsage(r.Context())})
}

// handleAdminAccountRemove deletes an account from config.yaml. The auth file
// stays on disk so a re-login (or manual re-add) restores the account; the
// panel says so.
func (s *Server) handleAdminAccountRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var authFile string
	_, err := s.cfg.Edit(func(c *config.Config) {
		out := c.Accounts[:0]
		for _, a := range c.Accounts {
			if a.ID == id {
				authFile = a.AuthFile
				continue
			}
			out = append(out, a)
		}
		c.Accounts = out
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	if authFile == "" {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", id), "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id, "auth_file": authFile})
}

// ---- settings ----

type settingsDTO struct {
	Bind       bindDTO         `json:"bind"`
	Auth       authSettingsDTO `json:"auth"`
	ConfigYaml string          `json:"config_yaml"`
	FirstRun   bool            `json:"first_run"` // config.yaml does not exist on disk yet
}

// authSettingsDTO is the admin-auth section: the active mode plus the
// gateway shared secret (present when gateway mode is on — the route is
// admin-gated and the secret lives in config.yaml anyway, so the Settings
// page can show it with a copy button).
type authSettingsDTO struct {
	AuthMode      string `json:"auth_mode"`
	GatewaySecret string `json:"gateway_secret,omitempty"`
	HasSecret     bool   `json:"has_secret"`
}

func authToDTO(a config.Admin) authSettingsDTO {
	return authSettingsDTO{
		AuthMode:      a.AuthMode,
		GatewaySecret: a.GatewaySecret,
		HasSecret:     a.GatewaySecret != "",
	}
}

type bindDTO struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

func splitBind(bind string) bindDTO {
	host, portStr, err := net.SplitHostPort(bind)
	if err != nil {
		return bindDTO{Host: bind}
	}
	port, _ := strconv.Atoi(portStr)
	return bindDTO{Host: host, Port: port}
}

func (s *Server) settingsSnapshot() settingsDTO {
	cfg := s.cfg.Current()
	raw, err := os.ReadFile(s.cfg.Path())
	firstRun := false
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			firstRun = true
		} else {
			s.logger.Warn("settings: read config file", "error", err)
		}
	}
	return settingsDTO{
		Bind:       splitBind(cfg.Server.Bind),
		Auth:       authToDTO(cfg.Admin),
		ConfigYaml: string(raw),
		FirstRun:   firstRun,
	}
}

// handleAdminSettingsGet serves bind + the raw config.yaml (the file is the
// truth, so the panel edits the file itself, not a projection).
func (s *Server) handleAdminSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsSnapshot())
}

// handleAdminSettingsPut writes back bind and/or the whole config.yaml.
// Raw YAML is parsed + validated before anything touches the disk, and the
// live snapshot is swapped so hot reload semantics apply.
func (s *Server) handleAdminSettingsPut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Bind       *bindDTO `json:"bind"`
		ConfigYaml *string  `json:"config_yaml"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 1<<20), &in); err != nil {
		return
	}
	if in.Bind != nil {
		host := strings.TrimSpace(in.Bind.Host)
		if in.Bind.Port <= 0 || in.Bind.Port > 65535 {
			writeError(w, http.StatusBadRequest, "bind.port: must be 1-65535", "invalid_request_error")
			return
		}
		bind := net.JoinHostPort(host, strconv.Itoa(in.Bind.Port))
		if _, err := net.ResolveTCPAddr("tcp", bind); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("bind: %v", err), "invalid_request_error")
			return
		}
		if _, err := s.cfg.Edit(func(c *config.Config) { c.Server.Bind = bind }); err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
	}
	if in.ConfigYaml != nil {
		parsed, err := config.Parse([]byte(*in.ConfigYaml))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
		if err := config.Save(s.cfg.Path(), parsed); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
			return
		}
		s.cfg.Update(parsed)
	}
	writeJSON(w, http.StatusOK, s.settingsSnapshot())
}

// handleAdminSettingsAuthPost flips admin.auth_mode and (re)generates the
// gateway shared secret. The caller must be authenticated right now (session
// cookie or trust header — re-checked explicitly, the guard alone is not
// enough in the open first-run state): the API must never let an
// unauthenticated caller lock the owner out. Flipping to gateway always
// mints a fresh secret; regenerate_secret rotates it in place; flipping
// back to password clears it. The response carries the settings snapshot,
// so the secret is available exactly at mint time.
func (s *Server) handleAdminSettingsAuthPost(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuthenticated(r) {
		writeError(w, http.StatusForbidden,
			"changing the admin auth mode requires an authenticated admin (session cookie or gateway trust header)",
			"authentication_error")
		return
	}
	var in struct {
		AuthMode         string `json:"auth_mode"`
		RegenerateSecret bool   `json:"regenerate_secret"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	mode := strings.TrimSpace(in.AuthMode)

	// Decide the secret rotation before touching config so generation
	// failures never half-apply.
	var newSecret string
	rotate := false
	switch mode {
	case config.AuthModeGateway:
		cur := s.cfg.Current()
		if cur.Admin.AuthMode != config.AuthModeGateway || in.RegenerateSecret {
			secret, err := auth.GenerateGatewaySecret()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
				return
			}
			newSecret, rotate = secret, true
		}
	case config.AuthModePassword:
	default:
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("auth_mode: unknown mode %q (want %q or %q)", mode, config.AuthModePassword, config.AuthModeGateway),
			"invalid_request_error")
		return
	}

	if _, err := s.cfg.Edit(func(c *config.Config) {
		if mode == config.AuthModeGateway {
			if rotate {
				c.Admin.GatewaySecret = newSecret
			}
			c.Admin.AuthMode = config.AuthModeGateway
		} else {
			c.Admin.AuthMode = config.AuthModePassword
			c.Admin.GatewaySecret = "" // no dormant credential in the file
		}
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	if mode == config.AuthModeGateway {
		s.logger.Info("admin auth mode set to gateway; password login disabled")
	} else {
		s.logger.Info("admin auth mode set to password; gateway secret cleared")
	}
	// The snapshot carries the new secret in auth.gateway_secret (once, at
	// mint time) — same shape as GET /api/admin/settings.
	writeJSON(w, http.StatusOK, s.settingsSnapshot())
}

// ---- in-panel login wizard ----

const (
	loginSessionTTL    = 15 * time.Minute
	loginPromptTimeout = 10 * time.Second // waiting for the provider to show its code/URL
)

type loginSession struct {
	mu        sync.Mutex
	id        string
	cancel    context.CancelFunc
	userCode  string
	verifyURL string
	progress  string
	ready     chan struct{}
	done      bool
	result    *provider.LoginResult
	err       error
	expires   time.Time
}

// loginUI adapts a provider's LoginUI callbacks into the wizard state.
type loginUI struct{ s *loginSession }

func (u *loginUI) DeviceCode(verificationURL, userCode string) error {
	u.s.mu.Lock()
	if u.s.verifyURL == "" {
		u.s.verifyURL = verificationURL
		u.s.userCode = userCode
		u.s.mu.Unlock()
		close(u.s.ready)
		return nil
	}
	u.s.mu.Unlock()
	return nil
}

func (u *loginUI) Progress(msg string) {
	u.s.mu.Lock()
	u.s.progress = msg
	u.s.mu.Unlock()
}

func (s *Server) startLogin(provName, label string) (*loginSession, error) {
	prov, ok := s.providers[provName]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", provName)
	}
	var idBuf [8]byte
	if _, err := rand.Read(idBuf[:]); err != nil {
		return nil, fmt.Errorf("login: session id: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sess := &loginSession{
		id:      hex.EncodeToString(idBuf[:]),
		cancel:  cancel,
		ready:   make(chan struct{}),
		expires: time.Now().Add(loginSessionTTL),
	}
	ui := &loginUI{s: sess}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				sess.mu.Lock()
				sess.err = fmt.Errorf("login panicked: %v", rec)
				sess.done = true
				sess.mu.Unlock()
			}
		}()
		res, err := prov.Login(ctx, ui, provider.LoginOptions{Label: label})
		if err == nil {
			// Register in config.yaml (same as `hangar login`) BEFORE the
			// session reads as complete, so a completed wizard always means
			// a registered account. A running server picks it up via hot
			// reload.
			if _, cerr := s.cfg.Edit(func(c *config.Config) {
				if _, exists := c.AccountByID(res.ID); exists {
					return // re-login refreshes the auth file only
				}
				c.Accounts = append(c.Accounts, config.Account{
					ID:       res.ID,
					Provider: res.Provider,
					Label:    res.Label,
					AuthFile: res.AuthFile,
				})
			}); cerr != nil {
				s.logger.Error("login: register account in config", "error", cerr)
				err = cerr
			}
		}
		sess.mu.Lock()
		sess.result, sess.err = res, err
		sess.done = true
		sess.mu.Unlock()
	}()
	return sess, nil
}

// handleAdminLoginStart kicks off a provider login (device flow / OAuth) and
// returns the code or URL the human must open. The login itself runs in the
// background; the panel polls.
func (s *Server) handleAdminLoginStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Label    string `json:"label"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "no providers configured", "server_error")
		return
	}
	sess, err := s.startLogin(strings.ToLower(strings.TrimSpace(in.Provider)), strings.TrimSpace(in.Label))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.loginsMu.Lock()
	s.logins[sess.id] = sess
	// Opportunistic sweep of finished/expired sessions.
	for id, other := range s.logins {
		if other != sess && time.Now().After(other.expires.Add(time.Minute)) {
			other.cancel()
			delete(s.logins, id)
		}
	}
	s.loginsMu.Unlock()

	select {
	case <-sess.ready:
	case <-time.After(loginPromptTimeout):
		writeError(w, http.StatusGatewayTimeout, "provider did not provide a login prompt in time", "upstream_error")
		s.cancelLogin(sess.id)
		return
	case <-r.Context().Done():
		s.cancelLogin(sess.id)
		return
	}
	sess.mu.Lock()
	userCode, verifyURL := sess.userCode, sess.verifyURL
	sess.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":      sess.id,
		"user_code":        userCode,
		"verification_url": verifyURL,
		"expires_at":       sess.expires.UTC().Format(time.RFC3339),
		"interval_sec":     2,
	})
}

// handleAdminLoginPoll reports wizard progress: pending, complete (with the
// registered account) or expired.
func (s *Server) handleAdminLoginPoll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	s.loginsMu.Lock()
	sess := s.logins[in.DeviceCode]
	s.loginsMu.Unlock()
	if sess == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
		return
	}
	sess.mu.Lock()
	done, err, res, progress := sess.done, sess.err, sess.result, sess.progress
	sess.mu.Unlock()
	if time.Now().After(sess.expires) && !done {
		s.cancelLogin(in.DeviceCode)
		writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
		return
	}
	if !done {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "pending",
			"message": progress,
		})
		return
	}
	if err != nil {
		s.cancelLogin(in.DeviceCode)
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "expired",
			"error":  err.Error(),
		})
		return
	}
	account := map[string]any{
		"id":       res.ID,
		"provider": res.Provider,
		"label":    res.Label,
		"email":    res.Email,
		"plan":     res.PlanType,
		"state":    "active",
	}
	s.cancelLogin(in.DeviceCode)
	writeJSON(w, http.StatusOK, map[string]any{"status": "complete", "account": account})
}

// handleAdminLoginCancel aborts a running wizard login (dialog closed).
func (s *Server) handleAdminLoginCancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	s.cancelLogin(in.DeviceCode)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) cancelLogin(id string) {
	s.loginsMu.Lock()
	sess := s.logins[id]
	delete(s.logins, id)
	s.loginsMu.Unlock()
	if sess != nil {
		sess.cancel()
	}
}
