package usage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: static binaries, no cgo
)

// Store persists usage events in SQLite (WAL mode) at data/usage.db: one row
// per served request, plus aggregation queries for the admin usage endpoint
// and a fan-out tap for the live feed. Record never blocks: inserts are
// buffered and written by a background goroutine.
type Store struct {
	db     *sql.DB
	logger *slog.Logger
	now    func() time.Time

	retention time.Duration

	writeCh chan Event
	quotaCh chan QuotaSnapshot
	done    chan struct{}
	wg      sync.WaitGroup

	subsMu  sync.Mutex
	nextSub int
	subs    map[int]func(Event)

	catalogMu   sync.Mutex
	catalogHash string
}

// Options configures Open.
type Options struct {
	// Retention drops rows older than this on boot and daily afterwards.
	// Zero keeps rows forever.
	Retention time.Duration
	Logger    *slog.Logger
	// Now overrides the clock (tests). Nil uses time.Now.
	Now func() time.Time
}

// Query is the read side of the store, consumed by the admin API. *Store
// implements it; nil disables the admin usage endpoints.
type Query interface {
	Recent(ctx context.Context, limit int) ([]Event, error)
	Aggregate(ctx context.Context, q AggregateQuery) ([]AggRow, error)
	StatsSince(ctx context.Context, since time.Time) (TimeStats, error)
	Subscribe(fn func(Event)) (cancel func())
}

// writeQueueSize bounds buffered events; beyond that events are counted and
// dropped rather than blocking request serving.
const writeQueueSize = 1024

// Open opens (creating if needed) the SQLite store at path, applies WAL
// pragmas, migrates the schema, sweeps expired rows and starts the writer.
func Open(path string, opts Options) (*Store, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("usage: create data dir: %w", err)
	}
	// One connection: modernc's sqlite serializes anyway and this avoids
	// SQLITE_BUSY between the writer and admin queries.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("usage: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("usage: %s: %w", pragma, err)
		}
	}
	s := &Store{
		db:        db,
		logger:    opts.Logger,
		now:       opts.Now,
		retention: opts.Retention,
		writeCh:   make(chan Event, writeQueueSize),
		quotaCh:   make(chan QuotaSnapshot, quotaQueueSize),
		done:      make(chan struct{}),
		subs:      make(map[int]func(Event)),
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if s.retention > 0 {
		if n, err := s.Sweep(context.Background()); err != nil {
			s.logger.Warn("usage retention sweep failed", "error", err)
		} else if n > 0 {
			s.logger.Info("usage retention sweep", "deleted", n)
		}
	}
	// Quota history prunes on its own fixed retention, whatever the
	// requests retention says.
	if n, err := s.pruneQuota(context.Background()); err != nil {
		s.logger.Warn("quota history prune failed", "error", err)
	} else if n > 0 {
		s.logger.Info("quota history prune", "deleted", n)
	}
	s.wg.Add(1)
	go s.writeLoop()
	return s, nil
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS requests (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  ts            INTEGER NOT NULL,            -- unix milliseconds
  account       TEXT    NOT NULL DEFAULT '',
  provider      TEXT    NOT NULL DEFAULT '',
  model         TEXT    NOT NULL DEFAULT '',
  key_name      TEXT    NOT NULL DEFAULT '',
  face          TEXT    NOT NULL DEFAULT '',
  stream        INTEGER NOT NULL DEFAULT 0,
  status        INTEGER NOT NULL DEFAULT 0,
  latency_ms    INTEGER NOT NULL DEFAULT 0,
  ttft_ms       INTEGER NOT NULL DEFAULT 0,
  input_tokens  INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cached_tokens INTEGER NOT NULL DEFAULT 0,
  error_kind    TEXT    NOT NULL DEFAULT '',
  error         TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_requests_ts     ON requests (ts);
CREATE INDEX IF NOT EXISTS idx_requests_model  ON requests (model, ts);
CREATE INDEX IF NOT EXISTS idx_requests_account ON requests (account, ts);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("usage: migrate schema: %w", err)
	}
	if _, err := s.db.Exec(quotaSchema); err != nil {
		return fmt.Errorf("usage: migrate quota schema: %w", err)
	}
	if _, err := s.db.Exec(envSchema); err != nil {
		return fmt.Errorf("usage: migrate env schema: %w", err)
	}
	if err := s.migrateV2(); err != nil {
		return fmt.Errorf("usage: migrate v2: %w", err)
	}
	if err := s.migrateV3(); err != nil {
		return fmt.Errorf("usage: migrate v3: %w", err)
	}
	return nil
}

