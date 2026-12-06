package pool

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// fakeProvider scripts Execute outcomes per account. It records every call
// so tests can assert which accounts were attempted, in order.
type fakeProvider struct {
	name string

	mu    sync.Mutex
	calls []string         // account IDs executed, in order
	errs  map[string]error // account ID -> next error (one-shot per call)
	// sticky errs repeat on every call until cleared (the one-shot map
	// models "next call"; a throttle that never clears needs a hold).
	sticky map[string]error
}

func (f *fakeProvider) setStickyErr(id string, err error) {
	f.mu.Lock()
	if f.sticky == nil {
		f.sticky = map[string]error{}
	}
	f.sticky[id] = err
	f.mu.Unlock()
}

func (f *fakeProvider) setErr(id string, err error) {
	f.mu.Lock()
	f.errs[id] = err
	f.mu.Unlock()
}

func (f *fakeProvider) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, nil
}
func (f *fakeProvider) Refresh(ctx context.Context, acct provider.Account) error { return nil }
func (f *fakeProvider) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (f *fakeProvider) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, acct.ID)
	err := f.sticky[acct.ID]
	if err == nil {
		err = f.errs[acct.ID]
		delete(f.errs, acct.ID)
	}
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &provider.Response{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        io.NopCloser(strings.NewReader(`{"ok":true}`)),
	}, nil
}

// fixture assembles a pool over real files in a temp data dir.
type fixture struct {
	pool *Pool
	mgr  *config.Manager
	fake *fakeProvider
	dir  string
}

func newFixture(t *testing.T, mutate func(*config.Config, string)) *fixture {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Accounts = nil
	for _, id := range []string{"a", "b", "c"} {
		cfg.Accounts = append(cfg.Accounts, config.Account{
			ID:       id,
			Provider: "codex",
			AuthFile: filepath.Join(cfg.DataDir, id+".json"),
		})
	}
	cfg.Routing.Strategy = config.StrategyFillFirst
	cfg.Routing.SessionAffinity = true
	cfg.Routing.AffinityTTL = config.Duration(time.Hour)
	cfg.Routing.Failover.MaxAttempts = 3
	cfg.Routing.Failover.Cooldown = config.Duration(time.Hour)
	if mutate != nil {
		mutate(cfg, dir)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, a := range cfg.Accounts {
		// Convention: the fixture materializes every configured auth file
		// unless its path mentions "missing" — the escape hatch for tests
		// that need an account without credentials.
		if strings.Contains(a.AuthFile, "missing") {
			continue
		}
		path := a.AuthFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(cfg.DataDir, path)
		}
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvider{name: "codex", errs: map[string]error{}}
	return &fixture{
		pool: New(mgr, map[string]provider.Provider{"codex": fake}, nil),
		mgr:  mgr,
		fake: fake,
		dir:  dir,
	}
}

// fakeClock pins the pool clock and makes waits instant: sleep advances the
// clock instead of blocking. It returns the clock so tests can move it.
func (f *fixture) fakeClock(start time.Time) *time.Time {
	now := start
	f.pool.clock = func() time.Time { return now }
	f.pool.sleep = func(ctx context.Context, d time.Duration) bool {
		if err := ctx.Err(); err != nil {
			return false
		}
		now = now.Add(d)
		return true
	}
	return &now
}

// exec is the Do closure used by every routing test: it routes through the
// fake provider so scripted per-account errors participate in failover.
func exec(ctx context.Context, prov provider.Provider, acct provider.Account) (string, error) {
	resp, err := prov.Execute(ctx, acct, &provider.Request{Model: "m"})
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	return acct.ID, nil
}

func statusErr(code int) error {
	return &provider.StatusError{Code: code, Body: "test failure"}
}

func TestPickFillFirstOrder(t *testing.T) {
	// Registry order is label/filename order, not config order.
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = []config.Account{
			{ID: "z", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "z.json")},
			{ID: "m", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "m.json"), Label: "Zulu"},
			{ID: "a", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "a.json")},
		}
	})
	for i, want := range []string{"a", "a", "a"} {
		pick, err := f.pool.Pick("m", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if pick.Account.ID != want {
			t.Fatalf("pick %d = %q, want %q (filename order)", i, pick.Account.ID, want)
		}
	}

	// Labels beat filenames.
	f2 := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = []config.Account{
			{ID: "bee", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "zzz.json"), Label: "primary"},
			{ID: "ay", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "aaa.json"), Label: "zebra"},
		}
	})
	pick, _ := f2.pool.Pick("m", "", nil)
	if pick.Account.ID != "bee" {
		t.Fatalf("label order: pick = %q, want bee", pick.Account.ID)
	}
}

