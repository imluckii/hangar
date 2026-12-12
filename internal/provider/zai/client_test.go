package zai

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
	authPath := dir + "/zai.json"
	if err := SaveAuth(authPath, NewAuth("test-key", "zai")); err != nil {
		t.Fatal(err)
	}
	c := New(config.ZaiSettings{BaseURL: up.URL}, dir)
	body := []byte(`{"model":"glm-5.3-flash","messages":[{"role":"user","content":"hi"}]}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceChatCompletions, Model: "glm-5.3-flash", Body: body})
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
	authPath := dir + "/zai.json"
	_ = SaveAuth(authPath, NewAuth("k", "zai"))
	c := New(config.ZaiSettings{BaseURL: up.URL}, dir)
	body := []byte(`{"model":"glm-5.3","instructions":"be brief","input":"hello","max_output_tokens":16}`)
	resp, err := c.Execute(context.Background(), provider.Account{AuthFile: authPath},
		&provider.Request{Face: provider.FaceResponses, Model: "glm-5.3", Body: body})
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
		_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.3"},{"id":"glm-5.3-flash"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/zai.json"
	_ = SaveAuth(authPath, NewAuth("k", "zai"))
	models, err := New(config.ZaiSettings{BaseURL: up.URL}, dir).Models(context.Background(), provider.Account{AuthFile: authPath})
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0].ID != "glm-5.3" || models[1].ID != "glm-5.3-flash" {
		t.Fatalf("unexpected catalog: %+v", models)
	}
}

type noopUI struct{}

func (noopUI) DeviceCode(string, string) error { return nil }
func (noopUI) Progress(string)                 {}

func TestLoginWithKeyReauthPreservesTargetAccount(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer zk-rotated" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.3"}]}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	authPath := dir + "/zai-orig.json"
	if err := SaveAuth(authPath, NewAuth("zk-old", "Renamed Label")); err != nil {
		t.Fatal(err)
	}
	c := New(config.ZaiSettings{BaseURL: up.URL}, dir)
	res, err := c.LoginWithKey(context.Background(), noopUI{}, "zk-rotated", provider.LoginOptions{
		Label:     "Renamed Label",
		AccountID: "zai-orig",
		AuthFile:  authPath,
	})
	if err != nil {
		t.Fatalf("re-auth: %v", err)
	}
	if res.ID != "zai-orig" || res.AuthFile != authPath {
		t.Fatalf("res = %+v, want id=zai-orig authFile=%s", res, authPath)
	}
	auth, err := LoadAuth(authPath)
	if err != nil || auth.APIKey != "zk-rotated" {
		t.Fatalf("persisted = %+v, err=%v", auth, err)
	}
}
