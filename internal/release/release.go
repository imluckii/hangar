// Package release is what the updater (`hangar update`, run by root) and the
// panel's update check (the unprivileged service) must agree on: which tags
// name a release, which of two is newer, how the latest release is read from
// GitHub, and the two files the service and the root update helper use to
// talk to each other.
//
// The service never decides what gets installed. It writes a request flag
// naming nothing but an id; the helper reads the release from the API origin
// and repository pinned in its own unit file. A request that names another
// origin or repository is refused, never followed: config.yaml and the flag
// directory are writable by the service user, and that user must not be able
// to point a root process at a binary of its choosing.
package release

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	// DefaultRepo is the GitHub repository releases are read from.
	DefaultRepo = "imluckii/hangar"
	// DefaultAPI is the GitHub API the release list is read from.
	DefaultAPI = "https://api.github.com"
)

// stableTagRe is the only tag shape a release build may use (REL-06): a
// git-describe string or an overridden version is refused rather than
// installed as an undiscoverable release name.
var stableTagRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// Stable reports whether tag is a stable vX.Y.Z release tag.
func Stable(tag string) bool { return stableTagRe.MatchString(tag) }

// Validate refuses git-describe strings and overridden versions as release
// tags, with the message the updater prints.
func Validate(tag string) error {
	if !Stable(tag) {
		return fmt.Errorf("release tag %q is not a stable vX.Y.Z tag — refusing to update from an untagged or overridden build", tag)
	}
	return nil
}

// describeRe is a build named by git describe: a stable tag, the commits
// since it, and the commit (v1.2.1-42-g614e6c2, optionally -dirty).
var describeRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+-[0-9]+-g[0-9a-f]{7,40}(-dirty)?$`)

// parseDescribe splits a git-describe build into its base tag and the
// number of commits since that tag.
func parseDescribe(tag string) (base string, ahead int, ok bool) {
	if !describeRe.MatchString(tag) {
		return "", 0, false
	}
	parts := strings.SplitN(strings.TrimPrefix(tag, "v"), "-", 3)
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", 0, false
	}
	return "v" + parts[0], n, true
}

// IsNewer reports whether latest > current, comparing v-prefixed dotted
// integers componentwise (v1.10.0 > v1.9.2). A build described from its
// tag (v1.2.1-42-g614e6c2) is that tag plus 42 commits, so the tag itself
// is never newer than it; only a later tag is. Anything else non-numeric
// (a dev build) falls back to "any different release is newer", so odd
// builds still update exactly once.
func IsNewer(latest, current string) bool {
	lb, la, lok := parseDescribe(latest)
	cb, ca, cok := parseDescribe(current)
	if cok && (lok || Stable(latest)) {
		if !lok {
			lb, la = latest, 0
		}
		switch tagCompare(lb, cb) {
		case 1:
			return true
		case -1:
			return false
		}
		return la > ca // the same base: whichever is further along
	}
	l, lerr := ParseTag(latest)
	c, cerr := ParseTag(current)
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

// tagCompare is -1, 0 or 1 for two stable tags.
func tagCompare(a, b string) int {
	x, _ := ParseTag(a)
	y, _ := ParseTag(b)
	for i := range x {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ParseTag parses "v1.2.3" (2 or 3 components) into comparable ints.
func ParseTag(tag string) ([3]int, error) {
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
