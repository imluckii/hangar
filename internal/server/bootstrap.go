package server

import (
	"net"
	"strings"

	"github.com/imluckii/hangar/internal/config"
)

// First-run security rules for the listen address.
//
// Until an admin password exists the panel and admin API are wide open by
// definition (the session guard passes while password_hash is empty), so a
// fresh instance must not bind on anything the outside world can reach. The
// effective bind is therefore loopback-only while no password is set; once a
// password exists, server.bind from config applies verbatim — including
// ":8080", which is a deliberate opt-in to LAN exposure.

// EffectiveBind decides the address `serve` listens on.
//
// flagBind (from --bind) always wins verbatim: an operator typing an address
// is explicit intent. Otherwise, while admin.password_hash is empty the
// config bind is forced to 127.0.0.1 on the same port; with a password set
// the config bind applies as-is. The second return value reports whether the
// loopback override kicked in (first-run state).
func EffectiveBind(cfg *config.Config, flagBind string) (string, bool) {
	if flagBind != "" {
		return flagBind, false
	}
	bind := cfg.Server.Bind
	if cfg.Admin.PasswordHash != "" {
		return bind, false
	}
	_, port, err := net.SplitHostPort(bind)
	if err != nil {
		// Let the listener produce the error; do not silently change it.
		return bind, false
	}
	return net.JoinHostPort("127.0.0.1", port), true
}

// IsLoopbackBind reports whether bind only accepts connections from the
// machine itself (127.x, ::1, localhost). ":8080" and "0.0.0.0:8080" are
// reachable from the network and therefore not loopback.
func IsLoopbackBind(bind string) bool {
	host, _, err := net.SplitHostPort(bind)
	if err != nil {
		return false
	}
	if host == "" || strings.EqualFold(host, "localhost") {
		return strings.EqualFold(host, "localhost")
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
