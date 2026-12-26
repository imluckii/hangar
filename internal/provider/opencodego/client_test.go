package opencodego

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// stubUI captures login UI callbacks.
type stubUI struct{ progress []string }

func (u *stubUI) DeviceCode(url, code string) error { return nil }
func (u *stubUI) Progress(msg string)               { u.progress = append(u.progress, msg) }

// fakeGateway serves the opencode-go wire: a public /models listing and
// a /chat/completions echo, recording what it saw.
type fakeGateway struct {
	srv     *httptest.Server
	mu      sync.Mutex
	auth    string
	session string
	body    []byte
	models  string // /models reply body
}

func newFakeGateway(t *testing.T, models string) *fakeGateway {
	t.Helper()
	f := &fakeGateway{models: models}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(f.models))
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.auth = r.Header.Get("Authorization")
		f.session = r.Header.Get("x-opencode-session")
		f.body = body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","model":"glm-5.3","choices":[{"index":0,"message":{"role":"assistant","content":"Hola."},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}`))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func newTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	return New(config.OpencodeGoSettings{BaseURL: baseURL}, t.TempDir())
}

func TestAuthRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode-go-test.json")
	if err := SaveAuth(path, newAuth("oc_sk_x", "test")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("auth file perm = %o, want 600", perm)
	}
	got, err := LoadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != ProviderName || got.APIKey != "oc_sk_x" || got.Label != "test" {
		t.Errorf("round trip = %+v", got)
	}
	if got.Created == "" {
		t.Error("created stamp missing")
	}

	// A file with a foreign type must be refused.
	foreign := filepath.Join(dir, "foreign.json")
	if err := os.WriteFile(foreign, []byte(`{"type":"codex","api_key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAuth(foreign); err == nil {
		t.Error("foreign auth type accepted")
	}
}

func TestModelsLiveAndColdFailure(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3","object":"model"},{"id":"beam-free","object":"model"}]}`)
	c := newTestClient(t, gw.srv.URL)

	models, err := c.Models(context.Background(), provider.Account{})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "glm-5.3" || models[1].ID != "beam-free" {
		t.Fatalf("live models = %+v", models)
	}

	// A cold failure must not advertise a manufactured catalog.
	dead := newTestClient(t, "http://127.0.0.1:1")
	if models, err := dead.Models(context.Background(), provider.Account{}); err == nil || len(models) != 0 {
		t.Fatalf("invented models on failure: %v, %v", models, err)
	}

}

func TestServesModel(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"},{"id":"gpt-6.1-sol"}]}`)
	c := newTestClient(t, gw.srv.URL)

	if ok, err := c.ServesModel(context.Background(), "glm-5.3"); err != nil || !ok {
		t.Errorf("glm-5.3 = %v, %v; want true, nil", ok, err)
	}
	if ok, err := c.ServesModel(context.Background(), "totally-unknown"); err != nil || ok {
		t.Errorf("unknown = %v, %v; want false, nil", ok, err)
	}

	// A cold fetch failure cannot claim ownership from invented models.
	dead := newTestClient(t, "http://127.0.0.1:1")
	if ok, err := dead.ServesModel(context.Background(), "glm-5.3"); err == nil {
		t.Error("dead catalog should surface the fetch error")
	} else if ok {
		t.Error("a failed cold catalog must not claim models")
	}
}

func TestModelsWithFreshnessReportsLastGoodOnFailure(t *testing.T) {
	gw := newFakeGateway(t, `{"data":[{"id":"glm-5.3"}]}`)
	c := newTestClient(t, gw.srv.URL)
	acct := provider.Account{}
	models, fresh, err := c.ModelsWithFreshness(t.Context(), acct)
	if err != nil || !fresh || len(models) != 1 {
		t.Fatalf("initial catalog = %v, fresh %v, error %v", models, fresh, err)
	}
	gw.srv.Close()
	c.catAt = time.Now().Add(-2 * catalogTTL)
	models, fresh, err = c.ModelsWithFreshness(t.Context(), acct)
	if err != nil || fresh || len(models) != 1 || models[0].ID != "glm-5.3" {
		t.Fatalf("fallback catalog = %v, fresh %v, error %v", models, fresh, err)
	}
	if models, err := c.Models(t.Context(), acct); err != nil || len(models) != 1 {
		t.Fatalf("Models did not retain last-good behavior: %v, %v", models, err)
	}
}

