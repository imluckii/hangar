package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

// M18: model visibility. Hidden entries drop out of both /v1/models
// branches, are rejected with a clear 404 before the pool, and the admin
// API owns the hidden set through the atomic config write.

const gatewayTestSecret = "trusty-secret-0123456789"

func gatewayMode(t *testing.T) *harness {
	t.Helper()
	return newHarness(t, func(c *config.Config) {
		c.Admin.AuthMode = config.AuthModeGateway
		c.Admin.GatewaySecret = gatewayTestSecret
	})
}

func getModels(t *testing.T, base string) (int, string) {
	t.Helper()
	resp, err := http.Get(base + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(buf)
}

// hideViaAPI PUTs a full hidden set through the admin API.
func hideViaAPI(t *testing.T, base string, hidden ...string) (int, string) {
	t.Helper()
	body := `{"hidden":[]}`
	if len(hidden) > 0 {
		quoted := make([]string, len(hidden))
		for i, h := range hidden {
			quoted[i] = `"` + h + `"`
		}
		body = `{"hidden":[` + strings.Join(quoted, ",") + `]}`
	}
	return doAuth(t, base, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body)
}

func TestModelsVisibilityFiltersMergedListing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hidden []string
	}{
		{"qualified id", []string{"codex/gpt-5.5"}},
		{"bare id", []string{"gpt-5.5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(c *config.Config) {
				c.Models = &config.Models{Hidden: tc.hidden}
			})
			code, body := getModels(t, h.srv.URL)
			if code != 200 {
				t.Fatalf("models = %d %s", code, body)
			}
			if strings.Contains(body, "gpt-5.5") {
				t.Errorf("hidden model still listed: %s", body)
			}
			if !strings.Contains(body, `"models":`) {
				t.Errorf("listing lost its OpenAI shape: %s", body)
			}
		})
	}

	// Control: nothing hidden, the model stays listed.
	h := newHarness(t, nil)
	if _, body := getModels(t, h.srv.URL); !strings.Contains(body, "gpt-5.5") {
		t.Errorf("visible model missing from listing: %s", body)
	}
}

func TestModelsVisibilityFiltersCodexBranch(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"codex/gpt-5.5"}}
	})
	resp, err := http.Get(h.srv.URL + "/v1/models?client_version=0.159.0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := readAll(t, resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("codex models = %d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "gpt-5.5") {
		t.Errorf("hidden model still in the codex listing: %s", body)
	}
	if !strings.Contains(body, `"models":`) {
		t.Errorf("codex listing lost its shape: %s", body)
	}
}

