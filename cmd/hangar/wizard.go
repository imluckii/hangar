package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"golang.org/x/term"
)

// First-run wizard: when `serve` starts with no admin password and stdin is
// a terminal, ask for the password right there (typed blind, confirmed,
// minimum length enforced), write it to config.yaml and carry on with the
// configured bind. Headless starts (pipes, systemd, `curl | sh`) have no
// TTY and keep the M4 bootstrap path instead: loopback bind plus the
// printed curl one-liner — see docs/security.md.

// maxWizardAttempts bounds mistyped confirmations before giving up.
const maxWizardAttempts = 3

// errWizardAborted marks a wizard that could not complete (Ctrl-D, three
// failed attempts); serve exits instead of starting unprotected.
var errWizardAborted = errors.New("first-run wizard aborted")

// runFirstRunWizard prompts for the admin password when needed and possible:
// a password already exists -> no-op; stdin is not a TTY -> no-op (headless
// bootstrap). On success the hash is persisted via the config manager and
// hot-reload picks it up like any edit.
func runFirstRunWizard(cfgMgr *config.Manager, stdin *os.File, stdout io.Writer) error {
	if cfgMgr.Current().Admin.PasswordHash != "" {
		return nil // already set up; nothing to do
	}
	if !term.IsTerminal(int(stdin.Fd())) {
		return nil // headless: loopback + printed bootstrap curl
	}

	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "first run: no admin password is set — the panel and admin API")
	fmt.Fprintln(stdout, "are open to anyone who reaches this machine. Set one now; hangar")
	fmt.Fprintln(stdout, "then binds as configured in config.yaml.")
	fmt.Fprintln(stdout)

	password, err := promptNewPassword(stdout, func() ([]byte, error) {
		return term.ReadPassword(int(stdin.Fd()))
	})
	if err != nil {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "wizard aborted — no password was written.")
		fmt.Fprintln(stdout, "re-run `hangar serve` to try again, or set one over HTTP after boot:")
		fmt.Fprintln(stdout, "  curl -X POST http://127.0.0.1:8080/api/admin/password \\")
		fmt.Fprintln(stdout, fmt.Sprintf("       -H 'Content-Type: application/json' -d '{\"password\":\"…\"}' (min %d chars)", auth.MinAdminPassword))
		return err
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	// Edit saves the whole config: on a truly fresh box this also creates
	// config.yaml with defaults filled in.
	if _, err := cfgMgr.Edit(func(c *config.Config) { c.Admin.PasswordHash = hash }); err != nil {
		return fmt.Errorf("save admin password: %w", err)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "admin password written to %s — the panel login page is ready.\n", cfgMgr.Path())
	return nil
}

// promptNewPassword asks for a password twice (blind input) and enforces
// length + confirmation, with up to maxWizardAttempts tries. readSecret is
// injected so tests can script it; production passes term.ReadPassword.
func promptNewPassword(out io.Writer, readSecret func() ([]byte, error)) (string, error) {
	for attempt := 1; attempt <= maxWizardAttempts; attempt++ {
		fmt.Fprint(out, "Choose an admin password (blind input, min 8 chars): ")
		first, err := readLineSecret(readSecret)
		fmt.Fprintln(out)
		if err != nil {
			return "", errWizardAborted
		}
		fmt.Fprint(out, "Confirm: ")
		second, err := readLineSecret(readSecret)
		fmt.Fprintln(out)
		if err != nil {
			return "", errWizardAborted
		}
		if err := validateNewPassword(first, second); err != nil {
			fmt.Fprintf(out, "  ✗ %s\n", err)
			if attempt < maxWizardAttempts {
				fmt.Fprintf(out, "  (attempt %d of %d)\n", attempt, maxWizardAttempts)
			}
			continue
		}
		return first, nil
	}
	return "", errWizardAborted
}

// validateNewPassword enforces the wizard contract: confirmation match and
// the shared minimum length.
func validateNewPassword(first, second string) error {
	if first != second {
		return errors.New("passwords do not match")
	}
	if len(strings.TrimSpace(first)) < auth.MinAdminPassword {
		return fmt.Errorf("password must be at least %d characters (not counting surrounding spaces)", auth.MinAdminPassword)
	}
	if first != strings.TrimSpace(first) {
		return errors.New("password starts or ends with a space — strip it to avoid login surprises")
	}
	return nil
}

// readLineSecret reads one line of hidden input through readSecret. The
// secret is zeroed as soon as it is copied out.
func readLineSecret(readSecret func() ([]byte, error)) (string, error) {
	raw, err := readSecret()
	if err != nil && len(raw) == 0 {
		return "", err
	}
	line := strings.TrimSuffix(string(raw), "\n")
	line = strings.TrimSuffix(line, "\r")
	clear(raw)
	return line, nil
}
