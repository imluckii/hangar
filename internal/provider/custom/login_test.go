package custom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// fakeUI records progress text and never needs a device code.
type fakeUI struct{ progress []string }

func (f *fakeUI) DeviceCode(string, string) error { return nil }
func (f *fakeUI) Progress(msg string)             { f.progress = append(f.progress, msg) }

// loginUpstream serves a catalog for the given bearer key.
func loginUpstream(t *testing.T, key string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("login probe path = %q, want /models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+key {
			t.Errorf("login credential = %q, want bearer %q", got, key)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
	}))
}

// TestLoginWithKeyPersists covers the key flow: probe first, then a 0600
// credential file stamped with the provider id and creation time.
func TestLoginWithKeyPersists(t *testing.T) {
	up := loginUpstream(t, "good-key")
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	res, err := c.LoginWithKey(context.Background(), &fakeUI{}, "good-key", provider.LoginOptions{Label: "acme"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.Provider != "acme" || res.ID != "acme" || res.AuthFile != filepath.Join(dir, "acme.json") {
		t.Fatalf("unexpected result: %+v", res)
	}
	info, err := os.Stat(res.AuthFile)
	if err != nil {
		t.Fatalf("stat auth file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("auth file mode = %04o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(res.AuthFile)
	if err != nil {
		t.Fatal(err)
	}
	var stored Auth
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("auth file json: %v", err)
	}
	if stored.Type != "acme" || stored.APIKey != "good-key" || stored.Label != "acme" {
		t.Fatalf("stored auth = %+v", stored)
	}
	if _, err := time.Parse(time.RFC3339, stored.Created); err != nil {
		t.Fatalf("created = %q: %v", stored.Created, err)
	}
}

// TestLoginWithKeyRejectsBadKey writes no file when the probe fails.
func TestLoginWithKeyRejectsBadKey(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"bad key"}}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	if _, err := c.LoginWithKey(context.Background(), &fakeUI{}, "bad", provider.LoginOptions{Label: "acme"}); err == nil {
		t.Fatal("bad key accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "acme.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("bad key wrote a credential file: %v", err)
	}
}

// TestLoginWithKeyXAPIKeyShape keeps the definition's auth header.
func TestLoginWithKeyXAPIKeyShape(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-Key"); got != "good-key" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected bearer %q", got)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Auth = config.CustomProviderAuthXAPIKey
	c := New("acme", settings, dir)
	if _, err := c.LoginWithKey(context.Background(), &fakeUI{}, "good-key", provider.LoginOptions{Label: "acme"}); err != nil {
		t.Fatalf("login: %v", err)
	}
}

// TestLoginFromEnv covers `<ID>_API_KEY`, including the hyphen rule.
func TestLoginFromEnv(t *testing.T) {
	up := loginUpstream(t, "env-key")
	defer up.Close()

	dir := t.TempDir()
	c := New("my-gw", testSettings(up.URL), dir)
	if got := c.APIKeyEnv(); got != "MY_GW_API_KEY" {
		t.Fatalf("env name = %q, want MY_GW_API_KEY", got)
	}
	t.Setenv("MY_GW_API_KEY", "env-key")
	ui := &fakeUI{}
	res, err := c.Login(context.Background(), ui, provider.LoginOptions{Label: "my-gw"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.ID != "my-gw" || res.AuthFile != filepath.Join(dir, "my-gw.json") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(ui.progress) != 0 {
		t.Fatalf("env key still prompted: %v", ui.progress)
	}
}

// TestLoginWithoutKey covers the empty-input path without a terminal.
func TestLoginWithoutKey(t *testing.T) {
	dir := t.TempDir()
	c := New("acme", config.CustomProvider{BaseURL: "https://api.example.com/v1"}, dir)
	t.Setenv("ACME_API_KEY", "")

	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdin = r
	defer func() {
		os.Stdin = old
		_ = r.Close()
	}()

	_, err = c.Login(context.Background(), &fakeUI{}, provider.LoginOptions{})
	if err == nil || !(strings.Contains(err.Error(), "no API key") || strings.Contains(err.Error(), "read key")) {
		t.Fatalf("err = %v, want the no-key error", err)
	}
}

// TestStageAuthExclusive proves the create path cannot overwrite an existing
// account and lands 0600.
func TestStageAuthExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "acme.json")
	if err := StageAuth(path, NewAuth("acme", "first", "acme")); err != nil {
		t.Fatalf("stage: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o, want 0600", info.Mode().Perm())
	}
	err = StageAuth(path, NewAuth("acme", "second", "acme"))
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second stage err = %v, want fs.ErrExist", err)
	}
	auth, err := LoadAuth(path)
	if err != nil || auth.APIKey != "first" {
		t.Fatalf("staged credential changed: %+v err=%v", auth, err)
	}

	if err := DiscardAuth(path); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if err := DiscardAuth(path); err != nil {
		t.Fatalf("discard of a missing file must be a no-op: %v", err)
	}
}

