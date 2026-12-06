package usage

import (
	"context"
	"math"
	"testing"
	"time"
)

// The histogram bucket keys follow the panel contract exactly: 1 ms below a
// second, then 10 ms, 100 ms and 1 s widths, always keyed by the lower bound.
func TestInsightBucketBoundaries(t *testing.T) {
	cases := map[int64]int64{
		-5: 0, 0: 0, 1: 1, 999: 999,
		1000: 1000, 1001: 1000, 1010: 1010, 9999: 9990,
		10000: 10000, 10099: 10000, 59999: 59900,
		60000: 60000, 60_999: 60000, 61_999: 61000,
	}
	for in, want := range cases {
		if got := insightBucket(in); got != want {
			t.Errorf("insightBucket(%d) = %d, want %d", in, got, want)
		}
	}
}

// Percentiles interpolate rank (n-1)*p between the two bucket lower bounds.
func TestHistogramPercentileInterpolates(t *testing.T) {
	hist := map[string]int64{"10": 2, "20": 2} // n=4, ranks 0..3
	cases := []struct {
		p    float64
		want int64
	}{
		{0, 10},
		{0.5, 15}, // rank 1.5 between bucket 10 and 20
		{0.95, 20},
		{1, 20},
	}
	for _, tc := range cases {
		got := histogramPercentile(hist, 4, tc.p)
		if got == nil || *got != tc.want {
			t.Errorf("p%v = %v, want %d", tc.p, got, tc.want)
		}
	}
	if got := histogramPercentile(nil, 0, 0.5); got != nil {
		t.Errorf("empty histogram = %v, want nil", *got)
	}
}

