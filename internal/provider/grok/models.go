package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// catalogTTL bounds how long one live /models listing serves before the next
// request refreshes it. No model IDs or metadata are synthesized locally.
const catalogTTL = 3 * time.Minute

// catalogFetchTimeout caps one /models fetch; routing must never hang on it.
const catalogFetchTimeout = 5 * time.Second

// catalog is one snapshot of the proxy model list in native order.
type catalog struct {
	models []provider.Model
	ids    map[string]bool
}

type catalogCache struct {
	catalog *catalog
	at      time.Time
	err     error
}

// Models serves the live catalog, or the last successful native snapshot
// during an outage. A cold fetch failure is an error, never a made-up list.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	cat, err := c.catalogSnapshot(ctx, acct.AuthFile)
	if err != nil {
		return nil, err
	}
	return cat.models, nil
}

// ServesModel uses the same native snapshot as Models. Keeping the last
// successful catalog also keeps routing stable through transient outages.
func (c *Client) ServesModel(ctx context.Context, model string) (bool, error) {
	if model == "" {
		return false, nil
	}
	cat, err := c.catalogSnapshot(ctx, c.authFile)
	if err != nil {
		return false, err
	}
	return cat.ids[model], nil
}

// catalogSnapshot caches by auth file so one account cannot contribute
// another account's catalog. Failed refreshes retain native metadata.
func (c *Client) catalogSnapshot(ctx context.Context, authFile string) (*catalog, error) {
	if authFile == "" {
		authFile = c.authFile
	}
	key, err := filepath.Abs(authFile)
	if err != nil {
		return nil, err
	}
	c.catMu.Lock()
	defer c.catMu.Unlock()
	cached := c.catalogs[key]
	if !cached.at.IsZero() && time.Since(cached.at) < catalogTTL {
		return cached.catalog, cached.err
	}
	cat, err := c.fetchCatalog(ctx, authFile)
	if err != nil && cached.catalog != nil {
		cat, err = cached.catalog, nil
	}
	c.catalogs[key] = catalogCache{catalog: cat, at: time.Now(), err: err}
	return cat, err
}

// fetchCatalog lists models with the account's bearer token, retaining
// every native field and the upstream ordering.
func (c *Client) fetchCatalog(ctx context.Context, authFile string) (*catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()

	cred, err := c.credential(ctx, authFile, accessLeeway)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred.Key)
	req.Header.Set(clientVersionHeader, c.clientVersion)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("grok: models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(body), Headers: resp.Header}
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("grok: models response: %w", err)
	}
	cat := &catalog{ids: make(map[string]bool, len(payload.Data))}
	for _, raw := range payload.Data {
		var m struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
			return nil, fmt.Errorf("grok: invalid model entry")
		}
		cat.ids[m.ID] = true
		cat.models = append(cat.models, provider.Model{ID: m.ID, Raw: raw})
	}
	if len(cat.models) == 0 {
		return nil, fmt.Errorf("grok: models listing carried no entries")
	}
	return cat, nil
}
