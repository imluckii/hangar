package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"

	// pure-Go driver: lets tests manipulate environment rows directly
	_ "modernc.org/sqlite"
)

// ---- enrolment: an environment key without an environment ----

// logBuffer is a logger sink a test can read while the server runs.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type enrollStack struct {
	srv     *httptest.Server
	server  *server.Server
	cfgPath string
	dir     string
	mgr     *config.Manager
	store   *usage.Store
	logs    *logBuffer
}

// newEnrollStack boots the smallest server that can enrol: a config file,
// the sqlite environment store and nothing behind /v1. wrap, when given,
// replaces the store the server sees.
func newEnrollStack(t *testing.T, mutate func(*config.Config), wrap func(usage.EnvStore) usage.EnvStore) *enrollStack {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(dir, "data")
	if mutate != nil {
		mutate(cfg)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	store, err := usage.Open(filepath.Join(dir, "data", "usage.db"), usage.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var envs usage.EnvStore = store
	if wrap != nil {
		envs = wrap(envs)
	}
	s := server.New(server.Options{Config: mgr, Pool: pool.New(mgr, nil, logger), EnvStore: envs, Logger: logger})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &enrollStack{srv: hs, server: s, cfgPath: cfgPath, dir: dir, mgr: mgr, store: store, logs: logs}
}

// logHasLine reports whether some log line carries every part.
func logHasLine(logs string, parts ...string) bool {
	for _, line := range strings.Split(logs, "\n") {
		ok := true
		for _, part := range parts {
			if !strings.Contains(line, part) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// keyNames lists a config's key names in file order.
func keyNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.APIKeys))
	for _, k := range cfg.APIKeys {
		names = append(names, k.Name)
	}
	return names
}

// diskKeyNames is the key set on disk, in the file's own order.
func diskKeyNames(t *testing.T, cfgPath string) []string {
	t.Helper()
	disk, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return keyNames(disk)
}

// An env- key no row owns is half of an enrolment that never finished. It
// used to make every later enrolment under its name answer 409 for an
// environment that did not exist; now the enrolment replaces it, exactly as
// re-pairing replaces a key, and nothing else is touched.
func TestEnrollReplacesAnOrphanEnvironmentKey(t *testing.T) {
	h := newEnrollStack(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{
			{Name: "standing", KeyHash: auth.HashKey("raw-standing")},
			{Name: "env-orphan", KeyHash: auth.HashKey("raw-orphan"), Created: time.Now().Add(-48 * time.Hour)},
		}
	}, nil)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "orphan")
	var out struct {
		Name     string `json:"name"`
		Key      string `json:"key"`
		Repaired bool   `json:"repaired"`
	}
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll", `{"token":"`+token+`"}`, &out)
	if code != http.StatusCreated {
		t.Fatalf("enroll over an orphan key: %d %s, want 201", code, body)
	}
	if out.Name != "orphan" || out.Key == "" || out.Repaired {
		t.Errorf("enroll reply = %+v, want a fresh enrolment named orphan", out)
	}

	// The new key is the environment's; the orphan's secret is dead; the
	// standing key never moved.
	if code := heartbeat(t, base, out.Key); code != 200 {
		t.Errorf("the enrolled key is refused: %d", code)
	}
	if code := heartbeat(t, base, "raw-orphan"); code != 401 {
		t.Errorf("the orphan key's old secret still authenticates: %d", code)
	}
	if code := heartbeat(t, base, "raw-standing"); code != 200 {
		t.Errorf("the standing key was disturbed: %d", code)
	}
	disk, err := config.Load(h.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.APIKeys) != 2 {
		t.Fatalf("keys on disk = %+v, want the standing key and the new environment key", disk.APIKeys)
	}
	for _, k := range disk.APIKeys {
		if k.Name == "env-orphan" && k.KeyHash != auth.HashKey(out.Key) {
			t.Errorf("env-orphan on disk still holds the old hash")
		}
	}
}

