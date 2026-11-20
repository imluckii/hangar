package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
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
	// QuotaRows returns rows with TS >= since, oldest first, at most limit
	// (clamped to [1, 5000]). It pages the whole window by time cursor, so a
	// row cap no longer truncates the window: when the window holds more
	// rows than limit, they are evenly downsampled across it (first and last
	// kept) instead of keeping only the newest. Limit here is a payload cap,
	// not a coverage cap.
	QuotaRows(ctx context.Context, since time.Time, limit int) ([]QuotaSnapshot, error)
	// QuotaSeries returns every row with TS >= since, oldest first, paging
	// by (ts, rowid) cursor. seriesFrom is the timestamp of the first row
	// actually returned (since when there are none) and truncated reports
	// that the row cap stopped the scan before the window was exhausted.
	// Prefer this over QuotaRows for charts that must know their coverage.
	QuotaSeries(ctx context.Context, since time.Time) (rows []QuotaSnapshot, seriesFrom time.Time, truncated bool, err error)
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
	enqueued := false
	s.chMu.RLock()
	if !s.closed {
		select {
		case s.quotaCh <- snap:
			enqueued = true
		default:
		}
	}
	s.chMu.RUnlock()
	if !enqueued {
		s.droppedQuota.Add(1)
		s.logDrop("quota write queue full; dropping snapshot", "account", snap.AccountID)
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

const (
	// quotaPageSize is the cursor page for QuotaSeries: bounded rows per
	// query, so a 30-day window is walked in pieces instead of one shot.
	quotaPageSize = 5000
	// quotaSeriesCap bounds memory for one series read.
	quotaSeriesCap = 200000
)

// quotaRowSQL selects one quota row plus its rowid for the cursor.
const quotaRowSQL = `SELECT rowid, ts, account_id, primary_used, primary_resets_s,
	secondary_used, secondary_resets_s FROM quota_snapshots`

// QuotaSeries implements QuotaStore: every row with TS >= since, oldest
// first, paged by (ts, rowid) so equal timestamps are never skipped at a page
// boundary. The caller gets the real first timestamp and whether the cap cut
// the scan short, so the panel can label coverage honestly.
func (s *Store) QuotaSeries(ctx context.Context, since time.Time) ([]QuotaSnapshot, time.Time, bool, error) {
	out := make([]QuotaSnapshot, 0, 1024)
	var cursorTS, cursorRow int64
	first := true
	truncated := false
	for {
		var (
			rows *sql.Rows
			err  error
		)
		if first {
			rows, err = s.reader().QueryContext(ctx,
				quotaRowSQL+` WHERE ts >= ? ORDER BY ts ASC, rowid ASC LIMIT ?`,
				since.Unix(), quotaPageSize)
		} else {
			rows, err = s.reader().QueryContext(ctx,
				quotaRowSQL+` WHERE ts > ? OR (ts = ? AND rowid > ?)
				 ORDER BY ts ASC, rowid ASC LIMIT ?`,
				cursorTS, cursorTS, cursorRow, quotaPageSize)
		}
		if err != nil {
			return nil, time.Time{}, false, fmt.Errorf("usage: quota rows: %w", err)
		}
		n := 0
		for rows.Next() {
			var (
				rowID int64
				q     QuotaSnapshot
				ts    int64
			)
			if err := rows.Scan(&rowID, &ts, &q.AccountID, &q.PrimaryUsed,
				&q.PrimaryResetsS, &q.SecondaryUsed, &q.SecondaryResetsS); err != nil {
				rows.Close()
				return nil, time.Time{}, false, fmt.Errorf("usage: quota rows: %w", err)
			}
			q.TS = time.Unix(ts, 0).UTC()
			out = append(out, q)
			cursorTS, cursorRow = ts, rowID
			n++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, time.Time{}, false, fmt.Errorf("usage: quota rows: %w", err)
		}
		first = false
		if n < quotaPageSize {
			break
		}
		if len(out) >= quotaSeriesCap {
			// Only claim truncation if something really is left beyond the
			// cursor.
			var one int
			probeErr := s.reader().QueryRowContext(ctx,
				`SELECT 1 FROM quota_snapshots WHERE ts > ? OR (ts = ? AND rowid > ?) LIMIT 1`,
				cursorTS, cursorTS, cursorRow).Scan(&one)
			truncated = probeErr == nil
			break
		}
	}
	seriesFrom := since
	if len(out) > 0 {
		seriesFrom = out[0].TS
	}
	return out, seriesFrom, truncated, nil
}

// QuotaRows implements QuotaStore. The window is paged in full and then
// evenly downsampled to limit, so asking for 5000 rows over 30 days still
// spans all 30 days (the old "newest N" cut the series to 11 days without a
// word).
func (s *Store) QuotaRows(ctx context.Context, since time.Time, limit int) ([]QuotaSnapshot, error) {
	if limit <= 0 {
		limit = 2000
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, _, _, err := s.QuotaSeries(ctx, since)
	if err != nil {
		return nil, err
	}
	return downsampleQuota(rows, limit), nil
}

// downsampleQuota keeps limit rows spread evenly across rows, always keeping
// the newest row and keeping order oldest-first.
func downsampleQuota(rows []QuotaSnapshot, limit int) []QuotaSnapshot {
	if limit <= 0 || len(rows) <= limit {
		return rows
	}
	if limit == 1 {
		return rows[len(rows)-1:]
	}
	out := make([]QuotaSnapshot, 0, limit)
	stride := float64(len(rows)-1) / float64(limit-1)
	lastIdx := -1
	for i := 0; i < limit; i++ {
		idx := int(math.Round(float64(i) * stride))
		if idx >= len(rows) {
			idx = len(rows) - 1
		}
		if idx == lastIdx {
			continue
		}
		out = append(out, rows[idx])
		lastIdx = idx
	}
	return out
}

// LastSeenByAccount implements QuotaStore: latest request row per account.
func (s *Store) LastSeenByAccount(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.reader().QueryContext(ctx,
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

// pruneQuota drops history rows older than the quota retention, in bounded
// chunks so the single writer connection is never held for a long delete.
// Called on boot and with the daily sweep.
func (s *Store) pruneQuota(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-quotaRetention).Unix()
	var total int64
	for {
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM quota_snapshots WHERE rowid IN (
			   SELECT rowid FROM quota_snapshots WHERE ts < ? LIMIT ?)`,
			cutoff, sweepChunk)
		if err != nil {
			return total, fmt.Errorf("usage: quota prune: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("usage: quota prune: %w", err)
		}
		total += n
		if n < sweepChunk || ctx.Err() != nil {
			return total, nil
		}
	}
}
