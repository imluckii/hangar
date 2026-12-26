package grok

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestModelsColdFailureDoesNotInventCatalog(t *testing.T) {
	path := freshAuth(t)
	c := testClient(t, "http://127.0.0.1:1", path)
	if models, err := c.Models(context.Background(), provider.Account{AuthFile: path}); err == nil || len(models) != 0 {
		t.Fatalf("cold failure = %+v, %v; want no invented models and an error", models, err)
	}
}

func TestModelsKeepNativeSnapshotDuringOutage(t *testing.T) {
	proxy := newFakeModelsProxy(t, nativeModels)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)
	first, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil {
		t.Fatal(err)
	}
	proxy.srv.Close()
	// A cached listing does not need the network.
	cached, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil || !reflect.DeepEqual(first, cached) {
		t.Fatalf("cache = %+v, %v", cached, err)
	}
	key, _ := filepath.Abs(path)
	entry := c.catalogs[key]
	entry.at = time.Now().Add(-2 * catalogTTL)
	c.catalogs[key] = entry
	stale, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil || !reflect.DeepEqual(first, stale) {
		t.Fatalf("stale = %+v, %v", stale, err)
	}
	owned, err := c.ServesModel(context.Background(), "grok-4.7")
	if err != nil || !owned {
		t.Fatalf("stale ownership = %v, %v", owned, err)
	}
}

const nativeModels = `{"object":"list","data":[{"id":"grok-4.7","object":"model","owned_by":"xAI","model":"grok-4.7","model_family":"xai","name":"Grok 4.7","description":"SpaceXAI's latest frontier model","context_window":256000,"context_windows":[256000,500000],"auto_compact_threshold_percent":80,"system_prompt_label":"Grok 4.7","api_backend":"responses","reasoning_effort":"high","supports_reasoning_effort":true,"reasoning_efforts":[{"id":"xhigh","value":"xhigh","label":"Extra High","description":"Maximum reasoning for the hardest tasks.","default":false},{"id":"high","value":"high","label":"High","description":"Thorough reasoning and quality. Recommended.","default":true}],"supports_backend_search":true,"compactions_remaining":1,"compaction_at_tokens":true,"future_field":{"retained":true}},{"id":"grok-4.6","object":"model","owned_by":"xAI"}]}`

func TestModelsNativeMetadataPassthrough(t *testing.T) {
	proxy := newFakeModelsProxy(t, nativeModels)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)
	models, err := c.Models(context.Background(), provider.Account{AuthFile: path})
	if err != nil {
		t.Fatal(err)
	}
	var native struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(nativeModels), &native); err != nil {
		t.Fatal(err)
	}
	if len(models) != len(native.Data) {
		t.Fatal("model count changed")
	}
	for i, m := range models {
		if string(m.Raw) != string(native.Data[i]) {
			t.Fatalf("entry %d changed: %s", i, m.Raw)
		}
	}
}

func TestModelsCacheIsolatedByAccount(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := "grok-first"
		if r.Header.Get("Authorization") == "Bearer access-second" {
			id = "grok-second"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": id}}})
	}))
	defer proxy.Close()
	first, second := freshAuth(t), freshAuth(t)
	writeStore(t, second, map[string]any{StoreKey("https://auth.x.ai", "client-1"): storeEntry(t, map[string]any{"key": "access-second"})})
	c := testClient(t, proxy.URL, first)
	for _, tc := range []struct{ path, id string }{{first, "grok-first"}, {second, "grok-second"}, {first, "grok-first"}} {
		models, err := c.Models(context.Background(), provider.Account{AuthFile: tc.path})
		if err != nil || len(models) != 1 || models[0].ID != tc.id {
			t.Fatalf("account catalog = %+v, %v", models, err)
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

	// A cold catalog failure never claims a hardcoded model ID.
	dead := testClient(t, "http://127.0.0.1:1", path)
	if ok, err := dead.ServesModel(context.Background(), "grok-4.7"); err == nil || ok {
		t.Fatalf("cold ownership = %v, %v", ok, err)
	}
}

// TestModelsFreshnessSeparatesLiveFromLastGood pins what catalog consumers
// need to tell a live read from an outage: the listing stays served, but
// only the live read reports fresh. A catalog consumer must never cache
// the last good snapshot as the proxy's current catalog.
func TestModelsFreshnessSeparatesLiveFromLastGood(t *testing.T) {
	var fail atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"grok-4.7"}]}`)
	}))
	t.Cleanup(proxy.Close)
	path := freshAuth(t)
	c := testClient(t, proxy.URL, path)
	acct := provider.Account{AuthFile: path}
	ctx := context.Background()

	models, fresh, err := c.ModelsWithFreshness(ctx, acct)
	if err != nil || !fresh || len(models) != 1 || models[0].ID != "grok-4.7" {
		t.Fatalf("live read = %+v fresh=%v err=%v; want fresh", models, fresh, err)
	}

	// Past the TTL with the proxy down: the same listing, no longer fresh.
	fail.Store(true)
	key, _ := filepath.Abs(path)
	entry := c.catalogs[key]
	entry.at = time.Now().Add(-2 * catalogTTL)
	c.catalogs[key] = entry
	models, fresh, err = c.ModelsWithFreshness(ctx, acct)
	if err != nil || fresh || len(models) != 1 || models[0].ID != "grok-4.7" {
		t.Fatalf("outage read = %+v fresh=%v err=%v; want the last good listing, not fresh", models, fresh, err)
	}
	// Models keeps serving it and ownership stays stable.
	if listed, err := c.Models(ctx, acct); err != nil || len(listed) != 1 {
		t.Fatalf("Models dropped the last good listing: %+v err=%v", listed, err)
	}
	if owned, err := c.ServesModel(ctx, "grok-4.7"); err != nil || !owned {
		t.Fatalf("ownership moved during the outage: %v, %v", owned, err)
	}
}
