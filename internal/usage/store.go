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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: static binaries, no cgo
)

// Store persists usage events in SQLite (WAL mode) at data/usage.db: one row
// per served request, plus aggregation queries for the admin usage endpoint
// and a fan-out tap for the live feed. Record never blocks: inserts are
// buffered and written by a background goroutine.
type Store struct {
	db     *sql.DB // single write connection (MaxOpenConns 1)
	readDB *sql.DB // read-only pool for admin queries; never touched by the writer
	logger *slog.Logger
	now    func() time.Time

	retention time.Duration

	writeCh       chan Event
	quotaCh       chan QuotaSnapshot
	quotaWindowCh chan []QuotaWindowSnapshot
	done          chan struct{}
	wg            sync.WaitGroup

	// quotaWindowState is owned exclusively by the writer goroutine (loaded
	// once before the loop starts): the last label/length seen per quota
	// window, plus how many consecutive reports omitted it. Drives
	// plan_limit_events.
	quotaWindowState map[string]map[string]quotaWindowMeta

	// chMu guards closed and the queue sends: Record may not send on a
	// closed channel, and Close may not close one under a live sender.
	chMu   sync.RWMutex
	closed bool

	closeOnce sync.Once
	closeErr  error

	subsMu  sync.Mutex
	nextSub int
	subs    map[int]func(Event)

	// catalogMu serializes SyncModels end to end (single-flight) and guards
	// catalogHash.
	catalogMu   sync.Mutex
	catalogHash string

	// Health counters, exposed through Stats().
	droppedEvents       atomic.Int64
	droppedQuota        atomic.Int64
	droppedQuotaWindows atomic.Int64
	droppedRows         atomic.Int64
	retriedBatches      atomic.Int64
	lastDropLog         atomic.Int64 // unix nanos of the last rate-limited drop log
}

