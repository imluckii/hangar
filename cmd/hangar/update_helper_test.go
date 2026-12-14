package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/release"
)

const helperMainUnit = `# /etc/systemd/system/hangar.service
[Unit]
Description=Hangar - one endpoint for every AI subscription account

[Service]
ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml
WorkingDirectory=/var/lib/hangar
User=hangar
`

func TestPlanUpdateHelper(t *testing.T) {
	env := helperEnv{Repo: defaultRepo, API: defaultGHAPI}
	fresh := helperMainUnit + "RuntimeDirectory=hangar\nRuntimeDirectoryPreserve=yes\n"
	h, err := planUpdateHelper("hangar.service", fresh, "/etc/systemd/system/hangar.service", env)
	if err != nil {
		t.Fatal(err)
	}
	if h.Unit != "hangar.service" || h.Dir != "/etc/systemd/system" {
		t.Errorf("unit/dir = %q / %q", h.Unit, h.Dir)
	}
	if h.Bin != "/usr/local/bin/hangar" {
		t.Errorf("helper must run the binary the main unit runs, got %q", h.Bin)
	}
	if h.Status != "/var/lib/hangar/update-status.json" || h.Flag != "/run/hangar/update-request" {
		t.Errorf("status/flag = %q / %q", h.Status, h.Flag)
	}
	if h.Service() != "hangar-update.service" || h.Path() != "hangar-update.path" {
		t.Errorf("unit names = %q / %q", h.Service(), h.Path())
	}
	if h.DropIn != "" {
		t.Errorf("a unit that already has the runtime directory needs no drop-in, got %q", h.DropIn)
	}

	// an install made before the helper existed: no runtime directory
	old, err := planUpdateHelper("hangar.service", helperMainUnit, "", env)
	if err != nil {
		t.Fatal(err)
	}
	if old.Dir != defaultUnitDir {
		t.Errorf("without a FragmentPath the default unit dir is used, got %q", old.Dir)
	}
	want := filepath.Join(defaultUnitDir, "hangar.service.d", helperDropIn)
	if old.DropIn != want {
		t.Errorf("drop-in = %q, want %q", old.DropIn, want)
	}

	// a second instance keeps its own names, flag and status
	custom, err := planUpdateHelper("/etc/systemd/system/hangar-test.service",
		strings.ReplaceAll(helperMainUnit, "/var/lib/hangar", "/srv/hangar-test"),
		"/etc/systemd/system/hangar-test.service", env)
	if err != nil {
		t.Fatal(err)
	}
	if custom.Service() != "hangar-test-update.service" || custom.Path() != "hangar-test-update.path" ||
		custom.Flag != "/run/hangar-test/update-request" || custom.Status != "/srv/hangar-test/update-status.json" ||
		custom.Runtime != "hangar-test" {
		t.Errorf("second instance = %+v", custom)
	}

	for name, bad := range map[string]string{
		"no ExecStart": "[Service]\nUser=hangar\n",
		"relative bin": "ExecStart=hangar serve\n",
	} {
		if _, err := planUpdateHelper("hangar.service", bad, "", env); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := planUpdateHelper("hangar.service", helperMainUnit, "", helperEnv{Repo: "a b", API: defaultGHAPI}); err == nil {
		t.Error("a repository with a space cannot be pinned into a unit")
	}
}

func TestUnitHasRuntimeDirectory(t *testing.T) {
	cases := map[string]bool{
		"":                                  false,
		"RuntimeDirectory=hangar\n":         true,
		"RuntimeDirectory=foo hangar bar\n": true,
		" RuntimeDirectory=hangar\n":        true,
		"RuntimeDirectory=hangar-two\n":     false,
		"RuntimeDirectory=hangar\n-RuntimeDirectory=\n":                                                                  false,
		"# /etc/systemd/system/x.d/a.conf\n[Service]\nRuntimeDirectory=hangar\nEnvironment=HANGAR_UNIT=hangar.service\n": true,
	}
	for content, want := range cases {
		if got := unitHasRuntimeDirectory(content, "hangar"); got != want {
			t.Errorf("unitHasRuntimeDirectory(%q) = %v, want %v", content, got, want)
		}
	}
}

func TestUpdateHelperUnitsPassSystemdAnalyze(t *testing.T) {
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		t.Skip("systemd-analyze not installed")
	}
	dir := t.TempDir()
	unit := filepath.Join(dir, "hangar-selftest.service")
	main := strings.ReplaceAll(helperMainUnit, "/usr/local/bin/hangar", "/bin/true")
	if err := os.WriteFile(unit, []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := planUpdateHelper("hangar-selftest.service", main, unit, helperEnv{Repo: defaultRepo, API: defaultGHAPI})
	if err != nil {
		t.Fatal(err)
	}
	files := []string{
		filepath.Join(dir, h.Service()),
		filepath.Join(dir, h.Path()),
		h.DropIn,
	}
	texts := []string{h.ServiceUnit(), h.PathUnit(), h.DropInUnit()}
	for i, p := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(texts[i]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("systemd-analyze", "verify", unit, files[0], files[1]).CombinedOutput()
	if err != nil {
		t.Fatalf("systemd-analyze verify failed: %v\n%s\n--- service ---\n%s\n--- path ---\n%s", err, out, texts[0], texts[1])
	}
	service := h.ServiceUnit()
	for _, want := range []string{
		"Type=oneshot",
		"ExecStart=/bin/true update --requested --unit hangar-selftest.service --status /var/lib/hangar/update-status.json --flag /run/hangar-selftest/update-request",
		"Environment=HANGAR_REPO=imluckii/hangar\n",
		"Environment=HANGAR_API=https://api.github.com\n",
		"EnvironmentFile=-/etc/hangar/update.env\n",
		"ReadWritePaths=/bin /var/lib/hangar /run/hangar-selftest\n",
		"NoNewPrivileges=yes\n",
		"ProtectSystem=strict\n",
		"ProtectHome=yes\n",
		"PrivateTmp=yes\n",
	} {
		if !strings.Contains(service, want) {
			t.Errorf("helper service lacks %q:\n%s", want, service)
		}
	}
	if strings.Contains(service, "User=") {
		t.Error("the helper is root by necessity and must say so by omission, never User=hangar")
	}
	path := h.PathUnit()
	for _, want := range []string{"PathExists=/run/hangar-selftest/update-request", "Unit=hangar-selftest-update.service", "WantedBy=multi-user.target"} {
		if !strings.Contains(path, want) {
			t.Errorf("helper path unit lacks %q:\n%s", want, path)
		}
	}
}

func TestApplyIsIdempotentAndBacksUpForeignFiles(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "hangar-selftest.service")
	main := strings.ReplaceAll(helperMainUnit, "/usr/local/bin/hangar", "/bin/true")
	h, err := planUpdateHelper("hangar-selftest.service", main, unit, helperEnv{Repo: defaultRepo, API: defaultGHAPI})
	if err != nil {
		t.Fatal(err)
	}
	if h.DropIn == "" {
		t.Fatal("the old unit needs the drop-in")
	}
	var calls []string
	run := func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	// a foreign unit already sits where ours goes, and a stale flag behind it
	foreign := filepath.Join(dir, h.Path())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, []byte("# someone else's watcher\n[Path]\nPathExists=/tmp/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// the flag is not written here: /run/<base> is root's on a real box, and
	// apply only removes what may be at that path.

	var out strings.Builder
	if err := h.apply(&out, run); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "written") || !strings.Contains(got, "installed and watching /run/hangar-selftest/update-request") {
		t.Errorf("first apply should say what it wrote:\n%s", got)
	}
	entries, _ := os.ReadDir(dir)
	backups := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), filepath.Base(foreign)+".bak-") {
			backups++
			data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if !strings.HasPrefix(string(data), "# someone else's") {
				t.Errorf("backup holds %q", data)
			}
		}
	}
	if backups != 1 {
		t.Errorf("a foreign unit file must be backed up once, found %d", backups)
	}
	if data, _ := os.ReadFile(foreign); !strings.Contains(string(data), helperHeader) {
		t.Errorf("our unit was not installed over the foreign one: %q", data)
	}
	if data, err := os.ReadFile(h.DropIn); err != nil || !strings.Contains(string(data), "RuntimeDirectory=hangar-selftest") {
		t.Errorf("drop-in = %q, %v", data, err)
	}
	wantCalls := []string{"daemon-reload", "enable " + h.Path(), "restart " + h.Path()}
	if strings.Join(calls, "|") != strings.Join(wantCalls, "|") {
		t.Errorf("systemctl calls = %v, want %v", calls, wantCalls)
	}

	// again: nothing is rewritten, the calls are the same (the reload is
	// what makes an edited unit file count), and the foreign backup is
	// neither repeated nor lost
	out.Reset()
	calls = nil
	if err := h.apply(&out, run); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "written") {
		t.Errorf("an unchanged helper must not be rewritten:\n%s", out.String())
	}
	if strings.Join(calls, "|") != strings.Join(wantCalls, "|") {
		t.Errorf("second apply systemctl calls = %v", calls)
	}
	entries, _ = os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".hangar-unit-") {
			t.Errorf("a temp file was left behind: %s", e.Name())
		}
	}

	// a failed systemctl step is the caller's error, not a silent success
	if err := h.apply(io.Discard, func(args ...string) error { return os.ErrPermission }); err == nil {
		t.Error("a failing systemctl must fail the apply")
	}

	// once the main unit carries the directory itself, our drop-in goes
	fresh := main + "RuntimeDirectory=hangar-selftest\n"
	h2, err := planUpdateHelper("hangar-selftest.service", fresh, unit, helperEnv{Repo: defaultRepo, API: defaultGHAPI})
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.apply(io.Discard, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.DropIn); !os.IsNotExist(err) {
		t.Errorf("a drop-in the main unit no longer needs must be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Dir(h.DropIn)); !os.IsNotExist(err) {
		t.Errorf("an empty drop-in directory must be removed, stat err = %v", err)
	}
}

