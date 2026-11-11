// Command hangar is the engine binary: `hangar serve` runs the proxy, engine
// `hangar login codex` adds a ChatGPT-plan account via the device flow.
package main

import (
	"fmt"
	"os"
)

// version/commit/date are set at build time via
// -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const usageText = `hangar - one endpoint for every AI subscription account

Usage:
  hangar serve [--config config.yaml] [--bind :8080]   run the engine
        first run on a TTY: prompts to set the admin password, then binds
        as configured; headless runs stay loopback-only and print a
        bootstrap curl one-liner until a password exists.
  hangar login codex|claude|grok|opencode-go|zai [--config config.yaml] [--label N]
        add a subscription account (codex: device-code flow you approve
        in a browser; claude: OAuth with a local callback; grok: reuse the
        Grok CLI login or approve a device code; opencode-go: static API
        key via --api-key, env or stdin)
  hangar service install [--config config.yaml] [--force]
        write /etc/systemd/system/hangar.service (WorkingDirectory on the
        config dir, Restart=on-failure) and enable --now it
  hangar service uninstall                                 reverse the above

Lifecycle:
  hangar update [--force]      download the newest release, swap the binary
                               atomically, restart the service and roll
                               back automatically if /health fails
  hangar status                service, version, uptime, panel URL,
                               accounts and health on one screen
  hangar logs [n] [-f]         last n journal lines (default 50), -f follows
  hangar uninstall [--purge]   stop + remove service and binary; asks
                               before deleting data (default: keep it)
  hangar version               print version, commit and build date

The YAML config file is the truth: accounts, routing, api keys and provider
settings live there, are hot-reloaded on change, and are edited by the admin
panel through the same file.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe(os.Args[2:])
	case "login":
		err = cmdLogin(os.Args[2:])
	case "service":
		err = cmdService(os.Args[2:])
	case "update":
		err = cmdUpdate(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "logs":
		err = cmdLogs(os.Args[2:])
	case "uninstall":
		err = cmdUninstall(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("hangar " + displayVersion())
	case "help", "-h", "--help":
		fmt.Print(usageText)
	default:
		fmt.Fprintf(os.Stderr, "hangar: unknown command %q\n\n", os.Args[1])
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "hangar: %v\n", err)
		os.Exit(1)
	}
}
