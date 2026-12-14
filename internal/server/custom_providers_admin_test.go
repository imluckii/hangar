package server

// Tests for the provider directory and the custom-provider create flow:
// order and login eligibility, the 201/400/409/422 contract, the staged 0600
// credential, cleanup when the config write fails, and pending -> active
// after a restart with the new provider registered.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/custom"
)

// fakeCustomClient stands in for a network probe. The create flow only needs
// ProbeCatalog and AuthPath; the auth file is still written by the real
// custom.StageAuth, so the 0600 promise is exercised end to end.
type fakeCustomClient struct {
	mu       sync.Mutex
	authPath string
	models   []provider.Model
	err      error
	probes   int
	gotKey   string
	gotID    string
	gotDef   config.CustomProvider
}

func (f *fakeCustomClient) ProbeCatalog(_ context.Context, key string) ([]provider.Model, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes++
	f.gotKey = key
	return f.models, f.err
}

func (f *fakeCustomClient) AuthPath(string) string { return f.authPath }

func (f *fakeCustomClient) probeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probes
}

func withFakeCustomClient(t *testing.T, f *fakeCustomClient) {
	t.Helper()
	old := newCustomProviderClient
	newCustomProviderClient = func(id string, def config.CustomProvider, _ string) customProviderClient {
		f.mu.Lock()
		f.gotID = id
		f.gotDef = def
		f.mu.Unlock()
		return f
	}
	t.Cleanup(func() { newCustomProviderClient = old })
}

type customAdminHarness struct {
	srv     *Server
	mgr     *config.Manager
	dir     string
	dataDir string
	capture *auditCapture
}

func newCustomAdminHarness(
	t *testing.T,
	mutate func(*config.Config),
	providers func(*config.Config, string) map[string]provider.Provider,
) *customAdminHarness {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	if mutate != nil {
		mutate(cfg)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	capture := &auditCapture{}
	logger := newTestLoggerForAudit(capture)
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	var provs map[string]provider.Provider
	if providers != nil {
		provs = providers(cfg, dataDir)
	}
	srv := New(Options{Config: mgr, Pool: pool.New(mgr, provs, logger), Providers: provs, Logger: logger})
	return &customAdminHarness{srv: srv, mgr: mgr, dir: dir, dataDir: dataDir, capture: capture}
}

func newTestLoggerForAudit(capture *auditCapture) *slog.Logger {
	return slog.New(capture)
}

func customCreateBody(id, label, base, key string, models ...string) string {
	body := map[string]any{
		"id":       id,
		"label":    label,
		"base_url": base,
		"api_key":  key,
	}
	if len(models) > 0 {
		body["models"] = models
	}
	out, _ := json.Marshal(body)
	return string(out)
}

func decodeCreateReply(t *testing.T, body string) customProviderCreated {
	t.Helper()
	var out customProviderCreated
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode reply %s: %v", body, err)
	}
	return out
}

