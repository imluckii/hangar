package provider

import (
	"net/http"
	"testing"
)

func openAIHeaders(pairs map[string]string) http.Header {
	h := http.Header{}
	for k, v := range pairs {
		h.Set(k, v)
	}
	return h
}

func TestRateLimitsFromOpenAIHeaders(t *testing.T) {
	h := openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "200",
		"X-Ratelimit-Remaining-Requests": "40",
		"X-Ratelimit-Reset-Requests":    "1h30m",
	})
	snap := RateLimitsFromOpenAIHeaders(h)
	if snap == nil {
		t.Fatal("expected a snapshot from a full header trio")
	}
	if snap.Primary == nil {
		t.Fatal("expected a primary window")
	}
	if want := (1 - 40.0/200.0) * 100; snap.Primary.PercentUsed != want {
		t.Errorf("percent used = %v, want %v", snap.Primary.PercentUsed, want)
	}
	if snap.Primary.WindowSeconds != 90*60 {
		t.Errorf("window seconds = %d, want 5400", snap.Primary.WindowSeconds)
	}
	if snap.Secondary != nil {
		t.Errorf("secondary should stay absent, got %+v", snap.Secondary)
	}
}

func TestRateLimitsFromOpenAIHeadersTokensFallback(t *testing.T) {
	h := openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Tokens":    "100000",
		"X-Ratelimit-Remaining-Tokens": "25000",
	})
	snap := RateLimitsFromOpenAIHeaders(h)
	if snap == nil || snap.Primary == nil {
		t.Fatal("tokens trio should populate the primary window")
	}
	if want := (1 - 25000.0/100000.0) * 100; snap.Primary.PercentUsed != want {
		t.Errorf("percent used = %v, want %v", snap.Primary.PercentUsed, want)
	}
}

func TestRateLimitsFromOpenAIHeadersNoHeaders(t *testing.T) {
	if snap := RateLimitsFromOpenAIHeaders(http.Header{}); snap != nil {
		t.Errorf("empty headers should report nothing, got %+v", snap)
	}
	if snap := RateLimitsFromOpenAIHeaders(nil); snap != nil {
		t.Errorf("nil headers should report nothing, got %+v", snap)
	}
}

func TestRateLimitsFromOpenAIHeadersPerMinuteRefused(t *testing.T) {
	// a one-minute reset is RPM shaping, not a usage window: skip it
	h := openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "10",
		"X-Ratelimit-Remaining-Requests": "4",
		"X-Ratelimit-Reset-Requests":    "6s",
	})
	if snap := RateLimitsFromOpenAIHeaders(h); snap != nil {
		t.Errorf("per-minute window should be refused, got %+v", snap)
	}
}

func TestRateLimitsFromOpenAIHeadersDegenerate(t *testing.T) {
	// remaining above limit is incoherent
	h := openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "10",
		"X-Ratelimit-Remaining-Requests": "40",
	})
	if snap := RateLimitsFromOpenAIHeaders(h); snap != nil {
		t.Errorf("remaining > limit should be refused, got %+v", snap)
	}
	// zero limit divides by zero
	h = openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "0",
		"X-Ratelimit-Remaining-Requests": "0",
	})
	if snap := RateLimitsFromOpenAIHeaders(h); snap != nil {
		t.Errorf("zero limit should be refused, got %+v", snap)
	}
	// non-numeric remaining
	h = openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "10",
		"X-Ratelimit-Remaining-Requests": "many",
	})
	if snap := RateLimitsFromOpenAIHeaders(h); snap != nil {
		t.Errorf("non-numeric remaining should be refused, got %+v", snap)
	}
}

func TestRateLimitsFromOpenAIHeadersResetWithoutWindow(t *testing.T) {
	// percent alone (no reset header) is still useful — codex tolerates the
	// same absence
	h := openAIHeaders(map[string]string{
		"X-Ratelimit-Limit-Requests":    "200",
		"X-Ratelimit-Remaining-Requests": "100",
	})
	snap := RateLimitsFromOpenAIHeaders(h)
	if snap == nil || snap.Primary == nil {
		t.Fatal("percent-only window should capture")
	}
	if snap.Primary.WindowSeconds != 0 {
		t.Errorf("window seconds = %d, want 0 (unreported)", snap.Primary.WindowSeconds)
	}
}

func TestHeaderDurationSeconds(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"1s", 1},
		{"60", 60},
		{"6m0s", 360},
		{"1h", 3600},
		{"1h30m", 5400},
		{"2d", 172800},
		{"500ms", 0}, // sub-second resets floor below the int resolution
	}
	for _, c := range cases {
		got, ok := headerDurationSeconds(c.in)
		if !ok && c.want > 0 {
			t.Errorf("headerDurationSeconds(%q) not ok, want %d", c.in, c.want)
			continue
		}
		if ok && got != c.want {
			t.Errorf("headerDurationSeconds(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	if _, ok := headerDurationSeconds("soon"); ok {
		t.Error("non-duration text should not parse")
	}
}
