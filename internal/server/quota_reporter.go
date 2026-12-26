package server

import (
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

	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// This file owns the background usage reporters: one bounded, cached poll
// per provider that exposes a usage endpoint. Unlike the header-captured
// snapshots in quota_history.go (which require served traffic), these
// checks run on a timer and only ever place GET/POST telemetry calls — never
// inference requests. Results live in memory; a failed check keeps the last
// good windows and marks them stale, and the transition is logged
// (quota_poll_failed / quota_poll_recovered).
//
// Endpoints (verified live):
//   OpenCode Go  GET  {base}/usage                    Bearer API key
//   Grok         GET  {base}/billing?format=credits   Bearer + x-grok-client-version
//   Codex        GET  https://chatgpt.com/backend-api/wham/usage
//                                                     Bearer + Chatgpt-Account-Id
//
// A provider is polled only while it is eligible in the live snapshot: an
// unavailable provider (release defaults leave the built-ins off) makes no
// outbound call. The Z.AI coding-plan monitor is retired with the plan
// surface in this release. Cursor is retired as a reporter too: its config
// block is parse-only and this file never reads a Cursor auth file or calls
// the dashboard RPC. Historical Cursor rows stay readable in the store.
//
// Codex windows come from two places: every response head refreshes the
// 5-hour + Weekly pair, but only for the account that served the request.
// The poller reads the same pair for EVERY pooled account, so a second
// account has real windows before its first request.

const (
	// quotaPollEvery is the cache interval for OpenCode Go, Grok and Codex.
	quotaPollEvery = 5 * time.Minute
	// quotaAuthPollEvery is the interval for an account whose last check
	// failed on its credentials. Polling a dead key every five minutes
	// bought nothing for four days; the account is looked at again when
	// its auth file changes, or after this long.
	quotaAuthPollEvery = 30 * time.Minute
	// quotaPollSlack is how short of a full interval a pass may be and
	// still count as due. A pass is scheduled a whole interval after the
	// last one; anything less is clock capture or scheduling jitter, not
	// an early poll.
	quotaPollSlack = time.Second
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

	// Poll transition state, kept with the report so the log contract's
	// per-account state and the visible report cannot disagree. pollClass
	// is empty after a successful check.
	pollClass        string
	pollFailureSince time.Time
	// pollAuthInfo is the auth file as it was when an auth-class failure
	// was last recorded: the backoff ends once the file changes.
	pollAuthInfo os.FileInfo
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
// shortly after boot, then every quotaPollEvery. Per-account checks are
// interval-cached and sequential, so a slow upstream never stacks calls.
//
// Each pass is stamped with the tick's own time. A tick carries the
// instant it was scheduled for, so consecutive passes are exactly one
// interval apart however late the runtime delivers them; capturing
// time.Now() after each delivery instead measured the deliveries, and a
// pass that landed a few microseconds early was skipped whole.
func (s *Server) StartQuotaPollers(ctx context.Context) {
	boot := time.NewTimer(5 * time.Second)
	defer boot.Stop()
	ticker := time.NewTicker(quotaPollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-boot.C:
			s.PollQuotaReports(ctx, now)
		case now := <-ticker.C:
			s.PollQuotaReports(ctx, now)
		}
	}
}

// PollQuotaReports places one bounded check for every pool account whose
// provider has a reporter and is eligible in the live snapshot, skipping
// accounts checked inside the cache interval (or, after an auth failure,
// backed off until their credentials change). An unavailable provider
// makes no outbound call at all. Exposed for tests; production calls it
// from StartQuotaPollers.
func (s *Server) PollQuotaReports(ctx context.Context, now time.Time) {
	cfg := s.cfg.Current()
	for _, st := range s.pool.Statuses() {
		if st.State == pool.StatePaused || !cfg.ProviderEnabled(st.Provider) {
			continue
		}
		switch st.Provider {
		case "opencode-go", "grok", "codex":
		default:
			continue
		}
		if reason, retryIn := s.quotaPollSkipped(st, now); reason != "" {
			s.logger.Debug("quota_poll_skipped",
				"account_id", st.ID,
				"provider", st.Provider,
				"reason", reason,
				"retry_in_ms", retryIn.Milliseconds())
			continue
		}
		s.pollQuotaAccount(ctx, st, now)
	}
}

// quotaPollSkipped reports why account st is not checked at now: "interval"
// inside the cache window, "auth_backoff" while its credentials stand
// unchanged since an auth-class failure. An empty reason means it is due.
func (s *Server) quotaPollSkipped(st pool.AccountStatus, now time.Time) (reason string, retryIn time.Duration) {
	s.quotaMu.Lock()
	last, attempted := s.quotaAttempts[st.ID]
	var report *quotaReport
	if r, ok := s.quotaReports[st.ID]; ok {
		report = r
	}
	s.quotaMu.Unlock()
	if !attempted {
		return "", 0
	}
	interval := quotaPollEvery
	if report != nil && report.Stale && report.pollClass == "auth" {
		if !s.quotaAuthChanged(st, report) {
			// The credential that failed is still there: wait for it to
			// change or for the backoff to run out.
			interval, reason = quotaAuthPollEvery, "auth_backoff"
		} else {
			return "", 0
		}
	}
	due := last.Add(interval)
	if delay := due.Sub(now); delay > quotaPollSlack {
		if reason == "" {
			reason = "interval"
		}
		return reason, delay
	}
	return "", 0
}

// quotaAuthChanged reports whether the account's auth file is no longer
// the one its auth failure was recorded against: a re-login (the panel or
// an out-of-process `hangar login`) rewrites the file, and the account is
// worth polling again at once.
func (s *Server) quotaAuthChanged(st pool.AccountStatus, report *quotaReport) bool {
	cur, err := os.Stat(st.AuthFile)
	if err != nil {
		return false // nothing to compare against; the interval decides
	}
	return report.pollAuthInfo == nil ||
		!os.SameFile(report.pollAuthInfo, cur) ||
		cur.Size() != report.pollAuthInfo.Size() ||
		!cur.ModTime().Equal(report.pollAuthInfo.ModTime())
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
	case "grok":
		windows, err = s.fetchGrokQuota(cctx, st, now)
	case "codex":
		windows, err = s.fetchCodexQuota(cctx, st, now)
	default:
		return
	}
	// A shutdown cancels in-flight checks: that is not a poll failure and
	// must not leave a bogus transition behind.
	if err != nil && errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return
	}
	if err != nil && quotaPollClass(err) == "auth" {
		// The credential as it stands is what failed: remember the file,
		// so its next change ends the backoff.
		report.pollAuthInfo, _ = os.Stat(st.AuthFile)
	}
	s.finishQuotaReport(report, windows, err, now)
}