// StoreStats is a snapshot of the store's loss counters. Non-zero drop
// counts mean events reached the live feed but not the database (queue full)
// or a batch failed twice and was discarded.
type StoreStats struct {
	DroppedEvents       int64 `json:"dropped_events"`
	DroppedQuota        int64 `json:"dropped_quota"`
	DroppedQuotaWindows int64 `json:"dropped_quota_windows"`
	DroppedRows         int64 `json:"dropped_rows"`
	RetriedBatches      int64 `json:"retried_batches"`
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
	// Insights is the per-model/per-session/per-client read model the
	// admin insights endpoint serves.
	Insights(ctx context.Context, q InsightsQuery) (Insights, error)
	// Forecast projects each quota window's burn rate from recent history.
	Forecast(ctx context.Context, now, since time.Time) ([]ForecastWindow, error)
	StatsSince(ctx context.Context, since time.Time) (TimeStats, error)
	Subscribe(fn func(Event)) (cancel func())
	// DataStart returns the timestamp of the oldest retained event (the
	// horizon a window can honestly claim to cover). Zero time when empty.
	DataStart(ctx context.Context) (time.Time, error)
	// DataStartMS is DataStart as unix milliseconds, 0 when empty: the
	// data_start value the usage reply carries.
	DataStartMS(ctx context.Context) (int64, error)
	// Stats reports the store's loss counters.
	Stats() StoreStats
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
		db:            db,
		logger:        opts.Logger,
		now:           opts.Now,
		retention:     opts.Retention,
		writeCh:       make(chan Event, writeQueueSize),
		quotaCh:       make(chan QuotaSnapshot, quotaQueueSize),
		quotaWindowCh: make(chan []QuotaWindowSnapshot, quotaQueueSize),
		done:          make(chan struct{}),
		subs:          make(map[int]func(Event)),
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.loadQuotaWindowState(); err != nil {
		db.Close()
		return nil, err
	}
	// Admin reads get their own read-only pool: with a single shared
	// connection a slow aggregate stalls the usage writer (queue fills,
	// events drop). WAL lets readers run beside the writer; query_only keeps
	// the pool honest, busy_timeout rides in the DSN so every pooled
	// connection gets it.
	readDSN := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	readDB, err := sql.Open("sqlite", readDSN)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("usage: open read pool %s: %w", path, err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err := readDB.Ping(); err != nil {
		_ = readDB.Close()
		db.Close()
		return nil, fmt.Errorf("usage: read pool %s: %w", path, err)
	}
	s.readDB = readDB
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
	if n, err := s.pruneQuotaWindows(context.Background()); err != nil {
		s.logger.Warn("quota window prune failed", "error", err)
	} else if n > 0 {
		s.logger.Info("quota window prune", "deleted", n)
	}
	if n, err := s.prunePlanLimitEvents(context.Background()); err != nil {
		s.logger.Warn("plan limit event prune failed", "error", err)
	} else if n > 0 {
		s.logger.Info("plan limit event prune", "deleted", n)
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
	if err := s.migrateV4(); err != nil {
		return fmt.Errorf("usage: migrate v4: %w", err)
	}
	if err := s.migrateV5(); err != nil {
		return fmt.Errorf("usage: migrate v5: %w", err)
	}
	if err := s.migrateV6(); err != nil {
		return fmt.Errorf("usage: migrate v6: %w", err)
	}
	return nil
}

// userVersion reads PRAGMA user_version.
func (s *Store) userVersion() (int, error) {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

// applyMigration runs one version's steps in a single transaction and bumps
// user_version inside it, so a crash either leaves the previous version
// intact or lands the whole step group. A step that fails with "duplicate
// column name" is a half-applied migration from an older boot: the column is
// already there, so keep going and still bump the version. That is what made
// such databases unbootable.
func (s *Store) applyMigration(version int, steps []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range steps {
		if _, err := tx.Exec(stmt); err != nil {
			if isDuplicateColumn(err) {
				continue
			}
			return fmt.Errorf("step: %w (%s)", err, stmt)
		}
	}
	// PRAGMA cannot be parameterized; version is an int literal we control.
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return fmt.Errorf("bump user_version: %w", err)
	}
	return tx.Commit()
}

// isDuplicateColumn reports the "already applied" form of a failed ADD COLUMN.
func isDuplicateColumn(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate column name")
}

// migrateV2 adds the deep-capture columns and the models dimension table.
// Versioned with PRAGMA user_version so each step runs once; fresh databases
// walk every step and end in the same shape.
func (s *Store) migrateV2() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= 2 {
		return nil
	}
	return s.applyMigration(2, []string{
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
	})
}

// migrateV3 tracks the reasoning effort a request asked for (low/medium/
// high/xhigh/max/ultra — the knob that decides cost and speed).
func (s *Store) migrateV3() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= 3 {
		return nil
	}
	return s.applyMigration(3, []string{
		`ALTER TABLE requests ADD COLUMN effort TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_requests_effort ON requests (effort, ts) WHERE effort != ''`,
	})
}

// migrateV4 repairs capture-layer lies already in the table:
//   - client cancels were recorded as 502 stream errors (status=499 in the
//     rest of the system), which inflated the error rate ~8x;
//   - effort was stored raw, so "HIGH", " high" and "high" were three groups
//     and a client could store an arbitrarily long string.
func (s *Store) migrateV4() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= 4 {
		return nil
	}
	return s.applyMigration(4, []string{
		`UPDATE requests SET status = 499, error_kind = 'cancel'
		   WHERE status = 502 AND error LIKE '%context canceled%'`,
		`UPDATE requests SET effort = lower(trim(effort))
		   WHERE effort <> lower(trim(effort))`,
		`UPDATE requests SET effort = substr(effort, 1, 16)
		   WHERE length(effort) > 16`,
	})
}

