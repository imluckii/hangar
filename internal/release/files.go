package release

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The two files the service and the root helper talk through, and the unit
// names that go with them.
const (
	// FlagFile is the request flag, under the service's runtime directory:
	// /run/hangar/update-request. Its existence starts the helper's path unit.
	FlagFile = "update-request"
	// StatusFile is the helper's record of one run, beside the unit's config.
	StatusFile = "update-status.json"

	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"

	// MaxRequestAge is how old a request may be when the helper finds it.
	// Older ones were left behind by a path unit that never ran (or a box
	// that was asleep) and are dropped rather than run as a surprise.
	MaxRequestAge = 10 * time.Minute
	// MinRunGap is how long after one run started the helper refuses the
	// next: a flag written in a loop must not become a loop of restarts.
	MinRunGap = time.Minute
	// MaxLogBytes is how much of the updater's output one status keeps.
	MaxLogBytes = 6000
	// MaxFieldRunes bounds anything read off disk before it is shown again.
	MaxFieldRunes = 256
)

// Request is the flag file's content. It names nothing the helper trusts:
// the id ties the outcome to the click that asked for it, and the rest is
// what the panel saw when it asked, kept for the record.
type Request struct {
	ID          string    `json:"id"`
	RequestedAt time.Time `json:"requested_at"`
	From        string    `json:"from,omitempty"`
	To          string    `json:"to,omitempty"`
	Repo        string    `json:"repo,omitempty"`
}

// Status is update-status.json: what the helper did for one request.
type Status struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	// From is the version the helper's own binary reported when it started.
	From string `json:"from,omitempty"`
	// To is the release it set out to install.
	To string `json:"to,omitempty"`
	// Version is what /health answered once the run was over.
	Version string `json:"version,omitempty"`
	// RolledBack is true when a failed run put the previous binary back.
	RolledBack bool `json:"rolled_back,omitempty"`
	// Error is why a failed run failed, in the updater's own words.
	Error string `json:"error,omitempty"`
	// Log is the tail of the updater's output.
	Log string `json:"log,omitempty"`
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// NewID mints a request id: 128 bits of randomness in hex.
func NewID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand does not fail on Linux (a broken getrandom aborts the
		// process first); a short id would still only be a correlation key.
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// ValidID reports whether id has the shape a request id may have.
func ValidID(id string) bool { return idRe.MatchString(id) }

// UnitBase reduces a unit reference to its bare name: the file name without
// its .service or .path suffix. "", "hangar", "hangar.service" and
// "/etc/systemd/system/hangar.service" are all "hangar".
func UnitBase(unit string) string {
	base := filepath.Base(strings.TrimSpace(unit))
	base = strings.TrimSuffix(base, ".service")
	base = strings.TrimSuffix(base, ".path")
	if base == "" || base == "." {
		return "hangar"
	}
	return base
}

// RuntimeDir is the service's runtime directory for a unit: /run/hangar.
func RuntimeDir(unit string) string { return "/run/" + UnitBase(unit) }

// FlagPath is where a unit's service writes its update request.
func FlagPath(unit string) string { return RuntimeDir(unit) + "/" + FlagFile }

// StatusPath is the helper's status file: beside the config the unit serves.
func StatusPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), StatusFile)
}

// HelperService is the root oneshot that runs an update for a unit.
func HelperService(unit string) string { return UnitBase(unit) + "-update.service" }

// HelperPath is the path unit that watches a unit's request flag.
func HelperPath(unit string) string { return UnitBase(unit) + "-update.path" }

// ReadRequest reads the flag at path. A missing file answers an error that
// matches os.ErrNotExist. Only a regular file is read: the flag directory
// belongs to the service user, and root follows no symlink planted there.
func ReadRequest(path string) (*Request, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("the update request %s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var req Request
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, fmt.Errorf("read the update request %s: %w", path, err)
	}
	if !ValidID(req.ID) {
		return nil, fmt.Errorf("the update request %s has no usable id", path)
	}
	req.From, req.To, req.Repo = Clip(req.From), Clip(req.To), Clip(req.Repo)
	return &req, nil
}

// WriteRequest writes the flag complete and at once: a temp file beside it,
// renamed into place, so the path unit never starts on a half-written file.
func WriteRequest(path string, req Request) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, 0o644)
}

// ReadStatus reads the helper's record at path. A missing file answers an
// error that matches os.ErrNotExist.
func ReadStatus(path string) (*Status, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("read the update status %s: %w", path, err)
	}
	switch st.State {
	case StateRunning, StateDone, StateFailed:
	default:
		return nil, fmt.Errorf("the update status %s names no known state", path)
	}
	st.From, st.To, st.Version, st.Error = Clip(st.From), Clip(st.To), Clip(st.Version), Clip(st.Error)
	if len(st.Log) > MaxLogBytes {
		st.Log = st.Log[len(st.Log)-MaxLogBytes:]
	}
	return &st, nil
}

// WriteStatus writes the helper's record where the service can read it:
// 0644 whatever the helper's umask, as root writes into the service's
// directory. The rename replaces the name without following it, so a
// symlink planted at that name is overwritten, never written through.
func WriteStatus(path string, st Status) error {
	if len(st.Log) > MaxLogBytes {
		st.Log = st.Log[len(st.Log)-MaxLogBytes:]
	}
	st.Error = Clip(st.Error)
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, 0o644)
}

// Clip bounds a string that came off disk before it is shown or stored
// again: no control characters, at most MaxFieldRunes runes.
func Clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if runes := []rune(s); len(runes) > MaxFieldRunes {
		return string(runes[:MaxFieldRunes])
	}
	return s
}

// WriteFileAtomic writes data to path through a temp file beside it and a
// rename, with exactly the mode given whatever the umask. A reader never
// sees a partial file, and the rename takes the name without following
// anything planted there. The directory must exist: nothing is created on
// the say-so of a path.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create a temp file next to %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("move %s into place as %s: %w", name, path, err)
	}
	name = ""
	return nil
}

// Tail is a writer that keeps the last MaxLogBytes of what it is given.
type Tail struct {
	buf []byte
}

// Write keeps the tail of p and reports all of it written.
func (t *Tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > MaxLogBytes {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-MaxLogBytes:]...)
	}
	return len(p), nil
}

// String is what was kept.
func (t *Tail) String() string { return string(t.buf) }
