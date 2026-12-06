package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

// Sparse UTC-day rollups for the panel's Insights sections. The rollup keeps
// additive counters only: ratios and percentiles are derived when a section is
// read, so merge order never changes a number. Each bucket is written in the
// same transaction as the raw rows it summarises, and a bucket whose day has
// left the retention horizon is removed with those rows.
//
// The JSON shape mirrors the public Counts/Speed types: a reader can merge two
// buckets by adding every counter and multiplying no map entries.

const insightRollupSchema = `
CREATE TABLE IF NOT EXISTS insight_model_daily (
  day_ms      INTEGER NOT NULL,
  provider    TEXT    NOT NULL,
  model       TEXT    NOT NULL,
  rollup_json TEXT    NOT NULL,
  PRIMARY KEY (day_ms, provider, model)
);
CREATE TABLE IF NOT EXISTS insight_tool_daily (
  day_ms   INTEGER NOT NULL,
  provider TEXT    NOT NULL,
  model    TEXT    NOT NULL,
  name     TEXT    NOT NULL,
  calls    INTEGER NOT NULL DEFAULT 0,
  requests INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day_ms, provider, model, name)
);
CREATE INDEX IF NOT EXISTS idx_insight_model_daily_day ON insight_model_daily (day_ms);
CREATE INDEX IF NOT EXISTS idx_insight_tool_daily_day  ON insight_tool_daily (day_ms);
`

// insightRollupHorizon is the longest span a rollup can be asked to cover.
// The panel's sections never read more than this, so backfill does not either.
const insightRollupHorizon = 30 * 24 * time.Hour

// insightErrorsByKind is the fixed error-class breakdown. Unknown classes land
// in Unknown, so the fields always sum to Errors.
type insightErrorsByKind struct {
	Quota      int64 `json:"quota"`
	Auth       int64 `json:"auth"`
	Client     int64 `json:"client"`
	Transient  int64 `json:"transient"`
	Stream     int64 `json:"stream"`
	Incomplete int64 `json:"incomplete"`
	Unknown    int64 `json:"unknown"`
}

// insightRejectionsByCode is the fixed pre-pool rejection breakdown.
type insightRejectionsByCode struct {
	InvalidKey      int64 `json:"invalid_key"`
	KeyRateLimited  int64 `json:"key_rate_limited"`
	ModelHidden     int64 `json:"model_hidden"`
	ModelOutOfScope int64 `json:"model_out_of_scope"`
	InvalidRequest  int64 `json:"invalid_request"`
}

// insightRollup is one (UTC day, provider, model) bucket.
type insightRollup struct {
	Requests              int64                   `json:"requests"`
	OKRequests            int64                   `json:"ok_requests"`
	Errors                int64                   `json:"errors"`
	CancelledRequests     int64                   `json:"cancelled_requests"`
	RejectedRequests      int64                   `json:"rejected_requests"`
	InterruptedRequests   int64                   `json:"interrupted_requests"`
	IncompleteRequests    int64                   `json:"incomplete_requests"`
	UsageReportedRequests int64                   `json:"usage_reported_requests"`
	UsageUnknownRequests  int64                   `json:"usage_unknown_requests"`
	InputTokens           int64                   `json:"input_tokens"`
	OutputTokens          int64                   `json:"output_tokens"`
	CachedTokens          int64                   `json:"cached_tokens"`
	CancelledInputTokens  int64                   `json:"cancelled_input_tokens"`
	CancelledOutputTokens int64                   `json:"cancelled_output_tokens"`
	CancelledCachedTokens int64                   `json:"cancelled_cached_tokens"`
	ErrorsByKind          insightErrorsByKind     `json:"errors_by_kind"`
	RejectionsByCode      insightRejectionsByCode `json:"rejections_by_code"`

	LatencySamples int64            `json:"latency_samples"`
	TTFTSamples    int64            `json:"ttft_samples"`
	LatencyHist    map[string]int64 `json:"latency_histogram,omitempty"`
	TTFTHist       map[string]int64 `json:"ttft_histogram,omitempty"`

	Streams           int64            `json:"streams"`
	MeasuredStreams   int64            `json:"measured_streams"`
	StallRequests     int64            `json:"stall_requests"`
	Stalls            int64            `json:"stalls"`
	GapMaxHist        map[string]int64 `json:"gap_max_histogram,omitempty"`
	ThroughputSamples int64            `json:"throughput_samples"`
	ThroughputTokens  int64            `json:"throughput_tokens"`
	ThroughputMS      int64            `json:"throughput_ms"`
	ToolRequests      int64            `json:"tool_requests"`
	ToolCalls         int64            `json:"tool_calls"`
}

