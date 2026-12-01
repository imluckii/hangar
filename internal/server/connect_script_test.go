package server_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The served /connect.sh and the in-repo scripts/hangar-connect.sh must be
// the same file: drift between the embedded copy and the documented one is
// how onboarding breaks silently.
func TestConnectScriptMatchesRepoCopy(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/connect.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	served := readAll(t, resp.Body)
	repo, err := os.ReadFile(filepath.Join("..", "..", "scripts", "hangar-connect.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if string(repo) != served {
		t.Error("scripts/hangar-connect.sh and the served /connect.sh differ; re-copy the script into internal/server/connect.sh")
	}
}

// TestConnectScriptEndToEnd runs the actual script (POSIX sh + curl) against
// a live harness: enroll, config.toml + auth.json written, idempotent
// refusal, and the printed systemctl line.
func TestConnectScriptEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	h := newHarnessN(t, []string{"main"}, nil, true)
	token, _ := mintEnrollToken(t, h.srv.URL, "boxy")

	dir := t.TempDir()
	run := func(env ...string) (string, error) {
		// Tests run in the package dir, so "connect.sh" is the embedded
		// copy — the exact bytes /connect.sh serves.
		cmd := exec.Command("sh", "connect.sh")
		cmd.Env = append(os.Environ(),
			"HANGAR_URL="+h.srv.URL,
			"HANGAR_ENROLL_TOKEN="+token,
			"HANGAR_CODEX_DIR="+dir,
		)
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run()
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	for _, want := range []string{
		"systemctl --user set-environment HANGAR_API_KEY='sk-hangar-",
		"systemctl --user restart t3code",
		"/v1/models",
		"api/connect/heartbeat",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("script output missing %q:\n%s", want, out)
		}
	}

	cfg, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`model_provider = "hangar"`,
		`[model_providers.hangar]`,
		`base_url = "` + h.srv.URL + `/v1"`,
		`env_key = "HANGAR_API_KEY"`,
		`wire_api = "responses"`,
	} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config.toml missing %q:\n%s", want, cfg)
		}
	}
	auth, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(auth), `"OPENAI_API_KEY":"sk-hangar-`) {
		t.Errorf("auth.json missing the key:\n%s", auth)
	}
	st, err := os.Stat(filepath.Join(dir, "auth.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode = %v err=%v, want 0600", st.Mode().Perm(), err)
	}

	// The enrolled environment is live.
	var envs struct {
		Environments []struct {
			Name string `json:"name"`
		} `json:"environments"`
	}
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/environments", "", &envs); code != 200 || len(envs.Environments) != 1 || envs.Environments[0].Name != "boxy" {
		t.Fatalf("environments after script run = %+v", envs.Environments)
	}

	// Idempotency: a second run (fresh token) refuses to clobber.
	token2, _ := mintEnrollToken(t, h.srv.URL, "boxy2")
	out2, err2 := run("HANGAR_ENROLL_TOKEN=" + token2)
	if err2 == nil || !strings.Contains(out2, "refusing to overwrite") {
		t.Fatalf("second run did not refuse: %v\n%s", err2, out2)
	}
	// FORCE=1 with a local forward points codex at it, not at the public URL.
	token3, _ := mintEnrollToken(t, h.srv.URL, "boxy3")
	out3, err3 := run("HANGAR_ENROLL_TOKEN="+token3, "FORCE=1", "HANGAR_LOCAL_URL=http://127.0.0.1:14096/")
	if err3 != nil {
		t.Fatalf("forced run failed: %v\n%s", err3, out3)
	}
	cfg3, _ := os.ReadFile(filepath.Join(dir, "config.toml"))
	if !strings.Contains(string(cfg3), `base_url = "http://127.0.0.1:14096/v1"`) {
		t.Errorf("config.toml ignored HANGAR_LOCAL_URL:\n%s", cfg3)
	}
	if !strings.Contains(out3, "Fast path") {
		t.Errorf("script output missing the fast-path hint:\n%s", out3)
	}
}
