package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// yamlNode keeps the yaml.v3 import in one place while letting Duration
// implement yaml.Unmarshaler against the concrete node type.
type yamlNode = yaml.Node

// Load reads path, applies defaults and validates. A missing file returns
// os.ErrNotExist unwrapped so callers can decide to bootstrap a default
// config. Any other problem returns a descriptive error.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// LoadOrDefault loads path; if it does not exist it returns defaults without
// writing. Used by `hangar serve` so a fresh box boots straight into the
// first-run state.
func LoadOrDefault(path string) (*Config, error) {
	cfg, err := Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	return cfg, err
}

// MaskedValue is the placeholder the panel's raw config editor sees in place
// of stored credentials (gateway secret, password hash, consumer key hashes).
// Saving the placeholder back restores the value already on disk; the browser
// never receives the real secret or hash.
const MaskedValue = "__HANGAR_MASKED__"

// Parse decodes YAML bytes, applies defaults and validates.
func Parse(raw []byte) (*Config, error) {
	cfg, err := decode(raw)
	if err != nil {
		return nil, err
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

// ParseEditable parses the raw editor's YAML. Credential fields still carrying
// MaskedValue are restored from current before validation, so a panel round
// trip never erases the gateway secret or a key hash. An invalid document is
// rejected here, before anything reaches the disk.
func ParseEditable(raw []byte, current *Config) (*Config, error) {
	cfg, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if current != nil {
		if err := restoreMasked(cfg, current); err != nil {
			return nil, fmt.Errorf("invalid config: %w", err)
		}
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

// decode reads exactly one YAML document with known fields enforced.
func decode(raw []byte) (*Config, error) {
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true) // typo protection: the file is the truth, so it must be exact
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode yaml: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("decode yaml: expected one document")
	}
	// api_keys[].last_used is parse-only. The tagged field keeps the strict
	// decoder accepting the line (and refusing a typo next to it) in an
	// older config.yaml; the stamp itself is the key store's state, so it
	// is dropped here and never reaches a snapshot, a diff or a revision.
	for i := range cfg.APIKeys {
		cfg.APIKeys[i].LastUsed = time.Time{}
	}
	return &cfg, nil
}

// MaskedCopy returns a deep copy with every stored credential replaced by
// MaskedValue, ready for Marshal and the panel's editor.
func MaskedCopy(cfg *Config) *Config {
	out := cfg.Clone()
	if out.Admin.PasswordHash != "" {
		out.Admin.PasswordHash = MaskedValue
	}
	if out.Admin.GatewaySecret != "" {
		out.Admin.GatewaySecret = MaskedValue
	}
	for i := range out.APIKeys {
		if out.APIKeys[i].KeyHash != "" {
			out.APIKeys[i].KeyHash = MaskedValue
		}
	}
	return out
}

// restoreMasked swaps placeholders back for the stored credentials. Key hashes
// are matched by key name: a placeholder on a brand-new key cannot be resolved
// and is rejected instead of writing a bogus hash.
func restoreMasked(draft, current *Config) error {
	if draft.Admin.PasswordHash == MaskedValue {
		draft.Admin.PasswordHash = current.Admin.PasswordHash
	}
	if draft.Admin.GatewaySecret == MaskedValue {
		draft.Admin.GatewaySecret = current.Admin.GatewaySecret
	}
	byName := make(map[string]string, len(current.APIKeys))
	for _, k := range current.APIKeys {
		byName[k.Name] = k.KeyHash
	}
	for i := range draft.APIKeys {
		if draft.APIKeys[i].KeyHash != MaskedValue {
			continue
		}
		hash, ok := byName[draft.APIKeys[i].Name]
		if !ok {
			return fmt.Errorf("api_keys[%d].key_hash: masked value for %q has no stored key to restore; mint keys through the panel instead",
				i, draft.APIKeys[i].Name)
		}
		draft.APIKeys[i].KeyHash = hash
	}
	return nil
}

// Marshal renders cfg as YAML exactly as config.yaml stores it.
func Marshal(cfg *Config) ([]byte, error) {
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	return buf.Bytes(), nil
}

// Save validates cfg, keeps the previous file as path+".bak" and atomically
// writes the new YAML: marshal, write to a temp file in the same directory,
// fsync, rename over path. Rename guarantees readers (and the watcher) never
// observe a half-written file. Refusing invalid configs here is the last line
// of defence: a bad file would crash-loop the service on its next start.
func Save(path string, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config: Save called with nil config")
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("config: refusing to save invalid config: %w", err)
	}
	data, err := Marshal(cfg)
	if err != nil {
		return err
	}
	if err := backupPrevious(path); err != nil {
		return err
	}
	return writeAtomic(path, data, 0o600)
}

// backupPrevious copies the current file to path+".bak" so a save always has
// one rollback point. A missing file (first save) has nothing to back up.
func backupPrevious(path string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: read previous file for backup: %w", err)
	}
	if err := writeAtomic(path+".bak", raw, 0o600); err != nil {
		return fmt.Errorf("config: write backup: %w", err)
	}
	return nil
}

// yamlMarshal serializes cfg for equality checks.
func yamlMarshal(cfg *Config) ([]byte, error) {
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	if err := encoder.Encode(cfg); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeAtomic writes data to path via temp-file + rename.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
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
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = "" // renamed; nothing to clean up
	return nil
}
