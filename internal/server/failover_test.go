package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

const chatBody = `{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hello"}]}`

// twoAccounts is the standard fleet: a (fill-first primary) + b (backup).
func twoAccounts(t *testing.T, mutate func(*config.Config)) *harness {
	t.Helper()
	return newHarnessN(t, []string{"a", "b"}, mutate, false)
}

// TestFillFirstOrderEndToEnd proves the primary serves everything while
// healthy: the backup never sees a request.
func TestFillFirstOrderEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)
	for i := 0; i < 4; i++ {
		if code, body := h.postChat(t, "", "", chatBody); code != 200 || !strings.Contains(body, "Hello") {
			t.Fatalf("request %d: code=%d body=%s", i, code, body)
		}
	}
	if got := h.fake.attemptsFor("tok-a"); got != 4 {
		t.Errorf("primary attempts = %d, want 4", got)
	}
	if got := h.fake.attemptsFor("tok-b"); got != 0 {
		t.Errorf("backup attempts = %d, want 0 while primary healthy", got)
	}
}

// TestAffinityStickyEndToEnd proves a session pins to one account even
// under round-robin: prompt_cache_key anchors the conversation.
func TestAffinityStickyEndToEnd(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b", "c"}, func(c *config.Config) {
		c.Routing.Strategy = config.StrategyRoundRobin
	}, false)

	body := `{"model":"gpt-5.5","stream":true,"prompt_cache_key":"conv-42","messages":[{"role":"user","content":"hi"}]}`
	used := map[string]bool{}
	for i := 0; i < 6; i++ {
		if code, _ := h.postChat(t, "", "", body); code != 200 {
			t.Fatalf("request %d failed", i)
		}
	}
	for _, tok := range []string{"tok-a", "tok-b", "tok-c"} {
		if n := h.fake.attemptsFor(tok); n > 0 {
			used[tok] = true
		}
	}
	if len(used) != 1 {
		t.Errorf("session leaked across accounts: %v", used)
	}
	if h.pool.Health().ActiveAffinities != 1 {
		t.Errorf("active affinities = %d, want 1", h.pool.Health().ActiveAffinities)
	}
}

// TestTransientFailoverKeepsBindingEndToEnd: account a 500s; the request
// still succeeds via b; the session binding survives (a is retried first
// once it recovers, and no cooldown was applied).
func TestTransientFailoverKeepsBindingEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)

	// 1. Healthy warm-up: session s1 binds to a.
	if code, _ := h.postChat(t, "", "s1", chatBody); code != 200 {
		t.Fatal("warm-up request failed")
	}
	if h.fake.attemptsFor("tok-a") != 1 || h.fake.attemptsFor("tok-b") != 0 {
		t.Fatal("warm-up should be served by a")
	}

	// 2. a goes transiently bad: s1 must still succeed via b.
	h.fake.setBehavior("tok-a", behave500)
	code, body := h.postChat(t, "", "s1", chatBody)
	if code != 200 || !strings.Contains(body, "Hello") {
		t.Fatalf("transient failover failed: code=%d body=%s", code, body)
	}
	if h.fake.attemptsFor("tok-a") != 2 || h.fake.attemptsFor("tok-b") != 1 {
		t.Fatalf("attempt counts a=%d b=%d", h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b"))
	}

	// 3. No cooldown for transient errors: a is still active.
	for _, st := range h.pool.Statuses() {
		if st.ID == "a" && st.State == pool.StateCooldown {
			t.Fatal("transient 500 put a in cooldown")
		}
	}

	// 4. a recovers; the binding survived, so s1 lands back on a.
	h.fake.setBehavior("tok-a", behaveOK)
	if code, _ := h.postChat(t, "", "s1", chatBody); code != 200 {
		t.Fatal("post-recovery request failed")
	}
	if h.fake.attemptsFor("tok-a") != 3 || h.fake.attemptsFor("tok-b") != 1 {
		t.Fatalf("binding did not survive: a=%d b=%d", h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b"))
	}
}

// TestQuotaRebindAndCooldownEndToEnd: a 429s; the request succeeds via b;
// a lands in cooldown with a reason and the session rebinds to b.
func TestQuotaRebindAndCooldownEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)

	// Session s2 binds to a first.
	if code, _ := h.postChat(t, "", "s2", chatBody); code != 200 {
		t.Fatal("warm-up failed")
	}

	// a hits quota: 429 -> bench + rebind, request still succeeds via b.
	h.fake.setBehavior("tok-a", behave429)
	if code, body := h.postChat(t, "", "s2", chatBody); code != 200 || !strings.Contains(body, "Hello") {
		t.Fatalf("quota failover failed: code=%d body=%s", code, body)
	}

	// a is cooling with a quota reason.
	states := map[string]pool.AccountStatus{}
	for _, st := range h.pool.Statuses() {
		states[st.ID] = st
	}
	if states["a"].State != pool.StateCooldown {
		t.Fatalf("a state = %s, want cooldown", states["a"].State)
	}
	if !strings.Contains(states["a"].Reason, "429") {
		t.Errorf("cooldown reason = %q", states["a"].Reason)
	}
	if !states["a"].CooldownUntil.After(time.Now()) {
		t.Error("cooldown_until not set")
	}

	// s2 rebound: the next request goes straight to b, no wasted attempt.
	beforeA, beforeB := h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b")
	if code, _ := h.postChat(t, "", "s2", chatBody); code != 200 {
		t.Fatal("rebound request failed")
	}
	if h.fake.attemptsFor("tok-a") != beforeA {
		t.Error("cooling account was retried for a bound session")
	}
	if h.fake.attemptsFor("tok-b") != beforeB+1 {
		t.Error("rebound session did not land on b")
	}
}

