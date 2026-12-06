package main

// `hangar update` — self-update from GitHub releases with a health-checked
// swap and automatic rollback. Every step is printed in plain words:
//
//	1. ask the GitHub API for the newest release of HANGAR_REPO
//	2. if newer than this binary, download the matching asset and
//	   sha256sums by their API URLs (never a browser URL)
//	3. require a stable vX.Y.Z tag and a matching SHA-256
//	4. swap the binary atomically (temp file + rename, old one backed up)
//	5. restart the systemd unit with a 30s budget
//	6. poll GET /health for 30s and, when it is local, require the
//	   deployed version to be the tag we installed
//	7. on failure restore the previous binary, restart, confirm health and
//	   exit nonzero
//
// Environment overrides (tests + exotic setups):
//
//	HANGAR_REPO        GitHub repo             (default imluckii/hangar)
//	HANGAR_API         GitHub API base URL     (default https://api.github.com)
//	HANGAR_UNIT        systemd unit to restart (default: probe "hangar")
//	HANGAR_HEALTH_URL  health endpoint         (default: derived from the
//	                                        unit's config server.bind)
//	GITHUB_TOKEN       read access while the repo is private

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultGHAPI = "https://api.github.com"
	defaultRepo  = "imluckii/hangar"
)

// Timeouts are variables so tests can shrink them instead of sleeping.
var (
	metadataTimeout          = 15 * time.Second
	assetTimeout             = 90 * time.Second
	restartTimeout           = 30 * time.Second
	healthWait               = 30 * time.Second
	healthPollInterval       = time.Second
	maxAssetBytes      int64 = 256 << 20 // a release binary is ~20-40 MB
	minAssetBytes      int64 = 1 << 20   // smaller than this is not a binary
)

// stableTagRe is the only tag shape a release build may use (REL-06): a
// git-describe string or an overridden version is refused rather than
// installed as an undiscoverable release name.
var stableTagRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	force := fs.Bool("force", false, "reinstall the newest release even when this binary is already on it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: hangar update [--force]")
	}
	// Swapping the binary and restarting the unit need root; re-exec under
	// sudo so `hangar update` works from an unprivileged ssh shell.
	if os.Geteuid() != 0 {
		return reexecSudo(append([]string{"update"}, args...)...)
	}

	self, err := currentExecutable()
	if err != nil {
		return err
	}
	unit, content, err := detectUnit()
	if err != nil {
		return err
	}
	rt := updateRuntime{
		Repo:        envOr("HANGAR_REPO", defaultRepo),
		API:         envOr("HANGAR_API", defaultGHAPI),
		Token:       os.Getenv("GITHUB_TOKEN"),
		Force:       *force,
		Self:        self,
		Unit:        unit,
		UnitContent: content,
		HealthURL:   healthURL(content),
		Out:         os.Stdout,
	}
	rt.LocalHealth = isLocalHealthURL(rt.HealthURL)
	rt.Restart = func(ctx context.Context, unit string) error {
		return systemctlContext(ctx, "restart", unit)
	}
	rt.WaitHealth = waitHealthyVersion
	return runUpdate(rt)
}

// updateRuntime carries everything runUpdate needs, including the seams
// tests use in place of systemd and a live service.
type updateRuntime struct {
	Repo        string
	API         string
	Token       string
	Force       bool
	Self        string
	Unit        string
	UnitContent string
	HealthURL   string
	LocalHealth bool
	HealthWait  time.Duration
	Out         io.Writer
	// Restart and WaitHealth default to systemd/HTTP when nil.
	Restart    func(ctx context.Context, unit string) error
	WaitHealth func(ctx context.Context, url string, timeout time.Duration, wantVersion string) error
	// VerifyCandidate defaults to running the downloaded binary's
	// `version`; tests may replace it.
	VerifyCandidate func(data []byte, wantTag string) error
}