func TestPickRoundRobin(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Strategy = config.StrategyRoundRobin
		cfg.Accounts = cfg.Accounts[:2]
	})
	seen := map[string]int{}
	for i := 0; i < 6; i++ {
		pick, err := f.pool.Pick("m", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		seen[pick.Account.ID]++
	}
	if seen["a"] != 3 || seen["b"] != 3 {
		t.Errorf("round-robin distribution = %v", seen)
	}
}

func TestPickSkips(t *testing.T) {
	off := false
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = []config.Account{
			{ID: "off", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "off.json"), Enabled: &off},
			{ID: "ghost", Provider: "claude", AuthFile: filepath.Join(cfg.DataDir, "ghost.json")},
			{ID: "lost", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "lost.json")},
			{ID: "real", Provider: "codex", AuthFile: filepath.Join(cfg.DataDir, "real.json")},
		}
		// "lost"'s auth file is never created.
		cfg.Accounts[2].AuthFile = filepath.Join(cfg.DataDir, "missing.json")
	})
	pick, err := f.pool.Pick("m", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "real" {
		t.Fatalf("pick = %q, want real", pick.Account.ID)
	}

	st := map[string]AccountStatus{}
	for _, s := range f.pool.Statuses() {
		st[s.ID] = s
	}
	if st["off"].State != StatePaused {
		t.Errorf("off state = %s, want paused", st["off"].State)
	}
	if st["ghost"].State != StateError || !strings.Contains(st["ghost"].Reason, "not registered") {
		t.Errorf("ghost state = %+v", st["ghost"])
	}
	if st["lost"].State != StateError || !strings.Contains(st["lost"].Reason, "auth file missing") {
		t.Errorf("lost state = %+v", st["lost"])
	}
	if st["real"].State != StateActive {
		t.Errorf("real state = %s", st["real"].State)
	}
	h := f.pool.Health()
	if h.TotalAccounts != 4 || h.ActiveAccounts != 1 || h.PausedAccounts != 1 || h.ErrorAccounts != 2 {
		t.Errorf("health = %+v", h)
	}
}

func TestPickNoAccounts(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) { cfg.Accounts = nil })
	if _, err := f.pool.Pick("m", "", nil); !errors.Is(err, ErrNoAccounts) {
		t.Fatalf("err = %v, want ErrNoAccounts", err)
	}
}

func TestSessionAffinityPins(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Strategy = config.StrategyRoundRobin
	})
	first, err := f.pool.Pick("m", "thread-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		next, err := f.pool.Pick("m", "thread-1", nil)
		if err != nil {
			t.Fatal(err)
		}
		if next.Account.ID != first.Account.ID {
			t.Fatalf("affinity broken: %s then %s", first.Account.ID, next.Account.ID)
		}
	}
	if f.pool.Health().ActiveAffinities != 1 {
		t.Errorf("active affinities = %d, want 1", f.pool.Health().ActiveAffinities)
	}
}

func TestSessionAffinityTTLExpiry(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Strategy = config.StrategyRoundRobin
		cfg.Routing.AffinityTTL = config.Duration(40 * time.Millisecond)
	})
	first, _ := f.pool.Pick("m", "s", nil)
	time.Sleep(60 * time.Millisecond)
	next, err := f.pool.Pick("m", "s", nil)
	if err != nil {
		t.Fatal(err)
	}
	if next.Account.ID == first.Account.ID {
		t.Error("binding outlived its TTL")
	}
}

