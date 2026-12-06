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

// connectEnv builds a child environment that only carries what the test
// intends: inherited HANGAR_*/FORCE values would make the results order
// dependent.
func connectEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "HANGAR_") || name == "FORCE" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

// runConnect executes the embedded script exactly as /connect.sh serves it.
func runConnect(t *testing.T, env ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "connect.sh")
	cmd.Env = connectEnv(env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestConnectScriptEndToEnd runs the actual script (POSIX sh + curl) against
// a live harness: enroll, a private 0700/0600 layout, the env file satisfying
// Codex's env_key, no key echo, no auth.json, no scheduler, and a working
// verification command built from the saved env file.
func TestConnectScriptEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	h := newHarnessN(t, []string{"main"}, nil, true)
	token, _ := mintEnrollToken(t, h.srv.URL, "boxy")

	home := t.TempDir()
	out, err := runConnect(t,
		"HOME="+home,
		"HANGAR_URL="+h.srv.URL,
		"HANGAR_ENROLL_TOKEN="+token,
	)
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}

	dir := filepath.Join(home, ".codex-hangar")
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o700 {
		t.Errorf("codex dir mode = %o, want 0700", got)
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

	envPath := filepath.Join(dir, "hangar.env")
	envBody, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	env := string(envBody)
	if !strings.HasPrefix(env, "HANGAR_API_KEY=sk-hangar-") || strings.Count(strings.TrimRight(env, "\n"), "\n") != 0 {
		t.Fatalf("hangar.env is not a single HANGAR_API_KEY assignment:\n%q", env)
	}
	key := strings.TrimSuffix(strings.TrimPrefix(env, "HANGAR_API_KEY="), "\n")
	if len(key) < 20 || strings.ContainsAny(key, " \t\"'`$") {
		t.Fatalf("hangar.env key is not shell-safe: %q", key)
	}
	for _, f := range []string{"config.toml", "hangar.env"} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v err=%v, want 0600", f, st.Mode().Perm(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); !os.IsNotExist(err) {
		t.Errorf("auth.json must not be written (env_key needs HANGAR_API_KEY), err = %v", err)
	}

	// The key is never echoed and no recurring job is installed.
	if strings.Contains(out, key) {
		t.Errorf("script echoed the consumer key:\n%s", out)
	}
	for _, banned := range []string{"auth.json", "crontab", "heartbeat", "*/5"} {
		if strings.Contains(out, banned) {
			t.Errorf("script output still mentions %q:\n%s", banned, out)
		}
	}
	for _, want := range []string{
		"set -a; . \"" + envPath + "\"; set +a",
		"EnvironmentFile=" + envPath,
		"systemctl --user restart t3code",
		"-H @-",
		h.srv.URL + "/v1/models",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("script output missing %q:\n%s", want, out)
		}
	}

	// The printed verification recipe works verbatim against a live server:
	// source the saved env file and feed the Authorization header on stdin.
	verify := exec.Command("sh", "-c",
		`. "$1"; printf 'Authorization: Bearer %s\n' "$HANGAR_API_KEY" | curl -fsS -H @- "$2/v1/models"`,
		"sh", envPath, h.srv.URL)
	verify.Env = connectEnv()
	body, err := verify.CombinedOutput()
	if err != nil {
		t.Fatalf("verification command failed: %v\n%s", err, body)
	}
	if !strings.Contains(string(body), `"`) {
		t.Errorf("verification reply is not JSON:\n%s", body)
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
}

