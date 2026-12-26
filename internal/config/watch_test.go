package config

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type captureHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func newCaptureHandler() *captureHandler { return &captureHandler{} }

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	rec := capturedRecord{level: r.Level, msg: r.Message, attrs: make(map[string]any)}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) snapshot() []capturedRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]capturedRecord(nil), h.records...)
}

func waitForRecord(t *testing.T, h *captureHandler, msg string, match func(capturedRecord) bool) capturedRecord {
	t.Helper()
	return waitForNewRecord(t, h, 0, msg, match)
}

func waitForNewRecord(t *testing.T, h *captureHandler, start int, msg string, match func(capturedRecord) bool) capturedRecord {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		records := h.snapshot()
		for i := start; i < len(records); i++ {
			rec := records[i]
			if rec.msg == msg && (match == nil || match(rec)) {
				return rec
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; records: %+v", msg, h.snapshot())
	return capturedRecord{}
}

func attrStrings(rec capturedRecord, key string) []string {
	value, ok := rec.attrs[key]
	if !ok {
		return nil
	}
	got, _ := value.([]string)
	return got
}

func startWatch(t *testing.T, path string, handler *captureHandler) *Manager {
	t.Helper()
	mgr, err := NewManager(path, slog.New(handler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := contextWithCancel(t)
	done := make(chan error, 1)
	go func() { done <- mgr.Watch(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("watch: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("watcher did not stop")
		}
	})
	// The watcher does one catch-up reload after registering. Wait for it so
	// the next observed record belongs to the edit under test.
	waitForRecord(t, handler, eventConfigReload, nil)
	return mgr
}

func TestWatcherEmitsConfigReloadAudit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	base.Accounts = []Account{{ID: "main", Provider: "codex", AuthFile: "data/main.json"}}
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	startWatch(t, path, handler)

	next := base.Clone()
	next.LogLevel = "debug"
	next.Accounts = append(next.Accounts, Account{ID: "second", Provider: "claude", AuthFile: "data/second.json"})
	next.CustomProviders = map[string]CustomProvider{
		"alpha": {BaseURL: "https://alpha.example.com/v1"},
	}
	if err := Save(path, next); err != nil {
		t.Fatal(err)
	}

	rec := waitForRecord(t, handler, eventConfigReload, func(rec capturedRecord) bool {
		return hasString(attrStrings(rec, "changed_sections"), "custom_providers")
	})
	// This edit adds a custom provider, which is restart-only, so the watcher
	// escalates the same event to WARN. log_level is not a restart reason any
	// more: the watcher applies it live.
	if rec.level != slog.LevelWarn {
		t.Errorf("level = %v, want WARN", rec.level)
	}
	if got := attrStrings(rec, "changed_sections"); !hasString(got, "accounts") || !hasString(got, "log_level") {
		t.Errorf("changed_sections = %v", got)
	}
	if got := attrStrings(rec, "added_ids"); !hasString(got, "account:second") {
		t.Errorf("added_ids = %v", got)
	}
	if got := attrStrings(rec, "removed_ids"); len(got) != 0 {
		t.Errorf("removed_ids = %v", got)
	}
	restart := attrStrings(rec, "restart_required")
	if !hasString(restart, "providers") {
		t.Errorf("restart_required = %v, want providers", restart)
	}
	if hasString(restart, "log_level") {
		t.Errorf("restart_required = %v, must not name the hot-applied log level", restart)
	}
}

// TestWatcherHotReloadIsInfo: an edit the running process can adopt names
// the changed sections at INFO and carries no restart reasons.
func TestWatcherHotReloadIsInfo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	startWatch(t, path, handler)

	next := base.Clone()
	next.Routing.Strategy = StrategyRoundRobin
	if err := Save(path, next); err != nil {
		t.Fatal(err)
	}
	rec := waitForRecord(t, handler, eventConfigReload, func(rec capturedRecord) bool {
		return hasString(attrStrings(rec, "changed_sections"), "routing")
	})
	if rec.level != slog.LevelInfo {
		t.Errorf("level = %v, want INFO", rec.level)
	}
	if got := attrStrings(rec, "restart_required"); len(got) != 0 {
		t.Errorf("restart_required = %v, want none", got)
	}
}

// TestWatcherLogLevelIsHotAndInfo: a log_level-only edit is a hot reload at
// INFO, names no restart reason, and reaches the registered level control.
func TestWatcherLogLevelIsHotAndInfo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	base.LogLevel = "info"
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	mgr := startWatch(t, path, handler)
	lv := new(slog.LevelVar)
	mgr.SetLevelVar(lv)

	next := base.Clone()
	next.LogLevel = "debug"
	if err := Save(path, next); err != nil {
		t.Fatal(err)
	}
	rec := waitForRecord(t, handler, eventConfigReload, func(rec capturedRecord) bool {
		return hasString(attrStrings(rec, "changed_sections"), "log_level")
	})
	if rec.level != slog.LevelInfo {
		t.Errorf("level = %v, want INFO", rec.level)
	}
	if got := attrStrings(rec, "restart_required"); len(got) != 0 {
		t.Errorf("restart_required = %v, want none", got)
	}
	if lv.Level() != slog.LevelDebug {
		t.Errorf("live level = %v, want DEBUG", lv.Level())
	}
}

// TestWatcherAppliesLogLevelLive: a registered level control follows a
// log_level edit without a restart.
func TestWatcherAppliesLogLevelLive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	base.LogLevel = "info"
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(path, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	lv := new(slog.LevelVar)
	mgr.SetLevelVar(lv)
	if lv.Level() != slog.LevelInfo {
		t.Fatalf("SetLevelVar applied %v, want INFO", lv.Level())
	}
	next := base.Clone()
	next.LogLevel = "debug"
	if err := Save(path, next); err != nil {
		t.Fatal(err)
	}
	mgr.reload()
	if lv.Level() != slog.LevelDebug {
		t.Errorf("level after reload = %v, want DEBUG", lv.Level())
	}
}

// A file that differs only in api_keys[].last_used lines is the same config:
// the stamp is the key store's runtime state, so the watcher logs the reload
// at DEBUG with nothing changed and keeps the live snapshot as it is.
func TestWatcherIgnoresLastUsedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	base.APIKeys = []APIKey{{Name: "fleet", KeyHash: hashHex("raw-fleet")}}
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	mgr := startWatch(t, path, handler)
	baseline := len(handler.snapshot())
	live := mgr.Current()

	// Hand-edit the file the way an older engine left it: a last_used line
	// under the key, nothing else touched.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if strings.Contains(line, "key_hash:") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
			lines = append(lines[:i+1], append([]string{indent + "last_used: 2026-10-27T09:30:00Z"}, lines[i+1:]...)...)
			break
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := waitForNewRecord(t, handler, baseline, eventConfigReload, nil)
	if rec.level != slog.LevelDebug {
		t.Errorf("level = %v, want DEBUG", rec.level)
	}
	for _, key := range []string{"changed_sections", "added_ids", "removed_ids"} {
		if got := attrStrings(rec, key); len(got) != 0 {
			t.Errorf("%s = %v, want none: a last_used line read as a config change", key, got)
		}
	}
	if mgr.Current() != live {
		t.Error("an unchanged config swapped the live snapshot")
	}
}

