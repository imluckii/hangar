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
	Kind          WindowKind `json:"kind"`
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
	ProjectionStatus string    `json:"projection_status"`
	Confidence       string    `json:"confidence"` // high|low
	Samples          int       `json:"samples"`
	Since            time.Time `json:"since_ts"`
	// LastSeenTS is the newest observation backing this projection, so a
	// stale snapshot is visible to the caller.
	LastSeenTS time.Time `json:"last_seen_ts"`
}

// Projection statuses. Status precedence: rolling/unknown, then stale, then
// full, projected or resets_before_full, then insufficient.
const (
	ProjectionProjected        = "projected"
	ProjectionFull             = "full"
	ProjectionResetsBeforeFull = "resets_before_full"
	ProjectionInsufficient     = "insufficient"
	ProjectionStale            = "stale"
	ProjectionRolling          = "rolling"
	ProjectionUnknown          = "unknown"
	// forecastStaleAfter suppresses a fixed projection this long after its
	// last observation, or once its reset instant has passed.
	forecastStaleAfter = 10 * time.Minute
	// ForecastMinSamples is the distinct-observation floor for any
	// projection.
	ForecastMinSamples = 3
)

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
	Kind          WindowKind `json:"kind"`
	WindowSeconds int64      `json:"window_seconds"`
	PercentUsed   float64    `json:"percent_used"`
	ResetsAt      *time.Time `json:"resets_at"`
	SinceTS       time.Time  `json:"since_ts"`
	LastSeenTS    time.Time  `json:"last_seen_ts"`
	Observations  int        `json:"observations"`
	// Freshness is current within ten minutes of the last observation and
	// stale afterwards.
	Freshness string `json:"freshness"`
}

