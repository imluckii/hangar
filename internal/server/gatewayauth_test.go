package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
)

// gatewayHarness: a password-protected instance plus a logged-in client.
func gatewayHarness(t *testing.T) (*harness, *http.Client) {
	t.Helper()
	h := newHarnessN(t, []string{"main"}, func(c *config.Config) {
		hash, err := auth.HashPassword("correct-horse")
		if err != nil {
			t.Fatal(err)
		}
		c.Admin.PasswordHash = hash
	}, false)
	return h, adminSession(t, h.srv.URL, "correct-horse")
}

// doAuth issues a request with optional session cookie and trust header,
// returning status + body.
func doAuth(t *testing.T, base, method, path, session, trust, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: auth.AdminSessionCookie, Value: session})
	}
	if trust != "" {
		req.Header.Set(auth.TrustHeader, trust)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

type authSettingsReply struct {
	Auth struct {
		AuthMode      string `json:"auth_mode"`
		GatewaySecret string `json:"gateway_secret"`
		HasSecret     bool   `json:"has_secret"`
	} `json:"auth"`
}

// sessionCookieOf logs in and returns the raw session token.
func sessionCookieOf(t *testing.T, base, password string) string {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest("POST", base+"/api/admin/login", strings.NewReader(`{"password":"`+password+`"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login code = %d", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.AdminSessionCookie {
			return c.Value
		}
	}
	t.Fatal("no session cookie in login reply")
	return ""
}

func TestGatewayAuthModeFlipFlow(t *testing.T) {
	h, client := gatewayHarness(t)
	base := h.srv.URL

	// Default mode: password. Status advertises it; summary needs a session.
	var status struct {
		PasswordSet bool   `json:"password_set"`
		AuthMode    string `json:"auth_mode"`
		Authed      bool   `json:"authed"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/auth/status", "", &status); code != 200 {
		t.Fatal("auth status failed")
	}
	if status.AuthMode != config.AuthModePassword || !status.PasswordSet {
		t.Fatalf("default auth status = %+v", status)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", "", ""); code != 401 {
		t.Fatalf("summary unauthenticated = %d, want 401", code)
	}

	// The flip endpoint sits behind the guard: no session, no header -> 401.
	if code, _ := doAuth(t, base, "POST", "/api/admin/settings/auth", "", "", `{"auth_mode":"gateway"}`); code != 401 {
		t.Fatalf("unauthenticated flip = %d, want 401", code)
	}

	// Mint a session while password login still works; it must survive the
	// flip (a still-valid cookie keeps working in gateway mode).
	session := sessionCookieOf(t, base, "correct-horse")

	// Authenticated flip to gateway mints a fresh secret.
	var flip authSettingsReply
	if code, body := doJSON(t, client, "POST", base+"/api/admin/settings/auth", `{"auth_mode":"gateway"}`, &flip); code != 200 {
		t.Fatalf("flip to gateway = %d %s", code, body)
	}
	secret := flip.Auth.GatewaySecret
	if flip.Auth.AuthMode != config.AuthModeGateway || len(secret) != 64 || !flip.Auth.HasSecret {
		t.Fatalf("flip reply = %+v", flip)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Admin.AuthMode != config.AuthModeGateway || disk.Admin.GatewaySecret != secret {
		t.Errorf("disk admin = %+v, secret mismatch", disk.Admin)
	}

	// Gateway mode enforcement on the admin group.
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", "", ""); code != 401 {
		t.Errorf("summary without header = %d, want 401", code)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", "wrong-secret-wrong", ""); code != 401 {
		t.Errorf("summary wrong header = %d, want 401", code)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", secret, ""); code != 200 {
		t.Errorf("summary with header = %d, want 200", code)
	}
	// A still-valid session cookie keeps working.
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", session, "", ""); code != 200 {
		t.Errorf("summary with session in gateway mode = %d, want 200", code)
	}

	// Login is refused with the clear proxy sign-in message.
	code, body := doAuth(t, base, "POST", "/api/admin/login", "", "", `{"password":"correct-horse"}`)
	if code != 403 || !strings.Contains(body, "admin sign-in is handled by the reverse proxy") {
		t.Errorf("login in gateway mode = %d %s", code, body)
	}

	// Auth status: mode is visible, the trust header counts as authed (so
	// the panel boots straight in behind the gateway, no redirect loop).
	var gwStatus struct {
		AuthMode string `json:"auth_mode"`
		Authed   bool   `json:"authed"`
	}
	if code, raw := doAuth(t, base, "GET", "/api/admin/auth/status", "", "", ""); code != 200 {
		t.Fatalf("auth status = %d", code)
	} else if json.Unmarshal([]byte(raw), &gwStatus) != nil || gwStatus.AuthMode != config.AuthModeGateway || gwStatus.Authed {
		t.Fatalf("gateway auth status = %s", raw)
	}
	if code, raw := doAuth(t, base, "GET", "/api/admin/auth/status", "", secret, ""); code != 200 {
		t.Fatalf("auth status with header = %d", code)
	} else if json.Unmarshal([]byte(raw), &gwStatus) != nil || !gwStatus.Authed {
		t.Fatalf("gateway auth status with header = %s", raw)
	}

	// Settings (via the trust header) report that a secret exists but must
	// not return it: the secret is disclosed exactly once, on mint/rotate.
	var settings authSettingsReply
	if code, raw := doAuth(t, base, "GET", "/api/admin/settings", "", secret, ""); code != 200 {
		t.Fatal("settings GET via header failed")
	} else if json.Unmarshal([]byte(raw), &settings) != nil || settings.Auth.GatewaySecret != "" || !settings.Auth.HasSecret {
		t.Fatalf("settings GET leaked or hid the secret state: %s", raw)
	}

	// Regenerating rotates the secret; the old one stops working.
	var regen authSettingsReply
	if code, body := doJSON(t, client, "POST", base+"/api/admin/settings/auth", `{"auth_mode":"gateway","regenerate_secret":true}`, &regen); code != 200 {
		t.Fatalf("regenerate = %d %s", code, body)
	}
	if regen.Auth.GatewaySecret == secret || len(regen.Auth.GatewaySecret) != 64 {
		t.Fatalf("regenerated secret = %q", regen.Auth.GatewaySecret)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", secret, ""); code != 401 {
		t.Errorf("old secret still works after rotation")
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", regen.Auth.GatewaySecret, ""); code != 200 {
		t.Errorf("new secret refused")
	}
	secret = regen.Auth.GatewaySecret

	// Invalid mode is refused.
	if code, _ := doJSON(t, client, "POST", base+"/api/admin/settings/auth", `{"auth_mode":"sso"}`, nil); code != 400 {
		t.Errorf("invalid mode = %d, want 400", code)
	}

	// Flip back to password: secret cleared, header dead, login alive again.
	var back authSettingsReply
	if code, body := doJSON(t, client, "POST", base+"/api/admin/settings/auth", `{"auth_mode":"password"}`, &back); code != 200 {
		t.Fatalf("flip back = %d %s", code, body)
	}
	if back.Auth.AuthMode != config.AuthModePassword || back.Auth.GatewaySecret != "" || back.Auth.HasSecret {
		t.Fatalf("flip-back reply = %+v", back)
	}
	disk2, _ := config.Load(h.cfgMgr.Path())
	if disk2.Admin.AuthMode != config.AuthModePassword || disk2.Admin.GatewaySecret != "" {
		t.Errorf("disk after flip back = %+v", disk2.Admin)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/summary", "", secret, ""); code != 401 {
		t.Errorf("header still works in password mode = %d", code)
	}
	if code, _ := doAuth(t, base, "POST", "/api/admin/login", "", "", `{"password":"correct-horse"}`); code != 200 {
		t.Errorf("login after flip back = %d, want 200", code)
	}
}

func TestGatewayFlipRequiresAuthEvenFirstRun(t *testing.T) {
	// First run: no password, the admin group is open for the wizard — but
	// the flip endpoint must still refuse an unauthenticated caller (the
	// API must never let one lock the owner out).
	h := newHarness(t, nil)
	code, body := doAuth(t, h.srv.URL, "POST", "/api/admin/settings/auth", "", "", `{"auth_mode":"gateway"}`)
	if code != 403 || !strings.Contains(body, "authenticated") {
		t.Fatalf("first-run unauthenticated flip = %d %s, want 403", code, body)
	}
	if h.cfgMgr.Current().Admin.AuthMode != config.AuthModePassword {
		t.Errorf("mode changed despite refusal: %+v", h.cfgMgr.Current().Admin)
	}
}

// TestGatewayFlipToPasswordRequiresPassword covers the first-run gateway
// instance (gateway mode, no password hash at all): flipping to password
// mode without a password would leave auth.go's "no hash = open" rule in
// force behind the password screen, so the API refuses it — and accepts the
// same request when it carries a password, setting mode + hash in one write.
func TestGatewayFlipToPasswordRequiresPassword(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.AuthMode = config.AuthModeGateway
		c.Admin.GatewaySecret = gatewayTestSecret
	})
	base := h.srv.URL

	code, body := doAuth(t, base, "POST", "/api/admin/settings/auth", "", gatewayTestSecret, `{"auth_mode":"password"}`)
	if code != 400 || !strings.Contains(body, "password") {
		t.Fatalf("password-less flip = %d %s, want 400 naming the password", code, body)
	}
	if h.cfgMgr.Current().Admin.AuthMode != config.AuthModeGateway {
		t.Fatalf("mode changed despite refusal: %+v", h.cfgMgr.Current().Admin)
	}

	code, body = doAuth(t, base, "POST", "/api/admin/settings/auth", "", gatewayTestSecret,
		`{"auth_mode":"password","password":"new-password-1"}`)
	if code != 200 {
		t.Fatalf("flip with password = %d %s", code, body)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Admin.AuthMode != config.AuthModePassword || !strings.HasPrefix(disk.Admin.PasswordHash, "$2") {
		t.Fatalf("disk after flip = mode %q hash %q", disk.Admin.AuthMode, disk.Admin.PasswordHash)
	}
	// The password from that same request is live immediately.
	adminSession(t, base, "new-password-1")
}
