package main

// `hangar update` — self-update from GitHub releases with a health-checked
// swap and automatic rollback. Every step is printed in plain words:
//
//	1. put the panel's update helper in place (two systemd units)
//	2. ask the GitHub API for the newest release of HANGAR_REPO
//	3. if newer than this binary, download the matching asset and
//	   sha256sums by their API URLs (never a browser URL)
//	4. require a stable vX.Y.Z tag and a matching SHA-256
//	5. swap the binary atomically (temp file + rename, old one backed up)
//	6. restart the systemd unit with a 30s budget
//	7. poll GET /health for 30s and, when it is local, require the
//	   deployed version to be the tag we installed
//	8. on failure restore the previous binary, restart, confirm health and
//	   exit nonzero
//
// With --requested (internal) it is that helper itself: the unit the panel's
// Update button starts. It consumes the request flag, records the run in a
// status file the panel reads, and runs the same update.
//
// Environment overrides (tests + exotic setups):
//
//	HANGAR_REPO        GitHub repo             (default imluckii/hangar)
//	HANGAR_API         GitHub API base URL     (default https://api.github.com)
//	HANGAR_UNIT        systemd unit to restart (default: probe "hangar")
//	HANGAR_HEALTH_URL  health endpoint         (default: derived from the
//	                                        unit's config server.bind)
//	GITHUB_TOKEN       read access while the repo is private

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/imluckii/hangar/internal/release"
)

const (
	defaultGHAPI = release.DefaultAPI
	defaultRepo  = release.DefaultRepo
)

// Timeouts are variables so tests can shrink them instead of sleeping.
var (
	metadataTimeout          = 15 * time.Second
	assetTimeout             = 90 * time.Second
	restartTimeout           = 30 * time.Second
	healthWait               = 30 * time.Second
	healthPollInterval       = time.Second
	maxAssetBytes      int64 = 256 << 20 // a release binary is ~20-40 MB
	minAssetBytes      int64 = 1 << 20   // smaller than this is not a binary
)

// updateInvocation is `hangar update` as asked: the public command, or the
// helper's own internal form.
type updateInvocation struct {
	Force     bool
	Requested bool
	// Unit, Status and Flag are the internal form's three paths.
	Unit, Status, Flag string
}

// errUpdateNeedsRoot is not a refusal: the caller re-executes under sudo.
var errUpdateNeedsRoot = errors.New("hangar update needs root")

// parseUpdateInvocation reads the command line and refuses what must never
// run: the internal form from a plain shell (non-root, or without every
// path), and a positional argument nobody defined. euid is the caller's
// effective uid, so the rule is testable without being another user.
func parseUpdateInvocation(args []string, euid int) (*updateInvocation, error) {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	force := fs.Bool("force", false, "reinstall the newest release even when this binary is already on it")
	requested := fs.Bool("requested", false, "internal: run as the update helper for the request a panel left")
	reqUnit := fs.String("unit", "", "internal: the systemd unit the request is for")
	reqStatus := fs.String("status", "", "internal: the status file to report to")
	reqFlag := fs.String("flag", "", "internal: the request flag to consume")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	internal := *reqUnit != "" || *reqStatus != "" || *reqFlag != ""
	if fs.NArg() != 0 || (internal && !*requested) {
		return nil, errors.New("usage: hangar update [--force]")
	}
	if *requested && (*reqUnit == "" || *reqStatus == "" || *reqFlag == "") {
		return nil, errors.New("--requested needs --unit, --status and --flag")
	}
	if euid != 0 {
		if *requested {
			return nil, errors.New("--requested is run by hangar-update.service, as root")
		}
		// Swapping the binary and restarting the unit need root; the caller
		// re-executes under sudo so `hangar update` works from an ssh shell.
		return nil, errUpdateNeedsRoot
	}
	return &updateInvocation{
		Force:     *force,
		Requested: *requested,
		Unit:      *reqUnit,
		Status:    *reqStatus,
		Flag:      *reqFlag,
	}, nil
}

