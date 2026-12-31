package custom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

const (
	// defaultCatalogTTL bounds how long one live /models listing serves
	// before the next request refreshes it.
	defaultCatalogTTL = 3 * time.Minute
	// defaultCatalogTimeout caps one /models probe so routing never hangs
	// on an unresponsive gateway.
	defaultCatalogTimeout = 5 * time.Second
	// defaultOwnershipGrace bounds how long a last-good listing keeps
	// answering ownership after its last successful read. Inside it a
	// gateway blip keeps routing on the catalog it last served; past it
	// the gateway can neither authorize nor clear a model, and says so.
	defaultOwnershipGrace = 15 * time.Minute
	// maxCatalogBytes is the catalog body cap for probes and refreshes.
	maxCatalogBytes = 4 << 20
)

// StaleCatalogError reports ownership that can no longer be verified: the
// account's last good catalog is older than the ownership grace, so it
// neither authorizes nor clears the model. Serves records what that
// listing remembered, so a caller can tell "probably mine, unverifiable"
// from "never mine".
type StaleCatalogError struct {
	Provider string
	Account  string
	Serves   bool
	Age      time.Duration
}

func (e *StaleCatalogError) Error() string {
	verb := "does not list"
	if e.Serves {
		verb = "lists"
	}
	return fmt.Sprintf("custom: %s catalog for account %q is %s stale and %s the model; ownership unverifiable",
		e.Provider, e.Account, e.Age.Truncate(time.Second), verb)
}

// catalogSnapshot is one credential's parsed catalog. ids is the exact
// membership set routing asks about; models keeps upstream order and raw
// entries so native rows can be relayed unchanged.
type catalogSnapshot struct {
	models []provider.Model
	ids    map[string]bool
}

// catalogCacheEntry is keyed by auth file; sig ties it to the exact
// credential, base URL and allowlist that produced it.
type catalogCacheEntry struct {
	sig string
	cat *catalogSnapshot
	at  time.Time
}

// newCatalog builds the membership view of one listing.
func newCatalog(models []provider.Model) *catalogSnapshot {
	cat := &catalogSnapshot{models: models, ids: make(map[string]bool, len(models))}
	for _, m := range models {
		cat.ids[m.ID] = true
	}
	return cat
}

// credentialSignature identifies the inputs that must invalidate a cached
// catalog: the destination, the auth shape, the key itself (hashed, never
// stored) and the allowlist. A key or base change therefore misses the cache
// even inside the TTL.
func credentialSignature(base, auth, key string, allowlist []string) string {
	h := sha256.New()
	for _, part := range []string{base, auth, key, strings.Join(allowlist, "\x00")} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// catalogFor returns the catalog for one account and whether it is fresh.
// A failed refresh keeps the last good listing for the same credential as
// a read-only fallback (fresh=false); a different credential never inherits
// it. Callers that authorize execution decide how long a fallback may
// speak (see ServesModel).
func (c *Client) catalogFor(ctx context.Context, acct provider.Account, key string) (catalogCacheEntry, bool, error) {
	if strings.TrimSpace(acct.AuthFile) == "" {
		return catalogCacheEntry{}, false, fmt.Errorf("custom: account has no auth file")
	}
	cacheKey, err := filepath.Abs(acct.AuthFile)
	if err != nil {
		return catalogCacheEntry{}, false, err
	}
	sig := credentialSignature(c.baseURL, c.settings.Auth, key, c.settings.Models)

	c.catMu.Lock()
	entry, cached := c.catalogs[cacheKey]
	c.catMu.Unlock()
	if cached && entry.sig == sig && entry.cat != nil && c.now().Sub(entry.at) < c.catalogTTL {
		return entry, true, nil
	}

	models, err := c.fetchCatalog(ctx, key)
	if err != nil {
		// Last-good is display evidence only; it never leaks across
		// credentials.
		if cached && entry.sig == sig && entry.cat != nil {
			return entry, false, nil
		}
		return catalogCacheEntry{}, false, err
	}
	cat := newCatalog(models)
	entry = catalogCacheEntry{sig: sig, cat: cat, at: c.now()}
	c.catMu.Lock()
	c.catalogs[cacheKey] = entry
	c.catMu.Unlock()
	return entry, true, nil
}

// fetchCatalog probes one credential's /models listing with the five-second
// cap. It is shared by routing refreshes and the no-persistence probe.
func (c *Client) fetchCatalog(ctx context.Context, key string) ([]provider.Model, error) {
	probeCtx, cancel := context.WithTimeout(ctx, c.catalogTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return nil, err
	}
	if err := c.checkDestination(c.baseURL); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	setAuthHeader(req.Header, c.settings.Auth, key)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("custom: models: %w", err)
	}
	defer resp.Body.Close()

	body, readErr := readBounded(resp.Body, maxCatalogBytes)
	if resp.StatusCode != http.StatusOK {
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(body), Headers: resp.Header}
	}
	if readErr != nil {
		return nil, fmt.Errorf("custom: models: %w", readErr)
	}
	return parseCatalog(body)
}

