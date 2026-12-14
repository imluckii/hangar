package main

// `hangar uninstall` — the clean way out, in plain words:
//
//	1. stop + disable the systemd unit, remove its file
//	2. remove the hangar binary (and any update backup next to it)
//	3. ask before touching config.yaml or the data dir — default KEEP,
//	   and always print where they live so nothing is lost by surprise
//
// `--purge` skips the question and deletes the data too (scripts, CI).
// `--yes` skips the question the other way: keeps the data, no prompt.

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/release"
)

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "also delete config.yaml and the data dir (no prompt)")
	yes := fs.Bool("yes", false, "never prompt; keep the data dir (headless default)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar uninstall [--purge|--yes]")
	}
	if os.Geteuid() != 0 {
		return reexecSudo(append([]string{"uninstall"}, args...)...)
	}

	// 1. the unit: detect (HANGAR_UNIT / "hangar"), then remove whatever
	// file it actually lives in (FragmentPath — works for hand-rolled too).
	unit, content, err := detectUnit()
	if err != nil {
		return err
	}
	var cfgPath string
	if unit == "" {
		fmt.Println("service   no systemd unit found — skipping the service step")
		cfgPath = defaultConfigCandidates()
	} else {
		frag := firstLine(mustSysctl("show", unit, "-p", "FragmentPath", "--value"))
		fmt.Printf(">> stopping and disabling %s\n", unit)
		_ = systemctl("disable", "--now", unit) // best effort: failed units must uninstall too
		if frag != "" {
			if err := os.Remove(frag); err != nil {
				return fmt.Errorf("remove unit file %s: %w", frag, err)
			}
			fmt.Printf("   removed %s\n", frag)
		}
		removeUpdateHelper(unit, os.Stdout)
		if err := systemctl("daemon-reload"); err != nil {
			return err
		}
		_ = systemctl("reset-failed", unit)
		_ = systemctl("reset-failed", release.HelperService(unit))
		fmt.Println("   service stopped, disabled and removed")
		cfgPath = configPathForUnit(content)
	}

	// 2. the binary: the one the unit runs (falling back to this one),
	// plus the update backup if present.
	self, err := currentExecutable()
	if err != nil {
		return err
	}
	target := self
	if content != "" {
		if bin := parseUnitExecStartBinary(content); bin != "" {
			target = bin
		}
	}
	fmt.Printf(">> removing %s\n", target)
	if err := os.Remove(target); err != nil {
		return fmt.Errorf("remove the binary: %w", err)
	}
	_ = os.Remove(target + ".hangar-prev")
	if target != self {
		_ = os.Remove(self)
		_ = os.Remove(self + ".hangar-prev")
	}
	fmt.Println("   binary removed")

	// 3. config + data: keep unless told otherwise; the ask is genuine.
	dataDir := resolveDataDir(cfgPath)
	deleted := false
	if *purge {
		deleteData(cfgPath, dataDir)
		deleted = true
	} else if !*yes && isTTY() {
		fmt.Println()
		fmt.Printf("   config : %s\n", cfgPath)
		fmt.Printf("   data   : %s  (account credentials, usage history)\n", dataDir)
		fmt.Print("   delete both? Type 'yes' to delete, anything else to keep: ")
		var answer string
		if _, err := fmt.Scanln(&answer); err == nil && strings.EqualFold(answer, "yes") {
			deleteData(cfgPath, dataDir)
			deleted = true
		}
	}
	if !deleted {
		fmt.Println()
		fmt.Println(">> kept your data (delete manually when you are sure):")
		fmt.Printf("   %s\n", dataDir)
		fmt.Printf("   %s\n", cfgPath)
	}
	fmt.Println()
	fmt.Println("hangar is uninstalled. Sorry to see it go.")
	return nil
}

// deleteData removes the config file and the data dir, saying exactly what.
func deleteData(cfgPath, dataDir string) {
	fmt.Printf(">> deleting data: %s and %s\n", dataDir, cfgPath)
	if err := os.RemoveAll(dataDir); err != nil {
		fmt.Printf("   could not delete %s: %v\n", dataDir, err)
	}
	if err := os.Remove(cfgPath); err != nil {
		fmt.Printf("   could not delete %s: %v\n", cfgPath, err)
	}
	// the update helper's record and the updater's lock live beside the config
	for _, extra := range []string{release.StatusPath(cfgPath), updateLockPath(release.StatusPath(cfgPath))} {
		_ = os.Remove(extra)
	}
	fmt.Println("   gone")
}

// resolveDataDir finds the data dir a config refers to, resolving relative
// paths against the config's directory (that is how serve reads them).
func resolveDataDir(cfgPath string) string {
	if cfg, err := config.LoadOrDefault(cfgPath); err == nil && cfg.DataDir != "" {
		if filepath.IsAbs(cfg.DataDir) {
			return cfg.DataDir
		}
		return filepath.Join(filepath.Dir(cfgPath), cfg.DataDir)
	}
	return filepath.Join(filepath.Dir(cfgPath), "data")
}

// defaultConfigCandidates: with no unit to ask, guess where the config is —
// the install.sh home first, then a manual serve in the current directory.
func defaultConfigCandidates() string {
	for _, p := range []string{"/var/lib/hangar/config.yaml", "config.yaml"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "/var/lib/hangar/config.yaml"
}

// isTTY: prompts only make sense on a terminal.
func isTTY() bool {
	stat, err := os.Stdin.Stat()
	return err == nil && stat.Mode()&os.ModeCharDevice != 0
}
