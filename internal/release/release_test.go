package release

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStableAndIsNewer(t *testing.T) {
	for _, ok := range []string{"v1.0.0", "v1.2.30"} {
		if !Stable(ok) {
			t.Errorf("%s should be stable", ok)
		}
		if err := Validate(ok); err != nil {
			t.Errorf("%s should validate: %v", ok, err)
		}
	}
	for _, bad := range []string{"v1.0.0-206-gaedf24c", "1.0.0", "dev", "v1.0", "v1.0.0+dirty", ""} {
		if Stable(bad) {
			t.Errorf("%q must not be stable", bad)
		}
		if err := Validate(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.0.0", "v0.9.9", true},
		{"v0.9.9", "v1.0.0", false},
		{"v1.10.0", "v1.9.2", true}, // numeric, not lexicographic
		{"v1.2.3", "v1.2.3", false},
		{"v2.0", "v1.9.9", true},                      // two-component tags
		{"v1.2", "v1.2.1", false},                     // missing components are zero
		{"v1.2.3", "dev", true},                       // a dev build updates to any release
		{"v1.2.3", "v0.3.1-4-gabc", true},             // git-describe builds update to a later tag
		{"v1.2.1", "v1.2.1-42-g614e6c2", false},       // a build past its tag is ahead of it, not behind
		{"v1.2.1", "v1.2.1-42-g614e6c2-dirty", false}, // a dirty stamp changes nothing
		{"v1.2.2", "v1.2.1-42-g614e6c2", true},        // a later tag still updates
		{"v1.2.0", "v1.2.1-42-g614e6c2", false},
		{"v1.2.1-50-gabc1234", "v1.2.1-42-gdef5678", true}, // two builds of one tag: the further one wins
		{"v1.2.1-3-gabc1234", "v1.2.1-42-gdef5678", false},
		{"", "v1.0.0", false}, // nothing beats something
	}
	for _, c := range cases {
		if got := IsNewer(c.latest, c.current); got != c.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestUnitNamesAndPaths(t *testing.T) {
	for unit, base := range map[string]string{
		"":                              "hangar",
		"hangar":                        "hangar",
		"hangar.service":                "hangar",
		"/etc/systemd/system/x.service": "x",
		"/etc/systemd/system/y.path":    "y",
		"hangar-selftest.service":       "hangar-selftest",
		"/etc/systemd/system/nosuffix":  "nosuffix",
	} {
		if got := UnitBase(unit); got != base {
			t.Errorf("UnitBase(%q) = %q, want %q", unit, got, base)
		}
	}
	if got := RuntimeDir("hangar.service"); got != "/run/hangar" {
		t.Errorf("RuntimeDir = %q", got)
	}
	if got := FlagPath("hangar"); got != "/run/hangar/update-request" {
		t.Errorf("FlagPath = %q", got)
	}
	if got := FlagPath("/etc/systemd/system/hangar-test.service"); got != "/run/hangar-test/update-request" {
		t.Errorf("custom FlagPath = %q", got)
	}
	if got := StatusPath("/var/lib/hangar/config.yaml"); got != "/var/lib/hangar/update-status.json" {
		t.Errorf("StatusPath = %q", got)
	}
	if HelperService("hangar.service") != "hangar-update.service" || HelperPath("hangar") != "hangar-update.path" {
		t.Errorf("helper unit names = %q / %q", HelperService("hangar.service"), HelperPath("hangar"))
	}
}

func TestRequestRoundTripAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FlagFile)
	if _, err := ReadRequest(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing flag must answer ErrNotExist, got %v", err)
	}
	req := Request{ID: NewID(), RequestedAt: time.Now().UTC().Truncate(time.Second), From: "v1.0.0", To: "v1.1.0", Repo: DefaultRepo}
	if len(req.ID) != 32 {
		t.Errorf("id = %q", req.ID)
	}
	if err := WriteRequest(path, req); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("flag mode = %v, want 0644 (root reads it)", fi.Mode().Perm())
	}
	got, err := ReadRequest(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != req.ID || got.From != "v1.0.0" || got.To != "v1.1.0" || got.Repo != DefaultRepo {
		t.Errorf("round trip = %+v", got)
	}
	// no temp file is left behind: the directory watches would see it
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("dir has %d entries, want the flag alone", len(entries))
	}
	// malformed and non-regular flags are refused, never guessed at
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRequest(path); err == nil {
		t.Error("a malformed flag must be refused")
	}
	if err := os.WriteFile(path, []byte(`{"id":"../x","requested_at":"2026-01-01T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRequest(path); err == nil {
		t.Error("an id outside the accepted shape must be refused")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRequest(path); err == nil {
		t.Error("a symlinked flag must be refused")
	}
}

func TestStatusRoundTripAndClip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, StatusFile)
	if _, err := ReadStatus(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing status: %v", err)
	}
	st := Status{
		ID: NewID(), State: StateFailed, StartedAt: time.Now().UTC(),
		From: "v1.0.0", To: "v1.1.0", RolledBack: true,
		Error: "boom\n\b" + strings.Repeat("e", 500),
		Log:   strings.Repeat("l", MaxLogBytes+10),
	}
	if err := WriteStatus(path, st); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("status mode = %v, want 0644 so the service can read what root wrote", fi.Mode().Perm())
	}
	got, err := ReadStatus(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateFailed || !got.RolledBack || got.To != "v1.1.0" {
		t.Errorf("round trip = %+v", got)
	}
	if len(got.Error) != MaxFieldRunes || strings.ContainsAny(got.Error, "\n\b") {
		t.Errorf("error was not clipped to clean text: %q", got.Error)
	}
	if len(got.Log) != MaxLogBytes {
		t.Errorf("log kept %d bytes, want %d", len(got.Log), MaxLogBytes)
	}
	if err := os.WriteFile(path, []byte(`{"id":"a","state":"weird"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatus(path); err == nil {
		t.Error("an unknown state must be refused")
	}
	var zero Status
	if err := WriteStatus(filepath.Join(dir, "gone", StatusFile), zero); err == nil {
		t.Error("writing into a missing directory must fail, not silently create one")
	}
}

// ---- the anonymous release read ----

type ghServer struct {
	mu       sync.Mutex
	hits     int
	inm      []string
	tag      string
	etag     string
	code     int
	rateLeft string
	reset    string
	srv      *httptest.Server
}

func (g *ghServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/r/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.hits++
		g.inm = append(g.inm, r.Header.Get("If-None-Match"))
		if g.code != 0 {
			if g.rateLeft != "" {
				w.Header().Set("X-RateLimit-Remaining", g.rateLeft)
			}
			if g.reset != "" {
				w.Header().Set("X-RateLimit-Reset", g.reset)
			}
			w.WriteHeader(g.code)
			_, _ = w.Write([]byte(`{"message":"denied"}`))
			return
		}
		if g.etag != "" && r.Header.Get("If-None-Match") == g.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if g.etag != "" {
			w.Header().Set("ETag", g.etag)
		}
		_, _ = w.Write([]byte(`{"tag_name":"` + g.tag + `","assets":[]}`))
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g.srv
}

func TestFetchLatestCachesWithETag(t *testing.T) {
	g := &ghServer{tag: "v1.2.0", etag: `W/"abc"`}
	srv := g.start(t)
	api := srv.URL

	first, err := FetchLatest(context.Background(), nil, api, "o/r", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Tag != "v1.2.0" || first.ETag != `W/"abc"` || first.Unchanged {
		t.Errorf("first read = %+v", first)
	}
	second, err := FetchLatest(context.Background(), nil, api, "o/r", first.ETag)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Unchanged || second.Tag != "" {
		t.Errorf("a matching validator must answer Unchanged, got %+v", second)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.inm) != 2 || g.inm[0] != "" || g.inm[1] != `W/"abc"` {
		t.Errorf("If-None-Match sent = %q", g.inm)
	}
}

func TestFetchLatestRefusals(t *testing.T) {
	// the origin rule is the updater's: https, or loopback http for tests
	for _, bad := range []string{"http://github.com", "ftp://x", "not a url", ""} {
		if _, err := FetchLatest(context.Background(), nil, bad, "o/r", ""); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	g := &ghServer{code: http.StatusForbidden, rateLeft: "0", reset: "1900000000"}
	srv := g.start(t)
	_, err := FetchLatest(context.Background(), nil, srv.URL, "o/r", "")
	if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "2030") {
		t.Fatalf("rate limited read = %v, want the rate limit with its reset", err)
	}
	g.mu.Lock()
	g.code = http.StatusNotFound
	g.mu.Unlock()
	if _, err := FetchLatest(context.Background(), nil, srv.URL, "o/r", ""); err == nil || !strings.Contains(err.Error(), "missing, private, or misnamed") {
		t.Fatalf("404 read = %v", err)
	}
	g.mu.Lock()
	g.code = http.StatusUnauthorized
	g.mu.Unlock()
	if _, err := FetchLatest(context.Background(), nil, srv.URL, "o/r", ""); err == nil || !strings.Contains(err.Error(), "credential is required") {
		t.Fatalf("401 read = %v", err)
	}
	g.mu.Lock()
	g.code = http.StatusInternalServerError
	g.mu.Unlock()
	if _, err := FetchLatest(context.Background(), nil, srv.URL, "o/r", ""); err == nil || !strings.Contains(err.Error(), "answered 500") {
		t.Fatalf("500 read = %v", err)
	}
}

func TestFetchLatestNeverFollowsAnotherOrigin(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer elsewhere.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusFound)
	}))
	defer origin.Close()
	got, err := FetchLatest(context.Background(), nil, origin.URL, "o/r", "")
	if err == nil {
		t.Fatalf("a redirect off the origin was followed: %+v", got)
	}
	if got.Tag != "" {
		t.Errorf("tag from another origin = %q", got.Tag)
	}
}

