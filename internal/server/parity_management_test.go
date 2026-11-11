package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParityManagementHonorsAccountScope(t *testing.T) {
	h := newGrokFidelityHarness(t)
	w := h.request("GET", "/v0/management/auth-files", "grok-key", "")
	var out struct {
		Files []struct {
			Provider string `json:"provider"`
		} `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || len(out.Files) != 1 || out.Files[0].Provider != "grok" {
		t.Fatalf("account catalog crossed key scope: %s", w.Body.String())
	}
	for _, path := range []string{"/v0/management/api-call", "/v0/management/reset-quota"} {
		w = h.request("POST", path, "grok-key", `{"auth_index":"codex-account","method":"GET","url":"https://chatgpt.com/backend-api/wham/usage"}`)
		if w.Code != 404 {
			t.Fatalf("out-of-scope account reachable at %s: %d", path, w.Code)
		}
	}
	w = h.request("POST", "/v0/management/api-call", "all-key", `{"auth_index":"codex-account","method":"GET","url":"https://api.anthropic.com/api/oauth/usage"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "url not allowed for codex") {
		t.Fatal("account credential can cross provider usage endpoints")
	}
}
