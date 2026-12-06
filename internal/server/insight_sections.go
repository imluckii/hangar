package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// Independent Insights sections. Each endpoint has its own success TTL,
// singleflight and failure state, so a slow section cannot blank the others.
// The HTTP reply is still no-store: the cache is server-side and only saves a
// repeat computation.

const (
	insightOverviewTTL = 60 * time.Second
	insightStreamsTTL  = 60 * time.Second
	insightToolsTTL    = 300 * time.Second
	insightPlanTTL     = 300 * time.Second
	insightForecastTTL = 60 * time.Second

	insightSectionDeadline = 3 * time.Second
	insightSectionSlots    = 3
	insightCacheEntries    = 48
	insightCacheBytes      = 8 << 20
)

// insightSectionStore is the read surface the section endpoints need. *Store
// implements it; a legacy Query implementation that does not still serves the
// compatibility route but makes the new endpoints report unavailable.
type insightSectionStore interface {
	InsightOverview(ctx context.Context, q usage.InsightsQuery) (usage.InsightOverview, error)
	InsightStreams(ctx context.Context, q usage.InsightsQuery) (usage.InsightStreams, error)
	InsightTools(ctx context.Context, q usage.InsightsQuery) (usage.InsightTools, error)
	InsightPlanLimits(ctx context.Context, now time.Time) (usage.InsightPlanLimits, error)
}

// insightSectionHook is a test seam for injecting a section-local failure.
var insightSectionHook func(section string) error

// registerInsightSections mounts the independent sections. The admin route
// registrar calls it after creating the shared guard, so these paths use the
// same authentication as every other admin endpoint.
func (s *Server) registerInsightSections(mux *http.ServeMux, wrap func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/admin/insights/overview", wrap(s.handleInsightOverview))
	mux.Handle("GET /api/admin/insights/streams", wrap(s.handleInsightStreams))
	mux.Handle("GET /api/admin/insights/tools", wrap(s.handleInsightTools))
	mux.Handle("GET /api/admin/insights/plan-limits", wrap(s.handleInsightPlanLimits))
}

func (s *Server) handleInsightOverview(w http.ResponseWriter, r *http.Request) {
	store, win, dataStart, from, to, ok := s.insightWindowRequest(w, r)
	if !ok {
		return
	}
	key := sectionCacheKey("overview", from, to)
	value, ms, err := s.insightSection(r.Context(), "overview", insightOverviewTTL, key, func(ctx context.Context) (any, error) {
		if err := runInsightSectionHook("overview"); err != nil {
			return nil, err
		}
		return store.InsightOverview(ctx, usage.InsightsQuery{Since: from, Until: to})
	})
	if err != nil {
		s.writeInsightSectionError(w, r, "insights overview", err)
		return
	}
	out := value.(usage.InsightOverview)
	resp := insightWindowMeta(win, dataStart, ms)
	resp["totals"] = out.Totals
	resp["models"] = out.Models
	resp["models_truncated"] = out.ModelsTruncated
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInsightStreams(w http.ResponseWriter, r *http.Request) {
	store, win, dataStart, from, to, ok := s.insightWindowRequest(w, r)
	if !ok {
		return
	}
	key := sectionCacheKey("streams", from, to)
	value, ms, err := s.insightSection(r.Context(), "streams", insightStreamsTTL, key, func(ctx context.Context) (any, error) {
		if err := runInsightSectionHook("streams"); err != nil {
			return nil, err
		}
		return store.InsightStreams(ctx, usage.InsightsQuery{Since: from, Until: to})
	})
	if err != nil {
		s.writeInsightSectionError(w, r, "insights streams", err)
		return
	}
	out := value.(usage.InsightStreams)
	resp := insightWindowMeta(win, dataStart, ms)
	resp["streams"] = out.Streams
	resp["models_truncated"] = out.ModelsTruncated
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInsightTools(w http.ResponseWriter, r *http.Request) {
	store, win, dataStart, from, to, ok := s.insightWindowRequest(w, r)
	if !ok {
		return
	}
	key := sectionCacheKey("tools", from, to)
	value, ms, err := s.insightSection(r.Context(), "tools", insightToolsTTL, key, func(ctx context.Context) (any, error) {
		if err := runInsightSectionHook("tools"); err != nil {
			return nil, err
		}
		return store.InsightTools(ctx, usage.InsightsQuery{Since: from, Until: to})
	})
	if err != nil {
		s.writeInsightSectionError(w, r, "insights tools", err)
		return
	}
	out := value.(usage.InsightTools)
	resp := insightWindowMeta(win, dataStart, ms)
	resp["totals"] = out.Totals
	resp["top_tools"] = out.TopTools
	resp["tool_names_truncated"] = out.ToolNamesTruncated
	resp["tools"] = out.Tools
	resp["models_truncated"] = out.ModelsTruncated
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInsightPlanLimits(w http.ResponseWriter, r *http.Request) {
	store, ok := s.insightSectionStore(w)
	if !ok {
		return
	}
	if len(r.URL.Query()) > 0 {
		writeError(w, http.StatusBadRequest, "plan-limits accepts no query parameters", "invalid_request_error")
		return
	}
	now := time.Now().UTC().Truncate(time.Minute)
	key := "plan-limits|" + fmt.Sprint(now.UnixMilli())
	value, ms, err := s.insightSection(r.Context(), "plan-limits", insightPlanTTL, key, func(ctx context.Context) (any, error) {
		if err := runInsightSectionHook("plan-limits"); err != nil {
			return nil, err
		}
		return store.InsightPlanLimits(ctx, now)
	})
	if err != nil {
		s.writeInsightSectionError(w, r, "insights plan limits", err)
		return
	}
	out := value.(usage.InsightPlanLimits)
	writeJSON(w, http.StatusOK, map[string]any{
		"from":             insightTime(now.Add(-usage.PlanHistoryRange())),
		"to":               insightTime(now),
		"as_of":            insightTime(now),
		"server_ms":        ms,
		"windows":          out.Windows,
		"cycles":           out.Cycles,
		"events":           out.Events,
		"cycles_truncated": out.CyclesTruncated,
	})
}

// insightSectionWindow is one resolved request range.
type insightSectionWindow struct {
	label    string
	from, to time.Time
	asOf     time.Time
}

func (s *Server) insightWindowRequest(w http.ResponseWriter, r *http.Request) (insightSectionStore, insightSectionWindow, int64, time.Time, time.Time, bool) {
	store, ok := s.insightSectionStore(w)
	if !ok {
		return nil, insightSectionWindow{}, 0, time.Time{}, time.Time{}, false
	}
	now := time.Now().UTC().Truncate(time.Minute)
	win, err := parseInsightSectionWindow(r, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return nil, insightSectionWindow{}, 0, time.Time{}, time.Time{}, false
	}
	dataStart := s.usageDataStartMS(r.Context())
	from, to := win.from, win.to
	if dataStart > 0 {
		if ds := time.UnixMilli(dataStart).UTC(); from.Before(ds) {
			from = ds
		}
	}
	if !from.Before(to) {
		from = to
	}
	return store, win, dataStart, from, to, true
}

func (s *Server) insightSectionStore(w http.ResponseWriter) (insightSectionStore, bool) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return nil, false
	}
	store, ok := s.usageQ.(insightSectionStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "insights sections are unavailable", "server_error")
		return nil, false
	}
	return store, true
}

