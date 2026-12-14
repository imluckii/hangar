package main

// The panel's update helper: two systemd units that let the dashboard's
// Update button start the same `hangar update` the terminal runs, without
// the service ever holding root.
//
//	hangar-update.path     PathExists=/run/hangar/update-request
//	hangar-update.service  a root oneshot: hangar update --requested ...
//
// The service (unprivileged, hardened) writes one file, the request flag,
// in a runtime directory systemd gives it. Everything privileged (the
// binary swap, the restart) stays with root and is started by systemd: no
// polkit, no sudo, no setuid binary.
//
// `hangar service install` writes the helper for a fresh install and
// install.sh; `hangar update` writes it for an install that predates it.
// Both run as root and both restart the unit anyway. The helper runs the
// binary the main unit's ExecStart names, and reads its release only from
// its own unit file (HANGAR_REPO, HANGAR_API, an optional EnvironmentFile)
// or the built-in defaults: never from the flag or from config.yaml, which
// the service user can write.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/release"
)

const (
	// helperHeader opens both helper units and the drop-in.
	helperHeader = "# Managed by `hangar service install` / `hangar update`"
	// helperDropIn is the drop-in that gives an older main unit the
	// runtime directory the flag is written to.
	helperDropIn = "hangar-update.conf"
	// defaultUnitDir is where units live when the main unit has no
	// FragmentPath systemd will name.
	defaultUnitDir = "/etc/systemd/system"
	// helperTokenFile is where root may keep a read token for a private
	// repository; the leading dash makes it optional.
	helperTokenFile = "/etc/hangar/update.env"
)

// helperEnv is pinned into the helper's unit. It comes from the environment
// of whoever runs the installer as root, and from nowhere else.
type helperEnv struct {
	Repo string
	API  string
}

// updateHelper is the pair of units as written for one main unit.
type updateHelper struct {
	Unit    string // the main unit: hangar.service
	Dir     string // its unit file's directory; the helper's go beside it
	Bin     string // the binary the main unit runs
	Status  string // update-status.json, beside the main unit's config
	Flag    string // /run/<base>/update-request
	Runtime string // the main unit's RuntimeDirectory name: <base>
	Repo    string // the helper's repository
	API     string // the helper's API origin

	// DropIn is set when the main unit, as systemd shows it, lacks the
	// runtime directory: a small drop-in beside it adds one.
	DropIn string
}

// Service is the root oneshot's unit name.
func (h updateHelper) Service() string { return release.HelperService(h.Unit) }

// Path is the path unit's name.
func (h updateHelper) Path() string { return release.HelperPath(h.Unit) }

// FlagDir is the directory the flag lives in.
func (h updateHelper) FlagDir() string { return release.RuntimeDir(h.Unit) }

// planUpdateHelper derives the helper for a main unit. content is the unit
// as `systemctl cat` shows it (drop-ins included); fragmentPath is its unit
// file, or "" for the default location. Nothing is written.
func planUpdateHelper(unit, content, fragmentPath string, env helperEnv) (updateHelper, error) {
	unit = unitBaseName(unit)
	bin := parseUnitExecStartBinary(content)
	if bin == "" {
		return updateHelper{}, fmt.Errorf("unit %s has no ExecStart binary to run the update with", unit)
	}
	if !filepath.IsAbs(bin) {
		return updateHelper{}, fmt.Errorf("unit %s runs a relative binary %q", unit, bin)
	}
	for name, v := range map[string]string{"HANGAR_REPO": env.Repo, "HANGAR_API": env.API} {
		if v == "" || strings.ContainsAny(v, " \t\r\n\"'\\") {
			return updateHelper{}, fmt.Errorf("%s %q cannot be pinned into a unit", name, v)
		}
	}
	h := updateHelper{
		Unit:    unit,
		Dir:     defaultUnitDir,
		Bin:     bin,
		Status:  release.StatusPath(configPathForUnit(content)),
		Flag:    release.FlagPath(unit),
		Runtime: release.UnitBase(unit),
		Repo:    env.Repo,
		API:     env.API,
	}
	if fragmentPath != "" && filepath.IsAbs(fragmentPath) {
		h.Dir = filepath.Dir(fragmentPath)
	}
	if !unitHasRuntimeDirectory(content, h.Runtime) {
		h.DropIn = filepath.Join(h.Dir, unit+".d", helperDropIn)
	}
	return h, nil
}

// unitHasRuntimeDirectory reports whether a unit's text lists dir under
// RuntimeDirectory= (the list may span several entries and drop-ins).
func unitHasRuntimeDirectory(content, dir string) bool {
	found := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-RuntimeDirectory=") {
			found = false // a reset clears everything before it
			continue
		}
		if !strings.HasPrefix(line, "RuntimeDirectory=") {
			continue
		}
		for _, name := range strings.Fields(strings.TrimPrefix(line, "RuntimeDirectory=")) {
			if name == dir {
				found = true
			}
		}
	}
	return found
}

