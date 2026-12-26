package custom

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// catalogHandler serves a fixed catalog body and counts requests.
func catalogHandler(t *testing.T, body string, calls *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("catalog path = %q, want /models", r.URL.Path)
		}
		atomic.AddInt32(calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
}

// TestModelsIntersectsAllowlist pins exact, case-sensitive membership in
// upstream order, with native raw entries preserved.
func TestModelsIntersectsAllowlist(t *testing.T) {
	var calls int32
	up := catalogHandler(t, `{"object":"list","data":[{"id":"alpha","owned_by":"x"},{"id":"Beta","owned_by":"x"},{"id":"gamma","owned_by":"x"}]}`, &calls)
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Models = []string{"gamma", "Beta", "Alpha"}
	c := New("acme", settings, dir)
	authPath := testAuth(t, dir, "acme", "k", "acme")

	models, err := c.Models(context.Background(), provider.Account{AuthFile: authPath})
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0].ID != "Beta" || models[1].ID != "gamma" {
		t.Fatalf("allowlist intersection wrong: %+v", models)
	}
	if !strings.Contains(string(models[0].Raw), `"owned_by":"x"`) {
		t.Fatalf("raw entry lost: %s", models[0].Raw)
	}
	if calls != 1 {
		t.Fatalf("catalog calls = %d, want 1", calls)
	}
}

