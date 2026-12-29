package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/release"
)

// The panel's Update button.
//
// The service can neither replace its own binary nor restart its unit, and
// nothing here tries. It asks hangar-update.service, a root oneshot that
// runs `hangar update --requested` (the same verified, health-checked,
// rolling-back update the terminal runs), and asks twice, either way being
// enough: it starts the helper's unit itself (systemctl start --no-block),
// which answers at once wherever the service user may do that, and it
// writes the request flag in its systemd runtime directory
// (/run/hangar/update-request), which a systemd path unit watches on
// installs where the service user may not start units. A path unit that
// has died fails silently, which is why the service no longer relies on
// it alone. The helper records what it did in update-status.json beside
// the config, which this file reads back to the panel.
//
// The flag names nothing the helper trusts. Which release gets installed is
// decided by the helper from its own unit file, so the service user (who
// can write the flag and config.yaml) can ask for "the newest release" and
// for nothing else.
//
// Three things can go wrong around the files, and each is answered rather
// than left to hang:
//
//   - nothing comes for a request (neither way reached the helper): after
//     updateFlagStale the flag is dropped and the request is answered
//     "never picked up", with the sentence that says what to run;
//   - a run is recorded as started and never ends (the helper was killed):
//     after updateRunStale it is answered "never finished";
//   - the page outlives the restart, so the admin session that asked is
//     carried across that one restart (data_dir/update-session.json) and
//     the panel is told the outcome under the id it asked with.

const (
	updateCacheFile   = "update-check.json"
	updateSessionFile = "update-session.json"
)

// How long the service waits before deciding a request or a run was lost.
// Variables so tests can shrink them.
var (
	updateFlagStale = 30 * time.Second
	updateRunStale  = 15 * time.Minute
	// updateNoteTTL is how long an outcome the service observed itself (a
	// request nothing picked up) is remembered for the panel.
	updateNoteTTL = 24 * time.Hour
)

// UpdateOptions is how a caller points the update flow somewhere other than
// an installed system; nil is the installed layout.
type UpdateOptions struct {
	// API is the GitHub API base. Empty is HANGAR_API from the environment,
	// else https://api.github.com.
	API string
	// CheckEvery paces the release check; zero is six hours.
	CheckEvery time.Duration
	// Paths, when set, replaces the files and directories the flow touches.
	Paths *UpdatePaths
	// Client is how the check reaches GitHub; nil keeps to the API origin.
	Client *http.Client
}

// UpdatePaths names what the flow touches. Every field is optional; an
// empty one is the installed layout's.
type UpdatePaths struct {
	Unit    string // the service's unit; "" is HANGAR_UNIT, else hangar
	Systemd string // the directory whose existence means systemd runs the service
	UnitDir string // where the helper's unit files live
	FlagDir string // the runtime directory the request flag is written to
	Status  string // the helper's status file
	DataDir string // the release check's cache and the carried session
	// Systemctl is the systemctl the request is handed to; empty is the
	// one on PATH.
	Systemctl string
}

// updateFiles is UpdatePaths resolved to concrete paths.
type updateFiles struct {
	unit      string // the bare unit name: hangar
	flagDir   string
	flag      string
	systemd   string
	helperDir string
	helperSvc string
	systemctl string
	status    string
	cache     string
	session   string
}

func resolveUpdatePaths(p *UpdatePaths, configPath, dataDir string) updateFiles {
	unit := "hangar"
	if p == nil {
		unit = os.Getenv("HANGAR_UNIT")
	} else {
		unit = p.Unit
	}
	unit = release.UnitBase(unit)
	f := updateFiles{
		unit:      unit,
		flagDir:   release.RuntimeDir(unit),
		systemd:   "/run/systemd/system",
		helperDir: "/etc/systemd/system",
		systemctl: "systemctl",
		status:    release.StatusPath(configPath),
		cache:     filepath.Join(dataDir, updateCacheFile),
		session:   filepath.Join(dataDir, updateSessionFile),
	}
	if p != nil {
		if p.FlagDir != "" {
			f.flagDir = p.FlagDir
		}
		if p.Systemd != "" {
			f.systemd = p.Systemd
		}
		if p.UnitDir != "" {
			f.helperDir = p.UnitDir
		}
		if p.Systemctl != "" {
			f.systemctl = p.Systemctl
		}
		if p.Status != "" {
			f.status = p.Status
		}
		if p.DataDir != "" {
			f.cache = filepath.Join(p.DataDir, updateCacheFile)
			f.session = filepath.Join(p.DataDir, updateSessionFile)
		}
	}
	f.flag = filepath.Join(f.flagDir, release.FlagFile)
	f.helperSvc = filepath.Join(f.helperDir, release.HelperService(unit))
	return f
}