func TestSessionAffinityDisabled(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Strategy = config.StrategyRoundRobin
		cfg.Routing.SessionAffinity = false
	})
	first, _ := f.pool.Pick("m", "s", nil)
	second, _ := f.pool.Pick("m", "s", nil)
	if first.Account.ID == second.Account.ID {
		t.Error("pinned despite session_affinity=false")
	}
}

func TestCooldownSkipsAndRecovers(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.Cooldown = config.Duration(40 * time.Millisecond)
	})
	if pick, _ := f.pool.Pick("m", "", nil); pick.Account.ID != "a" {
		t.Fatalf("first pick = %q", pick.Account.ID)
	}
	f.pool.Report("a", statusErr(429))

	if pick, _ := f.pool.Pick("m", "", nil); pick.Account.ID != "b" {
		t.Fatalf("cooling account picked: %q", pick.Account.ID)
	}
	st := f.pool.Statuses()
	if st[0].State != StateCooldown || !strings.Contains(st[0].Reason, "429") {
		t.Errorf("cooldown status = %+v", st[0])
	}
	time.Sleep(60 * time.Millisecond)
	if pick, _ := f.pool.Pick("m", "", nil); pick.Account.ID != "a" {
		t.Fatalf("cooldown did not expire: %q", pick.Account.ID)
	}
}

// An all-cooling pool refuses the request instead of executing on the
// soonest-to-expire account: another call would only extend the window.
func TestAllCoolingRefusesWithoutExecuting(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = cfg.Accounts[:1]
	})
	f.pool.Report("a", statusErr(429))

	_, err := f.pool.Pick("m", "", nil)
	var cooling *CoolingError
	if !errors.As(err, &cooling) {
		t.Fatalf("Pick err = %v, want *CoolingError", err)
	}
	if !cooling.Quota || cooling.RetryAt.IsZero() {
		t.Fatalf("cooling = %+v, want quota cooling with a retry instant", cooling)
	}

	before := len(f.fake.callLog())
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if !errors.As(err, &cooling) {
		t.Fatalf("Do err = %v, want *CoolingError", err)
	}
	if res.AttemptCount != 0 || len(res.Attempts) != 0 {
		t.Fatalf("all-cooling request executed: %+v", res)
	}
	if got := len(f.fake.callLog()) - before; got != 0 {
		t.Fatalf("executed %d times on an all-cooling pool", got)
	}
}

func TestAPIKeyScopeRestricts(t *testing.T) {
	f := newFixture(t, nil)
	pick, err := f.pool.Pick("m", "", []string{"c"})
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "c" {
		t.Errorf("scoped pick = %q, want c", pick.Account.ID)
	}
	if _, err := f.pool.Pick("m", "", []string{"nope"}); !errors.Is(err, ErrNoAccounts) {
		t.Errorf("unknown scope err = %v", err)
	}
}

func TestResolveAuthFile(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "codex-x.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(data, "codex-x.json")
	for _, tc := range []struct {
		name     string
		authFile string
		dataDir  string
		want     string
	}{
		{"absolute passthrough", abs, "/elsewhere", abs},
		{"data dir join", "codex-x.json", data, abs},
		{"basename under data dir", "credentials/codex-x.json", data, abs},
		{"missing stays as written", "gone.json", data, "gone.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveAuthFile(tc.dataDir, tc.authFile); got != tc.want {
				t.Errorf("resolveAuthFile(%q, %q) = %q, want %q", tc.dataDir, tc.authFile, got, tc.want)
			}
		})
	}
}

// ---- Do: the failover engine ----

func TestDoSuccessBindsNewSession(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Strategy = config.StrategyRoundRobin
	})
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "a" || res.Account.ID != "a" {
		t.Fatalf("res = %+v", res)
	}
	// New sessions pin to the account that served.
	res2, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Account.ID != "a" {
		t.Fatalf("binding not created: served by %q", res2.Account.ID)
	}
}

