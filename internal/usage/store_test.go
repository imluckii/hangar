package usage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func openStore(t *testing.T, opts Options) *Store {
	t.Helper()
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Unix(0, 0).UTC() }
	}
	s, err := Open(filepath.Join(t.TempDir(), "usage.db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStoreRecordsAndReads(t *testing.T) {
	s := openStore(t, Options{})
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("ping (wal check): %v", err)
	}

	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	events := []Event{
		{Time: base, AccountID: "a", Provider: "codex", Model: "gpt-5.5",
			KeyName: "fleet", Face: "responses", Stream: true, Status: 200,
			LatencyMS: 1200, TTFTMS: 300, InputTok: 12, OutputTok: 6, CachedTok: 4},
		{Time: base.Add(time.Minute), AccountID: "b", Provider: "codex", Model: "gpt-5.5",
			Status: 429, ErrorKind: "quota", Error: "rate limited"},
		{Time: base.Add(2 * time.Minute), AccountID: "a", Provider: "codex", Model: "gpt-5",
			Status: 500, ErrorKind: "transient"},
	}
	for _, e := range events {
		s.Record(e)
	}
	s.FlushNow()

	got, err := s.Recent(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("recent = %d events, want 3", len(got))
	}
	// chronological
	if !got[0].Time.Equal(base) || got[2].AccountID != "a" {
		t.Errorf("recent order = %+v", got)
	}
	first := got[0]
	if first.KeyName != "fleet" || first.TTFTMS != 300 || first.Stream != true ||
		first.InputTok != 12 || first.OutputTok != 6 || first.CachedTok != 4 ||
		first.TotalTok != 18 {
		t.Errorf("first event round trip = %+v", first)
	}
	second := got[1]
	if second.Status != 429 || second.ErrorKind != "quota" {
		t.Errorf("error event = %+v", second)
	}
}