func runUpdate(rt updateRuntime) error {
	out := rt.Out
	if out == nil {
		out = io.Discard
	}
	if rt.HealthWait == 0 {
		rt.HealthWait = healthWait
	}
	if rt.Restart == nil {
		rt.Restart = func(ctx context.Context, unit string) error {
			return systemctlContext(ctx, "restart", unit)
		}
	}
	if rt.WaitHealth == nil {
		rt.WaitHealth = waitHealthyVersion
	}
	if rt.VerifyCandidate == nil {
		rt.VerifyCandidate = verifyCandidateVersion
	}

	base, err := parseAPIOrigin(rt.API)
	if err != nil {
		return err
	}
	client := &apiClient{base: base, token: rt.Token, http: newAPIHTTPClient(base)}

	fmt.Fprintf(out, ">> checking %s for the latest release\n", rt.Repo)
	rel, err := fetchLatestRelease(context.Background(), client, rt.Repo)
	if err != nil {
		return err
	}
	if err := validateReleaseTag(rel.TagName); err != nil {
		return err
	}
	fmt.Fprintf(out, "   latest release: %s   this binary: %s\n", rel.TagName, displayVersion())
	if !rt.Force && !isNewerTag(rel.TagName, version) {
		fmt.Fprintln(out, ">> already up to date — nothing to do")
		return nil
	}

	asset := pickAsset(rel, runtime.GOOS, runtime.GOARCH)
	if asset == nil {
		return fmt.Errorf("release %s has no binary for %s/%s (expected an asset named %q) — publish one with `make release`",
			rel.TagName, runtime.GOOS, runtime.GOARCH, assetName(rel.TagName, runtime.GOOS, runtime.GOARCH))
	}
	sumsAsset := findSumAsset(rel)
	if sumsAsset == nil {
		return fmt.Errorf("release %s has no sha256sums asset — refusing to install an unverified binary", rel.TagName)
	}

	fmt.Fprintln(out, ">> fetching sha256sums")
	sumsData, err := client.downloadAsset(context.Background(), rt.Repo, sumsAsset, assetTimeout)
	if err != nil {
		return err
	}
	sums, err := parseSums(sumsData)
	if err != nil {
		return fmt.Errorf("release %s has an unusable sha256sums asset: %w", rel.TagName, err)
	}
	wantSum, ok := sums[asset.Name]
	if !ok {
		return fmt.Errorf("sha256sums has no entry for %s — refusing an unverified binary", asset.Name)
	}

	fmt.Fprintf(out, ">> downloading %s\n", asset.Name)
	data, err := client.downloadAsset(context.Background(), rt.Repo, asset, assetTimeout)
	if err != nil {
		return err
	}
	if err := checkAssetSize(asset, int64(len(data))); err != nil {
		return err
	}
	if !verifySum(data, wantSum) {
		return fmt.Errorf("checksum mismatch for %s — keeping the current binary", asset.Name)
	}
	fmt.Fprintln(out, "   checksum ok")
	if err := rt.VerifyCandidate(data, rel.TagName); err != nil {
		return fmt.Errorf("downloaded %s is not the expected release: %w — keeping the current binary", asset.Name, err)
	}
	fmt.Fprintln(out, "   version ok")

	// Update the binary the UNIT runs, not whichever copy was invoked —
	// swapping the wrong one would "succeed" and change nothing.
	target := rt.Self
	if rt.UnitContent != "" {
		if bin := parseUnitExecStartBinary(rt.UnitContent); bin != "" && bin != rt.Self {
			fmt.Fprintf(out, ">> unit runs %s — updating that binary (not %s)\n", bin, rt.Self)
			target = bin
		}
	}
	fmt.Fprintf(out, ">> updating %s\n", target)
	backup, err := backupBinary(target)
	if err != nil {
		return fmt.Errorf("update aborted before replacing %s: %w", target, err)
	}
	if err := installBinary(target, data); err != nil {
		return fmt.Errorf("update aborted: could not replace %s (backup at %s): %w", target, backup, err)
	}
	fmt.Fprintf(out, "   binary swapped (previous version kept at %s)\n", backup)

	if rt.Unit == "" {
		fmt.Fprintln(out, ">> no systemd unit found — binary updated; restart hangar yourself to run it")
		return nil
	}
	fmt.Fprintf(out, ">> restarting %s\n", rt.Unit)
	restartCtx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	err = rt.Restart(restartCtx, rt.Unit)
	cancel()
	if err != nil {
		fmt.Fprintln(out, "!! restart failed — rolling back")
		return rollbackUpdate(rt, target, backup, rel.TagName, fmt.Errorf("restart %s: %w", rt.Unit, err))
	}
	wantVersion := ""
	if rt.LocalHealth {
		wantVersion = rel.TagName
		fmt.Fprintf(out, ">> waiting for %s to answer 200 as %s\n", rt.HealthURL, rel.TagName)
	} else {
		fmt.Fprintf(out, ">> waiting for %s to answer 200\n", rt.HealthURL)
	}
	if err := rt.WaitHealth(context.Background(), rt.HealthURL, rt.HealthWait, wantVersion); err != nil {
		fmt.Fprintf(out, "!! %v — rolling back to %s\n", err, version)
		return rollbackUpdate(rt, target, backup, rel.TagName, err)
	}
	fmt.Fprintf(out, ">> update complete: now running %s\n", rel.TagName)
	_ = os.Remove(backup)
	return nil
}

