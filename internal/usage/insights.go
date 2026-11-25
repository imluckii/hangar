package usage

import (
	"context"
	"database/sql"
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
		                         THEN CASE WHEN stream = 1 AND ttft_ms > 0 AND ttft_ms < latency_ms
		                                   THEN latency_ms - ttft_ms ELSE latency_ms END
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
	ttft, err := s.percentiles(ctx, "ttft_ms",
		cond+" AND status >= 200 AND status < 400 AND error_kind = '' AND stream = 1 AND ttft_ms > 0", args)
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
