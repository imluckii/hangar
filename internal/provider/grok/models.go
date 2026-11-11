package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// catalogTTL bounds how long one live /models listing serves before the next
// request refreshes it. The proxy rotates models rarely; a few minutes keeps
// routing fresh without a request per call.
const catalogTTL = 3 * time.Minute

// catalogFetchTimeout caps one /models fetch; routing must never hang on it.
const catalogFetchTimeout = 5 * time.Second

// seedModelIDs is the fallback catalog, observed live 2026-11-11 from the
// CLI proxy. Used verbatim whenever the live listing cannot be fetched, so
// the picker and ownership routing keep working through proxy blips.
var seedModelIDs = []string{
	"grok-4.5",
	"grok-4.6",
	"grok-4.7",
	"grok-4.7-build-fast",
}

// catalog is one snapshot of the proxy model list.
type catalog struct {
	models []provider.Model
	ids    map[string]bool
}

// seedCatalog builds the fallback snapshot.
func seedCatalog() *catalog {
	c := &catalog{ids: make(map[string]bool, len(seedModelIDs))}
	for _, id := range seedModelIDs {
		c.ids[id] = true
		raw, _ := json.Marshal(map[string]any{"id": id, "object": "model"})
		c.models = append(c.models, provider.Model{ID: id, Raw: raw})
	}
	return c
}

// Models implements provider.Provider. A fetch failure serves the seed list
// instead so the model picker never goes blank; the error is swallowed here
// deliberately, matching the other providers.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	cat, _ := c.catalogSnapshot(ctx, acct.AuthFile)
	return cat.models, nil
}

// ServesModel reports whether the proxy catalog lists a model id. Routing
// callers treat any fetch error as "not owned", so a proxy blip keeps the
// previous provider choice instead of re-scoping traffic. The configured
// auth file backs the check: the catalog is the same for every account on
// the subscription.
func (c *Client) ServesModel(ctx context.Context, model string) (bool, error) {
	if model == "" {
		return false, nil
	}
	cat, err := c.catalogSnapshot(ctx, c.authFile)
	return cat.ids[model], err
}

// catalogSnapshot returns the current catalog, refreshing when stale.
func (c *Client) catalogSnapshot(ctx context.Context, authFile string) (*catalog, error) {
	c.catMu.Lock()
	defer c.catMu.Unlock()
	if c.cat != nil && time.Since(c.catAt) < catalogTTL {
		return c.cat, c.catErr
	}
	cat, err := c.fetchCatalog(ctx, authFile)
	c.cat, c.catAt, c.catErr = cat, time.Now(), err
	return cat, err
}

// fetchCatalog lists models from the CLI proxy with the account's bearer
// token. On any failure the seed snapshot comes back paired with the error.
func (c *Client) fetchCatalog(ctx context.Context, authFile string) (*catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()

	cred, err := c.credential(ctx, authFile, accessLeeway)
	if err != nil {
		return seedCatalog(), err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return seedCatalog(), err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred.Key)
	req.Header.Set(clientVersionHeader, c.clientVersion)

	body, status, err := c.doRaw(req)
	if err != nil {
		return seedCatalog(), fmt.Errorf("grok: models: %w", err)
	}
	if status != http.StatusOK {
		return seedCatalog(), &provider.StatusError{Code: status, Body: string(body)}
	}

	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return seedCatalog(), fmt.Errorf("grok: models response: %w", err)
	}
	cat := &catalog{ids: make(map[string]bool, len(payload.Data))}
	for _, raw := range payload.Data {
		var m struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
			continue
		}
		cat.ids[m.ID] = true
		cat.models = append(cat.models, provider.Model{ID: m.ID, Raw: raw})
	}
	if len(cat.models) == 0 {
		// A parseable but empty listing is not a catalog; keep the seed.
		return seedCatalog(), fmt.Errorf("grok: models listing carried no entries")
	}
	return cat, nil
}
