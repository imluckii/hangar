package server_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"

	// pure-Go driver: lets tests manipulate enroll-token rows directly
	_ "modernc.org/sqlite"
)

// mintEnrollToken creates a token through the admin API and returns the raw
// token plus its id.
func mintEnrollToken(t *testing.T, base, name string) (string, int64) {
	t.Helper()
	var out struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/enroll-tokens",
		`{"name":"`+name+`"}`, &out)
	if code != http.StatusCreated {
		t.Fatalf("mint token: %d %s", code, body)
	}
	if !strings.HasPrefix(out.Token, "hgt-") || out.Name != name {
		t.Fatalf("minted token = %+v", out)
	}
	return out.Token, out.ID
}

// enroll burns a token for a machine and returns the minted consumer key.
func enroll(t *testing.T, base, token string) string {
	t.Helper()
	var out struct {
		Name    string `json:"name"`
		Key     string `json:"key"`
		BaseURL string `json:"base_url"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+token+`","platform":"Linux","version":"connect-test"}`, &out)
	if code != http.StatusCreated {
		t.Fatalf("enroll: %d %s", code, body)
	}
	if !strings.HasPrefix(out.Key, "sk-hangar-") || out.BaseURL == "" || out.Name == "" {
		t.Fatalf("enroll reply = %+v", out)
	}
	return out.Key
}

func TestConnectScriptServed(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/connect.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q", ct)
	}
	body := readAll(t, resp.Body)
	for _, want := range []string{"HANGAR_URL", "HANGAR_ENROLL_TOKEN", "/api/connect/enroll", "systemctl --user"} {
		if !strings.Contains(body, want) {
			t.Errorf("connect.sh missing %q", want)
		}
	}
}

func TestEnrollFlow(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, id := mintEnrollToken(t, base, "server")

	// The token shows in the active list until used.
	var list struct {
		Tokens []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"tokens"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/enroll-tokens", "", &list); code != 200 || len(list.Tokens) != 1 || list.Tokens[0].ID != id {
		t.Fatalf("token list = %+v", list.Tokens)
	}

	key := enroll(t, base, token)

	// The minted key authenticates on /v1 like any consumer key.
	if code, _ := h.postChat(t, key, "", chatBody); code != 200 {
		t.Fatal("enrolled key rejected on /v1")
	}

	// The environment row exists with usage aggregates joined in.
	var envs struct {
		Environments []struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			KeyName       string `json:"key_name"`
			Mode          string `json:"mode"`
			Platform      string `json:"platform"`
			ClientVersion string `json:"client_version"`
			Requests      int64  `json:"requests"`
			KeyDisabled   bool   `json:"key_disabled"`
		} `json:"environments"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 {
		t.Fatalf("environments: %d %s", code, body)
	}
	if len(envs.Environments) != 1 {
		t.Fatalf("environments = %+v", envs.Environments)
	}
	got := envs.Environments[0]
	if got.Name != "server" || got.KeyName != "env-server" || got.Mode != "direct" || got.Platform != "Linux" || got.ClientVersion != "connect-test" {
		t.Fatalf("environment row = %+v", got)
	}
	h.store.FlushNow()
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || envs.Environments[0].Requests != 1 {
		t.Fatalf("usage join: %+v", envs.Environments)
	}

	// Single use: the burned token cannot enroll a second machine.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+token+`"}`, nil); code != http.StatusUnauthorized {
		t.Fatalf("second enroll: %d, want 401", code)
	}
	// And it left the active list.
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/enroll-tokens", "", &list); code != 200 || len(list.Tokens) != 0 {
		t.Fatalf("token list after use = %+v", list.Tokens)
	}
}

func TestEnrollTokenExpiry(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "old")
	// Age the token out directly in the database (the API mints 30m TTLs).
	db, err := sql.Open("sqlite", h.cfgDir+"/data/usage.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE enroll_tokens SET expires_at = ?", time.Now().Add(-time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+token+`"}`, nil); code != http.StatusUnauthorized {
		t.Fatalf("expired token enroll: %d, want 401", code)
	}
}

