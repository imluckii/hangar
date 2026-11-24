package usage

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestParseUserAgent(t *testing.T) {
	for _, tc := range []struct {
		name, ua, client, version string
	}{
		{"opencode channel path", "opencode/latest/2.4.0/cli", "opencode", "2.4.0"},
		{"opencode short", "opencode/2.3.2", "opencode", "2.3.2"},
		{"t3 nightly", "T3 Code/0.171.0 (Ubuntu 24.4.0; x86_64) unknown (T3 Code; 0.1.12-nightly.20261121.5051)",
			"T3 Code", "0.1.12-nightly.20261121.5051"},
		{"t3 codex exec", "T3 Code/0.172.0 (Ubuntu 24.4.0; x86_64) unknown (codex_exec; 0.172.0)",
			"T3 Code", "0.172.0"},
		{"grok extension carries shell", "grok-code-extension/1.0.92 grok-shell/1.0.92 (linux; x86_64)",
			"grok-shell", "1.0.92"},
		{"grok shell", "grok-shell/1.0.92 (linux; aarch64)", "grok-shell", "1.0.92"},
		{"async openai", "AsyncOpenAI/Python 2.54.0", "AsyncOpenAI", "2.54.0"},
		{"empty", "", "unknown", ""},
		{"blank", "   ", "unknown", ""},
		{"unparseable", "curl/8.5.0", "other", ""},
		{"garbage", "!!! not a ua ???", "other", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, version := ParseUserAgent(tc.ua)
			if client != tc.client || version != tc.version {
				t.Errorf("ParseUserAgent(%q) = %q/%q, want %q/%q",
					tc.ua, client, version, tc.client, tc.version)
			}
		})
	}
}

