package server

import (
	"net/http"
	"testing"
)

func TestStripEmptyActiveLimitHint(t *testing.T) {
	// The live broken shape: premium hint, no premium windows, codex windows present.
	codexWindows := http.Header{
		"X-Codex-Active-Limit":           {"premium"},
		"X-Codex-Primary-Used-Percent":   {"100"},
		"X-Codex-Primary-Reset-At":       {"1793390439"},
		"X-Codex-Primary-Window-Minutes": {"300"},
		"X-Codex-Secondary-Used-Percent": {"53"},
	}
	stripEmptyActiveLimitHint(codexWindows)
	if got := codexWindows.Get("X-Codex-Active-Limit"); got != "" {
		t.Fatalf("premium hint without premium windows should be dropped, got %q", got)
	}

	// Active family carries real windows: untouched.
	ownWindows := http.Header{
		"X-Codex-Active-Limit":           {"premium"},
		"X-Premium-Primary-Used-Percent": {"100"},
		"X-Codex-Primary-Used-Percent":   {"100"},
	}
	stripEmptyActiveLimitHint(ownWindows)
	if got := ownWindows.Get("X-Codex-Active-Limit"); got != "premium" {
		t.Fatalf("active family with real windows must be kept, got %q", got)
	}

	// No codex fallback either: upstream bytes stay verbatim.
	noFallback := http.Header{"X-Codex-Active-Limit": {"premium"}}
	stripEmptyActiveLimitHint(noFallback)
	if got := noFallback.Get("X-Codex-Active-Limit"); got != "premium" {
		t.Fatalf("nothing better to fall back to: hint must be kept, got %q", got)
	}

	// Self-hint to the default family: kept.
	codexHint := http.Header{
		"X-Codex-Active-Limit":         {"codex"},
		"X-Codex-Primary-Used-Percent": {"100"},
	}
	stripEmptyActiveLimitHint(codexHint)
	if got := codexHint.Get("X-Codex-Active-Limit"); got != "codex" {
		t.Fatalf("codex self-hint must be kept, got %q", got)
	}

	stripEmptyActiveLimitHint(nil) // must not panic
}
