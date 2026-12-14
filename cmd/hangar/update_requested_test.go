package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/release"
)

// requestedFixture is one run of the helper, with every system it touches
// replaced: a GitHub fixture, a temp binary, a temp flag directory, a temp
// lock, and seams for systemd.
type requestedFixture struct {
	t         *testing.T
	f         *ghFixture
	srv       *httptest.Server
	dir       string
	target    string
	cfg       string
	status    string
	flag      string
	unit      string
	mu        sync.Mutex
	restarts  int
	onRestart func()
	waits     []string
	out       strings.Builder
}

func (rx *requestedFixture) restartCount() int {
	rx.mu.Lock()
	defer rx.mu.Unlock()
	return rx.restarts
}

func newRequestedFixture(t *testing.T, tag string) *requestedFixture {
	t.Helper()
	savedMin := minAssetBytes
	minAssetBytes = 1
	t.Cleanup(func() { minAssetBytes = savedMin })
	t.Setenv("HANGAR_HEALTH_URL", "http://127.0.0.1:19999/health") // local, nothing there

	f := newGHFixture(t, tag)
	srv := f.start()
	dir := t.TempDir()
	rx := &requestedFixture{
		t: t, f: f, srv: srv, dir: dir,
		target: filepath.Join(dir, "hangar"),
		cfg:    filepath.Join(dir, "config.yaml"),
		status: filepath.Join(dir, "update-status.json"),
		flag:   filepath.Join(dir, "run-hangar", "update-request"),
	}
	if err := os.WriteFile(rx.target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rx.cfg, []byte("server:\n  bind: \"127.0.0.1:19999\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(rx.flag), 0o755); err != nil {
		t.Fatal(err)
	}
	rx.unit = "ExecStart=" + rx.target + " serve --config " + rx.cfg + "\n"
	return rx
}

func (rx *requestedFixture) opts(waitErr error) requestedOptions {
	return requestedOptions{
		Out: &rx.out,
		Cat: func(unit string) (string, error) {
			if unit != "hangar.service" {
				return "", errors.New("unknown unit " + unit)
			}
			return rx.unit, nil
		},
		Restart: func(_ context.Context, unit string) error {
			if unit != "hangar.service" {
				rx.t.Errorf("restarted %q", unit)
			}
			rx.mu.Lock()
			rx.restarts++
			hook := rx.onRestart
			rx.mu.Unlock()
			if hook != nil {
				hook()
			}
			return nil
		},
		WaitHealth: func(_ context.Context, url string, _ time.Duration, wantVersion string) error {
			rx.waits = append(rx.waits, wantVersion)
			return waitErr
		},
		VerifyCandidate: func([]byte, string) error { return nil },
		Repo:            rx.f.repo,
		API:             rx.srv.URL,
		Self:            rx.target,
	}
}

func (rx *requestedFixture) writeFlag(age time.Duration) release.Request {
	rx.t.Helper()
	req := release.Request{ID: release.NewID(), RequestedAt: time.Now().Add(-age), From: "v1.0.0", To: "v9.9.9"}
	if err := release.WriteRequest(rx.flag, req); err != nil {
		rx.t.Fatal(err)
	}
	return req
}

func (rx *requestedFixture) statusFile() *release.Status {
	rx.t.Helper()
	st, err := release.ReadStatus(rx.status)
	if err != nil {
		rx.t.Fatalf("read status: %v\noutput:\n%s", err, rx.out.String())
	}
	return st
}

func (rx *requestedFixture) binary() string {
	data, _ := os.ReadFile(rx.target)
	return string(data)
}

func TestRequestedUpdateSuccess(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	req := rx.writeFlag(5 * time.Second)
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
		t.Fatalf("requested update failed: %v\n%s", err, rx.out.String())
	}
	st := rx.statusFile()
	if st.ID != req.ID || st.State != release.StateDone {
		t.Errorf("status = %+v, want done for %s", st, req.ID)
	}
	if st.To != "v1.2.3" || st.Version != "v1.2.3" || st.From != version {
		t.Errorf("status names the wrong versions: %+v", st)
	}
	if st.Error != "" || st.RolledBack || st.FinishedAt.Before(st.StartedAt) {
		t.Errorf("a clean run carries no error: %+v", st)
	}
	if !strings.Contains(st.Log, "checksum ok") || !strings.Contains(st.Log, "update complete") {
		t.Errorf("the status keeps the updater's output for the panel:\n%q", st.Log)
	}
	if _, err := os.Stat(rx.flag); !os.IsNotExist(err) {
		t.Error("the helper must consume the request flag")
	}
	if rx.binary() != string(rx.f.binary) {
		t.Error("the unit's binary was not replaced")
	}
	if rx.restartCount() != 1 {
		t.Errorf("restarts = %d, want 1", rx.restartCount())
	}
	if _, err := os.Stat(rx.target + ".hangar-prev"); !os.IsNotExist(err) {
		t.Error("a successful update removes the backup")
	}
	for _, want := range []string{">> update requested from the panel", ">> update to v1.2.3 finished"} {
		if !strings.Contains(rx.out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, rx.out.String())
		}
	}
	if strings.Contains(rx.out.String(), "v9.9.9") {
		t.Error("the request's advertised release is a hint for the record; the run prints what it installed")
	}
}

