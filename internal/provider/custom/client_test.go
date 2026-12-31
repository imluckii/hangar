package custom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// testAuth writes a credential file for one account and returns its path.
func testAuth(t *testing.T, dir, id, key, label string) string {
	t.Helper()
	path := filepath.Join(dir, id+".json")
	if err := SaveAuth(path, NewAuth(id, key, label)); err != nil {
		t.Fatalf("save auth: %v", err)
	}
	return path
}

// testSettings is a definition pointing at a loopback fake upstream.
func testSettings(baseURL string) config.CustomProvider {
	return config.CustomProvider{BaseURL: baseURL, AllowPrivate: true}
}

// TestExecuteProxiesChatNatively covers the pass-through path: body bytes,
// bearer key and status relay unchanged.
func TestExecuteProxiesChatNatively(t *testing.T) {
	var gotAuth, gotPath, gotBody, gotAccept string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotAccept = r.Header.Get("Authorization"), r.URL.Path, r.Header.Get("Accept")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := testAuth(t, dir, "acme", "test-key", "acme")
	c := New("acme", testSettings(up.URL), dir)
	body := []byte(`{"model":"some-model","messages":[{"role":"user","content":"hi"}]}`)
	resp, err := c.Execute(context.Background(), provider.Account{ID: "acme", AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "some-model", Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if gotAuth != "Bearer test-key" || gotPath != "/chat/completions" || gotBody != string(body) || gotAccept != "application/json" {
		t.Fatalf("unexpected upstream call: auth=%q path=%q accept=%q body=%q", gotAuth, gotPath, gotAccept, gotBody)
	}
	if resp.Stream || !strings.Contains(string(out), "ok") {
		t.Fatalf("reply not passed through: stream=%v body=%s", resp.Stream, out)
	}
	if resp.RateLimits != nil {
		t.Fatalf("quota capture must default off, got %+v", resp.RateLimits)
	}
}

// TestExecuteStreamsSSE proves stream bytes, content type and the stream flag
// survive untranslated.
func TestExecuteStreamsSSE(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "text/event-stream" {
			t.Errorf("accept = %q, want text/event-stream", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	authPath := testAuth(t, dir, "acme", "k", "acme")
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "m", Stream: true,
			Body: []byte(`{"model":"m","stream":true}`)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if !resp.Stream || !strings.HasPrefix(resp.ContentType, "text/event-stream") {
		t.Fatalf("stream flags lost: stream=%v type=%q", resp.Stream, resp.ContentType)
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), "data: [DONE]") {
		t.Fatalf("sse body not relayed: %s", out)
	}
}

// TestExecuteXAPIKeyAuth covers the non-default auth shape.
func TestExecuteXAPIKeyAuth(t *testing.T) {
	var gotKey, gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotAuth = r.Header.Get("X-API-Key"), r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	settings := testSettings(up.URL)
	settings.Auth = config.CustomProviderAuthXAPIKey
	c := New("acme", settings, dir)
	authPath := testAuth(t, dir, "acme", "secret", "acme")
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	resp.Body.Close()
	if gotKey != "secret" || gotAuth != "" {
		t.Fatalf("x-api-key shape wrong: key=%q auth=%q", gotKey, gotAuth)
	}
}

// TestExecuteIgnoresClientCredentials pins the rule that a consumer's own
// Authorization, X-API-Key, extra credential headers or cookies never reach
// the upstream.
func TestExecuteIgnoresClientCredentials(t *testing.T) {
	var gotAuth, gotKey, gotCookie, gotExtra string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotKey, gotCookie = r.Header.Get("Authorization"), r.Header.Get("X-API-Key"), r.Header.Get("Cookie")
		gotExtra = r.Header.Get("Api-Key") + r.Header.Get("X-Auth-Token")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	authPath := testAuth(t, dir, "acme", "upstream-key", "acme")
	header := http.Header{}
	header.Set("Authorization", "Bearer consumer-key")
	header.Set("X-API-Key", "consumer-key")
	header.Set("Api-Key", "consumer-key")
	header.Set("X-Auth-Token", "consumer-token")
	header.Set("Cookie", "session=consumer")
	header.Set("X-Hangar-Account", "victim")
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`), Header: header})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer upstream-key" || gotKey != "" || gotCookie != "" || gotExtra != "" {
		t.Fatalf("client credentials leaked: auth=%q key=%q cookie=%q extra=%q", gotAuth, gotKey, gotCookie, gotExtra)
	}
}

// TestExecuteRejectsUnsupportedFaces keeps Messages and the non-compat
// Responses face local: zero inference requests.
func TestExecuteRejectsUnsupportedFaces(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	authPath := testAuth(t, dir, "acme", "k", "acme")

	for _, face := range []provider.Face{provider.FaceResponses, provider.FaceMessages, provider.Face("embeddings")} {
		_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
			&provider.Request{Face: face, Body: []byte(`{"input":"hi"}`)})
		var se *provider.StatusError
		if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
			t.Fatalf("face %s: err = %v, want 400 StatusError", face, err)
		}
		var body struct {
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(se.Body), &body) != nil || body.Error.Type != "invalid_request_error" {
			t.Fatalf("face %s: bad local error body %s", face, se.Body)
		}
	}
	if calls != 0 {
		t.Fatalf("unsupported faces reached the upstream %d times", calls)
	}
}

// responsesCompat builds a client whose tinygrad-style compatibility mode is
// on, plus its credential.
func responsesCompat(t *testing.T, baseURL string) (*Client, string) {
	t.Helper()
	settings := testSettings(baseURL)
	settings.ResponsesCompat = config.ResponsesCompatChatPassthru
	dir := t.TempDir()
	c := New("tinygrad", settings, dir)
	return c, testAuth(t, dir, "tinygrad", "legacy-key", "Tinygrad")
}

// responsesNative builds a client in native Responses mode plus its
// credential: an operator gateway that serves the Responses API itself.
func responsesNative(t *testing.T, baseURL string) (*Client, string) {
	t.Helper()
	settings := testSettings(baseURL + "/v1")
	settings.ResponsesCompat = config.ResponsesCompatNative
	dir := t.TempDir()
	c := New("acme", settings, dir)
	return c, testAuth(t, dir, "acme", "native-key", "Acme")
}

// TestExecuteResponsesNativeSeparateBase pins a gateway that keeps the
// Responses API under its own prefix (Neon AI Gateway: chat under /v1,
// Responses under /openai/v1): the Responses face goes to the configured
// responses_base_url, chat stays on base_url, and both carry the credential.
func TestExecuteResponsesNativeSeparateBase(t *testing.T) {
	var paths []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/openai/v1/responses" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","model":"gpt-x","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-x","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer up.Close()

	settings := testSettings(up.URL + "/v1")
	settings.ResponsesCompat = config.ResponsesCompatNative
	settings.ResponsesBaseURL = up.URL + "/openai/v1"
	dir := t.TempDir()
	c := New("acme", settings, dir)
	authPath := testAuth(t, dir, "acme", "native-key", "Acme")

	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "gpt-x", Body: []byte(`{"model":"gpt-x","input":"hi","stream":false}`)})
	if err != nil {
		t.Fatalf("responses: %v", err)
	}
	resp.Body.Close()
	chat, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "gpt-x", Body: []byte(`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}`)})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	chat.Body.Close()
	if len(paths) != 2 || paths[0] != "/openai/v1/responses" || paths[1] != "/v1/chat/completions" {
		t.Errorf("paths = %v, want [/openai/v1/responses /v1/chat/completions]", paths)
	}
}

// TestExecuteResponsesNativeForwardsUntouched pins the native mode: the
// client's Responses body reaches the gateway's own /responses byte for
// byte (tools, developer message, reasoning, no rewrite), under the
// configured bearer, and the gateway's Responses object comes back as is.
func TestExecuteResponsesNativeForwardsUntouched(t *testing.T) {
	var gotPath, gotAuth, gotCT, gotAccept string
	var gotBody []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotCT, gotAccept = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.Header.Get("Accept")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream", "kept")
		_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","model":"gpt-x","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`)
	}))
	defer up.Close()

	c, authPath := responsesNative(t, up.URL)
	body := []byte(`{"model":"gpt-x","input":[{"role":"developer","content":[{"type":"input_text","text":"You are Acme's agent."}]},{"role":"user","content":[{"type":"input_text","text":"hi"}]}],"tools":[{"type":"function","name":"ls","description":"list","parameters":{"type":"object","properties":{}}}],"reasoning":{"effort":"high"},"store":false,"stream":false}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "gpt-x", Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if gotPath != "/v1/responses" {
		t.Errorf("path = %q, want /v1/responses", gotPath)
	}
	if gotAuth != "Bearer native-key" {
		t.Errorf("auth = %q", gotAuth)
	}
	if string(gotBody) != string(body) {
		t.Errorf("body rewritten:\n got %s\nwant %s", gotBody, body)
	}
	if gotCT != "application/json" || gotAccept != "application/json" {
		t.Errorf("headers: content-type=%q accept=%q", gotCT, gotAccept)
	}
	if resp.ContentType != "application/json" || resp.Header.Get("X-Upstream") != "kept" {
		t.Errorf("response head not relayed: %q %v", resp.ContentType, resp.Header)
	}
	if resp.Stream {
		t.Errorf("non-stream request flagged as stream")
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), `"object":"response"`) || !strings.Contains(string(out), `"total_tokens":4`) {
		t.Errorf("responses object not relayed: %s", out)
	}
}

// TestExecuteResponsesNativeStreamsSSE covers a streamed Responses call:
// the SSE bytes flow through unchanged.
func TestExecuteResponsesNativeStreamsSSE(t *testing.T) {
	var gotAccept string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"a\"}\n\n")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\"}}\n\n")
	}))
	defer up.Close()

	c, authPath := responsesNative(t, up.URL)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "gpt-x", Stream: true,
			Body: []byte(`{"model":"gpt-x","input":"hi","stream":true}`)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if gotAccept != "text/event-stream" {
		t.Errorf("accept = %q", gotAccept)
	}
	if !resp.Stream || !strings.HasPrefix(resp.ContentType, "text/event-stream") {
		t.Fatalf("stream flags lost: stream=%v type=%q", resp.Stream, resp.ContentType)
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), "response.completed") {
		t.Errorf("sse body not relayed: %s", out)
	}
}

// TestExecuteResponsesNativeKeepsChatAndRefusesMessages: a native definition
// still proxies chat completions (the gateway answers those itself) and
// still refuses Messages locally.
func TestExecuteResponsesNativeKeepsChatAndRefusesMessages(t *testing.T) {
	var calls int32
	var gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer up.Close()

	c, authPath := responsesNative(t, up.URL)
	if _, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "gpt-x", Body: []byte(`{"model":"gpt-x","messages":[]}`)}); err != nil {
		t.Fatalf("chat: %v", err)
	}
	_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceMessages, Model: "gpt-x", Body: []byte(`{"model":"gpt-x","messages":[]}`)})
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("messages: err = %v, want 400 StatusError", err)
	}
	if calls != 1 || gotPath != "/v1/chat/completions" {
		t.Errorf("upstream saw %d calls, last path %q; want one chat completions call", calls, gotPath)
	}
}

// TestExecuteResponsesCompatTranslates pins the legacy text rewrite.
func TestExecuteResponsesCompatTranslates(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer up.Close()

	c, authPath := responsesCompat(t, up.URL)
	body := []byte(`{"model":"glm-5.3","instructions":"be brief","input":"hello","max_output_tokens":16,"temperature":0.2,"top_p":0.9,"user":"u1","stream_options":{"include_usage":true}}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "glm-5.3", Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if gotPath != "/chat/completions" || gotAuth != "Bearer legacy-key" {
		t.Fatalf("unexpected upstream call: path=%q auth=%q", gotPath, gotAuth)
	}
	for _, want := range []string{`"messages"`, `"role":"system"`, `"be brief"`, `"role":"user"`, `"hello"`, `"max_tokens":16`, `"temperature":0.2`, `"top_p":0.9`, `"user":"u1"`, `"include_usage":true`} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("translated body missing %s: %s", want, gotBody)
		}
	}
	for _, unwanted := range []string{"instructions", "input", "max_output_tokens"} {
		if strings.Contains(gotBody, unwanted) {
			t.Fatalf("responses-only field %q leaked: %s", unwanted, gotBody)
		}
	}
}

