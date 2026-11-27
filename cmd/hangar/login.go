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
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/provider/tinygrad"
	"github.com/imluckii/hangar/internal/provider/zai"
)

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	configPath := fs.String("config", "config.yaml", "path to config.yaml")
	label := fs.String("label", "", "account label (defaults to the account email)")
	apiKey := fs.String("api-key", "", "API key for key-based providers (opencode-go/zai), or for grok the path to an existing CLI auth.json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: hangar login <provider>  (providers: codex, claude, grok, opencode-go, zai, tinygrad)")
	}
	provName := strings.ToLower(fs.Arg(0))
	if provName != "codex" && provName != "claude" && provName != "grok" && provName != "opencode-go" && provName != "zai" && provName != "tinygrad" {
		return fmt.Errorf("unknown provider %q (available: codex, claude, grok, opencode-go, zai, tinygrad)", provName)
	}

	cfgMgr, err := config.NewManager(*configPath, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	current := cfgMgr.Current()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var res *provider.LoginResult
	switch provName {
	case "codex":
		fmt.Println("hangar login (codex) — device-code flow")
		fmt.Println()
		client := codex.New(current.Providers.Codex, current.DataDir)
		res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
	case "claude":
		fmt.Println("hangar login (claude) — browser OAuth flow")
		fmt.Println()
		client := claude.New(current.Providers.Claude, current.DataDir)
		res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
	case "grok":
		fmt.Println("hangar login (grok) — reuse the Grok CLI login or approve a device code")
		fmt.Println()
		client := grok.New(current.Providers.Grok, current.DataDir)
		if key := strings.TrimSpace(*apiKey); key != "" {
			// --api-key carries the path to an existing CLI login; Hangar
			// copies that session instead of starting a second one.
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, key, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	case "zai":
		fmt.Println("hangar login (zai) — coding plan API key")
		fmt.Println()
		client := zai.New(current.Providers.Zai, current.DataDir)
		if strings.TrimSpace(*apiKey) != "" {
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, *apiKey, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	case "tinygrad":
		fmt.Println("hangar login (tinygrad) — tiny corp LLM API key")
		fmt.Println()
		client := tinygrad.New(current.Providers.Tinygrad, current.DataDir)
		if strings.TrimSpace(*apiKey) != "" {
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, *apiKey, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	case "opencode-go":
		fmt.Println("hangar login (opencode-go) — API key")
		fmt.Println()
		client := opencodego.New(current.Providers.OpencodeGo, current.DataDir)
		if strings.TrimSpace(*apiKey) != "" {
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, *apiKey, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			fmt.Println()
			fmt.Println("login cancelled — no credentials were saved.")
			return nil
		}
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
	plan := res.PlanType
	if plan == "" {
		plan = "unknown"
	}
	fmt.Printf("account registered: %s (plan: %s)\n", res.ID, plan)
	if res.Email != "" {
		fmt.Printf("  email:     %s\n", res.Email)
	}
	fmt.Printf("  auth file: %s\n", res.AuthFile)
	fmt.Printf("  config:    %s\n", *configPath)
	fmt.Println()
	fmt.Println("If `hangar serve` is already running it picks the account up via hot reload.")
	return nil
}

// termLoginUI prints login steps for a human in a terminal (or over SSH).
// The human approves in their browser; hangar only waits. Device flows show
// a code; OAuth flows (claude) show only the authorize URL, so an empty
// user code skips the code step.
type termLoginUI struct{}

func (termLoginUI) DeviceCode(verificationURL, userCode string) error {
	fmt.Println("  1. Open this URL in a browser (any device, phone included):")
	fmt.Println()
	fmt.Printf("     %s\n", verificationURL)
	fmt.Println()
	if strings.TrimSpace(userCode) != "" {
		fmt.Println("  2. Enter this code:")
		fmt.Println()
		fmt.Printf("     %s\n", userCode)
		fmt.Println()
		fmt.Println("  3. Approve. Hangar is waiting (Ctrl-C to cancel)...")
		return nil
	}
	fmt.Println("  2. Authorize the account there; the browser lands on a local")
	fmt.Println("     callback and hangar picks up the token. On a headless box,")
	fmt.Println("     forward the callback port first, e.g.:")
	fmt.Println()
	fmt.Println("       ssh -L 54545:localhost:54545 <this-host>")
	fmt.Println()
	fmt.Println("  3. Hangar is waiting (Ctrl-C to cancel)...")
	return nil
}

func (termLoginUI) Progress(msg string) {
	fmt.Printf("  · %s\n", msg)
}
