// Package claude implements the Claude Pro/Max provider: claude.ai OAuth
// login (PKCE + local callback), token refresh against platform.claude.com,
// the per-plan model catalog, and wire translation between the Anthropic
// messages dialect and OpenAI-compatible dialects.
package claude

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// Token is the persisted credential set for one Claude account.
type Token struct {
	Type             string    `json:"type"` // always "claude"
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	Email            string    `json:"email"`
	AccountUUID      string    `json:"account_uuid"`
	OrganizationUUID string    `json:"organization_uuid"`
	OrganizationName string    `json:"organization_name"`
	PlanType         string    `json:"plan_type"` // "pro" | "max" | "" when unknown
	ExpiresAt        time.Time `json:"expires_at"`
	LastRefresh      time.Time `json:"last_refresh"`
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
	t.Type = "claude"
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
		return nil, fmt.Errorf("claude: parse auth file %s: %w", path, err)
	}
	if t.Type != "" && t.Type != "claude" {
		return nil, fmt.Errorf("claude: auth file %s has type %q", path, t.Type)
	}
	return &t, nil
}
