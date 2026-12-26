package server

// Tests for the admin audit trail: one admin_change event per successful
// durable admin state change, naming only the fields that changed, from the
// auth source that actually admitted the request.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/imluckii/hangar/internal/provider/zai"
)

type auditRecorded struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type auditCapture struct {
	mu      sync.Mutex
	records []auditRecorded
}

func (h *auditCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *auditCapture) Handle(_ context.Context, r slog.Record) error {
	rec := auditRecorded{level: r.Level, msg: r.Message, attrs: make(map[string]any)}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	return nil
}

func (h *auditCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *auditCapture) WithGroup(string) slog.Handler      { return h }

func (h *auditCapture) adminChanges() []auditRecorded {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]auditRecorded, 0, len(h.records))
	for _, rec := range h.records {
		if rec.msg == "admin_change" {
			out = append(out, rec)
		}
	}
	return out
}

func newAuditServer(t *testing.T, mutate func(*config.Config)) (*Server, *auditCapture, *config.Manager) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(cfg)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	capture := &auditCapture{}
	logger := slog.New(capture)
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Config: mgr, Logger: logger})
	return srv, capture, mgr
}

func auditCall(t *testing.T, s *Server, method, path, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func changedFieldsOf(t *testing.T, rec auditRecorded) []string {
	t.Helper()
	raw, ok := rec.attrs["changed_fields"].([]string)
	if !ok {
		t.Fatalf("changed_fields = %#v, want []string", rec.attrs["changed_fields"])
	}
	return raw
}

func TestAdminAuditRoutingRecordsOnlyChangedFields(t *testing.T) {
	srv, capture, mgr := newAuditServer(t, nil)
	body, err := json.Marshal(routingToDTO(config.Revision(srv.cfg.Current()), srv.cfg.Current().Routing))
	if err != nil {
		t.Fatal(err)
	}
	var in map[string]any
	if err := json.Unmarshal(body, &in); err != nil {
		t.Fatal(err)
	}
	in["strategy"] = config.StrategyRoundRobin
	changed, _ := json.Marshal(in)

	if code, out := auditCall(t, srv, "PUT", "/api/admin/routing", string(changed)); code != 200 {
		t.Fatalf("routing PUT: %d %s", code, out)
	}
	events := capture.adminChanges()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1: %+v", len(events), events)
	}
	ev := events[0]
	if ev.level != slog.LevelInfo {
		t.Errorf("level = %v, want INFO", ev.level)
	}
	if ev.attrs["actor"] != "bootstrap" || ev.attrs["object"] != "routing" || ev.attrs["action"] != "update" {
		t.Errorf("event = %+v", ev.attrs)
	}
	if fields := changedFieldsOf(t, ev); len(fields) != 1 || fields[0] != "strategy" {
		t.Errorf("changed_fields = %v, want [strategy]", fields)
	}

	// The same values again (under the fresh rev) are a no-op: nothing is
	// written and nothing is recorded.
	same, err := json.Marshal(routingToDTO(config.Revision(srv.cfg.Current()), srv.cfg.Current().Routing))
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if code, out := auditCall(t, srv, "PUT", "/api/admin/routing", string(same)); code != 200 {
		t.Fatalf("repeat routing PUT: %d %s", code, out)
	}
	after, err := os.Stat(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Error("a no-op routing PUT rewrote config.yaml")
	}
	if got := len(capture.adminChanges()); got != 1 {
		t.Errorf("no-op edit recorded %d events, want 1 total", got)
	}
}