func runInsightSectionHook(section string) error {
	if insightSectionHook == nil {
		return nil
	}
	return insightSectionHook(section)
}

func sectionCacheKey(section string, from, to time.Time) string {
	return fmt.Sprintf("%s|%d|%d", section, from.UnixMilli(), to.UnixMilli())
}

func insightWindowMeta(win insightSectionWindow, dataStart, serverMS int64) map[string]any {
	return map[string]any{
		"window":     win.label,
		"from":       insightTime(win.from),
		"to":         insightTime(win.to),
		"as_of":      insightTime(win.asOf),
		"data_start": dataStart,
		"server_ms":  serverMS,
	}
}

func insightTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.999Z07:00")
}

func (s *Server) writeInsightSectionError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, what+" timed out; retry", "server_error")
	case errors.Is(err, context.Canceled):
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusGatewayTimeout, what+" timed out; retry", "server_error")
	default:
		s.logger.Warn(what+" failed", "error", err)
		writeError(w, http.StatusInternalServerError, "couldn’t read "+what+"; retry", "server_error")
	}
}

// parseInsightSectionWindow accepts exactly one preset or both explicit ends.
// Presets resolve at the UTC minute boundary so repeated requests in a minute
// share one cache key. A custom span must sit inside the past 30 days and may
// not be longer than 30 days; `all` is deliberately not a section window.
func parseInsightSectionWindow(r *http.Request, now time.Time) (insightSectionWindow, error) {
	q := r.URL.Query()
	for k, vals := range q {
		switch k {
		case "window", "from", "to":
		default:
			return insightSectionWindow{}, fmt.Errorf("unknown parameter %q", k)
		}
		if len(vals) > 1 {
			return insightSectionWindow{}, fmt.Errorf("duplicate parameter %q", k)
		}
	}
	windowRaw, hasWindow := q["window"]
	fromRaw, hasFrom := q["from"]
	toRaw, hasTo := q["to"]
	if hasWindow && (hasFrom || hasTo) {
		return insightSectionWindow{}, fmt.Errorf("window and from/to are mutually exclusive")
	}
	if hasFrom != hasTo {
		return insightSectionWindow{}, fmt.Errorf("from and to: give both ends of a custom range")
	}

	if hasFrom {
		if strings.TrimSpace(fromRaw[0]) == "" || strings.TrimSpace(toRaw[0]) == "" {
			return insightSectionWindow{}, fmt.Errorf("from and to: both ends are required")
		}
		from, err := parseTimeParam(fromRaw[0])
		if err != nil {
			return insightSectionWindow{}, fmt.Errorf("from: must be unix seconds or RFC3339")
		}
		to, err := parseTimeParam(toRaw[0])
		if err != nil {
			return insightSectionWindow{}, fmt.Errorf("to: must be unix seconds or RFC3339")
		}
		if _, msg := plausibleTime("from", from); msg != "" {
			return insightSectionWindow{}, fmt.Errorf("%s", msg)
		}
		if _, msg := plausibleTime("to", to); msg != "" {
			return insightSectionWindow{}, fmt.Errorf("%s", msg)
		}
		if to.After(now) {
			to = now
		}
		if !from.Before(to) {
			return insightSectionWindow{}, fmt.Errorf("empty range: from must be before to")
		}
		if from.Before(now.Add(-30*24*time.Hour)) || to.Sub(from) > 30*24*time.Hour {
			return insightSectionWindow{}, fmt.Errorf("custom range must sit inside the past 30 days")
		}
		return insightSectionWindow{label: "custom", from: from, to: to, asOf: now}, nil
	}

	label := "7d"
	duration := 7 * 24 * time.Hour
	if hasWindow {
		switch strings.ToLower(strings.TrimSpace(windowRaw[0])) {
		case "24h":
			label, duration = "24h", 24*time.Hour
		case "7d":
			label, duration = "7d", 7*24*time.Hour
		case "30d":
			label, duration = "30d", 30*24*time.Hour
		case "all":
			return insightSectionWindow{}, fmt.Errorf("window: all is not available; choose 24h, 7d or 30d")
		default:
			return insightSectionWindow{}, fmt.Errorf("window: want 24h, 7d or 30d")
		}
	}
	return insightSectionWindow{label: label, from: now.Add(-duration), to: now, asOf: now}, nil
}