// Boot clears the half-finished enrolment of the run that just ended, and
// only that: an env- key too old to be one may belong to a machine whose row
// was lost with the store, and is named in a warning instead of revoked. A
// key with a row behind it, and any client key, is never touched, and an
// unreadable store drops nothing.
func TestBootReconcileHandlesOrphanEnvironmentKeys(t *testing.T) {
	h := newEnrollStack(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{
			{Name: "standing", KeyHash: auth.HashKey("raw-standing")},
			// A crash between the key write and the row insert, a minute ago.
			{Name: "env-crashed", KeyHash: auth.HashKey("raw-crashed"), Created: time.Now().Add(-time.Minute)},
			// Three days old: a machine whose row was lost, not a failed enrolment.
			{Name: "env-veteran", KeyHash: auth.HashKey("raw-veteran"), Created: time.Now().Add(-72 * time.Hour)},
		}
	}, nil)
	base := h.srv.URL
	// A live environment: its key has a row and must survive every reconcile.
	token, _ := mintEnrollToken(t, base, "live")
	enroll(t, base, token)

	if err := h.server.ReconcileEnvironmentKeys(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got, want := strings.Join(diskKeyNames(t, h.cfgPath), ","), "standing,env-veteran,env-live"; got != want {
		t.Errorf("keys after the boot reconcile = %s, want %s", got, want)
	}
	if !logHasLine(h.logs.String(), "environment keys have no environment row", "env-veteran") {
		t.Errorf("the aged orphan was not surfaced in the log:\n%s", h.logs.String())
	}
	if !logHasLine(h.logs.String(), "environment keys without an environment row removed", "env-crashed") {
		t.Errorf("the fresh orphan's removal was not logged:\n%s", h.logs.String())
	}

	// An unreadable store is an error, and nothing is dropped by guesswork.
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	before := snapshotFile(t, h.cfgPath)
	if err := h.server.ReconcileEnvironmentKeys(context.Background()); err == nil {
		t.Error("reconcile over a closed store reported success")
	}
	assertSameFile(t, h.cfgPath, before, "a reconcile over an unreadable store")
}

