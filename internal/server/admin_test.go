package server_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
)

// doJSON issues a request and decodes the JSON reply into out.
func doJSON(t *testing.T, client *http.Client, method, url, body string, out any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode, string(raw)
}

// adminSession logs in and returns a cookie-carrying client.
func adminSession(t *testing.T, base, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	code, _ := doJSON(t, client, "POST", base+"/api/admin/login",
		`{"password":"`+password+`"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("login code = %d", code)
	}
	return client
}

func TestAdminLoginFlow(t *testing.T) {
	h := newHarnessN(t, []string{"main"}, func(c *config.Config) {
		hash, err := auth.HashPassword("correct-horse")
		if err != nil {
			t.Fatal(err)
		}
		c.Admin.PasswordHash = hash
	}, false)
	base := h.srv.URL

	// Locked without a session.
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/summary", "", nil); code != 401 {
		t.Fatalf("summary without session: %d, want 401", code)
	}
	// Wrong password refused.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/login", `{"password":"wrong"}`, nil); code != 401 {
		t.Fatalf("wrong password: %d, want 401", code)
	}
	// Right password mints a session usable on the group.
	client := adminSession(t, base, "correct-horse")
	if code, _ := doJSON(t, client, "GET", base+"/api/admin/summary", "", nil); code != 200 {
		t.Fatalf("summary with session: %d", code)
	}
	// Logout revokes it.
	if code, _ := doJSON(t, client, "POST", base+"/api/admin/logout", "", nil); code != 200 {
		t.Fatal("logout failed")
	}
	if code, _ := doJSON(t, client, "GET", base+"/api/admin/summary", "", nil); code != 401 {
		t.Fatalf("summary after logout: %d, want 401", code)
	}
}

func TestAdminSummaryShape(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "k", KeyHash: auth.HashKey("raw-k")}}
	}, true)
	if code, body := h.postChat(t, "raw-k", "", chatBody); code != 200 {
		t.Fatal("request failed", body)
	}
	h.store.FlushNow()

	var out struct {
		Pool struct {
			Strategy         string `json:"strategy"`
			TotalAccounts    int    `json:"total_accounts"`
			ActiveAccounts   int    `json:"active_accounts"`
			ActiveAffinities int    `json:"active_affinities"`
		} `json:"pool"`
		RequestsPerMinute int64 `json:"requests_per_minute"`
		Keys              struct {
			Total   int `json:"total"`
			Enabled int `json:"enabled"`
		} `json:"keys"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/summary", "", &out); code != 200 {
		t.Fatal("summary request failed")
	}
	if out.Pool.Strategy != "fill-first" || out.Pool.TotalAccounts != 2 || out.Pool.ActiveAccounts != 2 {
		t.Errorf("pool summary = %+v", out.Pool)
	}
	if out.RequestsPerMinute != 1 {
		t.Errorf("requests_per_minute = %d, want 1", out.RequestsPerMinute)
	}
	if out.Keys.Total != 1 || out.Keys.Enabled != 1 {
		t.Errorf("keys summary = %+v", out.Keys)
	}
}

func TestAdminAccountsPauseResume(t *testing.T) {
	h := twoAccounts(t, nil)
	base := h.srv.URL

	// Warm up: binds the (derived) session to the primary.
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("warm-up failed")
	}

	// Pause the primary: the backup takes over and the config file reflects it.
	var paused struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/a/pause", "", &paused); code != 200 {
		t.Fatalf("pause code = %d", code)
	}
	if paused.State != "paused" {
		t.Errorf("paused state = %q", paused.State)
	}
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request after pause failed")
	}
	if h.fake.attemptsFor("tok-a") != 1 || h.fake.attemptsFor("tok-b") != 1 {
		t.Fatalf("paused account still served: a=%d b=%d", h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b"))
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Accounts[0].IsEnabled() {
		t.Error("pause did not persist to config.yaml")
	}

	// Resume: the surviving session binding brings traffic back to a.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/a/resume", "", &paused); code != 200 {
		t.Fatalf("resume code = %d", code)
	}
	if paused.State != "active" {
		t.Errorf("resumed state = %q", paused.State)
	}
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request after resume failed")
	}
	if h.fake.attemptsFor("tok-a") != 2 {
		t.Errorf("resumed primary did not serve: a=%d", h.fake.attemptsFor("tok-a"))
	}

	// Unknown account: 404.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/ghost/pause", "", nil); code != 404 {
		t.Errorf("pause unknown: %d, want 404", code)
	}
}

