package server

import (
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

func TestModelsCatalogCache(t *testing.T) {
	c := modelsCatalogCache{}
	now := time.Now()

	// an empty upstream listing never enters the cache
	c.put("codex", nil, now)
	c.put("codex", []provider.Model{}, now)
	if last := c.lastGood("codex"); len(last) != 0 {
		t.Fatalf("empty listing entered the cache: %d models", len(last))
	}

	// a real listing becomes last-good and serves fresh reads
	good := []provider.Model{{ID: "gpt-6.1-terra", Raw: []byte(`{"slug":"gpt-6.1-terra"}`)}}
	c.put("codex", good, now)
	fresh, ok := c.get("codex", now.Add(10*time.Second))
	if !ok || len(fresh) != 1 {
		t.Fatalf("fresh read lost the listing: ok=%v n=%d", ok, len(fresh))
	}

	// past the TTL the fresh read misses but last-good survives
	if _, ok := c.get("codex", now.Add(modelsCatalogTTL+time.Minute)); ok {
		t.Fatal("stale entry served as fresh")
	}
	if last := c.lastGood("codex"); len(last) != 1 || last[0].ID != "gpt-6.1-terra" {
		t.Fatalf("last-good lost: %+v", last)
	}

	// an empty read does not overwrite last-good
	c.put("codex", nil, now.Add(modelsCatalogTTL+2*time.Minute))
	if last := c.lastGood("codex"); len(last) != 1 {
		t.Fatal("empty listing overwrote last-good")
	}
}
