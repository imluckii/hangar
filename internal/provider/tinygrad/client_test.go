package tinygrad

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// TestExecuteProxiesChatNatively covers the pass-through path: body bytes,
// bearer key and status relay unchanged.
func TestExecuteProxiesChatNatively(t *testing.T) {
	var gotAuth, gotPath, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/tinygrad.json"
	if err := SaveAuth(authPath, NewAuth("test-key", "tinygrad")); err != nil {
		t.Fatal(err)
	}
	c := New(config.TinygradSettings{BaseURL: up.URL}, dir)
	body := []byte(`{"model":"zai-org/GLM-5.3-Flash","messages":[{"role":"user","content":"hi"}]}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "zai-org/GLM-5.3-Flash", Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if gotAuth != "Bearer test-key" || gotPath != "/chat/completions" || gotBody != string(body) {
		t.Fatalf("unexpected upstream call: auth=%q path=%q body=%q", gotAuth, gotPath, gotBody)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("reply not passed through: %s", out)
	}
}

// TestExecuteTranslatesResponses pins the responses -> chat rewrite used by
// clients that speak the codex dialect.
func TestExecuteTranslatesResponses(t *testing.T) {
	var gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/tinygrad.json"
	_ = SaveAuth(authPath, NewAuth("k", "tinygrad"))
	c := New(config.TinygradSettings{BaseURL: up.URL}, dir)
	body := []byte(`{"model":"zai-org/GLM-5.3-Flash","instructions":"be brief","input":"hello","max_output_tokens":16}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "zai-org/GLM-5.3-Flash", Body: body})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	for _, want := range []string{`"messages"`, `"role":"system"`, `"be brief"`, `"role":"user"`, `"hello"`, `"max_tokens":16`} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("translated body missing %s: %s", want, gotBody)
		}
	}
	if strings.Contains(gotBody, "instructions") || strings.Contains(gotBody, "input") {
		t.Fatalf("responses-only fields leaked: %s", gotBody)
	}
}

// TestCatalogReadsNativeModels keeps /models passthrough honest.
func TestCatalogReadsNativeModels(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("unexpected call %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"zai-org/GLM-5.3-Flash"},{"id":"qwen/Qwen3.8-Flash-Next"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/tinygrad.json"
	_ = SaveAuth(authPath, NewAuth("k", "tinygrad"))
	models, err := New(config.TinygradSettings{BaseURL: up.URL}, dir).Models(context.Background(), provider.Account{AuthFile: authPath})
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0].ID != "zai-org/GLM-5.3-Flash" || models[1].ID != "qwen/Qwen3.8-Flash-Next" {
		t.Fatalf("unexpected catalog: %+v", models)
	}
}