// A mutation that changes nothing is not an edit: the file keeps its inode
// and mtime, the backup keeps its bytes, and subscribers hear nothing. The
// admin handlers look an id up inside the closure, so this is what makes a
// request that matched nothing leave config.yaml and config.yaml.bak alone.
func TestEditNoOpLeavesFileBackupAndSubscribersUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	first := Default()
	first.APIKeys = []APIKey{{Name: "fleet", KeyHash: hashHex("raw-fleet")}}
	if err := Save(path, first); err != nil {
		t.Fatal(err)
	}
	second := first.Clone()
	second.Routing.Strategy = StrategyRoundRobin
	if err := Save(path, second); err != nil {
		t.Fatal(err)
	}
	// The backup now holds the edit before this one (fill-first).
	mgr, err := NewManager(path, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	var notified atomic.Int32
	unsub := mgr.Subscribe(func(*Config) { notified.Add(1) })
	defer unsub()

	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	bakStat, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	bakBefore, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	fileBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// The empty closure, and one that writes back the live values (plus a
	// last_used stamp, which is not config state and cannot be a change).
	live := mgr.Current()
	got, err := mgr.Edit(func(c *Config) {})
	if err != nil {
		t.Fatalf("empty edit: %v", err)
	}
	if got != live {
		t.Error("an empty edit returned a new snapshot")
	}
	got, err = mgr.Edit(func(c *Config) {
		c.Routing.Strategy = live.Routing.Strategy
		c.LogLevel = live.LogLevel
		c.APIKeys[0].RPM = live.APIKeys[0].RPM
		c.APIKeys[0].LastUsed = time.Now()
		c.Routing.AccountOrder = append([]string(nil), live.Routing.AccountOrder...)
	})
	if err != nil {
		t.Fatalf("same-values edit: %v", err)
	}
	if got != live {
		t.Error("a same-values edit returned a new snapshot")
	}

	stat2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// os.SameFile compares inode and device: a temp-and-rename rewrite would
	// be a different file.
	if !os.SameFile(stat, stat2) || stat.ModTime() != stat2.ModTime() {
		t.Errorf("a no-op edit rewrote config.yaml: mtime %v -> %v (same inode: %v)",
			stat.ModTime(), stat2.ModTime(), os.SameFile(stat, stat2))
	}
	bakStat2, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(bakStat, bakStat2) || bakStat.ModTime() != bakStat2.ModTime() {
		t.Error("a no-op edit rewrote config.yaml.bak")
	}
	if bakAfter, _ := os.ReadFile(path + ".bak"); string(bakAfter) != string(bakBefore) {
		t.Errorf("config.yaml.bak changed:\n--- before ---\n%s\n--- after ---\n%s", bakBefore, bakAfter)
	}
	if fileAfter, _ := os.ReadFile(path); string(fileAfter) != string(fileBefore) {
		t.Error("config.yaml bytes changed")
	}
	if n := notified.Load(); n != 0 {
		t.Errorf("a no-op edit notified %d subscribers", n)
	}

	// A real edit still writes, backs up the previous file and notifies.
	if _, err := mgr.Edit(func(c *Config) { c.LogLevel = "debug" }); err != nil {
		t.Fatal(err)
	}
	if n := notified.Load(); n != 1 {
		t.Errorf("a real edit notified %d subscribers, want 1", n)
	}
	if bakAfter, _ := os.ReadFile(path + ".bak"); string(bakAfter) != string(fileBefore) {
		t.Error("a real edit did not back up the previous config.yaml")
	}
}