// rollbackUpdate restores the pre-update binary, restarts the unit and
// confirms health. Every failure names both the live and backup paths. A
// successful restore still returns an error: the update failed.
func rollbackUpdate(rt updateRuntime, target, backup, tag string, cause error) error {
	out := rt.Out
	if out == nil {
		out = io.Discard
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		return fmt.Errorf("rollback failed: cannot read backup %s (the new binary is at %s): %w — restore the previous binary manually or reinstall", backup, target, err)
	}
	if err := installBinary(target, data); err != nil {
		return fmt.Errorf("rollback failed: restore %s from %s: %w (service may be down)", target, backup, err)
	}
	fmt.Fprintln(out, "   previous binary restored")
	if rt.Unit == "" {
		return fmt.Errorf("update aborted: %v (previous binary restored to %s; backup kept at %s)", cause, target, backup)
	}
	restartCtx, cancel := context.WithTimeout(context.Background(), restartTimeout)
	err = rt.Restart(restartCtx, rt.Unit)
	cancel()
	if err != nil {
		return fmt.Errorf("rollback: restart %s failed: %w (binary restored from %s to %s; backup kept)", rt.Unit, err, backup, target)
	}
	if err := rt.WaitHealth(context.Background(), rt.HealthURL, rt.HealthWait, ""); err != nil {
		return fmt.Errorf("rollback finished but health still fails: %w (binary restored from %s to %s; backup kept — check `hangar logs`)", err, backup, target)
	}
	fmt.Fprintf(out, ">> rolled back to the previous version; the service is healthy again (backup kept at %s)\n", backup)
	return fmt.Errorf("update aborted: %v — restored the previous version to %s", cause, target)
}

// ---- GitHub release API (stdlib JSON, no deps) ----

type releaseAsset struct {
	Name string `json:"name"`
	// URL is the API asset endpoint (api.github.com/repos/.../assets/<id>),
	// fetched with Accept: application/octet-stream. Browser downloads do
	// not work for private releases.
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

type releaseInfo struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

// apiClient authenticates only to the configured API origin; redirects off
// that origin are followed without the token.
type apiClient struct {
	base  *url.URL
	token string
	http  *http.Client
}

func newAPIHTTPClient(base *url.URL) *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !sameOrigin(req.URL, base) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// parseAPIOrigin validates HANGAR_API. HTTPS is required; loopback HTTP is
// allowed for tests and local mirrors.
func parseAPIOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("HANGAR_API %q is not a URL: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("HANGAR_API %q needs a scheme and host", raw)
	}
	if u.Scheme != "https" && !isLoopbackURL(u) {
		return nil, fmt.Errorf("HANGAR_API must be https:// (got %s) — refusing to send credentials to a plaintext origin", raw)
	}
	return u, nil
}

func isLoopbackURL(u *url.URL) bool {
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

// validateAssetURL refuses an asset URL that leaves the configured API
// origin or the configured repo's asset path.
func validateAssetURL(base *url.URL, repo, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("asset URL %q is not a URL: %w", raw, err)
	}
	if !sameOrigin(u, base) {
		return nil, fmt.Errorf("asset URL %s is not on the configured API origin %s — refusing to fetch it", u, base)
	}
	wantPrefix := strings.TrimSuffix(base.Path, "/") + "/repos/" + repo + "/releases/assets/"
	if !strings.HasPrefix(u.Path, wantPrefix) {
		return nil, fmt.Errorf("asset URL %s is outside %s — refusing to fetch it", u, wantPrefix)
	}
	return u, nil
}

