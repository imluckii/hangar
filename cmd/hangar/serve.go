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

	if *bind != "" {
		cfg := cfgMgr.Current().Clone()
		cfg.Server.Bind = *bind
		if err := cfg.Validate(); err != nil {
			return err
		}
		cfgMgr.Update(cfg)
	}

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
	providers := map[string]provider.Provider{
		codexProvider.Name():  codexProvider,
		claudeProvider.Name(): claudeProvider,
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
		Keys:       keys,
		Version:    version,
		Logger:     logger,
		Usage:      store,
		UsageQuery: store,
	})

	if len(cfgMgr.Current().EnabledAccounts()) == 0 {
		logger.Warn("no accounts configured; run `hangar login codex` or `hangar login claude` to add one — /v1 faces will answer 503 until then")
	}
	if len(cfgMgr.Current().APIKeys) == 0 {
		logger.Warn("no consumer API keys configured — /v1 faces are open; create keys via POST /api/admin/keys")
	}

	return srv.Run(ctx)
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
