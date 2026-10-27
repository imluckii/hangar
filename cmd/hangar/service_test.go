package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderUnit(t *testing.T) {
	unit := renderUnit("/usr/local/bin/hangar", "/etc/hangar/config.yaml", "/root")
	for _, want := range []string{
		"[Unit]",
		"[Service]",
		"[Install]",
		"ExecStart=/usr/local/bin/hangar serve --config /etc/hangar/config.yaml",
		"WorkingDirectory=/etc/hangar",
		"Environment=HOME=/root",
		"Restart=on-failure",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want+"\n") {
			t.Errorf("unit missing %q;\nunit:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "User=") {
		t.Error("unit must be user-agnostic (no User= line)")
	}
}

func TestRenderUnitQuotesAndEscapes(t *testing.T) {
	unit := renderUnit("/opt/my tools/hangar", "/opt/my hangar/config.yaml", "/root")
	if !strings.Contains(unit, `ExecStart="/opt/my tools/hangar" serve --config "/opt/my hangar/config.yaml"`) {
		t.Errorf("ExecStart paths with spaces must be quoted; unit:\n%s", unit)
	}
	if !strings.Contains(unit, `WorkingDirectory=/opt/my\ hangar`) {
		t.Errorf("WorkingDirectory must escape spaces; unit:\n%s", unit)
	}
}

func TestServiceInstallRefusesExistingUnit(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(dir, "hangar-refuse.service")
	if err := os.WriteFile(unitPath, []byte("# existing unit"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeUnit(unitPath, "/usr/local/bin/hangar", filepath.Join(dir, "config.yaml"), "/root", false)
	if err == nil {
		t.Fatal("expected refusal when the unit already exists")
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("refusal should mention --force, got: %v", err)
	}
	// The stale content must survive a refusal.
	got, _ := os.ReadFile(unitPath)
	if string(got) != "# existing unit" {
		t.Errorf("refusal must not touch the existing unit, got %q", got)
	}
}

func TestWriteUnitForceOverwrites(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(dir, "hangar-force.service")
	if err := os.WriteFile(unitPath, []byte("# stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeUnit(unitPath, "/usr/local/bin/hangar", filepath.Join(dir, "config.yaml"), "/root", true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "ExecStart=/usr/local/bin/hangar") {
		t.Errorf("--force must overwrite the unit, got:\n%s", got)
	}
}

func TestUnitName(t *testing.T) {
	if got := unitName("/etc/systemd/system/hangar.service"); got != "hangar.service" {
		t.Errorf("unitName = %q, want hangar.service", got)
	}
}

func TestBindHostPort(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8080": "localhost:8080",
		"[::1]:9000":     "localhost:9000",
		":8080":          "localhost:8080",
		"192.168.1.4:80": "192.168.1.4:80",
		"garbage":        "garbage",
	}
	for in, want := range cases {
		if got := bindHostPort(in); got != want {
			t.Errorf("bindHostPort(%q) = %q, want %q", in, got, want)
		}
	}
}