func TestAdminAccountsRename(t *testing.T) {
	h := twoAccounts(t, nil)
	base := h.srv.URL

	var renamed struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/accounts/a", `{"label":"  Primary  "}`, &renamed); code != 200 {
		t.Fatalf("rename code = %d", code)
	}
	if renamed.ID != "a" || renamed.Label != "Primary" {
		t.Errorf("rename reply = %+v, want a/Primary (trimmed)", renamed)
	}

	// The list shows the new name at once (new snapshot, no restart) and the
	// other account keeps its own. The name is also the fill-first order
	// key, so "Primary" now sorts after "acct-b": the list is led by b.
	var list struct {
		Accounts []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"accounts"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/accounts", "", &list); code != 200 {
		t.Fatalf("list code = %d", code)
	}
	labels := map[string]string{}
	for _, a := range list.Accounts {
		labels[a.ID] = a.Label
	}
	if len(list.Accounts) != 2 || labels["a"] != "Primary" || labels["b"] != "acct-b" {
		t.Errorf("accounts after rename = %+v", list.Accounts)
	}
	if list.Accounts[0].ID != "b" {
		t.Errorf("fill-first order after rename = %s first, want b (Primary sorts after acct-b)", list.Accounts[0].ID)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Accounts[0].ID != "a" || disk.Accounts[0].Label != "Primary" {
		t.Errorf("rename did not persist to config.yaml: %+v", disk.Accounts[0])
	}
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request after rename failed")
	}

	// Bad names, missing names and junk refuse with 400; an unknown id with
	// 404. None of them touches the file.
	long := strings.Repeat("n", 65)
	for _, body := range []string{`{"label":"   "}`, `{"label":""}`, `{"label":"` + long + `"}`, `{"label":"two\nlines"}`, `{}`, `{"provider":"codex"}`, `not json`} {
		if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/accounts/a", body, nil); code != 400 {
			t.Errorf("rename %q: code = %d, want 400", body, code)
		}
	}
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/accounts/ghost", `{"label":"Ghost"}`, nil); code != 404 {
		t.Errorf("rename unknown: %d, want 404", code)
	}
	disk, err = config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Accounts[0].Label != "Primary" || len(disk.Accounts) != 2 {
		t.Errorf("a refused rename changed config.yaml: %+v", disk.Accounts)
	}
}

// routingWithRev adds the revision a routing PUT must carry to a document.
func routingWithRev(t *testing.T, body, rev string) string {
	t.Helper()
	if !strings.HasPrefix(body, "{") {
		t.Fatalf("routing body %q is not a JSON object", body)
	}
	return `{"rev":` + mustJSON(t, rev) + `,` + body[1:]
}