func TestProviderDirectoryOrderLoginAndActivation(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		enabled := true
		c.Providers.Codex.Enabled = &enabled // pending: enabled, no client
		disabled := false
		c.Providers.Claude.Enabled = &disabled // on by default, turned off here
		c.CustomProviders = map[string]config.CustomProvider{
			"zeta":  {Label: "Zeta", BaseURL: "https://zeta.example/v1"},
			"alpha": {Label: "Alpha", BaseURL: "https://alpha.example/v1"},
		}
	}, nil)

	code, body := auditCall(t, h.srv, "GET", "/api/admin/providers", "")
	if code != 200 {
		t.Fatalf("providers: %d %s", code, body)
	}
	var out struct {
		Providers []providerInfo `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range out.Providers {
		ids = append(ids, p.ID)
	}
	want := []string{"codex", "claude", "grok", "opencode-go", "zai", "alpha", "zeta"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", ids, want)
	}
	byID := map[string]providerInfo{}
	for _, p := range out.Providers {
		byID[p.ID] = p
	}
	// Codex is enabled but not registered, so it needs a restart and cannot
	// start a login in this process.
	if got := byID["codex"]; got.Label != "Codex" || got.Kind != "builtin" ||
		got.Login != "disabled" || got.Activation != "restart_required" {
		t.Errorf("codex row = %+v", got)
	}
	// Claude is on by default; switched off here, so it is unavailable.
	if got := byID["claude"]; got.Login != "disabled" || got.Activation != "unavailable" {
		t.Errorf("claude row = %+v", got)
	}
	if got := byID["alpha"]; got.Kind != "custom" || got.Label != "Alpha" ||
		got.Login != "disabled" || got.Activation != "restart_required" {
		t.Errorf("alpha row = %+v", got)
	}
	// Faces follow the same capability rule the request path uses: the
	// built-ins serve all three (claude has no responses face), and a custom
	// provider gets chat unless it is configured for the chat passthru.
	if got := strings.Join(byID["codex"].Faces, ","); got != "chat,responses,messages" {
		t.Errorf("codex faces = %s", got)
	}
	if got := strings.Join(byID["claude"].Faces, ","); got != "chat,messages" {
		t.Errorf("claude faces = %s", got)
	}
	if got := strings.Join(byID["alpha"].Faces, ","); got != "chat" {
		t.Errorf("custom faces = %s", got)
	}
	// The directory is not a credential surface: no base URL, key or auth
	// file path leaves it.
	for _, secret := range []string{"api_key", "auth_file", "sk-", "https://alpha.example"} {
		if strings.Contains(body, secret) {
			t.Errorf("directory leaked %q: %s", secret, body)
		}
	}
}

func TestProviderDirectoryActiveAfterClientRegistered(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		enabled := true
		c.Providers.Codex.Enabled = &enabled
		c.CustomProviders = map[string]config.CustomProvider{
			"acme": {Label: "Acme", BaseURL: "https://api.acme.example/v1"},
		}
	}, func(c *config.Config, dataDir string) map[string]provider.Provider {
		return map[string]provider.Provider{
			"codex": codex.New(c.Providers.Codex, dataDir),
			"acme":  custom.New("acme", c.CustomProviders["acme"], dataDir),
		}
	})
	code, body := auditCall(t, h.srv, "GET", "/api/admin/providers", "")
	if code != 200 {
		t.Fatalf("providers: %d %s", code, body)
	}
	var out struct {
		Providers []providerInfo `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]providerInfo{}
	for _, p := range out.Providers {
		byID[p.ID] = p
	}
	if got := byID["codex"]; got.Login != "device" || got.Activation != "active" {
		t.Errorf("active codex row = %+v", got)
	}
	if got := byID["acme"]; got.Login != "key" || got.Activation != "active" {
		t.Errorf("active custom row = %+v", got)
	}
}

func TestCustomProviderCreateSuccess(t *testing.T) {
	fake := &fakeCustomClient{
		models: []provider.Model{{ID: "m1"}, {ID: "m2"}, {ID: "m3"}},
	}
	h := newCustomAdminHarness(t, nil, nil)
	fake.authPath = filepath.Join(h.dataDir, "acme.json")
	withFakeCustomClient(t, fake)

	code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
		customCreateBody("acme", "Acme", "https://api.acme.example/v1/", "sk-test",
			"m1", "m1", "m2", "m3"))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	reply := decodeCreateReply(t, body)
	if reply.ID != "acme" || reply.AccountID != "acme" || reply.ModelCount != 3 {
		t.Errorf("reply = %+v", reply)
	}
	if reply.Activation != "restart_required" {
		t.Errorf("activation = %q, want restart_required", reply.Activation)
	}
	if len(reply.RestartReasons) != 1 || reply.RestartReasons[0] != "providers" {
		t.Errorf("restart_reasons = %v, want [providers]", reply.RestartReasons)
	}
	if fake.probeCount() != 1 || fake.gotKey != "sk-test" || fake.gotID != "acme" {
		t.Errorf("probe = count %d key %q id %q", fake.probeCount(), fake.gotKey, fake.gotID)
	}
	if fake.gotDef.BaseURL != "https://api.acme.example/v1" {
		t.Errorf("probed base = %q (trailing slash not normalized)", fake.gotDef.BaseURL)
	}

	disk, err := config.Load(h.mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	def, ok := disk.CustomProviders["acme"]
	if !ok {
		t.Fatalf("provider not written: %+v", disk.CustomProviders)
	}
	if def.Label != "Acme" || def.BaseURL != "https://api.acme.example/v1" ||
		def.Auth != config.CustomProviderAuthBearer {
		t.Errorf("stored definition = %+v", def)
	}
	acct, ok := disk.AccountByID("acme")
	if !ok {
		t.Fatalf("account not written: %+v", disk.Accounts)
	}
	if acct.Provider != "acme" || acct.Label != "Acme" || acct.AuthFile == "" {
		t.Errorf("stored account = %+v", acct)
	}

	info, err := os.Stat(acct.AuthFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("auth file mode = %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(acct.AuthFile)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || !strings.Contains(string(raw), `"type": "acme"`) {
		t.Errorf("auth file shape = %s", raw)
	}

	// The provider definition is a settings section and the first account is
	// its own durable object: two records for one revision.
	changes := h.capture.adminChanges()
	objects := map[string]bool{}
	for _, ev := range changes {
		objects[ev.attrs["object"].(string)] = true
	}
	if !objects["settings"] || !objects["account"] {
		t.Errorf("audit objects = %v, want settings and account", objects)
	}
}

func TestCustomProviderCreateValidation(t *testing.T) {
	fake := &fakeCustomClient{models: []provider.Model{{ID: "m1"}}}
	h := newCustomAdminHarness(t, nil, nil)
	fake.authPath = filepath.Join(h.dataDir, "x.json")
	withFakeCustomClient(t, fake)

	cases := []struct {
		name string
		body string
	}{
		{"bad id", customCreateBody("Acme!", "Acme", "https://api.acme.example/v1", "k")},
		{"reserved id", customCreateBody("codex", "Codex", "https://api.acme.example/v1", "k")},
		{"plain http", customCreateBody("acme", "Acme", "http://api.acme.example/v1", "k")},
		{"loopback host", customCreateBody("acme", "Acme", "https://127.0.0.1/v1", "k")},
		{"empty key", customCreateBody("acme", "Acme", "https://api.acme.example/v1", "")},
		{"bad model id", customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k", "ok", "bad\nmodel")},
		{"unknown field", `{"id":"acme","label":"Acme","base_url":"https://api.acme.example/v1","api_key":"k","extra":1}`},
		{"trailing data", customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k") + `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom", tc.body)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d (%s), want 400", code, body)
			}
		})
	}
	if fake.probeCount() != 0 {
		t.Errorf("invalid bodies reached the upstream: %d probes", fake.probeCount())
	}
	disk, err := config.Load(h.mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.CustomProviders) != 0 || len(disk.Accounts) != 0 {
		t.Errorf("validation failure wrote config: %+v", disk)
	}
}

