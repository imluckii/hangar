package config

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchCatchesEditBeforeRegistration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(path, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	changed := Default()
	changed.Routing.Strategy = StrategyRoundRobin
	if err := Save(path, changed); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan *Config, 1)
	mgr.Subscribe(func(c *Config) { loaded <- c })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Watch(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	select {
	case got := <-loaded:
		if got.Routing.Strategy != StrategyRoundRobin {
			t.Fatalf("strategy = %s; want round-robin", got.Routing.Strategy)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watcher missed the edit before registration")
	}
}
