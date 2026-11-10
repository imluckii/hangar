package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Quota history: one row per account per meaningful usage-window capture.
// Rows come from real relayed traffic (recordLimits on every served
// response) plus a periodic sampler that re-records the last-known state so
// lines persist through idle gaps and restarts. Nothing here ever probes
// upstream — quota data updates only from headers the upstream already sent.

const (
	// quotaQueueSize bounds buffered snapshot writes; beyond that rows are
	// logged and dropped rather than blocking request serving.
	quotaQueueSize = 256

	// quotaRetention caps how long history rows live, independent of the
	// requests retention setting (the chart never needs more than a week).
	quotaRetention = 30 * 24 * time.Hour

	// quotaDedupWindow: an unchanged snapshot for an account is skipped
	// when the account's last row is younger than this.
	quotaDedupWindow = 60 * time.Second
)

// QuotaSnapshot is one persisted usage-window reading for one account.
// PrimaryUsed/SecondaryUsed of -1 mean that window was absent on the
// response the snapshot was captured from (percent used is never negative
// upstream).
type QuotaSnapshot struct {
	TS               time.Time
	AccountID        string
	PrimaryUsed      float64
	SecondaryUsed    float64
	PrimaryResetsS   int64
	SecondaryResetsS int64
}

// QuotaStore is the quota-history side channel the panel uses: buffered
// appends (never blocking request serving) and bounded reads. *Store
// implements it; nil disables the quota endpoints.
type QuotaStore interface {
	// RecordQuota queues one snapshot write; drops (with a log line) when
	// the buffer is full.
	RecordQuota(snap QuotaSnapshot)
	// QuotaRows returns the newest rows with TS >= since, oldest first, at most
	// limit (clamped to [1, 5000]).
	QuotaRows(ctx context.Context, since time.Time, limit int) ([]QuotaSnapshot, error)
	// LastSeenByAccount maps account id -> time of its last recorded
	// request (for "last seen" on the account cards).
	LastSeenByAccount(ctx context.Context) (map[string]time.Time, error)
}

const quotaSchema = `
CREATE TABLE IF NOT EXISTS quota_snapshots (
  ts                 INTEGER NOT NULL,          -- unix seconds
  account_id         TEXT    NOT NULL,
  primary_used       REAL    NOT NULL,          -- -1 = window absent
  primary_resets_s   INTEGER NOT NULL DEFAULT 0,
  secondary_used     REAL    NOT NULL,          -- -1 = window absent
  secondary_resets_s INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_quota_ts      ON quota_snapshots (ts);
CREATE INDEX IF NOT EXISTS idx_quota_account ON quota_snapshots (account_id, ts);
`

// RecordQuota implements QuotaStore. TS is normalized to now when zero and
// rows older than the retention are dropped outright.
func (s *Store) RecordQuota(snap QuotaSnapshot) {
	if snap.TS.IsZero() {
		snap.TS = s.now()
	}
	if snap.TS.Before(s.now().Add(-quotaRetention)) {
		return
	}
	select {
	case s.quotaCh <- snap:
	default:
		s.logger.Warn("quota write queue full; dropping snapshot",
			"account", snap.AccountID)
	}
}

// insertQuota appends one row, deduplicated: an unchanged snapshot for an
// account is skipped while the account's last row is younger than
// quotaDedupWindow. Runs on the writer goroutine, never on a request path.
func (s *Store) insertQuota(snap QuotaSnapshot) error {
	var (
		lastTs         int64
		lastPU, lastSU float64
		lastPR, lastSR int64
	)
	row := s.db.QueryRow(
		`SELECT ts, primary_used, primary_resets_s, secondary_used, secondary_resets_s
		 FROM quota_snapshots WHERE account_id = ? ORDER BY ts DESC LIMIT 1`,
		snap.AccountID)
	err := row.Scan(&lastTs, &lastPU, &lastPR, &lastSU, &lastSR)
	switch {
	case err == nil:
		unchanged := eqWithin(lastPU, snap.PrimaryUsed) &&
			eqWithin(lastSU, snap.SecondaryUsed) &&
			lastPR == snap.PrimaryResetsS && lastSR == snap.SecondaryResetsS
		fresh := snap.TS.Sub(time.Unix(lastTs, 0)) < quotaDedupWindow
		if unchanged && fresh {
			return nil
		}
	case errors.Is(err, sql.ErrNoRows):
		// first row for this account: fall through to the insert
	default:
		return fmt.Errorf("usage: quota dedup lookup: %w", err)
	}
	_, err = s.db.Exec(
		`INSERT INTO quota_snapshots
		 (ts, account_id, primary_used, primary_resets_s, secondary_used, secondary_resets_s)
		 VALUES (?,?,?,?,?,?)`,
		snap.TS.Unix(), snap.AccountID,
		snap.PrimaryUsed, snap.PrimaryResetsS, snap.SecondaryUsed, snap.SecondaryResetsS)
	if err != nil {
		return fmt.Errorf("usage: quota insert: %w", err)
	}
	return nil
}

// eqWithin compares percent values with a tolerance tighter than any
// upstream reports (two decimals).
func eqWithin(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 0.005
}

// QuotaRows implements QuotaStore.
func (s *Store) QuotaRows(ctx context.Context, since time.Time, limit int) ([]QuotaSnapshot, error) {
	if limit <= 0 {
		limit = 2000
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT ts, account_id, primary_used, primary_resets_s, secondary_used, secondary_resets_s
		 FROM (SELECT * FROM quota_snapshots WHERE ts >= ? ORDER BY ts DESC, rowid DESC LIMIT ?)
         ORDER BY ts ASC`,
		since.Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("usage: quota rows: %w", err)
	}
	defer rows.Close()
	var out []QuotaSnapshot
	for rows.Next() {
		var q QuotaSnapshot
		var ts int64
		if err := rows.Scan(&ts, &q.AccountID, &q.PrimaryUsed, &q.PrimaryResetsS,
			&q.SecondaryUsed, &q.SecondaryResetsS); err != nil {
			return nil, err
		}
		q.TS = time.Unix(ts, 0).UTC()
		out = append(out, q)
	}
	return out, rows.Err()
}

// LastSeenByAccount implements QuotaStore: latest request row per account.
func (s *Store) LastSeenByAccount(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT account, MAX(ts) FROM requests GROUP BY account`)
	if err != nil {
		return nil, fmt.Errorf("usage: last seen: %w", err)
	}
	defer rows.Close()
	out := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var maxMS int64
		if err := rows.Scan(&id, &maxMS); err != nil {
			return nil, err
		}
		if id != "" {
			out[id] = time.UnixMilli(maxMS).UTC()
		}
	}
	return out, rows.Err()
}

// pruneQuota drops history rows older than the quota retention. Called on
// boot and with the daily sweep.
func (s *Store) pruneQuota(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM quota_snapshots WHERE ts < ?`,
		s.now().Add(-quotaRetention).Unix())
	if err != nil {
		return 0, fmt.Errorf("usage: quota prune: %w", err)
	}
	return res.RowsAffected()
}