func TestRequestedUpdateWithoutFlagIsQuiet(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
		t.Fatalf("no flag is not an error: %v", err)
	}
	if !strings.Contains(rx.out.String(), "no update request") {
		t.Errorf("output should say there was nothing to do:\n%s", rx.out.String())
	}
	if rx.restartCount() != 0 {
		t.Error("nothing was requested, nothing was restarted")
	}
	if _, err := os.Stat(rx.status); !os.IsNotExist(err) {
		t.Error("no request, no status")
	}
}

func TestRequestedUpdateDropsWhatItShouldNotRun(t *testing.T) {
	cases := []struct {
		name string
		flag func(rx *requestedFixture)
		want []string
	}{
		{"a request nobody came for", func(rx *requestedFixture) { rx.writeFlag(2 * time.Hour) }, []string{"old — dropped"}},
		{"a request stamped in the future", func(rx *requestedFixture) { rx.writeFlag(-time.Hour) }, []string{"old — dropped"}},
		{"a run still recorded as running", func(rx *requestedFixture) {
			rx.writeFlag(time.Second)
			rx.writeStatus(release.Status{ID: "other", State: release.StateRunning, StartedAt: time.Now().Add(-time.Minute)})
		}, []string{"still recorded as running — request"}},
		{"a run a moment ago", func(rx *requestedFixture) {
			rx.writeFlag(time.Second)
			rx.writeStatus(release.Status{ID: "other", State: release.StateDone, StartedAt: time.Now().Add(-20 * time.Second)})
		}, []string{"An update ran ", "s ago; wait a minute"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rx := newRequestedFixture(t, "v1.2.3")
			c.flag(rx)
			if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
				t.Fatalf("dropped requests are not errors: %v", err)
			}
			for _, want := range c.want {
				if !strings.Contains(rx.out.String(), want) {
					t.Errorf("output should say %q:\n%s", want, rx.out.String())
				}
			}
			if _, err := os.Stat(rx.flag); !os.IsNotExist(err) {
				t.Error("a dropped request is taken away, so it is not dropped again forever")
			}
			if rx.restartCount() != 0 || rx.binary() != "old binary" {
				t.Error("a dropped request must run nothing")
			}
			if c.name == "a run a moment ago" {
				// the panel that asked is told why, under the id it asked with
				st := rx.statusFile()
				if st.ID == "" || st.State != release.StateFailed || !strings.Contains(st.Error, "wait a minute") {
					t.Errorf("a dropped request should be answered in the status: %+v", st)
				}
			}
		})
	}
}

func (rx *requestedFixture) writeStatus(st release.Status) {
	rx.t.Helper()
	if err := release.WriteStatus(rx.status, st); err != nil {
		rx.t.Fatal(err)
	}
}

