package grok

import (
	"context"
	"encoding/json"
	"fmt"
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

// stubUI records the login prompts a provider emits.
type stubUI struct {
	mu          sync.Mutex
	deviceCalls int
	verifyURL   string
	userCode    string
	progress    []string
}

func (u *stubUI) DeviceCode(verificationURL, userCode string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.deviceCalls++
	u.verifyURL = verificationURL
	u.userCode = userCode
	return nil
}

func (u *stubUI) Progress(msg string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.progress = append(u.progress, msg)
}

// fakeOAuth serves the auth.x.ai OAuth surface: device code issuance, device
// token polling and refresh.
type fakeOAuth struct {
	srv *httptest.Server
	mu  sync.Mutex

	forms []url.Values

	tokenStatus int
	refreshBody string
	deviceBody  string
	pending     int // authorization_pending replies before device success
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	t.Helper()
	f := &fakeOAuth{
		tokenStatus: http.StatusOK,
		refreshBody: `{"access_token":"access-new","refresh_token":"refresh-new","expires_in":3600,"token_type":"Bearer"}`,
		deviceBody:  `{"access_token":"access-device","refresh_token":"refresh-device","expires_in":1800,"token_type":"Bearer"}`,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/device/code", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device_code":"device-1","user_code":"CODE-1","verification_uri":"https://accounts.x.ai/oauth2/device","verification_uri_complete":"https://accounts.x.ai/oauth2/device?user_code=CODE-1","expires_in":1800,"interval":1}`))
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		grant := r.PostForm.Get("grant_type")
		status := f.tokenStatus
		body := f.refreshBody
		if grant == deviceGrant {
			if f.pending > 0 {
				f.pending--
				f.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"User has not yet authorized"}`))
				return
			}
			body = f.deviceBody
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// writeStore writes a CLI-shaped auth store at path.
func writeStore(t *testing.T, path string, entries map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// storeEntry builds one CLI auth entry with overrides.
func storeEntry(t *testing.T, overrides map[string]any) map[string]any {
	t.Helper()
	entry := map[string]any{
		"key":                      "access-old",
		"refresh_token":            "refresh-old",
		"expires_at":               time.Now().Add(time.Hour).Format(time.RFC3339Nano),
		"oidc_issuer":              "https://auth.x.ai",
		"oidc_client_id":           "client-1",
		"auth_mode":                "oidc",
		"email":                    "lucky@example.com",
		"first_name":               "lucky",
		"team_zero_data_retention": true,
	}
	for key, value := range overrides {
		entry[key] = value
	}
	return entry
}

// readStore reads the store back as generic JSON.
func readStore(t *testing.T, path string) map[string]map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entries map[string]map[string]any
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestCredentialRefresh(t *testing.T) {
	cases := []struct {
		name             string
		expiresAt        time.Time
		tokenStatus      int
		reply            string
		wantRefreshed    bool
		wantKey          string
		wantRefreshToken string
		wantClass        provider.ErrorClass
		wantError        bool
		wantPreserve     bool
	}{
		{
			name:             "fresh token is used without a refresh",
			expiresAt:        time.Now().Add(time.Hour),
			wantKey:          "access-old",
			wantRefreshToken: "refresh-old",
		},
		{
			name:             "expired token refreshes and rotates",
			expiresAt:        time.Now().Add(-time.Minute),
			wantRefreshed:    true,
			wantKey:          "access-new",
			wantRefreshToken: "refresh-new",
			wantPreserve:     true,
		},
		{
			name:             "reply without a refresh token keeps the old one",
			expiresAt:        time.Now().Add(-time.Minute),
			reply:            `{"access_token":"access-new","expires_in":600}`,
			wantRefreshed:    true,
			wantKey:          "access-new",
			wantRefreshToken: "refresh-old",
		},
		{
			name:          "invalid_grant surfaces as an auth-class error",
			expiresAt:     time.Now().Add(-time.Minute),
			tokenStatus:   http.StatusBadRequest,
			reply:         `{"error":"invalid_grant","error_description":"token expired"}`,
			wantRefreshed: true,
			wantError:     true,
			wantClass:     provider.ClassAuth,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oauth := newFakeOAuth(t)
			if tc.tokenStatus != 0 {
				oauth.tokenStatus = tc.tokenStatus
			}
			if tc.reply != "" {
				oauth.refreshBody = tc.reply
			}
			issuer := oauth.srv.URL
			path := filepath.Join(t.TempDir(), ".grok", "auth.json")
			entry := storeEntry(t, map[string]any{
				"expires_at":  tc.expiresAt.Format(time.RFC3339Nano),
				"oidc_issuer": issuer,
			})
			writeStore(t, path, map[string]any{
				StoreKey(issuer, "client-1"): entry,
			})

			c := New(config.GrokSettings{
				AuthURL:  issuer,
				ClientID: "client-1",
				AuthFile: path,
			}, t.TempDir())

			cred, err := c.credential(context.Background(), path, accessLeeway)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected an error")
				}
				if got := provider.Classify(err); got != tc.wantClass {
					t.Errorf("error class = %v, want %v (%v)", got, tc.wantClass, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cred.Key != tc.wantKey {
				t.Errorf("key = %q, want %q", cred.Key, tc.wantKey)
			}
			if cred.RefreshToken != tc.wantRefreshToken {
				t.Errorf("refresh token = %q, want %q", cred.RefreshToken, tc.wantRefreshToken)
			}

			store := readStore(t, path)
			storeKey := StoreKey(issuer, "client-1")
			stored := store[storeKey]
			if stored == nil {
				t.Fatalf("store key changed: %v", store)
			}
			if !tc.wantRefreshed {
				if len(oauth.forms) != 0 {
					t.Errorf("fresh token must not call the token endpoint: %v", oauth.forms)
				}
				return
			}
			if stored["key"] != tc.wantKey {
				t.Errorf("persisted key = %v, want %q", stored["key"], tc.wantKey)
			}
			if stored["refresh_token"] != tc.wantRefreshToken {
				t.Errorf("persisted refresh = %v, want %q", stored["refresh_token"], tc.wantRefreshToken)
			}
			if tc.wantPreserve {
				if stored["first_name"] != "lucky" || stored["team_zero_data_retention"] != true {
					t.Errorf("unknown fields dropped: %v", stored)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if perm := info.Mode().Perm(); perm != 0o600 {
					t.Errorf("auth file perm = %o, want 600", perm)
				}
			}
			expiry, err := time.Parse(time.RFC3339Nano, stored["expires_at"].(string))
			if err != nil {
				t.Fatalf("persisted expires_at = %v: %v", stored["expires_at"], err)
			}
			if time.Until(expiry) < 5*time.Minute {
				t.Errorf("expires_at not refreshed: %v", expiry)
			}

			form := oauth.forms[len(oauth.forms)-1]
			if form.Get("grant_type") != "refresh_token" || form.Get("client_id") != "client-1" || form.Get("refresh_token") != "refresh-old" {
				t.Errorf("refresh form = %v", form)
			}
		})
	}
}

func TestCredentialSelectsMatchingStoreKey(t *testing.T) {
	oauth := newFakeOAuth(t)
	path := filepath.Join(t.TempDir(), "auth.json")
	issuer := oauth.srv.URL
	writeStore(t, path, map[string]any{
		StoreKey(issuer, "other"): storeEntry(t, map[string]any{
			"oidc_issuer":    issuer,
			"oidc_client_id": "other",
			"email":          "other@example.com",
		}),
		StoreKey(issuer, "client-1"): storeEntry(t, map[string]any{
			"oidc_issuer": issuer,
			"email":       "wanted@example.com",
		}),
	})
	c := New(config.GrokSettings{
		AuthURL:  issuer,
		ClientID: "client-1",
		AuthFile: path,
	}, t.TempDir())

	cred, err := c.credential(context.Background(), path, accessLeeway)
	if err != nil {
		t.Fatal(err)
	}
	if cred.Email != "wanted@example.com" || cred.StoreKey != StoreKey(issuer, "client-1") {
		t.Errorf("selected credential = %+v", cred)
	}
}

func TestLoginReusesExistingStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".grok", "auth.json")
	writeStore(t, path, map[string]any{
		StoreKey("https://auth.x.ai", "client-1"): storeEntry(t, nil),
	})
	c := New(config.GrokSettings{
		AuthURL:  "http://127.0.0.1:1",
		ClientID: "client-1",
		AuthFile: path,
	}, t.TempDir())

	ui := &stubUI{}
	res, err := c.Login(context.Background(), ui, provider.LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ui.deviceCalls != 0 {
		t.Errorf("existing login must not start a device flow, got %d calls", ui.deviceCalls)
	}
	if res.Provider != ProviderName || res.ID != "grok-lucky" || res.Label != "lucky@example.com" {
		t.Errorf("result = %+v", res)
	}
	if res.AuthFile != path || res.Email != "lucky@example.com" || res.PlanType != ProviderName {
		t.Errorf("result metadata = %+v", res)
	}
}

func TestLoginNoReuseStartsDeviceFlowWithExistingStore(t *testing.T) {
	oauth := newFakeOAuth(t)
	path := filepath.Join(t.TempDir(), ".grok", "auth.json")
	writeStore(t, path, map[string]any{
		StoreKey(oauth.srv.URL, "client-1"): storeEntry(t, map[string]any{"oidc_issuer": oauth.srv.URL}),
	})
	c := New(config.GrokSettings{
		AuthURL:  oauth.srv.URL,
		ClientID: "client-1",
		AuthFile: path,
	}, t.TempDir())

	ui := &stubUI{}
	res, err := c.Login(context.Background(), ui, provider.LoginOptions{NoReuse: true})
	if err != nil {
		t.Fatal(err)
	}
	if ui.deviceCalls != 1 || ui.userCode != "CODE-1" {
		t.Errorf("NoReuse login skipped device prompt: %+v", ui)
	}
	if res.Provider != ProviderName {
		t.Errorf("result provider = %q", res.Provider)
	}
	store := readStore(t, path)
	entry := store[StoreKey(oauth.srv.URL, "client-1")]
	if entry["key"] != "access-device" {
		t.Errorf("fresh device grant was not persisted, key = %v", entry["key"])
	}
}

func TestLoginDeviceFlowPersists(t *testing.T) {
	oauth := newFakeOAuth(t)
	oauth.pending = 1
	path := filepath.Join(t.TempDir(), ".grok", "auth.json")
	c := New(config.GrokSettings{
		AuthURL:  oauth.srv.URL,
		ClientID: "client-1",
		AuthFile: path,
	}, t.TempDir())

	ui := &stubUI{}
	res, err := c.Login(context.Background(), ui, provider.LoginOptions{Label: "lucky"})
	if err != nil {
		t.Fatal(err)
	}
	if ui.deviceCalls != 1 || ui.verifyURL != "https://accounts.x.ai/oauth2/device" || ui.userCode != "CODE-1" {
		t.Errorf("device prompt = %+v", ui)
	}
	if res.ID != ProviderName || res.Label != "lucky" {
		t.Errorf("result = %+v", res)
	}

	store := readStore(t, path)
	entry := store[StoreKey(oauth.srv.URL, "client-1")]
	if entry == nil {
		t.Fatalf("store = %v", store)
	}
	if entry["key"] != "access-device" || entry["refresh_token"] != "refresh-device" {
		t.Errorf("persisted entry = %v", entry)
	}
	if entry["auth_mode"] != nil {
		t.Errorf("fresh login must not invent CLI metadata: %v", entry)
	}

	// The device form carries the CLI scope set.
	var deviceForm url.Values
	var grantForm url.Values
	for _, form := range oauth.forms {
		switch form.Get("grant_type") {
		case "":
			deviceForm = form
		case deviceGrant:
			grantForm = form
		}
	}
	if deviceForm.Get("client_id") != "client-1" || deviceForm.Get("scope") != deviceScope {
		t.Errorf("device code form = %v", deviceForm)
	}
	if grantForm.Get("device_code") != "device-1" || grantForm.Get("client_id") != "client-1" {
		t.Errorf("device grant form = %v", grantForm)
	}
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	cases := map[string]string{
		"":                   "",
		"~":                  home,
		"~/.grok/auth.json":  filepath.Join(home, ".grok", "auth.json"),
		"/var/lib/grok.json": "/var/lib/grok.json",
		"relative-auth.json": "relative-auth.json",
	}
	for in, want := range cases {
		if got := expandHome(in); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuthDocRefusesEmptyStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	writeStore(t, path, map[string]any{})
	if _, err := readAuthDoc(path); err == nil || !strings.Contains(err.Error(), "no entries") {
		t.Errorf("empty store error = %v", err)
	}
}

func TestAccessTokenUsesCLIStoreAndRefresh(t *testing.T) {
	for _, nearExpiry := range []bool{false, true} {
		t.Run(fmt.Sprint("near-expiry-", nearExpiry), func(t *testing.T) {
			oauth := newFakeOAuth(t)
			path := filepath.Join(t.TempDir(), "auth.json")
			expiry := time.Now().Add(time.Hour)
			if nearExpiry {
				expiry = time.Now().Add(30 * time.Second)
			}
			key := StoreKey(oauth.srv.URL, "client-1")
			writeStore(t, path, map[string]any{key: storeEntry(t, map[string]any{"oidc_issuer": oauth.srv.URL, "expires_at": expiry.Format(time.RFC3339Nano)})})
			c := New(config.GrokSettings{AuthURL: oauth.srv.URL, ClientID: "client-1", AuthFile: path}, t.TempDir())
			var source provider.TokenSource = c
			token, accountID, err := source.AccessToken(context.Background(), provider.Account{})
			want := "access-old"
			if nearExpiry {
				want = "access-new"
			}
			if err != nil || token != want || accountID != "" {
				t.Fatalf("token = %q, %q, %v", token, accountID, err)
			}
			stored := readStore(t, path)
			if stored[key]["key"] != want || stored[key]["email"] != "lucky@example.com" {
				t.Fatalf("store not preserved: %v", stored)
			}
			// The CLI can rotate the shared store independently of Hangar.
			writeStore(t, path, map[string]any{key: storeEntry(t, map[string]any{"oidc_issuer": oauth.srv.URL, "key": "cli-rotated"})})
			token, _, err = source.AccessToken(context.Background(), provider.Account{AuthFile: path})
			if err != nil || token != "cli-rotated" {
				t.Fatalf("CLI rotation = %q, %v", token, err)
			}
		})
	}
}

func TestAccessTokenFailure(t *testing.T) {
	c := testClient(t, "http://127.0.0.1:1", filepath.Join(t.TempDir(), "missing.json"))
	token, accountID, err := c.AccessToken(context.Background(), provider.Account{})
	if err == nil || token != "" || accountID != "" {
		t.Fatalf("missing store = %q, %q, %v", token, accountID, err)
	}
}

func TestLoginReauthWritesTargetFileAndClearsCatalogError(t *testing.T) {
	oauth := newFakeOAuth(t)
	var mu sync.Mutex
	allowToken := "access-device"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		want := "Bearer " + allowToken
		mu.Unlock()
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "grok-4.7"}}})
	}))
	defer proxy.Close()

	defaultPath := filepath.Join(t.TempDir(), "default.json")
	targetPath := filepath.Join(t.TempDir(), "grok-team.json")
	storeKey := StoreKey(oauth.srv.URL, "client-1")
	writeStore(t, targetPath, map[string]any{
		storeKey: storeEntry(t, map[string]any{
			"oidc_issuer": oauth.srv.URL,
			"key":         "access-dead",
			"email":       "team@example.com",
		}),
	})

	c := New(config.GrokSettings{
		BaseURL:  proxy.URL,
		AuthURL:  oauth.srv.URL,
		ClientID: "client-1",
		AuthFile: defaultPath,
	}, t.TempDir())

	// Dead token fails Models with 401; auth errors must not poison the catalog cache.
	if _, err := c.Models(context.Background(), provider.Account{AuthFile: targetPath}); err == nil {
		t.Fatal("expected 401 before re-auth")
	}

	res, err := c.Login(context.Background(), &stubUI{}, provider.LoginOptions{
		Label:     "Team Grok",
		NoReuse:   true,
		AccountID: "grok-team",
		AuthFile:  targetPath,
	})
	if err != nil {
		t.Fatalf("re-auth: %v", err)
	}
	if res.ID != "grok-team" || res.AuthFile != targetPath {
		t.Fatalf("res = %+v", res)
	}
	models, err := c.Models(context.Background(), provider.Account{AuthFile: targetPath})
	if err != nil || len(models) != 1 || models[0].ID != "grok-4.7" {
		t.Fatalf("models after re-auth = %+v, err=%v", models, err)
	}
}
