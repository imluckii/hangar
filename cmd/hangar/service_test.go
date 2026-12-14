package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

func testUnitSpec() unitSpec {
	return unitSpec{
		Unit:           "hangar.service",
		Bin:            "/usr/local/bin/hangar",
		ConfigPath:     "/var/lib/hangar/config.yaml",
		User:           serviceUser,
		Group:          serviceGroup,
		Home:           "/var/lib/hangar",
		WorkDir:        "/var/lib/hangar",
		ReadWritePaths: []string{"/var/lib/hangar", "/srv/hangar-data"},
	}
}

func TestRenderUnitRunsUnprivileged(t *testing.T) {
	unit := renderUnit(testUnitSpec())
	for _, want := range []string{
		"[Unit]",
		"[Service]",
		"[Install]",
		"User=hangar\n",
		"Group=hangar\n",
		"ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml",
		"WorkingDirectory=/var/lib/hangar",
		"Environment=HOME=/var/lib/hangar",
		"Restart=on-failure",
		"UMask=0077",
		"NoNewPrivileges=yes",
		"PrivateTmp=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"CapabilityBoundingSet=\n",
		"AmbientCapabilities=\n",
		"ReadWritePaths=/var/lib/hangar /srv/hangar-data",
		// the panel's Update button writes its flag there (update_helper.go)
		"RuntimeDirectory=hangar\n",
		"RuntimeDirectoryPreserve=yes\n",
		"Environment=HANGAR_UNIT=hangar.service\n",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q;\nunit:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "User=root") {
		t.Error("unit must never run as root")
	}
}

func TestRenderUnitQuotesAndEscapes(t *testing.T) {
	spec := testUnitSpec()
	spec.Bin = "/opt/my tools/hangar"
	spec.ConfigPath = "/opt/my hangar/config.yaml"
	spec.Home = "/opt/my hangar"
	spec.WorkDir = "/opt/my hangar"
	spec.ReadWritePaths = []string{"/opt/my hangar"}
	unit := renderUnit(spec)
	if !strings.Contains(unit, `ExecStart="/opt/my tools/hangar" serve --config "/opt/my hangar/config.yaml"`) {
		t.Errorf("ExecStart paths with spaces must be quoted; unit:\n%s", unit)
	}
	if !strings.Contains(unit, `WorkingDirectory=/opt/my\ hangar`) {
		t.Errorf("WorkingDirectory must escape spaces; unit:\n%s", unit)
	}
	if !strings.Contains(unit, `ReadWritePaths=/opt/my\ hangar`) {
		t.Errorf("ReadWritePaths must escape spaces; unit:\n%s", unit)
	}
}

func TestWriteUnitPreservesExistingWithoutForce(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(dir, "hangar-refuse.service")
	if err := os.WriteFile(unitPath, []byte("# existing unit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeUnit(unitPath, testUnitSpec(), false); err != nil {
		t.Fatalf("a rerun without --force must succeed: %v", err)
	}
	got, _ := os.ReadFile(unitPath)
	if string(got) != "# existing unit" {
		t.Errorf("existing unit must be untouched, got %q", got)
	}
}

func TestWriteUnitForceBacksUpAndReplaces(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(dir, "hangar-force.service")
	if err := os.WriteFile(unitPath, []byte("# stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeUnit(unitPath, testUnitSpec(), true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "ExecStart=/usr/local/bin/hangar") {
		t.Errorf("--force must overwrite the unit, got:\n%s", got)
	}
	entries, _ := os.ReadDir(dir)
	var backups []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "hangar-force.service.bak-") {
			backups = append(backups, filepath.Join(dir, e.Name()))
		}
	}
	if len(backups) != 1 {
		t.Fatalf("want exactly one unit backup, got %v", backups)
	}
	bak, _ := os.ReadFile(backups[0])
	if string(bak) != "# stale" {
		t.Errorf("backup content = %q", bak)
	}
}

