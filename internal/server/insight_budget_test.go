//go:build insights_perf

package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// TestInsightsSectionBudgets is the opt-in performance gate. It builds a
// representative v7 store (100k HTTP rows over 40 days, 40+ provider/model
// pairs, cancels, legacy and v7 timings, tool fan-out, 50k quota observations
// with reset drift) and checks cold memo-cache and warm loopback p95 against
// the release table. It never prints row values.
//
//	HANGAR_INSIGHTS_FIXTURE=/path/to/copy.db reuses a disposable v7 backup
//	instead of generating rows.
func TestInsightsSectionBudgets(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	fixture := os.Getenv("HANGAR_INSIGHTS_FIXTURE")
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.db")
	reuse := false
	if fixture != "" {
		if _, err := os.Stat(fixture); err == nil {
			// Copy the operator's backup through VACUUM INTO: this test writes
			// a live-writer case and must never mutate the source file or
			// inherit its WAL.
			src, err := sql.Open("sqlite", "file:"+fixture+"?mode=ro&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := src.Exec(`VACUUM INTO ?`, path); err != nil {
				src.Close()
				t.Fatal(err)
			}
			if err := src.Close(); err != nil {
				t.Fatal(err)
			}
			reuse = true
		}
	}

	if !reuse {
		// Seed through a short-lived store, then close it so the writer is
		// fully drained before checkpoint and serving. A second open during
		// seeding would contend for the engine lock and pollute the baseline.
		seed, err := usage.Open(path, usage.Options{})
		if err != nil {
			t.Fatal(err)
		}
		seedInsightBudgetFixture(t, seed, now)
		if err := seed.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// Settle the WAL and collect planner stats so the reads below measure
	// the queries, not first-run page allocation.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	store, err := usage.Open(path, usage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Re-anchor after seeding: the fixture took a while to build and the
	// handlers validate custom ranges against the live clock, not this one.
	now = time.Now().UTC().Truncate(time.Minute)

	s := &Server{
		usageQ: store,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	s.registerInsightSections(mux, func(h http.HandlerFunc) http.Handler { return h })
	mux.Handle("GET /api/admin/forecast", http.HandlerFunc(s.handleAdminForecast))
	ts := httptest.NewServer(mux)
	defer ts.Close()
	client := ts.Client()
	insightBudgetBase = ts.URL

	if os.Getenv("HANGAR_INSIGHTS_DEBUG") != "" {
		for _, d := range []time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30*24*time.Hour - 5*time.Minute} {
			from := now.Add(-d)
			for i := 0; i < 3; i++ {
				start := time.Now()
				out, err := store.InsightOverview(context.Background(), usage.InsightsQuery{Since: from, Until: now})
				t.Logf("direct overview d=%v run=%d took=%v err=%v models=%d", d, i, time.Since(start), err, len(out.Models))
			}
		}
		for i := 0; i < 3; i++ {
			start := time.Now()
			out, err := store.InsightPlanLimits(context.Background(), now)
			t.Logf("direct plan run=%d took=%v err=%v windows=%d cycles=%d", i, time.Since(start), err, len(out.Windows), len(out.Cycles))
		}
		for i := 0; i < 3; i++ {
			start := time.Now()
			out, err := store.Forecast(context.Background(), now, now.Add(-48*time.Hour))
			t.Logf("direct forecast run=%d took=%v err=%v windows=%d", i, time.Since(start), err, len(out))
		}
		for _, p := range []string{"/api/admin/forecast", "/api/admin/insights/plan-limits"} {
			for i := 0; i < 3; i++ {
				start := time.Now()
				d := requestPath(client, t, p)
				t.Logf("http %s run=%d took=%v total=%v", p, i, d, time.Since(start))
			}
		}
		return
	}

	windows := []struct {
		name string
		d    time.Duration
	}{
		{"24h", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		// Keep a few minutes of margin so the range stays inside the past 30
		// days while the fixture and earlier samples run.
		{"30d", 30*24*time.Hour - 5*time.Minute},
	}
	targets := map[string]map[string]time.Duration{
		"overview": {"24h": 300 * time.Millisecond, "7d": 500 * time.Millisecond, "30d": 800 * time.Millisecond},
		"streams":  {"24h": 200 * time.Millisecond, "7d": 300 * time.Millisecond, "30d": 500 * time.Millisecond},
		"tools":    {"24h": 250 * time.Millisecond, "7d": 400 * time.Millisecond, "30d": 650 * time.Millisecond},
	}
	for _, section := range []string{"overview", "streams", "tools"} {
		for _, win := range windows {
			cold := sampleCold(s, client, t, section, win.d, now, 20)
			p95 := percentile95(cold)
			t.Logf("%s %s cold p95 = %v (target %v)", section, win.name, p95, targets[section][win.name])
			if p95 > targets[section][win.name] {
				t.Errorf("%s %s cold p95 = %v, exceeds %v", section, win.name, p95, targets[section][win.name])
			}
			warm := sampleWarm(client, t, section, win.d, now, 20)
			warmP95 := percentile95(warm)
			t.Logf("%s %s warm p95 = %v (target 50ms)", section, win.name, warmP95)
			if warmP95 > 50*time.Millisecond {
				t.Errorf("%s %s warm p95 = %v, exceeds 50ms", section, win.name, warmP95)
			}
			// A custom range crossing a UTC midnight exercises the edge days.
			midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			edgeFrom := midnight.Add(-win.d)
			if oldest := now.Add(-30*24*time.Hour + 5*time.Minute); edgeFrom.Before(oldest) {
				edgeFrom = oldest.Add(10 * time.Second)
			}
			edge := sampleRange(client, t, section, edgeFrom, midnight, 5)
			if p := percentile95(edge); p > targets[section][win.name] {
				t.Errorf("%s %s midnight-edge p95 = %v, exceeds %v", section, win.name, p, targets[section][win.name])
			}
		}
	}

	// Three concurrent tabs on the same range must share one computation while
	// a live writer keeps appending rows, and the writer must not drop events.
	// Runs last so the extra writer rows cannot skew the cold budgets above.

	planCold := sampleCleared(s, client, t, "/api/admin/insights/plan-limits", 20)
	if p := percentile95(planCold); p > 500*time.Millisecond {
		t.Errorf("plan limits cold p95 = %v, exceeds 500ms", p)
	} else {
		t.Logf("plan limits cold p95 = %v (target 500ms)", p)
	}
	planWarm := samplePath(client, t, "/api/admin/insights/plan-limits", 20)
	if p := percentile95(planWarm); p > 50*time.Millisecond {
		t.Errorf("plan limits warm p95 = %v, exceeds 50ms", p)
	}

	forecastCold := sampleCleared(s, client, t, "/api/admin/forecast", 20)
	if p := percentile95(forecastCold); p > 100*time.Millisecond {
		t.Errorf("forecast cold p95 = %v, exceeds 100ms", p)
	} else {
		t.Logf("forecast cold p95 = %v (target 100ms)", p)
	}
	forecastWarm := samplePath(client, t, "/api/admin/forecast", 20)
	if p := percentile95(forecastWarm); p > 50*time.Millisecond {
		t.Errorf("forecast warm p95 = %v, exceeds 50ms", p)
	}

	// Last, because the writer rows are not part of the measured fixture.
	assertThreeTabFlight(t, store, s, client, now)
}

// assertThreeTabFlight proves one computation per identical key under three
// concurrent tab requests while a writer keeps appending, and that the writer
// queue drops nothing under that read load.
func assertThreeTabFlight(t *testing.T, store *usage.Store, s *Server, client *http.Client, now time.Time) {
	t.Helper()
	clearInsightCache(s)

	var builds atomic.Int64
	insightSectionHook = func(section string) error {
		if section == "overview" {
			builds.Add(1)
		}
		return nil
	}
	defer func() { insightSectionHook = nil }()

	before := store.Stats()
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			store.Record(usage.Event{
				Time: now, AccountID: "writer", Provider: "writer", Model: "writer",
				Status: 200, Outcome: string(usage.OutcomeOK),
				UsageState: string(usage.UsageStateReported),
				InputTok:   1, OutputTok: 1, LatencyMS: 3,
			})
			if i%50 == 0 {
				store.FlushNow()
			}
		}
	}()

	path := insightBudgetBase + sectionPath("overview", now.Add(-24*time.Hour), now)
	var tabs sync.WaitGroup
	for i := 0; i < 3; i++ {
		tabs.Add(1)
		go func() {
			defer tabs.Done()
			resp, err := client.Get(path)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("tab status = %d", resp.StatusCode)
			}
		}()
	}
	tabs.Wait()
	close(stop)
	writer.Wait()
	store.FlushNow()

	if n := builds.Load(); n != 1 {
		t.Errorf("3-tab identical key built %d times, want 1 shared computation", n)
	}
	after := store.Stats()
	if after.DroppedEvents != before.DroppedEvents ||
		after.DroppedQuota != before.DroppedQuota ||
		after.DroppedQuotaWindows != before.DroppedQuotaWindows ||
		after.DroppedRows != before.DroppedRows {
		t.Errorf("writer drops during 3-tab read: before=%+v after=%+v", before, after)
	}
}

