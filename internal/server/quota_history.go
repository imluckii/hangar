package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// This file owns the quota story's data plane: capturing usage-window
// snapshots into history, the periodic sampler that keeps lines alive
// through idle gaps, and GET /api/admin/quota-history which folds rows into
// the pooled remaining series the dashboard charts.
//
// Hard rule: nothing here may send a request upstream. Snapshots update
// only from headers on responses the proxy already served; the panel says
// "updates on next request" and means it.

// quotaPoint is one folded series point: the pooled remaining percent of
// every reporting account at ts, plus the drain slope since the previous
// point (nil on the first one).
type quotaPoint struct {
	TS           time.Time
	Remaining    float64
	Total        float64
	DrainPerHour *float64
}

// quotaAggregate is the pooled summary over the freshest snapshot per
// account. Accounts without the window are excluded, never counted as
// zero: remaining pools Σ(100 − used) and total is 100 × reporters.
type quotaAggregate struct {
	Remaining    float64 `json:"remaining_pct"`
	Total        float64 `json:"total_pct"`
	Accounts     int     `json:"accounts"`
	DrainPerHour float64 `json:"drain_per_hour"`
}

// quotaAccountPoint is the latest raw row for one account.
type quotaAccountPoint struct {
	AccountID        string  `json:"account_id"`
	TS               string  `json:"ts"`
	PrimaryUsed      float64 `json:"primary_used"`
	PrimaryResetsS   int64   `json:"primary_resets_s"`
	SecondaryUsed    float64 `json:"secondary_used"`
	SecondaryResetsS int64   `json:"secondary_resets_s"`
}

// quotaSnapshotFrom converts one provider capture into a persisted row.
// Windows the upstream did not report store as absent (-1).
func quotaSnapshotFrom(accountID string, snap *provider.RateLimitSnapshot, now time.Time) usage.QuotaSnapshot {
	q := usage.QuotaSnapshot{
		AccountID:     accountID,
		PrimaryUsed:   -1,
		SecondaryUsed: -1,
	}
	if snap != nil {
		q.TS = snap.CapturedAt
		if snap.Primary != nil {
			q.PrimaryUsed = snap.Primary.PercentUsed
			q.PrimaryResetsS = int64(snap.Primary.ResetsInSeconds)
		}
		if snap.Secondary != nil {
			q.SecondaryUsed = snap.Secondary.PercentUsed
			q.SecondaryResetsS = int64(snap.Secondary.ResetsInSeconds)
		}
	}
	if q.TS.IsZero() {
		q.TS = now
	}
	return q
}

// windowSnapsFromCapture converts one header-captured snapshot (Codex and
// every other request-time reporter) into per-window history rows — the
// same series the pollers write. Codex reports mid-cycle: its first
// observation anchors the cycle, so its windows show in Plan limits even
// when tracking never saw them start from zero. An unconfigured account
// carries no provider and is skipped: it cannot be attributed.
func windowSnapsFromCapture(accountID, providerID string, snap *provider.RateLimitSnapshot, now time.Time) []usage.QuotaWindowSnapshot {
	if snap == nil || providerID == "" {
		return nil
	}
	wins := windowsFromSnapshot(snap)
	if len(wins) == 0 {
		return nil
	}
	ts := snap.CapturedAt
	if ts.IsZero() {
		ts = now
	}
	out := make([]usage.QuotaWindowSnapshot, 0, len(wins))
	for _, w := range wins {
		out = append(out, usage.QuotaWindowSnapshot{
			TS:            ts,
			CapturedAt:    ts,
			AccountID:     accountID,
			Provider:      providerID,
			Key:           w.Key,
			Label:         w.Label,
			PercentUsed:   w.PercentUsed,
			WindowSeconds: int64(w.WindowSeconds),
			ResetsAt:      w.ResetsAt,
		})
	}
	return out
}

// quotaSamplerInterval is how often the sampler re-records the fleet's
// last-known snapshots: long enough to be free, short enough that a chart
// point always exists through idle stretches.
const quotaSamplerInterval = 5 * time.Minute

