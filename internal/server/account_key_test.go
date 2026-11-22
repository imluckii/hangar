package server_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/zai"
	"github.com/imluckii/hangar/internal/server"
)

// keyLoginHarness builds a first-run stack whose zai provider points at a
// fake catalog upstream, so POST /api/admin/accounts/key validates keys
// without ever reaching api.z.ai. First-run admin endpoints are open (no
// password set), which is the setup-wizard state the panel posts from.
func keyLoginHarness(t *testing.T, modelsStatus int) (*httptest.Server, string, string) {
	t.Helper()
	models := `{"data":[{"id":"glm-5.3-flash"},{"id":"glm-5.3"}]}`
	if modelsStatus == 0 {
		modelsStatus = http.StatusOK
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(modelsStatus)
		_, _ = w.Write([]byte(models))
	}))
	t.Cleanup(fake.Close)

	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.Providers.Zai.BaseURL = fake.URL
	cfg.Providers.Codex.BaseURL = fake.URL
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]provider.Provider{
		"zai":   zai.New(cfg.Providers.Zai, cfg.DataDir),
		"codex": codex.New(cfg.Providers.Codex, cfg.DataDir),
	}
	p := pool.New(mgr, providers, logger)
	srv := httptest.NewServer(server.New(server.Options{
		Config:    mgr,
		Pool:      p,
		Providers: providers,
		Version:   "test-1",
		Logger:    logger,
	}))
	t.Cleanup(srv.Close)
	// config manager + pool live for the whole test; the httptest server is
	// the surface under test
	_ = mgr
	_ = p
	return srv, fake.URL, dir
}

// ---- happy path ----

func TestAdminAccountKeyAddsZaiAccount(t *testing.T) {
	srv, _, dir := keyLoginHarness(t, http.StatusOK)

	var out struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Account struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Label    string `json:"label"`
			Plan     string `json:"plan"`
			State    string `json:"state"`
		} `json:"account"`
	}
	code, _ := doJSON(t, http.DefaultClient, "POST", srv.URL+"/api/admin/accounts/key",
		`{"provider":"zai","label":"team","key":"zk-test-1"}`, &out)
	if code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	if out.Status != "complete" || out.Message != "account added" {
		t.Errorf("reply = %+v", out)
	}
	if out.Account.ID != "zai-team" || out.Account.Provider != "zai" || out.Account.Label != "team" {
		t.Errorf("account = %+v", out.Account)
	}
	if out.Account.State != "active" {
		t.Errorf("state = %q, want active", out.Account.State)
	}

	// the account registered in config.yaml (hot reload serves it)
	disk, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	acct, exists := disk.AccountByID("zai-team")
	if !exists {
		t.Fatalf("account not registered in config: %+v", disk.Accounts)
	}
	if acct.Provider != "zai" || acct.AuthFile == "" {
		t.Errorf("registered account = %+v", acct)
	}
	if _, err := os.Stat(acct.AuthFile); err != nil {
		t.Errorf("auth file not written: %v", err)
	}
}

// a second key with the same label refreshes the auth file instead of
// duplicating the account.
func TestAdminAccountKeyReloginRefreshes(t *testing.T) {
	srv, _, dir := keyLoginHarness(t, http.StatusOK)
	body := `{"provider":"zai","label":"team","key":"zk-first"}`
	if code, _ := doJSON(t, http.DefaultClient, "POST", srv.URL+"/api/admin/accounts/key", body, nil); code != 200 {
		t.Fatalf("first add: %d", code)
	}
	body = `{"provider":"zai","label":"team","key":"zk-second"}`
	if code, _ := doJSON(t, http.DefaultClient, "POST", srv.URL+"/api/admin/accounts/key", body, nil); code != 200 {
		t.Fatalf("re-login: %d", code)
	}
	disk, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.Accounts) != 1 {
		t.Errorf("accounts = %d, want 1 (re-login refreshes)", len(disk.Accounts))
	}
}

// ---- refusals ----

func TestAdminAccountKeyRefusals(t *testing.T) {
	srv, _, _ := keyLoginHarness(t, http.StatusOK)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"missing key", `{"provider":"zai"}`, 400},
		{"missing provider", `{"key":"zk-1"}`, 400},
		{"unknown provider", `{"provider":"nope","key":"k"}`, 400},
		{"oauth provider", `{"provider":"codex","key":"k"}`, 400},
	}
	for _, c := range cases {
		code, body := doJSON(t, http.DefaultClient, "POST", srv.URL+"/api/admin/accounts/key", c.body, nil)
		if code != c.want {
			t.Errorf("%s: status = %d, want %d (%s)", c.name, code, c.want, body)
		}
	}
}

func TestAdminAccountKeyBadKeyReportsUpstream(t *testing.T) {
	srv, _, _ := keyLoginHarness(t, http.StatusUnauthorized)
	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	code, _ := doJSON(t, http.DefaultClient, "POST", srv.URL+"/api/admin/accounts/key",
		`{"provider":"zai","label":"nope","key":"zk-bad"}`, &out)
	if code != 400 {
		t.Fatalf("status = %d, want 400", code)
	}
	if out.Error.Message == "" {
		t.Error("expected the provider's failure reason in the reply")
	}
}
