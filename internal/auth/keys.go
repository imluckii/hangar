package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

// keyPrefix marks Hangar consumer keys (cpa-style: prefix + random hex).
const keyPrefix = "sk-hangar-"

// keyEntropyBytes is the random body of a consumer key: 24 bytes -> 48 hex
// chars, 192 bits of entropy — far beyond brute reach for a hash-verified
// bearer token.
const keyEntropyBytes = 24

// KeyStateFile is the key store's state file under the data directory: each
// configured key's last accepted use. It is runtime state beside usage.db,
// never part of config.yaml.
const KeyStateFile = "key-state.json"

// keyState is the on-disk shape of KeyStateFile. Key names are not secrets
// (config.yaml and the panel show them); no hash or raw key is ever written.
type keyState struct {
	LastUsed map[string]time.Time `json:"last_used"`
}

// KeyStore owns the consumer-key state that is runtime, not configuration:
// the sliding rate-limit windows and each key's last accepted use. The key
// set itself lives in config.yaml and is read live from the config manager;
// last_used is recorded here and, when the store has a state file, flushed
// to it. It is never written back to the config, so a config write means a
// config change and config.yaml.bak stays the copy from before the last
// real edit.
type KeyStore struct {
	mgr    *config.Manager
	logger *slog.Logger
	// statePath is the KeyStateFile under the data directory when the
	// caller persists the stamps (serve does); empty keeps them in memory.
	statePath string

	mu       sync.Mutex
	lastUsed map[string]time.Time // key name -> last accepted use
	windows  map[string][]time.Time
	// dirty says a stamp changed since the last flush. gen counts those
	// changes so a flush never clears a use that landed while it wrote.
	dirty bool
	gen   uint64
	now   func() time.Time
}

// NewKeyStore builds a key store over the live config. Without a state file
// the last_used stamps live for the process only.
func NewKeyStore(mgr *config.Manager, logger *slog.Logger) *KeyStore {
	return newKeyStore(mgr, logger, "")
}

// NewKeyStoreWithState is NewKeyStore with the last_used stamps persisted to
// statePath: loaded at start, written by FlushNow. A missing file starts
// clean. An unreadable one is logged and starts clean too; the stamps are
// display state and never stop a boot.
func NewKeyStoreWithState(mgr *config.Manager, logger *slog.Logger, statePath string) *KeyStore {
	ks := newKeyStore(mgr, logger, statePath)
	ks.loadState()
	return ks
}

func newKeyStore(mgr *config.Manager, logger *slog.Logger, statePath string) *KeyStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &KeyStore{
		mgr:       mgr,
		logger:    logger,
		statePath: statePath,
		lastUsed:  make(map[string]time.Time),
		windows:   make(map[string][]time.Time),
		now:       time.Now,
	}
}

// Config returns the current config snapshot.
func (ks *KeyStore) Config() *config.Config { return ks.mgr.Current() }

// GenerateKey mints a new consumer key: "sk-hangar-" + 48 random hex chars.
// It returns (raw, hash): raw is shown to the user exactly once, only the
// hash goes into config.yaml.
func GenerateKey() (raw, hash string, err error) {
	buf := make([]byte, keyEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("auth: generate key: %w", err)
	}
	raw = keyPrefix + hex.EncodeToString(buf)
	return raw, HashKey(raw), nil
}

// HashKey returns the stored form of a raw key: lowercase sha256 hex.
func HashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// Authenticate resolves a presented bearer token to its key config. Hashes
// are compared in constant time; disabled keys never match.
func (ks *KeyStore) Authenticate(token string) (config.APIKey, bool) {
	if token == "" {
		return config.APIKey{}, false
	}
	h := HashKey(token)
	for _, k := range ks.mgr.Current().APIKeys {
		if k.Disabled {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(h), []byte(k.KeyHash)) == 1 {
			return k, true
		}
	}
	return config.APIKey{}, false
}

// Allow records a use of key and reports whether it is within its
// requests-per-minute limit (0 = unlimited). It also refreshes last_used.
func (ks *KeyStore) Allow(k config.APIKey) bool {
	now := ks.now()
	ks.mu.Lock()
	defer ks.mu.Unlock()

	if k.RPM > 0 {
		window := k.Name + "\x00rpm"
		kept := ks.windows[window][:0]
		for _, ts := range ks.windows[window] {
			if now.Sub(ts) < time.Minute {
				kept = append(kept, ts)
			}
		}
		if len(kept) >= k.RPM {
			ks.windows[window] = kept
			return false
		}
		kept = append(kept, now)
		ks.windows[window] = kept
	}
	if prev, ok := ks.lastUsed[k.Name]; !ok || now.After(prev) {
		ks.lastUsed[k.Name] = now
		ks.dirty = true
		ks.gen++
	}
	return true
}

