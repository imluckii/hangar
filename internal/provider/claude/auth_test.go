package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// fakeOAuth serves the claude.ai OAuth surface: authorize redirect handled
// out-of-band (the test drives it), token exchange, refresh and profile.
type fakeOAuth struct {
	srv *httptest.Server
	mu  sync.Mutex
	// request log
	tokenPosts  []map[string]any
	profileGets int
	refreshOK   bool
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	t.Helper()
	f := &fakeOAuth{refreshOK: true}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.tokenPosts = append(f.tokenPosts, body)
		grant, _ := body["grant_type"].(string)
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch grant {
		case "authorization_code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "sk-ant-oat-live",
				"refresh_token": "sk-ant-oar-1",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"organization":  map[string]any{"uuid": "org-1", "name": "Acme"},
				"account":       map[string]any{"uuid": "acct-1", "email_address": "pilot@anthropic.test"},
			})
		case "refresh_token":
			if !f.refreshOK {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "sk-ant-oat-refreshed",
				"refresh_token": "sk-ant-oar-2",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	mux.HandleFunc("GET /api/oauth/profile", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.profileGets++
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer sk-ant-oat-live" &&
			r.Header.Get("Authorization") != "Bearer sk-ant-oat-refreshed" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account":      map[string]any{"uuid": "acct-1", "email": "pilot@anthropic.test"},
			"organization": map[string]any{"uuid": "org-1", "name": "Acme"},
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// testClient builds a Client against the fake endpoints plus a model API.
func testClient(t *testing.T, oauth *fakeOAuth, modelsHandler http.HandlerFunc, redirectURI string) *Client {
	t.Helper()
	mux := http.NewServeMux()
	if modelsHandler != nil {
		mux.HandleFunc("GET /v1/models", modelsHandler)
	}
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	return New(config.ClaudeSettings{
		BaseURL:      api.URL,
		AuthorizeURL: oauth.srv.URL + "/oauth/authorize",
		TokenURL:     oauth.srv.URL + "/v1/oauth/token",
		RedirectURI:  redirectURI,
	}, t.TempDir())
}

// recordingUI captures what a login prints for the human.
type recordingUI struct {
	mu       sync.Mutex
	url      string
	code     string
	progress []string
}

func (u *recordingUI) DeviceCode(verificationURL, userCode string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.url = verificationURL
	u.code = userCode
	return nil
}

func (u *recordingUI) Progress(msg string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.progress = append(u.progress, msg)
}

func (u *recordingUI) authorizeURL() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.url
}

// freePort grabs an unused localhost port (listen + close).
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// driveLogin runs Login in the background and completes the browser leg by
// extracting the state from the authorize URL and calling the local
// callback, exactly like claude.ai would redirect to.
func driveLogin(t *testing.T, c *Client, ui *recordingUI, queryExtra string) *provider.LoginResult {
	t.Helper()
	type res struct {
		result *provider.LoginResult
		err    error
	}
	done := make(chan res, 1)
	go func() {
		r, err := c.Login(context.Background(), ui, provider.LoginOptions{Label: "test-max"})
		done <- res{r, err}
	}()

	// Wait for the authorize URL, then fish the state + callback port out.
	var authURL string
	for i := 0; i < 100; i++ {
		if authURL = ui.authorizeURL(); authURL != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if authURL == "" {
		t.Fatal("login never produced an authorize URL")
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	state := u.Query().Get("state")
	if state == "" {
		t.Fatal("authorize URL carries no state")
	}
	callback := "http://" + u.Query().Get("redirect_uri")[len("http://"):]

	resp, err := http.Get(callback + "?" + queryExtra + "&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.result
	case <-time.After(5 * time.Second):
		t.Fatal("login did not finish")
		return nil
	}
}

func TestLoginFlowEndToEnd(t *testing.T) {
	oauth := newFakeOAuth(t)
	maxModels := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("anthropic-beta") == "" {
			t.Errorf("models probe missing anthropic-beta header")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "claude-sonnet-5-5"},
			map[string]any{"id": "claude-opus-5-5"},
		}})
	}
	port := freePort(t)
	c := testClient(t, oauth, maxModels, fmt.Sprintf("http://localhost:%d/callback", port))
	ui := &recordingUI{}

	res := driveLogin(t, c, ui, "code=authcode-123")

	if res.Provider != "claude" || res.ID != "claude-pilot" {
		t.Errorf("result = %+v", res)
	}
	if res.Email != "pilot@anthropic.test" || res.PlanType != "max" {
		t.Errorf("email/plan = %q/%q", res.Email, res.PlanType)
	}
	if !strings.HasSuffix(res.AuthFile, "claude-pilot.json") {
		t.Errorf("auth file = %q", res.AuthFile)
	}

	tok, err := LoadToken(res.AuthFile)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "sk-ant-oat-live" || tok.RefreshToken != "sk-ant-oar-1" {
		t.Errorf("token = %+v", tok)
	}
	if tok.Email != "pilot@anthropic.test" || tok.AccountUUID != "acct-1" {
		t.Errorf("identity = %+v", tok)
	}
	if !tok.ExpiresAt.After(time.Now()) {
		t.Errorf("expires_at = %v", tok.ExpiresAt)
	}

	// The exchange carried PKCE + state + the CLI client parameters.
	oauth.mu.Lock()
	posts := oauth.tokenPosts
	oauth.mu.Unlock()
	if len(posts) != 1 {
		t.Fatalf("token posts = %d", len(posts))
	}
	post := posts[0]
	if post["grant_type"] != "authorization_code" || post["code"] != "authcode-123" {
		t.Errorf("exchange post = %v", post)
	}
	if post["state"] == "" || post["code_verifier"] == "" {
		t.Errorf("exchange missing state/verifier: %v", post)
	}

	// The authorize URL itself is what the human sees.
	authURL := ui.authorizeURL()
	for _, want := range []string{"response_type=code", "code_challenge_method=S256", "scope=user%3Aprofile", "code=true"} {
		if !strings.Contains(authURL, want) {
			t.Errorf("authorize URL missing %q: %s", want, authURL)
		}
	}
}

