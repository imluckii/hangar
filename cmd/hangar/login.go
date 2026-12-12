package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/provider/zai"
	"golang.org/x/term"
)

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to config.yaml (default: the installed service's file)")
	label := fs.String("label", "", "account label (defaults to the account email)")
	apiKey := fs.String("api-key", "", "API key for key-based providers (opencode-go/zai/custom), or for grok the path to an existing CLI auth.json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: hangar login [--config PATH] [--label NAME] [--api-key KEY|FILE] <provider>  (providers: %s)",
			strings.Join(loginProviderNames(), ", "))
	}
	provName := strings.ToLower(fs.Arg(0))

	// REL-09: the service and `hangar login` must agree on the config file.
	// Without an explicit --config, read the installed unit's config instead
	// of whatever directory the operator happens to be in. The flag stays
	// before the provider positional because Go's flag package stops at the
	// first non-flag argument.
	path := strings.TrimSpace(*configPath)
	if path == "" {
		path = defaultLoginConfigPath()
	}
	cfgMgr, err := config.NewManager(path, nil)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	current := cfgMgr.Current()
	if !current.KnownProvider(provName) {
		return fmt.Errorf("unknown provider %q (available: %s)", provName, strings.Join(loginProviderNames(), ", "))
	}
	if !current.ProviderEnabled(provName) {
		return fmt.Errorf("Provider unavailable in this configuration")
	}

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
		if key := strings.TrimSpace(*apiKey); key != "" {
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, key, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	case "opencode-go":
		fmt.Println("hangar login (opencode-go) — API key")
		fmt.Println()
		client := opencodego.New(current.Providers.OpencodeGo, current.DataDir)
		if key := strings.TrimSpace(*apiKey); key != "" {
			res, err = client.LoginWithKey(ctx, &termLoginUI{}, key, provider.LoginOptions{Label: *label})
		} else {
			res, err = client.Login(ctx, &termLoginUI{}, provider.LoginOptions{Label: *label})
		}
	default:
		// A registered custom provider: the definition supplies the base URL,
		// the auth header shape and the catalog the key is proved against.
		def := current.EffectiveCustomProviders()[provName]
		client := custom.New(provName, def, current.DataDir)
		fmt.Printf("hangar login (%s) — %s API key\n", provName, def.Label)
		fmt.Println()
		key, kerr := resolveCustomAPIKey(*apiKey, client.APIKeyEnv())
		if kerr != nil {
			err = kerr
			break
		}
		res, err = client.LoginWithKey(ctx, &termLoginUI{}, key, provider.LoginOptions{Label: *label})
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
	// reload picks it up on a running server; re-logins refresh the auth
	// file in place and the running server picks up the new token automatically.
	reauthed := false
	if _, exists := cfgMgr.Current().AccountByID(res.ID); exists {
		reauthed = true
	} else if _, err := cfgMgr.Edit(func(c *config.Config) {
		if _, exists := c.AccountByID(res.ID); exists {
			reauthed = true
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
	if reauthed {
		fmt.Printf("account re-authenticated: %s (plan: %s)\n", res.ID, plan)
	} else {
		fmt.Printf("account registered: %s (plan: %s)\n", res.ID, plan)
	}
	if res.Email != "" {
		fmt.Printf("  email:     %s\n", res.Email)
	}
	fmt.Printf("  auth file: %s\n", res.AuthFile)
	fmt.Printf("  config:    %s\n", path)
	fmt.Println()
	if reauthed {
		fmt.Println("If `hangar serve` is already running it reloads the refreshed credentials automatically.")
	} else {
		fmt.Println("If `hangar serve` is already running it picks the account up via hot reload.")
	}
	return nil
}

// defaultLoginConfigPath resolves the config path the installed service
// actually serves, so a repair command run from any directory edits the same
// file. A machine with no installed unit keeps the historical relative path.
func defaultLoginConfigPath() string {
	if _, content, err := detectUnit(); err == nil && content != "" {
		if p := configPathForUnit(content); p != "" {
			return p
		}
	}
	return "config.yaml"
}

// loginProviderNames lists the built-ins in picker order plus the custom ids
// the loaded configuration registers, for usage text.
func loginProviderNames() []string {
	names := []string{"codex", "claude", "grok", "opencode-go", "zai"}
	cfg, err := config.LoadOrDefault(defaultLoginConfigPath())
	if err != nil {
		return names
	}
	for id := range cfg.EffectiveCustomProviders() {
		names = append(names, id)
	}
	sort.Strings(names[5:])
	return names
}

// resolveCustomAPIKey gets a custom provider's key in the documented order:
// --api-key, then <ID>_API_KEY, then a prompt on stdin. A terminal prompt is
// blind; piped stdin is read as one value so `printf %s "$KEY" | hangar
// login ID` works in a script.
func resolveCustomAPIKey(explicit, envName string) (string, error) {
	if key := strings.TrimSpace(explicit); key != "" {
		return key, nil
	}
	if key := strings.TrimSpace(os.Getenv(envName)); key != "" {
		return key, nil
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "Paste the custom provider API key (hidden): ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("read API key: %w", err)
		}
		if key := strings.TrimSpace(string(raw)); key != "" {
			return key, nil
		}
		return "", fmt.Errorf("no API key provided (set %s, pass --api-key, or paste one)", envName)
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read API key from stdin: %w", err)
	}
	if key := strings.TrimSpace(string(raw)); key != "" {
		return key, nil
	}
	return "", fmt.Errorf("no API key provided (set %s, pass --api-key, or pipe one on stdin)", envName)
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
