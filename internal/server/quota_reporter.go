package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// This file owns the background usage reporters: one bounded, cached poll
// per provider that exposes a usage endpoint. Unlike the header-captured
// snapshots in quota_history.go (which require served traffic), these
// checks run on a timer and only ever place GET/POST telemetry calls — never
// inference requests. Results live in memory; a failed check keeps the last
// good windows and marks them stale.
//
// Endpoints (verified live):
//   OpenCode Go  GET  {base}/usage                    Bearer API key
//   Z.AI         GET  https://api.z.ai/api/monitor/usage/quota/limit
//                                                     raw Authorization API key
//   Grok         GET  {base}/billing?format=credits   Bearer + x-grok-client-version
//   Cursor       POST {base}/aiserver.v1.DashboardService/GetCurrentPeriodUsage
//                                                     Bearer session JWT + Connect-Protocol-Version
//   Codex        GET  https://chatgpt.com/backend-api/wham/usage
//                                                     Bearer + Chatgpt-Account-Id
//
// Codex windows come from two places: every response head refreshes the
// 5-hour + Weekly pair, but only for the account that served the request.
// The poller reads the same pair for EVERY pooled account, so a second
// account has real windows before its first request.

const (
	// quotaPollEvery is the cache interval for OpenCode Go, Z.AI and Grok.
	quotaPollEvery = 5 * time.Minute
	// cursorPollEvery is the cache interval for Cursor (hourly, per its
	// conservative use).
	cursorPollEvery = time.Hour
	// quotaCheckTimeout bounds one upstream usage call.
	quotaCheckTimeout = 10 * time.Second
)

// quotaHTTPClient is the reporters' outbound client. A dedicated client
// keeps these checks off request-serving connections and bounds them hard.
var quotaHTTPClient = &http.Client{Timeout: quotaCheckTimeout}

// quotaReport is the latest normalized usage report for one account.
type quotaReport struct {
	AccountID  string
	Provider   string
	Label      string
	Windows    []provider.UsageWindow
	CapturedAt time.Time
	Stale      bool
	Err        string
	Connected  bool
}

// quotaReportDTO is the wire shape under account.quota and the
// quota_reporters list.
type quotaReportDTO struct {
	Provider   string                 `json:"provider"`
	AccountID  string                 `json:"account_id"`
	Label      string                 `json:"label,omitempty"`
	Windows    []provider.UsageWindow `json:"windows"`
	CapturedAt string                 `json:"captured_at,omitempty"`
	Stale      bool                   `json:"stale"`
	Error      string                 `json:"error,omitempty"`
	Connected  bool                   `json:"connected"`
}

func (r *quotaReport) dto() quotaReportDTO {
	out := quotaReportDTO{
		Provider:  r.Provider,
		AccountID: r.AccountID,
		Label:     r.Label,
		Stale:     r.Stale,
		Error:     r.Err,
		Connected: r.Connected,
	}
	if r.Windows == nil {
		out.Windows = []provider.UsageWindow{}
	} else {
		out.Windows = append([]provider.UsageWindow(nil), r.Windows...)
	}
	if !r.CapturedAt.IsZero() {
		out.CapturedAt = r.CapturedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// ---- lifecycle ----

// StartQuotaPollers runs the usage reporters until ctx is done: one pass
// shortly after boot, then every quotaPollEvery for Go/ZAI/Grok and every
// cursorPollEvery for Cursor. Per-account checks are interval-cached and
// sequential, so a slow upstream never stacks calls.
func (s *Server) StartQuotaPollers(ctx context.Context) {
	boot := time.NewTimer(5 * time.Second)
	defer boot.Stop()
	fast := time.NewTicker(quotaPollEvery)
	defer fast.Stop()
	slow := time.NewTicker(cursorPollEvery)
	defer slow.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-boot.C:
			s.PollQuotaReports(ctx, time.Now())
			s.PollCursorQuota(ctx, time.Now())
		case <-fast.C:
			s.PollQuotaReports(ctx, time.Now())
		case <-slow.C:
			s.PollCursorQuota(ctx, time.Now())
		}
	}
}

