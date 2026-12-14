package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MetadataTimeout bounds one read of the release list.
const MetadataTimeout = 15 * time.Second

// Latest is what one read of the release list learned.
type Latest struct {
	// Tag is the newest published release's tag_name.
	Tag string
	// ETag is the reply's validator, to send back as If-None-Match.
	ETag string
	// Unchanged is true for a 304: the answer is the one the caller already
	// holds, and nothing was counted against the API's rate limit.
	Unchanged bool
}

// LatestURL is where the newest release of repo is read on api.
func LatestURL(api, repo string) (*url.URL, error) {
	base, err := ParseAPIOrigin(api)
	if err != nil {
		return nil, err
	}
	endpoint := *base
	endpoint.Path = strings.TrimSuffix(base.Path, "/") + "/repos/" + repo + "/releases/latest"
	return &endpoint, nil
}

// FetchLatest reads the newest release of repo from api, anonymously. An
// etag from an earlier read is sent as If-None-Match: a 304 costs nothing
// against GitHub's hourly limit (60 anonymous reads per address) and is
// reported as Unchanged. client nil uses a client that follows no redirect
// off the API origin.
func FetchLatest(ctx context.Context, client *http.Client, api, repo, etag string) (Latest, error) {
	endpoint, err := LatestURL(api, repo)
	if err != nil {
		return Latest{}, err
	}
	if client == nil {
		client, err = NewHTTPClient(api)
		if err != nil {
			return Latest{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, MetadataTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return Latest{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "hangar-update-check")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			return Latest{}, fmt.Errorf("timed out after %s contacting %s", MetadataTimeout, endpoint)
		}
		return Latest{}, fmt.Errorf("could not reach %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return Latest{ETag: etag, Unchanged: true}, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		if IsRateLimited(resp) {
			// typed, so a caller that paces itself can read when to return
			return Latest{}, &RateLimitError{
				Err:   HTTPError(resp, endpoint.String(), repo, body),
				Until: RateLimitReset(resp, time.Now()),
			}
		}
		return Latest{}, HTTPError(resp, endpoint.String(), repo, body)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return Latest{}, fmt.Errorf("decode the release reply from %s: %w", endpoint.String(), err)
	}
	if rel.TagName == "" {
		return Latest{}, fmt.Errorf("%s returned a release with no tag_name", endpoint.String())
	}
	return Latest{Tag: rel.TagName, ETag: resp.Header.Get("ETag")}, nil
}

// NewHTTPClient builds a client that authenticates nothing and refuses a
// redirect off the configured API origin: the answer is only trusted from
// where it was asked for.
func NewHTTPClient(api string) (*http.Client, error) {
	base, err := ParseAPIOrigin(api)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !SameOrigin(req.URL, base) {
				return fmt.Errorf("refusing to follow %s to another origin (%s)", req.URL.Path, req.URL.Host)
			}
			return nil
		},
	}, nil
}

// SameOrigin reports whether two URLs share scheme and host.
func SameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// ParseAPIOrigin validates an API base URL. HTTPS is required; loopback HTTP
// is allowed for tests and local mirrors.
func ParseAPIOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("HANGAR_API %q is not a URL: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("HANGAR_API %q needs a scheme and host", raw)
	}
	if u.Scheme != "https" && !IsLoopbackURL(u) {
		return nil, fmt.Errorf("HANGAR_API must be https:// (got %s) — refusing to send credentials to a plaintext origin", raw)
	}
	return u, nil
}

// IsLoopbackURL reports whether a URL's host is this machine.
func IsLoopbackURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// HTTPStatusError is a refusal from the API with the status it answered.
type HTTPStatusError struct {
	Code int
	Err  error
}

func (e *HTTPStatusError) Error() string { return e.Err.Error() }
func (e *HTTPStatusError) Unwrap() error { return e.Err }

// HTTPError turns GitHub's status codes into the honest cases a caller hits:
// missing or inaccessible, rate limit, permission, and the raw status.
func HTTPError(resp *http.Response, endpoint, repo string, body []byte) error {
	return &HTTPStatusError{Code: resp.StatusCode, Err: httpErrorText(resp, endpoint, repo, body)}
}

func httpErrorText(resp *http.Response, endpoint, repo string, body []byte) error {
	detail := strings.TrimSpace(string(body))
	if len(detail) > 200 {
		detail = detail[:200]
	}
	rateLimited := resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden &&
			(resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s answered 404: the repository %s or the release is missing, private, or misnamed — set GITHUB_TOKEN with Contents read for a private repo", endpoint, repo)
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%s answered 401: a credential is required — set GITHUB_TOKEN with Contents read for %s", endpoint, repo)
	case rateLimited:
		return fmt.Errorf("%s answered %d: GitHub rate limit reached%s — wait and retry", endpoint, resp.StatusCode, RateLimitHint(resp))
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%s answered 403: permission denied — GITHUB_TOKEN needs Contents read for %s", endpoint, repo)
	}
	return fmt.Errorf("%s answered %d: %s", endpoint, resp.StatusCode, detail)
}

// RateLimitHint renders the reset time or retry delay GitHub sent, in the
// parentheses the error messages use.
func RateLimitHint(resp *http.Response) string {
	parts := []string{}
	if reset := resp.Header.Get("X-RateLimit-Reset"); reset != "" {
		if secs, err := strconv.ParseInt(reset, 10, 64); err == nil {
			parts = append(parts, "until "+time.Unix(secs, 0).UTC().Format(time.RFC3339))
		}
	}
	if retry := resp.Header.Get("Retry-After"); retry != "" {
		parts = append(parts, "retry after "+retry+"s")
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// RateLimitError is GitHub saying the hourly budget is spent. Until is
// when the reply says it clears (the zero time when it does not say).
type RateLimitError struct {
	Err   error
	Until time.Time
}

func (e *RateLimitError) Error() string { return e.Err.Error() }
func (e *RateLimitError) Unwrap() error { return e.Err }

// RateLimitReset reports when a rate-limited reply says the limit clears:
// the X-RateLimit-Reset instant, else Retry-After seconds from now, else the
// zero time.
func RateLimitReset(resp *http.Response, now time.Time) time.Time {
	if resp == nil {
		return time.Time{}
	}
	if secs, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if at := time.Unix(secs, 0); at.After(now) {
			return at
		}
	}
	if retry, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && retry > 0 {
		return now.Add(time.Duration(retry) * time.Second)
	}
	return time.Time{}
}

// UnitEnvironment reads the Environment= assignments out of a unit's text
// (drop-ins included): KEY=value pairs, several to a line, each optionally
// in double quotes. The last assignment of a key wins, as with systemd.
func UnitEnvironment(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Environment=") {
			continue
		}
		for _, item := range splitUnitWords(strings.TrimPrefix(line, "Environment=")) {
			key, value, ok := strings.Cut(item, "=")
			if ok && key != "" {
				out[key] = value
			}
		}
	}
	return out
}

// splitUnitWords splits a unit line the way systemd does: whitespace, with
// double quotes holding a word together.
func splitUnitWords(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			inQuote = !inQuote
		case (c == ' ' || c == '\t') && !inQuote:
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// IsRateLimited reports whether a reply says the hourly limit is spent.
func IsRateLimited(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	return resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden &&
			(resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""))
}
