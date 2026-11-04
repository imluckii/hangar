package opencodego

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// catalogTTL bounds how long one live /models listing serves before the
// next request refreshes it. The gateway rotates its catalog often, so
// listings and routing checks re-fetch every few minutes per process.
const catalogTTL = 3 * time.Minute

// catalogFetchTimeout caps one /models fetch; the endpoint is public and
// fast, and routing must never hang on it.
const catalogFetchTimeout = 5 * time.Second

// seedModelIDs is the fallback catalog, observed live 2026-11-04 from the
// Go-plan endpoint (zen/go/v1/models). Used verbatim whenever the live
// listing cannot be fetched, so the picker (and ownership-based routing)
// keep working through gateway blips.
var seedModelIDs = []string{
	"beam-free",
	"claude-haiku-5-5",
	"deepseek-v4-pro",
	"deepseek-v4.1-flash",
	"gemini-4-argon",
	"glm-5.2",
	"glm-5.3",
	"glm-5.3-flash",
	"gpt-5.6-luna",
	"gpt-6-luna",
	"grok-4.7",
	"hy3",
	"hy4-preview",
	"iceman-contributor-free",
	"kimi-k2.7-code",
	"kimi-k3",
	"kimi-k3.1-pro",
	"longcat-2.0",
	"mimo-v2.6-flash",
	"mimo-v2.6-pro",
	"minimax-m3",
	"minimax-m3.1-flash",
	"muse-spark-1.2-contributor",
	"muse-spark-1.3-contributor",
	"qwen3.7-plus",
	"qwen3.8-flash",
	"qwen3.8-max",
	"step-5-preview",
}

// catalog is one snapshot of the gateway model list: the live listing
// while fresh, else the seed (with the fetch error preserved).
type catalog struct {
	models []provider.Model
	ids    map[string]bool
	fresh  bool // true when models came from a live listing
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

// catalogSnapshot returns the current catalog, refreshing when stale.
// The returned error is the last live-fetch failure: callers that only
// need a best-effort listing ignore it; callers that route on ownership
// (ServesModel) treat it as "not owned".
func (c *Client) catalogSnapshot(ctx context.Context) (*catalog, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cat != nil && time.Since(c.catAt) < catalogTTL {
		return c.cat, c.catErr
	}
	cat, err := c.fetchCatalog(ctx)
	c.cat, c.catAt, c.catErr = cat, time.Now(), err
	return cat, err
}

// fetchCatalog lists models from the gateway. The endpoint is public, so
// no credential is attached. On any failure the seed snapshot comes back
// paired with the error.
func (c *Client) fetchCatalog(ctx context.Context) (*catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return seedCatalog(), err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return seedCatalog(), fmt.Errorf("opencode-go: models: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return seedCatalog(), fmt.Errorf("opencode-go: models: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return seedCatalog(), &provider.StatusError{Code: resp.StatusCode, Body: string(body)}
	}

	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return seedCatalog(), fmt.Errorf("opencode-go: models response: %w", err)
	}
	cat := &catalog{ids: make(map[string]bool, len(payload.Data)), fresh: true}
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
		return seedCatalog(), fmt.Errorf("opencode-go: models listing carried no entries")
	}
	return cat, nil
}
