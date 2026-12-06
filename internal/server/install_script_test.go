package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

// installFixture is a GitHub-API-shaped TLS server: release metadata, the
// named binary and sha256sums, all at API asset URLs.
type installFixture struct {
	t      *testing.T
	repo   string
	tag    string
	binary []byte
	sums   string

	omitSums bool
	omitBin  bool
	metaCode int
	rateHit  bool

	mu       sync.Mutex
	authSeen []string
	server   *httptest.Server
}

func newInstallFixture(t *testing.T, tag string) *installFixture {
	t.Helper()
	f := &installFixture{t: t, repo: "o/r", tag: tag, binary: bytes.Repeat([]byte("H"), 1100000)}
	asset := "hangar_" + tag + "_linux_" + runtime.GOARCH
	sum := sha256.Sum256(f.binary)
	f.sums = hex.EncodeToString(sum[:]) + "  " + asset + "\n"
	return f
}

func (f *installFixture) start() *httptest.Server {
	f.t.Helper()
	mux := http.NewServeMux()
	meta := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if f.metaCode != 0 {
			if f.rateHit {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", "1700000000")
			}
			w.WriteHeader(f.metaCode)
			return
		}
		assets := []map[string]any{}
		if !f.omitBin {
			assets = append(assets, map[string]any{
				"name": "hangar_" + f.tag + "_linux_" + runtime.GOARCH,
				"url":  f.server.URL + "/repos/" + f.repo + "/releases/assets/1",
				"size": len(f.binary),
			})
		}
		if !f.omitSums {
			assets = append(assets, map[string]any{
				"name": "sha256sums",
				"url":  f.server.URL + "/repos/" + f.repo + "/releases/assets/2",
				"size": len(f.sums),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "assets": assets})
	}
	mux.HandleFunc("/repos/"+f.repo+"/releases/latest", meta)
	mux.HandleFunc("/repos/"+f.repo+"/releases/tags/"+f.tag, meta)
	mux.HandleFunc("/repos/"+f.repo+"/releases/assets/1", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
		f.mu.Unlock()
		_, _ = w.Write(f.binary)
	})
	mux.HandleFunc("/repos/"+f.repo+"/releases/assets/2", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
		f.mu.Unlock()
		_, _ = w.Write([]byte(f.sums))
	})
	srv := httptest.NewTLSServer(mux)
	f.t.Cleanup(srv.Close)
	f.server = srv
	return srv
}

func (f *installFixture) cacert(t *testing.T) string {
	t.Helper()
	cert := f.server.Certificate()
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *installFixture) auths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.authSeen))
	copy(out, f.authSeen)
	return out
}

// env points the installer at this fixture.
func (f *installFixture) env(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"HANGAR_REPO":   f.repo,
		"HANGAR_API":    f.server.URL,
		"HANGAR_CACERT": f.cacert(t),
	}
}

