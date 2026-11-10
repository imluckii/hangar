package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentEditsKeepEveryChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	const writers = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := m.Edit(func(c *Config) { c.Routing.Failover.MaxAttempts++ }); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	want := Default().Routing.Failover.MaxAttempts + writers
	if got := m.Current().Routing.Failover.MaxAttempts; got != want {
		t.Fatalf("memory attempts = %d, want %d", got, want)
	}
	disk, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Routing.Failover.MaxAttempts != want {
		t.Fatalf("disk lost edits: %d", disk.Routing.Failover.MaxAttempts)
	}
}

func TestMissingReloadKeepsCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c := Default()
	c.Admin.PasswordHash = "existing-admin-hash"
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.reload()
	if m.Current().Admin.PasswordHash != c.Admin.PasswordHash {
		t.Fatal("missing file reopened first-run mode")
	}
}

func TestParseRejectsTrailingDocuments(t *testing.T) {
	for _, raw := range []string{"{}\n---\nadmin: {}", "{}\n---\n[broken"} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("accepted trailing YAML: %s", raw)
		}
	}
}
