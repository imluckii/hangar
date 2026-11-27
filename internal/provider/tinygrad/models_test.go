package tinygrad

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// TestServesModel keeps routing honest: only native catalog ids are
// claimed, so unknown models fall through to the pool instead of tinygrad.
func TestServesModel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != modelsPath {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"zai-org/GLM-5.3-Flash"},{"id":"qwen/Qwen3.8-Flash-Next"}]}`))
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/tinygrad.json"
	if err := SaveAuth(authPath, NewAuth("test-key", "tinygrad")); err != nil {
		t.Fatal(err)
	}
	c := New(config.TinygradSettings{BaseURL: up.URL}, dir)
	acct := provider.Account{ID: "tinygrad", Provider: ProviderName, AuthFile: authPath}

	for _, model := range []string{"zai-org/GLM-5.3-Flash", "qwen/Qwen3.8-Flash-Next"} {
		ok, err := c.ServesModel(context.Background(), acct, model)
		if err != nil || !ok {
			t.Fatalf("ServesModel(%q) = %v, %v; want true, nil", model, ok, err)
		}
	}
	if ok, err := c.ServesModel(context.Background(), acct, "gpt-6-luna"); err != nil || ok {
		t.Fatalf("ServesModel(codex model) = %v, %v; want false, nil", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), acct, ""); err != nil || ok {
		t.Fatalf("ServesModel(empty) = %v, %v; want false, nil", ok, err)
	}
}
