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
	input, _ := sent["input"].([]any)
	if len(input) != 1 {
		t.Errorf("string input not wrapped: %v", sent["input"])
	}
	if sent["store"] != false {
		t.Errorf("store = %v", sent["store"])
	}

	// Non-stream responses face returns the terminal response object.
	resp2, err := client.Execute(context.Background(), acct, &provider.Request{
		Face:  provider.FaceResponses,
		Model: "gpt-5.5",
		Body:  []byte(reqBody),
	})
	if err != nil {
		t.Fatalf("Execute non-stream: %v", err)
	}
	defer resp2.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["id"] != "resp_text_1" {
		t.Errorf("responses object id = %v", out["id"])
	}
	if _, hasOutput := out["output"]; !hasOutput {
		t.Errorf("responses object lacks output: %v", out)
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
