package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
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
	"github.com/imluckii/hangar/internal/provider/grok"
	"github.com/imluckii/hangar/internal/provider/opencodego"
	"github.com/imluckii/hangar/internal/server"
	"github.com/imluckii/hangar/internal/usage"
)

func parityFixture(t *testing.T, name, kind string) parityCapture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "parity", name, kind+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f parityCapture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

type parityReplay struct {
	handler      *server.Server
	calls        atomic.Int32
	modelRequest atomic.Pointer[http.Request]
	tokensSeen   sync.Map
	sink         *usage.MemorySink
	config       *config.Manager
	prov         provider.Provider
	acct         provider.Account
}

func newParityReplay(t *testing.T, name string, f parityCapture) *parityReplay {
	t.Helper()
	h := &parityReplay{sink: usage.NewMemorySink(20)}
	models := parityFixture(t, name, "models")
	var zen parityCapture
	if name == "opencode-go" {
		zen = parityFixture(t, name, "zen-models")
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := f
		switch r.URL.Path {
		case "/models":
			h.modelRequest.Store(r.Clone(r.Context()))
			reply = models
		case "/zen/models":
			reply = zen
		default:
			h.calls.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if !bytes.Equal(body, f.Request) {
				t.Errorf("native request bytes changed for %s", name)
			}
			token := r.Header.Get("Authorization")
			if token != "Bearer parity-native-token" && token != "Bearer parity-second-token" {
				t.Error("account credential missing")
			}
			h.tokensSeen.Store(token, true)
			if r.Header.Get("X-Native-Feature") != "future-value" || r.Header.Get("X-Client-Request-Id") != "caller-id" {
				t.Error("client protocol headers lost")
			}
			if r.Header.Get("Cookie") != "" || r.Header.Get("X-Hangar-Trust") != "" {
				t.Error("gateway credentials reached native endpoint")
			}
			if strings.HasSuffix(r.URL.Path, "/messages") && name == "opencode-go" && r.Header.Get("X-Api-Key") != "parity-native-token" {
				t.Error("native Anthropic key missing")
			}
		}
		provider.CopyHeaders(w.Header(), reply.Header)
		// Fixture identity scrubbing changes lengths; the transport frames bytes.
		w.Header().Del("Content-Length")
		if reply.Header.Get("Content-Type") == "" {
			w.Header()["Content-Type"] = nil
		}
		w.WriteHeader(reply.Status)
		_, _ = io.WriteString(w, reply.Body)
	}))
	t.Cleanup(up.Close)
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	acct := config.Account{ID: name + "-account", Provider: name, AuthFile: filepath.Join(cfg.DataDir, "auth.json")}
	cfg.Accounts = []config.Account{acct}
	cfg.Routing.Failover.MaxAttempts = 1
	cfg.APIKeys = []config.APIKey{{Name: "scoped", KeyHash: auth.HashKey("parity-client-key"), Accounts: []string{acct.ID}}}
	h.acct = provider.Account{ID: acct.ID, Provider: name, AuthFile: acct.AuthFile}
	switch name {
	case "codex":
		cfg.Providers.Codex.BaseURL = up.URL
		if err := codex.SaveToken(acct.AuthFile, &codex.Token{AccessToken: "parity-native-token", AccountID: "REDACTED", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		h.prov = codex.New(cfg.Providers.Codex, cfg.DataDir)
	case "grok":
		cfg.Providers.Grok.BaseURL = up.URL
		cfg.Providers.Grok.AuthFile = acct.AuthFile
		raw, _ := json.Marshal(map[string]any{grok.StoreKey(cfg.Providers.Grok.AuthURL, cfg.Providers.Grok.ClientID): map[string]any{"key": "parity-native-token", "team_id": "REDACTED", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339Nano)}})
		if err := os.WriteFile(acct.AuthFile, raw, 0600); err != nil {
			t.Fatal(err)
		}
		h.prov = grok.New(cfg.Providers.Grok, cfg.DataDir)
	case "opencode-go":
		cfg.Providers.OpencodeGo.BaseURL = up.URL
		cfg.Providers.OpencodeGo.ZenBaseURL = up.URL + "/zen"
		cfg.Providers.OpencodeGo.ZenModels = []string{"muse-ember-1.0"}
		if err := opencodego.SaveAuth(acct.AuthFile, &opencodego.Auth{Type: "opencode-go", APIKey: "parity-native-token"}); err != nil {
			t.Fatal(err)
		}
		h.prov = opencodego.New(cfg.Providers.OpencodeGo, cfg.DataDir)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := config.NewManager(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	h.config = mgr
	provs := map[string]provider.Provider{name: h.prov}
	p := pool.New(mgr, provs, logger)
	h.handler = server.New(server.Options{Config: mgr, Pool: p, Providers: provs, Logger: logger, Usage: h.sink})
	return h
}

func (h *parityReplay) request(method, path string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer parity-client-key")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Native-Feature", "future-value")
	r.Header.Set("X-Client-Request-Id", "caller-id")
	r.Header.Set("Cookie", "private-gateway-cookie")
	r.Header.Set("X-Hangar-Trust", "private-gateway-secret")
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

// Real recorded replies are replayed through the actual account client, pool,
// scope gate and server. This compares one native generation to itself, so SSE
// ids, timestamps, whitespace, comments and tool deltas must match exactly.
func TestParityNativeReplay(t *testing.T) {
	files, err := filepath.Glob("testdata/parity/*/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := filepath.Base(filepath.Dir(file))
		kind := strings.TrimSuffix(filepath.Base(file), ".json")
		if kind == "models" || kind == "zen-models" || strings.HasPrefix(kind, "usage") {
			continue
		}
		t.Run(name+"/"+kind, func(t *testing.T) {
			f := parityFixture(t, name, kind)
			h := newParityReplay(t, name, f)
			u, err := url.Parse(f.URL)
			if err != nil {
				t.Fatal(err)
			}
			endpoint := "/v1/chat/completions"
			if strings.HasSuffix(u.Path, "/responses") {
				endpoint = "/v1/responses"
			}
			if strings.HasSuffix(u.Path, "/messages") {
				endpoint = "/v1/messages"
			}
			w := h.request("POST", endpoint, f.Request)
			if w.Code != f.Status || w.Body.String() != f.Body {
				t.Fatalf("native reply changed: status %d/%d, bytes %d/%d", w.Code, f.Status, w.Body.Len(), len(f.Body))
			}
			if w.Header().Get("X-Hangar-Upstream") != "" {
				t.Fatal("gateway label leaked")
			}
			for key, want := range f.Header {
				if strings.HasPrefix(kind, "unknown-") && endpoint != "/v1/messages" && key != "Content-Type" {
					continue
				} // local policy has no upstream request id
				if key == "Content-Length" || key == "Connection" || key == "Transfer-Encoding" {
					continue
				}
				if http.CanonicalHeaderKey(key) == "X-Request-Id" {
					// The proxy owns the reply's request id; the vendor's
					// recorded value rides X-Upstream-Request-Id.
					if got := w.Header().Values("X-Upstream-Request-Id"); !reflect.DeepEqual(got, want) {
						t.Errorf("upstream request id changed: %v / %v", got, want)
					}
					if got := w.Header().Get("X-Request-Id"); !strings.HasPrefix(got, "req_") {
						t.Errorf("client request id = %q, want a server-minted req_ id", got)
					}
					continue
				}
				if got := w.Header().Values(key); !reflect.DeepEqual(got, want) {
					t.Errorf("header %s changed: %v / %v", key, got, want)
				}
			}
			if kind == "unknown-model" && h.calls.Load() != 0 {
				t.Fatal("out-of-scope model reached executor")
			}
		})
	}
}

func TestParityNativeModelEnvelopes(t *testing.T) {
	for _, name := range []string{"codex", "grok", "opencode-go"} {
		for _, endpoint := range []string{"/v1/models", "/models"} {
			t.Run(name+endpoint, func(t *testing.T) {
				f := parityFixture(t, name, "models")
				h := newParityReplay(t, name, f)
				want := f.Body
				if name == "opencode-go" {
					zen := parityFixture(t, name, "zen-models")
					entries, err := provider.CatalogModels([]byte(zen.Body), "data", "id")
					if err != nil {
						t.Fatal(err)
					}
					body, err := provider.EditModelList([]byte(want), "data", func(raw []json.RawMessage) []json.RawMessage {
						for _, entry := range entries {
							if entry.ID == "muse-ember-1.0" {
								raw = append(raw, entry.Raw)
							}
						}
						return raw
					})
					if err != nil {
						t.Fatal(err)
					}
					want = string(body)
				}
				w := h.request("GET", endpoint, nil)
				if w.Code != 200 || w.Body.String() != want {
					t.Fatalf("native model envelope changed: %d, %d/%d bytes", w.Code, w.Body.Len(), len(want))
				}
				if w.Header().Get("Etag") != f.Header.Get("Etag") {
					t.Error("native catalog etag lost")
				}
			})
		}
	}
}

func TestParityNativeModelNegotiation(t *testing.T) {
	for _, name := range []string{"codex", "grok", "opencode-go"} {
		for _, endpoint := range []string{"/models", "/v1/models"} {
			t.Run(name+endpoint, func(t *testing.T) {
				f := parityFixture(t, name, "models")
				h := newParityReplay(t, name, f)
				query := "limit=2&after_id=native-id"
				if name == "codex" {
					query = "client_version=parity-version&future=value"
				}
				r := httptest.NewRequest("GET", endpoint+"?"+query, nil)
				r.Header.Set("X-Api-Key", "parity-client-key")
				r.Header.Set("Anthropic-Version", "caller-version")
				r.Header.Set("X-Grok-Client-Version", "caller-version")
				w := httptest.NewRecorder()
				h.handler.ServeHTTP(w, r)
				up := h.modelRequest.Load()
				if w.Code != 200 || up == nil {
					t.Fatalf("native model negotiation failed: %d", w.Code)
				}
				want, _ := url.ParseQuery(query)
				if !reflect.DeepEqual(up.URL.Query(), want) || up.Header.Get("Anthropic-Version") != "caller-version" {
					t.Fatal("catalog query or protocol version changed")
				}
				if up.Header.Get("X-Api-Key") != "" || up.Header.Get("Authorization") == "Bearer parity-client-key" {
					t.Fatal("consumer credential leaked into catalog request")
				}
				if name == "grok" && up.Header.Get("X-Grok-Client-Version") != "caller-version" {
					t.Fatal("caller Grok version overwritten")
				}
			})
		}
	}
}

// These edge conditions are scripted around recorded bodies; they are not
// claims that a live vendor returned a 202 or omitted Content-Type today.
func TestParityNativeReplyHeadContract(t *testing.T) {
	for _, name := range []string{"codex", "grok", "opencode-go"} {
		t.Run(name, func(t *testing.T) {
			f := parityFixture(t, name, "stream")
			f.Status = http.StatusAccepted
			f.Header.Del("Content-Type")
			h := newParityReplay(t, name, f)
			endpoint := "/v1/chat/completions"
			if name == "codex" {
				endpoint = "/v1/responses"
			}
			w := h.request("POST", endpoint, f.Request)
			if w.Code != f.Status || w.Body.String() != f.Body || w.Header().Get("Content-Type") != "" {
				t.Fatal("native reply status, absent content type, or stream bytes changed")
			}
		})
	}
}

func TestParityGoModelReplyHeadContract(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotModified} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			goModels := parityFixture(t, "opencode-go", "models")
			zenModels := parityFixture(t, "opencode-go", "zen-models")
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/zen/models" {
					_, _ = io.WriteString(w, zenModels.Body)
					return
				}
				w.Header().Set("Etag", `"native-catalog"`)
				w.WriteHeader(status)
				if status == http.StatusOK {
					_, _ = io.WriteString(w, goModels.Body)
				}
			}))
			t.Cleanup(up.Close)
			p := opencodego.New(config.OpencodeGoSettings{BaseURL: up.URL, ZenBaseURL: up.URL + "/zen", ZenModels: []string{"muse-ember-1.0"}}, t.TempDir())
			out, err := p.ListModels(context.Background(), provider.Account{}, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Body.Close()
			body, err := io.ReadAll(out.Body)
			if err != nil || out.StatusCode != status {
				t.Fatalf("native catalog status changed: %d, err %v", out.StatusCode, err)
			}
			if status == http.StatusOK {
				if out.Header.Get("Etag") != "" || !bytes.Contains(body, []byte(`"id":"muse-ember-1.0"`)) {
					t.Fatal("composed catalog retained invalid entity tag or lost Zen addition")
				}
			} else if len(body) != 0 || out.Header.Get("Etag") != `"native-catalog"` {
				t.Fatal("native conditional model response changed")
			}
		})
	}
}