// currentRoutingRev is the revision GET /api/admin/routing hands out now.
func currentRoutingRev(t *testing.T, base string) string {
	t.Helper()
	var got struct {
		Rev string `json:"rev"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/routing", "", &got); code != 200 || got.Rev == "" {
		t.Fatalf("routing GET: %d %s, want a rev", code, body)
	}
	return got.Rev
}

func TestAdminRoutingRoundTrip(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	var got struct {
		Rev         string `json:"rev"`
		Strategy    string `json:"strategy"`
		AffinityTTL string `json:"affinity_ttl"`
		Failover    struct {
			Cooldown string `json:"cooldown"`
		} `json:"failover"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/routing", "", &got); code != 200 {
		t.Fatal("routing GET failed")
	}
	if got.Strategy != "fill-first" || got.AffinityTTL != "24h0m0s" || got.Failover.Cooldown != "5m0s" {
		t.Errorf("default routing = %+v", got)
	}
	if got.Rev == "" {
		t.Fatal("routing GET carries no rev")
	}

	put := `{"strategy":"round-robin","session_affinity":true,"affinity_ttl":"2h0m0s","failover":{"max_attempts":4,"cooldown":"90s","transient_statuses":[408,503]}}`
	var applied struct {
		Rev      string `json:"rev"`
		Strategy string `json:"strategy"`
	}
	// Without the rev there is no telling a fresh document from a stale one.
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", put, nil); code != 400 || !strings.Contains(out, "rev") {
		t.Fatalf("routing PUT without rev: %d %s, want 400 naming rev", code, out)
	}
	if code, _ := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", routingWithRev(t, put, got.Rev), &applied); code != 200 {
		t.Fatal("routing PUT failed")
	}
	if applied.Strategy != "round-robin" {
		t.Errorf("applied = %+v", applied)
	}
	if applied.Rev == "" || applied.Rev == got.Rev {
		t.Errorf("PUT reply rev = %q, want a new one after the save (was %q)", applied.Rev, got.Rev)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Routing.Strategy != config.StrategyRoundRobin || disk.Routing.AffinityTTL.D() != 2*time.Hour {
		t.Errorf("routing PUT did not persist: %+v", disk.Routing)
	}
	if disk.Routing.Failover.Cooldown.D() != 90*time.Second {
		t.Errorf("cooldown not persisted: %v", disk.Routing.Failover.Cooldown.D())
	}

	// Invalid strategy rejected; config unchanged.
	bad := `{"strategy":"nonsense","session_affinity":true,"affinity_ttl":"1h0m0s","failover":{"cooldown":"1m0s"}}`
	if code, _ := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", routingWithRev(t, bad, applied.Rev), nil); code != 400 {
		t.Errorf("invalid routing accepted: %d", code)
	}
	disk2, _ := config.Load(h.cfgMgr.Path())
	if disk2.Routing.Strategy != config.StrategyRoundRobin {
		t.Error("invalid PUT mutated config")
	}
}