func (r *insightRollup) add(o *insightRollup) {
	r.Requests += o.Requests
	r.OKRequests += o.OKRequests
	r.Errors += o.Errors
	r.CancelledRequests += o.CancelledRequests
	r.RejectedRequests += o.RejectedRequests
	r.InterruptedRequests += o.InterruptedRequests
	r.IncompleteRequests += o.IncompleteRequests
	r.UsageReportedRequests += o.UsageReportedRequests
	r.UsageUnknownRequests += o.UsageUnknownRequests
	r.InputTokens += o.InputTokens
	r.OutputTokens += o.OutputTokens
	r.CachedTokens += o.CachedTokens
	r.CancelledInputTokens += o.CancelledInputTokens
	r.CancelledOutputTokens += o.CancelledOutputTokens
	r.CancelledCachedTokens += o.CancelledCachedTokens
	r.ErrorsByKind.Quota += o.ErrorsByKind.Quota
	r.ErrorsByKind.Auth += o.ErrorsByKind.Auth
	r.ErrorsByKind.Client += o.ErrorsByKind.Client
	r.ErrorsByKind.Transient += o.ErrorsByKind.Transient
	r.ErrorsByKind.Stream += o.ErrorsByKind.Stream
	r.ErrorsByKind.Incomplete += o.ErrorsByKind.Incomplete
	r.ErrorsByKind.Unknown += o.ErrorsByKind.Unknown
	r.RejectionsByCode.InvalidKey += o.RejectionsByCode.InvalidKey
	r.RejectionsByCode.KeyRateLimited += o.RejectionsByCode.KeyRateLimited
	r.RejectionsByCode.ModelHidden += o.RejectionsByCode.ModelHidden
	r.RejectionsByCode.ModelOutOfScope += o.RejectionsByCode.ModelOutOfScope
	r.RejectionsByCode.InvalidRequest += o.RejectionsByCode.InvalidRequest
	r.LatencySamples += o.LatencySamples
	r.TTFTSamples += o.TTFTSamples
	mergeHistogram(&r.LatencyHist, o.LatencyHist)
	mergeHistogram(&r.TTFTHist, o.TTFTHist)
	r.Streams += o.Streams
	r.MeasuredStreams += o.MeasuredStreams
	r.StallRequests += o.StallRequests
	r.Stalls += o.Stalls
	mergeHistogram(&r.GapMaxHist, o.GapMaxHist)
	r.ThroughputSamples += o.ThroughputSamples
	r.ThroughputTokens += o.ThroughputTokens
	r.ThroughputMS += o.ThroughputMS
	r.ToolRequests += o.ToolRequests
	r.ToolCalls += o.ToolCalls
}

func mergeHistogram(dst *map[string]int64, src map[string]int64) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]int64, len(src))
	}
	for k, v := range src {
		(*dst)[k] += v
	}
}

type insightRollupKey struct {
	day      int64
	provider string
	model    string
}

type insightToolKey struct {
	day      int64
	provider string
	model    string
	name     string
}

type insightToolValue struct {
	calls    int64
	requests int64
}

// Register the rollup implementation at package load. The store's hook seam
// keeps the invocation sites independent of this file.
func init() {
	RegisterInsightRollups(InsightRollupHooks{
		Init:   insightRollupBackfill,
		Update: insightRollupUpdate,
		Prune:  insightRollupPrune,
	})
}

func ensureInsightRollupSchema(tx *sql.Tx) error {
	if _, err := tx.Exec(insightRollupSchema); err != nil {
		return fmt.Errorf("usage: create insight rollup tables: %w", err)
	}
	return nil
}

