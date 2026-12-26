// Package pool owns the account registry: which accounts exist, which are
// healthy, and which one serves the next request. It sees accounts, not
// protocols — routing picks an account, the provider executes.
//
// Failover rules (PLAN): transient errors (408/5xx/empty stream) fail over
// to the next account for that request only and the session binding
// survives; quota/auth errors (429/401/402/invalid_grant) rebind the session
// and put the account in cooldown for the configured window.
package pool

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// ErrNoAccounts means no enabled account can serve the request.
var ErrNoAccounts = errors.New("pool: no enabled accounts available")

// CoolingError reports that every eligible account is sitting out a
// cooldown, so the request was refused before any execution. RetryAt is the
// earliest moment the pool can serve again: the soonest quota reset when an
// account sits out a rate-limit window, else the soonest bench; Quota is true
// when at least one of them is cooling on a rate-limit class rather than an
// auth failure (the HTTP faces answer 429 for quota, 503 for auth-only).
type CoolingError struct {
	RetryAt time.Time
	Quota   bool
}

// Error is a bounded, fixed message: no upstream body and no account text.
func (e *CoolingError) Error() string {
	if e.Quota {
		return "pool: all eligible accounts are rate limited until " + e.RetryAt.UTC().Format(time.RFC3339)
	}
	return "pool: all eligible accounts are cooling until " + e.RetryAt.UTC().Format(time.RFC3339)
}

// requestIDKey carries the server-minted request id into pool-owned logs.
type requestIDKey struct{}

// WithRequestID returns a context carrying the request id the HTTP
// middleware minted. Pool pick, attempt and cooldown events read it; the
// id itself never comes from caller-supplied headers.
func WithRequestID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFromContext returns the id WithRequestID stored, or "".
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// Pick is the result of routing one request.
type Pick struct {
	Provider provider.Provider
	Account  provider.Account
}

// Pool routes requests to provider accounts per the routing config.
type Pool struct {
	mgr       *config.Manager
	providers map[string]provider.Provider
	logger    *slog.Logger

	regMu sync.Mutex
	reg   *registry // built per config snapshot, reused across requests

	mu       sync.Mutex
	rr       uint64
	cooldown map[string]bench
	affinity map[string]affinityBinding
	seq      uint64    // bench generation, so a hold clears only its own bench
	lastCool time.Time // last all_candidates_cooling warning (once per minute)
	// lastCoolCatalog gates the catalog-read form of that line on its own,
	// so background reads never silence an inference refusal.
	lastCoolCatalog time.Time

	// modelSkips are the live per-(account, model) denials (see
	// modelDeniedSkip); snapshot is the config they belong to. authStrikes
	// count each account's consecutive auth benches for the escalation
	// ladder and outlive the benches themselves.
	modelSkips  map[modelSkipKey]time.Time
	snapshot    *config.Config
	authStrikes map[string]authStrike

	// clock, sleep and jitter are swapped by tests; production uses the
	// real ones.
	clock  func() time.Time
	sleep  func(context.Context, time.Duration) bool
	jitter func() time.Duration
}

// bench is one account sitting out after a quota/auth error.
type bench struct {
	until    time.Time
	class    provider.ErrorClass
	reason   string
	since    time.Time   // when this bench was first entered
	token    uint64      // 0 for real benches, hold token for coordination benches
	authFile string      // resolved auth file path when class == ClassAuth
	authInfo os.FileInfo // file stat captured when an auth bench started
}

// modelSkipKey names one account's refusal of one model.
type modelSkipKey struct {
	accountID string
	model     string
}

// authStrike is one account's run of consecutive auth benches. The file
// identity is the one its auth file had when the run began: a changed
// file starts the run over.
type authStrike struct {
	count    int
	authFile string
	authInfo os.FileInfo
}

type affinityBinding struct {
	accountID string
	expires   time.Time
}

// Documented routing defaults, read from config.Default so the pool and
// the config validation cannot disagree. A zero in the yaml means "use the
// default" (F-14); the pool mirrors that instead of inventing 1m/1 try.
var (
	defaultMaxAttempts = config.Default().Routing.Failover.MaxAttempts
	defaultCooldown    = config.Default().Routing.Failover.Cooldown.D()
	defaultHoldWait    = 30 * time.Second
	maxHoldWait        = 10 * time.Minute
	holdBackoff        = 500 * time.Millisecond
	// holdJitterMax spreads the wake-ups held on one reset so a room of
	// waiters does not land on the account in the same millisecond and
	// trip its request cap again.
	holdJitterMax = 2 * time.Second
	// modelDeniedSkip is how long an account that refused one model is
	// passed over for that model: long enough to spare the siblings a
	// wasted call on a burst, short enough that a topped-up balance or a
	// rotated catalog is picked up at once.
	modelDeniedSkip = time.Minute
	// authEscalation lengthens the bench of an account whose credentials
	// keep failing: the second consecutive auth bench, the third, and
	// every one after. The first bench is the configured cooldown, and a
	// longer configured cooldown is never shortened to a rung.
	authEscalation = []time.Duration{20 * time.Minute, time.Hour, 6 * time.Hour}
)

// New builds a pool over the config manager's current snapshot. The pool
// follows config hot reloads on every pick.
func New(mgr *config.Manager, providers map[string]provider.Provider, logger *slog.Logger) *Pool {
	if logger == nil {
		logger = slog.Default()
	}
	return &Pool{
		mgr:         mgr,
		providers:   providers,
		logger:      logger,
		cooldown:    make(map[string]bench),
		affinity:    make(map[string]affinityBinding),
		modelSkips:  make(map[modelSkipKey]time.Time),
		authStrikes: make(map[string]authStrike),
		jitter:      func() time.Duration { return rand.N(holdJitterMax) },
	}
}

// ---- registry: config accounts resolved to loadable provider credentials ----

type registryEntry struct {
	account provider.Account // AuthFile resolved to a loadable path
	problem string           // "" or why the account cannot serve
	enabled bool             // false = paused by admin
	order   string           // fill-first sort key (label / filename)
}

type registry struct {
	cfg            *config.Config
	entries        []registryEntry
	hasMissingAuth bool
}

// InvalidateRegistry drops the cached account registry so the next pick or
// status read re-stats auth files on disk (e.g. after re-authentication).
func (p *Pool) InvalidateRegistry() {
	p.regMu.Lock()
	p.reg = nil
	p.regMu.Unlock()
}