// The routing PUT is guarded like the settings PUT: the GET hands out the
// config revision, a PUT that carries a stale one is refused (409) with the
// newer values intact, and every omitted field keeps its stored value, so a
// one-field edit from an old tab never carries stale siblings.
func TestAdminRoutingPutGuardsStaleDocuments(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, false)
	base := h.srv.URL

	var doc struct {
		Rev          string   `json:"rev"`
		Strategy     string   `json:"strategy"`
		AffinityTTL  string   `json:"affinity_ttl"`
		AccountOrder []string `json:"account_order"`
		Failover     struct {
			MaxAttempts int `json:"max_attempts"`
		} `json:"failover"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/routing", "", &doc); code != 200 {
		t.Fatal("routing GET failed")
	}
	staleRev := doc.Rev

	// The fill order changes from another device while this tab holds its
	// copy of the document.
	if _, err := h.cfgMgr.Edit(func(c *config.Config) {
		c.Routing.AccountOrder = []string{"b", "a"}
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}

	// The stale copy saves a strategy switch: refused, the newer order is
	// intact, and nothing was written.
	code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing",
		routingWithRev(t, `{"strategy":"round-robin"}`, staleRev), nil)
	if code != 409 || !strings.Contains(out, "conflict_error") || !strings.Contains(out, "routing changed since it was loaded") {
		t.Fatalf("stale routing PUT: %d %s, want 409 conflict_error", code, out)
	}
	disk, _ := config.Load(h.cfgMgr.Path())
	if strings.Join(disk.Routing.AccountOrder, ",") != "b,a" || disk.Routing.Strategy != config.StrategyFillFirst {
		t.Errorf("stale PUT changed routing: order %v strategy %q", disk.Routing.AccountOrder, disk.Routing.Strategy)
	}
	if after, _ := os.ReadFile(h.cfgMgr.Path()); string(after) != string(before) {
		t.Error("a refused stale routing PUT rewrote config.yaml")
	}
	if stat2, err := os.Stat(h.cfgMgr.Path()); err != nil || !os.SameFile(stat, stat2) || stat.ModTime() != stat2.ModTime() {
		t.Error("a refused stale routing PUT touched config.yaml")
	}

	// A fresh rev lands, and an omitted account_order keeps the stored one.
	fresh := currentRoutingRev(t, base)
	if fresh == staleRev {
		t.Fatal("the rev did not move after the order changed")
	}
	var applied struct {
		Rev          string   `json:"rev"`
		Strategy     string   `json:"strategy"`
		AccountOrder []string `json:"account_order"`
	}
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing",
		routingWithRev(t, `{"strategy":"round-robin"}`, fresh), &applied); code != 200 {
		t.Fatalf("fresh routing PUT: %d %s", code, out)
	}
	if applied.Strategy != "round-robin" || strings.Join(applied.AccountOrder, ",") != "b,a" {
		t.Errorf("applied = %+v, want the strategy saved and the stored order kept", applied)
	}
	if applied.Rev == "" || applied.Rev == fresh {
		t.Errorf("PUT reply rev = %q, want a new one (was %q)", applied.Rev, fresh)
	}
	disk, _ = config.Load(h.cfgMgr.Path())
	if strings.Join(disk.Routing.AccountOrder, ",") != "b,a" || disk.Routing.Strategy != config.StrategyRoundRobin {
		t.Errorf("fresh PUT persisted order %v strategy %q", disk.Routing.AccountOrder, disk.Routing.Strategy)
	}

	// One field at a time: a cooldown edit keeps the strategy, the order and
	// the rest of the failover block.
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing",
		routingWithRev(t, `{"failover":{"cooldown":"90s"}}`, applied.Rev), nil); code != 200 {
		t.Fatalf("cooldown-only PUT: %d %s", code, out)
	}
	disk, _ = config.Load(h.cfgMgr.Path())
	cool := disk.Routing
	if cool.Failover.Cooldown.D() != 90*time.Second || cool.Strategy != config.StrategyRoundRobin ||
		strings.Join(cool.AccountOrder, ",") != "b,a" || cool.Failover.MaxAttempts != doc.Failover.MaxAttempts ||
		cool.AffinityTTL.D() != 24*time.Hour || !cool.SessionAffinity {
		t.Errorf("a one-field edit disturbed its siblings: %+v", cool)
	}

	// An explicit empty list clears the order; null keeps it.
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing",
		routingWithRev(t, `{"account_order":null}`, currentRoutingRev(t, base)), nil); code != 200 {
		t.Fatalf("null order PUT: %d %s", code, out)
	}
	if disk, _ = config.Load(h.cfgMgr.Path()); strings.Join(disk.Routing.AccountOrder, ",") != "b,a" {
		t.Errorf("a null account_order dropped the stored order: %v", disk.Routing.AccountOrder)
	}
	if code, out := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing",
		routingWithRev(t, `{"account_order":[]}`, currentRoutingRev(t, base)), nil); code != 200 {
		t.Fatalf("empty order PUT: %d %s", code, out)
	}
	if disk, _ = config.Load(h.cfgMgr.Path()); len(disk.Routing.AccountOrder) != 0 {
		t.Errorf("an empty account_order did not clear the order: %v", disk.Routing.AccountOrder)
	}
}

func TestAdminRoutingEarliestLimitReset(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	var got struct {
		EarliestLimitReset bool `json:"earliest_limit_reset"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/routing", "", &got); code != 200 || !got.EarliestLimitReset {
		t.Fatalf("default earliest_limit_reset = %+v (code %d), want on", got, code)
	}

	off := routingWithRev(t, `{"earliest_limit_reset":false}`, currentRoutingRev(t, base))
	if code, _ := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", off, &got); code != 200 || got.EarliestLimitReset {
		t.Fatalf("PUT off = %d %+v", code, got)
	}
	disk, err := config.Load(h.cfgMgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if disk.Routing.ReportsEarliestReset() {
		t.Fatal("earliest_limit_reset: false did not persist")
	}

	// A client that leaves the toggle out keeps what is stored.
	without := routingWithRev(t, `{"strategy":"fill-first"}`, currentRoutingRev(t, base))
	if code, _ := doJSON(t, http.DefaultClient, "PUT", base+"/api/admin/routing", without, &got); code != 200 {
		t.Fatalf("PUT without the toggle = %d", code)
	}
	if disk, _ = config.Load(h.cfgMgr.Path()); disk.Routing.ReportsEarliestReset() {
		t.Fatal("a PUT that omitted the toggle switched it back on")
	}
}