func TestValidateServicePathsRejectsHomeAndOpenDirs(t *testing.T) {
	if err := validateServicePaths("/root/hangar/config.yaml"); err == nil {
		t.Error("a config under /root must be rejected (ProtectHome=yes)")
	}
	if err := validateServicePaths("/home/lucky/hangar/config.yaml"); err == nil {
		t.Error("a config under /home must be rejected")
	}
	base, err := os.MkdirTemp("/var/tmp", "hangar-service-test-")
	if err != nil {
		t.Skipf("no /var/tmp for a path outside home directories: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := validateServicePaths(filepath.Join(open, "config.yaml")); err == nil {
		t.Error("a group/world-writable state dir must be rejected")
	}
	// t.TempDir() follows TMPDIR, which can sit under /root on a build box;
	// the accepted path has to live outside home roots to prove the rule.
	private := filepath.Join(base, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := validateServicePaths(filepath.Join(private, "config.yaml")); err != nil {
		t.Errorf("a private system path must be accepted: %v", err)
	}
}

func TestServiceBind(t *testing.T) {
	t.Setenv("HANGAR_PORT", "")
	t.Setenv("HANGAR_BIND", "")
	if got := serviceBind(); got != "127.0.0.1:8080" {
		t.Errorf("default serviceBind = %q", got)
	}
	t.Setenv("HANGAR_PORT", "18099")
	if got := serviceBind(); got != "127.0.0.1:18099" {
		t.Errorf("port override = %q", got)
	}
	t.Setenv("HANGAR_PORT", "127.0.0.1:19000")
	if got := serviceBind(); got != "127.0.0.1:19000" {
		t.Errorf("host:port override = %q", got)
	}
	t.Setenv("HANGAR_PORT", "8080")
	t.Setenv("HANGAR_BIND", "127.0.0.1:19100")
	if got := serviceBind(); got != "127.0.0.1:19100" {
		t.Errorf("bind override = %q", got)
	}
}

func TestWritablePathsResolveDataDir(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = "data"
	got := writablePaths("/var/lib/hangar", cfg)
	if len(got) != 1 || got[0] != "/var/lib/hangar" {
		t.Errorf("relative data_dir inside the state dir should not add a path: %v", got)
	}
	cfg.DataDir = "/srv/hangar-data"
	got = writablePaths("/var/lib/hangar", cfg)
	if len(got) != 2 || got[1] != "/srv/hangar-data" {
		t.Errorf("absolute data_dir must be writable: %v", got)
	}
	cfg.DataDir = "../outside"
	got = writablePaths("/var/lib/hangar", cfg)
	if len(got) != 2 || got[1] != "/var/lib/outside" {
		t.Errorf("data_dir outside the state dir must be added: %v", got)
	}
}

func TestCheckExistingConfigReadability(t *testing.T) {
	dir := t.TempDir()
	uid, gid := os.Geteuid(), os.Getegid()

	ok := filepath.Join(dir, "ok.yaml")
	if err := os.WriteFile(ok, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkExistingConfig(ok, uid, gid); err != nil {
		t.Errorf("0600 owned by the service user must pass: %v", err)
	}

	world := filepath.Join(dir, "world.yaml")
	if err := os.WriteFile(world, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkExistingConfig(world, uid, gid); err != nil {
		t.Errorf("a world-readable config is readable (with a warning): %v", err)
	}

	sealed := filepath.Join(dir, "sealed.yaml")
	if err := os.WriteFile(sealed, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sealed, 0o000); err != nil {
		t.Fatal(err)
	}
	err := checkExistingConfig(sealed, uid+1, gid+1)
	if err == nil {
		t.Fatal("a config owned by someone else with mode 0000 must fail")
	}
	if !strings.Contains(err.Error(), "chown "+serviceUser+":"+serviceGroup) {
		t.Errorf("error must give the exact chown command: %v", err)
	}
}

func TestUnitSpecFor(t *testing.T) {
	spec := unitSpecFor("hangar.service", "/usr/local/bin/hangar", "/srv/hangar/config.yaml", []string{"/srv/hangar"})
	if spec.Unit != "hangar.service" || spec.User != "hangar" || spec.Group != "hangar" {
		t.Errorf("spec user/group = %s:%s", spec.User, spec.Group)
	}
	if spec.Home != "/srv/hangar" || spec.WorkDir != "/srv/hangar" {
		t.Errorf("spec home/workdir = %s/%s", spec.Home, spec.WorkDir)
	}
}

func TestRenderUnitPassesSystemdAnalyze(t *testing.T) {
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		t.Skip("systemd-analyze not installed")
	}
	dir := t.TempDir()
	spec := unitSpec{
		Bin:            "/bin/true", // exists; the unit text is what is verified
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		User:           serviceUser,
		Group:          serviceGroup,
		Home:           dir,
		WorkDir:        dir,
		ReadWritePaths: []string{dir},
	}
	unitPath := filepath.Join(dir, "hangar.service")
	if err := os.WriteFile(unitPath, []byte(renderUnit(spec)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("systemd-analyze", "verify", unitPath).CombinedOutput()
	if err != nil {
		t.Fatalf("systemd-analyze verify failed: %v\n%s", err, out)
	}
}

func TestUnitName(t *testing.T) {
	if got := unitName("/etc/systemd/system/hangar.service"); got != "hangar.service" {
		t.Errorf("unitName = %q, want hangar.service", got)
	}
}

func TestBindHostPort(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8080":  "localhost:8080",
		"[::1]:9000":      "localhost:9000",
		":8080":           "localhost:8080",
		"192.168.1.4:80":  "192.168.1.4:80",
		"[2001:db8::1]:8": "[2001:db8::1]:8",
		"garbage":         "garbage",
	}
	for in, want := range cases {
		if got := bindHostPort(in); got != want {
			t.Errorf("bindHostPort(%q) = %q, want %q", in, got, want)
		}
	}
}