func TestCustomProviderCreateConflicts(t *testing.T) {
	fake := &fakeCustomClient{models: []provider.Model{{ID: "m1"}}}
	h := newCustomAdminHarness(t, func(c *config.Config) {
		c.CustomProviders = map[string]config.CustomProvider{
			"taken": {Label: "Taken", BaseURL: "https://taken.example/v1"},
		}
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "account-only",
			Provider: "codex",
			Label:    "acct",
			AuthFile: filepath.Join(c.DataDir, "codex.json"),
		})
	}, nil)
	fake.authPath = filepath.Join(h.dataDir, "acme.json")
	withFakeCustomClient(t, fake)

	for _, id := range []string{"taken", "account-only"} {
		code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
			customCreateBody(id, "Clash", "https://api.acme.example/v1", "k"))
		if code != http.StatusConflict {
			t.Fatalf("%s: status = %d (%s), want 409", id, code, body)
		}
	}

	// A leftover staged file is a conflict too: exclusive creation must not
	// silently overwrite an existing credential.
	leftover := filepath.Join(h.dataDir, "leftover.json")
	if err := os.WriteFile(leftover, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.authPath = leftover
	code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
		customCreateBody("leftover", "Leftover", "https://api.acme.example/v1", "k"))
	if code != http.StatusConflict {
		t.Fatalf("leftover: status = %d (%s), want 409", code, body)
	}
	// The two already-known ids answer 409 from the snapshot pre-check,
	// before any network work; only the leftover file reaches the probe and
	// then loses the exclusive-create race.
	if fake.probeCount() != 1 {
		t.Errorf("probes = %d, want 1 (leftover only)", fake.probeCount())
	}
}

func TestCustomProviderCreateUpstreamRejection(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"status", &provider.StatusError{Code: http.StatusUnauthorized}},
		{"private destination", errors.New("custom: dial tcp: private or reserved destination")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCustomClient{err: tc.err}
			h := newCustomAdminHarness(t, nil, nil)
			fake.authPath = filepath.Join(h.dataDir, "acme.json")
			withFakeCustomClient(t, fake)

			code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
				customCreateBody("acme", "Acme", "https://api.acme.example/v1", "bad-key"))
			if code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d (%s), want 422", code, body)
			}
			if fake.probeCount() != 1 {
				t.Errorf("probes = %d, want 1", fake.probeCount())
			}
			disk, err := config.Load(h.mgr.Path())
			if err != nil {
				t.Fatal(err)
			}
			if len(disk.CustomProviders) != 0 || len(disk.Accounts) != 0 {
				t.Errorf("rejection wrote config: %+v", disk)
			}
			if _, err := os.Stat(fake.authPath); !os.IsNotExist(err) {
				t.Errorf("rejection left a staged auth file: %v", err)
			}
		})
	}
}

