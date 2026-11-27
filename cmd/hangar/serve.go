package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/provider/tinygrad"
	"github.com/imluckii/hangar/internal/provider/zai"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := fs.String("config", "config.yaml", "path to config.yaml")
	bind := fs.String("bind", "", "override server.bind for this run")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Peek at the config to set the log level before anything else builds a
	// logger: capturing slog.Default() before SetDefault mangles output.
	peek, err := config.LoadOrDefault(*configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger := newLogger(peek.LogLevel)
	slog.SetDefault(logger)

	cfgMgr, err := config.NewManager(*configPath, logger)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// --bind overrides the listen address for THIS run only: validate it
	// early (typos die before the watcher starts) but never write it into
	// the config snapshot — a later panel/wizard save must not persist a
	// one-shot flag. EffectiveBind folds it in below.
	if *bind != "" {
		probe := cfgMgr.Current().Clone()
		probe.Server.Bind = *bind
		if err := probe.Validate(); err != nil {
			return err
		}
	}

	// First run on a TTY: offer the admin password wizard before anything
	// binds. Headless starts skip it and keep the loopback bootstrap path.
	if err := runFirstRunWizard(cfgMgr, os.Stdin, os.Stdout); err != nil {
		return err
	}

	// First-run security: while no admin password exists the panel and admin
	// API are open by definition, so the listener stays on loopback — no
	// flag can widen it; the configured bind applies after a password is
	// set (via the wizard above or the printed bootstrap curl).
	effectiveBind, forcedLoopback := server.EffectiveBind(cfgMgr.Current(), *bind)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Hot reload: file watcher swaps snapshots for everything downstream.
	go func() {
		if err := cfgMgr.Watch(ctx); err != nil {
			logger.Error("config watcher stopped", "error", err)
		}
	}()

	current := cfgMgr.Current()
	codexProvider := codex.New(current.Providers.Codex, current.DataDir)
	claudeProvider := claude.New(current.Providers.Claude, current.DataDir)
	grokProvider := grok.New(current.Providers.Grok, current.DataDir)
	goProvider := opencodego.New(current.Providers.OpencodeGo, current.DataDir)
	zaiProvider := zai.New(current.Providers.Zai, current.DataDir)
	tinygradProvider := tinygrad.New(current.Providers.Tinygrad, current.DataDir)
	providers := map[string]provider.Provider{
		codexProvider.Name():    codexProvider,
		claudeProvider.Name():   claudeProvider,
		grokProvider.Name():     grokProvider,
		goProvider.Name():       goProvider,
		zaiProvider.Name():      zaiProvider,
		tinygradProvider.Name(): tinygradProvider,
	}

	p := pool.New(cfgMgr, providers, logger)
	go refreshLoop(ctx, cfgMgr, providers, logger)

	// Usage events: sqlite (WAL) under the data dir, retention per config.
	dbPath := filepath.Join(current.DataDir, "usage.db")
	store, err := usage.Open(dbPath, usage.Options{
		Retention: current.Usage.Retention.D(),
		Logger:    logger,
	})
	if err != nil {
		return fmt.Errorf("open usage store: %w", err)
	}
	defer func() {
		if cerr := store.Close(); cerr != nil {
			logger.Warn("usage store close", "error", cerr)
		}
	}()

	// Consumer keys: rate limits + last_used bookkeeping with debounced
	// write-back to config.yaml.
	keys := auth.NewKeyStore(cfgMgr, logger)
	go keys.Run(ctx, 30*time.Second)

	srv := server.New(server.Options{
		Config:     cfgMgr,
		Pool:       p,
		Providers:  providers,
		Keys:       keys,
		Version:    version,
		Logger:     logger,
		Usage:      store,
		UsageQuery: store,
		QuotaStore: store,
		EnvStore:   store,
		ModelSync:  store,
		// Model-ownership hooks for chat routing: which pool serves a
		// given model id (all cached in-process, no per-request
		// upstream round-trips).
		CodexServesModel: codexProvider.ServesModel,
		GrokServesModel:  grokProvider.ServesModel,
		ZaiServesModel: func(ctx context.Context, model string) (bool, error) {
			for _, a := range current.EnabledAccounts() {
				if a.Provider == zaiProvider.Name() {
					acct := provider.Account{ID: a.ID, Provider: a.Provider, Label: a.Label, AuthFile: a.AuthFile}
					return zaiProvider.ServesModel(ctx, acct, model)
				}
			}
			return false, nil
		},
		TinygradServesModel: func(ctx context.Context, model string) (bool, error) {
			// Read the LIVE config, not the boot snapshot: the account is
			// usually hot-loaded after startup (config watcher), and a
			// frozen snapshot would keep ownership dark until a restart.
			for _, a := range cfgMgr.Current().EnabledAccounts() {
				if a.Provider == tinygradProvider.Name() {
					acct := provider.Account{ID: a.ID, Provider: a.Provider, Label: a.Label, AuthFile: a.AuthFile}
					return tinygradProvider.ServesModel(ctx, acct, model)
				}
			}
			return false, nil
		},
		OpencodeGoServesModel: goProvider.ServesModel,
	})

	// Quota history sampler: one goroutine, dies with the server's ctx.
	go srv.SampleQuotaSnapshots(ctx, 5*time.Minute)
	// Background usage reporters: bounded, cached provider usage checks
	// (OpenCode Go, Z.AI, Grok; optional Cursor). One goroutine, no
	// inference calls, dies with ctx.
	go srv.StartQuotaPollers(ctx)

	if forcedLoopback {
		logger.Warn("first run: no admin password set — panel and API stay loopback-only",
			"bind", effectiveBind, "configured_bind", cfgMgr.Current().Server.Bind, "flag_bind", boolStr(*bind != ""))
		logger.Info("set the admin password (>= 8 chars) to finish setup:")
		logger.Info(fmt.Sprintf("  curl -X POST http://%s/api/admin/password -H 'Content-Type: application/json' -d '{\"password\":\"<choose-a-password>\"}'", effectiveBind))
		logger.Info("after setting it, restart hangar to bind as configured (server.bind / --bind applies verbatim; ':8080' exposes the panel to the network on purpose)")
	} else if !server.IsLoopbackBind(effectiveBind) {
		logger.Warn("server.bind is not loopback — the panel and API are reachable from the network",
			"bind", effectiveBind, "admin_password", boolStr(cfgMgr.Current().Admin.PasswordHash != ""))
	}

	if len(cfgMgr.Current().EnabledAccounts()) == 0 {
		logger.Warn("no accounts configured; run `hangar login codex`, `hangar login grok` or `hangar login claude` to add one — /v1 faces will answer 503 until then")
	}
	if len(cfgMgr.Current().APIKeys) == 0 {
		if !server.IsLoopbackBind(effectiveBind) {
			logger.Warn("no consumer API keys configured AND server.bind is non-loopback — /v1 faces are open to the network; create keys via the panel (API keys) or POST /api/admin/keys")
		} else {
			logger.Warn("no consumer API keys configured — /v1 faces are open; create keys via the panel (API keys) or POST /api/admin/keys")
		}
	}

	return srv.Run(ctx, effectiveBind)
}

// boolStr renders a bool for log lines.
func boolStr(b bool) string {
	if b {
		return "set"
	}
	return "not set"
}

// refreshLoop refreshes account tokens in the background so requests never
// wait on OAuth: every minute, every enabled account gets Refresh() which
// only hits the network inside its 5-minute expiry margin.
func refreshLoop(ctx context.Context, cfgMgr *config.Manager, providers map[string]provider.Provider, logger *slog.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := cfgMgr.Current()
			for _, acct := range cfg.EnabledAccounts() {
				prov, ok := providers[acct.Provider]
				if !ok {
					continue
				}
				pa := provider.Account{ID: acct.ID, Provider: acct.Provider, Label: acct.Label, AuthFile: acct.AuthFile}
				if err := prov.Refresh(ctx, pa); err != nil {
					logger.Warn("background token refresh failed",
						"account", acct.ID, "provider", acct.Provider, "error", err)
				}
			}
		}
	}
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}