// insightRollupBackfill rebuilds the daily buckets from the retained raw rows.
// It runs inside the v7 migration, after the columns it reads exist. The
// backfill is bounded by the shorter of the section horizon and retention.
func insightRollupBackfill(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error {
	if err := ensureInsightRollupSchema(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM insight_model_daily`); err != nil {
		return fmt.Errorf("usage: clear insight model rollups: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM insight_tool_daily`); err != nil {
		return fmt.Errorf("usage: clear insight tool rollups: %w", err)
	}

	from := now.Add(-insightRollupHorizon)
	if retention > 0 {
		if cutoff := now.Add(-retention); cutoff.After(from) {
			from = cutoff
		}
	}
	from = utcDayStart(from)

	models := make(map[insightRollupKey]*insightRollup)
	tools := make(map[insightToolKey]*insightToolValue)
	rows, err := tx.QueryContext(ctx,
		`SELECT `+eventCols+` FROM requests WHERE ts >= ? AND ts <= ? ORDER BY id ASC`,
		from.UnixMilli(), now.UnixMilli())
	if err != nil {
		return fmt.Errorf("usage: backfill insight rollups: %w", err)
	}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			rows.Close()
			return fmt.Errorf("usage: backfill insight rollups: %w", err)
		}
		accumulateInsightEvent(models, tools, e, now, retention)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("usage: backfill insight rollups: %w", err)
	}
	rows.Close()

	keys := make([]insightRollupKey, 0, len(models))
	for k := range models {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].day != keys[j].day {
			return keys[i].day < keys[j].day
		}
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		return keys[i].model < keys[j].model
	})
	for _, k := range keys {
		if err := writeInsightModelRollup(ctx, tx, k, models[k]); err != nil {
			return err
		}
	}
	return writeInsightToolRollups(ctx, tx, tools)
}

// insightRollupUpdate merges one writer batch into its day buckets. Events are
// grouped first so a batch that touches the same model only reads and writes
// that bucket once.
func insightRollupUpdate(ctx context.Context, tx *sql.Tx, events []Event, now time.Time, retention time.Duration) error {
	if len(events) == 0 {
		return nil
	}
	models := make(map[insightRollupKey]*insightRollup)
	tools := make(map[insightToolKey]*insightToolValue)
	for _, e := range events {
		accumulateInsightEvent(models, tools, e, now, retention)
	}
	keys := make([]insightRollupKey, 0, len(models))
	for k := range models {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].day != keys[j].day {
			return keys[i].day < keys[j].day
		}
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		return keys[i].model < keys[j].model
	})
	for _, k := range keys {
		if err := mergeInsightModelRollup(ctx, tx, k, models[k]); err != nil {
			return err
		}
	}
	return writeInsightToolRollups(ctx, tx, tools)
}