// ServiceUnit is the root oneshot. It is a root unit by necessity (the
// binary and the restart are root's), sandboxed like the service where that
// costs nothing: a private /tmp, no home, a read-only system except the
// three places the update writes, no new privileges, one architecture.
func (h updateHelper) ServiceUnit() string {
	var b strings.Builder
	b.WriteString(helperHeader + " — the panel's Update button starts this unit.\n")
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Hangar self-update for %s, started when the panel asks for one\n", h.Unit)
	b.WriteString("Documentation=https://github.com/imluckii/hangar\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=oneshot\n")
	fmt.Fprintf(&b, "# Optional: a private repository's read token may be kept in that file, root-owned, 0600.\n")
	fmt.Fprintf(&b, "EnvironmentFile=-%s\n", helperTokenFile)
	fmt.Fprintf(&b, "Environment=HANGAR_REPO=%s\n", h.Repo)
	fmt.Fprintf(&b, "Environment=HANGAR_API=%s\n", h.API)
	fmt.Fprintf(&b, "ExecStart=%s update --requested --unit %s --status %s --flag %s\n",
		systemdQuote(h.Bin), h.Unit, systemdQuote(h.Status), systemdQuote(h.Flag))
	fmt.Fprintf(&b, "TimeoutStartSec=%s\n", helperTimeout)
	b.WriteString("UMask=0022\n")
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	b.WriteString("ProtectHome=yes\n")
	b.WriteString("ProtectSystem=strict\n")
	fmt.Fprintf(&b, "ReadWritePaths=%s\n", strings.Join(h.readWritePaths(), " "))
	b.WriteString("ProtectKernelTunables=yes\n")
	b.WriteString("ProtectKernelModules=yes\n")
	b.WriteString("ProtectControlGroups=yes\n")
	b.WriteString("RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n")
	b.WriteString("RestrictNamespaces=yes\n")
	b.WriteString("LockPersonality=yes\n")
	b.WriteString("MemoryDenyWriteExecute=yes\n")
	b.WriteString("SystemCallArchitectures=native\n")
	return b.String()
}

// helperTimeout bounds one helper run: a slow download, a restart, and the
// health wait, with room to spare.
const helperTimeout = "20min"

// readWritePaths lists where the update writes: next to the binary (the
// swap and its backup), beside the config (the status file and the lock),
// and the flag's directory (the flag is consumed). The rest of the system
// is read-only.
func (h updateHelper) readWritePaths() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range []string{filepath.Dir(h.Bin), filepath.Dir(h.Status), h.FlagDir()} {
		if p == "" || p == "/" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, systemdEscape(p))
	}
	return out
}

