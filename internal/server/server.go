// Package server exposes Hangar's HTTP surface: /health, the OpenAI
// compatible proxy faces (/v1/chat/completions, /v1/responses, /v1/models),
// the native anthropic face (/v1/messages) and the admin API group
// /api/admin/* reserved for the panel.
package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/custom"
	"github.com/imluckii/hangar/internal/usage"
)

// Options wires the server together.
type Options struct {
	Config *config.Manager
	Pool   *pool.Pool
	// Providers backs the in-panel login wizard (provider login flows).
	// Nil disables the wizard endpoints.
	Providers map[string]provider.Provider
	// The ownership hooks report whether a built-in provider's in-process
	// catalog lists a model id (cached; the pool never dials upstream for
	// them). Routing credits a provider's cached listing first and the hook
	// on top, for an unrestricted request. A wired hook also marks the
	// provider as an ownership catalog: once its listing is a live read, "not
	// listed" is evidence that refuses an unknown model locally. A hook that
	// errors could not answer and claims nothing. Nil leaves the provider on
	// its listing alone, as before catalog-based routing.
	CodexServesModel      func(model string) bool
	GrokServesModel       func(ctx context.Context, model string) (bool, error)
	OpencodeGoServesModel func(ctx context.Context, model string) (bool, error)
	ZaiServesModel        func(ctx context.Context, model string) (bool, error)
	// TinygradServesModel is kept for the legacy tinygrad identity; a
	// configured tinygrad custom provider is proven per account instead.
	TinygradServesModel func(ctx context.Context, model string) (bool, error)
	// Keys owns consumer-key state (rate limits, last_used). Nil builds a
	// default store over Config.
	Keys *auth.KeyStore
	// AdminSessions mints/validates admin sessions. Nil builds one.
	AdminSessions *auth.SessionStore
	// UsageQuery feeds the admin usage endpoints. Nil disables them.
	UsageQuery usage.Query
	// QuotaStore persists usage-window snapshots for the quota history
	// chart and the account "last seen" column. Nil disables those.
	QuotaStore usage.QuotaStore
	// EnvStore persists connect environments + enroll tokens. Nil disables
	// the connect routes (enroll answers 503).
	EnvStore usage.EnvStore
	Version  string
	Logger   *slog.Logger
	Usage    usage.Sink // optional; nil disables event recording
	// ModelSync receives the full provider catalog snapshot on a cadence.
	// Nil disables catalog syncing.
	ModelSync interface {
		SyncModels(facts []usage.ModelFact, now time.Time)
	}
	// Updates points the panel's release check and Update button somewhere
	// other than an installed system. Nil is the installed layout (see
	// update.go); StartUpdateChecks runs the check.
	Updates *UpdateOptions
}

// Server is the Hangar HTTP handler plus lifecycle helpers.
type Server struct {
	// Populated only for existing JS and CSS assets in the embedded panel.
	panelGzip sync.Map // path -> func() []byte

	cfg            *config.Manager
	pool           *pool.Pool
	providers      map[string]provider.Provider
	codexServes    func(model string) bool
	grokServes     func(ctx context.Context, model string) (bool, error)
	goServes       func(ctx context.Context, model string) (bool, error)
	zaiServes      func(ctx context.Context, model string) (bool, error)
	tinygradServes func(ctx context.Context, model string) (bool, error)
	modelsCache    modelsCatalogCache
	keys           *auth.KeyStore
	sessions       *auth.SessionStore
	usageQ         usage.Query
	quota          usage.QuotaStore
	envs           usage.EnvStore
	version        string
	logger         *slog.Logger
	usage          usage.Sink
	modelSync      interface {
		SyncModels(facts []usage.ModelFact, now time.Time)
	}
	handler   http.Handler
	startedAt time.Time

	// Latest usage-window snapshot per account id, captured from upstream
	// response headers on each served request. Deliberately in-memory: the
	// next request refreshes it and a restart starts clean.
	limMu  sync.Mutex
	limits map[string]*provider.RateLimitSnapshot

	// Context window each provider named when it refused a prompt for
	// length ("provider/model" -> int64 tokens). In-memory: a restart
	// starts clean and the next too-long prompt teaches it again. See
	// context_window.go.
	learnedContext sync.Map

	// Background usage reporters: one cached normalized report per account
	// (plus the optional Cursor entry), with per-account attempt times so
	// checks are interval-cached. See quota_reporter.go.
	quotaMu       sync.Mutex
	quotaReports  map[string]*quotaReport
	quotaAttempts map[string]time.Time
	cursorReport  *quotaReport

	loginsMu sync.Mutex
	logins   map[string]*loginSession // in-panel login wizard sessions

	// loginLimit is the shared admin-password attempt limiter (per remote
	// address), so parallel guesses cannot amplify past the backoff.
	loginLimit *auth.LoginLimiter

	// hub fans the usage store's live tap out to the feed connections.
	hub *eventHub

	// sseDone is closed on graceful shutdown so open SSE loops exit instead
	// of holding Shutdown for its whole timeout.
	sseDone     chan struct{}
	sseDoneOnce sync.Once

	// t3Mu guards the t3 settings mirror; t3Synced is the fingerprint of
	// the last sync applied (or confirmed as a no-op), so config reloads
	// that touch nothing relevant never re-read the file. See t3_sync.go.
	t3Mu     sync.Mutex
	t3Synced string
	// The OpenCode worker serializes writes and coalesces catalog/reload events.
	opencodeWake chan string
	// pickerState is the relay-block and t3-mirror sync status the admin API
	// reports (see opencode_sync.go); allocated on first use.
	pickerStateOnce sync.Once
	pickerState     *pickerSync

	// listingRefresh holds the key scopes whose cached catalogs a
	// background refresh is updating, one at a time per scope.
	listingRefresh sync.Map

	// Rejection log throttle: the first invalid-key/key-throttle refusal in
	// each one-second interval is a WARN, repeats are DEBUG with a
	// suppression count on the next WARN (logging contract).
	rejectMu         sync.Mutex
	rejections       map[string]time.Time
	rejectSuppressed map[string]int

	// rootCtx is the parent of every request context. Cancelling it with
	// errServerShutdown is how a forced drain interrupts streaming replies
	// and websocket relays without guessing at connections.
	rootCtx    context.Context
	cancelRoot context.CancelCauseFunc

	// wsWG joins websocket handlers before the usage store closes.
	wsWG sync.WaitGroup

	// updates is the panel's release check and Update button (update.go).
	updates *updateFlow
}

// New builds the server (an http.Handler).
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Usage == nil {
		opts.Usage = usage.NoopSink{}
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Keys == nil {
		opts.Keys = auth.NewKeyStore(opts.Config, opts.Logger)
	}
	if opts.AdminSessions == nil {
		opts.AdminSessions = auth.NewSessionStore(24 * time.Hour)
	}
	s := &Server{
		cfg:  opts.Config,
		pool: opts.Pool, providers: opts.Providers,
		codexServes:    opts.CodexServesModel,
		grokServes:     opts.GrokServesModel,
		goServes:       opts.OpencodeGoServesModel,
		zaiServes:      opts.ZaiServesModel,
		tinygradServes: opts.TinygradServesModel,
		keys:           opts.Keys,
		sessions:       opts.AdminSessions,
		usageQ:         opts.UsageQuery,
		quota:          opts.QuotaStore,
		envs:           opts.EnvStore,
		version:        opts.Version,
		logger:         opts.Logger,
		usage:          opts.Usage,
		modelSync:      opts.ModelSync,
		startedAt:      time.Now(),
		limits:         make(map[string]*provider.RateLimitSnapshot),
		quotaReports:   make(map[string]*quotaReport),
		quotaAttempts:  make(map[string]time.Time),
		logins:         make(map[string]*loginSession),
		loginLimit:     auth.NewLoginLimiter(),
		sseDone:        make(chan struct{}),
		opencodeWake:   make(chan string, 1),
		updates:        newUpdateFlow(opts, opts.Version, opts.Logger),
	}
	s.rootCtx, s.cancelRoot = context.WithCancelCause(context.Background())
	// Last-good catalogs live under the data dir and load at boot as stale,
	// so a restart against an unreadable upstream still lists and routes on
	// the catalog Hangar last served. A provider whose ownership is its own
	// in-process set adopts the snapshot until the next live read.
	if cfg := opts.Config.Current(); cfg != nil && cfg.DataDir != "" {
		for name, models := range s.modelsCache.enablePersistence(cfg.DataDir, opts.Logger) {
			if restorer, ok := s.providers[name].(catalogRestorer); ok {
				ids := make([]string, len(models))
				for i, m := range models {
					ids[i] = m.ID
				}
				restorer.RestoreCatalog(ids)
			}
		}
	}
	// One store subscription feeds every feed connection (sequence ids +
	// Last-Event-ID replay live in the hub).
	if opts.UsageQuery != nil {
		s.hub = newEventHub(opts.UsageQuery)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", s.handleHealth)

	// Proxy faces (consumer API key auth when keys are configured).
	proxy := auth.ConsumerKeyAuthObserved(s.keys, func(r *http.Request, code string) {
		s.rejectRequest(r, code)
	})(http.HandlerFunc(s.handleProxy))
	mux.Handle("GET /v1/models", xAPIKeyAuth(proxy))
	mux.Handle("GET /models", xAPIKeyAuth(proxy))                  // codex CLI hits {base}/models directly
	mux.Handle("GET /v1/t3-model-preferences", xAPIKeyAuth(proxy)) // the t3 picker payload, see t3_sync.go
	mux.Handle("POST /v1/chat/completions", proxy)
	mux.Handle("POST /v1/responses", proxy)
	// Websocket handshakes for the responses face arrive as GET + Upgrade;
	// handleProxy answers 404 for a plain GET (no upgrade) as before.
	mux.Handle("GET /v1/responses", proxy)

	// Provider-native faces (anthropic /v1/messages) own their dialect:
	// anthropic auth spelling, routing preference and error shape.
	s.registerFaces(mux)

	// Management surface: cliproxy-compatible /v0/management/* endpoints
	// (usage-limit source for the T3 app). Key-authed like /v1/*, never
	// session-authed. See management.go.
	s.registerManagementRoutes(mux)

	// Admin API group: session gated (see admin.go for the routes).
	s.registerAdminRoutes(mux)

	// Connect surface: /connect.sh, public enroll, key-authed heartbeat,
	// plus the admin-side enroll-token/environment management routes.
	s.registerConnectRoutes(mux)

	// The installer, served like connect.sh so one hangar can seed the next.
	s.registerInstallScript(mux)

	// Everything else: the embedded SPA (with /api + /v1 reserved).
	mux.HandleFunc("/", s.handleSPA)

	s.handler = s.withMiddleware(mux)

	// Every config reload re-checks the t3 mirror off the reload goroutine:
	// the sync fingerprints what it would write and returns at once when
	// the hidden set (or the settings path) did not change.
	opts.Config.Subscribe(func(*config.Config) {
		go s.syncT3Preferences("config reload")
		s.queueOpencodeSync("config reload")
	})
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// shutdownDrainBudget is the graceful window for HTTP responses, upgraded
// connections and the SSE feed to finish after the request root is
// cancelled. E4 sets 5s; the data contract's 10s + 2s split is noted in the
// build report as a conflict resolved in favour of this package's spec.
const shutdownDrainBudget = 5 * time.Second

// Run serves on bind until ctx is done, then drains active requests within
// shutdownDrainBudget and closes whatever remains. The caller decides the
// address (see EffectiveBind for the first-run loopback rules).
func (s *Server) Run(ctx context.Context, bind string) error {
	httpServer := &http.Server{
		Addr:              bind,
		Handler:           s.handler,
		ReadHeaderTimeout: 30 * time.Second,
		ReadTimeout:       60 * time.Second, // headers plus body
		IdleTimeout:       90 * time.Second,
		// WriteTimeout stays zero: a streaming reply lives until the client
		// or the drain ends it, not on a fixed server deadline.
		BaseContext: func(net.Listener) context.Context { return s.rootCtx },
	}
	// Shutdown does not cancel request contexts; SSE loops would otherwise
	// hold the drain open. The root cancel below covers streams and WS.
	httpServer.RegisterOnShutdown(s.closeSSESubscribers)

	if s.modelSync != nil {
		go s.modelSyncLoop(ctx)
	}

	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return fmt.Errorf("server: listen %s: %w", bind, err)
	}
	s.logger.Info("hangar listening", "addr", ln.Addr().String(), "version", s.version)
	cfg := s.cfg.Current()
	s.logger.Info("ready",
		"addr", ln.Addr().String(),
		"version", s.version,
		"accounts_enabled", len(cfg.EnabledAccounts()),
		"accounts_total", len(cfg.Accounts),
		"api_keys", len(cfg.APIKeys),
		"hidden_models", len(cfg.HiddenModels()),
		"admin_auth", cfg.Admin.AuthMode)
	// Reconcile the t3 picker with the panel once at boot: whatever edited
	// the settings file while hangar was down, the panel is the truth.
	go s.syncT3Preferences("startup")
	go s.watchOpencodeCatalog(ctx)
	if cfg.T3.Settings != "" {
		go s.watchT3Caches(ctx, s.t3CacheDir(cfg))
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}

	stopStart := time.Now()
	// Cancel every request context with a distinct cause: handlers and the
	// usage event record "interrupted" instead of a client cancel.
	s.cancelRoot(errServerShutdown)
	s.closeSSESubscribers()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownDrainBudget)
	defer cancel()
	shutdownErr := httpServer.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		// Stragglers get force-closed; the close is what actually frees the
		// listener and hijacked peers when the graceful window is gone.
		if cerr := httpServer.Close(); cerr != nil {
			s.logger.Error("server_stop_failed",
				"outcome", "failed",
				"duration_ms", time.Since(stopStart).Milliseconds())
			return fmt.Errorf("server: shutdown: %w (force close: %v)", shutdownErr, cerr)
		}
	}

	// Join websocket handlers before the caller closes the usage store. The
	// remaining drain budget is the ceiling; an unbounded wait would hang a
	// stop on a peer that never reads.
	joined := make(chan struct{})
	go func() {
		s.wsWG.Wait()
		close(joined)
	}()
	var joinTimedOut bool
	select {
	case <-joined:
	case <-shutdownCtx.Done():
		joinTimedOut = true
	}

	duration := time.Since(stopStart).Milliseconds()
	if shutdownErr != nil || joinTimedOut {
		s.logger.Warn("server_stopped", "outcome", "forced", "duration_ms", duration)
	} else {
		s.logger.Info("server_stopped", "outcome", "drained", "duration_ms", duration)
	}
	return nil
}