func (s *Server) finishQuotaReport(report *quotaReport, windows []provider.UsageWindow, err error, now time.Time) {
	prev := s.quotaReportFor(report.AccountID)
	if err != nil {
		report.Stale = true
		report.Err = quotaErrorText(err)
		// Keep the first failure instant across consecutive same-class
		// failures so the log reports how long the account has been stale.
		report.pollClass = quotaPollClass(err)
		if prev != nil && prev.pollClass == report.pollClass && !prev.pollFailureSince.IsZero() {
			report.pollFailureSince = prev.pollFailureSince
		} else {
			report.pollFailureSince = now
		}
		if prev != nil && len(prev.Windows) > 0 {
			report.Windows = prev.Windows
			report.CapturedAt = prev.CapturedAt
			report.Connected = prev.Connected
		}
	} else {
		report.Windows = windows
		report.CapturedAt = now
		report.Connected = true
		// A fresh poll can retire a quota bench whose window reset earlier
		// than its 429 advertised.
		if s.pool != nil {
			s.pool.ObserveQuota(report.AccountID, windows)
		}
	}
	s.logQuotaPollTransition(report, err, prev, now)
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

// resetQuotaReport drops a stale quota report and clears the poll throttle for
// account id after its credentials were refreshed, so stale 401 errors vanish
// immediately and the next poll runs without waiting out the cache interval
// or the auth backoff.
func (s *Server) resetQuotaReport(id string) {
	if id == "" {
		return
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	delete(s.quotaAttempts, id)
	if r := s.quotaReports[id]; r != nil && r.Stale {
		delete(s.quotaReports, id)
	}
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

// quotaPollClass maps one failed usage check to the logging contract's
// class. Only the status or the transport kind is used, never a body.
// A credential failure that never reached HTTP (a token refresh rejected
// with invalid_grant) is an auth failure like a 401 is.
func quotaPollClass(err error) string {
	var se *provider.StatusError
	if errors.As(err, &se) {
		switch {
		case se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden:
			return "auth"
		case se.Code == http.StatusTooManyRequests:
			return "quota"
		case se.Code >= 500 || se.Code == http.StatusRequestTimeout:
			return "transient"
		default:
			return "unknown"
		}
	}
	if provider.Classify(err) == provider.ClassAuth {
		return "auth"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	var transient *provider.TransientError
	if errors.As(err, &transient) {
		return "transient"
	}
	return "unknown"
}

// logQuotaPollTransition emits the contract's quota_poll_failed /
// quota_poll_recovered pair: WARN on the first failure or a class change,
// DEBUG for consecutive same-class failures, INFO on recovery. Fields are
// literal and there is no raw error or upstream body.
func (s *Server) logQuotaPollTransition(report *quotaReport, err error, prev *quotaReport, now time.Time) {
	if err == nil {
		if prev == nil || prev.pollClass == "" || prev.pollFailureSince.IsZero() {
			return
		}
		s.logger.Info("quota_poll_recovered",
			"account_id", report.AccountID,
			"provider", report.Provider,
			"class", prev.pollClass,
			"since", prev.pollFailureSince.UTC().Format(time.RFC3339),
			"stale_ms", now.Sub(prev.pollFailureSince).Milliseconds())
		return
	}
	classChanged := prev == nil || prev.pollClass != report.pollClass || prev.pollFailureSince.IsZero()
	attrs := []any{
		"account_id", report.AccountID,
		"provider", report.Provider,
		"class", report.pollClass,
		"since", report.pollFailureSince.UTC().Format(time.RFC3339),
		"stale_ms", now.Sub(report.pollFailureSince).Milliseconds(),
	}
	if status := provider.StatusCode(err); status != 0 {
		attrs = append(attrs, "upstream_status", status)
	}
	if classChanged {
		s.logger.Warn("quota_poll_failed", attrs...)
	} else {
		s.logger.Debug("quota_poll_failed", attrs...)
	}
}

// quotaReportersDTO lists the polled reporters: every pool account that has
// a report. Cursor is retired and never appears; historical rows stay in the
// store.
func (s *Server) quotaReportersDTO() []quotaReportDTO {
	out := make([]quotaReportDTO, 0, len(s.pool.Statuses()))
	for _, st := range s.pool.Statuses() {
		if r := s.quotaReportFor(st.ID); r != nil {
			out = append(out, r.dto())
		}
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
		version = "1.0.106"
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
