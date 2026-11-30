package provider

import (
	"errors"
	"net/http"
	"testing"
)

func TestIsRequestThrottle(t *testing.T) {
	zai1302 := `{"error":{"code":"1302","message":"Rate limit reached for requests"}}`
	spaced := `{"error": {"code": "1302", "message": "Rate limit reached for requests"}}`
	quota := `{"error":{"code":"1308","message":"Usage limit reached for glm-5.4"}}`
	codex := `{"error":{"message":"Usage limit reached","type":"usage_limit_error"}}`
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"zai 1302 body", &StatusError{Code: http.StatusTooManyRequests, Body: zai1302}, true},
		{"zai 1302 body, spaced json", &StatusError{Code: http.StatusTooManyRequests, Body: spaced}, true},
		{"zai 1302 message only", &StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"message":"Rate limit reached for requests"}}`}, true},
		{"zai quota 1308", &StatusError{Code: http.StatusTooManyRequests, Body: quota}, false},
		{"codex usage limit", &StatusError{Code: http.StatusTooManyRequests, Body: codex}, false},
		{"wrong status", &StatusError{Code: http.StatusForbidden, Body: zai1302}, false},
		{"plain error", errors.New("upstream broke"), false},
	}
	for _, tc := range cases {
		if got := IsRequestThrottle(tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if IsRequestThrottle(nil) {
		t.Error("nil error must not read as a throttle")
	}
}