func TestRequestedUpdateRecordsFailures(t *testing.T) {
	// nothing changed: the failure came before the swap
	rx := newRequestedFixture(t, "v1.2.3")
	rx.f.sums = strings.Repeat("0", 64) + "  hangar_v1.2.3_linux_amd64\n"
	rx.writeFlag(time.Second)
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err == nil {
		t.Fatal("a bad checksum must fail the run")
	}
	st := rx.statusFile()
	if st.State != release.StateFailed || st.RolledBack || !strings.Contains(st.Error, "checksum mismatch") {
		t.Errorf("status = %+v", st)
	}
	if rx.binary() != "old binary" || rx.restartCount() != 0 {
		t.Error("nothing may change before the candidate is verified")
	}

	// rolled back: the swap happened and the service did not come back
	rx = newRequestedFixture(t, "v1.2.3")
	rx.writeFlag(time.Second)
	err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(errors.New("health never answered")))
	if err == nil {
		t.Fatal("a failed health check must fail the run")
	}
	st = rx.statusFile()
	if st.State != release.StateFailed || !st.RolledBack || !strings.Contains(st.Error, "health never answered") {
		t.Errorf("status = %+v", st)
	}
	if rx.binary() != "old binary" || rx.restartCount() != 2 {
		t.Errorf("after a rollback the old binary is back and was restarted twice: %q, %d", rx.binary(), rx.restartCount())
	}
	if !strings.Contains(rx.out.String(), "previous version was restored") {
		t.Errorf("output should say it rolled back:\n%s", rx.out.String())
	}

	// the unit is gone: the request is taken away and the failure is the
	// operator's to see, not a loop of retries
	rx = newRequestedFixture(t, "v1.2.3")
	rx.writeFlag(time.Second)
	opts := rx.opts(nil)
	opts.Cat = func(string) (string, error) { return "", errors.New("no such unit") }
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, opts); err == nil {
		t.Fatal("an unknown unit must fail")
	}
	if _, err := os.Stat(rx.flag); !os.IsNotExist(err) {
		t.Error("a request for a unit that does not exist is taken away")
	}
}

func TestRequestedUpdateTakesAnyFileAsAPlainRequest(t *testing.T) {
	for name, write := range map[string]func(rx *requestedFixture){
		"touched": func(rx *requestedFixture) {
			if err := os.WriteFile(rx.flag, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(rx *requestedFixture) {
			if err := os.Symlink("/etc/hostname", rx.flag); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			rx := newRequestedFixture(t, "v1.2.3")
			write(rx)
			if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
				t.Fatalf("plain request: %v\n%s", err, rx.out.String())
			}
			st := rx.statusFile()
			if st.State != release.StateDone || !release.ValidID(st.ID) {
				t.Errorf("a plain request runs with a minted id: %+v", st)
			}
			if rx.binary() != string(rx.f.binary) {
				t.Error("the update did not run")
			}
		})
	}
}

func TestRequestedUpdateAlreadyCurrentRestartsOntoTheInstalledBinary(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	savedVersion := version
	version = "v1.2.3" // this binary is already the newest release
	t.Cleanup(func() { version = savedVersion })

	var mu sync.Mutex
	serving := "v1.0.0" // the service still runs what was there before a cut-short swap
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		v := serving
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"` + v + `"}`))
	}))
	defer health.Close()
	t.Setenv("HANGAR_HEALTH_URL", health.URL+"/health")
	rx.onRestart = func() {
		mu.Lock()
		serving = "v1.2.3"
		mu.Unlock()
	}

	rx.writeFlag(time.Second)
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
		t.Fatalf("requested run: %v\n%s", err, rx.out.String())
	}
	st := rx.statusFile()
	if st.State != release.StateDone || st.To != "v1.2.3" || st.Version != "v1.2.3" {
		t.Errorf("status = %+v", st)
	}
	if rx.restartCount() != 1 || len(rx.waits) != 1 || rx.waits[0] != "v1.2.3" {
		t.Errorf("the service must be restarted onto the installed release and waited for: %d, %v", rx.restartCount(), rx.waits)
	}
	if !strings.Contains(rx.out.String(), "restarting hangar.service onto it") {
		t.Errorf("output:\n%s", rx.out.String())
	}
	if _, err := os.Stat(rx.target + ".hangar-prev"); !os.IsNotExist(err) {
		t.Error("nothing was downloaded, so nothing was swapped or backed up")
	}
}

func TestRequestedUpdateAlreadyCurrentLeavesARunningServiceAlone(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	savedVersion := version
	version = "v1.2.3"
	t.Cleanup(func() { version = savedVersion })
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","version":"v1.2.3"}`))
	}))
	defer health.Close()
	t.Setenv("HANGAR_HEALTH_URL", health.URL+"/health")
	rx.writeFlag(time.Second)
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if rx.restartCount() != 0 {
		t.Error("a service already on the release must not be restarted")
	}
}

