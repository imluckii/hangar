package pool

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// fakeProvider counts executions per account.
type fakeProvider struct{ name string }

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, nil
}
func (f *fakeProvider) Refresh(ctx context.Context, acct provider.Account) error { return nil }
func (f *fakeProvider) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (f *fakeProvider) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	return nil, nil
}

func newTestPool(t *testing.T, cfg *config.Config, names ...string) *Pool {
	t.Helper()
	path := configFile(t, cfg)
	mgr, err := config.NewManager(path, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{}
	for _, n := range names {
		provs[n] = &fakeProvider{name: n}
	}
	return New(mgr, provs, nil)
}

func configFile(t *testing.T, cfg *config.Config) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return path
}

func accountCfg(ids ...string) *config.Config {
	cfg := config.Default()
	cfg.Accounts = nil
	for _, id := range ids {
		cfg.Accounts = append(cfg.Accounts, config.Account{
			ID:       id,
			Provider: "codex",
			AuthFile: "data/" + id + ".json",
		})
	}
	return cfg
}

func TestPickSingleAccount(t *testing.T) {
	p := newTestPool(t, accountCfg("main"), "codex")
	pick, err := p.Pick("gpt-5.5", "", nil)
	if err != nil {
		t.Fatalf("Pick: %v", err)
	}
	if pick.Account.ID != "main" || pick.Provider.Name() != "codex" {
		t.Errorf("pick = %+v", pick)
	}
}

func TestPickNoAccounts(t *testing.T) {
	p := newTestPool(t, accountCfg(), "codex")
	if _, err := p.Pick("gpt-5.5", "", nil); err != ErrNoAccounts {
		t.Fatalf("err = %v, want ErrNoAccounts", err)
	}
}

func TestPickDisabledAccountSkipped(t *testing.T) {
	f := false
	cfg := accountCfg("on", "off")
	cfg.Accounts[1].Enabled = &f
	p := newTestPool(t, cfg, "codex")
	pick, err := p.Pick("gpt-5.5", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "on" {
		t.Errorf("picked %q, want on", pick.Account.ID)
	}
}

func TestPickUnknownProviderSkipped(t *testing.T) {
	cfg := accountCfg("ghost", "real")
	cfg.Accounts[0].Provider = "claude" // not registered yet
	p := newTestPool(t, cfg, "codex")
	pick, err := p.Pick("gpt-5.5", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "real" {
		t.Errorf("picked %q, want real", pick.Account.ID)
	}
}

func TestPickFillFirstVsRoundRobin(t *testing.T) {
	cfg := accountCfg("a", "b")
	cfg.Routing.Strategy = config.StrategyFillFirst
	p := newTestPool(t, cfg, "codex")
	for i := 0; i < 5; i++ {
		pick, _ := p.Pick("m", "", nil)
		if pick.Account.ID != "a" {
			t.Fatalf("fill-first picked %q, want a", pick.Account.ID)
		}
	}

	cfg2 := accountCfg("a", "b")
	cfg2.Routing.Strategy = config.StrategyRoundRobin
	p2 := newTestPool(t, cfg2, "codex")
	seen := map[string]int{}
	for i := 0; i < 10; i++ {
		pick, _ := p2.Pick("m", "", nil)
		seen[pick.Account.ID]++
	}
	if seen["a"] != 5 || seen["b"] != 5 {
		t.Errorf("round-robin distribution = %v", seen)
	}
}

func TestSessionAffinityPins(t *testing.T) {
	cfg := accountCfg("a", "b")
	cfg.Routing.Strategy = config.StrategyRoundRobin
	cfg.Routing.SessionAffinity = true
	p := newTestPool(t, cfg, "codex")

	first, _ := p.Pick("m", "thread-1", nil)
	for i := 0; i < 6; i++ {
		next, err := p.Pick("m", "thread-1", nil)
		if err != nil {
			t.Fatal(err)
		}
		if next.Account.ID != first.Account.ID {
			t.Fatalf("affinity broken: %s then %s", first.Account.ID, next.Account.ID)
		}
	}
	// Other sessions are free to land elsewhere (round-robin keeps moving).
	other, _ := p.Pick("m", "thread-2", nil)
	_ = other
}

func TestCooldownSkipsAccount(t *testing.T) {
	cfg := accountCfg("a", "b")
	p := newTestPool(t, cfg, "codex")

	pick, _ := p.Pick("m", "", nil)
	if pick.Account.ID != "a" {
		t.Fatalf("expected a first, got %q", pick.Account.ID)
	}
	p.Report("a", &provider.StatusError{Code: 429, Body: "rate limited"})

	pick2, err := p.Pick("m", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick2.Account.ID != "b" {
		t.Errorf("cooling account a still picked: %q", pick2.Account.ID)
	}
}

func TestCooldownExpiryRecovers(t *testing.T) {
	cfg := accountCfg("a")
	cfg.Routing.Failover.Cooldown = config.Duration(50 * time.Millisecond)
	p := newTestPool(t, cfg, "codex")

	p.Report("a", &provider.StatusError{Code: 401, Body: "unauthorized"})
	if _, err := p.Pick("m", "", nil); err != nil {
		t.Fatalf("single cooling account must still serve: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	pick, err := p.Pick("m", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "a" {
		t.Errorf("pick = %q", pick.Account.ID)
	}
}

func TestAPIKeyScopeRestricts(t *testing.T) {
	cfg := accountCfg("a", "b")
	p := newTestPool(t, cfg, "codex")
	pick, err := p.Pick("m", "", []string{"b"})
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "b" {
		t.Errorf("scoped pick = %q, want b", pick.Account.ID)
	}
}
