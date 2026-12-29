package server

// Tests for the panel's Update button: what it offers and when, the request
// flag it writes, the three ways a request or a run can be lost, the
// settings toggle, and the admin session that crosses the update's restart.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/release"
)

// fakeGitHub is the release list as far as the check is concerned: one
// route, counting reads and the validators it is sent.
type fakeGitHub struct {
	mu    sync.Mutex
	hits  int
	inm   []string
	tag   string
	etag  string
	fail  int // a status to answer instead of the list
	reset string
	srv   *httptest.Server
}

func newFakeGitHub(t *testing.T, tag string) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{tag: tag, etag: `W/"` + tag + `"`}
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/r/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.hits++
		g.inm = append(g.inm, r.Header.Get("If-None-Match"))
		if g.fail != 0 {
			if g.reset != "" {
				w.Header().Set("X-RateLimit-Reset", g.reset)
			}
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(g.fail)
			_, _ = w.Write([]byte(`{"message":"rate limited"}`))
			return
		}
		if r.Header.Get("If-None-Match") == g.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", g.etag)
		_, _ = w.Write([]byte(`{"tag_name":"` + g.tag + `","assets":[]}`))
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) count() (hits int, inm []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hits, append([]string(nil), g.inm...)
}

func (g *fakeGitHub) setFail(code int, reset string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail, g.reset = code, reset
}

// updateRig is a server with every file the update flow touches under one
// temp directory, and the check pointed at a fake GitHub.
type updateRig struct {
	t         *testing.T
	srv       *Server
	capture   *auditCapture
	mgr       *config.Manager
	gh        *fakeGitHub
	root      string
	paths     *UpdatePaths
	systemctl string
}

func newUpdateRig(t *testing.T, tag string, mutate func(*config.Config)) *updateRig {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Updates = &config.Updates{Repo: "o/r"}
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "state", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	capture := &auditCapture{}
	logger := slog.New(capture)
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	gh := newFakeGitHub(t, tag)
	// the systemctl every rig hands its requests to: a test running as
	// root must never reach the box's real one and start its helper
	systemctl := fakeSystemctl(t, dir)
	rig := &updateRig{t: t, capture: capture, mgr: mgr, gh: gh, root: dir, systemctl: systemctl}
	rig.paths = &UpdatePaths{
		Systemd:   filepath.Join(dir, "run", "systemd", "system"),
		UnitDir:   filepath.Join(dir, "etc", "systemd", "system"),
		FlagDir:   filepath.Join(dir, "run", "hangar"),
		Status:    filepath.Join(dir, "state", "update-status.json"),
		DataDir:   cfg.DataDir,
		Systemctl: systemctl,
	}
	rig.srv = New(Options{
		Config: mgr, Version: "v1.0.0", Logger: logger,
		Updates: &UpdateOptions{API: gh.srv.URL, Paths: rig.paths},
	})
	return rig
}

// installed makes the rig look like a complete install: systemd present,
// the helper's two units in place (pinned to what the rig checks), and a
// runtime directory the service can write to.
// fakeSystemctl is the systemctl a rig hands its requests to, recording
// each call's words in <path>.args and exiting with the number in
// <path>.exit (0 when there is none).
func fakeSystemctl(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "systemctl")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + path + ".args\"\nexit \"$(cat \"" + path + ".exit\" 2>/dev/null || echo 0)\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// starts is what the rig's systemctl was asked, one line per call.
func (rig *updateRig) starts() []string {
	rig.t.Helper()
	data, err := os.ReadFile(rig.systemctl + ".args")
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (rig *updateRig) installed() {
	rig.t.Helper()
	for _, d := range []string{rig.paths.Systemd, rig.paths.UnitDir, rig.paths.FlagDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			rig.t.Fatal(err)
		}
	}
	unit := release.HelperService("hangar")
	helper := "# Managed\n[Service]\nExecStart=/usr/local/bin/hangar update --requested\nEnvironment=HANGAR_REPO=o/r\nEnvironment=HANGAR_API=" + rig.gh.srv.URL + "\n"
	if err := os.WriteFile(filepath.Join(rig.paths.UnitDir, unit), []byte(helper), 0o644); err != nil {
		rig.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.paths.UnitDir, release.HelperPath("hangar")), []byte("[Path]\nPathExists=/run/hangar/update-request\n"), 0o644); err != nil {
		rig.t.Fatal(err)
	}
}

