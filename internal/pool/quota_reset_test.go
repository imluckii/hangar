package pool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

var quotaResetEpoch = time.Unix(1_760_000_000, 0).UTC()

// advertisedResetOf reads the reset a returned quota error advertises.
func advertisedResetOf(t *testing.T, err error) int64 {
	t.Helper()
	var se *provider.StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want an upstream 429", err)
	}
	var doc struct {
		Error struct {
			ResetsAt int64 `json:"resets_at"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(se.Body), &doc); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, se.Body)
	}
	return doc.Error.ResetsAt
}

func twoAccounts(cfg *config.Config, dir string) {
	cfg.Accounts = cfg.Accounts[:2]
}

func TestDoQuotaFailureReportsTheEarliestPoolReset(t *testing.T) {
	f := newFixture(t, twoAccounts)
	f.fakeClock(quotaResetEpoch)

	// a is already out of limit and opens again in an hour.
	f.pool.Report("a", windowErr(quotaResetEpoch.Add(time.Hour)))
	// The thread runs on b, which then hits a limit of its own in three hours.
	f.fake.setErr("b", windowErr(quotaResetEpoch.Add(3*time.Hour)))

	_, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if got, want := advertisedResetOf(t, err), quotaResetEpoch.Add(time.Hour).Unix(); got != want {
		t.Fatalf("advertised reset = %d, want the pool's earliest %d", got, want)
	}
	// b's own bench is still its own window; only what the client is told moved.
	if got := benchOf(t, f, "b").until; !got.Equal(quotaResetEpoch.Add(3 * time.Hour)) {
		t.Fatalf("b bench = %v, want its advertised reset", got)
	}
}

func TestDoQuotaFailureKeepsTheFailingResetWhenSwitchedOff(t *testing.T) {
	off := false
	f := newFixture(t, func(cfg *config.Config, dir string) {
		twoAccounts(cfg, dir)
		cfg.Routing.EarliestLimitReset = &off
	})
	f.fakeClock(quotaResetEpoch)
	f.pool.Report("a", windowErr(quotaResetEpoch.Add(time.Hour)))
	f.fake.setErr("b", windowErr(quotaResetEpoch.Add(3*time.Hour)))

	_, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if got, want := advertisedResetOf(t, err), quotaResetEpoch.Add(3*time.Hour).Unix(); got != want {
		t.Fatalf("advertised reset = %d, want the failing account's %d", got, want)
	}
}

func TestDoQuotaFailureSaysNowWhenAnotherAccountIsFree(t *testing.T) {
	// One attempt only, and b runs first: a is left free while b's reply
	// is shaped.
	f := newFixture(t, func(cfg *config.Config, dir string) {
		twoAccounts(cfg, dir)
		cfg.Routing.Failover.MaxAttempts = 1
		for i := range cfg.Accounts {
			if cfg.Accounts[i].ID == "a" {
				cfg.Accounts[i].Label = "zzz"
			}
		}
	})
	f.fakeClock(quotaResetEpoch)
	f.fake.setErr("b", windowErr(quotaResetEpoch.Add(3*time.Hour)))

	_, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if got, want := advertisedResetOf(t, err), quotaResetEpoch.Unix(); got != want {
		t.Fatalf("advertised reset = %d, want now (%d): a is free", got, want)
	}
	if got := f.fake.callLog(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("executed %v, want only b", got)
	}
}

func TestDoQuotaResetIgnoresAccountsOutsideTheKeyScope(t *testing.T) {
	f := newFixture(t, twoAccounts)
	f.fakeClock(quotaResetEpoch)
	f.pool.Report("a", windowErr(quotaResetEpoch.Add(30*time.Minute)))
	f.fake.setErr("b", windowErr(quotaResetEpoch.Add(3*time.Hour)))

	// This key may only use b: a's earlier reset is not this client's to wait for.
	_, err := Do(f.pool, context.Background(), "m", "", []string{"b"}, exec)
	if got, want := advertisedResetOf(t, err), quotaResetEpoch.Add(3*time.Hour).Unix(); got != want {
		t.Fatalf("advertised reset = %d, want %d", got, want)
	}
}

func TestAllCoolingWaitsForTheQuotaResetNotAnAuthBench(t *testing.T) {
	f := newFixture(t, twoAccounts)
	f.fakeClock(quotaResetEpoch)
	// a's sign-in is stale (benched for the cooldown hour), b's window opens in three hours.
	f.pool.Report("a", statusErr(http.StatusUnauthorized))
	f.pool.Report("b", windowErr(quotaResetEpoch.Add(3*time.Hour)))

	_, err := f.pool.Pick("m", "", nil)
	var cooling *CoolingError
	if !errors.As(err, &cooling) || !cooling.Quota {
		t.Fatalf("Pick err = %v, want quota cooling", err)
	}
	if !cooling.RetryAt.Equal(quotaResetEpoch.Add(3 * time.Hour)) {
		t.Fatalf("RetryAt = %v, want the quota reset: an auth bench ending opens nothing", cooling.RetryAt)
	}

	// Only auth benches: the soonest of them still answers.
	g := newFixture(t, twoAccounts)
	g.fakeClock(quotaResetEpoch)
	g.pool.Report("a", statusErr(http.StatusUnauthorized))
	g.pool.Report("b", errors.New("oauth refresh: invalid_grant (400)"))
	_, err = g.pool.Pick("m", "", nil)
	if !errors.As(err, &cooling) || cooling.Quota {
		t.Fatalf("Pick err = %v, want auth-only cooling", err)
	}
	if !cooling.RetryAt.Equal(quotaResetEpoch.Add(time.Hour)) {
		t.Fatalf("RetryAt = %v, want the soonest auth bench", cooling.RetryAt)
	}
}