func TestUpdateLockIsExclusiveAndNotAWrite(t *testing.T) {
	dir := t.TempDir()
	path := updateLockPath(filepath.Join(dir, "update-status.json"))
	unlock, err := lockUpdate(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockUpdate(path); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("a second updater must be refused, got %v", err)
	}
	unlock()
	unlock2, err := lockUpdate(path)
	if err != nil {
		t.Fatalf("after the unlock the lock is free: %v", err)
	}
	unlock2()
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 0 {
		t.Errorf("the lock file is only locked, never written: %q, %v", data, err)
	}
	if got := updateLockPath(filepath.Join("/var/lib/hangar", "update-status.json")); got != "/var/lib/hangar/.hangar-update.lock" {
		t.Errorf("lock path = %q", got)
	}
	// without a unit, or without a state directory, the lock follows the binary
	if got := lockPathBesideBinary("/opt/hangar/bin/hangar"); got != "/opt/hangar/bin/.hangar-update.lock" {
		t.Errorf("unitless lock path = %q", got)
	}
	if dirExists(filepath.Join(dir, "nowhere")) || !dirExists(dir) {
		t.Error("dirExists")
	}
	// a symlink where the lock goes is not followed
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", path); err != nil {
		t.Fatal(err)
	}
	if _, err := lockUpdate(path); err == nil {
		t.Fatal("the lock must not be opened through a symlink")
	}
}

func TestParseUpdateInvocationRefusals(t *testing.T) {
	root, user := 0, 1000
	ok, err := parseUpdateInvocation(nil, root)
	if err != nil || ok.Force || ok.Requested {
		t.Fatalf("bare update: %+v %v", ok, err)
	}
	ok, err = parseUpdateInvocation([]string{"--force"}, root)
	if err != nil || !ok.Force {
		t.Fatalf("--force as root: %+v %v", ok, err)
	}
	full := []string{"update", "--requested", "--unit", "hangar.service", "--status", "/s.json", "--flag", "/run/hangar/update-request"}
	ok, err = parseUpdateInvocation(full[1:], root)
	if err != nil || !ok.Requested || ok.Unit != "hangar.service" || ok.Status != "/s.json" || ok.Flag != "/run/hangar/update-request" {
		t.Fatalf("the helper's own form: %+v %v", ok, err)
	}
	if _, err := parseUpdateInvocation(nil, user); !errors.Is(err, errUpdateNeedsRoot) {
		t.Fatalf("a user's update must be the one case that re-executes under sudo, got %v", err)
	}
	// the helper's form is root's alone: from a user it is refused outright,
	// never re-executed under sudo
	if _, err := parseUpdateInvocation(full[1:], user); err == nil || errors.Is(err, errUpdateNeedsRoot) {
		t.Errorf("the helper's form from a user must be refused, got %v", err)
	}
	refusals := map[string][]string{
		"an argument nobody defined":      {"latest"},
		"internal paths without the form": {"--unit", "hangar.service"},
		"--flag on its own":               {"--flag", "/run/hangar/update-request"},
		"the form without its unit":       {"--requested", "--status", "/s.json", "--flag", "/f"},
		"the form without its status":     {"--requested", "--unit", "hangar.service", "--flag", "/f"},
		"the form without its flag":       {"--requested", "--unit", "hangar.service", "--status", "/s.json"},
		"an unknown flag":                 {"--yes"},
	}
	for name, args := range refusals {
		if _, err := parseUpdateInvocation(args, root); err == nil || errors.Is(err, errUpdateNeedsRoot) {
			t.Errorf("%s must be refused, got %v", name, err)
		}
	}
}