// cmdUpdate is `hangar update`: as root it puts the panel's update helper in
// place (the root oneshot the dashboard's Update button starts), then
// installs the newest release. With --requested it is that helper itself.
func cmdUpdate(args []string) error {
	inv, err := parseUpdateInvocation(args, os.Geteuid())
	if errors.Is(err, errUpdateNeedsRoot) {
		return reexecSudo(append([]string{"update"}, args...)...)
	}
	if err != nil {
		return err
	}
	force, requested := inv.Force, inv.Requested
	reqUnit, reqStatus, reqFlag := inv.Unit, inv.Status, inv.Flag
	if requested {
		return runRequestedUpdate(reqUnit, reqStatus, reqFlag, force, requestedOptions{
			Out: os.Stdout,
			Cat: func(unit string) (string, error) {
				return systemctlCat(unit)
			},
			Restart: func(ctx context.Context, unit string) error {
				return systemctlContext(ctx, "restart", unit)
			},
			WaitHealth:      waitHealthyVersion,
			VerifyCandidate: verifyCandidateVersion,
			Repo:            envOr("HANGAR_REPO", defaultRepo),
			API:             envOr("HANGAR_API", defaultGHAPI),
			Token:           os.Getenv("GITHUB_TOKEN"),
			Self:            selfPath(),
		})
	}

	self, err := currentExecutable()
	if err != nil {
		return err
	}
	unit, content, err := detectUnit()
	if err != nil {
		return err
	}
	rt := updateRuntime{
		Repo:        envOr("HANGAR_REPO", defaultRepo),
		API:         envOr("HANGAR_API", defaultGHAPI),
		Token:       os.Getenv("GITHUB_TOKEN"),
		Force:       force,
		Self:        self,
		Unit:        unit,
		UnitContent: content,
		HealthURL:   healthURL(content),
		Out:         os.Stdout,
		result:      &updateResult{},
	}
	rt.LocalHealth = isLocalHealthURL(rt.HealthURL)
	rt.Restart = func(ctx context.Context, unit string) error {
		return systemctlContext(ctx, "restart", unit)
	}
	rt.WaitHealth = waitHealthyVersion

	// One updater at a time: the terminal and the panel must not race each
	// other to the same binary. With a unit the lock sits beside its status
	// file, where the helper's sandbox can reach it too; without one (a
	// foreground process, a dev box) it sits beside the binary itself.
	lockPath := lockPathBesideBinary(self)
	if unit != "" {
		if beside := updateLockPath(release.StatusPath(configPathForUnit(content))); dirExists(filepath.Dir(beside)) {
			lockPath = beside
		}
	}
	unlock, err := lockUpdate(lockPath)
	if err != nil {
		return err
	}
	defer unlock()

	// The helper is what lets the panel ask for the next update. It goes in
	// here because this command already restarts the unit as root; an
	// install that cannot take it still gets its update.
	var helper *updateHelper
	if unit != "" {
		if helper, err = ensureUpdateHelper(unit, content, os.Stdout); err != nil {
			fmt.Fprintf(os.Stdout, "!! the panel's update helper was not installed: %v\n", err)
			fmt.Fprintln(os.Stdout, "   (the update itself continues; the panel's Update button says what to run)")
			helper = nil
		}
	}
	err = runUpdate(rt)
	// A unit that just gained its runtime directory needs one restart before
	// the service can write its update request; a run that swapped nothing
	// did not restart it.
	if err == nil && helper != nil && helper.DropIn != "" && !rt.result.Switched {
		fmt.Fprintf(os.Stdout, ">> restarting %s so it can take update requests\n", unit)
		if err := systemctl("restart", unit); err != nil {
			return err
		}
	}
	return err
}

// selfPath is this binary's real path, or "" when it cannot be found.
func selfPath() string {
	self, err := currentExecutable()
	if err != nil {
		return ""
	}
	return self
}

// updateResult is what runUpdate did, for the status the helper reports.
type updateResult struct {
	To         string // the release it set out to install
	Switched   bool   // the binary was replaced and the unit restarted
	RolledBack bool   // a failed run put the previous binary back
}

// requestedOptions is what a requested run takes from systemd and from its
// caller: the unit file supplies the real ones, tests their own.
type requestedOptions struct {
	Out io.Writer
	// Cat returns the main unit's content.
	Cat func(unit string) (string, error)
	// Restart, WaitHealth and VerifyCandidate default as runUpdate's do.
	Restart         func(ctx context.Context, unit string) error
	WaitHealth      func(ctx context.Context, url string, timeout time.Duration, wantVersion string) error
	VerifyCandidate func(data []byte, wantTag string) error
	// Repo, API and Token are the helper's own environment: the only place a
	// requested run takes them from.
	Repo, API, Token string
	Self             string
}