// checked runs one read against the fake GitHub so the panel knows the list.
func (rig *updateRig) checked() {
	rig.t.Helper()
	rig.srv.updates.checker.read(context.Background())
}

func (rig *updateRig) get() (int, updateView, string) {
	rig.t.Helper()
	code, body := auditCall(rig.t, rig.srv, "GET", "/api/admin/update", "")
	var v updateView
	_ = json.Unmarshal([]byte(body), &v)
	return code, v, body
}

func (rig *updateRig) post(body string) (int, string) {
	rig.t.Helper()
	return auditCall(rig.t, rig.srv, "POST", "/api/admin/update", body)
}

func (rig *updateRig) flag() *release.Request {
	rig.t.Helper()
	req, err := release.ReadRequest(rig.srv.updates.files.flag)
	if err != nil {
		rig.t.Fatalf("read the flag: %v", err)
	}
	return req
}

func (rig *updateRig) writeStatus(st release.Status) {
	rig.t.Helper()
	if err := release.WriteStatus(rig.srv.updates.files.status, st); err != nil {
		rig.t.Fatal(err)
	}
}

func TestUpdateCheckOffersOnlyANewerStableRelease(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	_, v, _ := rig.get()
	if v.Latest != "" || v.HasUpdate || v.Checking {
		t.Fatalf("before any read nothing is offered: %+v", v)
	}
	rig.checked()
	_, v, body := rig.get()
	if !v.HasUpdate || v.Latest != "v2.0.0" || v.Current != "v1.0.0" || !v.CheckEnabled || v.CheckedAt == "" {
		t.Fatalf("view = %s", body)
	}
	if v.CanUpdate {
		t.Error("without systemd, a helper and a runtime directory the panel cannot update")
	}
	if !strings.Contains(v.CantUpdate, "isn't running as a systemd service") {
		t.Errorf("the sentence for a run without systemd: %q", v.CantUpdate)
	}

	// a latest that is not a stable tag is the check's problem, not an offer
	rig.gh.mu.Lock()
	rig.gh.tag, rig.gh.etag = "v2", `W/"v2"`
	rig.gh.mu.Unlock()
	rig.srv.updates.checker.cache.ETag = "" // forget the validator so the new tag is read
	rig.checked()
	_, v, _ = rig.get()
	if v.HasUpdate || v.Latest != "" || !strings.Contains(v.CheckError, "not a stable") {
		t.Errorf("an unstable latest tag must not be offered: %+v", v)
	}

	// the same version is not an update; a dev build takes any release
	rig.srv.updates.checker.cache.Latest = "v1.0.0"
	if _, v, _ = rig.get(); v.HasUpdate {
		t.Error("the current version is not an update")
	}
	rig.srv.updates.version = "dev"
	if _, v, _ = rig.get(); !v.HasUpdate || v.Latest != "v1.0.0" {
		t.Error("a dev build is offered any stable release")
	}

	// the switch: off means nothing is asked, offered or shown
	rig.srv.updates.version = "v1.0.0"
	code, _ := auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{"check":false}`)
	if code != 200 {
		t.Fatalf("settings PUT = %d", code)
	}
	_, v, body = rig.get()
	if v.CheckEnabled || v.HasUpdate || v.Latest != "" || v.CheckedAt != "" {
		t.Errorf("with checks off the panel knows nothing: %s", body)
	}
	if !rig.mgr.Current().UpdateCheckEnabled() {
		disk, err := config.Load(rig.mgr.Path())
		if err != nil {
			t.Fatal(err)
		}
		if disk.Updates == nil || disk.UpdateCheckEnabled() {
			t.Error("updates.check: false must be saved in config.yaml")
		}
	}
	if hits, _ := rig.gh.count(); hits != 2 {
		t.Errorf("reads = %d, want 2 (the view itself never reads GitHub)", hits)
	}
}

func TestUpdateCheckCachesAndSendsTheValidator(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	c := rig.srv.updates.checker
	c.read(context.Background())
	if c.cache.Latest != "v2.0.0" || c.cache.ETag != `W/"v2.0.0"` || c.cache.Error != "" {
		t.Errorf("cache after the first read = %+v", c.cache)
	}
	// a second read costs nothing against the budget: the validator goes
	// back and the 304 keeps what was learned
	c.read(context.Background())
	hits, inm := rig.gh.count()
	if hits != 2 || inm[0] != "" || inm[1] != `W/"v2.0.0"` {
		t.Fatalf("reads = %d, validators = %q", hits, inm)
	}
	if c.cache.Latest != "v2.0.0" || c.cache.Error != "" {
		t.Errorf("a 304 keeps the answer: %+v", c.cache)
	}
	// what was learned survives a restart: a new checker over the same file
	// starts knowing it, and does not read again until the interval passes
	again := newUpdateChecker(rig.mgr, rig.gh.srv.URL, defaultUpdateCheckCadence(), c.cachePath, nil, slog.Default())
	if snap := again.Snapshot(); snap.Latest != "v2.0.0" || snap.CheckedAt.IsZero() {
		t.Errorf("cache not reloaded: %+v", snap)
	}
	if delay := again.untilDue(); delay < defaultUpdateCheckCadence().interval-time.Minute {
		t.Errorf("a fresh answer must not be read again at once: due in %v", delay)
	}
	if fi, err := os.Stat(c.cachePath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("cache file = %v, %v (want 0600)", fi, err)
	}
	// another repository: neither the answer nor the validator carries over
	other := rig.mgr.Current().Clone()
	other.Updates.Repo = "other/r"
	rig.mgr.Update(other)
	if snap := c.Snapshot(); snap.Latest != "" || snap.Repo != "other/r" {
		t.Errorf("another repository must start empty: %+v", snap)
	}
	if delay := c.untilDue(); delay > defaultUpdateCheckCadence().minGap {
		t.Errorf("an unknown repository is due as soon as the budget allows, in %v", delay)
	}
}

func TestUpdateCheckFailureKeepsTheLastGoodAnswerAndPacesItself(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	c := rig.srv.updates.checker
	c.read(context.Background())
	reset := strconv.FormatInt(time.Now().Add(40*time.Minute).Unix(), 10)
	rig.gh.setFail(http.StatusForbidden, reset)
	c.read(context.Background())
	if c.cache.Latest != "v2.0.0" || c.cache.CheckedAt.IsZero() {
		t.Errorf("a failed read keeps the last good answer: %+v", c.cache)
	}
	if !strings.Contains(c.cache.Error, "rate limit") {
		t.Errorf("the failure is recorded for the panel: %q", c.cache.Error)
	}
	if _, v, _ := rig.get(); !v.HasUpdate {
		t.Error("a failed check must not hide the update the panel already knows about")
	}
	if delay := c.untilDue(); delay < 35*time.Minute {
		t.Errorf("after a rate limit the next read waits for the reset: %v", delay)
	}
	// the reason in the journal is a code, never GitHub's text
	for _, rec := range rig.capture.recordsFor("update_check_failed") {
		if rec.attrs["reason"] != "rate_limited" {
			t.Errorf("logged reason = %v, want rate_limited", rec.attrs["reason"])
		}
		for _, v := range rec.attrs {
			if strings.Contains(fmt.Sprint(v), "rate limit reached") {
				t.Error("the journal carries the error text")
			}
		}
	}
	// a restart loop cannot spend the address's budget: the last attempt
	// is on disk, and with the answer long stale the next read still waits
	// for the gap rather than reading at every boot
	rig.gh.setFail(0, "")
	c.mu.Lock()
	c.cache.CheckedAt = time.Now().Add(-48 * time.Hour) // long stale
	c.persistLocked()
	path := c.cachePath
	c.mu.Unlock()
	again := newUpdateChecker(rig.mgr, rig.gh.srv.URL, defaultUpdateCheckCadence(), path, nil, slog.Default())
	if delay := again.untilDue(); delay <= 0 || delay > defaultUpdateCheckCadence().minGap {
		t.Errorf("a fresh process must wait out the gap before reading again, got %v", delay)
	}
	// when the list is unreachable the panel is no worse off
	rig.gh.srv.Close()
	again.read(context.Background())
	if snap := again.Snapshot(); snap.Latest != "v2.0.0" || snap.Err == "" {
		t.Errorf("unreachable GitHub: %+v", snap)
	}
	if _, v, _ := rig.get(); !v.HasUpdate {
		t.Error("an unreachable GitHub must not break the panel's update view")
	}
}

func TestUpdateCantSentences(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.checked()
	cases := []struct {
		name    string
		arrange func()
		want    string
	}{
		{"no systemd", func() {}, "Run `hangar update` in a terminal instead."},
		{"systemd, no helper", func() { rig.mkdir(rig.paths.Systemd) }, "Run `sudo hangar update` once in a terminal to add it."},
		{"helper, no runtime directory", func() { rig.mkdir(rig.paths.UnitDir); rig.writeHelper("o/r", rig.gh.srv.URL) }, "`sudo systemctl restart hangar`"},
		{"helper pinned to another repository", func() { rig.mkdir(rig.paths.FlagDir); rig.writeHelper("someone/else", rig.gh.srv.URL) }, "updater is set to someone/else"},
		{"helper pinned to another API", func() { rig.writeHelper("o/r", "https://api.github.com") }, "different GitHub API"},
		{"helper with no pin at all", func() { rig.writeHelper("", "") }, "updater is set to imluckii/hangar"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.arrange()
			_, v, _ := rig.get()
			if v.CanUpdate || !strings.Contains(v.CantUpdate, c.want) {
				t.Fatalf("cant = %q, can = %v, want it to contain %q", v.CantUpdate, v.CanUpdate, c.want)
			}
			code, body := rig.post("")
			if code != 409 || !strings.Contains(body, c.want) {
				t.Fatalf("POST = %d %s, want 409 with the sentence", code, body)
			}
			if _, err := os.Stat(rig.srv.updates.files.flag); !os.IsNotExist(err) {
				t.Error("a refused request writes no flag")
			}
		})
	}
	// lined up: the helper pinned to what the panel checks
	rig.writeHelper("o/r", rig.gh.srv.URL)
	if _, v, _ := rig.get(); !v.CanUpdate || v.CantUpdate != "" {
		t.Errorf("a lined-up install can update: %+v", v)
	}
	// the path unit is optional: the service starts the helper itself
	if err := os.Remove(filepath.Join(rig.paths.UnitDir, release.HelperPath("hangar"))); err != nil {
		t.Fatal(err)
	}
	if _, v, _ := rig.get(); !v.CanUpdate || v.CantUpdate != "" {
		t.Errorf("without a path unit the panel can still update: %+v", v)
	}
}

func (rig *updateRig) mkdir(dirs ...string) {
	rig.t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			rig.t.Fatal(err)
		}
	}
}

func (rig *updateRig) writeHelper(repo, api string) {
	rig.t.Helper()
	unit := "# Managed\n[Service]\nExecStart=/usr/local/bin/hangar update --requested\n"
	if repo != "" {
		unit += "Environment=HANGAR_REPO=" + repo + "\n"
	}
	if api != "" {
		unit += "Environment=\"HANGAR_API=" + api + "\"\n"
	}
	rig.mkdir(rig.paths.UnitDir)
	if err := os.WriteFile(filepath.Join(rig.paths.UnitDir, release.HelperService("hangar")), []byte(unit), 0o644); err != nil {
		rig.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.paths.UnitDir, release.HelperPath("hangar")), []byte("[Path]\n"), 0o644); err != nil {
		rig.t.Fatal(err)
	}
}

func TestUpdateRequestFlagStatusAndOutcome(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.installed()
	rig.checked()
	f := rig.srv.updates

	// refused: nothing newer is known
	rig.srv.updates.version = "v2.0.0"
	if code, body := rig.post(""); code != 409 || !strings.Contains(body, "no newer release") {
		t.Fatalf("POST with nothing to install = %d %s", code, body)
	}
	rig.srv.updates.version = "v1.0.0"

	// accepted: the flag names only an id and the record's hints
	code, body := rig.post("")
	if code != 202 {
		t.Fatalf("POST = %d %s", code, body)
	}
	var reply struct {
		OK    bool
		ID    string
		To    string
		State string
	}
	_ = json.Unmarshal([]byte(body), &reply)
	req := rig.flag()
	if !reply.OK || reply.ID != req.ID || reply.To != "v2.0.0" || reply.State != "requested" {
		t.Fatalf("reply = %s, flag = %+v", body, req)
	}
	if req.From != "v1.0.0" || req.To != "v2.0.0" || req.Repo != "o/r" || !release.ValidID(req.ID) {
		t.Errorf("flag carries the record's hints: %+v", req)
	}
	events := rig.capture.adminChanges()
	if len(events) != 1 || events[0].attrs["object"] != "update" || events[0].attrs["action"] != "request" || events[0].attrs["object_id"] != "v2.0.0" {
		t.Fatalf("audit = %+v", events)
	}
	if events[0].attrs["actor"] != "bootstrap" {
		t.Errorf("actor = %v", events[0].attrs["actor"])
	}
	_, v, _ := rig.get()
	if !v.Pending || v.PendingState != "requested" || v.PendingID != req.ID || v.PendingTo != "v2.0.0" {
		t.Errorf("while the flag waits: %+v", v)
	}
	// a second click changes nothing
	if code, body := rig.post(""); code != 409 || !strings.Contains(body, "already on its way") {
		t.Fatalf("second POST = %d %s", code, body)
	}
	// the helper came: running, under the same id
	rig.writeStatus(release.Status{ID: req.ID, State: release.StateRunning, StartedAt: time.Now().Add(-time.Second), From: "v1.0.0", To: "v2.0.0"})
	_ = os.Remove(f.files.flag)
	_, v, _ = rig.get()
	if !v.Pending || v.PendingState != "running" || v.Last != nil {
		t.Errorf("while it runs: %+v", v)
	}
	// finished: the outcome is the panel's, the request is over
	rig.writeStatus(release.Status{ID: req.ID, State: release.StateDone, StartedAt: time.Now().Add(-time.Minute), FinishedAt: time.Now(), From: "v1.0.0", To: "v2.0.0", Version: "v2.0.0"})
	_, v, _ = rig.get()
	if v.Pending || v.Last == nil || v.Last.State != "done" || v.Last.Version != "v2.0.0" || v.Last.ID != req.ID {
		t.Errorf("after it finished: %+v last=%+v", v, v.Last)
	}
	// a failed one keeps the helper's own words
	rig.writeStatus(release.Status{ID: "x1", State: release.StateFailed, Error: "checksum mismatch", RolledBack: true, FinishedAt: time.Now()})
	_, v, _ = rig.get()
	if v.Last == nil || v.Last.Error != "checksum mismatch" || !v.Last.RolledBack {
		t.Errorf("a failure is passed through: %+v", v.Last)
	}
	if code, _ := rig.post(""); code != 202 {
		t.Fatalf("a failed attempt must not block the next: %d", code)
	}
}

func TestUpdateRequestStartsTheHelperItself(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.installed()
	rig.checked()
	// the path unit is the part that dies silently; the service need not lean on it
	if err := os.Remove(filepath.Join(rig.paths.UnitDir, release.HelperPath("hangar"))); err != nil {
		t.Fatal(err)
	}
	if code, body := rig.post(""); code != 202 {
		t.Fatalf("POST = %d %s", code, body)
	}
	if got := rig.starts(); len(got) != 1 || got[0] != "start --no-block hangar-update.service" {
		t.Fatalf("the helper was asked: %q", got)
	}
	if recs := rig.capture.recordsFor("update_helper_started"); len(recs) != 1 || recs[0].level != slog.LevelInfo {
		t.Errorf("started record = %+v", recs)
	}
	if rig.flag() == nil {
		t.Error("the flag is still written, for installs where only a path unit may start the helper")
	}

	// refused, as on an install.sh box where the service user may not
	// start units: the flag carries the request, and only when nothing
	// comes for it does the refusal reach the panel, in the panel's words
	saved := updateFlagStale
	updateFlagStale = 40 * time.Millisecond
	t.Cleanup(func() { updateFlagStale = saved })
	for _, c := range []struct{ exit, want, reason string }{
		{"1", "The service user may not start hangar-update.service (systemctl exit 1)", "exit_1"},
		{"5", "systemd has no hangar-update.service loaded", "exit_5"},
	} {
		rig := newUpdateRig(t, "v2.0.0", nil)
		rig.installed()
		rig.checked()
		if err := os.WriteFile(rig.systemctl+".exit", []byte(c.exit+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, body := rig.post(""); code != 202 {
			t.Fatalf("POST (exit %s) = %d %s", c.exit, code, body)
		}
		time.Sleep(60 * time.Millisecond)
		_, v, _ := rig.get()
		if v.Pending || v.Last == nil || !strings.HasPrefix(v.Last.Error, "Nothing started the update. "+c.want) {
			t.Fatalf("exit %s: the refusal is in the answer: %+v last=%+v", c.exit, v, v.Last)
		}
		if recs := rig.capture.recordsFor("update_helper_not_started"); len(recs) != 1 || recs[0].level != slog.LevelWarn || recs[0].attrs["reason"] != c.reason {
			t.Errorf("exit %s: refusal record = %+v", c.exit, recs)
		}
	}
}

func TestUpdateRequestNothingPicksUpIsAnswered(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.installed()
	rig.checked()
	saved := updateFlagStale
	updateFlagStale = 40 * time.Millisecond
	t.Cleanup(func() { updateFlagStale = saved })

	code, body := rig.post("")
	if code != 202 {
		t.Fatalf("POST = %d %s", code, body)
	}
	id := rig.flag().ID
	_, v, _ := rig.get()
	if !v.Pending || v.PendingState != "requested" {
		t.Fatalf("a fresh request is waiting: %+v", v)
	}
	time.Sleep(60 * time.Millisecond)
	_, v, _ = rig.get()
	if v.Pending || v.Last == nil || v.Last.State != "failed" || v.Last.ID != id || !strings.HasPrefix(v.Last.Error, "Nothing started the update.") {
		t.Fatalf("a request nothing came for is answered: %+v last=%+v", v, v.Last)
	}
	if !strings.Contains(v.Last.Error, "Run `sudo hangar update` once in a terminal, then try again.") {
		t.Errorf("the sentence says what to run: %q", v.Last.Error)
	}
	if _, err := os.Stat(rig.srv.updates.files.flag); !os.IsNotExist(err) {
		t.Error("the stale flag is taken away, so it cannot start an update later")
	}
	// the answer stays for the panel that is polling for it
	_, v, _ = rig.get()
	if v.Last == nil || v.Last.ID != id {
		t.Error("the answer must survive the next poll")
	}
	for _, rec := range rig.capture.recordsFor("update_request_not_picked_up") {
		if rec.level != slog.LevelWarn {
			t.Errorf("level = %v", rec.level)
		}
	}
	// with the helper missing the sentence names the fix
	rig2 := newUpdateRig(t, "v2.0.0", nil)
	rig2.mkdir(rig2.paths.Systemd, rig2.paths.FlagDir)
	rig2.checked()
	rig2.srv.updates.now = func() time.Time { return time.Now().Add(time.Hour) }
	if err := release.WriteRequest(rig2.srv.updates.files.flag, release.Request{ID: release.NewID(), RequestedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_, v, _ = rig2.get()
	if v.Last == nil || !strings.Contains(v.Last.Error, "This install has no update helper yet.") {
		t.Errorf("without a helper the answer says so: %+v", v.Last)
	}
}

func TestUpdateRunThatNeverFinishesIsAnswered(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.checked()
	rig.writeStatus(release.Status{ID: "dead", State: release.StateRunning, StartedAt: time.Now().Add(-updateRunStale - time.Minute), To: "v2.0.0"})
	_, v, _ := rig.get()
	if v.Pending || v.Last == nil || v.Last.State != "failed" || v.Last.ID != "dead" || !strings.Contains(v.Last.Error, "never finished") {
		t.Fatalf("a run with no end is answered: %+v last=%+v", v, v.Last)
	}
	// a start stamped in the future is just as dead: it would never age out
	rig.writeStatus(release.Status{ID: "future", State: release.StateRunning, StartedAt: time.Now().Add(time.Hour)})
	_, v, _ = rig.get()
	if v.Pending || v.Last == nil || v.Last.ID != "future" {
		t.Errorf("a run from the future is answered too: %+v last=%+v", v, v.Last)
	}
	// a run that is merely slow is still running, and a newer request for
	// it waits its turn
	rig.mkdir(rig.paths.FlagDir)
	rig.writeStatus(release.Status{ID: "slow", State: release.StateRunning, StartedAt: time.Now().Add(-time.Minute), To: "v2.0.0"})
	if err := release.WriteRequest(rig.srv.updates.files.flag, release.Request{ID: "next", RequestedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_, v, _ = rig.get()
	if !v.Pending || v.PendingState != "running" || v.PendingID != "slow" {
		t.Errorf("a slow run is running: %+v", v)
	}
}

func TestUpdateSettingsToggleAuditAndValidation(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	if code, body := auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{"check":"no"}`); code != 400 {
		t.Fatalf("a non-boolean check = %d %s", code, body)
	}
	if code, body := auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{}`); code != 400 {
		t.Fatalf("a missing check = %d %s", code, body)
	}
	if code, _ := auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{"check":true}`); code != 200 {
		t.Fatal("an explicit true is accepted")
	}
	if got := len(rig.capture.adminChanges()); got != 0 {
		t.Errorf("turning on what is already on is no change: %d events", got)
	}
	if code, _ := auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{"check":false}`); code != 200 {
		t.Fatal("off failed")
	}
	events := rig.capture.adminChanges()
	if len(events) != 1 || events[0].attrs["object"] != "settings" || events[0].attrs["action"] != "update" {
		t.Fatalf("audit = %+v", events)
	}
	if fields := changedFieldsOf(t, events[0]); len(fields) != 1 || fields[0] != "updates.check" {
		t.Errorf("changed_fields = %v", fields)
	}
	// the file gained only the key that changed; turning it back on drops it
	disk, err := os.ReadFile(rig.mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), "updates:\n  check: false\n") {
		t.Errorf("config.yaml =\n%s", disk)
	}
	if _, v, _ := rig.get(); v.CheckEnabled || v.HasUpdate {
		t.Error("off is off for the view too")
	}
	auditCall(t, rig.srv, "PUT", "/api/admin/update/settings", `{"check":true}`)
	disk, _ = os.ReadFile(rig.mgr.Path())
	if strings.Contains(string(disk), "check:") || !strings.Contains(string(disk), "repo: o/r") {
		t.Errorf("on again drops the key and keeps what the operator set:\n%s", disk)
	}
}

func TestUpdateRoutesNeedTheAdminSession(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", func(c *config.Config) { c.Admin.PasswordHash = "$2a$10$unused" })
	rig.checked()
	for _, call := range []struct{ method, path, body string }{
		{"GET", "/api/admin/update", ""},
		{"POST", "/api/admin/update", ""},
		{"PUT", "/api/admin/update/settings", `{"check":false}`},
	} {
		if code, _ := auditCall(t, rig.srv, call.method, call.path, call.body); code != 401 {
			t.Errorf("%s %s without a session = %d, want 401", call.method, call.path, code)
		}
	}
	if rig.mgr.Current().UpdateCheckEnabled() != true {
		t.Error("a refused settings change must not land")
	}
}

func TestUpdateSessionCrossesTheRestart(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	rig.installed()
	rig.checked()
	token, err := rig.srv.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/admin/update", strings.NewReader(""))
	req.AddCookie(&http.Cookie{Name: auth.AdminSessionCookie, Value: token})
	rec := httptest.NewRecorder()
	rig.srv.handler.ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body.String())
	}
	path := rig.srv.updates.files.session
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("carried session file = %v, %v", fi, err)
	}
	// the restart: the session is gone, the file brings exactly it back
	rig.srv.sessions.Revoke(token)
	if rig.srv.sessions.Valid(token) {
		t.Fatal("revoked")
	}
	rig.srv.restoreUpdateSession()
	if !rig.srv.sessions.Valid(token) {
		t.Fatal("the session that asked must survive that one restart")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the carried session is read once; the file goes at once")
	}
	// with a real expiry, never extended
	exp, ok := rig.srv.sessions.Expiry(token)
	if !ok || time.Until(exp) > auth.AdminSessionTTL {
		t.Errorf("restored expiry = %v", exp)
	}
	// a carried session that already expired, or one a corrupt file pushes
	// far into the future, restores nothing
	rig.srv.sessions.Revoke(token)
	if err := os.WriteFile(path, []byte(`{"token":"`+token+`","expires":"2000-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.srv.restoreUpdateSession()
	if rig.srv.sessions.Valid(token) {
		t.Error("an expired carried session must stay dead")
	}
	far := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if err := os.WriteFile(path, []byte(`{"token":"`+token+`","expires":"`+far+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.srv.restoreUpdateSession()
	if rig.srv.sessions.Valid(token) {
		t.Error("an expiry a corrupt file invents restores nothing")
	}
	// a request without a session (first run, or gateway mode) carries none
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	rig.post("")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("no session to carry, no file")
	}
}

func TestNewerRelease(t *testing.T) {
	cases := []struct {
		snap    updateSnapshot
		latest  string
		problem string
	}{
		{updateSnapshot{Enabled: true, Latest: "v2.0.0"}, "v2.0.0", ""},
		{updateSnapshot{Enabled: false, Latest: "v2.0.0"}, "", ""},
		{updateSnapshot{Enabled: true, Latest: "v1.0.0"}, "", ""},
		{updateSnapshot{Enabled: true, Latest: "v1.0"}, "", "not a stable"},
		{updateSnapshot{Enabled: true, Latest: ""}, "", ""},
	}
	for _, c := range cases {
		latest, problem := newerRelease(c.snap, "v1.0.0")
		if latest != c.latest || (c.problem != "" && !strings.Contains(problem, c.problem)) || (c.problem == "" && problem != "") {
			t.Errorf("newerRelease(%+v) = %q, %q", c.snap, latest, problem)
		}
	}
}

func (h *auditCapture) recordsFor(msg string) []auditRecorded {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []auditRecorded
	for _, rec := range h.records {
		if rec.msg == msg {
			out = append(out, rec)
		}
	}
	return out
}

// The API base the check reads comes from Options, else HANGAR_API in the
// service's environment, else GitHub. The helper gets its own from its unit
// file, and the panel says so when the two differ (TestUpdateCantSentences).
func TestUpdateAPIBaseComesFromTheEnvironment(t *testing.T) {
	rig := newUpdateRig(t, "v2.0.0", nil)
	gh := newFakeGitHub(t, "v3.0.0")
	t.Setenv("HANGAR_API", gh.srv.URL)
	fromEnv := New(Options{Config: rig.mgr, Version: "v1.0.0", Updates: &UpdateOptions{Paths: rig.paths}})
	if got := fromEnv.updates.api; got != gh.srv.URL {
		t.Errorf("api = %q, want the environment's %q", got, gh.srv.URL)
	}
	fromEnv.updates.checker.read(context.Background())
	if snap := fromEnv.updates.checker.Snapshot(); snap.Latest != "v3.0.0" || snap.Err != "" {
		t.Errorf("the check read %q, %q: it did not use the environment's base", snap.Latest, snap.Err)
	}
	// an explicit option wins over the environment
	t.Setenv("HANGAR_API", gh.srv.URL)
	explicit := New(Options{Config: rig.mgr, Version: "v1.0.0", Updates: &UpdateOptions{API: rig.gh.srv.URL, Paths: rig.paths}})
	if explicit.updates.api != rig.gh.srv.URL {
		t.Errorf("api = %q, want the option's", explicit.updates.api)
	}
	// with neither, the default; a plaintext default is never accepted
	t.Setenv("HANGAR_API", "")
	plain := New(Options{Config: rig.mgr, Version: "v1.0.0", Updates: &UpdateOptions{Paths: rig.paths}})
	if plain.updates.api != "https://api.github.com" {
		t.Errorf("api = %q", plain.updates.api)
	}
	t.Setenv("HANGAR_API", "http://gh.example")
	bad := New(Options{Config: rig.mgr, Version: "v1.0.0", Updates: &UpdateOptions{Paths: rig.paths}})
	bad.updates.checker.read(context.Background())
	// refused and recorded; the answer it already had for this repository
	// stays (a failed check never takes the panel backwards)
	if snap := bad.updates.checker.Snapshot(); !strings.Contains(snap.Err, "HANGAR_API must be https://") {
		t.Errorf("a plaintext origin must be refused and recorded: %+v", snap)
	}
	// an engine that never had a usable base knows nothing and offers nothing
	fresh := newUpdateRig(t, "v2.0.0", nil)
	t.Setenv("HANGAR_API", "http://gh.example")
	blind := New(Options{Config: fresh.mgr, Version: "v1.0.0", Updates: &UpdateOptions{Paths: fresh.paths}})
	blind.updates.checker.read(context.Background())
	code, rec := auditCall(t, blind, "GET", "/api/admin/update", "")
	var v updateView
	_ = json.Unmarshal([]byte(rec), &v)
	if code != 200 || v.HasUpdate || v.Latest != "" || !strings.Contains(v.CheckError, "HANGAR_API must be https://") {
		t.Errorf("a refused origin must leave the panel offering nothing, with the reason: %d %s", code, rec)
	}
}
