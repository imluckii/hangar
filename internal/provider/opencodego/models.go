package opencodego

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

const catalogTTL = 3 * time.Minute
const catalogFetchTimeout = 5 * time.Second

type catalog struct {
	models []provider.Model
	ids    map[string]bool
}

func (c *Client) catalogSnapshot(ctx context.Context) (*catalog, error) {
	cat, err := c.cachedCatalog(ctx, false)
	if cat != nil {
		return cat, nil
	}
	return nil, err
}

// Retain the last good native snapshot alongside the error from a failed refresh.
func (c *Client) cachedCatalog(ctx context.Context, zen bool) (*catalog, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cat, at, lastErr := &c.cat, &c.catAt, &c.catErr
	base := c.baseURL
	if zen {
		cat, at, lastErr, base = &c.zenCat, &c.zenAt, &c.zenErr, c.zenBaseURL
	}
	if !at.IsZero() && time.Since(*at) < catalogTTL {
		return *cat, *lastErr
	}
	fresh, err := c.fetchCatalogURL(ctx, base, "", nil)
	if err == nil {
		*cat = fresh
	}
	*at, *lastErr = time.Now(), err
	return *cat, err
}

func (c *Client) fetchCatalog(ctx context.Context) (*catalog, error) {
	return c.fetchCatalogURL(ctx, c.baseURL, "", nil)
}

func (c *Client) modelList(ctx context.Context, base, query string, header http.Header) (*provider.Response, error) {
	endpoint := base + modelsPath
	if query != "" {
		endpoint += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	provider.CopyRequestHeaders(req.Header, header)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	return provider.HTTPResponse(resp)
}

func (c *Client) fetchCatalogURL(ctx context.Context, base, query string, header http.Header) (*catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()
	out, err := c.modelList(ctx, base, query, header)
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

func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	models, _, err := c.ModelsWithFreshness(ctx, acct)
	return models, err
}

// ModelsWithFreshness reports when Models is serving a last-good snapshot
// after a refresh failed. Catalog consumers can still use the fallback.
func (c *Client) ModelsWithFreshness(ctx context.Context, _ provider.Account) ([]provider.Model, bool, error) {
	cat, err := c.cachedCatalog(ctx, false)
	if cat == nil {
		return nil, false, err
	}
	fresh := err == nil
	out := append([]provider.Model(nil), cat.models...)
	if len(c.zenIDs) > 0 {
		zen, err := c.cachedCatalog(ctx, true)
		if zen == nil {
			return nil, false, err
		}
		fresh = fresh && err == nil
		for _, m := range zen.models {
			if c.zenIDs[m.ID] && !cat.ids[m.ID] {
				out = append(out, m)
			}
		}
	}
	return out, fresh, nil
}

// ListModels retains the Go envelope and appends only configured, native Zen
// entries in their vendor order. The two gateways are an explicit composition.
func (c *Client) ListModels(ctx context.Context, _ provider.Account, query string, header http.Header) (*provider.Response, error) {
	out, err := c.modelList(ctx, c.baseURL, query, header)
	if err != nil || out.StatusCode != http.StatusOK || len(c.zenIDs) == 0 {
		return out, err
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
	ids := make(map[string]bool, len(models))
	for _, m := range models {
		ids[m.ID] = true
	}
	original := body
	zen, err := c.fetchCatalogURL(ctx, c.zenBaseURL, query, header)
	if err != nil {
		return nil, err
	}
	body, err = provider.EditModelList(body, "data", func(entries []json.RawMessage) []json.RawMessage {
		for _, m := range zen.models {
			if c.zenIDs[m.ID] && !ids[m.ID] {
				entries = append(entries, m.Raw)
			}
		}
		return entries
	})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(original, body) {
		out.Header.Del("Etag")
	}
	out.Body = io.NopCloser(bytes.NewReader(body))
	return out, nil
}

func (c *Client) ServesModel(ctx context.Context, model string) (bool, error) {
	models, err := c.Models(ctx, provider.Account{})
	if err != nil {
		return false, err
	}
	for _, m := range models {
		if m.ID == model {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) ModelUnavailable(_ context.Context, _ provider.Account, _ string) error {
	return &provider.StatusError{Code: 400, Body: `{"error":{"type":"server_error","message":"Upstream request failed: Model is unavailable."}}`, Headers: http.Header{"Content-Type": {"application/json"}}}
}