// PollQuotaReports places one bounded check for every pool account whose
// provider has a reporter, skipping accounts checked inside the cache
// interval. Exposed for tests; production calls it from StartQuotaPollers.
func (s *Server) PollQuotaReports(ctx context.Context, now time.Time) {
	for _, st := range s.pool.Statuses() {
		if st.State == pool.StatePaused {
			continue
		}
		switch st.Provider {
		case "opencode-go", "zai", "grok", "codex":
		default:
			continue
		}
		if s.quotaCheckedRecently(st.ID, now, quotaPollEvery) {
			continue
		}
		s.pollQuotaAccount(ctx, st, now)
	}
}

// PollCursorQuota checks the optional Cursor reporter (never more than
// hourly). Cursor is not a pool account; it only runs when an explicit auth
// file is configured.
func (s *Server) PollCursorQuota(ctx context.Context, now time.Time) {
	cfg := s.cfg.Current()
	if strings.TrimSpace(cfg.Providers.Cursor.AuthFile) == "" {
		s.recordCursorReport(&quotaReport{
			AccountID: "cursor",
			Provider:  "cursor",
			Label:     "Cursor",
			Err:       "no Cursor auth file configured",
			Connected: false,
		})
		return
	}
	if s.quotaCheckedRecently("cursor", now, cursorPollEvery) {
		return
	}
	s.pollCursor(ctx, cfg, now)
}

// ---- one account ----

func (s *Server) pollQuotaAccount(ctx context.Context, st pool.AccountStatus, now time.Time) {
	cctx, cancel := context.WithTimeout(ctx, quotaCheckTimeout)
	defer cancel()

	report := &quotaReport{
		AccountID:  st.ID,
		Provider:   st.Provider,
		Label:      st.Label,
		CapturedAt: now,
	}
	var (
		windows []provider.UsageWindow
		err     error
	)
	switch st.Provider {
	case "opencode-go":
		windows, err = s.fetchOpencodeGoQuota(cctx, st, now)
	case "zai":
		windows, err = s.fetchZaiQuota(cctx, st, now)
	case "grok":
		windows, err = s.fetchGrokQuota(cctx, st, now)
	case "codex":
		windows, err = s.fetchCodexQuota(cctx, st, now)
	default:
		return
	}
	s.finishQuotaReport(report, windows, err, now)
}

func (s *Server) finishQuotaReport(report *quotaReport, windows []provider.UsageWindow, err error, now time.Time) {
	if err != nil {
		report.Stale = true
		report.Err = quotaErrorText(err)
		if prev := s.quotaReportFor(report.AccountID); prev != nil && len(prev.Windows) > 0 {
			report.Windows = prev.Windows
			report.CapturedAt = prev.CapturedAt
			report.Connected = prev.Connected
		}
	} else {
		report.Windows = windows
		report.CapturedAt = now
		report.Connected = true
	}
	s.quotaMu.Lock()
	if s.quotaReports == nil {
		s.quotaReports = make(map[string]*quotaReport)
	}
	if s.quotaAttempts == nil {
		s.quotaAttempts = make(map[string]time.Time)
	}
	s.quotaReports[report.AccountID] = report
	s.quotaAttempts[report.AccountID] = now
	s.quotaMu.Unlock()
	// Persist the fresh windows right away; the sampler repeats this on the
	// 5-minute cadence so history survives a restart even while polling.
	s.recordPolledQuotaWindows(now)
}

