package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/release"
	"github.com/imluckii/hangar/internal/server"
)

// `hangar service install` — managed systemd unit for the engine.
//
// Writes a SYSTEM unit (/etc/systemd/system/hangar.service by default) that
// runs as the dedicated, unprivileged hangar user. The state directory and
// config are provisioned 0700/0600 and owned by that user; the binary and
// unit stay root-owned. A unit always carries the hardening flags release
// installs promise (REL-14).
//
// It is the ONE unit renderer: install.sh calls it instead of writing its
// own heredoc, so the two entry points cannot drift. `hangar service
// uninstall` reverses it cleanly.
//
// The unit name derives from the file name, so a custom --unit-path
// /etc/systemd/system/hangar-test.service manages an independent instance
// (handy for running more than one hangar, and for testing).
//
// Beside the main unit it writes the panel's update helper
// (hangar-update.path and hangar-update.service; see update_helper.go):
// the dashboard's Update button writes a flag in the service's runtime
// directory and systemd, not the service, starts the root update.

const (
	// defaultUnitPath is where the managed unit lives.
	defaultUnitPath = "/etc/systemd/system/hangar.service"
	// serviceUser/serviceGroup run the unit. Dedicated on purpose: no root,
	// no login shell, home = the state directory.
	serviceUser  = "hangar"
	serviceGroup = "hangar"
	// defaultServicePort is the bind a fresh install writes.
	defaultServicePort = "8080"
)

// unitSpec is everything renderUnit needs. It is a struct so tests and
// future flags do not have to keep a seven-argument signature in sync.
type unitSpec struct {
	// Unit is the unit's own name (hangar.service): the service learns it
	// through the environment, to find its update helper and request flag.
	Unit           string
	Bin            string
	ConfigPath     string
	User           string
	Group          string
	Home           string
	WorkDir        string
	ReadWritePaths []string
}

func cmdService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: hangar service <install|uninstall> [flags]")
	}
	switch args[0] {
	case "install":
		return serviceInstall(args[1:])
	case "uninstall":
		return serviceUninstall(args[1:])
	default:
		return fmt.Errorf("unknown service subcommand %q (want install or uninstall)", args[0])
	}
}

