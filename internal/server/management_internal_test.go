package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestMgmtCallAllowedWhitelist(t *testing.T) {
	cases := []struct {
		method, url string
		allowed     bool
	}{
		// The five usage endpoints, each with its one legitimate method.
		{"GET", "https://chatgpt.com/backend-api/wham/usage", true},
		{"GET", "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits", true},
		{"POST", "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume", true},
		{"GET", "https://api.anthropic.com/api/oauth/usage", true},
		{"GET", "https://cli-chat-proxy.grok.com/v1/billing?format=credits", true},
		{"POST", "https://cli-chat-proxy.grok.com/v1/billing?format=credits", false},
		{"GET", "https://cli-chat-proxy.grok.com/v1/billing", false},
		{"GET", "https://cli-chat-proxy.grok.com/v1/billing?format=credits&extra=1", false},
		{"GET", "https://cli-chat-proxy.grok.com/v1/models", false},
		{"GET", "http://cli-chat-proxy.grok.com/v1/billing?format=credits", false},
		{"GET", "https://cli-chat-proxy.grok.com.evil.example/v1/billing?format=credits", false},

		// Wrong method on a whitelisted URL.
		{"POST", "https://chatgpt.com/backend-api/wham/usage", false},
		{"GET", "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume", false},
		{"POST", "https://api.anthropic.com/api/oauth/usage", false},

		// Same origin, anything but the exact path.
		{"GET", "https://chatgpt.com/backend-api/wham/usage/extra", false},
		{"GET", "https://chatgpt.com/backend-api/wham/usage/", false},
		{"GET", "https://chatgpt.com/backend-api/wham/rate-limit-reset-creditsX", false},
		{"GET", "https://chatgpt.com/backend-api/wham", false},
		{"GET", "https://api.anthropic.com/api/oauth/usage/extra", false},

		// Query surprises.
		{"GET", "https://chatgpt.com/backend-api/wham/usage?x=1", false},
		{"GET", "https://api.anthropic.com/api/oauth/usage?redirect=https://evil.example", false},

		// Scheme + host tricks.
		{"GET", "http://chatgpt.com/backend-api/wham/usage", false},
		{"GET", "https://chatgpt.com.evil.example/backend-api/wham/usage", false},
		{"GET", "https://evil.chatgpt.com/backend-api/wham/usage", false},
		{"GET", "https://evil.example/steal", false},
		{"GET", "", false},
		{"", "https://chatgpt.com/backend-api/wham/usage", false},
		// The predicate speaks canonical methods; the handler uppercases.
		{"get", "https://chatgpt.com/backend-api/wham/usage", false},
	}
	for _, tc := range cases {
		if got := mgmtCallAllowed(tc.method, tc.url); got != tc.allowed {
			t.Errorf("mgmtCallAllowed(%q, %q) = %v, want %v", tc.method, tc.url, got, tc.allowed)
		}
	}
}

func TestMgmtDecodePayload(t *testing.T) {
	// Object spelling passes through byte-for-byte.
	b, err := decodeMgmtPayload(json.RawMessage(`{"credit_id":"c1"}`))
	if err != nil || string(b) != `{"credit_id":"c1"}` {
		t.Errorf("object payload = %q, %v", b, err)
	}
	// cliproxy clients send the body as a JSON-encoded string; unwrap it.
	b, err = decodeMgmtPayload(json.RawMessage(`"{\"credit_id\":\"c1\"}"`))
	if err != nil || string(b) != `{"credit_id":"c1"}` {
		t.Errorf("string payload = %q, %v", b, err)
	}
	// Absent / null -> no body.
	if b, err = decodeMgmtPayload(nil); err != nil || b != nil {
		t.Errorf("nil payload = %q, %v", b, err)
	}
	if b, err = decodeMgmtPayload(json.RawMessage(`null`)); err != nil || b != nil {
		t.Errorf("null payload = %q, %v", b, err)
	}
	// Invalid JSON is an error, never a silent forward.
	if _, err = decodeMgmtPayload(json.RawMessage(`{bad`)); err == nil {
		t.Error("invalid payload accepted")
	}
}