// SampleQuotaSnapshots periodically re-records each account's latest
// in-memory snapshot so history lines persist through idle gaps and
// restarts of the chart's timeline. One goroutine, cancelled with ctx; the
// store's dedup makes the repeated writes one row per interval.
func (s *Server) SampleQuotaSnapshots(ctx context.Context, every time.Duration) {
	if s.quota == nil {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for id, snap := range s.allLimits() {
				s.quota.RecordQuota(quotaSnapshotFrom(id, snap, time.Now()))
				// header-captured windows ride the same cadence as the
				// polled ones, so idle stretches and restarts do not
				// punch holes in the Plan limits history either
				if snaps := windowSnapsFromCapture(id, s.providerForAccount(id), snap, time.Now()); len(snaps) > 0 {
					s.quota.RecordQuotaWindows(snaps)
				}
			}
			// Polled providers (OpenCode Go, Z.AI, Grok, Cursor) keep their
			// windows in memory only between checks; re-record them on the
			// same cadence so a restart does not lose the history.
			s.recordPolledQuotaWindows(time.Now())
		}
	}
}

// quotaWindowSnapshots converts one polled report into per-window history
// rows, keeping the upstream key and label (Rolling / Weekly / Monthly /
// 5-hour window) rather than flattening it into primary/secondary. observedAt
// is when the state was written. A stale or never-connected report persists
// nothing: a failed check is not an observation, so the history shows the
// gap honestly instead of repeating old numbers as if they were fresh.
func quotaWindowSnapshots(report *quotaReport, observedAt time.Time) []usage.QuotaWindowSnapshot {
	if report == nil || report.Stale || !report.Connected || len(report.Windows) == 0 {
		return nil
	}
	if observedAt.IsZero() {
		observedAt = report.CapturedAt
	}
	capturedAt := report.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = observedAt
	}
	out := make([]usage.QuotaWindowSnapshot, 0, len(report.Windows))
	for _, w := range report.Windows {
		if w.Key == "" {
			continue
		}
		label := w.Label
		if label == "" {
			label = w.Key
		}
		out = append(out, usage.QuotaWindowSnapshot{
			TS:            observedAt,
			CapturedAt:    capturedAt,
			AccountID:     report.AccountID,
			Provider:      report.Provider,
			Key:           w.Key,
			Label:         label,
			PercentUsed:   w.PercentUsed,
			WindowSeconds: int64(w.WindowSeconds),
			ResetsAt:      w.ResetsAt,
		})
	}
	return out
}

// recordPolledQuotaWindows persists every in-memory poller report. Called
// after a poll and again by the 5-minute sampler; the store's dedup keeps
// that to one row per window per cadence.
func (s *Server) recordPolledQuotaWindows(now time.Time) {
	if s.quota == nil {
		return
	}
	s.quotaMu.Lock()
	reports := make([]*quotaReport, 0, len(s.quotaReports)+1)
	for _, r := range s.quotaReports {
		reports = append(reports, r)
	}
	if s.cursorReport != nil {
		reports = append(reports, s.cursorReport)
	}
	s.quotaMu.Unlock()
	for _, r := range reports {
		if snaps := quotaWindowSnapshots(r, now); len(snaps) > 0 {
			s.quota.RecordQuotaWindows(snaps)
		}
	}
}

// allLimits snapshots the in-memory capture map.
func (s *Server) allLimits() map[string]*provider.RateLimitSnapshot {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	out := make(map[string]*provider.RateLimitSnapshot, len(s.limits))
	for id, snap := range s.limits {
		out[id] = snap
	}
	return out
}

// ---- folding ----