// ---- shared handlers ----

// modelSyncLoop snapshots the full provider catalog into the usage store:
// once shortly after boot, then every 15 minutes. The store no-ops while
// the snapshot is unchanged, so this is free between catalog rotations.
func (s *Server) modelSyncLoop(ctx context.Context) {
	boot := time.NewTimer(8 * time.Second)
	defer boot.Stop()
	tick := time.NewTicker(15 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-boot.C:
			s.syncModelCatalog(ctx)
		case <-tick.C:
			s.syncModelCatalog(ctx)
		}
	}
}

func (s *Server) syncModelCatalog(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	catalog, err := s.providerCatalog(cctx)
	if err != nil {
		s.logger.Warn("model catalog sync skipped", "error", err)
		return
	}
	hidden := s.modelVisibility()
	facts := make([]usage.ModelFact, 0, len(catalog))
	for _, m := range catalog {
		f := usage.ModelFact{
			Provider: m.Provider,
			Name:     m.ID,
			Visible:  !hidden.rowHidden(m.Provider, m.ID),
		}
		if len(m.Raw) > 0 {
			var meta struct {
				DisplayName    string `json:"display_name"`
				Name           string `json:"name"`
				ContextWindow  int64  `json:"context_window"`
				MaxInputTokens int64  `json:"max_input_tokens"`
			}
			if json.Unmarshal(m.Raw, &meta) == nil {
				f.DisplayName = meta.DisplayName
				if f.DisplayName == "" {
					f.DisplayName = meta.Name
				}
				f.ContextWindow = meta.ContextWindow
				if f.ContextWindow == 0 {
					f.ContextWindow = meta.MaxInputTokens
				}
			}
		}
		// The panel's context fill reads this figure: a catalog that
		// publishes none still gets the operator pin or the learned window.
		f.ContextWindow = s.effectiveContextWindow(m.Provider, m.ID, f.ContextWindow)
		facts = append(facts, f)
	}
	s.modelSync.SyncModels(facts, time.Now())
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
	})
}

// handleProxy routes the /v1 faces through the pool to a provider.
func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/t3-model-preferences":
		s.handleT3ModelPreferences(w, r)
	case r.URL.Path == "/v1/models" || r.URL.Path == "/models":
		s.handleModels(w, r)
	case r.URL.Path == "/v1/chat/completions":
		s.handleCompletion(w, r, provider.FaceChatCompletions)
	case r.URL.Path == "/v1/responses":
		if r.Method == http.MethodGet && !isUpgradeRequest(r) {
			// Only websocket handshakes use GET here; anything else keeps
			// the pre-ws 404 shape.
			writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
			return
		}
		s.handleCompletion(w, r, provider.FaceResponses)
	default:
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
	}
}

// staleCatalogWarning announces a listing served from a provider's last-good
// catalog instead of a live read (RFC 9111 warning code 199, "miscellaneous
// persistent warning", is the one a cache may add to a stale representation).
const staleCatalogWarning = `199 hangar "model catalog stale; serving last good"`

// handleModels serves the model list in the dialect the client expects:
// codex CLI (client_version query or codex originator) gets the codex
// {models:[...]} shape from a codex account, everyone else gets the
// OpenAI list shape merged across every provider with a healthy account.
// Model listing routes through the pool's failover rules like any request.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	// The one account a key is scoped to may be paused: that is a 503 on
	// every face, never an empty or refused listing.
	if msg := s.pausedScopeMessage(r); msg != "" {
		writeError(w, http.StatusServiceUnavailable, msg, "server_error")
		return
	}
	if s.nativeModels(w, r) {
		return
	}
	if r.URL.Query().Get("client_version") != "" || strings.Contains(strings.ToLower(r.Header.Get("Originator")), "codex") {
		// Codex dialect, codex accounts only — the other providers cannot
		// execute that wire and must never leak into this listing.
		if _, scopeErr := s.providerScope("codex", auth.KeyScope(r),
			"no codex account configured; run `hangar login codex` first"); scopeErr != "" {
			writeError(w, http.StatusServiceUnavailable, scopeErr, "server_error")
			return
		}
		// through the shared catalog cache: an upstream that answers empty
		// (it gates its catalog by client_version) or times out serves the
		// last-good list instead of emptying the client's picker
		models, stale, err := s.codexCatalog(r.Context(), auth.KeyScope(r))
		if err != nil {
			s.writeUpstreamError(w, r, err)
			return
		}
		if stale {
			w.Header().Set("Warning", staleCatalogWarning)
		}
		// Visibility applies here too: hidden codex models vanish from
		// the codex CLI's list the same way they vanish from the merged
		// listing (the branch shape itself is untouched).
		hidden := s.modelVisibility()
		list := make([]json.RawMessage, 0, len(models))
		for _, m := range models {
			if hidden.rowHidden("codex", m.ID) {
				continue
			}
			list = append(list, json.RawMessage(m.Raw))
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": list})
		return
	}

	listings := s.fetchProviderModels(r.Context(), auth.KeyScope(r))
	merged, err := s.mergeModels(r.Context(), listings)
	if err != nil {
		s.writeUpstreamError(w, r, err)
		return
	}
	// Visibility was applied before dedupe so another visible provider can
	// still contribute a colliding id.
	hidden := s.modelVisibility()
	stale := false
	var body bytes.Buffer
	body.WriteString(`{"object":"list","data":[`)
	first := true
	for _, m := range merged {
		if hidden.rowHidden(m.Provider, m.ID) {
			continue
		}
		if listingStale(listings, m.Provider) {
			stale = true
		}
		if !first {
			body.WriteByte(',')
		}
		first = false
		if len(m.Raw) > 0 {
			// Native entry; a catalog that publishes no context window
			// gets one added (operator pin, else a window the provider
			// itself named). See context_window.go.
			body.Write(s.catalogEntry(m))
		} else {
			// Legacy in-process providers without native entries (test doubles).
			row := map[string]any{"id": m.ID, "object": "model", "owned_by": "hangar/" + m.Provider}
			if window := s.effectiveContextWindow(m.Provider, m.ID, 0); window > 0 {
				row["context_length"], row["context_window"] = window, window
			}
			raw, _ := json.Marshal(row)
			body.Write(raw)
		}
	}
	body.WriteString(`]}`)
	// A row served from last-good is announced, never silently passed off
	// as the provider's current catalog.
	if stale {
		w.Header().Set("Warning", staleCatalogWarning)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())

}

// mergedModel is one entry of the merged /v1/models listing.
type mergedModel struct {
	Raw      json.RawMessage // native catalog entry; Grok also exposes this on the wire
	ID       string
	Provider string
}

// chatOwnershipPrecedence is the one ordered chat-ownership precedence. A
// bare id belongs to the first provider here whose catalog names it: codex
// keeps its own models, then claude, the native Grok subscription and the
// zai plan; every configured custom provider (tinygrad among them) follows
// in sorted id order, and the opencode-go relay takes what is left. The
// merged listing's rank, request routing and scoped-key admission all read
// this one order, so the provider a listing shows and the provider a
// request runs on cannot disagree.
var chatOwnershipPrecedence = []string{"codex", "claude", "grok", "zai"}

// messagesNative names the providers that speak the anthropic wire
// themselves. On the messages face they come first, in ownership order;
// the rest serve that face through translation.
var messagesNative = map[string]bool{"claude": true, "grok": true, "opencode-go": true}

// completionPreference is the ownership precedence for one face, custom
// providers included at their sorted place. Face capability is the
// caller's check: a provider that cannot serve the face is skipped.
func (s *Server) completionPreference(face provider.Face) []string {
	order := make([]string, 0, len(chatOwnershipPrecedence)+4)
	order = append(order, chatOwnershipPrecedence...)
	order = append(order, s.customProviderOrder()...)
	order = append(order, "opencode-go")
	if face != provider.FaceMessages {
		return order
	}
	// The anthropic wire's own speakers first, everyone else after, each
	// group in ownership order.
	native := make([]string, 0, len(order))
	translated := make([]string, 0, len(order))
	for _, name := range order {
		if messagesNative[name] {
			native = append(native, name)
		} else {
			translated = append(translated, name)
		}
	}
	return append(native, translated...)
}

