package main

// Lifecycle helpers shared by `hangar update`, `status`, `logs` and
// `uninstall`: finding the systemd unit that runs hangar, deriving the
// config path / health URL from it, swapping binaries atomically, and
// re-execing under sudo when run from an unprivileged shell.
//
// The only assumptions these make about the unit (whichever wrote it —
// install.sh, `hangar service install`, or a hand-rolled file):
//   - its name is "hangar", or set via HANGAR_UNIT
//   - its ExecStart runs `hangar serve [--config <path>]`
//     (a WorkingDirectory is honored as the config dir fallback)

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/server"
)

// envOr returns os.Getenv(k) when set, else def.
func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// displayVersion renders the build identity for humans: version, commit,
// build date (set via -ldflags by make; "dev"/"none"/"unknown" in a bare
// `go build`).
func displayVersion() string {
	return fmt.Sprintf("%s (commit %s, built %s)", version, commit, date)
}

// currentExecutable resolves this binary's real path (symlinks included).
func currentExecutable() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate the hangar binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	return filepath.Abs(self)
}

// reexecSudo re-runs hangar under sudo, preserving the lifecycle env
// overrides, so `hangar update` etc. work straight from an ssh shell. The
// child prints its own errors; the exit code propagates.
func reexecSudo(args ...string) error {
	self, err := currentExecutable()
	if err != nil {
		return err
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return errors.New("this needs root (swapping the binary and managing the service) — re-run as root or install sudo")
	}
	cmd := exec.Command(sudo,
		append([]string{"--preserve-env=HANGAR_REPO,HANGAR_API,HANGAR_UNIT,HANGAR_HEALTH_URL,HANGAR_PORT,HANGAR_BIND,GITHUB_TOKEN", self}, args...)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		return fmt.Errorf("re-run under sudo: %w", err)
	}
	os.Exit(0)
	return nil
}

// systemctlCat returns the rendered unit content (drop-ins included) for
// name, or an error when systemd does not know it.
func systemctlCat(name string) (string, error) {
	return systemctlCapture("cat", name)
}

// systemctlCapture runs systemctl capturing combined output.
func systemctlCapture(args ...string) (string, error) {
	cmd := exec.Command("systemctl", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), err
	}
	return out.String(), nil
}

// unitBaseName canonicalizes a unit reference to a file name: base name,
// ".service" appended when it has no extension.
func unitBaseName(name string) string {
	base := filepath.Base(name)
	if !strings.Contains(base, ".") {
		base += ".service"
	}
	return base
}

// detectUnit finds the unit running hangar. HANGAR_UNIT wins (testing,
// multiple instances); otherwise probe "hangar" via systemctl — that covers
// install.sh, `hangar service install` and hand-rolled units with the
// obvious name. Returns ("", "", nil) when no unit exists: not an error,
// callers decide what that means.
func detectUnit() (name, content string, err error) {
	if env := os.Getenv("HANGAR_UNIT"); env != "" {
		content, err := systemctlCat(env)
		if err != nil {
			return "", "", fmt.Errorf("HANGAR_UNIT=%s is not a known systemd unit: %w", env, err)
		}
		return unitBaseName(env), content, nil
	}
	content, err = systemctlCat("hangar")
	if err != nil {
		return "", "", nil
	}
	return "hangar.service", content, nil
}

// parseUnitExecStartBinary extracts the binary path from ExecStart,
// honoring systemd's quoting for paths with spaces. Empty when the line is
// missing.
func parseUnitExecStartBinary(unitContent string) string {
	for _, line := range strings.Split(unitContent, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "ExecStart="))
		if val == "" {
			return ""
		}
		if strings.HasPrefix(val, `"`) {
			if end := strings.Index(val[1:], `"`); end >= 0 {
				return val[1 : 1+end]
			}
		}
		return strings.Fields(val)[0]
	}
	return ""
}

