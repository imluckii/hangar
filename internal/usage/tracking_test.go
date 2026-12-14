package usage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Streaming summaries (gap/stall/tps) still persist and round-trip: they back
// the legacy Insights stream metrics even though the raw sample curve is gone.
func TestStreamSummaryPersists(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{
		Time: base, AccountID: "a", Provider: "codex", Model: "m", Stream: true,
		Status: 200, GapP50MS: 500, GapMaxMS: 3000, Stalls: 1, TPSP50: 20,
		Samples: []StreamSample{{0, 4}, {500, 9}}, // retired: must be ignored
	})
	s.FlushNow()

	got, err := s.Recent(context.Background(), 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("recent = %+v err=%v", got, err)
	}
	if got[0].GapP50MS != 500 || got[0].GapMaxMS != 3000 ||
		got[0].Stalls != 1 || got[0].TPSP50 != 20 {
		t.Errorf("summary columns = %+v", got[0])
	}
}

// v7 retires the unread raw sample and per-session tool tables. A fresh store
// never creates them, and an upgraded one drops them.
func TestRetiredTablesAbsent(t *testing.T) {
	s := openStore(t, Options{})
	for _, table := range []string{"stream_samples", "session_tools"} {
		var name string
		err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err == nil {
			t.Errorf("table %s still exists after v7", table)
		} else if err != sql.ErrNoRows {
			t.Fatal(err)
		}
	}
	var raw string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='request_placeholder'`).Scan(&raw); err == nil {
		t.Fatal("unexpected table")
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

	rows, err := s.db.Query(`SELECT ts, window_key, kind, old_value, new_value
		FROM plan_limit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type ev struct {
		ts                    time.Time
		key, kind, oldV, newV string
	}
	var got []ev
	for rows.Next() {
		var (
			e  ev
			ts int64
		)
		if err := rows.Scan(&ts, &e.key, &e.kind, &e.oldV, &e.newV); err != nil {
			t.Fatal(err)
		}
		e.ts = time.Unix(ts, 0).UTC()
		got = append(got, e)
	}
	want := []ev{
		{base, "weekly", "window_added", "", "Weekly"},
		{base.Add(time.Minute), "weekly", "label_changed", "Weekly", "Weekly Plus"},
		{base.Add(2 * time.Minute), "weekly", "window_length_changed", "604800", "86400"},
		{base.Add(3 * time.Minute), "daily", "window_added", "", "Daily"},
		// Stamped when the third consecutive miss was observed, not at the
		// previous window sample.
		{base.Add(5 * time.Minute), "weekly", "window_removed", "Weekly Plus", ""},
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

// A v5 database upgrades through v6 to v7 in place: v6 tracking columns
// appear, the retired tables and columns are gone, the new identity/outcome
// columns exist, and existing request rows survive untouched.
func TestMigrateV5ToV7(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s := openAt(t, path, Options{})
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(`INSERT INTO requests
		(ts, account, provider, model, status, input_tokens, output_tokens,
		 session, user_agent, error, error_kind)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		base.UnixMilli(), "a", "codex", "m1", 499, 11, 22,
		"raw-session", "raw-ua", "Post \"https://x\": context canceled", "cancel"); err != nil {
		t.Fatal(err)
	}
	// Rebuild the pre-v6 shape: drop the tracking indexes, columns and
	// tables, then claim v5.
	for _, stmt := range []string{
		`DROP INDEX idx_requests_stream_gap`,
		`DROP INDEX idx_requests_stream_tps`,
		`DROP INDEX idx_requests_tool_calls`,
		`DROP INDEX IF EXISTS idx_session_tools_last`,
		`DROP INDEX IF EXISTS idx_plan_limit_events_ts`,
		`DROP INDEX IF EXISTS idx_plan_limit_events_account`,
		`ALTER TABLE requests DROP COLUMN gap_p50_ms`,
		`ALTER TABLE requests DROP COLUMN gap_max_ms`,
		`ALTER TABLE requests DROP COLUMN stalls`,
		`ALTER TABLE requests DROP COLUMN tps_p50`,
		`ALTER TABLE requests DROP COLUMN tool_calls`,
		`ALTER TABLE requests DROP COLUMN tools_json`,
		`DROP TABLE IF EXISTS stream_samples`,
		`DROP TABLE IF EXISTS session_tools`,
		`DROP TABLE IF EXISTS plan_limit_events`,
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
	if v := userVersionOf(t, s); v != 7 {
		t.Fatalf("user_version = %d, want 7", v)
	}
	for _, tc := range []struct{ table, column, wantType string }{
		{"requests", "gap_p50_ms", "INTEGER"},
		{"requests", "gap_max_ms", "INTEGER"},
		{"requests", "stalls", "INTEGER"},
		{"requests", "tps_p50", "REAL"},
		{"requests", "tool_calls", "INTEGER"},
		{"requests", "tools_json", "TEXT"},
		{"requests", "request_id", "TEXT"},
		{"requests", "attempt_count", "INTEGER"},
		{"requests", "first_token_ms", "INTEGER"},
		{"requests", "generation_ms", "INTEGER"},
		{"requests", "usage_state", "TEXT"},
		{"requests", "outcome", "TEXT"},
		{"requests", "error_code", "TEXT"},
	} {
		if got := columnType(t, s, tc.table, tc.column); got != tc.wantType {
			t.Errorf("%s.%s type = %q, want %q", tc.table, tc.column, got, tc.wantType)
		}
	}
	for _, table := range []string{"plan_limit_events", "quota_windows"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
			t.Errorf("table %s missing: %v", table, err)
		}
	}
	for _, table := range []string{"stream_samples", "session_tools"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err == nil {
			t.Errorf("retired table %s still exists", table)
		}
	}
	if got := columnType(t, s, "models", "context_window"); got != "INTEGER" {
		t.Errorf("models.context_window type = %q", got)
	}
	// The v6 defaults are still there for the retained columns.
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
	// The old row survives with its tokens, its raw identity scrubbed and its
	// cancel text converted to the fixed code, and its legacy event identity.
	got, err := s.Recent(context.Background(), 5)
	if err != nil || len(got) != 1 || got[0].InputTok != 11 || got[0].OutputTok != 22 {
		t.Fatalf("recent after migration = %+v err=%v", got, err)
	}
	if got[0].Session != "" || got[0].UserAgent != "" {
		t.Errorf("raw identity survived migration: %+v", got[0])
	}
	if got[0].Outcome != "cancelled" || got[0].ErrorCode != CodeClientCancelled {
		t.Errorf("legacy cancel mapping = outcome %q code %q", got[0].Outcome, got[0].ErrorCode)
	}
	if got[0].EventID == "" || got[0].EventID[:3] != "db_" {
		t.Errorf("legacy event id = %q, want db_<rowid>", got[0].EventID)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("integrity after migration: %v", err)
	}

	// The migrated schema persists per-name call counts, not just names, and
	// aggregates them as real calls.
	s.Record(Event{Time: base.Add(time.Minute), AccountID: "a", Provider: "codex",
		Model: "m1", Status: 200, ToolCalls: 9,
		Tools: []ToolUse{{Name: "read", Calls: 8}, {Name: "grep", Calls: 1}}})
	s.FlushNow()
	ins, err := s.Insights(context.Background(), InsightsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.Tools) != 1 || len(ins.Tools[0].Tools) != 2 {
		t.Fatalf("tools after migration = %+v", ins.Tools)
	}
	if read := ins.Tools[0].Tools[0]; read.Name != "read" || read.Calls != 8 || read.Requests != 1 {
		t.Errorf("read after migration = %+v, want 8 calls in 1 request", read)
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

// Per-name call counts are persisted in tools_json as {name,calls} objects
// and aggregated as real call totals, with the number of requests kept
// separate.
func TestToolCallsPersistedAndAggregated(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.Record(Event{
		Time: base, AccountID: "a", Provider: "codex", Model: "m1", Session: "s1",
		Status: 200, ToolCalls: 9,
		Tools: []ToolUse{{Name: "read", Calls: 8}, {Name: "grep", Calls: 1}},
	})
	s.Record(Event{
		Time: base.Add(time.Minute), AccountID: "a", Provider: "codex", Model: "m1",
		Session: "s1", Status: 200, ToolCalls: 2,
		Tools: []ToolUse{{Name: "read", Calls: 2}},
	})
	s.FlushNow()

	var raw string
	if err := s.db.QueryRow(`SELECT tools_json FROM requests ORDER BY id LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if want := `[{"name":"read","calls":8},{"name":"grep","calls":1}]`; raw != want {
		t.Errorf("tools_json = %s, want %s", raw, want)
	}
	recent, err := s.Recent(context.Background(), 5)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent = %+v err=%v", recent, err)
	}
	var decoded []ToolUse
	for _, ev := range recent {
		if ev.ToolCalls == 9 {
			decoded = ev.Tools
		}
	}
	if len(decoded) != 2 || decoded[0].Name != "read" || decoded[0].Calls != 8 ||
		decoded[1].Name != "grep" || decoded[1].Calls != 1 {
		t.Errorf("decoded tools = %+v", decoded)
	}

	ins, err := s.Insights(context.Background(), InsightsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.Tools) != 1 {
		t.Fatalf("tool insights = %+v, want one model", ins.Tools)
	}
	row := ins.Tools[0]
	if row.Requests != 2 || row.Calls != 11 {
		t.Errorf("model totals = requests %d calls %d, want 2/11", row.Requests, row.Calls)
	}
	if len(row.Tools) != 2 {
		t.Fatalf("tool names = %+v", row.Tools)
	}
	if row.Tools[0].Name != "read" || row.Tools[0].Calls != 10 || row.Tools[0].Requests != 2 {
		t.Errorf("read = %+v, want 10 calls in 2 requests", row.Tools[0])
	}
	if row.Tools[1].Name != "grep" || row.Tools[1].Calls != 1 || row.Tools[1].Requests != 1 {
		t.Errorf("grep = %+v, want 1 call in 1 request", row.Tools[1])
	}
}

// The names-only tools_json shape written by an early v6 build still reads
// back: each name counts as one call per request, the only thing it proves.
func TestToolCallsLegacyNamesShape(t *testing.T) {
	s := openStore(t, Options{})
	base := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(`INSERT INTO requests
		(ts, account, provider, model, status, tool_calls, tools_json)
		VALUES (?,?,?,?,?,?,?)`,
		base.UnixMilli(), "a", "codex", "m1", 200, 2, `["read","grep"]`); err != nil {
		t.Fatal(err)
	}
	ins, err := s.Insights(context.Background(), InsightsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.Tools) != 1 || len(ins.Tools[0].Tools) != 2 {
		t.Fatalf("tool insights = %+v", ins.Tools)
	}
	for _, tc := range ins.Tools[0].Tools {
		if tc.Calls != 1 || tc.Requests != 1 {
			t.Errorf("%s = %+v, want 1 call in 1 request", tc.Name, tc)
		}
	}
}

// TestUsageV7ArchiveFixture is opt-in: set HANGAR_USAGE_FIXTURE to a disposable
// database path to verify the v7 migration preserves request and cancel sums.
// It never runs on its own and prints counts only.
func TestUsageV7ArchiveFixture(t *testing.T) {
	path := os.Getenv("HANGAR_USAGE_FIXTURE")
	if path == "" {
		t.Skip("HANGAR_USAGE_FIXTURE not set")
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	type sums struct {
		requests, cancels, input, output, cancelIn, cancelOut int64
	}
	read := func(q interface {
		QueryRow(string, ...any) *sql.Row
	}) sums {
		var v sums
		if err := q.QueryRow(`SELECT COUNT(*),
			COALESCE(SUM(CASE WHEN status = 499 OR error_kind = 'cancel' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(CASE WHEN status = 499 OR error_kind = 'cancel' THEN input_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 499 OR error_kind = 'cancel' THEN output_tokens ELSE 0 END), 0)
			FROM requests`).Scan(&v.requests, &v.cancels, &v.input, &v.output,
			&v.cancelIn, &v.cancelOut); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := read(raw)
	_ = raw.Close()

	s := openAt(t, path, Options{Retention: 0})
	defer s.Close()
	if v := userVersionOf(t, s); v != schemaVersionV7 {
		t.Fatalf("user_version = %d, want %d", v, schemaVersionV7)
	}
	for _, table := range []string{"stream_samples", "session_tools"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err == nil {
			t.Errorf("retired table %s still exists", table)
		}
	}
	after := read(s.db)
	if before != after {
		t.Fatalf("sums changed: before %+v after %+v", before, after)
	}
	t.Logf("fixture=%s requests=%d cancels=%d input=%d output=%d cancel_in=%d cancel_out=%d",
		path, after.requests, after.cancels, after.input, after.output, after.cancelIn, after.cancelOut)
}

// Classification precedence is fixed: shutdown, cancel, local reject, stream
// failure, missing terminal, other error, ok.
func TestClassifyPrecedence(t *testing.T) {
	cases := []struct {
		name string
		in   Classification
		want Telemetry
	}{
		{
			name: "shutdown wins over everything",
			in:   Classification{Shutdown: true, Cancelled: true, Rejected: true, Status: 200},
			want: Telemetry{Status: 200, Outcome: string(OutcomeInterrupted), UsageState: string(UsageStateNotApplicable),
				ErrorKind: "shutdown", ErrorCode: CodeServerShutdown, Error: ErrorMessage(CodeServerShutdown)},
		},
		{
			name: "cancel beats reject and forces 499",
			in:   Classification{Cancelled: true, Rejected: true, Status: 200, UsageReported: true},
			want: Telemetry{Status: 499, Outcome: string(OutcomeCancelled), UsageState: string(UsageStateNotApplicable),
				ErrorKind: "cancel", ErrorCode: CodeClientCancelled, Error: ErrorMessage(CodeClientCancelled)},
		},
		{
			name: "hang-up after the delivered terminal frame is a delivered answer",
			in: Classification{Cancelled: true, Streamed: true, Dialect: DialectResponses, Observed: true,
				Terminal: true, HTTPStatus: 200, Status: 499, ErrorKind: "cancel", UsageReported: true},
			want: Telemetry{Status: 200, Outcome: string(OutcomeOK), UsageState: string(UsageStateReported)},
		},
		{
			name: "hang-up before the terminal frame is still a cancel",
			in: Classification{Cancelled: true, Streamed: true, Dialect: DialectResponses, Observed: true,
				HTTPStatus: 200, Status: 499, ErrorKind: "cancel", UsageReported: true},
			want: Telemetry{Status: 499, Outcome: string(OutcomeCancelled), UsageState: string(UsageStateReported),
				ErrorKind: "cancel", ErrorCode: CodeClientCancelled, Error: ErrorMessage(CodeClientCancelled)},
		},
		{
			name: "local reject",
			in:   Classification{Rejected: true, RejectCode: CodeModelHidden, Status: 404},
			want: Telemetry{Status: 404, Outcome: string(OutcomeRejected), UsageState: string(UsageStateNotApplicable),
				ErrorKind: "client", ErrorCode: CodeModelHidden, Error: ErrorMessage(CodeModelHidden)},
		},
		{
			name: "unknown reject code is never caller text",
			in:   Classification{Rejected: true, RejectCode: "upstream said sk-secret", Status: 400},
			want: Telemetry{Status: 400, Outcome: string(OutcomeRejected), UsageState: string(UsageStateNotApplicable),
				ErrorKind: "client", ErrorCode: CodeInvalidRequest, Error: ErrorMessage(CodeInvalidRequest)},
		},
		{
			name: "explicit stream failure beats missing terminal",
			in: Classification{Streamed: true, Dialect: DialectResponses, Observed: true,
				TerminalFailed: true, HTTPStatus: 200},
			want: Telemetry{Status: 0, Outcome: string(OutcomeError), UsageState: string(UsageStateUnknown),
				ErrorKind: "stream", ErrorCode: CodeUpstreamStreamFail, Error: ErrorMessage(CodeUpstreamStreamFail)},
		},
		{
			name: "no output but valid terminal is not an error",
			in: Classification{Streamed: true, Dialect: DialectChat, Observed: true,
				Terminal: true, HTTPStatus: 200},
			want: Telemetry{Status: 0, Outcome: string(OutcomeOK), UsageState: string(UsageStateUnknown)},
		},
		{
			name: "missing terminal on a known dialect",
			in: Classification{Streamed: true, Dialect: DialectChat, Observed: true,
				HTTPStatus: 200, UsageReported: true},
			want: Telemetry{Status: 0, Outcome: string(OutcomeError), UsageState: string(UsageStateReported),
				ErrorKind: "incomplete", ErrorCode: CodeMissingTerminal, Error: ErrorMessage(CodeMissingTerminal)},
		},
		{
			name: "unknown dialect gets no terminal inference",
			in:   Classification{Streamed: true, Dialect: DialectUnknown, Observed: true, HTTPStatus: 200},
			want: Telemetry{Status: 0, Outcome: string(OutcomeOK), UsageState: string(UsageStateUnknown)},
		},
		{
			name: "upstream error class",
			in:   Classification{Status: 503, ErrorKind: "transient"},
			want: Telemetry{Status: 503, Outcome: string(OutcomeError), UsageState: string(UsageStateUnknown),
				ErrorKind: "transient", ErrorCode: CodeUpstreamUnavailable, Error: ErrorMessage(CodeUpstreamUnavailable)},
		},
		{
			name: "websocket connection is not applicable to token timing",
			in:   Classification{WS: true, Status: 101},
			want: Telemetry{Status: 101, Outcome: string(OutcomeOK), UsageState: string(UsageStateUnknown)},
		},
		{
			name: "unremarkable success",
			in:   Classification{Status: 200},
			want: Telemetry{Status: 200, Outcome: string(OutcomeOK), UsageState: string(UsageStateUnknown)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.in); got != tc.want {
				t.Errorf("Classify = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Every allowed code has a fixed message, and unknown codes normalize to a
// safe constant instead of carrying caller text.
func TestErrorCodeRegistry(t *testing.T) {
	for _, code := range []string{
		CodeInvalidKey, CodeKeyRateLimited, CodeModelHidden, CodeModelOutOfScope,
		CodeInvalidRequest, CodeNoAccounts, CodeUpstreamRejected, CodeUpstreamUnavailable,
		CodeUpstreamStreamFail, CodeMissingTerminal, CodeClientCancelled,
		CodeServerShutdown, CodeInternalError,
	} {
		if !IsErrorCode(code) || ErrorMessage(code) == "" {
			t.Errorf("code %q missing from registry", code)
		}
	}
	if got := NormalizeErrorCode("bearer sk-live-secret"); got != CodeInternalError {
		t.Errorf("NormalizeErrorCode = %q, want %q", got, CodeInternalError)
	}
	if got := NormalizeErrorCode(""); got != "" {
		t.Errorf("NormalizeErrorCode(empty) = %q, want empty", got)
	}
	if got := LocalRejectCode("whatever"); got != CodeInvalidRequest {
		t.Errorf("LocalRejectCode(unknown) = %q, want %q", got, CodeInvalidRequest)
	}
	for _, tc := range []struct {
		status int
		kind   string
		want   string
	}{
		{200, "", ""},
		{499, "", CodeClientCancelled},
		{401, "auth", CodeInvalidKey},
		{403, "", CodeInvalidKey},
		{429, "", CodeUpstreamRejected},
		{502, "", CodeUpstreamUnavailable},
		{404, "", CodeInvalidRequest},
		{200, "cancel", CodeClientCancelled},
		{200, "shutdown", CodeServerShutdown},
		{200, "incomplete", CodeMissingTerminal},
		{200, "stream", CodeUpstreamStreamFail},
		{200, "quota", CodeUpstreamRejected},
		{200, "client", CodeInvalidRequest},
		{200, "transient", CodeUpstreamUnavailable},
		{200, "mystery", CodeInternalError},
	} {
		if got := FixedErrorCode(tc.status, tc.kind); got != tc.want {
			t.Errorf("FixedErrorCode(%d,%q) = %q, want %q", tc.status, tc.kind, got, tc.want)
		}
	}
}

// ParseFinish recognises the three client-face terminal grammars and ignores
// an in-progress frame that is not terminal.
func TestParseFinishDialects(t *testing.T) {
	cases := map[string]string{
		`{"choices":[{"finish_reason":"length"}]}`: "length",
		`{"response":{"status":"incomplete"}}`:     "incomplete",
		`{"delta":{"stop_reason":"max_tokens"}}`:   "max_tokens",
		`{"choices":[{"delta":{"content":"hi"}}]}`: "",
		`{"response":{"status":"in_progress"}}`:    "",
	}
	for raw, want := range cases {
		if got := ParseFinish([]byte(raw)); got != want {
			t.Errorf("ParseFinish(%s) = %q, want %q", raw, got, want)
		}
	}
}