func mergeEnv(base map[string]string, extra ...map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for _, m := range extra {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

type installRun struct {
	output string
	err    error
}

func runInstaller(t *testing.T, script string, env map[string]string, args ...string) installRun {
	t.Helper()
	cmd := exec.Command("sh", append([]string{script}, args...)...)
	cmd.Env = installEnv(env)
	out, err := cmd.CombinedOutput()
	return installRun{output: string(out), err: err}
}

// installEnv strips host credentials and HANGAR_* so tests are hermetic.
func installEnv(extra map[string]string) []string {
	out := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	seen := map[string]bool{"PATH": true, "HOME": true}
	for _, e := range os.Environ() {
		key := e
		if i := strings.IndexByte(e, '='); i >= 0 {
			key = e[:i]
		}
		if seen[key] || strings.HasPrefix(key, "GITHUB_") || strings.HasPrefix(key, "HANGAR_") || key == "FORCE" {
			continue
		}
		out = append(out, e)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

func installScriptPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "install.sh")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstallScriptDryRunPublic(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	f := newInstallFixture(t, "v1.2.3")
	f.start()
	dir := t.TempDir()
	run := runInstaller(t, installScriptPath(t), mergeEnv(f.env(t), map[string]string{
		"HANGAR_BIN_DIR": filepath.Join(dir, "bin"),
		"HANGAR_DIR":     filepath.Join(dir, "state"),
		"HANGAR_PORT":    "18099",
	}), "--dry-run")
	if run.err != nil {
		t.Fatalf("dry run failed: %v\n%s", run.err, run.output)
	}
	for _, want := range []string{"dry run", "systemd unit", "127.0.0.1:18099", "hangar:hangar"} {
		if !strings.Contains(run.output, want) {
			t.Errorf("dry-run output missing %q;\n%s", want, run.output)
		}
	}
	for _, a := range f.auths() {
		if a != "" {
			t.Errorf("anonymous run must not send credentials, saw %q", a)
		}
	}
}

func TestInstallScriptDryRunPrivateUsesToken(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	f := newInstallFixture(t, "v1.2.3")
	f.start()
	run := runInstaller(t, installScriptPath(t), mergeEnv(f.env(t), map[string]string{
		"GITHUB_TOKEN": "sekret",
	}), "--dry-run")
	if run.err != nil {
		t.Fatalf("dry run failed: %v\n%s", run.err, run.output)
	}
	if len(f.auths()) == 0 {
		t.Fatal("no API requests recorded")
	}
	for _, a := range f.auths() {
		if a != "Bearer sekret" {
			t.Errorf("every request must carry the token, saw %q", a)
		}
	}
}

func TestInstallScriptPinnedTag(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	f := newInstallFixture(t, "v1.2.3")
	f.start()
	run := runInstaller(t, installScriptPath(t), f.env(t), "--dry-run", "--version", "v1.2.3")
	if run.err != nil {
		t.Fatalf("pinned dry run failed: %v\n%s", run.err, run.output)
	}
	if !strings.Contains(run.output, "release: v1.2.3") {
		t.Errorf("pinned release not printed:\n%s", run.output)
	}
}

func TestInstallScriptReleaseFailures(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	cases := []struct {
		name   string
		config func(*installFixture)
		want   string
	}{
		{"missing sums", func(f *installFixture) { f.omitSums = true }, "no sha256sums"},
		{"missing binary", func(f *installFixture) { f.omitBin = true }, "no asset named"},
		{"checksum mismatch", func(f *installFixture) {
			f.sums = strings.Repeat("0", 64) + "  hangar_v1.2.3_linux_" + runtime.GOARCH + "\n"
		}, "checksum mismatch"},
		{"private 404", func(f *installFixture) { f.metaCode = 404 }, "missing, private, or misnamed"},
		{"unauthorized 401", func(f *installFixture) { f.metaCode = 401 }, "credential is required"},
		{"forbidden 403", func(f *installFixture) { f.metaCode = 403 }, "permission denied"},
		{"rate limited 403", func(f *installFixture) { f.metaCode = 403; f.rateHit = true }, "rate limit"},
		{"rate limited 429", func(f *installFixture) { f.metaCode = 429 }, "rate limit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newInstallFixture(t, "v1.2.3")
			c.config(f)
			f.start()
			run := runInstaller(t, installScriptPath(t), f.env(t), "--dry-run")
			if run.err == nil {
				t.Fatalf("expected failure, got success:\n%s", run.output)
			}
			if !strings.Contains(run.output, c.want) {
				t.Errorf("output missing %q:\n%s", c.want, run.output)
			}
		})
	}
}

func TestInstallScriptNoSourceWithoutOptIn(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	// 127.0.0.1:1 refuses connections; metadata fails and no build is tried.
	run := runInstaller(t, installScriptPath(t), map[string]string{
		"HANGAR_API": "https://127.0.0.1:1",
	}, "--dry-run")
	if run.err == nil {
		t.Fatalf("unreachable API must fail, got success:\n%s", run.output)
	}
	if strings.Contains(run.output, "cloning") {
		t.Errorf("must not silently build from source:\n%s", run.output)
	}
	if !strings.Contains(run.output, "cannot reach") {
		t.Errorf("unreachable API hint missing:\n%s", run.output)
	}
}

func TestInstallScriptAbsentTools(t *testing.T) {
	dir := t.TempDir()
	for _, tool := range []string{"uname"} {
		src, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not available", tool)
		}
		if err := os.Symlink(src, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", installScriptPath(t))
	cmd.Env = []string{"PATH=" + dir}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("missing tools must fail:\n%s", out)
	}
	for _, tool := range []string{"curl", "jq", "sha256sum"} {
		if !strings.Contains(string(out), tool) {
			t.Errorf("missing-tool message should list %s:\n%s", tool, out)
		}
	}
}

func TestInstallScriptWrongPortRegression(t *testing.T) {
	requireTool(t, "curl")
	requireTool(t, "jq")
	requireTool(t, "sha256sum")
	f := newInstallFixture(t, "v1.2.3")
	f.start()
	run := runInstaller(t, installScriptPath(t), mergeEnv(f.env(t), map[string]string{
		"HANGAR_PORT": "18099",
	}), "--dry-run")
	if run.err != nil {
		t.Fatalf("dry run failed: %v\n%s", run.err, run.output)
	}
	if !strings.Contains(run.output, "127.0.0.1:18099") {
		t.Errorf("plan must show the requested port:\n%s", run.output)
	}
	if strings.Contains(run.output, "127.0.0.1:8080") {
		t.Errorf("plan must not fall back to 8080:\n%s", run.output)
	}
}

func TestInstallScriptFromSourceRejectsOldNode(t *testing.T) {
	dir := t.TempDir()
	writeFake(t, dir, "node", "#!/bin/sh\necho v20.18.0\n")
	writeFake(t, dir, "npm", "#!/bin/sh\nexit 0\n")
	writeFake(t, dir, "make", "#!/bin/sh\nexit 0\n")
	writeFake(t, dir, "git", "#!/bin/sh\nexit 0\n")
	writeFake(t, dir, "go", "#!/bin/sh\necho go1.27.3\n")
	run := runInstaller(t, installScriptPath(t), map[string]string{
		"PATH": dir + ":" + os.Getenv("PATH"),
	}, "--from-source", "--dry-run")
	if run.err == nil {
		t.Fatalf("Node 20.18 must be refused:\n%s", run.output)
	}
	if !strings.Contains(run.output, "Node ^20.19") {
		t.Errorf("Node hint missing:\n%s", run.output)
	}
}

func TestInstallScriptFromSourceRejectsOldGo(t *testing.T) {
	dir := t.TempDir()
	writeFake(t, dir, "node", "#!/bin/sh\necho v22.12.0\n")
	writeFake(t, dir, "npm", "#!/bin/sh\nexit 0\n")
	writeFake(t, dir, "make", "#!/bin/sh\nexit 0\n")
	writeFake(t, dir, "git", "#!/bin/sh\nfor a in \"$@\"; do dest=\"$a\"; done\nmkdir -p \"$dest\"\n: > \"$dest/go.mod\"\nexit 0\n")
	writeFake(t, dir, "go", "#!/bin/sh\necho go1.22.0\n")
	run := runInstaller(t, installScriptPath(t), map[string]string{
		"PATH": dir + ":" + os.Getenv("PATH"),
	}, "--from-source", "--dry-run")
	if run.err == nil {
		t.Fatalf("Go 1.22 must be refused:\n%s", run.output)
	}
	if !strings.Contains(run.output, "Go 1.27+") {
		t.Errorf("Go hint missing:\n%s", run.output)
	}
}

func TestInstallScriptHelpFromStdin(t *testing.T) {
	script, err := os.Open(installScriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer script.Close()
	cmd := exec.Command("sh", "-s", "--", "--help")
	cmd.Stdin = script
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh -s -- --help failed: %v\n%s", err, out)
	}
	for _, want := range []string{"hangar installer", "usage:", "--from-source"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("help missing %q:\n%s", want, out)
		}
	}
}

func TestInstallScriptSyntax(t *testing.T) {
	cmd := exec.Command("sh", "-n", installScriptPath(t))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sh -n failed: %v\n%s", err, out)
	}
}

func requireTool(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not installed", name)
	}
}

func writeFake(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}
