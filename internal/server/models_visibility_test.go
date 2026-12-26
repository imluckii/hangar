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

// modelsRev reads the config revision GET /api/admin/models replies with.
func modelsRev(t *testing.T, base string) string {
	t.Helper()
	code, raw := doAuth(t, base, "GET", "/api/admin/models", "", gatewayTestSecret, "")
	var reply struct {
		ConfigRev string `json:"config_rev"`
	}
	if code != 200 || json.Unmarshal([]byte(raw), &reply) != nil || reply.ConfigRev == "" {
		t.Fatalf("GET models rev = %d %s", code, raw)
	}
	return reply.ConfigRev
}

// replaceViaAPI PUTs a full hidden set through the admin API, guarded by
// the live revision (the shape a full replace must carry).
func replaceViaAPI(t *testing.T, base string, hidden ...string) (int, string) {
	t.Helper()
	quoted := make([]string, len(hidden))
	for i, h := range hidden {
		quoted[i] = `"` + h + `"`
	}
	body := `{"hidden":[` + strings.Join(quoted, ",") + `],"config_rev":"` + modelsRev(t, base) + `"}`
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
	if code, raw := replaceViaAPI(t, base, "codex/gpt-5.5"); code != 200 {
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
	code, raw = replaceViaAPI(t, base, "codex/rotated-away")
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
	if code, _ := replaceViaAPI(t, base, "gpt-5.5"); code != 200 {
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
	if code, _ := replaceViaAPI(t, base); code != 200 {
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

	// The shared selector grammar accepts a slashed bare id whose first
	// segment is not a provider (CP-11): it is stored and hides that id
	// globally.
	if code, body := replaceViaAPI(t, base, "anthropic/claude-4"); code != 200 {
		t.Fatalf("bare slashed id = %d %s", code, body)
	}
	disk, _ := config.Load(h.cfgMgr.Path())
	if disk.Models == nil || len(disk.Models.Hidden) != 1 || disk.Models.Hidden[0] != "anthropic/claude-4" {
		t.Fatalf("bare slashed id not persisted: %+v", disk.Models)
	}
	if code, body := replaceViaAPI(t, base); code != 200 {
		t.Fatalf("restore = %d %s", code, body)
	}

	rev := modelsRev(t, base)
	for _, entries := range []string{
		`"codex/"`, // known qualifier, missing model id
		`"*/"`,     // global marker, missing model id
		`"  "`,     // blank
	} {
		body := `{"hidden":[` + entries + `],"config_rev":"` + rev + `"}`
		if code, got := doAuth(t, base, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body); code != 400 {
			t.Errorf("PUT %s = 400, got %d %s", body, code, got)
		}
	}
	if got := h.cfgMgr.Current().Models; got != nil && len(got.Hidden) != 0 {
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

	// A known qualifier with no model id is refused before anything is
	// written; an unknown first segment is a bare id, not a provider typo.
	if code, body := put(`{"hide":["codex/"]}`); code != 400 || !strings.Contains(body, "model") {
		t.Errorf("empty qualified entry = %d %s", code, body)
	}
	if code, body := put(`{"hide":["nope/model"]}`); code != 200 {
		t.Errorf("bare slashed id = %d %s", code, body)
	}
}

// TestAdminModelsVisibilityPreservesContextPins pins the write contract: a
// hide/show delta and a full-set replace both keep models.context_windows.
// Hiding a model must never erase an operator's pinned window.
func TestAdminModelsVisibilityPreservesContextPins(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.AuthMode = config.AuthModeGateway
		c.Admin.GatewaySecret = gatewayTestSecret
		c.Models = &config.Models{
			Hidden:         []string{"claude/keep-me-hidden"},
			ContextWindows: map[string]int64{"codex/gpt-5.5": 524288},
		}
	})
	put := func(body string) (int, string) {
		return doAuth(t, h.srv.URL, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body)
	}

	// One delta names both a hide and a show; the merge runs on the latest
	// snapshot and keeps the pin.
	if code, body := put(`{"hide":["codex/gpt-5.5"],"show":["claude/keep-me-hidden"]}`); code != 200 {
		t.Fatalf("delta merge = %d %s", code, body)
	}
	models := h.cfgMgr.Current().Models
	if models == nil || models.ContextWindows["codex/gpt-5.5"] != 524288 {
		t.Fatalf("delta merge erased the context pin: %+v", models)
	}
	if models.Hidden == nil || len(models.Hidden) != 1 || models.Hidden[0] != "codex/gpt-5.5" {
		t.Fatalf("delta merge hidden = %v", models.Hidden)
	}

	// A full-set replace keeps the pin too and drops the hidden list.
	if code, body := replaceViaAPI(t, h.srv.URL); code != 200 {
		t.Fatalf("replace = %d %s", code, body)
	}
	models = h.cfgMgr.Current().Models
	if models == nil || models.ContextWindows["codex/gpt-5.5"] != 524288 {
		t.Fatalf("full replace erased the context pin: %+v", models)
	}
	if len(models.Hidden) != 0 {
		t.Fatalf("full replace left hidden entries: %v", models.Hidden)
	}
}

// TestAdminModelsVisibilityReplaceGuard pins C3: the merge shape is
// unchanged, the full-replace shape needs config_rev (400 when missing) and
// is refused with 409 when the live config moved since (nothing written).
func TestAdminModelsVisibilityReplaceGuard(t *testing.T) {
	h := gatewayMode(t)
	base := h.srv.URL
	put := func(body string) (int, string) {
		return doAuth(t, base, "PUT", "/api/admin/models/visibility", "", gatewayTestSecret, body)
	}

	// The merge shape needs no revision.
	if code, body := put(`{"hide":["codex/gpt-5.5"]}`); code != 200 {
		t.Fatalf("merge = %d %s", code, body)
	}
	// A replace without one is refused before anything is written.
	for _, body := range []string{`{"hidden":[]}`, `{"hidden":[],"config_rev":""}`} {
		if code, got := put(body); code != 400 || !strings.Contains(got, "config_rev") {
			t.Errorf("PUT %s = %d %s, want 400 naming config_rev", body, code, got)
		}
	}
	if hidden := h.cfgMgr.Current().HiddenModels(); len(hidden) != 1 || hidden[0] != "codex/gpt-5.5" {
		t.Fatalf("a refused replace wrote the config: %v", hidden)
	}

	// A replace read before another save landed is stale: 409, nothing written.
	stale := modelsRev(t, base)
	if code, body := put(`{"hide":["codex/gpt-6-luna"]}`); code != 200 {
		t.Fatalf("intervening merge = %d %s", code, body)
	}
	code, body := put(`{"hidden":[],"config_rev":"` + stale + `"}`)
	var refusal struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if code != 409 || json.Unmarshal([]byte(body), &refusal) != nil || refusal.Error.Type != "conflict_error" ||
		!strings.Contains(refusal.Error.Message, "config.yaml changed") {
		t.Fatalf("stale replace = %d %s, want 409 conflict_error", code, body)
	}
	if hidden := h.cfgMgr.Current().HiddenModels(); len(hidden) != 2 {
		t.Fatalf("a stale replace wrote the config: %v", hidden)
	}

	// The live revision carries it through, and the reply carries the
	// revision of what it wrote.
	code, body = replaceViaAPI(t, base, "codex/gpt-5.5")
	var reply struct {
		ConfigRev string           `json:"config_rev"`
		Unknown   []string         `json:"unknown_hidden"`
		Models    []map[string]any `json:"models"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &reply) != nil || reply.ConfigRev != config.Revision(h.cfgMgr.Current()) {
		t.Fatalf("replace = %d %s", code, body)
	}
	if hidden := h.cfgMgr.Current().HiddenModels(); len(hidden) != 1 || hidden[0] != "codex/gpt-5.5" {
		t.Fatalf("replace did not drop the unnamed entry: %v", hidden)
	}
	if reply.Unknown == nil || len(reply.Unknown) != 0 {
		t.Errorf("an empty unknown_hidden must be [], got %v", reply.Unknown)
	}
	for _, row := range reply.Models {
		for _, field := range []string{"kind", "pickable", "relay", "catalog_stale"} {
			if _, ok := row[field]; !ok {
				t.Errorf("row %v lacks %s", row, field)
			}
		}
	}
}

// TestAdminModelsReplyShape pins the GET reply the panel reads: the
// revision, empty lists as [], and a provider graded fresh with its fetch
// time.
func TestAdminModelsReplyShape(t *testing.T) {
	h := gatewayMode(t)
	code, raw := doAuth(t, h.srv.URL, "GET", "/api/admin/models", "", gatewayTestSecret, "")
	var reply struct {
		Providers []struct {
			Provider   string  `json:"provider"`
			State      string  `json:"state"`
			FetchedAt  *string `json:"fetched_at"`
			AgeSeconds *int64  `json:"age_s"`
			ModelCount int     `json:"model_count"`
		} `json:"providers"`
		Unknown    []string            `json:"unknown_hidden"`
		Unverified []string            `json:"unverified_hidden"`
		Strays     map[string][]string `json:"relay_strays"`
		Pickers    map[string]any      `json:"pickers"`
		Sync       map[string]any      `json:"sync"`
		ConfigRev  string              `json:"config_rev"`
	}
	if code != 200 || json.Unmarshal([]byte(raw), &reply) != nil {
		t.Fatalf("GET = %d %s", code, raw)
	}
	if reply.ConfigRev == "" || reply.Unknown == nil || reply.Unverified == nil || reply.Strays == nil || reply.Pickers == nil || reply.Sync == nil {
		t.Fatalf("reply shape = %s", raw)
	}
	if len(reply.Providers) != 1 || reply.Providers[0].Provider != "codex" || reply.Providers[0].State != "ok" ||
		reply.Providers[0].FetchedAt == nil || reply.Providers[0].AgeSeconds == nil || reply.Providers[0].ModelCount != 1 {
		t.Errorf("providers = %+v", reply.Providers)
	}
	if !strings.Contains(raw, `"relay":"no_block"`) || !strings.Contains(raw, `"kind":"chat"`) || !strings.Contains(raw, `"pickable":false`) {
		t.Errorf("row fields missing: %s", raw)
	}
}