// modelsRank returns the merge precedence for provider under the current
// config: its position in the ownership order, after every configured
// provider when the name is unknown.
func (s *Server) modelsRank(name string) int {
	for i, candidate := range s.completionPreference(provider.FaceChatCompletions) {
		if candidate == name {
			return i
		}
	}
	return len(chatOwnershipPrecedence) + 64 // unknown / unregistered: after every configured provider
}

// mergedModels lists models across every provider that has an account in
// scope: one Models() call per provider (in parallel, 5s timeout each,
// routed through the pool's failover rules), failures skipped, ids
// deduped by ownership precedence on collisions. The consumer key's
// account scope restricts which accounts, and therefore which providers,
// contribute.
func (s *Server) mergedModels(ctx context.Context, keyScope []string) ([]mergedModel, error) {
	return s.mergeModels(ctx, s.fetchProviderModels(ctx, keyScope))
}

// mergeModels dedupes one set of provider listings into the merged
// /v1/models rows.
func (s *Server) mergeModels(ctx context.Context, listings []providerListing) ([]mergedModel, error) {
	vis := s.modelVisibility()

	// Catalog ownership follows chat ownership: a colliding id belongs to
	// the provider preferredChatProvider would execute it on, so the
	// listing and routing can never disagree. Ids nobody claims keep the
	// ownership-precedence tiebreak below.
	type contrib struct {
		provider string
		rank     int
		raw      json.RawMessage
	}
	byID := map[string][]contrib{}
	var order []string // first-seen id order keeps the output stable
	var firstErr error
	succeeded := false
	for _, l := range listings {
		if l.err != nil {
			if firstErr == nil {
				firstErr = l.err
			}
			continue
		}
		succeeded = true
		rank := s.modelsRank(l.provider)
		for _, m := range l.models {
			if m.ID == "" || vis.rowHidden(l.provider, m.ID) {
				continue
			}
			if _, seen := byID[m.ID]; !seen {
				order = append(order, m.ID)
			}
			byID[m.ID] = append(byID[m.ID], contrib{l.provider, rank, m.Raw})
		}
	}
	out := make([]mergedModel, 0, len(byID))
	for _, id := range order {
		cs := byID[id]
		owner := ""
		if pref := s.preferredChatProvider(ctx, id); pref != "" {
			for _, c := range cs {
				if c.provider == pref {
					owner = pref
					break
				}
			}
		}
		if owner == "" {
			best := cs[0]
			for _, c := range cs[1:] {
				if c.rank < best.rank {
					best = c
				}
			}
			owner = best.provider
		}
		for _, c := range cs {
			if c.provider == owner {
				out = append(out, mergedModel{ID: id, Provider: owner, Raw: c.raw})
				break
			}
		}
	}
	if len(out) == 0 && !succeeded {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, pool.ErrNoAccounts
	}
	return out, nil
}

// providerCatalog lists every (provider, id) row the enabled providers
// serve — no dedupe, so an id served by two providers appears once per
// provider. That is the admin visibility view; the merged /v1/models
// listing collapses collisions to one owner instead.
func (s *Server) providerCatalog(ctx context.Context) ([]mergedModel, error) {
	listings := s.fetchProviderModels(ctx, nil)

	var firstErr error
	out := make([]mergedModel, 0, 64)
	for _, l := range listings {
		if l.err != nil {
			if firstErr == nil {
				firstErr = l.err
			}
			continue
		}
		for _, m := range l.models {
			if m.ID == "" {
				continue
			}
			out = append(out, mergedModel{ID: m.ID, Provider: l.provider, Raw: m.Raw})
		}
	}
	if len(out) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return out, nil // no accounts is an empty admin catalog
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return s.modelsRank(out[i].Provider) < s.modelsRank(out[j].Provider)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// providerListing is one provider's raw model fetch: its models, or the
// failure that skipped it.
type providerListing struct {
	provider string
	models   []provider.Model
	err      error
	stale    bool // a failed refresh served last-good data to existing catalog consumers
}

// listingFresh reports whether a listing is a live, non-empty read: the
// only state in which "not listed" is evidence about a provider's catalog.
func listingFresh(l providerListing) bool {
	return l.err == nil && !l.stale && len(l.models) > 0
}

// listingClaims reports whether a listing names model, whatever its age.
func listingClaims(l providerListing, model string) bool {
	if len(l.models) == 0 {
		return false
	}
	for _, m := range l.models {
		if m.ID == model {
			return true
		}
	}
	return false
}

// listingStale reports whether a provider contributed from its last-good
// catalog rather than a live read.
func listingStale(listings []providerListing, provider string) bool {
	for _, l := range listings {
		if l.provider == provider {
			return l.stale
		}
	}
	return false
}

// fetchProviderModels runs one Models() call per provider that has an
// enabled registered account, in parallel (5s timeout each, riding the
// pool's failover rules), and returns the listings in merge-rank order.
// The consumer key's account scope restricts which accounts — and
// therefore which providers — contribute.
func (s *Server) fetchProviderModels(ctx context.Context, keyScope []string) []providerListing {
	return s.fetchModelCatalogs(ctx, s.cfg.Current(), keyScope, nil)
}

func (s *Server) fetchModelCatalogs(ctx context.Context, cfg *config.Config, keyScope []string, selected func(string) bool) []providerListing {
	byProvider := map[string][]string{}
	order := []string{}
	for _, a := range cfg.EnabledAccounts() {
		if !providerRoutable(cfg, a.Provider) {
			continue // live eligibility flip is enforced before routing
		}
		if _, registered := s.providers[a.Provider]; !registered {
			continue
		}
		if selected != nil && !selected(a.Provider) {
			continue
		}
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		if _, seen := byProvider[a.Provider]; !seen {
			order = append(order, a.Provider)
		}
		byProvider[a.Provider] = append(byProvider[a.Provider], a.ID)
	}
	sort.SliceStable(order, func(i, j int) bool {
		ri, rj := s.modelsRank(order[i]), s.modelsRank(order[j])
		if ri != rj {
			return ri < rj
		}
		return order[i] < order[j]
	})

	listings := make([]providerListing, len(order))
	var wg sync.WaitGroup
	for i, name := range order {
		scope := byProvider[name]
		wg.Add(1)
		go func(i int, name string, scope []string) {
			defer wg.Done()
			if models, ok := s.modelsCache.get(name, time.Now()); ok {
				listings[i] = providerListing{provider: name, models: models}
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			res, err := pool.Do(s.pool, cctx, "", "", scope,
				func(ctx context.Context, prov provider.Provider, acct provider.Account) (providerListing, error) {
					if catalog, ok := prov.(interface {
						ModelsWithFreshness(context.Context, provider.Account) ([]provider.Model, bool, error)
					}); ok {
						models, fresh, err := catalog.ModelsWithFreshness(ctx, acct)
						return providerListing{provider: name, models: models, stale: !fresh}, err
					}
					models, err := prov.Models(ctx, acct)
					return providerListing{provider: name, models: models}, err
				})
			if err != nil {
				// a failed refresh serves the last-good catalog: an
				// upstream read timing out must not empty a picker
				if last := s.modelsCache.lastGood(name); len(last) > 0 {
					listings[i] = providerListing{provider: name, models: last, stale: true}
					return
				}
				listings[i] = providerListing{provider: name, err: err}
				return
			}
			if len(res.Value.models) == 0 {
				// an upstream that answers empty (the codex backend gates
				// its catalog by client_version) must not empty it either
				if last := s.modelsCache.lastGood(name); len(last) > 0 {
					listings[i] = providerListing{provider: name, models: last, stale: true}
					return
				}
			}
			if !res.Value.stale {
				s.cacheProviderModels(name, res.Value.models)
			}
			listings[i] = res.Value
		}(i, name, scope)
	}
	wg.Wait()
	return listings
}

// cacheProviderModels stores one fresh listing. A model the listing added
// or dropped is news for the OpenCode relay sync, which wakes at once
// instead of waiting for its next tick; only a provider fronted by a
// block in the OpenCode config can change that file.
func (s *Server) cacheProviderModels(name string, models []provider.Model) {
	added, removed := s.modelsCache.put(name, models, time.Now())
	if !added && !removed {
		return
	}
	cfg := s.cfg.Current()
	if cfg.T3.OpencodeConfig != "" && opencodeBlockFor(cfg, name) != "" {
		s.queueOpencodeSync("provider catalog changed")
	}
}

// catalogRestorer is a provider whose ownership is an in-process catalog
// set (the codex client). The server hands it the persisted last-good
// listing at boot so the set is that catalog, not the built-in seed, until
// the next live read replaces it.
type catalogRestorer interface {
	RestoreCatalog(ids []string)
}

// modelVisibility is the request-time view of models.hidden from the live
// config snapshot (rebuilt per request; hot reload applies with no
// restart). Bare entries hide the id on every provider serving it;
// qualified "provider/id" entries hide one owner's row. Request gating
// excludes only that provider, preserving other owners of a colliding id.
type modelVisibility struct {
	bare      map[string]bool
	qualified map[string]bool // "provider/id"
}

// modelVisibility reads the hidden set from the current config snapshot
// through the one selector grammar every surface shares (admin, sync and
// routing cannot disagree). The zero value hides nothing, so the common
// no-block config costs no allocations.
func (s *Server) modelVisibility() modelVisibility {
	return modelVisibilityFromConfig(s.cfg.Current())
}

// rowHidden reports whether one catalog row (provider, id) is hidden.
func (v modelVisibility) rowHidden(provider, id string) bool {
	return v.bare[id] || v.qualified[provider+"/"+id]
}

// intersectIDs returns the ids of the second list that appear in the
// first, preserving the second list's order.
func intersectIDs(scope, ids []string) []string {
	allowed := make(map[string]bool, len(scope))
	for _, id := range scope {
		allowed[id] = true
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if allowed[id] {
			out = append(out, id)
		}
	}
	return out
}

// handleCompletion serves POST /v1/chat/completions and POST /v1/responses:
// route through the pool (session affinity, failover, cooldown), stream the
// provider reply back, and record one usage event per request.
func (s *Server) handleCompletion(w http.ResponseWriter, r *http.Request, face provider.Face) {
	// Websocket upgrade on the responses face takes the relay path first
	// (M2, dark until a client sends Upgrade). On upstream dial failure it
	// declines, falling through to the ordinary HTTP/SSE request below.
	if face == provider.FaceResponses && isUpgradeRequest(r) {
		if s.maybeResponsesWebsocket(w, r) {
			return
		}
	}

	started := time.Now()

	body, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBody+1))
	if err != nil {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, "failed to read request body", "invalid_request_error")
		return
	}
	if len(body) > maxProxyBody {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body exceeds %d MB limit", maxProxyBody>>20), "invalid_request_error")
		return
	}
	if len(body) == 0 {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, "empty request body", "invalid_request_error")
		return
	}
	probe := probeBody(body)
	model, stream := probe.Model, probe.Stream

	// The request names its model through the one selector grammar every
	// surface shares: "provider/id" is that provider's row, anything else
	// is a bare id. A qualified request is routed to the named provider and
	// forwarded with the bare id in place, so the upstream never sees a
	// Hangar-side prefix, and the usage row names the model that ran.
	asked, err := s.parseRequestModel(model)
	if err != nil {
		s.rejectRequest(r, usage.CodeInvalidRequest)
		writeErrorCode(w, http.StatusNotFound, notServedMessage(model), "invalid_request_error", codeModelNotServed)
		return
	}
	forward := body
	if asked.id != model {
		if forward, err = rewriteModelField(body, asked.id); err != nil {
			s.rejectRequest(r, usage.CodeInvalidRequest)
			writeError(w, http.StatusInternalServerError, "failed to rewrite the request model", "internal_error")
			return
		}
	}
	if t := telemetryFrom(r.Context()); t != nil {
		t.prepare(asked.id, stream, auth.KeyName(r))
	}
	if !stream {
		// Upstream execution plus reading the body share one 120s deadline;
		// streaming bodies stay governed by client and serve cancellation
		// after the head is committed.
		ctx, cancel := context.WithTimeout(r.Context(), nonStreamDeadline)
		defer cancel()
		r = r.WithContext(ctx)
	}

	req := &provider.Request{
		Face:   face,
		Model:  asked.id,
		Stream: stream,
		Body:   forward,
		Header: r.Header,
	}

	sessionKey := probe.sessionKey(r)
	scope, refusal := s.completionScope(r, face, asked)
	if refusal != nil {
		s.writeRoutingRefusal(w, r, refusal)
		return
	}
	scope, hidden := s.visibleScope(asked, scope)
	if hidden {
		s.rejectRequest(r, usage.CodeModelHidden)
		writeError(w, http.StatusNotFound, fmt.Sprintf("model '%s' is hidden", model), "invalid_request_error")
		return
	}
	res, err := pool.Do(s.pool, r.Context(), asked.id, sessionKey, scope,
		func(ctx context.Context, prov provider.Provider, acct provider.Account) (*provider.Response, error) {
			resp, err := prov.Execute(ctx, acct, req)
			if err != nil {
				return nil, err
			}
			return ensureNonEmpty(resp)
		})

	ev := usage.Event{
		Time:      started,
		AccountID: res.Account.ID,
		Provider:  res.ProviderName,
		Model:     asked.id,
		KeyName:   auth.KeyName(r),
		Face:      string(face),
		Stream:    stream,
		Status:    http.StatusOK,
		BytesIn:   int64(len(body)),
		Session:   sessionKey,
		UserAgent: r.UserAgent(),
		Attempts:  res.AttemptCount,
		Effort:    probe.requestEffort(),
	}
	if t := telemetryFrom(r.Context()); t != nil {
		t.setAttempts(res.AttemptCount)
	}
	if err != nil {
		// A caller who walked away is not an upstream error: the pool's
		// failure was our own canceled context.
		if isClientCancel(r, err) {
			ev.Status = statusClientClosed
			ev.ErrorKind = "cancel"
			ev.Error = "client canceled"
			ev.LatencyMS = time.Since(started).Milliseconds()
			s.recordEvent(r, ev, false)
			return
		}
		ev.Status = errorStatus(err)
		ev.ErrorKind = provider.Classify(err).String()
		ev.Error = err.Error()
		ev.LatencyMS = time.Since(started).Milliseconds()
		s.recordEvent(r, ev, false)
		// A 4xx the provider answered itself can name the model's context
		// window ("prompt has N tokens, but the model context is M"); the
		// next catalog read publishes it. See context_window.go.
		var status *provider.StatusError
		if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
			s.learnContextWindow(res.ProviderName, asked.id, []byte(status.Body))
		}
		s.writeUpstreamError(w, r, err)
		return
	}

	// A served request refreshes the account's usage-window snapshot (the
	// upstream ships fresh limit headers on every 200).
	if res.Value.RateLimits != nil {
		s.recordLimits(res.Account.ID, res.Value.RateLimits)
	}

	stats := s.copyResponse(w, r, res.Value)
	if stats.status >= 400 && stats.status < 500 {
		s.learnContextWindow(res.ProviderName, asked.id, stats.upstreamError)
	}
	ev.Status = stats.status
	ev.LatencyMS = time.Since(started).Milliseconds()
	ev.TTFTMS = stats.ttftMS
	ev.InputTok = stats.tokens.Input
	ev.OutputTok = stats.tokens.Output
	ev.CachedTok = stats.tokens.Cached
	ev.ReasoningTok = stats.tokens.Reasoning
	ev.CacheWriteTok = stats.tokens.CacheWrite
	ev.Finish = stats.finish
	ev.BytesOut = stats.bytesOut
	ev.GapP50MS, ev.GapMaxMS = stats.quality.GapP50MS, stats.quality.GapMaxMS
	ev.Stalls, ev.TPSP50 = stats.quality.Stalls, stats.quality.TPSP50
	ev.ToolCalls, ev.Tools, ev.Samples = stats.toolCalls, stats.tools, stats.samples
	switch {
	case stats.cancelled:
		ev.Status, ev.Error, ev.ErrorKind = statusClientClosed, "client canceled", "cancel"
		if t := telemetryFrom(r.Context()); t != nil {
			if cause := shutdownCause(r.Context()); cause != nil && errors.Is(cause, errServerShutdown) {
				t.markShutdown()
			} else {
				t.markCancelled()
			}
		}
	case stats.err != nil:
		ev.Error, ev.ErrorKind = stats.err.Error(), "stream"
		s.pool.Report(res.Account.ID, stats.err)
	}
	s.recordEvent(r, ev, stats.usageSeen)
}