// TestModelsPerCredentialIsolation proves one credential's catalog never
// answers for another, even inside the same provider.
func TestModelsPerCredentialIsolation(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		switch r.Header.Get("Authorization") {
		case "Bearer key-a":
			_, _ = io.WriteString(w, `{"data":[{"id":"a-only"}]}`)
		case "Bearer key-b":
			_, _ = io.WriteString(w, `{"data":[{"id":"b-only"}]}`)
		default:
			t.Errorf("unexpected credential %q", r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"data":[{"id":"unknown"}]}`)
		}
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	pathA := filepath.Join(dir, "acme-a.json")
	pathB := filepath.Join(dir, "acme-b.json")
	if err := SaveAuth(pathA, NewAuth("acme", "key-a", "a")); err != nil {
		t.Fatal(err)
	}
	if err := SaveAuth(pathB, NewAuth("acme", "key-b", "b")); err != nil {
		t.Fatal(err)
	}
	acctA := provider.Account{AuthFile: pathA}
	acctB := provider.Account{AuthFile: pathB}

	a, err := c.Models(context.Background(), acctA)
	if err != nil {
		t.Fatalf("a: %v", err)
	}
	b, err := c.Models(context.Background(), acctB)
	if err != nil {
		t.Fatalf("b: %v", err)
	}
	if len(a) != 1 || a[0].ID != "a-only" {
		t.Fatalf("account a catalog = %+v", a)
	}
	if len(b) != 1 || b[0].ID != "b-only" {
		t.Fatalf("account b catalog = %+v", b)
	}
	if calls != 2 {
		t.Fatalf("catalog calls = %d, want 2", calls)
	}
}

// TestModelsCacheTTL keeps the three-minute snapshot: one fetch inside the
// TTL, a refresh once it expires.
func TestModelsCacheTTL(t *testing.T) {
	var calls int32
	up := catalogHandler(t, `{"data":[{"id":"a"}]}`, &calls)
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	clock := time.Now()
	c.now = func() time.Time { return clock }
	acct := provider.Account{AuthFile: testAuth(t, dir, "acme", "k", "acme")}

	for i := 0; i < 3; i++ {
		if _, err := c.Models(context.Background(), acct); err != nil {
			t.Fatalf("models: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("catalog calls inside TTL = %d, want 1", calls)
	}
	clock = clock.Add(c.catalogTTL + time.Second)
	if _, err := c.Models(context.Background(), acct); err != nil {
		t.Fatalf("models after ttl: %v", err)
	}
	if calls != 2 {
		t.Fatalf("catalog calls after TTL = %d, want 2", calls)
	}
}

// TestModelsRetainsLastGoodWhenRefreshFails keeps a stale listing for the
// same credential and reports it as stale to display consumers.
func TestModelsRetainsLastGoodWhenRefreshFails(t *testing.T) {
	var calls int32
	var fail atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `upstream down`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"a"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	clock := time.Now()
	c.now = func() time.Time { return clock }
	acct := provider.Account{AuthFile: testAuth(t, dir, "acme", "k", "acme")}

	if _, err := c.Models(context.Background(), acct); err != nil {
		t.Fatalf("first models: %v", err)
	}
	fail.Store(true)
	clock = clock.Add(c.catalogTTL + time.Second)

	models, fresh, err := c.ModelsWithFreshness(context.Background(), acct)
	if err != nil || fresh || len(models) != 1 || models[0].ID != "a" {
		t.Fatalf("stale fallback = %+v fresh=%v err=%v", models, fresh, err)
	}
	if models, err := c.Models(context.Background(), acct); err != nil || len(models) != 1 {
		t.Fatalf("Models dropped the last-good listing: %+v err=%v", models, err)
	}
	// The display fallback is unbounded: a stale listing is still listed.
	clock = clock.Add(defaultOwnershipGrace)
	if models, fresh, err := c.ModelsWithFreshness(context.Background(), acct); err != nil || fresh || len(models) != 1 {
		t.Fatalf("display fallback ended at the grace: %+v fresh=%v err=%v", models, fresh, err)
	}
}

// TestServesModelOwnershipGrace pins the three ownership answers after a
// refresh fails: inside the grace the last good listing still speaks in
// both directions (it authorizes its own models and clears the rest), past
// it the catalog fails with what it remembers, and a cold failure is the
// refresh error itself.
func TestServesModelOwnershipGrace(t *testing.T) {
	var fail atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `upstream down`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"a"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	clock := time.Now()
	c.now = func() time.Time { return clock }
	acct := provider.Account{ID: "acme-1", AuthFile: testAuth(t, dir, "acme", "k", "acme")}
	ctx := context.Background()

	if ok, err := c.ServesModel(ctx, acct, "a"); !ok || err != nil {
		t.Fatalf("fresh listing: %v, %v; want true, nil", ok, err)
	}
	if ok, err := c.ServesModel(ctx, acct, "zzz"); ok || err != nil {
		t.Fatalf("fresh listing, absent model: %v, %v; want false, nil", ok, err)
	}

	// Inside the grace: the last good listing answers for itself.
	fail.Store(true)
	clock = clock.Add(c.catalogTTL + time.Second)
	if ok, err := c.ServesModel(ctx, acct, "a"); !ok || err != nil {
		t.Fatalf("inside grace: %v, %v; want true, nil (routing must not move on a blip)", ok, err)
	}
	if ok, err := c.ServesModel(ctx, acct, "zzz"); ok || err != nil {
		t.Fatalf("inside grace, absent model: %v, %v; want false, nil", ok, err)
	}

	// Past the grace the listing can no longer vouch either way, and the
	// error says what it remembered.
	clock = clock.Add(defaultOwnershipGrace + time.Second)
	ok, err := c.ServesModel(ctx, acct, "a")
	var stale *StaleCatalogError
	if ok || !errors.As(err, &stale) || !stale.Serves || stale.Provider != "acme" || stale.Account != "acme-1" {
		t.Fatalf("past grace, listed model: %v, %v; want false plus a remembering StaleCatalogError", ok, err)
	}
	if ok, err := c.ServesModel(ctx, acct, "zzz"); ok || !errors.As(err, &stale) || stale.Serves {
		t.Fatalf("past grace, absent model: %v, %v; want false plus a clearing StaleCatalogError", ok, err)
	}

	// A rotated credential never inherits the memory: its first read is cold.
	if err := SaveAuth(acct.AuthFile, NewAuth("acme", "rotated", "acme")); err != nil {
		t.Fatal(err)
	}
	c.InvalidateCredentials(acct.AuthFile)
	if ok, err := c.ServesModel(ctx, acct, "a"); ok || err == nil || errors.As(err, &stale) {
		t.Fatalf("rotated credential: %v, %v; want the refresh error", ok, err)
	}
}

// TestModelsInvalidatesOnKeyChange proves a rewritten credential misses the
// cache even inside the TTL.
func TestModelsInvalidatesOnKeyChange(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.Header.Get("Authorization") == "Bearer new-key" {
			_, _ = io.WriteString(w, `{"data":[{"id":"new-model"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"old-model"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	authPath := testAuth(t, dir, "acme", "old-key", "acme")
	acct := provider.Account{AuthFile: authPath}

	if models, err := c.Models(context.Background(), acct); err != nil || models[0].ID != "old-model" {
		t.Fatalf("first catalog = %+v err=%v", models, err)
	}
	if err := SaveAuth(authPath, NewAuth("acme", "new-key", "acme")); err != nil {
		t.Fatal(err)
	}
	models, err := c.Models(context.Background(), acct)
	if err != nil || len(models) != 1 || models[0].ID != "new-model" {
		t.Fatalf("catalog after key change = %+v err=%v", models, err)
	}
	if calls != 2 {
		t.Fatalf("catalog calls = %d, want 2", calls)
	}
}

// TestModelsCatalogParsing covers malformed, empty and partial catalogs.
func TestModelsCatalogParsing(t *testing.T) {
	cases := map[string]struct {
		body    string
		wantIDs []string
		wantErr bool
	}{
		"not json":       {body: `nope`, wantErr: true},
		"no data":        {body: `{"object":"list"}`, wantErr: true},
		"data not array": {body: `{"data":{"id":"a"}}`, wantErr: true},
		"empty data":     {body: `{"data":[]}`, wantErr: true},
		"empty ids only": {body: `{"data":[{"id":""},{"nope":1},{"id":"   "}]}`, wantErr: true},
		"dedupe + skip":  {body: `{"data":[{"id":"a"},{"id":"a"},{"id":""},{"id":"b"}]}`, wantIDs: []string{"a", "b"}},
		"case kept":      {body: `{"data":[{"id":"Vendor/Model"}]}`, wantIDs: []string{"Vendor/Model"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var calls int32
			up := catalogHandler(t, tc.body, &calls)
			defer up.Close()

			dir := t.TempDir()
			c := New("acme", testSettings(up.URL), dir)
			acct := provider.Account{AuthFile: testAuth(t, dir, "acme", "k", "acme")}
			models, err := c.Models(context.Background(), acct)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", models)
				}
				return
			}
			if err != nil {
				t.Fatalf("models: %v", err)
			}
			if len(models) != len(tc.wantIDs) {
				t.Fatalf("ids = %+v, want %v", models, tc.wantIDs)
			}
			for i, want := range tc.wantIDs {
				if models[i].ID != want {
					t.Fatalf("ids = %+v, want %v", models, tc.wantIDs)
				}
			}
		})
	}
}

// TestModelsProbeTimeout uses a shortened cap: an upstream that never
// answers fails the refresh instead of hanging routing.
func TestModelsProbeTimeout(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	c.catalogTimeout = 50 * time.Millisecond
	acct := provider.Account{AuthFile: testAuth(t, dir, "acme", "k", "acme")}

	start := time.Now()
	_, err := c.Models(context.Background(), acct)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want a deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("probe took %s, the cap was not honoured", elapsed)
	}
}

// TestServesModelAllowlist keeps routing inside the allowlist and the exact
// catalog; a model outside it costs no upstream call.
func TestServesModelAllowlist(t *testing.T) {
	var calls int32
	up := catalogHandler(t, `{"data":[{"id":"a"}]}`, &calls)
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Models = []string{"a"}
	c := New("acme", settings, dir)
	acct := provider.Account{AuthFile: testAuth(t, dir, "acme", "k", "acme")}

	if ok, err := c.ServesModel(context.Background(), acct, "b"); ok || err != nil {
		t.Fatalf("model outside allowlist = %v, %v", ok, err)
	}
	if calls != 0 {
		t.Fatalf("allowlist refusal still probed upstream %d times", calls)
	}
	if ok, err := c.ServesModel(context.Background(), acct, "a"); !ok || err != nil {
		t.Fatalf("allowed model = %v, %v", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), acct, "zzz"); ok || err != nil {
		t.Fatalf("unknown model = %v, %v", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), acct, ""); ok || err != nil {
		t.Fatalf("empty model = %v, %v", ok, err)
	}
}

// TestProbeCatalog validates a key with no persistence or cache side effects
// and applies the allowlist.
func TestProbeCatalog(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if got := r.Header.Get("Authorization"); got != "Bearer probe-key" {
			t.Errorf("probe credential = %q", got)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"a"},{"id":"b"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Models = []string{"b"}
	c := New("acme", settings, dir)

	models, err := c.ProbeCatalog(context.Background(), "probe-key")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if len(models) != 1 || models[0].ID != "b" {
		t.Fatalf("probe catalog = %+v", models)
	}
	// No account exists yet: nothing may have been written or cached.
	acct := provider.Account{AuthFile: c.AuthPath("acme")}
	if _, _, err := c.ModelsWithFreshness(context.Background(), acct); err == nil {
		t.Fatal("probe wrote a credential")
	}

	// A probe whose allowlist matches nothing upstream is a failure, not an
	// empty catalog.
	settings.Models = []string{"absent"}
	c = New("acme", settings, dir)
	if _, err := c.ProbeCatalog(context.Background(), "probe-key"); err == nil {
		t.Fatal("expected an empty-intersection error")
	}
}
