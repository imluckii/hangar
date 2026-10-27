// Package pool owns the account registry: which accounts exist, which are
// healthy, and which one serves the next request. It sees accounts, not
// protocols — routing picks an account, the provider executes. M1 ships the
// skeleton: single-account-friendly pick with config-driven strategy,
// session affinity pinning and failover bookkeeping; M2 grows it into the
// full fleet router.
package pool

import (
	"errors"
	"log/slog"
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

	mu       sync.Mutex
	rr       uint64
	cooldown map[string]time.Time       // account id -> cooling until
	affinity map[string]affinityBinding // session key -> account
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
		cooldown:  make(map[string]time.Time),
		affinity:  make(map[string]affinityBinding),
	}
}

// Pick selects the account for one request. sessionKey is the affinity key
// (explicit session header, prompt_cache_key, conversation id) or "".
// allowedIDs restricts routing to a consumer key's account scope (nil = all).
func (p *Pool) Pick(model, sessionKey string, allowedIDs []string) (Pick, error) {
	cfg := p.mgr.Current()

	candidates := make([]provider.Account, 0, len(cfg.Accounts))
	for _, a := range cfg.EnabledAccounts() {
		if !allowed(a.ID, allowedIDs) {
			continue
		}
		prov, ok := p.providers[a.Provider]
		if !ok {
			continue
		}
		_ = prov
		candidates = append(candidates, provider.Account{
			ID:       a.ID,
			Provider: a.Provider,
			Label:    a.Label,
			AuthFile: a.AuthFile,
		})
	}
	if len(candidates) == 0 {
		return Pick{}, ErrNoAccounts
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.gcLocked(cfg)

	// Session affinity pins a conversation to one account so per-thread
	// prompt caches survive; binding beats strategy while fresh.
	if cfg.Routing.SessionAffinity && sessionKey != "" {
		if b, ok := p.affinity[sessionKey]; ok && time.Now().Before(b.expires) {
			for _, acct := range candidates {
				if acct.ID == b.accountID {
					// serve from the bound account even if it is cooling:
					// failing over mid-conversation costs the cache anyway.
					return p.result(b.accountID)
				}
			}
		}
	}

	// Healthy candidates first: skip accounts in cooldown when others exist.
	healthy := make([]provider.Account, 0, len(candidates))
	for _, a := range candidates {
		if until, cooling := p.cooldown[a.ID]; !cooling || time.Now().After(until) {
			healthy = append(healthy, a)
		}
	}
	if len(healthy) == 0 {
		// Everyone is cooling: take the one that cools first.
		soonest := candidates[0]
		soonestUntil := p.cooldown[soonest.ID]
		for _, a := range candidates[1:] {
			if p.cooldown[a.ID].Before(soonestUntil) {
				soonest, soonestUntil = a, p.cooldown[a.ID]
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

	if cfg.Routing.SessionAffinity && sessionKey != "" {
		p.affinity[sessionKey] = affinityBinding{
			accountID: chosen.ID,
			expires:   time.Now().Add(cfg.Routing.AffinityTTL.D()),
		}
	}
	return p.result(chosen.ID)
}

func (p *Pool) result(accountID string) (Pick, error) {
	cfg := p.mgr.Current()
	a, ok := cfg.AccountByID(accountID)
	if !ok {
		return Pick{}, ErrNoAccounts
	}
	prov, ok := p.providers[a.Provider]
	if !ok {
		return Pick{}, ErrNoAccounts
	}
	return Pick{
		Provider: prov,
		Account: provider.Account{
			ID:       a.ID,
			Provider: a.Provider,
			Label:    a.Label,
			AuthFile: a.AuthFile,
		},
	}, nil
}

// Report folds a request outcome back into routing state: quota/auth errors
// cool the account down for the configured window.
func (p *Pool) Report(accountID string, err error) {
	if err == nil {
		return
	}
	switch provider.Classify(err) {
	case provider.ClassQuota, provider.ClassAuth:
		cfg := p.mgr.Current()
		d := cfg.Routing.Failover.Cooldown.D()
		if d <= 0 {
			d = time.Minute
		}
		p.mu.Lock()
		p.cooldown[accountID] = time.Now().Add(d)
		p.mu.Unlock()
		p.logger.Warn("account cooling down",
			"account", accountID,
			"class", provider.Classify(err).String(),
			"duration", d.String(),
			"error", err.Error(),
		)
	}
}

// gcLocked drops expired bindings/cooldowns.
func (p *Pool) gcLocked(cfg *config.Config) {
	now := time.Now()
	for key, b := range p.affinity {
		if now.After(b.expires.Add(cfg.Routing.AffinityTTL.D())) {
			delete(p.affinity, key)
		}
	}
	for id, until := range p.cooldown {
		if now.After(until) {
			delete(p.cooldown, id)
		}
	}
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