func serviceInstall(args []string) error {
	fs := flag.NewFlagSet("service install", flag.ContinueOnError)
	configPath := fs.String("config", "config.yaml", "path to config.yaml the service runs with")
	execPath := fs.String("exec", "", "hangar binary the service runs (default: this one)")
	unitPath := fs.String("unit-path", defaultUnitPath, "unit file to write")
	force := fs.Bool("force", false, "replace an existing unit (the old one is backed up first)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar service install [--config path] [--exec path] [--unit-path path] [--force]")
	}
	if os.Geteuid() != 0 {
		return reexecSudo(append([]string{"service", "install"}, args...)...)
	}
	if err := requireSystemd(); err != nil {
		return err
	}

	bin, err := resolveExec(*execPath)
	if err != nil {
		return err
	}
	cfgAbs, err := filepath.Abs(*configPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	if err := validateServicePaths(cfgAbs); err != nil {
		return err
	}

	stateDir := filepath.Dir(cfgAbs)
	_, statErr := os.Stat(cfgAbs)
	cfgCreated := errors.Is(statErr, os.ErrNotExist)
	if !cfgCreated && statErr != nil {
		return fmt.Errorf("read config %s: %w", cfgAbs, statErr)
	}
	createdDir := false
	if fi, err := os.Stat(stateDir); errors.Is(err, os.ErrNotExist) {
		createdDir = true
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", stateDir, err)
	} else if !fi.IsDir() {
		return fmt.Errorf("%s exists but is not a directory", stateDir)
	}

	// Plan before any change, so a FORCE rerun is announced rather than
	// discovered from git history.
	fmt.Println("plan:")
	fmt.Printf("  binary       %s (root-owned)\n", bin)
	if cfgCreated {
		fmt.Printf("  config       %s (created, %s:%s, 0600)\n", cfgAbs, serviceUser, serviceGroup)
	} else {
		fmt.Printf("  config       %s (preserved — YAML is never rewritten by service install)\n", cfgAbs)
	}
	if createdDir {
		fmt.Printf("  state dir    %s (created, %s:%s, 0700)\n", stateDir, serviceUser, serviceGroup)
	} else {
		fmt.Printf("  state dir    %s (preserved, ownership not changed)\n", stateDir)
	}
	fmt.Printf("  runs as      %s:%s\n", serviceUser, serviceGroup)

	uid, gid, err := ensureServiceAccount(stateDir)
	if err != nil {
		return err
	}
	if createdDir {
		if _, err := ensureStateDir(stateDir, uid, gid); err != nil {
			return err
		}
	}
	if cfgCreated {
		if err := writeDefaultConfig(cfgAbs, serviceBind(), uid, gid); err != nil {
			return err
		}
	} else if err := checkExistingConfig(cfgAbs, uid, gid); err != nil {
		return err
	}

	// The config decides which extra directories the service must write
	// (usage database, auth files). ProtectSystem=strict makes everything
	// else read-only.
	cfg, cfgErr := config.LoadOrDefault(cfgAbs)
	if cfgErr != nil {
		return fmt.Errorf("read config %s: %w", cfgAbs, cfgErr)
	}
	rw := writablePaths(stateDir, cfg)

	name := unitName(*unitPath)
	if err := writeUnit(*unitPath, unitSpecFor(name, bin, cfgAbs, rw), *force); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	// The panel's Update button: two more units beside this one, started
	// now (the watcher) and written before the service starts, so an
	// install is complete in one go. An older or hand-written main unit
	// gets a drop-in with the runtime directory instead of a rewrite.
	fmt.Println("  update      the panel's Update button (hangar-update.path + hangar-update.service)")
	if _, err := ensureUpdateHelper(name, mustSysctl("cat", name), os.Stdout); err != nil {
		return fmt.Errorf("install the update helper: %w\n(the service itself is installed; run `hangar update` as root to retry the helper)", err)
	}
	if systemctlIsActive(name) {
		if err := systemctl("restart", name); err != nil {
			return err
		}
		fmt.Printf("  service      %s restarted on the installed binary\n", name)
	} else {
		if err := systemctl("enable", "--now", name); err != nil {
			return err
		}
		fmt.Printf("  service      %s enabled and started\n", name)
	}
	printServicePointers(name, cfgAbs)
	return nil
}

