package server

import (
	"net/http"
	"testing"
	"time"
)

func TestWSIdleTimeoutFloor(t *testing.T) {
	// The relay enforces the idle timeout per read; it must be generous
	// (>= 120s) so idle turns don't die.
	if wsIdleTimeout < 120*time.Second {
		t.Fatalf("wsIdleTimeout = %v, must be >= 120s", wsIdleTimeout)
	}
}

func TestIsUpgradeRequest(t *testing.T) {
	cases := []struct {
		name       string
		upgrade    string
		connection string
		want       bool
	}{
		{"canonical", "websocket", "Upgrade", true},
		{"case-insensitive", "WebSocket", "upgrade", true},
		{"connection list", "websocket", "keep-alive, Upgrade", true},
		{"no upgrade header", "", "Upgrade", false},
		{"different protocol", "h2c", "Upgrade", false},
		{"connection without token", "websocket", "keep-alive", false},
		{"nothing", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := http.NewRequest("POST", "/v1/responses", nil)
			if tc.upgrade != "" {
				r.Header.Set("Upgrade", tc.upgrade)
			}
			if tc.connection != "" {
				r.Header.Set("Connection", tc.connection)
			}
			if got := isUpgradeRequest(r); got != tc.want {
				t.Errorf("isUpgradeRequest(upgrade=%q, connection=%q) = %v, want %v",
					tc.upgrade, tc.connection, got, tc.want)
			}
		})
	}
}