// insightsFixture writes a small but deliberately awkward dataset: even and
// odd latency counts, one failed request, a sparse session, one sessionless
// request, five client shapes and one model missing from the catalog.
func insightsFixture(t *testing.T, s *Store) time.Time {
	t.Helper()
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	const opencodeUA = "opencode/latest/2.4.0/cli"
	const t3UA = "T3 Code/0.171.0 (Ubuntu 24.4.0; x86_64) unknown (T3 Code; 0.1.12-nightly.20261121.5051)"
	const grokUA = "grok-shell/1.0.92 (linux; x86_64)"

	if _, err := s.InsertEnvironment(context.Background(), Environment{
		Name: "box", KeyName: "fleet", Mode: "direct", LastSeenAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	s.SyncModels([]ModelFact{
		{Provider: "codex", Name: "even", ContextWindow: 1000, Visible: true},
	}, time.Now())

	evenLat := []int64{10, 20, 30, 40}
	evenTTFT := []int64{2, 4, 6, 8}
	for i := range evenLat {
		s.Record(Event{
			Time: base.Add(time.Duration(i) * 30 * time.Second), AccountID: "a",
			Provider: "codex", Model: "even", KeyName: "fleet", Session: "s-even",
			UserAgent: opencodeUA, Status: 200, Stream: true,
			LatencyMS: evenLat[i], TTFTMS: evenTTFT[i],
			InputTok: 100, OutputTok: 10,
		})
	}
	// A failed request counts in requests/errors but must not poison the
	// latency percentiles or the context average.
	s.Record(Event{
		Time: base.Add(90 * time.Second), AccountID: "a", Provider: "codex",
		Model: "even", KeyName: "fleet", Session: "s-even", UserAgent: opencodeUA,
		Status: 500, ErrorKind: "transient", LatencyMS: 1, InputTok: 999,
	})

	oddLat := []int64{100, 200, 300, 400, 500}
	oddTTFT := []int64{10, 20, 30, 40, 50}
	for i := range oddLat {
		s.Record(Event{
			Time: base.Add(time.Duration(2+i) * time.Minute), AccountID: "a",
			Provider: "codex", Model: "odd", KeyName: "fleet", Session: "s-odd",
			UserAgent: t3UA, Status: 200, Stream: true,
			LatencyMS: oddLat[i], TTFTMS: oddTTFT[i],
			InputTok: 500, OutputTok: 100,
		})
	}
	s.Record(Event{
		Time: base.Add(8 * time.Minute), AccountID: "a", Provider: "xai",
		Model: "grok-4", KeyName: "fleet", UserAgent: grokUA, Status: 200,
		Stream: true, LatencyMS: 50, TTFTMS: 5, InputTok: 30, OutputTok: 20,
	})
	s.Record(Event{
		Time: base.Add(9 * time.Minute), AccountID: "b", Provider: "openai",
		Model: "async-model", KeyName: "fleet", Session: "s-async",
		UserAgent: "AsyncOpenAI/Python 2.54.0", Status: 200,
		LatencyMS: 70, InputTok: 10, OutputTok: 5,
	})
	s.Record(Event{
		Time: base.Add(10 * time.Minute), AccountID: "b", Provider: "openai",
		Model: "misc-empty", KeyName: "fleet", Status: 200, LatencyMS: 60,
		InputTok: 10, OutputTok: 5,
	})
	s.Record(Event{
		Time: base.Add(11 * time.Minute), AccountID: "b", Provider: "openai",
		Model: "misc-curl", KeyName: "fleet", Status: 200, LatencyMS: 60,
		InputTok: 10, OutputTok: 5, UserAgent: "curl/8.5.0",
	})
	s.FlushNow()
	return base
}

func TestInsightsAggregation(t *testing.T) {
	s := openStore(t, Options{})
	base := insightsFixture(t, s)

	got, err := s.Insights(context.Background(), InsightsQuery{Since: base.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	byModel := make(map[string]ModelInsight, len(got.Models))
	for _, m := range got.Models {
		byModel[m.Model] = m
	}

	even := byModel["even"]
	if even.Requests != 5 || even.Errors != 1 {
		t.Errorf("even requests/errors = %d/%d, want 5/1", even.Requests, even.Errors)
	}
	// 4 successful samples: p50 interpolates 20/30, p95 interpolates 30/40.
	if even.LatencyP50MS != 25 || even.LatencyP95MS != 38.5 {
		t.Errorf("even latency p50/p95 = %v/%v, want 25/38.5", even.LatencyP50MS, even.LatencyP95MS)
	}
	if even.TTFTP50MS != 5 || even.TTFTP95MS != 7.7 {
		t.Errorf("even ttft p50/p95 = %v/%v, want 5/7.7", even.TTFTP50MS, even.TTFTP95MS)
	}
	if even.OutputTokensPerSec != 500 { // 40 output tokens over 80ms of generation
		t.Errorf("even tokens/sec = %v, want 500", even.OutputTokensPerSec)
	}
	if even.ContextWindow != 1000 || even.ContextFillPct == nil || *even.ContextFillPct != 10 {
		t.Errorf("even context = %d/%v, want 1000/10", even.ContextWindow, even.ContextFillPct)
	}
	if even.ContextFillMaxPct == nil || *even.ContextFillMaxPct != 10 {
		t.Errorf("even max context fill = %v, want 10", even.ContextFillMaxPct)
	}

	odd := byModel["odd"]
	// 5 samples: p50 is the exact middle, p95 interpolates 400/500.
	if odd.LatencyP50MS != 300 || odd.LatencyP95MS != 480 {
		t.Errorf("odd latency p50/p95 = %v/%v, want 300/480", odd.LatencyP50MS, odd.LatencyP95MS)
	}
	if odd.TTFTP50MS != 30 || odd.TTFTP95MS != 48 {
		t.Errorf("odd ttft p50/p95 = %v/%v, want 30/48", odd.TTFTP50MS, odd.TTFTP95MS)
	}
	if math.Abs(odd.OutputTokensPerSec-370.37) > 0.01 {
		t.Errorf("odd tokens/sec = %v, want ~370.37", odd.OutputTokensPerSec)
	}
	// "odd" is not in the catalog: context fields stay absent rather than
	// pretending a window size.
	if odd.ContextWindow != 0 || odd.ContextFillPct != nil || odd.ContextFillMaxPct != nil {
		t.Errorf("odd context = %d/%v/%v, want absent", odd.ContextWindow, odd.ContextFillPct, odd.ContextFillMaxPct)
	}

	// One sample: both percentiles are that sample, not zero.
	grok := byModel["grok-4"]
	if grok.LatencyP50MS != 50 || grok.LatencyP95MS != 50 || grok.TTFTP50MS != 5 {
		t.Errorf("grok single-sample percentiles = %+v", grok)
	}

	// Sessions: s-even spans 0..90s with 5 requests; sessionless requests
	// are not invented as a session.
	if got.SessionCount != 3 {
		t.Errorf("session count = %d, want 3", got.SessionCount)
	}
	sessions := make(map[string]SessionInsight, len(got.Sessions))
	for _, sess := range got.Sessions {
		sessions[sess.Session] = sess
	}
	evenSession := sessions["s-even"]
	if evenSession.Requests != 5 || evenSession.SpanSeconds != 90 ||
		evenSession.Environment != "box" || evenSession.KeyName != "fleet" {
		t.Errorf("s-even = %+v, want 5 requests, 90s, box/fleet", evenSession)
	}
	if !evenSession.FirstTS.Equal(base) || !evenSession.LastTS.Equal(base.Add(90*time.Second)) {
		t.Errorf("s-even span = %v..%v", evenSession.FirstTS, evenSession.LastTS)
	}
	if _, ok := sessions[""]; ok {
		t.Error("empty session leaked into the session rows")
	}

	// Environment rollup counts every request, sessionless ones included.
	if len(got.Environments) != 1 {
		t.Fatalf("environments = %+v, want 1", got.Environments)
	}
	env := got.Environments[0]
	if env.Environment != "box" || env.KeyName != "fleet" || env.Sessions != 3 || env.Requests != 14 {
		t.Errorf("environment = %+v, want box/fleet 3 sessions 14 requests", env)
	}

	// Client matrix: every shape folds into its family; empty and unparseable
	// requests are explicit buckets, never silently dropped.
	clients := make(map[string]ClientInsight, len(got.Clients))
	for _, c := range got.Clients {
		clients[c.Client] = c
	}
	versionOf := func(client string) string {
		c, ok := clients[client]
		if !ok || len(c.Versions) == 0 {
			return "<missing>"
		}
		return c.Versions[0].Version
	}
	for client, wantVersion := range map[string]string{
		"opencode":    "2.4.0",
		"T3 Code":     "0.1.12-nightly.20261121.5051",
		"grok-shell":  "1.0.92",
		"AsyncOpenAI": "2.54.0",
		"unknown":     "",
		"other":       "",
	} {
		if v := versionOf(client); v != wantVersion {
			t.Errorf("client %q version = %q, want %q", client, v, wantVersion)
		}
	}
	if clients["opencode"].Requests != 5 {
		t.Errorf("opencode requests = %d, want 5", clients["opencode"].Requests)
	}
}

// An empty store still answers a complete, non-null shape.
func TestInsightsEmpty(t *testing.T) {
	s := openStore(t, Options{})
	got, err := s.Insights(context.Background(), InsightsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Models == nil || got.Sessions == nil || got.Environments == nil || got.Clients == nil {
		t.Errorf("empty insights returned nil slices: %+v", got)
	}
	if len(got.Models)+len(got.Sessions)+len(got.Environments)+len(got.Clients) != 0 {
		t.Errorf("empty insights = %+v", got)
	}
	if got.SessionCount != 0 || got.SessionsTruncated {
		t.Errorf("empty counts = %d/%v", got.SessionCount, got.SessionsTruncated)
	}
}