// quotaErrorText keeps reports free of upstream bodies and credentials;
// only a stable class + status leaves this function.
func quotaErrorText(err error) string {
	var se *provider.StatusError
	if errors.As(err, &se) {
		return fmt.Sprintf("usage check failed (upstream status %d)", se.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "usage check timed out"
	}
	return "usage check failed"
}

func (s *Server) quotaCheckedRecently(id string, now time.Time, interval time.Duration) bool {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	last, ok := s.quotaAttempts[id]
	return ok && now.Sub(last) < interval
}

func (s *Server) quotaReportFor(id string) *quotaReport {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	r := s.quotaReports[id]
	if r == nil {
		return nil
	}
	out := *r
	out.Windows = append([]provider.UsageWindow(nil), r.Windows...)
	return &out
}

func (s *Server) recordCursorReport(r *quotaReport) {
	s.quotaMu.Lock()
	s.cursorReport = r
	s.quotaMu.Unlock()
}

func (s *Server) cursorReportCopy() *quotaReport {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	if s.cursorReport == nil {
		return nil
	}
	out := *s.cursorReport
	out.Windows = append([]provider.UsageWindow(nil), s.cursorReport.Windows...)
	return &out
}

// quotaReportersDTO lists the polled reporters (pool accounts plus the
// optional Cursor entry). The UI uses it to surface Cursor honestly as not
// connected instead of inventing a window.
func (s *Server) quotaReportersDTO() []quotaReportDTO {
	out := make([]quotaReportDTO, 0, len(s.pool.Statuses())+1)
	for _, st := range s.pool.Statuses() {
		if r := s.quotaReportFor(st.ID); r != nil {
			out = append(out, r.dto())
		}
	}
	if r := s.cursorReportCopy(); r != nil {
		out = append(out, r.dto())
	}
	return out
}

// ---- credential + fetch plumbing ----

func (s *Server) quotaToken(ctx context.Context, st pool.AccountStatus) (string, error) {
	prov, ok := s.providers[st.Provider]
	if !ok {
		return "", fmt.Errorf("provider %q not registered", st.Provider)
	}
	src, ok := prov.(provider.TokenSource)
	if !ok {
		return "", errors.New("provider cannot mint account tokens")
	}
	token, _, err := src.AccessToken(ctx, provider.Account{
		ID:       st.ID,
		Provider: st.Provider,
		Label:    st.Label,
		AuthFile: st.AuthFile,
	})
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("account token unavailable")
	}
	return token, nil
}

func (s *Server) fetchOpencodeGoQuota(ctx context.Context, st pool.AccountStatus, now time.Time) ([]provider.UsageWindow, error) {
	token, err := s.quotaToken(ctx, st)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(strings.TrimSpace(s.cfg.Current().Providers.OpencodeGo.BaseURL), "/")
	if base == "" {
		base = "https://opencode.ai/zen/go/v1"
	}
	// The usage endpoint lives on the Go gateway (/zen/go/v1/usage) even when
	// the account's inference base is the pay-per-token Zen gateway
	// (/zen/v1). Build it from the origin so either base works.
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("opencode-go base_url is invalid")
	}
	usageURL := u.Scheme + "://" + u.Host + "/zen/go/v1/usage"
	raw, err := quotaGet(ctx, usageURL, map[string]string{
		"Authorization": "Bearer " + token,
	})
	if err != nil {
		return nil, err
	}
	return parseOpencodeGoUsage(raw, now)
}

func (s *Server) fetchZaiQuota(ctx context.Context, st pool.AccountStatus, now time.Time) ([]provider.UsageWindow, error) {
	token, err := s.quotaToken(ctx, st)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(strings.TrimSpace(s.cfg.Current().Providers.Zai.BaseURL), "/")
	if base == "" {
		base = "https://api.z.ai/api/coding/paas/v4"
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("zai base_url is invalid")
	}
	// The monitor lives on the API origin, not under the coding path.
	monitor := u.Scheme + "://" + u.Host + "/api/monitor/usage/quota/limit"
	raw, err := quotaGet(ctx, monitor, map[string]string{
		// Z.AI wants the raw API key here, not a Bearer token.
		"Authorization": token,
	})
	if err != nil {
		return nil, err
	}
	return parseZaiQuota(raw, now)
}

func (s *Server) fetchGrokQuota(ctx context.Context, st pool.AccountStatus, now time.Time) ([]provider.UsageWindow, error) {
	token, err := s.quotaToken(ctx, st)
	if err != nil {
		return nil, err
	}
	settings := s.cfg.Current().Providers.Grok
	base := strings.TrimSuffix(strings.TrimSpace(settings.BaseURL), "/")
	if base == "" {
		base = "https://cli-chat-proxy.grok.com/v1"
	}
	version := strings.TrimSpace(settings.ClientVersion)
	if version == "" {
		version = "1.0.77"
	}
	raw, err := quotaGet(ctx, base+"/billing?format=credits", map[string]string{
		"Authorization":         "Bearer " + token,
		"x-grok-client-version": version,
	})
	if err != nil {
		return nil, err
	}
	return parseGrokBilling(raw, now)
}