func TestHiddenModelRejectedBeforePool(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"codex/gpt-5.5"}}
	})

	// Chat face: OpenAI-shaped 404 with the clear message.
	code, body := h.postChat(t, "", "", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusNotFound {
		t.Fatalf("chat for hidden model = %d %s, want 404", code, body)
	}
	var openAIErr struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &openAIErr); err != nil {
		t.Fatalf("error shape: %v (%s)", err, body)
	}
	if openAIErr.Error.Message != "model 'gpt-5.5' is hidden" || openAIErr.Error.Type != "invalid_request_error" {
		t.Errorf("error = %+v", openAIErr.Error)
	}

	// Responses face: same gate.
	resp, err := http.Post(h.srv.URL+"/v1/responses", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"input":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("responses for hidden model = %d, want 404", resp.StatusCode)
	}

	// Anthropic face: anthropic-shaped 404.
	resp, err = http.Post(h.srv.URL+"/v1/messages", "application/json",
		strings.NewReader(`{"model":"gpt-5.5","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body = readAll(t, resp.Body)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("messages for hidden model = %d %s, want 404", resp.StatusCode, body)
	}
	var anthropicErr struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &anthropicErr); err != nil {
		t.Fatalf("error shape: %v (%s)", err, body)
	}
	if anthropicErr.Type != "error" || anthropicErr.Error.Type != "not_found_error" ||
		anthropicErr.Error.Message != "model 'gpt-5.5' is hidden" {
		t.Errorf("error = %+v", anthropicErr)
	}

	// Nothing reached the upstream. A refusal is still one recorded event per
	// request (the telemetry contract), but it names no account and makes no
	// attempt: hidden models die before the pool, like scope errors.
	if n := h.fake.attemptsFor("tok-main"); n != 0 {
		t.Errorf("upstream saw %d attempts for a hidden model", n)
	}
	if events := h.sink.Snapshot(); len(events) != 3 {
		t.Errorf("recorded %d events for three rejected requests, want one each: %+v", len(events), events)
	}
	for _, e := range h.sink.Snapshot() {
		if e.Model != "gpt-5.5" {
			t.Errorf("event for another model recorded during the hidden-model check: %+v", e)
		}
		if e.Attempts != 0 || e.AccountID != "" || e.Provider != "" {
			t.Errorf("rejected request reached the pool: %+v", e)
		}
	}

	// Visible models keep today's behavior: the same chat body streams.
	code, body = h.postChat(t, "", "", `{"model":"gpt-5.5-other","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Errorf("visible model request = %d %s", code, body)
	}
}

func TestHiddenRowDoesNotBlockOtherProviderSameID(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"opencode-go/gpt-6-luna"}}
	})

	// Responses face serves codex only, where the id is visible: a hidden
	// row on another provider must not 404 it (catalog ids collide).
	resp, err := http.Post(h.srv.URL+"/v1/responses", "application/json",
		strings.NewReader(`{"model":"gpt-6-luna","stream":true,"input":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("responses for codex-visible id blocked by another provider's hidden row")
	}

	// Chat also serves the visible codex account; a different provider's row cannot block it.
	code, body := h.postChat(t, "", "", `{"model":"gpt-6-luna","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("chat for visible codex id = %d %s, want 200", code, body)
	}
}

func TestAdminModelsRequiresTrust(t *testing.T) {
	h := gatewayMode(t)
	base := h.srv.URL

	for _, tc := range []struct {
		desc  string
		trust string
	}{
		{"no header", ""},
		{"wrong secret", "not-the-secret"},
	} {
		if code, _ := doAuth(t, base, "GET", "/api/admin/models", "", tc.trust, ""); code != 401 {
			t.Errorf("GET %s = 401, got %d", tc.desc, code)
		}
		if code, _ := doAuth(t, base, "PUT", "/api/admin/models/visibility", "", tc.trust, `{"hidden":[]}`); code != 401 {
			t.Errorf("PUT %s = 401, got %d", tc.desc, code)
		}
	}
	// The refusal is a clean JSON error, ready for the panel's client.
	code, raw := doAuth(t, base, "GET", "/api/admin/models", "", "bad", "")
	if code != 401 || !strings.Contains(raw, "admin session required") {
		t.Errorf("wrong trust = 401 admin session required, got %d %s", code, raw)
	}
	if code, _ := doAuth(t, base, "GET", "/api/admin/models", "", gatewayTestSecret, ""); code != 200 {
		t.Errorf("GET with trust = 200, got %d", code)
	}
}

func TestAdminModelsVisibilityLifecycle(t *testing.T) {
	h := gatewayMode(t)
	base := h.srv.URL

	// All visible to start.
	code, raw := doAuth(t, base, "GET", "/api/admin/models", "", gatewayTestSecret, "")
	if code != 200 {
		t.Fatalf("GET models = %d %s", code, raw)
	}
	var state struct {
		Models []struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
			Visible  bool   `json:"visible"`
		} `json:"models"`
		UnknownHidden []string `json:"unknown_hidden"`
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Models) != 1 || state.Models[0].Provider != "codex" || state.Models[0].ID != "gpt-5.5" || !state.Models[0].Visible {
		t.Fatalf("initial rows = %+v", state.Models)
	}

	// Hide it: full-set replace, config.yaml carries the entry, the
	// listing drops the model, requests 404.
	if code, raw := hideViaAPI(t, base, "codex/gpt-5.5"); code != 200 {
		t.Fatalf("PUT hide = %d %s", code, raw)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if got := disk.HiddenModels(); len(got) != 1 || got[0] != "codex/gpt-5.5" {
		t.Fatalf("disk hidden = %v", got)
	}
	if _, body := getModels(t, base); strings.Contains(body, "gpt-5.5") {
		t.Errorf("listing still shows the hidden model: %s", body)
	}
	if code, body := h.postChat(t, "", "", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`); code != 404 {
		t.Errorf("hidden request = %d %s, want 404", code, body)
	}

	// Unknown-but-qualified ids are kept and flagged, not dropped: the
	// catalog rotates and hidden state must survive that.
	code, raw = hideViaAPI(t, base, "codex/rotated-away")
	if code != 200 {
		t.Fatalf("PUT unknown id = %d %s", code, raw)
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Models) != 1 || !state.Models[0].Visible {
		t.Errorf("full-set replace should clear the previous hide: %+v", state.Models)
	}
	if len(state.UnknownHidden) != 1 || state.UnknownHidden[0] != "codex/rotated-away" {
		t.Errorf("unknown_hidden = %v", state.UnknownHidden)
	}
	disk, _ = config.Load(h.cfgMgr.Path())
	if got := disk.HiddenModels(); len(got) != 1 || got[0] != "codex/rotated-away" {
		t.Errorf("unknown id not persisted: %v", got)
	}

	// A bare id hides the row on its serving provider.
	if code, _ := hideViaAPI(t, base, "gpt-5.5"); code != 200 {
		t.Fatalf("PUT bare id failed")
	}
	code, raw = doAuth(t, base, "GET", "/api/admin/models", "", gatewayTestSecret, "")
	if code != 200 {
		t.Fatalf("GET models = %d %s", code, raw)
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Models) != 1 || state.Models[0].Visible {
		t.Errorf("bare id should hide the serving row: %+v", state.Models)
	}

	// Restore: empty set drops the models block from config.yaml.
	if code, _ := hideViaAPI(t, base); code != 200 {
		t.Fatalf("PUT restore failed")
	}
	disk, _ = config.Load(h.cfgMgr.Path())
	if disk.Models != nil {
		t.Errorf("empty set should drop the models block, got %+v", disk.Models)
	}
	if _, body := getModels(t, base); !strings.Contains(body, "gpt-5.5") {
		t.Errorf("restored model missing from listing: %s", body)
	}
}

func TestAdminModelsVisibilityRejectsBadEntries(t *testing.T) {
	h := gatewayMode(t)
	base := h.srv.URL

	for _, body := range []string{
		`{"hidden":["anthropic/claude-4"]}`, // unknown provider
		`{"hidden":["codex/"]}`,             // missing model id
		`{"hidden":["  "]}`,                 // blank
	} {
		if code, _ := doAuth(t, base, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body); code != 400 {
			t.Errorf("PUT %s = 400, got %d", body, code)
		}
	}
	if got := h.cfgMgr.Current().Models; got != nil {
		t.Errorf("refused writes must not change config, got %+v", got)
	}
}

func TestModelsVisibilityHotReload(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	if _, body := getModels(t, base); !strings.Contains(body, "gpt-5.5") {
		t.Fatalf("model missing before reload: %s", body)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = h.cfgMgr.Watch(ctx) }()

	disk := h.cfgMgr.Current().Clone()
	disk.Models = &config.Models{Hidden: []string{"gpt-5.5"}}
	if err := config.Save(h.cfgMgr.Path(), disk); err != nil {
		t.Fatal(err)
	}

	// The watcher debounces; the next listing after it settles must
	// reflect the edit with no restart.
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, body := getModels(t, base)
		if !strings.Contains(body, "gpt-5.5") {
			return // reload landed
		}
		if time.Now().After(deadline) {
			t.Fatalf("hot reload never hid the model: %s", body)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestVisibilityCollisionsFollowServingProvider(t *testing.T) {
	for _, tc := range []struct{ hidden, wantProvider string }{
		{"opencode-go/gpt-5.5", "codex"},
		{"codex/gpt-5.5", "opencode-go"},
	} {
		t.Run(tc.hidden, func(t *testing.T) {
			h := newRoutingHarness(t, func(c *config.Config) { c.Models = &config.Models{Hidden: []string{tc.hidden}} })
			// This fake's old model id enters the ownership cache via Models.
			getModels(t, h.srv.URL)
			resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || resp.Header.Get("X-Hangar-Upstream") != "" {
				t.Fatalf("chat status %d, upstream %q", resp.StatusCode, resp.Header.Get("X-Hangar-Upstream"))
			}
			code, body := getModels(t, h.srv.URL)
			if code != 200 || !strings.Contains(body, `"gpt-5.5"`) {
				t.Fatalf("visible duplicate missing: %d %s", code, body)
			}
		})
	}
	h := newFacesHarness(t, func(c *config.Config) { c.Models = &config.Models{Hidden: []string{"opencode-go/claude-sonnet-5-5"}} })
	resp, err := http.Post(h.srv.URL+"/v1/messages", "application/json", strings.NewReader(`{"model":"claude-sonnet-5-5","max_tokens":8,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("visible native messages model = %d", resp.StatusCode)
	}
}

func TestAdminModelsEmptyPoolIsEmptyCatalog(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Accounts = nil })
	resp, err := http.Get(h.srv.URL + "/api/admin/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := readAll(t, resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(body, `"models":[]`) {
		t.Fatalf("empty admin catalog = %d %s", resp.StatusCode, body)
	}
}

