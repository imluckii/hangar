package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsNewerTag(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.0.0", "v0.9.9", true},
		{"v0.9.9", "v1.0.0", false},
		{"v1.10.0", "v1.9.2", true}, // numeric, not lexicographic
		{"v1.2.3", "v1.2.3", false},
		{"v2.0", "v1.9.9", true},          // two-component tags
		{"v1.2", "v1.2.1", false},         // missing components are zero
		{"v1.2.3", "dev", true},           // dev build updates to any release
		{"v1.2.3", "v0.3.1-4-gabc", true}, // git-describe builds update once
		{"", "v1.0.0", false},             // nothing beats something
	}
	for _, c := range cases {
		if got := isNewerTag(c.latest, c.current); got != c.want {
			t.Errorf("isNewerTag(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestPickAssetAndAssetName(t *testing.T) {
	rel := &releaseInfo{TagName: "v1.2.3", Assets: []releaseAsset{
		{Name: "hangar_v1.2.3_linux_arm64", URL: "u-arm"},
		{Name: "hangar_v1.2.3_linux_amd64", URL: "u-amd"},
		{Name: "sha256sums", URL: "u-sums"},
	}}
	if got := assetName("v1.2.3", "linux", "amd64"); got != "hangar_v1.2.3_linux_amd64" {
		t.Errorf("assetName = %q", got)
	}
	a := pickAsset(rel, "linux", "amd64")
	if a == nil || a.URL != "u-amd" {
		t.Errorf("pickAsset amd64 = %+v, want u-amd", a)
	}
	if got := pickAsset(rel, "linux", "386"); got != nil {
		t.Errorf("pickAsset 386 = %+v, want nil", got)
	}
	if got := findSumAsset(rel); got == nil || got.URL != "u-sums" {
		t.Errorf("findSumAsset = %+v, want u-sums", got)
	}
	noSums := &releaseInfo{TagName: "v1", Assets: []releaseAsset{{Name: "hangar_v1_linux_amd64"}}}
	if got := findSumAsset(noSums); got != nil {
		t.Errorf("findSumAsset with no sums asset = %+v, want nil", got)
	}
}

func TestVerifySum(t *testing.T) {
	data := []byte("the new binary bytes")
	sum := sha256.Sum256(data)
	hexed := hex.EncodeToString(sum[:])
	sums := fmt.Sprintf("%s  hangar_v1_linux_amd64\n%s  hangar_v1_linux_arm64\n", hexed, strings.Repeat("0", 64))
	if !verifySum(data, []byte(sums), "hangar_v1_linux_amd64") {
		t.Error("matching entry must verify")
	}
	if verifySum([]byte("tampered"), []byte(sums), "hangar_v1_linux_amd64") {
		t.Error("tampered data must fail")
	}
	if verifySum(data, []byte(sums), "hangar_v1_linux_riscv64") {
		t.Error("missing entry must fail")
	}
	// one-space separator (hand-written sums files) still verifies
	if !verifySum(data, []byte(hexed+" hangar_v1_linux_amd64\n"), "hangar_v1_linux_amd64") {
		t.Error("single-space sums line must verify")
	}
}

func TestParseUnitConfigPath(t *testing.T) {
	unit := `# /etc/systemd/system/hangar.service
[Unit]
Description=Hangar

[Service]
ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml
WorkingDirectory=/var/lib/hangar

[Service]
ExecStart=/root/hangar/hangar serve --config=/opt/hangar/c.yaml
`
	// first ExecStart with --config wins
	if got := parseUnitConfigPath(unit); got != "/var/lib/hangar/config.yaml" {
		t.Errorf("parseUnitConfigPath = %q", got)
	}
	if got := parseUnitConfigPath("ExecStart=/usr/local/bin/hangar serve\n"); got != "" {
		t.Errorf("no --config should give empty, got %q", got)
	}
	if got := parseUnitConfigPath("ExecStart=/x serve --config=/y.yaml\n"); got != "/y.yaml" {
		t.Errorf("--config= form: %q", got)
	}
}

func TestConfigPathForUnit(t *testing.T) {
	cases := []struct {
		unit string
		want string
	}{
		{
			// install.sh style: explicit --config
			"ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml\n",
			"/var/lib/hangar/config.yaml",
		},
		{
			// hand-rolled unit without --config: WorkingDirectory/config.yaml
			"WorkingDirectory=/opt/hangar\nExecStart=/opt/hangar/hangar serve\n",
			"/opt/hangar/config.yaml",
		},
		{
			// nothing to go on: the install.sh default
			"ExecStart=/usr/local/bin/hangar serve\n",
			"/var/lib/hangar/config.yaml",
		},
	}
	for _, c := range cases {
		if got := configPathForUnit(c.unit); got != c.want {
			t.Errorf("configPathForUnit(%q) = %q, want %q", c.unit, got, c.want)
		}
	}
}

func TestHealthURLFromBind(t *testing.T) {
	cases := []struct {
		bind, want string
	}{
		{":8080", "http://127.0.0.1:8080/health"},          // install.sh default
		{"0.0.0.0:18099", "http://127.0.0.1:18099/health"}, // wildcard -> loopback
		{"127.0.0.1:8080", "http://127.0.0.1:8080/health"},
		{"localhost:9000", "http://localhost:9000/health"},
	}
	for _, c := range cases {
		if got := healthURLFromBind(c.bind); got != c.want {
			t.Errorf("healthURLFromBind(%q) = %q, want %q", c.bind, got, c.want)
		}
	}
}

func TestInstallAndBackupBinary(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "hangar")
	if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	bak, err := backupBinary(dst)
	if err != nil {
		t.Fatal(err)
	}
	if bak != dst+".hangar-prev" {
		t.Errorf("backup path = %q", bak)
	}
	if got, _ := os.ReadFile(bak); string(got) != "old" {
		t.Errorf("backup content = %q", got)
	}

	if err := installBinary(dst, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("after swap = %q, want new", got)
	}
	info, _ := os.Stat(dst)
	if info.Mode().Perm() != 0o755 {
		t.Errorf("perms = %v, want 0755", info.Mode().Perm())
	}
	// no temp litter left behind
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 { // binary + backup
		for _, e := range entries {
			t.Logf("left over: %s", e.Name())
		}
		t.Errorf("dir has %d entries, want 2 (binary + backup)", len(entries))
	}

	// restore path (what rollback does)
	old, err := os.ReadFile(bak)
	if err != nil {
		t.Fatal(err)
	}
	if err := installBinary(dst, old); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(dst)
	if string(got) != "old" {
		t.Errorf("after rollback = %q, want old", got)
	}
}

func TestUnitBaseName(t *testing.T) {
	cases := map[string]string{
		"hangar":                        "hangar.service",
		"hangar.service":                "hangar.service",
		"/etc/systemd/system/x.service": "x.service",
		"hangar-selftest":               "hangar-selftest.service",
	}
	for in, want := range cases {
		if got := unitBaseName(in); got != want {
			t.Errorf("unitBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseUnitExecStartBinary(t *testing.T) {
	cases := []struct {
		unit, want string
	}{
		{"ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml\n", "/usr/local/bin/hangar"},
		{`ExecStart="/opt/my hangar/hangar" serve` + "\n", "/opt/my hangar/hangar"},
		{"WorkingDirectory=/x\n", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseUnitExecStartBinary(c.unit); got != c.want {
			t.Errorf("parseUnitExecStartBinary(%q) = %q, want %q", c.unit, got, c.want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{90 * time.Second, "1m 30s"},
		{5 * time.Minute, "5m 0s"},
		{2*time.Hour + 10*time.Minute, "2h 10m"},
		{52*time.Hour + 30*time.Minute, "2d 4h"},
	}
	for _, c := range cases {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("formatDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
