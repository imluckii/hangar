package zai

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// Auth is the persisted credential for one zai account.
type Auth struct {
	Type    string `json:"type"` // always "zai"
	APIKey  string `json:"api_key"`
	Label   string `json:"label"`
	Created string `json:"created"` // RFC3339
}

// SaveAuth persists the plan key atomically as JSON with 0600 perms.
func SaveAuth(path string, a *Auth) error {
	a.Type = ProviderName
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return provider.WriteAuthFile(path, data)
}

// LoadAuth reads a persisted credential file.
func LoadAuth(path string) (*Auth, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Auth
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("zai: parse auth file %s: %w", path, err)
	}
	if a.Type != "" && a.Type != ProviderName {
		return nil, fmt.Errorf("zai: auth file %s has type %q", path, a.Type)
	}
	if a.APIKey == "" {
		return nil, fmt.Errorf("zai: auth file %s carries no api_key", path)
	}
	return &a, nil
}

// NewAuth stamps a credential set for persisting.
func NewAuth(key, label string) *Auth {
	return &Auth{Type: ProviderName, APIKey: key, Label: label, Created: time.Now().UTC().Format(time.RFC3339)}
}
