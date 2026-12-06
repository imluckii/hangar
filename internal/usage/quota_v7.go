package usage

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// migrateQuotaV7 lands the quota-side half of schema v7. It runs inside the
// tracking migration's transaction:
//
//   - duplicate observations of one series in the same second collapse to the
//     greatest rowid, keeping the last accepted observation deterministically;
//   - a unique identity index makes a second row for the same
//     (account_id, provider, window_key, ts) impossible.
//
// The existing quota schemas and API shapes stay as they are.
func migrateQuotaV7(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM quota_windows WHERE rowid NOT IN (
		SELECT MAX(rowid) FROM quota_windows
		GROUP BY account_id, provider, window_key, ts)`); err != nil {
		return fmt.Errorf("collapse duplicate rows: %w", err)
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_quota_windows_identity_ts
		ON quota_windows (account_id, provider, window_key, ts)`); err != nil {
		return fmt.Errorf("create identity index: %w", err)
	}
	return nil
}

// WindowKind is the v7 classification of one quota window's reset evidence.
type WindowKind string

const (
	// WindowKindFixed is a window with a positive duration: its reset instant
	// can evidence a completed cycle.
	WindowKindFixed WindowKind = "fixed"
	// WindowKindRolling is a durationless window whose key names the rolling
	// edge. Its reset instant moves with every request, not on a cycle.
	WindowKindRolling WindowKind = "rolling"
	// WindowKindUnknown is a durationless window with no recognized key.
	WindowKindUnknown WindowKind = "unknown"
)

// QuotaWindowKind classifies a window from its duration and key. Only a
// positive duration is fixed; the known rolling key is rolling; everything
// else durationless is unknown. Neither non-fixed kind emits completed cycles
// or a time-to-full.
func QuotaWindowKind(key string, windowSeconds int64) WindowKind {
	if windowSeconds > 0 {
		return WindowKindFixed
	}
	if strings.EqualFold(strings.TrimSpace(key), "rolling") {
		return WindowKindRolling
	}
	return WindowKindUnknown
}

// quotaResetTolerance is the reset-instant wobble a fixed window tolerates
// before its movement counts as a real boundary: max(2, min(60,
// ceil(window_seconds*0.05))) seconds.
func quotaResetTolerance(windowSeconds int64) int64 {
	if windowSeconds <= 0 {
		return 2
	}
	tol := int64((windowSeconds*5 + 99) / 100) // ceil(5%)
	if tol < 2 {
		tol = 2
	}
	if tol > 60 {
		tol = 60
	}
	return tol
}

// quotaBoundary reports whether cur starts a new cycle for a fixed window
// after prev. A boundary is either a drop of more than 30 percentage points,
// or a genuine reset advance: the new reset instant moves forward by at least
// max(tol, ceil(window_seconds/2)) seconds, the current observation is at or
// after the prior reset minus tol, and the new reset is later than the
// observation itself. Duration changes and missing resets never create one.
func quotaBoundary(prev, cur quotaHistoryRow, windowSeconds int64) bool {
	if windowSeconds <= 0 || prev.WindowSeconds != windowSeconds || cur.WindowSeconds != windowSeconds {
		return false
	}
	if prev.PercentUsed-cur.PercentUsed > resetDropPoints {
		return true
	}
	if prev.ResetsAt == nil || cur.ResetsAt == nil {
		return false
	}
	tol := time.Duration(quotaResetTolerance(windowSeconds)) * time.Second
	advance := cur.ResetsAt.Sub(*prev.ResetsAt)
	threshold := time.Duration((windowSeconds+1)/2) * time.Second
	if tol > threshold {
		threshold = tol
	}
	if advance < threshold {
		return false
	}
	if cur.TS.Before(prev.ResetsAt.Add(-tol)) {
		return false
	}
	if !cur.ResetsAt.After(cur.TS) {
		return false
	}
	return true
}

// splitQuotaSegments cuts a series where the window duration changes. Each
// segment is a run of observations that share one positive duration, or one
// run of durationless observations. A cycle can never span segments.
func splitQuotaSegments(rows []quotaHistoryRow) [][]quotaHistoryRow {
	if len(rows) == 0 {
		return nil
	}
	var out [][]quotaHistoryRow
	start := 0
	for i := 1; i < len(rows); i++ {
		if rows[i].WindowSeconds != rows[start].WindowSeconds {
			out = append(out, rows[start:i])
			start = i
		}
	}
	return append(out, rows[start:])
}
