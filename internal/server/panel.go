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
	"path/filepath"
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
	// Quota is the latest normalized background report (OpenCode Go, Z.AI,
	// Grok). Absent for providers that only report through response headers.
	Quota *quotaReportDTO `json:"quota,omitempty"`
	// ProviderLabel, ProviderKind and Activation come from the same provider
	// directory GET /api/admin/providers serves, so an account row can name
	// its provider and say "restart required" without a second lookup.
	ProviderLabel string `json:"provider_label,omitempty"`
	ProviderKind  string `json:"provider_kind,omitempty"`
	Activation    string `json:"activation,omitempty"`
	// BaseHost and QuotaMode are custom-provider facts: the upstream host for
	// the row and whether quota is captured from response headers.
	BaseHost  string `json:"base_host,omitempty"`
	QuotaMode string `json:"quota_mode,omitempty"`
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
		dto := accountDTO{
			AccountStatus: st,
			Email:         email,
			Plan:          plan,
			LastRefresh:   lastRefresh,
			LastSeen:      lastSeen,
			Requests24h:   b.req,
			TokensIn24h:   b.in,
			TokensOut24h:  b.out,
		}
		// Provider directory facts, from the same accessor GET
		// /api/admin/providers uses: the row can say "restart required" and
		// name a custom provider's configured label and host.
		cfg := s.cfg.Current()
		meta := s.providerMetaFor(cfg, st.Provider)
		dto.ProviderLabel = meta.Label
		dto.ProviderKind = meta.Kind
		dto.Activation = meta.Activation
		if def, ok := cfg.EffectiveCustomProviders()[st.Provider]; ok {
			dto.BaseHost = s.customProviderHost(st.Provider, def)
			dto.QuotaMode = def.Quota
			if dto.QuotaMode == "" {
				dto.QuotaMode = config.CustomProviderQuotaNone
			}
		}
		// Copy the shared header snapshot before attaching windows: the
		// in-memory map pointer must never be mutated from a read path.
		if snap := s.limitsFor(st.ID); snap != nil {
			cp := *snap
			cp.Windows = windowsFromSnapshot(snap)
			dto.Limits = &cp
		}
		// Polled reports are authoritative for providers that expose a
		// usage endpoint; keep the report separately so the UI can show a
		// stale badge instead of silently reading old numbers.
		if rep := s.quotaReportFor(st.ID); rep != nil {
			dto.Quota = ptr(rep.dto())
			if len(rep.Windows) > 0 {
				if dto.Limits == nil {
					dto.Limits = &provider.RateLimitSnapshot{}
				}
				dto.Limits.Windows = append([]provider.UsageWindow(nil), rep.Windows...)
				dto.Limits.CapturedAt = rep.CapturedAt
			}
		}
		out = append(out, dto)
	}
	return out
}

// ptr returns a pointer to v (small helper for optional DTO fields).
func ptr[T any](v T) *T { return &v }

// recordLimits keeps the freshest usage-window snapshot per account and
// appends it to the quota history (deduped there: unchanged snapshots
// inside a minute are skipped). History survives restarts; the in-memory
// map still starts clean so cards say "not loaded yet" honestly. The
// capture also feeds the per-window series the pollers write, so a
// header-captured account (Codex) shows up in Plan limits with its cycles
// and forecast even though it reports mid-cycle and never through a poller.
func (s *Server) recordLimits(accountID string, snap *provider.RateLimitSnapshot) {
	if accountID == "" || snap == nil {
		return
	}
	s.limMu.Lock()
	s.limits[accountID] = snap
	s.limMu.Unlock()
	if s.quota != nil {
		s.quota.RecordQuota(quotaSnapshotFrom(accountID, snap, time.Now()))
		if snaps := windowSnapsFromCapture(accountID, s.providerForAccount(accountID), snap, time.Now()); len(snaps) > 0 {
			s.quota.RecordQuotaWindows(snaps)
		}
	}
}