// TestSaveAuthOverwrites keeps re-login/rotation working.
func TestSaveAuthOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "acme.json")
	if err := SaveAuth(path, NewAuth("acme", "old", "acme")); err != nil {
		t.Fatal(err)
	}
	if err := SaveAuth(path, NewAuth("acme", "new", "acme")); err != nil {
		t.Fatal(err)
	}
	auth, err := LoadAuth(path)
	if err != nil || auth.APIKey != "new" {
		t.Fatalf("rotated credential = %+v err=%v", auth, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

// TestLoadAuthTypeAcceptance pins the legacy file acceptance rules.
func TestLoadAuthTypeAcceptance(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	c := New("tinygrad", testSettings("https://api.example.com/v1"), dir)
	for _, tc := range []struct {
		name string
		path string
		ok   bool
	}{
		{"matching type", write("a.json", `{"type":"tinygrad","api_key":"k"}`), true},
		{"empty type", write("b.json", `{"type":"","api_key":"k"}`), true},
		{"missing type", write("c.json", `{"api_key":"k"}`), true},
		{"foreign type", write("d.json", `{"type":"acme","api_key":"k"}`), false},
		{"no key", write("e.json", `{"type":"tinygrad"}`), false},
		{"not json", write("f.json", `nope`), false},
	} {
		_, err := c.LoadAuth(tc.path)
		if tc.ok && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%s: accepted", tc.name)
		}
	}
}

// TestAccountIDAndAuthPath keeps the primary account on the bare id and
// gives every extra account its own file.
func TestAccountIDAndAuthPath(t *testing.T) {
	dir := t.TempDir()
	settings := config.CustomProvider{Label: "Acme Gateway", BaseURL: "https://api.example.com/v1", AllowPrivate: true}
	c := New("acme", settings, dir)

	primary := map[string]string{
		"":                "acme",
		"acme":            "acme",
		"Acme Gateway":    "acme",
		"  Acme Gateway ": "acme",
	}
	for label, want := range primary {
		if got := c.accountID(label); got != want {
			t.Fatalf("accountID(%q) = %q, want %q", label, got, want)
		}
	}
	for label, want := range map[string]string{
		"Team A":    "acme-team-a",
		"!!!":       "acme-account",
		"Tiny-Grad": "acme-tiny-grad",
	} {
		if got := c.accountID(label); got != want {
			t.Fatalf("accountID(%q) = %q, want %q", label, got, want)
		}
	}
	if got, want := c.AuthPath("Team A"), filepath.Join(dir, "acme-team-a.json"); got != want {
		t.Fatalf("AuthPath = %q, want %q", got, want)
	}
}

// TestLoginWithKeyPrimaryLabel checks that the admin's primary account keeps
// account_id == provider_id.
func TestLoginWithKeyPrimaryLabel(t *testing.T) {
	up := loginUpstream(t, "k")
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Label = "Acme Gateway"
	c := New("acme", settings, dir)
	res, err := c.LoginWithKey(context.Background(), &fakeUI{}, "k", provider.LoginOptions{Label: "Acme Gateway"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.ID != "acme" || res.AuthFile != filepath.Join(dir, "acme.json") {
		t.Fatalf("primary account = %+v", res)
	}
}

func TestLoginWithKeyReauthTargetsExistingAccount(t *testing.T) {
	up := loginUpstream(t, "k-new")
	defer up.Close()

	dir := t.TempDir()
	authPath := filepath.Join(dir, "acme.json")
	if err := SaveAuth(authPath, NewAuth("acme", "k-old", "Renamed Acme")); err != nil {
		t.Fatal(err)
	}
	c := New("acme", testSettings(up.URL), dir)
	res, err := c.LoginWithKey(context.Background(), &fakeUI{}, "k-new", provider.LoginOptions{
		Label:     "Renamed Acme",
		AccountID: "acme",
		AuthFile:  authPath,
	})
	if err != nil {
		t.Fatalf("re-auth: %v", err)
	}
	if res.ID != "acme" || res.AuthFile != authPath {
		t.Fatalf("re-auth res = %+v", res)
	}
	auth, err := c.LoadAuth(authPath)
	if err != nil || auth.APIKey != "k-new" {
		t.Fatalf("persisted = %+v, err=%v", auth, err)
	}
}
