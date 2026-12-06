package usage

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

// openAt opens the store at path and closes it at the end of the test.
func openAt(t *testing.T, path string, opts Options) *Store {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s, err := Open(path, opts)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return s
}

func userVersionOf(t *testing.T, s *Store) int {
	t.Helper()
	v, err := s.userVersion()
	if err != nil {
		t.Fatalf("user_version: %v", err)
	}
	return v
}

// A half-applied v2 migration (one ADD COLUMN landed before the crash,
// user_version still 0) must boot, finish the remaining steps and end at v7.
func TestMigrationHalfAppliedRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Base schema plus one v2 column: the shape a crash mid-migrateV2 left.
	if _, err := raw.Exec(`CREATE TABLE requests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts INTEGER NOT NULL, account TEXT NOT NULL DEFAULT '',
		provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		key_name TEXT NOT NULL DEFAULT '', face TEXT NOT NULL DEFAULT '',
		stream INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0,
		latency_ms INTEGER NOT NULL DEFAULT 0, ttft_ms INTEGER NOT NULL DEFAULT 0,
		input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
		cached_tokens INTEGER NOT NULL DEFAULT 0,
		error_kind TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
		reasoning_tokens INTEGER NOT NULL DEFAULT 0)`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	s := openAt(t, path, Options{})
	if v := userVersionOf(t, s); v != 7 {
		t.Fatalf("user_version after recovery = %d, want 7", v)
	}
	// The recovered schema is complete: a write touching every v2/v3/v4
	// column round-trips.
	s.Record(Event{Time: time.Now(), AccountID: "a", Model: "m", Effort: " HIGH ",
		ReasoningTok: 3, CacheWriteTok: 4, Finish: "stop", BytesIn: 1, BytesOut: 2,
		Attempts: 1, Session: "s"})
	s.FlushNow()
	got, err := s.Recent(context.Background(), 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("recent after recovery = %v %+v", err, got)
	}
	if got[0].Effort != "high" {
		t.Errorf("effort not normalized on write: %q", got[0].Effort)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// Replaying every step over an already-complete schema (user_version forced
// back to 0) must not fail on "duplicate column name" and must land at v7.
func TestMigrationReplayIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})
	if _, err := s.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, Options{})
	if v := userVersionOf(t, s); v != 7 {
		t.Fatalf("user_version after replay = %d, want 7", v)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// v4 backfills the historical lies: cancels recorded as 502 stream errors
// become 499/cancel, and effort is folded to lower/trimmed/≤16 chars.
func TestMigrateV4Backfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})

	legacy := []struct {
		status int
		errStr string
		kind   string
		effort string
	}{
		{502, "Post \"https://x\": context canceled", "stream", " HIGH "},
		{502, "context canceled", "stream", "xhigh"},
		{502, "upstream reset", "stream", ""},
		{200, "", "", "Medium-But-Very-Long-Spelling"},
	}
	for _, l := range legacy {
		if _, err := s.db.Exec(
			`INSERT INTO requests (ts, account, provider, model, status, error, error_kind, effort)
			 VALUES (?,?,?,?,?,?,?,?)`,
			time.Now().UnixMilli(), "a", "codex", "m", l.status, l.errStr, l.kind, l.effort); err != nil {
			t.Fatal(err)
		}
	}
	// Pretend the v4 backfill never ran.
	if _, err := s.db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, Options{})
	defer s.Close()

	type row struct {
		status int
		kind   string
		effort string
	}
	read := func() []row {
		rows, err := s.reader().Query(
			`SELECT status, error_kind, effort FROM requests ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.status, &r.kind, &r.effort); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	got := read()
	want := []row{
		{499, "cancel", "high"},
		{499, "cancel", "xhigh"},
		{502, "stream", ""},           // not a cancel: untouched
		{200, "", "medium-but-very-"}, // lower + capped at 16 chars
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Idempotent: a second boot must change nothing and must not fail.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openAt(t, path, Options{})
	again := read()
	for i := range want {
		if again[i] != want[i] {
			t.Errorf("after second boot row %d = %+v, want %+v", i, again[i], want[i])
		}
	}
}

// The usage reply's rows[] must never be null: an empty window is a quiet
// window, not a broken panel.
func TestAggregateReturnsEmptySliceNotNil(t *testing.T) {
	s := openStore(t, Options{})
	rows, err := s.Aggregate(context.Background(), AggregateQuery{
		Since: time.Now().Add(-time.Hour), Bucket: BucketHour, GroupBy: GroupNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows == nil {
		t.Fatal("Aggregate returned nil rows; want empty non-nil slice")
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %+v, want empty", rows)
	}

	events, err := s.Recent(context.Background(), 10)
	if err != nil || events == nil || len(events) != 0 {
		t.Fatalf("Recent = %+v err=%v, want empty non-nil", events, err)
	}
}

// Cancels are not failures: 499 and error_kind='cancel' stay out of both the
// request count and the error count, in aggregate and in the summary.
func TestCancelsExcludedFromTotals(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	events := []Event{
		{Time: base, AccountID: "a", Model: "m", Status: 200},
		{Time: base.Add(time.Second), AccountID: "a", Model: "m", Status: 499, ErrorKind: "cancel"},
		{Time: base.Add(2 * time.Second), AccountID: "a", Model: "m", Status: 502,
			ErrorKind: "cancel", Error: "context canceled"},
		{Time: base.Add(3 * time.Second), AccountID: "a", Model: "m", Status: 500, ErrorKind: "transient"},
	}
	for _, e := range events {
		s.Record(e)
	}
	s.FlushNow()

	rows, err := s.Aggregate(context.Background(), AggregateQuery{
		Since: base.Add(-time.Minute), Bucket: BucketHour, GroupBy: GroupNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1", rows)
	}
	if rows[0].Requests != 2 {
		t.Errorf("requests = %d, want 2 (200 + 500; cancels excluded)", rows[0].Requests)
	}
	if rows[0].Errors != 1 {
		t.Errorf("errors = %d, want 1 (only the 500)", rows[0].Errors)
	}

	st, err := s.StatsSince(context.Background(), base.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if st.Requests != 2 || st.Errors != 1 {
		t.Errorf("stats = %+v, want {2 1}", st)
	}
}

// TTFT is averaged over rows that reported it, not over every request.
func TestAggregateTtftCount(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		{Time: base, Status: 200, TTFTMS: 0, LatencyMS: 10}, // non-stream: no TTFT
		{Time: base.Add(time.Second), Status: 200, TTFTMS: 0, LatencyMS: 20},
		{Time: base.Add(2 * time.Second), Status: 200, TTFTMS: 60, LatencyMS: 70, Stream: true},
		{Time: base.Add(3 * time.Second), Status: 200, TTFTMS: 40, LatencyMS: 40, Stream: true},
		// non-streamed rows can carry junk 1-9ms ttft values; excluded.
		{Time: base.Add(4 * time.Second), Status: 200, TTFTMS: 5, LatencyMS: 50},
	} {
		s.Record(e)
	}
	s.FlushNow()

	rows, err := s.Aggregate(context.Background(), AggregateQuery{
		Since: base.Add(-time.Minute), Bucket: BucketHour, GroupBy: GroupNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1", rows)
	}
	r := rows[0]
	if r.TtftCount != 2 || r.TtftMsSum != 100 {
		t.Errorf("ttft count/sum = %d/%d, want 2/100", r.TtftCount, r.TtftMsSum)
	}
	if r.LatencyMsSum != 190 {
		t.Errorf("latency sum = %d, want 190 (all rows, unchanged)", r.LatencyMsSum)
	}
	if r.Requests != 5 {
		t.Errorf("requests = %d, want 5", r.Requests)
	}
}

// group_by=effort and group_by=error_kind are whitelisted; anything else is
// still rejected.
func TestGroupByEffortAndErrorKind(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	events := []Event{
		{Time: base, Status: 200, Effort: "high", InputTok: 10},
		{Time: base.Add(time.Second), Status: 200, Effort: "high", InputTok: 20},
		{Time: base.Add(2 * time.Second), Status: 200, Effort: "low", InputTok: 30},
		{Time: base.Add(3 * time.Second), Status: 502, ErrorKind: "stream"},
		{Time: base.Add(4 * time.Second), Status: 429, ErrorKind: "quota"},
	}
	for _, e := range events {
		s.Record(e)
	}
	s.FlushNow()

	for _, tc := range []struct {
		group GroupBy
		want  map[string]int64
	}{
		{GroupEffort, map[string]int64{"high": 2, "low": 1, "": 2}},
		{GroupErrorKind, map[string]int64{"": 3, "stream": 1, "quota": 1}},
	} {
		rows, err := s.Aggregate(context.Background(), AggregateQuery{
			Since: base.Add(-time.Minute), Bucket: BucketHour, GroupBy: tc.group,
		})
		if err != nil {
			t.Fatalf("group_by=%s: %v", tc.group, err)
		}
		got := map[string]int64{}
		for _, r := range rows {
			got[r.Group] = r.Requests
		}
		if len(got) != len(tc.want) {
			t.Fatalf("group_by=%s rows = %+v, want %+v", tc.group, got, tc.want)
		}
		for g, n := range tc.want {
			if got[g] != n {
				t.Errorf("group_by=%s group %q = %d, want %d", tc.group, g, got[g], n)
			}
		}
	}

	if _, err := s.Aggregate(context.Background(), AggregateQuery{
		Bucket: BucketHour, GroupBy: "ip",
	}); err == nil {
		t.Error("unknown group_by accepted")
	}
}

// Close is idempotent, closes the queues, drains queued writes, and Record
// after Close is a counted drop, not a panic.
func TestCloseIdempotentAndRecordAfterClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})
	s.Record(Event{Time: time.Now(), AccountID: "a", Status: 200})

	if err := s.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	s.Record(Event{Time: time.Now(), AccountID: "b", Status: 200})
	s.RecordQuota(QuotaSnapshot{TS: time.Now(), AccountID: "b"})
	st := s.Stats()
	if st.DroppedEvents != 1 || st.DroppedQuota != 1 {
		t.Errorf("stats after close = %+v, want one dropped event and quota row", st)
	}

	// The event recorded before Close was drained on the way out.
	r := openAt(t, path, Options{})
	defer r.Close()
	var n int
	if err := r.reader().QueryRow(
		`SELECT COUNT(*) FROM requests WHERE account = 'a'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("rows drained at close = %d, want 1", n)
	}
}