// quotaFold folds raw rows (oldest first) into the pooled remaining series
// restricted to the given accounts (nil = all). At each row ts the pool is
// the sum of (100 − primary_used) over accounts whose latest row at that
// moment reported a primary window. Downsampled to at most maxPoints by
// stride; drain_per_hour is the drop between consecutive kept points.
// Returns the per-account freshest snapshot alongside for the aggregate.
func quotaFold(rows []usage.QuotaSnapshot, accounts map[string]bool, maxPoints int) ([]quotaPoint, map[string]usage.QuotaSnapshot) {
	if maxPoints < 2 {
		maxPoints = 2
	}
	latest := make(map[string]usage.QuotaSnapshot)
	var pts []quotaPoint
	remaining := 0.0
	reporters := 0
	for _, r := range rows {
		if accounts != nil && !accounts[r.AccountID] {
			continue
		}
		prev, had := latest[r.AccountID]
		if had && prev.PrimaryUsed >= 0 {
			remaining -= 100 - prev.PrimaryUsed
			reporters--
		}
		latest[r.AccountID] = r
		if r.PrimaryUsed >= 0 {
			remaining += 100 - r.PrimaryUsed
			reporters++
		}
		pts = append(pts, quotaPoint{TS: r.TS, Remaining: remaining, Total: float64(reporters) * 100})
	}
	// Stride downsample: keep the first and last point, even steps between.
	if len(pts) > maxPoints {
		step := float64(len(pts)-1) / float64(maxPoints-1)
		kept := make([]quotaPoint, 0, maxPoints)
		for i := 0; i < maxPoints; i++ {
			kept = append(kept, pts[int(math.Round(float64(i)*step))])
		}
		pts = kept
	}
	// Drain slope between consecutive kept points, % per hour.
	for i := 1; i < len(pts); i++ {
		dh := pts[i].TS.Sub(pts[i-1].TS).Hours()
		if dh <= 0 {
			continue
		}
		drain := (pts[i-1].Remaining - pts[i].Remaining) / dh
		pts[i].DrainPerHour = &drain
	}
	return pts, latest
}

// quotaAggregateFrom pools the freshest per-account snapshots. weekly
// switches to the secondary window. Accounts without that window are
// excluded (not zero). drain is fitted separately by quotaSlope.
func quotaAggregateFrom(latest map[string]usage.QuotaSnapshot, weekly bool) quotaAggregate {
	var agg quotaAggregate
	for _, q := range latest {
		used := q.PrimaryUsed
		if weekly {
			used = q.SecondaryUsed
		}
		if used < 0 {
			continue
		}
		agg.Remaining += 100 - used
		agg.Total += 100
		agg.Accounts++
	}
	return agg
}

// quotaSlope fits a least-squares %/hour slope over the folded series so
// the hero's "~X% per hour" line is robust to single noisy points.
func quotaSlope(pts []quotaPoint) float64 {
	if len(pts) < 2 {
		return 0
	}
	t0 := pts[0].TS
	var n float64
	var sumT, sumV, sumTT, sumTV float64
	for _, p := range pts {
		t := p.TS.Sub(t0).Hours()
		n++
		sumT += t
		sumV += p.Remaining
		sumTT += t * t
		sumTV += t * p.Remaining
	}
	den := n*sumTT - sumT*sumT
	if den == 0 {
		return 0
	}
	// Remaining falling over time = draining: report the positive rate.
	return -(n*sumTV - sumT*sumV) / den
}

// ---- endpoint ----

