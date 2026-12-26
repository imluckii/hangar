package pool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

var cooldownEpoch = time.Unix(1_760_000_000, 0).UTC()

// windowErr is a spent quota window that names its reset (codex
// usage_limit_reached with resets_at).
func windowErr(reset time.Time) error {
	return &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, reset.Unix()),
	}
}

// codexHeaderErr is a spent quota window carrying only reset headers.
func codexHeaderErr(reset time.Time) error {
	return &provider.StatusError{
		Code:    http.StatusTooManyRequests,
		Body:    `{"error":{"type":"usage_limit_reached"}}`,
		Headers: http.Header{"X-Codex-Primary-Reset-At": {strconv.FormatInt(reset.Unix(), 10)}},
	}
}

// generic429 carries no reset and no recognizable marker.
func generic429() error {
	return &provider.StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"message":"slow down"}}`}
}

// captureLogs swaps the pool logger for a DEBUG handler writing to a buffer.
func captureLogs(f *fixture) *bytes.Buffer {
	var buf bytes.Buffer
	f.pool.logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &buf
}

func benchOf(t *testing.T, f *fixture, id string) bench {
	t.Helper()
	f.pool.mu.Lock()
	defer f.pool.mu.Unlock()
	b, ok := f.pool.cooldown[id]
	if !ok {
		t.Fatalf("account %q is not benched", id)
	}
	return b
}

func TestCooldownWindowUsesAdvertisedReset(t *testing.T) {
	f := newFixture(t, nil)
	now := f.fakeClock(cooldownEpoch)
	reset := cooldownEpoch.Add(2 * time.Hour)

	f.pool.Report("a", windowErr(reset))
	if got := benchOf(t, f, "a").until; !got.Equal(reset) {
		t.Fatalf("bench until = %v, want the advertised reset %v", got, reset)
	}
	if pick, err := f.pool.Pick("m", "", nil); err != nil || pick.Account.ID != "b" {
		t.Fatalf("pick = %+v err = %v, want b", pick, err)
	}

	// One minute before the reset the account is still cooling.
	*now = reset.Add(-time.Minute)
	if pick, err := f.pool.Pick("m", "", nil); err != nil || pick.Account.ID != "b" {
		t.Fatalf("before reset: pick = %+v err = %v", pick, err)
	}
	// After it, fill-first returns to a and the bench is gone.
	*now = reset.Add(time.Second)
	if pick, err := f.pool.Pick("m", "", nil); err != nil || pick.Account.ID != "a" {
		t.Fatalf("after reset: pick = %+v err = %v", pick, err)
	}
	f.pool.mu.Lock()
	_, cooled := f.pool.cooldown["a"]
	f.pool.mu.Unlock()
	if cooled {
		t.Fatal("expired bench survived the pick")
	}
}

func TestCooldownCodexResetHeader(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	reset := cooldownEpoch.Add(45 * time.Minute)

	f.pool.Report("a", codexHeaderErr(reset))
	if got := benchOf(t, f, "a").until; !got.Equal(reset) {
		t.Fatalf("bench until = %v, want %v", got, reset)
	}
}

func TestCooldownThrottleUsesRetryAfter(t *testing.T) {
	f := newFixture(t, nil) // configured fallback is one hour
	f.fakeClock(cooldownEpoch)

	f.pool.Report("a", throttleErr(90*time.Second))
	if got, want := benchOf(t, f, "a").until, cooldownEpoch.Add(90*time.Second); !got.Equal(want) {
		t.Fatalf("throttle bench until = %v, want %v", got, want)
	}
	if pick, _ := f.pool.Pick("m", "", nil); pick.Account.ID != "b" {
		t.Fatalf("pick = %q, want b", pick.Account.ID)
	}
	// The operator reason stays bounded but names the status class.
	for _, st := range f.pool.Statuses() {
		if st.ID == "a" && !strings.Contains(st.Reason, "429") {
			t.Fatalf("cooldown reason = %q, want 429", st.Reason)
		}
	}
}

func TestCooldownZai1308UsesConfiguredFallback(t *testing.T) {
	f := newFixture(t, nil) // configured fallback is one hour
	f.fakeClock(cooldownEpoch)

	// A spent z.ai window that names no reset cannot shorten the bench.
	f.pool.Report("a", &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":{"code":"1308","message":"Usage limit reached for glm-5.4"}}`,
	})
	if got, want := benchOf(t, f, "a").until, cooldownEpoch.Add(time.Hour); !got.Equal(want) {
		t.Fatalf("1308 bench until = %v, want %v", got, want)
	}
}

