package usage

import (
	"context"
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

// A stale, low-sample window still reports its newest observation and a low
// confidence instead of pretending the snapshot is current.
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
	// The projection is anchored at the observation, not at wall-clock now,
	// so a stale snapshot cannot claim a fresh depletion time.
	if w.HoursToFull == nil || *w.HoursToFull != 44 {
		t.Errorf("hours_to_full = %v, want 44", w.HoursToFull)
	}
	if w.ProjectedFullAt == nil || !w.ProjectedFullAt.Equal(now.Add(15*time.Hour)) {
		t.Errorf("projected_full_at = %v, want last sample + 44h", w.ProjectedFullAt)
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
	if len(plan.Cycles) != 3 {
		t.Fatalf("cycles = %+v, want the 3 completed cycles", plan.Cycles)
	}
	earliest := plan.Cycles[len(plan.Cycles)-1]
	if !earliest.StartTS.Equal(now.Add(-144*time.Hour)) || !earliest.EndTS.Equal(now.Add(-96*time.Hour)) {
		t.Errorf("earliest cycle = %v..%v, want -144h..-96h", earliest.StartTS, earliest.EndTS)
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
