package server_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

type forecastReply struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Forecast []struct {
		AccountID        string   `json:"account_id"`
		Provider         string   `json:"provider"`
		WindowKey        string   `json:"window_key"`
		PercentUsed      float64  `json:"percent_used"`
		SlopePerHour     float64  `json:"slope_per_hour"`
		HoursToFull      *float64 `json:"hours_to_full"`
		ProjectedFullAt  string   `json:"projected_full_at"`
		ResetsBeforeFull bool     `json:"resets_before_full"`
		Confidence       string   `json:"confidence"`
		Samples          int      `json:"samples"`
		LastSeenTS       string   `json:"last_seen_ts"`
	} `json:"forecast"`
}

// The forecast endpoint projects each polled window from stored samples and
// honours the account filter.
func TestAdminForecastEndpoint(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	reset := base.Add(48 * time.Hour)
	resetSoon := base.Add(90 * time.Minute)

	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base, AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 20, WindowSeconds: 604800, ResetsAt: &reset},
		{TS: base, AccountID: "b", Provider: "zai", Key: "weekly", Label: "Weekly",
			PercentUsed: 80, WindowSeconds: 604800, ResetsAt: &resetSoon},
	})
	h.store.FlushNow()
	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base.Add(time.Hour), AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 30, WindowSeconds: 604800, ResetsAt: &reset},
		{TS: base.Add(time.Hour), AccountID: "b", Provider: "zai", Key: "weekly", Label: "Weekly",
			PercentUsed: 90, WindowSeconds: 604800, ResetsAt: &resetSoon},
	})
	h.store.FlushNow()

	var out forecastReply
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/forecast", "", &out); code != 200 {
		t.Fatalf("forecast: %d %s", code, body)
	}
	if out.From == "" || out.To == "" {
		t.Errorf("range = %q..%q", out.From, out.To)
	}
	if len(out.Forecast) != 2 {
		t.Fatalf("forecast = %+v, want 2 windows", out.Forecast)
	}
	byAccount := make(map[string]int)
	for i, win := range out.Forecast {
		byAccount[win.AccountID] = i
	}
	a := out.Forecast[byAccount["a"]]
	if a.PercentUsed != 30 || a.SlopePerHour != 10 {
		t.Errorf("account a = %+v, want 30%% at 10/h", a)
	}
	if a.HoursToFull == nil || *a.HoursToFull != 7 {
		t.Errorf("account a hours_to_full = %v, want 7", a.HoursToFull)
	}
	if a.ProjectedFullAt == "" || a.Confidence != "low" || a.Samples != 2 {
		t.Errorf("account a projection = %+v", a)
	}
	seen, err := time.Parse(time.RFC3339, a.LastSeenTS)
	if err != nil || !seen.Equal(base.Add(time.Hour)) {
		t.Errorf("account a last_seen_ts = %q (%v), want the newest sample", a.LastSeenTS, err)
	}

	// Account b would deplete an hour after its last sample, but its window
	// resets 30 minutes after that: report the reset, not a depletion time.
	b := out.Forecast[byAccount["b"]]
	if !b.ResetsBeforeFull || b.HoursToFull != nil || b.ProjectedFullAt != "" {
		t.Errorf("account b = %+v, want resets_before_full and no depletion time", b)
	}

	// The filter narrows to one account; an unknown one returns an empty list,
	// not an error.
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/forecast?account=a", "", &out); code != 200 {
		t.Fatalf("filtered forecast: %d %s", code, body)
	}
	if len(out.Forecast) != 1 || out.Forecast[0].AccountID != "a" {
		t.Errorf("filtered forecast = %+v", out.Forecast)
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/forecast?account=nope", "", &out); code != 200 {
		t.Fatalf("unknown account: %d %s", code, body)
	}
	if out.Forecast == nil || len(out.Forecast) != 0 {
		t.Errorf("unknown account forecast = %+v, want empty list", out.Forecast)
	}
}