func TestAdminKeysLifecycle(t *testing.T) {
	h := newHarness(t, nil)
	base := h.srv.URL

	// Create: raw key shown exactly once.
	var created struct {
		Key struct {
			Name     string `json:"name"`
			KeyHash  string `json:"key_hash"`
			Disabled bool   `json:"disabled"`
			Created  string `json:"created"`
		} `json:"key"`
		Raw string `json:"raw"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"fleet","rpm":100}`, &created)
	if code != 201 {
		t.Fatalf("create code = %d body=%s", code, body)
	}
	if !strings.HasPrefix(created.Raw, "sk-hangar-") || len(created.Raw) != len("sk-hangar-")+48 {
		t.Errorf("raw key = %q", created.Raw)
	}
	if created.Key.KeyHash != auth.HashKey(created.Raw) || created.Key.Created == "" {
		t.Errorf("key dto = %+v", created.Key)
	}

	// The minted key authenticates on /v1.
	if code, _ := h.postChat(t, created.Raw, "", chatBody); code != 200 {
		t.Fatal("minted key rejected on /v1")
	}

	// List never exposes the plaintext.
	var list struct {
		Keys []struct {
			Name    string `json:"name"`
			KeyHash string `json:"key_hash"`
		} `json:"keys"`
	}
	if code, raw := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/keys", "", &list); code != 200 || strings.Contains(raw, created.Raw) {
		t.Fatalf("list leaked plaintext: %s", raw)
	}
	if len(list.Keys) != 1 || list.Keys[0].Name != "fleet" {
		t.Fatalf("list = %+v", list.Keys)
	}

	// Duplicate name rejected.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/keys", `{"name":"fleet"}`, nil); code != 400 {
		t.Errorf("duplicate key name accepted: %d", code)
	}

	// Disable: /v1 rejects the key.
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/fleet", `{"disabled":true}`, nil); code != 200 {
		t.Fatal("patch failed")
	}
	if code, _ := h.postChat(t, created.Raw, "", chatBody); code != 401 {
		t.Fatalf("disabled key accepted: %d", code)
	}

	// Re-enable (rpm stays 100): the key works again.
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/fleet", `{"disabled":false}`, nil); code != 200 {
		t.Fatal("re-enable failed")
	}
	if code, _ := h.postChat(t, created.Raw, "", chatBody); code != 200 {
		t.Fatal("re-enabled key refused")
	}

	// Tighten to rpm=1: the use above is still inside the minute window,
	// so the very next request trips the limit.
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/fleet", `{"rpm":1}`, nil); code != 200 {
		t.Fatal("rpm patch failed")
	}
	if code, _ := h.postChat(t, created.Raw, "", chatBody); code != 429 {
		t.Fatalf("rpm=1 not enforced: %d", code)
	}

	// Delete.
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/keys/fleet", "", nil); code != 200 {
		t.Fatal("delete failed")
	}
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/keys/fleet", "", nil); code != 404 {
		t.Errorf("double delete: %d, want 404", code)
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/keys", "", &list); code != 200 || len(list.Keys) != 0 {
		t.Errorf("keys after delete = %+v", list.Keys)
	}
}

func TestAdminUsageEndpoint(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)
	if code, _ := h.postChat(t, "", "s1", chatBody); code != 200 {
		t.Fatal("request 1 failed")
	}
	if code, _ := h.postChat(t, "", "s2", chatBody); code != 200 {
		t.Fatal("request 2 failed")
	}
	h.store.FlushNow()

	var out struct {
		Window string `json:"window"`
		Bucket string `json:"bucket"`
		Rows   []struct {
			Group    string `json:"group"`
			Requests int64  `json:"requests"`
		} `json:"rows"`
	}
	url := h.srv.URL + "/api/admin/usage?window=1h&group_by=account&bucket=minute"
	if code, body := doJSON(t, http.DefaultClient, "GET", url, "", &out); code != 200 {
		t.Fatalf("usage: %d %s", code, body)
	}
	if out.Window != "1h0m0s" || out.Bucket != "minute" || len(out.Rows) != 1 || out.Rows[0].Group != "a" || out.Rows[0].Requests != 2 {
		t.Errorf("usage rows = %+v", out)
	}

	// Auto bucket for a small window is minute; bad group_by is a 400.
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?window=30m", "", &out); code != 200 || out.Bucket != "minute" {
		t.Errorf("auto bucket: %d %s", code, out.Bucket)
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?group_by=ip", "", nil); code != 400 {
		t.Errorf("bad group_by: %d", code)
	}
}