func TestDoTransientFailoverKeepsBinding(t *testing.T) {
	f := newFixture(t, nil) // fill-first, a first

	// 1. Healthy start: s1 binds to a.
	if _, err := Do(f.pool, context.Background(), "m", "s1", nil, exec); err != nil {
		t.Fatal(err)
	}
	// 2. a goes transiently bad (500): request must still succeed via b,
	//    but the binding survives.
	f.fake.setErr("a", statusErr(500))
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" {
		t.Fatalf("failover served by %q, want b", res.Account.ID)
	}
	if len(res.Attempts) != 1 || res.Attempts[0].Class != "transient" {
		t.Fatalf("attempts = %+v", res.Attempts)
	}
	// 3. a recovers: the session must land back on a (binding survived).
	res2, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Account.ID != "a" {
		t.Fatalf("binding did not survive transient failover: served by %q", res2.Account.ID)
	}
	// No cooldown was applied for a transient error.
	for _, st := range f.pool.Statuses() {
		if st.ID == "a" && st.State == StateCooldown {
			t.Fatal("transient error put a in cooldown")
		}
	}
}

func TestDoEmptyStreamIsTransient(t *testing.T) {
	f := newFixture(t, nil)
	f.fake.setErr("a", provider.ErrEmptyStream)
	res, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" || len(res.Attempts) != 1 || res.Attempts[0].Class != "transient" {
		t.Fatalf("res = %+v attempts = %+v", res, res.Attempts)
	}
}

func TestDoQuotaRebindsAndCools(t *testing.T) {
	f := newFixture(t, nil)

	// Bind s1 to a.
	if _, err := Do(f.pool, context.Background(), "m", "s1", nil, exec); err != nil {
		t.Fatal(err)
	}
	// a hits its quota: 429 -> cooldown + rebind; the request still
	// succeeds via b.
	f.fake.setErr("a", statusErr(429))
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" {
		t.Fatalf("served by %q, want b", res.Account.ID)
	}
	if len(res.Attempts) != 1 || res.Attempts[0].Class != "quota" {
		t.Fatalf("attempts = %+v", res.Attempts)
	}
	st := map[string]AccountStatus{}
	for _, s := range f.pool.Statuses() {
		st[s.ID] = s
	}
	if st["a"].State != StateCooldown || !strings.Contains(st["a"].Reason, "429") {
		t.Fatalf("a not cooling after 429: %+v", st["a"])
	}
	// Next request for s1 goes straight to b: a is cooling AND the binding
	// moved.
	callsBefore := len(f.fake.callLog())
	res2, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Account.ID != "b" {
		t.Fatalf("session not rebound: served by %q", res2.Account.ID)
	}
	if got := len(f.fake.callLog()) - callsBefore; got != 1 {
		t.Fatalf("retried cooling account %d times", got)
	}
}

func TestDoAuthErrorCools(t *testing.T) {
	f := newFixture(t, nil)
	f.fake.setErr("a", statusErr(401))
	f.fake.setErr("b", errors.New(`oauth refresh: invalid_grant (400)`))
	res, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "c" {
		t.Fatalf("served by %q, want c", res.Account.ID)
	}
	if len(res.Attempts) != 2 {
		t.Fatalf("attempts = %+v", res.Attempts)
	}
	st := map[string]AccountStatus{}
	for _, s := range f.pool.Statuses() {
		st[s.ID] = s
	}
	if st["a"].State != StateCooldown || st["b"].State != StateCooldown {
		t.Fatalf("auth errors did not cool accounts: %+v %+v", st["a"], st["b"])
	}
}

func TestDoClientErrorFailsFast(t *testing.T) {
	f := newFixture(t, nil)
	f.fake.setErr("a", statusErr(400))
	res, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if err == nil {
		t.Fatal("client error swallowed")
	}
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != 400 {
		t.Fatalf("err = %v, want 400 StatusError", err)
	}
	if len(res.Attempts) != 1 {
		t.Fatalf("client error must not fail over, attempts = %+v", res.Attempts)
	}
	if calls := f.fake.callLog(); len(calls) != 1 {
		t.Fatalf("calls = %v, want single attempt", calls)
	}
}

