package server_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/server"
)

// ---- admin password bootstrap + rotation ----

func TestAdminPasswordBootstrap(t *testing.T) {
	h := newHarness(t, nil) // first run: no hash
	base := h.srv.URL

	// Status reports the bootstrap state.
	var status struct {
		PasswordSet bool   `json:"password_set"`
		Authed      bool   `json:"authed"`
		Version     string `json:"version"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/auth/status", "", &status); code != 200 {
		t.Fatalf("status: %d", code)
	}
	if status.PasswordSet || status.Authed || status.Version != "test-1" {
		t.Errorf("bootstrap status = %+v", status)
	}

	// Login is impossible before a password exists.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/login", `{"password":"whatever"}`, nil); code != 409 {
		t.Fatalf("login before password: %d, want 409", code)
	}

	// Too-short password refused.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/password", `{"password":"short"}`, nil); code != 400 {
		t.Fatalf("short password: %d, want 400", code)
	}

	// Bootstrap: {password} alone sets the hash (bcrypt on disk).
	if code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/password", `{"password":"correct-horse"}`, nil); code != 201 {
		t.Fatalf("bootstrap: %d %s", code, body)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(disk.Admin.PasswordHash, "$2") {
		t.Errorf("stored hash = %q", disk.Admin.PasswordHash)
	}

	// Bootstrap is one-shot: {password} without a session no longer works.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/password", `{"password":"hijack-try1"}`, nil); code != 401 {
		t.Fatalf("second bootstrap: %d, want 401", code)
	}

	// Login with the set password mints a session.
	client := adminSession(t, base, "correct-horse")
	var after struct {
		Authed bool `json:"authed"`
	}
	if code, _ := doJSON(t, client, "GET", base+"/api/admin/auth/status", "", &after); code != 200 || !after.Authed {
		t.Errorf("status after login = %+v", after)
	}
}

func TestAdminPasswordRotation(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.PasswordHash = mustHash(t, "correct-horse")
	})
	base := h.srv.URL

	rotator := adminSession(t, base, "correct-horse")
	other := adminSession(t, base, "correct-horse")

	// Wrong current password: refused, config untouched.
	if code, _ := doJSON(t, rotator, "POST", base+"/api/admin/password", `{"current":"wrong-horse","next":"new-password-1"}`, nil); code != 401 {
		t.Fatalf("wrong current: %d", code)
	}
	// Too-short next: refused.
	if code, _ := doJSON(t, rotator, "POST", base+"/api/admin/password", `{"current":"correct-horse","next":"short"}`, nil); code != 400 {
		t.Fatalf("short next: %d", code)
	}
	// Rotation succeeds; the rotating session survives, others are dropped.
	if code, _ := doJSON(t, rotator, "POST", base+"/api/admin/password", `{"current":"correct-horse","next":"new-password-1"}`, nil); code != 200 {
		t.Fatal("rotation failed")
	}
	if code, _ := doJSON(t, rotator, "GET", base+"/api/admin/summary", "", nil); code != 200 {
		t.Errorf("rotating session dropped: %d", code)
	}
	if code, _ := doJSON(t, other, "GET", base+"/api/admin/summary", "", nil); code != 401 {
		t.Errorf("stale session survived rotation: %d", code)
	}
	// The new password is the one that logs in now.
	fresh := adminSession(t, base, "new-password-1")
	if code, _ := doJSON(t, fresh, "GET", base+"/api/admin/summary", "", nil); code != 200 {
		t.Errorf("new password rejected: %d", code)
	}
}

// ---- accounts: identity meta, usage burn, removal ----

func TestAdminAccountsDetailAndRemove(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request failed")
	}
	h.store.FlushNow()

	var out struct {
		Accounts []struct {
			ID          string  `json:"id"`
			State       string  `json:"state"`
			Email       string  `json:"email"`
			Plan        string  `json:"plan"`
			AuthFile    string  `json:"auth_file"`
			Requests24h int64   `json:"requests_24h"`
			TokensIn24h int64   `json:"tokens_in_24h"`
			LastRefresh *string `json:"last_refresh"`
		} `json:"accounts"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/accounts", "", &out); code != 200 {
		t.Fatalf("accounts: %d %s", code, body)
	}
	if len(out.Accounts) != 1 {
		t.Fatalf("accounts = %+v", out.Accounts)
	}
	a := out.Accounts[0]
	if a.ID != "a" || a.State != "active" || a.Email != "a@hangar.dev" || a.AuthFile == "" {
		t.Errorf("account detail = %+v", a)
	}
	if a.Requests24h != 1 {
		t.Errorf("requests_24h = %d, want 1 (joined from the usage store)", a.Requests24h)
	}

	// Remove: config loses the account; unknown id 404s.
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", h.srv.URL+"/api/admin/accounts/a", "", nil); code != 200 {
		t.Fatal("remove failed")
	}
	disk, _ := config.Load(h.cfgMgr.Path())
	if len(disk.Accounts) != 0 {
		t.Errorf("account still on disk: %+v", disk.Accounts)
	}
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", h.srv.URL+"/api/admin/accounts/a", "", nil); code != 404 {
		t.Errorf("double remove: %d", code)
	}
}

