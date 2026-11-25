package usage

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// session_tools upserts an all-time per-session call count: calls add up and
// the first/last timestamps widen instead of being overwritten.
func TestSessionToolsUpsert(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{
		Time: base, AccountID: "a", Provider: "codex", Model: "m", Session: "s1",
		Status: 200, ToolCalls: 3,
		Tools: []ToolUse{{Name: "read", Calls: 2}, {Name: "grep", Calls: 1}},
	})
	s.Record(Event{
		Time: base.Add(10 * time.Minute), AccountID: "a", Provider: "codex", Model: "m",
		Session: "s1", Status: 200, ToolCalls: 1,
		Tools: []ToolUse{{Name: "read", Calls: 1}},
	})
	s.FlushNow()

	rows, err := s.db.Query(`SELECT tool, calls, first_ts, last_ts FROM session_tools ORDER BY tool`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type got struct {
		tool          string
		calls         int
		firstMS, lastMS int64
	}
	var out []got
	for rows.Next() {
		var g got
		if err := rows.Scan(&g.tool, &g.calls, &g.firstMS, &g.lastMS); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	if len(out) != 2 {
		t.Fatalf("session_tools rows = %+v, want 2", out)
	}
	if out[0] != (got{"grep", 1, base.UnixMilli(), base.UnixMilli()}) {
		t.Errorf("grep row = %+v", out[0])
	}
	wantRead := got{"read", 3, base.UnixMilli(), base.Add(10 * time.Minute).UnixMilli()}
	if out[1] != wantRead {
		t.Errorf("read row = %+v, want %+v", out[1], wantRead)
	}
}

// A request with no session (or no tools) must not create a session_tools
// row: the rollup only describes conversations that actually called tools.
func TestSessionToolsSkipsUnattributed(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{Time: base, Session: "", Tools: []ToolUse{{Name: "read", Calls: 1}}})
	s.Record(Event{Time: base, Session: "s1"})
	s.FlushNow()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_tools`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("session_tools rows = %d, want 0", n)
	}
}

// The raw stream curve lands in stream_samples per request.
func TestStreamSamplesPersist(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{
		Time: base, AccountID: "a", Provider: "codex", Model: "m", Stream: true,
		Status: 200, GapP50MS: 500, GapMaxMS: 3000, Stalls: 1, TPSP50: 20,
		Samples: []StreamSample{{0, 4}, {500, 9}, {1000, 14}},
	})
	s.FlushNow()

	rows, err := s.db.Query(`SELECT t_ms, out_tokens FROM stream_samples ORDER BY t_ms`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []StreamSample{{0, 4}, {500, 9}, {1000, 14}}
	var got []StreamSample
	for rows.Next() {
		var p StreamSample
		if err := rows.Scan(&p.TMS, &p.OutTokens); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if len(got) != len(want) {
		t.Fatalf("samples = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sample %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// The summary columns round-trip too.
	gotEvent, err := s.Recent(context.Background(), 1)
	if err != nil || len(gotEvent) != 1 {
		t.Fatalf("recent = %+v err=%v", gotEvent, err)
	}
	if gotEvent[0].GapP50MS != 500 || gotEvent[0].GapMaxMS != 3000 ||
		gotEvent[0].Stalls != 1 || gotEvent[0].TPSP50 != 20 {
		t.Errorf("summary columns = %+v", gotEvent[0])
	}
}

// The ring keeps the raw points of only the newest streamSampleKeep sampled
// requests.
func TestStreamSamplesTrim(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const total = streamSampleKeep + 5
	for i := 0; i < total; i++ {
		s.Record(Event{
			Time: base.Add(time.Duration(i) * time.Second), Status: 200, Stream: true,
			Samples: []StreamSample{{0, 1}, {500, 2}},
		})
	}
	s.FlushNow()

	var distinct, minID, maxID int
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT request_id), MIN(request_id), MAX(request_id)
		FROM stream_samples`).Scan(&distinct, &minID, &maxID); err != nil {
		t.Fatal(err)
	}
	if distinct != streamSampleKeep {
		t.Errorf("distinct sampled requests = %d, want %d", distinct, streamSampleKeep)
	}
	if minID != maxID-streamSampleKeep+1 {
		t.Errorf("kept id range = %d..%d, want the newest %d", minID, maxID, streamSampleKeep)
	}
}