func TestLoginStateMismatch(t *testing.T) {
	oauth := newFakeOAuth(t)
	port := freePort(t)
	c := testClient(t, oauth, nil, fmt.Sprintf("http://localhost:%d/callback", port))
	ui := &recordingUI{}

	done := make(chan error, 1)
	go func() {
		_, err := c.Login(context.Background(), ui, provider.LoginOptions{})
		done <- err
	}()

	var authURL string
	for i := 0; i < 100; i++ {
		if authURL = ui.authorizeURL(); authURL != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := http.Get(strings.Replace(authURL, "http://localhost", "http://127.0.0.1", 1) + "&wrongextra=1")
	if err == nil {
		resp.Body.Close()
	}
	// Hit the callback with a bogus state directly.
	u, _ := url.Parse(authURL)
	callback := "http://127.0.0.1:" + strings.Split(u.Query().Get("redirect_uri"), ":")[2]
	resp2, err := http.Get(callback + "?code=x&state=tampered")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), stateMismatchError) {
			t.Fatalf("err = %v, want state mismatch", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login did not finish")
	}
}

func TestLoginCallbackError(t *testing.T) {
	oauth := newFakeOAuth(t)
	port := freePort(t)
	c := testClient(t, oauth, nil, fmt.Sprintf("http://localhost:%d/callback", port))
	ui := &recordingUI{}

	done := make(chan error, 1)
	go func() {
		_, err := c.Login(context.Background(), ui, provider.LoginOptions{})
		done <- err
	}()

	var authURL string
	for i := 0; i < 100; i++ {
		if authURL = ui.authorizeURL(); authURL != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	u, _ := url.Parse(authURL)
	state := u.Query().Get("state")
	callback := "http://127.0.0.1:" + strings.Split(u.Query().Get("redirect_uri"), ":")[2]
	resp, err := http.Get(callback + "?error=access_denied&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "access_denied") {
			t.Fatalf("err = %v, want access_denied", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login did not finish")
	}
}

func TestRefreshPersistsRotatedToken(t *testing.T) {
	oauth := newFakeOAuth(t)
	c := testClient(t, oauth, nil, "http://localhost:54545/callback")
	dir := t.TempDir()
	authFile := filepath.Join(dir, "claude-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "sk-ant-oat-stale",
		RefreshToken: "sk-ant-oar-1",
		Email:        "pilot@anthropic.test",
		AccountUUID:  "acct-1",
		ExpiresAt:    time.Now().Add(-time.Minute), // expired: forces refresh
	}); err != nil {
		t.Fatal(err)
	}

	acct := provider.Account{ID: "claude-pilot", Provider: "claude", AuthFile: authFile}
	if err := c.Refresh(context.Background(), acct); err != nil {
		t.Fatal(err)
	}

	tok, err := LoadToken(authFile)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "sk-ant-oat-refreshed" || tok.RefreshToken != "sk-ant-oar-2" {
		t.Errorf("rotated tokens not persisted: %+v", tok)
	}
	// Identity survives refresh even though the refresh response omits it.
	if tok.Email != "pilot@anthropic.test" || tok.AccountUUID != "acct-1" {
		t.Errorf("identity lost on refresh: %+v", tok)
	}

	oauth.mu.Lock()
	posts := oauth.tokenPosts
	oauth.mu.Unlock()
	if len(posts) != 1 || posts[0]["grant_type"] != "refresh_token" || posts[0]["refresh_token"] != "sk-ant-oar-1" {
		t.Errorf("refresh post = %v", posts)
	}
}

func TestRefreshInvalidGrantClassifiesAuth(t *testing.T) {
	oauth := newFakeOAuth(t)
	oauth.mu.Lock()
	oauth.refreshOK = false
	oauth.mu.Unlock()

	c := testClient(t, oauth, nil, "http://localhost:54545/callback")
	dir := t.TempDir()
	authFile := filepath.Join(dir, "claude-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "stale",
		RefreshToken: "revoked",
		ExpiresAt:    time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	err := c.Refresh(context.Background(), provider.Account{AuthFile: authFile})
	if !provider.AuthFailure(err) {
		t.Fatalf("err = %v, want auth-classified failure", err)
	}
}

func TestAccountSlug(t *testing.T) {
	if got := accountSlug("Pilot@anthropic.test", ""); got != "claude-pilot" {
		t.Errorf("slug = %q", got)
	}
	if got := accountSlug("", "uuid-x"); !strings.HasPrefix(got, "claude-") || len(got) != len("claude-")+8 {
		t.Errorf("slug = %q", got)
	}
}

func TestPlanFromModels(t *testing.T) {
	if got := planFromModels([]string{"claude-sonnet-5-5", "claude-haiku-4-5"}); got != "pro" {
		t.Errorf("pro detection = %q", got)
	}
	if got := planFromModels([]string{"claude-sonnet-5-5", "claude-opus-5-5"}); got != "max" {
		t.Errorf("max detection = %q", got)
	}
	if got := planFromModels(nil); got != "" {
		t.Errorf("empty detection = %q", got)
	}
}

func TestTokenRoundTripAndExpiry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tok.json")
	tok := &Token{AccessToken: "a", RefreshToken: "r", Email: "e@x.test", PlanType: "max",
		ExpiresAt: time.Now().Add(time.Hour)}
	if err := SaveToken(path, tok); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("perms = %v", info.Mode().Perm())
	}
	back, err := LoadToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Email != tok.Email || back.Type != "claude" {
		t.Errorf("round trip = %+v", back)
	}
	if back.Expired(time.Minute) {
		t.Error("token should not be expired with 1m leeway")
	}
	if !back.Expired(2 * time.Hour) {
		t.Error("token should be expired with 2h leeway")
	}
	empty := &Token{}
	if !empty.Expired(0) {
		t.Error("empty access token counts as expired")
	}
}