func TestAdminUsageFromToAndLatency(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	if code, _ := h.postChat(t, "", "s1", chatBody); code != 200 {
		t.Fatal("request failed")
	}
	h.store.FlushNow()

	now := time.Now().Add(2 * time.Hour)
	from := now.Add(-24 * time.Hour)
	var out struct {
		From      string `json:"from"`
		To        string `json:"to"`
		DataStart int64  `json:"data_start"`
		Rows      []struct {
			Group        string `json:"group"`
			Requests     int64  `json:"requests"`
			LatencyMsSum int64  `json:"latency_ms_sum"`
			TtftMsSum    int64  `json:"ttft_ms_sum"`
		} `json:"rows"`
	}
	url := h.srv.URL + fmt.Sprintf("/api/admin/usage?from=%d&to=%d&bucket=day&group_by=provider",
		from.Unix(), now.Unix())
	if code, body := doJSON(t, http.DefaultClient, "GET", url, "", &out); code != 200 {
		t.Fatalf("usage from/to: %d %s", code, body)
	}
	if len(out.Rows) != 1 || out.Rows[0].Requests != 1 {
		t.Errorf("from/to rows = %+v", out)
	}
	if out.From == "" || out.To == "" {
		t.Errorf("from/to echo missing: %+v", out)
	}
	// data_start is the oldest retained request in unix ms: the panel needs
	// it to clamp compare windows to real coverage.
	if out.DataStart <= 0 || time.UnixMilli(out.DataStart).After(time.Now().Add(time.Minute)) {
		t.Errorf("data_start = %d, want a past unix-ms timestamp", out.DataStart)
	}

	// to before from is a 400; bad from is a 400.
	bad := h.srv.URL + fmt.Sprintf("/api/admin/usage?from=%d&to=%d", now.Unix(), from.Unix())
	if code, _ := doJSON(t, http.DefaultClient, "GET", bad, "", nil); code != 400 {
		t.Errorf("to<from: %d", code)
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?from=nope", "", nil); code != 400 {
		t.Errorf("bad from: %d", code)
	}
	// Implausible epochs: pre-2007 seconds and a millisecond stamp read as
	// seconds both fail loudly instead of echoing a nonsense window.
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?from=0", "", nil); code != 400 {
		t.Errorf("from=0: %d %s", code, body)
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/usage?from=1700000000000", "", nil); code != 400 {
		t.Errorf("ms from: %d %s", code, body)
	}
}

