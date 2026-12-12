// Package codex implements the ChatGPT-plan Codex provider: device-flow
// login against auth.openai.com, token refresh, the model catalog, and wire
// translation between OpenAI client dialects (chat completions, responses)
// and the chatgpt.com/backend-api/codex/responses backend.
package codex

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// Token is the persisted credential set for one ChatGPT account.
type Token struct {
	Type         string    `json:"type"` // always "codex"
	IDToken      string    `json:"id_token"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	AccountID    string    `json:"account_id"`
	Email        string    `json:"email"`
	PlanType     string    `json:"plan_type"`
	ExpiresAt    time.Time `json:"expires_at"`
	LastRefresh  time.Time `json:"last_refresh"`
}

// Expired reports whether the access token is past its prime (with leeway).
func (t *Token) Expired(leeway time.Duration) bool {
	if t.AccessToken == "" {
		return true
	}
	return time.Now().Add(leeway).After(t.ExpiresAt)
}

// SaveToken persists a token atomically as JSON with 0600 perms, creating the
// directory if needed.
func SaveToken(path string, t *Token) error {
	_, err := saveTokenWithDigest(path, t)
	return err
}

func saveTokenWithDigest(path string, t *Token) ([32]byte, error) {
	t.Type = "codex"
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return [32]byte{}, err
	}
	if err := provider.WriteAuthFile(path, data); err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(data), nil
}

// LoadToken reads a persisted token.
func LoadToken(path string) (*Token, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseToken(path, data)
}

func parseToken(path string, data []byte) (*Token, error) {
	var t Token
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("codex: parse auth file %s: %w", path, err)
	}
	if t.Type != "" && t.Type != "codex" {
		return nil, fmt.Errorf("codex: auth file %s has type %q", path, t.Type)
	}
	return &t, nil
}

// authClaims are the id_token claims OpenAI mints. Only the fields Hangar
// needs are modeled.
type authClaims struct {
	Email string `json:"email"`
	Auth  struct {
		ChatGPTAccountID string   `json:"chatgpt_account_id"`
		ChatGPTPlanType  string   `json:"chatgpt_plan_type"`
		ChatGPTUserID    string   `json:"chatgpt_user_id"`
		Exp              int64    `json:"exp"`
		Scope            []string `json:"scope"`
		Iat              int64    `json:"iat"`
	} `json:"https://api.openai.com/auth"`
}

// parseIDToken extracts account metadata from an OpenAI id_token JWT.
// Signature verification is unnecessary here: the token came directly from
// the token endpoint over TLS; claims are only used for labelling.
func parseIDToken(token string) (*authClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("codex: id_token: want 3 JWT parts, got %d", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		// tolerate padded variants
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, fmt.Errorf("codex: id_token: decode claims: %w", err)
		}
	}
	var claims authClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("codex: id_token: parse claims: %w", err)
	}
	return &claims, nil
}

// accountInfo pulls (accountID, email, planType) out of an id_token with
// sane fallbacks.
func accountInfo(idToken string) (accountID, email, planType string) {
	accountID, email, planType = "", "", "free"
	if idToken == "" {
		return
	}
	claims, err := parseIDToken(idToken)
	if err != nil {
		return
	}
	if v := strings.TrimSpace(claims.Auth.ChatGPTAccountID); v != "" {
		accountID = v
	}
	if v := strings.TrimSpace(claims.Email); v != "" {
		email = v
	}
	if v := strings.TrimSpace(claims.Auth.ChatGPTPlanType); v != "" {
		planType = v
	}
	return
}
