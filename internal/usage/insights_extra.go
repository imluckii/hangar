package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

// Streaming and tool-call sections of the insights read model. Both are
// window-scoped like the rest of Insights and read only persisted columns;
// tool arguments and any generated text are never stored, so nothing here
// can leak prompt content.

// StreamInsight is one model's streaming quality in the window. Only
// streamed requests that produced at least one measurable gap count; a
// single-token reply has no gap and no throughput.
type StreamInsight struct {
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	Streams       int64   `json:"streams"`
	StallRequests int64   `json:"stall_requests"`
	Stalls        int64   `json:"stalls"`
	GapP50MS      float64 `json:"gap_p50_ms"`
	GapP95MS      float64 `json:"gap_p95_ms"`
	TPSP50        float64 `json:"tps_p50"`
}

// ToolInsight is one model's tool-call story in the window: total calls and
// the deduped tool names with the number of requests that used each.
type ToolInsight struct {
	Provider string      `json:"provider"`
	Model    string      `json:"model"`
	Requests int64       `json:"requests"`
	Calls    int64       `json:"calls"`
	Tools    []ToolCount `json:"tools"`
}

// ToolCount is one tool name with its real call total and the number of
// requests that used it.
type ToolCount struct {
	Name     string `json:"name"`
	Calls    int64  `json:"calls"`
	Requests int64  `json:"requests"`
}

// toolNameRowCap bounds the names reported per model; the totals still cover
// every call.
const toolNameRowCap = 20

// streamInsights computes gap and throughput percentiles per model in one
// pass. The same interpolation rule as percentileSQL is used so the panel's
// numbers stay consistent across sections.
func (s *Store) streamInsights(ctx context.Context, cond string, args []any) ([]StreamInsight, error) {
	query := `
		WITH vals AS (
		  SELECT provider, model, gap_p50_ms AS g, tps_p50 AS t, stalls,
		         ROW_NUMBER() OVER (PARTITION BY provider, model ORDER BY gap_p50_ms) - 1 AS grn,
		         ROW_NUMBER() OVER (PARTITION BY provider, model ORDER BY tps_p50) - 1 AS trn,
		         COUNT(*) OVER (PARTITION BY provider, model) AS n
		  FROM requests
		  WHERE ` + cond + ` AND stream = 1 AND gap_max_ms > 0
		)
		SELECT provider, model, MAX(n),
		       MAX(CASE WHEN grn = CAST((n-1)*0.5 AS INTEGER) THEN g END),
		       MAX(CASE WHEN grn = MIN(CAST((n-1)*0.5 AS INTEGER)+1, n-1) THEN g END),
		       (n-1)*0.5 - CAST((n-1)*0.5 AS INTEGER),
		       MAX(CASE WHEN grn = CAST((n-1)*0.95 AS INTEGER) THEN g END),
		       MAX(CASE WHEN grn = MIN(CAST((n-1)*0.95 AS INTEGER)+1, n-1) THEN g END),
		       (n-1)*0.95 - CAST((n-1)*0.95 AS INTEGER),
		       MAX(CASE WHEN trn = CAST((n-1)*0.5 AS INTEGER) THEN t END),
		       MAX(CASE WHEN trn = MIN(CAST((n-1)*0.5 AS INTEGER)+1, n-1) THEN t END),
		       (n-1)*0.5 - CAST((n-1)*0.5 AS INTEGER),
		       COALESCE(SUM(CASE WHEN stalls > 0 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(stalls), 0)
		FROM vals
		GROUP BY provider, model, n`
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights streams: %w", err)
	}
	defer rows.Close()
	out := make([]StreamInsight, 0, 16)
	for rows.Next() {
		var (
			m                     StreamInsight
			gLo50, gHi50, gFrac50 sql.NullFloat64
			gLo95, gHi95, gFrac95 sql.NullFloat64
			tLo50, tHi50, tFrac50 sql.NullFloat64
		)
		if err := rows.Scan(&m.Provider, &m.Model, &m.Streams,
			&gLo50, &gHi50, &gFrac50, &gLo95, &gHi95, &gFrac95,
			&tLo50, &tHi50, &tFrac50, &m.StallRequests, &m.Stalls); err != nil {
			return nil, fmt.Errorf("usage: insights streams: %w", err)
		}
		m.GapP50MS = interpolate(gLo50, gHi50, gFrac50)
		m.GapP95MS = interpolate(gLo95, gHi95, gFrac95)
		m.TPSP50 = interpolate(tLo50, tHi50, tFrac50)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights streams: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Streams != out[j].Streams {
			return out[i].Streams > out[j].Streams
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}

// toolInsights counts tool calls per model and expands tools_json with
// json_each. Names and per-name call counts are stored per request, so the
// per-name figures are real call totals and the number of requests that used
// the tool. The names-only array shape from an early v6 build counts as one
// call per request. Arguments and content are never stored.
func (s *Store) toolInsights(ctx context.Context, cond string, args []any) ([]ToolInsight, error) {
	rows, err := s.reader().QueryContext(ctx, `
		SELECT provider, model, COUNT(*), COALESCE(SUM(tool_calls), 0)
		FROM requests
		WHERE `+cond+` AND tool_calls > 0
		GROUP BY provider, model`, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights tools: %w", err)
	}
	defer rows.Close()
	out := make([]ToolInsight, 0, 16)
	index := make(map[string]int)
	for rows.Next() {
		var m ToolInsight
		if err := rows.Scan(&m.Provider, &m.Model, &m.Requests, &m.Calls); err != nil {
			return nil, fmt.Errorf("usage: insights tools: %w", err)
		}
		m.Tools = []ToolCount{}
		index[modelKey(m.Provider, m.Model)] = len(out)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights tools: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}

	nameRows, err := s.reader().QueryContext(ctx, `
		WITH names AS (
		  SELECT r.provider AS provider, r.model AS model,
		         CASE WHEN j.type = 'text' THEN j.value
		              ELSE json_extract(j.value, '$.name') END AS name,
		         CASE WHEN j.type = 'text' THEN 1
		              ELSE COALESCE(CAST(json_extract(j.value, '$.calls') AS INTEGER), 1) END AS calls
		  FROM requests r, json_each(r.tools_json) j
		  WHERE `+cond+` AND r.tool_calls > 0 AND json_valid(r.tools_json)
		)
		SELECT provider, model, name, SUM(calls), COUNT(*)
		FROM names
		WHERE name IS NOT NULL AND name != ''
		GROUP BY provider, model, name
		ORDER BY provider, model, SUM(calls) DESC, name`, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: insights tool names: %w", err)
	}
	defer nameRows.Close()
	for nameRows.Next() {
		var (
			provider, model, name string
			calls, requests       int64
		)
		if err := nameRows.Scan(&provider, &model, &name, &calls, &requests); err != nil {
			return nil, fmt.Errorf("usage: insights tool names: %w", err)
		}
		i, ok := index[modelKey(provider, model)]
		if !ok || len(out[i].Tools) >= toolNameRowCap {
			continue
		}
		out[i].Tools = append(out[i].Tools, ToolCount{Name: name, Calls: calls, Requests: requests})
	}
	if err := nameRows.Err(); err != nil {
		return nil, fmt.Errorf("usage: insights tool names: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}
