package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// fakeCodexBackend emulates the auth + backend surfaces Hangar talks to.
type fakeCodexBackend struct {
	srv *httptest.Server

	mu sync.Mutex
	// device flow state
	deviceApproved bool
	pendingPolls   int
	// token generations
	accessToken  string
	refreshToken string
	refreshCount int
	exchangeSeen map[string]string // grant_type -> key fields
	lastAuth     string            // last Authorization header seen on /responses
	lastBody     map[string]any    // last /responses body
	lastHeaders  http.Header
}

func newFakeBackend(t *testing.T) *fakeCodexBackend {
	t.Helper()
	fb := &fakeCodexBackend{
		accessToken:  "access-1",
		refreshToken: "refresh-1",
		exchangeSeen: make(map[string]string),
	}
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/accounts/deviceauth/usercode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ClientID string `json:"client_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ClientID == "" {
			http.Error(w, "missing client_id", http.StatusBadRequest)
			return
		}
		writeJSON(t, w, map[string]any{"device_auth_id": "dev_auth_1", "user_code": "ABCD-EFGH", "interval": 1})
	})

	mux.HandleFunc("POST /api/accounts/deviceauth/token", func(w http.ResponseWriter, r *http.Request) {
		fb.mu.Lock()
		approved := fb.deviceApproved
		if !approved {
			fb.pendingPolls++
		}
		fb.mu.Unlock()
		if !approved {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			return
		}
		writeJSON(t, w, map[string]any{
			"authorization_code": "ac_1",
			"code_verifier":      "verifier_1",
		})
	})

	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grant := r.PostFormValue("grant_type")
		fb.mu.Lock()
		defer fb.mu.Unlock()
		switch grant {
		case "authorization_code":
			fb.exchangeSeen[grant] = r.PostFormValue("code") + "|" + r.PostFormValue("code_verifier") + "|" + r.PostFormValue("redirect_uri")
			fb.writeTokens(w)
		case "refresh_token":
			fb.refreshCount++
			if r.PostFormValue("refresh_token") != fb.refreshToken {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			fb.accessToken = fmtSprintf("access-%d", fb.refreshCount+1)
			fb.refreshToken = fmtSprintf("refresh-%d", fb.refreshCount+1)
			fb.writeTokens(w)
		default:
			http.Error(w, "unknown grant", http.StatusBadRequest)
		}
	})

	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fb.currentAccess() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("client_version") == "" {
			t.Errorf("models request missing client_version")
		}
		writeJSON(t, w, map[string]any{"models": []any{
			map[string]any{"slug": "gpt-5.5", "visibility": "list"},
			map[string]any{"slug": "gpt-5.5-codex", "visibility": "list"},
		}})
	})

	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		fb.mu.Lock()
		fb.lastAuth = r.Header.Get("Authorization")
		fb.lastHeaders = r.Header.Clone()
		fb.lastBody = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&fb.lastBody)
		fb.mu.Unlock()

		if r.Header.Get("chatgpt-account-id") != "acct_123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fixture, err := os.ReadFile(filepath.Join("testdata", "sse_text.txt"))
		if err != nil {
			t.Errorf("fixture: %v", err)
			return
		}
		_, _ = w.Write(fixture)
	})

	fb.srv = httptest.NewServer(mux)
	t.Cleanup(fb.srv.Close)
	return fb
}

func fmtSprintf(format string, a ...any) string { return fmt.Sprintf(format, a...) }

func (fb *fakeCodexBackend) currentAccess() string {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	return fb.accessToken
}

func (fb *fakeCodexBackend) writeTokens(w http.ResponseWriter) {
	idToken := craftIDToken(map[string]any{
		"email": "pilot@hangar.dev",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct_123",
			"chatgpt_plan_type":  "plus",
		},
	})
	writeJSON(nil, w, map[string]any{
		"access_token":  fb.accessToken,
		"refresh_token": fb.refreshToken,
		"id_token":      idToken,
		"token_type":    "bearer",
		"expires_in":    3600,
	})
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// craftIDToken builds an unsigned JWT (header.payload.sig); claims parsing
// never verifies signatures.
func craftIDToken(claims map[string]any) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload, _ := json.Marshal(claims)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-signature"))
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + sig
}

// captureUI records what the login showed to the human.
type captureUI struct {
	url  string
	code string
}

func (u *captureUI) DeviceCode(verificationURL, userCode string) error {
	u.url = verificationURL
	u.code = userCode
	return nil
}
func (u *captureUI) Progress(string) {}

func newTestClient(t *testing.T, fb *fakeCodexBackend) (*Client, string) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := config.CodexSettings{
		BaseURL:     fb.srv.URL,
		AuthBaseURL: fb.srv.URL,
	}
	return New(cfg, dataDir), dataDir
}

func TestDeviceLoginFlow(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)

	// Approve the device code shortly after the login starts.
	go func() {
		time.Sleep(150 * time.Millisecond)
		fb.mu.Lock()
		fb.deviceApproved = true
		fb.mu.Unlock()
	}()

	ui := &captureUI{}
	res, err := client.Login(context.Background(), ui, provider.LoginOptions{Label: "Hangar Test"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if ui.url != "https://auth.openai.com/codex/device" {
		t.Errorf("verification URL shown = %q", ui.url)
	}
	if ui.code != "ABCD-EFGH" {
		t.Errorf("user code shown = %q", ui.code)
	}
	if res.Provider != "codex" || res.Email != "pilot@hangar.dev" || res.PlanType != "plus" {
		t.Errorf("login result = %+v", res)
	}
	if !strings.HasPrefix(res.ID, "codex-pilot") {
		t.Errorf("account id = %q", res.ID)
	}
	if !strings.HasPrefix(res.AuthFile, dataDir) {
		t.Errorf("auth file = %q, want under %q", res.AuthFile, dataDir)
	}

	tok, err := LoadToken(res.AuthFile)
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	if tok.AccessToken != "access-1" || tok.RefreshToken != "refresh-1" {
		t.Errorf("persisted tokens = %+v", tok)
	}
	if tok.AccountID != "acct_123" {
		t.Errorf("account id from jwt = %q", tok.AccountID)
	}
	if !tok.ExpiresAt.After(time.Now()) {
		t.Errorf("expiry = %v", tok.ExpiresAt)
	}

	fb.mu.Lock()
	exchange := fb.exchangeSeen["authorization_code"]
	headers := fb.lastHeaders
	fb.mu.Unlock()
	_ = headers
	if !strings.Contains(exchange, "ac_1|verifier_1|https://auth.openai.com/deviceauth/callback") {
		t.Errorf("token exchange params = %q", exchange)
	}
}

func TestDeviceLoginPollsUntilApproved(t *testing.T) {
	fb := newFakeBackend(t)
	client, _ := newTestClient(t, fb)

	// approve after a short wait so at least one poll comes back pending
	go func() {
		time.Sleep(100 * time.Millisecond)
		fb.mu.Lock()
		fb.deviceApproved = true
		fb.mu.Unlock()
	}()

	ui := &captureUI{}
	res, err := client.Login(context.Background(), ui, provider.LoginOptions{})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if res.Email != "pilot@hangar.dev" {
		t.Errorf("res = %+v", res)
	}
	fb.mu.Lock()
	pending := fb.pendingPolls
	fb.mu.Unlock()
	if pending < 1 {
		t.Errorf("login succeeded without any pending poll (pending=%d)", pending)
	}
}

func TestRefreshBeforeExpiry(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)

	// Seed an already-expired token file.
	authFile := filepath.Join(dataDir, "codex-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	acct := provider.Account{ID: "pilot", Provider: "codex", AuthFile: authFile}
	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "gpt-5.5",
		Stream: true,
		Body:   []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)

	fb.mu.Lock()
	refreshes := fb.refreshCount
	lastAuth := fb.lastAuth
	fb.mu.Unlock()
	if refreshes != 1 {
		t.Errorf("refresh count = %d, want 1", refreshes)
	}
	if lastAuth != "Bearer access-2" {
		t.Errorf("upstream Authorization = %q", lastAuth)
	}

	// The refreshed token must be persisted back to disk.
	tok, err := LoadToken(authFile)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "access-2" {
		t.Errorf("persisted access token = %q, want access-2", tok.AccessToken)
	}
	if tok.RefreshToken != "refresh-2" {
		t.Errorf("persisted refresh token = %q, want rotated refresh-2", tok.RefreshToken)
	}
}

func TestRefreshInvalidGrant(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)

	authFile := filepath.Join(dataDir, "codex-bad.json")
	_ = SaveToken(authFile, &Token{
		AccessToken:  "stale",
		RefreshToken: "wrong-refresh-token",
		AccountID:    "acct_123",
		ExpiresAt:    time.Now().Add(-time.Minute),
	})
	acct := provider.Account{ID: "bad", Provider: "codex", AuthFile: authFile}
	_, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:  provider.FaceChatCompletions,
		Model: "gpt-5.5",
		Body:  []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err == nil {
		t.Fatal("expected refresh failure")
	}
	se := statusErrorOf(t, err)
	if se == nil || se.Code != http.StatusBadRequest {
		t.Fatalf("err = %v, want 400 StatusError", err)
	}
	if provider.Classify(err) != provider.ClassAuth {
		t.Errorf("invalid_grant classified %v, want ClassAuth", provider.Classify(err))
	}
}

func TestModels(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	models, err := client.Models(context.Background(), acct)
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gpt-5.5" {
		t.Fatalf("models = %+v", models)
	}
	if string(models[1].Raw) == "" {
		t.Error("raw model entry missing")
	}
}

// TestServesModelSeedIsBootstrapOnly pins the ownership rule: the built-in
// seed answers only until a listing has been seen. A live listing (or a
// snapshot restored at boot) is then exactly the ownership set, so a seed
// id the backend no longer serves stops claiming traffic, and a failed or
// empty read never drops the previous set.
func TestServesModelSeedIsBootstrapOnly(t *testing.T) {
	c := New(config.CodexSettings{}, t.TempDir())

	// Bootstrap: the seed answers, nothing else does.
	if !c.ServesModel("gpt-6.1-sol") || c.ServesModel("gpt-5.5") {
		t.Fatal("a fresh client does not answer from the seed")
	}

	// A restored snapshot supersedes the seed.
	c.RestoreCatalog([]string{"gpt-5.5", "gpt-6.3-astra"})
	if !c.ServesModel("gpt-5.5") || !c.ServesModel("gpt-6.3-astra") || c.ServesModel("gpt-6.1-sol") {
		t.Fatal("a restored catalog did not replace the seed")
	}

	// An empty live answer is not a catalog: the previous set stands.
	c.rememberCatalog(nil)
	if !c.ServesModel("gpt-5.5") {
		t.Fatal("an empty listing dropped the ownership set")
	}

	// A live listing replaces the set wholesale.
	c.rememberCatalog([]string{"gpt-5.5"})
	if !c.ServesModel("gpt-5.5") || c.ServesModel("gpt-6.3-astra") {
		t.Fatal("a live listing did not become the ownership set")
	}
	if c.ServesModel("") {
		t.Fatal("the empty model is owned")
	}
}

// TestModelsRefreshOwnershipSet drives the same rule through a live read.
func TestModelsRefreshOwnershipSet(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	if _, err := client.Models(context.Background(), acct); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"gpt-5.5", "gpt-5.5-codex"} {
		if !client.ServesModel(slug) {
			t.Errorf("live listing slug %q is not owned", slug)
		}
	}
	// The seed ids are absent from the live catalog: they stop claiming.
	if client.ServesModel("gpt-6.1-sol") || client.ServesModel("gpt-reserve") {
		t.Error("a seed id the live catalog does not list still claims ownership")
	}
}

func TestExecuteUpstreamHeaders(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "gpt-5.5",
		Stream: true,
		Header: http.Header{"Session-Id": []string{"sess-1"}},
		Body:   []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)

	fb.mu.Lock()
	h := fb.lastHeaders.Clone()
	fb.mu.Unlock()
	for _, tt := range []struct{ key, want string }{
		{"Authorization", "Bearer access-1"},
		{"Chatgpt-Account-Id", "acct_123"},
		{"Originator", "codex_cli_rs"},
		{"Openai-Beta", "responses=experimental"},
		{"Accept", "text/event-stream"},
		{"Session-Id", "sess-1"},
	} {
		if got := h.Get(tt.key); got != tt.want {
			t.Errorf("upstream header %q = %q, want %q", tt.key, got, tt.want)
		}
	}
	if ua := h.Get("User-Agent"); !strings.HasPrefix(ua, "codex_cli_rs/") {
		t.Errorf("user-agent = %q", ua)
	}
}

func TestExecuteChatStream(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "gpt-5.5",
		Stream: true,
		Body:   []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "text/event-stream" {
		t.Errorf("content type = %q", resp.ContentType)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `"chat.completion.chunk"`) {
		t.Errorf("stream lacks chat chunks: %s", body)
	}
	if !strings.Contains(string(body), "Hello") {
		t.Errorf("stream lacks content: %s", body)
	}
	if !strings.Contains(string(body), "data: [DONE]") {
		t.Errorf("stream lacks [DONE]: %s", body)
	}

	fb.mu.Lock()
	sent := fb.lastBody
	fb.mu.Unlock()
	if sent["stream"] != true {
		t.Errorf("upstream stream flag = %v", sent["stream"])
	}
	if sent["model"] != "gpt-5.5" {
		t.Errorf("upstream model = %v", sent["model"])
	}
}

func TestExecuteChatNonStream(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:  provider.FaceChatCompletions,
		Model: "gpt-5.5",
		Body:  []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "application/json" {
		t.Errorf("content type = %q", resp.ContentType)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["object"] != "chat.completion" {
		t.Errorf("object = %v", out["object"])
	}
	msg := out["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "Hello, world." {
		t.Errorf("content = %v", msg["content"])
	}
	// upstream still streamed
	fb.mu.Lock()
	sent := fb.lastBody
	fb.mu.Unlock()
	if sent["stream"] != true {
		t.Errorf("upstream stream flag = %v, want forced true", sent["stream"])
	}
}

func TestExecuteResponsesFace(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)
	acct := provider.Account{Provider: "codex", AuthFile: seedFreshToken(t, dataDir)}

	reqBody := `{"model":"gpt-5.5","input":"hello","stream":true}`

	resp, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceResponses,
		Model:  "gpt-5.5",
		Stream: true,
		Body:   []byte(reqBody),
	})
	if err != nil {
		t.Fatalf("Execute stream: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "response.output_text.delta") {
		t.Errorf("responses stream missing passthrough events: %s", body)
	}

	fb.mu.Lock()
	sent := fb.lastBody
	fb.mu.Unlock()
	if sent["input"] != "hello" {
		t.Fatalf("native input changed: %v", sent["input"])
	}
	if _, ok := sent["store"]; ok {
		t.Fatal("native store was invented")
	}
	if strings.Contains(string(body), "[DONE]") {
		t.Fatal("native stream gained DONE marker")
	}

}

func TestExecuteUpstreamErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		class  provider.ErrorClass
	}{
		{http.StatusTooManyRequests, provider.ClassQuota},
		{http.StatusUnauthorized, provider.ClassAuth},
		{http.StatusBadGateway, provider.ClassTransient},
		{http.StatusBadRequest, provider.ClassClient},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}))
		dataDir := t.TempDir()
		c := New(config.CodexSettings{BaseURL: srv.URL, AuthBaseURL: srv.URL}, dataDir)
		seed := seedFreshToken(t, dataDir)
		_, err := c.Execute(context.Background(), provider.Account{Provider: "codex", AuthFile: seed}, &provider.Request{
			Face:  provider.FaceChatCompletions,
			Model: "gpt-5.5",
			Body:  []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`),
		})
		if err == nil {
			t.Fatalf("status %d: expected error", tc.status)
		}
		if got := provider.Classify(err); got != tc.class {
			t.Errorf("status %d classified %v, want %v", tc.status, got, tc.class)
		}
		srv.Close()
	}
}