// updateView is GET /api/admin/update.
type updateView struct {
	Current      string          `json:"current"`
	Latest       string          `json:"latest"`
	HasUpdate    bool            `json:"has_update"`
	CheckEnabled bool            `json:"check_enabled"`
	Checking     bool            `json:"checking"`
	CheckedAt    string          `json:"checked_at,omitempty"`
	CheckError   string          `json:"check_error,omitempty"`
	CanUpdate    bool            `json:"can_update"`
	CantUpdate   string          `json:"cant_update,omitempty"`
	Pending      bool            `json:"pending"`
	PendingID    string          `json:"pending_id,omitempty"`
	PendingState string          `json:"pending_state,omitempty"`
	PendingTo    string          `json:"pending_to,omitempty"`
	Last         *release.Status `json:"last"`
}

// updateFlow is the server's side of the update: the check, the files, and
// what it has observed itself.
type updateFlow struct {
	version string
	files   updateFiles
	api     string
	checker *updateChecker
	logger  *slog.Logger
	now     func() time.Time

	mu       sync.Mutex
	note     *release.Status // an outcome only the service saw
	noteAt   time.Time
	startErr string // why the last request could not start the helper itself; "" when it could
}

func newUpdateFlow(opts Options, version string, logger *slog.Logger) *updateFlow {
	settings := opts.Updates
	if settings == nil {
		settings = &UpdateOptions{}
	}
	api := strings.TrimSpace(os.Getenv("HANGAR_API"))
	if strings.TrimSpace(settings.API) != "" {
		api = strings.TrimSpace(settings.API)
	}
	if api == "" {
		api = release.DefaultAPI
	}
	cadence := defaultUpdateCheckCadence()
	if settings.CheckEvery > 0 {
		cadence.interval = settings.CheckEvery
	}
	client := settings.Client
	if client == nil {
		client, _ = release.NewHTTPClient(api)
		if client == nil {
			client = http.DefaultClient
		}
	}
	cfg := opts.Config
	files := resolveUpdatePaths(settings.Paths, cfg.Path(), cfg.Current().DataDir)
	return &updateFlow{
		version: version,
		files:   files,
		api:     api,
		checker: newUpdateChecker(cfg, api, cadence, files.cache, client, logger),
		logger:  logger,
		now:     time.Now,
	}
}

// registerUpdateRoutes mounts the panel's update endpoints.
func (s *Server) registerUpdateRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/admin/update", wrap(s.handleAdminUpdateGet))
	mux.Handle("POST /api/admin/update", wrap(s.handleAdminUpdatePost))
	mux.Handle("PUT /api/admin/update/settings", wrap(s.handleAdminUpdateSettings))
}

// StartUpdateChecks admits back the admin session that asked for an update
// before the last restart (now, synchronously: call it before the listener
// opens), then runs the release check on its own goroutine until ctx ends.
func (s *Server) StartUpdateChecks(ctx context.Context) {
	s.restoreUpdateSession()
	cancel := s.cfg.Subscribe(func(*config.Config) { s.updates.checker.nudge() })
	go func() {
		s.updates.checker.Run(ctx)
		cancel()
	}()
}

func (s *Server) handleAdminUpdateGet(w http.ResponseWriter, r *http.Request) {
	s.updates.checker.kick()
	writeJSON(w, http.StatusOK, s.updates.view())
}

// kick starts a read when the panel is asking and nothing is known yet (a
// first boot, or a check that failed), within the address's budget.
func (c *updateChecker) kick() {
	c.mu.Lock()
	cfg := c.cfg.Current()
	unknown := c.cache.Repo != cfg.UpdateRepo() || c.cache.CheckedAt.IsZero() || c.cache.Error != ""
	budget := c.now().Sub(c.cache.AttemptedAt) >= c.cadence.minGap
	c.mu.Unlock()
	if unknown && budget {
		c.nudge()
	}
}

