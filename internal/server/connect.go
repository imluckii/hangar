package server

import (
	// the bootstrap script ships inside the binary
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/usage"
)

// The connect surface (t3-connect-style machine onboarding):
//
//	GET  /connect.sh                 the bootstrap script (public, plain text)
//	POST /api/connect/enroll         burn a token, mint the machine's key (public)
//	POST /api/connect/heartbeat      consumer-key authed liveness ping
//
// plus the admin-side enroll-token and environment management routes
// (session guarded, registered with the rest of the admin group).

//go:embed connect.sh
var connectScript string

// enrollTokenTTL is how long a minted enroll token stays valid: long enough
// to paste one command into a new box, short enough that a leaked token is
// a non-issue.
const enrollTokenTTL = 30 * time.Minute

// envKeyPrefix is the consumer-key name prefix every enrolled environment
// gets; environments are just keys with a row behind them.
const envKeyPrefix = "env-"

// envNamePattern bounds environment names: lowercase slug, 1-40 chars.
var envNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// sanitizeEnvName lowers and slugs a requested environment name. Empty in,
// empty out (the caller rejects it).
func sanitizeEnvName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	for len(out) > 40 {
		if i := strings.LastIndex(out, "-"); i > 0 {
			out = strings.TrimRight(out[:i], "-")
			continue
		}
		out = out[:40]
	}
	return out
}

func (s *Server) registerConnectRoutes(mux *http.ServeMux) {
	// The bootstrap script is deliberately public and unauthenticated: it
	// contains no secrets and is the whole point of one-command onboarding.
	mux.HandleFunc("GET /connect.sh", s.handleConnectScript)
	// Enroll is authenticated by the single-use token in the body.
	mux.HandleFunc("POST /api/connect/enroll", s.handleConnectEnroll)
	// Heartbeat rides the same consumer-key middleware family as /v1.
	heartbeat := auth.ConsumerKeyAuth(s.keys)(http.HandlerFunc(s.handleConnectHeartbeat))
	mux.Handle("POST /api/connect/heartbeat", heartbeat)

	// Admin-side management, same session guard as the rest of the group.
	guard := auth.AdminAuth(s.cfg, s.sessions)
	wrap := func(h http.HandlerFunc) http.Handler { return guard(h) }
	mux.Handle("POST /api/admin/enroll-tokens", wrap(s.handleAdminEnrollTokenCreate))
	mux.Handle("GET /api/admin/enroll-tokens", wrap(s.handleAdminEnrollTokenList))
	mux.Handle("DELETE /api/admin/enroll-tokens/{id}", wrap(s.handleAdminEnrollTokenDelete))
	mux.Handle("GET /api/admin/environments", wrap(s.handleAdminEnvironmentsList))
	mux.Handle("DELETE /api/admin/environments/{id}", wrap(s.handleAdminEnvironmentDelete))
}

// handleConnectScript serves the bootstrap script verbatim (plain text, no
// auth, no cache headers beyond honest freshness).
func (s *Server) handleConnectScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = io.WriteString(w, connectScript)
}