func TestCooldownThrottleWithoutHintIsThirtySeconds(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)

	// z.ai 1302 with no reset head: the 30s throttle default, not the
	// configured hour (F-02).
	f.pool.Report("a", throttleErr())
	if got, want := benchOf(t, f, "a").until, cooldownEpoch.Add(30*time.Second); !got.Equal(want) {
		t.Fatalf("no-hint throttle bench until = %v, want 30s", got)
	}
}

func TestCooldownGenericUsesConfiguredFallback(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)

	f.pool.Report("a", generic429())
	if got, want := benchOf(t, f, "a").until, cooldownEpoch.Add(time.Hour); !got.Equal(want) {
		t.Fatalf("generic bench until = %v, want configured fallback %v", got, want)
	}
}

// A zero-valued cooldown means the documented default (five minutes), not
// the old one-minute fallback (F-14).
func TestCooldownZeroFallsBackToFiveMinutes(t *testing.T) {
	until, _ := cooldownFor(&config.Config{}, provider.ClassQuota, generic429(), cooldownEpoch)
	if got := until.Sub(cooldownEpoch); got != 5*time.Minute {
		t.Fatalf("zero-cooldown bench = %v, want 5m", got)
	}
	authUntil, _ := cooldownFor(&config.Config{}, provider.ClassAuth, errors.New("invalid_grant"), cooldownEpoch)
	if got := authUntil.Sub(cooldownEpoch); got != 5*time.Minute {
		t.Fatalf("zero-cooldown auth bench = %v, want 5m", got)
	}
}

func TestCooldownNeverShortensALongerBench(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	reset := cooldownEpoch.Add(2 * time.Hour)

	f.pool.Report("a", windowErr(reset))
	f.pool.Report("a", throttleErr(30*time.Second)) // a concurrent shorter failure
	if got := benchOf(t, f, "a").until; !got.Equal(reset) {
		t.Fatalf("shorter failure shortened the bench to %v, want %v", got, reset)
	}
}

func TestCooldownExpiryLogsWarmOnce(t *testing.T) {
	f := newFixture(t, nil)
	now := f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)

	f.pool.Report("a", windowErr(cooldownEpoch.Add(30*time.Second)))
	*now = cooldownEpoch.Add(31 * time.Second)

	f.pool.Statuses()
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("warm events = %d, want 1\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "outcome=expired") {
		t.Fatalf("warm event missing outcome=expired: %s", logs.String())
	}
	// A second read cannot repeat the event.
	f.pool.Statuses()
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("warm events after second read = %d, want 1", got)
	}
}

func TestClearCooldownLogsClearedOnce(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)

	f.pool.Report("a", windowErr(cooldownEpoch.Add(time.Hour)))
	if !f.pool.ClearCooldown("a") {
		t.Fatal("ClearCooldown reported no bench")
	}
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("warm events = %d, want 1\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "outcome=cleared") {
		t.Fatalf("warm event missing outcome=cleared: %s", logs.String())
	}
	if f.pool.ClearCooldown("a") {
		t.Fatal("second clear reported a bench")
	}

	// Clearing an already-expired bench must report expiry, not a second
	// clear event.
	logs.Reset()
	f.pool.Report("b", windowErr(cooldownEpoch.Add(time.Second)))
	f.pool.clock = func() time.Time { return cooldownEpoch.Add(2 * time.Second) }
	if f.pool.ClearCooldown("b") {
		t.Fatal("expired bench reported as live")
	}
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("warm events = %d, want 1\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "outcome=expired") {
		t.Fatalf("expired clear logged the wrong outcome: %s", logs.String())
	}
}

// pollWindows is a codex usage poll: the 5-hour and Weekly pair with the
// given used shares and period ends.
func pollWindows(fiveUsed, weekUsed float64, fiveReset, weekReset time.Time) []provider.UsageWindow {
	return []provider.UsageWindow{
		{Key: "5-hour", PercentUsed: fiveUsed, WindowSeconds: 5 * 3600, ResetsAt: &fiveReset},
		{Key: "weekly", PercentUsed: weekUsed, WindowSeconds: 7 * 24 * 3600, ResetsAt: &weekReset},
	}
}

