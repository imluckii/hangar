package usage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func quotaWindowCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM quota_windows").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Polled provider windows persist with their upstream key and label, survive
// a restart, and keep the reset instant in unix seconds.
func TestQuotaWindowsPersistWithLabels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.db")
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	opts := Options{Now: clock}

	s := openAt(t, path, opts)
	reset := now.Add(6 * time.Hour)
	s.RecordQuotaWindows([]QuotaWindowSnapshot{
		{TS: now, AccountID: "go", Provider: "opencode-go", Key: "rolling", Label: "Rolling",
			PercentUsed: 3, WindowSeconds: 0, ResetsAt: &reset},
		{TS: now, AccountID: "go", Provider: "opencode-go", Key: "weekly", Label: "Weekly",
			PercentUsed: 4, WindowSeconds: 7 * 24 * 3600},
		{TS: now, AccountID: "zai", Provider: "zai", Key: "5-hour", Label: "5-hour window",
			PercentUsed: 6, WindowSeconds: 5 * 3600},
	})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 3 {
		t.Fatalf("rows = %d, want 3", n)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen: the history the pollers kept in memory is still there.
	s = openAt(t, path, opts)
	defer s.Close()
	rows, err := s.QuotaWindowSeries(context.Background(), now.Add(-time.Hour), "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows after restart = %d, want 3", len(rows))
	}
	byKey := make(map[string]QuotaWindowSnapshot, len(rows))
	for _, r := range rows {
		byKey[r.AccountID+"/"+r.Key] = r
	}
	rolling := byKey["go/rolling"]
	if rolling.Label != "Rolling" || rolling.Provider != "opencode-go" || rolling.PercentUsed != 3 {
		t.Errorf("rolling row = %+v", rolling)
	}
	if rolling.ResetsAt == nil || !rolling.ResetsAt.Equal(reset) {
		t.Errorf("rolling resets_at = %v, want %v", rolling.ResetsAt, reset)
	}
	if weekly := byKey["go/weekly"]; weekly.Label != "Weekly" || weekly.WindowSeconds != 7*24*3600 {
		t.Errorf("weekly row = %+v", weekly)
	}
	if zai := byKey["zai/5-hour"]; zai.Label != "5-hour window" || zai.WindowSeconds != 5*3600 {
		t.Errorf("zai row = %+v", zai)
	}

	// Account filter.
	only, err := s.QuotaWindowSeries(context.Background(), now.Add(-time.Hour), "zai", 100)
	if err != nil || len(only) != 1 || only[0].AccountID != "zai" {
		t.Fatalf("account filter = %+v err=%v", only, err)
	}
}

// The 5-minute sampler heartbeat and the poller both write: unchanged values
// inside the dedup window collapse to one row, changed values append, and an
// unchanged row past the window keeps the line alive.
func TestQuotaWindowDedupAndHeartbeat(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Unix(1000, 0).UTC()
	snap := QuotaWindowSnapshot{TS: base, AccountID: "go", Provider: "opencode-go",
		Key: "weekly", Label: "Weekly", PercentUsed: 10, WindowSeconds: 7 * 24 * 3600}

	s.RecordQuotaWindows([]QuotaWindowSnapshot{snap})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 1 {
		t.Fatalf("rows after first = %d, want 1", n)
	}

	dup := snap
	dup.TS = base.Add(30 * time.Second) // poller + sampler seconds apart
	s.RecordQuotaWindows([]QuotaWindowSnapshot{dup})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 1 {
		t.Fatalf("rows after unchanged 30s = %d, want 1", n)
	}

	changed := snap
	changed.TS = base.Add(45 * time.Second)
	changed.PercentUsed = 11
	s.RecordQuotaWindows([]QuotaWindowSnapshot{changed})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 2 {
		t.Fatalf("rows after change = %d, want 2", n)
	}

	heartbeat := changed
	heartbeat.TS = base.Add(5 * time.Minute)
	s.RecordQuotaWindows([]QuotaWindowSnapshot{heartbeat})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 3 {
		t.Fatalf("rows after heartbeat = %d, want 3", n)
	}

	// A stale report from before the newest row never rewrites history.
	stale := snap
	stale.TS = base.Add(10 * time.Second)
	stale.PercentUsed = 99
	s.RecordQuotaWindows([]QuotaWindowSnapshot{stale})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 3 {
		t.Fatalf("rows after stale = %d, want 3", n)
	}
}

// A v4 database (before polled window history) upgrades in place: the table
// appears, the store reaches the current schema version, and no existing
// quota snapshot is touched.
func TestQuotaWindowsMigrationFromV4(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})
	// Simulate the pre-v5 shape: table gone, version back to 4.
	if _, err := s.db.Exec(`DROP TABLE quota_windows`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, Options{})
	defer s.Close()
	if v := userVersionOf(t, s); v != schemaVersionV7 {
		t.Fatalf("user_version = %d, want %d", v, schemaVersionV7)
	}
	// The migrated table accepts a window row.
	s.RecordQuotaWindows([]QuotaWindowSnapshot{{TS: time.Now(), AccountID: "gd",
		Provider: "grok", Key: "weekly", Label: "Weekly", PercentUsed: 40}})
	s.FlushNow()
	if n := quotaWindowCount(t, s); n != 1 {
		t.Fatalf("rows after migration = %d, want 1", n)
	}
}

// Window rows prune on the same 30-day retention as header snapshots.
func TestQuotaWindowsPrune(t *testing.T) {
	s := openStore(t, Options{})
	now := s.now()
	for _, ts := range []time.Time{now.Add(-40 * 24 * time.Hour), now.Add(-time.Hour)} {
		if _, err := s.db.Exec(
			`INSERT INTO quota_windows
			 (ts, account_id, provider, window_key, window_label, percent_used, window_seconds)
			 VALUES (?,?,?,?,?,?,?)`,
			ts.Unix(), "a", "zai", "5-hour", "5-hour window", 10.0, 18000); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.pruneQuotaWindows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1", n)
	}
	if c := quotaWindowCount(t, s); c != 1 {
		t.Fatalf("rows after prune = %d, want 1", c)
	}
}
