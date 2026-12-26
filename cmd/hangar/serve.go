package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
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
	logger, levelVar := newLogger(peek.LogLevel)
	slog.SetDefault(logger)

	cfgMgr, err := config.NewManager(*configPath, logger)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	// A log_level edit applies live through this level control instead of
	// waiting for a restart.
	cfgMgr.SetLevelVar(levelVar)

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
	providers := map[string]provider.Provider{}
	// Boot registration is the eligibility decision: a built-in subscription
	// provider is built only when providers.<id>.enabled is explicitly true,
	// and every configured custom provider is built from its definition.
	// A live flip to false is still blocked per request in the server.
	if current.ProviderEnabled("codex") {
		p := codex.New(current.Providers.Codex, current.DataDir)
		providers[p.Name()] = p
	}
	if current.ProviderEnabled("claude") {
		p := claude.New(current.Providers.Claude, current.DataDir)
		providers[p.Name()] = p
	}
	if current.ProviderEnabled("grok") {
		p := grok.New(current.Providers.Grok, current.DataDir)
		providers[p.Name()] = p
	}
	if current.ProviderEnabled("opencode-go") {
		p := opencodego.New(current.Providers.OpencodeGo, current.DataDir)
		providers[p.Name()] = p
	}
	if current.ProviderEnabled("zai") {
		p := zai.New(current.Providers.Zai, current.DataDir)
		providers[p.Name()] = p
	}
	for id, settings := range current.EffectiveCustomProviders() {
		if !current.ProviderEnabled(id) {
			continue
		}
		providers[id] = custom.New(id, settings, current.DataDir)
	}
	// The legacy tinygrad package stays for `hangar login` (the admin
	// worker); serve no longer constructs it. A legacy tinygrad account is
	// served by the synthesized custom provider above.

	// One warning per account whose provider spelling has no client: the
	// row stays in the config but cannot route until it is fixed.
	unknownWarned := map[string]bool{}
	for _, a := range current.EnabledAccounts() {
		if _, ok := providers[a.Provider]; ok {
			continue
		}
		if unknownWarned[a.Provider] {
			continue
		}
		unknownWarned[a.Provider] = true
		logger.Warn("account provider is not registered; check the spelling and the provider's enabled flag",
			"provider", a.Provider, "account_id", a.ID)
	}

	// Model-ownership hooks for chat routing: which pool serves a given
	// model id (all cached in-process, no per-request upstream round-trips).
	codexServes := func(model string) bool {
		if p, ok := providers["codex"].(*codex.Client); ok {
			return p.ServesModel(model)
		}
		return false
	}
	grokServes := func(ctx context.Context, model string) (bool, error) {
		if p, ok := providers["grok"].(*grok.Client); ok {
			return p.ServesModel(ctx, model)
		}
		return false, nil
	}
	goServes := func(ctx context.Context, model string) (bool, error) {
		if p, ok := providers["opencode-go"].(*opencodego.Client); ok {
			return p.ServesModel(ctx, model)
		}
		return false, nil
	}
	zaiServes := func(ctx context.Context, model string) (bool, error) {
		p, ok := providers["zai"].(*zai.Client)
		if !ok {
			return false, nil
		}
		// Read the LIVE config: accounts are hot-loaded after startup, and a
		// frozen boot snapshot would keep ownership dark until a restart.
		for _, a := range cfgMgr.Current().EnabledAccounts() {
			if a.Provider != p.Name() {
				continue
			}
			acct := provider.Account{ID: a.ID, Provider: a.Provider, Label: a.Label, AuthFile: a.AuthFile}
			return p.ServesModel(ctx, acct, model)
		}
		return false, nil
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

	// Consumer keys: rate limits and each key's last use, persisted beside
	// the usage store. Nothing here writes config.yaml, so a config write is
	// always a real edit. The final flush is joined below, after the server
	// drains, so it lands before the process exits.
	keys := auth.NewKeyStoreWithState(cfgMgr, logger, filepath.Join(current.DataDir, auth.KeyStateFile))
	keysDone := make(chan struct{})
	go func() {
		defer close(keysDone)
		keys.Run(ctx, 30*time.Second)
	}()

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
		CodexServesModel:      codexServes,
		GrokServesModel:       grokServes,
		ZaiServesModel:        zaiServes,
		OpencodeGoServesModel: goServes,
	})

	// Quota history sampler: one goroutine, dies with the server's ctx.
	go srv.SampleQuotaSnapshots(ctx, 5*time.Minute)
	// The panel's release check, and the admin session carried across an
	// update's restart (read once, here, before the listener opens).
	srv.StartUpdateChecks(ctx)
	// Background usage reporters: bounded, cached provider usage checks
	// (OpenCode Go, Z.AI, Grok; optional Cursor). One goroutine, no
	// inference calls, dies with ctx.
	go srv.StartQuotaPollers(ctx)

	if forcedLoopback {
		logger.Warn("first run: no admin password set — panel and API stay loopback-only until one is set",
			"bind", effectiveBind, "configured_bind", cfgMgr.Current().Server.Bind,
			"flag_bind", boolStr(*bind != ""), "docs", "https://github.com/imluckii/hangar#first-run")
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

	// An enrolment interrupted between its key and its row leaves a key no
	// environment owns; clear those before the listener opens.
	if err := srv.ReconcileEnvironmentKeys(ctx); err != nil {
		logger.Warn("environment keys could not be reconciled", "error", err)
	}

	err = srv.Run(ctx, effectiveBind)
	<-keysDone
	return err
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

// newLogger builds the process logger. The returned LevelVar is the live
// level control: register it with the config manager (SetLevelVar) so a
// log_level edit applies without a restart.
func newLogger(level string) (*slog.Logger, *slog.LevelVar) {
	lv := new(slog.LevelVar)
	switch level {
	case "debug":
		lv.Set(slog.LevelDebug)
	case "warn":
		lv.Set(slog.LevelWarn)
	case "error":
		lv.Set(slog.LevelError)
	default:
		lv.Set(slog.LevelInfo)
	}
	// Under systemd the journal records every line at the same default
	// priority, so `journalctl -p` is useless. When stderr is a journal
	// stream, prefix each record with its syslog priority (debug=7, info=6,
	// warning=4, error=3); a plain terminal keeps plain text.
	if _, journaled := os.LookupEnv("JOURNAL_STREAM"); journaled {
		w := &priorityWriter{w: os.Stderr, mu: &sync.Mutex{}, startOfLine: true}
		base := slog.NewTextHandler(w, &slog.HandlerOptions{Level: lv})
		return slog.New(&journalHandler{inner: base, w: w}), lv
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv})), lv
}