func TestObserveQuotaLiftsBenchWhenWindowResetEarly(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)
	week := 7 * 24 * time.Hour

	// A spent weekly window whose 429 advertised a reset 67 hours out.
	f.pool.Report("a", windowErr(cooldownEpoch.Add(67*time.Hour)))

	// Still spent: the bench stands.
	w := pollWindows(0, 100, cooldownEpoch.Add(3*time.Hour), cooldownEpoch.Add(67*time.Hour))
	if f.pool.ObserveQuota("a", w) {
		t.Fatal("lifted a bench while the weekly window is still spent")
	}
	// Only the 5-hour window rolled: the weekly one is still spent.
	w = pollWindows(0, 100, cooldownEpoch.Add(6*time.Hour), cooldownEpoch.Add(67*time.Hour))
	if f.pool.ObserveQuota("a", w) {
		t.Fatal("lifted a weekly bench because the 5-hour window rolled")
	}
	// The weekly window reset early: a new period began a day later.
	w = pollWindows(0, 0, cooldownEpoch.Add(3*time.Hour), cooldownEpoch.Add(week+24*time.Hour))
	if !f.pool.ObserveQuota("a", w) {
		t.Fatal("kept a bench whose weekly window reset early")
	}
	if pick, err := f.pool.Pick("m", "", nil); err != nil || pick.Account.ID != "a" {
		t.Fatalf("pick after lift = %+v err = %v, want a", pick, err)
	}
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("warm events = %d, want 1\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "outcome=window_reset") {
		t.Fatalf("warm event missing outcome=window_reset: %s", logs.String())
	}
	if f.pool.ObserveQuota("a", w) {
		t.Fatal("second poll reported a lift")
	}

	// A spent 5-hour window three hours from its reset.
	f.pool.Report("b", windowErr(cooldownEpoch.Add(3*time.Hour)))
	w = pollWindows(100, 0, cooldownEpoch.Add(3*time.Hour), cooldownEpoch.Add(100*time.Hour))
	if f.pool.ObserveQuota("b", w) {
		t.Fatal("lifted a bench while the 5-hour window is still spent")
	}
	// It reset early: a new 5-hour period began half an hour after the
	// bench, and the weekly window is untouched.
	w = pollWindows(0, 31, cooldownEpoch.Add(330*time.Minute), cooldownEpoch.Add(100*time.Hour))
	if !f.pool.ObserveQuota("b", w) {
		t.Fatal("kept a bench whose 5-hour window reset early")
	}

	// Other benches and windowless polls are left alone.
	f.pool.Report("a", &provider.StatusError{Code: http.StatusUnauthorized, Body: `{"error":{"message":"token expired"}}`})
	w = pollWindows(0, 0, cooldownEpoch.Add(3*time.Hour), cooldownEpoch.Add(week+24*time.Hour))
	if f.pool.ObserveQuota("a", w) {
		t.Fatal("lifted an auth bench")
	}
	f.pool.ClearCooldown("a")
	f.pool.Report("a", windowErr(cooldownEpoch.Add(67*time.Hour)))
	for _, none := range [][]provider.UsageWindow{nil, {}, {{Key: "weekly", PercentUsed: 0}}} {
		if f.pool.ObserveQuota("a", none) {
			t.Fatal("lifted a bench on a poll without window lengths")
		}
	}
}

func TestAccountCoolingIsWarnThenDebug(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)

	f.pool.Report("a", windowErr(cooldownEpoch.Add(time.Hour)))
	f.pool.Report("a", windowErr(cooldownEpoch.Add(2*time.Hour))) // extension

	if got := strings.Count(logs.String(), "level=WARN msg="+accountCoolingEvent); got != 1 {
		t.Fatalf("WARN cooling events = %d, want 1\n%s", got, logs.String())
	}
	if got := strings.Count(logs.String(), "level=DEBUG msg="+accountCoolingEvent); got != 1 {
		t.Fatalf("DEBUG cooling events = %d, want 1\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "cooldown_ms=") {
		t.Fatalf("cooling event missing cooldown_ms: %s", logs.String())
	}
}