// TestExecuteResponsesCompatTextParts converts a text-parts message and
// refuses image parts.
func TestExecuteResponsesCompatTextParts(t *testing.T) {
	var gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	c, authPath := responsesCompat(t, up.URL)
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"one"},{"type":"input_text","text":"two"}]}]}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	resp.Body.Close()
	if !strings.Contains(gotBody, `"type":"text"`) || !strings.Contains(gotBody, `"text":"one"`) || !strings.Contains(gotBody, `"text":"two"`) {
		t.Fatalf("text parts not converted: %s", gotBody)
	}

	_, err = c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses,
			Body: []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://x/y.png"}]}]}`)})
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("image input: err = %v, want 400", err)
	}
}

// TestExecuteResponsesCompatRefusals is the capability gate: every construct
// a chat-only upstream cannot honour is a terminal 400 before inference.
func TestExecuteResponsesCompatRefusals(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	c, authPath := responsesCompat(t, up.URL)
	cases := map[string]string{
		"nonempty tools":      `{"model":"m","input":"hi","tools":[{"type":"function","name":"f"}]}`,
		"required tool":       `{"model":"m","input":"hi","tool_choice":"required"}`,
		"named tool":          `{"model":"m","input":"hi","tool_choice":{"type":"function","name":"f"}}`,
		"json schema format":  `{"model":"m","input":"hi","text":{"format":{"type":"json_schema","name":"x","schema":{}}}}`,
		"json object format":  `{"model":"m","input":"hi","text":{"format":{"type":"json_object"}}}`,
		"reasoning":           `{"model":"m","input":"hi","reasoning":{"effort":"high"}}`,
		"function item":       `{"model":"m","input":[{"type":"function_call_output","call_id":"c","output":"x"}]}`,
		"reasoning item":      `{"model":"m","input":[{"type":"reasoning","summary":[]}]}`,
		"item reference":      `{"model":"m","input":[{"type":"item_reference","id":"r"}]}`,
		"previous response":   `{"model":"m","input":"hi","previous_response_id":"resp_1"}`,
		"conversation":        `{"model":"m","input":"hi","conversation":"conv_1"}`,
		"stored response":     `{"model":"m","input":"hi","store":true}`,
		"numeric input":       `{"model":"m","input":7}`,
		"tool role":           `{"model":"m","input":[{"type":"message","role":"tool","content":"x"}]}`,
		"malformed json":      `{"model":`,
		"structured text obj": `{"model":"m","input":"hi","text":"json"}`,
	}
	for name, body := range cases {
		_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
			&provider.Request{Face: provider.FaceResponses, Body: []byte(body)})
		var se *provider.StatusError
		if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
			t.Fatalf("%s: err = %v, want 400 StatusError", name, err)
		}
	}
	if calls != 0 {
		t.Fatalf("refused responses reached the upstream %d times", calls)
	}
}