// handleAdminQuotaHistory serves the dashboard's quota story:
//
//	GET /api/admin/quota-history?window=24h
//	  { series:   [{ts, remaining_pct, drain_per_hour}],
//	    accounts: [{account_id, ts, primary_used, ...}],
//	    pooled:   {remaining_pct, total_pct, accounts, drain_per_hour},
//	    pooled_weekly: {...} }
//
// Pooled remaining is Σ(100 − primary_used) over accounts that HAVE a
// primary window in the window; total is 100 × those accounts. Accounts
// without a snapshot are excluded, not zero.
func (s *Server) handleAdminQuotaHistory(w http.ResponseWriter, r *http.Request) {
	window := 24 * time.Hour
	if v := r.URL.Query().Get("window"); v != "" {
		if strings.HasSuffix(v, "d") {
			if days, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && days > 0 {
				v = fmt.Sprintf("%dh", min(days, 30)*24)
			}
		}
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			window = d
		}
	}
	if window > 30*24*time.Hour {
		window = 30 * 24 * time.Hour
	}
	if window < 10*time.Minute {
		window = 10 * time.Minute
	}

	// Restrict to live pool accounts: removed accounts keep rows until the
	// 30d prune but must not count toward the pool.
	accounts := make(map[string]bool, len(s.pool.Statuses()))
	for _, st := range s.pool.Statuses() {
		accounts[st.ID] = true
	}

	var rows []usage.QuotaSnapshot
	var latest map[string]usage.QuotaSnapshot
	var seriesFrom time.Time
	truncated := false
	if s.quota != nil {
		since := time.Now().Add(-window)
		var err error
		// QuotaSeries pages by (ts, rowid) cursor over the whole window and
		// reports the real first timestamp plus whether its cap cut the scan
		// short. QuotaRows would downsample to a payload cap and leave the
		// reply unable to say where the series actually starts.
		rows, seriesFrom, truncated, err = s.quota.QuotaSeries(r.Context(), since)
		if err != nil {
			s.logger.Warn("quota-history: rows", "error", err)
			writeError(w, http.StatusInternalServerError, "couldn’t read quota history; retry or check the usage database", "server_error")
			return
		}
		if seriesFrom.IsZero() {
			seriesFrom = since
		}
	} else {
		seriesFrom = time.Now().Add(-window)
	}
	pts, latestFolded := quotaFold(rows, accounts, 480)
	latest = latestFolded
	if s.quota == nil {
		// No store (tests, minimal builds): the in-memory captures still
		// drive the pooled numbers; the series is honestly empty.
		latest = map[string]usage.QuotaSnapshot{}
		for id, snap := range s.allLimits() {
			if !accounts[id] {
				continue
			}
			latest[id] = quotaSnapshotFrom(id, snap, time.Now())
		}
	}

	pooled := quotaAggregateFrom(latest, false)
	pooled.DrainPerHour = quotaSlope(pts)
	weekly := quotaAggregateFrom(latest, true)

	series := make([]map[string]any, 0, len(pts))
	for _, p := range pts {
		pt := map[string]any{
			"ts":            p.TS.UTC().Format(time.RFC3339),
			"remaining_pct": roundPct(p.Remaining),
			"total_pct":     p.Total,
		}
		if p.DrainPerHour != nil {
			pt["drain_per_hour"] = roundPct(*p.DrainPerHour)
		}
		series = append(series, pt)
	}

	accountPts := make([]quotaAccountPoint, 0, len(latest))
	for id, q := range latest {
		ts := q.TS.UTC().Format(time.RFC3339)
		accountPts = append(accountPts, quotaAccountPoint{
			AccountID:        id,
			TS:               ts,
			PrimaryUsed:      roundPct(q.PrimaryUsed),
			PrimaryResetsS:   q.PrimaryResetsS,
			SecondaryUsed:    roundPct(q.SecondaryUsed),
			SecondaryResetsS: q.SecondaryResetsS,
		})
	}
	// Stable order: most recently captured first.
	for i := 1; i < len(accountPts); i++ {
		for j := i; j > 0 && accountPts[j].TS > accountPts[j-1].TS; j-- {
			accountPts[j], accountPts[j-1] = accountPts[j-1], accountPts[j]
		}
	}

	pooled.Remaining = roundPct(pooled.Remaining)
	weekly.Remaining = roundPct(weekly.Remaining)
	pooled.DrainPerHour = roundPct(pooled.DrainPerHour)

	writeJSON(w, http.StatusOK, map[string]any{
		"window":        quotaWindowLabel(window),
		"series":        series,
		"accounts":      accountPts,
		"pooled":        pooled,
		"pooled_weekly": weekly,
		// series_from is the timestamp of the first row actually present
		// (the requested window start when the store is empty), and
		// truncated says the store's row cap stopped the scan early. The
		// panel labels coverage from these instead of trusting the window.
		"series_from": seriesFrom.UTC().Format(time.RFC3339),
		"truncated":   truncated,
	})
}

// quotaWindowLabel renders a duration the way the panel asks for it
// ("6h", "24h", "7d") instead of Go's "24h0m0s".
func quotaWindowLabel(d time.Duration) string {
	if d%time.Hour != 0 {
		return d.String()
	}
	h := int(d / time.Hour)
	// 24h stays 24h (the panel's own default label); 48h+ reads as days.
	if h >= 48 && h%24 == 0 {
		return fmt.Sprintf("%dd", h/24)
	}
	return fmt.Sprintf("%dh", h)
}

// roundPct keeps payloads to two decimals — the upstream headers' own
// resolution.
func roundPct(v float64) float64 {
	return math.Round(v*100) / 100
}
