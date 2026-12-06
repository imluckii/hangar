package main

// `hangar status` — one compact screen answering the five questions an
// operator actually has: is the service up, what version, for how long,
// where is the panel, and is anything configured behind it.
//
// `hangar status --health-url-only [--config PATH]` prints just the /health
// URL derived from the unit's (or an explicit) config. install.sh and the
// updater share this config parser so the port an install announces is the
// port the service actually binds (REL-20).
//
// `hangar logs [n] [-f|--follow] [-p|--priority LEVEL] [--since TIME]` —
// a journalctl wrapper with sane defaults (last 50 lines, no pager), wired
// to the same unit detection. Flags are parsed here and handed to
// journalctl as argv; no shell is ever invoked.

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
	healthOnly := fs.Bool("health-url-only", false, "print only the /health URL and exit")
	configFlag := fs.String("config", "", "read this config.yaml instead of the unit's")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar status [--health-url-only] [--config path]")
	}
	if *healthOnly {
		url, err := statusHealthURL(*configFlag)
		if err != nil {
			return err
		}
		fmt.Println(url)
		return nil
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

	// Config: explicit flag, then the unit, then the default locations.
	cfgPath := "/var/lib/hangar/config.yaml"
	if *configFlag != "" {
		cfgPath = *configFlag
	} else if content != "" {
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
	url, urlErr := statusHealthURL(*configFlag)
	if urlErr != nil {
		fmt.Printf("health    unknown (%v)\n", urlErr)
	} else if probeHealth(url) {
		fmt.Printf("health    ok (%s answered 200)\n", url)
	} else {
		fmt.Printf("health    not answering (%s) — check `hangar logs`\n", url)
	}
	return nil
}

// statusHealthURL resolves the URL install.sh and update poll. An explicit
// --config wins (the installer passes the file it just wrote); else the
// unit's config; else the standard install path. HANGAR_HEALTH_URL still
// overrides everything for tests and reverse proxies.
func statusHealthURL(explicitConfig string) (string, error) {
	if env := os.Getenv("HANGAR_HEALTH_URL"); env != "" {
		return env, nil
	}
	cfgPath := explicitConfig
	explicit := cfgPath != ""
	if cfgPath == "" {
		_, content, err := detectUnit()
		if err != nil {
			return "", err
		}
		cfgPath = configPathForUnit(content)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			// A machine without an install yet still gets a sensible
			// default; the status screen shows the health line as unknown
			// only when a real config exists but cannot be read.
			return healthURLFromBind("127.0.0.1:8080"), nil
		}
		return "", fmt.Errorf("read config %s: %w", cfgPath, err)
	}
	bind, _ := server.EffectiveBind(cfg, "")
	if bind == "" {
		bind = "127.0.0.1:8080"
	}
	return healthURLFromBind(bind), nil
}

// logsOptions is the parsed command line for `hangar logs`.
type logsOptions struct {
	lines    int
	follow   bool
	priority string
	since    string
}

const logsUsage = "usage: hangar logs [n] [-f|--follow] [-p|--priority debug|info|notice|warning|err|crit|alert|emerg] [--since TIME]"

// parseLogsArgs accepts the positional count in any position plus the
// documented flags. Priority aliases warn/error are canonicalized to the
// names journalctl documents.
func parseLogsArgs(args []string) (logsOptions, error) {
	opts := logsOptions{lines: 50}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-f" || a == "--follow":
			opts.follow = true
		case a == "-p" || a == "--priority":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s needs a level\n%s", a, logsUsage)
			}
			i++
			lvl, err := canonicalPriority(args[i])
			if err != nil {
				return opts, err
			}
			opts.priority = lvl
		case strings.HasPrefix(a, "--priority="):
			lvl, err := canonicalPriority(strings.TrimPrefix(a, "--priority="))
			if err != nil {
				return opts, err
			}
			opts.priority = lvl
		case a == "--since":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--since needs a journalctl time\n%s", logsUsage)
			}
			i++
			if args[i] == "" {
				return opts, fmt.Errorf("--since needs a journalctl time\n%s", logsUsage)
			}
			opts.since = args[i]
		case strings.HasPrefix(a, "--since="):
			opts.since = strings.TrimPrefix(a, "--since=")
			if opts.since == "" {
				return opts, fmt.Errorf("--since needs a journalctl time\n%s", logsUsage)
			}
		case strings.HasPrefix(a, "-"):
			return opts, fmt.Errorf("unknown flag %q\n%s", a, logsUsage)
		default:
			v, err := strconv.Atoi(a)
			if err != nil || v <= 0 || v > 100000 {
				return opts, fmt.Errorf("line count must be 1–100000, got %q\n%s", a, logsUsage)
			}
			opts.lines = v
		}
	}
	return opts, nil
}

// canonicalPriority maps the documented levels (plus the aliases people
// type) onto journalctl's names.
func canonicalPriority(level string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return "debug", nil
	case "info":
		return "info", nil
	case "notice":
		return "notice", nil
	case "warning", "warn":
		return "warning", nil
	case "err", "error":
		return "err", nil
	case "crit":
		return "crit", nil
	case "alert":
		return "alert", nil
	case "emerg":
		return "emerg", nil
	default:
		return "", fmt.Errorf("unknown priority %q (want debug|info|notice|warning|err|crit|alert|emerg)\n%s", level, logsUsage)
	}
}

// journalArgs builds journalctl's argv. No shell, no string joining: every
// value is a separate argument, so a --since value can never be executed.
func journalArgs(unit string, opts logsOptions) []string {
	args := []string{"-u", unit, "--no-pager", "-o", "short-iso", "-n", strconv.Itoa(opts.lines)}
	if opts.priority != "" {
		args = append(args, "-p", opts.priority)
	}
	if opts.since != "" {
		args = append(args, "--since", opts.since)
	}
	if opts.follow {
		args = append(args, "-f")
	}
	return args
}

// cmdLogs tails or dumps the unit's journal. Without a unit there is
// nothing to read — that is the honest error.
func cmdLogs(args []string) error {
	opts, err := parseLogsArgs(args)
	if err != nil {
		return err
	}
	unit, _, err := detectUnit()
	if err != nil {
		return err
	}
	if unit == "" {
		return errors.New("no systemd unit found — there are no hangar service logs on this machine")
	}
	cmd := exec.Command("journalctl", journalArgs(unit, opts)...)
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