// runRequestedUpdate is the root oneshot behind the panel's Update button:
// consume the request flag, record the run in the status file, and run the
// same update the terminal runs. The release comes from the helper's own
// environment (HANGAR_REPO, HANGAR_API, GITHUB_TOKEN) or the built-in
// defaults, never from the flag or from config.yaml: both are writable by
// the service user, who must not be able to choose what root installs.
func runRequestedUpdate(unitName, statusPath, flagPath string, force bool, opts requestedOptions) error {
	if unitName == "" || statusPath == "" || flagPath == "" {
		return errors.New("--requested needs --unit, --status and --flag")
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	unlock, err := lockUpdate(updateLockPath(statusPath))
	if err != nil {
		// Another updater holds the lock: the request is left for it to be
		// answered when that run is over. Anything else (nowhere to lock,
		// nowhere to record) takes the request away, so a directory event
		// cannot start a run that fails the same way again and again.
		if !errors.Is(err, errUpdateLocked) {
			_ = os.Remove(flagPath)
		}
		return err
	}
	defer unlock()

	// Lstat: whatever stands at that path is the request (a symlink to
	// somewhere else included), and its own time is the request's.
	fi, err := os.Lstat(flagPath)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(out, "no update request at %s\n", flagPath)
		return nil
	}
	if err != nil {
		return err
	}
	req, reqErr := release.ReadRequest(flagPath)
	if reqErr != nil {
		// Anything at that path is a request: a plain `touch` is how an
		// operator without the panel asks too. Its content is not trusted
		// either way.
		fmt.Fprintf(out, "!! %v — running it as a plain request\n", reqErr)
		req = &release.Request{ID: release.NewID(), RequestedAt: fi.ModTime()}
	}
	if req.RequestedAt.IsZero() {
		req.RequestedAt = fi.ModTime()
	}
	// A request nobody came for is dropped, not run hours later as a
	// surprise: the panel has already reported it as never picked up.
	if age := time.Since(req.RequestedAt); age > release.MaxRequestAge || age < -time.Minute {
		_ = os.Remove(flagPath)
		fmt.Fprintf(out, "update request %s is %s old — dropped\n", req.ID, age.Round(time.Second))
		return nil
	}
	// The previous run's record says whether one is still going, and spaces
	// runs out: a flag written in a loop must not loop the service.
	if prev, err := release.ReadStatus(statusPath); err == nil {
		switch {
		case prev.State == release.StateRunning && time.Since(prev.StartedAt) < release.MaxRequestAge:
			_ = os.Remove(flagPath)
			fmt.Fprintf(out, "an update started %s ago is still recorded as running — request %s dropped\n",
				time.Since(prev.StartedAt).Round(time.Second), req.ID)
			return nil
		case time.Since(prev.StartedAt) < release.MinRunGap:
			// Taken, and answered: the panel that asked sees why nothing ran.
			_ = os.Remove(flagPath)
			now := time.Now().UTC()
			reason := fmt.Sprintf("An update ran %s ago; wait a minute, then ask again.", time.Since(prev.StartedAt).Round(time.Second))
			st := release.Status{ID: req.ID, State: release.StateFailed, StartedAt: now, FinishedAt: now, Error: reason}
			if err := release.WriteStatus(statusPath, st); err != nil {
				fmt.Fprintf(out, "!! could not record why request %s was dropped: %v\n", req.ID, err)
			}
			fmt.Fprintf(out, "%s — request %s dropped\n", reason, req.ID)
			return nil
		}
	}

	unit := unitBaseName(unitName)
	cat := opts.Cat
	if cat == nil {
		cat = func(string) (string, error) { return "", errors.New("no unit to read") }
	}
	content, err := cat(unit)
	if err != nil {
		_ = os.Remove(flagPath)
		return fmt.Errorf("unit %s is not a known systemd unit: %w", unit, err)
	}
	// Running comes first, the flag goes second: at every instant either the
	// flag or the status says a request is in flight.
	st := release.Status{ID: req.ID, State: release.StateRunning, StartedAt: time.Now().UTC(), From: version}
	if err := release.WriteStatus(statusPath, st); err != nil {
		_ = os.Remove(flagPath)
		return fmt.Errorf("record the start of the update in %s: %w", statusPath, err)
	}
	if err := os.Remove(flagPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("consume the update request %s: %w", flagPath, err)
	}
	fmt.Fprintf(out, ">> update requested from the panel at %s\n", req.RequestedAt.Local().Format(time.RFC3339))

	tail := &release.Tail{}
	rt := updateRuntime{
		Repo:            orDefault(opts.Repo, defaultRepo),
		API:             orDefault(opts.API, defaultGHAPI),
		Token:           opts.Token,
		Force:           force,
		Self:            opts.Self,
		Unit:            unit,
		UnitContent:     content,
		HealthURL:       healthURL(content),
		Out:             io.MultiWriter(out, tail),
		Restart:         opts.Restart,
		WaitHealth:      opts.WaitHealth,
		VerifyCandidate: opts.VerifyCandidate,
		Requested:       true,
		result:          &updateResult{},
	}
	rt.LocalHealth = isLocalHealthURL(rt.HealthURL)
	return finishStatus(statusPath, st, rt, tail, runUpdate(rt))
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// finishStatus records how a requested update ended: the release it aimed
// for, what /health answers now, and why it failed if it did. A status that
// cannot be written is reported, but the run's own outcome is the answer.
func finishStatus(statusPath string, st release.Status, rt updateRuntime, tail *release.Tail, runErr error) error {
	st.FinishedAt = time.Now().UTC()
	st.To = rt.result.To
	st.Log = tail.String()
	if rt.LocalHealth && rt.Unit != "" {
		if _, deployed, err := probeHealthVersion(context.Background(), &http.Client{Timeout: 2 * time.Second}, rt.HealthURL); err == nil {
			st.Version = deployed
		}
	}
	switch {
	case runErr == nil:
		st.State = release.StateDone
		if st.Version == "" {
			st.Version = rt.result.To
		}
		fmt.Fprintf(rt.Out, ">> update to %s finished; /health answers %s\n", orUnknown(st.To), orUnknown(st.Version))
	case rt.result.RolledBack:
		st.State = release.StateFailed
		st.RolledBack = true
		st.Error = runErr.Error()
		fmt.Fprintf(rt.Out, "!! update to %s failed and the previous version was restored: %v\n", orUnknown(st.To), runErr)
	default:
		st.State = release.StateFailed
		st.Error = runErr.Error()
		fmt.Fprintf(rt.Out, "!! update to %s failed; nothing was changed: %v\n", orUnknown(st.To), runErr)
	}
	if err := release.WriteStatus(statusPath, st); err != nil {
		fmt.Fprintf(rt.Out, "!! could not record the outcome in %s: %v\n", statusPath, err)
		if runErr == nil {
			return err
		}
	}
	return runErr
}

func orUnknown(s string) string {
	if s == "" {
		return "(no release)"
	}
	return s
}

// errUpdateLocked is the one lock failure that is not a fault: another
// updater is running.
var errUpdateLocked = errors.New("another hangar update is already running")

// updateLockPath is the updater's lock for a unit: beside the status file,
// inside the state directory both the terminal and the helper's sandbox can
// write to.
func updateLockPath(statusPath string) string {
	return filepath.Join(filepath.Dir(statusPath), ".hangar-update.lock")
}

// lockPathBesideBinary is the lock when there is no unit or no state
// directory: next to the binary being replaced, wherever that is.
func lockPathBesideBinary(bin string) string {
	return filepath.Join(filepath.Dir(bin), ".hangar-update.lock")
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// lockUpdate holds an exclusive advisory lock until the caller unlocks, so
// the terminal and the panel's helper never update the same binary at once.
// Nothing is written: the file is only locked. It is opened without
// following a symlink, as its directory belongs to the service user.
//
// The file outlives the run by design. Only the kernel's lock is held, it is
// released when the process exits however it exits, and no later run is
// blocked by the file's presence; only `hangar uninstall` removes it. A
// checkout that ran an update from its root therefore shows
// .hangar-update.lock sitting there, which .gitignore expects.
func lockUpdate(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the update lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w (lock %s)", errUpdateLocked, path)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// updateRuntime carries everything runUpdate needs, including the seams
// tests use in place of systemd and a live service.
type updateRuntime struct {
	Repo        string
	API         string
	Token       string
	Force       bool
	Self        string
	Unit        string
	UnitContent string
	HealthURL   string
	LocalHealth bool
	HealthWait  time.Duration
	Out         io.Writer
	// Restart and WaitHealth default to systemd/HTTP when nil.
	Restart    func(ctx context.Context, unit string) error
	WaitHealth func(ctx context.Context, url string, timeout time.Duration, wantVersion string) error
	// VerifyCandidate defaults to running the downloaded binary's
	// `version`; tests may replace it.
	VerifyCandidate func(data []byte, wantTag string) error
	// Requested marks the helper's run (the panel's Update button): its
	// outcome is reported in a status file, and a binary already on the
	// newest release still gets the service restarted onto it.
	Requested bool
	// result, when set, receives what the run did.
	result *updateResult
}

func runUpdate(rt updateRuntime) error {
	out := rt.Out
	if out == nil {
		out = io.Discard
	}
	if rt.HealthWait == 0 {
		rt.HealthWait = healthWait
	}
	if rt.Restart == nil {
		rt.Restart = func(ctx context.Context, unit string) error {
			return systemctlContext(ctx, "restart", unit)
		}
	}
	if rt.WaitHealth == nil {
		rt.WaitHealth = waitHealthyVersion
	}
	if rt.VerifyCandidate == nil {
		rt.VerifyCandidate = verifyCandidateVersion
	}

	base, err := parseAPIOrigin(rt.API)
	if err != nil {
		return err
	}
	client := &apiClient{base: base, token: rt.Token, http: newAPIHTTPClient(base)}

	fmt.Fprintf(out, ">> checking %s for the latest release\n", rt.Repo)
	rel, err := fetchLatestRelease(context.Background(), client, rt.Repo)
	if err != nil {
		return err
	}
	if err := validateReleaseTag(rel.TagName); err != nil {
		return err
	}
	fmt.Fprintf(out, "   latest release: %s   this binary: %s\n", rel.TagName, displayVersion())
	if rt.result != nil {
		rt.result.To = rel.TagName
	}
	if !rt.Force && !isNewerTag(rel.TagName, version) {
		fmt.Fprintln(out, ">> already up to date — nothing to download")
		return rt.restartOntoInstalled(out, rel.TagName)
	}

	asset := pickAsset(rel, runtime.GOOS, runtime.GOARCH)
	if asset == nil {
		return fmt.Errorf("release %s has no binary for %s/%s (expected an asset named %q) — publish one with `make release`",
			rel.TagName, runtime.GOOS, runtime.GOARCH, assetName(rel.TagName, runtime.GOOS, runtime.GOARCH))
	}
	sumsAsset := findSumAsset(rel)
	if sumsAsset == nil {
		return fmt.Errorf("release %s has no sha256sums asset — refusing to install an unverified binary", rel.TagName)
	}

	fmt.Fprintln(out, ">> fetching sha256sums")
	sumsData, err := client.downloadAsset(context.Background(), rt.Repo, sumsAsset, assetTimeout)
	if err != nil {
		return err
	}
	sums, err := parseSums(sumsData)
	if err != nil {
		return fmt.Errorf("release %s has an unusable sha256sums asset: %w", rel.TagName, err)
	}
	wantSum, ok := sums[asset.Name]
	if !ok {
		return fmt.Errorf("sha256sums has no entry for %s — refusing an unverified binary", asset.Name)
	}

	fmt.Fprintf(out, ">> downloading %s\n", asset.Name)
	data, err := client.downloadAsset(context.Background(), rt.Repo, asset, assetTimeout)
	if err != nil {
		return err
	}
	if err := checkAssetSize(asset, int64(len(data))); err != nil {
		return err
	}
	if !verifySum(data, wantSum) {
		return fmt.Errorf("checksum mismatch for %s — keeping the current binary", asset.Name)
	}
	fmt.Fprintln(out, "   checksum ok")
	if err := rt.VerifyCandidate(data, rel.TagName); err != nil {
		return fmt.Errorf("downloaded %s is not the expected release: %w — keeping the current binary", asset.Name, err)
	}
	fmt.Fprintln(out, "   version ok")

	// Update the binary the UNIT runs, not whichever copy was invoked —
	// swapping the wrong one would "succeed" and change nothing.
	target := rt.Self
	if rt.UnitContent != "" {
		if bin := parseUnitExecStartBinary(rt.UnitContent); bin != "" && bin != rt.Self {
			fmt.Fprintf(out, ">> unit runs %s — updating that binary (not %s)\n", bin, rt.Self)
			target = bin
		}
	}
	fmt.Fprintf(out, ">> updating %s\n", target)
	backup, err := backupBinary(target)
	if err != nil {
		return fmt.Errorf("update aborted before replacing %s: %w", target, err)
	}
	if err := installBinary(target, data); err != nil {
		return fmt.Errorf("update aborted: could not replace %s (backup at %s): %w", target, backup, err)
	}
	fmt.Fprintf(out, "   binary swapped (previous version kept at %s)\n", backup)
	if rt.result != nil {
		rt.result.Switched = true
	}

	if rt.Unit == "" {
		fmt.Fprintln(out, ">> no systemd unit found — binary updated; restart hangar yourself to run it")
		return nil
	}
	fmt.Fprintf(out, ">> restarting %s\n", rt.Unit)
	restartCtx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	err = rt.Restart(restartCtx, rt.Unit)
	cancel()
	if err != nil {
		fmt.Fprintln(out, "!! restart failed — rolling back")
		return rollbackUpdate(rt, target, backup, rel.TagName, fmt.Errorf("restart %s: %w", rt.Unit, err))
	}
	wantVersion := ""
	if rt.LocalHealth {
		wantVersion = rel.TagName
		fmt.Fprintf(out, ">> waiting for %s to answer 200 as %s\n", rt.HealthURL, rel.TagName)
	} else {
		fmt.Fprintf(out, ">> waiting for %s to answer 200\n", rt.HealthURL)
	}
	if err := rt.WaitHealth(context.Background(), rt.HealthURL, rt.HealthWait, wantVersion); err != nil {
		fmt.Fprintf(out, "!! %v — rolling back to %s\n", err, version)
		return rollbackUpdate(rt, target, backup, rel.TagName, err)
	}
	fmt.Fprintf(out, ">> update complete: now running %s\n", rel.TagName)
	_ = os.Remove(backup)
	return nil
}

// rollbackUpdate restores the pre-update binary, restarts the unit and
// confirms health. Every failure names both the live and backup paths. A
// successful restore still returns an error: the update failed.
func rollbackUpdate(rt updateRuntime, target, backup, tag string, cause error) error {
	out := rt.Out
	if out == nil {
		out = io.Discard
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		return fmt.Errorf("rollback failed: cannot read backup %s (the new binary is at %s): %w — restore the previous binary manually or reinstall", backup, target, err)
	}
	if err := installBinary(target, data); err != nil {
		return fmt.Errorf("rollback failed: restore %s from %s: %w (service may be down)", target, backup, err)
	}
	fmt.Fprintln(out, "   previous binary restored")
	if rt.result != nil {
		rt.result.RolledBack = true
	}
	if rt.Unit == "" {
		return fmt.Errorf("update aborted: %v (previous binary restored to %s; backup kept at %s)", cause, target, backup)
	}
	restartCtx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	err = rt.Restart(restartCtx, rt.Unit)
	cancel()
	if err != nil {
		return fmt.Errorf("rollback: restart %s failed: %w (binary restored from %s to %s; backup kept)", rt.Unit, err, backup, target)
	}
	if err := rt.WaitHealth(context.Background(), rt.HealthURL, rt.HealthWait, ""); err != nil {
		return fmt.Errorf("rollback finished but health still fails: %w (binary restored from %s to %s; backup kept — check `hangar logs`)", err, backup, target)
	}
	fmt.Fprintf(out, ">> rolled back to the previous version; the service is healthy again (backup kept at %s)\n", backup)
	return fmt.Errorf("update aborted: %v — restored the previous version to %s", cause, target)
}

// restartOntoInstalled is the requested run's answer to "already up to
// date": the panel asked because the service was behind the release on
// disk (a run cut short after its swap). Restart the unit onto what is
// installed and wait for it, exactly as a swap would have.
func (rt updateRuntime) restartOntoInstalled(out io.Writer, tag string) error {
	if !rt.Requested || rt.Unit == "" || !rt.LocalHealth || rt.WaitHealth == nil {
		return nil
	}
	_, deployed, err := probeHealthVersion(context.Background(), &http.Client{Timeout: 2 * time.Second}, rt.HealthURL)
	if err == nil && deployed == version {
		fmt.Fprintln(out, "   the service already runs this release")
		return nil
	}
	fmt.Fprintf(out, ">> the service does not run %s yet — restarting %s onto it\\n", version, rt.Unit)
	restartCtx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	err = rt.Restart(restartCtx, rt.Unit)
	cancel()
	if err != nil {
		return fmt.Errorf("restart %s: %w", rt.Unit, err)
	}
	if rt.result != nil {
		rt.result.Switched = true
	}
	if err := rt.WaitHealth(context.Background(), rt.HealthURL, rt.HealthWait, version); err != nil {
		return fmt.Errorf("the service did not come back as %s: %w", version, err)
	}
	return nil
}

// ---- GitHub release API (stdlib JSON, no deps) ----

type releaseAsset struct {
	Name string `json:"name"`
	// URL is the API asset endpoint (api.github.com/repos/.../assets/<id>),
	// fetched with Accept: application/octet-stream. Browser downloads do
	// not work for private releases.
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

type releaseInfo struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

// apiClient authenticates only to the configured API origin; redirects off
// that origin are followed without the token.
type apiClient struct {
	base  *url.URL
	token string
	http  *http.Client
}

func newAPIHTTPClient(base *url.URL) *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !sameOrigin(req.URL, base) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

// sameOrigin, parseAPIOrigin and isLoopbackURL are the release package's
// origin rules (https, or loopback http for tests), shared with the panel's
// update check so the two cannot drift.
func sameOrigin(a, b *url.URL) bool { return release.SameOrigin(a, b) }

func parseAPIOrigin(raw string) (*url.URL, error) { return release.ParseAPIOrigin(raw) }

func isLoopbackURL(u *url.URL) bool { return release.IsLoopbackURL(u) }

// validateAssetURL refuses an asset URL that leaves the configured API
// origin or the configured repo's asset path.
func validateAssetURL(base *url.URL, repo, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("asset URL %q is not a URL: %w", raw, err)
	}
	if !sameOrigin(u, base) {
		return nil, fmt.Errorf("asset URL %s is not on the configured API origin %s — refusing to fetch it", u, base)
	}
	wantPrefix := strings.TrimSuffix(base.Path, "/") + "/repos/" + repo + "/releases/assets/"
	if !strings.HasPrefix(u.Path, wantPrefix) {
		return nil, fmt.Errorf("asset URL %s is outside %s — refusing to fetch it", u, wantPrefix)
	}
	return u, nil
}

func (c *apiClient) get(ctx context.Context, endpoint *url.URL, accept string, timeout time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	// The caller owns the response body until close; the cancel must live
	// as long as the body is being read, so it is attached to the request
	// context and released by the caller via resp.Body.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "hangar-updater")
	if c.token != "" && sameOrigin(endpoint, c.base) {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("timed out after %s contacting %s", timeout, endpoint)
		}
		return nil, fmt.Errorf("could not reach %s: %w", endpoint, err)
	}
	// Wrap the body so the timeout context is cancelled on close.
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// fetchLatestRelease asks the API for the newest published release of repo.
func fetchLatestRelease(ctx context.Context, client *apiClient, repo string) (*releaseInfo, error) {
	endpoint := *client.base
	endpoint.Path = strings.TrimSuffix(client.base.Path, "/") + "/repos/" + repo + "/releases/latest"
	resp, err := client.get(ctx, &endpoint, "application/vnd.github+json", metadataTimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, releaseHTTPError(resp, endpoint.String(), repo, body)
	}
	var rel releaseInfo
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("decode the release reply from %s: %w", endpoint.String(), err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("%s returned a release with no tag_name", endpoint.String())
	}
	return &rel, nil
}

// releaseHTTPError is the release package's reading of GitHub's status
// codes, shared with the panel's update check.
func releaseHTTPError(resp *http.Response, endpoint, repo string, body []byte) error {
	return release.HTTPError(resp, endpoint, repo, body)
}

// downloadAsset fetches one release asset by its API URL with the
// octet-stream media type.
func (c *apiClient) downloadAsset(ctx context.Context, repo string, asset *releaseAsset, timeout time.Duration) ([]byte, error) {
	endpoint, err := validateAssetURL(c.base, repo, asset.URL)
	if err != nil {
		return nil, err
	}
	resp, err := c.get(ctx, endpoint, "application/octet-stream", timeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, releaseHTTPError(resp, endpoint.String(), repo, nil)
	}
	if resp.ContentLength > maxAssetBytes {
		return nil, fmt.Errorf("asset %s is %d bytes, above the %d byte limit — refusing the download", asset.Name, resp.ContentLength, maxAssetBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	if int64(len(data)) > maxAssetBytes {
		return nil, fmt.Errorf("asset %s exceeds the %d byte limit — download truncated", asset.Name, maxAssetBytes)
	}
	return data, nil
}

func checkAssetSize(asset *releaseAsset, got int64) error {
	if got < minAssetBytes {
		return fmt.Errorf("downloaded %s is only %d bytes — not a plausible binary; keeping the current one", asset.Name, got)
	}
	if asset.Size > 0 && got != asset.Size {
		return fmt.Errorf("downloaded %s is %d bytes but the release metadata says %d — refusing a truncated asset", asset.Name, got, asset.Size)
	}
	return nil
}

// assetName is the release binary naming scheme shared by Makefile and
// install.sh: hangar_<tag>_<goos>_<goarch>.
func assetName(tag, goos, goarch string) string {
	return fmt.Sprintf("hangar_%s_%s_%s", tag, goos, goarch)
}

// pickAsset finds this platform's binary in the release, nil when absent.
func pickAsset(rel *releaseInfo, goos, goarch string) *releaseAsset {
	want := assetName(rel.TagName, goos, goarch)
	for i := range rel.Assets {
		if rel.Assets[i].Name == want {
			return &rel.Assets[i]
		}
	}
	return nil
}

// findSumAsset finds the "sha256sums" asset (`make release` generates it).
func findSumAsset(rel *releaseInfo) *releaseAsset {
	for i := range rel.Assets {
		if rel.Assets[i].Name == "sha256sums" {
			return &rel.Assets[i]
		}
	}
	return nil
}

// parseSums parses a sha256sum-style file strictly: one entry per name,
// 64 hex characters, no paths. Duplicate or malformed entries are refused
// rather than silently ignored.
func parseSums(data []byte) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("line %d is not '<sha256>  <name>'", i+1)
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("line %d has an invalid sha256 %q", i+1, fields[0])
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("line %d names an untrusted path %q", i+1, fields[1])
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate checksum entries for %s", name)
		}
		out[name] = sum
	}
	if len(out) == 0 {
		return nil, errors.New("the file has no checksum entries")
	}
	return out, nil
}

// verifySum reports whether data's sha256 matches want (a lowercase hex
// digest from parseSums).
func verifySum(data []byte, want string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == strings.ToLower(want)
}

// validateReleaseTag refuses git-describe strings and overridden versions.
func validateReleaseTag(tag string) error { return release.Validate(tag) }

// verifyCandidateVersion runs the downloaded binary's `version` before it
// replaces anything, so a mislabelled asset fails while the old binary is
// still in place.
func verifyCandidateVersion(data []byte, wantTag string) error {
	dir, err := os.MkdirTemp("", "hangar-candidate-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "hangar")
	if err := os.WriteFile(path, data, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("it did not run (`version`): %v (%s)", err, firstLine(string(out)))
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return fmt.Errorf("`version` printed %q", strings.TrimSpace(string(out)))
	}
	if fields[1] != wantTag {
		return fmt.Errorf("it reports version %s, want %s", fields[1], wantTag)
	}
	return nil
}

// isNewerTag reports whether latest > current (release.IsNewer: componentwise
// vX.Y.Z, any different release for an odd build).
func isNewerTag(latest, current string) bool { return release.IsNewer(latest, current) }

// isLocalHealthURL reports whether the health endpoint is on this machine,
// which is when the /health version is meaningful to compare.
func isLocalHealthURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return isLoopbackURL(u)
}

// waitHealthyVersion polls url until it answers 200 (and, when wantVersion
// is set, reports that version) or the timeout passes. Each attempt has its
// own short request timeout.
func waitHealthyVersion(ctx context.Context, url string, timeout time.Duration, wantVersion string) error {
	deadlineCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	lastErr := errors.New("no answer yet")
	for {
		status, deployed, err := probeHealthVersion(deadlineCtx, client, url)
		switch {
		case err != nil:
			lastErr = err
		case status != http.StatusOK:
			lastErr = fmt.Errorf("answered %d", status)
		case wantVersion != "" && deployed != wantVersion:
			lastErr = fmt.Errorf("answered 200 as version %q, want %q", deployed, wantVersion)
		default:
			return nil
		}
		select {
		case <-deadlineCtx.Done():
			return fmt.Errorf("%s: %w (waited %s)", url, lastErr, timeout)
		case <-time.After(healthPollInterval):
		}
	}
}

func probeHealthVersion(ctx context.Context, client *http.Client, url string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, "", nil
	}
	var health struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		// A non-JSON 200 still proves liveness; only a version comparison
		// needs the body.
		return resp.StatusCode, "", nil
	}
	if health.Status != "" && health.Status != "ok" {
		return resp.StatusCode, "", fmt.Errorf("health reports status %q", health.Status)
	}
	return resp.StatusCode, health.Version, nil
}
