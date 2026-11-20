package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestAdminQuotaHistoryEndpoint proves the chain end to end with the
// sqlite store wired: one relayed request captures limit headers, history
// records them, and the endpoint folds a correct payload.
func TestAdminQuotaHistoryEndpoint(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	if code, body := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatalf("request failed: %d %s", code, body)
	}
	h.store.FlushNow()

	var out struct {
		Window     string `json:"window"`
		SeriesFrom string `json:"series_from"`
		Truncated  bool   `json:"truncated"`
		Series     []struct {
			TS           string   `json:"ts"`
			RemainingPct float64  `json:"remaining_pct"`
			DrainPerHour *float64 `json:"drain_per_hour"`
		} `json:"series"`
		Accounts []struct {
			AccountID        string  `json:"account_id"`
			TS               string  `json:"ts"`
			PrimaryUsed      float64 `json:"primary_used"`
			PrimaryResetsS   int64   `json:"primary_resets_s"`
			SecondaryUsed    float64 `json:"secondary_used"`
			SecondaryResetsS int64   `json:"secondary_resets_s"`
		} `json:"accounts"`
		Pooled struct {
			RemainingPct float64 `json:"remaining_pct"`
			TotalPct     float64 `json:"total_pct"`
			Accounts     int     `json:"accounts"`
			DrainPerHour float64 `json:"drain_per_hour"`
		} `json:"pooled"`
		PooledWeekly struct {
			RemainingPct float64 `json:"remaining_pct"`
			TotalPct     float64 `json:"total_pct"`
			Accounts     int     `json:"accounts"`
		} `json:"pooled_weekly"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/quota-history?window=24h", "", &out); code != 200 {
		t.Fatalf("quota-history: %d %s", code, body)
	}
	if out.Window != "24h" {
		t.Errorf("window = %q, want 24h", out.Window)
	}
	// series_from is the real start of the returned coverage; truncated says
	// whether the store's cap stopped the scan early. A fresh harness holds
	// one row, so the series covers the window and is not truncated.
	if _, err := time.Parse(time.RFC3339, out.SeriesFrom); err != nil {
		t.Errorf("series_from = %q: %v", out.SeriesFrom, err)
	}
	if out.Truncated {
		t.Errorf("truncated = true for a one-row window")
	}
	if len(out.Series) == 0 {
		t.Fatal("series empty: the captured snapshot should be folded in")
	}
	if out.Series[0].RemainingPct != 68.5 { // fake upstream reports 31.5% used
		t.Errorf("series[0].remaining_pct = %v, want 68.5", out.Series[0].RemainingPct)
	}
	if out.Series[0].DrainPerHour != nil {
		t.Errorf("series[0].drain_per_hour = %v, want null (no earlier point)", *out.Series[0].DrainPerHour)
	}
	if _, err := time.Parse(time.RFC3339, out.Series[0].TS); err != nil {
		t.Errorf("series[0].ts = %q: %v", out.Series[0].TS, err)
	}
	if len(out.Accounts) != 1 || out.Accounts[0].AccountID != "a" {
		t.Fatalf("accounts = %+v, want the serving account", out.Accounts)
	}
	acct := out.Accounts[0]
	if acct.PrimaryUsed != 31.5 || acct.PrimaryResetsS != 5400 {
		t.Errorf("account primary = %v/%d, want 31.5/5400", acct.PrimaryUsed, acct.PrimaryResetsS)
	}
	if acct.SecondaryUsed != 4.2 {
		t.Errorf("account secondary = %v, want 4.2", acct.SecondaryUsed)
	}
	if out.Pooled.RemainingPct != 68.5 || out.Pooled.TotalPct != 100 || out.Pooled.Accounts != 1 {
		t.Errorf("pooled = %+v, want 68.5/100/1", out.Pooled)
	}
	if out.PooledWeekly.RemainingPct != 95.8 || out.PooledWeekly.Accounts != 1 {
		t.Errorf("pooled_weekly = %+v, want 95.8/1", out.PooledWeekly)
	}

	// Bad window values fall back to 24h, never 400 (it is a hint, not a
	// command).
	var fallback struct {
		Window string `json:"window"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/quota-history?window=nonsense", "", &fallback); code != 200 || fallback.Window != "24h" {
		t.Errorf("bad window: %d %q", code, fallback.Window)
	}
}

// TestAdminQuotaHistoryEmpty proves the honest empty shape with the store
// wired but no traffic at all: empty arrays (not nulls), zero pool.
func TestAdminQuotaHistoryEmpty(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	var out struct {
		Series   []json.RawMessage `json:"series"`
		Accounts []json.RawMessage `json:"accounts"`
		Pooled   struct {
			Accounts int `json:"accounts"`
		} `json:"pooled"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/quota-history", "", &out); code != 200 {
		t.Fatalf("quota-history: %d %s", code, body)
	}
	if out.Series == nil || len(out.Series) != 0 {
		t.Errorf("series = %+v, want [] (empty but not null)", out.Series)
	}
	if out.Accounts == nil || len(out.Accounts) != 0 {
		t.Errorf("accounts = %+v, want [] (empty but not null)", out.Accounts)
	}
	if out.Pooled.Accounts != 0 {
		t.Errorf("pooled.accounts = %d, want 0", out.Pooled.Accounts)
	}
}

// TestAdminAccountsLastSeen: the accounts payload carries the last request
// time from the usage store.
func TestAdminAccountsLastSeen(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	if code, body := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatalf("request failed: %d %s", code, body)
	}
	h.store.FlushNow()

	var out struct {
		Accounts []struct {
			ID       string  `json:"id"`
			LastSeen *string `json:"last_seen"`
		} `json:"accounts"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/accounts", "", &out); code != 200 {
		t.Fatalf("accounts: %d %s", code, body)
	}
	if len(out.Accounts) != 1 || out.Accounts[0].LastSeen == nil {
		t.Fatalf("accounts = %+v, want last_seen set", out.Accounts)
	}
	if _, err := time.Parse(time.RFC3339, *out.Accounts[0].LastSeen); err != nil {
		t.Errorf("last_seen = %q: %v", *out.Accounts[0].LastSeen, err)
	}
}

func TestQuotaHistoryAcceptsSevenDays(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	var out struct {
		Window string `json:"window"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/quota-history?window=7d", "", &out); code != 200 || out.Window != "7d" {
		t.Fatalf("seven-day range: %d %s %+v", code, body, out)
	}
}