// TestAdminAccountsExposeLimits proves the chain end to end: the fake
// upstream ships usage-window headers on a 200, the server captures the
// snapshot for the serving account and GET /api/admin/accounts exposes it.
func TestAdminAccountsExposeLimits(t *testing.T) {
	h := newHarness(t, nil)
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatalf("request failed: %d", code)
	}

	var out struct {
		Accounts []struct {
			ID     string `json:"id"`
			Limits *struct {
				Primary *struct {
					PercentUsed     float64 `json:"percent_used"`
					WindowSeconds   int     `json:"window_seconds"`
					ResetsInSeconds int     `json:"resets_in_seconds"`
				} `json:"primary"`
				Secondary *struct {
					PercentUsed float64 `json:"percent_used"`
				} `json:"secondary"`
				CapturedAt string `json:"captured_at"`
			} `json:"limits"`
		} `json:"accounts"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/accounts", "", &out); code != 200 {
		t.Fatalf("accounts: %d %s", code, body)
	}
	if len(out.Accounts) != 1 {
		t.Fatalf("accounts = %+v", out.Accounts)
	}
	a := out.Accounts[0]
	if a.ID != "main" || a.Limits == nil {
		t.Fatalf("account = id %q limits %+v, want captured limits", a.ID, a.Limits)
	}
	if a.Limits.Primary == nil || a.Limits.Primary.PercentUsed != 31.5 ||
		a.Limits.Primary.WindowSeconds != 18000 || a.Limits.Primary.ResetsInSeconds != 5400 {
		t.Errorf("primary window = %+v", a.Limits.Primary)
	}
	if a.Limits.Secondary == nil || a.Limits.Secondary.PercentUsed != 4.2 {
		t.Errorf("secondary window = %+v", a.Limits.Secondary)
	}
	if _, err := time.Parse(time.RFC3339, a.Limits.CapturedAt); err != nil {
		t.Errorf("captured_at = %q: %v", a.Limits.CapturedAt, err)
	}
}

// ---- settings ----

func TestAdminSettingsRoundTrip(t *testing.T) {
	keyHash := auth.HashKey("fleet-key")
	h := newHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: keyHash}}
	})
	base := h.srv.URL

	var got struct {
		Bind struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"bind"`
		Auth struct {
			AuthMode      string `json:"auth_mode"`
			HasSecret     bool   `json:"has_secret"`
			GatewaySecret string `json:"gateway_secret"`
		} `json:"auth"`
		ConfigYaml string `json:"config_yaml"`
		FirstRun   bool   `json:"first_run"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/settings", "", &got); code != 200 {
		t.Fatal("settings GET failed")
	}
	if got.FirstRun || !strings.Contains(got.ConfigYaml, "server:") {
		t.Errorf("settings = %+v", got)
	}
	// The GET carries the raw YAML for the editor, but never a real
	// credential: hashes become the mask and the gateway secret stays hidden.
	if !strings.Contains(got.ConfigYaml, config.MaskedValue) {
		t.Errorf("config_yaml is not masked:\n%s", got.ConfigYaml)
	}
	if strings.Contains(got.ConfigYaml, keyHash) || got.Auth.GatewaySecret != "" {
		t.Errorf("settings leaked a credential: yaml=%q gateway_secret=%q", got.ConfigYaml, got.Auth.GatewaySecret)
	}
	if _, err := config.ParseEditable([]byte(got.ConfigYaml), h.cfgMgr.Current()); err != nil {
		t.Fatalf("config_yaml does not round-trip: %v", err)
	}

	// Raw YAML write-back: valid doc persists + goes live, masked credentials
	// come back from the live snapshot, invalid rejects.
	raw := strings.Replace(got.ConfigYaml, "fill-first", "round-robin", 1)
	var put struct {
		ConfigYaml      string   `json:"config_yaml"`
		RestartRequired bool     `json:"restart_required"`
		RestartReasons  []string `json:"restart_reasons"`
	}
	if code, body := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings",
		`{"config_yaml":`+mustJSON(t, raw)+`}`, &put); code != 200 {
		t.Fatalf("yaml PUT: %d %s", code, body)
	}
	if h.cfgMgr.Current().Routing.Strategy != config.StrategyRoundRobin {
		t.Errorf("live strategy = %q", h.cfgMgr.Current().Routing.Strategy)
	}
	if put.RestartRequired {
		t.Errorf("routing-only save demanded a restart: %v", put.RestartReasons)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.APIKeys) != 1 || disk.APIKeys[0].KeyHash != keyHash {
		t.Errorf("masked key hash was not restored: %+v", disk.APIKeys)
	}
	if code, _ := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings",
		`{"config_yaml":"routing:\n  strategy: nonsense\n"}`, nil); code != 400 {
		t.Errorf("invalid yaml accepted: %d", code)
	}

	// Bind write-back lands in config.yaml and honestly asks for a restart:
	// the listener was built at startup.
	var bindReply struct {
		RestartRequired bool     `json:"restart_required"`
		RestartReasons  []string `json:"restart_reasons"`
	}
	if code, body := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings",
		`{"bind":{"host":"","port":18080}}`, &bindReply); code != 200 {
		t.Fatalf("bind PUT: %d %s", code, body)
	}
	disk, _ = config.Load(h.cfgMgr.Path())
	if disk.Server.Bind != ":18080" {
		t.Errorf("bind on disk = %q", disk.Server.Bind)
	}
	if !bindReply.RestartRequired || len(bindReply.RestartReasons) == 0 || bindReply.RestartReasons[0] != "server.bind" {
		t.Errorf("bind reply = %+v, want restart_required with server.bind", bindReply)
	}
}

func TestSettingsRejectsCombinedEditAtomically(t *testing.T) {
	h := newHarness(t, nil)
	before, err := os.ReadFile(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	body := `{"config_yaml":"routing:\n  strategy: round-robin\n","bind":{"host":"127.0.0.1","port":70000}}`
	if code, out := doJSON(t, http.DefaultClient, "PUT", h.srv.URL+"/api/admin/settings", body, nil); code != 400 {
		t.Fatalf("invalid combined save: %d %s", code, out)
	}
	after, err := os.ReadFile(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || h.cfgMgr.Current().Routing.Strategy != config.StrategyFillFirst {
		t.Fatal("invalid combined save changed config")
	}
}

// ---- in-panel login wizard ----

// fakeLoginProvider drives the wizard endpoints without touching a real
// provider: Login shows its code immediately, then blocks until released.
type fakeLoginProvider struct {
	release     chan struct{}
	options     chan provider.LoginOptions
	result      *provider.LoginResult
	mu          sync.Mutex
	invalidated []string
}

func (f *fakeLoginProvider) Name() string { return "fake" }

func (f *fakeLoginProvider) InvalidateCredentials(authFile string) {
	f.mu.Lock()
	f.invalidated = append(f.invalidated, authFile)
	f.mu.Unlock()
}

func (f *fakeLoginProvider) invalidatedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.invalidated...)
}

func (f *fakeLoginProvider) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	f.options <- opts
	if err := ui.DeviceCode("https://verify.example/device", "ABCD-1234"); err != nil {
		return nil, err
	}
	ui.Progress("waiting for approval")
	select {
	case <-f.release:
		return f.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeLoginProvider) Refresh(ctx context.Context, acct provider.Account) error { return nil }
func (f *fakeLoginProvider) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (f *fakeLoginProvider) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	return nil, nil
}

func TestAdminLoginWizard(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeLoginProvider{
		release: make(chan struct{}),
		options: make(chan provider.LoginOptions, 1),
		result: &provider.LoginResult{
			Provider: "fake",
			ID:       "fake-1",
			Label:    "wizard test",
			AuthFile: filepath.Join(dir, "data", "fake-1.json"),
			Email:    "ops@hangar.dev",
			PlanType: "plus",
		},
	}
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      pool.New(mgr, map[string]provider.Provider{"fake": fake}, nil),
		Providers: map[string]provider.Provider{"fake": fake},
		Version:   "test-1",
	})
	hs := newHTTPServer(t, s)
	base := hs.URL

	var start struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
	}
	if code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/login/start",
		`{"provider":"fake"}`, &start); code != 200 {
		t.Fatalf("start: %d %s", code, body)
	}
	if start.UserCode != "ABCD-1234" || start.VerificationURL == "" || start.DeviceCode == "" {
		t.Errorf("start = %+v", start)
	}
	if opts := <-fake.options; !opts.NoReuse {
		t.Errorf("panel login options = %+v, want NoReuse", opts)
	}

	// Unknown provider: 400.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/login/start",
		`{"provider":"nope"}`, nil); code != 400 {
		t.Errorf("unknown provider: %d", code)
	}

	// Poll before release: pending with the provider's progress message.
	var poll struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Account *struct {
			ID       string `json:"id"`
			Label    string `json:"label"`
			Provider string `json:"provider"`
		} `json:"account"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/login/poll",
		`{"device_code":"`+start.DeviceCode+`"}`, &poll); code != 200 || poll.Status != "pending" {
		t.Fatalf("poll pending: %+v", poll)
	}

	// Complete: the account is registered in config.yaml.
	close(fake.release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/login/poll",
			`{"device_code":"`+start.DeviceCode+`"}`, &poll); code == 200 && poll.Status == "complete" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if poll.Status != "complete" || poll.Account == nil || poll.Account.ID != "fake-1" {
		t.Fatalf("poll complete: %+v", poll)
	}
	disk, _ := config.Load(cfgPath)
	if len(disk.Accounts) != 1 || disk.Accounts[0].ID != "fake-1" || disk.Accounts[0].AuthFile == "" {
		t.Errorf("wizard did not register account: %+v", disk.Accounts)
	}

	// The completed session is gone: further polls report expired.
	var again struct {
		Status string `json:"status"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/login/poll",
		`{"device_code":"`+start.DeviceCode+`"}`, &again); code != 200 || again.Status != "expired" {
		t.Errorf("poll after complete: %+v", again)
	}
}

func TestAdminLoginWizardCancel(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, _ := config.NewManager(cfgPath, nil)
	fake := &fakeLoginProvider{release: make(chan struct{}), options: make(chan provider.LoginOptions, 1)}
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      pool.New(mgr, map[string]provider.Provider{"fake": fake}, nil),
		Providers: map[string]provider.Provider{"fake": fake},
	})
	hs := newHTTPServer(t, s)

	var start struct {
		DeviceCode string `json:"device_code"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/start",
		`{"provider":"fake"}`, &start); code != 200 {
		t.Fatal("start failed")
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/cancel",
		`{"device_code":"`+start.DeviceCode+`"}`, nil); code != 200 {
		t.Fatal("cancel failed")
	}
	var poll struct {
		Status string `json:"status"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/poll",
		`{"device_code":"`+start.DeviceCode+`"}`, &poll); code != 200 || poll.Status != "expired" {
		t.Errorf("poll after cancel: %+v", poll)
	}
}

// ---- SPA serving (reserved paths, honest fallback) ----

func TestSPAServing(t *testing.T) {
	h := newHarness(t, nil)

	// Reserved groups stay JSON even at unknown paths.
	resp, err := http.Get(h.srv.URL + "/api/nope")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != "application/json" {
		t.Errorf("/api/nope: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// A built panel serves index.html at / and on client routes; an unbuilt
	// one (fresh checkout, only the .placeholder) answers honestly.
	panelBuilt := func() bool {
		resp, err := http.Get(h.srv.URL + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Errorf("/ content type = %q", ct)
			}
			return true
		}
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("/ status = %d", resp.StatusCode)
		}
		return false
	}
	if !panelBuilt() {
		t.Log("panel not built into test binary; SPA fallback skipped")
	} else {
		resp, err := http.Get(h.srv.URL + "/accounts")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			t.Errorf("client route /accounts: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}

	// Asset-looking misses 404 instead of returning HTML.
	resp2, err := http.Get(h.srv.URL + "/missing.png")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Errorf("/missing.png: %d, want 404", resp2.StatusCode)
	}
}

// ---- helpers ----

func mustHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func mustJSON(t *testing.T, v string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newHTTPServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	hs := httptest.NewServer(handler)
	t.Cleanup(hs.Close)
	return hs
}

// instantFailProvider fails Login before ever showing a code (bad key, a
// provider that refuses device authorization outright).
type instantFailProvider struct{}

func (instantFailProvider) Name() string { return "instant" }
func (instantFailProvider) Login(context.Context, provider.LoginUI, provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, errors.New("device authorization failed: invalid client")
}
func (instantFailProvider) Refresh(context.Context, provider.Account) error { return nil }
func (instantFailProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (instantFailProvider) Execute(context.Context, provider.Account, *provider.Request) (*provider.Response, error) {
	return nil, nil
}

// TestAdminLoginStartReportsImmediateFailure: when the provider returns
// before producing a code, start returns its real reason as a 400 at once
// instead of waiting out the prompt timeout and then reporting a 504.
func TestAdminLoginStartReportsImmediateFailure(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	prov := instantFailProvider{}
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      pool.New(mgr, map[string]provider.Provider{"instant": prov}, nil),
		Providers: map[string]provider.Provider{"instant": prov},
	})
	hs := newHTTPServer(t, s)

	started := time.Now()
	code, body := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/start",
		`{"provider":"instant"}`, nil)
	if code != 400 || !strings.Contains(body, "device authorization failed") {
		t.Fatalf("immediate failure = %d %s, want 400 with the provider's reason", code, body)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("immediate failure took %v (waited out the prompt timeout?)", elapsed)
	}
}

// A draft read before the config last changed must not overwrite what
// landed since: the owner's device login finished while an older draft sat
// in the editor, its save dropped the new account. The PUT carries the rev
// the GET handed out and is refused (409) when it no longer matches.
func TestSettingsPutRefusesStaleDraft(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	var got struct {
		ConfigYaml string `json:"config_yaml"`
		ConfigRev  string `json:"config_rev"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/settings", "", &got); code != 200 {
		t.Fatalf("settings GET: %d", code)
	}
	if got.ConfigRev == "" {
		t.Fatal("settings GET carries no config_rev")
	}
	draft := strings.Replace(got.ConfigYaml, "fill-first", "round-robin", 1)

	// The account lands the way a finished login lands it: through the
	// manager, not the editor.
	if _, err := h.cfgMgr.Edit(func(c *config.Config) {
		c.Accounts = append(c.Accounts, config.Account{ID: "late", Provider: "codex", Label: "Late", AuthFile: "data/late.json"})
	}); err != nil {
		t.Fatal(err)
	}
	before := snapshotFile(t, h.cfgMgr.Path())
	bakBefore := snapshotFile(t, h.cfgMgr.Path()+".bak")

	body := `{"config_yaml":` + mustJSON(t, draft) + `,"config_rev":` + mustJSON(t, got.ConfigRev) + `}`
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings", body, nil); code != 409 {
		t.Fatalf("stale draft: %d %s, want 409", code, out)
	}
	// Refused before the edit: same file, same bytes, and the backup too.
	assertSameFile(t, h.cfgMgr.Path(), before, "a refused stale draft")
	assertSameFile(t, h.cfgMgr.Path()+".bak", bakBefore, "a refused stale draft")
	if len(h.cfgMgr.Current().Accounts) != 2 || h.cfgMgr.Current().Routing.Strategy != config.StrategyFillFirst {
		t.Errorf("stale draft went live: accounts=%d strategy=%q", len(h.cfgMgr.Current().Accounts), h.cfgMgr.Current().Routing.Strategy)
	}

	// Without a rev the old contract holds: the save goes through — and that
	// is exactly the hazard, it drops the late account (the draft never
	// knew it). Callers that can send a rev should.
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings",
		`{"config_yaml":`+mustJSON(t, draft)+`}`, nil); code != 200 {
		t.Fatalf("unversioned PUT: %d %s", code, out)
	}
	if n := len(h.cfgMgr.Current().Accounts); n != 1 {
		t.Errorf("unversioned PUT: accounts = %d, want 1 (the draft's own)", n)
	}

	// With the fresh rev (and the fresh document) the edit lands, and the
	// reply carries the next rev.
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/settings", "", &got); code != 200 {
		t.Fatal("settings GET after save failed")
	}
	draft = strings.Replace(got.ConfigYaml, "round-robin", "fill-first", 1)
	body = `{"config_yaml":` + mustJSON(t, draft) + `,"config_rev":` + mustJSON(t, got.ConfigRev) + `}`
	var put struct {
		ConfigRev string `json:"config_rev"`
	}
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/settings", body, &put); code != 200 {
		t.Fatalf("fresh draft: %d %s", code, out)
	}
	if put.ConfigRev == "" || put.ConfigRev == got.ConfigRev {
		t.Errorf("PUT reply rev = %q, want a new one after the save (was %q)", put.ConfigRev, got.ConfigRev)
	}
	if h.cfgMgr.Current().Routing.Strategy != config.StrategyFillFirst || len(h.cfgMgr.Current().Accounts) != 1 {
		t.Errorf("fresh draft did not land cleanly: strategy=%q accounts=%d", h.cfgMgr.Current().Routing.Strategy, len(h.cfgMgr.Current().Accounts))
	}
}

