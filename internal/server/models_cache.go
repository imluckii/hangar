package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// The provider model catalogs cache.
//
// Models() is a live upstream call, and serving it uncached has two failure
// modes the panel's pickers keep hitting. Refresh is slow: one picker
// refresh fans out to every provider on 5s timeouts. And an upstream that
// answers empty empties the client's picker: the codex backend gates its
// catalog by client_version and returns [] for a version it does not
// recognise, whereupon codex CLI falls back to its built-in model list —
// where nothing Hangar hides is hidden. So listings are cached briefly for
// freshness and kept indefinitely as last-good; a failed or empty upstream
// read serves the last-good catalog instead of nothing. Visibility is
// applied per request from the current config, so hiding a model takes
// effect immediately even against a cached list.
//
// Last-good survives a restart: every fresh listing is written to
// <data_dir>/catalogs/<provider>.json (raw catalog entries only, never a
// credential) and read back at boot as stale, so the first read after a
// restart already has something to serve when the upstream is down.
const modelsCatalogTTL = 90 * time.Second

// catalogsDir is the data-directory subdirectory holding one snapshot per
// provider, named <provider>.json.
const catalogsDir = "catalogs"

type catalogEntry struct {
	models []provider.Model
	// fetched is when the catalog was last read live (also for a snapshot
	// read back from disk); persisted marks such a snapshot, which is
	// stale until the first live read replaces it whatever its age.
	fetched   time.Time
	persisted bool
}

type modelsCatalogCache struct {
	mu     sync.Mutex
	byProv map[string]catalogEntry

	// dir persists each fresh listing; empty keeps the cache in memory only.
	dir    string
	logger *slog.Logger

	// persistMu serializes snapshot writes so an older listing that waited
	// behind a newer one never lands on top of it.
	persistMu sync.Mutex
}

// catalogSnapshot is the on-disk shape of one provider's last-good catalog.
type catalogSnapshot struct {
	Provider  string                 `json:"provider"`
	FetchedAt time.Time              `json:"fetched_at"`
	Models    []catalogSnapshotModel `json:"models"`
}

type catalogSnapshotModel struct {
	ID  string          `json:"id"`
	Raw json.RawMessage `json:"raw,omitempty"`
}

// enablePersistence points the cache at <data_dir>/catalogs, loads every
// snapshot found there as that provider's stale last-good listing, and
// returns those listings so a provider can adopt its own. A nil logger or
// an empty dataDir disables persistence.
func (c *modelsCatalogCache) enablePersistence(dataDir string, logger *slog.Logger) map[string][]provider.Model {
	if dataDir == "" || logger == nil {
		return nil
	}
	c.mu.Lock()
	c.dir = filepath.Join(dataDir, catalogsDir)
	c.logger = logger
	c.mu.Unlock()
	return c.load()
}

// get returns the provider's listing while it is fresh.
func (c *modelsCatalogCache) get(name string, now time.Time) ([]provider.Model, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byProv[name]
	if !ok || e.persisted || now.Sub(e.fetched) > modelsCatalogTTL {
		return nil, false
	}
	return e.models, true
}

// fetchedAt is when the provider's catalog was last read live, zero when
// it never was. It survives a restart through the persisted snapshot.
func (c *modelsCatalogCache) fetchedAt(name string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byProv[name].fetched
}

// put stores a non-empty listing and reports whether it added or removed a
// model ID relative to the previous one. Either change is news for the
// relay sync: an addition grows a block, a removal lets it shrink. Empty
// listings leave the last-good catalog in place.
func (c *modelsCatalogCache) put(name string, models []provider.Model, now time.Time) (added, removed bool) {
	if len(models) == 0 {
		return false, false
	}
	c.mu.Lock()
	if c.byProv == nil {
		c.byProv = make(map[string]catalogEntry)
	}
	previous := c.byProv[name].models
	c.byProv[name] = catalogEntry{models: models, fetched: now}
	ids := make(map[string]bool, len(models))
	for _, m := range models {
		ids[m.ID] = true
	}
	seen := make(map[string]bool, len(previous))
	for _, m := range previous {
		seen[m.ID] = true
		if !ids[m.ID] {
			removed = true
		}
	}
	for _, m := range models {
		if !seen[m.ID] {
			added = true
		}
	}
	dir := c.dir
	c.mu.Unlock()
	if dir != "" {
		c.persist(name, models, now)
	}
	return added, removed
}