// providerForAccount reads the configured provider for an account id;
// empty when the id is not configured (it cannot be attributed then).
func (s *Server) providerForAccount(accountID string) string {
	if a, ok := s.cfg.Current().AccountByID(accountID); ok {
		return a.Provider
	}
	return ""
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
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":        s.accountsWithUsage(r.Context()),
		"quota_reporters": s.quotaReportersDTO(),
	})
}

// handleAdminAccountRemove deletes an account from config.yaml. The auth file
// stays on disk so a re-login (or manual re-add) restores the account; the
// panel says so.
func (s *Server) handleAdminAccountRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var authFile string
	_, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.Accounts {
			if c.Accounts[i].ID != id {
				continue
			}
			authFile = c.Accounts[i].AuthFile
			c.Accounts = append(c.Accounts[:i], c.Accounts[i+1:]...)
			// the drag order names ids; a removed one must not keep validating
			order := c.Routing.AccountOrder[:0]
			for _, oid := range c.Routing.AccountOrder {
				if oid != id {
					order = append(order, oid)
				}
			}
			c.Routing.AccountOrder = order
			return nil
		}
		return fmt.Errorf("%w %q", errUnknownAccount, id)
	})
	if err != nil {
		if errors.Is(err, errUnknownAccount) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", id), "invalid_request_error")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	s.auditAdminChange(r, auditObjectAccount, auditActionDelete, id)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id, "auth_file": authFile})
}

// ---- settings ----

// settingsDTO is the panel's settings read: bind, the admin-auth state,
// whether config.yaml exists yet, and the raw YAML for the editor. Credential
// values inside the YAML are replaced by config.MaskedValue before they leave
// the process; saving the placeholder restores the stored value.
type settingsDTO struct {
	Bind       bindDTO         `json:"bind"`
	Auth       authSettingsDTO `json:"auth"`
	FirstRun   bool            `json:"first_run"`   // config.yaml does not exist on disk yet
	ConfigYaml string          `json:"config_yaml"` // masked raw config.yaml
	// ConfigRev is the snapshot config_yaml was rendered from. A PUT that
	// carries a config_yaml with another rev started from an older document
	// and is refused rather than let it overwrite what landed since.
	ConfigRev string `json:"config_rev"`
}

// settingsSaveDTO is the write reply: the fresh settings state plus an honest
// answer about which edits only take effect after a restart.
type settingsSaveDTO struct {
	settingsDTO
	RestartRequired bool     `json:"restart_required"`
	RestartReasons  []string `json:"restart_reasons,omitempty"`
}

// authSettingsDTO is the admin-auth section: the active mode, whether a
// gateway secret exists, and — only on the mint/rotate reply — the secret
// itself so the panel can show it exactly once.
type authSettingsDTO struct {
	AuthMode      string `json:"auth_mode"`
	HasSecret     bool   `json:"has_secret"`
	GatewaySecret string `json:"gateway_secret,omitempty"`
}

func authToDTO(a config.Admin) authSettingsDTO {
	return authSettingsDTO{
		AuthMode:  a.AuthMode,
		HasSecret: a.GatewaySecret != "",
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
	firstRun := false
	if _, err := os.Stat(s.cfg.Path()); err != nil && errors.Is(err, os.ErrNotExist) {
		firstRun = true
	}
	raw, err := config.Marshal(config.MaskedCopy(cfg))
	if err != nil {
		// Marshal of a validated snapshot cannot fail; keep the page honest
		// rather than sending a half-rendered document.
		s.logger.Warn("settings: could not render config.yaml", "error", err)
		raw = nil
	}
	return settingsDTO{
		Bind:       splitBind(cfg.Server.Bind),
		Auth:       authToDTO(cfg.Admin),
		FirstRun:   firstRun,
		ConfigYaml: string(raw),
		ConfigRev:  config.Revision(cfg),
	}
}

// handleAdminSettingsGet serves bind, the auth state and the masked raw
// config. The gateway secret and credential hashes are placeholders only.
func (s *Server) handleAdminSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsSnapshot())
}