// insightRollupPrune removes buckets for days whose raw rows have left the
// retention horizon. The day that contains the cutoff is removed too: its raw
// rows are only partially retained, so a bucket for it would overstate the
// readable window. Section reads fall back to raw rows for that day.
func insightRollupPrune(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	cutoff := now.Add(-retention).UTC()
	day := utcDayStart(cutoff).UnixMilli()
	if cutoff.Equal(utcDayStart(cutoff)) {
		// The cutoff is a day edge: that whole day is still retained.
		if _, err := tx.ExecContext(ctx, `DELETE FROM insight_model_daily WHERE day_ms < ?`, day); err != nil {
			return fmt.Errorf("usage: prune insight model rollups: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM insight_tool_daily WHERE day_ms < ?`, day); err != nil {
			return fmt.Errorf("usage: prune insight tool rollups: %w", err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM insight_model_daily WHERE day_ms <= ?`, day); err != nil {
		return fmt.Errorf("usage: prune insight model rollups: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM insight_tool_daily WHERE day_ms <= ?`, day); err != nil {
		return fmt.Errorf("usage: prune insight tool rollups: %w", err)
	}
	return nil
}

func writeInsightModelRollup(ctx context.Context, tx *sql.Tx, k insightRollupKey, r *insightRollup) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("usage: encode insight rollup: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO insight_model_daily
		(day_ms, provider, model, rollup_json) VALUES (?,?,?,?)
		ON CONFLICT(day_ms, provider, model) DO UPDATE SET rollup_json=excluded.rollup_json`,
		k.day, k.provider, k.model, string(raw)); err != nil {
		return fmt.Errorf("usage: write insight rollup: %w", err)
	}
	return nil
}

func mergeInsightModelRollup(ctx context.Context, tx *sql.Tx, k insightRollupKey, add *insightRollup) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT rollup_json FROM insight_model_daily
		WHERE day_ms = ? AND provider = ? AND model = ?`, k.day, k.provider, k.model).Scan(&raw)
	existing := &insightRollup{}
	switch {
	case err == nil:
		if err := json.Unmarshal([]byte(raw), existing); err != nil {
			return fmt.Errorf("usage: decode insight rollup: %w", err)
		}
	case err != sql.ErrNoRows:
		return fmt.Errorf("usage: read insight rollup: %w", err)
	}
	existing.add(add)
	return writeInsightModelRollup(ctx, tx, k, existing)
}

func writeInsightToolRollups(ctx context.Context, tx *sql.Tx, tools map[insightToolKey]*insightToolValue) error {
	if len(tools) == 0 {
		return nil
	}
	keys := make([]insightToolKey, 0, len(tools))
	for k := range tools {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].day != keys[j].day {
			return keys[i].day < keys[j].day
		}
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		if keys[i].model != keys[j].model {
			return keys[i].model < keys[j].model
		}
		return keys[i].name < keys[j].name
	})
	for _, k := range keys {
		v := tools[k]
		if _, err := tx.ExecContext(ctx, `INSERT INTO insight_tool_daily
			(day_ms, provider, model, name, calls, requests) VALUES (?,?,?,?,?,?)
			ON CONFLICT(day_ms, provider, model, name) DO UPDATE SET
			  calls = calls + excluded.calls,
			  requests = requests + excluded.requests`,
			k.day, k.provider, k.model, k.name, v.calls, v.requests); err != nil {
			return fmt.Errorf("usage: write insight tool rollup: %w", err)
		}
	}
	return nil
}

