package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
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

	// quotaWindowDedupWindow: same idea for polled per-window rows. The
	// poller and the 5-minute sampler can land seconds apart, so a slightly
	// wider window keeps one row per cadence instead of two.
	quotaWindowDedupWindow = 90 * time.Second
)

// QuotaWindowSnapshot is one polled usage window (OpenCode Go rolling /
// weekly / monthly, Z.AI 5-hour / weekly, Grok weekly, Cursor models). Unlike
// QuotaSnapshot's primary/secondary pair it keeps the upstream window key and
// human label, so history stays readable per provider after a restart.
type QuotaWindowSnapshot struct {
	TS          time.Time `json:"ts"`
	AccountID   string    `json:"account_id"`
	Provider    string    `json:"provider,omitempty"`
	Key         string    `json:"key"`
	Label       string    `json:"label"`
	PercentUsed float64   `json:"percent_used"`
	// CapturedAt is when this poll or header capture actually observed the
	// upstream state. The sampler re-records the same capture repeatedly;
	// only a newer capture advances observation coverage or the missing
	// window streak. Zero means TS.
	CapturedAt    time.Time  `json:"captured_at,omitempty"`
	WindowSeconds int64      `json:"window_seconds,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
}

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
	// RecordQuotaWindows queues polled per-window rows (one per provider
	// window, keeping its key and label); drops when the buffer is full.
	RecordQuotaWindows(snaps []QuotaWindowSnapshot)
	// QuotaWindowSeries returns polled window rows with TS >= since, oldest
	// first, at most limit (clamped to [1, 5000]). accountID empty means
	// every account.
	QuotaWindowSeries(ctx context.Context, since time.Time, accountID string, limit int) ([]QuotaWindowSnapshot, error)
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

// RecordQuotaWindows implements QuotaStore: every polled window row goes on
// the same buffered queue as header snapshots, so a slow disk never blocks
// the reporter. Rows older than the quota retention are dropped outright;
// rows with no account or window key cannot be read back and are ignored.
// One call is one poll observation for the account: it is queued as a set so
// the writer can detect windows that disappeared.
func (s *Store) RecordQuotaWindows(snaps []QuotaWindowSnapshot) {
	filtered := make([]QuotaWindowSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		if snap.TS.IsZero() {
			snap.TS = s.now()
		}
		if snap.CapturedAt.IsZero() {
			snap.CapturedAt = snap.TS
		}
		if snap.AccountID == "" || snap.Key == "" {
			continue
		}
		if snap.TS.Before(s.now().Add(-quotaRetention)) {
			continue
		}
		filtered = append(filtered, snap)
	}
	if len(filtered) == 0 {
		return
	}
	enqueued := false
	s.chMu.RLock()
	if !s.closed {
		select {
		case s.quotaWindowCh <- filtered:
			enqueued = true
		default:
		}
	}
	s.chMu.RUnlock()
	if !enqueued {
		s.droppedQuotaWindows.Add(int64(len(filtered)))
		s.logDrop("quota window write queue full; dropping snapshots",
			"account", filtered[0].AccountID)
	}
}

// quotaWindowMeta is the plan-limit watcher's memory of one window: the last
// label and length seen, the newest observation time, and how many
// consecutive poll reports omitted it.
type quotaWindowMeta struct {
	Label   string
	Seconds int64
	LastTS  int64
	Missing int
}

// quotaStateKey namespaces the per-account window state.
func quotaStateKey(accountID, provider string) string {
	return accountID + "\x00" + provider
}

// loadQuotaWindowState seeds the plan-limit watcher from stored history so a
// restart does not re-announce every existing window as new.
func (s *Store) loadQuotaWindowState() error {
	rows, err := s.db.Query(`
		SELECT account_id, provider, window_key, window_label, window_seconds, ts
		FROM (
		  SELECT account_id, provider, window_key, window_label, window_seconds, ts,
		         ROW_NUMBER() OVER (
		           PARTITION BY account_id, provider, window_key
		           ORDER BY ts DESC, rowid DESC) AS rn
		  FROM quota_windows
		) WHERE rn = 1`)
	if err != nil {
		return fmt.Errorf("usage: load quota window state: %w", err)
	}
	defer rows.Close()
	state := make(map[string]map[string]quotaWindowMeta)
	for rows.Next() {
		var (
			account, provider, key, label string
			seconds, ts                   int64
		)
		if err := rows.Scan(&account, &provider, &key, &label, &seconds, &ts); err != nil {
			return fmt.Errorf("usage: load quota window state: %w", err)
		}
		group := state[quotaStateKey(account, provider)]
		if group == nil {
			group = make(map[string]quotaWindowMeta)
			state[quotaStateKey(account, provider)] = group
		}
		group[key] = quotaWindowMeta{Label: label, Seconds: seconds, LastTS: ts}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("usage: load quota window state: %w", err)
	}
	s.quotaWindowState = state
	return nil
}

// applyQuotaWindowBatch processes one poll observation set. One RecordQuotaWindows
// call is one poll per account, which is what window_removed's "absent for 3
// consecutive polls" counts. Rows are inserted with the existing dedup rules
// and any window add/remove/length/label change becomes a plan_limit_event.
func (s *Store) applyQuotaWindowBatch(batch []QuotaWindowSnapshot) error {
	if len(batch) == 0 {
		return nil
	}
	groups := make(map[string][]QuotaWindowSnapshot, 1)
	order := make([]string, 0, 1)
	for _, snap := range batch {
		k := quotaStateKey(snap.AccountID, snap.Provider)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], snap)
	}
	for _, k := range order {
		if err := s.applyQuotaWindowGroup(groups[k]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) applyQuotaWindowGroup(snaps []QuotaWindowSnapshot) error {
	account, provider := snaps[0].AccountID, snaps[0].Provider
	reportTS := snaps[0].TS
	capture := snaps[0].CapturedAt
	for _, snap := range snaps[1:] {
		if snap.TS.After(reportTS) {
			reportTS = snap.TS
		}
		if snap.CapturedAt.After(capture) {
			capture = snap.CapturedAt
		}
	}
	if capture.IsZero() {
		capture = reportTS
	}
	groupKey := quotaStateKey(account, provider)
	// A report older than the newest stored observation is a replay, not a
	// poll: it may insert a missing key through the per-row stale check but
	// must not advance the watcher. Re-recording the same capture (the
	// 5-minute sampler, fan-out) must not advance coverage either.
	observe := true
	if last, ok := s.quotaCapture[groupKey]; ok && !capture.After(time.Unix(last, 0)) {
		observe = false
	}
	if strings.HasPrefix(account, "\x00") {
		// FlushNow's sentinel: persist and delete, never emit events.
		observe = false
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	present := make(map[string]bool, len(snaps))
	for _, snap := range snaps {
		present[snap.Key] = true
		stale, err := s.quotaWindowStale(tx, snap)
		if err != nil {
			return err
		}
		if stale {
			// Never let an older observation change window-event state or
			// rewrite the series backwards.
			continue
		}
		if observe {
			if err := s.observeQuotaWindow(tx, snap); err != nil {
				return err
			}
		} else {
			// A re-recorded capture keeps its original observation instant so
			// a later write of the same capture cannot move freshness forward.
			snap.TS = capture
		}
		if err := s.insertQuotaWindowTx(tx, snap); err != nil {
			return err
		}
	}
	if observe {
		if err := s.observeMissingWindows(tx, account, provider, present, reportTS); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if observe {
		if s.quotaCapture == nil {
			s.quotaCapture = make(map[string]int64)
		}
		if capture.Unix() > s.quotaCapture[groupKey] {
			s.quotaCapture[groupKey] = capture.Unix()
		}
	}
	return nil
}

// quotaWindowStale reports whether snap is older than the newest stored
// observation for its identity. One indexed lookup per row on the writer
// goroutine; the unique (account, provider, key, ts) index covers it.
func (s *Store) quotaWindowStale(tx *sql.Tx, snap QuotaWindowSnapshot) (bool, error) {
	var last sql.NullInt64
	err := tx.QueryRow(
		`SELECT MAX(ts) FROM quota_windows
		 WHERE account_id = ? AND provider = ? AND window_key = ?`,
		snap.AccountID, snap.Provider, snap.Key).Scan(&last)
	if err != nil {
		return false, fmt.Errorf("usage: quota window staleness: %w", err)
	}
	return last.Valid && snap.TS.Unix() < last.Int64, nil
}

// observeQuotaWindow compares one present window with the watcher state and
// records a length or label change. A brand-new key is window_added.
func (s *Store) observeQuotaWindow(tx *sql.Tx, snap QuotaWindowSnapshot) error {
	group := s.quotaWindowState[quotaStateKey(snap.AccountID, snap.Provider)]
	if group == nil {
		group = make(map[string]quotaWindowMeta)
		s.quotaWindowState[quotaStateKey(snap.AccountID, snap.Provider)] = group
	}
	prev, ok := group[snap.Key]
	if !ok {
		if err := s.insertPlanLimitEvent(tx, snap, "window_added", "", snap.Label); err != nil {
			return err
		}
	} else {
		if prev.Seconds > 0 && snap.WindowSeconds > 0 && prev.Seconds != snap.WindowSeconds {
			if err := s.insertPlanLimitEvent(tx, snap, "window_length_changed",
				fmt.Sprintf("%d", prev.Seconds), fmt.Sprintf("%d", snap.WindowSeconds)); err != nil {
				return err
			}
		}
		if prev.Label != "" && snap.Label != "" && prev.Label != snap.Label {
			if err := s.insertPlanLimitEvent(tx, snap, "label_changed", prev.Label, snap.Label); err != nil {
				return err
			}
		}
	}
	group[snap.Key] = quotaWindowMeta{
		Label:   snap.Label,
		Seconds: snap.WindowSeconds,
		LastTS:  snap.TS.Unix(),
		Missing: 0,
	}
	return nil
}

// observeMissingWindows ages every known window that this poll did not
// report. Three consecutive misses is a removal; the event is stamped at the
// poll that observed the third miss (reportTS), not at the window's last
// successful sample. A failed poll never reaches here because a
// stale/not-connected report persists no snapshots at all.
func (s *Store) observeMissingWindows(tx *sql.Tx, account, provider string, present map[string]bool, reportTS time.Time) error {
	group := s.quotaWindowState[quotaStateKey(account, provider)]
	for key, meta := range group {
		if present[key] {
			continue
		}
		meta.Missing++
		if meta.Missing >= 3 {
			snap := QuotaWindowSnapshot{
				TS:        reportTS,
				AccountID: account,
				Provider:  provider,
				Key:       key,
			}
			if err := s.insertPlanLimitEvent(tx, snap, "window_removed", meta.Label, ""); err != nil {
				return err
			}
			delete(group, key)
			continue
		}
		group[key] = meta
	}
	return nil
}

// insertPlanLimitEvent appends one plan_limit_events row inside the caller's
// transaction.
func (s *Store) insertPlanLimitEvent(tx *sql.Tx, snap QuotaWindowSnapshot, kind, oldValue, newValue string) error {
	_, err := tx.Exec(
		`INSERT INTO plan_limit_events
		 (ts, account_id, provider, window_key, kind, old_value, new_value)
		 VALUES (?,?,?,?,?,?,?)`,
		snap.TS.Unix(), snap.AccountID, snap.Provider, snap.Key, kind, oldValue, newValue)
	if err != nil {
		return fmt.Errorf("usage: plan limit event: %w", err)
	}
	return nil
}

// insertQuotaWindowTx appends one polled window row, deduplicated per
// (account, window): unchanged values within quotaWindowDedupWindow are
// skipped, and a row older than what is already stored never regresses the
// series. Label changes count as changes so the watcher's event has a row to
// point at.
func (s *Store) insertQuotaWindowTx(tx *sql.Tx, snap QuotaWindowSnapshot) error {
	var (
		lastTs    int64
		lastPct   float64
		lastSecs  int64
		lastLabel string
		lastReset sql.NullInt64
	)
	err := tx.QueryRow(
		`SELECT ts, percent_used, window_seconds, window_label, resets_at
		 FROM quota_windows WHERE account_id = ? AND provider = ? AND window_key = ?
		 ORDER BY ts DESC, rowid DESC LIMIT 1`,
		snap.AccountID, snap.Provider, snap.Key,
	).Scan(&lastTs, &lastPct, &lastSecs, &lastLabel, &lastReset)
	switch {
	case err == nil:
		if snap.TS.Unix() < lastTs {
			return nil // a stale report must not rewrite history backwards
		}
		resetSame := (!lastReset.Valid && snap.ResetsAt == nil) ||
			(lastReset.Valid && snap.ResetsAt != nil && lastReset.Int64 == snap.ResetsAt.Unix())
		// A fixed window's reset instant wobbles by seconds around the true
		// boundary. Treat a drift within tolerance as the same reset when the
		// rest of the observation is unchanged; the 90-second cadence cap
		// still applies.
		if !resetSame && snap.WindowSeconds > 0 && lastSecs == snap.WindowSeconds &&
			lastReset.Valid && snap.ResetsAt != nil {
			drift := snap.ResetsAt.Unix() - lastReset.Int64
			if drift < 0 {
				drift = -drift
			}
			if drift <= quotaResetTolerance(snap.WindowSeconds) {
				resetSame = true
			}
		}
		unchanged := eqWithin(lastPct, snap.PercentUsed) &&
			lastSecs == snap.WindowSeconds && resetSame &&
			lastLabel == snap.Label
		fresh := snap.TS.Sub(time.Unix(lastTs, 0)) <= quotaWindowDedupWindow
		if unchanged && fresh {
			return nil
		}
	case errors.Is(err, sql.ErrNoRows):
		// first row for this account+window: fall through to the insert
	default:
		return fmt.Errorf("usage: quota window dedup lookup: %w", err)
	}
	var resetArg any
	if snap.ResetsAt != nil {
		resetArg = snap.ResetsAt.Unix()
	}
	_, err = tx.Exec(
		`INSERT INTO quota_windows
		 (ts, account_id, provider, window_key, window_label, percent_used, window_seconds, resets_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(account_id, provider, window_key, ts) DO UPDATE SET
		   window_label = excluded.window_label,
		   percent_used = excluded.percent_used,
		   window_seconds = excluded.window_seconds,
		   resets_at = excluded.resets_at`,
		snap.TS.Unix(), snap.AccountID, snap.Provider, snap.Key, snap.Label,
		snap.PercentUsed, snap.WindowSeconds, resetArg)
	if err != nil {
		return fmt.Errorf("usage: quota window insert: %w", err)
	}
	return nil
}

// QuotaWindowSeries implements QuotaStore: polled window history, oldest
// first, bounded by limit.
func (s *Store) QuotaWindowSeries(ctx context.Context, since time.Time, accountID string, limit int) ([]QuotaWindowSnapshot, error) {
	if limit <= 0 {
		limit = 5000
	}
	if limit > 5000 {
		limit = 5000
	}
	query := `SELECT ts, account_id, provider, window_key, window_label,
		percent_used, window_seconds, resets_at FROM quota_windows WHERE ts >= ?`
	args := []any{since.Unix()}
	if accountID != "" {
		query += " AND account_id = ?"
		args = append(args, accountID)
	}
	query += " ORDER BY ts ASC, rowid ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: quota windows: %w", err)
	}
	defer rows.Close()
	out := make([]QuotaWindowSnapshot, 0, 128)
	for rows.Next() {
		var (
			q      QuotaWindowSnapshot
			ts     int64
			resets sql.NullInt64
		)
		if err := rows.Scan(&ts, &q.AccountID, &q.Provider, &q.Key, &q.Label,
			&q.PercentUsed, &q.WindowSeconds, &resets); err != nil {
			return nil, fmt.Errorf("usage: quota windows: %w", err)
		}
		q.TS = time.Unix(ts, 0).UTC()
		if resets.Valid {
			t := time.Unix(resets.Int64, 0).UTC()
			q.ResetsAt = &t
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: quota windows: %w", err)
	}
	return out, nil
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

// pruneQuotaWindows drops polled window rows older than the quota retention,
// in the same bounded chunks as the header snapshot prune.
func (s *Store) pruneQuotaWindows(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-quotaRetention).Unix()
	var total int64
	for {
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM quota_windows WHERE rowid IN (
			   SELECT rowid FROM quota_windows WHERE ts < ? LIMIT ?)`,
			cutoff, sweepChunk)
		if err != nil {
			return total, fmt.Errorf("usage: quota window prune: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("usage: quota window prune: %w", err)
		}
		total += n
		if n < sweepChunk || ctx.Err() != nil {
			return total, nil
		}
	}
}

// prunePlanLimitEvents keeps the plan-limit audit trail on the same 30-day
// quota retention.
func (s *Store) prunePlanLimitEvents(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-quotaRetention).Unix()
	var total int64
	for {
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM plan_limit_events WHERE rowid IN (
			   SELECT rowid FROM plan_limit_events WHERE ts < ? LIMIT ?)`,
			cutoff, sweepChunk)
		if err != nil {
			return total, fmt.Errorf("usage: plan limit event prune: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("usage: plan limit event prune: %w", err)
		}
		total += n
		if n < sweepChunk || ctx.Err() != nil {
			return total, nil
		}
	}
}
