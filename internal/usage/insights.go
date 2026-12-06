package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// Insights is the per-model / per-session / per-client read model behind
// GET /api/admin/insights. Everything is scoped to one window, with the
// same cancel exclusion as every other usage aggregate: a client hanging up
// is not a failed request and would otherwise poison latency percentiles.
type Insights struct {
	Models       []ModelInsight       `json:"models"`
	Sessions     []SessionInsight     `json:"sessions"`
	SessionCount int64                `json:"session_count"`
	Environments []EnvironmentInsight `json:"environments"`
	Clients      []ClientInsight      `json:"clients"`
	// Streams and Tools are the tracking-depth sections: streaming quality
	// and tool-call counts per model. PlanLimits carries the current quota
	// windows, completed cycles and the plan-limit audit trail (always the
	// recent horizon, independent of the requested window).
	Streams    []StreamInsight `json:"streams"`
	Tools      []ToolInsight   `json:"tools"`
	PlanLimits PlanLimits      `json:"plan_limits"`
	// SessionsTruncated reports that the session row cap cut the list; the
	// counts above still describe the whole window.
	SessionsTruncated bool `json:"sessions_truncated,omitempty"`
}

// InsightsQuery selects the window. A zero Since means "all retained data";
// a zero Until means open-ended (now).
type InsightsQuery struct {
	Since time.Time
	Until time.Time
}

// ModelInsight is one model's performance and context story in the window.
// Latency and TTFT percentiles come from successful requests only; TTFT
// additionally needs a streamed row with a real first-token time. Throughput
// is output tokens over generation seconds (latency minus TTFT when the
// stream reported it).
type ModelInsight struct {
	Provider           string   `json:"provider"`
	Model              string   `json:"model"`
	Requests           int64    `json:"requests"`
	Errors             int64    `json:"errors"`
	InputTokens        int64    `json:"input_tokens"`
	OutputTokens       int64    `json:"output_tokens"`
	LatencyP50MS       float64  `json:"latency_p50_ms"`
	LatencyP95MS       float64  `json:"latency_p95_ms"`
	TTFTP50MS          float64  `json:"ttft_p50_ms"`
	TTFTP95MS          float64  `json:"ttft_p95_ms"`
	OutputTokensPerSec float64  `json:"output_tokens_per_sec"`
	ContextWindow      int64    `json:"context_window,omitempty"`
	ContextFillPct     *float64 `json:"context_fill_pct,omitempty"`
	ContextFillMaxPct  *float64 `json:"context_fill_max_pct,omitempty"`
}

// SessionInsight is one conversation/session aggregate. Environment is the
// enrolled machine name owning the consumer key, when the key has one.
type SessionInsight struct {
	Session      string    `json:"session"`
	KeyName      string    `json:"key_name,omitempty"`
	Environment  string    `json:"environment,omitempty"`
	Requests     int64     `json:"requests"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	FirstTS      time.Time `json:"first_ts"`
	LastTS       time.Time `json:"last_ts"`
	SpanSeconds  int64     `json:"span_seconds"`
}

// EnvironmentInsight rolls sessions and traffic up per enrolled machine (or
// per bare consumer key when the key was never enrolled).
type EnvironmentInsight struct {
	KeyName      string    `json:"key_name,omitempty"`
	Environment  string    `json:"environment,omitempty"`
	Sessions     int64     `json:"sessions"`
	Requests     int64     `json:"requests"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	FirstTS      time.Time `json:"first_ts"`
	LastTS       time.Time `json:"last_ts"`
	SpanSeconds  int64     `json:"span_seconds"`
}

// ClientInsight is one client family with its versions, the matrix the panel
// wants: "opencode 2.4.0", "T3 Code 0.1.12-nightly...", "grok-shell 1.0.92".
type ClientInsight struct {
	Client   string                 `json:"client"`
	Requests int64                  `json:"requests"`
	Versions []ClientVersionInsight `json:"versions"`
}

