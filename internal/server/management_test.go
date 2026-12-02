package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/server"
)

// mgmtHarness builds a mixed pool — codex (full meta, bare meta, paused)
// plus claude — behind one consumer key, the exact shape the T3
// management surface talks to.
type mgmtHarness struct {
	srv  *httptest.Server
	pool *pool.Pool
	fake *fakeUpstream
}

const mgmtRawKey = "sk-hangar-mgmt-test"

func newMgmtHarness(t *testing.T, mutate func(*config.Config)) *mgmtHarness {
	t.Helper()
	upstream := newFakeUpstream(t)
	dir := t.TempDir()

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	paused := false
	cfg.Accounts = []config.Account{
		{ID: "codex-1", Provider: "codex", Label: "work", AuthFile: filepath.Join(dir, "data", "codex-1.json")},
		{ID: "codex-2", Provider: "codex", Label: "side", AuthFile: filepath.Join(dir, "data", "codex-2.json"), Enabled: &paused},
		{ID: "codex-3", Provider: "codex", Label: "bare", AuthFile: filepath.Join(dir, "data", "codex-3.json")},
		{ID: "claude-1", Provider: "claude", Label: "claude", AuthFile: filepath.Join(dir, "data", "claude-1.json")},
	}
	// Both providers point at the fake upstream so nothing in these tests
	// can ever reach the real chatgpt.com / api.anthropic.com.
	cfg.Providers.Codex.BaseURL = upstream.srv.URL
	cfg.Providers.Codex.AuthBaseURL = upstream.srv.URL
	cfg.Providers.Claude.BaseURL = upstream.srv.URL
	cfg.APIKeys = []config.APIKey{{Name: "mgmt", KeyHash: auth.HashKey(mgmtRawKey)}}
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, acct := range cfg.Accounts {
		switch acct.ID {
		case "codex-1":
			saveCodexToken(t, acct.AuthFile, "tok-codex-1", "acc-123", "x@y.z", "plus")
		case "codex-2":
			saveCodexToken(t, acct.AuthFile, "tok-codex-2", "acc-456", "side@y.z", "pro")
		case "codex-3":
			saveCodexToken(t, acct.AuthFile, "tok-codex-3", "", "", "")
		case "claude-1":
			if err := claude.SaveToken(acct.AuthFile, &claude.Token{
				AccessToken:  "tok-claude-1",
				RefreshToken: "refresh-claude-1",
				Email:        "c@y.z",
				PlanType:     "pro",
				ExpiresAt:    time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
		}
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
		"codex":  codex.New(cfg.Providers.Codex, cfg.DataDir),
		"claude": claude.New(cfg.Providers.Claude, cfg.DataDir),
	}
	p := pool.New(mgr, providers, logger)
	s := server.New(server.Options{Config: mgr, Pool: p, Providers: providers, Version: "test-1", Logger: logger})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &mgmtHarness{srv: hs, pool: p, fake: upstream}
}

func saveCodexToken(t *testing.T, path, access, accountID, email, plan string) {
	t.Helper()
	if err := codex.SaveToken(path, &codex.Token{
		AccessToken:  access,
		RefreshToken: "refresh-" + access,
		AccountID:    accountID,
		Email:        email,
		PlanType:     plan,
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
}

// mgmtCall fires one request at the management group with optional key.
func mgmtCall(t *testing.T, method, url, key, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestManagementAuthRequiresKey(t *testing.T) {
	h := newMgmtHarness(t, nil)
	base := h.srv.URL + "/v0/management/auth-files"

	if code, _ := mgmtCall(t, "GET", base, "", ""); code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", code)
	}
	if code, _ := mgmtCall(t, "GET", base, "garbage-key", ""); code != http.StatusUnauthorized {
		t.Fatalf("garbage key: %d, want 401", code)
	}
	if code, _ := mgmtCall(t, "GET", base, mgmtRawKey, ""); code != http.StatusOK {
		t.Fatalf("valid key: %d, want 200", code)
	}

	// Lab mode (no keys configured) keeps the group open, same rule as
	// the /v1/* faces.
	h2 := newMgmtHarness(t, func(c *config.Config) { c.APIKeys = nil })
	if code, _ := mgmtCall(t, "GET", h2.srv.URL+"/v0/management/auth-files", "", ""); code != http.StatusOK {
		t.Fatalf("lab mode: %d, want 200", code)
	}
}

func TestManagementAuthFilesShape(t *testing.T) {
	h := newMgmtHarness(t, nil)
	code, raw := mgmtCall(t, "GET", h.srv.URL+"/v0/management/auth-files", mgmtRawKey, "")
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}

	var out struct {
		Files []map[string]any `json:"files"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 3 {
		t.Fatalf("files = %d (%v), want 3 (paused codex-2 filtered)", len(out.Files), out.Files)
	}

	byID := map[string]map[string]any{}
	for _, f := range out.Files {
		byID[f["id"].(string)] = f
	}

	// Full-meta codex entry: the exact fields t3 groups and redeems by.
	c1 := byID["codex-1"]
	if c1["auth_index"] != "codex-1" || c1["provider"] != "codex" || c1["email"] != "x@y.z" {
		t.Errorf("codex-1 entry = %v", c1)
	}
	idToken, ok := c1["id_token"].(map[string]any)
	if !ok {
		t.Fatalf("codex-1 id_token missing: %v", c1)
	}
	if idToken["chatgpt_account_id"] != "acc-123" || idToken["plan_type"] != "plus" || idToken["chatgpt_plan_type"] != "plus" {
		t.Errorf("codex-1 id_token = %v", idToken)
	}
	if _, present := c1["disabled"]; present {
		t.Errorf("active account must not carry disabled: %v", c1)
	}

	// Bare codex entry: optional fields genuinely optional (absent keys,
	// not empty strings).
	c3 := byID["codex-3"]
	if _, present := c3["email"]; present {
		t.Errorf("codex-3 email should be absent: %v", c3)
	}
	if _, present := c3["id_token"]; present {
		t.Errorf("codex-3 id_token should be absent: %v", c3)
	}

	// Claude account appears alongside codex, no openai-style id_token.
	cl := byID["claude-1"]
	if cl["provider"] != "claude" || cl["email"] != "c@y.z" {
		t.Errorf("claude-1 entry = %v", cl)
	}
	if _, present := cl["id_token"]; present {
		t.Errorf("claude-1 id_token should be absent: %v", cl)
	}

	// Paused account never listed.
	if strings.Contains(raw, "codex-2") || strings.Contains(raw, "acc-456") {
		t.Errorf("paused account leaked into auth-files: %s", raw)
	}
}

func TestManagementAPICallGating(t *testing.T) {
	h := newMgmtHarness(t, nil)
	base := h.srv.URL + "/v0/management/api-call"

	call := func(url, method, authIndex string) (int, string) {
		body := `{"auth_index":"` + authIndex + `","method":"` + method + `","url":"` + url + `"}`
		return mgmtCall(t, "POST", base, mgmtRawKey, body)
	}

	// Not whitelisted -> 403 from hangar, nothing leaves the box.
	for _, tc := range []struct{ url, method string }{
		{"https://evil.example/steal", "GET"},
		{"http://chatgpt.com/backend-api/wham/usage", "GET"},                             // non-https
		{"https://chatgpt.com/backend-api/wham/usage/extra", "GET"},                      // path drift
		{"https://chatgpt.com/backend-api/wham/usage?x=1", "GET"},                        // query surprise
		{"https://chatgpt.com.evil.example/backend-api/wham/usage", "GET"},               // look-alike host
		{"https://chatgpt.com/backend-api/codex/responses", "POST"},                      // other backend path
		{"https://chatgpt.com/backend-api/wham/usage", "POST"},                           // wrong method
		{"https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume", "GET"}, // wrong method
	} {
		if code, body := call(tc.url, tc.method, "codex-1"); code != http.StatusForbidden {
			t.Errorf("api-call %s %s: %d %s, want 403", tc.method, tc.url, code, body)
		}
	}

	// Whitelisted URL but unknown / paused handle -> 404.
	if code, _ := call("https://chatgpt.com/backend-api/wham/usage", "GET", "nope"); code != http.StatusNotFound {
		t.Errorf("unknown auth_index: %d, want 404", code)
	}
	if code, _ := call("https://chatgpt.com/backend-api/wham/usage", "GET", "codex-2"); code != http.StatusNotFound {
		t.Errorf("paused auth_index: %d, want 404", code)
	}

	// Key auth still applies to api-call.
	if code, _ := mgmtCall(t, "POST", base, "", `{"auth_index":"codex-1","method":"GET","url":"https://chatgpt.com/backend-api/wham/usage"}`); code != http.StatusUnauthorized {
		t.Errorf("api-call without key: %d, want 401", code)
	}
	// Malformed envelope -> 400.
	if code, _ := mgmtCall(t, "POST", base, mgmtRawKey, `{not json`); code != http.StatusBadRequest {
		t.Errorf("invalid body: %d, want 400", code)
	}
	// Malformed data payload -> 400.
	if code, _ := mgmtCall(t, "POST", base, mgmtRawKey,
		`{"auth_index":"codex-1","method":"POST","url":"https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume","data":{bad}}`); code != http.StatusBadRequest {
		t.Errorf("invalid data: %d, want 400", code)
	}
}

func TestManagementResetQuota(t *testing.T) {
	h := newMgmtHarness(t, nil)
	base := h.srv.URL + "/v0/management/reset-quota"

	// No cooldown yet: reset is a safe no-op with the envelope shape.
	code, raw := mgmtCall(t, "POST", base, mgmtRawKey, `{"auth_index":"codex-3"}`)
	if code != http.StatusOK {
		t.Fatalf("no-op reset: %d %s", code, raw)
	}
	if strings.TrimSpace(raw) != `{"status_code":200,"body":"{}"}` {
		t.Fatalf("reset envelope = %s", raw)
	}

	// Bench codex-3 the real way: a 429 through /v1 puts it in cooldown.
	h.fake.setBehavior("tok-codex-3", behave429)
	h.postChatKey(t, mgmtRawKey)
	if hp := h.pool.Health(); hp.CooldownAccounts != 1 {
		t.Fatalf("cooldown accounts after 429 = %d, want 1", hp.CooldownAccounts)
	}

	code, raw = mgmtCall(t, "POST", base, mgmtRawKey, `{"auth_index":"codex-3"}`)
	if code != http.StatusOK {
		t.Fatalf("reset after 429: %d %s", code, raw)
	}
	if hp := h.pool.Health(); hp.CooldownAccounts != 0 {
		t.Fatalf("cooldown accounts after reset = %d, want 0", hp.CooldownAccounts)
	}

	// Unknown handle -> 404; without a key -> 401.
	if code, _ := mgmtCall(t, "POST", base, mgmtRawKey, `{"auth_index":"nope"}`); code != http.StatusNotFound {
		t.Errorf("unknown auth_index reset: %d, want 404", code)
	}
	if code, _ := mgmtCall(t, "POST", base, "", `{"auth_index":"codex-3"}`); code != http.StatusUnauthorized {
		t.Errorf("reset without key: %d, want 401", code)
	}
}

// postChatKey drives one chat completion through the /v1 face with the
// management consumer key (the 429 seeding path for reset-quota tests).
func (h *mgmtHarness) postChatKey(t *testing.T, key string) {
	t.Helper()
	req, err := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
}