// requestModel is the `model` one proxied request asked for, read through
// the selector grammar every surface shares (admin rows, the hidden list,
// the relay sync).
type requestModel struct {
	raw      string // exactly as the client sent it
	id       string // the id the owning provider receives
	provider string // set when the client qualified the id: "provider/id"
}

// parseRequestModel resolves the request's model string. A qualified
// selector names one provider's row; "*/id" and any other first segment
// belong to the bare id (zai-org/GLM-5.3-Flash is a tinygrad model, not a
// provider prefix). A missing model is left for the provider to validate;
// a selector the grammar rejects names nothing any provider serves.
func (s *Server) parseRequestModel(raw string) (requestModel, error) {
	if raw == "" {
		return requestModel{}, nil
	}
	selector, err := s.cfg.Current().ParseModelSelector(raw)
	if err != nil {
		return requestModel{}, err
	}
	asked := requestModel{raw: raw, id: selector.Model}
	if selector.Qualified() {
		asked.provider = selector.Provider
	}
	return asked, nil
}

// codeModelNotServed is the machine code on a request refused because no
// configured provider serves the model it named.
const codeModelNotServed = "model_not_served"

// notServedMessage is the caller-facing text for an unserved model.
func notServedMessage(model string) string {
	return fmt.Sprintf("model '%s' is not served by any configured provider", model)
}

// catalogUnavailableMessage answers a request whose owner can no longer be
// verified: the provider's catalog is down past the grace that lets its
// last good listing speak.
const catalogUnavailableMessage = "provider catalog unavailable; retry shortly"

// routingRefusal is a request the gateway refuses before the pool: no
// account may execute it and no upstream is dialled.
type routingRefusal struct {
	status  int
	usage   string // the fixed code recorded for the refused request
	message string
	code    string // machine code in the OpenAI error document ("" for none)
	// native marks a key-scope refusal: when the key's own provider has
	// observed how its backend rejects a model, that error answers first
	// (model is the string it is phrased for).
	native bool
	model  string
}

// notServed refuses a model no configured provider serves; why, when set,
// names the specific reason instead of the general one.
func notServed(model, why string) *routingRefusal {
	message := notServedMessage(model)
	if why != "" {
		message = why
	}
	return &routingRefusal{status: http.StatusNotFound, usage: usage.CodeInvalidRequest, message: message, code: codeModelNotServed}
}

func hiddenRefusal(model string) *routingRefusal {
	return &routingRefusal{status: http.StatusNotFound, usage: usage.CodeModelHidden, message: fmt.Sprintf("model '%s' is hidden", model)}
}

func pausedRefusal(message string) *routingRefusal {
	return &routingRefusal{status: http.StatusServiceUnavailable, usage: usage.CodeNoAccounts, message: message}
}

func catalogUnavailableRefusal() *routingRefusal {
	return &routingRefusal{status: http.StatusServiceUnavailable, usage: usage.CodeNoAccounts, message: catalogUnavailableMessage}
}

// scopeRefusal converts a scope resolution's explanation into a refusal:
// a scoped key answers 404 in its provider's own model-access dialect, an
// unrestricted key answers 503 (no eligible account).
func scopeRefusal(scoped bool, message, model string) *routingRefusal {
	if message == "" {
		return nil
	}
	if scoped {
		return &routingRefusal{status: http.StatusNotFound, usage: usage.CodeModelOutOfScope, message: message, native: true, model: model}
	}
	return &routingRefusal{status: http.StatusServiceUnavailable, usage: usage.CodeNoAccounts, message: message}
}

// writeRoutingRefusal answers a refused request in the OpenAI error shape.
func (s *Server) writeRoutingRefusal(w http.ResponseWriter, r *http.Request, refusal *routingRefusal) {
	s.rejectRequest(r, refusal.usage)
	if refusal.native && s.writeModelScopeError(w, r, refusal.model) {
		return
	}
	writeErrorCode(w, refusal.status, refusal.message, "invalid_request_error", refusal.code)
}

// completionScope resolves which account ids may serve one proxy request
// (the pool itself is model-blind). A qualified "provider/id" routes to
// that provider. A scoped key admits only models its own accounts'
// catalogs list. An unrestricted key routes a bare id to the provider that
// owns it and, when no catalog claims it, refuses locally if every
// ownership catalog answered, or falls back to the model-blind built-in
// pool when one could not (a catalog outage must not refuse a model that
// is merely unverifiable right now).
func (s *Server) completionScope(r *http.Request, face provider.Face, asked requestModel) ([]string, *routingRefusal) {
	keyScope := auth.KeyScope(r)
	if asked.raw == "" {
		return keyScope, nil // let the vendor validate a missing model field
	}
	if message := s.pausedScopeMessage(r); message != "" {
		return nil, pausedRefusal(message)
	}
	if asked.provider != "" {
		return s.qualifiedScope(r.Context(), face, asked, keyScope)
	}
	if len(keyScope) > 0 {
		return s.scopedCompletionScope(r.Context(), face, asked.id, keyScope)
	}
	return s.unscopedScope(r.Context(), face, asked)
}

// pausedScopeMessage reports the 503 text for a consumer key whose account
// scope holds only paused accounts: every face answers that the account is
// paused, never a 404 that reads like an unknown model. It returns "" for
// an unrestricted key, a key with an enabled account in scope, or a scope
// naming an account the config no longer knows.
func (s *Server) pausedScopeMessage(r *http.Request) string {
	scope := auth.KeyScope(r)
	if len(scope) == 0 {
		return ""
	}
	cfg := s.cfg.Current()
	paused := make([]string, 0, len(scope))
	for _, id := range scope {
		known := false
		for _, a := range cfg.Accounts {
			if a.ID != id {
				continue
			}
			known = true
			if a.IsEnabled() {
				return ""
			}
			paused = append(paused, a.ID)
		}
		if !known {
			return ""
		}
	}
	switch len(paused) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("account %s is paused", paused[0])
	}
	return fmt.Sprintf("accounts %s are paused", strings.Join(paused, ", "))
}

