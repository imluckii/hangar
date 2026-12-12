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
	// Never pin an auth failure in the 3-minute catalog cache: an out-of-process
	// `hangar login grok` or CLI refresh must take effect on the next call.
	if err != nil && provider.AuthFailure(err) {
		delete(c.catalogs, key)
		return nil, err
	}
	c.catalogs[key] = catalogCache{catalog: cat, at: time.Now(), err: err}
	return cat, err
}

// fetchCatalog lists models with the account's bearer token, retaining
// every native field and the upstream ordering.
func (c *Client) fetchCatalog(ctx context.Context, authFile string) (*catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()

	out, err := c.ListModels(ctx, provider.Account{AuthFile: authFile}, "", nil)
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	body, err := io.ReadAll(io.LimitReader(out.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	models, err := provider.CatalogModels(body, "data", "id")
	if err != nil {
		return nil, err
	}
	cat := &catalog{models: models, ids: make(map[string]bool, len(models))}
	for _, m := range models {
		cat.ids[m.ID] = true
	}
	return cat, nil
}

func (c *Client) ListModels(ctx context.Context, acct provider.Account, query string, header http.Header) (*provider.Response, error) {
	cred, err := c.credential(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return nil, err
	}
	endpoint := c.baseURL + modelsPath
	if query != "" {
		endpoint += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	provider.CopyRequestHeaders(req.Header, header)
	req.Header.Set("Authorization", "Bearer "+cred.Key)
	if req.Header.Get(clientVersionHeader) == "" {
		req.Header.Set(clientVersionHeader, c.clientVersion)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	return provider.HTTPResponse(resp)
}

func (c *Client) ModelUnavailable(ctx context.Context, acct provider.Account, model string) error {
	cred, err := c.credential(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return err
	}
	message := fmt.Sprintf("The model %s does not exist or your team %s does not have access to it. If you believe this is a mistake, please contact support and quote your team ID and the model name.", model, cred.TeamID)
	body, _ := json.Marshal(struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}{"not-found", message})
	return &provider.StatusError{Code: 404, Body: string(body), Headers: http.Header{"Content-Type": {"application/json"}}}
}
