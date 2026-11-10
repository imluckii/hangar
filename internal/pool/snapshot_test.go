package pool

import (
	"testing"
)

// An in-flight request owns its original registry even when a concurrent
// request has already populated the cache for a newer config snapshot.
func TestPickUsesItsRegistrySnapshot(t *testing.T) {
	f := newFixture(t, nil)
	old := f.mgr.Current()
	reg := f.pool.registry(old)
	next := old.Clone()
	next.Accounts = nil
	f.pool.registry(next)
	pick, err := f.pool.pickFrom(old, reg, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "a" {
		t.Fatalf("picked %+v", pick.Account)
	}
}
