package main

// The update rehearsal (scripts/update-rehearsal.sh) runs only on a
// throwaway systemd machine; what can be checked anywhere is that it parses,
// explains itself, and that its API stand-in speaks the wire the updater
// reads.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rehearsalPath(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("..", "..", "scripts", name)
	if _, err := os.Stat(path); err != nil {
		t.Skipf("scripts/%s not found: %v", name, err)
	}
	return path
}

func TestUpdateRehearsalScriptParsesAndExplainsItself(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := rehearsalPath(t, "update-rehearsal.sh")
	if out, err := exec.Command(sh, "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v\n%s", err, out)
	}
	out, err := exec.Command(sh, script, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help: %v\n%s", err, out)
	}
	for _, want := range []string{"--old PATH", "--new PATH", "--bad PATH", "--api URL", "--yes", "Throwaway"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--help lacks %q:\n%s", want, out)
		}
	}
	// without --yes it refuses, before anything else
	out, err = exec.Command(sh, script, "--old", "/bin/true", "--new", "/bin/true").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "--yes is required") {
		t.Errorf("a run without --yes must be refused: %v\n%s", err, out)
	}
}

func TestUpdateRehearsalAPISpeaksTheUpdatersWire(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	script := rehearsalPath(t, "update-rehearsal-api.py")
	out, err := exec.Command(python, script, "--selftest").CombinedOutput()
	if err != nil {
		t.Fatalf("selftest: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "selftest ok") {
		t.Errorf("selftest output:\n%s", out)
	}
	// it binds to loopback and nowhere else
	out, err = exec.Command(python, script, "--dir", t.TempDir(), "--addr", "0.0.0.0:8787").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "loopback only") {
		t.Errorf("a non-loopback bind must be refused: %v\n%s", err, out)
	}
}