func seedInsightBudgetFixture(t *testing.T, store *usage.Store, now time.Time) {
	t.Helper()
	providers := []string{"codex", "openai", "xai", "zai", "opencode-go", "tinygrad", "grok", "local", "cursor"}
	const perProvider = 5
	toolNames := make([]string, 30)
	for i := range toolNames {
		toolNames[i] = fmt.Sprintf("tool_%02d", i)
	}

	const days = 40
	const perDay = 2500
	ttft := func(i int) *int64 {
		v := int64(10 + i%400)
		return &v
	}
	gen := func(i int) *int64 {
		v := int64(250 + i%5000)
		return &v
	}
	idx := 0
	for d := days - 1; d >= 0; d-- {
		day := now.Add(-time.Duration(d) * 24 * time.Hour)
		dayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		for i := 0; i < perDay; i++ {
			idx++
			ev := usage.Event{
				Time:      dayStart.Add(time.Duration(i) * (24 * time.Hour / perDay)),
				AccountID: fmt.Sprintf("acct_%d", idx%5),
				Provider:  providers[idx%len(providers)],
				Model:     fmt.Sprintf("model-%d", idx%perProvider),
				Status:    200,
				InputTok:  int64(100 + idx%500),
				OutputTok: int64(10 + idx%200),
				CachedTok: int64(idx % 50),
				LatencyMS: int64(50 + idx%3000),
			}
			switch {
			case idx%10 == 0:
				ev.Status = 499
				ev.Outcome = string(usage.OutcomeCancelled)
				ev.UsageState = string(usage.UsageStateReported)
				ev.ErrorKind = "cancel"
			case idx%25 == 0:
				ev.Status = 429
				ev.Outcome = string(usage.OutcomeRejected)
				ev.UsageState = string(usage.UsageStateNotApplicable)
				ev.ErrorCode = usage.CodeKeyRateLimited
			case idx%13 == 0:
				ev.Status = 502
				ev.Outcome = string(usage.OutcomeError)
				ev.ErrorKind = "transient"
			default:
				ev.Outcome = string(usage.OutcomeOK)
				ev.UsageState = string(usage.UsageStateReported)
				ev.Stream = idx%10 != 0
			}
			switch idx % 5 {
			case 0, 1, 2:
				ev.FirstTokenMS = ttft(idx)
				ev.GenerationMS = gen(idx)
			case 3:
				// Pre-v7 row shape: only the legacy ttft column was written.
				ev.TTFTMS = int64(10 + idx%400)
			default:
				// Missing timing stays missing; it is not a zero measurement.
			}
			if idx%2 == 0 {
				n := 1 + idx%3
				calls := make([]usage.ToolUse, 0, n)
				seen := make(map[string]bool, n)
				for k := 0; k < n; k++ {
					name := toolNames[(idx+k*7)%len(toolNames)]
					if seen[name] {
						continue
					}
					seen[name] = true
					calls = append(calls, usage.ToolUse{Name: name, Calls: 1 + k})
				}
				ev.Tools = calls
				for _, c := range calls {
					ev.ToolCalls += c.Calls
				}
			}
			store.Record(ev)
			if i%300 == 0 {
				store.FlushNow()
			}
		}
		store.FlushNow()
	}

	// 50k quota observations: 5 accounts, two windows, 30 days, with the
	// ±1 s reset drift the dedup and boundary code must absorb.
	accounts := []string{"q0", "q1", "q2", "q3", "q4"}
	keys := []struct {
		key   string
		label string
		secs  int64
	}{{"5h", "5 hour", 18000}, {"weekly", "Weekly", 604800}}
	start := now.Add(-29 * 24 * time.Hour)
	step := (29 * 24 * time.Hour) / 5000
	for i := 0; i < 5000; i++ {
		at := start.Add(time.Duration(i) * step)
		snaps := make([]usage.QuotaWindowSnapshot, 0, len(accounts)*len(keys))
		for _, acct := range accounts {
			for k, win := range keys {
				windowStart := at.Truncate(time.Duration(win.secs) * time.Second)
				reset := windowStart.Add(time.Duration(win.secs) * time.Second)
				if i%2 == 1 {
					reset = reset.Add(time.Second)
				}
				pct := math.Mod(float64(i)*3.3+float64(k*10), 100)
				snaps = append(snaps, usage.QuotaWindowSnapshot{
					TS: at, AccountID: acct, Provider: "codex",
					Key: win.key, Label: win.label, PercentUsed: pct,
					WindowSeconds: win.secs, ResetsAt: &reset,
				})
			}
		}
		store.RecordQuotaWindows(snaps)
		if i%100 == 0 {
			store.FlushNow()
		}
	}
	store.FlushNow()
}

