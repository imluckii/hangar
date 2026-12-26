package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/codex"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

// M17 routing: the pool is model-blind, so the server scopes /v1 face
// requests by provider. glm-5.3 (opencode-go only) must route to the
// opencode-go gateway; gpt-5.5 (served by BOTH codex and the gateway)
// must stay on codex; a model no catalog serves is refused locally once
// every catalog has answered, and only falls back while one cannot.

const goChatSSE = "data: " + `{"id":"c1","object":"chat.completion.chunk","model":"glm-5.3","choices":[{"index":0,"delta":{"role":"assistant","content":"Hola."},"finish_reason":null}]}` + "\n\n" +
	"data: " + `{"id":"c1","object":"chat.completion.chunk","model":"glm-5.3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}` + "\n\n" +
	"data: [DONE]\n\n"

const goMessagesSSE = "event: message_start\n" +
	`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"glm-5.3","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hola."}}` + "\n\n" +
	"event: message_stop\n" +
	`data: {"type":"message_stop"}` + "\n\n"

// The fake gateway's catalog: glm-5.3 + claude-opus-5-5 are opencode-go
// only; gpt-5.5 exists on both (must stay codex); gpt-6.1-sol is listed by
// the gateway alone (a stale codex seed must not claim it).
const goCatalog = `{"object":"list","data":[{"id":"glm-5.3"},{"id":"claude-opus-5-5"},{"id":"gpt-6.1-sol"},{"id":"gpt-5.5"}]}`

// fakeGoGateway is the opencode-go upstream: public /models (switchable
// to fail), recorded /chat/completions, /responses and /messages bodies.
type fakeGoGateway struct {
	srv          *httptest.Server
	mu           sync.Mutex
	attempts     int
	catalogs     int
	auth         string
	session      string
	seenBody     string
	responses    int
	seenResponse string
	messages     int
	seenMessage  string
	catalogDown  atomic.Bool
}