// errStaleConfig is the PUT reply for a draft read before the live config
// last changed; the panel shows the live file in its place.
const errStaleConfig = "config.yaml changed since it was loaded (an account or key was added, or another save landed). The live file is shown; apply the change to it."

// handleAdminSettingsPut writes back bind and/or the whole config.yaml.
// Raw YAML is parsed + validated before anything touches the disk, masked
// credentials are restored from the live snapshot, and the live snapshot is
// swapped so hot reload semantics apply. The reply names any section that
// only takes effect after a restart.
func (s *Server) handleAdminSettingsPut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Bind       *bindDTO `json:"bind"`
		ConfigYaml *string  `json:"config_yaml"`
		ConfigRev  *string  `json:"config_rev"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 1<<20), &in); err != nil {
		return
	}
	before := s.cfg.Current()
	var parsed *config.Config
	if in.ConfigYaml != nil {
		var err error
		parsed, err = config.ParseEditable([]byte(*in.ConfigYaml), before)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
	}
	var bind string
	if in.Bind != nil {
		host := strings.TrimSpace(in.Bind.Host)
		if in.Bind.Port <= 0 || in.Bind.Port > 65535 {
			writeError(w, http.StatusBadRequest, "bind.port: must be 1-65535", "invalid_request_error")
			return
		}
		bind = net.JoinHostPort(host, strconv.Itoa(in.Bind.Port))
		if _, err := net.ResolveTCPAddr("tcp", bind); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("bind: %v", err), "invalid_request_error")
			return
		}
	}
	// A whole-file draft older than the live config would overwrite whatever
	// landed since it was read — an account that finished logging in, a key
	// minted, another save — with its stale copy. Checked before the edit so
	// a stale draft never even rewrites the file, and again inside it, on
	// the locked draft itself, so nothing can land between the two: the
	// inner check returns errStaleRevision out of the edit, which aborts it
	// before any write.
	if parsed != nil && in.ConfigRev != nil && *in.ConfigRev != config.Revision(before) {
		writeError(w, http.StatusConflict, errStaleConfig, "conflict_error")
		return
	}
	var after *config.Config
	if parsed != nil || in.Bind != nil {
		var err error
		after, err = s.cfg.EditChecked(func(c *config.Config) error {
			if parsed != nil && in.ConfigRev != nil && *in.ConfigRev != config.Revision(c) {
				return errStaleRevision
			}
			if parsed != nil {
				*c = *parsed
			}
			if in.Bind != nil {
				c.Server.Bind = bind
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errStaleRevision) {
				writeError(w, http.StatusConflict, errStaleConfig, "conflict_error")
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
			return
		}
		if after != nil {
			diff := config.DiffReloads(before, after)
			s.auditAdminChange(r, auditObjectSettings, auditActionUpdate, "", diff.ChangedSections...)
		}
	}
	reply := settingsSaveDTO{settingsDTO: s.settingsSnapshot()}
	if after != nil {
		reply.RestartReasons = restartReasons(before, after)
		reply.RestartRequired = len(reply.RestartReasons) > 0
	}
	writeJSON(w, http.StatusOK, reply)
}

// restartReasons lists the sections the running process cannot adopt without
// a restart: the listener, the data/store paths, retention and the provider
// clients are all built once at startup. Everything else (accounts, routing,
// keys, models, admin auth, log level) is read from the live snapshot per
// request or hot-applied by the watcher. It is config.RestartReasons, so the
// panel banner and the config_reload log event never disagree; custom-provider
// definitions count as providers.
func restartReasons(before, after *config.Config) []string {
	return config.RestartReasons(before, after)
}

// handleAdminSettingsAuthPost flips admin.auth_mode and (re)generates the
// gateway shared secret. The caller must be authenticated right now (session
// cookie or trust header — re-checked explicitly, the guard alone is not
// enough in the open first-run state): the API must never let an
// unauthenticated caller lock the owner out. Flipping to gateway always
// mints a fresh secret; regenerate_secret rotates it in place; flipping
// back to password clears it.
//
// Switching to password mode while no password hash exists is refused
// unless the same request carries one: accepting the flip alone would leave
// the instance in first-run "open" state behind the password screen.
// The response carries the new secret once (rotate/mint only).
func (s *Server) handleAdminSettingsAuthPost(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuthenticated(r) {
		writeError(w, http.StatusForbidden,
			"changing the admin auth mode requires an authenticated admin (session cookie or trust header)",
			"authentication_error")
		return
	}
	var in struct {
		AuthMode         string `json:"auth_mode"`
		RegenerateSecret bool   `json:"regenerate_secret"`
		Password         string `json:"password"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	mode := strings.TrimSpace(in.AuthMode)
	cur := s.cfg.Current()

	// Decide the secret rotation before touching config so generation
	// failures never half-apply.
	var newSecret string
	rotate := false
	var newHash string
	switch mode {
	case config.AuthModeGateway:
		if cur.Admin.AuthMode != config.AuthModeGateway || in.RegenerateSecret {
			secret, err := auth.GenerateGatewaySecret()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
				return
			}
			newSecret, rotate = secret, true
		}
	case config.AuthModePassword:
		if in.Password == "" && cur.Admin.PasswordHash == "" {
			writeError(w, http.StatusBadRequest,
				fmt.Sprintf("auth_mode=password needs a password: this instance has none yet, so send {\"auth_mode\":\"password\",\"password\":\"...\"} (at least %d characters)", minAdminPassword),
				"invalid_request_error")
			return
		}
		if in.Password != "" {
			if len(in.Password) < minAdminPassword {
				writeError(w, http.StatusBadRequest,
					fmt.Sprintf("password must be at least %d characters", minAdminPassword),
					"invalid_request_error")
				return
			}
			hash, err := auth.HashPassword(in.Password)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "could not hash password", "server_error")
				return
			}
			newHash = hash
		}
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
			return
		}
		c.Admin.AuthMode = config.AuthModePassword
		c.Admin.GatewaySecret = "" // no dormant credential in the file
		if newHash != "" {
			c.Admin.PasswordHash = newHash // same atomic write as the mode
		}
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.auditAdminChange(r, auditObjectAdminAuth, auditActionUpdate, "",
		auditFields(
			auditPairOf("auth_mode", cur.Admin.AuthMode, mode),
			auditPair{name: "gateway_secret", changed: rotate || (mode == config.AuthModePassword && cur.Admin.GatewaySecret != "")},
			auditPair{name: "password", changed: newHash != ""},
		)...)
	reply := s.settingsSnapshot()
	if rotate {
		// One-time disclosure: this is the only place the new secret is
		// returned, exactly as GET no longer returns it.
		reply.Auth.GatewaySecret = newSecret
	}
	writeJSON(w, http.StatusOK, reply)
}

