package server_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

// Historical usage rows for accounts removed from config must never surface
// as accounts in the panel: the account list follows the live API/config,
// while the raw store stays untouched.
func TestHistoricalAccountsHiddenFromUsageAccountList(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)
	now := time.Now()
	for _, e := range []usage.Event{
		{Time: now, AccountID: "a", Provider: "codex", Model: "gpt-5", InputTok: 1000, OutputTok: 500, TotalTok: 1500},
		{Time: now, AccountID: "b", Provider: "codex", Model: "gpt-5", InputTok: 200, OutputTok: 100, TotalTok: 300},
		{Time: now, AccountID: "codex-removed", Provider: "codex", Model: "gpt-5", InputTok: 10, OutputTok: 0, TotalTok: 10},
		{Time: now, AccountID: "codex-removed-2", Provider: "codex", Model: "gpt-5", InputTok: 20_000, OutputTok: 18_000, TotalTok: 38_000},
	} {
		h.store.Record(e)
	}
	h.store.FlushNow()

	var out struct {
		Rows []struct {
			Group string `json:"group"`
		} `json:"rows"`
	}
	url := h.srv.URL + "/api/admin/usage?window=1h&group_by=account&bucket=minute"
	if code, body := doJSON(t, http.DefaultClient, "GET", url, "", &out); code != 200 {
		t.Fatalf("usage: %d %s", code, body)
	}
	if len(out.Rows) != 2 {
		t.Fatalf("account rows = %+v, want only the two configured accounts", out.Rows)
	}
	for _, r := range out.Rows {
		if r.Group == "codex-removed" || r.Group == "codex-removed-2" {
			t.Errorf("historical account %q leaked into the usage list", r.Group)
		}
	}

	// The same holds over 30d: the period people screenshot must not report
	// removed accounts as live ones.
	var month struct {
		Rows []struct {
			Group string `json:"group"`
		} `json:"rows"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?window=30d&group_by=account&bucket=day", "", &month); code != 200 {
		t.Fatalf("30d usage: %d %s", code, body)
	}
	if len(month.Rows) != 2 {
		t.Fatalf("30d account rows = %+v, want only live accounts", month.Rows)
	}
	for _, r := range month.Rows {
		if r.Group == "codex-removed" || r.Group == "codex-removed-2" {
			t.Errorf("30d view leaked historical account %q", r.Group)
		}
	}

	// The live account list is exactly the configured pool.
	var accts struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/accounts", "", &accts); code != 200 {
		t.Fatalf("accounts: %d %s", code, body)
	}
	if len(accts.Accounts) != 2 {
		t.Fatalf("accounts = %+v, want 2 configured", accts.Accounts)
	}

	// Raw history is preserved: the provider grouping still sees the traffic
	// those rows carry (only the account dimension follows config).
	var provOut struct {
		Rows []struct {
			Group string `json:"group"`
		} `json:"rows"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?window=1h&group_by=provider&bucket=minute", "", &provOut); code != 200 || len(provOut.Rows) == 0 {
		t.Errorf("provider rows = %+v", provOut.Rows)
	}
}