func newFakeGoGateway(t *testing.T) *fakeGoGateway {
	t.Helper()
	f := &fakeGoGateway{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.catalogs++
		down := f.catalogDown.Load()
		f.mu.Unlock()
		if down {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"catalog unavailable"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(goCatalog))
	})
	record := func(counter *int, seen *string, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		*counter++
		f.auth = r.Header.Get("Authorization")
		f.session = r.Header.Get("x-opencode-session")
		*seen = string(body)
		f.mu.Unlock()
	}
	mux.HandleFunc("POST /responses", func(w http.ResponseWriter, r *http.Request) {
		record(&f.responses, &f.seenResponse, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(goChatSSE))
	})
	mux.HandleFunc("POST /messages", func(w http.ResponseWriter, r *http.Request) {
		record(&f.messages, &f.seenMessage, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(goMessagesSSE))
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		record(&f.attempts, &f.seenBody, r)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(goChatSSE))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// counts returns the gateway's chat attempts and catalog reads.
func (f *fakeGoGateway) counts() (chats, responses, messages, catalogs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts, f.responses, f.messages, f.catalogs
}

// seen returns the body the gateway last received on each face.
func (f *fakeGoGateway) seen() (chat, responses, messages string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seenBody, f.seenResponse, f.seenMessage
}

type routingHarness struct {
	srv   *httptest.Server
	codex *fakeUpstream
	goAPI *fakeGoGateway
	pool  *pool.Pool
	sink  *usage.MemorySink
}

// newRoutingHarness builds the two-provider fleet: codex account "a"
// (label sorts first, so unscoped fill-first picks it) plus an enabled
// opencode-go account, with the ownership hooks wired like serve.go does.
func newRoutingHarness(t *testing.T, mutate func(*config.Config)) *routingHarness {
	t.Helper()
	codexAPI := newFakeUpstream(t)
	goAPI := newFakeGoGateway(t)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")

	cfg := config.Default()
	cfg.Server.Bind = "127.0.0.1:0"
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{
		{ID: "a", Provider: "codex", Label: "a-codex", AuthFile: filepath.Join(dataDir, "codex-a.json")},
		{ID: "opencode-go", Provider: "opencode-go", Label: "z-go", AuthFile: filepath.Join(dataDir, "opencode-go.json")},
	}
	cfg.Providers.Codex.BaseURL = codexAPI.srv.URL
	cfg.Providers.Codex.AuthBaseURL = codexAPI.srv.URL
	cfg.Providers.OpencodeGo.BaseURL = goAPI.srv.URL
	if mutate != nil {
		mutate(cfg)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range cfg.Accounts {
		acct := cfg.Accounts[i]
		if acct.Provider != "codex" {
			continue
		}
		if err := codex.SaveToken(acct.AuthFile, &codex.Token{
			AccessToken:  "tok-" + acct.ID,
			RefreshToken: "refresh-" + acct.ID,
			AccountID:    "acct_" + acct.ID,
			Email:        acct.ID + "@hangar.dev",
			ExpiresAt:    time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := opencodego.SaveAuth(cfg.Accounts[1].AuthFile, &opencodego.Auth{
		Type: "opencode-go", APIKey: "oc_sk_test", Label: "z-go", Created: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	codexClient := codex.New(cfg.Providers.Codex, cfg.DataDir)
	goClient := opencodego.New(cfg.Providers.OpencodeGo, cfg.DataDir)
	providers := map[string]provider.Provider{
		"codex":       codexClient,
		"opencode-go": goClient,
	}
	p := pool.New(mgr, providers, logger)
	sink := usage.NewMemorySink(100)
	s := server.New(server.Options{
		Config:                mgr,
		Pool:                  p,
		Providers:             providers,
		Version:               "test-m17",
		Logger:                logger,
		Usage:                 usage.Sink(sink),
		CodexServesModel:      codexClient.ServesModel,
		OpencodeGoServesModel: goClient.ServesModel,
	})
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return &routingHarness{srv: hs, codex: codexAPI, goAPI: goAPI, pool: p, sink: sink}
}

// post returns status, body and the recorded provider of one
// proxied request.
func (h *routingHarness) post(t *testing.T, path, body string) (int, string, string) {
	t.Helper()
	resp, err := http.Post(h.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	events := h.sink.Snapshot()
	upstream := ""
	if len(events) > 0 {
		upstream = events[len(events)-1].Provider
	}
	return resp.StatusCode, string(buf), upstream
}

func TestChatOpencodeGoOwnedModelScopesThere(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`)
	if code != 200 || !strings.Contains(body, "Hola.") {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go", upstream)
	}
	h.goAPI.mu.Lock()
	auth, session := h.goAPI.auth, h.goAPI.session
	h.goAPI.mu.Unlock()
	if auth != "Bearer oc_sk_test" {
		t.Errorf("gateway auth = %q", auth)
	}
	if len(session) != 36 {
		t.Errorf("x-opencode-session = %q, want a UUID v4", session)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Errorf("codex attempts = %d, want 0", got)
	}
	// Usage row is provider-tagged for the opencode-go account.
	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].Provider != "opencode-go" || events[0].AccountID != "opencode-go" {
		t.Errorf("usage events = %+v", events)
	}
}

func TestChatModelServedByBothStaysCodex(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, _, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 {
		t.Fatal("request failed")
	}
	if upstream != "codex" {
		t.Fatalf("recorded provider = %q, want codex (model exists on both)", upstream)
	}
	if chats, _, _, _ := h.goAPI.counts(); chats != 0 {
		t.Errorf("gateway attempts = %d, want 0", chats)
	}
}

// TestChatGatewayOnlySlugIsNotHeldByTheCodexSeed: the codex ownership seed
// is a bootstrap, not a claim. gpt-6.1-sol is in the built-in seed but not
// in codex's live listing, and the gateway lists it: the gateway owns it.
func TestChatGatewayOnlySlugIsNotHeldByTheCodexSeed(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"gpt-6.1-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go (the only live listing that has it)", upstream)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Errorf("codex attempts = %d, want 0", got)
	}
}

func TestResponsesFaceRoutesToNativeOwner(t *testing.T) {
	h := newRoutingHarness(t, nil)
	// A gateway-only model uses its native Responses endpoint.
	code, body, upstream := h.post(t, "/v1/responses",
		`{"model":"glm-5.3","stream":true,"input":"hello"}`)
	if code != 200 {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go", upstream)
	}

	// And the dual-owned slug behaves exactly as before.
	code, _, upstream = h.post(t, "/v1/responses",
		`{"model":"gpt-5.5","stream":true,"input":"hello"}`)
	if code != 200 || upstream != "codex" {
		t.Fatalf("gpt-5.5 over responses: code=%d upstream=%q", code, upstream)
	}
}

// TestQualifiedModelRoutesToNamedProvider: "provider/id" is the client
// resolving the ambiguity itself. The named provider executes, the body
// it receives carries the bare id and nothing else changed, and no other
// provider is dialled, on every face.
func TestQualifiedModelRoutesToNamedProvider(t *testing.T) {
	h := newRoutingHarness(t, nil)

	// opencode-go/glm-5.3 over chat: the gateway, with the bare id and the
	// client's own spacing and member order byte-for-byte.
	const chatBody = `{ "stream":true , "model" : "opencode-go/glm-5.3", "metadata":{"note":"opencode-go/glm-5.3"}, "messages":[{"role":"user","content":"hola"}] }`
	code, body, upstream := h.post(t, "/v1/chat/completions", chatBody)
	if code != 200 || !strings.Contains(body, "Hola.") {
		t.Fatalf("code=%d body=%s", code, body)
	}
	if upstream != "opencode-go" {
		t.Fatalf("recorded provider = %q, want opencode-go", upstream)
	}
	seen, _, _ := h.goAPI.seen()
	if want := strings.Replace(chatBody, `"model" : "opencode-go/glm-5.3"`, `"model" : "glm-5.3"`, 1); seen != want {
		t.Fatalf("forwarded body changed beyond the model value:\n got %s\nwant %s", seen, want)
	}
	events := h.sink.Snapshot()
	if len(events) != 1 || events[0].Provider != "opencode-go" || events[0].Model != "glm-5.3" {
		t.Errorf("usage events = %+v", events)
	}

	// The same over the native Responses face.
	code, _, upstream = h.post(t, "/v1/responses", `{"model":"opencode-go/glm-5.3","stream":true,"input":"hello"}`)
	if code != 200 || upstream != "opencode-go" {
		t.Fatalf("qualified responses: code=%d upstream=%q", code, upstream)
	}
	if _, seenResponses, _ := h.goAPI.seen(); !strings.Contains(seenResponses, `"model":"glm-5.3"`) || strings.Contains(seenResponses, "opencode-go/") {
		t.Fatalf("responses body model = %s", seenResponses)
	}

	// And over the anthropic face.
	resp, messagesBody := postMessages(t, h.srv.URL, `{"model":"opencode-go/glm-5.3","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"salut"}]}`, nil)
	if resp.StatusCode != 200 || !strings.Contains(messagesBody, "message_stop") {
		t.Fatalf("qualified messages: %d %s", resp.StatusCode, messagesBody)
	}
	events = h.sink.Snapshot()
	if events[len(events)-1].Provider != "opencode-go" || events[len(events)-1].Model != "glm-5.3" {
		t.Errorf("messages usage event = %+v", events[len(events)-1])
	}
	if _, _, seenMessages := h.goAPI.seen(); !strings.Contains(seenMessages, `"model":"glm-5.3"`) {
		t.Fatalf("messages body model = %s", seenMessages)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats != 1 || responses != 1 || messages != 1 {
		t.Fatalf("gateway calls chat=%d responses=%d messages=%d", chats, responses, messages)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}

	// The other direction: codex/gpt-5.5 reaches codex as gpt-5.5.
	code, _, upstream = h.post(t, "/v1/chat/completions", `{"model":"codex/gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || upstream != "codex" {
		t.Fatalf("qualified codex: code=%d upstream=%q", code, upstream)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 1 {
		t.Fatalf("codex attempts = %d, want 1", got)
	}
	h.codex.mu.Lock()
	sent := h.codex.seen["model"]
	h.codex.mu.Unlock()
	if sent != "gpt-5.5" {
		t.Fatalf("codex received model %v, want the bare id", sent)
	}

	// The explicit global form names the bare id too.
	code, _, upstream = h.post(t, "/v1/chat/completions", `{"model":"*/gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || upstream != "codex" {
		t.Fatalf("global selector: code=%d upstream=%q", code, upstream)
	}
	h.codex.mu.Lock()
	sent = h.codex.seen["model"]
	h.codex.mu.Unlock()
	if sent != "gpt-5.5" {
		t.Fatalf("codex received model %v for the global form, want the bare id", sent)
	}
}

// TestQualifiedProviderWithoutFaceIsRefused: a named provider that cannot
// serve the face explains so, and nothing is dialled.
func TestQualifiedProviderWithoutFaceIsRefused(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, _ := h.post(t, "/v1/responses", `{"model":"codex/gpt-5.5","input":"hi"}`)
	if code != 200 {
		t.Fatalf("codex serves responses: %d %s", code, body)
	}
	before := h.codex.attemptsFor("tok-a")
	code, body, _ = h.post(t, "/v1/chat/completions", `{"model":"claude/claude-opus-5-5","messages":[{"role":"user","content":"x"}]}`)
	if code != 404 || !strings.Contains(body, "model 'claude/claude-opus-5-5' is not served by any configured provider") || !strings.Contains(body, `"model_not_served"`) {
		t.Fatalf("provider without an account = %d %s", code, body)
	}
	if got := h.codex.attemptsFor("tok-a"); got != before {
		t.Fatalf("codex attempts moved %d -> %d", before, got)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats+responses+messages != 0 {
		t.Fatalf("gateway attempts = %d/%d/%d, want 0", chats, responses, messages)
	}
}

// TestQualifiedHiddenModelIsRefused: the hidden gate is checked for the
// (provider, id) row the request names, qualified or bare.
func TestQualifiedHiddenModelIsRefused(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"opencode-go/glm-5.3"}}
	})
	for _, tc := range []struct {
		name, face, model string
	}{
		{"qualified chat", "/v1/chat/completions", "opencode-go/glm-5.3"},
		{"qualified responses", "/v1/responses", "opencode-go/glm-5.3"},
		{"bare chat", "/v1/chat/completions", "glm-5.3"},
	} {
		code, body, _ := h.post(t, tc.face, `{"model":"`+tc.model+`","stream":true,"messages":[{"role":"user","content":"x"}]}`)
		if code != 404 || !strings.Contains(body, "model '"+tc.model+"' is hidden") {
			t.Errorf("%s: %d %s, want 404 model is hidden", tc.name, code, body)
		}
	}
	resp, messagesBody := postMessages(t, h.srv.URL, `{"model":"opencode-go/glm-5.3","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, nil)
	if resp.StatusCode != 404 || !strings.Contains(messagesBody, "model 'opencode-go/glm-5.3' is hidden") || !strings.Contains(messagesBody, "not_found_error") {
		t.Errorf("qualified messages: %d %s", resp.StatusCode, messagesBody)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats+responses+messages != 0 {
		t.Fatalf("a hidden qualified model reached the gateway: %d/%d/%d", chats, responses, messages)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}
}

// TestQualifiedHiddenRowLeavesOtherOwnerVisible: hiding one provider's row
// for a colliding id does not block the id on its other owner.
func TestQualifiedHiddenRowLeavesOtherOwnerVisible(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"opencode-go/gpt-5.5"}}
	})
	code, body, upstream := h.post(t, "/v1/chat/completions", `{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 200 || upstream != "codex" {
		t.Fatalf("visible owner = %d %s upstream=%q, want codex", code, body, upstream)
	}
	code, body, _ = h.post(t, "/v1/chat/completions", `{"model":"opencode-go/gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != 404 || !strings.Contains(body, "model 'opencode-go/gpt-5.5' is hidden") {
		t.Fatalf("hidden qualified row = %d %s", code, body)
	}
}

// TestUnknownProviderPrefixIsRefusedLocally: "nope/x" is a bare id by the
// selector grammar (the first segment is not a provider), and no catalog
// lists it. Every catalog answered, so the gateway refuses it itself.
func TestUnknownProviderPrefixIsRefusedLocally(t *testing.T) {
	h := newRoutingHarness(t, nil)
	code, body, _ := h.post(t, "/v1/chat/completions",
		`{"model":"nope/x","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	if code != 404 || !strings.Contains(body, "model 'nope/x' is not served by any configured provider") || !strings.Contains(body, `"model_not_served"`) {
		t.Fatalf("unknown prefix = %d %s", code, body)
	}
	// A known provider with no id behind it names nothing either.
	code, body, _ = h.post(t, "/v1/chat/completions", `{"model":"codex/","messages":[{"role":"user","content":"x"}]}`)
	if code != 404 || !strings.Contains(body, "not served by any configured provider") {
		t.Fatalf("empty qualified id = %d %s", code, body)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats+responses+messages != 0 {
		t.Fatalf("gateway attempts = %d/%d/%d, want 0", chats, responses, messages)
	}
}

// TestUnknownModelIsRefusedLocally: with every catalog healthy, an id no
// catalog lists is the gateway's own 404, not codex's provider-agnostic
// 400. The usage row records the refusal with no account and no attempt.
func TestUnknownModelIsRefusedLocally(t *testing.T) {
	h := newRoutingHarness(t, nil)
	before := len(h.sink.Snapshot())
	code, body, _ := h.post(t, "/v1/chat/completions",
		`{"model":"mystery-9","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	if code != 404 || !strings.Contains(body, "not served by any configured provider") {
		t.Fatalf("unknown model = %d %s, want 404 model_not_served", code, body)
	}
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Error.Type != "invalid_request_error" || doc.Error.Code != "model_not_served" || doc.Error.Message != "model 'mystery-9' is not served by any configured provider" {
		t.Errorf("error doc = %+v", doc.Error)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats+responses+messages != 0 {
		t.Fatalf("gateway attempts = %d/%d/%d, want 0", chats, responses, messages)
	}
	events := h.sink.Snapshot()
	if len(events) != before+1 || events[before].Model != "mystery-9" || events[before].Attempts != 0 || events[before].Provider != "" {
		t.Fatalf("usage events = %+v", events[before:])
	}

	// The same refusal on the other faces, in their own error shape.
	resp, messagesBody := postMessages(t, h.srv.URL, `{"model":"mystery-9","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, nil)
	if resp.StatusCode != 404 || !strings.Contains(messagesBody, "not served by any configured provider") || !strings.Contains(messagesBody, "not_found_error") {
		t.Errorf("messages unknown model = %d %s", resp.StatusCode, messagesBody)
	}
	code, body, _ = h.post(t, "/v1/responses", `{"model":"mystery-9","input":"x"}`)
	if code != 404 || !strings.Contains(body, "not served by any configured provider") {
		t.Errorf("responses unknown model = %d %s", code, body)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}
}

// TestUnknownModelFallsBackWhileCatalogDown: a catalog that cannot be read
// is not evidence. While one is down the model-blind built-in fallback
// stays, so a model that is merely unverifiable right now is not refused.
func TestUnknownModelFallsBackWhileCatalogDown(t *testing.T) {
	h := newRoutingHarness(t, nil)
	h.goAPI.catalogDown.Store(true)
	code, body, upstream := h.post(t, "/v1/chat/completions",
		`{"model":"mystery-9","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	if code != 200 {
		t.Fatalf("catalog-down chat = %d %s, want the builtin fallback", code, body)
	}
	if upstream != "codex" {
		t.Fatalf("recorded provider = %q, want codex (unscoped)", upstream)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 1 {
		t.Fatalf("codex attempts = %d, want 1", got)
	}
	if chats, responses, messages, _ := h.goAPI.counts(); chats+responses+messages != 0 {
		t.Fatalf("gateway attempts = %d/%d/%d, want 0", chats, responses, messages)
	}
}

// TestScopedPausedAccountAnswers503: a key scoped only to a paused account
// hears that the account is paused, on chat and on the listing alike,
// instead of a 404 that reads like an unknown model.
func TestScopedPausedAccountAnswers503(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		off := false
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "b",
			Provider: "codex",
			Label:    "b-codex",
			AuthFile: filepath.Join(c.DataDir, "codex-b.json"),
			Enabled:  &off,
		})
		c.APIKeys = []config.APIKey{{
			Name:     "b-only",
			KeyHash:  auth.HashKey("hk-b"),
			Accounts: []string{"b"},
		}}
	})
	do := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer hk-b")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		buf, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(buf)
	}
	code, body := do("POST", "/v1/chat/completions", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`)
	if code != 503 || !strings.Contains(body, "account b is paused") {
		t.Fatalf("paused chat = %d %s, want 503 naming the paused account", code, body)
	}
	code, body = do("GET", "/v1/models", "")
	if code != 503 || !strings.Contains(body, "account b is paused") {
		t.Fatalf("paused listing = %d %s, want 503 naming the paused account", code, body)
	}
	code, body = do("GET", "/models?client_version=0.159.0", "")
	if code != 503 || !strings.Contains(body, "account b is paused") {
		t.Fatalf("paused codex-dialect listing = %d %s", code, body)
	}
	resp, messagesBody := postMessages(t, h.srv.URL, `{"model":"gpt-5.5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`, map[string]string{"x-api-key": "hk-b"})
	if resp.StatusCode != 503 || !strings.Contains(messagesBody, "account b is paused") {
		t.Fatalf("paused messages = %d %s", resp.StatusCode, messagesBody)
	}
	if got := h.codex.attemptsFor("tok-b"); got != 0 {
		t.Fatalf("paused account saw %d attempts", got)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("out-of-scope account saw %d attempts", got)
	}
}

func TestDisabledGatewayAccountIsNotProbed(t *testing.T) {
	// With no eligible opencode-go account the gateway must not be asked
	// for its catalog, so its listing cannot claim the model. Nothing else
	// serves glm-5.3 and every remaining catalog answered: a local 404,
	// not a trip through a provider that never listed it.
	h := newRoutingHarness(t, func(c *config.Config) {
		off := false
		c.Accounts[1].Enabled = &off
	})
	code, body, _ := h.post(t, "/v1/chat/completions",
		`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`)
	if code != http.StatusNotFound || !strings.Contains(body, "model 'glm-5.3' is not served by any configured provider") {
		t.Fatalf("disabled gateway chat = %d %s, want a local 404", code, body)
	}
	if chats, responses, messages, catalogs := h.goAPI.counts(); catalogs != 0 || chats+responses+messages != 0 {
		t.Fatalf("gateway catalogs=%d attempts=%d/%d/%d, want 0", catalogs, chats, responses, messages)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("codex attempts = %d, want 0", got)
	}
}

// TestScopedDuplicateBuiltinsExecuteOnTheScopedAccount: two built-in
// accounts of one provider are duplicate claims. A consumer key scoped to
// the second must execute there and never touch the first.
func TestScopedDuplicateBuiltinsExecuteOnTheScopedAccount(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.Accounts = append(c.Accounts, config.Account{
			ID:       "b",
			Provider: "codex",
			Label:    "a-codex-2",
			AuthFile: filepath.Join(c.DataDir, "codex-b.json"),
		})
		c.APIKeys = []config.APIKey{{
			Name:     "b-only",
			KeyHash:  auth.HashKey("hk-b"),
			Accounts: []string{"b"},
		}}
	})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer hk-b")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scoped chat = %d %s", resp.StatusCode, buf)
	}
	if got := h.codex.attemptsFor("tok-b"); got != 1 {
		t.Fatalf("scoped account attempts = %d, want 1", got)
	}
	if got := h.codex.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("sibling account attempts = %d, want 0", got)
	}
}

func TestKeyScopeExcludingProviderUsesNativeError(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{
			Name:     "codex-only",
			KeyHash:  auth.HashKey("hk-codex"),
			Accounts: []string{"a"},
		}}
	})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.3","stream":true,"messages":[{"role":"user","content":"hola"}]}`))
	req.Header.Set("Authorization", "Bearer hk-codex")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("code=%d body=%s, want native 400", resp.StatusCode, buf)
	}
	if !strings.Contains(string(buf), "model_not_found") {
		t.Errorf("body should name the scope problem: %s", buf)
	}
}

func TestModelsMergedAcrossProviders(t *testing.T) {
	h := newRoutingHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Slug    string `json:"slug"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Object != "list" {
		t.Fatalf("object = %q", out.Object)
	}
	byID := map[string]string{}
	for _, m := range out.Data {
		if m.ID == "" {
			m.ID = m.Slug
		}
		if _, dup := byID[m.ID]; dup {
			t.Errorf("duplicate id %q in merged listing", m.ID)
		}
		byID[m.ID] = m.OwnedBy
	}
	if byID["glm-5.3"] != "" {
		t.Errorf("glm-5.3 owned_by = %q", byID["glm-5.3"])
	}
	if byID["claude-opus-5-5"] != "" {
		t.Errorf("claude-opus-5-5 owned_by = %q", byID["claude-opus-5-5"])
	}
	if byID["gpt-5.5"] != "" {
		t.Errorf("collision gpt-5.5 owned_by = %q, want hangar/codex", byID["gpt-5.5"])
	}
	if _, ok := byID["gpt-6.1-sol"]; !ok {
		// codex's live listing (fake: gpt-5.5 only) ∪ gateway listing —
		// the gateway contributes it.
		t.Errorf("gpt-6.1-sol missing from merged listing: %v", byID)
	}
}

func TestModelsKeyScopeRestrictsProviders(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{
			Name:     "codex-only",
			KeyHash:  auth.HashKey("hk-codex"),
			Accounts: []string{"a"},
		}}
	})
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer hk-codex")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Models) != 1 || out.Models[0].Slug != "gpt-5.5" {
		t.Fatalf("scoped native listing = %+v", out)
	}

}

func TestModelsCodexShapeStaysCodexOnly(t *testing.T) {
	h := newRoutingHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/models?client_version=0.159.0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var codexShape struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&codexShape); err != nil {
		t.Fatal(err)
	}
	if len(codexShape.Models) != 1 || codexShape.Models[0].Slug != "gpt-5.5" {
		t.Errorf("codex shape = %+v, want exactly the codex listing", codexShape.Models)
	}
}
