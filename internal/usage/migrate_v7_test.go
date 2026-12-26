package usage

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// migrationOptions is how the app opens the store in production: the
// config's 30-day request retention, on a pinned clock. Every fixture in
// this file is placed relative to that clock, inside both retention windows
// (requests sweep by Options.Retention; quota tables prune on their own
// fixed 30 days at every Open). A fixture with an absolute date aged past
// those windows by calendar and turned this file red a month after it was
// written; a pinned clock cannot age.
func migrationOptions() (Options, time.Time) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	return Options{
		Retention: 30 * 24 * time.Hour,
		Now:       func() time.Time { return now },
	}, now
}

// fixtureTime is two days before the pinned clock: old enough to be history,
// far inside the retention windows.
func fixtureTime(now time.Time) time.Time {
	return now.Add(-48 * time.Hour)
}

// downgradeToV6 removes the v7 additions so a reopened store performs the
// real migration again. It mirrors a v6 database as the previous binary left
// it, including the pre-v7 quota table without its unique identity index.
func downgradeToV6(t *testing.T, s *Store) {
	t.Helper()
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS idx_requests_request_id`,
		`ALTER TABLE requests DROP COLUMN request_id`,
		`ALTER TABLE requests DROP COLUMN attempt_count`,
		`ALTER TABLE requests DROP COLUMN first_token_ms`,
		`ALTER TABLE requests DROP COLUMN generation_ms`,
		`ALTER TABLE requests DROP COLUMN usage_state`,
		`ALTER TABLE requests DROP COLUMN outcome`,
		`ALTER TABLE requests DROP COLUMN error_code`,
		`DROP INDEX IF EXISTS idx_quota_windows_identity_ts`,
		`PRAGMA user_version = 6`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// An injected failure inside the v7 transaction leaves the v6 database intact:
// no v7 column survives and the version does not advance.
func TestMigrateV7RollsBackOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	opts, _ := migrationOptions()
	s := openAt(t, path, opts)
	downgradeToV6(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { v7MigrationHook = nil })
	v7MigrationHook = func(tx *sql.Tx) error { return errString("injected v7 failure") }
	if _, err := Open(path, opts); err == nil {
		t.Fatal("open succeeded despite injected v7 failure")
	} else if !strings.Contains(err.Error(), "injected v7 failure") {
		t.Fatalf("open error = %v, want injected failure", err)
	}
	v7MigrationHook = nil

	// Inspect the raw database, not through Open (which would migrate it).
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 6 {
		t.Fatalf("user_version after rollback = %d, want 6", version)
	}
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('requests') WHERE name = 'request_id'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("request_id exists after rollback")
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// The same store migrates cleanly once the failure is gone.
	s = openAt(t, path, opts)
	defer s.Close()
	if v := userVersionOf(t, s); v != 7 {
		t.Fatalf("user_version after retry = %d, want 7", v)
	}
}

// A newer schema than this binary knows is refused before any migration runs.
func TestMigrateRejectsFutureSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	opts, _ := migrationOptions()
	s := openAt(t, path, opts)
	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path, opts)
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("open error = %v, want future-version rejection", err)
	}
}

// Duplicate (identity, second) observations collapse to the greatest rowid
// before the unique index lands.
func TestMigrateV7CollapsesDuplicateQuotaSeconds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	opts, now := migrationOptions()
	s := openAt(t, path, opts)
	downgradeToV6(t, s)
	// The reopen below prunes quota_windows older than 30 days before the
	// assertion runs, so the fixture sits two days back on the pinned clock.
	base := fixtureTime(now)
	for _, pct := range []float64{10, 42} {
		if _, err := s.db.Exec(`INSERT INTO quota_windows
			(ts, account_id, provider, window_key, window_label, percent_used, window_seconds)
			VALUES (?,?,?,?,?,?,?)`,
			base.Unix(), "acct", "codex", "weekly", "Weekly", pct, 604800); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, opts)
	defer s.Close()
	var count int
	var pct float64
	if err := s.db.QueryRow(`SELECT COUNT(*), MAX(percent_used) FROM quota_windows
		WHERE account_id = 'acct' AND provider = 'codex' AND window_key = 'weekly' AND ts = ?`,
		base.Unix()).Scan(&count, &pct); err != nil {
		t.Fatal(err)
	}
	if count != 1 || pct != 42 {
		t.Errorf("dedup = count %d pct %v, want count 1 pct 42 (greatest rowid)", count, pct)
	}
}

// The v7 scrub removes raw identity and converts a legacy error to the fixed
// registry text and code without changing counts.
func TestMigrateV7ScrubsIdentityAndErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	opts, now := migrationOptions()
	s := openAt(t, path, opts)
	downgradeToV6(t, s)
	// Two days back on the pinned clock: inside the request retention the
	// reopen sweeps with, so the row is still there to be scrubbed.
	base := fixtureTime(now)
	if _, err := s.db.Exec(`INSERT INTO requests
		(ts, account, provider, model, status, input_tokens, output_tokens,
		 session, user_agent, error_kind, error)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		base.UnixMilli(), "acct", "codex", "m", 401, 7, 3,
		"raw-session", "raw/1.0 agent", "auth",
		"upstream said: bearer sk-live-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, opts)
	defer s.Close()
	got, err := s.Recent(t.Context(), 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("recent = %+v err=%v", got, err)
	}
	e := got[0]
	if e.Session != "" || e.UserAgent != "" {
		t.Errorf("raw identity survived: session %q ua %q", e.Session, e.UserAgent)
	}
	if e.ErrorCode != CodeInvalidKey || e.Error != ErrorMessage(CodeInvalidKey) {
		t.Errorf("error = %q/%q, want %q/%q", e.ErrorCode, e.Error,
			CodeInvalidKey, ErrorMessage(CodeInvalidKey))
	}
	if e.InputTok != 7 || e.OutputTok != 3 {
		t.Errorf("counts changed: %d/%d", e.InputTok, e.OutputTok)
	}
	if strings.Contains(e.Error, "sk-live") {
		t.Errorf("secret text survived in error %q", e.Error)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// The pinned options keep production's boot sweeps: a row outside the
// retention window is pruned at Open, which is exactly what the fixtures
// above stay clear of.
func TestMigrationOptionsKeepTheBootSweep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	opts, now := migrationOptions()
	s := openAt(t, path, opts)
	old := now.Add(-40 * 24 * time.Hour)
	if _, err := s.db.Exec(`INSERT INTO quota_windows
		(ts, account_id, provider, window_key, window_label, percent_used, window_seconds)
		VALUES (?,?,?,?,?,?,?)`,
		old.Unix(), "acct", "codex", "weekly", "Weekly", 10, 604800); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO requests (ts, account, provider, model) VALUES (?,?,?,?)`,
		old.UnixMilli(), "acct", "codex", "m"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openAt(t, path, opts)
	defer s.Close()
	for _, table := range []string{"quota_windows", "requests"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s kept a row 40 days before the pinned clock: %d", table, n)
		}
	}
}