// registry loads the accounts of one config snapshot, resolving each
// auth file against the data dir and recording problems. Result is cached
// per snapshot (pointer compare) so per-request routing does not stat unless
// an account had a missing auth file that may have been restored on disk.
func (p *Pool) registry(cfg *config.Config) *registry {
	// The whole resolve-and-store runs under regMu: a check-then-build-then-
	// store outside the lock let two requests race (both built, last store
	// won) and made the cached pointer's ownership ambiguous. Building is
	// cheap and once per snapshot, so serializing it is the simple fix.
	p.regMu.Lock()
	defer p.regMu.Unlock()
	if p.reg != nil && p.reg.cfg == cfg && !p.reg.hasMissingAuth {
		return p.reg
	}

	entries := make([]registryEntry, 0, len(cfg.Accounts))
	hasMissingAuth := false
	for _, a := range cfg.Accounts {
		e := registryEntry{
			enabled: a.IsEnabled(),
			account: provider.Account{
				ID:       a.ID,
				Provider: a.Provider,
				Label:    a.Label,
				AuthFile: a.AuthFile,
			},
		}
		if _, ok := p.providers[a.Provider]; !ok {
			e.problem = fmt.Sprintf("provider %q not registered", a.Provider)
		} else {
			resolved := resolveAuthFile(cfg.DataDir, a.AuthFile)
			e.account.AuthFile = resolved
			if _, err := os.Stat(resolved); err != nil {
				e.problem = fmt.Sprintf("auth file missing: %s", resolved)
				hasMissingAuth = true
			}
		}
		e.order = accountOrder(e.account)
		entries = append(entries, e)
	}
	// Deterministic fill-first order independent of yaml ordering: the
	// panel's drag order first (routing.account_order, as written), then
	// label, else the auth file name, with the id as tie-breaker.
	ranked := map[string]int{}
	for i, id := range cfg.Routing.AccountOrder {
		if _, seen := ranked[id]; !seen {
			ranked[id] = i
		}
	}
	slices.SortStableFunc(entries, func(a, b registryEntry) int {
		ra, oka := ranked[a.account.ID]
		rb, okb := ranked[b.account.ID]
		if oka && okb && ra != rb {
			return ra - rb
		}
		if oka != okb {
			// a listed account leads an unlisted one, whatever their names
			if oka {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.order, b.order); c != 0 {
			return c
		}
		return strings.Compare(a.account.ID, b.account.ID)
	})

	reg := &registry{cfg: cfg, entries: entries, hasMissingAuth: hasMissingAuth}
	p.reg = reg
	return reg
}

// resolveAuthFile finds the credentials file for relative auth_file values:
// as written (cwd-relative), under the data dir, or by basename under the
// data dir — so a config written by `hangar login` in one directory still
// loads when serve runs from another.
func resolveAuthFile(dataDir, authFile string) string {
	if filepath.IsAbs(authFile) {
		return authFile
	}
	if _, err := os.Stat(authFile); err == nil {
		return authFile
	}
	candidates := []string{
		filepath.Join(dataDir, authFile),
		filepath.Join(dataDir, filepath.Base(authFile)),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return authFile
}

func accountOrder(a provider.Account) string {
	if a.Label != "" {
		return strings.ToLower(a.Label)
	}
	return strings.ToLower(filepath.Base(a.AuthFile))
}

// ---- routing ----

// Pick selects the account for one request and (when session affinity is
// on) pins the session to it. sessionKey is the affinity key (explicit
// session header, prompt_cache_key, derived identity) or "". allowedIDs
// restricts routing to a consumer key's account scope (nil = all).
//
// A cooling account is never selected: when every eligible account is
// cooling, Pick returns a *CoolingError instead of guessing the soonest
// reset and burning the window again. Pick never waits out a cooldown;
// that hold belongs to Do, which owns the request's attempt budget.
func (p *Pool) Pick(model, sessionKey string, allowedIDs []string) (Pick, error) {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)
	pick, _, err := p.pickFromContext(context.Background(), cfg, reg, model, sessionKey, allowedIDs, nil, selectionHold{})
	if err != nil {
		return Pick{}, err
	}
	if cfg.Routing.SessionAffinity && sessionKey != "" {
		p.setBinding(sessionKey, pick.Account.ID, cfg.Routing.AffinityTTL.D())
	}
	return pick, nil
}

// pickFrom routes without a request context or a model (see
// pickFromContext).
func (p *Pool) pickFrom(cfg *config.Config, reg *registry, sessionKey string, allowedIDs []string, exclude map[string]bool) (Pick, error) {
	pick, _, err := p.pickFromContext(context.Background(), cfg, reg, "", sessionKey, allowedIDs, exclude, selectionHold{})
	return pick, err
}

// selectionHold is what one selection may spend on waiting out a cooldown
// instead of refusing (routing.failover.hold_throttle). A zero maxWait
// means this selection never waits.
type selectionHold struct {
	maxWait time.Duration
}

// selectionHoldFor is the hold a Do selection may use: none for a catalog
// read (model == "") or once the request has no attempt left to spend.
func selectionHoldFor(cfg *config.Config, model string, budget int) selectionHold {
	hold := cfg.Routing.Failover.HoldThrottle
	if !hold.Enabled || model == "" || budget < 1 {
		return selectionHold{}
	}
	return selectionHold{maxWait: holdMaxWait(hold.MaxWait.D())}
}

// holdMaxWait is the hold budget the config allows: the documented default
// when unset, capped at maxHoldWait. An unset budget is read here rather
// than filled in, so the yaml stays a fixed point (0s round-trips).
func holdMaxWait(configured time.Duration) time.Duration {
	if configured <= 0 {
		configured = defaultHoldWait
	}
	return min(configured, maxHoldWait)
}

// pickFromContext is the routing core: candidates in registry order,
// affinity first, cooling skipped (both by affinity and by fill-first),
// accounts that lately refused this model passed over, then strategy. With
// no healthy candidate it reports *CoolingError, or first waits out the
// earliest reset when hold allows one.
//
// The second result reports that the selection waited, which Do charges
// as one attempt.
func (p *Pool) pickFromContext(ctx context.Context, cfg *config.Config, reg *registry, model, sessionKey string, allowedIDs []string, exclude map[string]bool, hold selectionHold) (Pick, bool, error) {
	candidates := make([]provider.Account, 0, len(reg.entries))
	for _, e := range reg.entries {
		if !e.enabled {
			continue // paused by admin
		}
		if e.problem != "" {
			continue // missing credentials / unknown provider
		}
		if !allowed(e.account.ID, allowedIDs) {
			continue
		}
		if exclude[e.account.ID] {
			continue // already tried this request
		}
		candidates = append(candidates, e.account)
	}
	if len(candidates) == 0 {
		return Pick{}, false, ErrNoAccounts
	}

	p.clearRefreshedAuthCooldowns(ctx, cfg)

	p.mu.Lock()
	now := p.now()
	warmed := p.gcLocked(now)
	p.bindSnapshotLocked(cfg)
	candidates = p.withoutDeniedLocked(candidates, model, now)

	chosen := ""
	var (
		cooling      *CoolingError
		coolingFrom  provider.Account // earliest-to-recover cooling account
		coolingUntil time.Time
		logCooling   bool
	)
	if cfg.Routing.SessionAffinity && sessionKey != "" {
		// Session affinity pins a conversation to one account so per-thread
		// prompt caches survive, but never to an account in cooldown: a
		// quota/auth failure must move the session (see Do).
		if b, ok := p.affinity[sessionKey]; ok && now.Before(b.expires) &&
			!exclude[b.accountID] && !p.coolingLocked(b.accountID, now) {
			for _, acct := range candidates {
				if acct.ID == b.accountID {
					chosen = acct.ID
					break
				}
			}
		}
	}

	if chosen == "" {
		healthy := make([]provider.Account, 0, len(candidates))
		for _, a := range candidates {
			if !p.coolingLocked(a.ID, now) {
				healthy = append(healthy, a)
			}
		}
		switch {
		case len(healthy) > 0:
			switch cfg.Routing.Strategy {
			case config.StrategyRoundRobin:
				idx := atomic.AddUint64(&p.rr, 1) - 1
				chosen = healthy[idx%uint64(len(healthy))].ID
			default: // fill-first: primary until it degrades, then backups
				chosen = healthy[0].ID
			}
		default:
			// Everyone is cooling: refuse instead of executing on the
			// soonest-to-expire account (another 429 would only extend it).
			logCooling = p.takeCoolLogGate(now, model == "")
			coolingFrom, coolingUntil = p.earliestBenchLocked(candidates)
			cooling = &CoolingError{RetryAt: coolingUntil, Quota: p.quotaCoolingLocked(candidates, now)}
		}
	}
	p.mu.Unlock()

	p.logWarm(ctx, cfg, warmed)
	if cooling != nil {
		if hold.maxWait > 0 && cooling.Quota {
			// A rate limit is opening inside the hold budget: wait for it
			// and pick again rather than refuse. An auth bench is not a
			// window opening, so auth-only cooling is never held.
			switch wait := coolingUntil.Sub(now); {
			case wait > hold.maxWait:
				if logCooling {
					p.logHoldSkipped(ctx, cfg, coolingFrom, wait, hold.maxWait)
				}
			case holdFitsDeadline(ctx, wait):
				return p.holdSelection(ctx, cfg, reg, model, sessionKey, allowedIDs, exclude, wait, cooling)
			}
		}
		if logCooling {
			p.logAllCooling(ctx, cfg, model, coolingFrom, coolingUntil, now, len(candidates))
		}
		return Pick{}, false, cooling
	}
	if chosen == "" {
		return Pick{}, false, ErrNoAccounts
	}
	pick, err := p.result(reg, chosen)
	return pick, false, err
}

// holdFitsDeadline reports whether the request can still finish a hold of
// wait: a non-streaming request carries a deadline of its own, and a wait
// it cannot complete is a refusal delayed until it times out, never a
// hold. Context deadlines run on the real clock whatever the pool's says.
func holdFitsDeadline(ctx context.Context, wait time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return !ok || deadline.Sub(time.Now()) > wait+holdJitterMax
}

// holdSelection waits out the reset every candidate is cooling on, plus a
// jitter, then picks again once. The wait is reported either way, so the
// request is charged for it; a client that walked away gets its cancel
// instead of a refusal it will never read.
func (p *Pool) holdSelection(ctx context.Context, cfg *config.Config, reg *registry, model, sessionKey string, allowedIDs []string, exclude map[string]bool, wait time.Duration, cooling *CoolingError) (Pick, bool, error) {
	if !p.wait(ctx, wait+p.jitter()) {
		if err := ctx.Err(); err != nil {
			return Pick{}, true, err // client walked away
		}
		return Pick{}, true, cooling
	}
	pick, _, err := p.pickFromContext(ctx, cfg, reg, model, sessionKey, allowedIDs, exclude, selectionHold{})
	return pick, true, err
}

// withoutDeniedLocked passes over the candidates that refused model inside
// the skip window, as long as another candidate remains: the skip steers,
// it never refuses, so a pool with nowhere else to go still executes and
// relays the real upstream error. p.mu is held.
func (p *Pool) withoutDeniedLocked(candidates []provider.Account, model string, now time.Time) []provider.Account {
	if model == "" || len(p.modelSkips) == 0 || len(candidates) < 2 {
		return candidates
	}
	kept := make([]provider.Account, 0, len(candidates))
	for _, a := range candidates {
		if until, denied := p.modelSkips[modelSkipKey{a.ID, model}]; denied && now.Before(until) {
			continue
		}
		kept = append(kept, a)
	}
	if len(kept) == 0 {
		return candidates
	}
	return kept
}

// takeCoolLogGate reports whether an all-cooling refusal of this purpose
// logs now: at most once a minute per pool and per purpose. p.mu is held.
func (p *Pool) takeCoolLogGate(now time.Time, catalog bool) bool {
	last := &p.lastCool
	if catalog {
		last = &p.lastCoolCatalog
	}
	if !last.IsZero() && now.Sub(*last) < time.Minute {
		return false
	}
	*last = now
	return true
}

// earliestBenchLocked picks the bench a refused request should wait for: the
// soonest quota reset when a candidate sits out a quota window, else the
// soonest bench of any class. An auth bench ending is not a window opening,
// and a hold bench is another request's coordination. p.mu is held.
func (p *Pool) earliestBenchLocked(candidates []provider.Account) (provider.Account, time.Time) {
	var (
		quotaFrom, anyFrom   provider.Account
		quotaUntil, anyUntil time.Time
	)
	for _, a := range candidates {
		b := p.cooldown[a.ID]
		if anyUntil.IsZero() || b.until.Before(anyUntil) {
			anyFrom, anyUntil = a, b.until
		}
		if b.class == provider.ClassQuota && b.token == 0 && (quotaUntil.IsZero() || b.until.Before(quotaUntil)) {
			quotaFrom, quotaUntil = a, b.until
		}
	}
	if quotaUntil.IsZero() {
		return anyFrom, anyUntil
	}
	return quotaFrom, quotaUntil
}

func (p *Pool) result(reg *registry, accountID string) (Pick, error) {
	for _, e := range reg.entries {
		if e.account.ID == accountID {
			prov, ok := p.providers[e.account.Provider]
			if !ok {
				return Pick{}, ErrNoAccounts
			}
			return Pick{Provider: prov, Account: e.account}, nil
		}
	}
	return Pick{}, ErrNoAccounts
}

func (p *Pool) coolingLocked(id string, now time.Time) bool {
	b, ok := p.cooldown[id]
	return ok && now.Before(b.until)
}

// quotaCoolingLocked reports whether any candidate is benched on a
// rate-limit class (a *CoolingError then answers 429 rather than 503).
func (p *Pool) quotaCoolingLocked(candidates []provider.Account, now time.Time) bool {
	for _, a := range candidates {
		if b, ok := p.cooldown[a.ID]; ok && now.Before(b.until) && b.class == provider.ClassQuota {
			return true
		}
	}
	return false
}

// now is split out for tests that need clock control.
func (p *Pool) now() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

// providerNameFor resolves the provider of one configured account; "" when
// the account is not in the snapshot.
func providerNameFor(cfg *config.Config, accountID string) string {
	if cfg == nil {
		return ""
	}
	for _, a := range cfg.Accounts {
		if a.ID == accountID {
			return a.Provider
		}
	}
	return ""
}

// warmRecord is one cooldown that stopped applying, collected under the
// pool lock and logged after it is released.
type warmRecord struct {
	accountID string
	provider  string
	class     provider.ErrorClass
	cooledFor time.Duration
	outcome   string // expired | cleared | window_reset
}

// logWarm emits account_warm for every bench that stopped cooling. It is
// called once per observation, so an expired bench produces exactly one
// event and a later clear cannot repeat it.
func (p *Pool) logWarm(ctx context.Context, cfg *config.Config, warmed []warmRecord) {
	for _, w := range warmed {
		attrs := []any{"account_id", w.accountID}
		name := w.provider
		if name == "" {
			name = providerNameFor(cfg, w.accountID)
		}
		if name != "" {
			attrs = append(attrs, "provider", name)
		}
		attrs = append(attrs, "class", w.class.String(), "cooled_for_ms", w.cooledFor.Milliseconds(), "outcome", w.outcome)
		if id := RequestIDFromContext(ctx); id != "" {
			attrs = append([]any{"request_id", id}, attrs...)
		}
		p.logger.Info(accountWarmEvent, attrs...)
	}
}

// logAllCooling emits the once-a-minute all_candidates_cooling line for
// the account that would recover first. An inference refusal (model set)
// is a WARN: a client lost a request. A catalog read (model empty:
// /v1/models, the panel, the model sync) answers from its last-good copy,
// so its refusal is the same line at DEBUG marked purpose=catalog.
func (p *Pool) logAllCooling(ctx context.Context, cfg *config.Config, model string, acct provider.Account, until, now time.Time, eligible int) {
	retryIn := until.Sub(now)
	if retryIn < 0 {
		retryIn = 0
	}
	attrs := []any{"account_id", acct.ID}
	if name := providerNameFor(cfg, acct.ID); name != "" {
		attrs = append(attrs, "provider", name)
	}
	attrs = append(attrs, "retry_in_ms", retryIn.Milliseconds(), "eligible_accounts", eligible)
	if id := RequestIDFromContext(ctx); id != "" {
		attrs = append([]any{"request_id", id}, attrs...)
	}
	if model == "" {
		p.logger.Debug(allCoolingEvent, append(attrs, "purpose", "catalog")...)
		return
	}
	p.logger.Warn(allCoolingEvent, attrs...)
}

// logHoldSkipped emits hold_skipped for a refusal the hold could not take:
// the advertised reset is longer than the configured max_wait. It rides
// the all-cooling cadence (once a minute), and names the operator's fix,
// a longer routing.failover.hold_throttle.max_wait.
func (p *Pool) logHoldSkipped(ctx context.Context, cfg *config.Config, acct provider.Account, retryIn, maxWait time.Duration) {
	attrs := []any{"account_id", acct.ID}
	if name := providerNameFor(cfg, acct.ID); name != "" {
		attrs = append(attrs, "provider", name)
	}
	attrs = append(attrs, "retry_in_ms", retryIn.Milliseconds(), "max_wait_ms", maxWait.Milliseconds())
	if id := RequestIDFromContext(ctx); id != "" {
		attrs = append([]any{"request_id", id}, attrs...)
	}
	p.logger.Warn(holdSkippedEvent, attrs...)
}

// Event names owned by the pool (see the logging contract).
const (
	upstreamAttemptEvent = "upstream_attempt"
	routingFailoverEvent = "routing_failover"
	accountCoolingEvent  = "account_cooling"
	accountWarmEvent     = "account_warm"
	allCoolingEvent      = "all_candidates_cooling"
	holdSkippedEvent     = "hold_skipped"
)

// ---- failover execution ----

// Attempt records one failed execution inside a Do call. Error is a bounded
// fixed code (see provider.ErrorCode), never an upstream body.
type Attempt struct {
	AccountID string `json:"account_id"`
	Provider  string `json:"provider"`
	Class     string `json:"class"` // ok|transient|quota|auth|client|model_denied|unknown|cancel
	Error     string `json:"error,omitempty"`
}

// Result is the outcome of routing one request through Do.
type Result[T any] struct {
	Value        T
	Account      provider.Account // serving account (zero on total failure)
	ProviderName string
	// Attempts holds the failed executions, in order. Its length is kept
	// for callers that report failed attempts.
	Attempts []Attempt
	// AttemptCount is every execute invocation for the request, successful
	// and held retries included.
	AttemptCount int
}

// ExecFunc runs one request attempt on the chosen account. Callers wrap
// their provider call (and any stream validation) here; routing —
// including failover, cooldown and session rebinding — stays in the pool.
type ExecFunc[T any] func(ctx context.Context, prov provider.Provider, acct provider.Account) (T, error)

// Do routes one request: pick an account, execute, and apply the failover
// rules on error — transient errors (408/5xx/empty stream) retry on the
// next account for this request only (the session binding survives);
// quota/auth errors (429/401/402/invalid_grant) bench the account in
// cooldown and rebind the session; client errors are the caller's fault
// and fail fast; a per-model denial moves the request to a sibling
// without benching anyone.
//
// routing.failover.max_attempts bounds the request's retries — transient
// attempts and holds, a selection-time hold included — never the
// account-side refusals met on the way. A spent window or a dead
// credential is candidate selection, not a retry of the request: the next
// candidate runs, and the loop is bounded by the candidate count instead.
// Every execution is counted in Result.AttemptCount.
//
// When every eligible account is cooling the request executes nothing and
// returns *CoolingError, unless the hold can wait out the earliest reset.
// A native error from an earlier real attempt wins over that local
// verdict, with one exception: an auth failure describes a pool account's
// credential, not the client's, so the pool answers with its own cooling
// state instead of relaying the upstream 401.
func Do[T any](p *Pool, ctx context.Context, model, sessionKey string, allowedIDs []string, exec ExecFunc[T]) (Result[T], error) {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)

	maxAttempts := cfg.Routing.Failover.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = defaultMaxAttempts
	}
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	p.mu.Lock()
	_, hadBinding := p.affinity[sessionKey]
	p.mu.Unlock()
	rebound := false

	var (
		tried     map[string]bool
		attempts  []Attempt
		lastErr   error
		lastAcct  provider.Account
		lastProv  string
		ran       int
		spent     int // attempts charged against max_attempts
		prevID    string
		failClass string
	)

	// run performs one execution, logs upstream_attempt and records a
	// failure. ran counts every execution; spent counts only what
	// max_attempts bounds — a transient failure and a held re-run — so
	// hold retries and failover share one budget and one failure list.
	run := func(prov provider.Provider, acct provider.Account, held bool) (T, error) {
		started := p.now()
		v, err := exec(ctx, prov, acct)
		ran++
		class := attemptClass(cfg, err)
		if held || (err != nil && classify(cfg, err) == provider.ClassTransient) {
			spent++
		}
		if err == nil {
			p.clearAuthStrikes(acct.ID)
		}
		p.logAttempt(ctx, ran, acct, prov.Name(), class, p.now().Sub(started), err)
		if err != nil {
			attempts = append(attempts, Attempt{
				AccountID: acct.ID,
				Provider:  prov.Name(),
				Class:     class,
				Error:     provider.ErrorCode(err),
			})
		}
		return v, err
	}
	heldRun := func(prov provider.Provider, acct provider.Account) (T, error) {
		return run(prov, acct, true)
	}
	failure := func() Result[T] {
		return Result[T]{Account: lastAcct, ProviderName: lastProv, Attempts: attempts, AttemptCount: ran}
	}

	for spent < maxAttempts {
		pick, waited, err := p.pickFromContext(ctx, cfg, reg, model, sessionKey, allowedIDs, tried, selectionHoldFor(cfg, model, maxAttempts-spent))
		if waited {
			spent++ // a selection-time hold is one attempt
		}
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		if tried == nil {
			tried = make(map[string]bool)
		}
		tried[pick.Account.ID] = true
		lastAcct, lastProv = pick.Account, pick.Provider.Name()

		// A different account starts executing after a failure: that is
		// the failover event (same-account hold retries are attempts only).
		if prevID != "" && prevID != pick.Account.ID {
			p.logFailover(ctx, prevID, pick.Account.ID, ran+1, failClass)
		}

		// Respect client cancellation between attempts.
		if err := ctx.Err(); err != nil {
			return failure(), err
		}

		v, err := run(pick.Provider, pick.Account, false)
		prevID = pick.Account.ID
		if err == nil {
			p.bindSuccess(cfg, sessionKey, pick.Account.ID, hadBinding, rebound)
			res := failure()
			res.Value, res.Account, res.ProviderName = v, pick.Account, lastProv
			return res, nil
		}
		lastErr = err
		failClass = classify(cfg, err).String()

		// Opt-in hold: a short request cap can clear on the same account.
		// Each re-run spends the attempt budget and is an execution.
		if hold := cfg.Routing.Failover.HoldThrottle; hold.Enabled && spent < maxAttempts {
			if hint := provider.ParseQuotaHint(err, p.now()); hint.Class == provider.QuotaThrottle {
				v, err = p.holdThrottle(ctx, cfg, hold, pick.Provider, pick.Account, hint, maxAttempts-spent, heldRun, err)
				if err == nil {
					p.bindSuccess(cfg, sessionKey, pick.Account.ID, hadBinding, rebound)
					res := failure()
					res.Value, res.Account, res.ProviderName = v, pick.Account, lastProv
					return res, nil
				}
				lastErr = err
				failClass = classify(cfg, err).String()
			}
		}

		switch class := classify(cfg, err); class {
		case provider.ClassTransient:
			// fail over for this request only; binding untouched. The
			// loop condition stops the request once the budget is spent.
		case provider.ClassQuota, provider.ClassAuth:
			p.benchAccount(ctx, cfg, pick.Account.ID, class, err)
			p.clearBinding(sessionKey)
			hadBinding, rebound = false, true
		case provider.ClassModelDenied:
			// Not this account's model: the rest of this request, and the
			// next minute, go to its siblings. Nobody is benched and the
			// session binding stands for the models it does serve.
			p.denyModel(cfg, pick.Account.ID, model, tried)
		default:
			// caller's fault (or opaque): no failover
			return failure(), err
		}
	}

	if lastErr == nil {
		lastErr = ErrNoAccounts
	}
	return failure(), p.finalError(ctx, cfg, reg, model, allowedIDs, lastErr)
}