func TestAdminEventsRecent(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request failed")
	}
	h.store.FlushNow()

	var out struct {
		Events []struct {
			AccountID string `json:"account_id"`
			Model     string `json:"model"`
			Status    int    `json:"status"`
		} `json:"events"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/events/recent?limit=10", "", &out); code != 200 {
		t.Fatal("events request failed")
	}
	if len(out.Events) != 1 || out.Events[0].AccountID != "a" || out.Events[0].Model != "gpt-5.5" || out.Events[0].Status != 200 {
		t.Errorf("events = %+v", out.Events)
	}
}

func TestAdminEventsStream(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, nil, true)

	// Open the live feed, then fire one request through the proxy.
	resp, err := http.Get(h.srv.URL + "/api/admin/events/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}

	reader := bufio.NewReader(resp.Body)
	hello, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(hello, ":") {
		t.Fatalf("stream preamble = %q err=%v", hello, err)
	}
	if _, err := reader.ReadString('\n'); err != nil { // blank line after preamble
		t.Fatal(err)
	}

	type sseFrame struct {
		ID    string
		Event string
		Data  string
	}
	frames := make(chan sseFrame, 1)
	go func() {
		var frame sseFrame
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(line, "id: "):
				frame.ID = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
			case strings.HasPrefix(line, "event: "):
				frame.Event = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			case strings.HasPrefix(line, "data: "):
				frame.Data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			case line == "" && frame.Data != "":
				frames <- frame
				return
			}
		}
	}()

	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("request failed")
	}
	var first sseFrame
	select {
	case first = <-frames:
	case <-time.After(5 * time.Second):
		t.Fatal("live feed never delivered the event")
	}
	if first.ID == "" {
		t.Fatal("stream event has no id: (Last-Event-ID replay needs it)")
	}
	if first.Event != "request" {
		t.Errorf("event name = %q, want request", first.Event)
	}
	var ev struct {
		AccountID   string `json:"account_id"`
		Model       string `json:"model"`
		CompletedAt string `json:"completed_at"`
	}
	if err := json.Unmarshal([]byte(first.Data), &ev); err != nil {
		t.Fatalf("payload not JSON: %q", first.Data)
	}
	if ev.AccountID != "a" || ev.Model != "gpt-5.5" {
		t.Errorf("stream event = %+v", ev)
	}
	if _, err := time.Parse(time.RFC3339Nano, ev.CompletedAt); err != nil {
		t.Errorf("completed_at = %q: %v", ev.CompletedAt, err)
	}

	// A second request gives the replay test a fresh sequence id, then a
	// reconnect with Last-Event-ID=first.ID must replay it from the hub ring
	// without touching the database.
	if code, _ := h.postChat(t, "", "", chatBody); code != 200 {
		t.Fatal("second request failed")
	}
	replayReq, _ := http.NewRequest("GET", h.srv.URL+"/api/admin/events/stream", nil)
	replayReq.Header.Set("Last-Event-ID", first.ID)
	replay, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Body.Close()
	replayReader := bufio.NewReader(replay.Body)
	var replayed sseFrame
	for {
		line, err := replayReader.ReadString('\n')
		if err != nil {
			t.Fatalf("replay stream ended: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "id: "):
			replayed.ID = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		case strings.HasPrefix(line, "data: "):
			replayed.Data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		case line == "" && replayed.Data != "":
			if replayed.ID == first.ID || replayed.ID == "" {
				t.Fatalf("replayed id = %q, want the event after %q", replayed.ID, first.ID)
			}
			if !strings.Contains(replayed.Data, `"account_id"`) {
				t.Fatalf("replayed payload = %q", replayed.Data)
			}
			return
		}
	}
}

func TestRoutingSavePersistsControls(t *testing.T) {
	h := newHarness(t, nil)
	body := `{"strategy":"fill-first","session_affinity":true,"affinity_ttl":"30s","failover":{"max_attempts":2,"cooldown":"90s","transient_statuses":[]}}`
	if code, out := doJSON(t, http.DefaultClient, "PUT", h.srv.URL+"/api/admin/routing", routingWithRev(t, body, currentRoutingRev(t, h.srv.URL)), nil); code != 200 {
		t.Fatalf("save: %d %s", code, out)
	}
	saved := h.cfgMgr.Current().Routing
	if saved.Strategy != "fill-first" || !saved.SessionAffinity || len(saved.Failover.TransientStatuses) != 0 {
		t.Fatalf("unrelated state lost: %+v", saved)
	}
}

// TestAdminJSONNoStore: admin JSON is live per-session state; no proxy or
// browser may cache it.
func TestAdminJSONNoStore(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/api/admin/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
}

// TestAdminSessionCookieSecureBehindProxy: the session cookie is Secure
// whenever the client leg is HTTPS, whether terminated here or by the
// reverse proxy (X-Forwarded-Proto), and stays usable on plain-HTTP first
// runs.
func TestAdminSessionCookieSecureBehindProxy(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Admin.PasswordHash = mustHash(t, "correct-horse")
	})
	for _, tc := range []struct {
		proto string
		want  bool
	}{
		{"https", true},
		{"http", false},
		{"", false},
	} {
		req, _ := http.NewRequest("POST", h.srv.URL+"/api/admin/login", strings.NewReader(`{"password":"correct-horse"}`))
		req.Header.Set("Content-Type", "application/json")
		if tc.proto != "" {
			req.Header.Set("X-Forwarded-Proto", tc.proto)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var session *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == auth.AdminSessionCookie {
				session = c
			}
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || session == nil {
			t.Fatalf("proto %q login = %d cookie=%v", tc.proto, resp.StatusCode, session)
		}
		if session.Secure != tc.want {
			t.Errorf("proto %q cookie Secure = %v, want %v", tc.proto, session.Secure, tc.want)
		}
	}
}