func TestAllCandidatesCoolingWarnsOncePerMinute(t *testing.T) {
	f := newFixture(t, nil)
	now := f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)

	for _, id := range []string{"a", "b", "c"} {
		f.pool.Report(id, windowErr(cooldownEpoch.Add(time.Hour)))
	}
	for i := 0; i < 3; i++ {
		if _, err := f.pool.Pick("m", "", nil); err == nil {
			t.Fatal("all-cooling pick succeeded")
		}
	}
	if got := strings.Count(logs.String(), "msg="+allCoolingEvent); got != 1 {
		t.Fatalf("all-cooling events = %d, want 1\n%s", got, logs.String())
	}
	*now = cooldownEpoch.Add(61 * time.Second)
	if _, err := f.pool.Pick("m", "", nil); err == nil {
		t.Fatal("all-cooling pick succeeded")
	}
	if got := strings.Count(logs.String(), "msg="+allCoolingEvent); got != 2 {
		t.Fatalf("all-cooling events after a minute = %d, want 2", got)
	}
}

// coolingLines returns the all_candidates_cooling lines in buf.
func coolingLines(buf *bytes.Buffer) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.Contains(line, "msg="+allCoolingEvent+" ") {
			out = append(out, line)
		}
	}
	return out
}

// A catalog read (/v1/models, the panel, the model sync) is refused like
// any request when every account is cooling, but it is background traffic
// with a last-good answer: its line is the same event at DEBUG marked
// purpose=catalog, and it never spends the inference warning's cadence.
func TestAllCandidatesCoolingCatalogReadIsDebug(t *testing.T) {
	f := newFixture(t, nil)
	now := f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)
	for _, id := range []string{"a", "b", "c"} {
		f.pool.Report(id, windowErr(cooldownEpoch.Add(time.Hour)))
	}
	var cooling *CoolingError

	res, err := Do(f.pool, context.Background(), "", "", nil, exec)
	if !errors.As(err, &cooling) || res.AttemptCount != 0 {
		t.Fatalf("catalog read: res = %+v err = %v, want the cooling refusal", res, err)
	}
	lines := coolingLines(logs)
	if len(lines) != 1 {
		t.Fatalf("all-cooling lines = %d, want only the catalog read's:\n%s", len(lines), logs.String())
	}
	if !strings.Contains(lines[0], "level=DEBUG") || !strings.Contains(lines[0], "purpose=catalog") ||
		!strings.Contains(lines[0], "account_id=a") || !strings.Contains(lines[0], "eligible_accounts=3") {
		t.Fatalf("catalog line = %q, want one DEBUG purpose=catalog:\n%s", lines[0], logs.String())
	}
	if strings.Contains(logs.String(), "level=WARN msg="+allCoolingEvent) {
		t.Fatalf("a catalog read warned:\n%s", logs.String())
	}

	// An inference refusal is the WARN of today, on its own cadence.
	if _, err := Do(f.pool, context.Background(), "gpt-6.3-astra", "", nil, exec); !errors.As(err, &cooling) {
		t.Fatalf("inference: err = %v, want the cooling refusal", err)
	}
	if got := strings.Count(logs.String(), "level=WARN msg="+allCoolingEvent); got != 1 {
		t.Fatalf("inference WARN lines = %d, want 1:\n%s", got, logs.String())
	}
	// Repeats inside the minute log nothing more, on either purpose.
	for i := 0; i < 3; i++ {
		_, _ = Do(f.pool, context.Background(), "", "", nil, exec)
		_, _ = Do(f.pool, context.Background(), "gpt-6.3-astra", "", nil, exec)
	}
	if got := len(coolingLines(logs)); got != 2 {
		t.Fatalf("all-cooling lines after repeats = %d, want 2", got)
	}
	*now = now.Add(61 * time.Second)
	_, _ = Do(f.pool, context.Background(), "", "", nil, exec)
	_, _ = Do(f.pool, context.Background(), "gpt-6.3-astra", "", nil, exec)
	if got := len(coolingLines(logs)); got != 4 {
		t.Fatalf("all-cooling lines after a minute = %d, want 4", got)
	}
}

func TestCoolingErrorReportsEarliestReset(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	soon := cooldownEpoch.Add(90 * time.Second)

	f.pool.Report("a", windowErr(cooldownEpoch.Add(time.Hour)))
	f.pool.Report("b", windowErr(cooldownEpoch.Add(2*time.Hour)))
	f.pool.Report("c", throttleErr(90*time.Second))

	_, err := f.pool.Pick("m", "", nil)
	var cooling *CoolingError
	if !errors.As(err, &cooling) {
		t.Fatalf("err = %v, want *CoolingError", err)
	}
	if !cooling.RetryAt.Equal(soon) {
		t.Fatalf("RetryAt = %v, want earliest %v", cooling.RetryAt, soon)
	}
	if !cooling.Quota {
		t.Fatal("mixed cooling must report Quota")
	}
}