func TestCustomProviderCreateConfigFailureCleansStagedAuth(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "cfg")
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	path := filepath.Join(cfgDir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	capture := &auditCapture{}
	logger := newTestLoggerForAudit(capture)
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Config: mgr, Logger: logger})
	authPath := filepath.Join(dataDir, "acme.json")
	withFakeCustomClient(t, &fakeCustomClient{
		authPath: authPath,
		models:   []provider.Model{{ID: "m1"}},
	})

	// Replace the config file with a directory: the credential stages fine
	// under dataDir, but the config revision cannot back up or save.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	code, body := auditCall(t, srv, "POST", "/api/admin/providers/custom",
		customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k"))
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d (%s), want 500", code, body)
	}
	if _, err := os.Stat(authPath); !os.IsNotExist(err) {
		t.Fatalf("failed edit left the staged auth file: %v", err)
	}
	if len(mgr.Current().Accounts) != 0 || len(mgr.Current().CustomProviders) != 0 {
		t.Errorf("failed edit changed the snapshot: %+v", mgr.Current())
	}
}

func TestCustomProviderCreateConcurrentDuplicate(t *testing.T) {
	h := newCustomAdminHarness(t, nil, nil)
	withFakeCustomClient(t, &fakeCustomClient{
		authPath: filepath.Join(h.dataDir, "acme.json"),
		models:   []provider.Model{{ID: "m1"}},
	})
	body := customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k")

	type result struct {
		code int
		body string
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each request gets its own recorder; the handler and manager are
			// safe for concurrent use.
			req := httptest.NewRequest("POST", "/api/admin/providers/custom", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.srv.handler.ServeHTTP(rec, req)
			results <- result{rec.Code, rec.Body.String()}
		}()
	}
	wg.Wait()
	close(results)
	created, conflicts := 0, 0
	for r := range results {
		switch r.code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected status %d (%s)", r.code, r.body)
		}
	}
	if created != 1 || conflicts != 1 {
		t.Fatalf("created=%d conflicts=%d, want 1 and 1", created, conflicts)
	}
	disk, err := config.Load(h.mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.CustomProviders) != 1 || len(disk.Accounts) != 1 {
		t.Errorf("stored = %d providers %d accounts, want 1 and 1", len(disk.CustomProviders), len(disk.Accounts))
	}
}

func TestCustomProviderPendingThenActiveAfterRestart(t *testing.T) {
	h := newCustomAdminHarness(t, nil, nil)
	withFakeCustomClient(t, &fakeCustomClient{
		authPath: filepath.Join(h.dataDir, "acme.json"),
		models:   []provider.Model{{ID: "m1"}},
	})
	code, body := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
		customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k"))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}

	// Rebuild the server exactly as a restart would: the provider now has a
	// live client, so the same directory says active and login "key".
	logger := newTestLoggerForAudit(&auditCapture{})
	restarted := New(Options{
		Config: h.mgr,
		Pool:   pool.New(h.mgr, nil, logger),
		Providers: map[string]provider.Provider{
			"acme": custom.New("acme", h.mgr.Current().CustomProviders["acme"], h.dataDir),
		},
		Logger: logger,
	})
	code, body = auditCall(t, restarted, "GET", "/api/admin/providers", "")
	if code != 200 {
		t.Fatalf("providers: %d %s", code, body)
	}
	var out struct {
		Providers []providerInfo `json:"providers"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range out.Providers {
		if p.ID != "acme" {
			continue
		}
		found = true
		if p.Activation != "active" || p.Login != "key" {
			t.Errorf("restarted row = %+v", p)
		}
	}
	if !found {
		t.Fatal("custom provider missing after restart")
	}
}

func TestAccountDTOMetadataForCustomProvider(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		c.CustomProviders = map[string]config.CustomProvider{
			"acme": {Label: "Acme Labs", BaseURL: "https://api.acme.example/v1"},
		}
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "acme",
			Provider: "acme",
			Label:    "primary",
			AuthFile: filepath.Join(c.DataDir, "acme.json"),
		})
	}, func(c *config.Config, dataDir string) map[string]provider.Provider {
		return map[string]provider.Provider{
			"acme": custom.New("acme", c.CustomProviders["acme"], dataDir),
		}
	})
	code, body := auditCall(t, h.srv, "GET", "/api/admin/accounts", "")
	if code != 200 {
		t.Fatalf("accounts: %d %s", code, body)
	}
	var out struct {
		Accounts []accountDTO `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Accounts) != 1 {
		t.Fatalf("accounts = %d, want 1", len(out.Accounts))
	}
	a := out.Accounts[0]
	if a.ProviderLabel != "Acme Labs" || a.ProviderKind != "custom" || a.Activation != "active" {
		t.Errorf("custom account metadata = %+v", a)
	}
	if a.BaseHost != "api.acme.example" || a.QuotaMode != "none" {
		t.Errorf("custom account host/quota = %q/%q", a.BaseHost, a.QuotaMode)
	}
}