// signalReader reports the first read of a request body, so a test knows
// the handler has decoded it and moved on.
type signalReader struct {
	r    io.Reader
	once sync.Once
	read chan struct{}
}

func (s *signalReader) Read(p []byte) (int, error) {
	s.once.Do(func() {
		select {
		case s.read <- struct{}{}:
		default:
		}
	})
	return s.r.Read(p)
}

// The settings PUT checks a draft's rev before the edit and again inside
// it, on the locked clone. This drives the second check: a save lands while
// the PUT waits for the config lock, so the outer check passes on the old
// snapshot and only the inner one can see the change. The inner check
// returns a sentinel out of the edit, which aborts it. The refused save
// writes nothing, so the one write on disk is the save that won the lock.
func TestSettingsPutInLockStaleDraftWritesNothing(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	var got struct {
		ConfigYaml string `json:"config_yaml"`
		ConfigRev  string `json:"config_rev"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/settings", "", &got); code != 200 || got.ConfigRev == "" {
		t.Fatalf("settings GET: %d", code)
	}
	draft := strings.Replace(got.ConfigYaml, "fill-first", "round-robin", 1)
	before := snapshotFile(t, h.cfgMgr.Path())

	// Hold the config lock with an edit that finishes only when released.
	locked := make(chan struct{})
	release := make(chan struct{})
	blockedDone := make(chan error, 1)
	go func() {
		_, err := h.cfgMgr.EditChecked(func(c *config.Config) error {
			close(locked)
			<-release
			c.LogLevel = "debug"
			return nil
		})
		blockedDone <- err
	}()
	<-locked

	// The PUT reads the still-live snapshot for its outer check, then queues
	// on the lock behind the blocker.
	body := `{"config_yaml":` + mustJSON(t, draft) + `,"config_rev":` + mustJSON(t, got.ConfigRev) + `}`
	sig := &signalReader{r: strings.NewReader(body), read: make(chan struct{}, 1)}
	req, err := http.NewRequest("PUT", base+"/api/admin/settings", sig)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	putCode := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			putCode <- 0
			return
		}
		resp.Body.Close()
		putCode <- resp.StatusCode
	}()
	<-sig.read
	time.Sleep(150 * time.Millisecond)

	close(release)
	if err := <-blockedDone; err != nil {
		t.Fatal(err)
	}
	winner := snapshotFile(t, h.cfgMgr.Path())

	if code := <-putCode; code != http.StatusConflict {
		t.Fatalf("in-lock stale draft: %d, want 409", code)
	}
	// Exactly one write happened: the blocker's. The backup is the file from
	// before it, not the blocker's own output.
	assertSameFile(t, h.cfgMgr.Path(), winner, "the refused in-lock stale save")
	if bak, err := os.ReadFile(h.cfgMgr.Path() + ".bak"); err != nil {
		t.Fatal(err)
	} else if string(bak) != string(before.data) {
		t.Error("config.yaml.bak is not the file from before the winning save: a second write happened")
	}
	if !strings.Contains(string(winner.data), "log_level: debug") || strings.Contains(string(winner.data), "round-robin") {
		t.Errorf("on disk: the winning save must be there and the stale draft must not:\n%s", winner.data)
	}
	if live := h.cfgMgr.Current(); live.Routing.Strategy != config.StrategyFillFirst || live.LogLevel != "debug" {
		t.Errorf("live config after the race: strategy %q log_level %q", live.Routing.Strategy, live.LogLevel)
	}
}

// ---- account re-authentication ----

func TestAdminAccountReauthDeviceFlow(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dataDir, "fake-1.json")
	if err := os.WriteFile(authFile, []byte(`{"token":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{
		ID:       "fake-1",
		Provider: "fake",
		Label:    "Dana (Work)",
		AuthFile: authFile,
	}}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeLoginProvider{
		release: make(chan struct{}),
		options: make(chan provider.LoginOptions, 4),
		result: &provider.LoginResult{
			Provider: "fake",
			ID:       "fake-1",
			Label:    "provider-default",
			AuthFile: authFile,
			Email:    "dana@example.com",
			PlanType: "plus",
		},
	}
	p := pool.New(mgr, map[string]provider.Provider{"fake": fake}, nil)
	p.Report("fake-1", &provider.StatusError{Code: http.StatusUnauthorized, Body: `{"error":"expired"}`})
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      p,
		Providers: map[string]provider.Provider{"fake": fake},
		Version:   "test-1",
	})
	hs := newHTTPServer(t, s)

	// Before re-auth the panel sees cooldown with class=auth.
	var before struct {
		Accounts []struct {
			ID            string `json:"id"`
			State         string `json:"state"`
			CooldownClass string `json:"cooldown_class"`
		} `json:"accounts"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", hs.URL+"/api/admin/accounts", "", &before); code != 200 {
		t.Fatalf("accounts before: %d %s", code, body)
	}
	if len(before.Accounts) != 1 || before.Accounts[0].State != "cooldown" || before.Accounts[0].CooldownClass != "auth" {
		t.Fatalf("accounts before = %+v, want cooldown class=auth", before.Accounts)
	}

	// Unknown account refuses with 404.
	if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/nope/reauth/start", "", nil); code != 404 {
		t.Fatalf("unknown account reauth = %d, want 404", code)
	}

	// Start re-auth for fake-1.
	var start struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
	}
	if code, body := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/fake-1/reauth/start", "", &start); code != 200 {
		t.Fatalf("reauth start: %d %s", code, body)
	}
	opts := <-fake.options
	if !opts.NoReuse || opts.AccountID != "fake-1" || opts.AuthFile != authFile || opts.Label != "Dana (Work)" {
		t.Fatalf("reauth options = %+v", opts)
	}

	close(fake.release)
	var poll struct {
		Status          string `json:"status"`
		Message         string `json:"message"`
		Reauthenticated bool   `json:"reauthenticated"`
		Account         *struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			State string `json:"state"`
		} `json:"account"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/poll",
			`{"device_code":"`+start.DeviceCode+`"}`, &poll); code == 200 && poll.Status == "complete" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if poll.Status != "complete" || !poll.Reauthenticated || poll.Message != "account re-authenticated" {
		t.Fatalf("poll = %+v", poll)
	}
	if poll.Account == nil || poll.Account.ID != "fake-1" || poll.Account.Label != "Dana (Work)" || poll.Account.State != "active" {
		t.Fatalf("poll account = %+v, want preserved label and active state", poll.Account)
	}
	if got := fake.invalidatedPaths(); len(got) != 1 || got[0] != authFile {
		t.Errorf("invalidated = %v, want [%s]", got, authFile)
	}
	if st := p.Statuses(); len(st) != 1 || st[0].State != pool.StateActive {
		t.Errorf("pool status after reauth = %+v, want active", st)
	}
	disk, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.Accounts) != 1 || disk.Accounts[0].Label != "Dana (Work)" {
		t.Errorf("config accounts after reauth = %+v", disk.Accounts)
	}
}