func (c *apiClient) get(ctx context.Context, endpoint *url.URL, accept string, timeout time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	// The caller owns the response body until close; the cancel must live
	// as long as the body is being read, so it is attached to the request
	// context and released by the caller via resp.Body.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "hangar-updater")
	if c.token != "" && sameOrigin(endpoint, c.base) {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("timed out after %s contacting %s", timeout, endpoint)
		}
		return nil, fmt.Errorf("could not reach %s: %w", endpoint, err)
	}
	// Wrap the body so the timeout context is cancelled on close.
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// fetchLatestRelease asks the API for the newest published release of repo.
func fetchLatestRelease(ctx context.Context, client *apiClient, repo string) (*releaseInfo, error) {
	endpoint := *client.base
	endpoint.Path = strings.TrimSuffix(client.base.Path, "/") + "/repos/" + repo + "/releases/latest"
	resp, err := client.get(ctx, &endpoint, "application/vnd.github+json", metadataTimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, releaseHTTPError(resp, endpoint.String(), repo, body)
	}
	var rel releaseInfo
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("decode the release reply from %s: %w", endpoint.String(), err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("%s returned a release with no tag_name", endpoint.String())
	}
	return &rel, nil
}

// releaseHTTPError turns GitHub's status codes into the three honest cases
// strangers hit: missing/inaccessible, missing credential, rate limit.
func releaseHTTPError(resp *http.Response, endpoint, repo string, body []byte) error {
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
		return fmt.Errorf("%s answered %d: GitHub rate limit reached%s — wait and retry", endpoint, resp.StatusCode, rateLimitHint(resp))
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%s answered 403: permission denied — GITHUB_TOKEN needs Contents read for %s", endpoint, repo)
	}
	return fmt.Errorf("%s answered %d: %s", endpoint, resp.StatusCode, detail)
}

func rateLimitHint(resp *http.Response) string {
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

// downloadAsset fetches one release asset by its API URL with the
// octet-stream media type.
func (c *apiClient) downloadAsset(ctx context.Context, repo string, asset *releaseAsset, timeout time.Duration) ([]byte, error) {
	endpoint, err := validateAssetURL(c.base, repo, asset.URL)
	if err != nil {
		return nil, err
	}
	resp, err := c.get(ctx, endpoint, "application/octet-stream", timeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, releaseHTTPError(resp, endpoint.String(), repo, nil)
	}
	if resp.ContentLength > maxAssetBytes {
		return nil, fmt.Errorf("asset %s is %d bytes, above the %d byte limit — refusing the download", asset.Name, resp.ContentLength, maxAssetBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	if int64(len(data)) > maxAssetBytes {
		return nil, fmt.Errorf("asset %s exceeds the %d byte limit — download truncated", asset.Name, maxAssetBytes)
	}
	return data, nil
}

func checkAssetSize(asset *releaseAsset, got int64) error {
	if got < minAssetBytes {
		return fmt.Errorf("downloaded %s is only %d bytes — not a plausible binary; keeping the current one", asset.Name, got)
	}
	if asset.Size > 0 && got != asset.Size {
		return fmt.Errorf("downloaded %s is %d bytes but the release metadata says %d — refusing a truncated asset", asset.Name, got, asset.Size)
	}
	return nil
}

// assetName is the release binary naming scheme shared by Makefile and
// install.sh: hangar_<tag>_<goos>_<goarch>.
func assetName(tag, goos, goarch string) string {
	return fmt.Sprintf("hangar_%s_%s_%s", tag, goos, goarch)
}

// pickAsset finds this platform's binary in the release, nil when absent.
func pickAsset(rel *releaseInfo, goos, goarch string) *releaseAsset {
	want := assetName(rel.TagName, goos, goarch)
	for i := range rel.Assets {
		if rel.Assets[i].Name == want {
			return &rel.Assets[i]
		}
	}
	return nil
}

// findSumAsset finds the "sha256sums" asset (`make release` generates it).
func findSumAsset(rel *releaseInfo) *releaseAsset {
	for i := range rel.Assets {
		if rel.Assets[i].Name == "sha256sums" {
			return &rel.Assets[i]
		}
	}
	return nil
}

// parseSums parses a sha256sum-style file strictly: one entry per name,
// 64 hex characters, no paths. Duplicate or malformed entries are refused
// rather than silently ignored.
func parseSums(data []byte) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("line %d is not '<sha256>  <name>'", i+1)
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("line %d has an invalid sha256 %q", i+1, fields[0])
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("line %d names an untrusted path %q", i+1, fields[1])
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate checksum entries for %s", name)
		}
		out[name] = sum
	}
	if len(out) == 0 {
		return nil, errors.New("the file has no checksum entries")
	}
	return out, nil
}

