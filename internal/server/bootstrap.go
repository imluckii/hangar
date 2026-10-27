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
// effective bind is therefore loopback-only while no password is set — no
// flag can widen it; once a password exists, server.bind (or --bind) applies
// verbatim — including ":8080", which is a deliberate opt-in to LAN
// exposure.

// EffectiveBind decides the address `serve` listens on.
//
// With an admin password set, flagBind wins verbatim (an operator typing an
// address is explicit intent), then server.bind from config.
//
// While admin.password_hash is empty the listener stays loopback no matter
// what: the flag (or config) may pick the port or another loopback host,
// never a wider one — "0.0.0.0:1234" becomes "127.0.0.1:1234". The second
// return value reports whether this first-run loopback lock is active.
func EffectiveBind(cfg *config.Config, flagBind string) (string, bool) {
	if cfg.Admin.PasswordHash != "" {
		if flagBind != "" {
			return flagBind, false
		}
		return cfg.Server.Bind, false
	}
	// First run: loopback only. The flag/config chooses the port.
	base := flagBind
	if base == "" {
		base = cfg.Server.Bind
	}
	host, port, err := net.SplitHostPort(base)
	if err != nil {
		// Not host:port (e.g. bare port): let the listener produce the
		// error rather than silently rewriting the operator's input.
		return base, true
	}
	if IsLoopbackHost(host) {
		return base, true
	}
	return net.JoinHostPort("127.0.0.1", port), true
}

// IsLoopbackHost reports whether a host part (no port) only accepts
// connections from the machine itself (127.x, ::1, localhost). "" and
// wildcard names are reachable from the network and therefore not loopback.
func IsLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackBind reports whether bind only accepts connections from the
// machine itself (127.x, ::1, localhost). ":8080" and "0.0.0.0:8080" are
// reachable from the network and therefore not loopback.
func IsLoopbackBind(bind string) bool {
	host, _, err := net.SplitHostPort(bind)
	if err != nil {
		return false
	}
	return IsLoopbackHost(host)
}