// finalError shapes the error a request ends on. A quota failure points at
// the pool's earliest reset (see quotaResetError). An auth failure is not
// the client's to read: its 401/403 describes a pool account's dead
// credential while the client's own key is fine, so the pool answers with
// its own state instead, the CoolingError a pick would give now (503, or
// 429 when a sibling sits out a rate limit), with the earliest reset. When
// the pool is not all cooling after all (an auth file changed under the
// request), the upstream error stands.
func (p *Pool) finalError(ctx context.Context, cfg *config.Config, reg *registry, model string, allowedIDs []string, err error) error {
	if classify(cfg, err) == provider.ClassAuth {
		_, _, verdict := p.pickFromContext(ctx, cfg, reg, model, "", allowedIDs, nil, selectionHold{})
		var cooling *CoolingError
		if errors.As(verdict, &cooling) {
			return cooling
		}
	}
	return p.quotaResetError(cfg, reg, allowedIDs, err)
}

// denyModel records that accountID refused model (no balance or package
// for it, or not in its catalog) and keeps the rest of this request off
// every account that refused it inside the skip window.
func (p *Pool) denyModel(cfg *config.Config, accountID, model string, tried map[string]bool) {
	if model == "" {
		return
	}
	now := p.now()
	p.mu.Lock()
	p.bindSnapshotLocked(cfg)
	if p.modelSkips == nil {
		p.modelSkips = make(map[modelSkipKey]time.Time)
	}
	p.modelSkips[modelSkipKey{accountID, model}] = now.Add(modelDeniedSkip)
	var denied []string
	for key, until := range p.modelSkips {
		if key.model == model && now.Before(until) {
			denied = append(denied, key.accountID)
		}
	}
	p.mu.Unlock()
	for _, id := range denied {
		tried[id] = true
	}
}