// qualifiedScope resolves "provider/id" for the OpenAI faces. The named
// provider serves the request when it is enabled, registered and holds an
// enabled account inside the key's scope; its own catalog does not gate
// it, because the client named the provider and the provider is the
// authority on its models. A custom provider still needs a catalog, to
// pick which of its accounts' credentials may run the model.
func (s *Server) qualifiedScope(ctx context.Context, face provider.Face, asked requestModel, keyScope []string) ([]string, *routingRefusal) {
	name := asked.provider
	if !s.faceCapable(name, face) {
		return nil, notServed(asked.raw, fmt.Sprintf("provider %q cannot serve this API face", name))
	}
	if len(s.enabledAccounts(name, keyScope)) == 0 {
		if len(keyScope) > 0 && len(s.enabledAccounts(name, nil)) > 0 {
			return nil, scopeRefusal(true, fmt.Sprintf("no %s account is inside this API key's account scope", name), asked.raw)
		}
		return nil, notServed(asked.raw, "")
	}
	if isBuiltinProvider(name) {
		// Accounts are in scope by the check above, so this cannot come back empty.
		scope, _ := s.providerScope(name, keyScope, "")
		return scope, nil
	}
	ids, evidence := s.customOwnership(ctx, name, asked.id, keyScope)
	if evidence.unavailable > 0 {
		return nil, catalogUnavailableRefusal()
	}
	if len(ids) == 0 {
		return nil, scopeRefusal(len(keyScope) > 0,
			fmt.Sprintf("no %s account whose own catalog serves model %q", name, asked.id), asked.raw)
	}
	return ids, nil
}

// scopedCompletionScope only admits models listed by an account the key
// can use. Unknown or inaccessible models never reach an executor, even
// when an ownership lookup fails or another provider could accept them.
// The owner is picked in the one ownership precedence, so a key covering
// two providers that share an id routes it to the provider the listing
// shows.
func (s *Server) scopedCompletionScope(ctx context.Context, face provider.Face, model string, keyScope []string) ([]string, *routingRefusal) {
	owner, evidence := s.chatOwner(ctx, face, model, keyScope)
	if owner == "" {
		if evidence.expired {
			return nil, catalogUnavailableRefusal()
		}
		return nil, scopeRefusal(true, fmt.Sprintf("model %q is not available within this API key's account scope", model), model)
	}
	if isBuiltinProvider(owner) {
		scope, message := s.providerScope(owner, keyScope, "no account available within this API key's account scope")
		return scope, scopeRefusal(true, message, model)
	}
	ids := s.customScopeAccounts(ctx, owner, face, model, keyScope)
	if len(ids) == 0 {
		return nil, scopeRefusal(true, fmt.Sprintf("model %q is not available within this API key's account scope", model), model)
	}
	return ids, nil
}

// unscopedScope resolves a bare id for an unrestricted key: the owner in
// ownership precedence, or the verdict for an id nobody visible claims.
func (s *Server) unscopedScope(ctx context.Context, face provider.Face, asked requestModel) ([]string, *routingRefusal) {
	owner, evidence := s.chatOwner(ctx, face, asked.id, nil)
	if owner == "" {
		if refusal := refuseUnclaimed(asked, evidence, s.modelVisibility().bare[asked.id]); refusal != nil {
			return nil, refusal
		}
		// A catalog could not answer: keep the model-blind built-in
		// fallback. Custom accounts are never part of it.
		if face == provider.FaceChatCompletions {
			ids, message := s.builtinOnlyScope(nil)
			return ids, scopeRefusal(false, message, asked.raw)
		}
		scope, message := s.providerScope("codex", nil,
			"no codex account is available for the /v1/responses face; run `hangar login codex` to add one")
		return scope, scopeRefusal(false, message, asked.raw)
	}
	scope, message := s.scopeForProvider(ctx, owner, face, asked.id, nil)
	return scope, scopeRefusal(false, message, asked.raw)
}

// refuseUnclaimed is the verdict for a bare id no visible catalog claims.
// Every claimant hidden is a hidden model; a custom catalog that expired
// while still naming the id cannot clear it; a provider that names the id
// but cannot serve the face explains so; and once every ownership catalog
// has answered and none claims the id, no configured provider serves it.
// A nil return means the evidence is incomplete: some catalog could not
// answer, so the caller keeps the model-blind fallback.
func refuseUnclaimed(asked requestModel, evidence catalogEvidence, bareHidden bool) *routingRefusal {
	switch {
	case bareHidden || evidence.claims:
		return hiddenRefusal(asked.raw)
	case evidence.expired:
		return catalogUnavailableRefusal()
	case evidence.incapable != "":
		return notServed(asked.raw, fmt.Sprintf("provider %q cannot serve this API face", evidence.incapable))
	case evidence.catalogs > 0 && evidence.answered == evidence.catalogs:
		return notServed(asked.raw, "")
	}
	return nil
}

// builtinOnlyScope is the model-blind fallback scope for a chat request no
// catalog claimed: every enabled built-in account, never a custom one. It
// returns an empty result plus no error when no custom providers exist, so
// the historical unscoped behavior is unchanged.
func (s *Server) builtinOnlyScope(keyScope []string) ([]string, string) {
	cfg := s.cfg.Current()
	hasCustom := false
	for _, a := range cfg.EnabledAccounts() {
		if !isBuiltinProvider(a.Provider) {
			hasCustom = true
			break
		}
	}
	if !hasCustom {
		return nil, ""
	}
	var ids []string
	for _, a := range cfg.EnabledAccounts() {
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		if !isBuiltinProvider(a.Provider) || !providerRoutable(cfg, a.Provider) {
			continue
		}
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		return nil, "the requested model is not served by an active provider; add or resume an account in the panel (hangar login --help)"
	}
	return ids, ""
}

// scopeForProvider narrows routing to one owning provider for face. Custom
// providers are proven per account: a catalog cache entry belonging to one
// key scope must never authorize another account.
func (s *Server) scopeForProvider(ctx context.Context, name string, face provider.Face, model string, keyScope []string) ([]string, string) {
	if !s.faceCapable(name, face) {
		return nil, fmt.Sprintf("provider %q cannot serve this API face", name)
	}
	if isBuiltinProvider(name) {
		return s.providerScope(name, keyScope, fmt.Sprintf(
			"no %s account is available for model %q; add one (`hangar login %s`)", name, model, name))
	}
	ids := s.customScopeAccounts(ctx, name, face, model, keyScope)
	if len(ids) == 0 {
		return nil, fmt.Sprintf("no %s account whose own catalog serves model %q", name, model)
	}
	return ids, ""
}

// catalogEvidence is what the ownership catalogs said about one bare id.
type catalogEvidence struct {
	// catalogs counts the ownership catalogs consulted; answered, of those,
	// the ones that gave usable evidence (a live read, or a custom
	// provider's last good read inside its grace).
	catalogs int
	answered int
	// claims: some catalog names the id, hidden rows included.
	claims bool
	// unavailable counts custom accounts whose catalog expired past the
	// grace; expired is set when such a listing still names the id.
	unavailable int
	expired     bool
	// incapable is the first provider that names the id but cannot serve
	// the requested face.
	incapable string
}

// chatOwner returns the provider that serves one bare model id on face —
// the first in ownership precedence whose catalog claims it with a visible
// row — together with what every consulted catalog said about the id.
//
// A built-in provider's claims come from its catalog listing and, for an
// unrestricted request, its in-process ownership hook. A scoped key admits
// only listings: a hook speaks for a provider, not for the key's accounts.
// Only a provider wired to an ownership hook (or a custom provider, which
// is always catalog-proven) counts as an ownership catalog whose "not
// listed" is evidence rather than a gap; the evidence is fresh only while
// that provider's listing is a live read.
func (s *Server) chatOwner(ctx context.Context, face provider.Face, model string, keyScope []string) (string, catalogEvidence) {
	vis := s.modelVisibility()
	listings := s.routingListings(ctx, keyScope)
	var evidence catalogEvidence
	for _, name := range s.completionPreference(face) {
		accounts := s.enabledAccounts(name, keyScope)
		if len(accounts) == 0 {
			continue
		}
		capable := s.faceCapable(name, face)
		if isBuiltinProvider(name) {
			claims := listingClaims(listings[name], model) || (len(keyScope) == 0 && s.hookClaims(ctx, name, model))
			if claims {
				if !capable {
					if evidence.incapable == "" {
						evidence.incapable = name
					}
					continue
				}
				evidence.claims = true
				if !vis.rowHidden(name, model) {
					return name, evidence
				}
			}
			if capable && s.hookWired(name) {
				evidence.catalogs++
				if listingFresh(listings[name]) {
					evidence.answered++
				}
			}
			continue
		}
		if !capable {
			// A custom provider that names the id but cannot serve this
			// face only explains the refusal; it is no evidence here.
			if evidence.incapable == "" && s.customNames(ctx, name, model, accounts) {
				evidence.incapable = name
			}
			continue
		}
		// Each custom account is one catalog: two credentials of a
		// provider can hold disjoint listings, so evidence is always
		// per account.
		for _, a := range accounts {
			evidence.catalogs++
			serves, err := s.customServes(ctx, a, model)
			var expired *custom.StaleCatalogError
			switch {
			case err == nil:
				evidence.answered++
				if serves {
					evidence.claims = true
					if !vis.rowHidden(name, model) {
						return name, evidence
					}
				}
			case errors.As(err, &expired):
				evidence.unavailable++
				evidence.expired = evidence.expired || expired.Serves
			}
		}
	}
	return "", evidence
}

// routingListings returns the listings a routing decision reads, without
// a network round-trip when the cache can answer: a provider's fresh
// listing, else its last-good catalog marked stale. A provider never
// listed is the exception, fetched in line, because nothing else can
// route on its behalf; a stale entry is refreshed in the background so
// the next request, not this one, waits on the upstream.
func (s *Server) routingListings(ctx context.Context, keyScope []string) map[string]providerListing {
	listings := make(map[string]providerListing)
	stale, cold := false, false
	for _, name := range s.providersInScope(keyScope) {
		last := s.modelsCache.lastGood(name)
		switch models, ok := s.modelsCache.get(name, time.Now()); {
		case ok:
			listings[name] = providerListing{provider: name, models: models}
		case len(last) > 0:
			listings[name] = providerListing{provider: name, models: last, stale: true}
			stale = true
		default:
			cold = true
		}
	}
	if cold {
		listings = make(map[string]providerListing, len(listings))
		for _, l := range s.fetchProviderModels(ctx, keyScope) {
			listings[l.provider] = l
		}
	} else if stale {
		s.refreshListings(ctx, keyScope)
	}
	return listings
}

// refreshListings refreshes the cached listings for one key scope in the
// background, one refresh at a time per scope.
func (s *Server) refreshListings(ctx context.Context, keyScope []string) {
	key := strings.Join(keyScope, "\x00")
	if _, busy := s.listingRefresh.LoadOrStore(key, struct{}{}); busy {
		return
	}
	go func() {
		defer s.listingRefresh.Delete(key)
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		s.fetchProviderModels(bg, keyScope)
	}()
}

// providersInScope lists the providers that hold an enabled, registered,
// routable account inside the key's scope.
func (s *Server) providersInScope(keyScope []string) []string {
	cfg := s.cfg.Current()
	seen := make(map[string]bool)
	var names []string
	for _, a := range cfg.EnabledAccounts() {
		if !providerRoutable(cfg, a.Provider) {
			continue
		}
		if _, registered := s.providers[a.Provider]; !registered {
			continue
		}
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		if !seen[a.Provider] {
			seen[a.Provider] = true
			names = append(names, a.Provider)
		}
	}
	return names
}

// customNames reports whether any of a custom provider's accounts serves
// model, or still remembers serving it from a catalog that expired.
func (s *Server) customNames(ctx context.Context, name, model string, accounts []config.Account) bool {
	for _, a := range accounts {
		serves, err := s.customServes(ctx, a, model)
		var expired *custom.StaleCatalogError
		if (err == nil && serves) || (errors.As(err, &expired) && expired.Serves) {
			return true
		}
	}
	return false
}