func TestParityNativeModelVisibilityKeepsEntries(t *testing.T) {
	for _, name := range []string{"codex", "grok"} {
		t.Run(name, func(t *testing.T) {
			f := parityFixture(t, name, "models")
			h := newParityReplay(t, name, f)
			field, idField := "data", "id"
			if name == "codex" {
				field, idField = "models", "slug"
			}
			entries, err := provider.CatalogModels([]byte(f.Body), field, idField)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.config.Edit(func(c *config.Config) { c.Models = &config.Models{Hidden: []string{name + "/" + entries[0].ID}} }); err != nil {
				t.Fatal(err)
			}
			w := h.request("GET", "/v1/models", nil)
			got, err := provider.CatalogModels(w.Body.Bytes(), field, idField)
			if err != nil {
				t.Fatal(err)
			}
			if w.Code != 200 || !reflect.DeepEqual(got, entries[1:]) {
				t.Fatal("visibility changed a surviving native entry or order")
			}
			if w.Header().Get("Etag") != "" {
				t.Fatal("filtered catalog reused the vendor's entity tag")
			}
		})
	}
}

func TestParityTwoAccountsKeepNativeReply(t *testing.T) {
	for _, name := range []string{"codex", "grok", "opencode-go"} {
		t.Run(name, func(t *testing.T) {
			f := parityFixture(t, name, "stream")
			h := newParityReplay(t, name, f)
			secondAuth := filepath.Join(t.TempDir(), "second-auth.json")
			raw, err := os.ReadFile(h.acct.AuthFile)
			if err != nil {
				t.Fatal(err)
			}
			raw = bytes.ReplaceAll(raw, []byte("parity-native-token"), []byte("parity-second-token"))
			if err := os.WriteFile(secondAuth, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := h.config.Edit(func(c *config.Config) {
				second := c.Accounts[0]
				second.ID = "second"
				second.AuthFile = secondAuth
				c.Accounts = append(c.Accounts, second)
				c.APIKeys[0].Accounts = nil
				c.Routing.Strategy = config.StrategyRoundRobin
				c.Routing.SessionAffinity = false
			}); err != nil {
				t.Fatal(err)
			}
			endpoint := "/v1/chat/completions"
			if name == "codex" {
				endpoint = "/v1/responses"
			}
			for range 2 {
				w := h.request("POST", endpoint, f.Request)
				if w.Code != f.Status || w.Body.String() != f.Body {
					t.Fatal("account selection changed native reply")
				}
			}
			events := h.sink.Snapshot()
			if len(events) != 2 || events[0].AccountID == events[1].AccountID {
				t.Fatalf("two serving accounts not exercised: %+v", events)
			}
			for _, token := range []string{"Bearer parity-native-token", "Bearer parity-second-token"} {
				if _, ok := h.tokensSeen.Load(token); !ok {
					t.Fatal("selected account's distinct credential did not reach the vendor")
				}
			}
		})
	}
}