// bindSnapshotLocked drops what was learned about accounts under another
// config snapshot: the per-model skips (every admin edit and `hangar
// login` lands as an atomic rename of config.yaml, which is how an
// operator says an account changed, and a verdict about the old one is
// stale) and the strike count of an account that is gone. An auth strike
// run survives a reload: only its auth file ends it. p.mu is held.
func (p *Pool) bindSnapshotLocked(cfg *config.Config) {
	if p.snapshot == cfg {
		return
	}
	p.snapshot = cfg
	clear(p.modelSkips)
	for id := range p.authStrikes {
		if _, ok := cfg.AccountByID(id); !ok {
			delete(p.authStrikes, id)
		}
	}
}

// quotaResetError points a quota failure at the earliest instant any account
// eligible for the request is free again (routing.earliest_limit_reset). The
// failing account's own reset can sit days out while a benched sibling opens
// in an hour, and a client that waits for the failing one idles meanwhile.
// Only the advertised instant moves; the status and everything else the
// upstream said stay as they were.
func (p *Pool) quotaResetError(cfg *config.Config, reg *registry, allowedIDs []string, err error) error {
	if !cfg.Routing.ReportsEarliestReset() || classify(cfg, err) != provider.ClassQuota {
		return err
	}
	var se *provider.StatusError
	if !errors.As(err, &se) {
		return err
	}
	at, ok := p.earliestQuotaReset(reg, allowedIDs)
	if !ok {
		return err
	}
	out, changed := provider.RewriteQuotaReset(se, at, p.now())
	if !changed {
		return err
	}
	return out
}

