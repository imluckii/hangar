package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIsNewerTag(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.0.0", "v0.9.9", true},
		{"v0.9.9", "v1.0.0", false},
		{"v1.10.0", "v1.9.2", true}, // numeric, not lexicographic
		{"v1.2.3", "v1.2.3", false},
		{"v2.0", "v1.9.9", true},          // two-component tags
		{"v1.2", "v1.2.1", false},         // missing components are zero
		{"v1.2.3", "dev", true},           // dev build updates to any release
		{"v1.2.3", "v0.3.1-4-gabc", true}, // git-describe builds update once
		{"", "v1.0.0", false},             // nothing beats something
	}
	for _, c := range cases {
		if got := isNewerTag(c.latest, c.current); got != c.want {
			t.Errorf("isNewerTag(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestValidateReleaseTag(t *testing.T) {
	for _, ok := range []string{"v1.0.0", "v1.2.30"} {
		if err := validateReleaseTag(ok); err != nil {
			t.Errorf("%s should be stable: %v", ok, err)
		}
	}
	for _, bad := range []string{"v1.0.0-206-gaedf24c", "1.0.0", "dev", "v1.0", "v1.0.0+dirty", ""} {
		if err := validateReleaseTag(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestParseSumsStrict(t *testing.T) {
	good := strings.Repeat("a", 64) + "  hangar_v1_linux_amd64\n" + strings.Repeat("b", 64) + " *sha256sums\n"
	sums, err := parseSums([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if sums["hangar_v1_linux_amd64"] != strings.Repeat("a", 64) {
		t.Errorf("sums = %v", sums)
	}
	if sums["sha256sums"] != strings.Repeat("b", 64) {
		t.Errorf("star prefix should be stripped: %v", sums)
	}

	for name, body := range map[string]string{
		"short digest":   "abc  file\n",
		"too many parts": strings.Repeat("a", 64) + "  file extra\n",
		"path":           strings.Repeat("a", 64) + "  ../etc/passwd\n",
		"absolute":       strings.Repeat("a", 64) + "  /etc/passwd\n",
		"duplicate":      strings.Repeat("a", 64) + "  f\n" + strings.Repeat("b", 64) + "  f\n",
		"empty":          "",
	} {
		if _, err := parseSums([]byte(body)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestVerifySum(t *testing.T) {
	data := []byte("the new binary bytes")
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	if !verifySum(data, want) {
		t.Error("matching digest must verify")
	}
	if !verifySum(data, strings.ToUpper(want)) {
		t.Error("uppercase digest must verify")
	}
	if verifySum([]byte("tampered"), want) {
		t.Error("tampered data must fail")
	}
}

func TestParseUnitConfigPath(t *testing.T) {
	unit := `# /etc/systemd/system/hangar.service
[Unit]
Description=Hangar

[Service]
ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml
WorkingDirectory=/var/lib/hangar
`
	if got := parseUnitConfigPath(unit); got != "/var/lib/hangar/config.yaml" {
		t.Errorf("parseUnitConfigPath = %q", got)
	}
	if got := parseUnitConfigPath("ExecStart=/usr/local/bin/hangar serve\n"); got != "" {
		t.Errorf("no --config should give empty, got %q", got)
	}
	if got := parseUnitConfigPath("ExecStart=/x serve --config=/y.yaml\n"); got != "/y.yaml" {
		t.Errorf("--config= form: %q", got)
	}
}

func TestConfigPathForUnit(t *testing.T) {
	cases := []struct {
		unit string
		want string
	}{
		{
			"ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml\n",
			"/var/lib/hangar/config.yaml",
		},
		{
			"WorkingDirectory=/opt/hangar\nExecStart=/opt/hangar/hangar serve\n",
			"/opt/hangar/config.yaml",
		},
		{
			"ExecStart=/usr/local/bin/hangar serve\n",
			"/var/lib/hangar/config.yaml",
		},
	}
	for _, c := range cases {
		if got := configPathForUnit(c.unit); got != c.want {
			t.Errorf("configPathForUnit(%q) = %q, want %q", c.unit, got, c.want)
		}
	}
}

func TestHealthURLFromBind(t *testing.T) {
	cases := []struct {
		bind, want string
	}{
		{":8080", "http://127.0.0.1:8080/health"},
		{"0.0.0.0:18099", "http://127.0.0.1:18099/health"},
		{"127.0.0.1:8080", "http://127.0.0.1:8080/health"},
		{"localhost:9000", "http://localhost:9000/health"},
		{"[::1]:9000", "http://[::1]:9000/health"},
		{"::1:9000", "http://127.0.0.1::1:9000/health"}, // not host:port; left for the listener
	}
	for _, c := range cases {
		if got := healthURLFromBind(c.bind); got != c.want {
			t.Errorf("healthURLFromBind(%q) = %q, want %q", c.bind, got, c.want)
		}
	}
}

func TestIsLocalHealthURL(t *testing.T) {
	for url, want := range map[string]bool{
		"http://127.0.0.1:8080/health": true,
		"http://[::1]:8080/health":     true,
		"http://localhost:8080/health": true,
		"https://example.com/health":   false,
	} {
		if got := isLocalHealthURL(url); got != want {
			t.Errorf("isLocalHealthURL(%q) = %v", url, got)
		}
	}
}

func TestInstallAndBackupBinary(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "hangar")
	if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	bak, err := backupBinary(dst)
	if err != nil {
		t.Fatal(err)
	}
	if bak != dst+".hangar-prev" {
		t.Errorf("backup path = %q", bak)
	}
	if got, _ := os.ReadFile(bak); string(got) != "old" {
		t.Errorf("backup content = %q", got)
	}

	if err := installBinary(dst, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("after swap = %q, want new", got)
	}
	info, _ := os.Stat(dst)
	if info.Mode().Perm() != 0o755 {
		t.Errorf("perms = %v, want 0755", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 { // binary + backup
		for _, e := range entries {
			t.Logf("left over: %s", e.Name())
		}
		t.Errorf("dir has %d entries, want 2 (binary + backup)", len(entries))
	}
}

// ---- release fixture -------------------------------------------------------

type ghFixture struct {
	t        *testing.T
	repo     string
	tag      string
	binary   []byte
	sums     string
	omitSums bool
	omitBin  bool
	metaCode int
	rateHit  bool
	assetURL string // override for the binary asset URL
	delay    time.Duration
	redirect *httptest.Server

	mu       sync.Mutex
	authSeen []string
	paths    []string // every request's path, in order
	server   *httptest.Server
}

func newGHFixture(t *testing.T, tag string) *ghFixture {
	t.Helper()
	f := &ghFixture{t: t, repo: "o/r", tag: tag, binary: []byte(strings.Repeat("hangar-binary-", 64))}
	sum := sha256.Sum256(f.binary)
	f.sums = fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName(tag, "linux", "amd64"))
	return f
}

func (f *ghFixture) start() *httptest.Server {
	f.t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+f.repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-r.Context().Done():
				return
			}
		}
		if f.metaCode != 0 {
			if f.rateHit {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", "1700000000")
			}
			w.WriteHeader(f.metaCode)
			_, _ = w.Write([]byte(`{"message":"denied"}`))
			return
		}
		assets := []map[string]any{}
		if !f.omitBin {
			url := f.assetURL
			if url == "" {
				url = f.serverURL() + "/repos/" + f.repo + "/releases/assets/1"
			}
			assets = append(assets, map[string]any{
				"name": assetName(f.tag, "linux", "amd64"), "url": url, "size": len(f.binary),
			})
		}
		if !f.omitSums {
			assets = append(assets, map[string]any{
				"name": "sha256sums", "url": f.serverURL() + "/repos/" + f.repo + "/releases/assets/2", "size": len(f.sums),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "assets": assets})
	})
	mux.HandleFunc("/repos/"+f.repo+"/releases/assets/1", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		_, _ = w.Write(f.binary)
	})
	mux.HandleFunc("/repos/"+f.repo+"/releases/assets/2", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		_, _ = w.Write([]byte(f.sums))
	})
	mux.HandleFunc("/repos/"+f.repo+"/releases/assets/redirect", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		http.Redirect(w, r, f.redirect.URL+"/blob", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	f.t.Cleanup(srv.Close)
	f.server = srv
	return srv
}

func (f *ghFixture) recordAuth(r *http.Request) {
	f.mu.Lock()
	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
	f.paths = append(f.paths, r.URL.Path)
	f.mu.Unlock()
}

// hitsOn counts the requests that reached one path.
func (f *ghFixture) hitsOn(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range f.paths {
		if p == path {
			n++
		}
	}
	return n
}

func (f *ghFixture) serverURL() string {
	if f.server != nil {
		return f.server.URL
	}
	return ""
}

func (f *ghFixture) auths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.authSeen))
	copy(out, f.authSeen)
	return out
}

func TestRunUpdateSuccessPreservesConfig(t *testing.T) {
	savedMin, savedWait := minAssetBytes, healthWait
	minAssetBytes = 1
	healthWait = 2 * time.Second
	defer func() { minAssetBytes, healthWait = savedMin, savedWait }()

	f := newGHFixture(t, "v1.2.3")
	srv := f.start()
	dir := t.TempDir()
	target := filepath.Join(dir, "hangar")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  bind: \"127.0.0.1:18099\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(cfgPath)

	restarts := 0
	var out strings.Builder
	err := runUpdate(updateRuntime{
		Repo:        f.repo,
		API:         srv.URL,
		Token:       "sekret",
		Force:       true,
		Self:        target,
		Unit:        "hangar.service",
		UnitContent: "ExecStart=" + target + " serve --config " + cfgPath + "\n",
		HealthURL:   "http://127.0.0.1:19999/health",
		LocalHealth: true,
		Out:         &out,
		Restart: func(context.Context, string) error {
			restarts++
			return nil
		},
		WaitHealth:      func(context.Context, string, time.Duration, string) error { return nil },
		VerifyCandidate: func([]byte, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("update failed: %v\n%s", err, out.String())
	}
	got, _ := os.ReadFile(target)
	if string(got) != string(f.binary) {
		t.Errorf("binary not replaced")
	}
	if restarts != 1 {
		t.Errorf("restarts = %d, want 1", restarts)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(after) != string(before) {
		t.Error("config must be preserved byte-for-byte")
	}
	if _, err := os.Stat(target + ".hangar-prev"); !errors.Is(err, os.ErrNotExist) {
		t.Error("a successful update removes the backup")
	}
	for _, a := range f.auths() {
		if a != "Bearer sekret" {
			t.Errorf("every API request carried the token, got %q", a)
		}
	}
	if !strings.Contains(out.String(), "update complete") {
		t.Errorf("output missing completion:\n%s", out.String())
	}
}

func TestRunUpdateRollsBackOnBadHealth(t *testing.T) {
	savedMin := minAssetBytes
	minAssetBytes = 1
	defer func() { minAssetBytes = savedMin }()

	f := newGHFixture(t, "v1.2.3")
	srv := f.start()
	dir := t.TempDir()
	target := filepath.Join(dir, "hangar")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarts := 0
	var out strings.Builder
	err := runUpdate(updateRuntime{
		Repo:  f.repo,
		API:   srv.URL,
		Force: true,
		Self:  target,
		Unit:  "hangar.service",
		Out:   &out,
		Restart: func(context.Context, string) error {
			restarts++
			return nil
		},
		WaitHealth: func(context.Context, string, time.Duration, string) error {
			return errors.New("health never answered")
		},
		VerifyCandidate: func([]byte, string) error { return nil },
	})
	if err == nil {
		t.Fatal("a failed health check must fail the update")
	}
	got, _ := os.ReadFile(target)
	if string(got) != "old binary" {
		t.Errorf("binary after rollback = %q, want old binary", got)
	}
	if restarts != 2 {
		t.Errorf("restarts = %d, want 2 (new + rollback)", restarts)
	}
	if _, err := os.Stat(target + ".hangar-prev"); err != nil {
		t.Errorf("rollback keeps the backup: %v", err)
	}
	if !strings.Contains(out.String(), "previous binary restored") {
		t.Errorf("output must say it rolled back:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error should name the target: %v", err)
	}
}

func TestRollbackUnreadableBackupDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "hangar")
	err := rollbackUpdate(updateRuntime{Out: &strings.Builder{}},
		target, filepath.Join(dir, "missing-backup"), "v1", errors.New("boom"))
	if err == nil || !strings.Contains(err.Error(), "cannot read backup") {
		t.Fatalf("want an explicit read error, got %v", err)
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error should name the live binary: %v", err)
	}
}

func TestRunUpdateUnitless(t *testing.T) {
	savedMin := minAssetBytes
	minAssetBytes = 1
	defer func() { minAssetBytes = savedMin }()

	f := newGHFixture(t, "v1.2.3")
	srv := f.start()
	dir := t.TempDir()
	target := filepath.Join(dir, "hangar")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err := runUpdate(updateRuntime{
		Repo: f.repo, API: srv.URL, Force: true, Self: target, Out: &out,
		Restart: func(context.Context, string) error { t.Fatal("no unit, no restart"); return nil },
		WaitHealth: func(context.Context, string, time.Duration, string) error {
			t.Fatal("no unit, no health wait")
			return nil
		},
		VerifyCandidate: func([]byte, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no systemd unit found") {
		t.Errorf("output should say the binary was updated without a unit:\n%s", out.String())
	}
}

func TestRunUpdateFailureCases(t *testing.T) {
	savedMin := minAssetBytes
	minAssetBytes = 1
	defer func() { minAssetBytes = savedMin }()

	cases := []struct {
		name   string
		config func(*ghFixture)
		want   string
	}{
		{"missing binary", func(f *ghFixture) { f.omitBin = true }, "no binary for linux/amd64"},
		{"missing sums", func(f *ghFixture) { f.omitSums = true }, "no sha256sums"},
		{"corrupt hash", func(f *ghFixture) { f.sums = strings.Repeat("0", 64) + "  hangar_v1.2.3_linux_amd64\n" }, "checksum mismatch"},
		{"private 404", func(f *ghFixture) { f.metaCode = 404 }, "missing, private, or misnamed"},
		{"unauthenticated 401", func(f *ghFixture) { f.metaCode = 401 }, "credential is required"},
		{"forbidden", func(f *ghFixture) { f.metaCode = 403 }, "permission denied"},
		{"rate limited", func(f *ghFixture) { f.metaCode = 403; f.rateHit = true }, "rate limit"},
		{"too many", func(f *ghFixture) { f.metaCode = 429 }, "rate limit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newGHFixture(t, "v1.2.3")
			c.config(f)
			srv := f.start()
			dir := t.TempDir()
			target := filepath.Join(dir, "hangar")
			if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			err := runUpdate(updateRuntime{
				Repo: f.repo, API: srv.URL, Force: true, Self: target, Out: &strings.Builder{},
				Restart:         func(context.Context, string) error { return nil },
				WaitHealth:      func(context.Context, string, time.Duration, string) error { return nil },
				VerifyCandidate: func([]byte, string) error { return nil },
			})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
			got, _ := os.ReadFile(target)
			if string(got) != "old" {
				t.Errorf("failed update must keep the old binary, got %q", got)
			}
		})
	}
}

func TestRunUpdateRefusesWrongAssetOriginAndRepo(t *testing.T) {
	savedMin := minAssetBytes
	minAssetBytes = 1
	defer func() { minAssetBytes = savedMin }()

	for name, url := range map[string]string{
		"off origin": "https://evil.example/repos/o/r/releases/assets/1",
		"wrong repo": "SERVER/repos/other/repo/releases/assets/1",
	} {
		t.Run(name, func(t *testing.T) {
			f := newGHFixture(t, "v1.2.3")
			srv := f.start()
			if url == "SERVER/repos/other/repo/releases/assets/1" {
				url = srv.URL + "/repos/other/repo/releases/assets/1"
			}
			f.assetURL = url
			err := runUpdate(updateRuntime{
				Repo: f.repo, API: srv.URL, Force: true, Self: filepath.Join(t.TempDir(), "hangar"), Out: &strings.Builder{},
				Restart:         func(context.Context, string) error { return nil },
				WaitHealth:      func(context.Context, string, time.Duration, string) error { return nil },
				VerifyCandidate: func([]byte, string) error { return nil },
			})
			if err == nil || !strings.Contains(err.Error(), "refusing") {
				t.Fatalf("error = %v, want a refusal", err)
			}
		})
	}
}

func TestRunUpdateStalledMetadataTimesOut(t *testing.T) {
	savedTimeout, savedMin := metadataTimeout, minAssetBytes
	metadataTimeout = 50 * time.Millisecond
	minAssetBytes = 1
	defer func() { metadataTimeout, minAssetBytes = savedTimeout, savedMin }()

	f := newGHFixture(t, "v1.2.3")
	f.delay = 500 * time.Millisecond
	srv := f.start()
	err := runUpdate(updateRuntime{
		Repo: f.repo, API: srv.URL, Force: true, Self: filepath.Join(t.TempDir(), "hangar"), Out: &strings.Builder{},
		Restart:         func(context.Context, string) error { return nil },
		WaitHealth:      func(context.Context, string, time.Duration, string) error { return nil },
		VerifyCandidate: func([]byte, string) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want a timeout", err)
	}
}

func TestRedirectDropsAuthorization(t *testing.T) {
	var finalAuth string
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		finalAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("asset"))
	}))
	defer final.Close()

	f := newGHFixture(t, "v1.2.3")
	f.redirect = final
	f.assetURL = ""
	srv := f.start()
	f.assetURL = srv.URL + "/repos/" + f.repo + "/releases/assets/redirect"

	client := &apiClient{
		base:  mustURL(t, srv.URL),
		token: "sekret",
		http:  newAPIHTTPClient(mustURL(t, srv.URL)),
	}
	asset := &releaseAsset{Name: "x", URL: f.assetURL}
	if _, err := client.downloadAsset(context.Background(), f.repo, asset, time.Second); err != nil {
		t.Fatal(err)
	}
	if finalAuth != "" {
		t.Errorf("redirect to another origin must not forward Authorization, got %q", finalAuth)
	}
}

func TestParseAPIOrigin(t *testing.T) {
	if _, err := parseAPIOrigin("https://api.github.com"); err != nil {
		t.Errorf("github API should parse: %v", err)
	}
	for _, bad := range []string{"http://github.com", "ftp://x", "not a url", ""} {
		if _, err := parseAPIOrigin(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, err := parseAPIOrigin("http://127.0.0.1:9999"); err != nil {
		t.Errorf("loopback http is allowed for tests/mirrors: %v", err)
	}
}

func TestVerifyCandidateVersion(t *testing.T) {
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	good := []byte("#!/bin/sh\necho 'hangar v1.2.3 (commit abc, built now)'\n")
	if err := verifyCandidateVersion(good, "v1.2.3"); err != nil {
		t.Errorf("matching version: %v", err)
	}
	bad := []byte("#!/bin/sh\necho 'hangar v9.9.9 (commit abc, built now)'\n")
	if err := verifyCandidateVersion(bad, "v1.2.3"); err == nil {
		t.Error("mismatched version must fail")
	}
	if err := verifyCandidateVersion([]byte("not a binary"), "v1.2.3"); err == nil {
		t.Error("an unrunnable candidate must fail")
	}
}

func TestWaitHealthyVersion(t *testing.T) {
	saved := healthPollInterval
	healthPollInterval = 5 * time.Millisecond
	defer func() { healthPollInterval = saved }()

	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if n < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"v1.2.3"}`))
	}))
	defer srv.Close()
	if err := waitHealthyVersion(context.Background(), srv.URL+"/health", time.Second, "v1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := waitHealthyVersion(context.Background(), srv.URL+"/health", 50*time.Millisecond, "v9.9.9"); err == nil {
		t.Fatal("a version mismatch must not be accepted")
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUnitBaseName(t *testing.T) {
	cases := map[string]string{
		"hangar":                        "hangar.service",
		"hangar.service":                "hangar.service",
		"/etc/systemd/system/x.service": "x.service",
		"hangar-selftest":               "hangar-selftest.service",
	}
	for in, want := range cases {
		if got := unitBaseName(in); got != want {
			t.Errorf("unitBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseUnitExecStartBinary(t *testing.T) {
	cases := []struct {
		unit, want string
	}{
		{"ExecStart=/usr/local/bin/hangar serve --config /var/lib/hangar/config.yaml\n", "/usr/local/bin/hangar"},
		{`ExecStart="/opt/my hangar/hangar" serve` + "\n", "/opt/my hangar/hangar"},
		{"WorkingDirectory=/x\n", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseUnitExecStartBinary(c.unit); got != c.want {
			t.Errorf("parseUnitExecStartBinary(%q) = %q, want %q", c.unit, got, c.want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{90 * time.Second, "1m 30s"},
		{5 * time.Minute, "5m 0s"},
		{2*time.Hour + 10*time.Minute, "2h 10m"},
		{52*time.Hour + 30*time.Minute, "2d 4h"},
	}
	for _, c := range cases {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("formatDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
