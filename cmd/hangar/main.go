// Command hangar is the engine binary: `hangar serve` runs the proxy, engine
// `hangar login codex` adds a ChatGPT-plan account via the device flow.
package main

import (
	"fmt"
	"os"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

const usageText = `hangar - one endpoint for every AI subscription account

Usage:
  hangar serve [--config config.yaml] [--bind :8080]   run the engine
  hangar login codex [--config config.yaml] [--label N]
        add a ChatGPT-plan account (device-code flow; you approve in browser)
  hangar version                                        print the version

The YAML config file is the truth: accounts, routing, api keys and provider
settings live there, are hot-reloaded on change, and are edited by the admin
panel (M4) through the same file.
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
	case "version", "-v", "--version":
		fmt.Println("hangar " + version)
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