// serviceBind is the bind a fresh default config gets. install.sh passes
// HANGAR_PORT so a nondefault port lands in the file the unit actually
// reads (REL-20).
func serviceBind() string {
	if b := strings.TrimSpace(os.Getenv("HANGAR_BIND")); b != "" {
		return b
	}
	port := strings.TrimSpace(os.Getenv("HANGAR_PORT"))
	if port == "" {
		port = defaultServicePort
	}
	if strings.Contains(port, ":") {
		return port
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// writablePaths lists the directories the unit may write. The config dir
// always qualifies; data_dir is resolved the way serve resolves it.
func writablePaths(stateDir string, cfg *config.Config) []string {
	paths := []string{stateDir}
	if cfg != nil && cfg.DataDir != "" {
		dataDir := cfg.DataDir
		if !filepath.IsAbs(dataDir) {
			dataDir = filepath.Join(stateDir, dataDir)
		}
		if !samePath(dataDir, stateDir) && !strings.HasPrefix(dataDir, stateDir+string(os.PathSeparator)) {
			paths = append(paths, dataDir)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

// validateServicePaths rejects layouts the hardened unit cannot serve:
// ProtectHome=yes hides every home directory, and a group/world-writable
// state dir is not private.
func validateServicePaths(configPath string) error {
	stateDir := filepath.Dir(configPath)
	if underHome(stateDir) {
		return fmt.Errorf("config path %s is under a home directory; the unit sets ProtectHome=yes, so move it to a system path such as /var/lib/hangar/config.yaml", configPath)
	}
	if fi, err := os.Stat(stateDir); err == nil {
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("state dir %s is writable by other users (mode %04o); choose a private path or chmod 0700 it before installing", stateDir, fi.Mode().Perm())
		}
	}
	return nil
}

func underHome(p string) bool {
	p = filepath.Clean(p)
	for _, root := range []string{"/root", "/home", "/Users", "/var/home"} {
		if p == root || strings.HasPrefix(p, root+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// ensureServiceAccount creates the system user/group when missing and
// returns their numeric ids. home is the state directory the unit uses.
func ensureServiceAccount(home string) (int, int, error) {
	if u, err := user.Lookup(serviceUser); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		// The unit names Group=hangar, so prefer that group's numeric id
		// over the user's primary group when they differ.
		if g, gerr := user.LookupGroup(serviceGroup); gerr == nil {
			if id, err := strconv.Atoi(g.Gid); err == nil {
				gid = id
			}
		}
		return uid, gid, nil
	}
	if _, err := exec.LookPath("useradd"); err != nil {
		return 0, 0, errors.New("the hangar service user is missing and useradd is not installed; create a system user hangar and retry")
	}
	// Ensure the group exists first (some distros ship useradd without
	// --user-group semantics for system accounts).
	if _, err := user.LookupGroup(serviceGroup); err != nil {
		if gadd, err := exec.LookPath("groupadd"); err == nil {
			if out, err := exec.Command(gadd, "--system", serviceGroup).CombinedOutput(); err != nil {
				return 0, 0, fmt.Errorf("create group %s: %v (%s)", serviceGroup, err, strings.TrimSpace(string(out)))
			}
		}
	}
	out, err := exec.Command("useradd",
		"--system", "--no-create-home",
		"--home-dir", home,
		"--shell", "/usr/sbin/nologin",
		"--gid", serviceGroup, serviceUser).CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("create user %s: %v (%s)", serviceUser, err, strings.TrimSpace(string(out)))
	}
	u, err := user.Lookup(serviceUser)
	if err != nil {
		return 0, 0, fmt.Errorf("look up the new %s user: %w", serviceUser, err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if g, gerr := user.LookupGroup(serviceGroup); gerr == nil {
		if id, err := strconv.Atoi(g.Gid); err == nil {
			gid = id
		}
	}
	return uid, gid, nil
}

// ensureStateDir creates the state directory 0700 owned by the service
// user. Existing directories are never chowned recursively (or at all) —
// only a directory this call created is touched.
func ensureStateDir(dir string, uid, gid int) (bool, error) {
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return false, fmt.Errorf("%s exists but is not a directory", dir)
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("stat %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create state dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return false, fmt.Errorf("chmod %s: %w", dir, err)
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		return false, fmt.Errorf("chown %s to %s:%s: %w", dir, serviceUser, serviceGroup, err)
	}
	return true, nil
}

// writeDefaultConfig seeds a fresh config with the loopback bind. O_EXCL so
// a race can never truncate an operator's file.
func writeDefaultConfig(path, bind string, uid, gid int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create config %s: %w", path, err)
	}
	body := fmt.Sprintf("server:\n  bind: %q\n", bind)
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		return fmt.Errorf("write config %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close config %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %s:%s: %w", path, serviceUser, serviceGroup, err)
	}
	return nil
}

// checkExistingConfig refuses to start a unit that cannot read its config.
// It never changes ownership: an existing tree belongs to its operator.
func checkExistingConfig(path string, uid, gid int) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	mode := fi.Mode().Perm()
	owner, ownerKnown := fileOwnerUID(fi)
	group, groupKnown := fileGroupGID(fi)
	readable := mode&0o004 != 0 ||
		(ownerKnown && owner == uid && mode&0o400 != 0) ||
		(groupKnown && group == gid && mode&0o040 != 0)
	if !readable {
		return fmt.Errorf("%s is not readable by %s (mode %04o, owner uid %d); run: chown %s:%s %s && chmod 0600 %s",
			path, serviceUser, mode, owner, serviceUser, serviceGroup, path, path)
	}
	if mode&0o077 != 0 {
		fmt.Printf("warning: %s is readable by other users (mode %04o); chmod 0600 %s\n", path, mode, path)
	}
	return nil
}

// fileOwnerUID reads the numeric owner from stat data where the platform
// exposes it (Linux and the BSDs).
func fileOwnerUID(fi os.FileInfo) (int, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), true
	}
	return 0, false
}

// fileGroupGID reads the numeric group from stat data where the platform
// exposes it. A root-owned 0640 root:hangar config is readable by the
// service through its group and must be accepted.
func fileGroupGID(fi os.FileInfo) (int, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Gid), true
	}
	return 0, false
}

