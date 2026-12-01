package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// ---- parser fixtures: the exact response shapes verified live ----

const opencodeGoUsageFixture = `{
  "usage": {
    "rolling": {"status": "ok", "percent": 3, "resetsAt": "2026-11-23T12:39:46.000Z"},
    "weekly":  {"status": "ok", "percent": 4, "resetsAt": "2026-11-30T00:00:00.000Z"},
    "monthly": {"status": "ok", "percent": 34, "resetsAt": "2026-12-03T15:53:42.000Z"}
  }
}`

const zaiQuotaFixture = `{
  "code": 200,
  "msg": "Operation successful",
  "data": {
    "limits": [
      {"type": "TIME_LIMIT", "unit": 5, "number": 1, "usage": 4000, "currentValue": 732,
       "remaining": 3268, "percentage": 18, "nextResetTime": 1795454676979,
       "usageDetails": [{"modelCode": "search-prime", "usage": 673}]},
      {"type": "TOKENS_LIMIT", "unit": 3, "number": 5, "percentage": 6,
       "nextResetTime": 1795437000836}
    ]
  },
  "success": true
}`

const grokBillingFixture = `{
  "config": {
    "currentPeriod": {
      "type": "USAGE_PERIOD_TYPE_WEEKLY",
      "start": "2026-11-17T14:31:17.404+00:00",
      "end": "2026-11-24T14:31:17.404+00:00"
    },
    "creditUsagePercent": 40.0,
    "productUsage": [
      {"product": "Api", "usagePercent": 21.0}
    ],
    "prepaidBalance": {"val": 0}
  }
}`

const cursorPeriodFixture = `{"planUsage": {"autoPercentUsed": 12.5, "apiPercentUsed": 4}, "billingCycleEnd": "1795437000836"}`

// wham/usage for one pooled Codex account (shape verified live 2026-12-01;
// ids and email anonymized). The second pooled account answers the same
// shape with primary used_percent 0, which is the case the poller exists for.
const codexUsageFixture = `{
  "user_id": "user-example",
  "account_id": "00000000-0000-4000-8000-000000000001",
  "email": "codex@example.com",
  "plan_type": "plus",
  "rate_limit": {
    "allowed": true,
    "limit_reached": false,
    "primary_window": {"used_percent": 52, "limit_window_seconds": 18000, "reset_after_seconds": 15420, "reset_at": 1796124177},
    "secondary_window": {"used_percent": 80, "limit_window_seconds": 604800, "reset_after_seconds": 466836, "reset_at": 1796575594}
  },
  "code_review_rate_limit": null,
  "additional_rate_limits": null,
  "credits": {"has_credits": false, "unlimited": false}
}`

