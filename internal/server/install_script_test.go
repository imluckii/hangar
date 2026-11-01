package server_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The served /install.sh and the in-repo install.sh must be the same file:
// drift between the embedded copy and the documented one is how
// one-command installs break silently.
func TestInstallScriptMatchesRepoCopy(t *testing.T) {
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
	served := readAll(t, resp.Body)
	repo, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if string(repo) != served {
		t.Error("install.sh and the served /install.sh differ; re-copy the script into internal/server/install.sh")
	}
}

// TestInstallScriptDryRun executes the served bytes with --dry-run against
// an unreachable API: the script must print its plan and exit 0 without
// touching the machine — that is the stranger's "see what it would do".
func TestInstallScriptDryRun(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(script, []byte(installScriptServed(t)), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script, "--dry-run")
	cmd.Env = append(os.Environ(),
		"HANGAR_API=http://127.0.0.1:1", // nothing listens here
		"HANGAR_BIN_DIR="+filepath.Join(dir, "bin"),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dry run failed: %v\n%s", err, out)
	}
	for _, want := range []string{"dry run", "systemd unit"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("dry-run output missing %q;\ngot:\n%s", want, out)
		}
	}
}

// installScriptServed fetches the exact bytes /install.sh serves.
func installScriptServed(t *testing.T) string {
	t.Helper()
	h := newHarness(t, nil)
	resp, err := http.Get(h.srv.URL + "/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return readAll(t, resp.Body)
}