// Environment delete revokes the key first and drops the row second. An
// environment whose key is already gone is still deletable, and that is not
// a config edit: the file is left exactly as it is.
func TestEnvironmentDeleteToleratesAMissingKey(t *testing.T) {
	h := newEnrollStack(t, nil, nil)
	base := h.srv.URL

	token, _ := mintEnrollToken(t, base, "ghost")
	ghostKey := enroll(t, base, token)
	if code := heartbeat(t, base, ghostKey); code != 200 {
		t.Fatalf("enrolled key refused before the delete: %d", code)
	}
	// The key leaves the config behind the environment's back.
	if _, err := h.mgr.Edit(func(c *config.Config) {
		for i := range c.APIKeys {
			if c.APIKeys[i].Name == "env-ghost" {
				c.APIKeys = append(c.APIKeys[:i], c.APIKeys[i+1:]...)
				break
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	var envs struct {
		Environments []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"environments"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 1 {
		t.Fatalf("environments before the delete: %+v", envs.Environments)
	}
	before := snapshotFile(t, h.cfgPath)
	var del struct {
		Deleted    string `json:"deleted"`
		KeyRevoked bool   `json:"key_revoked"`
	}
	if code, body := doJSON(t, http.DefaultClient, "DELETE", base+"/api/admin/environments/"+itoa(envs.Environments[0].ID), "", &del); code != 200 || del.KeyRevoked || del.Deleted != "ghost" {
		t.Fatalf("delete with the key already gone: %d %s %+v", code, body, del)
	}
	assertSameFile(t, h.cfgPath, before, "an environment delete with nothing to revoke")
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 0 {
		t.Errorf("the row survived the delete: %+v", envs.Environments)
	}
}

// failingEnvStore is the real store with one InsertEnvironment that first
// runs a side effect and then fails.
type failingEnvStore struct {
	usage.EnvStore
	failInsert func()
}

func (f *failingEnvStore) InsertEnvironment(ctx context.Context, env usage.Environment) (usage.Environment, error) {
	if fn := f.failInsert; fn != nil {
		f.failInsert = nil
		fn()
	}
	return f.EnvStore.InsertEnvironment(ctx, env)
}

// When the row insert fails and the key rollback fails with it, the 409 says
// so (it used to discard the rollback error) and the log names the orphan;
// the next enrolment under that name repairs it on its own.
func TestEnrollSurfacesAFailedRollbackAndSelfHeals(t *testing.T) {
	var failing *failingEnvStore
	h := newEnrollStack(t, nil, func(inner usage.EnvStore) usage.EnvStore {
		failing = &failingEnvStore{EnvStore: inner}
		return failing
	})
	base := h.srv.URL

	// Another environment already owns the key name env-x, so the store
	// refuses the insert.
	db, err := sql.Open("sqlite", filepath.Join(h.dir, "data", "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO environments
		(name, key_name, mode, last_seen_at, client_version, platform, created_at)
		VALUES ('elsewhere', 'env-x', 'direct', 0, '', '', 0)`); err != nil {
		t.Fatal(err)
	}
	// ... and the rollback that follows cannot write: config.yaml is swapped
	// for a directory, which Save cannot read back as the previous file.
	failing.failInsert = func() {
		if err := os.Remove(h.cfgPath); err != nil {
			t.Error(err)
			return
		}
		if err := os.Mkdir(h.cfgPath, 0o700); err != nil {
			t.Error(err)
		}
	}

	token, _ := mintEnrollToken(t, base, "x")
	code, body := doJSON(t, http.DefaultClient, "POST", base+"/api/connect/enroll", `{"token":"`+token+`"}`, nil)
	if code != http.StatusConflict {
		t.Fatalf("failed insert: %d %s, want 409", code, body)
	}
	for _, want := range []string{"constraint failed", "the environment key", "could not be removed", "enrolling the same name again repairs it"} {
		if !strings.Contains(body, want) {
			t.Errorf("the 409 does not surface %q: %s", want, body)
		}
	}
	if !strings.Contains(h.logs.String(), "environment row insert failed and the key rollback failed") {
		t.Errorf("the failed rollback was not logged:\n%s", h.logs.String())
	}
	// The orphan is in the live config, with no row behind it.
	if got := strings.Join(keyNames(h.mgr.Current()), ","); got != "env-x" {
		t.Fatalf("the live key set is %s, want exactly the orphan env-x", got)
	}

	// Clear both obstacles the way an operator would, then enrol again: the
	// orphan is replaced and the enrolment lands.
	if err := os.Remove(h.cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(h.cfgPath, h.mgr.Current()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM environments WHERE name = 'elsewhere'`); err != nil {
		t.Fatal(err)
	}
	token2, _ := mintEnrollToken(t, base, "x")
	key := enroll(t, base, token2)
	if code := heartbeat(t, base, key); code != 200 {
		t.Errorf("the repaired environment's key is refused: %d", code)
	}
	var envs struct {
		Environments []struct {
			Name    string `json:"name"`
			KeyName string `json:"key_name"`
		} `json:"environments"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", base+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 1 ||
		envs.Environments[0].Name != "x" || envs.Environments[0].KeyName != "env-x" {
		t.Errorf("environments after the repair = %+v", envs.Environments)
	}
	disk, err := config.Load(h.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keyNames(disk), ","); got != "env-x" {
		t.Errorf("keys on disk after the repair = %+v, want exactly env-x", disk.APIKeys)
	}
}

// Tests for enrolment's two-store pair (a key in config.yaml, a row in the
// store): the half-finished state is repaired instead of blocking the name.
