package server_test

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
)

// ---- refused requests never rewrite the config ----

// Every handler that looks an id up does it inside the config edit and
// aborts the edit when nothing matches. A request for an unknown account or
// key therefore answers 404 and leaves config.yaml, its backup and the
// subscribers exactly as they were; a request that repeats the stored values
// is not an edit either.
func TestRefusedAdminRequestsNeverRewriteConfig(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, false)
	base := h.srv.URL
	// A standing key gives the key paths a list to miss, and this edit
	// leaves a backup that must survive the refused requests.
	if _, err := h.cfgMgr.Edit(func(c *config.Config) {
		c.APIKeys = []config.APIKey{{Name: "standing", KeyHash: auth.HashKey("raw-standing")}}
	}); err != nil {
		t.Fatal(err)
	}
	var notified atomic.Int32
	unsub := h.cfgMgr.Subscribe(func(*config.Config) { notified.Add(1) })
	defer unsub()

	configBefore := snapshotFile(t, h.cfgMgr.Path())
	bakBefore := snapshotFile(t, h.cfgMgr.Path()+".bak")

	refused := []struct{ method, path, body string }{
		{"POST", "/api/admin/accounts/ghost/pause", ""},
		{"POST", "/api/admin/accounts/ghost/resume", ""},
		{"PATCH", "/api/admin/accounts/ghost", `{"label":"Ghost"}`},
		{"DELETE", "/api/admin/accounts/ghost", ""},
		{"PATCH", "/api/admin/keys/ghost", `{"disabled":true}`},
		{"DELETE", "/api/admin/keys/ghost", ""},
	}
	for _, call := range refused {
		code, out := doJSON(t, http.DefaultClient, call.method, base+call.path, call.body, nil)
		if code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s, want 404", call.method, call.path, code, out)
		}
	}
	assertSameFile(t, h.cfgMgr.Path(), configBefore, "a refused request")
	assertSameFile(t, h.cfgMgr.Path()+".bak", bakBefore, "a refused request")
	if n := notified.Load(); n != 0 {
		t.Errorf("refused requests notified %d subscribers", n)
	}

	// The stored values sent again are accepted (200) and are not an edit.
	same := []struct{ method, path, body string }{
		{"PATCH", "/api/admin/keys/standing", `{"rpm":0}`},
		{"PATCH", "/api/admin/accounts/a", `{"label":"acct-a"}`},
	}
	for _, call := range same {
		if code, out := doJSON(t, http.DefaultClient, call.method, base+call.path, call.body, nil); code != 200 {
			t.Errorf("%s %s with the stored values: %d %s, want 200", call.method, call.path, code, out)
		}
	}
	assertSameFile(t, h.cfgMgr.Path(), configBefore, "a same-values request")
	if n := notified.Load(); n != 0 {
		t.Errorf("same-values requests notified %d subscribers", n)
	}

	// A real edit still lands, writes once and notifies once.
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", base+"/api/admin/keys/standing", `{"disabled":true}`, nil); code != 200 {
		t.Fatal("a real edit failed")
	}
	if n := notified.Load(); n != 1 {
		t.Errorf("a real edit notified %d subscribers, want 1", n)
	}

	// Pausing an already-paused account changes nothing: 200, and no write.
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/a/pause", "", nil); code != 200 {
		t.Fatal("pause failed")
	}
	paused := snapshotFile(t, h.cfgMgr.Path())
	if code, _ := doJSON(t, http.DefaultClient, "POST", base+"/api/admin/accounts/a/pause", "", nil); code != 200 {
		t.Fatal("second pause failed")
	}
	assertSameFile(t, h.cfgMgr.Path(), paused, "a repeated pause")
}

// Tests for the config write-back contract every admin mutation shares: a
// request that matches nothing, or repeats the stored values, is refused or
// accepted without touching config.yaml, its backup or the subscribers.
