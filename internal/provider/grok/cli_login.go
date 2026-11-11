package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/provider"
)

// CLIStoreKey mirrors the key the Grok CLI writes for one login.
const cliStoreKey = "grok-cli"

// cliAuth is the subset of the Grok CLI's auth.json Hangar needs: the OAuth
// material plus the optional api_base_url that points the CLI at a gateway.
type cliAuth struct {
	Type         string `json:"type"`
	Key          string `json:"key"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    string `json:"expires_at"`
	APIBaseURL   string `json:"api_base_url"`
	Email        string `json:"email"`
	UserID       string `json:"user_id"`
	Issuer       string `json:"oidc_issuer"`
	ClientID     string `json:"oidc_client_id"`
	AuthMode     string `json:"auth_mode"`
}

// LoginWithKey registers a Grok CLI login that already lives on this box.
// The CLI keeps refreshing key/refresh_token in place and honours
// api_base_url, so t3 talking to Hangar while Hangar talks to xAI needs no
// second copy of the tokens: one file is read by both, by path.
func (c *Client) LoginWithKey(ctx context.Context, ui provider.LoginUI, path string, opts provider.LoginOptions) (*provider.LoginResult, error) {
	path = expandHome(strings.TrimSpace(path))
	if path == "" {
		return nil, fmt.Errorf("grok: empty CLI auth path")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("grok: read CLI auth: %w", err)
	}
	var in cliAuth
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("grok: parse CLI auth: %w", err)
	}
	// The CLI stores one entry per issuer as {"<issuer>::<client>": {...}}.
	// A flat file (single credential, no envelope) is accepted as-is.
	if strings.TrimSpace(in.Key) == "" {
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope) == 0 {
			return nil, fmt.Errorf("grok: parse CLI auth: no credential entry")
		}
		entry := ""
		for key := range envelope {
			entry = key
			break
		}
		if err := json.Unmarshal(envelope[entry], &in); err != nil {
			return nil, fmt.Errorf("grok: parse CLI auth entry: %w", err)
		}
	}
	if strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.RefreshToken) == "" {
		return nil, fmt.Errorf("grok: CLI auth carries no OAuth session")
	}

	// Convert to the store shape Hangar writes, keeping every field it does
	// not model (profile ids, retention flags) verbatim.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("grok: parse CLI auth: %w", err)
	}
	issuer := strings.TrimSpace(in.Issuer)
	if issuer == "" {
		issuer = c.authURL
	}
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		clientID = c.clientID
	}
	storeKey := StoreKey(issuer, clientID)
	fields["oidc_issuer"] = mustRaw(strings.TrimSuffix(issuer, "/"))
	fields["oidc_client_id"] = mustRaw(clientID)
	// The CLI file may already be an envelope of entries; unwrap to one
	// credential before it is written into Hangar's own store.
	if len(fields) <= 3 {
		if nested, ok := fields[storeKey]; ok {
			var inner map[string]json.RawMessage
			if err := json.Unmarshal(nested, &inner); err == nil {
				inner["oidc_issuer"] = mustRaw(strings.TrimSuffix(issuer, "/"))
				inner["oidc_client_id"] = mustRaw(clientID)
				fields = inner
			}
		}
	}
	entry, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}

	authFile := filepath.Join(c.dataDir, "grok-auth.json")
	doc := &authDoc{path: authFile, entries: map[string]json.RawMessage{}}
	if existing, err := readAuthDoc(authFile); err == nil {
		doc = existing
	}
	doc.entries[storeKey] = entry
	out, err := json.MarshalIndent(doc.entries, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeAuthFile(authFile, append(out, '\n')); err != nil {
		return nil, fmt.Errorf("grok: persist credentials: %w", err)
	}

	ui.Progress(fmt.Sprintf("registered CLI login from %s", path))
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = in.Email
	}
	if label == "" {
		label = accountID(in.Email, in.UserID)
	}
	return &provider.LoginResult{
		Provider: ProviderName,
		ID:       accountID(in.Email, in.UserID),
		Label:    label,
		AuthFile: authFile,
		Email:    in.Email,
		PlanType: ProviderName,
	}, nil
}

// Login reuses an existing CLI login when the auth store already holds a
// usable credential, and falls back to the device-code flow when it does
// not. The device grant writes the same store key the CLI uses, so both
// keep sharing one session.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	return c.loginDevice(ctx, ui, opts)
}