func (s *Server) pollCursor(ctx context.Context, cfg *config.Config, now time.Time) {
	cctx, cancel := context.WithTimeout(ctx, quotaCheckTimeout)
	defer cancel()
	windows, err := fetchCursorQuota(cctx, cfg, now)
	report := &quotaReport{
		AccountID:  "cursor",
		Provider:   "cursor",
		Label:      "Cursor",
		Windows:    windows,
		CapturedAt: now,
		Connected:  err == nil,
	}
	if err != nil {
		report.Stale = true
		report.Err = quotaErrorText(err)
		if prev := s.cursorReportCopy(); prev != nil {
			report.Windows = prev.Windows
			report.CapturedAt = prev.CapturedAt
			report.Connected = prev.Connected
		}
	}
	s.recordCursorReport(report)
	s.quotaMu.Lock()
	if s.quotaAttempts == nil {
		s.quotaAttempts = make(map[string]time.Time)
	}
	s.quotaAttempts["cursor"] = now
	s.quotaMu.Unlock()
	s.recordPolledQuotaWindows(now)
}

// quotaGet performs one bounded GET with the given headers. Responses are
// capped; non-2xx becomes a StatusError carrying only the status.
func quotaGet(ctx context.Context, target string, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return quotaDo(req)
}

func quotaDo(req *http.Request) ([]byte, error) {
	resp, err := quotaHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &provider.StatusError{Code: resp.StatusCode}
	}
	return raw, nil
}

// ---- parsers (fixture-tested against the real shapes) ----

