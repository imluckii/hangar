package zai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// TestServesModel keeps routing honest: only native catalog ids are
// claimed, so unknown models fall through to the pool instead of zai.
func TestServesModel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != modelsPath {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"glm-5.3"},{"id":"glm-5.3-flash"},{"id":"glm-5.4"}]}`))
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/zai.json"
	if err := SaveAuth(authPath, NewAuth("test-key", "zai")); err != nil {
		t.Fatal(err)
	}
	c := New(config.ZaiSettings{BaseURL: up.URL}, dir)
	acct := provider.Account{ID: "zai", Provider: ProviderName, AuthFile: authPath}

	for _, model := range []string{"glm-5.3", "glm-5.3-flash", "glm-5.4"} {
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