// TestEmptyStreamFailoverEndToEnd: a returns 200 with zero stream bytes;
// the request fails over to b (empty stream = transient).
func TestEmptyStreamFailoverEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)
	h.fake.setBehavior("tok-a", behaveEmpty)
	code, body := h.postChat(t, "", "", chatBody)
	if code != 200 || !strings.Contains(body, "Hello") {
		t.Fatalf("empty-stream failover failed: code=%d body=%s", code, body)
	}
	if h.fake.attemptsFor("tok-a") != 1 || h.fake.attemptsFor("tok-b") != 1 {
		t.Fatalf("attempts a=%d b=%d", h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b"))
	}
}

// TestAllAccountsFailOverExhausted: every account fails transiently; the
// client sees the upstream error, not a hang.
func TestAllAccountsFailOverExhausted(t *testing.T) {
	h := twoAccounts(t, nil)
	h.fake.setBehavior("tok-a", behave500)
	h.fake.setBehavior("tok-b", behave500)
	code, body := h.postChat(t, "", "", chatBody)
	if code != 500 {
		t.Fatalf("code = %d, want upstream 500", code)
	}
	if !strings.Contains(body, "upstream exploded") {
		t.Errorf("body = %s", body)
	}
}

// TestCoolingRefusalEndToEnd: once every account is quota-cooling, the next
// request is refused locally with 429 and a positive Retry-After, without
// touching an account again.
func TestCoolingRefusalEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)
	h.fake.setBehavior("tok-a", behave429)
	h.fake.setBehavior("tok-b", behave429)
	if code, _ := h.postChat(t, "", "", chatBody); code != 429 {
		t.Fatalf("first code = %d, want the upstream 429", code)
	}
	beforeA, beforeB := h.fake.attemptsFor("tok-a"), h.fake.attemptsFor("tok-b")
	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("cooling code = %d, want 429", resp.StatusCode)
	}
	retry := resp.Header.Get("Retry-After")
	if retry == "" || retry == "0" {
		t.Fatalf("Retry-After = %q, want a positive delay", retry)
	}
	if h.fake.attemptsFor("tok-a") != beforeA || h.fake.attemptsFor("tok-b") != beforeB {
		t.Fatal("a cooling refusal reached an account")
	}
	// The refusal speaks the usage-limit dialect a driver already parses, so
	// it resumes at the pool's earliest reset instead of retrying a plain 429
	// and then falling back to the window of the account that failed.
	body, _ := io.ReadAll(resp.Body)
	var doc struct {
		Error struct {
			Type           string `json:"type"`
			ResetsAt       int64  `json:"resets_at"`
			ResetAfterSecs int    `json:"reset_after_seconds"`
			PlanType       string `json:"plan_type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("cooling body = %s: %v", body, err)
	}
	if doc.Error.Type != "usage_limit_reached" || doc.Error.ResetsAt == 0 {
		t.Fatalf("cooling body = %s, want a usage limit with a reset", body)
	}
	if want := strconv.Itoa(doc.Error.ResetAfterSecs); retry != want {
		t.Fatalf("Retry-After = %q, want the body's reset_after_seconds %q", retry, want)
	}
	if wait := time.Until(time.Unix(doc.Error.ResetsAt, 0)); wait < 0 || wait > time.Duration(doc.Error.ResetAfterSecs+1)*time.Second {
		t.Fatalf("resets_at is %v away but the body says %ds", wait, doc.Error.ResetAfterSecs)
	}
	if got := resp.Header.Get("X-Codex-Primary-Reset-At"); got != strconv.FormatInt(doc.Error.ResetsAt, 10) {
		t.Fatalf("X-Codex-Primary-Reset-At = %q, want %d", got, doc.Error.ResetsAt)
	}
	if resp.Header.Get("X-Codex-Primary-Used-Percent") != "100" || resp.Header.Get("X-Codex-Primary-Reset-After-Seconds") != retry {
		t.Fatalf("window headers = %v", resp.Header)
	}
	// The pool's own hint parser reads the same instant back, so what a
	// client is told and what the pool will do cannot drift apart.
	parsed := provider.ParseQuotaHint(&provider.StatusError{Code: resp.StatusCode, Headers: resp.Header, Body: string(body)}, time.Now()).RetryAt
	if !parsed.Equal(time.Unix(doc.Error.ResetsAt, 0)) {
		t.Fatalf("parsed reset = %v, want %v", parsed, time.Unix(doc.Error.ResetsAt, 0))
	}
}

// TestQuotaFailureReportsEarliestResetEndToEnd: a is already out of limit
// and opens in ten minutes; the thread runs on b, which then hits a limit
// seventy minutes out. The client is told ten minutes, the first moment the
// pool can serve again, in the body and in Retry-After.
func TestQuotaFailureReportsEarliestResetEndToEnd(t *testing.T) {
	h := twoAccounts(t, nil)
	h.pool.Report("a", &provider.StatusError{
		Code: http.StatusTooManyRequests,
		Body: fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, time.Now().Add(10*time.Minute).Unix()),
	})
	h.fake.setBehavior("tok-b", behave429)

	resp, err := http.Post(h.srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("code = %d, want the upstream 429", resp.StatusCode)
	}
	if got := h.fake.attemptsFor("tok-a"); got != 0 {
		t.Fatalf("the limited account was tried %d times", got)
	}
	if !strings.Contains(string(body), `"type":"usage_limit_reached"`) || !strings.Contains(string(body), `"reset_after_seconds":`) {
		t.Fatalf("body = %s, want the upstream 429 with a reset", body)
	}
	// Ten minutes, less however long the test took to get here.
	var doc struct {
		Error struct {
			RateLimits struct {
				Primary struct {
					ResetAfter int `json:"reset_after_seconds"`
				} `json:"primary_window"`
			} `json:"rate_limits"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if n := doc.Error.RateLimits.Primary.ResetAfter; n < 570 || n > 600 {
		t.Fatalf("reset_after_seconds = %d, want the earliest reset (about 600s), not b's own 4210s", n)
	}
	if retry := resp.Header.Get("Retry-After"); retry != strconv.Itoa(doc.Error.RateLimits.Primary.ResetAfter) {
		t.Fatalf("Retry-After = %q, want %d like the body", retry, doc.Error.RateLimits.Primary.ResetAfter)
	}
}

// TestUsageRowsLandEndToEnd: the full pipeline records one row per request
// in sqlite with tokens sniffed from the stream, ttft, key name and status.
func TestUsageRowsLandEndToEnd(t *testing.T) {
	h := newHarnessN(t, []string{"a", "b"}, func(c *config.Config) {
		c.APIKeys = []config.APIKey{{
			Name:    "fleet",
			KeyHash: auth.HashKey("fleet-key"),
		}}
	}, true)

	// Streamed request through the pool with a session key.
	body := `{"model":"gpt-5.5","stream":true,"prompt_cache_key":"s3","messages":[{"role":"user","content":"hi"}]}`
	if code, _ := h.postChat(t, "fleet-key", "", body); code != 200 {
		t.Fatal("stream request failed")
	}
	// Non-stream request without a key name attribution (lab mode key set,
	// header present for auth; same key).
	if code, _ := h.postChat(t, "fleet-key", "", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatal("non-stream request failed")
	}
	h.store.FlushNow()

	rows, err := h.store.Recent(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("usage rows = %d, want 2: %+v", len(rows), rows)
	}
	streamed, plain := rows[0], rows[1]
	if streamed.AccountID != "a" || streamed.Provider != "codex" || streamed.Model != "gpt-5.5" {
		t.Errorf("streamed row = %+v", streamed)
	}
	if streamed.KeyName != "fleet" {
		t.Errorf("key name = %q, want fleet", streamed.KeyName)
	}
	if !streamed.Stream || streamed.Status != 200 {
		t.Errorf("streamed row flags: %+v", streamed)
	}
	// Tokens come from the terminal response.completed event:
	// input 12, output 6, cached 4 (fixture).
	if streamed.InputTok != 12 || streamed.OutputTok != 6 || streamed.CachedTok != 4 || streamed.TotalTok != 18 {
		t.Errorf("streamed tokens = in:%d out:%d cached:%d total:%d", streamed.InputTok, streamed.OutputTok, streamed.CachedTok, streamed.TotalTok)
	}
	if streamed.TTFTMS < 0 {
		t.Errorf("ttft = %d", streamed.TTFTMS)
	}
	if plain.Stream {
		t.Errorf("non-stream row flagged as stream: %+v", plain)
	}
	// Aggregation reads the same rows back.
	agg, err := h.store.Aggregate(context.Background(), usage.AggregateQuery{
		Since:   time.Now().Add(-time.Hour),
		Bucket:  usage.BucketHour,
		GroupBy: usage.GroupNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(agg) != 1 || agg[0].Requests != 2 {
		t.Errorf("aggregate = %+v", agg)
	}
}
