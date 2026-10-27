package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
)

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	configPath := fs.String("config", "config.yaml", "path to config.yaml")
	label := fs.String("label", "", "account label (defaults to the account email)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: hangar login <provider>  (providers: codex)")
	}
	provName := strings.ToLower(fs.Arg(0))
	if provName != "codex" {
		return fmt.Errorf("unknown provider %q (available: codex; claude lands in M3)", provName)
	}

	cfgMgr, err := config.NewManager(*configPath, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	current := cfgMgr.Current()

	fmt.Println("hangar login (codex) — device-code flow")
	fmt.Println()

	client := codex.New(current.Providers.Codex, current.DataDir)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ui := &termLoginUI{}
	res, err := client.Login(ctx, ui, provider.LoginOptions{Label: *label})
	if err != nil {
		return err
	}

	// Register the account in config.yaml (the file is the truth). Hot
	// reload picks it up on a running server.
	if _, err := cfgMgr.Edit(func(c *config.Config) {
		if _, exists := c.AccountByID(res.ID); exists {
			return // already registered (re-login refreshes the auth file only)
		}
		c.Accounts = append(c.Accounts, config.Account{
			ID:       res.ID,
			Provider: res.Provider,
			Label:    res.Label,
			AuthFile: res.AuthFile,
		})
	}); err != nil {
		return fmt.Errorf("save account to config: %w", err)
	}

	fmt.Println()
	fmt.Printf("account registered: %s (plan: %s)\n", res.ID, res.PlanType)
	if res.Email != "" {
		fmt.Printf("  email:     %s\n", res.Email)
	}
	fmt.Printf("  auth file: %s\n", res.AuthFile)
	fmt.Printf("  config:    %s\n", *configPath)
	fmt.Println()
	fmt.Println("If `hangar serve` is already running it picks the account up via hot reload.")
	return nil
}

// termLoginUI prints device-flow steps for a human in a terminal (or over
// SSH). The human approves in their browser; hangar only polls.
type termLoginUI struct{}

func (termLoginUI) DeviceCode(verificationURL, userCode string) error {
	fmt.Println("  1. Open this URL in a browser (any device, phone included):")
	fmt.Println()
	fmt.Printf("     %s\n", verificationURL)
	fmt.Println()
	fmt.Println("  2. Enter this code:")
	fmt.Println()
	fmt.Printf("     %s\n", userCode)
	fmt.Println()
	fmt.Println("  3. Approve. Hangar is waiting (Ctrl-C to cancel)...")
	return nil
}

func (termLoginUI) Progress(msg string) {
	fmt.Printf("  · %s\n", msg)
}
