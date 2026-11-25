package usage

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"
)

// Quota forecast + plan-limit history. Both read the polled quota_windows
// series and the plan_limit_events audit trail. Nothing here probes an
// upstream: it only projects what the pollers already stored.

const (
	// ForecastHistory is how far back the slope fit looks. Long enough for a
	// weekly window to show a trend, short enough to ignore a plan change
	// from last month.
	ForecastHistory = 48 * time.Hour
	// resetDropPoints: a fall of more than this many percentage points
	// between consecutive samples is a window reset, not a real drain, so the
	// fitted series restarts there.
	resetDropPoints = 30.0
	// ForecastHighConfidence is the usable-sample floor for a high-confidence
	// projection.
	ForecastHighConfidence = 8
	// planEventLimit bounds the events section of the insights reply.
	planEventLimit = 50
)

// PlanHistoryRange is how far back the plan-limit timeline reads: the quota
// snapshot retention, not the forecast's 48h slope window. Cycles and events
// are pruned on this same horizon, so the timeline can show several resets
// without ever referencing rows that are already gone.
func PlanHistoryRange() time.Duration { return quotaRetention }

// ForecastWindow is one account's projection for one quota window.
type ForecastWindow struct {
	AccountID     string     `json:"account_id"`
	Provider      string     `json:"provider"`
	WindowKey     string     `json:"window_key"`
	WindowLabel   string     `json:"window_label"`
	WindowSeconds int64      `json:"window_seconds,omitempty"`
	PercentUsed   float64    `json:"percent_used"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	// SlopePerHour is the least-squares rise in percent-used per hour over
	// the current cycle (post-reset samples only).
	SlopePerHour float64 `json:"slope_per_hour"`
	// HoursToFull is (100-used)/slope when the window is draining toward the
	// cap, measured from the latest observation (LastSeenTS). Absent when the
	// slope is flat or negative, or when the window resets before the
	// projected depletion (see ResetsBeforeFull).
	HoursToFull     *float64   `json:"hours_to_full,omitempty"`
	ProjectedFullAt *time.Time `json:"projected_full_at,omitempty"`
	// ResetsBeforeFull reports that the projection would land after
	// resets_at: the cycle ends before it depletes, so no depletion time is
	// reported.
	ResetsBeforeFull bool      `json:"resets_before_full,omitempty"`
	Confidence       string    `json:"confidence"` // high|low
	Samples          int       `json:"samples"`
	Since            time.Time `json:"since_ts"`
	// LastSeenTS is the newest observation backing this projection, so a
	// stale snapshot is visible to the caller.
	LastSeenTS time.Time `json:"last_seen_ts"`
}

// PlanLimitWindow is the current state of one quota window as the pollers
// observed it: the latest percentage, the reset instant and window duration
// the provider reported, when the current cycle was first seen, and how many
// samples back it. No absolute allowance is inferred: an upstream that only
// publishes percent used and a window length is reported as exactly that.
type PlanLimitWindow struct {
	AccountID     string     `json:"account_id"`
	Provider      string     `json:"provider"`
	WindowKey     string     `json:"window_key"`
	WindowLabel   string     `json:"window_label"`
	WindowSeconds int64      `json:"window_seconds,omitempty"`
	PercentUsed   float64    `json:"percent_used"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	SinceTS       time.Time  `json:"since_ts"`
	Observations  int        `json:"observations"`
}

