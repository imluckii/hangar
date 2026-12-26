package main

// The idle-gated deploy (scripts/hangar-deploy-when-idle.sh) swaps the
// production binary, so nothing here runs it against a service. What can be
// checked anywhere is what made stale idle-watchers dangerous: the guards
// hold at the moment of the swap and not only when the watcher is armed,
// the idle gate reads every journal spelling and the engine's in-flight
// counter, and a rollback keeps its copy. curl, journalctl, systemctl and
// git are stubbed through PATH.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	deployWant  = "v1.2.1-3-gabc1234"
	deployPrev  = "v1.2.0"
	deployBuild = "abc1234"
	deployLive  = "live binary, logs msg=request_completed\n"
	deployNew   = "new binary stamped " + deployWant + "\n"
)

// The stubs read their script from DEPLOY_STUB: files the test flips while
// the deploy runs, the way the box would change under it.
const deployStubs = `
curl:
  url="${@: -1}"
  case "$url" in
    */health)
      ver=$(cat "$DEPLOY_STUB/live_version")
      if [ -f "$DEPLOY_STUB/in_flight" ]; then
        echo "{\"status\":\"ok\",\"version\":\"$ver\",\"in_flight\":$(cat "$DEPLOY_STUB/in_flight")}"
      else
        echo "{\"status\":\"ok\",\"version\":\"$ver\"}"
      fi ;;
    *)
      for a in "$@"; do
        [ "$a" = '%{http_code}' ] && { cat "$DEPLOY_STUB/public_code" 2>/dev/null || echo 302; exit 0; }
      done
      echo '<title>Hangar</title><script src="/assets/index-abc123DEF.js"></script>' ;;
  esac

journalctl:
  echo "$*" >> "$DEPLOY_STUB/journalctl.log"
  [ -f "$DEPLOY_STUB/journal_unreadable" ] && exit 1
  for a in "$@"; do
    [ "$a" = '1 min ago' ] && { cat "$DEPLOY_STUB/journal" 2>/dev/null; exit 0; }
  done
  exit 0

systemctl:
  echo "$*" >> "$DEPLOY_STUB/systemctl.log"
  case "$1 $2" in
    "restart hangar")
      n=$(cat "$DEPLOY_STUB/restarts" 2>/dev/null || echo 0)
      n=$((n + 1))
      echo "$n" > "$DEPLOY_STUB/restarts"
      if [ -f "$DEPLOY_STUB/after_restart_$n" ]; then cp "$DEPLOY_STUB/after_restart_$n" "$DEPLOY_STUB/live_version"; fi ;;
    "is-active -q") [ ! -f "$DEPLOY_STUB/inactive" ] ;;
    "show -p") echo "Tue 2026-12-26 10:00:00 UTC" ;;
  esac

git:
  case "$*" in *rev-parse*) cat "$DEPLOY_STUB/git_head" ;; *) exit 1 ;; esac
`

type deployStage struct {
	stubDir string
	binDir  string // the stub commands, first on PATH
	repo    string
	live    string // bin/hangar
	next    string // bin/hangar.new
}

func newDeployStage(t *testing.T) *deployStage {
	t.Helper()
	s := &deployStage{stubDir: t.TempDir(), binDir: t.TempDir(), repo: t.TempDir()}
	s.live = filepath.Join(s.repo, "bin", "hangar")
	s.next = s.live + ".new"
	if err := os.MkdirAll(filepath.Dir(s.live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.live, []byte(deployLive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.next, []byte(deployNew), 0o755); err != nil {
		t.Fatal(err)
	}
	s.put(t, "live_version", deployPrev+"\n")
	s.put(t, "git_head", deployBuild+"\n")
	s.put(t, "after_restart_1", deployWant+"\n")

	name := ""
	var body strings.Builder
	for _, line := range strings.Split(strings.TrimPrefix(deployStubs, "\n"), "\n") {
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "  ") {
			if name != "" {
				writeStub(t, s.binDir, name, body.String())
			}
			name, body = strings.TrimSuffix(line, ":"), strings.Builder{}
			continue
		}
		body.WriteString(strings.TrimPrefix(line, "  ") + "\n")
	}
	writeStub(t, s.binDir, name, body.String())
	return s
}

func writeStub(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (s *deployStage) put(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.stubDir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *deployStage) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.stubDir, name))
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *deployStage) file(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

// env is the deploy's contract with every wait shrunk for a test. The
// stub directory leads PATH, so curl, journalctl, systemctl and git are the
// stubs and everything else is the box's own.
func (s *deployStage) env(override ...string) []string {
	values := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		values[k] = v
	}
	values["PATH"] = s.binDir + ":" + os.Getenv("PATH")
	for _, kv := range []string{
		"DEPLOY_STUB=" + s.stubDir,
		"REPO=" + s.repo,
		"UNIT=hangar",
		"HEALTH_URL=http://stub/health",
		"PUBLIC_URL=http://stub/",
		"POLL_SECONDS=0.05",
		"SETTLE_SECONDS=0.05",
		"RESTART_SETTLE_SECONDS=0.05",
		"HEALTH_POLL_SECONDS=0.05",
		"MAX_WAIT_SECONDS=30",
		"WANT=" + deployWant,
		"PREV=" + deployPrev,
		"BUILD_SHA=" + deployBuild,
		"PREV_SHA=def4567",
	} {
		k, v, _ := strings.Cut(kv, "=")
		values[k] = v
	}
	for _, kv := range override {
		k, v, _ := strings.Cut(kv, "=")
		values[k] = v
	}
	env := make([]string, 0, len(values))
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	return env
}