// The helper is driven as systemd would drive it, with every system it
// touches replaced: the request flag exactly as the service writes it, the
// status file read back at every step, systemd and the service as seams.
// What is asserted is the status-file contract the panel reads.
func TestRequestedUpdateStatusFileStates(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	// The flag names another repository, as a compromised service user
	// might write: the helper must still read its release from the API and
	// repository it was installed with.
	req := rx.writeFlag(time.Second)
	req.Repo, req.To = "someone/else", "v9.9.9"
	if err := release.WriteRequest(rx.flag, req); err != nil {
		t.Fatal(err)
	}
	seen := map[string][]string{"at restart": nil, "at health": nil}
	snapshot := func() []string {
		_, flagErr := os.Lstat(rx.flag)
		st, stErr := release.ReadStatus(rx.status)
		state := "no status"
		if stErr == nil {
			state = st.State + "/" + st.ID
		}
		return []string{fmt.Sprintf("flag=%v", flagErr == nil), fmt.Sprintf("status=%s", state)}
	}
	opts := rx.opts(nil)
	opts.Restart = func(_ context.Context, unit string) error {
		seen["at restart"] = snapshot()
		rx.mu.Lock()
		rx.restarts++
		rx.mu.Unlock()
		return nil
	}
	opts.WaitHealth = func(_ context.Context, _ string, _ time.Duration, wantVersion string) error {
		seen["at health"] = snapshot()
		rx.waits = append(rx.waits, wantVersion)
		return nil
	}

	// requested: the flag is the service's whole ask, and nothing has run
	before := snapshot()
	if before[0] != "flag=true" || before[1] != "status=no status" {
		t.Fatalf("before the helper: %v", before)
	}
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, opts); err != nil {
		t.Fatalf("requested update failed: %v\n%s", err, rx.out.String())
	}
	// running: by the time the unit is restarted the flag is consumed and
	// the run is on record under the id the panel asked with
	for _, at := range []string{"at restart", "at health"} {
		want := []string{"flag=false", "status=running/" + req.ID}
		if fmt.Sprint(seen[at]) != fmt.Sprint(want) {
			t.Errorf("%s the files read %v, want %v", at, seen[at], want)
		}
	}
	// done: the release is the helper's own, never the flag's
	st := rx.statusFile()
	if st.State != release.StateDone || st.To != "v1.2.3" || st.ID != req.ID {
		t.Errorf("status = %+v", st)
	}
	if strings.Contains(rx.out.String(), "someone/else") || strings.Contains(rx.out.String(), "v9.9.9") {
		t.Errorf("the flag's repository or release was used:\n%s", rx.out.String())
	}
	// and the only repository asked was the helper's own
	if hits := rx.f.hitsOn("/repos/o/r/releases/latest"); hits != 1 {
		t.Errorf("the helper asked its own repository's release list %d times, want once", hits)
	}
	if other := rx.f.hitsOn("/repos/someone/else/releases/latest"); other != 0 {
		t.Errorf("the flag's repository was asked %d times", other)
	}

	// rolled back: a run whose service does not come back ends failed, with
	// the flag on the status and the previous binary in place
	rx2 := newRequestedFixture(t, "v1.2.3")
	rx2.writeFlag(time.Second)
	if err := runRequestedUpdate("hangar.service", rx2.status, rx2.flag, false, rx2.opts(errors.New("health never answered"))); err == nil {
		t.Fatal("a run that rolled back must fail")
	}
	st2 := rx2.statusFile()
	if st2.State != release.StateFailed || !st2.RolledBack || st2.Version != "" {
		t.Errorf("status = %+v", st2)
	}
	if rx2.binary() != "old binary" {
		t.Error("the previous binary is back")
	}
}

