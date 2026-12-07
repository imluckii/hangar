package server

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/imluckii/hangar/web"
)

// The panel ships inside the binary: web/dist is embedded at build time and
// served at /. /api, /v1 and /health are reserved for the engine; every other
// unknown path falls back to index.html so client-side routes survive reloads
// and deep links.

// distFS is the embedded web/dist tree.
var distFS = func() fs.FS {
	sub, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		panic("server: embedded panel missing: " + err.Error())
	}
	return sub
}()

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/v1" || strings.HasPrefix(p, "/v1/") ||
		p == "/v0" || strings.HasPrefix(p, "/v0/") ||
		p == "/health" {
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
		return
	}
	if serveAsset(w, r, strings.TrimPrefix(p, "/")) {
		return
	}
	// SPA history fallback: client routes have no file behind them.
	// Asset-looking paths (favicon.ico, missing files) 404 honestly.
	if path.Ext(p) != "" {
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error")
		return
	}
	serveIndex(w, r)
}

// serveAsset writes one embedded file; it reports whether the file existed.
func serveAsset(w http.ResponseWriter, r *http.Request, name string) bool {
	if name == "" {
		return false
	}
	f, err := distFS.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	if strings.HasPrefix(name, "assets/") {
		// Hashed filenames: content-addressed, cache forever.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, path.Base(name), st.ModTime(), rs)
	return true
}

// serveIndex writes dist/index.html (no-cache so deploys are picked up).
func serveIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(distFS, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "panel not built into this binary", "invalid_request_error")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// no-store, not no-cache: a heuristic-cached index.html references the
	// previous deploy's asset hash and the user runs the old panel (paid for
	// with a "did you even deploy" round on 2026-11-28).
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}