func TestEnrollTokenAdminAuthRequired(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, func(c *config.Config) {
		hash, err := auth.HashPassword("correct-horse")
		if err != nil {
			t.Fatal(err)
		}
		c.Admin.PasswordHash = hash
	}, true)
	base := h.srv.URL

	// Locked without a session.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/enroll-tokens", `{"name":"x"}`, nil); code != 401 {
		t.Fatalf("mint without session: %d, want 401", code)
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/enroll-tokens", "", nil); code != 401 {
		t.Fatalf("list without session: %d, want 401", code)
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", nil); code != 401 {
		t.Fatalf("environments without session: %d, want 401", code)
	}

	// With a session the mint works, and DELETE removes an unused token.
	client := adminSession(t, base, "correct-horse")
	var created struct {
		Token string `json:"token"`
		ID    int64  `json:"id"`
	}
	if code, _ := doJSON(t, client, "POST", base+"/api/admin/enroll-tokens", `{"name":"desk"}`, &created); code != 201 {
		t.Fatal("mint with session failed")
	}
	if code, _ := doJSON(t, client, "DELETE", base+"/api/admin/enroll-tokens/1", "", nil); code != 200 {
		t.Fatalf("delete token: %d", code)
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+created.Token+`"}`, nil); code != 401 {
		t.Fatalf("deleted token enroll: %d, want 401", code)
	}
	// Bad name rejected.
	if code, _ := doJSON(t, client, "POST", base+"/api/admin/enroll-tokens", `{"name":"  "}`, nil); code != 400 {
		t.Fatalf("empty name: %d, want 400", code)
	}
}

func TestHeartbeat(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "nas")
	key := enroll(t, base, token)

	// Heartbeat without any key and with a wrong key: 401 (keys exist now).
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/heartbeat",
		`{"version":"x"}`, nil); code != 401 {
		t.Fatalf("heartbeat without key: %d", code)
	}
	req, _ := http.NewRequest("POST", base+"/api/connect/heartbeat", strings.NewReader(`{"version":"0.166.0","platform":"Linux-x64"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("good-key heartbeat: %d", resp.StatusCode)
	}
	var envs struct {
		Environments []struct {
			Name          string `json:"name"`
			ClientVersion string `json:"client_version"`
			Platform      string `json:"platform"`
			LastSeenAt    string `json:"last_seen_at"`
		} `json:"environments"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 1 {
		t.Fatalf("environments = %+v", envs)
	}
	row := envs.Environments[0]
	if row.ClientVersion != "0.166.0" || row.Platform != "Linux-x64" {
		t.Fatalf("heartbeat did not update row: %+v", row)
	}
	seen, err := time.Parse(time.RFC3339, row.LastSeenAt)
	if err != nil || time.Since(seen) > time.Minute {
		t.Fatalf("last_seen_at = %q (%v)", row.LastSeenAt, err)
	}
}

func TestDeleteEnvironmentRevokesKey(t *testing.T) {
	// A standing key keeps the instance in keyed mode after the environment
	// key is revoked (otherwise /v1 would fall open by design).
	h := newHarnessN(t, []string{"main"}, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "standing", KeyHash: auth.HashKey("hk-standing")}}
	}, true)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "ghost")
	key := enroll(t, base, token)
	if code, _ := h.postChat(t, key, "", chatBody); code != 200 {
		t.Fatal("enrolled key rejected before revoke")
	}

	var envs struct {
		Environments []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"environments"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 1 {
		t.Fatal("environment missing before delete")
	}
	id := envs.Environments[0].ID

	var del struct {
		Deleted    string `json:"deleted"`
		KeyRevoked bool   `json:"key_revoked"`
	}
	if code, body := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/environments/"+itoa(id), "", &del); code != 200 || !del.KeyRevoked {
		t.Fatalf("delete: %d %s", code, body)
	}

	// The key is gone live: /v1 refuses it without a restart.
	if code, _ := h.postChat(t, key, "", chatBody); code != 401 {
		t.Fatalf("revoked key still accepted: %d, want 401", code)
	}
	// Row gone, key gone from config on disk.
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 0 {
		t.Fatalf("environments after delete = %+v", envs.Environments)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range disk.APIKeys {
		if k.Name == "env-ghost" {
			t.Fatal("revoked key still in config.yaml")
		}
	}
	// Double delete: 404.
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/environments/"+itoa(id), "", nil); code != 404 {
		t.Fatalf("double delete: %d, want 404", code)
	}
}

func TestEnrollNameConflict(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, nil, true)
	base := h.srv.URL

	t1, _ := mintEnrollToken(t, base, "dupe")
	enroll(t, base, t1)

	// Same name again (token carries the name) re-pairs the environment
	// rather than colliding; TestEnrollRePairRotatesKey pins the rotation.
	t2, _ := mintEnrollToken(t, base, "dupe")
	var repaired struct {
		Repaired bool `json:"repaired"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+t2+`"}`, &repaired)
	if code != http.StatusCreated || !repaired.Repaired {
		t.Fatalf("same-name enroll: %d %s, want 201 repaired", code, body)
	}

	// A body name that differs from the token name is still a conflict.
	t3, _ := mintEnrollToken(t, base, "other")
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll",
		`{"token":"`+t3+`","name":"dupe"}`, nil); code != http.StatusConflict {
		t.Fatalf("cross-name enroll: %d, want 409", code)
	}
}

// itoa avoids strconv in test bodies.
func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