// verifySum reports whether data's sha256 matches want (a lowercase hex
// digest from parseSums).
func verifySum(data []byte, want string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == strings.ToLower(want)
}

// validateReleaseTag refuses git-describe strings and overridden versions.
func validateReleaseTag(tag string) error {
	if !stableTagRe.MatchString(tag) {
		return fmt.Errorf("release tag %q is not a stable vX.Y.Z tag — refusing to update from an untagged or overridden build", tag)
	}
	return nil
}

// verifyCandidateVersion runs the downloaded binary's `version` before it
// replaces anything, so a mislabelled asset fails while the old binary is
// still in place.
func verifyCandidateVersion(data []byte, wantTag string) error {
	dir, err := os.MkdirTemp("", "hangar-candidate-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "hangar")
	if err := os.WriteFile(path, data, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("it did not run (`version`): %v (%s)", err, firstLine(string(out)))
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return fmt.Errorf("`version` printed %q", strings.TrimSpace(string(out)))
	}
	if fields[1] != wantTag {
		return fmt.Errorf("it reports version %s, want %s", fields[1], wantTag)
	}
	return nil
}

// isNewerTag reports whether latest > current, comparing v-prefixed dotted
// integers componentwise (v1.10.0 > v1.9.2). Anything non-numeric (a dev
// build, a git-describe string like v0.3.1-4-gabc) falls back to "any
// different release is newer", so odd builds still update exactly once.
func isNewerTag(latest, current string) bool {
	l, lerr := parseTag(latest)
	c, cerr := parseTag(current)
	if lerr != nil || cerr != nil {
		return latest != "" && latest != current
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// parseTag parses "v1.2.3" (2 or 3 components) into comparable ints.
func parseTag(tag string) ([3]int, error) {
	var out [3]int
	s := strings.TrimPrefix(tag, "v")
	if s == "" {
		return out, errors.New("empty tag")
	}
	parts := strings.SplitN(s, ".", 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, fmt.Errorf("tag %q: %q is not numeric", tag, p)
		}
		out[i] = n
	}
	return out, nil
}

// isLocalHealthURL reports whether the health endpoint is on this machine,
// which is when the /health version is meaningful to compare.
func isLocalHealthURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return isLoopbackURL(u)
}

// waitHealthyVersion polls url until it answers 200 (and, when wantVersion
// is set, reports that version) or the timeout passes. Each attempt has its
// own short request timeout.
func waitHealthyVersion(ctx context.Context, url string, timeout time.Duration, wantVersion string) error {
	deadlineCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	lastErr := errors.New("no answer yet")
	for {
		status, deployed, err := probeHealthVersion(deadlineCtx, client, url)
		switch {
		case err != nil:
			lastErr = err
		case status != http.StatusOK:
			lastErr = fmt.Errorf("answered %d", status)
		case wantVersion != "" && deployed != wantVersion:
			lastErr = fmt.Errorf("answered 200 as version %q, want %q", deployed, wantVersion)
		default:
			return nil
		}
		select {
		case <-deadlineCtx.Done():
			return fmt.Errorf("%s: %w (waited %s)", url, lastErr, timeout)
		case <-time.After(healthPollInterval):
		}
	}
}

func probeHealthVersion(ctx context.Context, client *http.Client, url string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, "", nil
	}
	var health struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		// A non-JSON 200 still proves liveness; only a version comparison
		// needs the body.
		return resp.StatusCode, "", nil
	}
	if health.Status != "" && health.Status != "ok" {
		return resp.StatusCode, "", fmt.Errorf("health reports status %q", health.Status)
	}
	return resp.StatusCode, health.Version, nil
}