func (s *Server) handleAdminUpdatePost(w http.ResponseWriter, r *http.Request) {
	v := s.updates.view()
	switch {
	case v.CantUpdate != "":
		writeError(w, http.StatusConflict, v.CantUpdate, "conflict_error")
		return
	case v.Pending:
		writeError(w, http.StatusConflict, "An update is already on its way.", "conflict_error")
		return
	case !v.HasUpdate:
		msg := "There is no newer release to install."
		switch {
		case !v.CheckEnabled:
			msg = "Update checks are off, so there is no newer release to install from here. Turn them on in Settings, or run `hangar update` in a terminal."
		case v.Checking:
			msg = "The newest release is being checked. Try again in a moment."
		case v.CheckError != "":
			msg = "The newest release is not known (" + v.CheckError + "). Try again in a few minutes."
		}
		writeError(w, http.StatusConflict, msg, "conflict_error")
		return
	}
	f := s.updates
	req := release.Request{ID: release.NewID(), RequestedAt: f.now().UTC(), From: f.version, To: v.Latest, Repo: s.cfg.Current().UpdateRepo()}
	if err := release.WriteRequest(f.files.flag, req); err != nil {
		s.logger.Warn("update_request_not_written", "reason", updateFileReason(err))
		writeError(w, http.StatusServiceUnavailable,
			"The update request could not be written. "+f.cant()+notWritten(err), "server_error")
		return
	}
	// The helper is started outright where the service may do that; the
	// flag stays for installs where only a path unit may.
	f.startHelper()
	// The restart ends every session; the one that asked is carried across
	// it, so the page that waits is also the page that sees the outcome.
	s.carryAdminSession(r)
	s.auditAdminChange(r, auditObjectUpdate, auditActionRequest, v.Latest)
	s.logger.Info("update_requested", "to", v.Latest, "from", f.version)
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": req.ID, "state": "requested", "to": v.Latest})
}

// startHelper starts the helper's unit outright, so a request does not
// wait on a path unit being alive to notice the flag. Where the service
// user may not start units (an install.sh box) systemd refuses, the flag
// is what starts the helper there, and the refusal is only kept for the
// case that nothing comes for the request at all.
func (f *updateFlow) startHelper() {
	unit := filepath.Base(f.files.helperSvc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, f.files.systemctl, "start", "--no-block", unit).Run()
	refusal := ""
	if err != nil {
		refusal = startRefusal(err, unit)
		f.logger.Warn("update_helper_not_started", "reason", startReason(err))
	} else {
		f.logger.Info("update_helper_started", "unit", unit)
	}
	f.mu.Lock()
	f.startErr = refusal
	f.mu.Unlock()
}

// startReason is the bounded reason for a log line: an exit status or
// not_run, never a path or systemd's prose.
func startReason(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return "exit_" + strconv.Itoa(ee.ExitCode())
	}
	return "not_run"
}

// startRefusal is the refusal in the panel's words. Exit 5 is systemd's
// "no such unit loaded"; anything else is most often a service user that
// may not start units, which an install.sh box expects.
func startRefusal(err error, unit string) string {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return "The panel could not run systemctl here."
	}
	if ee.ExitCode() == 5 {
		return "systemd has no " + unit + " loaded (its unit file is missing or was not daemon-reloaded)."
	}
	return "The service user may not start " + unit + " (systemctl exit " + strconv.Itoa(ee.ExitCode()) + "), which an install.sh box expects."
}

// notWritten names the two ways the flag write fails for the operator.
func notWritten(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return " (its runtime directory does not exist)"
	case errors.Is(err, os.ErrPermission):
		return " (the service has no write access to its runtime directory)"
	default:
		return ""
	}
}