type deployRun struct {
	code int
	out  string
}

func (s *deployStage) start(t *testing.T, env []string) chan deployRun {
	t.Helper()
	cmd := exec.Command("bash", deployScriptPath(t))
	cmd.Env = env
	done := make(chan deployRun, 1)
	go func() {
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Error(err)
		}
		done <- deployRun{code: code, out: string(out)}
	}()
	return done
}

func (s *deployStage) run(t *testing.T, env []string) deployRun {
	t.Helper()
	select {
	case r := <-s.start(t, env):
		return r
	case <-time.After(60 * time.Second):
		t.Fatal("the deploy did not finish")
		return deployRun{}
	}
}

func deployScriptPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "scripts", "hangar-deploy-when-idle.sh")
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	return path
}

// assertUntouched says a refused deploy swapped nothing: the new binary is
// still waiting, the live one is the one the stage started with, and the
// service was never restarted.
func (s *deployStage) assertUntouched(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(s.next); err != nil {
		t.Errorf("the new binary was moved into place: %v", err)
	}
	if got := s.file(s.live); got != deployLive {
		t.Errorf("the live binary was replaced: %q", got)
	}
	if strings.Contains(s.read(t, "systemctl.log"), "restart") {
		t.Errorf("the service was restarted:\n%s", s.read(t, "systemctl.log"))
	}
}

// assertNoSwap is assertUntouched for stages whose setup changed a binary
// on purpose: only the restart and the swap are checked.
func (s *deployStage) assertNoSwap(t *testing.T) {
	t.Helper()
	if strings.Contains(s.read(t, "systemctl.log"), "restart") {
		t.Errorf("the service was restarted:\n%s", s.read(t, "systemctl.log"))
	}
}

func TestDeployIdleScriptParsesAndSelftests(t *testing.T) {
	script := deployScriptPath(t)
	if out, err := exec.Command("bash", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	out, err := exec.Command("bash", script, "--selftest").CombinedOutput()
	if err != nil {
		t.Fatalf("--selftest: %v\n%s", err, out)
	}
	// The gate reads both spellings the engine has logged and nothing else.
	if want := "selftest: access=1 completion=1 websocket=1 quiet=0"; !strings.Contains(string(out), want) {
		t.Errorf("--selftest printed %q, want it to contain %q", out, want)
	}
	// --help explains the contract; a run without it is refused.
	out, err = exec.Command("bash", script, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help: %v", err)
	}
	for _, want := range []string{"WANT", "PREV", "BUILD_SHA", "PREV_SHA", "gate time"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--help lacks %q:\n%s", want, out)
		}
	}
	if out, err := exec.Command("bash", script).CombinedOutput(); err == nil || !strings.Contains(string(out), "WANT, PREV and BUILD_SHA are required") {
		t.Errorf("a run without the contract must be refused: %v\n%s", err, out)
	}
}

func TestDeployIdleScriptDeploysWhenQuiet(t *testing.T) {
	s := newDeployStage(t)
	s.put(t, "journal", "msg=config_reload changed_sections=[]\n")
	r := s.run(t, s.env())
	if r.code != 0 || !strings.Contains(r.out, "DEPLOYED") {
		t.Fatalf("deploy: %d\n%s", r.code, r.out)
	}
	if _, err := os.Stat(s.next); !os.IsNotExist(err) {
		t.Errorf("the new binary is still waiting: %v", err)
	}
	if got := s.file(s.live); got != deployNew {
		t.Errorf("live binary = %q, want the new one", got)
	}
	rollback := s.live + ".rollback-def4567"
	if got := s.file(rollback); got != deployLive {
		t.Errorf("rollback copy = %q, want the previous binary", got)
	}
	if n := strings.Count(s.read(t, "systemctl.log"), "restart hangar"); n != 1 {
		t.Errorf("restarts = %d, want 1", n)
	}
	if reads := strings.Count(s.read(t, "journalctl.log"), "1 min ago"); reads < 2 {
		t.Errorf("the gate read the journal %d times, want two quiet reads", reads)
	}
}