// parseUnitConfigPath extracts the --config path from a unit's ExecStart
// (both "--config path" and "--config=path" spellings).
func parseUnitConfigPath(unitContent string) string {
	for _, line := range strings.Split(unitContent, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "ExecStart="))
		for i := 0; i < len(fields); i++ {
			if fields[i] == "--config" && i+1 < len(fields) {
				return fields[i+1]
			}
			if strings.HasPrefix(fields[i], "--config=") {
				return strings.TrimPrefix(fields[i], "--config=")
			}
		}
	}
	return ""
}

// parseUnitWorkingDir extracts WorkingDirectory= (backslash-escaped spaces
// unescaped) — a unit without --config serves from <working dir>/config.yaml.
func parseUnitWorkingDir(unitContent string) string {
	for _, line := range strings.Split(unitContent, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "WorkingDirectory=") {
			return strings.ReplaceAll(strings.TrimPrefix(line, "WorkingDirectory="), `\ `, " ")
		}
	}
	return ""
}

// configPathForUnit decides which config.yaml the unit serves: explicit
// --config, else WorkingDirectory/config.yaml, else the install.sh default.
func configPathForUnit(unitContent string) string {
	if p := parseUnitConfigPath(unitContent); p != "" {
		return p
	}
	if wd := parseUnitWorkingDir(unitContent); wd != "" {
		return filepath.Join(wd, "config.yaml")
	}
	return "/var/lib/hangar/config.yaml"
}

// healthURL derives the /health URL update/status poll for a unit: from its
// config's effective bind (loopback forced while no admin password exists,
// exactly what serve does). HANGAR_HEALTH_URL overrides everything (tests,
// reverse proxies).
func healthURL(unitContent string) string {
	if env := os.Getenv("HANGAR_HEALTH_URL"); env != "" {
		return env
	}
	bind := ""
	if cfg, err := config.LoadOrDefault(configPathForUnit(unitContent)); err == nil {
		bind, _ = server.EffectiveBind(cfg, "")
	}
	if bind == "" {
		bind = "127.0.0.1:8080"
	}
	return healthURLFromBind(bind)
}

// healthURLFromBind turns a listen address into a dialable /health URL.
// Wildcard hosts are dialed on loopback — the health check is local by
// definition. IPv6 literals are bracketed through net.JoinHostPort.
func healthURLFromBind(bind string) string {
	host, port, err := splitHostPort(bind)
	if err != nil {
		return "http://127.0.0.1" + bind + "/health"
	}
	switch host {
	case "", "0.0.0.0", "::", "::0":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/health"
}

// installBinary swaps a new binary in atomically: write a sibling temp
// file, chmod 0755, fsync, rename over dst. A crash mid-update can leave a
// temp file behind but never a half-written binary.
func installBinary(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".hangar-update-*")
	if err != nil {
		return fmt.Errorf("create temp file next to %s: %w", dst, err)
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Rename(name, dst); err != nil {
		return fmt.Errorf("swap %s into place: %w", dst, err)
	}
	name = "" // renamed; nothing to clean up
	return nil
}

// backupBinary copies dst next to itself (".hangar-prev") so a failed
// update can restore it. The copy is staged in the same directory and
// renamed, so a crash never leaves a half-written backup behind. Returns
// the backup path.
func backupBinary(dst string) (string, error) {
	data, err := os.ReadFile(dst)
	if err != nil {
		return "", fmt.Errorf("read the current binary %s: %w", dst, err)
	}
	bak := dst + ".hangar-prev"
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".hangar-prev-*")
	if err != nil {
		return "", fmt.Errorf("create backup next to %s: %w", dst, err)
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write backup %s: %w", name, err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return "", fmt.Errorf("chmod backup %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("sync backup %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close backup %s: %w", name, err)
	}
	if err := os.Rename(name, bak); err != nil {
		return "", fmt.Errorf("install backup %s: %w", bak, err)
	}
	name = ""
	return bak, nil
}

// splitHostPort is net.SplitHostPort, named locally for readability above.
func splitHostPort(bind string) (string, string, error) {
	return net.SplitHostPort(bind)
}