// lastGood returns the provider's most recent non-empty catalog, if any.
func (c *modelsCatalogCache) lastGood(name string) []provider.Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byProv[name].models
}

// load reads every snapshot under the catalogs dir as a stale last-good
// listing and returns them by provider. An unreadable file is logged and
// skipped; the next successful read of that provider's catalog rewrites it.
func (c *modelsCatalogCache) load() map[string][]provider.Model {
	c.mu.Lock()
	dir, logger := c.dir, c.logger
	c.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logger.Warn("model catalog snapshots not read", "dir", dir, "error", err)
		}
		return nil
	}
	loaded := map[string][]provider.Model{}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || entry.IsDir() || name == "" || filepath.Base(entry.Name()) != entry.Name() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			logger.Warn("model catalog snapshot not read", "provider", name, "error", err)
			continue
		}
		var snap catalogSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil || len(snap.Models) == 0 || (snap.Provider != "" && snap.Provider != name) {
			logger.Warn("model catalog snapshot unreadable", "provider", name)
			continue
		}
		models := make([]provider.Model, 0, len(snap.Models))
		for _, m := range snap.Models {
			if m.ID == "" || string(m.Raw) == "null" {
				continue
			}
			models = append(models, provider.Model{ID: m.ID, Raw: m.Raw})
		}
		if len(models) == 0 {
			continue
		}
		if c.byProv == nil {
			c.byProv = make(map[string]catalogEntry)
		}
		c.byProv[name] = catalogEntry{models: models, fetched: snap.FetchedAt, persisted: true}
		loaded[name] = models
	}
	return loaded
}

// persist writes one provider's listing to its snapshot atomically: a
// 0600 temporary file in the catalogs dir renamed over the target, so a
// reader never sees a half-written catalog and the file never holds
// anything but raw catalog entries.
func (c *modelsCatalogCache) persist(name string, models []provider.Model, fetched time.Time) {
	path := filepath.Join(c.dir, name+".json")
	if filepath.Base(path) != name+".json" {
		return // not a provider id this cache can name on disk
	}
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	// A newer listing may have landed while this write waited behind another.
	c.mu.Lock()
	current, logger := c.byProv[name], c.logger
	c.mu.Unlock()
	if len(current.models) != len(models) || &current.models[0] != &models[0] {
		return
	}
	snap := catalogSnapshot{Provider: name, FetchedAt: fetched.UTC(), Models: make([]catalogSnapshotModel, len(models))}
	for i, m := range models {
		snap.Models[i] = catalogSnapshotModel{ID: m.ID, Raw: m.Raw}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		logger.Warn("model catalog snapshot not written", "provider", name, "error", err)
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		logger.Warn("model catalog snapshot not written", "provider", name, "error", err)
		return
	}
	tmp, err := os.CreateTemp(c.dir, "."+name+".json-*")
	if err != nil {
		logger.Warn("model catalog snapshot not written", "provider", name, "error", err)
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err == nil {
		err = tmp.Chmod(0o600)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		logger.Warn("model catalog snapshot not written", "provider", name, "error", err)
	}
}

// codexCatalog returns the codex listing through the shared cache: fresh
// within the TTL, last-good (stale) when the upstream read fails or comes
// back empty (the codex backend gates its catalog by client_version).
func (s *Server) codexCatalog(ctx context.Context, keyScope []string) (models []provider.Model, stale bool, err error) {
	for _, l := range s.fetchProviderModels(ctx, keyScope) {
		if l.provider != "codex" {
			continue
		}
		if l.err != nil && len(l.models) == 0 {
			return nil, false, l.err
		}
		return l.models, l.stale, nil
	}
	return nil, false, pool.ErrNoAccounts
}
