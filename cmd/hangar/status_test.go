package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatusHealthURLExplicitConfig(t *testing.T) {
	t.Setenv("HANGAR_HEALTH_URL", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := writeTestConfig(t, cfgPath, `server:
  bind: "127.0.0.1:18099"
`); err != nil {
		t.Fatal(err)
	}
	got, err := statusHealthURL(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:18099/health" {
		t.Errorf("statusHealthURL = %q", got)
	}
}

func TestStatusHealthURLLoopbackLockAndIPv6(t *testing.T) {
	t.Setenv("HANGAR_HEALTH_URL", "")
	dir := t.TempDir()

	// No admin password: an explicit :port still resolves to loopback.
	cfgPath := filepath.Join(dir, "wild.yaml")
	if err := writeTestConfig(t, cfgPath, `server:
  bind: ":19000"
`); err != nil {
		t.Fatal(err)
	}
	got, err := statusHealthURL(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:19000/health" {
		t.Errorf("first-run lock: statusHealthURL = %q", got)
	}

	cfgPath = filepath.Join(dir, "v6.yaml")
	if err := writeTestConfig(t, cfgPath, `server:
  bind: "[::1]:19001"
`); err != nil {
		t.Fatal(err)
	}
	got, err = statusHealthURL(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://[::1]:19001/health" {
		t.Errorf("IPv6 statusHealthURL = %q", got)
	}
}

func TestStatusHealthURLExplicitMissingIsAnError(t *testing.T) {
	t.Setenv("HANGAR_HEALTH_URL", "")
	if _, err := statusHealthURL(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("an explicit unreadable config must fail, not silently use defaults")
	}
}

func TestStatusHealthURLUnreadableConfigIsAnError(t *testing.T) {
	t.Setenv("HANGAR_HEALTH_URL", "")
	cfgPath := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(cfgPath, []byte("server: [not yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := statusHealthURL(cfgPath); err == nil {
		t.Fatal("an unreadable config must fail")
	}
}

func TestStatusHealthURLEnvOverride(t *testing.T) {
	t.Setenv("HANGAR_HEALTH_URL", "http://example.test:1234/health")
	got, err := statusHealthURL(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://example.test:1234/health" {
		t.Errorf("HANGAR_HEALTH_URL override = %q", got)
	}
}

func writeTestConfig(t *testing.T, path, body string) error {
	t.Helper()
	return os.WriteFile(path, []byte(body), 0o600)
}