func TestDoRespectsMaxAttempts(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.MaxAttempts = 2
	})
	f.fake.setErr("a", statusErr(500))
	f.fake.setErr("b", statusErr(503))
	_, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != 503 {
		t.Fatalf("err = %v, want last upstream error", err)
	}
	if calls := f.fake.callLog(); len(calls) != 2 {
		t.Fatalf("calls = %v, want exactly 2 attempts", calls)
	}

	// One attempt configured: the transient error reaches the client.
	f2 := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.MaxAttempts = 1
	})
	f2.fake.setErr("a", statusErr(503))
	_, err = Do(f2.pool, context.Background(), "m", "", nil, exec)
	if !errors.As(err, &se) || se.Code != 503 {
		t.Fatalf("single-attempt err = %v", err)
	}
	if calls := f2.fake.callLog(); len(calls) != 1 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestDoScopeRestrictsCandidates(t *testing.T) {
	f := newFixture(t, nil)
	f.fake.setErr("a", statusErr(500))
	res, err := Do(f.pool, context.Background(), "m", "", []string{"a", "b"}, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" {
		t.Fatalf("scoped failover landed on %q", res.Account.ID)
	}
	if calls := f.fake.callLog(); len(calls) != 2 || calls[0] != "a" || calls[1] != "b" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestDoNoAccounts(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) { cfg.Accounts = nil })
	if _, err := Do(f.pool, context.Background(), "m", "", nil, exec); !errors.Is(err, ErrNoAccounts) {
		t.Fatalf("err = %v", err)
	}
}