// ClientVersionInsight is one (client, version) cell of that matrix.
type ClientVersionInsight struct {
	Version      string    `json:"version,omitempty"`
	Requests     int64     `json:"requests"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
}

// sessionRowCap bounds one session list; older rows still count in
// SessionCount and the environments summary. A private fleet never gets
// here, but a runaway load test must not produce a 100k-row reply.
const sessionRowCap = 10000

// Insights aggregates one window. See the type docs for the definitions.
func (s *Store) Insights(ctx context.Context, q InsightsQuery) (Insights, error) {
	out := Insights{
		Models:       []ModelInsight{},
		Sessions:     []SessionInsight{},
		Environments: []EnvironmentInsight{},
		Clients:      []ClientInsight{},
		Streams:      []StreamInsight{},
		Tools:        []ToolInsight{},
	}
	cond, args := q.where("")
	modelCond, modelArgs := q.where("r")

	models, err := s.modelInsights(ctx, cond, args)
	if err != nil {
		return Insights{}, err
	}
	if err := s.attachPercentiles(ctx, models, cond, args); err != nil {
		return Insights{}, err
	}
	if err := s.attachContextFill(ctx, models, modelCond, modelArgs); err != nil {
		return Insights{}, err
	}
	// Stable, useful order: biggest token producers first.
	sort.Slice(models, func(i, j int) bool {
		if models[i].OutputTokens != models[j].OutputTokens {
			return models[i].OutputTokens > models[j].OutputTokens
		}
		if models[i].Provider != models[j].Provider {
			return models[i].Provider < models[j].Provider
		}
		return models[i].Model < models[j].Model
	})
	out.Models = models

	sessions, count, truncated, err := s.sessionInsights(ctx, cond, args)
	if err != nil {
		return Insights{}, err
	}
	out.Sessions, out.SessionCount, out.SessionsTruncated = sessions, count, truncated
	if out.Environments, err = s.environmentInsights(ctx, cond, args); err != nil {
		return Insights{}, err
	}
	if out.Clients, err = s.clientInsights(ctx, cond, args); err != nil {
		return Insights{}, err
	}
	if out.Streams, err = s.streamInsights(ctx, cond, args); err != nil {
		return Insights{}, err
	}
	if out.Tools, err = s.toolInsights(ctx, cond, args); err != nil {
		return Insights{}, err
	}
	now := q.Until
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if out.PlanLimits, err = s.PlanLimitHistory(ctx, now); err != nil {
		return Insights{}, err
	}
	return out, nil
}

// where builds the common predicate. alias is the table prefix ("r" in
// joined queries) or empty for plain requests scans.
func (q InsightsQuery) where(alias string) (string, []any) {
	ts := "ts"
	if alias != "" {
		ts = alias + ".ts"
	}
	var sinceMS int64
	if !q.Since.IsZero() {
		sinceMS = q.Since.UnixMilli()
	}
	cond := ts + " >= ? AND " + cancelPredicate
	args := []any{sinceMS}
	if !q.Until.IsZero() {
		cond += " AND " + ts + " < ?"
		args = append(args, q.Until.UnixMilli())
	}
	return cond, args
}

func modelKey(provider, model string) string {
	return provider + "\x00" + model
}

// modelInsights reads totals and throughput for every model in one pass.
func (s *Store) modelInsights(ctx context.Context, cond string, args []any) ([]ModelInsight, error) {
	const ok = `status >= 200 AND status < 400 AND error_kind = ''`
	query := `
		SELECT provider, model,
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN status >= 400 OR error_kind != '' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(output_tokens), 0),
		       COALESCE(SUM(CASE WHEN ` + ok + ` AND output_tokens > 0 AND latency_ms > 0
		                         THEN output_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN ` + ok + ` AND output_tokens > 0 AND latency_ms > 0
		                         THEN CASE WHEN stream = 1
		                                        AND COALESCE(first_token_ms, ttft_ms) IS NOT NULL
		                                        AND COALESCE(first_token_ms, ttft_ms) < latency_ms
		                                   THEN latency_ms - COALESCE(first_token_ms, ttft_ms)
		                                   ELSE latency_ms END
		                         ELSE 0 END), 0)
		FROM requests
		WHERE ` + cond + `
		GROUP BY provider, model`
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights models: %w", err)
	}
	defer rows.Close()
	out := make([]ModelInsight, 0, 16)
	for rows.Next() {
		var (
			m         ModelInsight
			genTokens int64
			genMS     int64
		)
		if err := rows.Scan(&m.Provider, &m.Model, &m.Requests, &m.Errors,
			&m.InputTokens, &m.OutputTokens, &genTokens, &genMS); err != nil {
			return nil, fmt.Errorf("usage: insights models: %w", err)
		}
		if genMS > 0 {
			m.OutputTokensPerSec = round2(float64(genTokens) / (float64(genMS) / 1000))
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights models: %w", err)
	}
	return out, nil
}

// percentileSQL computes p50 and p95 with the same linear interpolation
// always: index = (n-1)*p, interpolated between the two neighbouring ranks.
// Even counts average the two middle values, odd counts land on the middle.
func percentileSQL(metric, cond string) string {
	return `
		WITH vals AS (
		  SELECT provider, model, ` + metric + ` AS v,
		         ROW_NUMBER() OVER (PARTITION BY provider, model ORDER BY ` + metric + `) - 1 AS rn,
		         COUNT(*) OVER (PARTITION BY provider, model) AS n
		  FROM requests
		  WHERE ` + cond + `
		)
		SELECT provider, model,
		       MAX(CASE WHEN rn = CAST((n-1)*0.5 AS INTEGER) THEN v END),
		       MAX(CASE WHEN rn = MIN(CAST((n-1)*0.5 AS INTEGER)+1, n-1) THEN v END),
		       (n-1)*0.5 - CAST((n-1)*0.5 AS INTEGER),
		       MAX(CASE WHEN rn = CAST((n-1)*0.95 AS INTEGER) THEN v END),
		       MAX(CASE WHEN rn = MIN(CAST((n-1)*0.95 AS INTEGER)+1, n-1) THEN v END),
		       (n-1)*0.95 - CAST((n-1)*0.95 AS INTEGER)
		FROM vals
		GROUP BY provider, model, n`
}

type percentilePair struct {
	p50, p95 float64
}

// attachPercentiles fills latency and TTFT percentiles per model.
func (s *Store) attachPercentiles(ctx context.Context, models []ModelInsight, cond string, args []any) error {
	lat, err := s.percentiles(ctx, "latency_ms",
		cond+" AND status >= 200 AND status < 400 AND error_kind = '' AND latency_ms > 0", args)
	if err != nil {
		return err
	}
	ttft, err := s.percentiles(ctx, "COALESCE(first_token_ms, ttft_ms)",
		cond+" AND status >= 200 AND status < 400 AND error_kind = '' AND stream = 1 AND (first_token_ms IS NOT NULL OR ttft_ms > 0)", args)
	if err != nil {
		return err
	}
	for i := range models {
		k := modelKey(models[i].Provider, models[i].Model)
		if p, ok := lat[k]; ok {
			models[i].LatencyP50MS = p.p50
			models[i].LatencyP95MS = p.p95
		}
		if p, ok := ttft[k]; ok {
			models[i].TTFTP50MS = p.p50
			models[i].TTFTP95MS = p.p95
		}
	}
	return nil
}

func (s *Store) percentiles(ctx context.Context, metric, cond string, args []any) (map[string]percentilePair, error) {
	rows, err := s.reader().QueryContext(ctx, percentileSQL(metric, cond), args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights %s percentiles: %w", metric, err)
	}
	defer rows.Close()
	out := make(map[string]percentilePair)
	for rows.Next() {
		var (
			provider, model    string
			lo50, hi50, frac50 sql.NullFloat64
			lo95, hi95, frac95 sql.NullFloat64
		)
		if err := rows.Scan(&provider, &model, &lo50, &hi50, &frac50, &lo95, &hi95, &frac95); err != nil {
			return nil, fmt.Errorf("usage: insights %s percentiles: %w", metric, err)
		}
		out[modelKey(provider, model)] = percentilePair{
			p50: interpolate(lo50, hi50, frac50),
			p95: interpolate(lo95, hi95, frac95),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights %s percentiles: %w", metric, err)
	}
	return out, nil
}

func interpolate(lo, hi, frac sql.NullFloat64) float64 {
	if !lo.Valid {
		return 0
	}
	if !hi.Valid || !frac.Valid {
		return lo.Float64
	}
	return round2(lo.Float64 + frac.Float64*(hi.Float64-lo.Float64))
}

// attachContextFill joins the catalog's context_window onto each model and
// reports average and maximum input fill. Models absent from the catalog (or
// with a zero window) keep the fields absent instead of inventing a size.
func (s *Store) attachContextFill(ctx context.Context, models []ModelInsight, cond string, args []any) error {
	query := `
		SELECT r.provider, r.model, m.context_window,
		       AVG(r.input_tokens), MAX(r.input_tokens)
		FROM requests r
		JOIN models m ON m.provider = r.provider AND m.name = r.model
		WHERE ` + cond + ` AND m.context_window > 0 AND r.input_tokens > 0
		  AND r.status >= 200 AND r.status < 400 AND r.error_kind = ''
		GROUP BY r.provider, r.model, m.context_window`
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("usage: insights context fill: %w", err)
	}
	defer rows.Close()
	out := make(map[string]struct {
		window int64
		avg    float64
		max    float64
	})
	for rows.Next() {
		var (
			provider, model string
			window          int64
			avg, max        float64
		)
		if err := rows.Scan(&provider, &model, &window, &avg, &max); err != nil {
			return fmt.Errorf("usage: insights context fill: %w", err)
		}
		out[modelKey(provider, model)] = struct {
			window int64
			avg    float64
			max    float64
		}{window, avg, max}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("usage: insights context fill: %w", err)
	}
	for i := range models {
		c, ok := out[modelKey(models[i].Provider, models[i].Model)]
		if !ok {
			continue
		}
		avg := round2(c.avg / float64(c.window) * 100)
		max := round2(c.max / float64(c.window) * 100)
		models[i].ContextWindow = c.window
		models[i].ContextFillPct = &avg
		models[i].ContextFillMaxPct = &max
	}
	return nil
}

func (s *Store) sessionInsights(ctx context.Context, cond string, args []any) ([]SessionInsight, int64, bool, error) {
	var count int64
	if err := s.reader().QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT session) FROM requests WHERE `+cond+` AND session != ''`,
		args...).Scan(&count); err != nil {
		return nil, 0, false, fmt.Errorf("usage: insights session count: %w", err)
	}
	query := `
		SELECT r.session, r.key_name, COALESCE(e.name, ''),
		       COUNT(*), COALESCE(SUM(r.input_tokens), 0), COALESCE(SUM(r.output_tokens), 0),
		       MIN(r.ts), MAX(r.ts)
		FROM requests r
		LEFT JOIN environments e ON e.key_name = r.key_name
		WHERE ` + cond + ` AND r.session != ''
		GROUP BY r.session, r.key_name
		ORDER BY MAX(r.ts) DESC, r.session ASC
		LIMIT ?`
	rows, err := s.reader().QueryContext(ctx, query, append(args, sessionRowCap)...)
	if err != nil {
		return nil, 0, false, fmt.Errorf("usage: insights sessions: %w", err)
	}
	defer rows.Close()
	out := make([]SessionInsight, 0, 64)
	for rows.Next() {
		var (
			sess        SessionInsight
			first, last int64
		)
		if err := rows.Scan(&sess.Session, &sess.KeyName, &sess.Environment,
			&sess.Requests, &sess.InputTokens, &sess.OutputTokens,
			&first, &last); err != nil {
			return nil, 0, false, fmt.Errorf("usage: insights sessions: %w", err)
		}
		sess.FirstTS = time.UnixMilli(first).UTC()
		sess.LastTS = time.UnixMilli(last).UTC()
		sess.SpanSeconds = (last - first) / 1000
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("usage: insights sessions: %w", err)
	}
	return out, count, count > int64(len(out)), nil
}

