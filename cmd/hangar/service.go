package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/server"
)

// `hangar service install` — managed systemd unit for the engine.
//
// Writes a user-agnostic SYSTEM unit (/etc/systemd/system/hangar.service —
// no User=, it runs as root unless an operator edits it) with
// WorkingDirectory pinned to the config dir and an explicit HOME (system
// units do not inherit one), then daemon-reload + enable --now. Works over
// ssh: no TTY, no prompts. `hangar service uninstall` reverses it cleanly.
//
// The unit name derives from the file name, so a custom --unit-path
// /etc/systemd/system/hangar-test.service manages an independent instance
// (handy for running more than one hangar, and for testing).

// defaultUnitPath is where the managed unit lives.
const defaultUnitPath = "/etc/systemd/system/hangar.service"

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
	force := fs.Bool("force", false, "overwrite an existing unit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar service install [--config path] [--force] [--unit-path path] [--exec path]")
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
	if _, err := os.Stat(cfgAbs); errors.Is(err, os.ErrNotExist) {
		// Not fatal: serve bootstraps a default config on first start. Say
		// so, the operator may have mistyped the path.
		fmt.Printf("note: %s does not exist yet — serve will create it with defaults on first start\n", cfgAbs)
	}
	home, err := homeDir()
	if err != nil {
		return err
	}

	if err := writeUnit(*unitPath, bin, cfgAbs, home, *force); err != nil {
		return err
	}

	name := unitName(*unitPath)
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", "--now", name); err != nil {
		return err
	}
	fmt.Printf("service %s enabled and started\n", name)
	printServicePointers(name, cfgAbs)
	return nil
}

// writeUnit renders and writes the unit file, refusing to clobber an
// existing one unless force is set.
func writeUnit(unitPath, bin, configPath, home string, force bool) error {
	if _, err := os.Stat(unitPath); err == nil && !force {
		return fmt.Errorf("unit already exists at %s (pass --force to overwrite)", unitPath)
	}
	unit := renderUnit(bin, configPath, home)
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return fmt.Errorf("create unit dir: %w", err)
	}
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("write unit: %w", err)
	}
	fmt.Printf("wrote %s\n", unitPath)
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
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	_ = systemctl("reset-failed", name)
	fmt.Printf("service %s stopped, disabled and unit removed\n", name)
	return nil
}

// renderUnit builds the system unit. User-agnostic by design: no User=
// line, explicit HOME, working directory on the config so relative
// data_dir/auth files land next to it.
func renderUnit(bin, configPath, home string) string {
	var b strings.Builder
	b.WriteString("# Managed by `hangar service install` — edits survive until the next --force install.\n")
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Hangar - one endpoint for every AI subscription account\n")
	b.WriteString("Documentation=https://github.com/imluckii/hangar\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s serve --config %s\n", systemdQuote(bin), systemdQuote(configPath))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", systemdEscape(filepath.Dir(configPath)))
	fmt.Fprintf(&b, "Environment=HOME=%s\n", home)
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5s\n")
	b.WriteString("# config.yaml (0600) and account credentials live under the working dir\n")
	b.WriteString("UMask=0077\n\n")
	b.WriteString("[Install]\n")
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

// homeDir mirrors what a login session would give the service.
func homeDir() (string, error) {
	if h := os.Getenv("HOME"); h != "" {
		return h, nil
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h, nil
	}
	return "", errors.New("could not determine HOME (set it in your shell and retry)")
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
	cmd := exec.Command("systemctl", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(out.String())
		if detail != "" {
			return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), detail)
		}
		return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return nil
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
