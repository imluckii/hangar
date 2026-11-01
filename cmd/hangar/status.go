package main

// `hangar status` — one compact screen answering the five questions an
// operator actually has: is the service up, what version, for how long,
// where is the panel, and is anything configured behind it.
//
// `hangar logs [n]` / `hangar logs -f` — journalctl wrapper with sane
// defaults (last 50 lines, no pager), wired to the same unit detection.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/server"
)

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar status")
	}

	fmt.Printf("hangar %s\n\n", displayVersion())

	// Service: unit found -> live state; none -> say so honestly.
	unit, content, err := detectUnit()
	if err != nil {
		return err
	}
	if unit == "" {
		fmt.Println("service   no systemd unit found (not installed; or hangar serve runs by hand)")
	} else {
		state, _ := systemctlOutput("is-active", unit)
		state = firstLine(state)
		pid := firstLine(mustSysctl("show", unit, "-p", "MainPID", "--value"))
		fmt.Printf("service   %s (unit %s", stateOrUnknown(state), unit)
		if pid != "" && pid != "0" {
			if up, ok := unitUptime(unit); ok {
				fmt.Printf(", pid %s, up %s", pid, formatDuration(up))
			} else {
				fmt.Printf(", pid %s", pid)
			}
		}
		fmt.Println(")")
	}

	// Config: from the unit when present, else the default locations.
	cfgPath := "/var/lib/hangar/config.yaml"
	if content != "" {
		cfgPath = configPathForUnit(content)
	}
	cfg, cfgErr := config.LoadOrDefault(cfgPath)
	if cfgErr != nil {
		fmt.Printf("config    unreadable: %v (%s)\n", cfgErr, cfgPath)
	} else {
		bind, _ := server.EffectiveBind(cfg, "")
		fmt.Printf("panel     http://%s\n", bindHostPort(bind))
		fmt.Printf("accounts  %s\n", accountSummary(cfg))
		if n := len(cfg.APIKeys); n > 0 {
			fmt.Printf("api keys  %d configured (%s mode)\n", n, keyMode(cfg))
		} else {
			fmt.Printf("api keys  none — /v1 faces are open (create one in the panel: API keys)\n")
		}
	}

	// Health: 2-second probe against the same URL update uses.
	url := healthURL(content)
	if probeHealth(url) {
		fmt.Printf("health    ok (%s answered 200)\n", url)
	} else {
		fmt.Printf("health    not answering (%s) — check `hangar logs`\n", url)
	}
	return nil
}

// cmdLogs tails or dumps the unit's journal. Without a unit there is
// nothing to read — that is the honest error.
func cmdLogs(args []string) error {
	n := 50
	follow := false
	for _, a := range args {
		switch a {
		case "-f", "--follow":
			follow = true
		default:
			v, err := strconv.Atoi(a)
			if err != nil || v <= 0 || v > 100000 {
				return fmt.Errorf("usage: hangar logs [n] [-f]  (n = number of lines, default 50)")
			}
			n = v
		}
	}
	unit, _, err := detectUnit()
	if err != nil {
		return err
	}
	if unit == "" {
		return errors.New("no systemd unit found — there are no hangar service logs on this machine")
	}
	jargs := []string{"-u", unit, "--no-pager", "-o", "short-iso", "-n", strconv.Itoa(n)}
	if follow {
		jargs = []string{"-u", unit, "-o", "short-iso", "-n", strconv.Itoa(n), "-f"}
	}
	cmd := exec.Command("journalctl", jargs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			fmt.Fprintf(os.Stderr, "hangar: journalctl exited %d — reading the journal may need root: sudo hangar logs\n", exitErr.ExitCode())
			os.Exit(exitErr.ExitCode())
		}
		return fmt.Errorf("run journalctl: %w", err)
	}
	return nil
}

// ---- helpers ----

// probeHealth does one quick GET; false covers connection errors and
// non-200s alike (status does not need the difference, update does).
func probeHealth(url string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// accountSummary renders "N total, M enabled (codex 2, claude 1)" — or the
// honest zero-account line pointing at the fix.
func accountSummary(cfg *config.Config) string {
	total := len(cfg.Accounts)
	if total == 0 {
		return "none — add one with `hangar login codex` (or panel -> Accounts)"
	}
	enabled := 0
	byProvider := map[string]int{}
	var order []string
	for _, a := range cfg.Accounts {
		if a.IsEnabled() {
			enabled++
			if _, seen := byProvider[a.Provider]; !seen {
				order = append(order, a.Provider)
			}
			byProvider[a.Provider]++
		}
	}
	parts := make([]string, 0, len(order))
	for _, p := range order {
		parts = append(parts, fmt.Sprintf("%s %d", p, byProvider[p]))
	}
	enabledStr := strconv.Itoa(enabled)
	if enabled < total {
		enabledStr = fmt.Sprintf("%d of %d", enabled, total)
	}
	return fmt.Sprintf("%s enabled (%s)", enabledStr, strings.Join(parts, ", "))
}

// keyMode summarizes whether keys gate /v1 (they do once any exist).
func keyMode(cfg *config.Config) string {
	disabled := 0
	for _, k := range cfg.APIKeys {
		if k.Disabled {
			disabled++
		}
	}
	if disabled == 0 {
		return "all active"
	}
	return fmt.Sprintf("%d disabled", disabled)
}

// unitUptime computes how long the unit has been active, monotonic-clock
// exact: ActiveEnterTimestampMonotonic vs /proc/uptime (no timezone games).
func unitUptime(unit string) (time.Duration, bool) {
	monoStr := firstLine(mustSysctl("show", unit, "-p", "ActiveEnterTimestampMonotonic", "--value"))
	monoUsec, err := strconv.ParseFloat(strings.TrimSpace(monoStr), 64)
	if err != nil || monoUsec <= 0 {
		return 0, false
	}
	proc, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(proc))
	uptimeSecs, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	up := uptimeSecs - monoUsec/1e6
	if up < 0 {
		return 0, false
	}
	return time.Duration(up * float64(time.Second)), true
}

// formatDuration renders a duration as "3d 4h 12m" (or "12m 30s").
func formatDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// systemctlOutput runs systemctl capturing output; errors -> "" (status
// degrades gracefully line by line).
func systemctlOutput(args ...string) (string, error) {
	return systemctlCapture(args...)
}

// mustSysctl is systemctlOutput with the error flattened away.
func mustSysctl(args ...string) string {
	out, _ := systemctlCapture(args...)
	return out
}

// firstLine keeps a line clean for the compact screen.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return strings.TrimSpace(s)
}

// stateOrUnknown keeps the screen honest when systemctl says nothing.
func stateOrUnknown(state string) string {
	if state == "" {
		return "unknown"
	}
	return state
}