// parseOpencodeGoUsage reads
//
//	{usage:{rolling:{status,percent,resetsAt},weekly:{...},monthly:{...}}}
//
// The response carries no window length for rolling, so its WindowSeconds is
// 0 (unknown) rather than an assumed 5 hours; the reset comes from the
// response itself. Weekly/monthly are named by the endpoint.
func parseOpencodeGoUsage(raw []byte, now time.Time) ([]provider.UsageWindow, error) {
	var payload struct {
		Usage map[string]struct {
			Status   string   `json:"status"`
			Percent  *float64 `json:"percent"`
			ResetsAt string   `json:"resetsAt"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("opencode-go usage: %w", err)
	}
	if len(payload.Usage) == 0 {
		return nil, errors.New("opencode-go usage: no usage windows")
	}
	order := []struct {
		key, label string
		seconds    int
	}{
		{"rolling", "Rolling", 0}, // duration not reported
		{"weekly", "Weekly", 7 * 24 * 3600},
		{"monthly", "Monthly", 30 * 24 * 3600},
	}
	windows := make([]provider.UsageWindow, 0, len(payload.Usage))
	seen := make(map[string]bool, len(payload.Usage))
	for _, spec := range order {
		w, ok := payload.Usage[spec.key]
		if !ok || w.Percent == nil {
			continue
		}
		seen[spec.key] = true
		windows = append(windows, makeUsageWindow(spec.key, spec.label, *w.Percent, spec.seconds, parseResetTime(w.ResetsAt), now))
	}
	// Unknown extra windows are reported honestly rather than dropped.
	for key, w := range payload.Usage {
		if seen[key] || w.Percent == nil {
			continue
		}
		windows = append(windows, makeUsageWindow(key, titleCase(key), *w.Percent, 0, parseResetTime(w.ResetsAt), now))
	}
	if len(windows) == 0 {
		return nil, errors.New("opencode-go usage: no percentages")
	}
	return windows, nil
}

// parseZaiQuota reads data.limits. Only TOKENS_LIMIT describes the coding
// plan's token window: unit=3 number=5 is the 5-hour window, unit=6 number=1
// is a weekly window when the plan reports one. TIME_LIMIT is the monthly
// MCP/tool quota and deliberately excluded.
func parseZaiQuota(raw []byte, now time.Time) ([]provider.UsageWindow, error) {
	var payload struct {
		Data struct {
			Limits []struct {
				Type          string   `json:"type"`
				Unit          int      `json:"unit"`
				Number        int      `json:"number"`
				Percentage    *float64 `json:"percentage"`
				NextResetTime int64    `json:"nextResetTime"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("zai quota: %w", err)
	}
	windows := make([]provider.UsageWindow, 0, 2)
	seen := make(map[string]bool)
	for _, l := range payload.Data.Limits {
		if l.Type != "TOKENS_LIMIT" || l.Percentage == nil {
			continue
		}
		key, label, seconds, ok := zaiTokenWindow(l.Unit, l.Number)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		windows = append(windows, makeUsageWindow(key, label, *l.Percentage, seconds, epochMillisTime(l.NextResetTime), now))
	}
	if len(windows) == 0 {
		return nil, errors.New("zai quota: no coding-plan token window")
	}
	return windows, nil
}

func zaiTokenWindow(unit, number int) (key, label string, seconds int, ok bool) {
	switch {
	case unit == 3 && number == 5:
		return "5-hour", "5-hour window", 5 * 3600, true
	case unit == 6 && number == 1:
		return "weekly", "Weekly", 7 * 24 * 3600, true
	default:
		return "", "", 0, false
	}
}

// codexUsageURL is the backend the CLI itself reads its plan windows from
// (a var so the poller test can point it at its fixture server).
var codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

// fetchCodexQuota reads the plan windows as the account: one authenticated
// GET routed by its chatgpt workspace id. Unlike the response-head pair this
// works for an account that has not served a request yet, so every pooled
// Codex account reports its own 5-hour + Weekly windows.
func (s *Server) fetchCodexQuota(ctx context.Context, st pool.AccountStatus, now time.Time) ([]provider.UsageWindow, error) {
	prov, ok := s.providers[st.Provider]
	if !ok {
		return nil, fmt.Errorf("provider %q not registered", st.Provider)
	}
	src, ok := prov.(provider.TokenSource)
	if !ok {
		return nil, errors.New("provider cannot mint account tokens")
	}
	token, accountID, err := src.AccessToken(ctx, provider.Account{
		ID:       st.ID,
		Provider: st.Provider,
		Label:    st.Label,
		AuthFile: st.AuthFile,
	})
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("account token unavailable")
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	if accountID != "" {
		headers["Chatgpt-Account-Id"] = accountID
	}
	raw, err := quotaGet(ctx, codexUsageURL, headers)
	if err != nil {
		return nil, err
	}
	return parseCodexUsage(raw, now)
}

// parseCodexUsage reads wham/usage: rate_limit.primary_window is the 5-hour
// window and rate_limit.secondary_window the Weekly one. Keys and labels match
// the response-head pair (windowsFromSnapshot) so the two sources land on the
// same history rows. The absolute reset epoch wins over the relative seconds.
func parseCodexUsage(raw []byte, now time.Time) ([]provider.UsageWindow, error) {
	type window struct {
		UsedPercent        *float64 `json:"used_percent"`
		LimitWindowSeconds int      `json:"limit_window_seconds"`
		ResetAfterSeconds  int      `json:"reset_after_seconds"`
		ResetAt            int64    `json:"reset_at"`
	}
	var payload struct {
		RateLimit *struct {
			PrimaryWindow   *window `json:"primary_window"`
			SecondaryWindow *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("codex usage: %w", err)
	}
	if payload.RateLimit == nil || (payload.RateLimit.PrimaryWindow == nil && payload.RateLimit.SecondaryWindow == nil) {
		return nil, errors.New("codex usage: no rate_limit windows")
	}
	out := make([]provider.UsageWindow, 0, 2)
	add := func(key, label string, fallback int, w *window) {
		if w == nil || w.UsedPercent == nil {
			return
		}
		seconds := w.LimitWindowSeconds
		if seconds <= 0 {
			seconds = fallback
		}
		var reset *time.Time
		switch {
		case w.ResetAt > 0:
			v := time.Unix(w.ResetAt, 0).UTC()
			reset = &v
		case w.ResetAfterSeconds > 0:
			v := now.Add(time.Duration(w.ResetAfterSeconds) * time.Second)
			reset = &v
		}
		out = append(out, makeUsageWindow(key, label, *w.UsedPercent, seconds, reset, now))
	}
	add("5-hour", "5-hour window", 5*3600, payload.RateLimit.PrimaryWindow)
	add("weekly", "Weekly", 7*24*3600, payload.RateLimit.SecondaryWindow)
	if len(out) == 0 {
		return nil, errors.New("codex usage: windows carry no used_percent")
	}
	return out, nil
}

// parseGrokBilling reads config.currentPeriod + creditUsagePercent: the
// weekly overall percentage and its period end, never the dollar balance.
func parseGrokBilling(raw []byte, now time.Time) ([]provider.UsageWindow, error) {
	var payload struct {
		Config struct {
			CurrentPeriod struct {
				Type  string `json:"type"`
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"currentPeriod"`
			CreditUsagePercent *float64 `json:"creditUsagePercent"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("grok billing: %w", err)
	}
	if payload.Config.CreditUsagePercent == nil {
		return nil, errors.New("grok billing: no creditUsagePercent")
	}
	key, label, seconds := grokPeriod(payload.Config.CurrentPeriod.Type)
	end := parseResetTime(payload.Config.CurrentPeriod.End)
	if start := parseResetTime(payload.Config.CurrentPeriod.Start); start != nil && end != nil {
		if d := int(end.Sub(*start).Seconds()); d > 0 {
			seconds = d
		}
	}
	return []provider.UsageWindow{
		makeUsageWindow(key, label, *payload.Config.CreditUsagePercent, seconds, end, now),
	}, nil
}

func grokPeriod(periodType string) (key, label string, seconds int) {
	switch strings.ToUpper(strings.TrimSpace(periodType)) {
	case "USAGE_PERIOD_TYPE_WEEKLY":
		return "weekly", "Weekly", 7 * 24 * 3600
	case "USAGE_PERIOD_TYPE_DAILY":
		return "daily", "Daily", 24 * 3600
	case "USAGE_PERIOD_TYPE_MONTHLY":
		return "monthly", "Monthly", 30 * 24 * 3600
	default:
		return "period", "Usage period", 0
	}
}

// fetchCursorQuota is deliberately optional: it reads exactly the configured
// auth file and nothing else. With no file (or an unreadable one) the
// reporter reports not-connected rather than fabricating windows.
func fetchCursorQuota(ctx context.Context, cfg *config.Config, now time.Time) ([]provider.UsageWindow, error) {
	path := strings.TrimSpace(cfg.Providers.Cursor.AuthFile)
	if path == "" {
		return nil, errors.New("no Cursor auth file configured")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("Cursor auth file is not readable")
	}
	var auth struct {
		AccessToken      string `json:"access_token"`
		AccessTokenCamel string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &auth); err != nil {
		return nil, errors.New("Cursor auth file is not valid JSON")
	}
	token := strings.TrimSpace(auth.AccessToken)
	if token == "" {
		token = strings.TrimSpace(auth.AccessTokenCamel)
	}
	if token == "" {
		return nil, errors.New("Cursor auth file carries no access token")
	}
	base := strings.TrimSuffix(strings.TrimSpace(cfg.Providers.Cursor.BaseURL), "/")
	if base == "" {
		base = "https://api2.cursor.sh"
	}
	body := bytes.NewReader([]byte("{}"))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/aiserver.v1.DashboardService/GetCurrentPeriodUsage", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Accept", "application/json")
	raw, err = quotaDo(req)
	if err != nil {
		return nil, err
	}
	return parseCursorPeriodUsage(raw, now)
}

// epochString accepts an epoch value sent as either a JSON string or a bare
// number; Cursor's Connect reply sends billingCycleEnd as epoch-ms text.
type epochString string

func (e *epochString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*e = ""
		return nil
	}
	*e = epochString(strings.Trim(s, `"`))
	return nil
}

// parseCursorPeriodUsage reads the Connect JSON reply:
//
//	{"planUsage":{"autoPercentUsed":..,"apiPercentUsed":..},
//	 "billingCycleEnd":"<epoch-ms>"}
//
// autoPercentUsed is Cursor Models, apiPercentUsed is Other Models. The
// percentages are already 0-100 and are preserved verbatim.
func parseCursorPeriodUsage(raw []byte, now time.Time) ([]provider.UsageWindow, error) {
	var payload struct {
		PlanUsage struct {
			AutoPercentUsed *float64 `json:"autoPercentUsed"`
			APIPercentUsed  *float64 `json:"apiPercentUsed"`
		} `json:"planUsage"`
		BillingCycleEnd epochString `json:"billingCycleEnd"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("cursor usage: %w", err)
	}
	reset := epochNumericTime(json.Number(string(payload.BillingCycleEnd)))
	windows := make([]provider.UsageWindow, 0, 2)
	if payload.PlanUsage.AutoPercentUsed != nil {
		windows = append(windows, makeUsageWindow("cursor_models", "Cursor Models", *payload.PlanUsage.AutoPercentUsed, 0, reset, now))
	}
	if payload.PlanUsage.APIPercentUsed != nil {
		windows = append(windows, makeUsageWindow("other_models", "Other Models", *payload.PlanUsage.APIPercentUsed, 0, reset, now))
	}
	if len(windows) == 0 {
		return nil, errors.New("cursor usage: no usage meters")
	}
	return windows, nil
}

// ---- small helpers ----

// windowsFromSnapshot normalizes a header-captured primary/secondary pair
// into the variable-window shape. Codex keeps reporting through these
// headers (no poller): primary is its 5-hour window, secondary its Weekly.
func windowsFromSnapshot(snap *provider.RateLimitSnapshot) []provider.UsageWindow {
	if snap == nil {
		return nil
	}
	out := make([]provider.UsageWindow, 0, 2)
	add := func(key, label string, fallback int, limit *provider.WindowLimit) {
		if limit == nil {
			return
		}
		seconds := limit.WindowSeconds
		if seconds <= 0 {
			seconds = fallback
		}
		w := provider.UsageWindow{
			Key:             key,
			Label:           label,
			PercentUsed:     limit.PercentUsed,
			WindowSeconds:   seconds,
			ResetsInSeconds: limit.ResetsInSeconds,
		}
		if !snap.CapturedAt.IsZero() && limit.ResetsInSeconds > 0 {
			t := snap.CapturedAt.Add(time.Duration(limit.ResetsInSeconds) * time.Second).UTC()
			w.ResetsAt = &t
		}
		out = append(out, w)
	}
	add("5-hour", "5-hour window", 5*3600, snap.Primary)
	add("weekly", "Weekly", 7*24*3600, snap.Secondary)
	return out
}

func makeUsageWindow(key, label string, percent float64, seconds int, reset *time.Time, now time.Time) provider.UsageWindow {
	w := provider.UsageWindow{
		Key:           key,
		Label:         label,
		PercentUsed:   percent,
		WindowSeconds: seconds,
	}
	if reset != nil {
		v := reset.UTC()
		w.ResetsAt = &v
		left := int(v.Sub(now).Seconds())
		if left < 0 {
			left = 0
		}
		w.ResetsInSeconds = left
	}
	return w
}

// parseResetTime accepts RFC3339/RFC3339Nano and unix seconds/milliseconds
// spelled as a string. Empty or unparseable means "not reported".
func parseResetTime(v string) *time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t
		}
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return epochNumericTime(json.Number(v))
	}
	return nil
}

// epochMillisTime converts epoch milliseconds (the Z.AI reset shape).
func epochMillisTime(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

// epochNumericTime accepts epoch seconds or milliseconds in either order of
// magnitude: values past 1e11 are milliseconds, everything else seconds.
func epochNumericTime(n json.Number) *time.Time {
	if n == "" {
		return nil
	}
	v, err := n.Int64()
	if err != nil {
		f, ferr := n.Float64()
		if ferr != nil || f <= 0 {
			return nil
		}
		v = int64(f)
	}
	if v <= 0 {
		return nil
	}
	var t time.Time
	if v > 100_000_000_000 {
		t = time.UnixMilli(v).UTC()
	} else {
		t = time.Unix(v, 0).UTC()
	}
	return &t
}

func titleCase(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