// The watcher records a window appearing, its label and length changing, and
// its removal after three consecutive polls omit it.
func TestPlanLimitEventKinds(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Unix(1_800_000_000, 0).UTC()
	weekly := func(ts time.Time, label string, secs int64, pct float64) []QuotaWindowSnapshot {
		return []QuotaWindowSnapshot{{TS: ts, AccountID: "acct", Provider: "codex",
			Key: "weekly", Label: label, PercentUsed: pct, WindowSeconds: secs}}
	}
	s.RecordQuotaWindows(weekly(base, "Weekly", 604800, 5))
	s.FlushNow()
	s.RecordQuotaWindows(weekly(base.Add(time.Minute), "Weekly Plus", 604800, 6))
	s.FlushNow()
	s.RecordQuotaWindows(weekly(base.Add(2*time.Minute), "Weekly Plus", 86400, 7))
	s.FlushNow()
	// Three polls that report only a different window: "weekly" is gone.
	for i := 3; i <= 5; i++ {
		s.RecordQuotaWindows([]QuotaWindowSnapshot{{TS: base.Add(time.Duration(i) * time.Minute),
			AccountID: "acct", Provider: "codex", Key: "daily", Label: "Daily",
			PercentUsed: 1, WindowSeconds: 86400}})
		s.FlushNow()
	}

	rows, err := s.db.Query(`SELECT window_key, kind, old_value, new_value
		FROM plan_limit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type ev struct {
		key, kind, oldV, newV string
	}
	var got []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.key, &e.kind, &e.oldV, &e.newV); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	want := []ev{
		{"weekly", "window_added", "", "Weekly"},
		{"weekly", "label_changed", "Weekly", "Weekly Plus"},
		{"weekly", "window_length_changed", "604800", "86400"},
		{"daily", "window_added", "", "Daily"},
		{"weekly", "window_removed", "Weekly Plus", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A v5 database upgrades to v6 in place: the new columns default to zero/[],
// the tracking tables appear, and existing request rows survive untouched.
func TestMigrateV5ToV6(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(`INSERT INTO requests
		(ts, account, provider, model, status, input_tokens, output_tokens)
		VALUES (?,?,?,?,?,?,?)`,
		base.UnixMilli(), "a", "codex", "m1", 200, 11, 22); err != nil {
		t.Fatal(err)
	}
	// Rebuild the pre-v6 shape: drop the tracking indexes, columns and
	// tables, then claim v5.
	for _, stmt := range []string{
		`DROP INDEX idx_requests_stream_gap`,
		`DROP INDEX idx_requests_stream_tps`,
		`DROP INDEX idx_requests_tool_calls`,
		`DROP INDEX idx_session_tools_last`,
		`DROP INDEX idx_plan_limit_events_ts`,
		`DROP INDEX idx_plan_limit_events_account`,
		`ALTER TABLE requests DROP COLUMN gap_p50_ms`,
		`ALTER TABLE requests DROP COLUMN gap_max_ms`,
		`ALTER TABLE requests DROP COLUMN stalls`,
		`ALTER TABLE requests DROP COLUMN tps_p50`,
		`ALTER TABLE requests DROP COLUMN tool_calls`,
		`ALTER TABLE requests DROP COLUMN tools_json`,
		`DROP TABLE stream_samples`,
		`DROP TABLE session_tools`,
		`DROP TABLE plan_limit_events`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, Options{})
	defer s.Close()
	if v := userVersionOf(t, s); v != 6 {
		t.Fatalf("user_version = %d, want 6", v)
	}
	for _, tc := range []struct{ table, column, wantType string }{
		{"requests", "gap_p50_ms", "INTEGER"},
		{"requests", "gap_max_ms", "INTEGER"},
		{"requests", "stalls", "INTEGER"},
		{"requests", "tps_p50", "REAL"},
		{"requests", "tool_calls", "INTEGER"},
		{"requests", "tools_json", "TEXT"},
	} {
		if got := columnType(t, s, tc.table, tc.column); got != tc.wantType {
			t.Errorf("%s.%s type = %q, want %q", tc.table, tc.column, got, tc.wantType)
		}
	}
	for _, table := range []string{"stream_samples", "session_tools", "plan_limit_events"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
			t.Errorf("table %s missing: %v", table, err)
		}
	}
	var (
		stalls, toolCalls int
		tools             string
		tps               float64
	)
	if err := s.db.QueryRow(`SELECT stalls, tps_p50, tool_calls, tools_json FROM requests`).
		Scan(&stalls, &tps, &toolCalls, &tools); err != nil {
		t.Fatal(err)
	}
	if stalls != 0 || tps != 0 || toolCalls != 0 || tools != "[]" {
		t.Errorf("v6 defaults = %d/%v/%d/%q, want 0/0/0/[]", stalls, tps, toolCalls, tools)
	}
	// The old row still reads back through the extended column list.
	got, err := s.Recent(context.Background(), 5)
	if err != nil || len(got) != 1 || got[0].InputTok != 11 || got[0].OutputTok != 22 {
		t.Fatalf("recent after migration = %+v err=%v", got, err)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("integrity after migration: %v", err)
	}
}

// columnType returns a column's declared type, failing the test when absent.
func columnType(t *testing.T, s *Store, table, column string) string {
	t.Helper()
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		if name == column {
			return typ
		}
	}
	t.Fatalf("column %s.%s missing", table, column)
	return ""
}