func TestParseCodexUsageBothWindows(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ws, err := parseCodexUsage([]byte(codexUsageFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 {
		t.Fatalf("windows = %+v, want the 5-hour + Weekly pair", ws)
	}
	// Same keys and labels as the response-head pair, so both sources land
	// on the same history rows and the panel shows one line per window.
	if ws[0].Key != "5-hour" || ws[0].Label != "5-hour window" || ws[0].PercentUsed != 52 || ws[0].WindowSeconds != 18000 {
		t.Errorf("primary = %+v", ws[0])
	}
	if ws[1].Key != "weekly" || ws[1].Label != "Weekly" || ws[1].PercentUsed != 80 || ws[1].WindowSeconds != 604800 {
		t.Errorf("secondary = %+v", ws[1])
	}
	// The absolute reset epoch is authoritative over reset_after_seconds.
	if ws[0].ResetsAt == nil || !ws[0].ResetsAt.Equal(time.Unix(1796124177, 0).UTC()) {
		t.Errorf("primary reset = %v", ws[0].ResetsAt)
	}
	if ws[1].ResetsAt == nil || !ws[1].ResetsAt.Equal(time.Unix(1796575594, 0).UTC()) {
		t.Errorf("secondary reset = %v", ws[1].ResetsAt)
	}
	// A fresh account reports 0% used with the same shape: a window, not a gap.
	fresh := strings.Replace(codexUsageFixture, `"used_percent": 52`, `"used_percent": 0`, 1)
	ws, err = parseCodexUsage([]byte(fresh), now)
	if err != nil || len(ws) != 2 || ws[0].PercentUsed != 0 {
		t.Fatalf("fresh account windows = %+v, err = %v", ws, err)
	}
	// Missing rate_limit and a used_percent-less body are errors, never
	// invented zeros.
	for _, bad := range []string{`{"plan_type":"plus"}`, `{"rate_limit":{"primary_window":{"limit_window_seconds":18000}}}`} {
		if _, err := parseCodexUsage([]byte(bad), now); err == nil {
			t.Errorf("parseCodexUsage(%s) = nil error, want failure", bad)
		}
	}
	// reset_after_seconds alone still yields a reset instant.
	rel := `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`
	ws, err = parseCodexUsage([]byte(rel), now)
	if err != nil || len(ws) != 1 || ws[0].ResetsAt == nil || !ws[0].ResetsAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("relative reset windows = %+v, err = %v", ws, err)
	}
}

func TestParseOpencodeGoUsage(t *testing.T) {
	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	windows, err := parseOpencodeGoUsage([]byte(opencodeGoUsageFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 3 {
		t.Fatalf("windows = %d, want 3", len(windows))
	}
	want := []struct {
		key, label string
		pct        float64
		seconds    int
	}{{"rolling", "Rolling", 3, 0}, {"weekly", "Weekly", 4, 604800}, {"monthly", "Monthly", 34, 2592000}}
	for i, w := range want {
		got := windows[i]
		if got.Key != w.key || got.Label != w.label || got.PercentUsed != w.pct || got.WindowSeconds != w.seconds {
			t.Errorf("window[%d] = %+v, want %+v", i, got, w)
		}
		if got.ResetsAt == nil {
			t.Errorf("window[%d] has no absolute reset", i)
		}
	}
	if got := windows[0].ResetsInSeconds; got != 4*3600+39*60+46 {
		t.Errorf("rolling resets_in_seconds = %d", got)
	}
}

func TestParseZaiQuotaIgnoresTimeLimit(t *testing.T) {
	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	windows, err := parseZaiQuota([]byte(zaiQuotaFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("windows = %+v, want exactly the 5-hour token window", windows)
	}
	w := windows[0]
	if w.Key != "5-hour" || w.Label != "5-hour window" || w.PercentUsed != 6 || w.WindowSeconds != 18000 {
		t.Errorf("window = %+v", w)
	}
	if w.ResetsAt == nil || w.ResetsAt.UnixMilli() != 1795437000836 {
		t.Errorf("reset = %v, want epoch-ms value", w.ResetsAt)
	}
}

func TestParseZaiQuotaWeeklyWhenPresent(t *testing.T) {
	now := time.Now()
	fixture := `{"data":{"limits":[
	  {"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":6,"nextResetTime":1795437000836},
	  {"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":12,"nextResetTime":1796030000000}
	]}}`
	windows, err := parseZaiQuota([]byte(fixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 || windows[1].Key != "weekly" || windows[1].PercentUsed != 12 {
		t.Errorf("windows = %+v", windows)
	}
}

func TestParseGrokBillingUsesPercentAndPeriodEnd(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	windows, err := parseGrokBilling([]byte(grokBillingFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 {
		t.Fatalf("windows = %+v", windows)
	}
	w := windows[0]
	if w.Key != "weekly" || w.Label != "Weekly" || w.PercentUsed != 40 {
		t.Errorf("window = %+v", w)
	}
	if w.ResetsAt == nil || w.ResetsAt.Format(time.RFC3339) != "2026-11-24T14:31:17Z" {
		t.Errorf("reset = %v", w.ResetsAt)
	}
	if w.WindowSeconds != 7*24*3600 {
		t.Errorf("window_seconds = %d", w.WindowSeconds)
	}
}

func TestParseCursorPeriodUsage(t *testing.T) {
	now := time.Now()
	windows, err := parseCursorPeriodUsage([]byte(cursorPeriodFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 {
		t.Fatalf("windows = %+v", windows)
	}
	if windows[0].Label != "Cursor Models" || windows[0].PercentUsed != 12.5 {
		t.Errorf("cursor models = %+v", windows[0])
	}
	if windows[1].Label != "Other Models" || windows[1].PercentUsed != 4 {
		t.Errorf("other models = %+v", windows[1])
	}
	if windows[0].ResetsAt == nil || windows[0].ResetsAt.UnixMilli() != 1795437000836 {
		t.Errorf("reset = %v", windows[0].ResetsAt)
	}
}

func TestParseCursorPeriodUsageEpochNumberAndBounds(t *testing.T) {
	now := time.Now()
	// billingCycleEnd also arrives as a bare epoch number on some replies;
	// 0 and 100 must survive as real percentages, not be dropped or rescaled.
	fixture := `{"planUsage":{"autoPercentUsed":100,"apiPercentUsed":0},"billingCycleEnd":1795437000836}`
	windows, err := parseCursorPeriodUsage([]byte(fixture), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 {
		t.Fatalf("windows = %+v", windows)
	}
	if windows[0].PercentUsed != 100 || windows[1].PercentUsed != 0 {
		t.Errorf("percentages = %v / %v, want 100 / 0", windows[0].PercentUsed, windows[1].PercentUsed)
	}
	if windows[0].ResetsAt == nil || windows[0].ResetsAt.UnixMilli() != 1795437000836 {
		t.Errorf("reset = %v", windows[0].ResetsAt)
	}
}

// ---- poller: bounded, cached, telemetry-only ----

type fakeQuotaProvider struct {
	name      string
	token     string
	accountID string
}

func (f *fakeQuotaProvider) Name() string { return f.name }
func (f *fakeQuotaProvider) Login(context.Context, provider.LoginUI, provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeQuotaProvider) Refresh(context.Context, provider.Account) error { return nil }
func (f *fakeQuotaProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (f *fakeQuotaProvider) Execute(context.Context, provider.Account, *provider.Request) (*provider.Response, error) {
	return nil, errors.New("inference is not part of a usage check")
}
func (f *fakeQuotaProvider) AccessToken(context.Context, provider.Account) (string, string, error) {
	return f.token, f.accountID, nil
}

type quotaFixtureUpstream struct {
	mu            sync.Mutex
	calls         []string
	fail          bool
	lastAuth      string
	lastAccountID string
}

func (u *quotaFixtureUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.calls = append(u.calls, r.Method+" "+r.URL.Path)
	u.lastAuth = r.Header.Get("Authorization")
	u.lastAccountID = r.Header.Get("Chatgpt-Account-Id")
	fail := u.fail
	u.mu.Unlock()
	if fail {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/zen/go/v1/usage":
		_, _ = io.WriteString(w, opencodeGoUsageFixture)
	case "/api/monitor/usage/quota/limit":
		_, _ = io.WriteString(w, zaiQuotaFixture)
	case "/v1/billing":
		_, _ = io.WriteString(w, grokBillingFixture)
	case "/backend-api/wham/usage":
		// The Codex backend routes by the chatgpt workspace id; without it
		// the read would land on the wrong account or 401.
		if r.Header.Get("Chatgpt-Account-Id") != "acct-codex" {
			http.Error(w, "missing workspace id", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, codexUsageFixture)
	case "/aiserver.v1.DashboardService/GetCurrentPeriodUsage":
		if r.Method != http.MethodPost {
			http.Error(w, "want POST", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Connect-Protocol-Version") != "1" {
			http.Error(w, "connect version", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, cursorPeriodFixture)
	default:
		http.Error(w, "unexpected inference path", http.StatusNotFound)
	}
}

func newQuotaTestServer(t *testing.T, upstreamURL string) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	accounts := []config.Account{
		{ID: "go", Provider: "opencode-go", Label: "Open Code Go", AuthFile: filepath.Join(cfg.DataDir, "go.json")},
		{ID: "zai", Provider: "zai", Label: "Z AI Coding Plan", AuthFile: filepath.Join(cfg.DataDir, "zai.json")},
		{ID: "grok", Provider: "grok", Label: "Grok", AuthFile: filepath.Join(cfg.DataDir, "grok.json")},
		{ID: "codex", Provider: "codex", Label: "Codex", AuthFile: filepath.Join(cfg.DataDir, "codex.json")},
	}
	for _, a := range accounts {
		if err := os.WriteFile(a.AuthFile, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Accounts = accounts
	cfg.Providers.OpencodeGo.BaseURL = upstreamURL + "/zen/go/v1"
	cfg.Providers.Zai.BaseURL = upstreamURL + "/api/coding/paas/v4"
	cfg.Providers.Grok.BaseURL = upstreamURL + "/v1"
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]provider.Provider{
		"opencode-go": &fakeQuotaProvider{name: "opencode-go", token: "go-token"},
		"zai":         &fakeQuotaProvider{name: "zai", token: "zai-key"},
		"grok":        &fakeQuotaProvider{name: "grok", token: "grok-token"},
		"codex":       &fakeQuotaProvider{name: "codex", token: "codex-token", accountID: "acct-codex"},
	}
	// Codex's usage URL is fixed in production; the fixture server stands in.
	prev := codexUsageURL
	codexUsageURL = upstreamURL + "/backend-api/wham/usage"
	t.Cleanup(func() { codexUsageURL = prev })
	return New(Options{Config: mgr, Pool: pool.New(mgr, providers, logger), Providers: providers, Logger: logger})
}

func TestQuotaPollersCacheAndOnlyCallUsageEndpoints(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	s := newQuotaTestServer(t, ts.URL)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now)
	if got := len(up.calls); got != 4 {
		t.Fatalf("first poll calls = %v, want 4", up.calls)
	}

	// Within the 5m cache window nothing goes upstream again.
	s.PollQuotaReports(context.Background(), now.Add(time.Minute))
	if got := len(up.calls); got != 4 {
		t.Fatalf("cached poll added calls: %v", up.calls)
	}

	goReport := s.quotaReportFor("go")
	if goReport == nil || len(goReport.Windows) != 3 || goReport.Windows[0].Label != "Rolling" {
		t.Fatalf("go report = %+v", goReport)
	}
	zaiReport := s.quotaReportFor("zai")
	if zaiReport == nil || len(zaiReport.Windows) != 1 || zaiReport.Windows[0].Label != "5-hour window" {
		t.Fatalf("zai report = %+v", zaiReport)
	}
	grokReport := s.quotaReportFor("grok")
	if grokReport == nil || len(grokReport.Windows) != 1 || grokReport.Windows[0].PercentUsed != 40 {
		t.Fatalf("grok report = %+v", grokReport)
	}
	// Every pooled Codex account reports its own pair, whether or not it has
	// served a request yet; the read rides the workspace id.
	codexReport := s.quotaReportFor("codex")
	if codexReport == nil || codexReport.Stale || len(codexReport.Windows) != 2 {
		t.Fatalf("codex report = %+v", codexReport)
	}
	if codexReport.Windows[0].Key != "5-hour" || codexReport.Windows[0].PercentUsed != 52 ||
		codexReport.Windows[1].Key != "weekly" || codexReport.Windows[1].PercentUsed != 80 {
		t.Errorf("codex windows = %+v", codexReport.Windows)
	}

	// Only telemetry GETs, exactly the four usage endpoints.
	for _, call := range up.calls {
		if !strings.HasPrefix(call, "GET ") {
			t.Errorf("non-GET usage call: %s", call)
		}
		switch strings.TrimPrefix(call, "GET ") {
		case "/zen/go/v1/usage", "/api/monitor/usage/quota/limit", "/v1/billing", "/backend-api/wham/usage":
		default:
			t.Errorf("usage poller called an unexpected path: %s", call)
		}
	}

	// Z.AI wants the raw API key (no Bearer); the fake provider's token is
	// the only credential involved and it never appears in logs.
	up.mu.Lock()
	auth := up.lastAuth
	up.mu.Unlock()
	if auth != "" && strings.HasPrefix(auth, "Bearer zai-key") {
		t.Error("zai received a Bearer token; the monitor expects the raw key")
	}

	// The next interval polls again.
	s.PollQuotaReports(context.Background(), now.Add(6*time.Minute))
	if got := len(up.calls); got != 8 {
		t.Fatalf("second interval calls = %v, want 8", up.calls)
	}

	// GET /api/admin/accounts exposes the same windows on the account DTO
	// (quota for the polled provider, limits.windows for the UI).
	var goDTO accountDTO
	found := false
	for _, dto := range s.accountsWithUsage(context.Background()) {
		if dto.ID == "go" {
			goDTO = dto
			found = true
		}
	}
	if !found {
		t.Fatal("go account missing from the accounts DTO")
	}
	if goDTO.Quota == nil || len(goDTO.Quota.Windows) != 3 {
		t.Fatalf("go quota = %+v", goDTO.Quota)
	}
	if goDTO.Limits == nil || len(goDTO.Limits.Windows) != 3 {
		t.Fatalf("go limits.windows = %+v", goDTO.Limits)
	}
	if goDTO.Limits.Windows[0].Label != "Rolling" || goDTO.Limits.Windows[2].Label != "Monthly" {
		t.Errorf("go window labels = %+v", goDTO.Limits.Windows)
	}
}

func TestQuotaPollerKeepsLastGoodOnFailure(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	s := newQuotaTestServer(t, ts.URL)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now)
	before := s.quotaReportFor("go")
	if before == nil || len(before.Windows) != 3 {
		t.Fatalf("first report = %+v", before)
	}

	up.mu.Lock()
	up.fail = true
	up.mu.Unlock()
	s.PollQuotaReports(context.Background(), now.Add(6*time.Minute))
	after := s.quotaReportFor("go")
	if after == nil {
		t.Fatal("report disappeared on failure")
	}
	if !after.Stale || after.Err == "" {
		t.Errorf("report should be stale with an error: %+v", after)
	}
	if len(after.Windows) != 3 || after.Windows[0].PercentUsed != 3 {
		t.Errorf("last good windows were not retained: %+v", after.Windows)
	}
	if !after.CapturedAt.Equal(before.CapturedAt) {
		t.Errorf("captured_at moved on failure: %v -> %v", before.CapturedAt, after.CapturedAt)
	}
}

func TestCursorReporterOptionalAndHourly(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()

	// No configured file: not connected, no request.
	s := newQuotaTestServer(t, ts.URL)
	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollCursorQuota(context.Background(), now)
	if rep := s.cursorReportCopy(); rep == nil || rep.Connected || rep.Err == "" {
		t.Fatalf("cursor without a file = %+v, want not connected with a reason", rep)
	}
	if len(up.calls) != 0 {
		t.Fatalf("cursor without a file placed calls: %v", up.calls)
	}

	// Explicit file: one POST, then cached for an hour.
	dir := t.TempDir()
	authFile := filepath.Join(dir, "cursor-auth.json")
	if err := os.WriteFile(authFile, []byte(`{"access_token":"cursor-session"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := newQuotaTestServer(t, ts.URL)
	_, err := s2.cfg.Edit(func(c *config.Config) {
		c.Providers.Cursor.AuthFile = authFile
		c.Providers.Cursor.BaseURL = ts.URL
	})
	if err != nil {
		t.Fatal(err)
	}
	s2.PollCursorQuota(context.Background(), now)
	if got := len(up.calls); got != 1 {
		t.Fatalf("cursor calls = %v, want one", up.calls)
	}
	if up.calls[0] != "POST /aiserver.v1.DashboardService/GetCurrentPeriodUsage" {
		t.Errorf("cursor call = %s", up.calls[0])
	}
	rep := s2.cursorReportCopy()
	if rep == nil || !rep.Connected || len(rep.Windows) != 2 {
		t.Fatalf("cursor report = %+v", rep)
	}
	s2.PollCursorQuota(context.Background(), now.Add(30*time.Minute))
	if got := len(up.calls); got != 1 {
		t.Fatalf("cursor hourly cache ignored: %v", up.calls)
	}
	s2.PollCursorQuota(context.Background(), now.Add(61*time.Minute))
	if got := len(up.calls); got != 2 {
		t.Fatalf("cursor should poll again after an hour: %v", up.calls)
	}
	// The account list exposes the reporter entry (and Cursor as not a pool
	// account, so only the reporter list carries it).
	if reps := s2.quotaReportersDTO(); len(reps) == 0 || reps[len(reps)-1].Provider != "cursor" {
		t.Errorf("quota reporters = %+v", reps)
	}
}

func TestWindowsFromSnapshotKeepsCodexPair(t *testing.T) {
	captured := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	snap := &provider.RateLimitSnapshot{
		CapturedAt: captured,
		Primary:    &provider.WindowLimit{PercentUsed: 31.5, WindowSeconds: 18000, ResetsInSeconds: 5400},
		Secondary:  &provider.WindowLimit{PercentUsed: 12, WindowSeconds: 604800, ResetsInSeconds: 86400},
	}
	windows := windowsFromSnapshot(snap)
	if len(windows) != 2 {
		t.Fatalf("windows = %+v", windows)
	}
	if windows[0].Label != "5-hour window" || windows[0].PercentUsed != 31.5 || windows[0].ResetsAt == nil {
		t.Errorf("primary = %+v", windows[0])
	}
	if windows[1].Label != "Weekly" || windows[1].PercentUsed != 12 {
		t.Errorf("secondary = %+v", windows[1])
	}
}

// Keep the fixture decodable as JSON (guards accidental edits).
func TestQuotaFixturesAreJSON(t *testing.T) {
	for name, fixture := range map[string]string{
		"opencode-go": opencodeGoUsageFixture,
		"zai":         zaiQuotaFixture,
		"grok":        grokBillingFixture,
		"cursor":      cursorPeriodFixture,
	} {
		if !json.Valid([]byte(fixture)) {
			t.Errorf("%s fixture is not JSON", name)
		}
	}
}

// Polled reports persist per-window rows with their upstream key and label
// and the observation time, while a failed check persists nothing.
func TestQuotaWindowSnapshotsKeepLabels(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * time.Hour)
	report := &quotaReport{
		AccountID: "go", Provider: "opencode-go", Connected: true, CapturedAt: now,
		Windows: []provider.UsageWindow{
			{Key: "rolling", Label: "Rolling", PercentUsed: 3},
			{Key: "weekly", Label: "Weekly", PercentUsed: 4, WindowSeconds: 7 * 24 * 3600, ResetsAt: &reset},
		},
	}
	snaps := quotaWindowSnapshots(report, now.Add(time.Minute))
	if len(snaps) != 2 {
		t.Fatalf("snapshots = %+v, want 2", snaps)
	}
	if snaps[0].TS != now.Add(time.Minute) || snaps[0].Key != "rolling" || snaps[0].Label != "Rolling" {
		t.Errorf("rolling snapshot = %+v", snaps[0])
	}
	if snaps[1].Key != "weekly" || snaps[1].Label != "Weekly" ||
		snaps[1].WindowSeconds != 7*24*3600 || snaps[1].ResetsAt == nil {
		t.Errorf("weekly snapshot = %+v", snaps[1])
	}

	// A failed check carries the last good windows but is not a new
	// observation; a never-connected report has no windows to save.
	stale := *report
	stale.Stale = true
	if got := quotaWindowSnapshots(&stale, now); got != nil {
		t.Errorf("stale report persisted windows: %+v", got)
	}
	disconnected := *report
	disconnected.Connected = false
	if got := quotaWindowSnapshots(&disconnected, now); got != nil {
		t.Errorf("disconnected report persisted windows: %+v", got)
	}
}
