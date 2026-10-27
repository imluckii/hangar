// Package auth holds Hangar's two auth surfaces: the single admin password
// session guarding /api/admin/* and the consumer API keys guarding the
// /v1/* proxy faces. Credentials live in config.yaml (the file is the
// truth): consumer keys are stored hashed, admin sessions are ephemeral
// in-memory tokens.
package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/imluckii/hangar/internal/config"
	"golang.org/x/crypto/bcrypt"
)

// MinAdminPassword is the floor for bootstrap and rotated passwords
// (enforced by the first-run wizard and POST /api/admin/password alike).
const MinAdminPassword = 8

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

// AdminSessionCookie is the cookie name carrying the admin session.
const AdminSessionCookie = "hangar_admin_session"

// AdminAuth gates the /api/admin/* route group. With no password hash
// configured the instance is in first-run state and the group stays open
// for the setup wizard; otherwise a valid session cookie is required
// (minted by POST /api/admin/login).
func AdminAuth(cfg *config.Manager, sessions *SessionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := cfg.Current()
			if current.Admin.PasswordHash == "" {
				// first-run: wizard not completed yet
				next.ServeHTTP(w, r)
				return
			}
			if sessions != nil {
				if cookie, err := r.Cookie(AdminSessionCookie); err == nil && sessions.Valid(cookie.Value) {
					next.ServeHTTP(w, r)
					return
				}
			}
			writeJSONError(w, http.StatusUnauthorized, "admin session required")
		})
	}
}

// ConsumerKeyAuth guards the /v1/* faces. When api_keys are configured every
// request must carry a matching Bearer token (hash compared in constant
// time); with no keys configured the proxy stays open (single-user / lab
// mode) — the panel's first-run wizard is expected to create keys. Rate
// limits (requests per minute) are enforced per key.
func ConsumerKeyAuth(keys *KeyStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := keys.Config()
			if len(current.APIKeys) == 0 {
				next.ServeHTTP(w, r)
				return
			}
			key, ok := keys.Authenticate(bearerToken(r))
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "invalid or missing API key")
				return
			}
			if !keys.Allow(key) {
				w.Header().Set("Retry-After", "60")
				writeJSONError(w, http.StatusTooManyRequests, "API key rate limit exceeded")
				return
			}
			next.ServeHTTP(w, withKeyScope(withKeyName(r, key.Name), key.Accounts))
		})
	}
}

type keyScopeKey struct{}
type keyNameKey struct{}

// withKeyScope attaches the consumer key's account scope to the request.
func withKeyScope(r *http.Request, accounts []string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), keyScopeKey{}, accounts))
}

// KeyScope returns the account ids the current request may route to
// (nil = all accounts).
func KeyScope(r *http.Request) []string {
	ids, _ := r.Context().Value(keyScopeKey{}).([]string)
	return ids
}

// withKeyName attaches the consumer key's name (for usage attribution).
func withKeyName(r *http.Request, name string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), keyNameKey{}, name))
}

// KeyName returns the consumer key name serving the request ("" when the
// proxy runs keyless lab mode or on non-/v1 routes).
func KeyName(r *http.Request) string {
	name, _ := r.Context().Value(keyNameKey{}).(string)
	return name
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{
		"error": map[string]any{"message": msg, "type": "authentication_error"},
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
