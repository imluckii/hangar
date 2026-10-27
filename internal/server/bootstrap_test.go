package server_test

import (
	"testing"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/server"
)

func TestEffectiveBindFirstRunForcesLoopback(t *testing.T) {
	cases := []struct {
		name       string
		password   bool
		configBind string
		flagBind   string
		want       string
		forced     bool
	}{
		{"no password, all-interfaces config", false, ":8080", "", "127.0.0.1:8080", true},
		{"no password, wildcard host", false, "0.0.0.0:9000", "", "127.0.0.1:9000", true},
		{"no password, lan host", false, "192.168.1.5:8080", "", "127.0.0.1:8080", true},
		{"no password, loopback config unchanged", false, "127.0.0.1:8080", "", "127.0.0.1:8080", true},
		{"no password, lan flag narrows to its port on loopback", false, ":8080", "0.0.0.0:1234", "127.0.0.1:1234", true},
		{"no password, all-interfaces flag narrows to its port on loopback", false, "127.0.0.1:8080", ":9999", "127.0.0.1:9999", true},
		{"no password, loopback flag kept verbatim", false, ":8080", "127.0.0.1:7777", "127.0.0.1:7777", true},
		{"no password, ipv6 loopback flag kept verbatim", false, ":8080", "[::1]:9999", "[::1]:9999", true},
		{"no password, localhost flag kept verbatim", false, ":8080", "localhost:9999", "localhost:9999", true},
		{"no password, lan flag forced to loopback", false, ":8080", "10.1.2.3:4321", "127.0.0.1:4321", true},
		{"password set, all-interfaces config applies", true, ":8080", "", ":8080", false},
		{"password set, lan config applies", true, "10.0.0.4:8080", "", "10.0.0.4:8080", false},
		{"password set, flag beats everything", true, ":8080", "0.0.0.0:1234", "0.0.0.0:1234", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Server.Bind = tc.configBind
			if tc.password {
				cfg.Admin.PasswordHash = "$2a$10$somehashsomehashsomehashsomeha"
			}
			got, forced := server.EffectiveBind(cfg, tc.flagBind)
			if got != tc.want || forced != tc.forced {
				t.Errorf("EffectiveBind(%q, %q) = %q,%v want %q,%v",
					tc.configBind, tc.flagBind, got, forced, tc.want, tc.forced)
			}
		})
	}
}

func TestIsLoopbackBind(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8080": true,
		"127.0.0.5:8080": true,
		"localhost:8080": true,
		"[::1]:8080":     true,
		":8080":          false, // every interface
		"0.0.0.0:8080":   false,
		"::1:8080":       false, // malformed host:port, not provably loopback
		"10.0.0.2:80":    false,
		"garbage":        false,
	}
	for bind, want := range cases {
		if got := server.IsLoopbackBind(bind); got != want {
			t.Errorf("IsLoopbackBind(%q) = %v, want %v", bind, got, want)
		}
	}
}
