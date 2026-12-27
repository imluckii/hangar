package server

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// withDist swaps the embedded panel for a tiny fixture so SPA routing can be
// exercised without a Vite build.
func withDist(t *testing.T) {
	t.Helper()
	old := distFS
	distFS = fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<!doctype html><div id=app>spa</div>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('x')")},
	}
	t.Cleanup(func() { distFS = old })
}

func doStatic(t *testing.T, s *Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

// TestStaticReservedPrefixes: /v0 and /v1 are engine namespaces even when no
// route matches, so a typo or a probe never receives the panel HTML.
func TestStaticReservedPrefixes(t *testing.T) {
	withDist(t)
	s, _ := relayHarness(t, "codex", nil)
	for _, path := range []string{"/v0", "/v0/", "/v0/management/usage", "/v1", "/v1/unknown", "/api", "/api/nope"} {
		w := doStatic(t, s, http.MethodGet, path)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "spa") {
			t.Errorf("%s served the SPA", path)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("%s content type = %q, want JSON", path, ct)
		}
		var envelope struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Error.Message != "not found" {
			t.Errorf("%s body = %s", path, w.Body.String())
		}
	}
}

// TestStaticSPADeepLink: a client route with no file behind it returns the
// app shell so a reload keeps the route; a missing asset 404s instead.
func TestStaticSPADeepLink(t *testing.T) {
	withDist(t)
	s, _ := relayHarness(t, "codex", nil)

	w := doStatic(t, s, http.MethodGet, "/panel/settings")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "id=app") {
		t.Fatalf("deep link = %d %q", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("index cache = %q, want no-store", cc)
	}

	asset := doStatic(t, s, http.MethodGet, "/assets/app.js")
	if asset.Code != http.StatusOK || asset.Body.String() != "console.log('x')" {
		t.Fatalf("asset = %d %q", asset.Code, asset.Body.String())
	}
	if cc := asset.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset cache = %q, want immutable", cc)
	}

	missing := doStatic(t, s, http.MethodGet, "/assets/missing.js")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing asset = %d, want 404", missing.Code)
	}

	head := doStatic(t, s, http.MethodHead, "/panel/settings")
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD deep link = %d body=%d", head.Code, head.Body.Len())
	}
}

// TestStaticWithoutBuild: with only the committed placeholder, the SPA
// fallback reports honestly instead of serving an empty 200.
func TestStaticWithoutBuild(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	if _, err := fs.Stat(distFS, "index.html"); err == nil {
		t.Skip("web/dist is built in this checkout")
	}
	w := doStatic(t, s, http.MethodGet, "/panel/settings")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unbuilt panel deep link = %d, want 404", w.Code)
	}
}

func TestPanelAssetEncoding(t *testing.T) {
	withDist(t)
	s, _ := relayHarness(t, "codex", nil)
	want := strings.Repeat("console.log('hello');", 1024)
	distFS.(fstest.MapFS)["assets/app.js"].Data = []byte(want)
	for _, tc := range []struct {
		encoding string
		gzip     bool
	}{{"br, gzip", true}, {"GZip; q=0.5", true}, {"*", true}, {"*, gzip;q=0", false}, {"gzip;q=0.0", false}, {"br", false}, {"", false}} {
		r := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		r.Header.Set("Accept-Encoding", tc.encoding)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if (w.Header().Get("Content-Encoding") == "gzip") != tc.gzip ||
			!strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Accept-Encoding") {
			t.Fatalf("encoding %q: %v", tc.encoding, w.Header())
		}
		var body io.Reader = w.Body
		if tc.gzip {
			gz, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			defer gz.Close()
			body = gz
		}
		if data, err := io.ReadAll(body); err != nil || string(data) != want {
			t.Fatalf("encoding %q: length %d, err=%v", tc.encoding, len(data), err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	r.Header.Set("Range", "bytes=0-6")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "console" {
		t.Fatalf("range response %d: %s", w.Code, w.Body)
	}
	if cc := doStatic(t, s, http.MethodGet, "/index.html").Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("index cache: %q", cc)
	}
}
