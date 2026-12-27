package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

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
	if p == "/index.html" {
		serveIndex(w, r)
		return
	}
	if s.serveAsset(w, r, strings.TrimPrefix(p, "/")) {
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
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) bool {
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
	if strings.HasPrefix(name, "assets/") && !strings.HasPrefix(name, "assets/fonts/") {
		// Hashed filenames: content-addressed, cache forever.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	// Keep range requests on the original representation. Fonts already
	// use WOFF2 compression. Streaming/API responses never pass this path.
	if ext := path.Ext(name); ext == ".js" || ext == ".css" {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") == "" && acceptsGzip(r.Header.Values("Accept-Encoding")) {
			if data := s.compressedAsset(name); data != nil {
				rs = bytes.NewReader(data)
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			}
		}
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

// An explicit gzip preference takes precedence over a wildcard.
func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for item := range strings.SplitSeq(header, ",") {
			name, param, weighted := strings.Cut(item, ";")
			name = strings.TrimSpace(name)
			if name != "*" && !strings.EqualFold(name, "gzip") {
				continue
			}
			enabled := true
			if weighted {
				key, value, ok := strings.Cut(param, "=")
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				enabled = ok && strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
			}
			if name != "*" {
				return enabled
			}
			wildcard = enabled
		}
	}
	return wildcard
}

func (s *Server) compressedAsset(name string) []byte {
	load, ok := s.panelGzip.Load(name)
	if !ok {
		load, _ = s.panelGzip.LoadOrStore(name, sync.OnceValue(func() []byte {
			data, err := fs.ReadFile(distFS, name)
			if err != nil {
				return nil
			}
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			_, err = zw.Write(data)
			if zw.Close() != nil || err != nil || buf.Len() >= len(data) {
				return nil
			}
			return buf.Bytes()
		}))
	}
	return load.(func() []byte)()
}
