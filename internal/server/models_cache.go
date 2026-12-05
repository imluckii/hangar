package server

import (
	"context"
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
const modelsCatalogTTL = 90 * time.Second

type catalogEntry struct {
	models  []provider.Model
	fetched time.Time
}

type modelsCatalogCache struct {
	mu     sync.Mutex
	byProv map[string]catalogEntry
}

// get returns the provider's listing while it is fresh.
func (c *modelsCatalogCache) get(name string, now time.Time) ([]provider.Model, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byProv[name]
	if !ok || now.Sub(e.fetched) > modelsCatalogTTL {
		return nil, false
	}
	return e.models, true
}

// put stores a non-empty listing and reports whether it added a model ID.
// Empty listings leave the last-good catalog in place.
func (c *modelsCatalogCache) put(name string, models []provider.Model, now time.Time) bool {
	if len(models) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byProv == nil {
		c.byProv = make(map[string]catalogEntry)
	}
	previous := c.byProv[name].models
	c.byProv[name] = catalogEntry{models: models, fetched: now}
	ids := make(map[string]bool, len(previous))
	for _, m := range previous {
		ids[m.ID] = true
	}
	for _, m := range models {
		if !ids[m.ID] {
			return true
		}
	}
	return false
}

// lastGood returns the provider's most recent non-empty catalog, if any.
func (c *modelsCatalogCache) lastGood(name string) []provider.Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byProv[name].models
}

// codexCatalog returns the codex listing through the shared cache: fresh
// within the TTL, last-good when the upstream read fails or comes back
// empty (the codex backend gates its catalog by client_version).
func (s *Server) codexCatalog(ctx context.Context, keyScope []string) ([]provider.Model, error) {
	listings := s.fetchProviderModels(ctx, keyScope)
	for _, l := range listings {
		if l.provider == "codex" {
			if l.err != nil && len(l.models) == 0 {
				return nil, l.err
			}
			return l.models, nil
		}
	}
	return nil, pool.ErrNoAccounts
}
