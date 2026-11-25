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

