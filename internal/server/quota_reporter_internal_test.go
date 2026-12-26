package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	failStatus    int
	lastAuth      string
	lastAccountID string
}

func (u *quotaFixtureUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.calls = append(u.calls, r.Method+" "+r.URL.Path)
	u.lastAuth = r.Header.Get("Authorization")
	u.lastAccountID = r.Header.Get("Chatgpt-Account-Id")
	fail, failStatus := u.fail, u.failStatus
	u.mu.Unlock()
	if fail {
		if failStatus == 0 {
			failStatus = http.StatusServiceUnavailable
		}
		http.Error(w, "upstream down", failStatus)
		return
	}
	switch r.URL.Path {
	case "/zen/go/v1/usage":
		_, _ = io.WriteString(w, opencodeGoUsageFixture)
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
	default:
		// Any Cursor or inference path lands here; the poller must never
		// call one.
		http.Error(w, "unexpected path", http.StatusNotFound)
	}
}

func newQuotaTestServer(t *testing.T, upstreamURL string) *Server {
	t.Helper()
	return newQuotaTestServerWithLogger(t, upstreamURL,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func newQuotaTestServerWithLogger(t *testing.T, upstreamURL string, logger *slog.Logger) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(dir, "data")
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	accounts := []config.Account{
		{ID: "go", Provider: "opencode-go", Label: "Open Code Go", AuthFile: filepath.Join(cfg.DataDir, "go.json")},
		{ID: "grok", Provider: "grok", Label: "Grok", AuthFile: filepath.Join(cfg.DataDir, "grok.json")},
		{ID: "codex", Provider: "codex", Label: "Codex", AuthFile: filepath.Join(cfg.DataDir, "codex.json")},
	}
	for _, a := range accounts {
		if err := os.WriteFile(a.AuthFile, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	enabled := true
	cfg.Accounts = accounts
	cfg.Providers.OpencodeGo.BaseURL = upstreamURL + "/zen/go/v1"
	cfg.Providers.OpencodeGo.Enabled = &enabled
	cfg.Providers.Grok.BaseURL = upstreamURL + "/v1"
	cfg.Providers.Grok.Enabled = &enabled
	cfg.Providers.Codex.Enabled = &enabled
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]provider.Provider{
		"opencode-go": &fakeQuotaProvider{name: "opencode-go", token: "go-token"},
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
	if got := len(up.calls); got != 3 {
		t.Fatalf("first poll calls = %v, want 3", up.calls)
	}

	// Within the 5m cache window nothing goes upstream again.
	s.PollQuotaReports(context.Background(), now.Add(time.Minute))
	if got := len(up.calls); got != 3 {
		t.Fatalf("cached poll added calls: %v", up.calls)
	}

	goReport := s.quotaReportFor("go")
	if goReport == nil || len(goReport.Windows) != 3 || goReport.Windows[0].Label != "Rolling" {
		t.Fatalf("go report = %+v", goReport)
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

	// Only telemetry GETs, exactly the three usage endpoints.
	for _, call := range up.calls {
		if !strings.HasPrefix(call, "GET ") {
			t.Errorf("non-GET usage call: %s", call)
		}
		switch strings.TrimPrefix(call, "GET ") {
		case "/zen/go/v1/usage", "/v1/billing", "/backend-api/wham/usage":
		default:
			t.Errorf("usage poller called an unexpected path: %s", call)
		}
	}

	// The next interval polls again.
	s.PollQuotaReports(context.Background(), now.Add(6*time.Minute))
	if got := len(up.calls); got != 6 {
		t.Fatalf("second interval calls = %v, want 6", up.calls)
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

func TestQuotaPollLiftsStaleQuotaBench(t *testing.T) {
	now := time.Now().UTC()
	body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_at":%d}}}`,
		now.Add(5*time.Hour).Unix(), now.Add(8*24*time.Hour).Unix())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer ts.Close()
	s := newQuotaTestServer(t, ts.URL)

	// A spent weekly window whose 429 advertised a reset 67 hours out.
	s.pool.Report("codex", &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, now.Add(67*time.Hour).Unix()),
	})
	if got := poolStateOf(s, "codex"); got != pool.StateCooldown {
		t.Fatalf("state before poll = %q, want cooldown", got)
	}
	// The poll sees a weekly period that began a day after the bench.
	s.PollQuotaReports(context.Background(), now.Add(time.Minute))
	if got := poolStateOf(s, "codex"); got != pool.StateActive {
		t.Fatalf("state after poll = %q, want active", got)
	}
}

func poolStateOf(s *Server, id string) string {
	for _, st := range s.pool.Statuses() {
		if st.ID == id {
			return st.State
		}
	}
	return ""
}

func TestCursorRetiredNoReporterDTOOrRemoteCall(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()

	dir := t.TempDir()
	authFile := filepath.Join(dir, "cursor-auth.json")
	if err := os.WriteFile(authFile, []byte(`{"access_token":"cursor-session"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newQuotaTestServer(t, ts.URL)
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Providers.Cursor.AuthFile = authFile
		c.Providers.Cursor.BaseURL = ts.URL
	}); err != nil {
		t.Fatal(err)
	}
	s.PollQuotaReports(context.Background(), time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC))
	for _, call := range up.calls {
		if strings.Contains(call, "DashboardService") {
			t.Fatalf("Cursor was called: %s", call)
		}
	}
	if s.cursorReport != nil {
		t.Fatalf("Cursor report was written: %+v", s.cursorReport)
	}
	for _, rep := range s.quotaReportersDTO() {
		if rep.Provider == "cursor" {
			t.Fatalf("Cursor reporter DTO = %+v", rep)
		}
	}
}

func TestQuotaPollersSkipUnavailableProviders(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	s := newQuotaTestServer(t, ts.URL)
	disabled := false
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Providers.OpencodeGo.Enabled = &disabled
		c.Providers.Grok.Enabled = &disabled
		c.Providers.Codex.Enabled = &disabled
	}); err != nil {
		t.Fatal(err)
	}
	s.PollQuotaReports(context.Background(), time.Now())
	if len(up.calls) != 0 {
		t.Fatalf("unavailable providers were polled: %v", up.calls)
	}
	if reps := s.quotaReportersDTO(); len(reps) != 0 {
		t.Errorf("reports exist for unavailable providers: %+v", reps)
	}
}

// LOG-05: the first failure in a class logs WARN, repeats log DEBUG, a class
// change logs WARN again, and recovery logs INFO with the previous class and
// duration. No raw error and no upstream body ever reaches the log.
func TestQuotaPollTransitionLogging(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newQuotaTestServerWithLogger(t, ts.URL, logger)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now) // success: no transition line

	setFail := func(status int) {
		up.mu.Lock()
		up.fail = true
		up.failStatus = status
		up.mu.Unlock()
	}
	setFail(http.StatusServiceUnavailable)
	s.PollQuotaReports(context.Background(), now.Add(6*time.Minute))
	s.PollQuotaReports(context.Background(), now.Add(12*time.Minute))
	setFail(http.StatusTooManyRequests)
	s.PollQuotaReports(context.Background(), now.Add(18*time.Minute))
	up.mu.Lock()
	up.fail = false
	up.mu.Unlock()
	s.PollQuotaReports(context.Background(), now.Add(24*time.Minute))

	var goRecords []map[string]any
	for _, rec := range quotaLogRecords(t, &buf) {
		if rec["account_id"] == "go" && rec["msg"] != "quota_poll_skipped" {
			goRecords = append(goRecords, rec)
		}
	}
	want := []struct {
		level, msg, class, since string
		status                   int
		staleMS                  int64
	}{
		{"WARN", "quota_poll_failed", "transient", "2026-11-23T08:06:00Z", 503, 0},
		{"DEBUG", "quota_poll_failed", "transient", "2026-11-23T08:06:00Z", 503, 360000},
		{"WARN", "quota_poll_failed", "quota", "2026-11-23T08:18:00Z", 429, 0},
		{"INFO", "quota_poll_recovered", "quota", "2026-11-23T08:18:00Z", 0, 360000},
	}
	if len(goRecords) != len(want) {
		t.Fatalf("go transition records = %d, want %d: %+v", len(goRecords), len(want), goRecords)
	}
	for i, w := range want {
		rec := goRecords[i]
		if rec["level"] != w.level || rec["msg"] != w.msg || rec["class"] != w.class ||
			rec["since"] != w.since || rec["provider"] != "opencode-go" {
			t.Errorf("record[%d] = %+v, want %+v", i, rec, w)
		}
		if _, ok := rec["error"]; ok {
			t.Errorf("record[%d] carries a raw error: %+v", i, rec)
		}
		status, _ := rec["upstream_status"].(float64)
		if int(status) != w.status {
			t.Errorf("record[%d] upstream_status = %v, want %d", i, rec["upstream_status"], w.status)
		}
		stale, _ := rec["stale_ms"].(float64)
		if int64(stale) != w.staleMS {
			t.Errorf("record[%d] stale_ms = %v, want %d", i, rec["stale_ms"], w.staleMS)
		}
	}
}

// usageHits counts the fake upstream's calls per account.
func usageHits(up *quotaFixtureUpstream) map[string]int {
	out := map[string]int{}
	for _, call := range up.calls {
		switch call {
		case "GET /zen/go/v1/usage":
			out["go"]++
		case "GET /v1/billing":
			out["grok"]++
		case "GET /backend-api/wham/usage":
			out["codex"]++
		}
	}
	return out
}

// authFileOf resolves one account's credentials file as the pool sees it.
func authFileOf(s *Server, id string) string {
	for _, st := range s.pool.Statuses() {
		if st.ID == id {
			return st.AuthFile
		}
	}
	return ""
}

// A pass is due a whole interval after the last one. Comparing two
// wall-clock captures with "<" skipped it whenever the second landed a
// moment before the first one's delay, and the account went two intervals
// without a reading.
func TestQuotaPollerPassIsDueAtTheInterval(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	s := newQuotaTestServer(t, ts.URL)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now)
	// A microsecond short of the interval is the interval: scheduling
	// jitter, not an early poll.
	s.PollQuotaReports(context.Background(), now.Add(quotaPollEvery-time.Microsecond))
	if got := usageHits(up); got["go"] != 2 || got["grok"] != 2 || got["codex"] != 2 {
		t.Fatalf("hits one interval less 1us later = %v, want a second reading for every account", got)
	}
	// Genuinely inside the window nothing goes upstream.
	s.PollQuotaReports(context.Background(), now.Add(quotaPollEvery+time.Minute))
	if got := usageHits(up); got["go"] != 2 || got["grok"] != 2 || got["codex"] != 2 {
		t.Fatalf("hits one minute into the second window = %v, want none", got)
	}

	fresh := newQuotaTestServer(t, ts.URL)
	fresh.PollQuotaReports(context.Background(), now)
	fresh.PollQuotaReports(context.Background(), now.Add(quotaPollEvery-quotaPollSlack-time.Second))
	if got := usageHits(up); got["go"] != 3 || got["grok"] != 3 || got["codex"] != 3 {
		t.Fatalf("hits two seconds short = %v, want none: that is a real early poll", got)
	}
}

// quota_poll_skipped is the DEBUG line for a pass that left an account
// alone, and it says which of the two rules held.
func TestQuotaPollSkippedIsDebug(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newQuotaTestServerWithLogger(t, ts.URL, logger)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now)
	buf.Reset()
	s.PollQuotaReports(context.Background(), now.Add(time.Minute))

	var skips []map[string]any
	for _, rec := range quotaLogRecords(t, &buf) {
		if rec["msg"] == "quota_poll_skipped" {
			skips = append(skips, rec)
		}
	}
	if len(skips) != 3 {
		t.Fatalf("quota_poll_skipped lines = %d, want one per account:\n%s", len(skips), buf.String())
	}
	for _, rec := range skips {
		if rec["level"] != "DEBUG" || rec["reason"] != "interval" {
			t.Errorf("skip line = %+v, want DEBUG reason=interval", rec)
		}
		if retry, _ := rec["retry_in_ms"].(float64); int(retry) != 240000 {
			t.Errorf("skip line retry_in_ms = %v, want the four minutes left", rec["retry_in_ms"])
		}
		if _, ok := rec["error"]; ok {
			t.Errorf("skip line carries a raw error: %+v", rec)
		}
	}
}

// A dead credential is not polled every five minutes: the account backs
// off until its auth file changes (or the panel's re-auth resets it), or
// for thirty minutes.
func TestQuotaPollerAuthFailureBacksOffUntilTheAuthFileChanges(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newQuotaTestServerWithLogger(t, ts.URL, logger)

	setFail := func(on bool, status int) {
		up.mu.Lock()
		up.fail, up.failStatus = on, status
		up.mu.Unlock()
	}
	wantHits := func(step string, want map[string]int) {
		t.Helper()
		if got := usageHits(up); got["go"] != want["go"] || got["grok"] != want["grok"] || got["codex"] != want["codex"] {
			t.Fatalf("hits %s = %v, want %v", step, got, want)
		}
	}

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	setFail(true, http.StatusUnauthorized)
	s.PollQuotaReports(context.Background(), now) // 401 for every account
	each := map[string]int{"go": 1, "grok": 1, "codex": 1}
	wantHits("after the 401", each)

	buf.Reset()
	s.PollQuotaReports(context.Background(), now.Add(5*time.Minute))
	s.PollQuotaReports(context.Background(), now.Add(25*time.Minute))
	s.PollQuotaReports(context.Background(), now.Add(quotaAuthPollEvery-quotaPollSlack-time.Second))
	wantHits("inside the backoff", each)
	var skipped []map[string]any
	for _, rec := range quotaLogRecords(t, &buf) {
		if rec["msg"] == "quota_poll_skipped" && rec["reason"] == "auth_backoff" {
			skipped = append(skipped, rec)
		}
	}
	if len(skipped) != 9 { // three accounts, three passes
		t.Fatalf("auth_backoff skip lines = %d, want 9:\n%s", len(skipped), buf.String())
	}
	if got := strings.Count(buf.String(), `"msg":"quota_poll_failed"`); got != 0 {
		t.Fatalf("a skipped pass logged a failure:\n%s", buf.String())
	}

	// Thirty minutes on, the credentials get one more chance.
	s.PollQuotaReports(context.Background(), now.Add(31*time.Minute))
	wantHits("at +31m", map[string]int{"go": 2, "grok": 2, "codex": 2})
	if report := s.quotaReportFor("go"); !report.Stale || report.pollClass != "auth" {
		t.Fatalf("go report = %+v, want a stale auth failure with the backoff re-armed", report)
	}

	// A re-login rewrites one account's auth file: that account is polled
	// on the very next pass, its siblings are not.
	if err := os.WriteFile(authFileOf(s, "go"), []byte(`{"type":"opencode-go","api_key":"rotated"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.PollQuotaReports(context.Background(), now.Add(32*time.Minute))
	wantHits("after go's auth file changed", map[string]int{"go": 3, "grok": 2, "codex": 2})

	// The panel's re-auth path ends the backoff the same way.
	s.resetQuotaReport("grok")
	s.PollQuotaReports(context.Background(), now.Add(33*time.Minute))
	wantHits("after resetQuotaReport", map[string]int{"go": 3, "grok": 3, "codex": 2})

	// A good reading ends it for good: the plain interval applies again.
	setFail(false, 0)
	s.PollQuotaReports(context.Background(), now.Add(64*time.Minute))
	wantHits("at +64m, everything due", map[string]int{"go": 4, "grok": 4, "codex": 3})
	buf.Reset()
	s.PollQuotaReports(context.Background(), now.Add(65*time.Minute))
	for _, rec := range quotaLogRecords(t, &buf) {
		if rec["msg"] == "quota_poll_skipped" && rec["reason"] != "interval" {
			t.Fatalf("a recovered account is still backed off: %+v", rec)
		}
	}
}

// The auth transition is logged like any other class: WARN once, then the
// skipped passes are DEBUG lines only, and a re-login's good reading logs
// the recovery.
func TestQuotaPollAuthTransitionLogging(t *testing.T) {
	up := &quotaFixtureUpstream{}
	ts := httptest.NewServer(up)
	defer ts.Close()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newQuotaTestServerWithLogger(t, ts.URL, logger)

	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	s.PollQuotaReports(context.Background(), now)
	up.mu.Lock()
	up.fail, up.failStatus = true, http.StatusUnauthorized
	up.mu.Unlock()
	s.PollQuotaReports(context.Background(), now.Add(6*time.Minute))
	s.PollQuotaReports(context.Background(), now.Add(12*time.Minute))
	up.mu.Lock()
	up.fail = false
	up.mu.Unlock()
	if err := os.WriteFile(authFileOf(s, "go"), []byte(`{"type":"opencode-go","api_key":"rotated"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.PollQuotaReports(context.Background(), now.Add(13*time.Minute))

	var goRecords []map[string]any
	for _, rec := range quotaLogRecords(t, &buf) {
		if rec["account_id"] == "go" {
			goRecords = append(goRecords, rec)
		}
	}
	want := []struct {
		level, msg, class, since, reason string
		status                           int
		staleMS                          int64
	}{
		{"WARN", "quota_poll_failed", "auth", "2026-11-23T08:06:00Z", "", 401, 0},
		{"DEBUG", "quota_poll_skipped", "", "", "auth_backoff", 0, 0},
		{"INFO", "quota_poll_recovered", "auth", "2026-11-23T08:06:00Z", "", 0, 420000},
	}
	if len(goRecords) != len(want) {
		t.Fatalf("go records = %d, want %d: %+v", len(goRecords), len(want), goRecords)
	}
	for i, w := range want {
		rec := goRecords[i]
		if logField(rec, "level") != w.level || logField(rec, "msg") != w.msg ||
			logField(rec, "class") != w.class || logField(rec, "since") != w.since {
			t.Errorf("record[%d] = %+v, want %+v", i, rec, w)
		}
		if w.reason != "" {
			if logField(rec, "reason") != w.reason {
				t.Errorf("record[%d] reason = %v, want %s", i, rec["reason"], w.reason)
			}
			continue
		}
		status, _ := rec["upstream_status"].(float64)
		if int(status) != w.status {
			t.Errorf("record[%d] upstream_status = %v, want %d", i, rec["upstream_status"], w.status)
		}
		stale, _ := rec["stale_ms"].(float64)
		if int64(stale) != w.staleMS {
			t.Errorf("record[%d] stale_ms = %v, want %d", i, rec["stale_ms"], w.staleMS)
		}
	}
}

// logField reads a string field of a log record, "" when it is absent.
func logField(rec map[string]any, key string) string {
	s, _ := rec[key].(string)
	return s
}

func quotaLogRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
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
		"grok":        grokBillingFixture,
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