// earliestQuotaReset is the soonest an account eligible for the request can
// serve again: now for a free one, the bench end for one sitting out a quota
// window. An auth bench ending is not a window opening, so it never answers;
// a hold bench is another request's coordination, not availability.
func (p *Pool) earliestQuotaReset(reg *registry, allowedIDs []string) (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.gcLocked(now)
	var earliest time.Time
	for _, e := range reg.entries {
		if !e.enabled || e.problem != "" || !allowed(e.account.ID, allowedIDs) {
			continue
		}
		b, benched := p.cooldown[e.account.ID]
		if !benched {
			return now, true
		}
		if b.class == provider.ClassQuota && b.token == 0 && (earliest.IsZero() || b.until.Before(earliest)) {
			earliest = b.until
		}
	}
	return earliest, !earliest.IsZero()
}

// bindSuccess applies the session-affinity rule for a served request.
func (p *Pool) bindSuccess(cfg *config.Config, sessionKey, accountID string, hadBinding, rebound bool) {
	if !cfg.Routing.SessionAffinity || sessionKey == "" {
		return
	}
	if !hadBinding || rebound {
		// New (or rebound) session: pin to the account that served.
		p.setBinding(sessionKey, accountID, cfg.Routing.AffinityTTL.D())
		return
	}
	// Binding survived a transient failover; refresh its TTL.
	p.touchBinding(sessionKey, cfg.Routing.AffinityTTL.D())
}

// attemptClass names one execution for upstream_attempt: ok, or the
// failover class, with client cancellation named separately.
func attemptClass(cfg *config.Config, err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "cancel"
	default:
		return classify(cfg, err).String()
	}
}

// logAttempt emits upstream_attempt for every execute invocation.
func (p *Pool) logAttempt(ctx context.Context, attempt int, acct provider.Account, providerName, class string, d time.Duration, err error) {
	attrs := []any{
		"attempt", attempt,
		"account_id", acct.ID,
		"provider", providerName,
		"class", class,
		"duration_ms", d.Milliseconds(),
	}
	if status := provider.StatusCode(err); status != 0 {
		attrs = append(attrs, "upstream_status", status)
	}
	if id := RequestIDFromContext(ctx); id != "" {
		attrs = append([]any{"request_id", id}, attrs...)
	}
	p.logger.Debug(upstreamAttemptEvent, attrs...)
}

// logFailover emits routing_failover when a different account begins
// execution after a failed one.
func (p *Pool) logFailover(ctx context.Context, from, to string, attempt int, class string) {
	attrs := []any{
		"from_account_id", from,
		"to_account_id", to,
		"attempt", attempt,
		"class", class,
	}
	if id := RequestIDFromContext(ctx); id != "" {
		attrs = append([]any{"request_id", id}, attrs...)
	}
	p.logger.Info(routingFailoverEvent, attrs...)
}