// migrateV2 adds the deep-capture columns and the models dimension table.
// Versioned with PRAGMA user_version so each step runs once; fresh databases
// walk every step and end in the same shape.
func (s *Store) migrateV2() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 2 {
		return nil
	}
	steps := []string{
		`ALTER TABLE requests ADD COLUMN reasoning_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN finish TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE requests ADD COLUMN bytes_in INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN bytes_out INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN attempts INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE requests ADD COLUMN session TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE requests ADD COLUMN user_agent TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE requests ADD COLUMN cost_micros INTEGER`,
		`CREATE TABLE IF NOT EXISTS models (
		   id               INTEGER PRIMARY KEY AUTOINCREMENT,
		   provider         TEXT    NOT NULL,
		   name             TEXT    NOT NULL,
		   display_name     TEXT    NOT NULL DEFAULT '',
		   context_window   INTEGER NOT NULL DEFAULT 0,
		   reasoning_levels TEXT    NOT NULL DEFAULT '[]',
		   visible          INTEGER NOT NULL DEFAULT 1,
		   first_seen_ts    INTEGER NOT NULL DEFAULT 0,
		   last_seen_ts     INTEGER NOT NULL DEFAULT 0,
		   UNIQUE(provider, name)
		 )`,
		`CREATE INDEX IF NOT EXISTS idx_requests_key      ON requests (key_name, ts)`,
		`CREATE INDEX IF NOT EXISTS idx_requests_provider ON requests (provider, ts)`,
	}
	for _, stmt := range steps {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("step: %w (%s)", err, stmt)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 2`); err != nil {
		return err
	}
	return nil
}

// migrateV3 tracks the reasoning effort a request asked for (low/medium/
// high/xhigh/max/ultra — the knob that decides cost and speed).
func (s *Store) migrateV3() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 3 {
		return nil
	}
	if _, err := s.db.Exec(`ALTER TABLE requests ADD COLUMN effort TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_effort ON requests (effort, ts) WHERE effort != ''`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 3`); err != nil {
		return err
	}
	return nil
}

// ModelFact is one catalog row the server syncs into the models table.
type ModelFact struct {
	Provider        string
	Name            string
	DisplayName     string
	ContextWindow   int64
	ReasoningLevels []string
	Visible         bool
}

// SyncModels upserts the catalog snapshot. Rows absent from the snapshot
// keep their history untouched (last_seen_ts stops advancing). Cheap no-op
// while the catalog hash is unchanged.
func (s *Store) SyncModels(facts []ModelFact, now time.Time) {
	if len(facts) == 0 {
		return
	}
	hash := catalogHash(facts)
	s.catalogMu.Lock()
	if hash == s.catalogHash {
		s.catalogMu.Unlock()
		return
	}
	s.catalogMu.Unlock()

	nowSec := now.Unix()
	levels := func(v []string) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.logger.Warn("usage: sync models", "error", err)
		return
	}
	stmt, err := tx.Prepare(`INSERT INTO models
		(provider, name, display_name, context_window, reasoning_levels, visible, first_seen_ts, last_seen_ts)
		VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(provider, name) DO UPDATE SET
		  display_name = excluded.display_name,
		  context_window = excluded.context_window,
		  reasoning_levels = excluded.reasoning_levels,
		  visible = excluded.visible,
		  last_seen_ts = excluded.last_seen_ts`)
	if err != nil {
		_ = tx.Rollback()
		s.logger.Warn("usage: sync models", "error", err)
		return
	}
	for _, f := range facts {
		vis := 0
		if f.Visible {
			vis = 1
		}
		if _, err := stmt.Exec(f.Provider, f.Name, f.DisplayName, f.ContextWindow,
			levels(f.ReasoningLevels), vis, nowSec, nowSec); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			s.logger.Warn("usage: sync models", "error", err)
			return
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		s.logger.Warn("usage: sync models", "error", err)
		return
	}
	s.catalogMu.Lock()
	s.catalogHash = hash
	s.catalogMu.Unlock()
}

