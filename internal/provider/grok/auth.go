// Package grok implements the Grok (xAI) provider: it reuses the login the
// Grok CLI keeps in its auth store, refreshes the OAuth tokens in place, and
// proxies the OpenAI-compatible faces to the subscription-backed CLI proxy.
package grok

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

const (
	// ProviderName is the provider identifier everywhere: config value,
	// account ids, labels, headers, CLI.
	ProviderName = "grok"

	// defaultBaseURL is the subscription-backed API the Grok CLI talks to.
	defaultBaseURL = "https://cli-chat-proxy.grok.com/v1"
	// defaultAuthURL is the OIDC issuer that mints and refreshes the CLI
	// login (discovered live from https://auth.x.ai/.well-known).
	defaultAuthURL = "https://auth.x.ai"
	// defaultClientID is the CLI's public OIDC client id. It is the same
	// value the auth store writes next to every login.
	defaultClientID = "b1a00492-073a-47ea-816f-4c329264a828"
	// defaultClientVersion is sent as x-grok-client-version. The proxy
	// rejects chat requests without it (426 "CLI version is outdated").
	defaultClientVersion = "1.0.106"

	// deviceScope is the scope set the CLI requests for its own login.
	deviceScope = "openid profile email offline_access grok-cli:access"
	// deviceGrant is the RFC 8628 grant type for token polling.
	deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

	accessLeeway            = 60 * time.Second // refresh this long before expiry
	backgroundRefreshMargin = 5 * time.Minute  // background refresher margin
	refreshTimeout          = 30 * time.Second
	deviceOverallTimeout    = 15 * time.Minute
	devicePollDefault       = 5 * time.Second
)

// StoreKey is the auth-store map key: "<issuer>::<client_id>". Keeping this
// exact spelling is what lets the CLI and Hangar share one login.
func StoreKey(issuer, clientID string) string {
	return strings.TrimSuffix(issuer, "/") + "::" + clientID
}

// Credential is one Grok login as stored in the CLI's auth file.
type Credential struct {
	StoreKey     string
	Key          string // OAuth access token
	RefreshToken string
	ExpiresAt    time.Time
	Issuer       string
	ClientID     string
	Email        string
	UserID       string
	PrincipalID  string
	TeamID       string
}

// expired reports whether the access token is past its prime (with leeway).
func (c *Credential) expired(leeway time.Duration) bool {
	if strings.TrimSpace(c.Key) == "" {
		return true
	}
	if c.ExpiresAt.IsZero() {
		return true
	}
	return time.Now().Add(leeway).After(c.ExpiresAt)
}

// authDoc is the CLI's auth store: a JSON object keyed by StoreKey, each
// value carrying credential fields plus whatever else the CLI wrote. Fields
// Hangar does not know are preserved byte-for-byte on write.
type authDoc struct {
	path    string
	entries map[string]json.RawMessage
}

// readAuthDoc reads and parses one auth store.
func readAuthDoc(path string) (*authDoc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("grok: parse auth file %s: %w", path, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("grok: auth file %s carries no entries", path)
	}
	return &authDoc{path: path, entries: entries}, nil
}

// selectEntry picks the login Hangar should use. The configured issuer and
// client id win when present; otherwise the first usable entry in key order
// is the fallback (the CLI usually keeps exactly one).
func (d *authDoc) selectEntry(issuer, clientID string) (string, json.RawMessage, error) {
	if issuer != "" && clientID != "" {
		key := StoreKey(issuer, clientID)
		if raw, ok := d.entries[key]; ok {
			if strings.TrimSpace(credentialField(raw, "key")) != "" {
				return key, raw, nil
			}
		}
	}

	keys := make([]string, 0, len(d.entries))
	for key := range d.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var fallbackKey string
	var fallbackRaw json.RawMessage
	for _, key := range keys {
		raw := d.entries[key]
		if strings.TrimSpace(credentialField(raw, "key")) == "" {
			continue
		}
		if fallbackRaw == nil {
			fallbackKey, fallbackRaw = key, raw
		}
		entryIssuer := credentialField(raw, "oidc_issuer")
		entryClientID := credentialField(raw, "oidc_client_id")
		if issuer != "" && entryIssuer != "" && strings.TrimSuffix(entryIssuer, "/") != strings.TrimSuffix(issuer, "/") {
			continue
		}
		if clientID != "" && entryClientID != "" && entryClientID != clientID {
			continue
		}
		return key, raw, nil
	}
	if fallbackRaw != nil {
		return fallbackKey, fallbackRaw, nil
	}
	return "", nil, fmt.Errorf("grok: auth file %s carries no usable login", d.path)
}