func TestManagementAuthFilesIncludeCustomAccount(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: auth.HashKey("raw-key")}}
		c.CustomProviders = map[string]config.CustomProvider{
			"acme": {Label: "Acme", BaseURL: "https://api.acme.example/v1"},
		}
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "acme",
			Provider: "acme",
			Label:    "primary",
			AuthFile: filepath.Join(c.DataDir, "acme.json"),
		})
	}, func(c *config.Config, dataDir string) map[string]provider.Provider {
		return map[string]provider.Provider{
			"acme": custom.New("acme", c.CustomProviders["acme"], dataDir),
		}
	})

	req := httptest.NewRequest("GET", "/v0/management/auth-files", nil)
	req.Header.Set("Authorization", "Bearer raw-key")
	rec := httptest.NewRecorder()
	h.srv.handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("auth-files: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Files []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range out.Files {
		if f.ID == "acme" && f.Provider == "acme" {
			found = true
		}
	}
	if !found {
		t.Errorf("custom identity row missing: %+v", out.Files)
	}
}

func TestLoginUnavailableProviderIsRefused(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		disabled := false
		c.Providers.Claude.Enabled = &disabled // on by default; off makes it unavailable
		c.CustomProviders = map[string]config.CustomProvider{
			"pending": {Label: "Pending", BaseURL: "https://pending.example/v1"},
		}
	}, func(_ *config.Config, _ string) map[string]provider.Provider {
		return map[string]provider.Provider{} // no live clients at all
	})

	cases := []struct {
		provider string
		want     string
	}{
		{"claude", "Provider unavailable in this configuration"},
		{"pending", "recorded but not active yet"},
	}
	for _, tc := range cases {
		code, body := auditCall(t, h.srv, "POST", "/api/admin/accounts/login/start",
			`{"provider":"`+tc.provider+`"}`)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d (%s), want 400", tc.provider, code, body)
		}
		if !strings.Contains(body, tc.want) {
			t.Errorf("%s: body = %s, want %q", tc.provider, body, tc.want)
		}
	}

	// The pasted-key path applies the same eligibility rule.
	code, body := auditCall(t, h.srv, "POST", "/api/admin/accounts/key",
		`{"provider":"claude","key":"sk-test"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "Provider unavailable in this configuration") {
		t.Errorf("key login: %d %s", code, body)
	}
}

// Ensure the create endpoint rejects an unauthenticated caller once a
// password exists: it is inside the admin guard like every other mutation.
func TestCustomProviderCreateRequiresSession(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		c.Admin.PasswordHash = "$2a$10$not-a-real-hash"
	}, nil)
	code, _ := auditCall(t, h.srv, "POST", "/api/admin/providers/custom",
		customCreateBody("acme", "Acme", "https://api.acme.example/v1", "k"))
	if code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", code)
	}
}

// TestManagementCustomAPICallDenied: a custom identity appears in
// auth-files, but api-call stays whitelist-only and provider-matched, so a
// custom account can never relay a built-in usage endpoint.
func TestManagementCustomAPICallDenied(t *testing.T) {
	h := newCustomAdminHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: auth.HashKey("raw-key")}}
		c.CustomProviders = map[string]config.CustomProvider{
			"acme": {Label: "Acme", BaseURL: "https://api.acme.example/v1"},
		}
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "acme",
			Provider: "acme",
			Label:    "primary",
			AuthFile: filepath.Join(c.DataDir, "acme.json"),
		})
	}, func(c *config.Config, dataDir string) map[string]provider.Provider {
		return map[string]provider.Provider{
			"acme": custom.New("acme", c.CustomProviders["acme"], dataDir),
		}
	})

	req := httptest.NewRequest("POST", "/v0/management/api-call",
		strings.NewReader(`{"auth_index":"acme","method":"GET","url":"https://chatgpt.com/backend-api/wham/usage"}`))
	req.Header.Set("Authorization", "Bearer raw-key")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.srv.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("api-call status = %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "url not allowed for acme account") {
		t.Errorf("api-call body = %s", rec.Body.String())
	}
}
