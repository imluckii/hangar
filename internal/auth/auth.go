// Package auth holds Hangar's two auth surfaces: the single admin password
// session guarding /api/admin/* and the consumer API keys guarding the
// /v1/* proxy faces. Credentials live in config.yaml (the file is the
// truth): consumer keys are stored hashed, admin sessions are ephemeral
// in-memory tokens.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// TrustHeader is the header the fleet's auth-gateway injects when it has
// authenticated the human and proxies the request to hangar (admin.auth_mode
// must be "gateway" and the value must equal admin.gateway_secret).
const TrustHeader = "X-Hangar-Trust"

// GatewayTrusted reports whether the request carries the gateway trust
// header with the configured secret. The check is source-agnostic (loopback
// or not) and constant-time; a wrong or absent secret is simply false. An
// empty configured secret never trusts anything.
func GatewayTrusted(cfg *config.Config, r *http.Request) bool {
	if cfg == nil || cfg.Admin.AuthMode != config.AuthModeGateway || cfg.Admin.GatewaySecret == "" {
		return false
	}
	presented := r.Header.Get(TrustHeader)
	if presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(cfg.Admin.GatewaySecret)) == 1
}

// gatewaySecretEntropy is the random body of a gateway secret: 32 bytes ->
// 64 hex chars, 256 bits of entropy.
const gatewaySecretEntropy = 32

// GenerateGatewaySecret mints a fresh X-Hangar-Trust shared secret. Unlike
// consumer keys it is stored verbatim in config.yaml (the auth-gateway needs
// the plaintext to inject the header).
func GenerateGatewaySecret() (string, error) {
	buf := make([]byte, gatewaySecretEntropy)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: generate gateway secret: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// AdminAuth gates the /api/admin/* route group. With no password hash
// configured (and password auth mode) the instance is in first-run state
// and the group stays open for the setup wizard; otherwise a valid session
// cookie is required (minted by POST /api/admin/login). In gateway mode the
// login is disabled and a request carrying the X-Hangar-Trust header with
// the configured gateway secret is accepted instead — a still-valid session
// cookie keeps working in both modes.
func AdminAuth(cfg *config.Manager, sessions *SessionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := cfg.Current()
			if current.Admin.PasswordHash == "" && current.Admin.AuthMode != config.AuthModeGateway {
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
			if GatewayTrusted(current, r) {
				next.ServeHTTP(w, r)
				return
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
	return ConsumerKeyAuthObserved(keys, nil)
}

// Rejection codes a consumer-key guard can report to its observer.
const (
	RejectInvalidKey     = "invalid_key"
	RejectKeyRateLimited = "key_rate_limited"
)

// ConsumerKeyAuthObserved is ConsumerKeyAuth with a rejection observer. The
// observer runs on every refused request before the error is written, so the
// request telemetry middleware can record one completion event per refusal.
// A nil observer is exactly ConsumerKeyAuth.
func ConsumerKeyAuthObserved(keys *KeyStore, observe func(r *http.Request, code string)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := keys.Config()
			if len(current.APIKeys) == 0 {
				next.ServeHTTP(w, r)
				return
			}
			key, ok := keys.Authenticate(bearerToken(r))
			if !ok {
				if observe != nil {
					observe(r, RejectInvalidKey)
				}
				writeJSONError(w, http.StatusUnauthorized, "invalid or missing API key")
				return
			}
			if !keys.Allow(key) {
				if observe != nil {
					observe(r, RejectKeyRateLimited)
				}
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
	// Auth responses are per-session state (401s, session probes): never
	// let a proxy or browser cache them.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
