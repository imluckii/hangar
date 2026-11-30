// Package pool owns the account registry: which accounts exist, which are
// healthy, and which one serves the next request. It sees accounts, not
// protocols — routing picks an account, the provider executes.
//
// Failover rules (PLAN): transient errors (408/5xx/empty stream) fail over
// to the next account for that request only and the session binding
// survives; quota/auth errors (429/401/invalid_grant) rebind the session
// and put the account in cooldown for the configured window.
package pool

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
}

// bench is one account sitting out after a quota/auth error.
type bench struct {
	until  time.Time
	class  provider.ErrorClass
	reason string
}

type affinityBinding struct {
	accountID string
	expires   time.Time
}

// New builds a pool over the config manager's current snapshot. The pool
// follows config hot reloads on every pick.
func New(mgr *config.Manager, providers map[string]provider.Provider, logger *slog.Logger) *Pool {
	if logger == nil {
		logger = slog.Default()
	}
	return &Pool{
		mgr:       mgr,
		providers: providers,
		logger:    logger,
		cooldown:  make(map[string]bench),
		affinity:  make(map[string]affinityBinding),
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
	cfg     *config.Config
	entries []registryEntry
}

// registry loads the accounts of one config snapshot, resolving each
// auth file against the data dir and recording problems. Result is cached
// per snapshot (pointer compare) so per-request routing does not stat.
func (p *Pool) registry(cfg *config.Config) *registry {
	p.regMu.Lock()
	if p.reg != nil && p.reg.cfg == cfg {
		p.regMu.Unlock()
		return p.reg
	}
	p.regMu.Unlock()

	entries := make([]registryEntry, 0, len(cfg.Accounts))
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

	reg := &registry{cfg: cfg, entries: entries}
	p.regMu.Lock()
	p.reg = reg
	p.regMu.Unlock()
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
func (p *Pool) Pick(model, sessionKey string, allowedIDs []string) (Pick, error) {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)
	pick, err := p.pickFrom(cfg, reg, sessionKey, allowedIDs, nil)
	if err != nil {
		return Pick{}, err
	}
	if cfg.Routing.SessionAffinity && sessionKey != "" {
		p.setBinding(sessionKey, pick.Account.ID, cfg.Routing.AffinityTTL.D())
	}
	return pick, nil
}

// pickFrom is the routing core: candidates in registry order, affinity
// first, cooldown skipped (unless everyone cools), then strategy.
func (p *Pool) pickFrom(cfg *config.Config, reg *registry, sessionKey string, allowedIDs []string, exclude map[string]bool) (Pick, error) {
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
		return Pick{}, ErrNoAccounts
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.gcLocked(now)

	// Session affinity pins a conversation to one account so per-thread
	// prompt caches survive — but never to an account in cooldown: a
	// quota/auth failure must move the session (see Do).
	if cfg.Routing.SessionAffinity && sessionKey != "" {
		if b, ok := p.affinity[sessionKey]; ok && now.Before(b.expires) &&
			!exclude[b.accountID] && !p.coolingLocked(b.accountID, now) {
			for _, acct := range candidates {
				if acct.ID == b.accountID {
					return p.result(reg, acct.ID)
				}
			}
		}
	}

	healthy := make([]provider.Account, 0, len(candidates))
	for _, a := range candidates {
		if !p.coolingLocked(a.ID, now) {
			healthy = append(healthy, a)
		}
	}
	if len(healthy) == 0 {
		// Everyone is cooling: take the one that cools first.
		soonest := candidates[0]
		soonestUntil := p.cooldown[soonest.ID].until
		for _, a := range candidates[1:] {
			if p.cooldown[a.ID].until.Before(soonestUntil) {
				soonest, soonestUntil = a, p.cooldown[a.ID].until
			}
		}
		healthy = []provider.Account{soonest}
	}

	var chosen provider.Account
	switch cfg.Routing.Strategy {
	case config.StrategyRoundRobin:
		idx := atomic.AddUint64(&p.rr, 1) - 1
		chosen = healthy[idx%uint64(len(healthy))]
	default: // fill-first: primary until it degrades, then backups
		chosen = healthy[0]
	}
	return p.result(reg, chosen.ID)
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

// now is split out for tests that need clock control.
func (p *Pool) now() time.Time { return time.Now() }

// ---- failover execution ----

// Attempt records one execution attempt inside a Do call.
type Attempt struct {
	AccountID string `json:"account_id"`
	Provider  string `json:"provider"`
	Class     string `json:"class"` // ok|transient|quota|auth|client|unknown
	Error     string `json:"error,omitempty"`
}

// Result is the outcome of routing one request through Do.
type Result[T any] struct {
	Value        T
	Account      provider.Account // serving account (zero on total failure)
	ProviderName string
	Attempts     []Attempt
}

// ExecFunc runs one request attempt on the chosen account. Callers wrap
// their provider call (and any stream validation) here; routing —
// including failover, cooldown and session rebinding — stays in the pool.
type ExecFunc[T any] func(ctx context.Context, prov provider.Provider, acct provider.Account) (T, error)

// Do routes one request: pick an account, execute, and apply the failover
// rules on error — transient errors (408/5xx/empty stream) retry on the
// next account for this request only (the session binding survives);
// quota/auth errors (429/401/invalid_grant) bench the account in cooldown
// and rebind the session; client errors are the caller's fault and fail
// fast. Attempts are bounded by routing.failover.max_attempts.
func Do[T any](p *Pool, ctx context.Context, model, sessionKey string, allowedIDs []string, exec ExecFunc[T]) (Result[T], error) {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)

	maxAttempts := cfg.Routing.Failover.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	p.mu.Lock()
	_, hadBinding := p.affinity[sessionKey]
	p.mu.Unlock()
	rebound := false

	var (
		tried    map[string]bool
		attempts []Attempt
		lastErr  error
		lastAcct provider.Account
		lastProv string
	)
	for range maxAttempts {
		pick, err := p.pickFrom(cfg, reg, sessionKey, allowedIDs, tried)
		if err != nil {
			break // no more candidates
		}
		if tried == nil {
			tried = make(map[string]bool)
		}
		tried[pick.Account.ID] = true
		lastAcct, lastProv = pick.Account, pick.Provider.Name()

		// Respect client cancellation between attempts.
		if err := ctx.Err(); err != nil {
			return Result[T]{Account: lastAcct, ProviderName: lastProv, Attempts: attempts}, err
		}

		v, err := exec(ctx, pick.Provider, pick.Account)
		// A short-lived per-minute request cap clears on its own; clients
		// that retry fast (opencode/t3) turn it into a failed turn. When
		// enabled, hold the request here and re-run it until the cap
		// clears, the hold budget ends, or the client walks away.
		if hold := cfg.Routing.Failover.HoldThrottle; hold.Enabled && provider.IsRequestThrottle(err) {
			v, err = holdThrottle(ctx, p, hold, pick.Provider, pick.Account, exec, err)
		}
		if err == nil {
			if cfg.Routing.SessionAffinity && sessionKey != "" {
				if !hadBinding || rebound {
					// New (or rebound) session: pin to the account that served.
					p.setBinding(sessionKey, pick.Account.ID, cfg.Routing.AffinityTTL.D())
				} else {
					// Binding survived a transient failover; refresh its TTL.
					p.touchBinding(sessionKey, cfg.Routing.AffinityTTL.D())
				}
			}
			return Result[T]{
				Value:        v,
				Account:      pick.Account,
				ProviderName: lastProv,
				Attempts:     attempts,
			}, nil
		}

		class := classify(cfg, err)
		attempts = append(attempts, Attempt{
			AccountID: pick.Account.ID,
			Provider:  pick.Provider.Name(),
			Class:     class.String(),
			Error:     err.Error(),
		})
		lastErr = err

		switch class {
		case provider.ClassTransient:
			// fail over for this request only; binding untouched
		case provider.ClassQuota, provider.ClassAuth:
			p.bench(cfg, pick.Account.ID, class, err)
			p.clearBinding(sessionKey)
			hadBinding, rebound = false, true
		default:
			// caller's fault (or opaque): no failover
			return Result[T]{Account: lastAcct, ProviderName: lastProv, Attempts: attempts}, err
		}
	}

	if lastErr == nil {
		lastErr = ErrNoAccounts
	}
	return Result[T]{Account: lastAcct, ProviderName: lastProv, Attempts: attempts}, lastErr
}

// holdThrottle waits out a short-lived per-minute request cap and re-runs
// the same request on the same account. Backoff doubles from 500ms (capped
// at 10s); the wait stops at hold.MaxWait or when the client walks away.
// A different failure hands control straight back to the routing loop.
func holdThrottle[T any](
	ctx context.Context,
	p *Pool,
	hold config.HoldThrottle,
	prov provider.Provider,
	acct provider.Account,
	exec ExecFunc[T],
	err error,
) (T, error) {
	var zero T
	// An unset budget keeps the documented default; the yaml stays a fixed
	// point because 0s round-trips instead of being filled with 30s.
	maxWait := hold.MaxWait.D()
	if maxWait <= 0 {
		maxWait = 30 * time.Second
	}
	deadline := p.now().Add(maxWait)
	delay := 500 * time.Millisecond
	attempts, waited := 1, time.Duration(0)
	for provider.IsRequestThrottle(err) {
		remaining := deadline.Sub(p.now())
		if remaining <= 0 {
			break
		}
		d := min(delay, remaining)
		if !sleepCtx(ctx, d) {
			return zero, err // client walked away; report the throttle
		}
		waited += d
		attempts++
		delay = min(delay*2, 10*time.Second)
		v, execErr := exec(ctx, prov, acct)
		if execErr == nil {
			p.logger.Info("held request until the throttle cleared",
				"account", acct.ID,
				"provider", prov.Name(),
				"waited", waited.String(),
				"attempts", attempts,
			)
			return v, nil
		}
		err = execErr
	}
	return zero, err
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

// HTTP retry policy belongs to the routing snapshot. Quota/auth always
// rebind; non-HTTP transient failures remain retryable even with [] statuses.
func classify(cfg *config.Config, err error) provider.ErrorClass {
	class := provider.Classify(err)
	var status *provider.StatusError
	if !errors.As(err, &status) || class == provider.ClassQuota || class == provider.ClassAuth {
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
		p.bench(p.mgr.Current(), accountID, class, err)
	}
}

func (p *Pool) bench(cfg *config.Config, accountID string, class provider.ErrorClass, err error) {
	d := cfg.Routing.Failover.Cooldown.D()
	if d <= 0 {
		d = time.Minute
	}
	p.mu.Lock()
	p.cooldown[accountID] = bench{until: time.Now().Add(d), class: class, reason: summarize(err)}
	p.mu.Unlock()
	p.logger.Warn("account cooling down",
		"account", accountID,
		"class", class.String(),
		"duration", d.String(),
		"error", summarize(err),
	)
}

// ClearCooldown drops any cooldown bench on the account — the management
// reset-quota path calls it after a rate-limit credit was redeemed
// upstream. It reports whether a bench existed; clearing nothing is a
// no-op, not an error.
func (p *Pool) ClearCooldown(accountID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, benched := p.cooldown[accountID]
	delete(p.cooldown, accountID)
	return benched
}

func summarize(err error) string {
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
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

// gcLocked drops expired bindings/cooldowns; callers hold p.mu.
func (p *Pool) gcLocked(now time.Time) {
	for key, b := range p.affinity {
		if !now.Before(b.expires) {
			delete(p.affinity, key)
		}
	}
	for id, b := range p.cooldown {
		if !now.Before(b.until) {
			delete(p.cooldown, id)
		}
	}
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
	CooldownUntil time.Time `json:"cooldown_until,omitempty"`
}

// Statuses snapshots every configured account with its state and why.
func (p *Pool) Statuses() []AccountStatus {
	cfg := p.mgr.Current()
	reg := p.registry(cfg)

	p.mu.Lock()
	now := p.now()
	p.gcLocked(now)
	cooldown := make(map[string]bench, len(p.cooldown))
	for id, b := range p.cooldown {
		cooldown[id] = b
	}
	p.mu.Unlock()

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
	p.gcLocked(p.now())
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