// writeUnit renders and writes the unit file. With force it backs up the
// existing file first and prints both paths; without force an existing
// unit is left untouched but the command still succeeds (a rerun must be
// able to refresh the binary without rewriting the unit).
func writeUnit(unitPath string, spec unitSpec, force bool) error {
	existing, err := os.ReadFile(unitPath)
	switch {
	case err == nil:
		if !force {
			fmt.Printf("  unit         %s (preserved; pass --force to replace)\n", unitPath)
			return nil
		}
		backup := fmt.Sprintf("%s.bak-%d", unitPath, time.Now().Unix())
		if err := os.WriteFile(backup, existing, 0o600); err != nil {
			return fmt.Errorf("back up the existing unit to %s: %w", backup, err)
		}
		fmt.Printf("  unit         %s (replaced; backup at %s)\n", unitPath, backup)
	case errors.Is(err, os.ErrNotExist):
		fmt.Printf("  unit         %s (created)\n", unitPath)
	default:
		return fmt.Errorf("read existing unit %s: %w", unitPath, err)
	}
	unit := renderUnit(spec)
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return fmt.Errorf("create unit dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(unitPath), ".hangar-unit-*")
	if err != nil {
		return fmt.Errorf("create unit temp file: %w", err)
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.WriteString(unit); err != nil {
		tmp.Close()
		return fmt.Errorf("write unit: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod unit: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync unit: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close unit: %w", err)
	}
	if err := os.Rename(name, unitPath); err != nil {
		return fmt.Errorf("install unit %s: %w", unitPath, err)
	}
	name = ""
	return nil
}

func serviceUninstall(args []string) error {
	fs := flag.NewFlagSet("service uninstall", flag.ContinueOnError)
	unitPath := fs.String("unit-path", defaultUnitPath, "unit file to remove")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar service uninstall [--unit-path path]")
	}
	if os.Geteuid() != 0 {
		return reexecSudo(append([]string{"service", "uninstall"}, args...)...)
	}
	if err := requireSystemd(); err != nil {
		return err
	}

	if _, err := os.Stat(*unitPath); errors.Is(err, os.ErrNotExist) {
		fmt.Printf("nothing to do: %s does not exist\n", *unitPath)
		return nil
	}
	name := unitName(*unitPath)
	// Best effort: a stopped/failed unit must still uninstall cleanly.
	_ = systemctl("disable", "--now", name)
	if err := os.Remove(*unitPath); err != nil {
		return fmt.Errorf("remove unit: %w", err)
	}
	removeUpdateHelper(name, os.Stdout)
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	_ = systemctl("reset-failed", name)
	fmt.Printf("service %s stopped, disabled and unit removed\n", name)
	return nil
}

// unitSpecFor builds the render spec for a config path.
func unitSpecFor(unit, bin, configPath string, readWrite []string) unitSpec {
	return unitSpec{
		Unit:           unit,
		Bin:            bin,
		ConfigPath:     configPath,
		User:           serviceUser,
		Group:          serviceGroup,
		Home:           filepath.Dir(configPath),
		WorkDir:        filepath.Dir(configPath),
		ReadWritePaths: readWrite,
	}
}

// renderUnit builds the hardened system unit. The service runs as a
// dedicated unprivileged user with no new privileges, a private /tmp, a
// read-only filesystem except its state dirs, no home access and an empty
// capability bounding set.
func renderUnit(spec unitSpec) string {
	var b strings.Builder
	b.WriteString("# Managed by `hangar service install` — edits survive until the next --force install.\n")
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Hangar - one endpoint for every AI subscription account\n")
	b.WriteString("Documentation=https://github.com/imluckii/hangar\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	fmt.Fprintf(&b, "User=%s\n", spec.User)
	fmt.Fprintf(&b, "Group=%s\n", spec.Group)
	fmt.Fprintf(&b, "ExecStart=%s serve --config %s\n", systemdQuote(spec.Bin), systemdQuote(spec.ConfigPath))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", systemdEscape(spec.WorkDir))
	fmt.Fprintf(&b, "Environment=HOME=%s\n", systemdEscape(spec.Home))
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5s\n")
	b.WriteString("UMask=0077\n")
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	b.WriteString("ProtectSystem=strict\n")
	b.WriteString("ProtectHome=yes\n")
	b.WriteString("CapabilityBoundingSet=\n")
	b.WriteString("AmbientCapabilities=\n")
	if len(spec.ReadWritePaths) > 0 {
		escaped := make([]string, 0, len(spec.ReadWritePaths))
		for _, p := range spec.ReadWritePaths {
			escaped = append(escaped, systemdEscape(p))
		}
		fmt.Fprintf(&b, "ReadWritePaths=%s\n", strings.Join(escaped, " "))
	}
	// The panel's Update button writes <runtime dir>/update-request; this
	// is the one directory under /run the service may write to. systemd
	// creates it for the service user on start and keeps it across
	// restarts, so a request is never lost to one. The unit's own name
	// tells the service where its helper and flag live.
	unit := spec.Unit
	if unit == "" {
		unit = "hangar.service"
	}
	fmt.Fprintf(&b, "RuntimeDirectory=%s\n", release.UnitBase(unit))
	b.WriteString("RuntimeDirectoryPreserve=yes\n")
	fmt.Fprintf(&b, "Environment=HANGAR_UNIT=%s\n", unit)
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// systemdQuote wraps an ExecStart token in double quotes when it contains
// whitespace, per systemd.service(5).
func systemdQuote(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}
	return s
}

// systemdEscape quotes a path assignment with spaces (no argument parsing).
func systemdEscape(s string) string {
	return strings.ReplaceAll(s, " ", `\ `)
}

// unitName turns a unit path into the name systemctl wants (base name).
func unitName(unitPath string) string { return filepath.Base(unitPath) }

// resolveExec finds the binary the service should run: an explicit --exec,
// else the currently running hangar.
func resolveExec(execPath string) (string, error) {
	if execPath != "" {
		abs, err := filepath.Abs(execPath)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate hangar binary: %w", err)
	}
	abs, err := filepath.Abs(self)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// requireSystemd fails fast with a clear message on non-systemd boxes
// (containers, macOS dev machines).
func requireSystemd() error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("systemd is not running on this host (no /run/systemd/system); a unit cannot be managed here")
	}
	return nil
}

// systemctl runs systemctl and turns failures into descriptive errors.
func systemctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return systemctlContext(ctx, args...)
}

