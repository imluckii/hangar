// Package opencodego implements the opencode-go provider: a static
// oc_sk API key against opencode's Go gateway (an OpenAI-compatible
// chat completions endpoint). There is no OAuth and no token lifetime —
// login persists the key, refresh is a no-op — so this client is
// deliberately thinner than codex/claude.
package opencodego

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Auth is the persisted credential set for one opencode-go account.
type Auth struct {
	Type    string `json:"type"` // always "opencode-go"
	APIKey  string `json:"api_key"`
	Label   string `json:"label"`
	Created string `json:"created"` // RFC3339
}

// SaveAuth persists credentials as JSON with 0600 perms, creating the
// directory (mirrors the codex auth-file convention).
func SaveAuth(path string, a *Auth) error {
	a.Type = ProviderName
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// LoadAuth reads a persisted credential file.
func LoadAuth(path string) (*Auth, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Auth
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("opencode-go: parse auth file %s: %w", path, err)
	}
	if a.Type != "" && a.Type != ProviderName {
		return nil, fmt.Errorf("opencode-go: auth file %s has type %q", path, a.Type)
	}
	if a.APIKey == "" {
		return nil, fmt.Errorf("opencode-go: auth file %s carries no api_key", path)
	}
	return &a, nil
}

// newAuth stamps a credential set for persisting.
func newAuth(key, label string) *Auth {
	return &Auth{
		Type:    ProviderName,
		APIKey:  key,
		Label:   label,
		Created: time.Now().UTC().Format(time.RFC3339),
	}
}
