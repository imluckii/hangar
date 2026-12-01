package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

// heartbeatStatus pings the connect heartbeat with one raw consumer key.
func heartbeatStatus(t *testing.T, base, key string) int {
	t.Helper()
	req, err := http.NewRequest("POST", base+"/api/connect/heartbeat", strings.NewReader(`{"version":"env-key-test","platform":"Linux"}`))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// The admin key list joins each environment's key name to its environment so
// the panel can tell an environment's single secret from a client key. Both
// kinds live in the same list: the client/environment split is UI-side only.
func TestKeysListJoinsEnvironment(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "box")
	enroll(t, base, token)
	if code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"client"}`, nil); code != http.StatusCreated {
		t.Fatalf("create client key: %d %s", code, body)
	}

	var list struct {
		Keys []map[string]any `json:"keys"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/keys", "", &list); code != http.StatusOK {
		t.Fatalf("list keys: %d %s", code, body)
	}
	if len(list.Keys) != 2 {
		t.Fatalf("keys = %+v", list.Keys)
	}
	seenEnv, seenClient := false, false
	for _, k := range list.Keys {
		switch k["name"] {
		case "env-box":
			seenEnv = true
			if k["environment"] != "box" {
				t.Errorf("env key environment = %v, want box", k["environment"])
			}
		case "client":
			seenClient = true
			if _, ok := k["environment"]; ok {
				t.Errorf("client key carries an environment field: %+v", k)
			}
		default:
			t.Errorf("unexpected key %+v", k)
		}
	}
	if !seenEnv || !seenClient {
		t.Fatalf("list missing a key: env=%v client=%v (%+v)", seenEnv, seenClient, list.Keys)
	}
}

// env- names are minted by enroll only; the manual create surface refuses
// them, both by prefix and by an exact match against an environment's key.
func TestKeysCreateRejectsEnvNames(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "box")
	enroll(t, base, token)

	for _, name := range []string{"env-x", "env-box"} {
		code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"`+name+`"}`, nil)
		if code != http.StatusConflict || !strings.Contains(body, "reserved for environments") {
			t.Errorf("create %q: %d %s, want 409 reserved", name, code, body)
		}
	}
	// A normal client key is untouched by the reservation.
	if code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"normal"}`, nil); code != http.StatusCreated {
		t.Fatalf("create normal key: %d %s", code, body)
	}
}