// ---- in-panel login wizard ----

const (
	loginSessionTTL    = 15 * time.Minute
	loginPromptTimeout = 10 * time.Second // waiting for the provider to show its code/URL
)

type loginSession struct {
	mu        sync.Mutex
	id        string
	targetID  string
	cancel    context.CancelFunc
	userCode  string
	verifyURL string
	progress  string
	ready     chan struct{}
	// finished is closed when the provider's Login goroutine returns
	// (success, failure or panic), so waiters wake on a pre-code failure
	// instead of sitting out the prompt timeout.
	finished        chan struct{}
	done            bool
	result          *provider.LoginResult
	reauthenticated bool
	accountLabel    string
	accountState    string
	err             error
	expires         time.Time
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

// resolveAccountAuthFileForWrite picks the path a re-authentication should
// write to: an existing resolved file on disk is overwritten in place; a
// missing relative path lands under DataDir so pool.resolveAuthFile always
// finds it afterward.
func (s *Server) resolveAccountAuthFileForWrite(a config.Account) string {
	if filepath.IsAbs(a.AuthFile) {
		return a.AuthFile
	}
	resolved := s.accountAuthFile(a)
	if _, err := os.Stat(resolved); err == nil {
		return resolved
	}
	if dataDir := s.cfg.Current().DataDir; dataDir != "" {
		return filepath.Join(dataDir, filepath.Base(a.AuthFile))
	}
	return resolved
}

// finishAccountAuth completes an account login or re-authentication: registers
// a new account in config.yaml (or updates an existing account's auth file
// path only when needed), drops provider credential/catalog caches, clears any
// pool cooldown bench, resets stale quota errors, and writes the admin_change
// audit event.
func (s *Server) finishAccountAuth(actor, requestID, targetID string, res *provider.LoginResult) (reauthenticated bool, label, state string, err error) {
	if targetID != "" && res.ID != targetID {
		return false, "", "", fmt.Errorf("signed in with a different account than the one being re-authenticated; switch accounts in your browser and try again")
	}

	var (
		added            bool
		authFileChanged  bool
		existingAuthFile string
		finalLabel       = res.Label
	)
	needsConfigEdit := true
	if existing, exists := s.cfg.Current().AccountByID(res.ID); exists {
		reauthenticated = true
		existingAuthFile = s.accountAuthFile(existing)
		finalLabel = existing.Label
		if finalLabel == "" {
			finalLabel = res.Label
		}
		needsConfigEdit = authFileNeedsUpdate(existingAuthFile, res.AuthFile)
	} else if targetID != "" {
		return false, "", "", fmt.Errorf("account %q no longer exists", targetID)
	}

	if needsConfigEdit {
		errTargetMissing := errors.New("account no longer exists")
		if _, cerr := s.cfg.EditChecked(func(c *config.Config) error {
			for i := range c.Accounts {
				if c.Accounts[i].ID != res.ID {
					continue
				}
				reauthenticated = true
				existingAuthFile = s.accountAuthFile(c.Accounts[i])
				finalLabel = c.Accounts[i].Label
				if finalLabel == "" {
					finalLabel = res.Label
				}
				if authFileNeedsUpdate(existingAuthFile, res.AuthFile) {
					c.Accounts[i].AuthFile = res.AuthFile
					authFileChanged = true
				}
				return nil
			}
			if targetID != "" {
				return errTargetMissing
			}
			c.Accounts = append(c.Accounts, config.Account{
				ID:       res.ID,
				Provider: res.Provider,
				Label:    res.Label,
				AuthFile: res.AuthFile,
			})
			added = true
			return nil
		}); cerr != nil {
			if errors.Is(cerr, errTargetMissing) {
				return false, "", "", fmt.Errorf("account %q no longer exists", targetID)
			}
			return false, "", "", cerr
		}
	}

	if prov, ok := s.providers[res.Provider]; ok {
		if inv, ok := prov.(provider.CredentialInvalidator); ok {
			if res.AuthFile != "" {
				inv.InvalidateCredentials(res.AuthFile)
			}
			if existingAuthFile != "" && existingAuthFile != res.AuthFile {
				inv.InvalidateCredentials(existingAuthFile)
			}
		}
	}

	clearedCooldown := false
	if s.pool != nil {
		s.pool.InvalidateRegistry()
		clearedCooldown = s.pool.ClearCooldown(res.ID)
	}
	s.resetQuotaReport(res.ID)

	switch {
	case added:
		s.auditLoginComplete(actor, requestID, res.ID)
	case reauthenticated:
		changed := []string{"credentials"}
		if authFileChanged {
			changed = append(changed, "auth_file")
		}
		if clearedCooldown {
			changed = append(changed, "cooldown")
		}
		s.auditLoginReauth(actor, requestID, res.ID, changed...)
	}

	state = pool.StateActive
	if s.pool != nil {
		for _, st := range s.pool.Statuses() {
			if st.ID == res.ID {
				state = st.State
				break
			}
		}
	}
	return reauthenticated, finalLabel, state, nil
}

// authFileNeedsUpdate reports whether config.yaml should update an existing
// account's AuthFile after a login wrote credentials to writtenPath. When the
// configured file already resolves to writtenPath or exists on disk, no config
// rewrite is needed.
func authFileNeedsUpdate(existingResolved, writtenPath string) bool {
	if writtenPath == "" || existingResolved == writtenPath {
		return false
	}
	absExisting, err1 := filepath.Abs(existingResolved)
	absWritten, err2 := filepath.Abs(writtenPath)
	if err1 == nil && err2 == nil && absExisting == absWritten {
		return false
	}
	if _, err := os.Stat(existingResolved); err == nil {
		return false
	}
	return true
}

func (s *Server) startLogin(provName, label, targetID, targetAuthFile, actor, requestID string) (*loginSession, error) {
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
		id:       hex.EncodeToString(idBuf[:]),
		targetID: targetID,
		cancel:   cancel,
		ready:    make(chan struct{}),
		finished: make(chan struct{}),
		expires:  time.Now().Add(loginSessionTTL),
	}
	ui := &loginUI{s: sess}
	go func() {
		defer close(sess.finished)
		defer func() {
			if rec := recover(); rec != nil {
				sess.mu.Lock()
				sess.err = fmt.Errorf("login panicked: %v", rec)
				sess.done = true
				sess.mu.Unlock()
			}
		}()
		// NoReuse: the wizard always runs a real interactive flow instead of
		// returning an existing credential as if it were fresh.
		res, err := prov.Login(ctx, ui, provider.LoginOptions{
			Label:     label,
			NoReuse:   true,
			AccountID: targetID,
			AuthFile:  targetAuthFile,
		})
		var (
			reauthed   bool
			finalLabel string
			finalState string
		)
		if err == nil {
			var ferr error
			reauthed, finalLabel, finalState, ferr = s.finishAccountAuth(actor, requestID, targetID, res)
			if ferr != nil {
				s.logger.Error("login: finish account auth", "error", ferr)
				err = ferr
			}
		}
		sess.mu.Lock()
		sess.result, sess.err = res, err
		sess.reauthenticated = reauthed
		sess.accountLabel = finalLabel
		sess.accountState = finalState
		sess.done = true
		sess.mu.Unlock()
	}()
	return sess, nil
}

