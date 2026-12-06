package usage

import (
	"context"
	"strings"
	"testing"
	"time"
)

// insertQuotaRow writes one polled window sample straight to the table.
func insertQuotaRow(t *testing.T, s *Store, ts time.Time, account, provider, key, label string, pct float64, secs int64, resets *time.Time) {
	t.Helper()
	var resetArg any
	if resets != nil {
		resetArg = resets.Unix()
	}
	if _, err := s.db.Exec(`INSERT INTO quota_windows
		(ts, account_id, provider, window_key, window_label, percent_used, window_seconds, resets_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		ts.Unix(), account, provider, key, label, pct, secs, resetArg); err != nil {
		t.Fatal(err)
	}
}

// A steady burn projects a time-to-full from the fitted slope.
func TestForecastSteadyBurn(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	start := now.Add(-9 * time.Hour)
	for i := 0; i < 10; i++ {
		insertQuotaRow(t, s, start.Add(time.Duration(i)*time.Hour), "acct", "codex",
			"weekly", "Weekly", 5+float64(i)*5, 604800, nil)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("forecast = %+v, want 1 window", windows)
	}
	w := windows[0]
	if w.WindowKey != "weekly" || w.PercentUsed != 50 {
		t.Errorf("window = %+v", w)
	}
	if w.SlopePerHour != 5 {
		t.Errorf("slope = %v, want 5", w.SlopePerHour)
	}
	if w.HoursToFull == nil || *w.HoursToFull != 10 {
		t.Errorf("hours_to_full = %v, want 10", w.HoursToFull)
	}
	if w.Confidence != "high" || w.Samples != 10 {
		t.Errorf("confidence/samples = %s/%d, want high/10", w.Confidence, w.Samples)
	}
	if w.ProjectedFullAt == nil || !w.ProjectedFullAt.Equal(now.Add(10*time.Hour)) {
		t.Errorf("projected_full_at = %v, want %v", w.ProjectedFullAt, now.Add(10*time.Hour))
	}
	if !w.LastSeenTS.Equal(now) {
		t.Errorf("last_seen_ts = %v, want %v", w.LastSeenTS, now)
	}
	if w.ResetsBeforeFull {
		t.Errorf("resets_before_full = true on a window with no reset instant")
	}
}

// A projection that lands after the known reset instant is not depletion of
// the current cycle: no hours/projected time, an explicit state instead.
func TestForecastResetsBeforeFull(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	reset := now.Add(5 * time.Hour)
	for i, pct := range []float64{10, 12, 14} {
		insertQuotaRow(t, s, now.Add(time.Duration(i-2)*time.Hour), "acct", "codex",
			"weekly", "Weekly", pct, 604800, &reset)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("forecast = %+v", windows)
	}
	w := windows[0]
	if w.SlopePerHour != 2 || w.PercentUsed != 14 {
		t.Fatalf("window = %+v, want 14%% at 2/h", w)
	}
	if !w.ResetsBeforeFull {
		t.Errorf("resets_before_full = false, want true (43h to full, reset in 5h)")
	}
	if w.HoursToFull != nil || w.ProjectedFullAt != nil {
		t.Errorf("depletion reported despite early reset: hours=%v at=%v", w.HoursToFull, w.ProjectedFullAt)
	}
	if !w.LastSeenTS.Equal(now) || w.ResetsAt == nil || !w.ResetsAt.Equal(reset) {
		t.Errorf("evidence = last_seen %v reset %v", w.LastSeenTS, w.ResetsAt)
	}
}

// A stale, low-sample window still reports its newest observation but never
// projects from it: the snapshot is older than the ten-minute horizon and
// two observations are below the three-sample floor.
func TestForecastStaleLowSample(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	insertQuotaRow(t, s, now.Add(-30*time.Hour), "acct", "zai", "weekly", "Weekly", 10, 604800, nil)
	insertQuotaRow(t, s, now.Add(-29*time.Hour), "acct", "zai", "weekly", "Weekly", 12, 604800, nil)
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("forecast = %+v", windows)
	}
	w := windows[0]
	if w.Confidence != "low" || w.Samples != 2 {
		t.Errorf("confidence/samples = %s/%d, want low/2", w.Confidence, w.Samples)
	}
	if !w.LastSeenTS.Equal(now.Add(-29 * time.Hour)) {
		t.Errorf("last_seen_ts = %v, want the newest (stale) sample", w.LastSeenTS)
	}
	// A snapshot this old cannot claim a depletion time.
	if w.ProjectionStatus != ProjectionStale {
		t.Errorf("projection status = %q, want %q", w.ProjectionStatus, ProjectionStale)
	}
	if w.HoursToFull != nil || w.ProjectedFullAt != nil {
		t.Errorf("stale window projected hours=%v at=%v", w.HoursToFull, w.ProjectedFullAt)
	}
}

// A reset (a large drop, or the reset instant moving) restarts the fit; the
// post-reset samples drive the projection.
func TestForecastExcludesResetJump(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	base := now.Add(-5 * time.Hour)
	rows := []float64{10, 40, 60}
	for i, pct := range rows {
		insertQuotaRow(t, s, base.Add(time.Duration(i)*time.Hour), "acct", "codex",
			"weekly", "Weekly", pct, 604800, nil)
	}
	// Reset: usage drops back to zero, then climbs 7.5/hour.
	for i, pct := range []float64{0, 15, 30} {
		insertQuotaRow(t, s, base.Add(time.Duration(3+i)*time.Hour), "acct", "codex",
			"weekly", "Weekly", pct, 604800, nil)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("forecast = %+v", windows)
	}
	w := windows[0]
	if w.Samples != 3 || w.Since != base.Add(3*time.Hour) {
		t.Errorf("cycle = %d samples from %v, want the post-reset window", w.Samples, w.Since)
	}
	if w.SlopePerHour != 15 {
		t.Errorf("slope = %v, want 15 (30 points over 2h)", w.SlopePerHour)
	}
	if w.HoursToFull == nil || *w.HoursToFull != round2(70.0/15) {
		t.Errorf("hours_to_full = %v", w.HoursToFull)
	}

	// Same rule for the reset instant moving forward with a small drop.
	reset1 := now.Add(-2 * time.Hour)
	reset2 := now.Add(6 * time.Hour)
	insertQuotaRow(t, s, now.Add(-3*time.Hour), "acct2", "claude", "5h", "5-hour", 40, 18000, &reset1)
	insertQuotaRow(t, s, now.Add(-time.Hour), "acct2", "claude", "5h", "5-hour", 39, 18000, &reset2)
	windows, err = s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, win := range windows {
		if win.AccountID == "acct2" && win.Samples != 1 {
			t.Errorf("reset-advance cycle = %d samples, want 1", win.Samples)
		}
	}
}

// A flat window has no time-to-full: the slope is not positive.
func TestForecastFlatline(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		insertQuotaRow(t, s, now.Add(-time.Duration(4-i)*time.Hour), "acct", "zai",
			"weekly", "Weekly", 42, 604800, nil)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("forecast = %+v", windows)
	}
	w := windows[0]
	if w.SlopePerHour != 0 || w.HoursToFull != nil || w.ProjectedFullAt != nil {
		t.Errorf("flatline = %+v, want no projection", w)
	}
	if w.Confidence != "low" {
		t.Errorf("confidence = %q, want low (4 samples)", w.Confidence)
	}
}

// The plan-limit timeline reads the quota retention horizon, not the
// forecast's 48h slope window, so several resets stay visible.
func TestPlanLimitHistorySpansRetention(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	rows := []struct {
		ago time.Duration
		pct float64
	}{
		{-144 * time.Hour, 10}, {-120 * time.Hour, 60}, // cycle 1
		{-96 * time.Hour, 0}, {-72 * time.Hour, 60}, // cycle 2
		{-48 * time.Hour, 0}, {-24 * time.Hour, 60}, // cycle 3
		{-20 * time.Hour, 0}, {-1 * time.Hour, 20}, // current
	}
	for _, r := range rows {
		insertQuotaRow(t, s, now.Add(r.ago), "acct", "codex", "weekly", "Weekly", r.pct, 604800, nil)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 2 {
		t.Fatalf("cycles = %+v, want the 2 completed cycles inside the horizon (the first edge is partial)", plan.Cycles)
	}
	earliest := plan.Cycles[len(plan.Cycles)-1]
	if !earliest.StartTS.Equal(now.Add(-96*time.Hour)) || !earliest.EndTS.Equal(now.Add(-48*time.Hour)) {
		t.Errorf("earliest cycle = %v..%v, want -96h..-48h", earliest.StartTS, earliest.EndTS)
	}
	if earliest.PeakPercent != 60 {
		t.Errorf("earliest peak = %v, want 60", earliest.PeakPercent)
	}
	if len(plan.Windows) != 1 {
		t.Fatalf("windows = %+v", plan.Windows)
	}
	if got := plan.Windows[0].SinceTS; !got.Equal(now.Add(-20 * time.Hour)) {
		t.Errorf("current cycle since = %v, want -20h", got)
	}
	if plan.Windows[0].PercentUsed != 20 || plan.Windows[0].Observations != 2 {
		t.Errorf("current window = %+v", plan.Windows[0])
	}
	if PlanHistoryRange() != quotaRetention || PlanHistoryRange() <= ForecastHistory {
		t.Errorf("plan range = %v, want quota retention (%v) beyond the forecast window", PlanHistoryRange(), quotaRetention)
	}
}

// quotaHistoryRowAt builds one fixed-window observation for the boundary
// predicate.
func quotaHistoryRowAt(ts time.Time, pct float64, secs int64, reset *time.Time) quotaHistoryRow {
	return quotaHistoryRow{TS: ts, PercentUsed: pct, WindowSeconds: secs, ResetsAt: reset}
}

func TestQuotaBoundaryFixtures(t *testing.T) {
	base := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	plus := func(d time.Duration) *time.Time { v := base.Add(d); return &v }
	cases := []struct {
		name string
		prev quotaHistoryRow
		cur  quotaHistoryRow
		secs int64
		want bool
	}{
		{
			name: "one-second reset wobble",
			prev: quotaHistoryRowAt(base.Add(-time.Hour), 40, 604800, plus(-time.Hour)),
			cur:  quotaHistoryRowAt(base, 40, 604800, plus(-time.Hour+time.Second)),
			secs: 604800, want: false,
		},
		{
			name: "rolling edge moves but is not a cycle",
			prev: quotaHistoryRowAt(base.Add(-time.Minute), 40, 0, plus(time.Hour)),
			cur:  quotaHistoryRowAt(base, 40, 0, plus(time.Hour+300*time.Second)),
			secs: 0, want: false,
		},
		{
			name: "genuine fixed rollover at the due instant",
			prev: quotaHistoryRowAt(base.Add(-time.Hour), 70, 18000, plus(-30*time.Minute)),
			cur:  quotaHistoryRowAt(base.Add(-29*time.Minute), 2, 18000, plus(150*time.Minute)),
			secs: 18000, want: true,
		},
		{
			name: "large drop without a reset instant",
			prev: quotaHistoryRowAt(base.Add(-time.Hour), 80, 604800, nil),
			cur:  quotaHistoryRowAt(base, 20, 604800, nil),
			secs: 604800, want: true,
		},
		{
			name: "advanced reset observed before the prior reset",
			prev: quotaHistoryRowAt(base.Add(-3*time.Hour), 40, 18000, plus(-2*time.Hour)),
			cur:  quotaHistoryRowAt(base.Add(-3*time.Hour-time.Minute), 40, 18000, plus(6*time.Hour)),
			secs: 18000, want: false,
		},
		{
			name: "new reset is not after the observation",
			prev: quotaHistoryRowAt(base.Add(-time.Hour), 40, 604800, plus(-time.Hour)),
			cur:  quotaHistoryRowAt(base, 40, 604800, plus(-time.Second)),
			secs: 604800, want: false,
		},
		{
			name: "duration change is never a boundary",
			prev: quotaHistoryRowAt(base.Add(-time.Hour), 80, 604800, plus(-time.Hour)),
			cur:  quotaHistoryRowAt(base, 0, 86400, plus(6*time.Hour)),
			secs: 604800, want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quotaBoundary(tc.prev, tc.cur, tc.secs); got != tc.want {
				t.Errorf("boundary = %v, want %v", got, tc.want)
			}
		})
	}
}

// Rolling and unknown windows report percentage evidence and never project a
// depletion time or emit a completed cycle.
func TestForecastRollingAndUnknown(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	for i := 0; i < 5; i++ {
		insertQuotaRow(t, s, now.Add(-time.Duration(5-i)*time.Minute), "acct", "codex",
			"rolling", "Rolling", 10+float64(i)*5, 0, &reset)
		insertQuotaRow(t, s, now.Add(-time.Duration(5-i)*time.Minute), "acct", "codex",
			"mystery", "Mystery", 10+float64(i)*5, 0, nil)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, w := range windows {
		status[w.WindowKey] = w.ProjectionStatus
		if w.HoursToFull != nil || w.ProjectedFullAt != nil || w.ResetsBeforeFull {
			t.Errorf("%s projected %v/%v/%v", w.WindowKey, w.HoursToFull, w.ProjectedFullAt, w.ResetsBeforeFull)
		}
	}
	if status["rolling"] != string(WindowKindRolling) || status["mystery"] != string(WindowKindUnknown) {
		t.Errorf("statuses = %v, want rolling/unknown", status)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 0 {
		t.Errorf("rolling/unknown cycles = %+v, want none", plan.Cycles)
	}
	for _, w := range plan.Windows {
		if w.Kind == WindowKindFixed {
			t.Errorf("durationless window %q classified fixed", w.WindowKey)
		}
	}
}

// Cycle traffic includes cancels with a separate subtotal, excludes rejected
// pre-pool rows and WS connection records, and stays with the matching
// provider when two providers share an account ID.
func TestPlanCycleTrafficCancelsAndProvider(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	rows := []struct {
		ago time.Duration
		pct float64
	}{{-3 * time.Hour, 60}, {-2 * time.Hour, 0}, {-time.Hour, 60}, {0, 0}}
	for _, r := range rows {
		insertQuotaRow(t, s, now.Add(r.ago), "acct", "codex", "weekly", "Weekly", r.pct, 604800, nil)
	}
	start, end := now.Add(-2*time.Hour), now
	inCycle := start.Add(10 * time.Minute)
	events := []Event{
		{Time: inCycle, AccountID: "acct", Provider: "codex", Status: 200, InputTok: 10, OutputTok: 5},
		{Time: inCycle.Add(time.Minute), AccountID: "acct", Provider: "codex", Status: 499, ErrorKind: "cancel", InputTok: 2, OutputTok: 1},
		{Time: inCycle.Add(2 * time.Minute), AccountID: "acct", Provider: "codex", Status: 200, Outcome: "rejected", InputTok: 100, OutputTok: 100},
		{Time: inCycle.Add(3 * time.Minute), AccountID: "acct", Provider: "codex", Face: "responses-ws", Status: 200},
		{Time: inCycle.Add(4 * time.Minute), AccountID: "acct", Provider: "zai", Status: 200, InputTok: 50, OutputTok: 50},
	}
	for _, e := range events {
		s.Record(e)
	}
	s.FlushNow()

	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 1 {
		t.Fatalf("cycles = %+v, want 1", plan.Cycles)
	}
	c := plan.Cycles[0]
	if !c.StartTS.Equal(start) || !c.EndTS.Equal(end) {
		t.Errorf("cycle span = %v..%v, want %v..%v", c.StartTS, c.EndTS, start, end)
	}
	if c.Requests != 1 || c.InputTokens != 10 || c.OutputTokens != 5 {
		t.Errorf("legacy traffic = %d/%d/%d, want 1/10/5 (cancels excluded)", c.Requests, c.InputTokens, c.OutputTokens)
	}
	if c.CancelledRequests != 1 || c.CancelledInputTokens != 2 || c.CancelledOutputTokens != 1 {
		t.Errorf("cancel subtotal = %d/%d/%d, want 1/2/1", c.CancelledRequests, c.CancelledInputTokens, c.CancelledOutputTokens)
	}
}

// A schedule change cuts the series: no cycle spans two window lengths.
func TestPlanLimitScheduleChangeSplits(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, r := range []struct {
		ago  time.Duration
		pct  float64
		secs int64
	}{
		{-6 * time.Hour, 60, 86400},
		{-4 * time.Hour, 0, 86400},
		{-2 * time.Hour, 60, 604800},
		{0, 0, 604800},
	} {
		insertQuotaRow(t, s, now.Add(r.ago), "acct", "codex", "weekly", "Weekly", r.pct, r.secs, nil)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 0 {
		t.Errorf("cycles across a schedule change = %+v, want none", plan.Cycles)
	}
	if len(plan.Windows) != 1 || plan.Windows[0].WindowSeconds != 604800 ||
		plan.Windows[0].Kind != WindowKindFixed {
		t.Errorf("window = %+v", plan.Windows)
	}
}

// Repeated durationless observations whose reset instant walks forward by
// 300s are still a rolling window: no cycle, no fixed kind, no projection.
func TestForecastDurationlessRepeatedMovingReset(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		reset := now.Add(time.Duration(i) * 300 * time.Second).Add(time.Hour)
		insertQuotaRow(t, s, now.Add(-time.Duration(5-i)*time.Minute), "acct", "claude",
			"five_hour", "Five hour", 10+float64(i)*8, 0, &reset)
	}
	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("windows = %+v, want 1", windows)
	}
	w := windows[0]
	if w.Kind == WindowKindFixed || w.HoursToFull != nil || w.ProjectedFullAt != nil || w.ResetsBeforeFull {
		t.Errorf("durationless moving reset projected: kind %q hours %v at %v before %v",
			w.Kind, w.HoursToFull, w.ProjectedFullAt, w.ResetsBeforeFull)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 0 {
		t.Errorf("durationless cycles = %+v, want none", plan.Cycles)
	}
}

// Duplicate seconds collapse to the newest stored row, and an older timestamp
// inserted last cannot rewrite the series backwards.
func TestQuotaDuplicateAndOutOfOrderRows(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	insertQuotaRow(t, s, now.Add(-30*time.Minute), "acct", "codex", "weekly", "Weekly", 80, 604800, nil)
	for _, pct := range []float64{90, 20} {
		// The production write path upserts one row per (identity, second):
		// two clock-identical reports keep the last write, not two rows.
		if _, err := s.db.Exec(`INSERT INTO quota_windows
			(ts, account_id, provider, window_key, window_label, percent_used, window_seconds)
			VALUES (?,?,?,?,?,?,?)
			ON CONFLICT(account_id, provider, window_key, ts) DO UPDATE SET
			  percent_used = excluded.percent_used`,
			now.Add(-10*time.Minute).Unix(), "acct", "codex", "weekly", "Weekly", pct, 604800); err != nil {
			t.Fatal(err)
		}
	}
	insertQuotaRow(t, s, now.Add(-20*time.Minute), "acct", "codex", "weekly", "Weekly", 95, 604800, nil)

	windows, err := s.Forecast(context.Background(), now, now.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 || windows[0].PercentUsed != 20 {
		t.Fatalf("latest = %+v, want 20 from the greatest rowid at the newest second", windows)
	}
	if !windows[0].LastSeenTS.Equal(now.Add(-10 * time.Minute)) {
		t.Errorf("last seen = %v, want newest second", windows[0].LastSeenTS)
	}
}

// Only fully evidenced reset-to-reset spans are completed cycles; the first
// and last partial edges never produce one.
func TestPlanLimitPartialEdges(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 24, h, m, 0, 0, time.UTC) }
	reset := func(h, m int) *time.Time { v := at(h, m); return &v }
	rows := []struct {
		ts   time.Time
		pct  float64
		next *time.Time
	}{
		{at(9, 0), 50, reset(10, 0)},   // first partial edge
		{at(10, 5), 5, reset(11, 0)},   // boundary, cycle starts
		{at(10, 30), 40, reset(11, 0)}, // inside cycle
		{at(11, 5), 5, reset(12, 0)},   // boundary, cycle ends
		{at(11, 30), 20, reset(12, 0)}, // last partial edge
	}
	for _, r := range rows {
		insertQuotaRow(t, s, r.ts, "acct", "codex", "hourly", "Hourly", r.pct, 3600, r.next)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 1 {
		t.Fatalf("cycles = %+v, want exactly the fully bounded span", plan.Cycles)
	}
	c := plan.Cycles[0]
	if !c.StartTS.Equal(at(10, 5)) || !c.EndTS.Equal(at(11, 5)) {
		t.Errorf("cycle span = %v..%v, want 10:05..11:05", c.StartTS, c.EndTS)
	}
	if len(plan.Windows) != 1 || !plan.Windows[0].SinceTS.Equal(at(11, 5)) {
		t.Errorf("current window = %+v, want since 11:05 (last boundary)", plan.Windows)
	}
}

// A poll gap longer than the window keeps the span partial: no cycle claims
// traffic that may belong to an unobserved reset.
func TestPlanLimitObservationGapIsPartial(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 24, h, m, 0, 0, time.UTC) }
	reset := func(h, m int) *time.Time { v := at(h, m); return &v }
	for _, r := range []struct {
		ts   time.Time
		pct  float64
		next *time.Time
	}{
		{at(8, 0), 50, reset(9, 0)},
		{at(9, 5), 5, reset(10, 0)},
		{at(9, 10), 5, reset(10, 0)},
		{at(10, 5), 5, reset(11, 0)}, // 55-minute gap inside a 1h window: not gapped
		{at(11, 5), 5, reset(12, 0)}, // boundaries at 9:05, 10:05 and 11:05
	} {
		insertQuotaRow(t, s, r.ts, "acct", "codex", "hourly", "Hourly", r.pct, 3600, r.next)
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 2 {
		t.Fatalf("cycles = %+v, want 2 within the observed span", plan.Cycles)
	}

	// A two-hour gap skips at least one unobserved boundary.
	s2 := openStore(t, Options{})
	for _, r := range []struct {
		ts   time.Time
		pct  float64
		next *time.Time
	}{
		{at(6, 0), 50, reset(7, 0)},
		{at(7, 5), 5, reset(8, 0)},
		{at(10, 5), 5, reset(11, 0)},
		{at(11, 5), 5, reset(12, 0)},
	} {
		insertQuotaRow(t, s2, r.ts, "acct", "codex", "hourly", "Hourly", r.pct, 3600, r.next)
	}
	plan, err = s2.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	// The 3h gap span is partial; the post-gap span is fully observed and is
	// the only completed cycle.
	if len(plan.Cycles) != 1 || !plan.Cycles[0].StartTS.Equal(at(10, 5)) {
		t.Errorf("gapped cycles = %+v, want only 10:05..11:05", plan.Cycles)
	}
}

// Cycle traffic issues exactly one query per distinct account, however many
// cycles that account has, and the query is served by idx_requests_account.
func TestPlanCycleTrafficOneIndexedQueryPerAccount(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 24, h, m, 0, 0, time.UTC) }
	reset := func(h, m int) *time.Time { v := at(h, m); return &v }
	// Three accounts, two completed cycles each.
	for _, account := range []string{"a", "b", "c"} {
		for _, r := range []struct {
			ts   time.Time
			pct  float64
			next *time.Time
		}{
			{at(7, 0), 50, reset(8, 0)},
			{at(8, 5), 5, reset(9, 0)},
			{at(9, 5), 5, reset(10, 0)},
			{at(10, 5), 5, reset(11, 0)},
		} {
			insertQuotaRow(t, s, r.ts, account, "codex", "hourly", "Hourly", r.pct, 3600, r.next)
		}
	}
	s.Record(Event{Time: at(8, 30), AccountID: "a", Provider: "codex", Status: 200, InputTok: 1})
	s.FlushNow()

	var accounts []string
	cycleTrafficQueryHook = func(account string) { accounts = append(accounts, account) }
	t.Cleanup(func() { cycleTrafficQueryHook = nil })
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cycles) != 6 {
		t.Fatalf("cycles = %d, want 6", len(plan.Cycles))
	}
	if len(accounts) != 3 {
		t.Fatalf("queries = %v, want one per distinct account (3)", accounts)
	}
	seen := map[string]bool{}
	for _, a := range accounts {
		if seen[a] {
			t.Errorf("account %q queried twice", a)
		}
		seen[a] = true
	}

	rows, err := s.db.Query(`EXPLAIN QUERY PLAN
		SELECT ts, provider, face, status, error_kind, outcome, input_tokens, output_tokens
		FROM requests WHERE account = ? AND ts >= ? AND ts < ?
		ORDER BY ts ASC`, "a", at(8, 0).UnixMilli(), at(10, 0).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	detail := ""
	for rows.Next() {
		var id, parent, notused int
		var d string
		if err := rows.Scan(&id, &parent, &notused, &d); err != nil {
			t.Fatal(err)
		}
		detail += d + "\n"
	}
	if !strings.Contains(detail, "idx_requests_account") {
		t.Errorf("plan does not use idx_requests_account:\n%s", detail)
	}
}

// A window missing from three polls is removed from current evidence and
// announced; a later poll re-adds it and restores the current window.
func TestPlanLimitMissingAndReAdd(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	s := openStore(t, Options{Now: func() time.Time { return now }})
	weekly := func(ts time.Time) QuotaWindowSnapshot {
		return QuotaWindowSnapshot{TS: ts, CapturedAt: ts, AccountID: "acct",
			Provider: "codex", Key: "weekly", Label: "Weekly", PercentUsed: 40, WindowSeconds: 604800}
	}
	daily := func(ts time.Time) QuotaWindowSnapshot {
		return QuotaWindowSnapshot{TS: ts, CapturedAt: ts, AccountID: "acct",
			Provider: "codex", Key: "daily", Label: "Daily", PercentUsed: 10, WindowSeconds: 86400}
	}
	base := now.Add(-time.Hour)
	s.RecordQuotaWindows([]QuotaWindowSnapshot{weekly(base), daily(base)})
	s.FlushNow()
	for i := 1; i <= 3; i++ {
		ts := base.Add(time.Duration(i) * 2 * time.Minute)
		s.RecordQuotaWindows([]QuotaWindowSnapshot{daily(ts)})
		s.FlushNow()
	}
	plan, err := s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range plan.Windows {
		if w.WindowKey == "weekly" {
			t.Errorf("removed weekly window still current: %+v", w)
		}
	}
	removed := false
	for _, ev := range plan.Events {
		if ev.WindowKey == "weekly" && ev.Kind == "window_removed" {
			removed = true
		}
	}
	if !removed {
		t.Errorf("no window_removed event: %+v", plan.Events)
	}

	readd := base.Add(10 * time.Minute)
	s.RecordQuotaWindows([]QuotaWindowSnapshot{weekly(readd)})
	s.FlushNow()
	plan, err = s.PlanLimitHistory(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range plan.Windows {
		if w.WindowKey == "weekly" {
			found = true
			if !w.LastSeenTS.Equal(readd) {
				t.Errorf("re-added last seen = %v, want %v", w.LastSeenTS, readd)
			}
		}
	}
	if !found {
		t.Errorf("re-added weekly window missing: %+v", plan.Windows)
	}
	added := false
	for _, ev := range plan.Events {
		if ev.WindowKey == "weekly" && ev.Kind == "window_added" {
			added = true
		}
	}
	if !added {
		t.Errorf("no window_added event after re-add: %+v", plan.Events)
	}
}
