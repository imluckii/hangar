package usage

import (
	"context"
	"database/sql"
	"time"
)

// Insight rollup integration points.
//
// The persistent UTC-day rollups (`insight_model_daily`, `insight_tool_daily`)
// are implemented by the insights package owner. This file declares the seam
// and the invocation sites so the store does not need to know how the rollups
// are built:
//
//   - Init runs once inside the v7 migration transaction, after the schema
//     change, to backfill the rollups from retained raw rows.
//   - Update runs inside the same transaction as each base request batch so a
//     rollup row and the events it summarises commit atomically.
//   - Prune runs inside the retention sweep so an expired day leaves no
//     readable rollup contribution behind.
//
// Every call site is nil-safe: until the implementations register, the hooks
// are no-ops and the store behaves exactly as before. Registration should
// happen from the implementing file's init:
//
//	func init() {
//	    RegisterInsightRollups(InsightRollupHooks{
//	        Init: initInsightRollups, Update: updateInsightRollups, Prune: pruneInsightRollups,
//	    })
//	}
//
// Hook errors abort the surrounding transaction: a rollup that cannot be kept
// in step with the rows is a failed write, not a silent divergence.
type InsightRollupHooks struct {
	Init   func(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error
	Update func(ctx context.Context, tx *sql.Tx, events []Event, now time.Time, retention time.Duration) error
	Prune  func(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error
}

var insightRollups InsightRollupHooks

// RegisterInsightRollups installs the rollup implementations. Calling it more
// than once replaces the set; a nil func keeps that step a no-op.
func RegisterInsightRollups(h InsightRollupHooks) {
	insightRollups = h
}

// initInsightRollups runs the backfill hook when one is registered.
func initInsightRollups(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error {
	if insightRollups.Init == nil {
		return nil
	}
	return insightRollups.Init(ctx, tx, now, retention)
}

// updateInsightRollups runs the per-batch hook when one is registered.
func updateInsightRollups(ctx context.Context, tx *sql.Tx, events []Event, now time.Time, retention time.Duration) error {
	if insightRollups.Update == nil {
		return nil
	}
	return insightRollups.Update(ctx, tx, events, now, retention)
}

// pruneInsightRollups runs the retention hook when one is registered.
func pruneInsightRollups(ctx context.Context, tx *sql.Tx, now time.Time, retention time.Duration) error {
	if insightRollups.Prune == nil {
		return nil
	}
	return insightRollups.Prune(ctx, tx, now, retention)
}
