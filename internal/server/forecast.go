package server

import (
	"context"
	"net/http"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// handleAdminForecast serves the quota burn forecast:
//
//	GET /api/admin/forecast[?account=<id>]
//	  { from, to, forecast: [{account_id, provider, window_key, window_label,
//	                          kind, window_seconds?, percent_used, resets_at?,
//	                          slope_per_hour, hours_to_full?,
//	                          projected_full_at?, resets_before_full?,
//	                          projection_status, confidence, samples,
//	                          since_ts, last_seen_ts}] }
//
// The fit uses the last 48 hours of polled quota windows per account,
// provider and window, restarting at the most recent reset so a reset jump is
// never read as a burn spike. One all-account computation is cached for 60 s
// and the optional account filter is applied to the cached rows, so opening
// two accounts does not recompute the fit. It is a read-only projection over
// stored samples and never probes an upstream provider.
func (s *Server) handleAdminForecast(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	q := r.URL.Query()
	for k, vals := range q {
		if k != "account" {
			writeError(w, http.StatusBadRequest, "unknown parameter "+k, "invalid_request_error")
			return
		}
		if len(vals) > 1 {
			writeError(w, http.StatusBadRequest, "duplicate parameter account", "invalid_request_error")
			return
		}
	}
	now := time.Now().UTC()
	since := now.Add(-usage.ForecastHistory)
	account := q.Get("account")

	// The cache key resolves at the minute so repeated opens share one
	// all-account computation, but the query itself uses the real clock: a
	// sample written this minute must still be visible to the first read.
	key := sectionCacheKey("forecast", since.Truncate(time.Minute), now.Truncate(time.Minute))
	value, _, err := s.insightSection(r.Context(), "forecast", insightForecastTTL, key, func(ctx context.Context) (any, error) {
		if err := runInsightSectionHook("forecast"); err != nil {
			return nil, err
		}
		return s.usageQ.Forecast(ctx, now, since)
	})
	if err != nil {
		s.writeInsightSectionError(w, r, "quota forecast", err)
		return
	}
	all := value.([]usage.ForecastWindow)
	out := make([]usage.ForecastWindow, 0, len(all))
	for _, win := range all {
		if account == "" || win.AccountID == account {
			out = append(out, win)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from":     insightTime(since),
		"to":       insightTime(now),
		"forecast": out,
	})
}