// handleAdminAccountReauthStart begins a browser/device re-authentication flow
// targeting one existing account by ID. The provider, label and auth file are
// resolved from config.yaml so the caller only names the account.
func (s *Server) handleAdminAccountReauthStart(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "account id is required", "invalid_request_error")
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "no providers configured", "server_error")
		return
	}
	acct, ok := s.cfg.Current().AccountByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", id), "invalid_request_error")
		return
	}
	s.beginDeviceLogin(w, r, acct.Provider, acct.Label, acct.ID, s.resolveAccountAuthFileForWrite(acct))
}

// handleAdminLoginStart kicks off a provider login (device flow / OAuth) and
// returns the code or URL the human must open. The login itself runs in the
// background; the panel polls. When account_id is given, the login targets
// that existing account for re-authentication.
func (s *Server) handleAdminLoginStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider  string `json:"provider"`
		Label     string `json:"label"`
		AccountID string `json:"account_id"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "no providers configured", "server_error")
		return
	}
	provName := strings.ToLower(strings.TrimSpace(in.Provider))
	label := strings.TrimSpace(in.Label)
	targetID := strings.TrimSpace(in.AccountID)
	targetAuthFile := ""
	if targetID != "" {
		acct, ok := s.cfg.Current().AccountByID(targetID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", targetID), "invalid_request_error")
			return
		}
		if provName != "" && provName != acct.Provider {
			writeError(w, http.StatusBadRequest,
				fmt.Sprintf("account %q belongs to provider %q, not %q", acct.ID, acct.Provider, provName),
				"invalid_request_error")
			return
		}
		provName = acct.Provider
		label = acct.Label
		targetAuthFile = s.resolveAccountAuthFileForWrite(acct)
	}
	s.beginDeviceLogin(w, r, provName, label, targetID, targetAuthFile)
}

func (s *Server) beginDeviceLogin(w http.ResponseWriter, r *http.Request, provName, label, targetID, targetAuthFile string) {
	if msg := s.providerLoginProblem(provName); msg != "" {
		writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
		return
	}
	cfg := s.cfg.Current()
	if cfg.KnownProvider(provName) && s.providerLoginKind(cfg, provName) == "key" {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("provider %q authenticates with an API key, not a browser sign-in", provName),
			"invalid_request_error")
		return
	}
	sess, err := s.startLogin(provName, label, targetID, targetAuthFile,
		s.auditActor(r), requestIDFromContext(r.Context()))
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
	case <-sess.finished:
		// The provider returned before it ever showed a code (bad key,
		// stdin logins, immediate auth failure). Fall through to the
		// shared check below rather than waiting out the timeout.
	case <-time.After(loginPromptTimeout):
		s.cancelLogin(sess.id)
		writeError(w, http.StatusGatewayTimeout, "provider did not provide a login prompt in time", "upstream_error")
		return
	case <-r.Context().Done():
		s.cancelLogin(sess.id)
		return
	}
	sess.mu.Lock()
	userCode, verifyURL, loginErr := sess.userCode, sess.verifyURL, sess.err
	sess.mu.Unlock()
	if userCode == "" && verifyURL == "" {
		// A failed login reports its real reason (400), not a 504: the
		// wizard renders this text.
		s.cancelLogin(sess.id)
		msg := "provider login ended before it produced a code"
		if loginErr != nil && !errors.Is(loginErr, context.Canceled) {
			msg = loginErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg, "upstream_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":      sess.id,
		"user_code":        userCode,
		"verification_url": verifyURL,
		"expires_at":       sess.expires.UTC().Format(time.RFC3339),
		"interval_sec":     2,
	})
}

// handleAdminLoginPoll reports wizard progress: pending, complete (with the
// registered or refreshed account) or expired. The status spelling stays
// "complete" (the client's existing contract, covered by tests); "message"
// and "error" are always present so a client can render the provider's own
// text instead of a generic toast.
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
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "expired",
			"message": "login session not found (expired or already completed)",
			"error":   "",
		})
		return
	}
	sess.mu.Lock()
	done, err, res, progress := sess.done, sess.err, sess.result, sess.progress
	reauthenticated, accountLabel, accountState, targetID := sess.reauthenticated, sess.accountLabel, sess.accountState, sess.targetID
	sess.mu.Unlock()
	if time.Now().After(sess.expires) && !done {
		s.cancelLogin(in.DeviceCode)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "expired",
			"message": "login expired before it completed",
			"error":   "",
		})
		return
	}
	if !done {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "pending",
			"message": progress,
			"error":   "",
		})
		return
	}
	if err != nil {
		s.cancelLogin(in.DeviceCode)
		msg := "login did not finish"
		if targetID != "" {
			msg = "re-authentication did not finish"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "expired",
			"message": msg,
			"error":   err.Error(),
		})
		return
	}
	if accountLabel == "" {
		accountLabel = res.Label
	}
	if accountState == "" {
		accountState = pool.StateActive
	}
	account := map[string]any{
		"id":       res.ID,
		"provider": res.Provider,
		"label":    accountLabel,
		"email":    res.Email,
		"plan":     res.PlanType,
		"state":    accountState,
	}
	s.cancelLogin(in.DeviceCode)
	msg := "account added"
	if reauthenticated {
		msg = "account re-authenticated"
	}
	reply := map[string]any{
		"status":  "complete",
		"message": msg,
		"error":   "",
		"account": account,
	}
	if reauthenticated {
		reply["reauthenticated"] = true
	}
	writeJSON(w, http.StatusOK, reply)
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

// noopLoginUI satisfies provider.LoginUI for synchronous logins: progress
// text has nowhere to render, and a device code means the wrong provider
// was picked for a key login.
type noopLoginUI struct{}

func (noopLoginUI) Progress(string) {}

func (noopLoginUI) DeviceCode(string, string) error {
	return errors.New("this provider logs in through the browser, not a key")
}

// keyLoginProvider is the optional capability only paste-key providers
// (zai, opencode-go, custom) implement; OAuth providers are type-asserted away.
type keyLoginProvider interface {
	LoginWithKey(ctx context.Context, ui provider.LoginUI, apiKey string, opts provider.LoginOptions) (*provider.LoginResult, error)
}

// handleAdminAccountReauthKey validates and replaces the stored API key for
// one existing key-based account, preserving its ID, label and paused state.
func (s *Server) handleAdminAccountReauthKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "account id is required", "invalid_request_error")
		return
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	s.submitAccountKey(w, r, id, "", "", in.Key)
}

// handleAdminAccountKey adds (or re-authenticates) an account from a pasted
// API key (zai, opencode-go, custom): the provider validates the key against
// its catalog, the account registers in config.yaml (or refreshes in place),
// and the reply mirrors the login wizard's completion payload. Synchronous:
// the key check is one upstream catalog fetch.
func (s *Server) handleAdminAccountKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider  string `json:"provider"`
		Label     string `json:"label"`
		Key       string `json:"key"`
		AccountID string `json:"account_id"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	s.submitAccountKey(w, r, strings.TrimSpace(in.AccountID), strings.ToLower(strings.TrimSpace(in.Provider)), strings.TrimSpace(in.Label), in.Key)
}