// TestConnectScriptPreflight proves nothing is enrolled until the destination
// is known-good: bad paths fail first and the token is still spendable after.
func TestConnectScriptPreflight(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	h := newHarnessN(t, []string{"main"}, nil, true)
	token, _ := mintEnrollToken(t, h.srv.URL, "boxy")

	base := []string{"HANGAR_URL=" + h.srv.URL, "HANGAR_ENROLL_TOKEN=" + token}
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"relative", []string{"HANGAR_CODEX_DIR=relative/codex"}, "must be an absolute path"},
		{"under a file", []string{"HANGAR_CODEX_DIR=" + filepath.Join(blocker, "codex")}, "cannot create"},
		{"home unset", []string{"HOME="}, "set HOME"},
	}
	for _, tc := range cases {
		out, err := runConnect(t, append(base, tc.env...)...)
		if err == nil {
			t.Fatalf("%s: script succeeded, want refusal:\n%s", tc.name, out)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: output missing %q:\n%s", tc.name, tc.want, out)
		}
	}

	// A symlinked target is refused before enrollment too.
	linkRoot := t.TempDir()
	linkTarget := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(linkTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkRoot, "codex")
	if err := os.Symlink(linkTarget, link); err != nil {
		t.Fatal(err)
	}
	out, err := runConnect(t, append(base, "HANGAR_CODEX_DIR="+link)...)
	if err == nil || !strings.Contains(out, "symlink") {
		t.Fatalf("symlink destination not refused: %v\n%s", err, out)
	}

	// The same token still enrolls after every refusal above.
	home := t.TempDir()
	out, err = runConnect(t, append(base, "HOME="+home)...)
	if err != nil {
		t.Fatalf("token was spent by a preflight refusal: %v\n%s", err, out)
	}
}

// TestConnectScriptRerun covers the duplicate refusal, the FORCE=1 rotation
// and the local-forward base URL.
func TestConnectScriptRerun(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	h := newHarnessN(t, []string{"main"}, nil, true)
	token, _ := mintEnrollToken(t, h.srv.URL, "boxy")
	home := t.TempDir()

	first, err := runConnect(t, "HOME="+home, "HANGAR_URL="+h.srv.URL, "HANGAR_ENROLL_TOKEN="+token)
	if err != nil {
		t.Fatalf("first run failed: %v\n%s", err, first)
	}
	dir := filepath.Join(home, ".codex-hangar")
	envPath := filepath.Join(dir, "hangar.env")
	before, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}

	token2, _ := mintEnrollToken(t, h.srv.URL, "boxy")
	out, err := runConnect(t, "HOME="+home, "HANGAR_URL="+h.srv.URL, "HANGAR_ENROLL_TOKEN="+token2)
	if err == nil || !strings.Contains(out, "refusing to overwrite") {
		t.Fatalf("second run did not refuse: %v\n%s", err, out)
	}
	after, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("refused rerun changed hangar.env")
	}

	token3, _ := mintEnrollToken(t, h.srv.URL, "boxy3")
	local := "http://127.0.0.1:14096/"
	out, err = runConnect(t,
		"HOME="+home,
		"HANGAR_URL="+h.srv.URL,
		"HANGAR_ENROLL_TOKEN="+token3,
		"FORCE=1",
		"HANGAR_LOCAL_URL="+local,
	)
	if err != nil {
		t.Fatalf("forced run failed: %v\n%s", err, out)
	}
	cfg, _ := os.ReadFile(filepath.Join(dir, "config.toml"))
	if !strings.Contains(string(cfg), `base_url = "http://127.0.0.1:14096/v1"`) {
		t.Errorf("config.toml ignored HANGAR_LOCAL_URL:\n%s", cfg)
	}
	rotated, _ := os.ReadFile(envPath)
	if string(rotated) == string(before) {
		t.Errorf("FORCE=1 did not rotate the key")
	}
	newKey := strings.TrimSuffix(strings.TrimPrefix(string(rotated), "HANGAR_API_KEY="), "\n")
	if newKey == "" || strings.Contains(out, newKey) {
		t.Errorf("forced run did not keep/echo the key correctly:\n%s", out)
	}
	if !strings.Contains(out, "Fast path") {
		t.Errorf("script output missing the fast-path hint:\n%s", out)
	}
	if !strings.Contains(out, "http://127.0.0.1:14096/v1/models") {
		t.Errorf("verification command did not use the local forward:\n%s", out)
	}
}