// accumulateInsightEvent is the single source of truth for every rollup
// counter, so exercise each outcome and the subset rules directly.
func TestAccumulateInsightEventCounts(t *testing.T) {
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ttftZero := int64(0)
	gen := int64(1000)
	events := []Event{
		{Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeOK),
			UsageState: string(UsageStateReported), Status: 200, Stream: true,
			LatencyMS: 300, FirstTokenMS: &ttftZero, GenerationMS: &gen,
			InputTok: 100, OutputTok: 50, CachedTok: 25,
			GapMaxMS: 0, ToolCalls: 3,
			Tools: []ToolUse{{Name: "read", Calls: 2}, {Name: "grep", Calls: 1}}},
		{Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeError),
			UsageState: string(UsageStateUnknown), Status: 502, ErrorKind: "stream",
			Stream: true, GapMaxMS: 2500, Stalls: 2, LatencyMS: 10, InputTok: 1},
		{Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeCancelled),
			UsageState: string(UsageStateReported), Status: 499,
			InputTok: 7, OutputTok: 3, CachedTok: 2},
		{Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeRejected),
			UsageState: string(UsageStateNotApplicable), Status: 429,
			ErrorCode: CodeKeyRateLimited},
		{Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeInterrupted),
			UsageState: string(UsageStateUnknown), Status: 502},
		// WebSocket usage is connection-level and stays out of HTTP counts.
		{Time: day, Face: "responses-ws", Provider: "p", Model: "m",
			Outcome: string(OutcomeOK), Status: 200, InputTok: 999},
	}
	models := map[insightRollupKey]*insightRollup{}
	tools := map[insightToolKey]*insightToolValue{}
	for _, e := range events {
		accumulateInsightEvent(models, tools, e, day, 0)
	}
	r := models[insightRollupKey{day: utcDayStart(day).UnixMilli(), provider: "p", model: "m"}]
	if r == nil {
		t.Fatal("no rollup bucket")
	}
	if r.Requests != 5 {
		t.Errorf("requests = %d, want 5 (WS excluded)", r.Requests)
	}
	if sum := r.OKRequests + r.Errors + r.CancelledRequests + r.RejectedRequests + r.InterruptedRequests; sum != r.Requests {
		t.Errorf("outcome sum = %d, want requests %d", sum, r.Requests)
	}
	if r.ErrorsByKind.Unknown != 0 || r.ErrorsByKind.Transient != 0 || r.ErrorsByKind.Stream != 1 {
		t.Errorf("errors by kind = %+v", r.ErrorsByKind)
	}
	if sum := r.ErrorsByKind.Quota + r.ErrorsByKind.Auth + r.ErrorsByKind.Client +
		r.ErrorsByKind.Transient + r.ErrorsByKind.Stream + r.ErrorsByKind.Incomplete +
		r.ErrorsByKind.Unknown; sum != r.Errors {
		t.Errorf("errors by kind sum = %d, want %d", sum, r.Errors)
	}
	if sum := r.RejectionsByCode.InvalidKey + r.RejectionsByCode.KeyRateLimited +
		r.RejectionsByCode.ModelHidden + r.RejectionsByCode.ModelOutOfScope +
		r.RejectionsByCode.InvalidRequest; sum != r.RejectedRequests {
		t.Errorf("rejections sum = %d, want %d", sum, r.RejectedRequests)
	}
	// Reported usage: ok, cancelled (not rejected / not-applicable).
	if r.UsageReportedRequests != 2 || r.UsageUnknownRequests != 2 {
		t.Errorf("usage coverage = reported %d unknown %d, want 2/2",
			r.UsageReportedRequests, r.UsageUnknownRequests)
	}
	if r.InputTokens != 108 || r.OutputTokens != 53 || r.CachedTokens != 27 {
		t.Errorf("tokens = %d/%d/%d", r.InputTokens, r.OutputTokens, r.CachedTokens)
	}
	if r.CancelledInputTokens != 7 || r.CancelledOutputTokens != 3 || r.CancelledCachedTokens != 2 {
		t.Errorf("cancel tokens = %d/%d/%d", r.CancelledInputTokens,
			r.CancelledOutputTokens, r.CancelledCachedTokens)
	}
	if r.TTFTSamples != 1 || r.TTFTHist["0"] != 1 {
		t.Errorf("TTFT = samples %d hist %v, want one zero sample", r.TTFTSamples, r.TTFTHist)
	}
	if r.LatencySamples != 1 || r.LatencyHist["300"] != 1 {
		t.Errorf("latency = samples %d hist %v", r.LatencySamples, r.LatencyHist)
	}
	if r.Streams != 2 || r.MeasuredStreams != 2 || r.StallRequests != 1 || r.Stalls != 2 {
		t.Errorf("streams = %+v", r)
	}
	if r.ThroughputSamples != 1 || r.ThroughputTokens != 50 || r.ThroughputMS != 1000 {
		t.Errorf("throughput = %+v", r)
	}
	if r.ToolRequests != 1 || r.ToolCalls != 3 {
		t.Errorf("tool totals = %d/%d, want 1/3", r.ToolRequests, r.ToolCalls)
	}
	read := tools[insightToolKey{day: utcDayStart(day).UnixMilli(), provider: "p", model: "m", name: "read"}]
	if read == nil || read.calls != 2 || read.requests != 1 {
		t.Errorf("read tool row = %+v", read)
	}

	c := r.counts()
	if c.Requests != 5 || c.ErrorRatePct == nil || math.Abs(*c.ErrorRatePct-50) > 0.01 {
		t.Errorf("counts = %+v", c)
	}
	if c.CacheReadPct == nil || math.Abs(*c.CacheReadPct-25) > 0.01 {
		t.Errorf("cache read = %v, want 25", c.CacheReadPct)
	}
}

// FlushNow's control-character sentinel rows travel through the same writer
// as real events; they must not add a phantom request to any rollup bucket.
func TestAccumulateIgnoresFlushSentinels(t *testing.T) {
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	models := map[insightRollupKey]*insightRollup{}
	tools := map[insightToolKey]*insightToolValue{}
	accumulateInsightEvent(models, tools, Event{Time: day, AccountID: "\x00flush"}, day, 0)
	if len(models) != 0 || len(tools) != 0 {
		t.Fatalf("sentinel created %d model / %d tool buckets", len(models), len(tools))
	}
}