// migrateV5 adds polled per-window quota history: every provider the
// background pollers cover (OpenCode Go, Z.AI, Grok, Cursor) keeps its own
// rows with the upstream window key and label, so a restart no longer loses
// what was last observed. Separate from quota_snapshots, whose
// primary/secondary shape stays the Codex header contract.
func (s *Store) migrateV5() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= 5 {
		return nil
	}
	return s.applyMigration(5, []string{
		`CREATE TABLE IF NOT EXISTS quota_windows (
		   ts             INTEGER NOT NULL,          -- unix seconds
		   account_id     TEXT    NOT NULL,
		   provider       TEXT    NOT NULL DEFAULT '',
		   window_key     TEXT    NOT NULL,
		   window_label   TEXT    NOT NULL DEFAULT '',
		   percent_used   REAL    NOT NULL,
		   window_seconds INTEGER NOT NULL DEFAULT 0,
		   resets_at      INTEGER                    -- unix seconds, NULL = not reported
		 )`,
		`CREATE INDEX IF NOT EXISTS idx_quota_windows_ts
		   ON quota_windows (ts)`,
		`CREATE INDEX IF NOT EXISTS idx_quota_windows_account
		   ON quota_windows (account_id, window_key, ts)`,
		// Insights groups by session and by distinct user agent; both were
		// unindexed. Partial on session keeps the empty (headerless) rows out.
		`CREATE INDEX IF NOT EXISTS idx_requests_session
		   ON requests (session, ts) WHERE session != ''`,
		`CREATE INDEX IF NOT EXISTS idx_requests_user_agent
		   ON requests (user_agent, ts)`,
	})
}