// handleConnectEnroll validates + burns a single-use token, mints the
// environment's consumer key and records the environment row. The raw key is
// returned exactly once — same contract as admin key minting — and it is the
// only secret the machine ever receives.
func (s *Server) handleConnectEnroll(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	var body struct {
		Token    string `json:"token"`
		Name     string `json:"name"`
		Platform string `json:"platform"`
		Version  string `json:"version"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &body); err != nil {
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		writeError(w, http.StatusUnauthorized, "missing enroll token", "authentication_error")
		return
	}

	tok, err := s.envs.ConsumeEnrollToken(r.Context(), auth.HashKey(body.Token))
	if err != nil {
		// Unknown, spent or expired: one 401 shape so nothing leaks state.
		writeError(w, http.StatusUnauthorized, "invalid enroll token, expired or already used — get a fresh one from the panel", "authentication_error")
		return
	}

	name := sanitizeEnvName(body.Name)
	if name == "" {
		name = sanitizeEnvName(tok.Name)
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "name: must not be empty", "invalid_request_error")
		return
	}

	keyName := envKeyPrefix + name

	// One enrolment at a time from here to its row: the pair below is two
	// stores, and a reconcile must never read the rows between another
	// enrolment's key write and its row insert.
	enrollGate.Lock()
	defer enrollGate.Unlock()

	rows, rowsErr := s.envs.ListEnvironments(r.Context())
	if rowsErr != nil {
		// Fall through to the collision path: a 409 is a safe failure, an
		// unverified rotation is not.
		s.logger.Warn("enroll: environment lookup failed", "name", name, "error", rowsErr)
	}
	// Re-pair: a token minted for this environment's own name and an existing
	// environment row mean "rotate", not "collide". That is the repair path
	// for a key deleted or re-scoped behind the environment's back, and the
	// only way a machine recovers without deleting its row. A body name that
	// differs from the token name keeps today's 409.
	repair := false
	owned := make(map[string]bool, len(rows))
	for _, row := range rows {
		owned[row.KeyName] = true
		if row.Name == name && name == tok.Name {
			repair = true
		}
	}

	if !repair {
		for _, k := range s.cfg.Current().APIKeys {
			if k.Name != keyName {
				continue
			}
			// The environments table enforces key_name uniqueness, but fail
			// early with a precise 409 while a row owns the name, or when
			// the rows could not be read.
			if rowsErr != nil || owned[keyName] {
				writeError(w, http.StatusConflict,
					"environment name already in use (revoke the existing environment first)",
					"invalid_request_error")
				return
			}
			// No row owns it: the key is half of an enrolment that never
			// finished. Replace it, as re-pairing would: the old raw key
			// stops authenticating and the name enrolls cleanly.
			if err := s.dropEnvironmentKeys([]config.APIKey{k}); err != nil {
				s.logger.Warn("enroll: orphan environment key could not be removed", "key", keyName, "error", err)
				writeError(w, http.StatusConflict,
					"environment name already in use (revoke the existing environment first)",
					"invalid_request_error")
				return
			}
			break
		}
	}

	raw, hash, err := auth.GenerateKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	now := time.Now().UTC()
	if repair {
		// One config edit: either the key entry is replaced in place (fresh
		// hash, everything else reset) or, when it was deleted behind the
		// environment's back, recreated under the same name. The old raw key
		// stops authenticating on the hot reload.
		if _, err := s.cfg.Edit(func(c *config.Config) {
			found := false
			for i := range c.APIKeys {
				if c.APIKeys[i].Name != keyName {
					continue
				}
				found = true
				c.APIKeys[i].KeyHash = hash
				c.APIKeys[i].Created = now
				c.APIKeys[i].Accounts = nil
				c.APIKeys[i].Disabled = false
				c.APIKeys[i].RPM = 0
			}
			if !found {
				c.APIKeys = append(c.APIKeys, config.APIKey{Name: keyName, KeyHash: hash, Created: now})
			}
		}); err != nil {
			writeError(w, http.StatusConflict, err.Error(), "invalid_request_error")
			return
		}
		if err := s.envs.TouchEnvironment(r.Context(), keyName, body.Version, body.Platform); err != nil {
			s.logger.Warn("environment re-pair heartbeat failed", "key", keyName, "error", err)
		}
		s.auditAdminChangeAs(auditActorEnrollToken, r, auditObjectEnvironment, auditActionEnroll, name)
		writeJSON(w, http.StatusCreated, map[string]any{
			"name":     name,
			"key":      raw, // plaintext; store it now, it is never shown again
			"base_url": s.publicBaseURL(r),
			"repaired": true,
		})
		return
	}

	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.APIKeys = append(c.APIKeys, config.APIKey{Name: keyName, KeyHash: hash, Created: now})
	}); err != nil {
		writeError(w, http.StatusConflict, err.Error(), "invalid_request_error")
		return
	}
	env, err := s.envs.InsertEnvironment(r.Context(), usage.Environment{
		Name:          name,
		KeyName:       keyName,
		Mode:          "direct",
		LastSeenAt:    now,
		ClientVersion: body.Version,
		Platform:      body.Platform,
		CreatedAt:     now,
	})
	if err != nil {
		// The row failed (a name raced, the store went away): take the key
		// this request minted back out so a retry starts clean. Should that
		// fail too, the reply says so instead of leaving an orphan to be
		// found from a misleading 409 later; the next enrolment reconciles
		// it in any case.
		msg := err.Error()
		if _, rerr := s.cfg.EditChecked(func(c *config.Config) error {
			for i := range c.APIKeys {
				if c.APIKeys[i].Name == keyName && c.APIKeys[i].KeyHash == hash {
					c.APIKeys = append(c.APIKeys[:i], c.APIKeys[i+1:]...)
					break
				}
			}
			return nil
		}); rerr != nil {
			s.logger.Error("environment row insert failed and the key rollback failed",
				"key", keyName, "error", rerr)
			msg = fmt.Sprintf("%s (the environment key %q could not be removed; enrolling the same name again repairs it)",
				err.Error(), keyName)
		}
		writeError(w, http.StatusConflict, msg, "invalid_request_error")
		return
	}

	s.auditAdminChangeAs(auditActorEnrollToken, r, auditObjectEnvironment, auditActionEnroll, env.Name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":     env.Name,
		"key":      raw, // plaintext; store it now, it is never shown again
		"base_url": s.publicBaseURL(r),
	})
}

// pathID parses the {id} path value as an int64, answering the client on
// failure.
func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "id: must be a positive integer", "invalid_request_error")
		return 0, false
	}
	return id, true
}

// publicBaseURL derives the hangar base URL for enroll replies: configured
// server.base_url wins, else the request's own scheme://host.
func (s *Server) publicBaseURL(r *http.Request) string {
	if base := strings.TrimSuffix(s.cfg.Current().Server.BaseURL, "/"); base != "" {
		return base
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	}
	return scheme + "://" + r.Host
}

// handleConnectHeartbeat updates the environment owning the presented
// consumer key. Unknown or revoked keys never reach here (middleware 401).
func (s *Server) handleConnectHeartbeat(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	var body struct {
		Version  string `json:"version"`
		Platform string `json:"platform"`
	}
	// Empty body is fine: a bare liveness ping still refreshes last_seen.
	_ = decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &body)

	keyName := auth.KeyName(r)
	if keyName != "" {
		if err := s.envs.TouchEnvironment(r.Context(), keyName, body.Version, body.Platform); err != nil {
			s.logger.Warn("environment heartbeat failed", "key", keyName, "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- admin: enroll tokens ----

func (s *Server) handleAdminEnrollTokenCreate(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 16<<10), &in); err != nil {
		return
	}
	name := sanitizeEnvName(in.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name: must be a non-empty slug (a-z, 0-9, -)", "invalid_request_error")
		return
	}
	raw, hash, err := auth.GenerateEnrollToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	tok, err := s.envs.CreateEnrollToken(r.Context(), name, hash, enrollTokenTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	s.auditAdminChange(r, auditObjectEnrollToken, auditActionCreate, fmt.Sprintf("%d", tok.ID))
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         tok.ID,
		"name":       tok.Name,
		"token":      raw, // plaintext; bake it into the one-liner now
		"expires_at": tok.ExpiresAt,
	})
}

func (s *Server) handleAdminEnrollTokenList(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	tokens, err := s.envs.ListEnrollTokens(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleAdminEnrollTokenDelete(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := s.envs.DeleteEnrollToken(r.Context(), id); err != nil {
		if errors.Is(err, usage.ErrEnrollTokenNotFound) {
			writeError(w, http.StatusNotFound, "unknown enroll token", "invalid_request_error")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	s.auditAdminChange(r, auditObjectEnrollToken, auditActionDelete, fmt.Sprintf("%d", id))
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// ---- admin: environments ----

func (s *Server) handleAdminEnvironmentsList(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	rows, err := s.envs.ListEnvironments(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	// Join live key state (disabled) from the config snapshot.
	keyState := make(map[string]bool, len(s.cfg.Current().APIKeys))
	for _, k := range s.cfg.Current().APIKeys {
		keyState[k.Name] = k.Disabled
	}
	for i := range rows {
		rows[i].KeyDisabled = keyState[rows[i].KeyName]
	}
	writeJSON(w, http.StatusOK, map[string]any{"environments": rows})
}

// handleAdminEnvironmentDelete revokes the environment's consumer key and
// then drops the row. Order matters: a row deleted before its key leaves a
// live consumer key nobody can find to revoke if the config write fails.
// The key removal is rolled back when the row delete fails, so a retry
// starts from the same state.
func (s *Server) handleAdminEnvironmentDelete(w http.ResponseWriter, r *http.Request) {
	if s.envs == nil {
		writeError(w, http.StatusServiceUnavailable, "environment store not configured", "server_error")
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	// Resolve the row first (its KeyName is the revocation target); an
	// unknown id must 404 before anything is touched.
	rows, err := s.envs.ListEnvironments(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	var env usage.Environment
	found := false
	for _, row := range rows {
		if row.ID == id {
			env, found = row.Environment, true
			break
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "unknown environment", "invalid_request_error")
		return
	}

	// Revoke the consumer key BEFORE the row: /v1 refuses it immediately
	// (hot reload) and the row is still there if this fails. An environment
	// whose key is already gone is still deletable: the edit is then a
	// no-op that writes nothing.
	var revoked config.APIKey
	keyRevoked := false
	if _, err := s.cfg.EditChecked(func(c *config.Config) error {
		for i := range c.APIKeys {
			if c.APIKeys[i].Name != env.KeyName {
				continue
			}
			revoked, keyRevoked = c.APIKeys[i], true
			c.APIKeys = append(c.APIKeys[:i], c.APIKeys[i+1:]...)
			break
		}
		return nil
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	if keyRevoked {
		// The stamp dies with the key.
		s.keys.Forget(env.KeyName)
	}

	deleted, err := s.envs.DeleteEnvironment(r.Context(), id)
	if err != nil {
		if keyRevoked {
			// Put the key back: the environment row still exists, so the
			// environment must still be reachable.
			if _, rerr := s.cfg.Edit(func(c *config.Config) {
				c.APIKeys = append(c.APIKeys, revoked)
			}); rerr != nil {
				s.logger.Error("environment delete failed and the key rollback failed",
					"key", env.KeyName, "error", rerr)
			}
		}
		if errors.Is(err, usage.ErrEnvNotFound) {
			writeError(w, http.StatusNotFound, "unknown environment", "invalid_request_error")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	s.auditAdminChange(r, auditObjectEnvironment, auditActionDelete, deleted.Name)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted.Name, "key_revoked": keyRevoked})
}

// ---- environment keys without an environment ----

// orphanKeyWindow bounds how old a key without a row can be and still be
// treated at boot as a half-finished enrolment: the lifetime of the token
// that minted it.
const orphanKeyWindow = enrollTokenTTL

// enrollGate serializes each enrolment's config-then-row pair with the
// reconciliation below. A reconcile reads the rows and then edits the
// config, and must never read between another enrolment's key write and its
// row insert.
var enrollGate sync.Mutex

// ReconcileEnvironmentKeys runs the boot-time half of the repair for an
// enrolment that never finished. Enrolment writes the key to config.yaml and
// then the row to the store; a crash between the two leaves an env- key no
// row owns, and such a key made every later enrolment under its name answer
// 409 for an environment that does not exist. A key younger than an
// enrolment token's lifetime is that half-finished enrolment and is
// removed. An older one is left alone and logged: when the store lost rows
// (a rolled-back or replaced usage.db) every live machine's key looks like
// an orphan, and revoking them would cut the fleet off. Those heal the
// moment their name is enrolled again, exactly as re-pairing does.
func (s *Server) ReconcileEnvironmentKeys(ctx context.Context) error {
	enrollGate.Lock()
	defer enrollGate.Unlock()
	orphans, err := s.orphanEnvironmentKeys(ctx)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-orphanKeyWindow)
	var fresh, aged []config.APIKey
	for _, k := range orphans {
		if k.Created.After(cutoff) {
			fresh = append(fresh, k)
		} else {
			aged = append(aged, k)
		}
	}
	if err := s.dropEnvironmentKeys(fresh); err != nil {
		return err
	}
	if len(aged) > 0 {
		names := make([]string, 0, len(aged))
		for _, k := range aged {
			names = append(names, k.Name)
		}
		s.logger.Warn("environment keys have no environment row; enrolling their names replaces them",
			"keys", names)
	}
	return nil
}

// orphanEnvironmentKeys lists the env- keys in the config that no
// environment row owns. A store failure is an error: nothing is ever
// dropped on rows that could not be read.
func (s *Server) orphanEnvironmentKeys(ctx context.Context) ([]config.APIKey, error) {
	if s.envs == nil {
		return nil, nil
	}
	rows, err := s.envs.ListEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	owned := make(map[string]bool, len(rows))
	for _, row := range rows {
		owned[row.KeyName] = true
	}
	var orphans []config.APIKey
	for _, k := range s.cfg.Current().APIKeys {
		if strings.HasPrefix(k.Name, envKeyPrefix) && !owned[k.Name] {
			orphans = append(orphans, k)
		}
	}
	return orphans, nil
}

// dropEnvironmentKeys removes keys from the config, each by name and hash,
// so a key that changed since the rows were read stays.
func (s *Server) dropEnvironmentKeys(keys []config.APIKey) error {
	if len(keys) == 0 {
		return nil
	}
	var names []string
	if _, err := s.cfg.EditChecked(func(c *config.Config) error {
		kept := make([]config.APIKey, 0, len(c.APIKeys))
		for _, k := range c.APIKeys {
			drop := false
			for _, o := range keys {
				if k.Name == o.Name && k.KeyHash == o.KeyHash {
					drop = true
					break
				}
			}
			if drop {
				names = append(names, k.Name)
				continue
			}
			kept = append(kept, k)
		}
		c.APIKeys = kept
		return nil
	}); err != nil {
		return err
	}
	for _, name := range names {
		s.keys.Forget(name)
	}
	s.logger.Info("environment keys without an environment row removed", "keys", names)
	return nil
}