func (s *Store) environmentInsights(ctx context.Context, cond string, args []any) ([]EnvironmentInsight, error) {
	query := `
		SELECT r.key_name, COALESCE(e.name, ''),
		       COUNT(DISTINCT CASE WHEN r.session != '' THEN r.session END),
		       COUNT(*), COALESCE(SUM(r.input_tokens), 0), COALESCE(SUM(r.output_tokens), 0),
		       MIN(r.ts), MAX(r.ts)
		FROM requests r
		LEFT JOIN environments e ON e.key_name = r.key_name
		WHERE ` + cond + `
		GROUP BY r.key_name, e.name
		ORDER BY COUNT(*) DESC, r.key_name ASC`
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights environments: %w", err)
	}
	defer rows.Close()
	out := make([]EnvironmentInsight, 0, 8)
	for rows.Next() {
		var (
			env         EnvironmentInsight
			first, last int64
		)
		if err := rows.Scan(&env.KeyName, &env.Environment, &env.Sessions,
			&env.Requests, &env.InputTokens, &env.OutputTokens,
			&first, &last); err != nil {
			return nil, fmt.Errorf("usage: insights environments: %w", err)
		}
		env.FirstTS = time.UnixMilli(first).UTC()
		env.LastTS = time.UnixMilli(last).UTC()
		env.SpanSeconds = (last - first) / 1000
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights environments: %w", err)
	}
	return out, nil
}