// accumulateInsightEvent folds one event into the in-memory buckets. It is
// shared by the writer hook, the migration backfill and the raw partial-day
// reader so all three use one definition of every counter.
func accumulateInsightEvent(models map[insightRollupKey]*insightRollup, tools map[insightToolKey]*insightToolValue, e Event, now time.Time, retention time.Duration) {
	// FlushNow pushes control-character sentinel rows through the same writer
	// to prove the queue drained; they are not real requests and must never
	// create a rollup bucket of their own.
	if len(e.AccountID) > 0 && e.AccountID[0] == 0 {
		return
	}
	if e.Time.IsZero() {
		e.Time = now
	}
	if retention > 0 && e.Time.Before(now.Add(-retention)) {
		return
	}
	// WebSocket usage is connection-level: it stays in the Live feed and is
	// not part of any HTTP inference denominator.
	if e.Face == "responses-ws" {
		return
	}
	day := utcDayStart(e.Time).UnixMilli()
	mk := insightRollupKey{day: day, provider: e.Provider, model: e.Model}
	r := models[mk]
	if r == nil {
		r = &insightRollup{}
		models[mk] = r
	}
	facts := eventInsightFacts(e)
	r.Requests++
	r.InputTokens += e.InputTok
	r.OutputTokens += e.OutputTok
	r.CachedTokens += e.CachedTok

	switch facts.outcome {
	case string(OutcomeOK):
		r.OKRequests++
	case string(OutcomeCancelled):
		r.CancelledRequests++
		r.CancelledInputTokens += e.InputTok
		r.CancelledOutputTokens += e.OutputTok
		r.CancelledCachedTokens += e.CachedTok
	case string(OutcomeRejected):
		r.RejectedRequests++
		addRejection(&r.RejectionsByCode, facts.rejectCode)
	case string(OutcomeInterrupted):
		r.InterruptedRequests++
	case string(OutcomeError):
		fallthrough
	default:
		r.Errors++
		switch facts.errorKind {
		case "quota":
			r.ErrorsByKind.Quota++
		case "auth":
			r.ErrorsByKind.Auth++
		case "client":
			r.ErrorsByKind.Client++
		case "transient":
			r.ErrorsByKind.Transient++
		case "stream":
			r.ErrorsByKind.Stream++
		case "incomplete":
			r.ErrorsByKind.Incomplete++
			r.IncompleteRequests++
		default:
			r.ErrorsByKind.Unknown++
		}
	}

	if facts.outcome != string(OutcomeRejected) && facts.usageState != string(UsageStateNotApplicable) {
		switch facts.usageState {
		case string(UsageStateReported):
			r.UsageReportedRequests++
		case string(UsageStateUnknown):
			r.UsageUnknownRequests++
		}
	}

	if facts.outcome == string(OutcomeOK) {
		if e.LatencyMS > 0 {
			r.LatencySamples++
			addHistogram(&r.LatencyHist, e.LatencyMS)
		}
		// first_token_ms is the v7 field and zero is a real measurement. A
		// pre-v7 row only has ttft_ms, where zero means "not measured".
		if ttft, ok := measuredFirstToken(e); ok && e.Stream {
			r.TTFTSamples++
			addHistogram(&r.TTFTHist, ttft)
		}
	}

	if (facts.outcome == string(OutcomeOK) || facts.outcome == string(OutcomeError)) && e.Stream {
		r.Streams++
		measured := e.GapMaxMS > 0 || e.GenerationMS != nil
		if measured {
			r.MeasuredStreams++
			addHistogram(&r.GapMaxHist, e.GapMaxMS)
			if e.GapMaxMS > 2000 || e.Stalls > 0 {
				r.StallRequests++
			}
		}
		r.Stalls += int64(e.Stalls)
	}

	if facts.outcome == string(OutcomeOK) && e.Stream && e.OutputTok > 0 &&
		e.GenerationMS != nil && *e.GenerationMS >= 250 {
		r.ThroughputSamples++
		r.ThroughputTokens += e.OutputTok
		r.ThroughputMS += *e.GenerationMS
	}

	toolCalls := e.ToolCalls
	if toolCalls <= 0 {
		// A names-only legacy array proves one call per name.
		for _, use := range e.Tools {
			if use.Name == "" {
				continue
			}
			n := use.Calls
			if n < 1 {
				n = 1
			}
			toolCalls += n
		}
	}
	if toolCalls > 0 && tools != nil && facts.outcome != string(OutcomeRejected) &&
		(e.Provider != "" || e.Model != "") {
		r.ToolRequests++
		r.ToolCalls += int64(toolCalls)
		seen := make(map[string]struct{}, len(e.Tools))
		for _, use := range e.Tools {
			if use.Name == "" {
				continue
			}
			if _, dup := seen[use.Name]; dup {
				continue
			}
			seen[use.Name] = struct{}{}
			calls := use.Calls
			if calls < 1 {
				calls = 1
			}
			tk := insightToolKey{day: day, provider: e.Provider, model: e.Model, name: use.Name}
			tv := tools[tk]
			if tv == nil {
				tv = &insightToolValue{}
				tools[tk] = tv
			}
			tv.calls += int64(calls)
			tv.requests++
		}
	}
}

type insightEventFacts struct {
	outcome    string
	errorKind  string
	rejectCode string
	usageState string
}

func eventInsightFacts(e Event) insightEventFacts {
	outcome := e.Outcome
	if outcome == "" {
		outcome = ClassifyLegacyOutcome(e.Status, e.ErrorKind)
	}
	switch outcome {
	case string(OutcomeOK), string(OutcomeError), string(OutcomeCancelled),
		string(OutcomeRejected), string(OutcomeInterrupted):
	default:
		outcome = string(OutcomeError)
	}
	kind := e.ErrorKind
	if e.ErrorCode == CodeMissingTerminal {
		kind = "incomplete"
	}
	switch kind {
	case "quota", "auth", "client", "transient", "stream", "incomplete":
	default:
		kind = "unknown"
	}
	usage := e.UsageState
	if usage == "" {
		usage = legacyUsageState(e)
	}
	return insightEventFacts{
		outcome:    outcome,
		errorKind:  kind,
		rejectCode: rejectionCode(e),
		usageState: usage,
	}
}