// TestAdminModelsVisibilityMergeKeepsUnnamedEntries pins the merge contract:
// {"hide":[...],"show":[...]} changes only the named rows, so hiding one
// model from the panel cannot silently un-hide entries the browser never
// loaded (a full-set replace still does exactly that, by design).
func TestAdminModelsVisibilityMergeKeepsUnnamedEntries(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.AuthMode = config.AuthModeGateway
		c.Admin.GatewaySecret = gatewayTestSecret
		c.Models = &config.Models{Hidden: []string{"claude/keep-me-hidden"}}
	})
	put := func(body string) (int, string) {
		return doAuth(t, h.srv.URL, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body)
	}

	// Merge-hide adds one row and leaves the unrelated entry alone.
	if code, body := put(`{"hide":["codex/gpt-5.5"]}`); code != 200 {
		t.Fatalf("merge hide = %d %s", code, body)
	} else if !strings.Contains(body, `"unknown_hidden"`) {
		t.Errorf("merge reply missing unknown_hidden: %s", body)
	}
	hidden := h.cfgMgr.Current().HiddenModels()
	if len(hidden) != 2 {
		t.Fatalf("hidden after merge hide = %v", hidden)
	}

	// Merge-show removes the named row (bare id matching every provider
	// qualifier), still leaving the unrelated entry.
	if code, body := put(`{"show":["gpt-5.5"]}`); code != 200 {
		t.Fatalf("merge show = %d %s", code, body)
	}
	hidden = h.cfgMgr.Current().HiddenModels()
	if len(hidden) != 1 || hidden[0] != "claude/keep-me-hidden" {
		t.Fatalf("hidden after merge show = %v, want only the unrelated entry", hidden)
	}

	// A body with neither shape is refused with both contracts named.
	if code, body := put(`{}`); code != 400 || !strings.Contains(body, "hidden") || !strings.Contains(body, "hide") {
		t.Errorf("shape-less body = %d %s", code, body)
	}

	// Unknown provider names are refused (zai is in the accepted set).
	if code, body := put(`{"hide":["nope/model"]}`); code != 400 || !strings.Contains(body, "zai") {
		t.Errorf("unknown provider = %d %s", code, body)
	}
}