// clientInsights groups by distinct user agent in SQL (a handful of rows),
// then folds those into the client/version matrix in Go. Parsing every
// request row would be wasted work.
func (s *Store) clientInsights(ctx context.Context, cond string, args []any) ([]ClientInsight, error) {
	query := `
		SELECT user_agent, COUNT(*), COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(output_tokens), 0), MIN(ts), MAX(ts)
		FROM requests
		WHERE ` + cond + `
		GROUP BY user_agent`
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights clients: %w", err)
	}
	defer rows.Close()

	type cell struct {
		ClientVersionInsight
	}
	matrix := make(map[string]map[string]*cell)
	for rows.Next() {
		var (
			ua          string
			requests    int64
			in, outTok  int64
			first, last int64
		)
		if err := rows.Scan(&ua, &requests, &in, &outTok, &first, &last); err != nil {
			return nil, fmt.Errorf("usage: insights clients: %w", err)
		}
		client, version := ParseUserAgent(ua)
		byVersion := matrix[client]
		if byVersion == nil {
			byVersion = make(map[string]*cell)
			matrix[client] = byVersion
		}
		c := byVersion[version]
		if c == nil {
			c = &cell{}
			byVersion[version] = c
		}
		c.Version = version
		c.Requests += requests
		c.InputTokens += in
		c.OutputTokens += outTok
		ft := time.UnixMilli(first).UTC()
		lt := time.UnixMilli(last).UTC()
		if c.FirstSeen.IsZero() || ft.Before(c.FirstSeen) {
			c.FirstSeen = ft
		}
		if lt.After(c.LastSeen) {
			c.LastSeen = lt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights clients: %w", err)
	}

	out := make([]ClientInsight, 0, len(matrix))
	for client, byVersion := range matrix {
		ci := ClientInsight{Client: client, Versions: make([]ClientVersionInsight, 0, len(byVersion))}
		for _, c := range byVersion {
			ci.Requests += c.Requests
			ci.Versions = append(ci.Versions, c.ClientVersionInsight)
		}
		sort.Slice(ci.Versions, func(i, j int) bool {
			if ci.Versions[i].Requests != ci.Versions[j].Requests {
				return ci.Versions[i].Requests > ci.Versions[j].Requests
			}
			return ci.Versions[i].Version < ci.Versions[j].Version
		})
		out = append(out, ci)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Client < out[j].Client
	})
	return out, nil
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

// Independent panel sections. The legacy Insights read model above stays as
// the compatibility route; these methods back the per-section endpoints, read
// whole days from the persistent rollups and at most two partial days from raw
// rows, and return explicit coverage counts instead of silently dropping
// measurements.

// InsightModelCap bounds one section's model list; totals still cover every
// row. The panel labels the truncation.
const InsightModelCap = 200

// InsightToolNameCap bounds the tool names reported for one model and in the
// global top list.
const InsightToolNameCap = 20

// InsightThroughputMinSamples is the stream sample floor for a throughput
// figure. Below it the value is null rather than a noisy ranking.
const InsightThroughputMinSamples = 20