func TestAdminAuditKeyLifecycle(t *testing.T) {
	srv, capture, _ := newAuditServer(t, nil)
	if code, out := auditCall(t, srv, "POST", "/api/admin/keys", `{"name":"laptop","rpm":30}`); code != 201 {
		t.Fatalf("create: %d %s", code, out)
	}
	if code, out := auditCall(t, srv, "PATCH", "/api/admin/keys/laptop", `{"rpm":60}`); code != 200 {
		t.Fatalf("patch: %d %s", code, out)
	}
	// Unchanged values must not produce an update success.
	if code, _ := auditCall(t, srv, "PATCH", "/api/admin/keys/laptop", `{"rpm":60}`); code != 200 {
		t.Fatal("no-op patch failed")
	}
	if code, out := auditCall(t, srv, "DELETE", "/api/admin/keys/laptop", ""); code != 200 {
		t.Fatalf("delete: %d %s", code, out)
	}

	events := capture.adminChanges()
	if len(events) != 3 {
		t.Fatalf("events = %d, want create+update+delete: %+v", len(events), events)
	}
	if events[0].attrs["action"] != "create" || events[0].attrs["object"] != "key" || events[0].attrs["object_id"] != "laptop" {
		t.Errorf("create event = %+v", events[0].attrs)
	}
	if events[1].attrs["action"] != "update" {
		t.Errorf("update event = %+v", events[1].attrs)
	}
	if fields := changedFieldsOf(t, events[1]); len(fields) != 1 || fields[0] != "rpm" {
		t.Errorf("update changed_fields = %v, want [rpm]", fields)
	}
	if events[2].attrs["action"] != "delete" {
		t.Errorf("delete event = %+v", events[2].attrs)
	}
	for _, ev := range events {
		if _, leaked := ev.attrs["key_hash"]; leaked {
			t.Fatal("audit event carried credential material")
		}
	}
}

func TestAdminAuditSettingsAndPassword(t *testing.T) {
	srv, capture, mgr := newAuditServer(t, nil)
	if code, out := auditCall(t, srv, "PUT", "/api/admin/settings", `{"bind":{"host":"127.0.0.1","port":19444}}`); code != 200 {
		t.Fatalf("settings PUT: %d %s", code, out)
	}
	events := capture.adminChanges()
	if len(events) != 1 {
		t.Fatalf("settings events = %d, want 1", len(events))
	}
	if events[0].attrs["object"] != "settings" {
		t.Errorf("settings event = %+v", events[0].attrs)
	}
	if fields := changedFieldsOf(t, events[0]); len(fields) != 1 || fields[0] != "server" {
		t.Errorf("settings changed_fields = %v, want [server]", fields)
	}

	// First-run bootstrap is a password create by the bootstrap actor.
	if code, out := auditCall(t, srv, "POST", "/api/admin/password", `{"password":"correct-horse"}`); code != 201 {
		t.Fatalf("bootstrap: %d %s", code, out)
	}
	events = capture.adminChanges()
	if len(events) != 2 {
		t.Fatalf("events after bootstrap = %d, want 2", len(events))
	}
	pw := events[1]
	if pw.attrs["actor"] != "bootstrap" || pw.attrs["object"] != "password" || pw.attrs["action"] != "create" {
		t.Errorf("password event = %+v", pw.attrs)
	}
	if _, err := config.Load(mgr.Path()); err != nil {
		t.Fatal(err)
	}
}

func TestAdminAuditActorSources(t *testing.T) {
	srv, _, _ := newAuditServer(t, func(c *config.Config) {
		c.Admin.PasswordHash = "$2a$10$unused" // lock the group; actor only
		c.Admin.AuthMode = config.AuthModeGateway
		c.Admin.GatewaySecret = "gateway-secret-1"
	})
	// A gateway-trusted request is attributed to the gateway.
	req := httptest.NewRequest("GET", "/api/admin/summary", nil)
	req.Header.Set(auth.TrustHeader, "gateway-secret-1")
	if got := srv.auditActor(req); got != auditActorGateway {
		t.Errorf("gateway actor = %q", got)
	}
	// A valid session is attributed to the session.
	token, err := srv.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/api/admin/summary", nil)
	req.AddCookie(&http.Cookie{Name: auth.AdminSessionCookie, Value: token})
	if got := srv.auditActor(req); got != auditActorSession {
		t.Errorf("session actor = %q", got)
	}
}

func TestNormalizeAuditFieldsDedupesSortsAndCaps(t *testing.T) {
	in := []string{"rpm", "disabled", "rpm", "", "accounts"}
	got := normalizeAuditFields(in)
	want := []string{"accounts", "disabled", "rpm"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("normalize = %v, want %v", got, want)
	}
	long := make([]string, 0, maxAuditFields+10)
	for i := 0; i < maxAuditFields+10; i++ {
		long = append(long, fmt.Sprintf("f%02d", i))
	}
	if capped := normalizeAuditFields(long); len(capped) != maxAuditFields {
		t.Fatalf("cap = %d, want %d", len(capped), maxAuditFields)
	}
}