// enabledAccounts lists a provider's accounts that may serve traffic right
// now: enabled, inside the key's scope, with a routable, registered
// provider.
func (s *Server) enabledAccounts(name string, keyScope []string) []config.Account {
	cfg := s.cfg.Current()
	if !providerRoutable(cfg, name) {
		return nil
	}
	if _, registered := s.providers[name]; !registered {
		return nil
	}
	var accounts []config.Account
	for _, a := range cfg.EnabledAccounts() {
		if a.Provider != name {
			continue
		}
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		accounts = append(accounts, a)
	}
	return accounts
}

// hookWired reports whether an in-process ownership hook backs a built-in
// provider, marking it as an ownership catalog.
func (s *Server) hookWired(name string) bool {
	switch name {
	case "codex":
		return s.codexServes != nil
	case "grok":
		return s.grokServes != nil
	case "zai":
		return s.zaiServes != nil
	case "opencode-go":
		return s.goServes != nil
	}
	return false
}

// hookClaims asks a built-in provider's ownership hook whether it serves
// model. A hook that errors cannot answer and claims nothing; the listing
// carries the provider's freshness.
func (s *Server) hookClaims(ctx context.Context, name, model string) bool {
	switch name {
	case "codex":
		return s.codexServes != nil && s.codexServes(model)
	case "grok":
		if s.grokServes == nil {
			return false
		}
		owned, _ := s.grokServes(ctx, model)
		return owned
	case "zai":
		if s.zaiServes == nil {
			return false
		}
		owned, _ := s.zaiServes(ctx, model)
		return owned
	case "opencode-go":
		if s.goServes == nil {
			return false
		}
		owned, _ := s.goServes(ctx, model)
		return owned
	}
	return false
}

// preferredChatProvider decides which provider a chat/completions model
// scopes to: the first in ownership precedence whose catalog claims it
// with a visible row. Catalog lookups ride the shared listing cache and
// the providers' in-process caches, never a per-request upstream
// round-trip, and a last-good listing keeps claiming through an outage so
// routing stays stable.
func (s *Server) preferredChatProvider(ctx context.Context, model string) string {
	if model == "" {
		return ""
	}
	owner, _ := s.chatOwner(ctx, provider.FaceChatCompletions, model, nil)
	return owner
}

// customScopeAccounts returns the exact accounts of one custom provider that
// may serve face+model: enabled, inside the key scope, registered, and with
// their own catalog proving the model. Two credentials of one provider can
// hold disjoint catalogs, so this is always per account.
func (s *Server) customScopeAccounts(ctx context.Context, name string, face provider.Face, model string, keyScope []string) []string {
	if !s.faceCapable(name, face) {
		return nil
	}
	ids, _ := s.customOwnership(ctx, name, model, keyScope)
	return ids
}

// customOwnership asks every enabled account of one custom provider inside
// the key's scope whether its own catalog serves model.
func (s *Server) customOwnership(ctx context.Context, name, model string, keyScope []string) ([]string, catalogEvidence) {
	var ids []string
	var evidence catalogEvidence
	for _, a := range s.enabledAccounts(name, keyScope) {
		evidence.catalogs++
		serves, err := s.customServes(ctx, a, model)
		var expired *custom.StaleCatalogError
		switch {
		case err == nil:
			evidence.answered++
			if serves {
				evidence.claims = true
				ids = append(ids, a.ID)
			}
		case errors.As(err, &expired):
			evidence.unavailable++
			evidence.expired = evidence.expired || expired.Serves
		}
	}
	return ids, evidence
}

// customServes asks one custom account's provider client whether that
// account's catalog lists model. The client reports a lookup that could
// not answer as an error, distinct from a catalog that does not list the
// model; a *custom.StaleCatalogError means the catalog expired past the
// ownership grace while it still remembers the model.
func (s *Server) customServes(ctx context.Context, a config.Account, model string) (bool, error) {
	prov, ok := s.providers[a.Provider]
	if !ok {
		return false, fmt.Errorf("provider %q is not registered", a.Provider)
	}
	serves, ok := prov.(interface {
		ServesModel(context.Context, provider.Account, string) (bool, error)
	})
	if !ok {
		return false, fmt.Errorf("provider %q cannot prove catalog membership", a.Provider)
	}
	return serves.ServesModel(ctx, provider.Account{
		ID:       a.ID,
		Provider: a.Provider,
		Label:    a.Label,
		AuthFile: s.accountAuthFile(a),
	}, model)
}

// visibleScope excludes accounts whose own provider row is hidden for the
// asked model. Preserve an empty (unrestricted) scope unless filtering is
// necessary: the pool uses nil/empty to mean all accounts, never none.
func (s *Server) visibleScope(asked requestModel, scope []string) ([]string, bool) {
	vis := s.modelVisibility()
	if vis.bare[asked.id] || (asked.provider != "" && vis.qualified[asked.provider+"/"+asked.id]) {
		return nil, true
	}
	var visible []string
	filtered := false
	cfg := s.cfg.Current()
	for _, a := range cfg.EnabledAccounts() {
		if len(scope) > 0 && !slices.Contains(scope, a.ID) {
			continue
		}
		if !providerRoutable(cfg, a.Provider) {
			filtered = true
			continue
		}
		if vis.rowHidden(a.Provider, asked.id) {
			filtered = true
			continue
		}
		visible = append(visible, a.ID)
	}
	if filtered {
		return visible, len(visible) == 0
	}
	return scope, false
}

// faceCapable reports whether a provider client can serve one client face.
// Built-in OpenAI faces translate across dialects; custom clients pass chat
// through and serve Responses by definition: natively (the upstream serves
// it itself) or in the tinygrad chat-passthrough translation. Custom
// Messages is refused locally instead of reaching an executor that would
// reject it.
func (s *Server) faceCapable(id string, face provider.Face) bool {
	if isBuiltinProvider(id) {
		if face == provider.FaceResponses {
			return id != "claude"
		}
		return true
	}
	switch face {
	case provider.FaceMessages:
		return false
	case provider.FaceResponses:
		settings, ok := s.customSettings(id)
		return ok && (settings.ResponsesCompat == config.ResponsesCompatChatPassthru || settings.ResponsesCompat == config.ResponsesCompatNative)
	}
	return true
}

// customSettings returns the configured definition for a custom provider.
func (s *Server) customSettings(id string) (config.CustomProvider, bool) {
	if prov, ok := s.providers[id]; ok {
		if withSettings, ok := prov.(interface {
			Settings() config.CustomProvider
		}); ok {
			return withSettings.Settings(), true
		}
	}
	settings, ok := s.cfg.Current().EffectiveCustomProvider(id)
	return settings, ok
}