func TestRateLimitReset(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := map[string]*http.Header{
		"reset header": {"X-Ratelimit-Reset": {"1700000600"}},
		"retry after":  {"Retry-After": {"120"}},
		"nothing":      {},
	}
	want := map[string]time.Duration{"reset header": 600 * time.Second, "retry after": 120 * time.Second, "nothing": 0}
	for name, h := range cases {
		resp := &http.Response{Header: *h}
		at := RateLimitReset(resp, now)
		if want[name] == 0 {
			if !at.IsZero() {
				t.Errorf("%s: reset = %v, want the zero time", name, at)
			}
			continue
		}
		if got := at.Sub(now); got != want[name] {
			t.Errorf("%s: reset in %v, want %v", name, got, want[name])
		}
	}
	if at := RateLimitReset(&http.Response{Header: http.Header{"X-Ratelimit-Reset": {"1600000000"}}}, now); !at.IsZero() {
		t.Errorf("a reset already passed must answer the zero time, got %v", at)
	}
	if IsRateLimited(&http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}) != true {
		t.Error("429 is a rate limit")
	}
	if IsRateLimited(&http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"X-Ratelimit-Remaining": {"42"}}}) {
		t.Error("a 403 with budget left is not a rate limit")
	}
}

// The package must stay free of the server and command packages (they both
// import it), and a JSON status decodes with the field names the panel reads.
func TestStatusWireNames(t *testing.T) {
	raw := `{"id":"a1","state":"done","started_at":"2026-12-14T10:00:00Z","finished_at":"2026-12-14T10:01:00Z","from":"v1.0.0","to":"v1.1.0","version":"v1.1.0"}`
	var st Status
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(st)
	for _, name := range []string{`"id":"a1"`, `"state":"done"`, `"started_at"`, `"finished_at"`, `"from":"v1.0.0"`, `"to":"v1.1.0"`, `"version":"v1.1.0"`} {
		if !strings.Contains(string(out), name) {
			t.Errorf("status wire lacks %s: %s", name, out)
		}
	}
	if strings.Contains(string(out), `"rolled_back":false`) {
		t.Errorf("an uneventful flag must stay off the wire: %s", out)
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	var tail Tail
	for i := 0; i < 1000; i++ {
		if _, err := tail.Write([]byte("0123456789")); err != nil {
			t.Fatal(err)
		}
	}
	got := tail.String()
	if len(got) != MaxLogBytes {
		t.Fatalf("tail kept %d bytes, want %d", len(got), MaxLogBytes)
	}
	if !strings.HasSuffix(got, "0123456789") {
		t.Error("the tail must keep the end of the output")
	}
}

func TestUnitEnvironment(t *testing.T) {
	unit := helperUnitText
	env := UnitEnvironment(unit)
	cases := map[string]string{
		"HANGAR_REPO": "someone/fork",
		"HANGAR_API":  "https://api.github.com",
		"HOME":        "/var/lib/hangar",
		"A":           "1",
		"B":           "2 2",
		"C":           "3",
	}
	for k, want := range cases {
		if env[k] != want {
			t.Errorf("env[%s] = %q, want %q", k, env[k], want)
		}
	}
	if len(env) != len(cases) {
		t.Errorf("env = %v", env)
	}
}

const helperUnitText = `# Managed
[Service]
Environment=HOME=/var/lib/hangar
Environment=HANGAR_REPO=someone/fork
Environment="HANGAR_API=https://api.github.com"
Environment=A=1 B="2 2"
# Environment=IGNORED=1
Environment=C=3
ExecStart=/bin/true update --requested
`
