package auth

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

func newMgr(t *testing.T, cfg *config.Config) *config.Manager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func TestAdminAuthGate(t *testing.T) {
	cfg := config.Default()
	mgr := newMgr(t, cfg)
	guard := AdminAuth(mgr)
	handler := guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// No password hash yet: first-run wizard state, group is open.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/admin/version", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("first-run code = %d, want 200", rec.Code)
	}

	// With a hash set the group is locked until M4 sessions exist.
	hash, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	cfg2 := config.Default()
	cfg2.Admin.PasswordHash = hash
	mgr2 := newMgr(t, cfg2)
	guard2 := AdminAuth(mgr2)
	handler2 := guard2(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec2 := httptest.NewRecorder()
	handler2.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/admin/version", nil))
	if rec2.Code != http.StatusUnauthorized {
		t.Errorf("locked code = %d, want 401", rec2.Code)
	}
}

func TestVerifyAdminPassword(t *testing.T) {
	hash, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Admin.PasswordHash = hash
	if !VerifyAdminPassword(cfg, "hunter2") {
		t.Error("correct password refused")
	}
	if VerifyAdminPassword(cfg, "wrong") {
		t.Error("wrong password accepted")
	}
	if VerifyAdminPassword(config.Default(), "anything") {
		t.Error("unconfigured instance must refuse all passwords")
	}
}

func TestConsumerKeyAuth(t *testing.T) {
	cfg := config.Default()
	mgr := newMgr(t, cfg)
	called := false
	handler := ConsumerKeyAuth(mgr)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	// No keys configured: open access (lab mode).
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", nil))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("open mode: code=%d called=%v", rec.Code, called)
	}

	// Keys configured: only bearers match.
	called = false
	cfg2 := config.Default()
	cfg2.Accounts = []config.Account{{ID: "main", Provider: "codex", AuthFile: "data/codex-main.json"}}
	cfg2.APIKeys = []config.APIKey{
		{Name: "fleet", Key: "hk-good", Accounts: []string{"main"}},
		{Name: "off", Key: "hk-disabled", Disabled: true},
	}
	mgr2 := newMgr(t, cfg2)
	handler2 := ConsumerKeyAuth(mgr2)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		scope := KeyScope(r)
		if len(scope) != 1 || scope[0] != "main" {
			t.Errorf("key scope = %v", scope)
		}
		w.WriteHeader(http.StatusOK)
	}))

	for _, tc := range []struct {
		name   string
		header string
		want   int
	}{
		{"good key", "Bearer hk-good", 200},
		{"wrong key", "Bearer hk-bad", 401},
		{"disabled key", "Bearer hk-disabled", 401},
		{"missing header", "", 401},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		handler2.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: code = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