// systemctlContext is systemctl with a caller-supplied budget (update bounds
// the restart to 30s so a wedged unit cannot hang the whole command).
func systemctlContext(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(out.String())
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("systemctl %s: timed out", strings.Join(args, " "))
		}
		if detail != "" {
			return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), detail)
		}
		return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// systemctlIsActive asks systemd whether the unit is running; false covers
// "unknown unit" and non-systemd hosts alike.
func systemctlIsActive(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", name)
	return cmd.Run() == nil
}

// printServicePointers tells the operator where to look next: status,
// logs, and where the panel lands given the config's bind (loopback until
// a password exists — same first-run rules as a manual serve).
func printServicePointers(name, configPath string) {
	fmt.Println()
	fmt.Printf("  status:   systemctl status %s\n", name)
	fmt.Printf("  logs:     journalctl -u %s -f\n", name)
	cfg, err := config.LoadOrDefault(configPath)
	bind := "127.0.0.1:8080"
	if err == nil {
		bind, _ = server.EffectiveBind(cfg, "")
	}
	fmt.Printf("  panel:    http://%s\n", bindHostPort(bind))
	if err == nil && cfg.Admin.PasswordHash == "" {
		fmt.Println()
		fmt.Println("first run: no admin password yet — the service stays loopback-only and")
		fmt.Println("journals a bootstrap curl one-liner (or set one interactively: hangar serve --config " + configPath + ").")
	}
	fmt.Println()
}

// bindHostPort renders a bind for a browser URL (localhost reads friendlier
// than 127.0.0.1 and resolves identically).
func bindHostPort(bind string) string {
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return bind
	}
	if host == "" || host == "127.0.0.1" || host == "::1" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}
