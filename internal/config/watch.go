package config

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// debounce is how long the watcher waits after the last filesystem event
// before reloading; editors and atomic renames burst several events.
const debounce = 150 * time.Millisecond

// Manager holds the live config snapshot and keeps it fresh by watching the
// file. It is safe for concurrent use.
type Manager struct {
	path string
	// Serialize the complete read/modify/write transaction with file reloads.
	// The snapshot mutex alone cannot prevent two writers losing an edit.
	writeMu sync.Mutex

	mu      sync.RWMutex
	current *Config
	subs    map[int]func(*Config)
	nextSub int
	logger  *slog.Logger
	// levelVar, when set, is the running process logger's live level
	// control. A log_level edit applies through it without a restart.
	levelVar *slog.LevelVar
}

// NewManager loads path (falling back to defaults when missing) and returns a
// Manager ready to serve snapshots. Call Watch in a goroutine to enable hot
// reload.
func NewManager(path string, logger *slog.Logger) (*Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	cfg, err := LoadOrDefault(path)
	if err != nil {
		return nil, err
	}
	return &Manager{
		path:    path,
		current: cfg,
		subs:    make(map[int]func(*Config)),
		logger:  logger.With("config", path),
	}, nil
}

// Path returns the watched file path.
func (m *Manager) Path() string { return m.path }

// SetLevelVar registers the process logger's slog.LevelVar so a log_level
// edit applies live instead of waiting for a restart. It applies the current
// snapshot immediately.
func (m *Manager) SetLevelVar(lv *slog.LevelVar) {
	m.mu.Lock()
	m.levelVar = lv
	current := m.current
	m.mu.Unlock()
	if lv != nil && current != nil {
		lv.Set(slogLevel(current.LogLevel))
	}
}

// slogLevel maps a configured level to the logger level. Unknown values keep
// today's fallback to info (the watcher warns once per edit).
func slogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// applyLogLevel pushes a configured level into the registered level control,
// if any. A nil level control leaves the boot logger fixed.
func (m *Manager) applyLogLevel(level string) {
	m.mu.RLock()
	lv := m.levelVar
	m.mu.RUnlock()
	if lv != nil {
		lv.Set(slogLevel(level))
	}
}

// logWatcherReload emits the release's config_reload event with the severity
// the watcher needs: a hot-applied change is INFO and names the sections and
// stable ids that changed, a change that needs a restart is WARN and carries
// the same restart_required list the panel shows, and a metadata-only reload
// (key last-used churn) stays DEBUG. No config values are ever included.
func (m *Manager) logWatcherReload(before, after *Config, changed bool) {
	diff := DiffReloads(before, after)
	// log_level no longer belongs to the restart set: the watcher applies it
	// through the registered level control, so naming it would tell the
	// operator to restart for nothing. The shared config.RestartReasons keeps
	// it until E1 drops it there; both the panel banner and this event filter
	// it in their own owned code.
	restart := filterHotRestartReasons(diff.RestartRequired)
	level := slog.LevelDebug
	if changed && diff.Meaningful {
		level = slog.LevelInfo
		if len(restart) > 0 {
			level = slog.LevelWarn
		}
	}
	m.logger.Log(context.Background(), level, eventConfigReload,
		"changed_sections", diff.ChangedSections,
		"added_ids", diff.AddedIDs,
		"removed_ids", diff.RemovedIDs,
		"restart_required", restart,
	)
	if before != nil && before.LogLevel != after.LogLevel {
		if _, ok := NormalizeLogLevel(after.LogLevel); !ok {
			// Do not echo the configured value; say what the fallback is.
			m.logger.Warn("unrecognized log_level; using info until it is fixed")
		}
		// A level edit is hot-applied through the registered level control.
		m.applyLogLevel(after.LogLevel)
	}
}