func TestAdminAccountReauthPausedStaysPausedAndRejectsMismatch(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dataDir, "fake-1.json")
	if err := os.WriteFile(authFile, []byte(`{"token":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	disabled := false
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{
		ID:       "fake-1",
		Provider: "fake",
		Label:    "Paused One",
		AuthFile: authFile,
		Enabled:  &disabled,
	}}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, _ := config.NewManager(cfgPath, nil)

	// 1. Mismatch: signed in as another account -> expired with error, never invalidates.
	fake := &fakeLoginProvider{
		release: make(chan struct{}),
		options: make(chan provider.LoginOptions, 4),
		result:  &provider.LoginResult{Provider: "fake", ID: "fake-wrong", AuthFile: filepath.Join(dataDir, "fake-wrong.json")},
	}
	p := pool.New(mgr, map[string]provider.Provider{"fake": fake}, nil)
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      p,
		Providers: map[string]provider.Provider{"fake": fake},
	})
	hs := newHTTPServer(t, s)

	var start struct {
		DeviceCode string `json:"device_code"`
	}
	if code, body := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/fake-1/reauth/start", "", &start); code != 200 {
		t.Fatalf("mismatch start: %d %s", code, body)
	}
	<-fake.options
	close(fake.release)

	var poll struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Account *struct {
			State string `json:"state"`
		} `json:"account"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/poll",
			`{"device_code":"`+start.DeviceCode+`"}`, &poll); code == 200 && poll.Status != "pending" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if poll.Status != "expired" || !strings.Contains(poll.Error, "different account") {
		t.Fatalf("mismatch poll = %+v, want expired with mismatch error", poll)
	}
	if len(fake.invalidatedPaths()) != 0 {
		t.Errorf("mismatched reauth invalidated cache: %v", fake.invalidatedPaths())
	}

	// 2. Matching sign-in on a hand-paused account keeps it paused honestly.
	fake.release = make(chan struct{})
	fake.result = &provider.LoginResult{Provider: "fake", ID: "fake-1", AuthFile: authFile}
	if code, body := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/fake-1/reauth/start", "", &start); code != 200 {
		t.Fatalf("paused start: %d %s", code, body)
	}
	<-fake.options
	close(fake.release)
	poll = struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Account *struct {
			State string `json:"state"`
		} `json:"account"`
	}{}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/poll",
			`{"device_code":"`+start.DeviceCode+`"}`, &poll); code == 200 && poll.Status == "complete" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if poll.Status != "complete" || poll.Account == nil || poll.Account.State != "paused" {
		t.Fatalf("paused reauth poll = %+v, want state=paused", poll)
	}
}

