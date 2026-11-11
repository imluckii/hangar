package grok

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// freshAuth writes a CLI auth store with one usable, unexpired login.
func freshAuth(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	writeStore(t, path, map[string]any{
		StoreKey("https://auth.x.ai", "client-1"): storeEntry(t, nil),
	})
	return path
}

// testClient builds a client pointed at baseURL with a live auth store.
func testClient(t *testing.T, baseURL, authPath string) *Client {
	t.Helper()
	return New(config.GrokSettings{
		BaseURL:       baseURL,
		AuthURL:       "http://127.0.0.1:1", // refresh must never be needed in these tests
		ClientID:      "client-1",
		ClientVersion: "1.0.77",
		AuthFile:      authPath,
	}, t.TempDir())
}

// fakeModelsProxy serves GET /models and records the request headers.
type fakeModelsProxy struct {
	srv     *httptest.Server
	mu      sync.Mutex
	auth    string
	version string
	path    string
}

func newFakeModelsProxy(t *testing.T, body string) *fakeModelsProxy {
	t.Helper()
	f := &fakeModelsProxy{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = r.Header.Get("Authorization")
		f.version = r.Header.Get("x-grok-client-version")
		f.path = r.URL.Path
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestModelsLive(t *testing.T) {
	proxy := newFakeModelsProxy(t, `{"object":"list","data":[{"id":"grok-4.7","object":"model","context_window":256000},{"id":"grok-4.6","object":"model"}]}`)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	models, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "grok-4.7" || models[1].ID != "grok-4.6" {
		t.Fatalf("models = %+v", models)
	}
	if string(models[0].Raw) == "" {
		t.Error("raw model entry was not retained")
	}

	proxy.mu.Lock()
	auth, version, seenPath := proxy.auth, proxy.version, proxy.path
	proxy.mu.Unlock()
	if auth != "Bearer access-old" {
		t.Errorf("upstream auth = %q", auth)
	}
	if version != "1.0.77" {
		t.Errorf("x-grok-client-version = %q", version)
	}
	if seenPath != "/models" {
		t.Errorf("path = %q", seenPath)
	}
}

func TestModelsSeedFallback(t *testing.T) {
	path := freshAuth(t)
	c := testClient(t, "http://127.0.0.1:1", path)

	models, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil {
		t.Fatalf("Models must not fail on fetch errors: %v", err)
	}
	ids := map[string]bool{}
	for _, m := range models {
		ids[m.ID] = true
	}
	if len(models) != len(seedModelIDs) {
		t.Errorf("seed fallback returned %d models, want %d", len(models), len(seedModelIDs))
	}
	for _, want := range []string{"grok-4.5", "grok-4.6", "grok-4.7", "grok-4.7-build-fast"} {
		if !ids[want] {
			t.Errorf("seed missing %q", want)
		}
	}
}

func TestServesModel(t *testing.T) {
	proxy := newFakeModelsProxy(t, `{"object":"list","data":[{"id":"grok-4.7"},{"id":"grok-4.6"}]}`)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	if ok, err := c.ServesModel(context.Background(), "grok-4.7"); err != nil || !ok {
		t.Errorf("grok-4.7 = %v, %v; want true, nil", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), "not-a-grok-model"); err != nil || ok {
		t.Errorf("unknown = %v, %v; want false, nil", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), ""); err != nil || ok {
		t.Errorf("empty model = %v, %v; want false, nil", ok, err)
	}

	// A dead proxy surfaces the fetch error while the seed still answers.
	dead := testClient(t, "http://127.0.0.1:1", path)
	if ok, err := dead.ServesModel(context.Background(), "grok-4.7"); err == nil {
		t.Error("dead catalog should surface the fetch error")
	} else if !ok {
		t.Error("seed member should still report owned=true alongside the error")
	}
}