func TestRemoveHelperFiles(t *testing.T) {
	dir := t.TempDir()
	unit := "hangar-selftest.service"
	foreign := filepath.Join(dir, unit+".d", "operator.conf")
	for p, text := range map[string]string{
		filepath.Join(dir, release.HelperPath(unit)):    helperHeader + "\n[Path]\n",
		filepath.Join(dir, release.HelperService(unit)): helperHeader + "\n[Service]\n",
		filepath.Join(dir, unit+".d", helperDropIn):     helperHeader + "\n[Service]\nRuntimeDirectory=x\n",
		foreign: " [Service]\nEnvironment=KEEP=1\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runtime := filepath.Join(t.TempDir(), "run-hangar-selftest")
	if err := os.MkdirAll(runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	var calls []string
	run := func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	removeHelperFiles(unit, dir, runtime, io.Discard, run)
	for _, p := range []string{filepath.Join(dir, release.HelperPath(unit)), filepath.Join(dir, release.HelperService(unit)), filepath.Join(dir, unit+".d", helperDropIn), runtime} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s should be gone (stat err %v)", p, err)
		}
	}
	if data, err := os.ReadFile(foreign); err != nil || !strings.Contains(string(data), "KEEP=1") {
		t.Errorf("an operator's own drop-in must stay: %q, %v", data, err)
	}
	if strings.Join(calls, "|") != "disable --now hangar-selftest-update.path|stop hangar-selftest-update.service" {
		t.Errorf("systemctl calls = %v", calls)
	}
	// nothing there: still quiet and fine
	removeHelperFiles(unit, dir, runtime, io.Discard, run)
}

func TestHelperPinsOnlyTheInstallersEnvironment(t *testing.T) {
	// The helper's repository and origin come from the environment of the
	// root that installs it. A flag or a config.yaml naming another origin
	// changes nothing here: planUpdateHelper never reads either.
	h, err := planUpdateHelper("hangar.service", helperMainUnit, "", helperEnv{Repo: "someone/fork", API: "https://gh.example"})
	if err != nil {
		t.Fatal(err)
	}
	service := h.ServiceUnit()
	if !strings.Contains(service, "Environment=HANGAR_REPO=someone/fork\n") || !strings.Contains(service, "Environment=HANGAR_API=https://gh.example\n") {
		t.Errorf("the helper unit must pin what it was installed with:\n%s", service)
	}
	if strings.Contains(service, "GITHUB_TOKEN=") {
		t.Error("a token is never written into a unit file; the optional EnvironmentFile is where one goes")
	}
}
