package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// handleAdminInsights serves the analytics read model the panel's insights
// boards consume:
//
//	GET /api/admin/insights?window=24h|7d|30d|all
//	  { window, from, to, data_start,
//	    models:       [{provider, model, requests, errors, input_tokens,
//	                    output_tokens, latency_p50_ms, latency_p95_ms,
//	                    ttft_p50_ms, ttft_p95_ms, output_tokens_per_sec,
//	                    context_window?, context_fill_pct?,
//	                    context_fill_max_pct?}],
//	    sessions:     [{session, key_name, environment, requests,
//	                    input_tokens, output_tokens, first_ts, last_ts,
//	                    span_seconds}],
//	    session_count, sessions_truncated,
//	    environments: [{key_name, environment, sessions, requests, ...}],
//	    clients:      [{client, requests, versions: [{version, ...}]}],
//	    streams:      [{provider, model, streams, stall_requests, stalls,
//	                    gap_p50_ms, gap_p95_ms, tps_p50}],
//	    tools:        [{provider, model, requests, calls,
//	                    tools: [{name, calls, requests}]}],
//	    plan_limits:  {windows, cycles, events} }
//
// Streams and tools are scoped to the requested window. plan_limits always
// covers the quota retention horizon (30d) so a timeline can show several
// resets; it reports observed percent-used, window duration and reset
// instants, and never claims an inferred absolute plan allowance.
//
// The same admin guard as every other /api/admin route (session cookie or
// the gateway trust header) protects it; it is a read-only aggregate and
// never touches upstream providers.
func (s *Server) handleAdminInsights(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	window, all, err := parseInsightsWindow(r.URL.Query().Get("window"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	now := time.Now().UTC()
	var since time.Time
	if !all {
		since = now.Add(-window)
	}

	ctx, cancel := context.WithTimeout(r.Context(), usageQueryTimeout)
	defer cancel()
	ins, err := s.usageQ.Insights(ctx, usage.InsightsQuery{Since: since, Until: now})
	if err != nil {
		if ctx.Err() != nil {
			writeError(w, http.StatusGatewayTimeout, "insights query timed out; use a narrower window", "server_error")
			return
		}
		s.logger.Warn("admin insights failed", "error", err)
		writeError(w, http.StatusInternalServerError, "couldn’t read insights; retry", "server_error")
		return
	}

	label := "all"
	from := ""
	if !all {
		label = quotaWindowLabel(window)
		from = since.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":             label,
		"from":               from,
		"to":                 now.Format(time.RFC3339),
		"data_start":         s.usageDataStartMS(ctx),
		"models":             ins.Models,
		"sessions":           ins.Sessions,
		"session_count":      ins.SessionCount,
		"sessions_truncated": ins.SessionsTruncated,
		"environments":       ins.Environments,
		"clients":            ins.Clients,
		"streams":            ins.Streams,
		"tools":              ins.Tools,
		"plan_limits":        ins.PlanLimits,
	})
}

// parseInsightsWindow accepts the four named ranges (24h/7d/30d/all) plus any
// other positive duration for ad-hoc questions. An unknown or non-positive
// value is a 400: unlike quota-history's chart hint, this powers an explicit
// data request and silently answering a different range would be a lie.
func parseInsightsWindow(v string) (time.Duration, bool, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 24 * time.Hour, false, nil
	}
	if strings.EqualFold(v, "all") {
		return 0, true, nil
	}
	d, err := parseWindow(v)
	if err != nil || d <= 0 {
		return 0, false, fmt.Errorf("window: want 24h, 7d, 30d or all")
	}
	if d > 366*24*time.Hour {
		d = 366 * 24 * time.Hour
	}
	return d, false, nil
}