func catalogHash(facts []ModelFact) string {
	sorted := make([]ModelFact, len(facts))
	copy(sorted, facts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Provider != sorted[j].Provider {
			return sorted[i].Provider < sorted[j].Provider
		}
		return sorted[i].Name < sorted[j].Name
	})
	h := sha256.New()
	for _, f := range sorted {
		fmt.Fprintf(h, "%s\x1f%s\x1f%s\x1f%d\x1f%v\n",
			f.Provider, f.Name, f.DisplayName, f.ContextWindow, f.ReasoningLevels)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Record implements Sink. It normalizes the event, fans it out to live-feed
// subscribers and queues the insert; it never blocks. Events older than the
// retention window are dropped (and not fanned out).
func (s *Store) Record(e Event) {
	if e.Time.IsZero() {
		e.Time = s.now()
	}
	if s.retention > 0 && e.Time.Before(s.now().Add(-s.retention)) {
		return
	}
	if e.TotalTok == 0 {
		e.TotalTok = e.InputTok + e.OutputTok
	}
	s.broadcast(e)
	select {
	case s.writeCh <- e:
	default:
		s.logger.Warn("usage write queue full; dropping event",
			"account", e.AccountID, "model", e.Model)
	}
}

// Subscribe registers fn for every recorded event (live feed tap). The
// returned func unsubscribes. Fn must not block.
func (s *Store) Subscribe(fn func(Event)) (cancel func()) {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = fn
	return func() {
		s.subsMu.Lock()
		defer s.subsMu.Unlock()
		delete(s.subs, id)
	}
}

func (s *Store) broadcast(e Event) {
	s.subsMu.Lock()
	fns := make([]func(Event), 0, len(s.subs))
	for _, fn := range s.subs {
		fns = append(fns, fn)
	}
	s.subsMu.Unlock()
	for _, fn := range fns {
		fn(e)
	}
}

// writeLoop drains the request and quota queues in small batches and
// sweeps retention daily.
func (s *Store) writeLoop() {
	defer s.wg.Done()
	sweep := time.NewTicker(24 * time.Hour)
	defer sweep.Stop()
	for {
		select {
		case e := <-s.writeCh:
			batch := []Event{e}
			// Opportunistically drain whatever else is queued so bursts
			// commit together.
		drain:
			for len(batch) < 256 {
				select {
				case more := <-s.writeCh:
					batch = append(batch, more)
				default:
					break drain
				}
			}
			if err := s.insertBatch(batch); err != nil {
				s.logger.Error("usage insert failed", "count", len(batch), "error", err)
			}
		case q := <-s.quotaCh:
			batch := []QuotaSnapshot{q}
		drainQuota:
			for len(batch) < 64 {
				select {
				case more := <-s.quotaCh:
					batch = append(batch, more)
				default:
					break drainQuota
				}
			}
			for _, snap := range batch {
				if err := s.insertQuota(snap); err != nil {
					s.logger.Error("quota insert failed", "account", snap.AccountID, "error", err)
				}
			}
		case <-sweep.C:
			if s.retention > 0 {
				if n, err := s.Sweep(context.Background()); err != nil {
					s.logger.Warn("usage retention sweep failed", "error", err)
				} else if n > 0 {
					s.logger.Info("usage retention sweep", "deleted", n)
				}
			}
			if n, err := s.pruneQuota(context.Background()); err != nil {
				s.logger.Warn("quota history prune failed", "error", err)
			} else if n > 0 {
				s.logger.Info("quota history prune", "deleted", n)
			}
		case <-s.done:
			for {
				select {
				case e := <-s.writeCh:
					if err := s.insertBatch([]Event{e}); err != nil {
						s.logger.Error("usage insert failed on close", "error", err)
					}
					continue
				case q := <-s.quotaCh:
					if err := s.insertQuota(q); err != nil {
						s.logger.Error("quota insert failed on close", "error", err)
					}
					continue
				default:
				}
				return
			}
		}
	}
}

func (s *Store) insertBatch(batch []Event) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO requests
		(ts, account, provider, model, key_name, face, stream, status,
		 latency_ms, ttft_ms, input_tokens, output_tokens, cached_tokens,
		 reasoning_tokens, cache_write_tokens, finish, bytes_in, bytes_out,
		 attempts, session, user_agent, effort, error_kind, error)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range batch {
		if _, err := stmt.Exec(
			e.Time.UnixMilli(), e.AccountID, e.Provider, e.Model, e.KeyName,
			e.Face, boolInt(e.Stream), e.Status, e.LatencyMS, e.TTFTMS,
			e.InputTok, e.OutputTok, e.CachedTok, e.ReasoningTok, e.CacheWriteTok,
			e.Finish, e.BytesIn, e.BytesOut, e.Attempts, e.Session, e.UserAgent,
			e.Effort, e.ErrorKind, e.Error,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Sweep deletes rows older than the configured retention and returns the
// count. A no-op with no retention configured.
func (s *Store) Sweep(ctx context.Context) (int64, error) {
	if s.retention <= 0 {
		return 0, nil
	}
	cutoff := s.now().Add(-s.retention).UnixMilli()
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM requests WHERE ts < ?", cutoff)
	if err != nil {
		return 0, fmt.Errorf("usage: sweep: %w", err)
	}
	return res.RowsAffected()
}

// Close stops the writer, drains queued events and closes the database.
func (s *Store) Close() error {
	close(s.done)
	s.wg.Wait()
	return s.db.Close()
}

const eventCols = `ts, account, provider, model, key_name, face, stream,
	status, latency_ms, ttft_ms, input_tokens, output_tokens, cached_tokens,
	reasoning_tokens, cache_write_tokens, finish, bytes_in, bytes_out,
	attempts, session, user_agent, effort, error_kind, error`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var (
		e      Event
		stream int
		millis int64
	)
	err := row.Scan(&millis, &e.AccountID, &e.Provider, &e.Model, &e.KeyName,
		&e.Face, &stream, &e.Status, &e.LatencyMS, &e.TTFTMS,
		&e.InputTok, &e.OutputTok, &e.CachedTok, &e.ReasoningTok, &e.CacheWriteTok,
		&e.Finish, &e.BytesIn, &e.BytesOut, &e.Attempts, &e.Session, &e.UserAgent,
		&e.Effort, &e.ErrorKind, &e.Error)
	if err != nil {
		return Event{}, err
	}
	e.Time = time.UnixMilli(millis).UTC()
	e.Stream = stream != 0
	e.TotalTok = e.InputTok + e.OutputTok
	return e, nil
}

// FlushNow waits until every event and quota snapshot recorded so far is
// durable in SQLite. Primarily for tests: production paths are async by
// design.
func (s *Store) FlushNow() {
	// Round-trip a sentinel through the queue: once it comes back out in
	// the writer (visible via the DB), everything recorded before it is
	// committed in the same or an earlier batch.
	sentinel := Event{Time: time.Unix(0, 0), AccountID: "\x00flush"}
	s.writeCh <- sentinel
	quotaSentinel := QuotaSnapshot{TS: s.now(), AccountID: "\x00flush"}
	s.quotaCh <- quotaSentinel
	deadline := time.Now().Add(5 * time.Second)
	eventsDone := false
	quotaDone := false
	for time.Now().Before(deadline) && !(eventsDone && quotaDone) {
		var one int
		if !eventsDone {
			if err := s.db.QueryRow(
				"SELECT COUNT(*) FROM requests WHERE account = ?", sentinel.AccountID,
			).Scan(&one); err == nil && one > 0 {
				_, _ = s.db.Exec("DELETE FROM requests WHERE account = ?", sentinel.AccountID)
				eventsDone = true
			}
		}
		if !quotaDone {
			if err := s.db.QueryRow(
				"SELECT COUNT(*) FROM quota_snapshots WHERE account_id = ?", quotaSentinel.AccountID,
			).Scan(&one); err == nil && one > 0 {
				_, _ = s.db.Exec("DELETE FROM quota_snapshots WHERE account_id = ?", quotaSentinel.AccountID)
				quotaDone = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Recent returns the last limit events, oldest first. limit is clamped to
// [1, 1000].
func (s *Store) Recent(ctx context.Context, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+eventCols+" FROM requests ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("usage: recent: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Newest first from SQL; the live feed reads chronologically.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// Bucket selects the aggregation resolution.
type Bucket string

const (
	BucketMinute Bucket = "minute"
	BucketHour   Bucket = "hour"
	BucketDay    Bucket = "day"
)

// GroupBy selects the aggregation dimension alongside the time bucket.
type GroupBy string

const (
	GroupNone     GroupBy = "none"
	GroupProvider GroupBy = "provider"
	GroupAccount  GroupBy = "account"
	GroupModel    GroupBy = "model"
	GroupKey      GroupBy = "key"
)

// AggregateQuery describes one aggregation.
type AggregateQuery struct {
	Since   time.Time
	Until   time.Time // zero = open-ended
	Bucket  Bucket
	GroupBy GroupBy
}

// AggRow is one aggregated bucket(+group).
type AggRow struct {
	Bucket       time.Time `json:"bucket"`
	Group        string    `json:"group,omitempty"`
	Requests     int64     `json:"requests"`
	Errors       int64     `json:"errors"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	CachedTokens int64     `json:"cached_tokens"`
	LatencyMsSum int64     `json:"latency_ms_sum"`
	TtftMsSum    int64     `json:"ttft_ms_sum"`
}

// bucketFormat maps a Bucket to the SQLite strftime layout (UTC).
func bucketFormat(b Bucket) (string, error) {
	switch b {
	case BucketMinute:
		return "%Y-%m-%dT%H:%M", nil
	case BucketHour:
		return "%Y-%m-%dT%H:00", nil
	case BucketDay:
		return "%Y-%m-%dT00:00", nil
	default:
		return "", fmt.Errorf("usage: unknown bucket %q", b)
	}
}

// groupColumn maps a GroupBy to its column, whitelisted (never user input
// in SQL).
func groupColumn(g GroupBy) (string, string, error) {
	switch g {
	case GroupNone:
		return "''", "group", nil
	case GroupProvider:
		return "provider", "provider", nil
	case GroupAccount:
		return "account", "account", nil
	case GroupModel:
		return "model", "model", nil
	case GroupKey:
		return "key_name", "key", nil
	default:
		return "", "", fmt.Errorf("usage: unknown group_by %q", g)
	}
}

// Aggregate buckets requests since q.Since by q.Bucket (and q.GroupBy when
// not none). Rows come back ordered by bucket, then group.
func (s *Store) Aggregate(ctx context.Context, q AggregateQuery) ([]AggRow, error) {
	fmtStr, err := bucketFormat(q.Bucket)
	if err != nil {
		return nil, err
	}
	col, _, err := groupColumn(q.GroupBy)
	if err != nil {
		return nil, err
	}
	condition := "ts >= ?"
	args := []any{fmtStr, q.Since.UnixMilli()}
	if !q.Until.IsZero() {
		condition += " AND ts < ?"
		args = append(args, q.Until.UnixMilli())
	}
	query := fmt.Sprintf(`
		SELECT strftime(?, ts/1000, 'unixepoch') AS bucket,
		       %s AS grp,
		       COUNT(*),
		       COALESCE(SUM(status >= 400 OR error_kind != ''), 0),
		       COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(output_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(latency_ms), 0),
		       COALESCE(SUM(ttft_ms), 0)
		FROM requests
		WHERE %s
		GROUP BY bucket, grp
		ORDER BY bucket, grp`, col, condition)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: aggregate: %w", err)
	}
	defer rows.Close()
	var out []AggRow
	for rows.Next() {
		var r AggRow
		var bucket string
		if err := rows.Scan(&bucket, &r.Group, &r.Requests, &r.Errors,
			&r.InputTokens, &r.OutputTokens, &r.CachedTokens,
			&r.LatencyMsSum, &r.TtftMsSum); err != nil {
			return nil, err
		}
		t, err := time.Parse("2006-01-02T15:04", bucket)
		if err != nil {
			return nil, fmt.Errorf("usage: aggregate bucket %q: %w", bucket, err)
		}
		r.Bucket = t.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// TimeStats summarizes a window for the dashboard summary endpoint.
type TimeStats struct {
	Requests int64 `json:"requests"`
	Errors   int64 `json:"errors"`
}

// StatsSince counts requests and errors since the given time.
func (s *Store) StatsSince(ctx context.Context, since time.Time) (TimeStats, error) {
	var st TimeStats
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(status >= 400 OR error_kind != ''), 0)
		FROM requests WHERE ts >= ?`, since.UnixMilli(),
	).Scan(&st.Requests, &st.Errors)
	if err != nil {
		return TimeStats{}, fmt.Errorf("usage: stats: %w", err)
	}
	return st, nil
}

// Ping verifies the store is reachable (and WAL is on).
func (s *Store) Ping(ctx context.Context) error {
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return errors.New("usage: journal_mode is " + mode + ", want wal")
	}
	return nil
}
