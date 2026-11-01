package main

// `hangar update` — self-update from GitHub releases with a health-checked
// swap and automatic rollback. Every step is printed in plain words:
//
//	1. ask GitHub for the newest release of HANGAR_REPO
//	2. if newer than this binary, download the matching asset
//	3. verify the sha256 when the release carries a "sha256sums" asset
//	4. swap the binary atomically (temp file + rename, old one backed up)
//	5. restart the systemd unit (HANGAR_UNIT, else probe "hangar")
//	6. poll GET /health until it answers 200
//	7. health failing? restore the previous binary, restart again, say so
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
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultGHAPI = "https://api.github.com"
	defaultRepo  = "imluckii/hangar"
	// healthWait is how long update waits for the restarted service to
	// answer /health before declaring the update failed and rolling back.
	healthWait = 30 * time.Second
	// maxAssetBytes caps release downloads (a hangar binary is ~20-40 MB).
	maxAssetBytes = 256 << 20
	// minAssetBytes: a release asset smaller than this is not a binary.
	minAssetBytes = 1 << 20
)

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

	ctx := context.Background()
	repo := envOr("HANGAR_REPO", defaultRepo)
	api := envOr("HANGAR_API", defaultGHAPI)

	fmt.Printf(">> checking %s for the latest release\n", repo)
	rel, err := fetchLatestRelease(ctx, api, repo)
	if err != nil {
		return err
	}
	fmt.Printf("   latest release: %s   this binary: %s\n", rel.TagName, displayVersion())
	if !*force && !isNewerTag(rel.TagName, version) {
		fmt.Println(">> already up to date — nothing to do")
		return nil
	}

	asset := pickAsset(rel, runtime.GOOS, runtime.GOARCH)
	if asset == nil {
		return fmt.Errorf("release %s has no binary for linux/%s (expected an asset named %q) — publish one with `make release`",
			rel.TagName, runtime.GOARCH, assetName(rel.TagName, runtime.GOOS, runtime.GOARCH))
	}
	fmt.Printf(">> downloading %s\n", asset.Name)
	data, err := downloadAsset(ctx, asset.URL)
	if err != nil {
		return err
	}
	if len(data) < minAssetBytes {
		return fmt.Errorf("downloaded %s is only %d bytes — not a plausible binary; keeping the current one", asset.Name, len(data))
	}
	if sum := findSumAsset(rel); sum != nil {
		fmt.Println(">> verifying against the release's sha256sums")
		sums, err := downloadAsset(ctx, sum.URL)
		if err != nil {
			return err
		}
		if !verifySum(data, sums, asset.Name) {
			return errors.New("checksum mismatch — keeping the current binary")
		}
		fmt.Println("   checksum ok")
	} else {
		fmt.Println(">> note: the release has no sha256sums asset — skipping checksum verification")
	}

	self, err := currentExecutable()
	if err != nil {
		return err
	}
	unit, content, err := detectUnit()
	if err != nil {
		return err
	}
	// Update the binary the UNIT runs, not whichever copy was invoked —
	// swapping the wrong one would "succeed" and change nothing.
	target := self
	if content != "" {
		if bin := parseUnitExecStartBinary(content); bin != "" && bin != self {
			fmt.Printf(">> unit runs %s — updating that binary (not %s)\n", bin, self)
			target = bin
		}
	}
	fmt.Printf(">> updating %s\n", target)
	backup, err := backupBinary(target)
	if err != nil {
		return err
	}
	if err := installBinary(target, data); err != nil {
		_ = os.Remove(backup)
		return err
	}
	fmt.Printf("   binary swapped (previous version kept at %s)\n", backup)

	if unit == "" {
		fmt.Println(">> no systemd unit found — binary updated; restart hangar yourself to run it")
		return nil
	}
	fmt.Printf(">> restarting %s\n", unit)
	url := healthURL(content)
	if err := systemctl("restart", unit); err != nil {
		fmt.Println("!! restart failed — rolling back")
		return rollback(target, backup, unit, url)
	}
	fmt.Printf(">> waiting for %s to answer 200\n", url)
	if err := waitHealthy(ctx, url, healthWait); err != nil {
		fmt.Printf("!! %v — rolling back to %s\n", err, version)
		return rollback(target, backup, unit, url)
	}
	fmt.Printf(">> update complete: now running %s\n", rel.TagName)
	_ = os.Remove(backup)
	return nil
}

// rollback restores the pre-update binary, restarts the unit and confirms
// health, so a bad release leaves the box exactly as it was.
func rollback(self, backup, unit, healthCheckURL string) error {
	if err := installBinary(self, mustRead(backup)); err != nil {
		return fmt.Errorf("ROLLBACK FAILED — could not restore %s from %s: %v (service may be down; restore manually)", self, backup, err)
	}
	fmt.Println("   previous binary restored")
	if err := systemctl("restart", unit); err != nil {
		return fmt.Errorf("rollback: restart %s failed: %w (binary restored; service may need a manual restart)", unit, err)
	}
	if err := waitHealthy(context.Background(), healthCheckURL, healthWait); err != nil {
		return fmt.Errorf("rollback finished but health still fails: %w (binary restored, unit restarted — check `hangar logs`)", err)
	}
	fmt.Println(">> rolled back to the previous version; the service is healthy again")
	return errors.New("update aborted: the new binary failed its health check")
}

// mustRead is backupBinary's counterpart for restores; the backup was just
// written by this process, so failing to read it is fatal and unexpected.
func mustRead(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		panic(fmt.Sprintf("read backup %s: %v", path, err))
	}
	return data
}

// ---- GitHub release API (stdlib JSON, no deps) ----

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type releaseInfo struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

// fetchLatestRelease asks api for the newest published release of repo,
// with honest errors for the two failure modes strangers hit: private repo
// (404/401 without a token) and no release published yet.
func fetchLatestRelease(ctx context.Context, api, repo string) (*releaseInfo, error) {
	url := strings.TrimSuffix(api, "/") + "/repos/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach %s: %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusUnauthorized:
		hint := "no release is published there yet (build + publish one with `make release`)"
		if resp.StatusCode == http.StatusUnauthorized {
			hint = "the repo is private — export GITHUB_TOKEN with read access first"
		}
		return nil, fmt.Errorf("%s answered %d: %s", url, resp.StatusCode, hint)
	default:
		return nil, fmt.Errorf("%s answered %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel releaseInfo
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("decode the release reply from %s: %w", url, err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("%s returned a release with no tag_name", url)
	}
	return &rel, nil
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

func downloadAsset(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: answered %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	return data, nil
}

// verifySum reports whether data's sha256 matches the entry for name in a
// sha256sum-style file ("<hex>  <name>", one per line).
func verifySum(data, sums []byte, name string) bool {
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 2 && fields[1] == name && strings.EqualFold(fields[0], want) {
			return true
		}
	}
	return false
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

// waitHealthy polls url until it answers 200 or timeout passes.
func waitHealthy(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("answered %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: %w (waited %s)", url, lastErr, timeout)
		}
		time.Sleep(time.Second)
	}
}
