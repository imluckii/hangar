package custom

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Auth is the persisted credential for one custom-provider account. The
// shape is the one every other key-based provider uses, so an operator can
// migrate a legacy tinygrad account by pointing the custom id "tinygrad" at
// its existing file: Type carries the provider id (or is empty on older
// files) and must match the id the client was built for.
type Auth struct {
	Type    string `json:"type"`
	APIKey  string `json:"api_key"`
	Label   string `json:"label"`
	Created string `json:"created"` // RFC3339, UTC
}

// authFileMode is the only permission a credential file may carry.
const authFileMode os.FileMode = 0o600

// NewAuth stamps a credential set for persisting under providerID.
func NewAuth(providerID, key, label string) *Auth {
	return &Auth{
		Type:    providerID,
		APIKey:  key,
		Label:   label,
		Created: time.Now().UTC().Format(time.RFC3339),
	}
}

// LoadAuth reads a persisted credential file. It is deliberately unaware of
// which provider owns the file: Client.LoadAuth applies the id check so the
// error can name both sides.
func LoadAuth(path string) (*Auth, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Auth
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("custom: parse auth file %s: %w", path, err)
	}
	if a.APIKey == "" {
		return nil, fmt.Errorf("custom: auth file %s carries no api_key", path)
	}
	return &a, nil
}

// SaveAuth atomically writes a credential file with 0600 permissions. It is
// the re-login/rotation path: an existing account file is replaced as a
// whole so a failed write never leaves a half-written key behind.
func SaveAuth(path string, a *Auth) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		// Best effort: after a successful rename the file is gone.
		_ = os.Remove(tmpName)
	}()
	if err := tmp.Chmod(authFileMode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDir(dir)
}

// StageAuth creates a brand-new credential file exclusively: the create
// fails with an error satisfying errors.Is(err, fs.ErrExist) when the path is
// already taken, so two concurrent creates cannot silently claim one account
// id. The file is synced to disk (and its directory too) before returning,
// which is the ordering the admin create flow needs before it commits the
// config revision that references it.
func StageAuth(path string, a *Auth) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, authFileMode)
	if err != nil {
		return err
	}
	// A failed write must not leave a half-written account file behind: the
	// create either lands complete and synced or not at all.
	fail := func(err error) error {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return syncDir(dir)
}

// DiscardAuth removes a credential file staged by StageAuth after a failed
// config edit. Callers must pass only the path they just staged: this never
// touches an existing account file.
func DiscardAuth(path string) error {
	err := os.Remove(path)
	if err != nil && os.IsNotExist(err) {
		return nil
	}
	return err
}

// syncDir flushes a directory entry so a freshly created file survives a
// crash before the config that references it is written.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// LoadAuth reads one account's credential and enforces that the stored type
// belongs to this provider. An empty type is accepted for files written by
// older tooling; so is the legacy "tinygrad" value when the client's own id
// is tinygrad (the compatibility migration keeps that identity).
func (c *Client) LoadAuth(path string) (*Auth, error) {
	a, err := LoadAuth(path)
	if err != nil {
		return nil, err
	}
	if a.Type != "" && a.Type != c.id {
		return nil, fmt.Errorf("custom: auth file %s belongs to provider %q, not %q", path, a.Type, c.id)
	}
	return a, nil
}

// AuthPath returns the credential file a new account with label would use.
// The first account of a provider owns dataDir/<id>.json, which is exactly
// where a migrated legacy tinygrad file already lives.
func (c *Client) AuthPath(label string) string {
	return filepath.Join(c.dataDir, c.accountID(label)+".json")
}

// accountID builds the stable account id / auth-file stem for a label. A
// label equal to the provider id or its display label is the provider's
// primary account and keeps the bare id.
func (c *Client) accountID(label string) string {
	label = strings.TrimSpace(label)
	if label == "" || label == c.id || label == c.settings.Label {
		return c.id
	}
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, label)
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "account"
	}
	return c.id + "-" + slug
}