func rejectionCode(e Event) string {
	switch e.ErrorCode {
	case CodeInvalidKey, CodeKeyRateLimited, CodeModelHidden,
		CodeModelOutOfScope, CodeInvalidRequest:
		return e.ErrorCode
	}
	switch FixedErrorCode(e.Status, e.ErrorKind) {
	case CodeInvalidKey:
		return CodeInvalidKey
	case CodeKeyRateLimited:
		return CodeKeyRateLimited
	case CodeModelHidden:
		return CodeModelHidden
	case CodeModelOutOfScope:
		return CodeModelOutOfScope
	case CodeInvalidRequest:
		return CodeInvalidRequest
	}
	switch e.Status {
	case 401, 403:
		return CodeInvalidKey
	case 429:
		return CodeKeyRateLimited
	}
	return CodeInvalidRequest
}

func addRejection(r *insightRejectionsByCode, code string) {
	switch code {
	case CodeInvalidKey:
		r.InvalidKey++
	case CodeKeyRateLimited:
		r.KeyRateLimited++
	case CodeModelHidden:
		r.ModelHidden++
	case CodeModelOutOfScope:
		r.ModelOutOfScope++
	default:
		r.InvalidRequest++
	}
}

// measuredFirstToken reports the first-token value the row carries. The v7
// column wins, including a real zero; pre-v7 rows keep ttft_ms, where zero
// meant "not measured".
func measuredFirstToken(e Event) (int64, bool) {
	if e.FirstTokenMS != nil {
		return *e.FirstTokenMS, true
	}
	if e.TTFTMS > 0 {
		return e.TTFTMS, true
	}
	return 0, false
}

func addHistogram(h *map[string]int64, v int64) {
	if *h == nil {
		*h = make(map[string]int64)
	}
	(*h)[strconv.FormatInt(insightBucket(v), 10)]++
}

// insightBucket maps a millisecond value to the lower bound of its bucket.
// The widths match the panel contract: 1 ms below 1 s, then 10 ms, 100 ms and
// 1 s. A bucket key is always the lower bound.
func insightBucket(v int64) int64 {
	if v < 0 {
		v = 0
	}
	switch {
	case v < 1000:
		return v
	case v < 10000:
		return v / 10 * 10
	case v < 60000:
		return v / 100 * 100
	default:
		return v / 1000 * 1000
	}
}

// histogramPercentile reads the interpolated rank (n-1)*p between the two
// bucket lower bounds that contain it. The result is approximate by bucket
// width and is reported rounded to the nearest integer millisecond.
func histogramPercentile(h map[string]int64, n int64, p float64) *int64 {
	if n <= 0 || len(h) == 0 {
		return nil
	}
	keys := make([]int64, 0, len(h))
	for k := range h {
		v, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		keys = append(keys, v)
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	rank := float64(n-1) * p
	loRank := int64(math.Floor(rank))
	hiRank := int64(math.Ceil(rank))
	frac := rank - float64(loRank)
	lo := bucketAtRank(keys, h, loRank)
	hi := bucketAtRank(keys, h, hiRank)
	v := float64(lo) + frac*float64(hi-lo)
	out := int64(math.Round(v))
	return &out
}

func bucketAtRank(keys []int64, h map[string]int64, rank int64) int64 {
	var cumulative int64
	for _, k := range keys {
		cumulative += h[strconv.FormatInt(k, 10)]
		if rank < cumulative {
			return k
		}
	}
	return keys[len(keys)-1]
}

func utcDayStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// ceilUTCDay returns t itself when it is exactly a UTC midnight, otherwise the
// next UTC midnight. It is the first whole day that starts at or after t.
func ceilUTCDay(t time.Time) time.Time {
	day := utcDayStart(t)
	if day.Equal(t.UTC()) {
		return day
	}
	return day.Add(24 * time.Hour)
}
