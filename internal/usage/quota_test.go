package usage

import (
	"context"
	"testing"
	"time"
)

func quotaCount(t *testing.T, s *Store, account string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(
		"SELECT COUNT(*) FROM quota_snapshots WHERE account_id = ?", account,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQuotaSnapshotDedup(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	snap := QuotaSnapshot{TS: base, AccountID: "a",
		PrimaryUsed: 31.5, PrimaryResetsS: 5400, SecondaryUsed: 4.2, SecondaryResetsS: 90000}

	// First capture always lands.
	s.RecordQuota(snap)
	s.FlushNow()
	if n := quotaCount(t, s, "a"); n != 1 {
		t.Fatalf("rows after first capture = %d, want 1", n)
	}

	// Unchanged and <60s since the last row: skipped.
	dup := snap
	dup.TS = base.Add(30 * time.Second)
	s.RecordQuota(dup)
	s.FlushNow()
	if n := quotaCount(t, s, "a"); n != 1 {
		t.Fatalf("rows after unchanged <60s duplicate = %d, want 1", n)
	}

	// Same percent within the float tolerance still counts as unchanged.
	dup.TS = base.Add(40 * time.Second)
	dup.PrimaryUsed = 31.503
	s.RecordQuota(dup)
	s.FlushNow()
	if n := quotaCount(t, s, "a"); n != 1 {
		t.Fatalf("rows after within-tolerance duplicate = %d, want 1", n)
	}

	// Changed values inside the window: appended.
	changed := snap
	changed.TS = base.Add(45 * time.Second)
	changed.PrimaryUsed = 40
	changed.PrimaryResetsS = 5000
	s.RecordQuota(changed)
	s.FlushNow()
	if n := quotaCount(t, s, "a"); n != 2 {
		t.Fatalf("rows after changed capture = %d, want 2", n)
	}

	// Unchanged but >=60s since the last row (the sampler's heartbeat):
	// appended so lines persist through idle gaps.
	heartbeat := changed
	heartbeat.TS = base.Add(5 * time.Minute)
	s.RecordQuota(heartbeat)
	s.FlushNow()
	if n := quotaCount(t, s, "a"); n != 3 {
		t.Fatalf("rows after >=60s heartbeat = %d, want 3", n)
	}

	// Different accounts never dedup against each other.
	other := snap
	other.AccountID = "b"
	s.RecordQuota(other)
	s.FlushNow()
	if n := quotaCount(t, s, "b"); n != 1 {
		t.Fatalf("rows for account b = %d, want 1", n)
	}
}

func TestQuotaRowsWindowAndOrder(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	for i, acct := range []string{"a", "b", "a", "c"} {
		s.RecordQuota(QuotaSnapshot{
			TS: base.Add(time.Duration(i) * time.Minute), AccountID: acct,
			PrimaryUsed: float64(10 * i), SecondaryUsed: -1,
		})
	}
	s.FlushNow()

	rows, err := s.QuotaRows(context.Background(), base.Add(2*time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows since t+2m = %d, want 2 (got %+v)", len(rows), rows)
	}
	if !rows[0].TS.Before(rows[1].TS) {
		t.Errorf("rows not oldest-first: %+v", rows)
	}
	for _, r := range rows {
		if r.PrimaryUsed < 20 {
			t.Errorf("row inside window filtered wrong: %+v", r)
		}
	}

	// Limit is honored.
	limited, err := s.QuotaRows(context.Background(), base, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limit 1 = %d rows, err %v", len(limited), err)
	}
	if !limited[0].TS.Equal(base.Add(3 * time.Minute)) {
		t.Fatalf("bounded query discarded newest snapshot: %+v", limited)
	}
}

func TestQuotaPrune(t *testing.T) {
	s := openStore(t, Options{})             // Now pinned to epoch
	old := s.now().Add(-40 * 24 * time.Hour) // beyond the 30d retention
	fresh := s.now().Add(-time.Hour)
	for _, ts := range []time.Time{old, fresh} {
		if _, err := s.db.Exec(
			`INSERT INTO quota_snapshots (ts, account_id, primary_used, primary_resets_s, secondary_used, secondary_resets_s)
			 VALUES (?,?,?,?,?,?)`,
			ts.Unix(), "a", 10.0, 0, -1, 0); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.pruneQuota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1", n)
	}
	if c := quotaCount(t, s, "a"); c != 1 {
		t.Fatalf("rows after prune = %d, want 1 (the fresh one)", c)
	}
}

func TestLastSeenByAccount(t *testing.T) {
	s := openStore(t, Options{})
	t1 := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	s.Record(Event{Time: t1, AccountID: "a", Model: "m"})
	s.Record(Event{Time: t2, AccountID: "a", Model: "m"})
	s.Record(Event{Time: t1, AccountID: "b", Model: "m"})
	s.FlushNow()

	seen, err := s.LastSeenByAccount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("seen = %+v, want two accounts", seen)
	}
	if !seen["a"].Equal(t2) {
		t.Errorf("last seen a = %v, want %v (the newest)", seen["a"], t2)
	}
	if !seen["b"].Equal(t1) {
		t.Errorf("last seen b = %v, want %v", seen["b"], t1)
	}
}

// Re-recording the same capture under a newer report timestamp must not add a
// row or move the window's freshness forward.
func TestQuotaWindowRepeatedCaptureKeepsFreshness(t *testing.T) {
	s := openStore(t, Options{})
	captured := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	s.RecordQuotaWindows([]QuotaWindowSnapshot{{
		TS: captured, CapturedAt: captured, AccountID: "acct", Provider: "codex",
		Key: "weekly", Label: "Weekly", PercentUsed: 40, WindowSeconds: 604800,
	}})
	s.FlushNow()

	replay := QuotaWindowSnapshot{
		TS: captured.Add(10 * time.Minute), CapturedAt: captured,
		AccountID: "acct", Provider: "codex", Key: "weekly", Label: "Weekly",
		PercentUsed: 40, WindowSeconds: 604800,
	}
	s.RecordQuotaWindows([]QuotaWindowSnapshot{replay})
	s.FlushNow()

	var count int
	var lastTS int64
	if err := s.db.QueryRow(`SELECT COUNT(*), MAX(ts) FROM quota_windows
		WHERE account_id = 'acct' AND provider = 'codex' AND window_key = 'weekly'`).
		Scan(&count, &lastTS); err != nil {
		t.Fatal(err)
	}
	if count != 1 || lastTS != captured.Unix() {
		t.Errorf("rows/last ts = %d/%d, want 1/%d (same capture)", count, lastTS, captured.Unix())
	}
}

// Two providers reusing one account ID stay separate series; the cycle trailer
// is attributed only to the matching provider.
func TestQuotaWindowProviderIdentity(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, prov := range []string{"codex", "zai"} {
		s.RecordQuotaWindows([]QuotaWindowSnapshot{{
			TS: base, CapturedAt: base, AccountID: "shared", Provider: prov,
			Key: "weekly", Label: "Weekly", PercentUsed: 10, WindowSeconds: 604800,
		}})
	}
	s.FlushNow()
	rows, err := s.QuotaWindowSeries(context.Background(), base.Add(-time.Hour), "shared", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want one per provider", rows)
	}
}