// PlanLimitCycle is one completed reset-to-reset span of a window, with the
// traffic that landed inside it and the highest percentage observed. It is a
// statement about observed usage only; where the provider exposes a
// percentage and a window duration rather than a numeric allowance, no
// absolute cap is claimed.
type PlanLimitCycle struct {
	AccountID    string    `json:"account_id"`
	Provider     string    `json:"provider"`
	WindowKey    string    `json:"window_key"`
	StartTS      time.Time `json:"start_ts"`
	EndTS        time.Time `json:"end_ts"`
	PeakPercent  float64   `json:"peak_percent"`
	Requests     int64     `json:"requests"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
}

// PlanLimitEvent is one add/remove/length/label change seen by the pollers.
type PlanLimitEvent struct {
	TS        time.Time `json:"ts"`
	AccountID string    `json:"account_id"`
	Provider  string    `json:"provider"`
	WindowKey string    `json:"window_key"`
	Kind      string    `json:"kind"`
	OldValue  string    `json:"old_value,omitempty"`
	NewValue  string    `json:"new_value,omitempty"`
}

// PlanLimits is the plan-limit section of the insights reply. Windows and
// cycles read the quota retention horizon (30d) so several resets can show;
// they carry percent-used and window-duration evidence only, never an
// inferred numeric allowance.
type PlanLimits struct {
	Windows []PlanLimitWindow `json:"windows"`
	Cycles  []PlanLimitCycle  `json:"cycles"`
	Events  []PlanLimitEvent  `json:"events"`
}

// quotaHistoryRow is one quota_windows sample.
type quotaHistoryRow struct {
	TS            time.Time
	Label         string
	PercentUsed   float64
	WindowSeconds int64
	ResetsAt      *time.Time
}

// quotaHistorySeries is every sample for one (account, provider, key).
type quotaHistorySeries struct {
	AccountID     string
	Provider      string
	Key           string
	Label         string
	WindowSeconds int64
	Rows          []quotaHistoryRow
}

// quotaWindowHistory reads the recent polled series grouped per window.
// accountID empty means every account.
func (s *Store) quotaWindowHistory(ctx context.Context, since time.Time, accountID string) ([]*quotaHistorySeries, error) {
	query := `SELECT ts, account_id, provider, window_key, window_label,
		percent_used, window_seconds, resets_at FROM quota_windows WHERE ts >= ?`
	args := []any{since.Unix()}
	if accountID != "" {
		query += " AND account_id = ?"
		args = append(args, accountID)
	}
	query += " ORDER BY ts ASC, rowid ASC"
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: quota history: %w", err)
	}
	defer rows.Close()
	index := make(map[string]*quotaHistorySeries)
	var out []*quotaHistorySeries
	for rows.Next() {
		var (
			ts     int64
			acct   string
			prov   string
			key    string
			label  string
			pct    float64
			secs   int64
			resets sql.NullInt64
		)
		if err := rows.Scan(&ts, &acct, &prov, &key, &label, &pct, &secs, &resets); err != nil {
			return nil, fmt.Errorf("usage: quota history: %w", err)
		}
		k := acct + "\x00" + prov + "\x00" + key
		series := index[k]
		if series == nil {
			series = &quotaHistorySeries{AccountID: acct, Provider: prov, Key: key}
			index[k] = series
			out = append(out, series)
		}
		row := quotaHistoryRow{
			TS:            time.Unix(ts, 0).UTC(),
			Label:         label,
			PercentUsed:   pct,
			WindowSeconds: secs,
		}
		if resets.Valid {
			t := time.Unix(resets.Int64, 0).UTC()
			row.ResetsAt = &t
		}
		series.Rows = append(series.Rows, row)
		series.Label = label
		series.WindowSeconds = secs
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: quota history: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

// quotaResetAdvanced reports a reset implied by the reset instant moving
// forward: a fixed window reports the same instant until it flips.
func quotaResetAdvanced(prev, cur *time.Time) bool {
	if prev == nil || cur == nil {
		return false
	}
	return cur.After(*prev)
}

// quotaCycleStarts returns the index where the current cycle begins and the
// indices where each earlier cycle begins. A reset is a drop of more than
// resetDropPoints, or the reset instant moving forward.
func quotaCycleStarts(rows []quotaHistoryRow) []int {
	starts := []int{0}
	for i := 1; i < len(rows); i++ {
		drop := rows[i-1].PercentUsed - rows[i].PercentUsed
		if drop > resetDropPoints || quotaResetAdvanced(rows[i-1].ResetsAt, rows[i].ResetsAt) {
			starts = append(starts, i)
		}
	}
	return starts
}

// dedupeQuotaRows collapses samples that share a timestamp, keeping the last.
func dedupeQuotaRows(rows []quotaHistoryRow) []quotaHistoryRow {
	if len(rows) < 2 {
		return rows
	}
	out := rows[:1]
	for _, r := range rows[1:] {
		if r.TS.Equal(out[len(out)-1].TS) {
			out[len(out)-1] = r
			continue
		}
		out = append(out, r)
	}
	return out
}

// linearSlopePerHour fits percent-used against hours over rows.
func linearSlopePerHour(rows []quotaHistoryRow) float64 {
	if len(rows) < 2 {
		return 0
	}
	t0 := rows[0].TS
	var n, sumT, sumV, sumTT, sumTV float64
	for _, r := range rows {
		t := r.TS.Sub(t0).Hours()
		n++
		sumT += t
		sumV += r.PercentUsed
		sumTT += t * t
		sumTV += t * r.PercentUsed
	}
	den := n*sumTT - sumT*sumT
	if den == 0 {
		return 0
	}
	return (n*sumTV - sumT*sumV) / den
}

// Forecast projects every quota window's time-to-full from the current
// cycle's burn rate. Reset jumps are excluded by fitting only the samples
// since the most recent reset, and a projection that lands after the known
// reset instant is reported as resets_before_full instead of a depletion
// time. Each row carries its newest observation timestamp so stale snapshots
// stay visible.
func (s *Store) Forecast(ctx context.Context, now, since time.Time) ([]ForecastWindow, error) {
	if since.IsZero() {
		since = now.Add(-ForecastHistory)
	}
	series, err := s.quotaWindowHistory(ctx, since, "")
	if err != nil {
		return nil, err
	}
	out := make([]ForecastWindow, 0, len(series))
	for _, win := range series {
		if len(win.Rows) == 0 {
			continue
		}
		starts := quotaCycleStarts(win.Rows)
		cycle := dedupeQuotaRows(win.Rows[starts[len(starts)-1]:])
		if len(cycle) == 0 {
			continue
		}
		latest := cycle[len(cycle)-1]
		slope := linearSlopePerHour(cycle)
		f := ForecastWindow{
			AccountID:     win.AccountID,
			Provider:      win.Provider,
			WindowKey:     win.Key,
			WindowLabel:   win.Label,
			WindowSeconds: win.WindowSeconds,
			PercentUsed:   round2(latest.PercentUsed),
			ResetsAt:      latest.ResetsAt,
			SlopePerHour:  round4(slope),
			Confidence:    "low",
			Samples:       len(cycle),
			Since:         cycle[0].TS,
			LastSeenTS:    latest.TS,
		}
		if len(cycle) >= ForecastHighConfidence {
			f.Confidence = "high"
		}
		if f.PercentUsed >= 100 {
			zero := 0.0
			f.HoursToFull = &zero
			at := latest.TS
			f.ProjectedFullAt = &at
		} else if slope > 0 {
			hours := round2((100 - f.PercentUsed) / slope)
			at := latest.TS.Add(time.Duration(hours * float64(time.Hour)))
			// A projection past the known reset instant is not depletion of
			// this cycle: report the expiry evidence instead of a bogus time.
			if f.ResetsAt != nil && at.After(*f.ResetsAt) {
				f.ResetsBeforeFull = true
			} else {
				f.HoursToFull = &hours
				f.ProjectedFullAt = &at
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].WindowKey < out[j].WindowKey
	})
	return out, nil
}

// PlanLimitHistory builds the insights plan_limits section over the quota
// retention horizon (PlanHistoryRange), not the forecast's 48h slope window:
// the timeline should show several resets when the stored history has them.
// It reports observed evidence only: percent used, window duration and reset
// instants exactly as the providers expose them. When an upstream publishes
// only a percentage and a window length, no absolute numeric cap is inferred
// or claimed.
func (s *Store) PlanLimitHistory(ctx context.Context, now time.Time) (PlanLimits, error) {
	out := PlanLimits{
		Windows: []PlanLimitWindow{},
		Cycles:  []PlanLimitCycle{},
		Events:  []PlanLimitEvent{},
	}
	series, err := s.quotaWindowHistory(ctx, now.Add(-PlanHistoryRange()), "")
	if err != nil {
		return PlanLimits{}, err
	}
	for _, win := range series {
		if len(win.Rows) == 0 {
			continue
		}
		starts := quotaCycleStarts(win.Rows)
		currentStart := starts[len(starts)-1]
		currentRows := dedupeQuotaRows(win.Rows[currentStart:])
		latest := win.Rows[len(win.Rows)-1]
		out.Windows = append(out.Windows, PlanLimitWindow{
			AccountID:     win.AccountID,
			Provider:      win.Provider,
			WindowKey:     win.Key,
			WindowLabel:   win.Label,
			WindowSeconds: win.WindowSeconds,
			PercentUsed:   round2(latest.PercentUsed),
			ResetsAt:      latest.ResetsAt,
			SinceTS:       win.Rows[currentStart].TS,
			Observations:  len(currentRows),
		})
		// Completed cycles: every span between consecutive reset starts.
		for k := 0; k+1 < len(starts); k++ {
			from, to := starts[k], starts[k+1]
			cycleRows := win.Rows[from:to]
			if len(cycleRows) == 0 {
				continue
			}
			peak := cycleRows[0].PercentUsed
			for _, r := range cycleRows {
				if r.PercentUsed > peak {
					peak = r.PercentUsed
				}
			}
			startTS, endTS := cycleRows[0].TS, win.Rows[to].TS
			var requests, in, outTok int64
			if err := s.reader().QueryRowContext(ctx, `
				SELECT COUNT(*), COALESCE(SUM(input_tokens), 0),
				       COALESCE(SUM(output_tokens), 0)
				FROM requests
				WHERE account = ? AND ts >= ? AND ts < ? AND `+cancelPredicate,
				win.AccountID, startTS.UnixMilli(), endTS.UnixMilli(),
			).Scan(&requests, &in, &outTok); err != nil {
				return PlanLimits{}, fmt.Errorf("usage: plan cycle traffic: %w", err)
			}
			out.Cycles = append(out.Cycles, PlanLimitCycle{
				AccountID:    win.AccountID,
				Provider:     win.Provider,
				WindowKey:    win.Key,
				StartTS:      startTS,
				EndTS:        endTS,
				PeakPercent:  round2(peak),
				Requests:     requests,
				InputTokens:  in,
				OutputTokens: outTok,
			})
		}
	}

	rows, err := s.reader().QueryContext(ctx, `
		SELECT ts, account_id, provider, window_key, kind, old_value, new_value
		FROM plan_limit_events ORDER BY ts DESC, id DESC LIMIT ?`, planEventLimit)
	if err != nil {
		return PlanLimits{}, fmt.Errorf("usage: plan limit events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			ts int64
			ev PlanLimitEvent
		)
		if err := rows.Scan(&ts, &ev.AccountID, &ev.Provider, &ev.WindowKey,
			&ev.Kind, &ev.OldValue, &ev.NewValue); err != nil {
			return PlanLimits{}, fmt.Errorf("usage: plan limit events: %w", err)
		}
		ev.TS = time.Unix(ts, 0).UTC()
		out.Events = append(out.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return PlanLimits{}, fmt.Errorf("usage: plan limit events: %w", err)
	}
	sort.Slice(out.Cycles, func(i, j int) bool {
		return out.Cycles[i].StartTS.After(out.Cycles[j].StartTS)
	})
	return out, nil
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}