var insightBudgetBase string

func requestPath(client *http.Client, t *testing.T, path string) time.Duration {
	t.Helper()
	start := time.Now()
	resp, err := client.Get(insightBudgetBase + path)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s = %d", path, resp.StatusCode)
	}
	return time.Since(start)
}

func sectionPath(section string, from, to time.Time) string {
	return fmt.Sprintf("/api/admin/insights/%s?from=%d&to=%d", section, from.Unix(), to.Unix())
}

func sampleCold(s *Server, client *http.Client, t *testing.T, section string, d time.Duration, now time.Time, n int) []time.Duration {
	t.Helper()
	// Warm SQLite pages, prepared statements and one-time Go setup, then
	// clear the app memo so every measured call is a miss.
	clearInsightCache(s)
	pre := now.Add(-time.Second)
	requestPath(client, t, sectionPath(section, pre.Add(-d), pre))
	out := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		clearInsightCache(s)
		to := now.Add(-time.Duration(i+2) * time.Second)
		from := to.Add(-d)
		out = append(out, requestPath(client, t, sectionPath(section, from, to)))
	}
	return out
}

func sampleRange(client *http.Client, t *testing.T, section string, from, to time.Time, n int) []time.Duration {
	t.Helper()
	out := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		f := from.Add(-time.Duration(i) * time.Second)
		out = append(out, requestPath(client, t, sectionPath(section, f, to)))
	}
	return out
}

func sampleWarm(client *http.Client, t *testing.T, section string, d time.Duration, now time.Time, n int) []time.Duration {
	t.Helper()
	to := now
	path := sectionPath(section, to.Add(-d), to)
	// Populate the key first; the measured calls are all warm hits.
	requestPath(client, t, path)
	return samplePath(client, t, path, n)
}

func samplePath(client *http.Client, t *testing.T, path string, n int) []time.Duration {
	t.Helper()
	out := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, requestPath(client, t, path))
	}
	return out
}

func sampleCleared(s *Server, client *http.Client, t *testing.T, path string, n int) []time.Duration {
	t.Helper()
	// Warm the DB and handlers once before the measured cold misses.
	clearInsightCache(s)
	requestPath(client, t, path)
	out := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		clearInsightCache(s)
		out = append(out, requestPath(client, t, path))
	}
	return out
}

func clearInsightCache(s *Server) {
	c := s.insightSectionCache()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]*insightCacheEntry)
	c.order = nil
	c.bytes = 0
}

func percentile95(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	return sorted[idx]
}