func TestDoCancelledContext(t *testing.T) {
	f := newFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Do(f.pool, ctx, "m", "", nil, exec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if calls := f.fake.callLog(); len(calls) != 0 {
		t.Fatalf("executed with cancelled context: %v", calls)
	}
}

// ---- Do: the throttle hold ----

// throttleErr is z.ai's per-minute request cap, the shape the hold waits
// out. A reset sets the Retry-After head the hold uses as its wait.
func throttleErr(reset ...time.Duration) error {
	e := &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"code":"1302","message":"Rate limit reached for requests"}}`,
	}
	if len(reset) > 0 && reset[0] > 0 {
		e.Headers = http.Header{"Retry-After": {strconv.Itoa(int(reset[0].Seconds()))}}
	}
	return e
}

func TestDoHoldThrottleWaitsOutCap(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.HoldThrottle = config.HoldThrottle{Enabled: true, MaxWait: config.Duration(10 * time.Second)}
	})
	f.fakeClock(time.Unix(1_700_000_000, 0))
	// The cap trips once and clears: the hold re-runs the same request on
	// the same account instead of benching it or failing over.
	f.fake.setErr("a", throttleErr(2*time.Second))
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "a" || res.Account.ID != "a" {
		t.Fatalf("res = %+v", res)
	}
	if calls := f.fake.callLog(); len(calls) != 2 || calls[0] != "a" || calls[1] != "a" {
		t.Fatalf("calls = %v, want a held retry on a", calls)
	}
	if res.AttemptCount != 2 || len(res.Attempts) != 1 {
		t.Fatalf("attempts = %d failures = %+v, want 2/1", res.AttemptCount, res.Attempts)
	}
	f.pool.mu.Lock()
	_, cooled := f.pool.cooldown["a"]
	f.pool.mu.Unlock()
	if cooled {
		t.Fatal("throttled account was left benched; the successful hold should clear it")
	}
}

func TestDoHoldThrottleSpendsAttemptBudget(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.HoldThrottle = config.HoldThrottle{Enabled: true, MaxWait: config.Duration(10 * time.Second)}
	})
	f.fakeClock(time.Unix(1_700_000_000, 0))
	// A cap that never clears: the hold spends every allowed attempt on
	// the same account, then routing benches it.
	f.fake.setStickyErr("a", throttleErr(time.Second))
	_, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusTooManyRequests {
		t.Fatalf("err = %v, want the throttle", err)
	}
	// max_attempts=3: one execution plus two held retries.
	if calls := f.fake.callLog(); len(calls) != 3 {
		t.Fatalf("calls = %v, want the attempt budget spent on a", calls)
	}
	f.pool.mu.Lock()
	_, cooled := f.pool.cooldown["a"]
	f.pool.mu.Unlock()
	if !cooled {
		t.Fatal("a spent hold should bench the account like any 429")
	}
}

func TestDoHoldSkipsThrottleBeyondBudget(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.HoldThrottle = config.HoldThrottle{Enabled: true, MaxWait: config.Duration(time.Second)}
	})
	f.fakeClock(time.Unix(1_700_000_000, 0))
	// The advertised reset does not fit max_wait: do not hold at all.
	f.fake.setStickyErr("a", throttleErr(5*time.Minute))
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" {
		t.Fatalf("served by %q, want failover to b", res.Account.ID)
	}
	if calls := f.fake.callLog(); len(calls) != 2 || calls[0] != "a" || calls[1] != "b" {
		t.Fatalf("calls = %v, want a then b", calls)
	}
}

func TestDoHoldThrottleHonorsCancellation(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.HoldThrottle = config.HoldThrottle{Enabled: true, MaxWait: config.Duration(10 * time.Second)}
	})
	f.fakeClock(time.Unix(1_700_000_000, 0))
	f.fake.setStickyErr("a", throttleErr(2*time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	f.pool.sleep = func(ctx context.Context, d time.Duration) bool {
		cancel()
		return false
	}
	_, err := Do(f.pool, ctx, "m", "s1", nil, exec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if calls := f.fake.callLog(); len(calls) != 1 || calls[0] != "a" {
		t.Fatalf("calls = %v, want a single attempt", calls)
	}
}

func TestDoThrottleRelaysWhenDisabled(t *testing.T) {
	// Default config: the hold is off, a throttle is just another 429.
	f := newFixture(t, nil)
	f.fake.setErr("a", throttleErr())
	res, err := Do(f.pool, context.Background(), "m", "s1", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" {
		t.Fatalf("served by %q, want failover to b", res.Account.ID)
	}
	if calls := f.fake.callLog(); len(calls) != 2 || calls[0] != "a" {
		t.Fatalf("calls = %v, want a single attempt on a then b", calls)
	}
}

// TestRegistryConcurrentSnapshotBuild: concurrent first requests for one
// config snapshot all observe the same cached registry. Before the lock
// covered the build, two callers could build and store different pointers.
func TestRegistryConcurrentSnapshotBuild(t *testing.T) {
	f := newFixture(t, nil)
	cfg := f.mgr.Current()

	const workers = 32
	ptrs := make([]*registry, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			ptrs[i] = f.pool.registry(cfg)
		}(i)
	}
	wg.Wait()

	for i, reg := range ptrs {
		if reg == nil || reg.cfg != cfg {
			t.Fatalf("worker %d got %+v", i, reg)
		}
		if reg != ptrs[0] {
			t.Fatalf("workers saw different registry pointers (%p vs %p)", reg, ptrs[0])
		}
	}
}

// TestRegistryConcurrentCallsShareOneSnapshot: concurrent first callers must
// agree on one registry pointer (the old check-then-build-then-store raced
// and could hand different callers different snapshots).
func TestRegistryConcurrentCallsShareOneSnapshot(t *testing.T) {
	f := newFixture(t, nil)
	cfg := f.mgr.Current()

	const n = 16
	regs := make([]*registry, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			regs[i] = f.pool.registry(cfg)
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 1; i < n; i++ {
		if regs[i] != regs[0] {
			t.Fatalf("registry[%d] = %p, registry[0] = %p", i, regs[i], regs[0])
		}
	}
}