func (s *Server) submitAccountKey(w http.ResponseWriter, r *http.Request, targetID, provName, label, rawKey string) {
	key := strings.TrimSpace(rawKey)
	targetAuthFile := ""
	if targetID != "" {
		acct, ok := s.cfg.Current().AccountByID(targetID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown account %q", targetID), "invalid_request_error")
			return
		}
		if provName != "" && provName != acct.Provider {
			writeError(w, http.StatusBadRequest,
				fmt.Sprintf("account %q belongs to provider %q, not %q", acct.ID, acct.Provider, provName),
				"invalid_request_error")
			return
		}
		provName = acct.Provider
		label = acct.Label
		targetAuthFile = s.resolveAccountAuthFileForWrite(acct)
		if key == "" {
			writeError(w, http.StatusBadRequest, "key is required", "invalid_request_error")
			return
		}
	} else if provName == "" || key == "" {
		writeError(w, http.StatusBadRequest, "provider and key are required", "invalid_request_error")
		return
	}
	if s.providers == nil {
		writeError(w, http.StatusServiceUnavailable, "no providers configured", "server_error")
		return
	}
	if msg := s.providerLoginProblem(provName); msg != "" {
		writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
		return
	}
	prov, ok := s.providers[provName]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown provider %q", provName), "invalid_request_error")
		return
	}
	cfg := s.cfg.Current()
	if cfg.KnownProvider(provName) && s.providerLoginKind(cfg, provName) != "key" {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("provider %q logs in through the browser, not a pasted key", provName),
			"invalid_request_error")
		return
	}
	keyLogin, ok := prov.(keyLoginProvider)
	if !ok {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("provider %q logs in through the browser, not a pasted key", provName),
			"invalid_request_error")
		return
	}
	res, err := keyLogin.LoginWithKey(r.Context(), noopLoginUI{}, key, provider.LoginOptions{
		Label:     label,
		AccountID: targetID,
		AuthFile:  targetAuthFile,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "upstream_error")
		return
	}
	reauthenticated, finalLabel, state, err := s.finishAccountAuth(
		s.auditActor(r), requestIDFromContext(r.Context()), targetID, res)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	msg := "account added"
	if reauthenticated {
		msg = "account re-authenticated"
	}
	reply := map[string]any{
		"status":  "complete",
		"message": msg,
		"error":   "",
		"account": map[string]any{
			"id":       res.ID,
			"provider": res.Provider,
			"label":    finalLabel,
			"email":    res.Email,
			"plan":     res.PlanType,
			"state":    state,
		},
	}
	if reauthenticated {
		reply["reauthenticated"] = true
	}
	writeJSON(w, http.StatusOK, reply)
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