// LastUsed reports when the key named name last passed Allow; zero when the
// store has no record of a use. Nil-safe: a server built without a key
// store reports every key as never used.
func (ks *KeyStore) LastUsed(name string) time.Time {
	if ks == nil {
		return time.Time{}
	}
	ks.mu.Lock()
	defer ks.mu.Unlock()
	return ks.lastUsed[name]
}

// Forget drops name's stamp: a key minted afresh under a used name must not
// inherit the old key's last use. The next flush removes it from the state
// file as well.
func (ks *KeyStore) Forget(name string) {
	if ks == nil {
		return
	}
	ks.mu.Lock()
	if _, ok := ks.lastUsed[name]; ok {
		delete(ks.lastUsed, name)
		ks.dirty = true
		ks.gen++
	}
	ks.mu.Unlock()
}

// FlushNow persists the last_used stamps to the state file when the store
// has one and a use landed since the last flush. It never touches the
// config: Run calls it on a cadence and at shutdown, tests call it
// directly. A store without a state file has nothing to persist.
func (ks *KeyStore) FlushNow() error {
	if ks.statePath == "" {
		return nil
	}
	ks.mu.Lock()
	live := ks.configuredKeyNames()
	// A stamp dies with its key: entries for keys the config no longer
	// holds leave the map here and the file with this write.
	pruned := false
	for name := range ks.lastUsed {
		if _, ok := live[name]; !ok {
			delete(ks.lastUsed, name)
			pruned = true
		}
	}
	if !ks.dirty && !pruned {
		ks.mu.Unlock()
		return nil
	}
	gen := ks.gen
	state := keyState{LastUsed: make(map[string]time.Time, len(ks.lastUsed))}
	for name, ts := range ks.lastUsed {
		state.LastUsed[name] = ts.UTC()
	}
	ks.mu.Unlock()

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("auth: flush last_used: %w", err)
	}
	if err := writeKeyState(ks.statePath, append(data, '\n')); err != nil {
		return fmt.Errorf("auth: flush last_used: %w", err)
	}
	ks.mu.Lock()
	if ks.gen == gen {
		ks.dirty = false
	}
	ks.mu.Unlock()
	return nil
}

// Run flushes last_used to the state file every interval until ctx is done.
// interval <= 0 defaults to 30s.
func (ks *KeyStore) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := ks.FlushNow(); err != nil {
				ks.logger.Warn("api key last_used flush failed", "error", err)
			}
			return
		case <-ticker.C:
			if err := ks.FlushNow(); err != nil {
				ks.logger.Warn("api key last_used flush failed", "error", err)
			}
		}
	}
}

// loadState seeds the stamps from the state file. Entries for keys the
// config no longer holds are dropped: they belonged to a deleted key.
func (ks *KeyStore) loadState() {
	raw, err := os.ReadFile(ks.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		ks.logger.Warn("api key state unreadable; last_used starts empty", "path", ks.statePath, "error", err)
		return
	}
	var state keyState
	if err := json.Unmarshal(raw, &state); err != nil {
		ks.logger.Warn("api key state unreadable; last_used starts empty", "path", ks.statePath, "error", err)
		return
	}
	live := ks.configuredKeyNames()
	ks.mu.Lock()
	defer ks.mu.Unlock()
	for name, ts := range state.LastUsed {
		if ts.IsZero() {
			continue
		}
		if _, ok := live[name]; !ok {
			continue
		}
		ks.lastUsed[name] = ts.UTC()
	}
}

// configuredKeyNames is the live config's key set. The caller holds ks.mu or
// runs before the store is shared; the config manager has its own lock.
func (ks *KeyStore) configuredKeyNames() map[string]struct{} {
	keys := ks.mgr.Current().APIKeys
	out := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		out[k.Name] = struct{}{}
	}
	return out
}

// writeKeyState writes the state file atomically (temp file, fsync, rename):
// a reader never sees a half-written document, and a crash leaves the
// previous one or none, never a torn one.
func writeKeyState(path string, data []byte) error {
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
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = "" // renamed; nothing to clean up
	return nil
}