// holdThrottle waits out a short request cap on the same account and
// re-runs the request. It runs only when the advertised reset fits the
// remaining hold budget; each re-run spends the request's attempt budget
// (budget = attempts still allowed) and logs upstream_attempt. The
// execution that met the 429 was not a retry and spends nothing.
//
// While holding, the account is benched until the advertised reset so
// concurrent requests route elsewhere instead of piling onto the throttled
// account. A concurrent longer bench is never shortened, and a successful
// hold clears only the bench it installed itself.
func (p *Pool) holdThrottle[T any](
	ctx context.Context,
	cfg *config.Config,
	hold config.HoldThrottle,
	prov provider.Provider,
	acct provider.Account,
	hint provider.QuotaHint,
	budget int,
	run func(provider.Provider, provider.Account) (T, error),
	err error,
) (T, error) {
	var zero T
	maxWait := holdMaxWait(hold.MaxWait.D())
	deadline := p.now().Add(maxWait)
	token := p.startHoldBench(ctx, cfg, acct.ID, hint)

	for extra := 0; extra < budget; extra++ {
		now := p.now()
		wait := hint.RetryAt.Sub(now)
		if wait <= 0 {
			// The advertised reset already passed: retry after a short
			// backoff instead of spinning.
			wait = min(holdBackoff, deadline.Sub(now))
		}
		if wait <= 0 || now.Add(wait).After(deadline) {
			break // the reset does not fit the remaining budget
		}
		if !p.wait(ctx, wait) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return zero, ctxErr // client walked away
			}
			break
		}
		v, execErr := run(prov, acct)
		if execErr == nil {
			p.clearHoldBench(ctx, cfg, acct.ID, token)
			return v, nil
		}
		err = execErr
		next := provider.ParseQuotaHint(err, p.now())
		if next.Class != provider.QuotaThrottle {
			break // a different failure hands control back to routing
		}
		hint = next
	}
	return zero, err
}

// startHoldBench marks the account throttled until the advertised reset so
// concurrent requests route elsewhere during a hold. It returns the bench
// token, or 0 when a bench at least that long is already in force.
func (p *Pool) startHoldBench(ctx context.Context, cfg *config.Config, accountID string, hint provider.QuotaHint) uint64 {
	now := p.now()
	until := hint.RetryAt
	if until.IsZero() {
		until = now.Add(provider.DefaultThrottleWait)
	}
	p.mu.Lock()
	prior, exists := p.cooldown[accountID]
	if exists && now.Before(prior.until) && !prior.until.Before(until) {
		p.mu.Unlock()
		return 0 // leave the longer bench (and its own token) alone
	}
	p.seq++
	token := p.seq
	since := now
	if exists {
		since = prior.since
	}
	p.cooldown[accountID] = bench{
		until:  until,
		class:  provider.ClassQuota,
		reason: "request throttle (429)",
		since:  since,
		token:  token,
	}
	p.mu.Unlock()
	p.logCooling(ctx, cfg, accountID, provider.ClassQuota, until.Sub(now), exists)
	return token
}

// clearHoldBench removes the hold's own coordination bench, never one a
// concurrent request installed, and logs the warm transition once.
func (p *Pool) clearHoldBench(ctx context.Context, cfg *config.Config, accountID string, token uint64) {
	if token == 0 {
		return
	}
	now := p.now()
	p.mu.Lock()
	b, ok := p.cooldown[accountID]
	if !ok || b.token != token {
		p.mu.Unlock()
		return
	}
	delete(p.cooldown, accountID)
	p.mu.Unlock()
	p.logWarm(ctx, cfg, []warmRecord{{
		accountID: accountID,
		class:     b.class,
		cooledFor: now.Sub(b.since),
		outcome:   "cleared",
	}})
}

// wait sleeps for d, reporting false when the request was canceled first.
func (p *Pool) wait(ctx context.Context, d time.Duration) bool {
	if p.sleep != nil {
		return p.sleep(ctx, d)
	}
	return sleepCtx(ctx, d)
}

// sleepCtx waits d, reporting false when the client canceled the request.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// HTTP retry policy belongs to the routing snapshot. Quota, auth and
// per-model refusals always rebind; non-HTTP transient failures remain
// retryable even with [] statuses.
func classify(cfg *config.Config, err error) provider.ErrorClass {
	class := provider.Classify(err)
	var status *provider.StatusError
	if !errors.As(err, &status) || class == provider.ClassQuota ||
		class == provider.ClassAuth || class == provider.ClassModelDenied {
		return class
	}
	if class == provider.ClassTransient && status.Code == http.StatusForbidden {
		// An HTML/Cloudflare 403 is an edge block on the account's path,
		// never the caller's fault: it fails over whatever the status
		// list says, and benches nothing.
		return class
	}
	if slices.Contains(cfg.Routing.Failover.TransientStatuses, status.Code) {
		return provider.ClassTransient
	}
	if class == provider.ClassTransient {
		return provider.ClassClient
	}
	return class
}

// Report folds a standalone request outcome (outside Do) into routing
// state: quota/auth errors bench the account for the cooldown window.
func (p *Pool) Report(accountID string, err error) {
	if err == nil {
		return
	}
	switch class := provider.Classify(err); class {
	case provider.ClassQuota, provider.ClassAuth:
		p.benchAccount(context.Background(), p.mgr.Current(), accountID, class, err)
	}
}

// benchAccount puts an account in cooldown after a quota or auth failure.
// The bench length follows the failure's meaning: an explicit window reset
// for a spent quota window, the advertised reset for a short throttle, and
// the configured fallback cooldown otherwise. A zero configured cooldown
// means the documented default, never one minute (F-14). An existing
// longer bench is never shortened and keeps its class and reason.
//
// An auth bench escalates with the account's run of consecutive auth
// failures (see authBenchWait): a dead credential re-qualifies every
// cooldown today, so it was re-executed and re-benched every five minutes
// for days.
func (p *Pool) benchAccount(ctx context.Context, cfg *config.Config, accountID string, class provider.ErrorClass, err error) {
	now := p.now()
	until, reason := cooldownFor(cfg, class, err, now)
	var (
		authFile string
		authInfo os.FileInfo
	)
	if class == provider.ClassAuth && cfg != nil {
		if acct, ok := cfg.AccountByID(accountID); ok && acct.AuthFile != "" {
			authFile = resolveAuthFile(cfg.DataDir, acct.AuthFile)
			if info, statErr := os.Stat(authFile); statErr == nil {
				authInfo = info
			}
		}
	}
	p.mu.Lock()
	if cfg != nil {
		p.bindSnapshotLocked(cfg)
	}
	if class == provider.ClassAuth {
		wait := authBenchWait(configuredCooldown(cfg), p.nextAuthStrikeLocked(accountID, authFile, authInfo))
		until, reason = now.Add(wait), authReason(err, wait)
	} else {
		// Upstream answered for the account, so it accepted the
		// credential: earlier auth failures are history.
		delete(p.authStrikes, accountID)
	}
	prior, exists := p.cooldown[accountID]
	since := now
	if exists {
		since = prior.since
		if now.Before(prior.until) && !until.After(prior.until) {
			until, reason, class = prior.until, prior.reason, prior.class
			authFile, authInfo = prior.authFile, prior.authInfo
		}
	}
	p.cooldown[accountID] = bench{
		until:    until,
		class:    class,
		reason:   reason,
		since:    since,
		authFile: authFile,
		authInfo: authInfo,
	}
	p.mu.Unlock()
	p.logCooling(ctx, cfg, accountID, class, until.Sub(now), exists)
}

