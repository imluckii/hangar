package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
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

// KeyStore owns consumer-key state the yaml cannot hold efficiently: the
// sliding rate-limit windows and last-used bookkeeping. The key set itself
// lives in config.yaml; this store reads it live and writes back last_used
// periodically (atomic, debounced — never per request).
type KeyStore struct {
	mgr    *config.Manager
	logger *slog.Logger

	mu       sync.Mutex
	lastUsed map[string]time.Time // key name -> last accepted use
	windows  map[string][]time.Time
	dirty    bool
	now      func() time.Time
}

// NewKeyStore builds a key store over the live config.
func NewKeyStore(mgr *config.Manager, logger *slog.Logger) *KeyStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &KeyStore{
		mgr:      mgr,
		logger:   logger,
		lastUsed: make(map[string]time.Time),
		windows:  make(map[string][]time.Time),
		now:      time.Now,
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
	}
	return true
}

// FlushNow writes pending last_used timestamps back to config.yaml
// atomically. Run periodically (Run) or on demand (tests, shutdown).
func (ks *KeyStore) FlushNow() error {
	ks.mu.Lock()
	if !ks.dirty {
		ks.mu.Unlock()
		return nil
	}
	pending := make(map[string]time.Time, len(ks.lastUsed))
	for name, ts := range ks.lastUsed {
		pending[name] = ts
	}
	ks.mu.Unlock()

	_, err := ks.mgr.Edit(func(c *config.Config) {
		for i := range c.APIKeys {
			if ts, ok := pending[c.APIKeys[i].Name]; ok {
				c.APIKeys[i].LastUsed = ts.UTC()
			}
		}
	})
	if err != nil {
		return fmt.Errorf("auth: flush last_used: %w", err)
	}
	ks.mu.Lock()
	ks.dirty = false
	ks.mu.Unlock()
	return nil
}

// Run flushes last_used to config.yaml every interval until ctx is done.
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
			_ = ks.FlushNow()
			return
		case <-ticker.C:
			if err := ks.FlushNow(); err != nil {
				ks.logger.Warn("api key last_used flush failed", "error", err)
			}
		}
	}
}
