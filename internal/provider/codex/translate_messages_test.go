package codex

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// The /v1/messages face served by a codex account: anthropic in, chained
// through chat into the codex responses wire, and back out as anthropic.

func newMessagesHarness(t *testing.T, sseFile string) (*Client, provider.Account, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		data, err := os.ReadFile(sseFile)
		if err != nil {
			t.Errorf("fixture: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	authFile := filepath.Join(dir, "codex-main.json")
	if err := SaveToken(authFile, &Token{
		AccessToken:  "tok",
		RefreshToken: "ref",
		AccountID:    "acct",
		Email:        "p@x.test",
		ExpiresAt:    time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	c := New(config.CodexSettings{BaseURL: srv.URL, AuthBaseURL: srv.URL}, dir)
	return c, provider.Account{ID: "codex-main", Provider: "codex", AuthFile: authFile}, srv
}

func TestExecuteMessagesFaceNonStream(t *testing.T) {
	c, acct, _ := newMessagesHarness(t, "testdata/sse_text.txt")

	body := `{"model":"gpt-5.5","max_tokens":128,"system":"be terse","messages":[{"role":"user","content":"hello"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceMessages,
		Model:  "gpt-5.5",
		Body:   []byte(body),
		Header: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "application/json" {
		t.Fatalf("content type = %q", resp.ContentType)
	}
	var doc struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Type != "message" || doc.Role != "assistant" {
		t.Errorf("doc = %+v", doc)
	}
	if len(doc.Content) != 1 || doc.Content[0].Text != "Hello, world." {
		t.Errorf("content = %+v", doc.Content)
	}
	if doc.StopReason != "end_turn" {
		t.Errorf("stop_reason = %q", doc.StopReason)
	}
	if doc.Usage.InputTokens == 0 || doc.Usage.OutputTokens == 0 {
		t.Errorf("usage = %+v", doc.Usage)
	}
}

func TestExecuteMessagesFaceStream(t *testing.T) {
	c, acct, _ := newMessagesHarness(t, "testdata/sse_text.txt")

	body := `{"model":"gpt-5.5","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
	resp, err := c.Execute(context.Background(), acct, &provider.Request{
		Face:   provider.FaceMessages,
		Model:  "gpt-5.5",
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
	s := string(out)
	for _, want := range []string{
		"event: message_start",
		"event: content_block_delta",
		`"type":"text_delta"`,
		`"text":"Hello"`,
		`"text":", world"`,
		"event: message_delta",
		"event: message_stop",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("stream missing %q:\n%s", want, s)
		}
	}
}

func TestTranslateMessagesRequestToolLoop(t *testing.T) {
	body := `{"model":"gpt-5.5","max_tokens":256,"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"weather in Paris?"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{"city":"Paris"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"15C"}]}` +
		`],"tools":[{"name":"get_weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]}`

	got, err := translateMessagesRequest("gpt-5.5", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Input []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Name    string `json:"name"`
			CallID  string `json:"call_id"`
			Output  string `json:"output"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"input"`
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("bad wire: %v\n%s", err, got)
	}
	var kinds []string
	for _, item := range doc.Input {
		kinds = append(kinds, item.Type+":"+item.Role+":"+item.Name)
	}
	joined := strings.Join(kinds, " ")
	if !strings.Contains(joined, "message:user:") || !strings.Contains(joined, "function_call::get_weather") || !strings.Contains(joined, "function_call_output::") {
		t.Errorf("input items = %v", kinds)
	}
	if len(doc.Tools) != 1 || doc.Tools[0].Name != "get_weather" || doc.Tools[0].Type != "function" {
		t.Errorf("tools = %+v", doc.Tools)
	}
}