// nextAuthStrikeLocked counts one more auth failure on accountID and
// returns the run it belongs to. The run started when the auth file last
// changed: a file that is gone, was rewritten or cannot be stat'ed starts
// the count over. p.mu is held.
func (p *Pool) nextAuthStrikeLocked(accountID, authFile string, authInfo os.FileInfo) int {
	if p.authStrikes == nil {
		p.authStrikes = make(map[string]authStrike)
	}
	prior, ok := p.authStrikes[accountID]
	if !ok || authInfo == nil || prior.authFile != authFile || authFileChanged(prior.authInfo, authInfo) {
		p.authStrikes[accountID] = authStrike{count: 1, authFile: authFile, authInfo: authInfo}
		return 1
	}
	prior.count++
	p.authStrikes[accountID] = prior
	return prior.count
}

// clearAuthStrikes ends an account's run of auth failures: it just served
// a request, so its credential works.
func (p *Pool) clearAuthStrikes(accountID string) {
	p.mu.Lock()
	delete(p.authStrikes, accountID)
	p.mu.Unlock()
}

// authBenchWait is how long the nth consecutive auth failure sits out.
// The first is the configured cooldown; from there the ladder climbs,
// and a configured cooldown longer than a rung is kept instead.
func authBenchWait(configured time.Duration, strikes int) time.Duration {
	if strikes < 2 {
		return configured
	}
	return max(configured, authEscalation[min(strikes, len(authEscalation)+1)-2])
}

// authReason is the operator-facing text of an auth bench: the status
// class and how long the wait is, never an upstream body.
func authReason(err error, wait time.Duration) string {
	if code := provider.StatusCode(err); code != 0 {
		return fmt.Sprintf("authentication failed (%d), retry after %s", code, roundWait(wait))
	}
	return "authentication failed, retry after " + roundWait(wait)
}

// authFileChanged reports whether the auth file at cur is not the one the
// bench was entered with (another inode, length or modification time). A
// bench that never saw the file reads as changed.
func authFileChanged(prev, cur os.FileInfo) bool {
	return prev == nil ||
		!os.SameFile(prev, cur) ||
		cur.Size() != prev.Size() ||
		!cur.ModTime().Equal(prev.ModTime())
}

// clearRefreshedAuthCooldowns drops any live ClassAuth bench whose underlying
// auth file has changed on disk since the bench began (e.g. an out-of-process
// `hangar login`). When no account is sitting out an auth failure this returns
// without touching the filesystem.
func (p *Pool) clearRefreshedAuthCooldowns(ctx context.Context, cfg *config.Config) {
	type probe struct {
		id       string
		since    time.Time
		authFile string
		authInfo os.FileInfo
	}
	now := p.now()
	p.mu.Lock()
	var probes []probe
	for id, b := range p.cooldown {
		if b.class == provider.ClassAuth && b.authFile != "" && now.Before(b.until) {
			probes = append(probes, probe{id: id, since: b.since, authFile: b.authFile, authInfo: b.authInfo})
		}
	}
	p.mu.Unlock()
	if len(probes) == 0 {
		return
	}

	var refreshed []probe
	for _, pr := range probes {
		cur, err := os.Stat(pr.authFile)
		if err != nil {
			continue
		}
		if authFileChanged(pr.authInfo, cur) {
			refreshed = append(refreshed, pr)
		}
	}
	if len(refreshed) == 0 {
		return
	}

	now = p.now()
	p.mu.Lock()
	var warmed []warmRecord
	for _, pr := range refreshed {
		b, ok := p.cooldown[pr.id]
		if !ok || b.class != provider.ClassAuth || b.authFile != pr.authFile || !b.since.Equal(pr.since) {
			continue
		}
		delete(p.cooldown, pr.id)
		// The credential changed: the next auth failure, if any, is a new
		// run and starts the ladder again.
		delete(p.authStrikes, pr.id)
		warmed = append(warmed, warmRecord{
			accountID: pr.id,
			class:     b.class,
			cooledFor: now.Sub(b.since),
			outcome:   "cleared",
		})
	}
	p.mu.Unlock()
	p.logWarm(ctx, cfg, warmed)
}

// configuredCooldown is the fallback bench length: the configured one, or
// the documented default when it is zero.
func configuredCooldown(cfg *config.Config) time.Duration {
	configured := cfg.Routing.Failover.Cooldown.D()
	if configured <= 0 {
		configured = defaultCooldown
	}
	if configured <= 0 {
		configured = 5 * time.Minute
	}
	return configured
}

// cooldownFor computes the bench instant and its bounded operator reason.
// The reason is admin-facing state, never a log field: it carries the
// status class and how long the wait is, never an upstream body.
func cooldownFor(cfg *config.Config, class provider.ErrorClass, err error, now time.Time) (time.Time, string) {
	configured := configuredCooldown(cfg)
	if class == provider.ClassQuota {
		hint := provider.ParseQuotaHint(err, now)
		if hint.Class == provider.QuotaWindow || hint.Class == provider.QuotaThrottle {
			if !hint.RetryAt.IsZero() {
				return hint.RetryAt, "rate limited (429), clears in " + roundWait(hint.RetryAt.Sub(now))
			}
		}
		if provider.StatusCode(err) == http.StatusPaymentRequired {
			return now.Add(configured), "payment required (402), retry after " + roundWait(configured)
		}
	}
	if class == provider.ClassAuth {
		return now.Add(configured), authReason(err, configured)
	}
	label := "rate limited (429)"
	if class != provider.ClassQuota {
		label = class.String()
	}
	return now.Add(configured), label + ", retry after " + roundWait(configured)
}

// roundWait bounds a duration for readable operator text.
func roundWait(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	return d.Round(time.Second).String()
}

// logCooling emits account_cooling: WARN on entry, DEBUG for a repeat or an
// extension of a bench already in force.
func (p *Pool) logCooling(ctx context.Context, cfg *config.Config, accountID string, class provider.ErrorClass, d time.Duration, repeat bool) {
	if d < 0 {
		d = 0
	}
	attrs := []any{"account_id", accountID}
	if name := providerNameFor(cfg, accountID); name != "" {
		attrs = append(attrs, "provider", name)
	}
	attrs = append(attrs, "class", class.String(), "cooldown_ms", d.Milliseconds())
	if id := RequestIDFromContext(ctx); id != "" {
		attrs = append([]any{"request_id", id}, attrs...)
	}
	if repeat {
		p.logger.Debug(accountCoolingEvent, attrs...)
		return
	}
	p.logger.Warn(accountCoolingEvent, attrs...)
}

// ClearCooldown drops any live cooldown bench on the account — the
// management reset-quota path calls it after a rate-limit credit was
// redeemed upstream. It reports whether a live bench existed; clearing
// nothing, or only an already-expired bench, is a no-op. Expiry is logged
// once as account_warm with outcome expired, a live clear with cleared.
func (p *Pool) ClearCooldown(accountID string) bool {
	cfg := p.mgr.Current()
	now := p.now()
	p.mu.Lock()
	warmed := p.gcLocked(now)
	b, live := p.cooldown[accountID]
	if live {
		delete(p.cooldown, accountID)
		warmed = append(warmed, warmRecord{
			accountID: accountID,
			class:     b.class,
			cooledFor: now.Sub(b.since),
			outcome:   "cleared",
		})
	}
	p.mu.Unlock()
	p.logWarm(context.Background(), cfg, warmed)
	return live
}