func TestRequestedUpdateRecoversFromStaleMarkers(t *testing.T) {
	// A run recorded as started long ago and never ended must not block the
	// next request for good: it is overwritten by the new run.
	rx := newRequestedFixture(t, "v1.2.3")
	rx.writeStatus(release.Status{ID: "abandoned", State: release.StateRunning, StartedAt: time.Now().Add(-release.MaxRequestAge - time.Minute), To: "v1.2.3"})
	req := rx.writeFlag(time.Second)
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, rx.opts(nil)); err != nil {
		t.Fatalf("a request behind an abandoned run must run: %v\n%s", err, rx.out.String())
	}
	st := rx.statusFile()
	if st.ID != req.ID || st.State != release.StateDone {
		t.Errorf("the abandoned run's record was not replaced: %+v", st)
	}
	if rx.binary() != string(rx.f.binary) {
		t.Error("the update did not run")
	}
}

func TestRequestedUpdateRefusesAnInsecureAPIBase(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	rx.writeFlag(time.Second)
	opts := rx.opts(nil)
	opts.API = "http://gh.example" // plaintext, and not loopback
	if err := runRequestedUpdate("hangar.service", rx.status, rx.flag, false, opts); err == nil {
		t.Fatal("a plaintext origin must be refused")
	}
	st := rx.statusFile()
	if st.State != release.StateFailed || !strings.Contains(st.Error, "HANGAR_API must be https://") || st.RolledBack {
		t.Errorf("status = %+v", st)
	}
	if rx.binary() != "old binary" || rx.restartCount() != 0 {
		t.Error("nothing may be fetched, swapped or restarted from a refused origin")
	}
	if hits := len(rx.f.paths); hits != 0 {
		t.Errorf("a refused origin was still contacted %d times", hits)
	}
}

func TestRequestedUpdateWhenTheStatusCannotBeWritten(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	rx.writeFlag(time.Second)
	missing := filepath.Join(rx.dir, "gone", "update-status.json")
	err := runRequestedUpdate("hangar.service", missing, rx.flag, false, rx.opts(nil))
	if err == nil || !strings.Contains(err.Error(), "update lock") {
		t.Fatalf("a status that cannot be written must fail the run: %v", err)
	}
	// The request is taken away (a flag left behind would start the helper
	// again at every event in its directory) and nothing was attempted.
	if _, err := os.Lstat(rx.flag); !os.IsNotExist(err) {
		t.Error("the flag was left behind")
	}
	if rx.restartCount() != 0 || rx.binary() != "old binary" || len(rx.f.paths) != 0 {
		t.Error("nothing may run without a record of it")
	}

	// Another updater holding the lock is the one failure that leaves the
	// request where it is: that run will answer it.
	rx2 := newRequestedFixture(t, "v1.2.3")
	rx2.writeFlag(time.Second)
	unlock, err := lockUpdate(updateLockPath(rx2.status))
	if err != nil {
		t.Fatal(err)
	}
	err = runRequestedUpdate("hangar.service", rx2.status, rx2.flag, false, rx2.opts(nil))
	unlock()
	if !errors.Is(err, errUpdateLocked) {
		t.Fatalf("a held lock must answer so, got %v", err)
	}
	if _, err := os.Lstat(rx2.flag); err != nil {
		t.Errorf("the request must wait for the running update: %v", err)
	}
}

func TestRequestedUpdateNeedsAllThreePaths(t *testing.T) {
	rx := newRequestedFixture(t, "v1.2.3")
	rx.writeFlag(time.Second)
	for name, args := range map[string][3]string{
		"no unit":   {"", rx.status, rx.flag},
		"no status": {"hangar.service", "", rx.flag},
		"no flag":   {"hangar.service", rx.status, ""},
	} {
		if err := runRequestedUpdate(args[0], args[1], args[2], false, rx.opts(nil)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := os.Lstat(rx.flag); err != nil {
		t.Errorf("a refused run leaves the request where it was: %v", err)
	}
	if rx.restartCount() != 0 {
		t.Error("a refused run restarts nothing")
	}
}