// credentialField reads one string field out of a raw entry.
func credentialField(raw json.RawMessage, name string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ""
	}
	value, ok := fields[name]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(value, &s); err != nil {
		return ""
	}
	return s
}

// parseCredential turns one raw entry into a Credential.
func parseCredential(storeKey string, raw json.RawMessage) (*Credential, error) {
	var fields struct {
		Key          string `json:"key"`
		RefreshToken string `json:"refresh_token"`
		ExpiresAt    string `json:"expires_at"`
		Issuer       string `json:"oidc_issuer"`
		ClientID     string `json:"oidc_client_id"`
		Email        string `json:"email"`
		UserID       string `json:"user_id"`
		PrincipalID  string `json:"principal_id"`
		TeamID       string `json:"team_id"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("grok: parse credential %q: %w", storeKey, err)
	}
	cred := &Credential{
		StoreKey:     storeKey,
		Key:          strings.TrimSpace(fields.Key),
		RefreshToken: strings.TrimSpace(fields.RefreshToken),
		Issuer:       strings.TrimSpace(fields.Issuer),
		ClientID:     strings.TrimSpace(fields.ClientID),
		Email:        strings.TrimSpace(fields.Email),
		UserID:       strings.TrimSpace(fields.UserID),
		PrincipalID:  strings.TrimSpace(fields.PrincipalID),
		TeamID:       strings.TrimSpace(fields.TeamID),
	}
	if cred.Key == "" {
		return nil, fmt.Errorf("grok: credential %q carries no access token", storeKey)
	}
	if fields.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, fields.ExpiresAt); err == nil {
			cred.ExpiresAt = t
		} else if t, err := time.Parse(time.RFC3339, fields.ExpiresAt); err == nil {
			cred.ExpiresAt = t
		}
	}
	return cred, nil
}

// writeBack updates the three rotating fields in one entry and rewrites the
// store atomically at 0600. Every other field, known or not, is preserved.
func (d *authDoc) writeBack(storeKey string, cred *Credential) error {
	fields := map[string]json.RawMessage{}
	if raw, ok := d.entries[storeKey]; ok {
		// A malformed entry is replaced rather than fatal: the refresh
		// already produced a good credential.
		_ = json.Unmarshal(raw, &fields)
	}
	fields["key"] = mustRaw(cred.Key)
	fields["refresh_token"] = mustRaw(cred.RefreshToken)
	fields["expires_at"] = mustRaw(cred.ExpiresAt.UTC().Format(time.RFC3339Nano))
	if cred.Issuer != "" {
		fields["oidc_issuer"] = mustRaw(strings.TrimSuffix(cred.Issuer, "/"))
	}
	if cred.ClientID != "" {
		fields["oidc_client_id"] = mustRaw(cred.ClientID)
	}

	entry, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	d.entries[storeKey] = entry

	out, err := json.MarshalIndent(d.entries, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return writeAuthFile(d.path, out)
}

// mustRaw marshals a value that cannot fail (strings), for map assignment.
func mustRaw(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`""`)
	}
	return raw
}

// writeAuthFile replaces path atomically with a 0600 file in the same
// directory, so a crash never leaves a half-written credential store.
func writeAuthFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".grok-auth-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// session serializes credential load/refresh work for one auth file so
// concurrent requests share a single refresh.
type session struct{ mu sync.Mutex }

// credential loads the stored login and refreshes it when it is within
// leeway of expiry. The file is read on every call so a token the CLI
// refreshed itself is picked up without waiting for Hangar's cache.
func (c *Client) credential(ctx context.Context, authFile string, leeway time.Duration) (*Credential, error) {
	if strings.TrimSpace(authFile) == "" {
		authFile = c.authFile
	}
	if strings.TrimSpace(authFile) == "" {
		return nil, fmt.Errorf("grok: no auth file configured")
	}

	s := c.sess(authFile)
	s.mu.Lock()
	defer s.mu.Unlock()

	doc, err := readAuthDoc(authFile)
	if err != nil {
		return nil, fmt.Errorf("grok: load credentials: %w", err)
	}
	storeKey, raw, err := doc.selectEntry(c.authURL, c.clientID)
	if err != nil {
		return nil, err
	}
	cred, err := parseCredential(storeKey, raw)
	if err != nil {
		return nil, err
	}
	if cred.Issuer == "" {
		cred.Issuer = c.authURL
	}
	if cred.ClientID == "" {
		cred.ClientID = c.clientID
	}
	if !cred.expired(leeway) {
		return cred, nil
	}

	refreshed, err := c.refreshCredential(ctx, cred)
	if err != nil {
		return nil, err
	}
	// Persist failure is non-fatal: the refreshed token already works for
	// this request, and the next request retries the write. The CLI also
	// refreshes on its own, so a missed write cannot strand the account.
	_ = doc.writeBack(storeKey, refreshed)
	return refreshed, nil
}

// saveCredential writes a fresh login into the CLI store, creating the file
// when it does not exist yet.
func (c *Client) saveCredential(cred *Credential) error {
	return c.saveCredentialTo(c.authFile, cred)
}

func (c *Client) saveCredentialTo(path string, cred *Credential) error {
	if strings.TrimSpace(path) == "" {
		path = c.authFile
	}
	doc, err := readAuthDoc(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("grok: load auth file: %w", err)
		}
		doc = &authDoc{path: path, entries: map[string]json.RawMessage{}}
	}
	return doc.writeBack(cred.StoreKey, cred)
}

// loginResult describes a usable login to the caller that registers it.
func (c *Client) loginResult(cred *Credential, opts provider.LoginOptions) *provider.LoginResult {
	return c.loginResultAt(cred, c.authFile, opts)
}

func (c *Client) loginResultAt(cred *Credential, authFile string, opts provider.LoginOptions) *provider.LoginResult {
	id := accountID(cred.Email, cred.UserID)
	if opts.AccountID != "" {
		id = opts.AccountID
	}
	if strings.TrimSpace(authFile) == "" {
		authFile = c.authFile
	}
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = cred.Email
	}
	if label == "" {
		label = id
	}
	return &provider.LoginResult{
		Provider: ProviderName,
		ID:       id,
		Label:    label,
		AuthFile: authFile,
		Email:    cred.Email,
		PlanType: ProviderName,
	}
}

// accountID builds a stable filesystem-safe account id from the login
// identity: "grok-<email local part>" when an email is present.
func accountID(email, userID string) string {
	if email != "" {
		local := email
		if i := strings.Index(local, "@"); i > 0 {
			local = local[:i]
		}
		return ProviderName + "-" + sanitizeSlug(local)
	}
	if userID != "" {
		return ProviderName + "-" + sanitizeSlug(userID)
	}
	return ProviderName
}

// sanitizeSlug lowercases and keeps only filesystem-safe characters.
func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "account"
	}
	return out
}

// idClaims is the subset of the OIDC id_token Hangar reads for labelling.
// Signature verification is unnecessary: the token arrived from the token
// endpoint over TLS and these fields never gate access.
type idClaims struct {
	Email   string `json:"email"`
	Subject string `json:"sub"`
}

// parseIDToken pulls label claims out of an OIDC id_token.
func parseIDToken(token string) *idClaims {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil
		}
	}
	var claims idClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil
	}
	return &claims
}

// expandHome resolves a leading "~/" against the current user's home.
func expandHome(path string) string {
	if path == "" {
		return ""
	}
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