func TestCoolingErrorAuthOnlyIsNotQuota(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = cfg.Accounts[:1]
	})
	f.fakeClock(cooldownEpoch)
	f.pool.Report("a", errors.New("oauth refresh: invalid_grant (400)"))

	_, err := f.pool.Pick("m", "", nil)
	var cooling *CoolingError
	if !errors.As(err, &cooling) {
		t.Fatalf("err = %v, want *CoolingError", err)
	}
	if cooling.Quota {
		t.Fatal("auth-only cooling reported Quota")
	}
}

func TestAffinityNeverPinsACoolingAccount(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)

	// Bind s1 to a, then cool a: the session must move to b.
	if _, err := Do(f.pool, context.Background(), "m", "s1", nil, exec); err != nil {
		t.Fatal(err)
	}
	f.pool.Report("a", windowErr(cooldownEpoch.Add(time.Hour)))

	pick, err := f.pool.Pick("m", "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pick.Account.ID != "b" {
		t.Fatalf("session pinned to cooling account %q", pick.Account.ID)
	}
}

func TestAttemptFailuresCarryFixedCodes(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	marker := "body-marker-must-not-leak"
	f.fake.setErr("a", &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: `{"error":"` + marker + `"}`,
	})
	res, err := Do(f.pool, context.Background(), "m", "", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attempts) != 1 {
		t.Fatalf("attempts = %+v", res.Attempts)
	}
	att := res.Attempts[0]
	if att.Error != provider.ErrorCodeUpstreamRejected || strings.Contains(att.Error, marker) {
		t.Fatalf("attempt error = %q, want the fixed code", att.Error)
	}
	if att.Class != "quota" {
		t.Fatalf("attempt class = %q, want quota", att.Class)
	}
	if res.AttemptCount != 2 {
		t.Fatalf("attempt count = %d, want 2", res.AttemptCount)
	}
}

func TestUpstreamAttemptAndFailoverEvents(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)
	f.fake.setErr("a", statusErr(http.StatusInternalServerError))

	res, err := Do(f.pool, WithRequestID(context.Background(), "req_0123456789abcdef0123456789abcdef"), "m", "", nil, exec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.ID != "b" || res.AttemptCount != 2 {
		t.Fatalf("res = %+v", res)
	}
	out := logs.String()
	if got := strings.Count(out, "msg="+upstreamAttemptEvent); got != 2 {
		t.Fatalf("upstream_attempt events = %d, want 2\n%s", got, out)
	}
	if !strings.Contains(out, "attempt=1") || !strings.Contains(out, "attempt=2") {
		t.Fatalf("attempt numbers missing:\n%s", out)
	}
	if !strings.Contains(out, "class=transient") || !strings.Contains(out, "class=ok") {
		t.Fatalf("attempt classes missing:\n%s", out)
	}
	if !strings.Contains(out, "upstream_status=500") {
		t.Fatalf("failed attempt missing upstream_status:\n%s", out)
	}
	if got := strings.Count(out, "msg="+routingFailoverEvent); got != 1 {
		t.Fatalf("routing_failover events = %d, want 1\n%s", got, out)
	}
	if !strings.Contains(out, "from_account_id=a") || !strings.Contains(out, "to_account_id=b") {
		t.Fatalf("failover event lacks accounts:\n%s", out)
	}
	if !strings.Contains(out, "request_id=req_0123456789abcdef0123456789abcdef") {
		t.Fatalf("request id missing from pool events:\n%s", out)
	}
}

func TestNoFailoverEventOnSameAccountHold(t *testing.T) {
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.HoldThrottle = config.HoldThrottle{Enabled: true, MaxWait: config.Duration(10 * time.Second)}
	})
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)
	f.fake.setErr("a", throttleErr(2*time.Second))

	if _, err := Do(f.pool, context.Background(), "m", "s1", nil, exec); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(logs.String(), "msg="+routingFailoverEvent); got != 0 {
		t.Fatalf("same-account hold logged routing_failover %d times\n%s", got, logs.String())
	}
	if got := strings.Count(logs.String(), "msg="+accountWarmEvent); got != 1 {
		t.Fatalf("hold success warm events = %d, want 1", got)
	}
}