// Counts is the shared request/token counter block. Every token total already
// includes the matching cancellation subtotal.
type Counts struct {
	Requests              int64 `json:"requests"`
	OKRequests            int64 `json:"ok_requests"`
	Errors                int64 `json:"errors"`
	CancelledRequests     int64 `json:"cancelled_requests"`
	RejectedRequests      int64 `json:"rejected_requests"`
	InterruptedRequests   int64 `json:"interrupted_requests"`
	IncompleteRequests    int64 `json:"incomplete_requests"`
	UsageReportedRequests int64 `json:"usage_reported_requests"`
	UsageUnknownRequests  int64 `json:"usage_unknown_requests"`

	InputTokens           int64 `json:"input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	CachedTokens          int64 `json:"cached_tokens"`
	CancelledInputTokens  int64 `json:"cancelled_input_tokens"`
	CancelledOutputTokens int64 `json:"cancelled_output_tokens"`
	CancelledCachedTokens int64 `json:"cancelled_cached_tokens"`

	CacheReadPct *float64 `json:"cache_read_pct"`
	ErrorRatePct *float64 `json:"error_rate_pct"`

	ErrorsByKind     insightErrorsByKind     `json:"errors_by_kind"`
	RejectionsByCode insightRejectionsByCode `json:"rejections_by_code"`
}

// Speed is the shared latency/first-token block. Percentiles are approximate
// because they come from sparse histograms; sample counts say how much
// evidence backs each one.
type Speed struct {
	LatencySamples int64  `json:"latency_samples"`
	LatencyP50MS   *int64 `json:"latency_p50_ms"`
	LatencyP95MS   *int64 `json:"latency_p95_ms"`
	TTFTSamples    int64  `json:"ttft_samples"`
	TTFTP50MS      *int64 `json:"ttft_p50_ms"`
	TTFTP95MS      *int64 `json:"ttft_p95_ms"`
}

// Totals is Counts and Speed flattened for one section's total row.
type Totals struct {
	Counts
	Speed
}

// ModelStats is one provider/model row plus its counters and measurements.
type ModelStats struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Counts
	Speed
}

// InsightOverview is the Overview section payload.
type InsightOverview struct {
	Totals          Totals       `json:"totals"`
	Models          []ModelStats `json:"models"`
	ModelsTruncated bool         `json:"models_truncated"`
}

// StreamRow is one model's stream health in the window.
type StreamRow struct {
	Provider           string   `json:"provider"`
	Model              string   `json:"model"`
	Streams            int64    `json:"streams"`
	MeasuredStreams    int64    `json:"measured_streams"`
	StallRequests      int64    `json:"stall_requests"`
	Stalls             int64    `json:"stalls"`
	StallRatePct       *float64 `json:"stall_rate_pct"`
	GapMaxP95MS        *int64   `json:"gap_max_p95_ms"`
	ThroughputSamples  int64    `json:"throughput_samples"`
	OutputTokensPerSec *float64 `json:"output_tokens_per_sec"`
}

// InsightStreams is the Streams section payload.
type InsightStreams struct {
	Streams         []StreamRow `json:"streams"`
	ModelsTruncated bool        `json:"models_truncated"`
}

// ToolRow is one tool name with exact calls and request incidence.
type ToolRow struct {
	Name     string `json:"name"`
	Calls    int64  `json:"calls"`
	Requests int64  `json:"requests"`
}

// ToolModel is one model's tool usage.
type ToolModel struct {
	Provider           string    `json:"provider"`
	Model              string    `json:"model"`
	Requests           int64     `json:"requests"`
	Calls              int64     `json:"calls"`
	Tools              []ToolRow `json:"tools"`
	ToolNamesTruncated bool      `json:"tool_names_truncated"`
}

// InsightToolTotals is the Tools section's overall incidence.
type InsightToolTotals struct {
	Requests int64 `json:"requests"`
	Calls    int64 `json:"calls"`
}

// InsightTools is the Tools section payload.
type InsightTools struct {
	Totals             InsightToolTotals `json:"totals"`
	TopTools           []ToolRow         `json:"top_tools"`
	ToolNamesTruncated bool              `json:"tool_names_truncated"`
	Tools              []ToolModel       `json:"tools"`
	ModelsTruncated    bool              `json:"models_truncated"`
}

// PlanQuotaCycle is a completed cycle as the new Plan limits path reports it:
// requests and tokens already include their cancellation subtotals.
type PlanQuotaCycle struct {
	AccountID             string    `json:"account_id"`
	Provider              string    `json:"provider"`
	WindowKey             string    `json:"window_key"`
	StartTS               time.Time `json:"start_ts"`
	EndTS                 time.Time `json:"end_ts"`
	PeakPercent           float64   `json:"peak_percent"`
	Requests              int64     `json:"requests"`
	InputTokens           int64     `json:"input_tokens"`
	OutputTokens          int64     `json:"output_tokens"`
	CancelledRequests     int64     `json:"cancelled_requests"`
	CancelledInputTokens  int64     `json:"cancelled_input_tokens"`
	CancelledOutputTokens int64     `json:"cancelled_output_tokens"`
}

// PlanQuotaEvent is one plan change with the contract's explicit nulls.
type PlanQuotaEvent struct {
	TS        time.Time `json:"ts"`
	AccountID string    `json:"account_id"`
	Provider  string    `json:"provider"`
	WindowKey string    `json:"window_key"`
	Kind      string    `json:"kind"`
	OldValue  *string   `json:"old_value"`
	NewValue  *string   `json:"new_value"`
}

// InsightPlanLimits is the Plan limits section payload.
type InsightPlanLimits struct {
	Windows         []PlanLimitWindow `json:"windows"`
	Cycles          []PlanQuotaCycle  `json:"cycles"`
	Events          []PlanQuotaEvent  `json:"events"`
	CyclesTruncated bool              `json:"cycles_truncated"`
}

func (r *insightRollup) counts() Counts {
	c := Counts{
		Requests:              r.Requests,
		OKRequests:            r.OKRequests,
		Errors:                r.Errors,
		CancelledRequests:     r.CancelledRequests,
		RejectedRequests:      r.RejectedRequests,
		InterruptedRequests:   r.InterruptedRequests,
		IncompleteRequests:    r.IncompleteRequests,
		UsageReportedRequests: r.UsageReportedRequests,
		UsageUnknownRequests:  r.UsageUnknownRequests,
		InputTokens:           r.InputTokens,
		OutputTokens:          r.OutputTokens,
		CachedTokens:          r.CachedTokens,
		CancelledInputTokens:  r.CancelledInputTokens,
		CancelledOutputTokens: r.CancelledOutputTokens,
		CancelledCachedTokens: r.CancelledCachedTokens,
		ErrorsByKind:          r.ErrorsByKind,
		RejectionsByCode:      r.RejectionsByCode,
	}
	if c.InputTokens > 0 {
		pct := round2(float64(c.CachedTokens) / float64(c.InputTokens) * 100)
		c.CacheReadPct = &pct
	}
	if denom := c.OKRequests + c.Errors; denom > 0 {
		pct := round2(float64(c.Errors) / float64(denom) * 100)
		c.ErrorRatePct = &pct
	}
	return c
}

func (r *insightRollup) speed() Speed {
	return Speed{
		LatencySamples: r.LatencySamples,
		LatencyP50MS:   histogramPercentile(r.LatencyHist, r.LatencySamples, 0.50),
		LatencyP95MS:   histogramPercentile(r.LatencyHist, r.LatencySamples, 0.95),
		TTFTSamples:    r.TTFTSamples,
		TTFTP50MS:      histogramPercentile(r.TTFTHist, r.TTFTSamples, 0.50),
		TTFTP95MS:      histogramPercentile(r.TTFTHist, r.TTFTSamples, 0.95),
	}
}

// InsightOverview answers the Overview section.
func (s *Store) InsightOverview(ctx context.Context, q InsightsQuery) (InsightOverview, error) {
	models, _, err := s.gatherInsight(ctx, q, false)
	if err != nil {
		return InsightOverview{}, err
	}
	rows := make([]ModelStats, 0, len(models))
	var total insightRollup
	for k, r := range models {
		total.add(r)
		rows = append(rows, ModelStats{
			Provider: k.provider,
			Model:    k.model,
			Counts:   r.counts(),
			Speed:    r.speed(),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Requests != rows[j].Requests {
			return rows[i].Requests > rows[j].Requests
		}
		if rows[i].Provider != rows[j].Provider {
			return rows[i].Provider < rows[j].Provider
		}
		return rows[i].Model < rows[j].Model
	})
	truncated := false
	if len(rows) > InsightModelCap {
		rows = rows[:InsightModelCap]
		truncated = true
	}
	return InsightOverview{
		Totals:          Totals{Counts: total.counts(), Speed: total.speed()},
		Models:          rows,
		ModelsTruncated: truncated,
	}, nil
}

// InsightStreams answers the Streams section.
func (s *Store) InsightStreams(ctx context.Context, q InsightsQuery) (InsightStreams, error) {
	models, _, err := s.gatherInsight(ctx, q, false)
	if err != nil {
		return InsightStreams{}, err
	}
	out := InsightStreams{Streams: make([]StreamRow, 0, len(models))}
	for k, r := range models {
		if r.Streams == 0 {
			continue
		}
		row := StreamRow{
			Provider:          k.provider,
			Model:             k.model,
			Streams:           r.Streams,
			MeasuredStreams:   r.MeasuredStreams,
			StallRequests:     r.StallRequests,
			Stalls:            r.Stalls,
			GapMaxP95MS:       histogramPercentile(r.GapMaxHist, r.MeasuredStreams, 0.95),
			ThroughputSamples: r.ThroughputSamples,
		}
		if r.MeasuredStreams > 0 {
			pct := round2(float64(r.StallRequests) / float64(r.MeasuredStreams) * 100)
			row.StallRatePct = &pct
		}
		if r.ThroughputSamples >= InsightThroughputMinSamples && r.ThroughputMS > 0 {
			tps := round2(float64(r.ThroughputTokens) / (float64(r.ThroughputMS) / 1000))
			row.OutputTokensPerSec = &tps
		}
		out.Streams = append(out.Streams, row)
	}
	sort.Slice(out.Streams, func(i, j int) bool {
		if out.Streams[i].Streams != out.Streams[j].Streams {
			return out.Streams[i].Streams > out.Streams[j].Streams
		}
		if out.Streams[i].Provider != out.Streams[j].Provider {
			return out.Streams[i].Provider < out.Streams[j].Provider
		}
		return out.Streams[i].Model < out.Streams[j].Model
	})
	if len(out.Streams) > InsightModelCap {
		out.Streams = out.Streams[:InsightModelCap]
		out.ModelsTruncated = true
	}
	return out, nil
}

// InsightTools answers the Tools section.
func (s *Store) InsightTools(ctx context.Context, q InsightsQuery) (InsightTools, error) {
	models, tools, err := s.gatherInsight(ctx, q, true)
	if err != nil {
		return InsightTools{}, err
	}
	out := InsightTools{
		TopTools: []ToolRow{},
		Tools:    make([]ToolModel, 0, len(models)),
	}
	byModel := make(map[string]map[string]*ToolRow)
	global := make(map[string]*ToolRow)
	for k, r := range models {
		if r.ToolCalls == 0 {
			continue
		}
		out.Totals.Requests += r.ToolRequests
		out.Totals.Calls += r.ToolCalls
		row := ToolModel{
			Provider: k.provider,
			Model:    k.model,
			Requests: r.ToolRequests,
			Calls:    r.ToolCalls,
			Tools:    []ToolRow{},
		}
		out.Tools = append(out.Tools, row)
	}
	// Per-name rows may be spread across days; fold them per model first.
	for k, v := range tools {
		mk := modelKey(k.provider, k.model)
		names := byModel[mk]
		if names == nil {
			names = make(map[string]*ToolRow)
			byModel[mk] = names
		}
		nameRow := names[k.name]
		if nameRow == nil {
			nameRow = &ToolRow{Name: k.name}
			names[k.name] = nameRow
		}
		nameRow.Calls += v.calls
		nameRow.Requests += v.requests

		gr := global[k.name]
		if gr == nil {
			gr = &ToolRow{Name: k.name}
			global[k.name] = gr
		}
		gr.Calls += v.calls
		gr.Requests += v.requests
	}
	for i := range out.Tools {
		names := byModel[modelKey(out.Tools[i].Provider, out.Tools[i].Model)]
		rows := make([]ToolRow, 0, len(names))
		for _, r := range names {
			rows = append(rows, *r)
		}
		sort.Slice(rows, func(a, b int) bool {
			if rows[a].Calls != rows[b].Calls {
				return rows[a].Calls > rows[b].Calls
			}
			return rows[a].Name < rows[b].Name
		})
		if len(rows) > InsightToolNameCap {
			rows = rows[:InsightToolNameCap]
			out.Tools[i].ToolNamesTruncated = true
		}
		out.Tools[i].Tools = rows
	}
	for _, r := range global {
		out.TopTools = append(out.TopTools, *r)
	}
	sort.Slice(out.TopTools, func(a, b int) bool {
		if out.TopTools[a].Calls != out.TopTools[b].Calls {
			return out.TopTools[a].Calls > out.TopTools[b].Calls
		}
		return out.TopTools[a].Name < out.TopTools[b].Name
	})
	if len(out.TopTools) > InsightToolNameCap {
		out.TopTools = out.TopTools[:InsightToolNameCap]
		out.ToolNamesTruncated = true
	}
	sort.Slice(out.Tools, func(a, b int) bool {
		if out.Tools[a].Calls != out.Tools[b].Calls {
			return out.Tools[a].Calls > out.Tools[b].Calls
		}
		if out.Tools[a].Provider != out.Tools[b].Provider {
			return out.Tools[a].Provider < out.Tools[b].Provider
		}
		return out.Tools[a].Model < out.Tools[b].Model
	})
	if len(out.Tools) > InsightModelCap {
		out.Tools = out.Tools[:InsightModelCap]
		out.ModelsTruncated = true
	}
	return out, nil
}

// InsightPlanLimits answers the Plan limits section. It is always the quota
// retention horizon and adds each cancellation subtotal to its cycle totals.
func (s *Store) InsightPlanLimits(ctx context.Context, now time.Time) (InsightPlanLimits, error) {
	plan, err := s.PlanLimitHistory(ctx, now)
	if err != nil {
		return InsightPlanLimits{}, err
	}
	out := InsightPlanLimits{
		Windows:         plan.Windows,
		Cycles:          make([]PlanQuotaCycle, 0, len(plan.Cycles)),
		Events:          make([]PlanQuotaEvent, 0, len(plan.Events)),
		CyclesTruncated: plan.CyclesTruncated,
	}
	if out.Windows == nil {
		out.Windows = []PlanLimitWindow{}
	}
	for _, c := range plan.Cycles {
		out.Cycles = append(out.Cycles, PlanQuotaCycle{
			AccountID:             c.AccountID,
			Provider:              c.Provider,
			WindowKey:             c.WindowKey,
			StartTS:               c.StartTS,
			EndTS:                 c.EndTS,
			PeakPercent:           c.PeakPercent,
			Requests:              c.Requests + c.CancelledRequests,
			InputTokens:           c.InputTokens + c.CancelledInputTokens,
			OutputTokens:          c.OutputTokens + c.CancelledOutputTokens,
			CancelledRequests:     c.CancelledRequests,
			CancelledInputTokens:  c.CancelledInputTokens,
			CancelledOutputTokens: c.CancelledOutputTokens,
		})
	}
	for _, e := range plan.Events {
		out.Events = append(out.Events, PlanQuotaEvent{
			TS:        e.TS,
			AccountID: e.AccountID,
			Provider:  e.Provider,
			WindowKey: e.WindowKey,
			Kind:      e.Kind,
			OldValue:  nullablePlanValue(e.OldValue),
			NewValue:  nullablePlanValue(e.NewValue),
		})
	}
	return out, nil
}

func nullablePlanValue(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// gatherInsight merges the whole-day rollups and at most two raw partial-day
// edges into one set of buckets. Rollup days are [wholeStart, wholeEnd); the
// raw edges are the time before wholeStart and after wholeEnd.
// withTools is false for the Overview and Streams sections: they never read
// per-name tool data, and skipping it avoids decoding every tool bucket in the
// window.
func (s *Store) gatherInsight(ctx context.Context, q InsightsQuery, withTools bool) (map[insightRollupKey]*insightRollup, map[insightToolKey]*insightToolValue, error) {
	to := q.Until
	if to.IsZero() {
		to = s.now().UTC()
	}
	from := q.Since
	if from.IsZero() {
		from = to.Add(-insightRollupHorizon)
	}
	models := make(map[insightRollupKey]*insightRollup)
	var tools map[insightToolKey]*insightToolValue
	if withTools {
		tools = make(map[insightToolKey]*insightToolValue)
	}
	if !from.Before(to) {
		return models, tools, nil
	}

	// Every query below runs in one read-only transaction, so the rollup and
	// raw edges come from the same committed snapshot and a concurrent batch
	// cannot split the window across two states.
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, fmt.Errorf("usage: begin insight snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	wholeStart := ceilUTCDay(from)
	wholeEnd := utcDayStart(to)
	if wholeStart.Before(wholeEnd) {
		if err := readInsightRollups(ctx, tx, wholeStart, wholeEnd, models, tools, withTools); err != nil {
			return nil, nil, err
		}
	}
	if from.Before(wholeStart) {
		end := wholeStart
		if to.Before(end) {
			end = to
		}
		if from.Before(end) {
			if err := readRawInsight(ctx, tx, from, end, models, tools); err != nil {
				return nil, nil, err
			}
		}
	}
	if !wholeEnd.Before(wholeStart) && wholeEnd.Before(to) {
		start := wholeEnd
		if from.After(start) {
			start = from
		}
		if start.Before(to) {
			if err := readRawInsight(ctx, tx, start, to, models, tools); err != nil {
				return nil, nil, err
			}
		}
	}
	return foldInsightDays(models), foldInsightToolDays(tools), nil
}

// insightQuerier is the read surface shared by the snapshot transaction and
// its tests.
type insightQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// foldInsightDays merges the per-day buckets into one bucket per model. Every
// section row is per model, not per day; the day key only exists to read and
// write the sparse storage.
func foldInsightDays(models map[insightRollupKey]*insightRollup) map[insightRollupKey]*insightRollup {
	folded := make(map[insightRollupKey]*insightRollup, len(models))
	for k, r := range models {
		fk := insightRollupKey{provider: k.provider, model: k.model}
		dst := folded[fk]
		if dst == nil {
			dst = &insightRollup{}
			folded[fk] = dst
		}
		dst.add(r)
	}
	return folded
}

// foldInsightToolDays merges per-day name rows into one per model and name.
func foldInsightToolDays(tools map[insightToolKey]*insightToolValue) map[insightToolKey]*insightToolValue {
	folded := make(map[insightToolKey]*insightToolValue, len(tools))
	for k, v := range tools {
		fk := insightToolKey{provider: k.provider, model: k.model, name: k.name}
		dst := folded[fk]
		if dst == nil {
			dst = &insightToolValue{}
			folded[fk] = dst
		}
		dst.calls += v.calls
		dst.requests += v.requests
	}
	return folded
}

func readInsightRollups(ctx context.Context, q insightQuerier, from, to time.Time, models map[insightRollupKey]*insightRollup, tools map[insightToolKey]*insightToolValue, withTools bool) error {
	rows, err := q.QueryContext(ctx, `
		SELECT day_ms, provider, model, rollup_json
		FROM insight_model_daily WHERE day_ms >= ? AND day_ms < ?`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return fmt.Errorf("usage: read insight rollups: %w", err)
	}
	for rows.Next() {
		var (
			day             int64
			provider, model string
			raw             string
		)
		if err := rows.Scan(&day, &provider, &model, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("usage: read insight rollups: %w", err)
		}
		r := &insightRollup{}
		if err := json.Unmarshal([]byte(raw), r); err != nil {
			rows.Close()
			return fmt.Errorf("usage: decode insight rollup: %w", err)
		}
		models[insightRollupKey{day: day, provider: provider, model: model}] = r
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("usage: read insight rollups: %w", err)
	}
	rows.Close()

	if !withTools {
		return nil
	}
	toolRows, err := q.QueryContext(ctx, `
		SELECT day_ms, provider, model, name, calls, requests
		FROM insight_tool_daily WHERE day_ms >= ? AND day_ms < ?`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return fmt.Errorf("usage: read insight tool rollups: %w", err)
	}
	defer toolRows.Close()
	for toolRows.Next() {
		var (
			day             int64
			provider, model string
			name            string
			calls, requests int64
		)
		if err := toolRows.Scan(&day, &provider, &model, &name, &calls, &requests); err != nil {
			return fmt.Errorf("usage: read insight tool rollups: %w", err)
		}
		tools[insightToolKey{day: day, provider: provider, model: model, name: name}] = &insightToolValue{calls: calls, requests: requests}
	}
	if err := toolRows.Err(); err != nil {
		return fmt.Errorf("usage: read insight tool rollups: %w", err)
	}
	return nil
}

func readRawInsight(ctx context.Context, q insightQuerier, from, to time.Time, models map[insightRollupKey]*insightRollup, tools map[insightToolKey]*insightToolValue) error {
	rows, err := q.QueryContext(ctx,
		`SELECT `+eventCols+` FROM requests WHERE ts >= ? AND ts < ? ORDER BY ts ASC, id ASC`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return fmt.Errorf("usage: read insight raw rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return fmt.Errorf("usage: read insight raw rows: %w", err)
		}
		accumulateInsightEvent(models, tools, e, to, 0)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("usage: read insight raw rows: %w", err)
	}
	return nil
}
