package config

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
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

func TestWatcherMetadataOnlyReloadIsDebug(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := Default()
	base.APIKeys = []APIKey{{Name: "fleet", KeyHash: hashHex("raw-fleet")}}
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler()
	startWatch(t, path, handler)
	baseline := len(handler.snapshot())

	next := base.Clone()
	next.APIKeys[0].LastUsed = time.Now().UTC()
	if err := Save(path, next); err != nil {
		t.Fatal(err)
	}

	rec := waitForNewRecord(t, handler, baseline, eventConfigReload, func(rec capturedRecord) bool {
		return rec.level == slog.LevelDebug &&
			len(attrStrings(rec, "changed_sections")) == 0 &&
			len(attrStrings(rec, "added_ids")) == 0 &&
			len(attrStrings(rec, "removed_ids")) == 0
	})
	if rec.level != slog.LevelDebug {
		t.Errorf("level = %v, want DEBUG", rec.level)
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