// TestAdminReauthEndToEndCodexCacheRecovery reproduces the live stale-codex
// bug end to end: a cached dead token fails 401 and benches the account; both
// an in-panel re-auth and an out-of-process auth file rewrite drop the cache,
// clear the cooldown and restore 200 responses with no process restart.
func TestAdminReauthEndToEndCodexCacheRecovery(t *testing.T) {
	var mu sync.Mutex
	activeToken := "tok-fresh-1"
	issuedToken := "tok-fresh-1"

	craftJWT := func(email, acctID string) string {
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
		payload, _ := json.Marshal(map[string]any{
			"email": email,
			"https://api.openai.com/auth": map[string]any{
				"chatgpt_account_id": acctID,
				"chatgpt_plan_type":  "plus",
			},
		})
		return hdr + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/accounts/deviceauth/usercode", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"device_auth_id":"dev_1","user_code":"REAU-1234","interval":1}`)
	})
	mux.HandleFunc("POST /api/accounts/deviceauth/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"authorization_code":"code_1","code_verifier":"ver_1"}`)
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tok := issuedToken
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  tok,
			"refresh_token": "ref-new",
			"id_token":      craftJWT("dana@example.com", "acct_dana"),
			"token_type":    "bearer",
			"expires_in":    3600,
		})
	})
	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		want := "Bearer " + activeToken
		mu.Unlock()
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid token"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fixture, err := os.ReadFile(sseFixture)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(fixture)
	})
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dataDir, "codex-dana.json")
	if err := codex.SaveToken(authFile, &codex.Token{
		AccessToken:  "tok-dead",
		RefreshToken: "ref-dead",
		AccountID:    "acct_dana",
		Email:        "dana@example.com",
		PlanType:     "plus",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	enabled := true
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Providers.Codex.Enabled = &enabled
	cfg.Providers.Codex.BaseURL = upstream.URL
	cfg.Providers.Codex.AuthBaseURL = upstream.URL
	cfg.Accounts = []config.Account{{
		ID:       "codex-dana",
		Provider: "codex",
		Label:    "Dana",
		AuthFile: authFile,
	}}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := codex.New(cfg.Providers.Codex, dataDir)
	providers := map[string]provider.Provider{"codex": client}
	p := pool.New(mgr, providers, nil)
	s := server.New(server.Options{
		Config:    mgr,
		Pool:      p,
		Providers: providers,
		Version:   "test-1",
	})
	hs := newHTTPServer(t, s)

	callChat := func() int {
		resp, err := http.Post(hs.URL+"/v1/chat/completions", "application/json",
			strings.NewReader(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}

	// 1. Dead token caches in codex.Client; the pool benches the account
	// class=auth and answers with its own cooling verdict instead of
	// relaying the upstream 401 (one account, auth-only cooling: 503).
	if code := callChat(); code != http.StatusServiceUnavailable {
		t.Fatalf("dead token status = %d, want 503 (the pool's verdict, not the upstream 401)", code)
	}
	if st := p.Statuses(); len(st) != 1 || st[0].State != pool.StateCooldown || st[0].CooldownClass != "auth" {
		t.Fatalf("status after 401 = %+v, want cooldown class=auth", st)
	}

	// 2. Re-auth through admin API refreshes token, invalidates cache, clears cooldown.
	var start struct {
		DeviceCode string `json:"device_code"`
	}
	if code, body := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/codex-dana/reauth/start", "", &start); code != 200 {
		t.Fatalf("reauth start: %d %s", code, body)
	}
	var poll struct {
		Status          string `json:"status"`
		Reauthenticated bool   `json:"reauthenticated"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := doJSON(t, http.DefaultClient, "POST", hs.URL+"/api/admin/accounts/login/poll",
			`{"device_code":"`+start.DeviceCode+`"}`, &poll); code == 200 && poll.Status == "complete" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if poll.Status != "complete" || !poll.Reauthenticated {
		t.Fatalf("reauth poll = %+v", poll)
	}
	if code := callChat(); code != http.StatusOK {
		t.Fatalf("chat after in-panel reauth = %d, want 200", code)
	}

	// 3. Out-of-process `hangar login` path: revoke tok-fresh-1, bench again,
	// rewrite the auth file on disk directly without touching any admin route.
	mu.Lock()
	activeToken = "tok-fresh-2"
	mu.Unlock()
	if code := callChat(); code != http.StatusServiceUnavailable {
		t.Fatalf("revoked token status = %d, want 503 (the pool's verdict, not the upstream 401)", code)
	}
	if st := p.Statuses(); len(st) != 1 || st[0].State != pool.StateCooldown {
		t.Fatalf("status after second 401 = %+v, want cooldown", st)
	}
	if err := codex.SaveToken(authFile, &codex.Token{
		AccessToken:  "tok-fresh-2",
		RefreshToken: "ref-new-2",
		AccountID:    "acct_dana",
		Email:        "dana@example.com",
		PlanType:     "plus",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if code := callChat(); code != http.StatusOK {
		t.Fatalf("chat after out-of-process auth file rewrite = %d, want 200", code)
	}
}