// TestAuditUpdateWithNoChangeIsDropped proves the "no no-ops as successes"
// rule at the record layer.
func TestAuditUpdateWithNoChangeIsDropped(t *testing.T) {
	srv, capture, _ := newAuditServer(t, nil)
	req := httptest.NewRequest("PUT", "/api/admin/routing", nil)
	srv.auditAdminChange(req, auditObjectRouting, auditActionUpdate, "")
	if got := len(capture.adminChanges()); got != 0 {
		t.Fatalf("no-op update recorded %d events", got)
	}
	srv.auditAdminChange(req, auditObjectAccount, auditActionCreate, "a")
	if got := len(capture.adminChanges()); got != 1 {
		t.Fatalf("create recorded %d events, want 1", got)
	}
}

func TestAdminAuditAccountReauthRecordsRotateWithoutLeakingSecret(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer zk-bad-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.3"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dataDir, "zai-team.json")
	if err := zai.SaveAuth(authFile, zai.NewAuth("zk-initial", "Team")); err != nil {
		t.Fatal(err)
	}
	enabled := true
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Providers.Zai.Enabled = &enabled
	cfg.Providers.Zai.BaseURL = up.URL
	cfg.Accounts = []config.Account{{
		ID:       "zai-team",
		Provider: "zai",
		Label:    "Team",
		AuthFile: authFile,
	}}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	capture := &auditCapture{}
	logger := slog.New(capture)
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{"zai": zai.New(cfg.Providers.Zai, dataDir)}
	p := pool.New(mgr, provs, logger)
	p.Report("zai-team", &provider.StatusError{Code: http.StatusUnauthorized, Body: `{"error":"bad key"}`})
	srv := New(Options{Config: mgr, Pool: p, Providers: provs, Logger: logger})
	srv.quotaReports["zai-team"] = &quotaReport{
		AccountID: "zai-team",
		Provider:  "zai",
		Stale:     true,
		Err:       "usage check failed (upstream status 401)",
	}

	// Failed re-auth must emit no audit event.
	if code, _ := auditCall(t, srv, "POST", "/api/admin/accounts/zai-team/reauth/key", `{"key":"zk-bad-secret"}`); code != 400 {
		t.Fatalf("bad key reauth = %d, want 400", code)
	}
	if got := len(capture.adminChanges()); got != 0 {
		t.Fatalf("failed reauth recorded %d audit events, want 0", got)
	}
	if rep := srv.quotaReportFor("zai-team"); rep == nil || !rep.Stale {
		t.Fatalf("failed reauth cleared stale quota report: %+v", rep)
	}

	// Successful re-auth clears the cooldown, resets the stale quota report,
	// and audits object=account action=rotate.
	const secret = "zk-super-secret-rotated"
	if code, body := auditCall(t, srv, "POST", "/api/admin/accounts/zai-team/reauth/key", `{"key":"`+secret+`"}`); code != 200 {
		t.Fatalf("reauth key = %d %s", code, body)
	}
	if rep := srv.quotaReportFor("zai-team"); rep != nil {
		t.Fatalf("stale quota report survived reauth: %+v", rep)
	}
	events := capture.adminChanges()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1: %+v", len(events), events)
	}
	ev := events[0]
	if ev.attrs["object"] != auditObjectAccount || ev.attrs["action"] != auditActionRotate || ev.attrs["object_id"] != "zai-team" {
		t.Fatalf("audit event = %+v", ev.attrs)
	}
	fields := changedFieldsOf(t, ev)
	if fmt.Sprint(fields) != "[cooldown credentials]" {
		t.Fatalf("changed_fields = %v, want [cooldown credentials]", fields)
	}
	for k, v := range ev.attrs {
		if strings.Contains(fmt.Sprint(v), secret) {
			t.Fatalf("audit attr %s leaked secret", k)
		}
	}
}
