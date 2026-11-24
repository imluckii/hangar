package usage

import "strings"

// ParseUserAgent folds a request's User-Agent into the client/version matrix
// the insights endpoint publishes. The live fleet reports a few distinct
// shapes:
//
//	opencode/latest/2.4.0/cli
//	T3 Code/0.171.0 (Ubuntu 24.4.0; x86_64) unknown (T3 Code; 0.1.12-nightly.20261121.5051)
//	T3 Code/0.172.0 (Ubuntu 24.4.0; x86_64) unknown (codex_exec; 0.172.0)
//	grok-code-extension/1.0.92 grok-shell/1.0.92 (linux; x86_64)
//	AsyncOpenAI/Python 2.54.0
//
// Anything else lands in "other"; an empty UA is "unknown". Never returns an
// error: a weird UA is data, not a failed request. For T3 Code the nightly
// build inside the trailing product comment wins (that is the version users
// actually upgrade), falling back to the app version before it.
func ParseUserAgent(ua string) (client, version string) {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return "unknown", ""
	}
	lower := strings.ToLower(ua)

	switch {
	case strings.HasPrefix(ua, "T3 Code/"):
		appVersion := afterToken(ua, "T3 Code/")
		for _, marker := range []string{"(T3 Code; ", "(codex_exec; "} {
			if v := insideParensAfter(ua, marker); v != "" {
				return "T3 Code", v
			}
		}
		return "T3 Code", appVersion

	case strings.Contains(lower, "grok-shell/"):
		return "grok-shell", afterToken(ua, "grok-shell/")

	case strings.HasPrefix(lower, "opencode/"):
		// opencode/<channel>/<version>/<kind>; some builds omit the channel.
		// Take the first semver-looking segment, never the channel name.
		for _, part := range strings.Split(ua, "/")[1:] {
			part = strings.TrimSpace(part)
			if looksVersion(part) {
				return "opencode", part
			}
		}
		return "opencode", ""

	case strings.HasPrefix(lower, "asyncopenai/"):
		// AsyncOpenAI/Python 2.54.0 — the SDK version is the last field.
		fields := strings.Fields(ua)
		if len(fields) >= 2 {
			return "AsyncOpenAI", strings.Trim(fields[len(fields)-1], "()")
		}
		return "AsyncOpenAI", ""
	}
	return "other", ""
}

// afterToken returns the text following marker up to the next space, slash
// or closing paren.
func afterToken(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return ""
	}
	rest := s[i+len(marker):]
	if j := strings.IndexAny(rest, " /)"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// insideParensAfter returns the text between marker and the next ')'.
func insideParensAfter(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return ""
	}
	rest := s[i+len(marker):]
	if j := strings.IndexByte(rest, ')'); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// looksVersion reports a segment shaped like a version (starts with a digit,
// contains a dot): 2.4.0, 0.1.12-nightly.20261121.5051.
func looksVersion(s string) bool {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	return strings.Contains(s, ".")
}