func TestDeployIdleScriptRefusesAtArmTime(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, s *deployStage){
		"live version moved": func(t *testing.T, s *deployStage) {
			s.put(t, "live_version", "v1.1.9\n")
		},
		"HEAD moved": func(t *testing.T, s *deployStage) {
			s.put(t, "git_head", "0000000\n")
		},
		"nothing to deploy": func(t *testing.T, s *deployStage) {
			if err := os.Remove(s.next); err != nil {
				t.Fatal(err)
			}
		},
		"gate cannot read the pool": func(t *testing.T, s *deployStage) {
			if err := os.WriteFile(s.live, []byte("a binary that logs nothing the gate knows\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDeployStage(t)
			breakIt(t, s)
			r := s.run(t, s.env())
			if r.code != 1 || !strings.Contains(r.out, "ABORT: arm:") {
				t.Fatalf("refusal: %d\n%s", r.code, r.out)
			}
			s.assertNoSwap(t)
		})
	}
	s := newDeployStage(t)
	if err := os.WriteFile(s.next, []byte("some other build\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := s.run(t, s.env()); r.code != 1 || !strings.Contains(r.out, "does not carry") {
		t.Fatalf("a binary that is not the build must be refused: %d\n%s", r.code, r.out)
	}
	s.assertNoSwap(t)
}

// The hazard the old watcher had: its guards ran once, at arm time, and the
// swap fired up to three hours later with no re-check, so a deploy that
// landed meanwhile was overwritten by the older armed build. The pool is
// busy when the watcher arms; while it waits, the live version (or HEAD)
// moves; the pool then goes quiet. The gate must refuse at the swap.
func TestDeployIdleScriptRevalidatesAtTheGate(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, s *deployStage){
		"a deploy landed meanwhile": func(t *testing.T, s *deployStage) {
			s.put(t, "live_version", "v1.3.0\n")
		},
		"HEAD moved meanwhile": func(t *testing.T, s *deployStage) {
			s.put(t, "git_head", "0000000\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDeployStage(t)
			s.put(t, "journal", "msg=request_completed request_id=r1 route=v1/chat/completions method=POST status=200\n")
			done := s.start(t, s.env())

			// Wait until the watcher has read the busy pool, then move the
			// world under it and let the pool go quiet.
			deadline := time.Now().Add(30 * time.Second)
			for strings.Count(s.read(t, "journalctl.log"), "1 min ago") < 3 {
				if time.Now().After(deadline) {
					t.Fatal("the watcher never read the journal")
				}
				time.Sleep(20 * time.Millisecond)
			}
			s.assertUntouched(t)
			move(t, s)
			s.put(t, "journal", "")

			select {
			case r := <-done:
				if r.code != 1 || !strings.Contains(r.out, "ABORT: gate:") {
					t.Fatalf("the gate swapped anyway: %d\n%s", r.code, r.out)
				}
			case <-time.After(60 * time.Second):
				t.Fatal("the deploy did not finish")
			}
			s.assertUntouched(t)
		})
	}
}

// The journal cannot see a stream that is still running: it logs when a
// request completes. When /health reports in_flight, the gate waits for
// zero on top of a quiet journal.
func TestDeployIdleScriptWaitsForInFlightRequests(t *testing.T) {
	s := newDeployStage(t)
	s.put(t, "in_flight", "1\n")
	done := s.start(t, s.env())
	time.Sleep(400 * time.Millisecond)
	s.assertUntouched(t)
	select {
	case r := <-done:
		t.Fatalf("the gate opened with a request in flight: %d\n%s", r.code, r.out)
	default:
	}
	s.put(t, "in_flight", "0\n")
	select {
	case r := <-done:
		if r.code != 0 || !strings.Contains(r.out, "DEPLOYED") {
			t.Fatalf("deploy after the stream ended: %d\n%s", r.code, r.out)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the deploy did not finish")
	}
}

// A journal that cannot be read is busy, never idle, and a pool that never
// goes quiet times out with nothing swapped.
func TestDeployIdleScriptNeverMistakesAnUnreadableJournalForIdle(t *testing.T) {
	s := newDeployStage(t)
	s.put(t, "journal_unreadable", "")
	r := s.run(t, s.env("MAX_WAIT_SECONDS=0"))
	if r.code != 2 || !strings.Contains(r.out, "journal unreadable") || !strings.Contains(r.out, "TIMEOUT") {
		t.Fatalf("unreadable journal: %d\n%s", r.code, r.out)
	}
	s.assertUntouched(t)
}

// A deploy that cannot serve is rolled back. The rollback binary is copied
// back, never moved, so a second failure still finds it in bin/.
func TestDeployIdleScriptRollsBackAndKeepsTheCopy(t *testing.T) {
	s := newDeployStage(t)
	s.put(t, "after_restart_1", "v0.0.0-broken\n")
	s.put(t, "after_restart_2", deployPrev+"\n")
	r := s.run(t, s.env())
	if r.code != 3 || !strings.Contains(r.out, "rolled back") {
		t.Fatalf("rollback: %d\n%s", r.code, r.out)
	}
	if got := s.file(s.live); got != deployLive {
		t.Errorf("live binary after the rollback = %q, want the previous binary", got)
	}
	rollback := s.live + ".rollback-def4567"
	if got := s.file(rollback); got != deployLive {
		t.Errorf("the rollback copy must survive the rollback, got %q", got)
	}
	if _, err := os.Stat(s.live + ".rollback.restore"); !os.IsNotExist(err) {
		t.Errorf("the restore temp file was left behind: %v", err)
	}
	if n := strings.Count(s.read(t, "systemctl.log"), "restart hangar"); n != 2 {
		t.Errorf("restarts = %d, want 2 (the deploy and the rollback)", n)
	}
}