// handleAdminUpdateSettings turns the release check on or off
// (updates.check). The raw config editor reaches the same key.
func (s *Server) handleAdminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Check *bool `json:"check"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 4<<10), &in); err != nil {
		return
	}
	if in.Check == nil {
		writeError(w, http.StatusBadRequest, "check: must be true or false", "invalid_request_error")
		return
	}
	before := s.cfg.Current().UpdateCheckEnabled()
	if _, err := s.cfg.Edit(func(c *config.Config) { c.SetUpdateCheck(*in.Check) }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	if before != *in.Check {
		s.auditAdminChange(r, auditObjectSettings, auditActionUpdate, "", "updates.check")
		s.logger.Info("update_check_setting", "enabled", *in.Check)
	}
	if *in.Check {
		s.updates.checker.kick()
	}
	writeJSON(w, http.StatusOK, map[string]any{"check": *in.Check})
}

// view is everything the panel knows about updates right now.
func (f *updateFlow) view() updateView {
	now := f.now()
	snap := f.checker.Snapshot()
	v := updateView{Current: f.version, CheckEnabled: snap.Enabled, Checking: snap.Checking}
	if snap.Enabled {
		v.Latest, v.CheckError = newerRelease(snap, f.version)
		if v.CheckError == "" {
			v.CheckError = snap.Err
		}
		if !snap.CheckedAt.IsZero() {
			v.CheckedAt = snap.CheckedAt.UTC().Format(time.RFC3339)
		}
	}
	v.HasUpdate = v.Latest != ""

	st, stErr := release.ReadStatus(f.files.status)
	flag, present := f.readFlag()
	running := stErr == nil && st.State == release.StateRunning
	if running && (now.Sub(st.StartedAt) > updateRunStale || st.StartedAt.After(now.Add(time.Minute))) {
		running = false
		st = neverFinished(st, now)
	}
	var last *release.Status
	if stErr == nil && st.State != release.StateRunning {
		last = st
	}
	if present && !running {
		// A request is waiting and no run is recorded: either the helper is
		// about to come, or nothing will (no path unit, or one that is not
		// running). After updateFlagStale it is the second.
		if now.Sub(flag.RequestedAt) > updateFlagStale || flag.RequestedAt.After(now.Add(time.Minute)) {
			_ = os.Remove(f.files.flag)
			present = false
			last = f.remember(&release.Status{
				ID: flag.ID, State: release.StateFailed,
				StartedAt: flag.RequestedAt, FinishedAt: now.UTC(),
				From: flag.From, To: flag.To,
				Error: f.notPickedUp(),
			}, now)
			f.logger.Warn("update_request_not_picked_up")
		}
	}
	if last == nil {
		last = f.recalled(now)
	}
	if running {
		v.Pending, v.PendingID, v.PendingState, v.PendingTo = true, st.ID, "running", st.To
	} else if present {
		v.Pending, v.PendingID, v.PendingState, v.PendingTo = true, flag.ID, "requested", flag.To
	}
	v.Last = last
	if v.HasUpdate {
		v.CantUpdate = f.cant()
		v.CanUpdate = v.CantUpdate == ""
	}
	return v
}

// readFlag is the request flag, if one is there. One that cannot be read is
// still a request (anything at that path is, for the helper too): it is
// reported with no id and the file's own time.
func (f *updateFlow) readFlag() (req *release.Request, present bool) {
	fi, err := os.Lstat(f.files.flag)
	if err != nil {
		return nil, false
	}
	r, err := release.ReadRequest(f.files.flag)
	if err != nil {
		r = &release.Request{RequestedAt: fi.ModTime()}
	}
	if r.RequestedAt.IsZero() {
		r.RequestedAt = fi.ModTime()
	}
	return r, true
}

// remember keeps an outcome the service observed itself, and returns it.
func (f *updateFlow) remember(st *release.Status, now time.Time) *release.Status {
	f.mu.Lock()
	f.note, f.noteAt = st, now
	f.mu.Unlock()
	return st
}

// recalled is that outcome while it is recent.
func (f *updateFlow) recalled(now time.Time) *release.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.note == nil || now.Sub(f.noteAt) > updateNoteTTL {
		return nil
	}
	return f.note
}

// cant is the one sentence that says why the panel cannot update this
// install, or "" when it can.
func (f *updateFlow) cant() string {
	if fi, err := os.Stat(f.files.systemd); err != nil || !fi.IsDir() {
		return "Hangar isn't running as a systemd service here, so it can't update itself. Run `hangar update` in a terminal instead."
	}
	if !isRegular(f.files.helperSvc) {
		return "This install has no update helper yet. Run `sudo hangar update` once in a terminal to add it."
	}
	if !dirWritable(f.files.flagDir) {
		return fmt.Sprintf("The service can't file an update request until it has been restarted once: `sudo systemctl restart %s`.", f.files.unit)
	}
	return f.pinned()
}

// pinned compares what the helper would install from (its unit file) with
// what the panel checked (the config and this process's environment). A
// difference is never resolved here: the panel says which command lines
// them up, because only root may pin the helper.
func (f *updateFlow) pinned() string {
	data, err := os.ReadFile(f.files.helperSvc)
	if err != nil {
		return ""
	}
	env := release.UnitEnvironment(string(data))
	helperRepo := env["HANGAR_REPO"]
	if helperRepo == "" {
		helperRepo = release.DefaultRepo
	}
	helperAPI := env["HANGAR_API"]
	if helperAPI == "" {
		helperAPI = release.DefaultAPI
	}
	repo := f.checker.cfg.Current().UpdateRepo()
	if repo != helperRepo {
		return fmt.Sprintf("The panel checks %s for releases, but this machine's updater is set to %s. Run `sudo HANGAR_REPO=%s hangar update` once to line them up.", repo, helperRepo, repo)
	}
	if f.api != helperAPI {
		return fmt.Sprintf("The panel checks a different GitHub API than this machine's updater (%s). Run `sudo HANGAR_API=%s hangar update` once to line them up.", helperAPI, f.api)
	}
	return ""
}

// notPickedUp is the answer to a request nothing came for.
func (f *updateFlow) notPickedUp() string {
	msg := "Nothing started the update."
	f.mu.Lock()
	refusal := f.startErr
	f.mu.Unlock()
	if refusal != "" {
		msg += " " + refusal
	}
	if reason := f.cant(); reason != "" {
		return msg + " " + reason
	}
	return msg + " Run `sudo hangar update` once in a terminal, then try again."
}

// neverFinished is a run recorded as started that never recorded an end.
func neverFinished(st *release.Status, now time.Time) *release.Status {
	out := *st
	out.State = release.StateFailed
	out.FinishedAt = now.UTC()
	out.RolledBack = false
	out.Error = fmt.Sprintf("The update started at %s and never finished. Run `sudo hangar update` in a terminal to see where it stands.",
		st.StartedAt.Local().Format("Jan 2, 15:04"))
	return &out
}

func isRegular(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// dirWritable is a real write in the directory, not a permission bit: the
// service runs under ProtectSystem=strict, where /run is read-only except
// for the runtime directory systemd gives it.
func dirWritable(dir string) bool {
	probe := filepath.Join(dir, ".hangar-update-probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

// updateFileReason is the bounded reason for a log line (never a path).
func updateFileReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	case errors.Is(err, os.ErrNotExist):
		return "missing_directory"
	default:
		return "write_failed"
	}
}

// ---- the admin session across the update's restart ----

// sessionCarry is data_dir/update-session.json: one live admin session, for
// the one restart an update is.
type sessionCarry struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires"`
}

