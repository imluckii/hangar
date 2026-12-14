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

// IsNewer reports whether latest > current, comparing v-prefixed dotted
// integers componentwise (v1.10.0 > v1.9.2). Anything non-numeric (a dev
// build, a git-describe string like v0.3.1-4-gabc) falls back to "any
// different release is newer", so odd builds still update exactly once.
func IsNewer(latest, current string) bool {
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