// seedFreshToken writes a long-lived token file and returns its path.
func seedFreshToken(t *testing.T, dataDir string) string {
	t.Helper()
	path := filepath.Join(dataDir, "codex-seed.json")
	if err := SaveToken(path, &Token{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

func statusErrorOf(t *testing.T, err error) *provider.StatusError {
	t.Helper()
	se, ok := err.(*provider.StatusError)
	if ok {
		return se
	}
	type unwrapper interface{ Unwrap() error }
	if u, ok := err.(unwrapper); ok {
		return statusErrorOf(t, u.Unwrap())
	}
	return nil
}

// TestAccessTokenReloadsOnDiskRewrite proves that rewriting an account's auth
// file on disk (e.g. out-of-process `hangar login codex` or an atomic save)
// invalidates the in-memory session cache immediately without a restart.
func TestAccessTokenReloadsOnDiskRewrite(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)

	authFile := filepath.Join(dataDir, "codex-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "access-dead-001",
		RefreshToken: "refresh-dead",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "codex-pilot", Provider: "codex", AuthFile: authFile}

	tok, _, err := client.AccessToken(context.Background(), acct)
	if err != nil || tok != "access-dead-001" {
		t.Fatalf("initial token = %q, err=%v", tok, err)
	}

	// Simulate an out-of-process `hangar login` rewriting the auth file via
	// SaveToken with fresh credentials.
	if err := SaveToken(authFile, &Token{
		AccessToken:  "access-live-002",
		RefreshToken: "refresh-live",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	tok, _, err = client.AccessToken(context.Background(), acct)
	if err != nil || tok != "access-live-002" {
		t.Fatalf("reloaded token after SaveToken = %q, err=%v; want access-live-002", tok, err)
	}

	// Also prove an in-place same-length os.WriteFile within the same clock tick
	// is detected by content digest.
	raw, err := os.ReadFile(authFile)
	if err != nil {
		t.Fatal(err)
	}
	replaced := strings.Replace(string(raw), "access-live-002", "access-live-003", 1)
	if err := os.WriteFile(authFile, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	tok, _, err = client.AccessToken(context.Background(), acct)
	if err != nil || tok != "access-live-003" {
		t.Fatalf("reloaded token after in-place write = %q, err=%v; want access-live-003", tok, err)
	}
}

// TestAccessTokenKeepsInMemoryRefreshWhenDiskUnchanged verifies that if a
// refresh succeeds in memory while disk persistence fails (so the file bytes
// on disk stay unchanged), subsequent calls keep the refreshed in-memory token.
func TestAccessTokenKeepsInMemoryRefreshWhenDiskUnchanged(t *testing.T) {
	fb := newFakeBackend(t)
	client, dataDir := newTestClient(t, fb)

	authFile := filepath.Join(dataDir, "codex-ro.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "access-old",
		RefreshToken: "refresh-old",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "codex-ro", Provider: "codex", AuthFile: authFile}
	if _, _, err := client.AccessToken(context.Background(), acct); err != nil {
		t.Fatal(err)
	}
	// Simulate an in-memory refresh whose SaveToken failed (diskDigest still
	// matches the untouched old bytes on disk).
	s := client.sess(authFile)
	s.mu.Lock()
	s.token = &Token{
		AccessToken:  "access-mem-refreshed",
		RefreshToken: "refresh-mem",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
	s.mu.Unlock()

	tok, _, err := client.AccessToken(context.Background(), acct)
	if err != nil || tok != "access-mem-refreshed" {
		t.Fatalf("token = %q, err=%v; want in-memory refreshed token", tok, err)
	}
}

// TestLoginReauthUpdatesSessionAndRejectsWrongAccount proves that targeting an
// existing account overwrites its auth file and drops the stale cached token,
// while signing in as a different account refuses before touching the file.
func TestLoginReauthUpdatesSessionAndRejectsWrongAccount(t *testing.T) {
	fb := newFakeBackend(t)
	fb.mu.Lock()
	fb.deviceApproved = true
	fb.accessToken = "access-reauthed"
	fb.refreshToken = "refresh-reauthed"
	fb.mu.Unlock()

	client, dataDir := newTestClient(t, fb)

	// Target matching account (even with a hand-chosen ID and custom filename).
	targetFile := filepath.Join(dataDir, "custom-pilot.json")
	if err := SaveToken(targetFile, &Token{
		AccessToken:  "access-dead",
		RefreshToken: "refresh-dead",
		AccountID:    "acct_123",
		Email:        "pilot@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "pilot-main", Provider: "codex", AuthFile: targetFile}
	if tok, _, err := client.AccessToken(context.Background(), acct); err != nil || tok != "access-dead" {
		t.Fatalf("warm cache = %q, %v", tok, err)
	}

	res, err := client.Login(context.Background(), &captureUI{}, provider.LoginOptions{
		Label:     "Pilot Main",
		NoReuse:   true,
		AccountID: "pilot-main",
		AuthFile:  targetFile,
	})
	if err != nil {
		t.Fatalf("targeted re-auth: %v", err)
	}
	if res.ID != "pilot-main" || res.AuthFile != targetFile {
		t.Fatalf("re-auth result = %+v, want id=pilot-main authFile=%s", res, targetFile)
	}
	if tok, _, err := client.AccessToken(context.Background(), acct); err != nil || tok != "access-reauthed" {
		t.Fatalf("post-reauth token = %q, %v; want access-reauthed", tok, err)
	}

	// Targeting a different account must fail and leave its file untouched.
	otherFile := filepath.Join(dataDir, "codex-other.json")
	if err := SaveToken(otherFile, &Token{
		AccessToken:  "access-other-original",
		RefreshToken: "refresh-other",
		AccountID:    "acct_999",
		Email:        "other@hangar.dev",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(context.Background(), &captureUI{}, provider.LoginOptions{
		NoReuse:   true,
		AccountID: "codex-other",
		AuthFile:  otherFile,
	}); err == nil {
		t.Fatal("re-auth accepted a different account")
	}
	still, err := LoadToken(otherFile)
	if err != nil || still.AccessToken != "access-other-original" {
		t.Fatalf("mismatched re-auth modified target auth file: %+v, err=%v", still, err)
	}
}