// parseCatalog reads the OpenAI-compatible envelope. Entries without a
// usable id string are skipped and duplicate ids keep their first position;
// a malformed envelope or a listing with no usable id is an error, because
// empty evidence must never look like an empty catalog.
func parseCatalog(body []byte) ([]provider.Model, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("custom: malformed catalog: %w", err)
	}
	raw, ok := envelope["data"]
	if !ok {
		return nil, fmt.Errorf("custom: catalog has no data array")
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("custom: catalog data is not an array")
	}
	seen := make(map[string]bool, len(entries))
	out := make([]provider.Model, 0, len(entries))
	for _, entry := range entries {
		var props struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(entry, &props); err != nil {
			continue
		}
		id := props.ID
		if strings.TrimSpace(id) == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, provider.Model{ID: id, Raw: entry})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("custom: catalog lists no models")
	}
	return out, nil
}

// ProbeCatalog validates a credential against the definition's own /models
// with no persistence and no cache side effects, and returns the catalog the
// provider would serve (upstream order, allowlist applied). The admin create
// flow uses it before writing anything.
func (c *Client) ProbeCatalog(ctx context.Context, apiKey string) ([]provider.Model, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, fmt.Errorf("custom: empty API key")
	}
	models, err := c.fetchCatalog(ctx, key)
	if err != nil {
		return nil, err
	}
	served := c.allowlisted(models)
	if len(served) == 0 {
		return nil, fmt.Errorf("custom: upstream catalog lists none of the configured models")
	}
	return served, nil
}

// Models implements provider.Provider: the account's served catalog.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	models, _, err := c.ModelsWithFreshness(ctx, acct)
	return models, err
}

// ModelsWithFreshness reports whether the listing is live (true) or a
// last-good fallback retained because the refresh failed (false). Catalog
// consumers that only display, such as the admin model rows, may keep the
// fallback; execution follows ServesModel and its grace.
func (c *Client) ModelsWithFreshness(ctx context.Context, acct provider.Account) ([]provider.Model, bool, error) {
	auth, err := c.LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, false, err
	}
	entry, fresh, err := c.catalogFor(ctx, acct, auth.APIKey)
	if err != nil {
		return nil, false, err
	}
	return c.allowlisted(entry.cat.models), fresh, nil
}

// ServesModel reports whether this account's catalog lists the model
// inside the definition's allowlist. A live listing answers for itself.
// When the refresh fails, the last good listing for the same credential
// keeps answering inside the ownership grace: a gateway blip must not
// hand the provider's models to another provider or refuse them. Past the
// grace the catalog can no longer vouch either way and the lookup fails
// with a *StaleCatalogError; a cold failure returns the refresh error.
// A nil error with false means the catalog answered and does not list the
// model.
func (c *Client) ServesModel(ctx context.Context, acct provider.Account, model string) (bool, error) {
	if model == "" || !c.allows(model) {
		return false, nil
	}
	auth, err := c.LoadAuth(acct.AuthFile)
	if err != nil {
		return false, err
	}
	entry, fresh, err := c.catalogFor(ctx, acct, auth.APIKey)
	if err != nil {
		return false, err
	}
	serves := entry.cat.ids[model]
	if fresh {
		return serves, nil
	}
	age := c.now().Sub(entry.at)
	if age <= c.ownershipGrace {
		return serves, nil
	}
	return false, &StaleCatalogError{Provider: c.id, Account: acct.ID, Serves: serves, Age: age}
}

// allows applies the exact, case-sensitive model allowlist. An empty list
// permits the provider's full catalog.
func (c *Client) allows(model string) bool {
	if len(c.settings.Models) == 0 {
		return true
	}
	for _, allowed := range c.settings.Models {
		if allowed == model {
			return true
		}
	}
	return false
}

// allowlisted returns the entries the definition permits, in upstream
// order. The result is a copy so callers cannot mutate the cached slice.
func (c *Client) allowlisted(models []provider.Model) []provider.Model {
	if len(c.settings.Models) == 0 {
		return append([]provider.Model(nil), models...)
	}
	out := make([]provider.Model, 0, len(models))
	for _, m := range models {
		if c.allows(m.ID) {
			out = append(out, m)
		}
	}
	return out
}