func TestExecutePassthrough(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"}]}`)
	c := newTestClient(t, gw.srv.URL)
	dir := t.TempDir()
	authFile := filepath.Join(dir, "opencode-go.json")
	if err := SaveAuth(authFile, newAuth("oc_sk_live", "opencode-go")); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: "opencode-go", Provider: ProviderName, AuthFile: authFile}

	body := `{"model":"glm-5.3","stream":false,"messages":[{"role":"user","content":"hola"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "glm-5.3",
		Stream: false,
		Body:   []byte(body),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentType != "application/json" {
		t.Fatalf("status/ctype = %d/%s", resp.StatusCode, resp.ContentType)
	}
	if resp.RateLimits != nil {
		t.Error("RateLimits should be nil without real upstream headers")
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), "Hola.") {
		t.Errorf("relay body = %s", out)
	}

	gw.mu.Lock()
	auth, session, seen := gw.auth, gw.session, string(gw.body)
	gw.mu.Unlock()
	if auth != "Bearer oc_sk_live" {
		t.Errorf("upstream auth = %q", auth)
	}
	if len(session) != 36 || strings.Count(session, "-") != 4 {
		t.Errorf("x-opencode-session = %q, want a fresh UUID v4", session)
	}
	if seen != body {
		t.Errorf("body changed in transit:\n got %s\nwant %s", seen, body)
	}
}

func TestExecuteRelaysClientSessionHeader(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"}]}`)
	c := newTestClient(t, gw.srv.URL)
	authFile := filepath.Join(t.TempDir(), "opencode-go.json")
	if err := SaveAuth(authFile, newAuth("oc_sk_live", "opencode-go")); err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{}
	hdr.Set("X-OpenCode-Session", "opencode-session-42")
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authFile}, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Stream: true,
		Body:   []byte(`{"model":"glm-5.3","stream":true}`),
		Header: hdr,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gw.session != "opencode-session-42" {
		t.Errorf("client session relayed = %q, want opencode-session-42", gw.session)
	}
}