// TestExecuteResponsesCompatAllowsDefaults proves the allowed companions:
// empty tools, default tool choice, store:false and a plain text format.
func TestExecuteResponsesCompatAllowsDefaults(t *testing.T) {
	var gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	c, authPath := responsesCompat(t, up.URL)
	body := []byte(`{"model":"m","input":"hi","tools":[],"tool_choice":"none","store":false,"text":{"format":{"type":"text"}}}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	resp.Body.Close()
	if !strings.Contains(gotBody, `"role":"user"`) || !strings.Contains(gotBody, `"hi"`) {
		t.Fatalf("simple text not carried: %s", gotBody)
	}
}

// TestExecuteRedirectNotFollowed proves a 3xx never forwards the credential:
// the redirect target sees no request at all.
func TestExecuteRedirectNotFollowed(t *testing.T) {
	var targetCalls int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&targetCalls, 1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/chat/completions", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(origin.URL), dir)
	authPath := testAuth(t, dir, "acme", "upstream-key", "acme")
	_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err = %v, want a redirect refusal", err)
	}
	if targetCalls != 0 {
		t.Fatalf("redirect target received %d requests with the credential", targetCalls)
	}
}

// TestExecuteQuotaCapture pins the opt-in header capture: nothing by
// default, the normal decoder when the definition asks for it.
func TestExecuteQuotaCapture(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ratelimit-Limit-Requests", "200")
		w.Header().Set("X-Ratelimit-Remaining-Requests", "40")
		w.Header().Set("X-Ratelimit-Reset-Requests", "1h30m")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := testAuth(t, dir, "acme", "k", "acme")

	off := New("acme", testSettings(up.URL), dir)
	resp, err := off.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	resp.Body.Close()
	if resp.RateLimits != nil {
		t.Fatalf("quota none captured headers: %+v", resp.RateLimits)
	}

	settings := testSettings(up.URL)
	settings.Quota = config.CustomProviderQuotaHeaders
	on := New("acme", settings, dir)
	resp, err = on.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.RateLimits == nil || resp.RateLimits.Primary == nil {
		t.Fatalf("enabled quota capture produced no snapshot: %+v", resp.RateLimits)
	}
	if resp.RateLimits.Primary.WindowSeconds != 90*60 {
		t.Fatalf("decoded window = %d, want 5400", resp.RateLimits.Primary.WindowSeconds)
	}
}

// TestExecutePublicPolicyBlocksLoopback runs the destination policy without
// allow_private: a loopback address is refused at the dial even over TLS,
// and a plain-http base is refused before any connection.
func TestExecutePublicPolicyBlocksLoopback(t *testing.T) {
	var calls int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := testAuth(t, dir, "acme", "k", "acme")

	c := New("acme", config.CustomProvider{BaseURL: up.URL}, dir)
	_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	if err == nil || !strings.Contains(err.Error(), "private or reserved") {
		t.Fatalf("err = %v, want a private-destination refusal", err)
	}
	if calls != 0 {
		t.Fatalf("blocked destination still received %d requests", calls)
	}

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer plain.Close()
	c = New("acme", config.CustomProvider{BaseURL: plain.URL}, dir)
	if _, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)}); err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Fatalf("plain http base err = %v, want an https refusal", err)
	}
	if calls != 0 {
		t.Fatalf("plain http base still received %d requests", calls)
	}
}

// TestExecuteRelaysUpstreamError keeps the upstream status, body and headers.
func TestExecuteRelaysUpstreamError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"rate_limit_error"}}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	c := New("acme", testSettings(up.URL), dir)
	authPath := testAuth(t, dir, "acme", "k", "acme")
	_, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)})
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusTooManyRequests {
		t.Fatalf("err = %v, want 429 StatusError", err)
	}
	if !strings.Contains(se.Body, "rate_limit_error") {
		t.Fatalf("upstream body lost: %s", se.Body)
	}
	if se.Headers.Get("Content-Type") != "application/json" {
		t.Fatalf("upstream headers lost: %v", se.Headers)
	}
}

// TestExecuteRejectsForeignCredential refuses an auth file stamped for a
// different provider, even though the JSON itself parses.
func TestExecuteRejectsForeignCredential(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "other.json")
	if err := SaveAuth(path, NewAuth("other", "k", "other")); err != nil {
		t.Fatal(err)
	}
	c := New("acme", config.CustomProvider{BaseURL: "https://example.com/v1"}, dir)
	if _, err := c.Execute(context.Background(), provider.Account{AuthFile: path},
		&provider.Request{Face: provider.FaceChatCompletions, Body: []byte(`{}`)}); err == nil {
		t.Fatal("foreign credential accepted")
	}
}
