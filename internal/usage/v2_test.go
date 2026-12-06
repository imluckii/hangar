package usage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestDeepCaptureV7Columns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := Open(path, Options{Now: func() time.Time { return time.Unix(1795039714, 0) }})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	s.Record(Event{
		Time: time.Unix(1795039714, 0), AccountID: "a", Provider: "codex",
		Model: "gpt-6.1-sol", KeyName: "env", Face: "responses", Stream: true,
		Status: 200, LatencyMS: 1200, TTFTMS: 300,
		InputTok: 1000, OutputTok: 500, CachedTok: 800,
		ReasoningTok: 320, CacheWriteTok: 40, Finish: "stop",
		BytesIn: 12345, BytesOut: 6789, Attempts: 2,
		Session: "sess-1", UserAgent: "codex-cli/1.0", Effort: "max",
	})
	s.FlushNow()

	e, err := s.Recent(t.Context(), 5)
	if err != nil || len(e) != 1 {
		t.Fatalf("recent: %v %+v", err, e)
	}
	got := e[0]
	// v7 keeps reasoning, cache-write, finish and effort, and aliases the
	// deprecated ttft/attempts values onto the nullable new measurements.
	if got.ReasoningTok != 320 || got.CacheWriteTok != 40 || got.Finish != "stop" ||
		got.Effort != "max" {
		t.Errorf("retained capture roundtrip = %+v", got)
	}
	if got.FirstTokenMS == nil || *got.FirstTokenMS != 300 || got.TTFTMS != 300 {
		t.Errorf("first token alias = %+v", got)
	}
	if got.AttemptCount == nil || *got.AttemptCount != 2 || got.Attempts != 2 {
		t.Errorf("attempt alias = %+v", got)
	}
	// Retired raw fields are never written again.
	if got.BytesIn != 0 || got.BytesOut != 0 || got.Session != "" || got.UserAgent != "" {
		t.Errorf("retired raw fields persisted = %+v", got)
	}
}

func TestSyncModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	now := time.Unix(1795039714, 0)

	facts := []ModelFact{
		{Provider: "codex", Name: "gpt-6.1-sol", DisplayName: "GPT-6.1 Sol", ContextWindow: 272000, Visible: true},
		{Provider: "zai", Name: "glm-5.3-flash", DisplayName: "GLM-5.3 Flash", ContextWindow: 200000, Visible: false},
	}
	s.SyncModels(facts, now)
	s.SyncModels(facts, now.Add(time.Minute)) // hash hit: still fine to re-run

	var name string
	var ctx int64
	err = s.db.QueryRow(`SELECT name, context_window FROM models WHERE provider='codex' AND name='gpt-6.1-sol'`).
		Scan(&name, &ctx)
	if err != nil || name != "gpt-6.1-sol" || ctx != 272000 {
		t.Errorf("models row = %q %d err=%v", name, ctx, err)
	}
	// v7 retired the five unread catalog columns.
	for _, col := range []string{"display_name", "reasoning_levels", "visible", "first_seen_ts", "last_seen_ts"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('models') WHERE name = ?`, col).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("models.%s still exists", col)
		}
	}

	// Rotation: one row leaves the catalog, one joins. The departed row's
	// history stays (no delete), the newcomer appears.
	s.SyncModels([]ModelFact{
		{Provider: "codex", Name: "gpt-6.1-sol", DisplayName: "GPT-6.1 Sol", ContextWindow: 272000, Visible: true},
		{Provider: "codex", Name: "gpt-6.2-sol", DisplayName: "GPT-6.2 Sol", ContextWindow: 272000, Visible: true},
	}, now.Add(2*time.Minute))

	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM models`).Scan(&count); err != nil || count != 3 {
		t.Errorf("models count after rotation = %d err=%v", count, err)
	}
}

func TestParseFinish(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		{`{"choices":[{"finish_reason":"stop"}],"usage":{}}`, "stop"},
		{`{"choices":[{"finish_reason":"tool_calls"}]}`, "tool_calls"},
		{`{"response":{"status":"completed"}}`, ""},
		{`{"response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`, "max_output_tokens"},
		{`{"stop_reason":"max_tokens"}`, "max_tokens"},
		{`{"stop_reason":"end_turn"}`, ""},
		{`{"usage":{"input_tokens":1}}`, ""},
	}
	for _, c := range cases {
		if got := ParseFinish([]byte(c.body)); got != c.want {
			t.Errorf("ParseFinish(%s) = %q, want %q", c.body, got, c.want)
		}
	}
}

func TestParseUsageReasoningAndCacheWrite(t *testing.T) {
	tok, ok := ParseUsage([]byte(`{"usage":{"input_tokens":100,"output_tokens":50,"input_tokens_details":{"cached_tokens":80},"output_tokens_details":{"reasoning_tokens":30}}}`))
	if !ok || tok.Input != 100 || tok.Output != 50 || tok.Cached != 80 || tok.Reasoning != 30 {
		t.Errorf("responses shape = %+v ok=%v", tok, ok)
	}
	tok, ok = ParseUsage([]byte(`{"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":4},"completion_tokens_details":{"reasoning_tokens":2}}}`))
	if !ok || tok.Input != 10 || tok.Reasoning != 2 || tok.Cached != 4 {
		t.Errorf("chat shape = %+v ok=%v", tok, ok)
	}
	tok, ok = ParseUsage([]byte(`{"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":7,"cache_creation_input_tokens":3}}`))
	if !ok || tok.Input != 20 || tok.Cached != 7 || tok.CacheWrite != 3 {
		t.Errorf("anthropic shape = %+v ok=%v", tok, ok)
	}
}
