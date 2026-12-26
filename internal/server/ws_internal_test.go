package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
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

// TestWSEventStatusCleanClose pins the explicit close-code comparison: a
// normal (1000) or going-away (1001) close is a success even when the read
// result carries the close as an error, and any other observed code is
// reported as-is.
func TestWSEventStatusCleanClose(t *testing.T) {
	for _, code := range []websocket.StatusCode{websocket.StatusNormalClosure, websocket.StatusGoingAway} {
		if status, err := wsEventStatus(wsResult{closeCode: code, err: errors.New("close")}, wsResult{}); status != 200 || err != nil {
			t.Fatalf("clean close %d = %d/%v, want 200/nil", code, status, err)
		}
	}
	if status, err := wsEventStatus(wsResult{closeCode: websocket.StatusPolicyViolation, reason: "idle timeout"}, wsResult{}); status != int(websocket.StatusPolicyViolation) || err == nil {
		t.Fatalf("policy close = %d/%v", status, err)
	}
	if status, err := wsEventStatus(wsResult{err: errors.New("boom")}, wsResult{}); status != http.StatusBadGateway || err == nil {
		t.Fatalf("transport error = %d/%v", status, err)
	}
}

// TestWSCaptureModelAndEffort: the handshake carries no body, so the first
// response.create frame is the only place model + requested effort exist.
func TestWSCaptureModelAndEffort(t *testing.T) {
	c := &wsCapture{}
	if _, err := c.check([]byte(`{"type":"response.create","model":"gpt-5.5","reasoning":{"effort":"HIGH"}}`)); err != nil {
		t.Fatal(err)
	}
	// A later frame must not overwrite the first request's identity.
	if _, err := c.check([]byte(`{"type":"response.create","model":"other","reasoning_effort":"low"}`)); err != nil {
		t.Fatal(err)
	}
	if c.modelName() != "gpt-5.5" || c.effortValue() != "high" {
		t.Fatalf("capture = model %q effort %q", c.modelName(), c.effortValue())
	}
	// A bare socket (no response.create) records "unknown", never an empty
	// model that would grow a phantom DB group.
	if bare := (&wsCapture{}).modelName(); bare != "unknown" {
		t.Fatalf("bare model = %q, want unknown", bare)
	}
}

// TestWSCaptureQualifiedModel: the frame's model is read with the request
// grammar. A qualified codex model is forwarded as its bare id and recorded
// as such; another provider's model and a hidden row close the socket; a
// model nothing serves is refused before it reaches codex.
func TestWSCaptureQualifiedModel(t *testing.T) {
	resolve := func(m string) (requestModel, error) {
		if m == "nope/x" {
			return requestModel{}, errors.New("no such provider")
		}
		if i := strings.IndexByte(m, '/'); i > 0 && i < len(m)-1 && !strings.HasPrefix(m, "zai-org/") {
			return requestModel{raw: m, id: m[i+1:], provider: m[:i]}, nil
		}
		return requestModel{raw: m, id: m}, nil
	}
	c := &wsCapture{resolve: resolve, rowHidden: func(_, id string) bool { return id == "gpt-hidden" }}
	out, err := c.check([]byte(`{"type":"response.create","model":"codex/gpt-5.5","input":"x/y"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"type":"response.create","model":"gpt-5.5","input":"x/y"}` || c.modelName() != "gpt-5.5" {
		t.Fatalf("qualified codex frame = %s model %q", out, c.modelName())
	}
	if _, err := (&wsCapture{resolve: resolve}).check([]byte(`{"type":"response.create","model":"zai/glm-5.4"}`)); err == nil || !strings.Contains(err.Error(), "serves codex") {
		t.Fatalf("other provider's qualified model: %v", err)
	}
	if _, err := (&wsCapture{resolve: resolve, rowHidden: func(_, id string) bool { return id == "gpt-hidden" }}).check([]byte(`{"type":"response.create","model":"codex/gpt-hidden"}`)); err == nil || !strings.Contains(err.Error(), "hidden") {
		t.Fatalf("hidden qualified row: %v", err)
	}
	if _, err := (&wsCapture{resolve: resolve}).check([]byte(`{"type":"response.create","model":"nope/x"}`)); err == nil || !strings.Contains(err.Error(), "not served") {
		t.Fatalf("unserved model: %v", err)
	}
	// A tinygrad-style slashed id is not a provider qualifier and passes as is.
	out, err = (&wsCapture{resolve: resolve}).check([]byte(`{"type":"response.create","model":"zai-org/GLM-5.3-Flash"}`))
	if err != nil || string(out) != `{"type":"response.create","model":"zai-org/GLM-5.3-Flash"}` {
		t.Fatalf("slashed bare id = %s, %v", out, err)
	}
}
