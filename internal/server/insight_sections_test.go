package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// fakeInsightStore implements only the section surface. The embedded nil
// usage.Query satisfies the remaining methods at compile time; these handlers
// never call them.
type fakeInsightStore struct {
	usage.Query

	mu        sync.Mutex
	calls     map[string]int
	err       map[string]error
	delay     time.Duration
	started   chan struct{}
	release   chan struct{}
	dataStart int64

	overview usage.InsightOverview
	streams  usage.InsightStreams
	tools    usage.InsightTools
	plan     usage.InsightPlanLimits
}

func newFakeInsightStore() *fakeInsightStore {
	return &fakeInsightStore{
		calls: make(map[string]int),
		err:   make(map[string]error),
		overview: usage.InsightOverview{
			Totals:          usage.Totals{Counts: usage.Counts{Requests: 3, OKRequests: 3}},
			Models:          []usage.ModelStats{{Provider: "p", Model: "m"}},
			ModelsTruncated: true,
		},
		streams: usage.InsightStreams{
			Streams: []usage.StreamRow{{Provider: "p", Model: "m", Streams: 2, MeasuredStreams: 1}},
		},
		tools: usage.InsightTools{
			Totals:   usage.InsightToolTotals{Requests: 2, Calls: 5},
			TopTools: []usage.ToolRow{{Name: "read", Calls: 5, Requests: 2}},
			Tools:    []usage.ToolModel{{Provider: "p", Model: "m", Requests: 2, Calls: 5}},
		},
		plan: usage.InsightPlanLimits{
			Windows: []usage.PlanLimitWindow{{AccountID: "a", Provider: "p", WindowKey: "weekly"}},
			Cycles:  []usage.PlanQuotaCycle{{AccountID: "a", Provider: "p", WindowKey: "weekly", Requests: 4}},
			Events:  []usage.PlanQuotaEvent{},
		},
	}
}

func (f *fakeInsightStore) DataStartMS(context.Context) (int64, error) {
	return f.dataStart, nil
}