func TestWatcherEmitsConfigReloadFailedReason(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	startWatch(t, path, handler)

	if err := os.WriteFile(path, []byte("routing:\n  strategy: nonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := waitForRecord(t, handler, eventConfigReloadFailed, func(rec capturedRecord) bool {
		reason, _ := rec.attrs["reason"].(string)
		return reason == reloadFailureInvalid
	})
	if rec.level != slog.LevelWarn {
		t.Errorf("level = %v, want WARN", rec.level)
	}
	if _, leaked := rec.attrs["error"]; leaked {
		t.Errorf("failure event leaked parse text: %+v", rec.attrs)
	}
}

func TestWatcherEmitsReadFailureReason(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	startWatch(t, path, handler)

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	rec := waitForRecord(t, handler, eventConfigReloadFailed, nil)
	reason, _ := rec.attrs["reason"].(string)
	if reason != reloadFailureRead {
		t.Errorf("reason = %q, want %q", reason, reloadFailureRead)
	}
	if rec.level != slog.LevelWarn {
		t.Errorf("level = %v, want WARN", rec.level)
	}
}

func TestEditCheckedConflictDoesNotSaveOrNotify(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(path, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	notified := make(chan *Config, 1)
	unsub := mgr.Subscribe(func(c *Config) { notified <- c })
	defer unsub()

	conflict := errors.New("stale revision")
	_, err = mgr.EditChecked(func(c *Config) error {
		c.Routing.Strategy = StrategyRoundRobin
		return conflict
	})
	if !errors.Is(err, conflict) {
		t.Fatalf("EditChecked error = %v, want the conflict", err)
	}
	if mgr.Current().Routing.Strategy != StrategyFillFirst {
		t.Errorf("conflict mutated the live snapshot: %q", mgr.Current().Routing.Strategy)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Routing.Strategy != StrategyFillFirst {
		t.Errorf("conflict wrote the file: %q", disk.Routing.Strategy)
	}
	select {
	case <-notified:
		t.Error("conflict notified subscribers")
	case <-time.After(100 * time.Millisecond):
	}

	if _, err := mgr.EditChecked(func(c *Config) error {
		c.Routing.Strategy = StrategyRoundRobin
		return nil
	}); err != nil {
		t.Fatalf("EditChecked success: %v", err)
	}
	select {
	case got := <-notified:
		if got.Routing.Strategy != StrategyRoundRobin {
			t.Errorf("subscriber got %q", got.Routing.Strategy)
		}
	case <-time.After(time.Second):
		t.Fatal("successful edit did not notify subscribers")
	}
}

func TestRestartReasonsCustomProviderChange(t *testing.T) {
	before := mustParse(t, "{}")
	after := before.Clone()
	after.LogLevel = "debug"
	after.CustomProviders = map[string]CustomProvider{
		"alpha": {BaseURL: "https://alpha.example.com/v1"},
	}
	reasons := RestartReasons(before, after)
	if !hasString(reasons, "providers") {
		t.Errorf("RestartReasons = %v, missing %q", reasons, "providers")
	}
	// The log level is hot-applied through the registered level control, so
	// it is never a restart reason.
	if hasString(reasons, "log_level") {
		t.Errorf("RestartReasons = %v, log_level must not need a restart", reasons)
	}
	if _, ok := NormalizeLogLevel("trace"); ok {
		t.Errorf("NormalizeLogLevel accepted trace")
	}
	if level, ok := NormalizeLogLevel(""); !ok || level != "info" {
		t.Errorf("NormalizeLogLevel(\"\") = %q,%v", level, ok)
	}
}