// carryAdminSession keeps the session that asked for an update, so the page
// that waits for the restart is still signed in when the new version
// answers. Only that session, only until the expiry it already had.
func (s *Server) carryAdminSession(r *http.Request) {
	cookie, err := r.Cookie(auth.AdminSessionCookie)
	if err != nil {
		return
	}
	exp, ok := s.sessions.Expiry(cookie.Value)
	if !ok {
		return
	}
	data, err := json.Marshal(sessionCarry{Token: cookie.Value, Expires: exp})
	if err != nil {
		return
	}
	if err := release.WriteFileAtomic(s.updates.files.session, data, 0o600); err != nil {
		s.logger.Warn("update_session_not_carried", "reason", updateFileReason(err))
	}
}

// restoreUpdateSession reads the carried session back once, at boot, and
// deletes the file whatever it held.
func (s *Server) restoreUpdateSession() {
	path := s.updates.files.session
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var carry sessionCarry
	if json.Unmarshal(data, &carry) != nil {
		return
	}
	now := s.updates.now()
	// never past the expiry it had, and never one a corrupt file invents
	if !carry.Expires.After(now) || carry.Expires.After(now.Add(auth.AdminSessionTTL+time.Minute)) {
		return
	}
	s.sessions.Restore(carry.Token, carry.Expires)
	s.logger.Debug("update_session_restored")
}