func (f *fakeInsightStore) begin(section string) error {
	f.mu.Lock()
	f.calls[section]++
	err := f.err[section]
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.release != nil {
		<-f.release
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	return nil
}

func (f *fakeInsightStore) count(section string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[section]
}

func (f *fakeInsightStore) InsightOverview(_ context.Context, _ usage.InsightsQuery) (usage.InsightOverview, error) {
	if err := f.begin("overview"); err != nil {
		return usage.InsightOverview{}, err
	}
	return f.overview, nil
}

func (f *fakeInsightStore) InsightStreams(_ context.Context, _ usage.InsightsQuery) (usage.InsightStreams, error) {
	if err := f.begin("streams"); err != nil {
		return usage.InsightStreams{}, err
	}
	return f.streams, nil
}

func (f *fakeInsightStore) InsightTools(_ context.Context, _ usage.InsightsQuery) (usage.InsightTools, error) {
	if err := f.begin("tools"); err != nil {
		return usage.InsightTools{}, err
	}
	return f.tools, nil
}

func (f *fakeInsightStore) InsightPlanLimits(_ context.Context, _ time.Time) (usage.InsightPlanLimits, error) {
	if err := f.begin("plan-limits"); err != nil {
		return usage.InsightPlanLimits{}, err
	}
	return f.plan, nil
}

func newInsightSectionServer(t *testing.T, store *fakeInsightStore) *httptest.Server {
	t.Helper()
	s := &Server{
		usageQ: store,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	s.registerInsightSections(mux, func(h http.HandlerFunc) http.Handler { return h })
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, url string, out any) (int, http.Header, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return resp.StatusCode, resp.Header, string(body)
}

func TestInsightSectionEndpoints(t *testing.T) {
	store := newFakeInsightStore()
	ts := newInsightSectionServer(t, store)

	var overview struct {
		Window          string `json:"window"`
		From            string `json:"from"`
		To              string `json:"to"`
		AsOf            string `json:"as_of"`
		ServerMS        int64  `json:"server_ms"`
		ModelsTruncated bool   `json:"models_truncated"`
		Totals          struct {
			Requests int64 `json:"requests"`
		} `json:"totals"`
		Models []struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		} `json:"models"`
	}
	code, header, body := getJSON(t, ts.URL+"/api/admin/insights/overview", &overview)
	if code != http.StatusOK {
		t.Fatalf("overview = %d %s", code, body)
	}
	if header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", header.Get("Cache-Control"))
	}
	if overview.Window != "7d" || overview.Totals.Requests != 3 || !overview.ModelsTruncated {
		t.Errorf("overview = %+v", overview)
	}
	if len(overview.Models) != 1 || overview.Models[0].Provider != "p" {
		t.Errorf("models = %+v", overview.Models)
	}
	for _, ts := range []string{overview.From, overview.To, overview.AsOf} {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Errorf("timestamp %q: %v", ts, err)
		}
	}

	var streams struct {
		Streams []struct {
			Streams         int64 `json:"streams"`
			MeasuredStreams int64 `json:"measured_streams"`
		} `json:"streams"`
	}
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/streams?window=24h", &streams); code != 200 {
		t.Fatalf("streams = %d %s", code, body)
	}
	if len(streams.Streams) != 1 || streams.Streams[0].Streams != 2 {
		t.Errorf("streams = %+v", streams.Streams)
	}

	var tools struct {
		Totals struct {
			Requests int64 `json:"requests"`
			Calls    int64 `json:"calls"`
		} `json:"totals"`
		TopTools []struct {
			Name  string `json:"name"`
			Calls int64  `json:"calls"`
		} `json:"top_tools"`
	}
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/tools?window=30d", &tools); code != 200 {
		t.Fatalf("tools = %d %s", code, body)
	}
	if tools.Totals.Requests != 2 || tools.Totals.Calls != 5 || len(tools.TopTools) != 1 {
		t.Errorf("tools = %+v", tools)
	}

	var plan struct {
		From     string `json:"from"`
		To       string `json:"to"`
		AsOf     string `json:"as_of"`
		ServerMS int64  `json:"server_ms"`
		Windows  []any  `json:"windows"`
		Cycles   []struct {
			Requests int64 `json:"requests"`
		} `json:"cycles"`
		Events          []any `json:"events"`
		CyclesTruncated bool  `json:"cycles_truncated"`
	}
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/plan-limits", &plan); code != 200 {
		t.Fatalf("plan-limits = %d %s", code, body)
	}
	if len(plan.Windows) != 1 || len(plan.Cycles) != 1 || plan.Cycles[0].Requests != 4 {
		t.Errorf("plan = %+v", plan)
	}
	if plan.From == "" || plan.To == "" || plan.AsOf == "" {
		t.Errorf("plan timestamps = %+v", plan)
	}
}

func TestInsightSectionWindowValidation(t *testing.T) {
	store := newFakeInsightStore()
	ts := newInsightSectionServer(t, store)
	now := time.Now().UTC()
	old := now.Add(-31 * 24 * time.Hour).Unix()
	fresh := now.Add(-time.Hour).Unix()
	future := now.Add(time.Hour).Unix()

	cases := []struct {
		name  string
		query string
		want  int
	}{
		{"unknown parameter", "?interval=7d", 400},
		{"duplicate window", "?window=7d&window=24h", 400},
		{"window with from", "?window=7d&from=" + strconvItoa(fresh) + "&to=" + strconvItoa(now.Unix()), 400},
		{"only from", "?from=" + strconvItoa(fresh), 400},
		{"all", "?window=all", 400},
		{"bad preset", "?window=1y", 400},
		{"inverted", "?from=" + strconvItoa(now.Unix()) + "&to=" + strconvItoa(fresh), 400},
		{"range beyond 30d", "?from=" + strconvItoa(old) + "&to=" + strconvItoa(now.Unix()), 400},
		{"spans past 30d", "?from=" + strconvItoa(now.Add(-40*24*time.Hour).Unix()) + "&to=" + strconvItoa(now.Add(-39*24*time.Hour).Unix()), 400},
		{"future to clamps", "?from=" + strconvItoa(fresh) + "&to=" + strconvItoa(future), 200},
		{"custom ok", "?from=" + strconvItoa(fresh) + "&to=" + strconvItoa(now.Unix()), 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, body := getJSON(t, ts.URL+"/api/admin/insights/overview"+tc.query, nil)
			if code != tc.want {
				t.Errorf("status = %d, want %d: %s", code, tc.want, body)
			}
			if tc.want == 400 && !strings.Contains(body, `"error"`) {
				t.Errorf("error body = %s", body)
			}
		})
	}

	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/plan-limits?window=7d", nil); code != 400 {
		t.Errorf("plan-limits query = %d %s, want 400", code, body)
	}
}