// priorityWriter prefixes each line with the syslog priority of the record
// currently being handled. The handler holds mu for the whole record, so the
// prefix and its line can never interleave with another writer.
type priorityWriter struct {
	w           io.Writer
	mu          *sync.Mutex
	level       int
	startOfLine bool
}

func (p *priorityWriter) Write(b []byte) (int, error) {
	if p.startOfLine && len(b) > 0 {
		if _, err := fmt.Fprintf(p.w, "<%d>", p.level); err != nil {
			return 0, err
		}
	}
	n, err := p.w.Write(b)
	if n > 0 {
		p.startOfLine = b[n-1] == '\n'
	}
	return n, err
}

// journalHandler sets the priority for each record before the text handler
// writes it.
type journalHandler struct {
	inner slog.Handler
	w     *priorityWriter
}

func (h *journalHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *journalHandler) Handle(ctx context.Context, r slog.Record) error {
	h.w.mu.Lock()
	defer h.w.mu.Unlock()
	h.w.level = journalPriority(r.Level)
	return h.inner.Handle(ctx, r)
}

func (h *journalHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &journalHandler{inner: h.inner.WithAttrs(attrs), w: h.w}
}

func (h *journalHandler) WithGroup(name string) slog.Handler {
	return &journalHandler{inner: h.inner.WithGroup(name), w: h.w}
}

// journalPriority maps slog levels to syslog priorities.
func journalPriority(level slog.Level) int {
	switch {
	case level >= slog.LevelError:
		return 3
	case level >= slog.LevelWarn:
		return 4
	case level >= slog.LevelInfo:
		return 6
	default:
		return 7
	}
}