func TestStoreAggregate(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 10, 27, 10, 4, 0, 0, time.UTC)

	rows := []Event{
		// minute 1: two requests on a (one error), one on b
		{Time: base, AccountID: "a", Model: "gpt-5.5", Status: 200, InputTok: 10, OutputTok: 5, CachedTok: 2, KeyName: "fleet"},
		{Time: base.Add(10 * time.Second), AccountID: "a", Model: "gpt-5", Status: 500, ErrorKind: "transient"},
		{Time: base.Add(20 * time.Second), AccountID: "b", Model: "gpt-5.5", Status: 200, InputTok: 1, OutputTok: 1, KeyName: "lab"},
		// minute 3: one more on a
		{Time: base.Add(2 * time.Minute), AccountID: "a", Model: "gpt-5.5", Status: 200, InputTok: 100, OutputTok: 50, CachedTok: 100},
	}
	for _, e := range rows {
		s.Record(e)
	}
	s.FlushNow()

	for _, tc := range []struct {
		name   string
		group  GroupBy
		bucket Bucket
		since  time.Time
		want   int
		check  func(*testing.T, []AggRow)
	}{
		{"by account per minute", GroupAccount, BucketMinute, base.Add(-time.Second), 3, func(t *testing.T, rows []AggRow) {
			// minute1: a + b, minute3: a
			byKey := map[string]AggRow{}
			for _, r := range rows {
				byKey[r.Bucket.Format("15:04")+"|"+r.Group] = r
			}
			a1 := byKey["10:04|a"]
			if a1.Requests != 2 || a1.Errors != 1 {
				t.Errorf("minute1/a = %+v", a1)
			}
			b1 := byKey["10:04|b"]
			if b1.Requests != 1 || b1.Errors != 0 {
				t.Errorf("minute1/b = %+v", b1)
			}
			a3 := byKey["10:06|a"]
			if a3.Requests != 1 || a3.InputTokens != 100 {
				t.Errorf("minute3/a = %+v", a3)
			}
		}},
		{"by model per minute", GroupModel, BucketMinute, base.Add(-time.Second), 3, nil},
		{"no group per hour", GroupNone, BucketHour, base.Add(-time.Second), 1, func(t *testing.T, rows []AggRow) {
			r := rows[0]
			if r.Requests != 4 || r.Errors != 1 || r.InputTokens != 111 ||
				r.OutputTokens != 56 || r.CachedTokens != 102 {
				t.Errorf("hour row = %+v", r)
			}
		}},
		{"by key per hour", GroupKey, BucketHour, base.Add(-time.Second), 3, func(t *testing.T, rows []AggRow) {
			byGroup := map[string]AggRow{}
			for _, r := range rows {
				byGroup[r.Group] = r
			}
			if byGroup["fleet"].Requests != 1 || byGroup["lab"].Requests != 1 {
				t.Errorf("key rows = %v", byGroup)
			}
			if byGroup[""].Requests != 2 { // events without a key
				t.Errorf("empty-key row = %+v", byGroup[""])
			}
		}},
		{"since filters", GroupNone, BucketHour, base.Add(2 * time.Minute), 1, func(t *testing.T, rows []AggRow) {
			if rows[0].Requests != 1 {
				t.Errorf("filtered row = %+v", rows[0])
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Aggregate(context.Background(), AggregateQuery{
				Since: tc.since, Bucket: tc.bucket, GroupBy: tc.group,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want {
				t.Fatalf("rows = %d (%+v), want %d", len(got), got, tc.want)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}

	// per day bucket smoke
	dayRows, err := s.Aggregate(context.Background(), AggregateQuery{Since: base.Add(-time.Hour), Bucket: BucketDay, GroupBy: GroupNone})
	if err != nil {
		t.Fatal(err)
	}
	if len(dayRows) != 1 || dayRows[0].Requests != 4 {
		t.Errorf("day rows = %+v", dayRows)
	}
}

func TestStoreInvalidQueries(t *testing.T) {
	s := openStore(t, Options{})
	if _, err := s.Aggregate(context.Background(), AggregateQuery{Bucket: "week"}); err == nil {
		t.Error("unknown bucket accepted")
	}
	if _, err := s.Aggregate(context.Background(), AggregateQuery{Bucket: BucketHour, GroupBy: "ip"}); err == nil {
		t.Error("unknown group accepted")
	}
}

func TestStoreRetentionSweep(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := openStore(t, Options{Retention: time.Hour, Now: clock})

	old := now.Add(-2 * time.Hour)
	fresh := now.Add(-5 * time.Minute)
	s.Record(Event{Time: old, AccountID: "gone", Status: 200})
	s.Record(Event{Time: fresh, AccountID: "kept", Status: 200})
	s.FlushNow()

	got, err := s.Recent(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].AccountID != "kept" {
		t.Fatalf("retention sweep left %+v", got)
	}
}

func TestStoreSubscriberFanout(t *testing.T) {
	s := openStore(t, Options{})

	var mu sync.Mutex
	var seen []Event
	cancel := s.Subscribe(func(e Event) {
		mu.Lock()
		seen = append(seen, e)
		mu.Unlock()
	})
	defer cancel()

	s.Record(Event{AccountID: "a", Model: "m"})
	cancel()
	s.Record(Event{AccountID: "b", Model: "m"})

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0].AccountID != "a" {
		t.Errorf("subscribers saw %+v", seen)
	}
}

func TestParseUsage(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want Tokens
		ok   bool
	}{
		{"openai", `{"usage":{"prompt_tokens":7,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":5}}}`, Tokens{Input: 7, Output: 3, Cached: 5}, true},
		{"responses nested", `{"type":"response.completed","response":{"usage":{"input_tokens":12,"output_tokens":6,"input_tokens_details":{"cached_tokens":4}}}}`, Tokens{Input: 12, Output: 6, Cached: 4}, true},
		{"responses flat", `{"usage":{"input_tokens":2,"output_tokens":1}}`, Tokens{Input: 2, Output: 1}, true},
		{"delta", `{"type":"response.output_text.delta","delta":"hi"}`, Tokens{}, false},
		{"empty", ``, Tokens{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseUsage([]byte(tc.raw))
			if ok != tc.ok || got != tc.want {
				t.Errorf("ParseUsage = %+v ok=%v, want %+v ok=%v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// v7 normalizes impossible counts and timings exactly once, before the queue,
// records the correction in StoreStats, and stores only fixed error text.
func TestV7NormalizationOnce(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	first := int64(500)
	gen := int64(10)
	s.Record(Event{
		Time: base, AccountID: "a", Provider: "codex", Model: "m", Status: 401,
		ErrorKind: "auth", Error: "bearer sk-secret leaked",
		InputTok: -5, OutputTok: 10, CachedTok: 8, CacheWriteTok: 20,
		ReasoningTok: 99, LatencyMS: -1, FirstTokenMS: &first, GenerationMS: &gen,
	})
	s.FlushNow()

	got, err := s.Recent(context.Background(), 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("recent = %+v err=%v", got, err)
	}
	e := got[0]
	if e.InputTok != 0 || e.CachedTok != 0 || e.CacheWriteTok != 0 ||
		e.ReasoningTok != 10 || e.TotalTok != 10 {
		t.Errorf("normalized counts = %+v", e)
	}
	if e.LatencyMS != 0 || e.FirstTokenMS != nil || e.GenerationMS != nil {
		t.Errorf("normalized timing = latency %d first %v gen %v", e.LatencyMS, e.FirstTokenMS, e.GenerationMS)
	}
	if e.ErrorCode != CodeInvalidKey || e.Error != ErrorMessage(CodeInvalidKey) {
		t.Errorf("error = %q/%q", e.ErrorCode, e.Error)
	}
	if stats := s.Stats(); stats.NormalizedEvents != 1 {
		t.Errorf("normalized_events = %d, want 1", stats.NormalizedEvents)
	}

	// A second normalization pass is a no-op and does not count twice.
	raw := Event{InputTok: -1, OutputTok: 2}
	if !normalizeEvent(&raw) {
		t.Fatal("first pass reported no correction")
	}
	if normalizeEvent(&raw) {
		t.Error("second pass re-normalized an already corrected event")
	}
}

// New rows use request_id as identity; legacy rows fall back to the row id so
// same-millisecond events never collide.
func TestV7EventIdentity(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{Time: base, RequestID: "req_aaaa", Status: 200})
	s.Record(Event{Time: base, RequestID: "req_bbbb", Status: 200})
	if _, err := s.db.Exec(`INSERT INTO requests (ts, status) VALUES (?,?)`, base.UnixMilli(), 200); err != nil {
		t.Fatal(err)
	}
	s.FlushNow()
	got, err := s.Recent(context.Background(), 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("recent = %+v err=%v", got, err)
	}
	seen := map[string]bool{}
	for _, e := range got {
		if e.EventID == "" || seen[e.EventID] {
			t.Errorf("identity = %q, seen %v", e.EventID, seen)
		}
		seen[e.EventID] = true
	}
	if !seen["req_aaaa"] || !seen["req_bbbb"] {
		t.Errorf("request identities = %v", seen)
	}
	found := false
	for id := range seen {
		if len(id) > 3 && id[:3] == "db_" {
			found = true
		}
	}
	if !found {
		t.Errorf("no db_<rowid> legacy identity in %v", seen)
	}
}

// The insight rollup hooks run inside the batch transaction: they see the
// rows about to commit, and an error aborts the whole batch.
func TestInsightRollupHookAtomicity(t *testing.T) {
	t.Cleanup(func() { RegisterInsightRollups(InsightRollupHooks{}) })
	var updates int
	RegisterInsightRollups(InsightRollupHooks{
		Update: func(ctx context.Context, tx *sql.Tx, events []Event, now time.Time, retention time.Duration) error {
			updates++
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM requests`).Scan(&n); err != nil {
				return err
			}
			if n != len(events) {
				t.Errorf("hook saw %d committed rows for %d events", n, len(events))
			}
			return nil
		},
	})
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{Time: base, AccountID: "a", Status: 200, InputTok: 1})
	s.FlushNow()
	if updates == 0 {
		t.Fatal("update hook never ran")
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM requests WHERE account = 'a'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d, want 1", rows)
	}

	RegisterInsightRollups(InsightRollupHooks{
		Update: func(_ context.Context, _ *sql.Tx, events []Event, _ time.Time, _ time.Duration) error {
			for _, e := range events {
				if e.AccountID == "b" {
					return errors.New("injected rollup failure")
				}
			}
			return nil
		},
	})
	if err := s.insertBatch([]Event{{Time: base.Add(time.Minute), AccountID: "b", Status: 200}}); err == nil {
		t.Fatal("batch committed despite hook failure")
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM requests WHERE account = 'b'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("rows = %d after hook failure, want 0 (transaction aborted)", rows)
	}
}
