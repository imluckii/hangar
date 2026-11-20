package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/usage"
)

// rollbackEnvStore lists one environment and always fails the delete, so the
// handler's key-revocation rollback can be observed.
type rollbackEnvStore struct {
	usage.EnvStore
	envs      []usage.EnvironmentWithUsage
	deleteErr error
}

func (f *rollbackEnvStore) ListEnvironments(context.Context) ([]usage.EnvironmentWithUsage, error) {
	return f.envs, nil
}

func (f *rollbackEnvStore) DeleteEnvironment(context.Context, int64) (usage.Environment, error) {
	return usage.Environment{}, f.deleteErr
}

// TestEnvironmentDeleteRollsBackKeyOnRowFailure: the consumer key is revoked
// before the row delete (so /v1 refuses it immediately), and a failed delete
// puts it back — otherwise a transient DB error would permanently orphan a
// live key whose environment row still exists.
func TestEnvironmentDeleteRollsBackKeyOnRowFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Default()
	cfg.APIKeys = []config.APIKey{{Name: "env-ghost", KeyHash: auth.HashKey("raw-key")}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := &rollbackEnvStore{
		envs: []usage.EnvironmentWithUsage{{
			Environment: usage.Environment{ID: 7, Name: "ghost", KeyName: "env-ghost"},
		}},
		deleteErr: errors.New("disk full"),
	}
	s := New(Options{Config: mgr, EnvStore: fake})

	w := httptest.NewRecorder()
	r := httptest.NewRequest("DELETE", "/api/admin/environments/7", nil)
	r.SetPathValue("id", "7")
	s.handleAdminEnvironmentDelete(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("failed delete = %d %s", w.Code, w.Body)
	}
	found := false
	for _, k := range mgr.Current().APIKeys {
		if k.Name == "env-ghost" {
			found = true
		}
	}
	if !found {
		t.Fatal("key was not restored after the row delete failed")
	}
	disk, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.APIKeys) != 1 || disk.APIKeys[0].Name != "env-ghost" {
		t.Fatalf("on-disk keys after rollback = %+v", disk.APIKeys)
	}
}
