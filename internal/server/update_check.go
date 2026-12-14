package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/release"
)

// The panel's release check: one anonymous read of GitHub's release list
// every few hours, cached in memory and on disk, with the reply's validator
// sent back as If-None-Match. GitHub allows 60 anonymous reads an hour per
// address, and a conditional read that changes nothing (a 304) is not
// counted; a persisted "last attempt" keeps a restart loop under that
// budget too. A failed check is recorded for the Settings page and never
// raised: the panel works the same whether or not it learned the newest
// release. Nothing about this install leaves the machine with it.

// updateCheckCadence is the release check's clock; fields, so tests can
// shrink them instead of waiting.
type updateCheckCadence struct {
	interval  time.Duration // between two reads
	minGap    time.Duration // at most one read per this, whatever asks
	bootDelay time.Duration // after the process starts, before the first
	timeout   time.Duration // one read's budget
}

func defaultUpdateCheckCadence() updateCheckCadence {
	return updateCheckCadence{interval: 6 * time.Hour, minGap: 2 * time.Minute, bootDelay: 5 * time.Second, timeout: 20 * time.Second}
}

// updateCheckCache is what is kept of the check, on disk between runs
// (data_dir/update-check.json) and in memory while running.
type updateCheckCache struct {
	Repo        string    `json:"repo"`
	Latest      string    `json:"latest,omitempty"`
	ETag        string    `json:"etag,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
	AttemptedAt time.Time `json:"attempted_at"`
	Error       string    `json:"error,omitempty"`
}

// updateSnapshot is the check as the panel sees it right now.
type updateSnapshot struct {
	Enabled   bool
	Repo      string
	Latest    string
	CheckedAt time.Time
	Err       string
	Checking  bool
}

type updateChecker struct {
	cfg       *config.Manager
	api       string
	cadence   updateCheckCadence
	cachePath string
	client    *http.Client
	logger    *slog.Logger
	now       func() time.Time

	mu               sync.Mutex
	cache            updateCheckCache
	inflight         bool
	rateLimitedUntil time.Time
	wake             chan struct{}
}

func newUpdateChecker(cfg *config.Manager, api string, cadence updateCheckCadence, cachePath string, client *http.Client, logger *slog.Logger) *updateChecker {
	c := &updateChecker{
		cfg: cfg, api: api, cadence: cadence, cachePath: cachePath, client: client, logger: logger,
		now:  time.Now,
		wake: make(chan struct{}, 1),
	}
	c.loadCache()
	return c
}

// loadCache keeps what an earlier run learned (the newest release, its
// validator, when this address last asked), when the file is intact.
func (c *updateChecker) loadCache() {
	data, err := os.ReadFile(c.cachePath)
	if err != nil {
		return
	}
	var cache updateCheckCache
	if json.Unmarshal(data, &cache) != nil {
		return
	}
	c.mu.Lock()
	c.cache = cache
	c.mu.Unlock()
}

func (c *updateChecker) persistLocked() {
	data, err := json.Marshal(c.cache)
	if err != nil || release.WriteFileAtomic(c.cachePath, data, 0o600) != nil {
		c.logger.Debug("update_check_cache_not_written", "error", err)
	}
}

// Snapshot is the check as of now, for the repository the config names. An
// answer cached for another repository is not one.
func (c *updateChecker) Snapshot() updateSnapshot {
	cfg := c.cfg.Current()
	repo := cfg.UpdateRepo()
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := updateSnapshot{Enabled: cfg.UpdateCheckEnabled(), Repo: repo, Checking: c.inflight}
	if c.cache.Repo == repo {
		snap.Latest, snap.CheckedAt, snap.Err = c.cache.Latest, c.cache.CheckedAt, c.cache.Error
	}
	return snap
}

// wake asks the loop to look at the clock again: the config changed, or the
// panel is waiting for a first answer.
func (c *updateChecker) nudge() {
	select {
	case c.wake <- struct{}{}:
	default: // already asked
	}
}

// Run is the one goroutine behind the check. It sleeps until a read is due
// (or until nudged), reads, and sleeps again; ctx ends it.
func (c *updateChecker) Run(ctx context.Context) {
	timer := time.NewTimer(c.cadence.bootDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-c.wake:
		}
		if delay := c.untilDue(); delay > 0 {
			timer.Reset(delay)
			continue
		}
		c.read(ctx)
		timer.Reset(c.cadence.minGap)
	}
}

// untilDue is how long before a read should happen; zero when it is due now.
func (c *updateChecker) untilDue() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	cfg := c.cfg.Current()
	if c.inflight || !cfg.UpdateCheckEnabled() {
		return c.cadence.interval
	}
	var due time.Time
	switch {
	case c.cache.Repo != cfg.UpdateRepo() || c.cache.CheckedAt.IsZero():
		due = now // nothing known for this repository yet
	default:
		due = c.cache.CheckedAt.Add(c.cadence.interval)
	}
	// whatever is due, the address keeps its budget across restarts
	if gap := c.cache.AttemptedAt.Add(c.cadence.minGap); gap.After(due) {
		due = gap
	}
	if c.rateLimitedUntil.After(due) {
		due = c.rateLimitedUntil
	}
	return max(due.Sub(now), 0)
}

// read performs one read of the release list, outside the lock, and records
// what it learned.
func (c *updateChecker) read(ctx context.Context) {
	c.mu.Lock()
	if c.inflight {
		c.mu.Unlock()
		return
	}
	c.inflight = true
	repo := c.cfg.Current().UpdateRepo()
	if c.cache.Repo != repo {
		c.cache = updateCheckCache{Repo: repo} // another repository: neither its answer nor its validator counts
	}
	c.cache.AttemptedAt = c.now()
	c.persistLocked()
	etag := c.cache.ETag
	c.mu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, c.cadence.timeout)
	res, err := release.FetchLatest(rctx, c.client, c.api, repo, etag)
	cancel()

	c.mu.Lock()
	c.inflight = false
	now := c.now()
	if err != nil {
		c.cache.Error = err.Error()
		var limited *release.RateLimitError
		if errors.As(err, &limited) && !limited.Until.IsZero() {
			c.rateLimitedUntil = limited.Until
		}
		c.logger.Warn("update_check_failed", "reason", updateCheckReason(err))
	} else {
		c.cache.CheckedAt = now
		c.cache.Error = ""
		if !res.Unchanged {
			c.cache.Latest, c.cache.ETag = res.Tag, res.ETag
		}
		c.logger.Debug("update_check", "latest", c.cache.Latest, "unchanged", res.Unchanged)
	}
	c.persistLocked()
	c.mu.Unlock()
}

// updateCheckReason is the bounded reason a failed check logs (the error
// text itself goes to the panel, never the journal).
func updateCheckReason(err error) string {
	var limited *release.RateLimitError
	var status *release.HTTPStatusError
	var netErr *url.Error
	switch {
	case errors.As(err, &limited):
		return "rate_limited"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &status):
		return fmt.Sprintf("http_%d", status.Code)
	case errors.As(err, &netErr):
		return "unreachable"
	default:
		return "bad_reply"
	}
}

// newerRelease is what the panel should offer, if anything: the newest
// stable release when it is newer than this binary. A latest tag that is not
// a stable vX.Y.Z is not offered (the updater would refuse it) and is
// reported as the check's problem instead.
func newerRelease(snap updateSnapshot, current string) (latest string, problem string) {
	if !snap.Enabled || snap.Latest == "" {
		return "", ""
	}
	if !release.Stable(snap.Latest) {
		return "", fmt.Sprintf("the latest release is tagged %q, which is not a stable vX.Y.Z", snap.Latest)
	}
	if !release.IsNewer(snap.Latest, current) {
		return "", ""
	}
	return snap.Latest, ""
}