// An environment's key cannot be deleted behind its back: the row would
// outlive its only secret and the machine would be unrecoverable.
func TestKeysDeleteRefusesEnvironmentKey(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "box")
	envKey := enroll(t, base, token)
	if code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"client"}`, nil); code != http.StatusCreated {
		t.Fatalf("create client key: %d %s", code, body)
	}

	code, body := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/keys/env-box", "", nil)
	if code != http.StatusConflict || !strings.Contains(body, "belongs to the box environment") {
		t.Fatalf("delete env key: %d %s, want 409", code, body)
	}
	if code, _ := h.postChat(t, envKey, "", chatBody); code != http.StatusOK {
		t.Fatalf("refused delete revoked the env key: %d", code)
	}
	// A client key still deletes normally.
	if code, body := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/keys/client", "", nil); code != http.StatusOK {
		t.Fatalf("delete client key: %d %s", code, body)
	}
}

// An environment key covers every account; scoping it is refused while the
// off-switch and throttle stay adjustable.
func TestKeysPatchEnvironmentKey(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "box")
	envKey := enroll(t, base, token)

	for _, body := range []string{`{"accounts":[]}`, `{"accounts":["main"]}`} {
		code, out := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/env-box", body, nil)
		if code != http.StatusBadRequest || !strings.Contains(out, "covers every account") {
			t.Errorf("patch %s: %d %s, want 400", body, code, out)
		}
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range disk.APIKeys {
		if k.Name == "env-box" && len(k.Accounts) != 0 {
			t.Fatalf("refused patch scoped the key: %+v", k.Accounts)
		}
	}

	var dto struct {
		Disabled    bool   `json:"disabled"`
		RPM         int    `json:"rpm"`
		Environment string `json:"environment"`
	}
	if code, body := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/env-box", `{"disabled":true}`, &dto); code != http.StatusOK {
		t.Fatalf("patch disabled: %d %s", code, body)
	}
	if !dto.Disabled || dto.Environment != "box" {
		t.Errorf("patch reply = %+v, want disabled env-box joined to box", dto)
	}
	if code, _ := h.postChat(t, envKey, "", chatBody); code != http.StatusUnauthorized {
		t.Fatalf("disabled env key accepted: %d", code)
	}
	if code, body := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/env-box", `{"disabled":false,"rpm":5}`, &dto); code != http.StatusOK {
		t.Fatalf("patch rpm: %d %s", code, body)
	}
	if dto.Disabled || dto.RPM != 5 {
		t.Errorf("patch reply = %+v, want enabled rpm 5", dto)
	}
	if code, _ := h.postChat(t, envKey, "", chatBody); code != http.StatusOK {
		t.Fatalf("re-enabled env key refused: %d", code)
	}
}

// Re-pair: a fresh token for the environment's own name rotates its key in
// place (same row, same key name); the old raw key dies on the hot reload.
// A token naming a different environment cannot take the name over.
func TestEnrollRePairRotatesKey(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	tok1, _ := mintEnrollToken(t, base, "box")
	oldKey := enroll(t, base, tok1)
	if code := heartbeatStatus(t, base, oldKey); code != http.StatusOK {
		t.Fatalf("heartbeat with fresh key: %d", code)
	}

	type envRow struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		KeyName string `json:"key_name"`
	}
	var envs struct {
		Environments []envRow `json:"environments"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != http.StatusOK || len(envs.Environments) != 1 {
		t.Fatalf("environments before re-pair: %d %s", code, body)
	}
	before := envs.Environments[0]

	tok2, _ := mintEnrollToken(t, base, "box")
	var repaired struct {
		Name     string `json:"name"`
		Key      string `json:"key"`
		BaseURL  string `json:"base_url"`
		Repaired bool   `json:"repaired"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+tok2+`","name":"box","platform":"Linux","version":"re-pair"}`, &repaired)
	if code != http.StatusCreated || !repaired.Repaired {
		t.Fatalf("re-pair: %d %s, want 201 repaired", code, body)
	}
	if repaired.Name != "box" || repaired.BaseURL == "" || !strings.HasPrefix(repaired.Key, "sk-hangar-") {
		t.Fatalf("re-pair reply = %+v", repaired)
	}
	if repaired.Key == oldKey {
		t.Fatal("re-pair returned the old raw key")
	}

	// The old key is dead immediately (config hot reload).
	if code := heartbeatStatus(t, base, oldKey); code != http.StatusUnauthorized {
		t.Fatalf("old key heartbeat after re-pair: %d, want 401", code)
	}
	if code, _ := h.postChat(t, oldKey, "", chatBody); code != http.StatusUnauthorized {
		t.Fatalf("old key on /v1 after re-pair: %d, want 401", code)
	}
	// The new key is live, not merely stored.
	if code := heartbeatStatus(t, base, repaired.Key); code != http.StatusOK {
		t.Fatalf("new key heartbeat: %d", code)
	}
	if code, _ := h.postChat(t, repaired.Key, "", chatBody); code != http.StatusOK {
		t.Fatalf("new key on /v1: %d", code)
	}

	// One row, same identity, same key name; the touch landed on it.
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != http.StatusOK || len(envs.Environments) != 1 {
		t.Fatalf("environments after re-pair = %+v", envs.Environments)
	}
	after := envs.Environments[0]
	if after.ID != before.ID || after.Name != "box" || after.KeyName != "env-box" {
		t.Fatalf("environment changed by re-pair: before %+v after %+v", before, after)
	}

	// A token for another environment naming box keeps the collision 409 and
	// leaves the repaired key working.
	tok3, _ := mintEnrollToken(t, base, "other")
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+tok3+`","name":"box"}`, nil); code != http.StatusConflict {
		t.Fatalf("cross-name enroll: %d, want 409", code)
	}
	if code := heartbeatStatus(t, base, repaired.Key); code != http.StatusOK {
		t.Fatalf("repaired key broken by cross-name attempt: %d", code)
	}
}