func TestAuthCooldownReportsClassAndClearsWhenAuthFileRewritten(t *testing.T) {
	f := newFixture(t, nil)
	f.fakeClock(cooldownEpoch)
	logs := captureLogs(f)

	f.pool.Report("a", &provider.StatusError{Code: http.StatusUnauthorized, Body: `{"error":"expired"}`})
	f.pool.Report("b", windowErr(cooldownEpoch.Add(time.Hour)))

	statuses := map[string]AccountStatus{}
	for _, st := range f.pool.Statuses() {
		statuses[st.ID] = st
	}
	if statuses["a"].State != StateCooldown || statuses["a"].CooldownClass != "auth" {
		t.Fatalf("a status = %+v, want cooldown class=auth", statuses["a"])
	}
	if statuses["b"].State != StateCooldown || statuses["b"].CooldownClass != "quota" {
		t.Fatalf("b status = %+v, want cooldown class=quota", statuses["b"])
	}

	// Simulate out-of-process `hangar login` rewriting both files atomically:
	// the auth bench on "a" must clear immediately; the quota bench on "b" stays.
	if err := provider.WriteAuthFile(statuses["a"].AuthFile, []byte(`{"access_token":"fresh-a"}`)); err != nil {
		t.Fatal(err)
	}
	if err := provider.WriteAuthFile(statuses["b"].AuthFile, []byte(`{"access_token":"fresh-b"}`)); err != nil {
		t.Fatal(err)
	}

	pick, err := f.pool.Pick("m", "", nil)
	if err != nil || pick.Account.ID != "a" {
		t.Fatalf("pick after auth file rewrite = %+v, err=%v; want a", pick, err)
	}
	after := map[string]AccountStatus{}
	for _, st := range f.pool.Statuses() {
		after[st.ID] = st
	}
	if after["a"].State != StateActive {
		t.Fatalf("a after rewrite = %+v, want active", after["a"])
	}
	if after["b"].State != StateCooldown || after["b"].CooldownClass != "quota" {
		t.Fatalf("b after rewrite = %+v, want quota cooldown preserved", after["b"])
	}
	if !strings.Contains(logs.String(), "msg="+accountWarmEvent) || !strings.Contains(logs.String(), "outcome=cleared") {
		t.Fatalf("expected cleared warm event in logs:\n%s", logs.String())
	}
}

// authFixture is a pool with the documented five-minute cooldown.
func authFixture(t *testing.T, mutate func(*config.Config, string)) (*fixture, *time.Time) {
	t.Helper()
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Routing.Failover.Cooldown = config.Duration(5 * time.Minute)
		if mutate != nil {
			mutate(cfg, dir)
		}
	})
	return f, f.fakeClock(cooldownEpoch)
}

// A credential that keeps failing climbs a ladder, 5m, 20m, 1h, 6h, so a
// dead account is not re-executed and re-benched every five minutes for
// days. Rewriting its auth file clears the bench and starts the ladder
// over.
func TestAuthCooldownEscalates(t *testing.T) {
	f, now := authFixture(t, func(cfg *config.Config, dir string) { cfg.Accounts = cfg.Accounts[:1] })
	ladder := []time.Duration{5 * time.Minute, 20 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour}
	for i, want := range ladder {
		f.pool.Report("a", statusErr(http.StatusUnauthorized))
		b := benchOf(t, f, "a")
		if !b.until.Equal(now.Add(want)) {
			t.Fatalf("auth bench %d lasts until %v, want %v (the rung %v)", i+1, b.until, now.Add(want), want)
		}
		if got := stateOf(f, "a"); got.State != StateCooldown || got.CooldownClass != "auth" ||
			!strings.Contains(got.Reason, "retry after "+roundWait(want)) {
			t.Fatalf("auth bench %d status = %+v, want the rung in the reason", i+1, got)
		}
		// The bench runs out and the account is executed again: same dead
		// credential, next rung.
		*now = b.until.Add(time.Second)
		f.pool.Statuses()
	}
	// Out-of-process `hangar login` rewrites the auth file: the live bench
	// clears at once and the next failure is a first one again.
	authFile := stateOf(f, "a").AuthFile
	if err := provider.WriteAuthFile(authFile, []byte(`{"access_token":"fresh"}`)); err != nil {
		t.Fatal(err)
	}
	if pick, err := f.pool.Pick("m", "", nil); err != nil || pick.Account.ID != "a" {
		t.Fatalf("pick after the auth file rewrite = %+v err = %v, want a", pick, err)
	}
	f.pool.Report("a", statusErr(http.StatusUnauthorized))
	if got := benchOf(t, f, "a").until; !got.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("first failure after the rewrite lasts until %v, want the configured cooldown %v", got, now.Add(5*time.Minute))
	}
}

