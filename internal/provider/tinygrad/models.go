package tinygrad

import (
	"context"
	"path/filepath"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// catalogTTL bounds how long one live /models listing serves before the
// next request refreshes it. No model IDs are synthesized locally.
const catalogTTL = 3 * time.Minute

// catalogFetchTimeout caps one /models fetch; routing must never hang on it.
const catalogFetchTimeout = 5 * time.Second

type tinygradCatalog struct {
	ids map[string]bool
}

type tinygradCatalogCache struct {
	catalog *tinygradCatalog
	at      time.Time
}

// ServesModel reports whether the gateway's native catalog lists the model.
// It uses the same snapshot as Models, so routing stays stable through
// transient upstream outages: the last successful listing keeps answering.
func (c *Client) ServesModel(ctx context.Context, acct provider.Account, model string) (bool, error) {
	if model == "" {
		return false, nil
	}
	cat, err := c.catalogSnapshot(ctx, acct)
	if err != nil {
		return false, err
	}
	return cat.ids[model], nil
}

// catalogSnapshot caches by auth file so one account cannot contribute
// another account's catalog. Failed refreshes retain the last good listing.
func (c *Client) catalogSnapshot(ctx context.Context, acct provider.Account) (*tinygradCatalog, error) {
	key, err := filepath.Abs(acct.AuthFile)
	if err != nil {
		return nil, err
	}
	c.catMu.Lock()
	defer c.catMu.Unlock()
	if cached, ok := c.catalogs[key]; ok && !cached.at.IsZero() && time.Since(cached.at) < catalogTTL {
		return cached.catalog, nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()
	models, err := c.Catalog(fetchCtx, acct)
	if err != nil {
		if cached, ok := c.catalogs[key]; ok && cached.catalog != nil {
			return cached.catalog, nil
		}
		return nil, err
	}
	cat := &tinygradCatalog{ids: make(map[string]bool, len(models))}
	for _, m := range models {
		cat.ids[m.ID] = true
	}
	c.catalogs[key] = tinygradCatalogCache{catalog: cat, at: time.Now()}
	return cat, nil
}