// migrateV6 adds the tracking-depth columns and rollup tables:
//   - per-request streaming quality (gap/stall/tps summary) plus tool-call
//     counts and deduped tool names (never arguments or content);
//   - stream_samples, a small ring of raw (t_ms, out_tokens) points kept for
//     the newest ~500 sampled requests;
//   - session_tools, an all-time per-session tool counter upserted as
//     requests finish;
//   - plan_limit_events, the audit trail of quota-window add/remove/length/
//     label changes seen by the pollers.
func (s *Store) migrateV6() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= 6 {
		return nil
	}
	return s.applyMigration(6, []string{
		`ALTER TABLE requests ADD COLUMN gap_p50_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN gap_max_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN stalls INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN tps_p50 REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN tool_calls INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE requests ADD COLUMN tools_json TEXT NOT NULL DEFAULT '[]'`,
		// Partial indexes keep the per-model stream percentile queries off
		// the full requests table.
		`CREATE INDEX IF NOT EXISTS idx_requests_stream_gap
		   ON requests (provider, model, gap_p50_ms)
		   WHERE stream = 1 AND gap_max_ms > 0`,
		`CREATE INDEX IF NOT EXISTS idx_requests_stream_tps
		   ON requests (provider, model, tps_p50)
		   WHERE stream = 1 AND gap_max_ms > 0`,
		`CREATE INDEX IF NOT EXISTS idx_requests_tool_calls
		   ON requests (provider, model) WHERE tool_calls > 0`,
		`CREATE TABLE IF NOT EXISTS stream_samples (
		   request_id INTEGER NOT NULL,
		   t_ms       INTEGER NOT NULL,          -- ms since request start
		   out_tokens INTEGER NOT NULL,          -- cumulative observed output
		   PRIMARY KEY (request_id, t_ms)
		 ) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS session_tools (
		   session  TEXT    NOT NULL,
		   tool     TEXT    NOT NULL,
		   calls    INTEGER NOT NULL DEFAULT 0,
		   first_ts INTEGER NOT NULL DEFAULT 0,  -- unix milliseconds
		   last_ts  INTEGER NOT NULL DEFAULT 0,
		   PRIMARY KEY (session, tool)
		 ) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS idx_session_tools_last
		   ON session_tools (last_ts)`,
		`CREATE TABLE IF NOT EXISTS plan_limit_events (
		   id         INTEGER PRIMARY KEY AUTOINCREMENT,
		   ts         INTEGER NOT NULL,          -- unix seconds
		   account_id TEXT    NOT NULL,
		   provider   TEXT    NOT NULL DEFAULT '',
		   window_key TEXT    NOT NULL,
		   kind       TEXT    NOT NULL,          -- window_added|window_removed|window_length_changed|label_changed
		   old_value  TEXT    NOT NULL DEFAULT '',
		   new_value  TEXT    NOT NULL DEFAULT ''
		 )`,
		`CREATE INDEX IF NOT EXISTS idx_plan_limit_events_ts
		   ON plan_limit_events (ts)`,
		`CREATE INDEX IF NOT EXISTS idx_plan_limit_events_account
		   ON plan_limit_events (account_id, provider, window_key, ts)`,
	})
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
// while the catalog hash is unchanged. The whole check-then-write is
// single-flight: a second concurrent call waits, sees the updated hash and
// returns, so two syncs can never interleave inserts.
func (s *Store) SyncModels(facts []ModelFact, now time.Time) {
	if len(facts) == 0 {
		return
	}
	hash := catalogHash(facts)
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if hash == s.catalogHash {
		return
	}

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
	s.catalogHash = hash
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
		// Join list elements with \x1f rather than %v: %v renders ["a b"]
		// and ["a","b"] identically, so a catalog whose levels changed
		// shape would hash the same and never be written.
		fmt.Fprintf(h, "%s\x1f%s\x1f%s\x1f%d\x1f%t\x1f%s\n",
			f.Provider, f.Name, f.DisplayName, f.ContextWindow, f.Visible,
			strings.Join(f.ReasoningLevels, "\x1f"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Record implements Sink. It normalizes the event, queues the insert and
// fans it out to live-feed subscribers; it never blocks. Events older than
// the retention window are dropped (and not fanned out). The fan-out happens
// only after the event is accepted by the queue: a dropped event must not
// appear on the live stream while missing from the database.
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
	e.Effort = normalizeEffort(e.Effort)

	enqueued := false
	s.chMu.RLock()
	if !s.closed {
		select {
		case s.writeCh <- e:
			enqueued = true
		default:
		}
	}
	s.chMu.RUnlock()
	if !enqueued {
		s.droppedEvents.Add(1)
		s.logDrop("usage write queue full; dropping event",
			"account", e.AccountID, "model", e.Model)
		return
	}
	s.broadcast(e)
}

// normalizeEffort folds the spellings clients send into one value: lower
// case, trimmed, at most 16 characters. Matches the v4 migration's backfill.
func normalizeEffort(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if len([]rune(effort)) > 16 {
		effort = string([]rune(effort)[:16])
	}
	return effort
}

// logDrop logs a loss warning at most once per second across the process, so
// a full queue or a failing disk cannot flood the log. The counters in
// Stats() stay exact regardless.
func (s *Store) logDrop(msg string, args ...any) {
	now := time.Now().UnixNano()
	last := s.lastDropLog.Load()
	if now-last < int64(time.Second) {
		return
	}
	if !s.lastDropLog.CompareAndSwap(last, now) {
		return
	}
	st := s.Stats()
	s.logger.Warn(msg, append(args,
		"dropped_events", st.DroppedEvents,
		"dropped_quota", st.DroppedQuota,
		"dropped_quota_windows", st.DroppedQuotaWindows,
		"dropped_rows", st.DroppedRows)...)
}

// Stats reports the store's loss counters.
func (s *Store) Stats() StoreStats {
	return StoreStats{
		DroppedEvents:       s.droppedEvents.Load(),
		DroppedQuota:        s.droppedQuota.Load(),
		DroppedQuotaWindows: s.droppedQuotaWindows.Load(),
		DroppedRows:         s.droppedRows.Load(),
		RetriedBatches:      s.retriedBatches.Load(),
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
		case w := <-s.quotaWindowCh:
			batches := [][]QuotaWindowSnapshot{w}
		drainQuotaWindows:
			for len(batches) < 64 {
				select {
				case more := <-s.quotaWindowCh:
					batches = append(batches, more)
				default:
					break drainQuotaWindows
				}
			}
			for _, batch := range batches {
				if err := s.applyQuotaWindowBatch(batch); err != nil {
					account := ""
					if len(batch) > 0 {
						account = batch[0].AccountID
					}
					s.logger.Error("quota window insert failed", "account", account, "error", err)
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
			if n, err := s.pruneQuotaWindows(context.Background()); err != nil {
				s.logger.Warn("quota window prune failed", "error", err)
			} else if n > 0 {
				s.logger.Info("quota window prune", "deleted", n)
			}
			if n, err := s.prunePlanLimitEvents(context.Background()); err != nil {
				s.logger.Warn("plan limit event prune failed", "error", err)
			} else if n > 0 {
				s.logger.Info("plan limit event prune", "deleted", n)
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
				case w := <-s.quotaWindowCh:
					if err := s.applyQuotaWindowBatch(w); err != nil {
						s.logger.Error("quota window insert failed on close", "error", err)
					}
					continue
				default:
				}
				return
			}
		}
	}
}

// insertBatch writes one batch, retrying once on a transient failure (busy,
// short I/O hiccup) before giving up on the batch. Discarded rows are counted
// in Stats().DroppedRows and logged at most once per second.
func (s *Store) insertBatch(batch []Event) error {
	if len(batch) == 0 {
		return nil
	}
	err := s.insertBatchOnce(batch)
	if err == nil {
		return nil
	}
	time.Sleep(10 * time.Millisecond)
	if retryErr := s.insertBatchOnce(batch); retryErr == nil {
		s.retriedBatches.Add(1)
		s.logger.Info("usage insert retried", "count", len(batch))
		return nil
	} else {
		s.droppedRows.Add(int64(len(batch)))
		return retryErr
	}
}

func (s *Store) insertBatchOnce(batch []Event) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO requests
		(ts, account, provider, model, key_name, face, stream, status,
		 latency_ms, ttft_ms, input_tokens, output_tokens, cached_tokens,
		 reasoning_tokens, cache_write_tokens, finish, bytes_in, bytes_out,
		 attempts, session, user_agent, effort, error_kind, error,
		 gap_p50_ms, gap_max_ms, stalls, tps_p50, tool_calls, tools_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	sampleStmt, err := tx.Prepare(`INSERT OR REPLACE INTO stream_samples
		(request_id, t_ms, out_tokens) VALUES (?,?,?)`)
	if err != nil {
		return err
	}
	defer sampleStmt.Close()
	toolStmt, err := tx.Prepare(`INSERT INTO session_tools
		(session, tool, calls, first_ts, last_ts) VALUES (?,?,?,?,?)
		ON CONFLICT(session, tool) DO UPDATE SET
		  calls = calls + excluded.calls,
		  first_ts = MIN(first_ts, excluded.first_ts),
		  last_ts = MAX(last_ts, excluded.last_ts)`)
	if err != nil {
		return err
	}
	defer toolStmt.Close()

	sampled := false
	for _, e := range batch {
		res, err := stmt.Exec(
			e.Time.UnixMilli(), e.AccountID, e.Provider, e.Model, e.KeyName,
			e.Face, boolInt(e.Stream), e.Status, e.LatencyMS, e.TTFTMS,
			e.InputTok, e.OutputTok, e.CachedTok, e.ReasoningTok, e.CacheWriteTok,
			e.Finish, e.BytesIn, e.BytesOut, e.Attempts, e.Session, e.UserAgent,
			e.Effort, e.ErrorKind, e.Error, e.GapP50MS, e.GapMaxMS, e.Stalls,
			e.TPSP50, e.ToolCalls, toolsJSON(e.Tools),
		)
		if err != nil {
			return err
		}
		requestID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if len(e.Samples) > 0 {
			sampled = true
			for _, p := range e.Samples {
				if _, err := sampleStmt.Exec(requestID, p.TMS, p.OutTokens); err != nil {
					return err
				}
			}
		}
		if e.Session != "" && len(e.Tools) > 0 {
			ts := e.Time.UnixMilli()
			for _, tool := range e.Tools {
				calls := tool.Calls
				if calls < 1 {
					calls = 1
				}
				if _, err := toolStmt.Exec(e.Session, tool.Name, calls, ts, ts); err != nil {
					return err
				}
			}
		}
	}
	if sampled {
		if _, err := tx.Exec(trimStreamSamplesSQL); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// streamSampleKeep is how many sampled requests keep their raw stream curve.
const streamSampleKeep = 500

// trimStreamSamplesSQL drops the raw points of every sampled request older
// than the newest streamSampleKeep, keeping the ring tiny without a scan of
// the whole requests table (the primary key prefix makes the distinct scan
// index-only).
const trimStreamSamplesSQL = `
	DELETE FROM stream_samples WHERE request_id < (
	  SELECT MIN(request_id) FROM (
	    SELECT DISTINCT request_id FROM stream_samples
	    ORDER BY request_id DESC LIMIT 500))`

// toolsJSON renders the per-request tool summary for requests.tools_json:
// deduped names with their call counts, capped at ToolNameCap. Arguments and
// any other content never reach the store.
func toolsJSON(uses []ToolUse) string {
	out := make([]ToolUse, 0, len(uses))
	index := make(map[string]int, len(uses))
	for _, use := range uses {
		name := cleanToolName(use.Name)
		if name == "" {
			continue
		}
		calls := use.Calls
		if calls < 1 {
			calls = 1
		}
		if i, ok := index[name]; ok {
			out[i].Calls += calls
			continue
		}
		if len(out) >= ToolNameCap {
			continue
		}
		index[name] = len(out)
		out = append(out, ToolUse{Name: name, Calls: calls})
	}
	if len(out) == 0 {
		return "[]"
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sweepChunk bounds how many rows one DELETE removes, so retention never
// holds the single writer connection for a multi-second delete.
const sweepChunk = 5000

// Sweep deletes rows older than the configured retention and returns the
// count. Deletes run in bounded chunks. A no-op with no retention configured.
func (s *Store) Sweep(ctx context.Context) (int64, error) {
	if s.retention <= 0 {
		return 0, nil
	}
	cutoff := s.now().Add(-s.retention).UnixMilli()
	var total int64
	for {
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM requests WHERE rowid IN (
			   SELECT rowid FROM requests WHERE ts < ? LIMIT ?)`,
			cutoff, sweepChunk)
		if err != nil {
			return total, fmt.Errorf("usage: sweep: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("usage: sweep: %w", err)
		}
		total += n
		if n < sweepChunk || ctx.Err() != nil {
			return total, nil
		}
	}
}

// Close stops the writer, drains queued events, closes the queues and the
// database handles. Safe to call more than once.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.chMu.Lock()
		s.closed = true
		s.chMu.Unlock()

		close(s.done)
		s.wg.Wait()

		// Nothing can enqueue any more (closed is set under chMu), so the
		// queues can be closed without racing a sender.
		close(s.writeCh)
		close(s.quotaCh)
		close(s.quotaWindowCh)

		if s.readDB != nil {
			if err := s.readDB.Close(); err != nil {
				s.closeErr = err
			}
		}
		if err := s.db.Close(); err != nil && s.closeErr == nil {
			s.closeErr = err
		}
	})
	return s.closeErr
}

const eventCols = `ts, account, provider, model, key_name, face, stream,
	status, latency_ms, ttft_ms, input_tokens, output_tokens, cached_tokens,
	reasoning_tokens, cache_write_tokens, finish, bytes_in, bytes_out,
	attempts, session, user_agent, effort, error_kind, error,
	gap_p50_ms, gap_max_ms, stalls, tps_p50, tool_calls, tools_json`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var (
		e      Event
		stream int
		millis int64
		tools  string
	)
	err := row.Scan(&millis, &e.AccountID, &e.Provider, &e.Model, &e.KeyName,
		&e.Face, &stream, &e.Status, &e.LatencyMS, &e.TTFTMS,
		&e.InputTok, &e.OutputTok, &e.CachedTok, &e.ReasoningTok, &e.CacheWriteTok,
		&e.Finish, &e.BytesIn, &e.BytesOut, &e.Attempts, &e.Session, &e.UserAgent,
		&e.Effort, &e.ErrorKind, &e.Error,
		&e.GapP50MS, &e.GapMaxMS, &e.Stalls, &e.TPSP50, &e.ToolCalls, &tools)
	if err != nil {
		return Event{}, err
	}
	e.Time = time.UnixMilli(millis).UTC()
	e.Stream = stream != 0
	e.TotalTok = e.InputTok + e.OutputTok
	if uses := decodeTools(tools); len(uses) > 0 {
		e.Tools = uses
	}
	return e, nil
}

// decodeTools reads requests.tools_json back into ToolUse rows, call counts
// included. It also accepts the names-only array shape an early v6 build of
// this branch wrote: those rows count as one call per request, which is all
// that shape can prove.
func decodeTools(raw string) []ToolUse {
	if raw == "" || raw == "[]" {
		return nil
	}
	var uses []ToolUse
	if err := json.Unmarshal([]byte(raw), &uses); err == nil {
		out := make([]ToolUse, 0, len(uses))
		for _, use := range uses {
			name := cleanToolName(use.Name)
			if name == "" {
				continue
			}
			calls := use.Calls
			if calls < 1 {
				calls = 1
			}
			out = append(out, ToolUse{Name: name, Calls: calls})
		}
		if len(out) > 0 {
			return out
		}
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil
	}
	out := make([]ToolUse, 0, len(names))
	for _, name := range names {
		name = cleanToolName(name)
		if name == "" {
			continue
		}
		out = append(out, ToolUse{Name: name, Calls: 1})
	}
	return out
}

// FlushNow waits until every event and quota snapshot recorded so far is
// durable in SQLite. Primarily for tests: production paths are async by
// design.
func (s *Store) FlushNow() {
	// Round-trip a sentinel through the queue: once it comes back out in
	// the writer (visible via the DB), everything recorded before it is
	// committed in the same or an earlier batch.
	sentinel := Event{Time: time.Unix(0, 0), AccountID: "\x00flush"}
	quotaSentinel := QuotaSnapshot{TS: s.now(), AccountID: "\x00flush"}
	// Ahead of any real row: the stale-report guard would otherwise drop a
	// sentinel stamped before the newest snapshot.
	windowSentinel := QuotaWindowSnapshot{TS: s.now().Add(time.Hour), AccountID: "\x00flush", Key: "\x00flush", Label: "flush"}
	s.chMu.RLock()
	if s.closed {
		s.chMu.RUnlock()
		return
	}
	s.writeCh <- sentinel
	s.quotaCh <- quotaSentinel
	s.quotaWindowCh <- []QuotaWindowSnapshot{windowSentinel}
	s.chMu.RUnlock()

	deadline := time.Now().Add(5 * time.Second)
	eventsDone := false
	quotaDone := false
	windowDone := false
	for time.Now().Before(deadline) && !(eventsDone && quotaDone && windowDone) {
		var one int
		if !eventsDone {
			if err := s.reader().QueryRow(
				"SELECT COUNT(*) FROM requests WHERE account = ?", sentinel.AccountID,
			).Scan(&one); err == nil && one > 0 {
				_, _ = s.db.Exec("DELETE FROM requests WHERE account = ?", sentinel.AccountID)
				eventsDone = true
			}
		}
		if !quotaDone {
			if err := s.reader().QueryRow(
				"SELECT COUNT(*) FROM quota_snapshots WHERE account_id = ?", quotaSentinel.AccountID,
			).Scan(&one); err == nil && one > 0 {
				_, _ = s.db.Exec("DELETE FROM quota_snapshots WHERE account_id = ?", quotaSentinel.AccountID)
				quotaDone = true
			}
		}
		if !windowDone {
			if err := s.reader().QueryRow(
				"SELECT COUNT(*) FROM quota_windows WHERE account_id = ?", windowSentinel.AccountID,
			).Scan(&one); err == nil && one > 0 {
				_, _ = s.db.Exec("DELETE FROM quota_windows WHERE account_id = ?", windowSentinel.AccountID)
				windowDone = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// reader returns the read-only pool, falling back to the write connection
// when Open could not create one (defensive; Open fails instead).
func (s *Store) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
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
	rows, err := s.reader().QueryContext(ctx,
		"SELECT "+eventCols+" FROM requests ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("usage: recent: %w", err)
	}
	defer rows.Close()
	out := make([]Event, 0, limit)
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
	GroupNone      GroupBy = "none"
	GroupProvider  GroupBy = "provider"
	GroupAccount   GroupBy = "account"
	GroupModel     GroupBy = "model"
	GroupKey       GroupBy = "key"
	GroupEffort    GroupBy = "effort"     // requested reasoning effort
	GroupErrorKind GroupBy = "error_kind" // why a request failed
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
	// TtftCount is how many rows in the bucket actually reported time to
	// first token (ttft_ms > 0 on a streamed row). TtftMsSum covers only
	// those rows, so the average is TtftMsSum/TtftCount, never /Requests.
	// Non-streamed rows carry meaningless 1-9ms values and are excluded.
	TtftCount int64 `json:"ttft_count"`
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

// ValidBucket reports whether b is a supported aggregation resolution. The
// admin API validates with this before querying, so a bad value is a 400 and
// never reaches SQL.
func ValidBucket(b Bucket) bool {
	_, err := bucketFormat(b)
	return err == nil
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
	case GroupEffort:
		return "effort", "effort", nil
	case GroupErrorKind:
		return "error_kind", "error_kind", nil
	default:
		return "", "", fmt.Errorf("usage: unknown group_by %q", g)
	}
}

// ValidGroupBy reports whether g is a supported grouping dimension.
func ValidGroupBy(g GroupBy) bool {
	_, _, err := groupColumn(g)
	return err == nil
}

// cancelPredicate drops client cancels, which are not failures: they were
// recorded as 502 stream errors before v4 (see migrateV4) and are 499 today.
const cancelPredicate = `status != 499 AND error_kind != 'cancel'`

// Aggregate buckets requests since q.Since by q.Bucket (and q.GroupBy when
// not none). Rows come back ordered by bucket, then group. Cancelled
// requests are excluded from both the counts and the error count.
func (s *Store) Aggregate(ctx context.Context, q AggregateQuery) ([]AggRow, error) {
	fmtStr, err := bucketFormat(q.Bucket)
	if err != nil {
		return nil, err
	}
	col, _, err := groupColumn(q.GroupBy)
	if err != nil {
		return nil, err
	}
	condition := "ts >= ? AND " + cancelPredicate
	args := []any{fmtStr, q.Since.UnixMilli()}
	if !q.Until.IsZero() {
		condition += " AND ts < ?"
		args = append(args, q.Until.UnixMilli())
	}
	query := fmt.Sprintf(`
		SELECT strftime(?, ts/1000, 'unixepoch') AS bucket,
		       %s AS grp,
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN status >= 400 OR error_kind != '' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(output_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(latency_ms), 0),
		       COALESCE(SUM(CASE WHEN ttft_ms > 0 AND stream = 1 THEN ttft_ms ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN ttft_ms > 0 AND stream = 1 THEN 1 ELSE 0 END), 0)
		FROM requests
		WHERE %s
		GROUP BY bucket, grp
		ORDER BY bucket, grp`, col, condition)
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: aggregate: %w", err)
	}
	defer rows.Close()
	out := make([]AggRow, 0, 32)
	for rows.Next() {
		var r AggRow
		var bucket string
		if err := rows.Scan(&bucket, &r.Group, &r.Requests, &r.Errors,
			&r.InputTokens, &r.OutputTokens, &r.CachedTokens,
			&r.LatencyMsSum, &r.TtftMsSum, &r.TtftCount); err != nil {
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

// StatsSince counts requests and errors since the given time. Cancels are
// excluded from both: a client hanging up is not a failure.
func (s *Store) StatsSince(ctx context.Context, since time.Time) (TimeStats, error) {
	var st TimeStats
	err := s.reader().QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN status >= 400 OR error_kind != '' THEN 1 ELSE 0 END), 0)
		FROM requests WHERE ts >= ? AND `+cancelPredicate, since.UnixMilli(),
	).Scan(&st.Requests, &st.Errors)
	if err != nil {
		return TimeStats{}, fmt.Errorf("usage: stats: %w", err)
	}
	return st, nil
}

// DataStart returns the timestamp of the oldest retained request. The admin
// usage reply echoes it as data_start (unix ms) so the panel can size its
// windows to what the database can actually cover instead of comparing a
// full month against the few days retention kept. Zero time when empty.
func (s *Store) DataStart(ctx context.Context) (time.Time, error) {
	var ms int64
	if err := s.reader().QueryRowContext(ctx,
		`SELECT COALESCE(MIN(ts), 0) FROM requests`).Scan(&ms); err != nil {
		return time.Time{}, fmt.Errorf("usage: data start: %w", err)
	}
	if ms == 0 {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms).UTC(), nil
}

// DataStartMS is DataStart as unix milliseconds, 0 when the store holds no
// events. Use this for the usage reply's data_start field: zero means "no
// coverage", never the huge negative UnixMilli of a zero time.Time.
func (s *Store) DataStartMS(ctx context.Context) (int64, error) {
	var ms int64
	if err := s.reader().QueryRowContext(ctx,
		`SELECT COALESCE(MIN(ts), 0) FROM requests`).Scan(&ms); err != nil {
		return 0, fmt.Errorf("usage: data start: %w", err)
	}
	return ms, nil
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