// The ladder follows consecutive failures only: an account that served a
// request, or met a quota window (upstream accepted its credential),
// starts over.
func TestAuthEscalationFollowsConsecutiveFailures(t *testing.T) {
	f, now := authFixture(t, nil)
	dead := statusErr(http.StatusUnauthorized)
	for _, want := range []time.Duration{5 * time.Minute, 20 * time.Minute} {
		f.fake.setStickyErr("a", dead)
		if _, err := Do(f.pool, context.Background(), "m", "", nil, exec); err != nil {
			t.Fatal(err)
		}
		if got := benchOf(t, f, "a").until; !got.Equal(now.Add(want)) {
			t.Fatalf("bench until %v, want %v", got, now.Add(want))
		}
		*now = now.Add(want + time.Second)
	}
	// The credential recovers and the account serves: the run is over.
	f.fake.clearStickyErr("a")
	f.pool.Statuses()
	if _, err := Do(f.pool, context.Background(), "m", "", nil, exec); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	f.pool.Report("a", dead)
	if got := benchOf(t, f, "a").until; !got.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("first failure after a served request lasts until %v, want the configured cooldown", got)
	}

	// A quota window met along the way says the same thing: upstream took
	// the credential, so the run is over.
	*now = now.Add(6 * time.Minute)
	f.pool.Report("a", dead)
	if _, struck := struckAuth(f, "a"); !struck {
		t.Fatal("an auth failure left no run to reset")
	}
	f.pool.Report("a", windowErr(now.Add(time.Hour)))
	if _, struck := struckAuth(f, "a"); struck {
		t.Fatal("a quota reply left the auth run standing")
	}
	f.pool.ClearCooldown("a")
	f.pool.Report("a", dead)
	if got := benchOf(t, f, "a").until; !got.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("first failure after a quota reply lasts until %v, want the configured cooldown", got)
	}
}

// struckAuth reports whether the account is inside a run of auth failures.
func struckAuth(f *fixture, id string) (authStrike, bool) {
	f.pool.mu.Lock()
	defer f.pool.mu.Unlock()
	s, ok := f.pool.authStrikes[id]
	return s, ok
}

// A longer configured cooldown is kept in place of a shorter rung, and
// the ladder never hands back a shorter bench than the one before it.
func TestAuthEscalationNeverShortensTheConfiguredCooldown(t *testing.T) {
	for _, tc := range []struct {
		configured time.Duration
		want       []time.Duration
	}{
		{5 * time.Minute, []time.Duration{5 * time.Minute, 20 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour}},
		{30 * time.Minute, []time.Duration{30 * time.Minute, 30 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour}},
		{45 * time.Minute, []time.Duration{45 * time.Minute, 45 * time.Minute, time.Hour, 6 * time.Hour, 6 * time.Hour}},
		{2 * time.Hour, []time.Duration{2 * time.Hour, 2 * time.Hour, 2 * time.Hour, 6 * time.Hour, 6 * time.Hour}},
	} {
		var got []time.Duration
		for strikes := 1; strikes <= 5; strikes++ {
			got = append(got, authBenchWait(tc.configured, strikes))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("configured %v: ladder = %v, want %v", tc.configured, got, tc.want)
		}
	}
}

func TestMissingAuthFileRecoversWhenRestoredOnDisk(t *testing.T) {
	var missingPath string
	f := newFixture(t, func(cfg *config.Config, dir string) {
		cfg.Accounts = cfg.Accounts[:1]
		missingPath = cfg.Accounts[0].AuthFile
	})
	if err := os.Remove(missingPath); err != nil {
		t.Fatal(err)
	}

	st := f.pool.Statuses()
	if len(st) != 1 || st[0].State != StateError || !strings.Contains(st[0].Reason, "auth file missing") {
		t.Fatalf("before restore = %+v, want missing auth file error", st)
	}

	if err := provider.WriteAuthFile(missingPath, []byte(`{"access_token":"restored"}`)); err != nil {
		t.Fatal(err)
	}
	st = f.pool.Statuses()
	if len(st) != 1 || st[0].State != StateActive {
		t.Fatalf("after restore = %+v, want active", st)
	}
}