// A whole day inside the window reads the rollup, not the raw rows: deleting
// the raw day must not change the section.
func TestInsightSectionsUseWholeDayRollups(t *testing.T) {
	s := openStore(t, Options{})
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		s.Record(Event{
			Time: day.Add(time.Duration(i) * time.Hour), AccountID: "a",
			Provider: "codex", Model: "m", Status: 200, Stream: true,
			LatencyMS: 100, TTFTMS: 10, InputTok: 10, OutputTok: 5,
			ToolCalls: 1, Tools: []ToolUse{{Name: "read", Calls: 1}},
		})
	}
	s.FlushNow()

	q := InsightsQuery{Since: day, Until: day.Add(24 * time.Hour)}
	before, err := s.InsightOverview(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if before.Totals.Requests != 4 || len(before.Models) != 1 {
		t.Fatalf("overview before = %+v", before)
	}
	if before.Totals.TTFTSamples != 4 {
		t.Errorf("legacy ttft samples = %d, want 4", before.Totals.TTFTSamples)
	}

	// Remove the raw rows for the whole day; the rollup is the only source.
	if _, err := s.db.Exec(`DELETE FROM requests`); err != nil {
		t.Fatal(err)
	}
	after, err := s.InsightOverview(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if after.Totals.Requests != 4 || len(after.Models) != 1 || after.Models[0].Model != "m" {
		t.Errorf("overview from rollup = %+v, want the same day's counters", after)
	}

	tools, err := s.InsightTools(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if tools.Totals.Requests != 4 || tools.Totals.Calls != 4 {
		t.Errorf("tools totals = %+v, want 4/4 from the rollup", tools.Totals)
	}
	if len(tools.TopTools) != 1 || tools.TopTools[0].Name != "read" || tools.TopTools[0].Calls != 4 {
		t.Errorf("top tools = %+v", tools.TopTools)
	}
}

// Multiple days of the same model fold into one section row; the day key is
// storage detail, not a grouping the panel ever sees.
func TestInsightSectionsFoldMultipleDays(t *testing.T) {
	s := openStore(t, Options{})
	day1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	day2 := day1.Add(24 * time.Hour)
	counts := map[time.Time]int{day1: 2, day2: 3}
	for day, n := range counts {
		for i := 0; i < n; i++ {
			s.Record(Event{
				Time: day.Add(time.Duration(i+1) * time.Hour), AccountID: "a",
				Provider: "codex", Model: "m", Status: 200, Stream: true,
				LatencyMS: 100, InputTok: 10, OutputTok: 5,
				ToolCalls: 1, Tools: []ToolUse{{Name: "read", Calls: 1}},
			})
		}
	}
	s.FlushNow()

	q := InsightsQuery{Since: day1, Until: day2.Add(24 * time.Hour)}
	overview, err := s.InsightOverview(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if overview.Totals.Requests != 5 || len(overview.Models) != 1 {
		t.Fatalf("overview = %+v, want 5 requests in one model row", overview)
	}
	if overview.Models[0].Requests != 5 {
		t.Errorf("model requests = %d, want 5", overview.Models[0].Requests)
	}

	tools, err := s.InsightTools(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if tools.Totals.Requests != 5 || tools.Totals.Calls != 5 || len(tools.Tools) != 1 {
		t.Errorf("tools = %+v, want one folded model with 5/5", tools)
	}
	if len(tools.TopTools) != 1 || tools.TopTools[0].Calls != 5 || tools.TopTools[0].Requests != 5 {
		t.Errorf("top tools = %+v", tools.TopTools)
	}
}

func TestAccumulateDerivesToolCallsFromLegacyNames(t *testing.T) {
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	models := map[insightRollupKey]*insightRollup{}
	tools := map[insightToolKey]*insightToolValue{}
	accumulateInsightEvent(models, tools, Event{
		Time: day, Provider: "p", Model: "m", Outcome: string(OutcomeOK),
		Status: 200, Tools: []ToolUse{{Name: "read"}, {Name: "grep"}},
	}, day, 0)
	r := models[insightRollupKey{day: utcDayStart(day).UnixMilli(), provider: "p", model: "m"}]
	if r == nil || r.ToolRequests != 1 || r.ToolCalls != 2 {
		t.Fatalf("tool totals = %+v, want 1 request and 2 derived calls", r)
	}
	if got := tools[insightToolKey{day: utcDayStart(day).UnixMilli(), provider: "p", model: "m", name: "read"}]; got == nil || got.calls != 1 || got.requests != 1 {
		t.Errorf("read row = %+v", got)
	}
}

// The prune keeps buckets fully inside retention and drops the partial day;
// readers then fall back to raw rows for that day.
func TestInsightRollupPruneDropsPartialRetentionDay(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []time.Time{
		now.Add(-72 * time.Hour), // fully expired
		now.Add(-48 * time.Hour), // cutoff day, partially retained
		now.Add(-24 * time.Hour), // retained
	} {
		if _, err := tx.Exec(`INSERT INTO insight_model_daily (day_ms, provider, model, rollup_json)
			VALUES (?,?,?,?)`, utcDayStart(day).UnixMilli(), "p", "m", `{"requests":1}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := insightRollupPrune(context.Background(), tx, now, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT day_ms FROM insight_model_daily ORDER BY day_ms`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var day int64
		if err := rows.Scan(&day); err != nil {
			t.Fatal(err)
		}
		got = append(got, day)
	}
	want := utcDayStart(now.Add(-24 * time.Hour)).UnixMilli()
	if len(got) != 1 || got[0] != want {
		t.Errorf("remaining days = %v, want only %d", got, want)
	}
}

// The new Plan limits path adds each cancelled subtotal to the legacy-free
// totals while still reporting the subtotal fields.
func TestInsightPlanLimitsAddsCancelSubtotals(t *testing.T) {
	s := openStore(t, Options{})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	rows := []struct {
		ago time.Duration
		pct float64
	}{
		{-144 * time.Hour, 10}, {-120 * time.Hour, 60},
		{-96 * time.Hour, 0}, {-72 * time.Hour, 60},
		{-48 * time.Hour, 0}, {-24 * time.Hour, 60},
	}
	for _, r := range rows {
		insertQuotaRow(t, s, now.Add(r.ago), "acct", "codex", "weekly", "Weekly", r.pct, 604800, nil)
	}
	// One plain and one cancelled request inside the -96h..-48h cycle.
	inside := now.Add(-72 * time.Hour)
	s.Record(Event{Time: inside, AccountID: "acct", Provider: "codex", Model: "m",
		Status: 200, InputTok: 100, OutputTok: 10})
	s.Record(Event{Time: inside.Add(time.Hour), AccountID: "acct", Provider: "codex", Model: "m",
		Status: 499, InputTok: 7, OutputTok: 3})
	s.FlushNow()

	got, err := s.InsightPlanLimits(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Cycles) != 1 {
		t.Fatalf("cycles = %+v, want 1", got.Cycles)
	}
	var cycle *PlanQuotaCycle
	for i := range got.Cycles {
		if got.Cycles[i].StartTS.Equal(now.Add(-96 * time.Hour)) {
			cycle = &got.Cycles[i]
		}
	}
	if cycle == nil {
		t.Fatalf("cycle starting -96h missing: %+v", got.Cycles)
	}
	if cycle.CancelledRequests != 1 || cycle.CancelledInputTokens != 7 || cycle.CancelledOutputTokens != 3 {
		t.Errorf("cancel subtotals = %+v", cycle)
	}
	if cycle.Requests != 2 || cycle.InputTokens != 107 || cycle.OutputTokens != 13 {
		t.Errorf("inclusive totals = %+v, want requests 2, tokens 107/13", cycle)
	}
}