// filterHotRestartReasons removes reasons the running process no longer
// needs a restart for. Only log_level qualifies today: the watcher owns its
// live application. Everything else is passed through unchanged and in
// order.
func filterHotRestartReasons(reasons []string) []string {
	if len(reasons) == 0 {
		return nil
	}
	out := make([]string, 0, len(reasons))
	for _, r := range reasons {
		if r == "log_level" {
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Current returns the latest valid snapshot. The returned config must be
// treated as read-only.
func (m *Manager) Current() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// Subscribe registers fn to be called with every successful reload. The
// returned func unsubscribes. Fn runs on the reload goroutine: keep it fast.
func (m *Manager) Subscribe(fn func(*Config)) (cancel func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextSub
	m.nextSub++
	m.subs[id] = fn
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.subs, id)
	}
}

// Update swaps in a new snapshot in memory (used after Save by the same
// process, and by tests). Subscribers are notified.
func (m *Manager) Update(cfg *Config) {
	m.mu.Lock()
	m.current = cfg
	subs := make([]func(*Config), 0, len(m.subs))
	for _, fn := range m.subs {
		subs = append(subs, fn)
	}
	m.mu.Unlock()
	for _, fn := range subs {
		fn(cfg)
	}
}

// Watch runs the fsnotify loop until ctx is done and reloads the config
// after changes settle. The parent directory is watched (not just the file)
// so atomic renames from Save and editors that replace the file are seen. An
// invalid edit keeps the last good snapshot and logs an error.
func (m *Manager) Watch(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("config: create watcher: %w", err)
	}
	defer watcher.Close()

	dir := filepath.Dir(m.path)
	base := filepath.Base(m.path)
	// Ensure the directory exists so a config created after startup is seen.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: watch dir: %w", err)
	}
	if err := watcher.Add(dir); err != nil {
		return fmt.Errorf("config: watch %s: %w", dir, err)
	}
	// Catch edits between NewManager's initial read and watcher registration.
	// Later edits are queued by fsnotify while this read completes.
	m.reload()

	// The debounce timer runs reload directly: an AfterFunc Reset racing a
	// fire can only make a reload happen sooner, never lose one, and reload
	// reads the file (the truth) so a no-op reload is harmless.
	var timer *time.Timer
	arm := func() {
		if timer == nil {
			timer = time.AfterFunc(debounce, m.reload)
			return
		}
		timer.Reset(debounce)
	}

	m.logger.Info("watching config file for changes")

	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return fmt.Errorf("config: watcher closed")
			}
			if filepath.Base(event.Name) != base {
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			arm()
		case err, ok := <-watcher.Errors:
			if !ok {
				return fmt.Errorf("config: watcher closed")
			}
			m.logger.Error("config watcher error", "error", err)
		}
	}
}

// Edit is the write-back path the admin panel uses: it clones the current
// snapshot, lets fn mutate the copy, validates it, atomically saves it and
// swaps the live snapshot (subscribers are notified; the file watcher then
// sees a no-op reload). Returns the new live snapshot.
func (m *Manager) Edit(fn func(*Config)) (*Config, error) {
	return m.EditChecked(func(c *Config) error {
		fn(c)
		return nil
	})
}

// EditChecked is Edit with a fallible mutation. A conflict returned by fn
// aborts before the save and before any subscriber is notified, so a caller
// can re-read and retry without writing a half-applied revision.
func (m *Manager) EditChecked(fn func(*Config) error) (*Config, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	draft := m.Current().Clone()
	if err := fn(draft); err != nil {
		return nil, err
	}
	draft.ApplyDefaults()
	if err := draft.Validate(); err != nil {
		return nil, fmt.Errorf("config: refusing to save invalid config: %w", err)
	}
	if err := Save(m.path, draft); err != nil {
		return nil, err
	}
	m.Update(draft)
	return draft, nil
}

// reload reads the file and swaps the snapshot when valid. The audit event is
// emitted only for real reloads: a failed read/parse keeps the last good
// snapshot and reports a stable reason without echoing file content.
func (m *Manager) reload() {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	raw, err := os.ReadFile(m.path)
	if err != nil {
		m.logReloadFailed(reloadFailureRead)
		return
	}
	cfg, err := Parse(raw)
	if err != nil {
		m.logReloadFailed(reloadFailureInvalid)
		return
	}
	old := m.Current()
	if cfgEquals(old, cfg) {
		m.logWatcherReload(old, cfg, false)
		return
	}
	m.Update(cfg)
	m.logWatcherReload(old, cfg, true)
}

func cfgEquals(a, b *Config) bool {
	ab, err1 := yamlMarshal(a)
	bb, err2 := yamlMarshal(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return string(ab) == string(bb)
}
