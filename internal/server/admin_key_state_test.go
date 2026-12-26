package server_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

// ---- a key's last use is the key store's state ----

type keyStateStack struct {
	srv *httptest.Server
	mgr *config.Manager
	ks  *auth.KeyStore
}

// startKeyStateStack boots the smallest stack that mints nothing and
// measures use: a config with two keys, the usage store (for the heartbeat
// face) and a key store persisting to data/key-state.json. Booting it again
// over the same directory is a restart.
func startKeyStateStack(t *testing.T, dir string) *keyStateStack {
	t.Helper()
	dataDir := filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, "config.yaml")
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		cfg := config.Default()
		cfg.Server.Bind = "127.0.0.1:0"
		cfg.DataDir = dataDir
		cfg.APIKeys = []config.APIKey{
			{Name: "fleet", KeyHash: auth.HashKey("raw-fleet")},
			{Name: "idle", KeyHash: auth.HashKey("raw-idle")},
		}
		if err := config.Save(cfgPath, cfg); err != nil {
			t.Fatal(err)
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	store, err := usage.Open(filepath.Join(dataDir, "usage.db"), usage.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ks := auth.NewKeyStoreWithState(mgr, logger, filepath.Join(dataDir, auth.KeyStateFile))
	s := server.New(server.Options{
		Config:   mgr,
		Pool:     pool.New(mgr, nil, logger),
		Keys:     ks,
		EnvStore: store,
		Logger:   logger,
	})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &keyStateStack{srv: hs, mgr: mgr, ks: ks}
}

// listKeyStamps reads GET /api/admin/keys as name -> last_used (nil = never).
func listKeyStamps(t *testing.T, base string) map[string]*string {
	t.Helper()
	var out struct {
		Keys []struct {
			Name     string  `json:"name"`
			LastUsed *string `json:"last_used"`
		} `json:"keys"`
	}
	if code, body := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/keys", "", &out); code != 200 {
		t.Fatalf("keys list: %d %s", code, body)
	}
	stamps := make(map[string]*string, len(out.Keys))
	for _, k := range out.Keys {
		stamps[k.Name] = k.LastUsed
	}
	return stamps
}

// heartbeat uses a key the way a machine does, on a face that only needs the
// key store: it answers 200 and records the use.
func heartbeat(t *testing.T, base, rawKey string) int {
	t.Helper()
	req, err := http.NewRequest("POST", base+"/api/connect/heartbeat", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+rawKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// GET /api/admin/keys reports each key's last use from the key store: a use
// and its flush never touch config.yaml, the settings document no longer
// carries the stamp, and it survives a restart through key-state.json.
func TestAdminKeysReportLastUsedFromTheKeyStore(t *testing.T) {
	dir := t.TempDir()
	h := startKeyStateStack(t, dir)
	base := h.srv.URL

	if got := listKeyStamps(t, base); got["fleet"] != nil || got["idle"] != nil {
		t.Fatalf("fresh keys already carry a stamp: fleet %v idle %v", got["fleet"], got["idle"])
	}
	configBefore := snapshotFile(t, h.mgr.Path())

	if code := heartbeat(t, base, "raw-fleet"); code != 200 {
		t.Fatalf("heartbeat with the key: %d, want 200", code)
	}
	if err := h.ks.FlushNow(); err != nil {
		t.Fatal(err)
	}
	assertSameFile(t, h.mgr.Path(), configBefore, "a key use and its flush")
	if _, err := os.Stat(h.mgr.Path() + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a key use wrote config.yaml.bak: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", auth.KeyStateFile)); err != nil {
		t.Errorf("the stamp was not flushed to %s: %v", auth.KeyStateFile, err)
	}

	// The list reports the use; the settings document does not.
	got := listKeyStamps(t, base)
	if got["fleet"] == nil || got["idle"] != nil {
		t.Fatalf("after a use: fleet %v idle %v, want a stamp for fleet only", got["fleet"], got["idle"])
	}
	used := *got["fleet"]
	if _, err := time.Parse(time.RFC3339, used); err != nil {
		t.Fatalf("last_used = %q is not RFC3339: %v", used, err)
	}
	var settings struct {
		ConfigYaml string `json:"config_yaml"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/settings", "", &settings); code != 200 {
		t.Fatal("settings GET failed")
	}
	if strings.Contains(settings.ConfigYaml, "last_used") {
		t.Errorf("the settings document still carries last_used:\n%s", settings.ConfigYaml)
	}

	// A restart reads the stamp back from the state file.
	h.srv.Close()
	h2 := startKeyStateStack(t, dir)
	after := listKeyStamps(t, h2.srv.URL)
	if after["fleet"] == nil || *after["fleet"] != used || after["idle"] != nil {
		t.Fatalf("after a restart: fleet %v (want %q) idle %v", after["fleet"], used, after["idle"])
	}

	// The PATCH reply carries it too, and a no-op PATCH writes nothing.
	configBefore = snapshotFile(t, h2.mgr.Path())
	var patched struct {
		LastUsed *string `json:"last_used"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "PATCH", h2.srv.URL+"/api/admin/keys/fleet", `{"rpm":0}`, &patched); code != 200 {
		t.Fatal("key patch failed")
	}
	if patched.LastUsed == nil || *patched.LastUsed != used {
		t.Errorf("PATCH reply last_used = %v, want %q", patched.LastUsed, used)
	}
	assertSameFile(t, h2.mgr.Path(), configBefore, "a no-op key patch")

	// The stamp dies with the key: one minted afresh under the name never
	// shows the old key's last use.
	if code, _ := doJSON(t, http.DefaultClient, "DELETE", h2.srv.URL+"/api/admin/keys/fleet", "", nil); code != 200 {
		t.Fatal("key delete failed")
	}
	var created struct {
		Key struct {
			LastUsed *string `json:"last_used"`
		} `json:"key"`
	}
	if code, body := doJSON(t, http.DefaultClient, "POST", h2.srv.URL+"/api/admin/keys", `{"name":"fleet"}`, &created); code != 201 {
		t.Fatalf("key create: %d %s", code, body)
	}
	if created.Key.LastUsed != nil {
		t.Errorf("a re-minted key inherited a last_used of %q", *created.Key.LastUsed)
	}
	if got := listKeyStamps(t, h2.srv.URL); got["fleet"] != nil {
		t.Errorf("a re-minted key lists last_used %q", *got["fleet"])
	}
}

// Tests for where a consumer key's last use lives: the key store, persisted
// under the data directory, never config.yaml.

// fileState is what a refused request must leave alone: the file's identity
// (os.SameFile compares inode and device), its mtime and its bytes.
type fileState struct {
	stat os.FileInfo
	data []byte
}

func snapshotFile(t *testing.T, path string) fileState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fileState{stat: stat, data: data}
}

func assertSameFile(t *testing.T, path string, want fileState, what string) {
	t.Helper()
	got := snapshotFile(t, path)
	if !os.SameFile(want.stat, got.stat) || want.stat.ModTime() != got.stat.ModTime() {
		t.Errorf("%s rewrote %s (mtime %v -> %v)", what, path, want.stat.ModTime(), got.stat.ModTime())
	}
	if string(want.data) != string(got.data) {
		t.Errorf("%s changed the bytes of %s:\n--- before ---\n%s\n--- after ---\n%s", what, path, want.data, got.data)
	}
}
