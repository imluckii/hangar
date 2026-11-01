package server

import (
	// the installer ships inside the binary: any running hangar can seed
	// new hosts with curl -fsSL https://<host>/install.sh | sh
	_ "embed"
	"io"
	"net/http"
)

//go:embed install.sh
var installScript string

// registerInstallScript serves the installer publicly, mirroring
// /connect.sh: plain text, no auth — the script contains no secrets and IS
// the install path.
func (s *Server) registerInstallScript(mux *http.ServeMux) {
	mux.HandleFunc("GET /install.sh", s.handleInstallScript)
}

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = io.WriteString(w, installScript)
}