func strconvItoa(v int64) string {
	return time.Unix(v, 0).UTC().Format("2006-01-02T15:04:05Z")
}

func TestInsightSectionCacheReuse(t *testing.T) {
	store := newFakeInsightStore()
	ts := newInsightSectionServer(t, store)
	url := ts.URL + "/api/admin/insights/overview?window=7d"
	for i := 0; i < 2; i++ {
		if code, _, body := getJSON(t, url, nil); code != 200 {
			t.Fatalf("request %d = %d %s", i, code, body)
		}
	}
	if n := store.count("overview"); n != 1 {
		t.Errorf("computed %d times, want 1 cached computation", n)
	}
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/overview?window=24h", nil); code != 200 {
		t.Fatalf("new range = %d %s", code, body)
	}
	if n := store.count("overview"); n != 2 {
		t.Errorf("computed %d times after range change, want 2", n)
	}
}

func TestInsightSectionErrorsAreNotCached(t *testing.T) {
	store := newFakeInsightStore()
	store.err["tools"] = errors.New("boom")
	ts := newInsightSectionServer(t, store)
	url := ts.URL + "/api/admin/insights/tools?window=7d"
	if code, _, body := getJSON(t, url, nil); code != 500 {
		t.Fatalf("first = %d %s, want 500", code, body)
	}
	store.mu.Lock()
	delete(store.err, "tools")
	store.mu.Unlock()
	if code, _, body := getJSON(t, url, nil); code != 200 {
		t.Fatalf("second = %d %s, want a retried success", code, body)
	}
	if n := store.count("tools"); n != 2 {
		t.Errorf("computed %d times, want 2 (errors never cached)", n)
	}
}

// One in-flight computation serves every waiter with the same key.
func TestInsightSectionSingleflight(t *testing.T) {
	store := newFakeInsightStore()
	store.started = make(chan struct{}, 1)
	store.release = make(chan struct{})
	ts := newInsightSectionServer(t, store)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(ts.URL + "/api/admin/insights/overview?window=7d")
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Errorf("status = %d", resp.StatusCode)
			}
		}()
	}
	select {
	case <-store.started:
	case <-time.After(2 * time.Second):
		t.Fatal("computation never started")
	}
	close(store.release)
	wg.Wait()
	if n := store.count("overview"); n != 1 {
		t.Errorf("computed %d times, want one shared flight", n)
	}
}

// The auth guard runs before the cache, so an unauthorized request never
// computes or reads a cached payload.
func TestInsightSectionGuardBeforeCache(t *testing.T) {
	store := newFakeInsightStore()
	s := &Server{usageQ: store, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	var guarded atomic.Int64
	s.registerInsightSections(mux, func(h http.HandlerFunc) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			guarded.Add(1)
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication_error")
		})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/overview", nil); code != 401 {
		t.Fatalf("status = %d %s, want 401", code, body)
	}
	if guarded.Load() != 1 {
		t.Errorf("guard calls = %d, want 1", guarded.Load())
	}
	if n := store.count("overview"); n != 0 {
		t.Errorf("computed %d times behind a failed guard, want 0", n)
	}
}

