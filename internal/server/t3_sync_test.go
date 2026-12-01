package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

// GET /v1/t3-model-preferences hands t3-only machines the same per-driver
// payload the local settings mirror writes.
func TestT3ModelPreferencesEndpoint(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"codex/gpt-6.1-sol", "zai/glm-5.3"}}
	})
	resp, err := http.Get(h.srv.URL + "/v1/t3-model-preferences")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	var got struct {
		Instances map[string]struct {
			Blocks []struct {
				Prefix  string   `json:"prefix"`
				Allowed []string `json:"allowed"`
				Hidden  []string `json:"hidden"`
			} `json:"blocks"`
		} `json:"instances"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, raw)
	}
	codex := got.Instances["codex"]
	if len(codex.Blocks) != 1 || codex.Blocks[0].Prefix != "" || len(codex.Blocks[0].Hidden) != 1 || codex.Blocks[0].Hidden[0] != "gpt-6.1-sol" {
		t.Fatalf("codex: %s", raw)
	}
	if codex.Blocks[0].Allowed != nil {
		t.Fatalf("allowed must be null until a catalog is loaded: %s", raw)
	}
	// The harness wires only a codex account, so opencode fronts nothing
	// here; the block mapping itself is covered in t3_sync_internal_test.go.
	if oc, ok := got.Instances["opencode"]; !ok || oc.Blocks == nil {
		t.Fatalf("opencode: %v %s", ok, raw)
	}
	// A POST lands on the SPA catch-all like every other GET face (the mux
	// has no method-specific fallback), so it is a plain 404.
	if resp2, err := http.Post(h.srv.URL+"/v1/t3-model-preferences", "application/json", nil); err == nil {
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusNotFound {
			t.Fatalf("POST status %d, want 404", resp2.StatusCode)
		}
	}
}