func TestExecuteErrorVerbatim(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"MissingSessionID","message":"nope"}}`))
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)
	authFile := filepath.Join(t.TempDir(), "opencode-go.json")
	if err := SaveAuth(authFile, newAuth("oc_sk_live", "opencode-go")); err != nil {
		t.Fatal(err)
	}
	_, err := c.Execute(context.Background(), provider.Account{AuthFile: authFile}, &provider.Request{
		Face: provider.FaceChatCompletions,
		Body: []byte(`{"model":"glm-5.3"}`),
	})
	se, ok := err.(*provider.StatusError)
	if !ok {
		t.Fatalf("err = %T (%v), want StatusError", err, err)
	}
	if se.Code != http.StatusTeapot {
		t.Errorf("status = %d, want 418", se.Code)
	}
	if !strings.Contains(se.Body, "MissingSessionID") {
		t.Errorf("body not verbatim: %s", se.Body)
	}
}

func TestExecuteFaceGuard(t *testing.T) {
	c := newTestClient(t, "http://127.0.0.1:1")
	for _, face := range []provider.Face{provider.Face("unsupported")} {
		_, err := c.Execute(context.Background(), provider.Account{AuthFile: "x"}, &provider.Request{Face: face})
		se, ok := err.(*provider.StatusError)
		if !ok {
			t.Fatalf("%s: err = %T (%v), want StatusError", face, err, err)
		}
		if se.Code != http.StatusBadRequest || !strings.Contains(se.Body, "unsupported API face") {
			t.Errorf("%s: StatusError = %d %q", face, se.Code, se.Body)
		}
	}
}

func TestLoginWithKey(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"}]}`)
	dir := t.TempDir()
	c := New(config.OpencodeGoSettings{BaseURL: gw.srv.URL}, dir)

	res, err := c.LoginWithKey(context.Background(), &stubUI{}, " oc_sk_fresh ", provider.LoginOptions{Label: "zen"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != ProviderName || res.ID != "opencode-go-zen" || res.Label != "zen" {
		t.Errorf("result = %+v", res)
	}
	if res.Email != "" || res.PlanType != ProviderName {
		t.Errorf("email/plan = %q/%q", res.Email, res.PlanType)
	}
	if res.AuthFile != filepath.Join(dir, "opencode-go-zen.json") {
		t.Errorf("auth file = %q", res.AuthFile)
	}
	auth, err := LoadAuth(res.AuthFile)
	if err != nil {
		t.Fatal(err)
	}
	if auth.APIKey != "oc_sk_fresh" || auth.Type != "opencode-go" {
		t.Errorf("persisted = %+v", auth)
	}
	var raw map[string]any
	data, _ := os.ReadFile(res.AuthFile)
	_ = json.Unmarshal(data, &raw)
	for _, field := range []string{"type", "api_key", "label", "created"} {
		if _, ok := raw[field]; !ok {
			t.Errorf("auth file missing field %q: %s", field, data)
		}
	}

	// Default label: account id and file are plain "opencode-go".
	res2, err := c.LoginWithKey(context.Background(), &stubUI{}, "oc_sk_x", provider.LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res2.ID != ProviderName || res2.AuthFile != filepath.Join(dir, "opencode-go.json") {
		t.Errorf("default-label result = %+v", res2)
	}

	// Unreachable gateway: login must fail and persist nothing.
	bad := New(config.OpencodeGoSettings{BaseURL: "http://127.0.0.1:1"}, dir)
	if _, err := bad.LoginWithKey(context.Background(), &stubUI{}, "oc_sk_y", provider.LoginOptions{Label: "nope"}); err == nil {
		t.Error("login succeeded against a dead gateway")
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-go-nope.json")); !os.IsNotExist(err) {
		t.Error("failed login must not persist an auth file")
	}
}

// TestZenModelsJoinCatalogAndRouteToPayPerTokenGate covers providers.
// opencode-go.zen_models: ids the Go plan does not carry are listed next
// to the gateway catalog, claimed by ServesModel, and proxied to the
// pay-per-token base instead of the Go base.
func TestZenModelsJoinCatalogAndRouteToPayPerTokenGate(t *testing.T) {
	goGW := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"},{"id":"muse-ember-1.0"}]}`)
	zenGW := newFakeGateway(t, `{"object":"list","data":[{"id":"muse-ember-1.0"},{"id":"claude-opus-5"}]}`)

	c := New(config.OpencodeGoSettings{
		BaseURL:    goGW.srv.URL,
		ZenBaseURL: zenGW.srv.URL,
		ZenModels:  []string{" muse-ember-1.0 ", "claude-opus-5", "muse-ember-1.0"},
	}, t.TempDir())

	models, err := c.Models(context.Background(), provider.Account{})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	for _, m := range models {
		ids[m.ID]++
	}
	// The Go catalog already carries muse-ember-1.0 here, so it is listed
	// once (Go wins) and ONLY claude-opus-5 is added from zen_models.
	if ids["glm-5.3"] != 1 || ids["muse-ember-1.0"] != 1 || ids["claude-opus-5"] != 1 {
		t.Fatalf("merged ids = %v", ids)
	}

	// A zen-only id is owned and routes to the pay-per-token gate.
	ok, err := c.ServesModel(context.Background(), "claude-opus-5")
	if err != nil || !ok {
		t.Fatalf("zen ServesModel = %v, %v; want true, nil", ok, err)
	}
	authFile := filepath.Join(t.TempDir(), "opencode-go.json")
	if err := SaveAuth(authFile, newAuth("oc_sk_live", "opencode-go")); err != nil {
		t.Fatal(err)
	}
	acct := provider.Account{ID: ProviderName, Provider: ProviderName, AuthFile: authFile}

	body := `{"model":"claude-opus-5","messages":[{"role":"user","content":"hi"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "claude-opus-5",
		Body:   []byte(body),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	zenGW.mu.Lock()
	zenSaw := string(zenGW.body)
	zenGW.mu.Unlock()
	if zenSaw != body {
		t.Errorf("zen gate body = %q, want the request body", zenSaw)
	}
	goGW.mu.Lock()
	goSaw := string(goGW.body)
	goGW.mu.Unlock()
	if goSaw != "" {
		t.Errorf("Go gate must not see pay-per-token traffic, got %q", goSaw)
	}

	// A Go-plan id keeps riding the Go gate.
	resp, err = c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "glm-5.3",
		Body:   []byte(`{"model":"glm-5.3"}`),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	goGW.mu.Lock()
	goSaw = string(goGW.body)
	goGW.mu.Unlock()
	if goSaw != `{"model":"glm-5.3"}` {
		t.Errorf("Go gate body = %q", goSaw)
	}
}

func TestLoginWithKeyReauthTargetsExistingAccount(t *testing.T) {
	gw := newFakeGateway(t, `{"object":"list","data":[{"id":"glm-5.3"}]}`)
	dir := t.TempDir()
	authPath := filepath.Join(dir, "opencode-go-primary.json")
	if err := SaveAuth(authPath, newAuth("oc_sk_old", "Tiny Corp LLM")); err != nil {
		t.Fatal(err)
	}
	c := New(config.OpencodeGoSettings{BaseURL: gw.srv.URL}, dir)
	res, err := c.LoginWithKey(context.Background(), &stubUI{}, "oc_sk_new", provider.LoginOptions{
		Label:     "Tiny Corp LLM",
		AccountID: "opencode-go-primary",
		AuthFile:  authPath,
	})
	if err != nil {
		t.Fatalf("re-auth: %v", err)
	}
	if res.ID != "opencode-go-primary" || res.AuthFile != authPath {
		t.Fatalf("res = %+v", res)
	}
	auth, err := LoadAuth(authPath)
	if err != nil || auth.APIKey != "oc_sk_new" {
		t.Fatalf("persisted = %+v, err=%v", auth, err)
	}
}

// gatedGateway serves a /models listing that can be held in flight, so a
// refresh can be caught while other callers arrive.
type gatedGateway struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits int
	hold chan struct{} // /models waits for it to close when set
	body string
}

func newGatedGateway(t *testing.T, body string) *gatedGateway {
	t.Helper()
	g := &gatedGateway{body: body}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		g.hits++
		hold := g.hold
		g.mu.Unlock()
		if hold != nil {
			<-hold
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(g.body))
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gatedGateway) holdOn(h chan struct{}) {
	g.mu.Lock()
	g.hold = h
	g.mu.Unlock()
}

// gate holds a gatedGateway's replies until release, once, however many
// times it is called (the test body and the cleanup both do).
type gate struct {
	gw   *gatedGateway
	ch   chan struct{}
	once sync.Once
}

func holdGateway(t *testing.T, gw *gatedGateway) *gate {
	t.Helper()
	g := &gate{gw: gw, ch: make(chan struct{})}
	gw.holdOn(g.ch)
	t.Cleanup(g.release) // runs before the server closes
	return g
}

func (g *gate) release() {
	g.once.Do(func() {
		g.gw.holdOn(nil)
		close(g.ch)
	})
}

func (g *gatedGateway) requests() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hits
}

// expireCatalog ages the cached listing past its TTL, as three minutes of
// traffic would.
func (c *Client) expireCatalog() {
	c.mu.Lock()
	c.catAt = time.Now().Add(-2 * catalogTTL)
	c.mu.Unlock()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestCatalogRefreshDoesNotBlockSecondCaller pins the singleflight: while
// one caller's refresh hangs on the upstream, a second caller answers from
// the previous snapshot at once (ServesModel runs on the request hot path),
// the upstream sees one request, and once it lands everyone is fresh.
func TestCatalogRefreshDoesNotBlockSecondCaller(t *testing.T) {
	gw := newGatedGateway(t, `{"data":[{"id":"glm-5.3"},{"id":"beam"}]}`)
	c := newTestClient(t, gw.srv.URL)
	if models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{}); err != nil || !fresh || len(models) != 2 {
		t.Fatalf("initial catalog = %v, fresh %v, error %v", models, fresh, err)
	}
	// Age only the snapshot content: the first refresh hangs, so the previous
	// listing (glm-5.3 alone) is what the second caller must serve.
	c.cat = &catalog{models: []provider.Model{{ID: "glm-5.3"}}, ids: map[string]bool{"glm-5.3": true}}
	c.expireCatalog()
	held := holdGateway(t, gw)

	type outcome struct {
		models []provider.Model
		fresh  bool
		err    error
	}
	first := make(chan outcome, 1)
	go func() {
		models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{})
		first <- outcome{models, fresh, err}
	}()
	waitFor(t, "the first refresh to reach the upstream", func() bool { return gw.requests() == 2 })

	start := time.Now()
	served, err := c.ServesModel(t.Context(), "glm-5.3")
	if elapsed := time.Since(start); !served || err != nil || elapsed > 500*time.Millisecond {
		t.Fatalf("second caller blocked on the refresh: served %v, err %v, %v", served, err, elapsed)
	}
	models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{})
	if err != nil || fresh || len(models) != 1 || models[0].ID != "glm-5.3" {
		t.Fatalf("in-flight snapshot = %v, fresh %v, error %v; want the previous one marked not fresh", models, fresh, err)
	}
	if got := gw.requests(); got != 2 {
		t.Fatalf("upstream saw %d requests, want one refresh shared by every caller", got)
	}

	held.release()
	select {
	case got := <-first:
		if got.err != nil || !got.fresh || len(got.models) != 2 {
			t.Fatalf("refresh outcome = %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the refreshing caller never returned")
	}
	if models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{}); err != nil || !fresh || len(models) != 2 {
		t.Fatalf("landed snapshot = %v, fresh %v, error %v", models, fresh, err)
	}
	if got := gw.requests(); got != 2 {
		t.Fatalf("a landed refresh was fetched again: %d requests", got)
	}
}

// TestCatalogColdStartSharesOneFetch: callers arriving before the first
// listing exists all wait for the one fetch rather than each failing cold.
func TestCatalogColdStartSharesOneFetch(t *testing.T) {
	gw := newGatedGateway(t, `{"data":[{"id":"glm-5.3"}]}`)
	c := newTestClient(t, gw.srv.URL)
	held := holdGateway(t, gw)

	const callers = 5
	results := make(chan error, callers)
	for range callers {
		go func() {
			models, err := c.Models(t.Context(), provider.Account{})
			if err == nil && (len(models) != 1 || models[0].ID != "glm-5.3") {
				err = fmt.Errorf("models = %v", models)
			}
			results <- err
		}()
	}
	waitFor(t, "the shared fetch to start", func() bool { return gw.requests() == 1 })
	time.Sleep(30 * time.Millisecond) // every caller queues behind the one flight
	if got := gw.requests(); got != 1 {
		t.Fatalf("cold callers started %d fetches, want one", got)
	}
	held.release()
	for range callers {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("cold caller: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("a cold caller never returned")
		}
	}
	if got := gw.requests(); got != 1 {
		t.Fatalf("upstream saw %d requests for %d cold callers", got, callers)
	}
}

// TestCatalogFailureRetriesBeforeTTL pins the failure cadence: a failed
// refresh keeps the last good listing, is not retried at once, and is
// retried after catalogFailureRetry rather than a whole TTL.
func TestCatalogFailureRetriesBeforeTTL(t *testing.T) {
	var failing atomic.Bool
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if failing.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"catalog down"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"glm-5.3"}]}`))
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv.URL)

	agePastRetry := func() {
		c.mu.Lock()
		c.catAt = c.catAt.Add(-catalogFailureRetry)
		c.mu.Unlock()
	}
	lastGood := func(step string) {
		t.Helper()
		models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{})
		if err != nil || fresh || len(models) != 1 || models[0].ID != "glm-5.3" {
			t.Fatalf("%s: models = %v, fresh %v, error %v; want the last good listing marked not fresh", step, models, fresh, err)
		}
	}

	if models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{}); err != nil || !fresh || len(models) != 1 || hits.Load() != 1 {
		t.Fatalf("initial catalog = %v, fresh %v, error %v", models, fresh, err)
	}
	c.expireCatalog()
	failing.Store(true)
	lastGood("first failure")
	if got := hits.Load(); got != 2 {
		t.Fatalf("hits = %d after the first failure, want 2", got)
	}
	lastGood("inside the retry delay")
	if got := hits.Load(); got != 2 {
		t.Fatalf("a failed refresh was retried at once: %d requests", got)
	}
	agePastRetry()
	lastGood("retry after the delay")
	if got := hits.Load(); got != 3 {
		t.Fatalf("hits = %d one retry delay later, want 3 (far less than the %v TTL)", got, catalogTTL)
	}
	agePastRetry()
	failing.Store(false)
	if models, fresh, err := c.ModelsWithFreshness(t.Context(), provider.Account{}); err != nil || !fresh || len(models) != 1 || hits.Load() != 4 {
		t.Fatalf("recovered catalog = %v, fresh %v, error %v, hits %d", models, fresh, err, hits.Load())
	}
}