func TestAuthorizeURLShape(t *testing.T) {
	c := New(config.ClaudeSettings{}, "")
	pkce, err := newPKCE()
	if err != nil {
		t.Fatal(err)
	}
	raw := c.authorizeURL("st-123", pkce)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "claude.ai" || u.Path != "/oauth/authorize" {
		t.Errorf("authorize endpoint = %s", raw)
	}
	q := u.Query()
	if q.Get("client_id") != "9d1c250a-e61b-44d9-88ed-5944d1962f5e" {
		t.Errorf("client_id = %q", q.Get("client_id"))
	}
	if q.Get("redirect_uri") != "http://localhost:54545/callback" {
		t.Errorf("redirect_uri = %q", q.Get("redirect_uri"))
	}
	if !strings.Contains(raw, "st-123") || !strings.Contains(raw, "S256") {
		t.Errorf("authorize URL missing state/S256: %s", raw)
	}
	if q.Get("code_challenge") != pkce.Challenge {
		t.Errorf("challenge mismatch: %s", raw)
	}
	if len(pkce.Verifier) < 43 || len(pkce.Verifier) > 128 {
		t.Errorf("verifier length = %d", len(pkce.Verifier))
	}
}

func TestAccessTokenReloadsOnDiskRewrite(t *testing.T) {
	oauth := newFakeOAuth(t)
	c := testClient(t, oauth, nil, "http://localhost:54545/callback")
	authFile := filepath.Join(t.TempDir(), "claude-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "sk-ant-dead",
		RefreshToken: "sk-ant-oar-dead",
		Email:        "pilot@anthropic.test",
		AccountUUID:  "acct-1",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "claude-pilot", Provider: "claude", AuthFile: authFile}
	if tok, _, err := c.AccessToken(context.Background(), acct); err != nil || tok != "sk-ant-dead" {
		t.Fatalf("initial = %q, %v", tok, err)
	}

	if err := SaveToken(authFile, &Token{
		AccessToken:  "sk-ant-fresh",
		RefreshToken: "sk-ant-oar-fresh",
		Email:        "pilot@anthropic.test",
		AccountUUID:  "acct-1",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if tok, _, err := c.AccessToken(context.Background(), acct); err != nil || tok != "sk-ant-fresh" {
		t.Fatalf("reloaded = %q, %v; want sk-ant-fresh", tok, err)
	}
}

func TestLoginReauthTargetsAccountAndRejectsMismatch(t *testing.T) {
	oauth := newFakeOAuth(t)
	port := freePort(t)
	c := testClient(t, oauth, nil, fmt.Sprintf("http://localhost:%d/callback", port))
	targetFile := filepath.Join(t.TempDir(), "custom-claude.json")
	if err := SaveToken(targetFile, &Token{
		AccessToken:  "sk-ant-dead",
		RefreshToken: "sk-ant-oar-dead",
		Email:        "pilot@anthropic.test",
		AccountUUID:  "acct-1",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "claude-main", Provider: "claude", AuthFile: targetFile}
	if tok, _, err := c.AccessToken(context.Background(), acct); err != nil || tok != "sk-ant-dead" {
		t.Fatalf("warm cache = %q, %v", tok, err)
	}

	runTargeted := func(accountID, file string) (*provider.LoginResult, error) {
		ui := &recordingUI{}
		type outcome struct {
			res *provider.LoginResult
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			r, err := c.Login(context.Background(), ui, provider.LoginOptions{
				Label:     "Claude Main",
				NoReuse:   true,
				AccountID: accountID,
				AuthFile:  file,
			})
			done <- outcome{r, err}
		}()
		var authURL string
		for i := 0; i < 100; i++ {
			if authURL = ui.authorizeURL(); authURL != "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		u, _ := url.Parse(authURL)
		state := u.Query().Get("state")
		callback := "http://" + u.Query().Get("redirect_uri")[len("http://"):]
		resp, err := http.Get(callback + "?code=authcode-reauth&state=" + url.QueryEscape(state))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		out := <-done
		return out.res, out.err
	}

	res, err := runTargeted("claude-main", targetFile)
	if err != nil {
		t.Fatalf("targeted re-auth: %v", err)
	}
	if res.ID != "claude-main" || res.AuthFile != targetFile {
		t.Fatalf("res = %+v", res)
	}
	if tok, _, err := c.AccessToken(context.Background(), acct); err != nil || tok != "sk-ant-oat-live" {
		t.Fatalf("post-reauth token = %q, %v", tok, err)
	}

	// Mismatched target must fail and leave target file untouched.
	otherFile := filepath.Join(t.TempDir(), "claude-other.json")
	if err := SaveToken(otherFile, &Token{
		AccessToken:  "sk-ant-other",
		RefreshToken: "sk-ant-oar-other",
		Email:        "other@anthropic.test",
		AccountUUID:  "acct-other",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runTargeted("claude-other", otherFile); err == nil {
		t.Fatal("mismatched re-auth succeeded")
	}
	still, err := LoadToken(otherFile)
	if err != nil || still.AccessToken != "sk-ant-other" {
		t.Fatalf("other auth file modified: %+v, %v", still, err)
	}
}
