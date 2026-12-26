package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

// The panel drags accounts into the fill-first order: PUT /api/admin/routing
// carries account_order, the pool tries listed accounts first in that order
// (unlisted ones follow by name), the list endpoint reports that order, and
// removing an account drops it from the order so the config stays valid.
func TestAdminRoutingAccountOrder(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b", "c"}, nil, false)
	base := h.srv.URL
	ids := func() string {
		var list struct {
			Accounts []struct {
				ID string `json:"id"`
			} `json:"accounts"`
		}
		if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/accounts", "", &list); code != 200 {
			t.Fatal("accounts GET failed")
		}
		out := make([]string, 0, len(list.Accounts))
		for _, a := range list.Accounts {
			out = append(out, a.ID)
		}
		return strings.Join(out, ",")
	}
	// Name order at rest: acct-a, acct-b, acct-c.
	if got := ids(); got != "a,b,c" {
		t.Fatalf("rest order = %s, want a,b,c", got)
	}

	var rt struct {
		Strategy        string `json:"strategy"`
		SessionAffinity bool   `json:"session_affinity"`
		AffinityTTL     string `json:"affinity_ttl"`
		Failover        struct {
			MaxAttempts       int    `json:"max_attempts"`
			Cooldown          string `json:"cooldown"`
			TransientStatuses []int  `json:"transient_statuses"`
			HoldThrottle      struct {
				Enabled bool   `json:"enabled"`
				MaxWait string `json:"max_wait"`
			} `json:"hold_throttle"`
		} `json:"failover"`
		AccountOrder []string `json:"account_order"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/routing", "", &rt); code != 200 {
		t.Fatal("routing GET failed")
	}
	if len(rt.AccountOrder) != 0 {
		t.Errorf("default account_order = %v, want an empty list", rt.AccountOrder)
	}
	put := func(order []string) (int, string) {
		// Every PUT carries the revision GET hands out now; one read before
		// the first save would be stale after it.
		body, err := json.Marshal(map[string]any{
			"rev":              currentRoutingRev(t, base),
			"strategy":         rt.Strategy,
			"session_affinity": rt.SessionAffinity,
			"affinity_ttl":     rt.AffinityTTL,
			"account_order":    order,
			"failover": map[string]any{
				"max_attempts":       rt.Failover.MaxAttempts,
				"cooldown":           rt.Failover.Cooldown,
				"transient_statuses": rt.Failover.TransientStatuses,
				"hold_throttle":      map[string]any{"enabled": rt.Failover.HoldThrottle.Enabled, "max_wait": rt.Failover.HoldThrottle.MaxWait},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", string(body), nil)
	}
	// c leads, then a; b is unlisted and follows by name.
	if code, out := put([]string{"c", "a"}); code != 200 {
		t.Fatalf("routing PUT: %d %s", code, out)
	}
	if got := ids(); got != "c,a,b" {
		t.Errorf("order after PUT = %s, want c,a,b", got)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(disk.Routing.AccountOrder, ",") != "c,a" {
		t.Errorf("account_order on disk = %v", disk.Routing.AccountOrder)
	}
	// Fill-first follows it: the first request lands on c.
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request after reorder failed")
	}
	if h.fake.attemptsFor("tok-c") != 1 || h.fake.attemptsFor("tok-a") != 0 {
		t.Errorf("fill-first after reorder: c=%d a=%d, want c first", h.fake.attemptsFor("tok-c"), h.fake.attemptsFor("tok-a"))
	}

	// An unknown or repeated id refuses with the validator's words and
	// changes nothing.
	if code, out := put([]string{"c", "ghost"}); code != 400 || !strings.Contains(out, "unknown account id") {
		t.Errorf("unknown id in order: %d %s, want 400", code, out)
	}
	if code, out := put([]string{"c", "c"}); code != 400 || !strings.Contains(out, "duplicate") {
		t.Errorf("duplicate id in order: %d %s, want 400", code, out)
	}
	if got := ids(); got != "c,a,b" {
		t.Errorf("refused PUT changed the order: %s", got)
	}

	// Removing c drops it from the order; the config still validates.
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/accounts/c", "", nil); code != 200 {
		t.Fatal("delete c failed")
	}
	disk, err = config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(disk.Routing.AccountOrder, ",") != "a" {
		t.Errorf("account_order after delete = %v, want [a]", disk.Routing.AccountOrder)
	}
	if got := ids(); got != "a,b" {
		t.Errorf("order after delete = %s, want a,b", got)
	}
}
