package pool

import (
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
	"testing"
)

func TestConfiguredTransientStatuses(t *testing.T) {
	c := config.Default()
	c.Routing.Failover.TransientStatuses = []int{409}
	for _, tc := range []struct {
		code int
		want provider.ErrorClass
	}{
		{409, provider.ClassTransient}, {500, provider.ClassClient}, {429, provider.ClassQuota}, {401, provider.ClassAuth},
	} {
		if got := classify(c, &provider.StatusError{Code: tc.code}); got != tc.want {
			t.Errorf("status %d: %v, want %v", tc.code, got, tc.want)
		}
	}
	c.Routing.Failover.TransientStatuses = []int{}
	c.ApplyDefaults()
	if got := classify(c, &provider.StatusError{Code: 503}); got != provider.ClassClient {
		t.Fatalf("explicit empty retry list ignored: %v", got)
	}
	if got := classify(c, provider.ErrEmptyStream); got != provider.ClassTransient {
		t.Fatalf("empty stream no longer retries: %v", got)
	}
}