// A timeout is local to its section: Tools can be 504 while Overview still
// serves normally on the same server and default range.
func TestInsightSectionTimeoutIsolation(t *testing.T) {
	store := newFakeInsightStore()
	ts := newInsightSectionServer(t, store)
	t.Cleanup(func() { insightSectionHook = nil })
	insightSectionHook = func(section string) error {
		if section == "tools" {
			return context.DeadlineExceeded
		}
		return nil
	}

	if code, hdr, body := getJSON(t, ts.URL+"/api/admin/insights/tools?window=7d", nil); code != http.StatusGatewayTimeout {
		t.Fatalf("tools = %d %s, want 504", code, body)
	} else if hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("tools Cache-Control = %q", hdr.Get("Cache-Control"))
	}

	var overview struct {
		Totals struct {
			Requests int64 `json:"requests"`
		} `json:"totals"`
	}
	if code, _, body := getJSON(t, ts.URL+"/api/admin/insights/overview?window=7d", &overview); code != 200 {
		t.Fatalf("overview = %d %s, want 200 while tools times out", code, body)
	}
	if overview.Totals.Requests != 3 {
		t.Errorf("overview totals = %+v", overview.Totals)
	}
	if n := store.count("overview"); n != 1 {
		t.Errorf("overview computed %d times, want 1", n)
	}
}

func TestInsightSectionCacheExpiry(t *testing.T) {
	c := &insightSectionCache{
		entries: make(map[string]*insightCacheEntry),
		flights: make(map[string]*insightFlight),
		sem:     make(chan struct{}, insightSectionSlots),
	}
	c.put("k", "v", 7, 5*time.Millisecond)
	if v, _, ok := c.get("k"); !ok || v != "v" {
		t.Fatalf("fresh get = %v %v", v, ok)
	}
	time.Sleep(15 * time.Millisecond)
	if _, _, ok := c.get("k"); ok {
		t.Fatal("expired entry still readable")
	}
	if len(c.entries) != 0 || c.bytes != 0 {
		t.Errorf("expired entry not dropped: entries=%d bytes=%d", len(c.entries), c.bytes)
	}
}

// A waiter may abandon independently while the shared computation finishes
// and is cached for the next caller.
func TestInsightSectionWaiterCancellation(t *testing.T) {
	s := &Server{}
	started := make(chan struct{})
	release := make(chan struct{})
	var builds atomic.Int64
	build := func(context.Context) (any, error) {
		builds.Add(1)
		close(started)
		<-release
		return "value", nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, _, err := s.insightSection(ctx, "overview", time.Minute, "cancel|1", build)
		errCh <- err
	}()
	<-started
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter err = %v, want context.Canceled", err)
	}
	close(release)

	// The background computation still lands in the cache.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if v, _, ok := s.insightSectionCache().get("cancel|1"); ok {
			if v != "value" {
				t.Fatalf("cached value = %v", v)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("computation did not finish after the waiter canceled")
		}
		time.Sleep(time.Millisecond)
	}
	if builds.Load() != 1 {
		t.Errorf("builds = %d, want 1 shared computation", builds.Load())
	}
}

func TestInsightSectionCacheBounds(t *testing.T) {
	c := &insightSectionCache{
		entries: make(map[string]*insightCacheEntry),
		flights: make(map[string]*insightFlight),
		sem:     make(chan struct{}, insightSectionSlots),
	}
	for i := 0; i < insightCacheEntries+12; i++ {
		c.put(fmt.Sprintf("k%02d", i), i, int64(i), time.Minute)
	}
	if len(c.entries) > insightCacheEntries {
		t.Errorf("entries = %d, want at most %d", len(c.entries), insightCacheEntries)
	}
	if _, _, ok := c.get("k00"); ok {
		t.Error("oldest entry survived eviction")
	}
	if v, _, ok := c.get(fmt.Sprintf("k%02d", insightCacheEntries+11)); !ok || v != insightCacheEntries+11 {
		t.Errorf("newest entry = %v %v", v, ok)
	}
	if c.bytes > insightCacheBytes {
		t.Errorf("bytes = %d, above %d", c.bytes, insightCacheBytes)
	}
	// Overwriting a key replaces, not duplicates, its LRU slot.
	c.put("k20", "again", 0, time.Minute)
	if n := len(c.order); n != len(c.entries) {
		t.Errorf("order len = %d, entries = %d", n, len(c.entries))
	}
}