// TestMgmtEnvelopeBodyIsString pins the api-call envelope shape: body is a
// JSON-encoded STRING, not a nested object (T3 runs Schema.fromJsonString
// on it).
func TestMgmtEnvelopeBodyIsString(t *testing.T) {
	out, err := json.Marshal(mgmtAPICallResponse{StatusCode: 200, Body: `{"plan_type":"plus"}`})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"status_code":200,"body":"{\"plan_type\":\"plus\"}"}`
	if string(out) != want {
		t.Errorf("envelope = %s, want %s", out, want)
	}
}

// upstreamSpy captures what the whitelisted relay actually sent.
type upstreamSpy struct {
	srv     *httptest.Server
	mu      sync.Mutex
	headers http.Header
	body    []byte
}

func newUpstreamSpy(t *testing.T, handler http.HandlerFunc) *upstreamSpy {
	t.Helper()
	spy := &upstreamSpy{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		spy.mu.Lock()
		spy.headers = r.Header.Clone()
		spy.body, _ = io.ReadAll(r.Body)
		spy.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plan_type":"plus"}`))
	})
	spy.srv = httptest.NewServer(mux)
	t.Cleanup(spy.srv.Close)
	return spy
}

func (s *upstreamSpy) snapshot() (http.Header, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers.Clone(), string(s.body)
}

func TestMgmtUpstreamCallCore(t *testing.T) {
	spy := newUpstreamSpy(t, nil)

	// Codex-style call, exactly the headers T3 sends: Bearer $TOKEN$
	// substitution, OpenAI-Beta/Originator forwarded, Chatgpt-Account-Id
	// added from the credential, Content-Type defaulted with a body.
	res := doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method: http.MethodPost,
		URL:    spy.srv.URL + "/wham/rate-limit-reset-credits/consume",
		Header: map[string]string{
			"Authorization": "Bearer $TOKEN$",
			"OpenAI-Beta":   "codex-1",
			"Originator":    "Codex Desktop",
		},
		Body:      []byte(`{"credit_id":"c1"}`),
		Token:     "tok-codex",
		AccountID: "acc-9",
		Provider:  "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.status != 200 || res.body != `{"plan_type":"plus"}` {
		t.Fatalf("result = %d %q", res.status, res.body)
	}
	h, body := spy.snapshot()
	if got := h.Get("Authorization"); got != "Bearer tok-codex" {
		t.Errorf("Authorization = %q, want Bearer tok-codex", got)
	}
	if got := h.Get("OpenAI-Beta"); got != "codex-1" {
		t.Errorf("OpenAI-Beta = %q, want forwarded verbatim", got)
	}
	if got := h.Get("Originator"); got != "Codex Desktop" {
		t.Errorf("Originator = %q, want forwarded verbatim", got)
	}
	if got := h.Get("Chatgpt-Account-Id"); got != "acc-9" {
		t.Errorf("Chatgpt-Account-Id = %q, want acc-9 (added from credential)", got)
	}
	if got := h.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want defaulted application/json", got)
	}
	if body != `{"credit_id":"c1"}` {
		t.Errorf("upstream body = %q", body)
	}

	// Claude-style call: anthropic-beta + User-Agent forwarded, no account
	// header invented, explicit Content-Type kept.
	res = doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method: http.MethodGet,
		URL:    spy.srv.URL + "/api/oauth/usage",
		Header: map[string]string{
			"Authorization":  "Bearer $TOKEN$",
			"anthropic-beta": "oauth-2025-04-20",
			"User-Agent":     "claude-code/2.1.273",
		},
		Token:    "tok-claude",
		Provider: "claude",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	h, _ = spy.snapshot()
	if got := h.Get("Authorization"); got != "Bearer tok-claude" {
		t.Errorf("claude Authorization = %q", got)
	}
	if got := h.Get("Anthropic-Beta"); got != "oauth-2025-04-20" {
		t.Errorf("anthropic-beta = %q, want forwarded verbatim", got)
	}
	if got := h.Get("User-Agent"); got != "claude-code/2.1.273" {
		t.Errorf("User-Agent = %q, want forwarded verbatim", got)
	}
	if got := h.Get("Chatgpt-Account-Id"); got != "" {
		t.Errorf("claude call grew a Chatgpt-Account-Id: %q", got)
	}

	// A client header the caller DID send wins over the credential-derived
	// one; bare "$TOKEN$" is substituted cliproxy-style (no Bearer added).
	res = doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method: http.MethodGet,
		URL:    spy.srv.URL + "/wham/usage",
		Header: map[string]string{
			"Authorization":      "$TOKEN$",
			"Chatgpt-Account-Id": "client-sent",
		},
		Token:     "tok-bare",
		AccountID: "acc-ignored",
		Provider:  "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	h, _ = spy.snapshot()
	if got := h.Get("Authorization"); got != "tok-bare" {
		t.Errorf("bare placeholder substitution = %q, want tok-bare", got)
	}
	if got := h.Get("Chatgpt-Account-Id"); got != "client-sent" {
		t.Errorf("client Chatgpt-Account-Id = %q, want client-sent (not overridden)", got)
	}

	// No Authorization at all: the call is placed AS the account, so the
	// token is attached anyway (whitelist bounds where it can go).
	res = doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method:   http.MethodGet,
		URL:      spy.srv.URL + "/wham/usage",
		Header:   map[string]string{"Originator": "Codex Desktop"},
		Token:    "tok-attached",
		Provider: "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	h, _ = spy.snapshot()
	if got := h.Get("Authorization"); got != "Bearer tok-attached" {
		t.Errorf("auto-attached Authorization = %q", got)
	}

	// Hop-by-hop headers never cross the relay.
	res = doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method: http.MethodPost,
		URL:    spy.srv.URL + "/wham/rate-limit-reset-credits/consume",
		Header: map[string]string{
			"Host":              "evil.example",
			"Content-Length":    "99999",
			"Connection":        "keep-alive",
			"Transfer-Encoding": "chunked",
			"Authorization":     "Bearer $TOKEN$",
		},
		Body:     []byte(`{"credit_id":"c2"}`),
		Token:    "tok-hop",
		Provider: "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	h, body = spy.snapshot()
	if body != `{"credit_id":"c2"}` {
		t.Errorf("body after hop-header skip = %q", body)
	}
	if got := h.Get("Connection"); got != "" {
		t.Errorf("Connection header crossed the relay: %q", got)
	}
	if got := h.Get("Transfer-Encoding"); got != "" {
		t.Errorf("Transfer-Encoding crossed the relay: %q", got)
	}
}