// customProviderOrder lists configured custom providers in stable id order.
func (s *Server) customProviderOrder() []string {
	custom := s.cfg.Current().EffectiveCustomProviders()
	ids := make([]string, 0, len(custom))
	for id := range custom {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// providerRoutable reports whether provider id may serve traffic under cfg.
//
// Boot registration (serve.go) builds only providers that pass the opt-in
// eligibility matrix, so a registered provider is the normal activation
// decision. This runtime gate covers the one case boot cannot: an operator
// flipping a live config to enabled: false. That explicit false blocks
// immediately. A nil flag (an old config, or a test that registers clients
// directly) leaves the registered runtime in charge, and a configured custom
// provider is routable once registered.
func providerRoutable(cfg *config.Config, id string) bool {
	if cfg == nil {
		return false
	}
	if cfg.ProviderEnabled(id) {
		return true
	}
	switch id {
	case "claude":
		return cfg.Providers.Claude.Enabled == nil
	case "codex":
		return cfg.Providers.Codex.Enabled == nil
	case "grok":
		return cfg.Providers.Grok.Enabled == nil
	case "opencode-go":
		return cfg.Providers.OpencodeGo.Enabled == nil
	case "zai":
		return cfg.Providers.Zai.Enabled == nil
	}
	return false
}

// providerScope narrows routing to one provider's enabled accounts,
// intersected with the consumer key's account scope. The returned error
// string explains an empty result (same shape as messagesScope).
func (s *Server) providerScope(name string, keyScope []string, noAccountMsg string) ([]string, string) {
	cfg := s.cfg.Current()
	if !providerRoutable(cfg, name) {
		return nil, noAccountMsg
	}
	var ids []string
	for _, a := range cfg.EnabledAccounts() {
		if a.Provider == name {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return nil, noAccountMsg
	}
	if len(keyScope) == 0 {
		return ids, ""
	}
	both := intersectIDs(keyScope, ids)
	if len(both) == 0 {
		return nil, fmt.Sprintf("no %s account is inside this API key's account scope", name)
	}
	return both, ""
}

// accountAuthFile resolves a configured account's auth file against the data
// dir the way the pool does (as written, then under dataDir, then by base
// name). It is only used for ownership probes outside the pool.
func (s *Server) accountAuthFile(a config.Account) string {
	if filepath.IsAbs(a.AuthFile) {
		return a.AuthFile
	}
	dataDir := s.cfg.Current().DataDir
	if _, err := os.Stat(a.AuthFile); err == nil {
		return a.AuthFile
	}
	for _, c := range []string{
		filepath.Join(dataDir, a.AuthFile),
		filepath.Join(dataDir, filepath.Base(a.AuthFile)),
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return a.AuthFile
}

// isBuiltinProvider reports whether id is one of the release's first-class
// subscription providers (as opposed to a config-owned custom provider).
func isBuiltinProvider(id string) bool {
	switch id {
	case "claude", "codex", "grok", "opencode-go", "zai":
		return true
	}
	return false
}

// ensureNonEmpty rejects 200 replies whose body carries zero bytes (an
// upstream failure mode) so the pool can fail over per request. The peeked
// body stays intact for the caller.
func ensureNonEmpty(resp *provider.Response) (*provider.Response, error) {
	br := bufio.NewReaderSize(resp.Body, 8<<10)
	if _, err := br.Peek(1); err != nil {
		resp.Body.Close()
		if errors.Is(err, io.EOF) {
			return nil, provider.ErrEmptyStream
		}
		var status *provider.StatusError
		if errors.As(err, &status) {
			if status.Headers == nil {
				copy := *status
				copy.Headers = resp.Header.Clone()
				return nil, errors.Join(&copy, err)
			}
			return nil, err
		}
		return nil, &provider.TransientError{Err: fmt.Errorf("await first stream byte: %w", err)}
	}
	return &provider.Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body: struct {
			io.Reader
			io.Closer
		}{br, resp.Body},
		RateLimits: resp.RateLimits,
		Header:     resp.Header,
		Native:     resp.Native,
		Stream:     resp.Stream,
	}, nil
}

// copyStats captures what the usage event needs from the streamed reply.
type copyStats struct {
	status    int
	ttftMS    int64
	tokens    usage.Tokens
	usageSeen bool // a usage object with numeric counts was observed
	finish    string
	bytesOut  int64
	err       error
	cancelled bool // the client went away mid-stream: a cancel, not a failure

	// A 4xx body the provider answered itself (capped at 64 KB): read for
	// the context window it may name. See context_window.go.
	upstreamError []byte

	// Tracking depth: streaming quality summary, tool-call counts and the
	// raw stream curve persisted to stream_samples.
	quality   usage.StreamResult
	toolCalls int
	tools     []usage.ToolUse
	samples   []usage.StreamSample
}

// isClientCancel reports whether a relay error is really the caller hanging
// up: either the request context is already done, or the transport reported
// context.Canceled. It must be checked before mapping an error to an
// upstream status.
func isClientCancel(r *http.Request, err error) bool {
	if r != nil && r.Context().Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// copyResponse streams provider bytes to the client, flushing SSE chunks as
// they arrive, and sniffs token usage out of the passing payload.
func (s *Server) copyResponse(w http.ResponseWriter, r *http.Request, resp *provider.Response) (stats copyStats) {
	stats = copyStats{status: resp.StatusCode}
	header := w.Header()
	copyUpstreamHeaders(header, resp.Header, requestIDFromContext(r.Context()))
	if resp.ContentType != "" {
		header.Set("Content-Type", resp.ContentType)
	} else {
		header["Content-Type"] = nil
	}
	// Success replies carry the usage-window header set too: the codex
	// driver caches its rate-limit windows (percent + reset time) from
	// these headers on every 200 head and reads that cache when a 429
	// later hits, to schedule the auto-resume after reset.
	if !resp.Stream && !strings.Contains(resp.ContentType, "text/event-stream") {
		// Complete JSON document: read once, sniff usage, write once.
		started := time.Now()
		body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
		resp.Body.Close()
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && len(body) <= 64<<10 {
			stats.upstreamError = body
		}
		if len(body) > 64<<20 {
			err = fmt.Errorf("upstream response exceeds 64 MB limit")
		}
		if err != nil {
			stats.status, stats.err = http.StatusBadGateway, err
			if isClientCancel(r, err) {
				// The caller hung up while the upstream document was in
				// flight: a cancel, not an upstream failure.
				stats.status, stats.err, stats.cancelled = statusClientClosed, nil, true
				return stats
			}
			s.writeUpstreamError(w, r, fmt.Errorf("read upstream response: %w", err))
			return stats
		}
		w.WriteHeader(resp.StatusCode)
		if err == nil {
			if tokens, ok := usage.ParseUsage(body); ok {
				stats.tokens = tokens
				stats.usageSeen = true
			}
			stats.finish = usage.ParseFinish(body)
			stats.toolCalls, stats.tools = usage.ParseToolUses(body)
			if len(body) > 0 {
				_, _ = w.Write(body)
				stats.ttftMS = time.Since(started).Milliseconds()
				stats.bytesOut = int64(len(body))
			}
		}
		return stats
	}
	w.WriteHeader(resp.StatusCode)

	sniffer := &sseSniffer{inner: resp.Body, start: time.Now()}
	defer resp.Body.Close()
	// Publish whatever the sniffer observed, however the stream ended: a
	// cancel mid-stream still has a partial quality curve and tool count.
	defer func() {
		stats.toolCalls, stats.tools = sniffer.tools.Result()
		stats.quality = sniffer.quality.Result()
		stats.samples = sniffer.quality.Samples()
	}()
	flusher, _ := w.(http.Flusher)
	started := time.Now()
	buf := make([]byte, 32<<10)
	for {
		n, err := sniffer.Read(buf)
		if n > 0 {
			stats.bytesOut += int64(n)
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && len(stats.upstreamError) < 64<<10 {
				stats.upstreamError = append(stats.upstreamError, buf[:n]...)
			}
			if stats.ttftMS == 0 {
				stats.ttftMS = time.Since(started).Milliseconds()
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				// The client is gone; usage so far still counts, as a cancel.
				stats.status, stats.err, stats.cancelled = statusClientClosed, nil, true
				stats.tokens = sniffer.tokens
				stats.usageSeen = sniffer.usageSeen
				stats.finish = sniffer.finish
				return stats
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				if isClientCancel(r, err) {
					// r.Context() is canceled when the caller disconnects:
					// the upstream read fails with context.Canceled before
					// anything else. Record a cancel (499), not a 502 stream
					// error, and never invent an SSE error for a dead client.
					stats.status, stats.err, stats.cancelled = statusClientClosed, nil, true
					break
				}
				stats.status, stats.err = errorStatus(err), err
				if resp.Native {
					break
				} // no invented SSE events on an opaque native stream
				// The HTTP head is committed; terminate in the client's SSE
				// dialect instead of silently claiming a successful stream.
				typ := "upstream_error"
				if r.URL.Path == "/v1/messages" {
					typ = "api_error"
				}
				payload, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": typ, "code": "upstream_error", "message": "The upstream stream ended early. Retry the request."}})
				var status *provider.StatusError
				if errors.As(err, &status) && json.Valid([]byte(status.Body)) {
					payload = []byte(status.Body)
				}
				_, _ = fmt.Fprintf(w, "\n\nevent: error\ndata: %s\n\n", payload)
				if flusher != nil {
					flusher.Flush()
				}
			}
			break
		}
	}
	stats.tokens = sniffer.tokens
	stats.usageSeen = sniffer.usageSeen
	stats.finish = sniffer.finish
	return stats
}

// sseSniffer is an io.Reader that watches SSE data lines pass through and
// keeps the last usage object seen (the terminal event carries totals). It
// also feeds the streaming-quality sampler and the tool-call counter; neither
// retains prompt text or tool arguments.
type sseSniffer struct {
	inner     io.Reader
	line      []byte
	tokens    usage.Tokens
	usageSeen bool
	finish    string
	start     time.Time
	chars     int64
	quality   usage.StreamQuality
	tools     usage.ToolCounter
}

func (s *sseSniffer) Read(p []byte) (int, error) {
	n, err := s.inner.Read(p)
	if n > 0 {
		s.consume(p[:n])
	}
	return n, err
}

// maxSniffLine bounds the per-line accumulator; legitimate SSE data lines
// are far smaller.
const maxSniffLine = 64 << 10

// maxProxyBody caps how large an inbound completion request may be. Large
// attachments (base64 images/archives inside JSON) are normal traffic here,
// so the ceiling is generous; going over returns a clear 413 instead of a
// truncated-JSON parse error.
const maxProxyBody = 128 << 20

func (s *sseSniffer) consume(chunk []byte) {
	for _, b := range chunk {
		if b == '\n' {
			s.process(s.line)
			s.line = s.line[:0]
			continue
		}
		if len(s.line) < maxSniffLine {
			s.line = append(s.line, b)
		}
	}
}

func (s *sseSniffer) process(line []byte) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(line[5:])
	if tokens, ok := usage.ParseUsage(payload); ok {
		s.usageSeen = true
		// Native message streams split input and output totals across
		// message_start/message_delta rather than repeating both fields.
		s.tokens.Input = max(s.tokens.Input, tokens.Input)
		s.tokens.Output = max(s.tokens.Output, tokens.Output)
		s.tokens.Cached = max(s.tokens.Cached, tokens.Cached)
		s.tokens.Reasoning = max(s.tokens.Reasoning, tokens.Reasoning)
		s.tokens.CacheWrite = max(s.tokens.CacheWrite, tokens.CacheWrite)
	}
	if bytes.Contains(payload, []byte("finish_reason")) ||
		bytes.Contains(payload, []byte("stop_reason")) ||
		bytes.Contains(payload, []byte(`"status"`)) {
		if f := usage.ParseFinish(payload); f != "" {
			s.finish = f
		}
	}
	// Progress tracking only needs lines that can carry a delta or a tool
	// call; skipping the rest keeps the hot path cheap.
	if bytes.Contains(payload, []byte(`"delta"`)) ||
		bytes.Contains(payload, []byte(`"content_block_start"`)) ||
		bytes.Contains(payload, []byte(`"output_item.added"`)) {
		delta := usage.ParseStreamDelta(payload)
		s.tools.Observe(delta.Tools)
		if delta.Chars > 0 {
			s.chars += int64(delta.Chars)
			if s.start.IsZero() {
				s.start = time.Now()
			}
			s.quality.Observe(time.Since(s.start), usage.ApproximateOutputTokens(int(min(s.chars, 1<<30))))
		}
	}
}

// probeRequest is the one decoded view of a proxy request body. Every probe
// the relay needs (model, stream, session key, reasoning effort) reads from
// this single decode: the body can be up to maxProxyBody (128 MB), and four
// independent full-document scans per request were measured as several
// milliseconds of avoidable CPU each at that size.
type probeRequest struct {
	Model           string `json:"model"`
	Stream          bool   `json:"stream"`
	PromptCacheKey  string `json:"prompt_cache_key"`
	SessionID       string `json:"session_id"`
	ReasoningEffort string `json:"reasoning_effort"`
	Reasoning       *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	Metadata *struct {
		UserID string `json:"user_id"`
	} `json:"metadata"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Input json.RawMessage `json:"input"`
}

// probeBody decodes body once into probeRequest. A body whose types are not
// what the strict struct expects (e.g. "stream":"true" from a sloppy client)
// falls back to a tolerant field-by-field read instead of yielding a blank
// probe — the old silent-unmarshal-error path routed mistyped requests with
// model="" across the whole pool.
func probeBody(body []byte) probeRequest {
	var p probeRequest
	if err := json.Unmarshal(body, &p); err == nil {
		return p
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return probeRequest{}
	}
	_ = json.Unmarshal(raw["model"], &p.Model)
	p.Stream = probeBool(raw["stream"])
	_ = json.Unmarshal(raw["prompt_cache_key"], &p.PromptCacheKey)
	_ = json.Unmarshal(raw["session_id"], &p.SessionID)
	_ = json.Unmarshal(raw["reasoning_effort"], &p.ReasoningEffort)
	if v, ok := raw["reasoning"]; ok {
		var reasoning struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(v, &reasoning) == nil {
			p.Reasoning = &reasoning
		}
	}
	p.Input = raw["input"]
	if v, ok := raw["messages"]; ok && json.Valid(v) {
		_ = json.Unmarshal(v, &p.Messages)
	}
	return p
}

// probeBool accepts the JSON boolean and its string spellings.
func probeBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.EqualFold(strings.TrimSpace(s), "true")
	}
	return false
}

// requestEffort is the requested reasoning effort: snake_case
// reasoning_effort (chat faces / zen) or reasoning.effort (responses
// dialect), normalized so "HIGH", " high" and "high" are one group and a
// hostile 128 MB string becomes one short column value.
func (p probeRequest) requestEffort() string {
	effort := p.ReasoningEffort
	if effort == "" && p.Reasoning != nil {
		effort = p.Reasoning.Effort
	}
	return normalizeEffort(effort)
}

// maxEffortLen bounds the stored reasoning effort.
const maxEffortLen = 16

// normalizeEffort lowercases, trims and truncates a client-supplied effort.
func normalizeEffort(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if len(effort) > maxEffortLen {
		effort = effort[:maxEffortLen]
	}
	return effort
}

// sessionKey resolves the affinity key from the already-decoded probe:
// explicit session headers first, then body fields (prompt_cache_key,
// session_id, metadata.user_id), then a derived identity (model + first
// user message) so cacheless clients still pin to one account.
func (p probeRequest) sessionKey(r *http.Request) string {
	for _, h := range []string{"X-Session-Id", "Session-Id", "X-Hangar-Session", "Conversation-Id"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	if p.PromptCacheKey != "" {
		return p.PromptCacheKey
	}
	if p.SessionID != "" {
		return p.SessionID
	}
	if p.Metadata != nil && p.Metadata.UserID != "" {
		return p.Metadata.UserID
	}
	text := ""
	for _, m := range p.Messages {
		if m.Role != "user" {
			continue
		}
		text = firstText(m.Content)
		break
	}
	if text == "" && len(p.Input) > 0 {
		text = firstText(p.Input)
	}
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(p.Model + "\x00" + text))
	return "derived:" + hex.EncodeToString(sum[:8])
}

// sessionKeyFor is the single-shot form, kept for callers holding raw bytes.
func sessionKeyFor(r *http.Request, body []byte) string {
	return probeBody(body).sessionKey(r)
}

// firstText pulls readable text out of a content field that may be a plain
// string or an array of typed parts.
func firstText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		for _, p := range parts {
			if p.Text != "" {
				return p.Text
			}
		}
	}
	return ""
}

// probeModelStream pulls model + stream from a raw body (kept for tests);
// the relay path shares one probeRequest decode instead.
func probeModelStream(body []byte) (model string, stream bool) {
	p := probeBody(body)
	return p.Model, p.Stream
}

// errorStatus maps upstream failures to client statuses for events. A
// client-canceled request is reported as the conventional 499 rather than a
// 502: the upstream did not fail, the caller walked away. A pool cooling
// refusal never reached an upstream: quota maps to 429, auth to 503.
func errorStatus(err error) int {
	var se *provider.StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	var ce *pool.CoolingError
	if errors.As(err, &ce) {
		if ce.Quota {
			return http.StatusTooManyRequests
		}
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, context.Canceled) {
		return statusClientClosed
	}
	return http.StatusBadGateway
}

// statusClientClosed is the non-standard nginx convention for "client closed
// request"; it keeps cancels out of the error band.
const statusClientClosed = 499

// forwardRateLimitHeaders copies the usage-window header set the upstream
// sent onto the client-facing head. Clients like the codex driver parse
// these headers (x-codex-*, x-ratelimit-*, retry-after) for the window
// state and reset time that power auto-resume-after-limit behaviour, on
// success replies and errors alike.
func forwardRateLimitHeaders(dst, src http.Header) { provider.CopyHeaders(dst, src) }

// writeUpstreamError shapes provider failures as OpenAI-style errors.
// Rate-limit failures (429 etc.) are relayed verbatim: clients like the codex
// driver parse the upstream body and headers for the usage-window reset time,
// which powers their auto-resume-after-reset behaviour.
func (s *Server) writeUpstreamError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, pool.ErrNoAccounts) {
		writeError(w, http.StatusServiceUnavailable, noAccountsMessage, "server_error")
		return
	}
	if status, retry, ok := coolingResponse(err); ok {
		var cause *pool.CoolingError
		errors.As(err, &cause)
		writeCoolingRefusal(w, cause, status, retry)
		return
	}
	var se *provider.StatusError
	if errors.As(err, &se) {
		copyUpstreamHeaders(w.Header(), se.Headers, requestIDFromContext(r.Context()))
		if se.Headers.Get("Content-Type") == "" {
			w.Header()["Content-Type"] = nil
		}
		w.WriteHeader(se.Code)
		_, _ = io.WriteString(w, se.Body)
		return
	}
	writeError(w, http.StatusBadGateway, err.Error(), "upstream_error")
}

// noAccountsMessage points a caller at the fix without naming internals.
const noAccountsMessage = "no eligible accounts are available; add or resume an account in the panel, or run `hangar login --help`"

// coolingResponse maps a typed pool cooling refusal to its HTTP status and
// positive whole-second Retry-After. The pool refused before execution, so
// this is not an upstream error: quota is 429, auth-only is 503.
//
// Only the quota refusal advertises Retry-After: its end is a window opening
// the client can wait for. An auth bench is not one - nothing resets when it
// ends, the pool re-tests the account on the next request - and a client that
// honours Retry-After on a 5xx waits it out in silence: codex's HTTP layer
// sleeps the advised seconds in full (hours, at the top of the auth ladder)
// before any event reaches the app, so the turn reads as running with no
// output. Without the header a client falls back to its own bounded backoff
// and surfaces the refusal at once.
func coolingResponse(err error) (status int, retryAfter int, ok bool) {
	var ce *pool.CoolingError
	if !errors.As(err, &ce) {
		return 0, 0, false
	}
	if ce.Quota {
		status = http.StatusTooManyRequests
	} else {
		return http.StatusServiceUnavailable, 0, true
	}
	if wait := time.Until(ce.RetryAt); wait > 0 {
		retryAfter = int((wait + time.Second - 1) / time.Second)
		if retryAfter < 1 {
			retryAfter = 1
		}
	}
	return status, retryAfter, true
}

// writeCoolingRefusal answers a pool cooling refusal. A quota refusal speaks
// the usage-limit dialect clients already parse: the x-codex window headers
// and a body of type usage_limit_reached with resets_at and
// reset_after_seconds. Answering with a plain server_error makes the codex
// driver treat the reply as an ordinary 429, retry until its own limit, and
// then resume on a stale window of the account that happened to fail, which
// is how a thread idled hours past the moment the pool could serve again.
// The instant is the pool's earliest reset, the same one quotaResetError
// advertised on an upstream 429. An auth bench keeps the plain server_error
// with no Retry-After: no quota window opens there, and a client that honours
// the header would sleep the bench in silence (see coolingResponse).
func writeCoolingRefusal(w http.ResponseWriter, cause *pool.CoolingError, status, retry int) {
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
	}
	msg := coolingMessage(status, retry)
	if cause == nil || !cause.Quota || cause.RetryAt.IsZero() {
		writeError(w, status, msg, "server_error")
		return
	}
	at := cause.RetryAt.Unix()
	h := w.Header()
	h.Set("X-Codex-Primary-Used-Percent", "100")
	h.Set("X-Codex-Primary-Reset-At", strconv.FormatInt(at, 10))
	if retry > 0 {
		h.Set("X-Codex-Primary-Reset-After-Seconds", strconv.Itoa(retry))
	}
	out := map[string]any{"message": msg, "type": "usage_limit_reached", "resets_at": at}
	if retry > 0 {
		out["reset_after_seconds"] = retry
	}
	writeJSON(w, status, map[string]any{"error": out})
}

// coolingMessage is the bounded caller-facing text for a cooling refusal.
func coolingMessage(status, retryAfter int) string {
	if status == http.StatusTooManyRequests {
		if retryAfter > 0 {
			return fmt.Sprintf("all eligible accounts are rate limited; retry in %ds, or check Accounts in the panel (hangar login --help)", retryAfter)
		}
		return "all eligible accounts are rate limited; check Accounts in the panel (hangar login --help)"
	}
	return "all eligible accounts are cooling down; add or resume an account in the panel, or run `hangar login --help`"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// Every JSON reply here is live, per-session state (admin reads, session
	// probes, usage slices). Caching one behind a proxy would serve another
	// operator's data; browsers must not keep these either.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg, typ string) {
	writeJSON(w, code, map[string]any{
		"error": map[string]any{"message": msg, "type": typ},
	})
}

// writeErrorCode is writeError with a machine-readable code on the error
// document (the slot OpenAI uses for model_not_found and its kin).
func writeErrorCode(w http.ResponseWriter, status int, msg, typ, code string) {
	if code == "" {
		writeError(w, status, msg, typ)
		return
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": msg, "type": typ, "code": code},
	})
}

// rewriteModelField replaces the value of the top-level "model" member of
// a JSON object body with id and leaves every other byte as the client
// wrote it: member order, spacing, escapes and every other field survive
// unchanged. Only the model value's own bytes differ. The body is valid
// JSON with a string model by the time a caller has a model to rewrite.
func rewriteModelField(body []byte, id string) ([]byte, error) {
	quoted, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	pos := skipJSONSpace(body, 0)
	if pos >= len(body) || body[pos] != '{' {
		return nil, fmt.Errorf("request body is not a JSON object")
	}
	pos++
	var out []byte
	copied := 0
	for {
		pos = skipJSONSpace(body, pos)
		if pos >= len(body) {
			return nil, fmt.Errorf("unterminated request body")
		}
		if body[pos] == '}' {
			break
		}
		if body[pos] == ',' {
			pos++
			continue
		}
		keyStart := pos
		keyEnd, err := skipJSONString(body, pos)
		if err != nil {
			return nil, err
		}
		pos = skipJSONSpace(body, keyEnd)
		if pos >= len(body) || body[pos] != ':' {
			return nil, fmt.Errorf("malformed request body at byte %d", pos)
		}
		pos = skipJSONSpace(body, pos+1)
		valueStart := pos
		valueEnd, err := skipJSONValue(body, pos)
		if err != nil {
			return nil, err
		}
		if isJSONKey(body[keyStart:keyEnd], "model") && body[valueStart] == '"' {
			out = append(out, body[copied:valueStart]...)
			out = append(out, quoted...)
			copied = valueEnd
		}
		pos = valueEnd
	}
	return append(out, body[copied:]...), nil
}

func skipJSONSpace(body []byte, pos int) int {
	for pos < len(body) {
		switch body[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			return pos
		}
	}
	return pos
}

// isJSONKey reports whether a raw JSON string token decodes to key; the
// plain spelling is compared first because that is the only one clients send.
func isJSONKey(token []byte, key string) bool {
	if len(token) >= 2 && string(token) == `"`+key+`"` {
		return true
	}
	var decoded string
	return json.Unmarshal(token, &decoded) == nil && decoded == key
}

// jsonDelimiters are the bytes that end a JSON scalar or open and separate
// its containers; skipJSONValue reads by them.
const jsonDelimiters = "\"{}[],: \t\r\n"

// skipJSONString returns the offset just past the string token at pos.
func skipJSONString(body []byte, pos int) (int, error) {
	if pos >= len(body) || body[pos] != '"' {
		return 0, fmt.Errorf("expected a JSON string at byte %d", pos)
	}
	for pos++; pos < len(body); pos++ {
		switch body[pos] {
		case '\\':
			pos++
		case '"':
			return pos + 1, nil
		}
	}
	return 0, fmt.Errorf("unterminated JSON string")
}

// skipJSONValue returns the offset just past the JSON value at pos without
// decoding it: strings, numbers, literals and nested containers.
func skipJSONValue(body []byte, pos int) (int, error) {
	pos = skipJSONSpace(body, pos)
	if pos >= len(body) {
		return 0, fmt.Errorf("missing JSON value")
	}
	depth := 0
	for pos < len(body) {
		if depth > 0 {
			// Whitespace between tokens inside a container is not a value.
			pos = skipJSONSpace(body, pos)
			if pos >= len(body) {
				break
			}
		}
		switch c := body[pos]; c {
		case '"':
			end, err := skipJSONString(body, pos)
			if err != nil {
				return 0, err
			}
			pos = end
			if depth == 0 {
				return pos, nil
			}
		case '{', '[':
			depth++
			pos++
		case '}', ']':
			if depth == 0 {
				return 0, fmt.Errorf("unbalanced JSON container")
			}
			depth--
			pos++
			if depth == 0 {
				return pos, nil
			}
		case ',', ':':
			if depth == 0 {
				return pos, nil // a scalar ended without a delimiter of its own
			}
			pos++
		default:
			start := pos
			for pos < len(body) && strings.IndexByte(jsonDelimiters, body[pos]) < 0 {
				pos++
			}
			if pos == start {
				return 0, fmt.Errorf("malformed JSON value at byte %d", pos)
			}
			if depth == 0 {
				return pos, nil
			}
		}
	}
	if depth != 0 {
		return 0, fmt.Errorf("unterminated JSON container")
	}
	return pos, nil
}