// PathUnit is the watcher: when the flag exists, the service unit starts.
func (h updateHelper) PathUnit() string {
	var b strings.Builder
	b.WriteString(helperHeader + " — it starts " + h.Service() + " when the panel asks for an update.\n")
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Watch for an update request from the %s panel\n", h.Unit)
	b.WriteString("\n[Path]\n")
	fmt.Fprintf(&b, "PathExists=%s\n", h.Flag)
	fmt.Fprintf(&b, "Unit=%s\n", h.Service())
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// DropInUnit is what an older main unit needs to take update requests: the
// runtime directory the flag is written to, kept across restarts, and the
// unit's own name so the service knows where to look for its helper.
func (h updateHelper) DropInUnit() string {
	var b strings.Builder
	b.WriteString(helperHeader + " — lets the service write its update request flag.\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "RuntimeDirectory=%s\n", h.Runtime)
	b.WriteString("RuntimeDirectoryPreserve=yes\n")
	fmt.Fprintf(&b, "Environment=HANGAR_UNIT=%s\n", h.Unit)
	return b.String()
}

// helperSystemctl is the seam for the systemctl calls apply and remove
// make: the real one, or a test's.
type helperSystemctl func(args ...string) error

// ensureUpdateHelper puts the helper in place for a unit, as root.
func ensureUpdateHelper(unit, content string, out io.Writer) (*updateHelper, error) {
	frag := firstLine(mustSysctl("show", unitBaseName(unit), "-p", "FragmentPath", "--value"))
	if !filepath.IsAbs(frag) {
		frag = ""
	}
	env := helperEnv{Repo: envOr("HANGAR_REPO", defaultRepo), API: envOr("HANGAR_API", defaultGHAPI)}
	h, err := planUpdateHelper(unit, content, frag, env)
	if err != nil {
		return nil, err
	}
	return &h, h.apply(out, systemctl)
}

// apply writes the drop-in (when the main unit needs one) and both units,
// then has systemd load them and watch the flag. It is safe to run again:
// unchanged files are left alone, and a foreign file at one of its paths is
// backed up before it is replaced.
func (h updateHelper) apply(out io.Writer, run helperSystemctl) error {
	if out == nil {
		out = io.Discard
	}
	if err := os.MkdirAll(h.Dir, 0o755); err != nil {
		return fmt.Errorf("create the unit directory %s: %w", h.Dir, err)
	}
	// The main unit's runtime directory: a fresh render already carries it;
	// an older or hand-written one gets a drop-in rather than a rewrite.
	dropInPath := filepath.Join(h.Dir, h.Unit+".d", helperDropIn)
	if h.DropIn != "" {
		if err := os.MkdirAll(filepath.Dir(dropInPath), 0o755); err != nil {
			return fmt.Errorf("create the drop-in directory: %w", err)
		}
		if _, err := writeManagedUnit(dropInPath, h.DropInUnit()); err != nil {
			return fmt.Errorf("write %s: %w", dropInPath, err)
		}
	} else if err := removeIfManaged(dropInPath); err != nil {
		fmt.Fprintf(out, "!! %v\n", err)
	}
	// A flag left behind (a request nothing came for) must not start an
	// update the moment the watcher is (re)started.
	_ = os.Remove(h.Flag)

	servicePath := filepath.Join(h.Dir, h.Service())
	pathPath := filepath.Join(h.Dir, h.Path())
	for path, text := range map[string]string{servicePath: h.ServiceUnit(), pathPath: h.PathUnit()} {
		changed, err := writeManagedUnit(path, text)
		if err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		if changed {
			fmt.Fprintf(out, "   update helper %s written\n", path)
		}
	}
	if err := run("daemon-reload"); err != nil {
		return err
	}
	// enable: the watcher comes back after a reboot; restart: a unit file
	// that changed is loaded, and an inactive watcher starts.
	if err := run("enable", h.Path()); err != nil {
		return err
	}
	if err := run("restart", h.Path()); err != nil {
		return err
	}
	fmt.Fprintf(out, "   update helper %s + %s installed and watching %s\n", h.Service(), h.Path(), h.Flag)
	return nil
}

// writeManagedUnit writes a unit file atomically and reports whether the
// file on disk changed. A file of ours is replaced in place; a foreign file
// at the same path is kept as .bak-<unix time> first, as a forced main unit
// install does.
func writeManagedUnit(path, content string) (bool, error) {
	existing, err := os.ReadFile(path)
	switch {
	case err == nil:
		if string(existing) == content {
			return false, nil
		}
		if !strings.HasPrefix(string(existing), helperHeader) {
			backup := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
			if err := os.WriteFile(backup, existing, 0o644); err != nil {
				return false, fmt.Errorf("back up the existing file to %s: %w", backup, err)
			}
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hangar-unit-*")
	if err != nil {
		return false, err
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(name, path); err != nil {
		return false, err
	}
	name = ""
	return true, nil
}

// removeIfManaged deletes a drop-in this program wrote, and its directory
// when that is left empty. A file of someone else's is left alone.
func removeIfManaged(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(data), helperHeader) {
		return nil
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(path)) // only goes when empty
	return nil
}

// removeUpdateHelper takes the helper out again: the watcher is disabled
// and stopped, the three files go, and so does the runtime directory once
// the service (which systemd stops with its unit) has left it empty. The
// caller runs daemon-reload. Everything is best effort: an uninstall must
// finish even when systemd no longer knows the units.
func removeUpdateHelper(unit string, out io.Writer) {
	unit = unitBaseName(unit)
	if out == nil {
		out = io.Discard
	}
	dir := defaultUnitDir
	if frag := firstLine(mustSysctl("show", unit, "-p", "FragmentPath", "--value")); filepath.IsAbs(frag) {
		dir = filepath.Dir(frag)
	}
	removeHelperFiles(unit, dir, release.RuntimeDir(unit), out, systemctl)
}

// removeHelperFiles is removeUpdateHelper with every system touchable
// through seams: the unit directory, the runtime directory and systemctl
// as arguments.
func removeHelperFiles(unit, dir, runtime string, out io.Writer, run helperSystemctl) {
	_ = run("disable", "--now", release.HelperPath(unit))
	_ = run("stop", release.HelperService(unit))
	for _, name := range []string{release.HelperPath(unit), release.HelperService(unit)} {
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			fmt.Fprintf(out, "   removed %s\n", filepath.Join(dir, name))
		}
	}
	_ = removeIfManaged(filepath.Join(dir, unit+".d", helperDropIn))
	// The runtime directory is systemd's under /run on a real box; a caller
	// may name another (tests never touch /run).
	if runtime != "" {
		if entries, err := os.ReadDir(runtime); err == nil && len(entries) == 0 {
			_ = os.Remove(runtime)
		}
	}
}
