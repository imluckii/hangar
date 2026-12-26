package opencodego

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

const catalogTTL = 3 * time.Minute
const catalogFetchTimeout = 5 * time.Second

// catalogFailureRetry is how soon a failed refresh is tried again while the
// last good snapshot keeps serving. The catalog is a public listing, so a
// transient failure must not park the relay sync for a whole TTL.
const catalogFailureRetry = 25 * time.Second

type catalog struct {
	models []provider.Model
	ids    map[string]bool
}

// errCatalogRefreshing marks a previous snapshot returned while a newer one
// is being fetched: the data is good to serve, but it is not fresh evidence.
var errCatalogRefreshing = errors.New("opencode-go: catalog refresh in progress; serving the previous snapshot")

// catalogFlight is one listing fetch in progress. Callers that find a flight
// for their base URL join it instead of starting their own, so a slow
// upstream costs one request per URL however many callers arrive. The table
// holds a flight only while it is in progress: it is removed once its result
// is stored, before the waiters are released.
type catalogFlight struct {
	done chan struct{}
	cat  *catalog
	err  error
	at   time.Time
}

var catalogFlights sync.Map // base URL -> *catalogFlight

func (c *Client) catalogSnapshot(ctx context.Context) (*catalog, error) {
	cat, err := c.cachedCatalog(ctx, false)
	if cat != nil {
		return cat, nil
	}
	return nil, err
}

// catalogSlot is one base URL's cached listing: the last good snapshot, when
// it was last attempted, and the failure of that attempt. A failed attempt
// is stamped catalogTTL - catalogFailureRetry in the past, so the TTL check
// asks for the retry once that delay has passed.
type catalogSlot struct {
	cat *catalog
	at  time.Time
	err error
}

func catalogFresh(slot catalogSlot) bool {
	return !slot.at.IsZero() && time.Since(slot.at) < catalogTTL
}

func (c *Client) loadSlot(zen bool) catalogSlot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if zen {
		return catalogSlot{c.zenCat, c.zenAt, c.zenErr}
	}
	return catalogSlot{c.cat, c.catAt, c.catErr}
}

func (c *Client) storeSlot(zen bool, slot catalogSlot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if zen {
		c.zenCat, c.zenAt, c.zenErr = slot.cat, slot.at, slot.err
		return
	}
	c.cat, c.catAt, c.catErr = slot.cat, slot.at, slot.err
}

// cachedCatalog serves the listing for one base URL: the cached snapshot
// inside the TTL, otherwise one shared refresh. The snapshot is swapped
// outside the client mutex, and the fetch never runs under it, so a second
// caller with a previous snapshot answers at once instead of waiting out a
// slow upstream. On a failed refresh the last good snapshot keeps serving
// and the caller learns the attempt failed (ModelsWithFreshness reports it
// as not fresh); a cold failure is still an error.
func (c *Client) cachedCatalog(ctx context.Context, zen bool) (*catalog, error) {
	slot := c.loadSlot(zen)
	if catalogFresh(slot) {
		return slot.cat, slot.err
	}
	base := c.baseURL
	if zen {
		base = c.zenBaseURL
	}
	started := &catalogFlight{done: make(chan struct{})}
	actual, joined := catalogFlights.LoadOrStore(base, started)
	flight := actual.(*catalogFlight)
	if joined {
		// Another caller's refresh is on its way. A caller that already
		// holds a snapshot does not wait for it.
		if slot.cat != nil {
			select {
			case <-flight.done: // it landed while we looked it up; fold it in below
			default:
				return slot.cat, errCatalogRefreshing
			}
		}
	} else if slot = c.loadSlot(zen); catalogFresh(slot) {
		// A refresh landed between the slot read and this registration.
		catalogFlights.CompareAndDelete(base, started)
		return slot.cat, slot.err
	} else {
		go c.flyCatalog(ctx, base, zen, started)
	}
	select {
	case <-flight.done:
	case <-ctx.Done():
		return slot.cat, ctx.Err()
	}
	// Keep whichever result is newer: another flight for the same URL may
	// have landed while this caller waited.
	current := c.loadSlot(zen)
	if flight.at.After(current.at) {
		c.storeSlot(zen, c.applyFlight(flight, current))
		current = c.loadSlot(zen)
	}
	return current.cat, current.err
}

// flyCatalog runs one refresh for every caller joined to it. The fetch rides
// a context of its own: the joiners depend on it, so the caller that happened
// to start it cannot cancel it by leaving. The result is stored, then the
// flight leaves the table, then the waiters are released.
func (c *Client) flyCatalog(ctx context.Context, base string, zen bool, flight *catalogFlight) {
	cat, err := c.fetchCatalogURL(context.WithoutCancel(ctx), base, "", nil)
	flight.cat, flight.err, flight.at = cat, err, time.Now()
	if current := c.loadSlot(zen); flight.at.After(current.at) {
		c.storeSlot(zen, c.applyFlight(flight, current))
	}
	catalogFlights.CompareAndDelete(base, flight)
	close(flight.done)
}

// applyFlight folds a finished flight into the slot: a success replaces the
// snapshot; a failure keeps the last good one, records the error and brings
// the next attempt forward to catalogFailureRetry.
func (c *Client) applyFlight(flight *catalogFlight, prev catalogSlot) catalogSlot {
	if flight.err == nil {
		return catalogSlot{cat: flight.cat, at: flight.at}
	}
	return catalogSlot{
		cat: prev.cat,
		err: flight.err,
		at:  flight.at.Add(-catalogTTL + catalogFailureRetry),
	}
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
// after a refresh failed (or while one is in progress). Catalog consumers
// can still use the fallback.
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