// insightSectionCache is a small LRU of successful section payloads plus a
// per-key singleflight. Errors are never cached.
type insightSectionCache struct {
	mu      sync.Mutex
	entries map[string]*insightCacheEntry
	order   []string
	bytes   int
	flights map[string]*insightFlight
	sem     chan struct{}
}

type insightCacheEntry struct {
	value    any
	expires  time.Time
	serverMS int64
	size     int
}

type insightFlight struct {
	done     chan struct{}
	value    any
	serverMS int64
	err      error
}

var insightCacheRegistry sync.Map // *Server -> *insightSectionCache

func (s *Server) insightSectionCache() *insightSectionCache {
	if v, ok := insightCacheRegistry.Load(s); ok {
		return v.(*insightSectionCache)
	}
	c := &insightSectionCache{
		entries: make(map[string]*insightCacheEntry),
		flights: make(map[string]*insightFlight),
		sem:     make(chan struct{}, insightSectionSlots),
	}
	actual, _ := insightCacheRegistry.LoadOrStore(s, c)
	return actual.(*insightSectionCache)
}

func (c *insightSectionCache) get(key string) (any, int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, 0, false
	}
	if !e.expires.IsZero() && time.Now().After(e.expires) {
		c.dropLocked(key)
		return nil, 0, false
	}
	c.touchLocked(key)
	return e.value, e.serverMS, true
}

func (c *insightSectionCache) put(key string, value any, serverMS int64, ttl time.Duration) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > insightCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		c.dropLocked(key)
	}
	for len(c.entries) >= insightCacheEntries || c.bytes+len(raw) > insightCacheBytes {
		if len(c.order) == 0 {
			break
		}
		c.dropLocked(c.order[0])
	}
	c.entries[key] = &insightCacheEntry{
		value: value, expires: time.Now().Add(ttl), serverMS: serverMS, size: len(raw),
	}
	c.order = append(c.order, key)
	c.bytes += len(raw)
}

func (c *insightSectionCache) dropLocked(key string) {
	e, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	c.bytes -= e.size
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

func (c *insightSectionCache) touchLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(append(c.order[:i:i], c.order[i+1:]...), key)
			return
		}
	}
}

// insightSection returns a cached payload or computes it once for concurrent
// waiters. The computation has its own 3 s deadline and at most three run at
// once; each waiter can still abandon on its request context.
func (s *Server) insightSection(ctx context.Context, section string, ttl time.Duration, key string, build func(context.Context) (any, error)) (any, int64, error) {
	c := s.insightSectionCache()
	if v, ms, ok := c.get(key); ok {
		return v, ms, nil
	}
	c.mu.Lock()
	if f, ok := c.flights[key]; ok {
		c.mu.Unlock()
		select {
		case <-f.done:
			return f.value, f.serverMS, f.err
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	f := &insightFlight{done: make(chan struct{})}
	c.flights[key] = f
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.flights, key)
			c.mu.Unlock()
			close(f.done)
		}()
		computeCtx, cancel := context.WithTimeout(context.Background(), insightSectionDeadline)
		defer cancel()
		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-computeCtx.Done():
			f.err = computeCtx.Err()
			return
		}
		start := time.Now()
		value, err := build(computeCtx)
		ms := time.Since(start).Milliseconds()
		if err != nil {
			f.err = err
			return
		}
		c.put(key, value, ms, ttl)
		f.value = value
		f.serverMS = ms
	}()

	select {
	case <-f.done:
		return f.value, f.serverMS, f.err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}
