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
//	                          window_seconds, percent_used, resets_at,
//	                          slope_per_hour, hours_to_full,
//	                          projected_full_at, resets_before_full,
//	                          confidence, samples, since_ts, last_seen_ts}] }
//
// The fit uses the last 48 hours of polled quota windows per account,
// provider and window, restarting at the most recent reset so a reset jump is
// never read as a burn spike. A projection that would land after the known
// reset instant is reported as resets_before_full with no depletion time.
// last_seen_ts exposes a stale snapshot. It is a read-only projection over
// stored samples and never probes an upstream provider.
func (s *Server) handleAdminForecast(w http.ResponseWriter, r *http.Request) {
	if s.usageQ == nil {
		writeError(w, http.StatusServiceUnavailable, "usage store not configured", "server_error")
		return
	}
	now := time.Now().UTC()
	since := now.Add(-usage.ForecastHistory)
	account := r.URL.Query().Get("account")

	ctx, cancel := context.WithTimeout(r.Context(), usageQueryTimeout)
	defer cancel()
	windows, err := s.usageQ.Forecast(ctx, now, since)
	if err != nil {
		if ctx.Err() != nil {
			writeError(w, http.StatusGatewayTimeout, "forecast query timed out", "server_error")
			return
		}
		s.logger.Warn("admin forecast failed", "error", err)
		writeError(w, http.StatusInternalServerError, "couldn’t read the quota forecast; retry", "server_error")
		return
	}
	if account != "" {
		filtered := windows[:0]
		for _, win := range windows {
			if win.AccountID == account {
				filtered = append(filtered, win)
			}
		}
		windows = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from":     since.Format(time.RFC3339),
		"to":       now.Format(time.RFC3339),
		"forecast": windows,
	})
}