// Plan window freshness values.
const (
	FreshnessCurrent = "current"
	FreshnessStale   = "stale"
	// planWindowStaleAfter matches the forecast's staleness horizon.
	planWindowStaleAfter = 10 * time.Minute
)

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
	// Cancelled* carry the attributed client-cancel subtotal separately, so
	// the legacy requests/tokens fields keep their historical cancel-free
	// meaning. The new Plan limits path adds each subtotal to its field.
	CancelledRequests     int64 `json:"cancelled_requests"`
	CancelledInputTokens  int64 `json:"cancelled_input_tokens"`
	CancelledOutputTokens int64 `json:"cancelled_output_tokens"`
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
	// CyclesTruncated reports that the 200-cycle cap cut the newest list.
	CyclesTruncated bool `json:"cycles_truncated"`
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
// accountID empty means every account. One predecessor observation per
// identity (the newest row before since) is included so the first in-range
// boundary can be classified without inventing one. The predecessor only
// seeds segmentation; cycles still need two evidenced in-range boundaries.
func (s *Store) quotaWindowHistory(ctx context.Context, since, until time.Time, accountID string) ([]*quotaHistorySeries, error) {
	seriesByKey := make(map[string]*quotaHistorySeries)
	appendRow := func(acct, prov, key, label string, ts int64, pct float64, secs int64, resets sql.NullInt64) {
		k := acct + "\x00" + prov + "\x00" + key
		series := seriesByKey[k]
		if series == nil {
			series = &quotaHistorySeries{AccountID: acct, Provider: prov, Key: key}
			seriesByKey[k] = series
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
	}

	// Find the identities present in the range through the ts index, then read
	// each identity through the (account, provider, key, ts) index. A single
	// ORDER BY identity,ts query would scan the whole retained window history
	// to avoid a sort, which makes the 48h forecast pay for the 30d range.
	type ident struct{ account, provider, key string }
	identQuery := `SELECT DISTINCT account_id, provider, window_key FROM quota_windows WHERE ts >= ?`
	identArgs := []any{since.Unix()}
	if !until.IsZero() {
		identQuery += " AND ts <= ?"
		identArgs = append(identArgs, until.Unix())
	}
	if accountID != "" {
		identQuery += " AND account_id = ?"
		identArgs = append(identArgs, accountID)
	}
	idRows, err := s.reader().QueryContext(ctx, identQuery, identArgs...)
	if err != nil {
		return nil, fmt.Errorf("usage: quota history identities: %w", err)
	}
	var idents []ident
	for idRows.Next() {
		var id ident
		if err := idRows.Scan(&id.account, &id.provider, &id.key); err != nil {
			idRows.Close()
			return nil, fmt.Errorf("usage: quota history identities: %w", err)
		}
		idents = append(idents, id)
	}
	if err := idRows.Err(); err != nil {
		idRows.Close()
		return nil, fmt.Errorf("usage: quota history identities: %w", err)
	}
	idRows.Close()

	// The identity is already known, so leave it and the label out of the
	// per-row projection: scanning three repeated strings per row dominates
	// the cost at 30 days of poll history. The label is read once per series
	// from its newest row below.
	const rangeCols = `ts, percent_used, window_seconds, resets_at`
	rangeQuery := `SELECT ` + rangeCols + ` FROM quota_windows
		WHERE account_id = ? AND provider = ? AND window_key = ? AND ts >= ?`
	for _, id := range idents {
		args := []any{id.account, id.provider, id.key, since.Unix()}
		q := rangeQuery
		if !until.IsZero() {
			q += " AND ts <= ?"
			args = append(args, until.Unix())
		}
		// Unique identity+ts lets the index satisfy this order directly.
		q += " ORDER BY ts ASC"
		rows, err := s.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("usage: quota history: %w", err)
		}
		for rows.Next() {
			var (
				ts     int64
				pct    float64
				secs   int64
				resets sql.NullInt64
			)
			if err := rows.Scan(&ts, &pct, &secs, &resets); err != nil {
				rows.Close()
				return nil, fmt.Errorf("usage: quota history: %w", err)
			}
			appendRow(id.account, id.provider, id.key, "", ts, pct, secs, resets)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("usage: quota history: %w", err)
		}
		rows.Close()
	}

	// One predecessor per identity present in range. The identity index reads
	// it backwards directly instead of ranking the full history.
	predQuery := `SELECT ` + rangeCols + ` FROM quota_windows
		WHERE account_id = ? AND provider = ? AND window_key = ? AND ts < ?
		ORDER BY ts DESC LIMIT 1`
	for _, id := range idents {
		var (
			ts     int64
			pct    float64
			secs   int64
			resets sql.NullInt64
		)
		err := s.reader().QueryRowContext(ctx, predQuery, id.account, id.provider, id.key, since.Unix()).
			Scan(&ts, &pct, &secs, &resets)
		switch {
		case err == sql.ErrNoRows:
			continue
		case err != nil:
			return nil, fmt.Errorf("usage: quota history predecessor: %w", err)
		}
		appendRow(id.account, id.provider, id.key, "", ts, pct, secs, resets)
	}

	// Series label is the newest observation's label; older labels are not
	// part of the current window identity.
	labelQuery := `SELECT window_label FROM quota_windows
		WHERE account_id = ? AND provider = ? AND window_key = ?
		ORDER BY ts DESC LIMIT 1`
	for _, id := range idents {
		series := seriesByKey[id.account+"\x00"+id.provider+"\x00"+id.key]
		if series == nil {
			continue
		}
		if err := s.reader().QueryRowContext(ctx, labelQuery, id.account, id.provider, id.key).
			Scan(&series.Label); err != nil && err != sql.ErrNoRows {
			return nil, fmt.Errorf("usage: quota history label: %w", err)
		}
	}

	out := make([]*quotaHistorySeries, 0, len(seriesByKey))
	for _, series := range seriesByKey {
		sort.SliceStable(series.Rows, func(i, j int) bool {
			return series.Rows[i].TS.Before(series.Rows[j].TS)
		})
		last := series.Rows[len(series.Rows)-1]
		series.WindowSeconds = last.WindowSeconds
		out = append(out, series)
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

// quotaCycleStarts returns the indices where each cycle in one fixed-duration
// segment begins. Index 0 is the segment's first observation; the others are
// evidenced boundaries. Duration changes are handled by splitting the series
// first, so no cycle can span a schedule change.
func quotaCycleStarts(rows []quotaHistoryRow) []int {
	starts := []int{0}
	if len(rows) < 2 {
		return starts
	}
	windowSeconds := rows[0].WindowSeconds
	if windowSeconds <= 0 {
		return starts
	}
	for i := 1; i < len(rows); i++ {
		if quotaBoundary(rows[i-1], rows[i], windowSeconds) {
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
// cycle's burn rate. Fixed windows use evidenced reset boundaries only, so
// reset jitter no longer starts bogus cycles; rolling and unknown windows
// report percentage evidence without a projection. A projection that lands
// after a known reset is reported as resets_before_full instead of a
// depletion time. Each row carries its newest observation timestamp so stale
// snapshots stay visible.
func (s *Store) Forecast(ctx context.Context, now, since time.Time) ([]ForecastWindow, error) {
	if since.IsZero() {
		since = now.Add(-ForecastHistory)
	}
	series, err := s.quotaWindowHistory(ctx, since, now, "")
	if err != nil {
		return nil, err
	}
	out := make([]ForecastWindow, 0, len(series))
	for _, win := range series {
		if len(win.Rows) == 0 {
			continue
		}
		rows := dedupeQuotaRows(win.Rows)
		for len(rows) > 0 && rows[0].TS.Before(since) {
			// Plan reads one predecessor to classify its first edge; the
			// forecast's slope window is strictly the requested horizon.
			rows = rows[1:]
		}
		if len(rows) == 0 {
			continue
		}
		latest := rows[len(rows)-1]
		kind := QuotaWindowKind(win.Key, latest.WindowSeconds)
		resets := latest.ResetsAt
		if kind != WindowKindFixed {
			// Reset evidence only belongs to a fixed window; a rolling or
			// unknown window reports percentage evidence alone.
			resets = nil
		}
		f := ForecastWindow{
			AccountID:     win.AccountID,
			Provider:      win.Provider,
			WindowKey:     win.Key,
			WindowLabel:   win.Label,
			Kind:          kind,
			WindowSeconds: win.WindowSeconds,
			PercentUsed:   round2(latest.PercentUsed),
			ResetsAt:      resets,
			Confidence:    "low",
			LastSeenTS:    latest.TS,
		}
		cycle := rows
		if kind == WindowKindFixed {
			segs := splitQuotaSegments(rows)
			seg := segs[len(segs)-1]
			starts := quotaCycleStarts(seg)
			cycle = dedupeQuotaRows(seg[starts[len(starts)-1]:])
			if len(cycle) == 0 {
				cycle = seg[len(seg)-1:]
			}
		}
		f.Samples = len(cycle)
		f.Since = cycle[0].TS
		f.SlopePerHour = round4(linearSlopePerHour(cycle))
		if len(cycle) >= ForecastHighConfidence {
			f.Confidence = "high"
		}

		if kind != WindowKindFixed {
			f.ProjectionStatus = string(kind)
			out = append(out, f)
			continue
		}
		stale := now.Sub(latest.TS) > forecastStaleAfter
		if latest.ResetsAt != nil && !latest.ResetsAt.After(now) {
			stale = true
		}
		switch {
		case stale:
			f.ProjectionStatus = ProjectionStale
		case f.PercentUsed >= 100:
			zero := 0.0
			at := latest.TS
			f.HoursToFull = &zero
			f.ProjectedFullAt = &at
			f.ProjectionStatus = ProjectionFull
		case len(cycle) < ForecastMinSamples || f.SlopePerHour <= 0:
			f.ProjectionStatus = ProjectionInsufficient
		default:
			hours := round2((100 - f.PercentUsed) / f.SlopePerHour)
			at := latest.TS.Add(time.Duration(hours * float64(time.Hour)))
			// A projection past the known reset instant is not depletion of
			// this cycle: report the expiry evidence instead of a bogus time.
			if f.ResetsAt != nil && at.After(*f.ResetsAt) {
				f.ResetsBeforeFull = true
				f.ProjectionStatus = ProjectionResetsBeforeFull
			} else {
				f.HoursToFull = &hours
				f.ProjectedFullAt = &at
				f.ProjectionStatus = ProjectionProjected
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

// cycleRow is one completed cycle plus the identity its traffic query is
// keyed by.
type cycleRow struct {
	PlanLimitCycle
	account, provider, key string
}

// cycleTrafficQueryHook observes each per-account cycle-traffic query. Tests
// use it to assert one indexed query per distinct account; production leaves
// it nil.
var cycleTrafficQueryHook func(account string)

// planCycleCap bounds the returned cycle list; the newest wins.
const planCycleCap = 200

// PlanLimitHistory builds the insights plan_limits section over the quota
// retention horizon (PlanHistoryRange), not the forecast's 48h slope window:
// the timeline should show several resets when the stored history has them.
// It reports observed evidence only: percent used, window duration and reset
// instants exactly as the providers expose them. Completed cycles need two
// evidenced boundaries inside the horizon, a fixed positive duration and no
// observation gap longer than the window; the first edge and gapped spans
// stay partial. Traffic is read once per account and assigned to intervals in
// Go, so cycle count never multiplies queries.
func (s *Store) PlanLimitHistory(ctx context.Context, now time.Time) (PlanLimits, error) {
	from := now.Add(-PlanHistoryRange())
	out := PlanLimits{
		Windows: []PlanLimitWindow{},
		Cycles:  []PlanLimitCycle{},
		Events:  []PlanLimitEvent{},
	}
	series, err := s.quotaWindowHistory(ctx, from, now, "")
	if err != nil {
		return PlanLimits{}, err
	}
	events, err := s.planLimitEvents(ctx, from, now)
	if err != nil {
		return PlanLimits{}, err
	}
	out.Events = events
	removed := removedWindows(events)

	var pending []cycleRow
	for _, win := range series {
		if len(win.Rows) == 0 {
			continue
		}
		rows := dedupeQuotaRows(win.Rows)
		latest := rows[len(rows)-1]
		kind := QuotaWindowKind(win.Key, latest.WindowSeconds)
		if !removed[struct{ account, provider, key string }{win.AccountID, win.Provider, win.Key}] {
			since := rows[0].TS
			observations := len(rows)
			if kind == WindowKindFixed {
				segs := splitQuotaSegments(rows)
				seg := segs[len(segs)-1]
				starts := quotaCycleStarts(seg)
				since = seg[starts[len(starts)-1]].TS
				observations = len(seg) - starts[len(starts)-1]
			}
			freshness := FreshnessStale
			if now.Sub(latest.TS) <= planWindowStaleAfter {
				freshness = FreshnessCurrent
			}
			resets := latest.ResetsAt
			if kind != WindowKindFixed {
				resets = nil
			}
			out.Windows = append(out.Windows, PlanLimitWindow{
				AccountID:     win.AccountID,
				Provider:      win.Provider,
				WindowKey:     win.Key,
				WindowLabel:   win.Label,
				Kind:          kind,
				WindowSeconds: win.WindowSeconds,
				PercentUsed:   round2(latest.PercentUsed),
				ResetsAt:      resets,
				SinceTS:       since,
				LastSeenTS:    latest.TS,
				Observations:  observations,
				Freshness:     freshness,
			})
		}
		if kind != WindowKindFixed {
			continue
		}
		for _, seg := range splitQuotaSegments(rows) {
			if seg[0].WindowSeconds <= 0 {
				continue
			}
			starts := quotaCycleStarts(seg)
			// Both boundaries must be observed inside the horizon; the first
			// edge (index 0) is partial by definition.
			for i := 1; i+1 < len(starts); i++ {
				startIdx, endIdx := starts[i], starts[i+1]
				startTS, endTS := seg[startIdx].TS, seg[endIdx].TS
				if startTS.Before(from) || endTS.Before(from) || endTS.After(now) {
					continue
				}
				if quotaSpanGapped(seg[startIdx:endIdx+1], seg[0].WindowSeconds) {
					continue
				}
				peak := seg[startIdx].PercentUsed
				for _, r := range seg[startIdx:endIdx] {
					if r.PercentUsed > peak {
						peak = r.PercentUsed
					}
				}
				pending = append(pending, cycleRow{
					PlanLimitCycle: PlanLimitCycle{
						AccountID:   win.AccountID,
						Provider:    win.Provider,
						WindowKey:   win.Key,
						StartTS:     startTS,
						EndTS:       endTS,
						PeakPercent: round2(peak),
					},
					account:  win.AccountID,
					provider: win.Provider,
					key:      win.Key,
				})
			}
		}
	}

	if err := s.fillCycleTraffic(ctx, pending); err != nil {
		return PlanLimits{}, err
	}
	for _, p := range pending {
		out.Cycles = append(out.Cycles, p.PlanLimitCycle)
	}
	sort.Slice(out.Cycles, func(i, j int) bool {
		if !out.Cycles[i].StartTS.Equal(out.Cycles[j].StartTS) {
			return out.Cycles[i].StartTS.After(out.Cycles[j].StartTS)
		}
		if out.Cycles[i].AccountID != out.Cycles[j].AccountID {
			return out.Cycles[i].AccountID < out.Cycles[j].AccountID
		}
		if out.Cycles[i].Provider != out.Cycles[j].Provider {
			return out.Cycles[i].Provider < out.Cycles[j].Provider
		}
		return out.Cycles[i].WindowKey < out.Cycles[j].WindowKey
	})
	if len(out.Cycles) > planCycleCap {
		out.Cycles = out.Cycles[:planCycleCap]
		out.CyclesTruncated = true
	}
	sort.Slice(out.Windows, func(i, j int) bool {
		if out.Windows[i].AccountID != out.Windows[j].AccountID {
			return out.Windows[i].AccountID < out.Windows[j].AccountID
		}
		if out.Windows[i].Provider != out.Windows[j].Provider {
			return out.Windows[i].Provider < out.Windows[j].Provider
		}
		return out.Windows[i].WindowKey < out.Windows[j].WindowKey
	})
	return out, nil
}

// planLimitEvents reads the newest events inside [from, now). Events outside
// the same horizon the windows use are ignored, and the list is capped.
func (s *Store) planLimitEvents(ctx context.Context, from, now time.Time) ([]PlanLimitEvent, error) {
	rows, err := s.reader().QueryContext(ctx, `
		SELECT ts, account_id, provider, window_key, kind, old_value, new_value
		FROM plan_limit_events WHERE ts >= ? AND ts < ?
		ORDER BY ts DESC, id DESC LIMIT ?`,
		from.Unix(), now.Unix(), planEventLimit)
	if err != nil {
		return nil, fmt.Errorf("usage: plan limit events: %w", err)
	}
	defer rows.Close()
	out := make([]PlanLimitEvent, 0, planEventLimit)
	for rows.Next() {
		var (
			ts int64
			ev PlanLimitEvent
		)
		if err := rows.Scan(&ts, &ev.AccountID, &ev.Provider, &ev.WindowKey,
			&ev.Kind, &ev.OldValue, &ev.NewValue); err != nil {
			return nil, fmt.Errorf("usage: plan limit events: %w", err)
		}
		ev.TS = time.Unix(ts, 0).UTC()
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: plan limit events: %w", err)
	}
	return out, nil
}

// removedWindows marks identities whose newest event in the horizon is a
// removal. They stay out of current windows until a later add arrives.
func removedWindows(events []PlanLimitEvent) map[struct{ account, provider, key string }]bool {
	latest := make(map[struct{ account, provider, key string }]PlanLimitEvent)
	for _, ev := range events {
		k := struct{ account, provider, key string }{ev.AccountID, ev.Provider, ev.WindowKey}
		if prev, ok := latest[k]; !ok || ev.TS.After(prev.TS) {
			latest[k] = ev
		}
	}
	out := make(map[struct{ account, provider, key string }]bool)
	for k, ev := range latest {
		if ev.Kind == "window_removed" {
			out[k] = true
		}
	}
	return out
}

// quotaSpanGapped reports an observation gap longer than one full window
// inside a cycle span; such a span is partial and cannot be a completed
// cycle.
func quotaSpanGapped(rows []quotaHistoryRow, windowSeconds int64) bool {
	limit := time.Duration(windowSeconds) * time.Second
	for i := 1; i < len(rows); i++ {
		if rows[i].TS.Sub(rows[i-1].TS) > limit {
			return true
		}
	}
	return false
}

// fillCycleTraffic attributes request rows to completed cycles. One forward
// scan per distinct account covers every cycle that account has, using
// idx_requests_account(account, ts); interval assignment happens in Go.
// Rejected pre-pool rows and WebSocket connection records are excluded;
// cancels and partial usage count, with the cancel subtotal tracked
// separately so the legacy fields keep their historical meaning.
func (s *Store) fillCycleTraffic(ctx context.Context, pending []cycleRow) error {
	if len(pending) == 0 {
		return nil
	}
	type span struct{ start, end time.Time }
	ranges := make(map[string]span)
	perAccount := make(map[string][]int)
	for i := range pending {
		p := &pending[i]
		sp, ok := ranges[p.AccountID]
		if !ok {
			ranges[p.AccountID] = span{p.StartTS, p.EndTS}
		} else {
			if p.StartTS.Before(sp.start) {
				sp.start = p.StartTS
			}
			if p.EndTS.After(sp.end) {
				sp.end = p.EndTS
			}
			ranges[p.AccountID] = sp
		}
		perAccount[p.AccountID] = append(perAccount[p.AccountID], i)
	}
	for account, idxs := range perAccount {
		if cycleTrafficQueryHook != nil {
			cycleTrafficQueryHook(account)
		}
		sp := ranges[account]
		rows, err := s.reader().QueryContext(ctx, `
			SELECT ts, provider, face, status, error_kind, outcome, input_tokens, output_tokens
			FROM requests
			WHERE account = ? AND ts >= ? AND ts < ?
			ORDER BY ts ASC`, account, sp.start.UnixMilli(), sp.end.UnixMilli())
		if err != nil {
			return fmt.Errorf("usage: plan cycle traffic: %w", err)
		}
		for rows.Next() {
			var (
				ms        int64
				provider  string
				face      string
				status    int
				kind      string
				outcome   string
				in, outTk int64
			)
			if err := rows.Scan(&ms, &provider, &face, &status, &kind, &outcome, &in, &outTk); err != nil {
				rows.Close()
				return fmt.Errorf("usage: plan cycle traffic: %w", err)
			}
			if outcome == string(OutcomeRejected) || face == "responses-ws" {
				continue
			}
			ts := time.UnixMilli(ms).UTC()
			cancelled := status == 499 || kind == "cancel" || outcome == string(OutcomeCancelled)
			for _, i := range idxs {
				p := &pending[i]
				if p.provider != provider {
					continue
				}
				if ts.Before(p.StartTS) || !ts.Before(p.EndTS) {
					continue
				}
				if cancelled {
					p.CancelledRequests++
					p.CancelledInputTokens += in
					p.CancelledOutputTokens += outTk
					continue
				}
				p.Requests++
				p.InputTokens += in
				p.OutputTokens += outTk
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("usage: plan cycle traffic: %w", err)
		}
		rows.Close()
	}
	return nil
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}