// A dropped event never reaches the live feed: the fan-out happens only
// after the queue accepted it.
func TestBroadcastOnlyAfterEnqueue(t *testing.T) {
	s := &Store{
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:     time.Now,
		writeCh: make(chan Event, 1),
		subs:    make(map[int]func(Event)),
	}
	var seen []Event
	s.Subscribe(func(e Event) { seen = append(seen, e) })

	s.Record(Event{AccountID: "kept", Status: 200}) // fills the queue
	s.Record(Event{AccountID: "dropped", Status: 200})

	if len(seen) != 1 || seen[0].AccountID != "kept" {
		t.Fatalf("subscribers saw %+v, want only the enqueued event", seen)
	}
	if st := s.Stats(); st.DroppedEvents != 1 {
		t.Errorf("dropped events = %d, want 1", st.DroppedEvents)
	}
}

// QuotaRows must cover the whole requested window even when the window holds
// more rows than the limit: the old code kept the newest limit rows and
// silently shortened a 30d series to 11 days.
func TestQuotaRowsCoversFullWindow(t *testing.T) {
	s := openStore(t, Options{})
	start := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	const total = 6000 // > the 5000 page size and the 5000 limit cap

	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO quota_snapshots
		(ts, account_id, primary_used, primary_resets_s, secondary_used, secondary_resets_s)
		VALUES (?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		// 30 days of rows, plus a pair sharing one timestamp across the page
		// boundary to exercise the (ts, rowid) cursor.
		ts := start.Add(time.Duration(i) * (30 * 24 * time.Hour / total))
		if i%1500 == 0 && i > 0 {
			ts = start.Add(time.Duration(i-1) * (30 * 24 * time.Hour / total))
		}
		if _, err := stmt.Exec(ts.Unix(), "acct", float64(i%100), 0, -1.0, 0); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rows, seriesFrom, truncated, err := s.QuotaSeries(context.Background(), start)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != total {
		t.Fatalf("series rows = %d, want all %d", len(rows), total)
	}
	if truncated {
		t.Error("series reported truncated below the cap")
	}
	if !seriesFrom.Equal(start) {
		t.Errorf("seriesFrom = %v, want %v", seriesFrom, start)
	}
	if !rows[0].TS.Equal(start) || !rows[len(rows)-1].TS.After(start.Add(20*24*time.Hour)) {
		t.Errorf("series does not span the window: %v .. %v", rows[0].TS, rows[len(rows)-1].TS)
	}

	// The capped read keeps the same coverage, just coarser.
	capped, err := s.QuotaRows(context.Background(), start, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped) != 5000 {
		t.Fatalf("capped rows = %d, want 5000", len(capped))
	}
	if !capped[0].TS.Equal(start) {
		t.Errorf("capped series starts %v, want %v (oldest row kept)", capped[0].TS, start)
	}
	if last := capped[len(capped)-1].TS; last.Before(start.Add(29 * 24 * time.Hour)) {
		t.Errorf("capped series ends %v, want the newest row", last)
	}
}

// DataStart is the horizon the panel needs to label windows honestly.
func TestDataStart(t *testing.T) {
	s := openStore(t, Options{})
	first := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	got, err := s.DataStart(context.Background())
	if err != nil || !got.IsZero() {
		t.Fatalf("empty store data start = %v err=%v, want zero", got, err)
	}
	s.Record(Event{Time: first, AccountID: "a", Status: 200})
	s.Record(Event{Time: first.Add(time.Hour), AccountID: "a", Status: 200})
	s.FlushNow()

	got, err = s.DataStart(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(first) {
		t.Errorf("data start = %v, want %v", got, first)
	}

	// The horizon travels with the JSON contract the panel reads.
	rows, err := s.Aggregate(context.Background(), AggregateQuery{
		Since: first.Add(-time.Hour), Bucket: BucketDay, GroupBy: GroupNone,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("aggregate = %+v err=%v", rows, err)
	}
	if !rows[0].Bucket.Equal(time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("bucket = %v", rows[0].Bucket)
	}
}