func TestMgmtUpstreamCallRelaysVerbatim(t *testing.T) {
	// Non-200 upstream statuses ride the envelope verbatim, unwrapped.
	spy := newUpstreamSpy(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"usage_limit_reached"}}`))
	})
	res := doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method:   http.MethodGet,
		URL:      spy.srv.URL + "/wham/usage",
		Header:   map[string]string{"Authorization": "Bearer $TOKEN$"},
		Token:    "tok",
		Provider: "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.status != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429 relayed verbatim", res.status)
	}
	if res.body != `{"error":{"type":"usage_limit_reached"}}` {
		t.Errorf("body = %q, want verbatim upstream bytes", res.body)
	}

	// Redirects are never followed: the 3xx itself is the answer.
	spy = newUpstreamSpy(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://evil.example/steal")
		w.WriteHeader(http.StatusFound)
	})
	res = doManagementUpstreamCall(context.Background(), mgmtHTTPClient, mgmtUpstreamCall{
		Method:   http.MethodGet,
		URL:      spy.srv.URL + "/wham/usage",
		Header:   map[string]string{"Authorization": "Bearer $TOKEN$"},
		Token:    "tok",
		Provider: "codex",
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.status != http.StatusFound {
		t.Errorf("redirect status = %d, want 302 surfaced unfollowed", res.status)
	}
}

func TestParityManagementUsageFixtures(t *testing.T) {
	for _, id := range []string{"codex/usage", "codex/usage-credits", "grok/usage", "opencode-go/usage"} {
		name, kind, _ := strings.Cut(id, "/")
		t.Run(id, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", "parity", name, kind+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var f struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
				Body   string `json:"body"`
			}
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: parityRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != f.URL || r.Header.Get("Authorization") != "Bearer native-account-token" {
					t.Error("usage target or account identity changed")
				}
				return &http.Response{StatusCode: f.Status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f.Body))}, nil
			})}
			res := doManagementUpstreamCall(context.Background(), client, mgmtUpstreamCall{Method: "GET", URL: f.URL, Token: "native-account-token", Provider: name})
			if res.err != nil || res.status != f.Status || res.body != f.Body {
				t.Fatalf("vendor usage changed: status %d, error %v", res.status, res.err)
			}
			if !mgmtCallAllowed("GET", f.URL) || mgmtProviderForURL(f.URL) != name {
				t.Fatal("native usage endpoint is not reachable for its provider")
			}
		})
	}
}

type parityRoundTrip func(*http.Request) (*http.Response, error)

func (f parityRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
