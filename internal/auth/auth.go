// Package auth holds Hangar's two auth surfaces: the single admin password
// session guarding /api/admin/* (fully wired in M4 with the panel) and the
// consumer API keys guarding the /v1/* proxy faces. Credentials live in
// config.yaml (the file is the truth), so both checkers read the live
// config snapshot.
package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/imluckii/hangar/internal/config"
	"golang.org/x/crypto/bcrypt"
)

// VerifyAdminPassword checks a candidate password against the configured
// bcrypt hash. With no hash configured (first run) only the empty password
// is refused.
func VerifyAdminPassword(cfg *config.Config, candidate string) bool {
	if cfg == nil || cfg.Admin.PasswordHash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(cfg.Admin.PasswordHash), []byte(candidate)) == nil
}

// HashPassword produces the bcrypt hash stored in admin.password_hash.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// AdminSessionCookie is the cookie name carrying the admin session once M4
// introduces login.
const AdminSessionCookie = "hangar_admin_session"

// AdminAuth gates the /api/admin/* route group. Until the M4 login endpoint
// exists, a configured password hash keeps the group locked (401); with no
// hash set the instance is in first-run state and the group stays open for
// the setup wizard.
func AdminAuth(cfg *config.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := cfg.Current()
			if current.Admin.PasswordHash == "" {
				// first-run: wizard not completed yet
				next.ServeHTTP(w, r)
				return
			}
			// M4 replaces this branch with session-cookie validation.
			if session, err := r.Cookie(AdminSessionCookie); err == nil && validAdminSession(current, session.Value) {
				next.ServeHTTP(w, r)
				return
			}
			writeUnauthorized(w, "admin session required")
		})
	}
}

// validAdminSession is the M0 stub: no sessions are issued yet, so nothing
// validates. M4 mints expiring signed sessions on POST /api/admin/login.
func validAdminSession(cfg *config.Config, token string) bool {
	return false
}

// ConsumerKeyAuth guards the /v1/* faces. When api_keys are configured every
// request must carry a matching Bearer token; with no keys configured the
// proxy stays open (single-user / lab mode) — the panel's first-run wizard
// is expected to create keys.
func ConsumerKeyAuth(cfg *config.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := cfg.Current()
			if len(current.APIKeys) == 0 {
				next.ServeHTTP(w, r)
				return
			}
			token := bearerToken(r)
			for _, k := range current.APIKeys {
				if k.Disabled || k.Key != token {
					continue
				}
				// Scope the request to this key's accounts via context.
				next.ServeHTTP(w, withKeyScope(r, k))
				return
			}
			writeUnauthorized(w, "invalid or missing API key")
		})
	}
}

type keyScopeKey struct{}

// withKeyScope attaches the consumer key's account scope to the request.
func withKeyScope(r *http.Request, k config.APIKey) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), keyScopeKey{}, k.Accounts))
}

// KeyScope returns the account ids the current request may route to
// (nil = all accounts).
func KeyScope(r *http.Request) []string {
	ids, _ := r.Context().Value(keyScopeKey{}).([]string)
	return ids
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":{"message":"` + msg + `","type":"authentication_error"}}`))
}
