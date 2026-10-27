package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const sseReply = "event: message_start\n" +
	`data: {"type":"message_start","message":{"id":"msg_9","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":25,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_start\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello, world."}}` + "\n\n" +
	"event: content_block_stop\n" +
	`data: {"type":"content_block_stop","index":0}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":7}}` + "\n\n" +
	"event: message_stop\n" +
	`data: {"type":"message_stop"}` + "\n\n"

const jsonReply = `{"id":"msg_10","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"Hello, world."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":25,"output_tokens":7}}`

// fakeAPI serves the Anthropic API surface for Execute tests.
type fakeAPI struct {
	srv        *httptest.Server
	mu         sync.Mutex
	seenBody   map[string]any
	seenHeader http.Header
	seenPath   string
}

func newFakeAPI(t *testing.T, status int, contentType string, reply string) *fakeAPI {
	t.Helper()
	f := &fakeAPI{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.seenBody = body
		f.seenHeader = r.Header.Clone()
		f.seenPath = r.URL.Path
		f.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "claude-sonnet-5-5", "type": "model"},
		}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func testExecuteClient(t *testing.T, api *fakeAPI) (*Client, provider.Account) {
	t.Helper()
	dir := t.TempDir()
	authFile := filepath.Join(dir, "claude-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "sk-ant-oat-live",
		RefreshToken: "sk-ant-oar-1",
		Email:        "pilot@anthropic.test",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	c := New(config.ClaudeSettings{BaseURL: api.srv.URL}, dir)
	return c, provider.Account{ID: "claude-pilot", Provider: "claude", AuthFile: authFile}
}

func TestExecuteMessagesFacePassthroughStream(t *testing.T) {
	f := newFakeAPI(t, http.StatusOK, "text/event-stream", sseReply)
	c, acct := testExecuteClient(t, f)

	body := `{"model":"claude-sonnet-5-5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
	req := &provider.Request{
		Face:   provider.FaceMessages,
		Model:  "claude-sonnet-5-5",
		Stream: true,
		Body:   []byte(body),
		Header: http.Header{"Anthropic-Version": []string{"2023-06-01"}},
	}
	resp, err := c.Execute(context.Background(), acct, req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "text/event-stream" {
		t.Errorf("content type = %q", resp.ContentType)
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), "message_stop") {
		t.Errorf("passthrough lost events: %s", out)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seenBody["stream"] != true {
		t.Errorf("upstream body flags stream=false: %v", f.seenBody)
	}
	if v := f.seenHeader.Get("anthropic-beta"); !strings.Contains(v, "oauth-2025-04-20") {
		t.Errorf("anthropic-beta = %q, want oauth beta", v)
	}
	if v := f.seenHeader.Get("Authorization"); v != "Bearer sk-ant-oat-live" {
		t.Errorf("authorization = %q", v)
	}
	if v := f.seenHeader.Get("Accept"); v != "text/event-stream" {
		t.Errorf("accept = %q", v)
	}
}

func TestExecuteChatFaceNonStream(t *testing.T) {
	f := newFakeAPI(t, http.StatusOK, "application/json", jsonReply)
	c, acct := testExecuteClient(t, f)

	chat := `{"model":"claude-sonnet-5-5","max_tokens":64,"messages":[{"role":"system","content":"be nice"},{"role":"user","content":"hello"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "claude-sonnet-5-5",
		Body:   []byte(chat),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "application/json" {
		t.Errorf("content type = %q", resp.ContentType)
	}
	var doc struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Object != "chat.completion" || len(doc.Choices) != 1 {
		t.Fatalf("doc = %+v", doc)
	}
	if doc.Choices[0].Message.Content != "Hello, world." || doc.Choices[0].FinishReason != "stop" {
		t.Errorf("choice = %+v", doc.Choices[0])
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seenBody["system"] != "be nice" {
		t.Errorf("system not lifted: %v", f.seenBody)
	}
	if f.seenBody["max_tokens"] != float64(64) {
		t.Errorf("max_tokens = %v", f.seenBody["max_tokens"])
	}
	if _, has := f.seenBody["messages"]; !has {
		t.Errorf("messages missing: %v", f.seenBody)
	}
}

func TestExecuteChatFaceStream(t *testing.T) {
	f := newFakeAPI(t, http.StatusOK, "text/event-stream", sseReply)
	c, acct := testExecuteClient(t, f)

	chat := `{"model":"claude-sonnet-5-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceChatCompletions,
		Model:  "claude-sonnet-5-5",
		Stream: true,
		Body:   []byte(chat),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	s := string(out)
	if !strings.Contains(s, "chat.completion.chunk") || !strings.Contains(s, `"content":"Hello, world."`) {
		t.Errorf("chunks missing: %s", s)
	}
	if !strings.HasSuffix(s, "data: [DONE]\n\n") {
		t.Errorf("missing DONE: %q", s[len(s)-30:])
	}
}

func TestExecuteUpstreamError(t *testing.T) {
	f := newFakeAPI(t, http.StatusTooManyRequests, "application/json",
		`{"type":"error","error":{"type":"rate_limit_error","message":"Organisation rate limit hit"}}`)
	c, acct := testExecuteClient(t, f)

	_, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceMessages,
		Model:  "claude-sonnet-5-5",
		Body:   []byte(`{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`),
		Header: http.Header{},
	})
	var se *provider.StatusError
	if err == nil || !errors.As(err, &se) {
		t.Fatalf("err = %v, want StatusError", err)
	}
	if se.Code != http.StatusTooManyRequests {
		t.Errorf("code = %d", se.Code)
	}
	if provider.Classify(err) != provider.ClassQuota {
		t.Errorf("class = %v", provider.Classify(err))
	}
}

func TestExecuteUnsupportedFace(t *testing.T) {
	f := newFakeAPI(t, http.StatusOK, "application/json", jsonReply)
	c, acct := testExecuteClient(t, f)
	_, err := c.Execute(context.Background(), acct, &provider.Request{
		Face: provider.FaceResponses, Model: "x", Body: []byte(`{}`), Header: http.Header{},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported face") {
		t.Fatalf("err = %v", err)
	}
}

func TestModelsLiveListPreferred(t *testing.T) {
	f := newFakeAPI(t, http.StatusOK, "application/json", jsonReply)
	c, acct := testExecuteClient(t, f)
	models, err := c.Models(context.Background(), acct)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "claude-sonnet-5-5" {
		t.Errorf("models = %+v", models)
	}
}

func TestModelsStaticFallback(t *testing.T) {
	// API server without /v1/models: fallback to the static catalog.
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	authFile := filepath.Join(dir, "t.json")
	if err := SaveToken(authFile, &Token{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	c := New(config.ClaudeSettings{BaseURL: srv.URL}, dir)
	models, err := c.Models(context.Background(), provider.Account{AuthFile: authFile})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) < len(proModels) {
		t.Errorf("static fallback too small: %d models", len(models))
	}
	found := map[string]bool{}
	for _, m := range models {
		found[m.ID] = true
	}
	if !found["claude-sonnet-5-5"] || !found["claude-haiku-4-5"] {
		t.Errorf("static fallback missing pro models: %v", found)
	}
}

func TestExecuteRefreshesExpiredToken(t *testing.T) {
	oauth := newFakeOAuth(t)
	f := newFakeAPI(t, http.StatusOK, "application/json", jsonReply)

	dir := t.TempDir()
	authFile := filepath.Join(dir, "claude-pilot.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "sk-ant-oat-stale",
		RefreshToken: "sk-ant-oar-1",
		Email:        "pilot@anthropic.test",
		ExpiresAt:    time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	c := New(config.ClaudeSettings{
		BaseURL:  f.srv.URL,
		TokenURL: oauth.srv.URL + "/v1/oauth/token",
	}, dir)

	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authFile}, &provider.Request{
		Face:   provider.FaceMessages,
		Model:  "claude-sonnet-5-5",
		Body:   []byte(`{"model":"claude-sonnet-5-5","max_tokens":8,"messages":[{"role":"user","content":"x"}]}`),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	f.mu.Lock()
	auth := f.seenHeader.Get("Authorization")
	f.mu.Unlock()
	if auth != "Bearer sk-ant-oat-refreshed" {
		t.Errorf("authorization = %q, want refreshed token", auth)
	}
}
