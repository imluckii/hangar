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
		AccountID       string   `json:"account_id"`
		Provider        string   `json:"provider"`
		WindowKey       string   `json:"window_key"`
		PercentUsed     float64  `json:"percent_used"`
		SlopePerHour    float64  `json:"slope_per_hour"`
		HoursToFull     *float64 `json:"hours_to_full"`
		ProjectedFullAt string   `json:"projected_full_at"`
		Confidence      string   `json:"confidence"`
		Samples         int      `json:"samples"`
	} `json:"forecast"`
}

// The forecast endpoint projects each polled window from stored samples and
// honours the account filter.
func TestAdminForecastEndpoint(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	reset := base.Add(48 * time.Hour)

	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base, AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 20, WindowSeconds: 604800, ResetsAt: &reset},
		{TS: base, AccountID: "b", Provider: "zai", Key: "weekly", Label: "Weekly",
			PercentUsed: 80, WindowSeconds: 604800},
	})
	h.store.FlushNow()
	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base.Add(time.Hour), AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 30, WindowSeconds: 604800, ResetsAt: &reset},
		{TS: base.Add(time.Hour), AccountID: "b", Provider: "zai", Key: "weekly", Label: "Weekly",
			PercentUsed: 90, WindowSeconds: 604800},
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
