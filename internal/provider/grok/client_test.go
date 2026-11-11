package grok

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/imluckii/hangar/internal/provider"
)

// fakeProxy is the CLI proxy: it records what arrived and replies with the
// handler's configured status, content type and body.
type fakeProxy struct {
	srv         *httptest.Server
	mu          sync.Mutex
	path        string
	auth        string
	version     string
	accept      string
	contentType string
	body        []byte
}

func newFakeProxy(t *testing.T, status int, responseType, response string) *fakeProxy {
	t.Helper()
	f := &fakeProxy{}
	mux := http.NewServeMux()
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.path = r.URL.Path
		f.auth = r.Header.Get("Authorization")
		f.version = r.Header.Get("x-grok-client-version")
		f.accept = r.Header.Get("Accept")
		f.contentType = r.Header.Get("Content-Type")
		f.body = body
		f.mu.Unlock()

		w.Header().Set("Content-Type", responseType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}
	mux.HandleFunc("POST /chat/completions", handler)
	mux.HandleFunc("POST /responses", handler)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestExecutePassthroughChat(t *testing.T) {
	reply := `{"id":"c1","object":"chat.completion","model":"grok-4.7-build","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":2}}`
	proxy := newFakeProxy(t, http.StatusOK, "application/json", reply)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	body := `{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}],"max_tokens":16}`
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: path}, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "grok-4.7",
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
	out, _ := io.ReadAll(resp.Body)
	if string(out) != reply {
		t.Errorf("relay body = %s", out)
	}

	proxy.mu.Lock()
	seen := string(proxy.body)
	auth, version, accept, ctype, seenPath := proxy.auth, proxy.version, proxy.accept, proxy.contentType, proxy.path
	proxy.mu.Unlock()
	if seen != body {
		t.Errorf("non-stream body changed in transit:\n got %s\nwant %s", seen, body)
	}
	if auth != "Bearer access-old" {
		t.Errorf("upstream auth = %q", auth)
	}
	if version != "1.0.77" {
		t.Errorf("x-grok-client-version = %q", version)
	}
	if accept != "application/json" || ctype != "application/json" {
		t.Errorf("accept/content-type = %q/%q", accept, ctype)
	}
	if seenPath != "/chat/completions" {
		t.Errorf("path = %q", seenPath)
	}
}

func TestExecuteResponsesPassthrough(t *testing.T) {
	proxy := newFakeProxy(t, http.StatusOK, "application/json", `{"id":"r1","object":"response","status":"completed"}`)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	body := `{"model":"grok-4.7","input":"hi","stream":true}`
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: path}, &provider.Request{
		Face:   provider.FaceResponses,
		Model:  "grok-4.7",
		Stream: true,
		Body:   []byte(body),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	proxy.mu.Lock()
	seen := string(proxy.body)
	seenPath := proxy.path
	proxy.mu.Unlock()
	if seenPath != "/responses" {
		t.Errorf("path = %q, want /responses", seenPath)
	}
	// The responses face needs no usage injection: its stream carries it.
	if seen != body {
		t.Errorf("responses body changed:\n got %s\nwant %s", seen, body)
	}
}

func TestExecuteStreamingPreservesUsageOptions(t *testing.T) {
	stream := "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n" +
		"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":1}}\n\n" +
		"data: [DONE]\n\n"
	proxy := newFakeProxy(t, http.StatusOK, "text/event-stream", stream)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	body := `{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}],"stream":true}`
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: path}, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "grok-4.7",
		Stream: true,
		Body:   []byte(body),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "text/event-stream" {
		t.Fatalf("content type = %q", resp.ContentType)
	}
	out, _ := io.ReadAll(resp.Body)
	if string(out) != stream {
		t.Errorf("stream relay changed:\n got %s\nwant %s", out, stream)
	}

	proxy.mu.Lock()
	seen := proxy.body
	accept := proxy.accept
	proxy.mu.Unlock()
	var sent map[string]any
	if err := json.Unmarshal(seen, &sent); err != nil {
		t.Fatalf("upstream body is not JSON: %v (%s)", err, seen)
	}
	if string(seen) != body {
		t.Fatalf("native request changed: %s", seen)
	}
	if sent["model"] != "grok-4.7" || sent["stream"] != true {
		t.Errorf("request fields dropped: %v", sent)
	}
	if accept != "text/event-stream" {
		t.Errorf("accept = %q", accept)
	}
}

func TestExecuteErrorVerbatim(t *testing.T) {
	proxy := newFakeProxy(t, http.StatusTooManyRequests, "application/json", `{"error":"rate limited"}`)
	path := freshAuth(t)
	c := testClient(t, proxy.srv.URL, path)

	_, err := c.Execute(context.Background(), provider.Account{AuthFile: path}, &provider.Request{
		Face: provider.FaceChatCompletions,
		Body: []byte(`{"model":"grok-4.7"}`),
	})
	se, ok := err.(*provider.StatusError)
	if !ok {
		t.Fatalf("err = %T (%v), want StatusError", err, err)
	}
	if se.Code != http.StatusTooManyRequests || strings.TrimSpace(se.Body) != `{"error":"rate limited"}` {
		t.Errorf("StatusError = %d %q", se.Code, se.Body)
	}
}

func TestExecuteFaceGuard(t *testing.T) {
	path := freshAuth(t)
	c := testClient(t, "http://127.0.0.1:1", path)

	_, err := c.Execute(context.Background(), provider.Account{AuthFile: path}, &provider.Request{Face: provider.Face("unsupported")})
	se, ok := err.(*provider.StatusError)
	if !ok {
		t.Fatalf("err = %T (%v), want StatusError", err, err)
	}
	if se.Code != http.StatusBadRequest || se.Body != "unsupported API face" {
		t.Errorf("StatusError = %d %q", se.Code, se.Body)
	}
}