// quotaFullPercent is the polled usage share that counts as a spent
// window. Upstreams round the figure, so anything that rounds to 100 is
// treated as no room left.
const quotaFullPercent = 99.5

// ObserveQuota folds a fresh usage poll into routing state. A quota bench
// waits for the reset the 429 advertised, but upstreams can reset a window
// early (a renewed plan, a redeemed reset, a lifted limit). When the poll
// shows that every window long enough to be the spent one has begun a new
// period since the bench was entered, and none is still spent, the bench is
// stale: it is lifted and logged once as account_warm with outcome
// window_reset. Anything else changes nothing, so a window that is merely
// throttled, still spent or unidentified keeps its bench.
func (p *Pool) ObserveQuota(accountID string, windows []provider.UsageWindow) bool {
	cfg := p.mgr.Current()
	now := p.now()
	p.mu.Lock()
	b, live := p.cooldown[accountID]
	if !live || b.class != provider.ClassQuota || !now.Before(b.until) || !benchWindowRolled(b, windows) {
		p.mu.Unlock()
		return false
	}
	delete(p.cooldown, accountID)
	p.mu.Unlock()
	p.logWarm(context.Background(), cfg, []warmRecord{{
		accountID: accountID,
		class:     b.class,
		cooledFor: now.Sub(b.since),
		outcome:   "window_reset",
	}})
	return true
}

// benchWindowRolled reports whether the window a quota bench waits on has
// been replaced. The spent window is one at least as long as the wait the
// 429 advertised; among those, a still-spent window is the one, and the
// bench stands. Otherwise at least one of them must have started a new
// period after the bench began. A minute of slack keeps a window that
// opened around the 429 from counting as new.
func benchWindowRolled(b bench, windows []provider.UsageWindow) bool {
	wait := b.until.Sub(b.since)
	if wait <= 0 {
		return false
	}
	rolled := false
	for _, w := range windows {
		length := time.Duration(w.WindowSeconds) * time.Second
		if length < wait || w.ResetsAt == nil {
			continue
		}
		if w.PercentUsed >= quotaFullPercent {
			return false
		}
		if w.ResetsAt.Add(-length).After(b.since.Add(time.Minute)) {
			rolled = true
		}
	}
	return rolled
}

// ---- session bindings ----

func (p *Pool) setBinding(sessionKey, accountID string, ttl time.Duration) {
	if sessionKey == "" {
		return
	}
	p.mu.Lock()
	p.affinity[sessionKey] = affinityBinding{accountID: accountID, expires: time.Now().Add(ttl)}
	p.mu.Unlock()
}

func (p *Pool) touchBinding(sessionKey string, ttl time.Duration) {
	if sessionKey == "" {
		return
	}
	p.mu.Lock()
	if b, ok := p.affinity[sessionKey]; ok {
		p.affinity[sessionKey] = affinityBinding{accountID: b.accountID, expires: time.Now().Add(ttl)}
	}
	p.mu.Unlock()
}

func (p *Pool) clearBinding(sessionKey string) {
	if sessionKey == "" {
		return
	}
	p.mu.Lock()
	delete(p.affinity, sessionKey)
	p.mu.Unlock()
}

// gcLocked drops expired bindings, cooldowns and per-model skips; callers
// hold p.mu. Every cooldown it expires is returned so the caller can log
// account_warm exactly once; a second observation finds nothing to report.
func (p *Pool) gcLocked(now time.Time) []warmRecord {
	for key, b := range p.affinity {
		if !now.Before(b.expires) {
			delete(p.affinity, key)
		}
	}
	for key, until := range p.modelSkips {
		if !now.Before(until) {
			delete(p.modelSkips, key)
		}
	}
	var warmed []warmRecord
	for id, b := range p.cooldown {
		if !now.Before(b.until) {
			warmed = append(warmed, warmRecord{
				accountID: id,
				class:     b.class,
				cooledFor: now.Sub(b.since),
				outcome:   "expired",
			})
			delete(p.cooldown, id)
		}
	}
	return warmed
}

// ---- admin-facing state ----

// Account states reported to the admin API.
const (
	StateActive   = "active"
	StatePaused   = "paused"
	StateCooldown = "cooldown"
	StateError    = "error"
)

// AccountStatus is the live state of one account.
type AccountStatus struct {
	ID            string    `json:"id"`
	Provider      string    `json:"provider"`
	Label         string    `json:"label"`
	AuthFile      string    `json:"auth_file"`
	State         string    `json:"state"`
	Reason        string    `json:"reason,omitempty"`
	CooldownClass string    `json:"cooldown_class,omitempty"`
	CooldownUntil time.Time `json:"cooldown_until,omitempty"`
}

// Statuses snapshots every configured account with its state and why.
func (p *Pool) Statuses() []AccountStatus {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)
	p.clearRefreshedAuthCooldowns(context.Background(), cfg)

	p.mu.Lock()
	now := p.now()
	warmed := p.gcLocked(now)
	p.bindSnapshotLocked(cfg)
	cooldown := make(map[string]bench, len(p.cooldown))
	for id, b := range p.cooldown {
		cooldown[id] = b
	}
	p.mu.Unlock()
	p.logWarm(context.Background(), cfg, warmed)

	out := make([]AccountStatus, 0, len(reg.entries))
	for _, e := range reg.entries {
		st := AccountStatus{
			ID:       e.account.ID,
			Provider: e.account.Provider,
			Label:    e.account.Label,
			AuthFile: e.account.AuthFile,
			State:    StateActive,
		}
		switch {
		case !e.enabled:
			st.State = StatePaused
			st.Reason = "paused by admin"
		case e.problem != "":
			st.State = StateError
			st.Reason = e.problem
		default:
			if b, cooling := cooldown[e.account.ID]; cooling && now.Before(b.until) {
				st.State = StateCooldown
				st.Reason = b.reason
				st.CooldownClass = b.class.String()
				st.CooldownUntil = b.until
			}
		}
		out = append(out, st)
	}
	return out
}

// Health summarizes the pool for the dashboard.
type Health struct {
	Strategy         string `json:"strategy"`
	TotalAccounts    int    `json:"total_accounts"`
	ActiveAccounts   int    `json:"active_accounts"`
	PausedAccounts   int    `json:"paused_accounts"`
	CooldownAccounts int    `json:"cooldown_accounts"`
	ErrorAccounts    int    `json:"error_accounts"`
	ActiveAffinities int    `json:"active_affinities"`
}

// Health counts accounts by state plus live session affinities.
func (p *Pool) Health() Health {
	cfg := p.mgr.Current()
	statuses := p.Statuses()
	h := Health{Strategy: cfg.Routing.Strategy, TotalAccounts: len(statuses)}
	for _, st := range statuses {
		switch st.State {
		case StateActive:
			h.ActiveAccounts++
		case StatePaused:
			h.PausedAccounts++
		case StateCooldown:
			h.CooldownAccounts++
		case StateError:
			h.ErrorAccounts++
		}
	}
	p.mu.Lock()
	_ = p.gcLocked(p.now())
	h.ActiveAffinities = len(p.affinity)
	p.mu.Unlock()
	return h
}

func allowed(id string, allowedIDs []string) bool {
	if len(allowedIDs) == 0 {
		return true
	}
	for _, a := range allowedIDs {
		if a == id {
			return true
		}
	}
	return false
}
