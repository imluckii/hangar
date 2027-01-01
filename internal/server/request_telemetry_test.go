package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// TestInferenceFace pins the face table: only the three proxy paths count as
// inference, and a websocket upgrade on responses belongs to the same face.
func TestInferenceFace(t *testing.T) {
	cases := []struct {
		method, path string
		upgrade      bool
		face         string
		inference    bool
	}{
		{"POST", "/v1/chat/completions", false, "chat/completions", true},
		{"POST", "/v1/responses", false, "responses", true},
		{"POST", "/v1/messages", false, "messages", true},
		{"GET", "/v1/responses", true, "responses", true},
		{"GET", "/v1/responses", false, "", false},
		{"GET", "/v1/models", false, "", false},
		{"POST", "/v1/models", false, "", false},
		{"GET", "/health", false, "", false},
		{"POST", "/v1/chat/completions/extra", false, "", false},
	}
	for _, tc := range cases {
		face, inference := inferenceFace(tc.method, tc.path, tc.upgrade)
		if face != tc.face || inference != tc.inference {
			t.Errorf("inferenceFace(%s %s upgrade=%v) = %q,%v want %q,%v",
				tc.method, tc.path, tc.upgrade, face, inference, tc.face, tc.inference)
		}
	}
}

// TestNewRequestIDShape pins the correlation id format: "req_" + 32 lower hex
// characters, minted locally.
func TestNewRequestIDShape(t *testing.T) {
	shape := regexp.MustCompile(`^req_[0-9a-f]{32}$`)
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := newRequestID()
		if !shape.MatchString(id) {
			t.Fatalf("request id %q does not match %s", id, shape)
		}
		if seen[id] {
			t.Fatalf("duplicate request id %q", id)
		}
		seen[id] = true
	}
}

// TestTelemetryFinalizeClassification exercises the one place a request's
// outcome is derived: rejection, cancel, drain, attempts and stream evidence.
func TestTelemetryFinalizeClassification(t *testing.T) {
	t.Run("quiet 200 is ok and records nothing", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "chat/completions", true)
		ev, out, record := tel.finalize(0)
		if record {
			t.Fatal("a handler that wrote nothing recorded a phantom event")
		}
		if out.Outcome != string(usage.OutcomeOK) || ev.Status != http.StatusOK {
			t.Fatalf("finalize = %+v %+v", ev, out)
		}
		if ev.AttemptCount == nil || *ev.AttemptCount != 0 {
			t.Fatalf("attempt count = %v, want the zero execution count", ev.AttemptCount)
		}
	})

	t.Run("rejection wins and records zero attempts", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "chat/completions", true)
		tel.markRejected(usage.CodeModelHidden)
		tel.setAttempts(3)
		ev, out, record := tel.finalize(http.StatusNotFound)
		if !record || out.Outcome != string(usage.OutcomeRejected) ||
			ev.ErrorCode != usage.CodeModelHidden || ev.UsageState != string(usage.UsageStateNotApplicable) {
			t.Fatalf("rejection finalize = %+v %+v record=%v", ev, out, record)
		}
		if ev.AttemptCount == nil || *ev.AttemptCount != 0 || ev.Attempts != 0 {
			t.Fatalf("rejection attempts = %v/%d, want 0", ev.AttemptCount, ev.Attempts)
		}
	})

	t.Run("client cancel is 499", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "responses", true)
		tel.markCancelled()
		ev, out, _ := tel.finalize(0)
		if out.Outcome != string(usage.OutcomeCancelled) || ev.Status != statusClientClosed ||
			ev.ErrorCode != usage.CodeClientCancelled {
			t.Fatalf("cancel finalize = %+v %+v", ev, out)
		}
	})

	t.Run("hang-up after the delivered terminal frame is ok", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "responses", true)
		tel.prepare("m", true, "")
		tel.observeWrite([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"status\":\"completed\",\"usage\":{\"input_tokens\":12,\"output_tokens\":3}}}\n\n"), time.Now())
		tel.markCancelled()
		tel.record(usage.Event{Provider: "codex", AccountID: "a", Status: statusClientClosed, ErrorKind: "cancel",
			InputTok: 12, OutputTok: 3}, true)
		tel.setAttempts(1)
		ev, out, record := tel.finalize(http.StatusOK)
		if !record || out.Outcome != string(usage.OutcomeOK) || ev.Status != http.StatusOK ||
			ev.ErrorCode != "" || ev.ErrorKind != "" || ev.InputTok != 12 || ev.OutputTok != 3 {
			t.Fatalf("delivered-then-hang-up finalize = %+v %+v record=%v", ev, out, record)
		}
	})

	t.Run("hang-up before the terminal frame stays cancelled", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "responses", true)
		tel.prepare("m", true, "")
		tel.observeWrite([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"), time.Now())
		tel.markCancelled()
		tel.record(usage.Event{Provider: "codex", AccountID: "a", Status: statusClientClosed, ErrorKind: "cancel"}, true)
		tel.setAttempts(1)
		ev, out, _ := tel.finalize(http.StatusOK)
		if out.Outcome != string(usage.OutcomeCancelled) || ev.Status != statusClientClosed ||
			ev.ErrorCode != usage.CodeClientCancelled {
			t.Fatalf("mid-stream hang-up finalize = %+v %+v", ev, out)
		}
	})

	t.Run("drain is interrupted, not cancelled", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "responses", true)
		tel.markShutdown()
		ev, out, _ := tel.finalize(0)
		if out.Outcome != string(usage.OutcomeInterrupted) ||
			ev.ErrorCode != usage.CodeServerShutdown || ev.ErrorKind != "shutdown" {
			t.Fatalf("shutdown finalize = %+v %+v", ev, out)
		}
	})

	t.Run("observed stream without terminal is incomplete", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "chat/completions", true)
		tel.prepare("m", true, "")
		tel.observeWrite([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"), time.Now())
		ev, out, _ := tel.finalize(http.StatusOK)
		if out.Outcome != string(usage.OutcomeError) || ev.ErrorCode != usage.CodeMissingTerminal {
			t.Fatalf("missing terminal finalize = %+v %+v", ev, out)
		}
		if ev.FirstTokenMS == nil {
			t.Fatal("first token timing was not measured")
		}
	})

	t.Run("recorded handler event is emitted once", func(t *testing.T) {
		tel := newRequestTelemetry("req_x", "chat/completions", true)
		tel.record(usage.Event{Provider: "codex", AccountID: "a", InputTok: 3}, true)
		tel.setAttempts(1)
		ev, out, record := tel.finalize(http.StatusOK)
		if !record || out.Outcome != string(usage.OutcomeOK) {
			t.Fatalf("recorded finalize = %+v %+v record=%v", ev, out, record)
		}
		if ev.RequestID != "req_x" || ev.EventID != "req_x" || ev.Face != "chat/completions" {
			t.Fatalf("identity = %q/%q/%q", ev.RequestID, ev.EventID, ev.Face)
		}
	})
}

// TestCopyUpstreamHeadersKeepsOurRequestID pins the spoof guard: a vendor's
// X-Request-Id is preserved as X-Upstream-Request-Id and never replaces the
// server-minted id on the response.
func TestCopyUpstreamHeadersKeepsOurRequestID(t *testing.T) {
	src := http.Header{}
	src.Set("X-Request-Id", "vendor-request-7")
	src.Set("X-Upstream-Feature", "kept")
	dst := http.Header{}
	copyUpstreamHeaders(dst, src, "req_ours")
	if got := dst.Get("X-Request-Id"); got != "req_ours" {
		t.Fatalf("client request id = %q, want the server-minted value", got)
	}
	if got := dst.Get("X-Upstream-Request-Id"); got != "vendor-request-7" {
		t.Fatalf("vendor request id = %q, want it preserved separately", got)
	}
	if got := dst.Get("X-Upstream-Feature"); got != "kept" {
		t.Fatalf("unrelated upstream header lost: %q", got)
	}
}

// TestRejectionLevelThrottle: the first refusal in a second is WARN, repeats
// are DEBUG until the next interval reports a suppression count.
func TestRejectionLevelThrottle(t *testing.T) {
	s := &Server{}
	level, suppressed := s.rejectionLevel(usage.CodeInvalidKey)
	if level != slog.LevelWarn || suppressed != 0 {
		t.Fatalf("first level = %v suppressed=%d, want WARN/0", level, suppressed)
	}
	level, _ = s.rejectionLevel(usage.CodeInvalidKey)
	if level != slog.LevelDebug {
		t.Fatalf("repeat level = %v, want DEBUG", level)
	}
	// Other rejection codes are always quiet.
	if level, _ := s.rejectionLevel(usage.CodeModelHidden); level != slog.LevelDebug {
		t.Fatalf("hidden model level = %v, want DEBUG", level)
	}
}

// TestRequestIDHeaderContract: the reply always carries the server-minted id,
// a caller-supplied id is ignored, and no X-Request-Id reaches the provider.
func TestRequestIDHeaderContract(t *testing.T) {
	var seen http.Header
	s, sink := relayHarness(t, "codex", func(_ provider.Account, r *provider.Request) (*provider.Response, error) {
		seen = r.Header.Clone()
		return &provider.Response{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`)),
			Header:      http.Header{"X-Request-Id": []string{"vendor-id"}},
		}, nil
	})

	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("X-Request-Id", "caller-forged")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)

	id := w.Header().Get("X-Request-Id")
	if !strings.HasPrefix(id, "req_") || id == "caller-forged" {
		t.Fatalf("response X-Request-Id = %q, want a server-minted id", id)
	}
	if seen.Get("X-Request-Id") != "" {
		t.Fatalf("caller request id leaked to the provider: %q", seen.Get("X-Request-Id"))
	}
	if vendor := w.Header().Get("X-Upstream-Request-Id"); vendor != "vendor-id" {
		t.Fatalf("vendor request id = %q, want vendor-id", vendor)
	}
	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want exactly one", len(events))
	}
	if events[0].RequestID != id || events[0].EventID != id {
		t.Fatalf("event id = %q/%q, want the header id %q", events[0].RequestID, events[0].EventID, id)
	}
	if events[0].AttemptCount == nil || *events[0].AttemptCount != 1 {
		t.Fatalf("attempt count = %v, want 1", events[0].AttemptCount)
	}
}

// TestRejectedRequestRecordsOneEvent: a pre-pool rejection still produces
// exactly one completion event, with its fixed code and zero executions.
func TestRejectedRequestRecordsOneEvent(t *testing.T) {
	s, sink := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		t.Fatal("hidden model reached the provider")
		return nil, nil
	})
	if _, err := s.cfg.Edit(func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"m"}}
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want one rejection event", len(events))
	}
	ev := events[0]
	if ev.Outcome != string(usage.OutcomeRejected) || ev.ErrorCode != usage.CodeModelHidden {
		t.Fatalf("rejection event = %+v", ev)
	}
	if ev.AttemptCount == nil || *ev.AttemptCount != 0 {
		t.Fatalf("rejection attempts = %v, want 0", ev.AttemptCount)
	}
	if ev.RequestID == "" || ev.RequestID != ev.EventID {
		t.Fatalf("rejection identity = %q/%q", ev.RequestID, ev.EventID)
	}
}

// TestAttemptCountTwoOnFailover: two pool executions are recorded as
// attempt_count=2 on the successful reply.
func TestAttemptCountTwoOnFailover(t *testing.T) {
	attempts := 0
	s, sink := relayHarness(t, "codex", func(_ provider.Account, _ *provider.Request) (*provider.Response, error) {
		attempts++
		if attempts == 1 {
			return nil, &provider.StatusError{Code: 500, Body: "transient"}
		}
		return &provider.Response{
			StatusCode:  200,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`)),
		}, nil
	})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != 200 || attempts != 2 {
		t.Fatalf("status=%d attempts=%d", w.Code, attempts)
	}
	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want one", len(events))
	}
	if events[0].AttemptCount == nil || *events[0].AttemptCount != 2 {
		t.Fatalf("attempt count = %v, want 2", events[0].AttemptCount)
	}
}

// TestCoolingResponseShape: a typed pool cooling refusal maps to 429 for a
// quota bench, with a positive whole-second Retry-After, and to 503 for an
// auth bench, with no Retry-After: a client that honours it would sleep the
// bench in silence instead of surfacing the refusal.
func TestCoolingResponseShape(t *testing.T) {
	until := time.Now().Add(1500 * time.Millisecond)
	status, retry, ok := coolingResponse(&pool.CoolingError{RetryAt: until, Quota: true})
	if !ok || status != http.StatusTooManyRequests || retry < 1 || retry > 2 {
		t.Fatalf("quota cooling = %d/%d/%v, want 429 with 1..2s", status, retry, ok)
	}
	status, retry, ok = coolingResponse(&pool.CoolingError{RetryAt: until})
	if !ok || status != http.StatusServiceUnavailable || retry != 0 {
		t.Fatalf("auth cooling = %d/%d/%v, want 503 with no Retry-After", status, retry, ok)
	}
	if _, _, ok := coolingResponse(errors.New("plain")); ok {
		t.Fatal("plain error mapped to a cooling refusal")
	}
}

// TestShutdownCauseDistinguishesDrain: context.Cause carries the drain cause
// so handlers can record interrupted instead of cancelled.
func TestShutdownCauseDistinguishesDrain(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errServerShutdown)
	if cause := shutdownCause(ctx); !errors.Is(cause, errServerShutdown) {
		t.Fatalf("shutdown cause = %v", cause)
	}
	clientCtx, clientCancel := context.WithCancelCause(context.Background())
	clientCancel(errors.New("client went away"))
	if cause := shutdownCause(clientCtx); errors.Is(cause, errServerShutdown) {
		t.Fatal("client cancel reported as a server drain")
	}
}

// TestCoolingResponseEndToEnd: once every account is quota-benched, the next
// request is a 429 with Retry-After and no upstream execution.
func TestCoolingResponseEndToEnd(t *testing.T) {
	s, _ := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return nil, &provider.StatusError{Code: http.StatusTooManyRequests, Body: `{"error":{"type":"usage_limit_reached"}}`}
	})
	first := httptest.NewRecorder()
	s.ServeHTTP(first, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if first.Code != http.StatusTooManyRequests {
		t.Fatalf("first status = %d, want the upstream 429", first.Code)
	}
	second := httptest.NewRecorder()
	s.ServeHTTP(second, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("cooling status = %d, want 429", second.Code)
	}
	if retry := second.Header().Get("Retry-After"); retry == "" {
		t.Fatal("cooling 429 lost Retry-After")
	}
}

// TestAuthCoolingResponseEndToEnd: an auth refusal benches the account and a
// later request that finds only benched accounts is a 503 without Retry-After
// (so a client surfaces it rather than sleeping the bench), not a retry storm.
func TestAuthCoolingResponseEndToEnd(t *testing.T) {
	s, _ := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return nil, &provider.StatusError{Code: http.StatusUnauthorized, Body: `{"error":{"type":"invalid_token"}}`}
	})
	first := httptest.NewRecorder()
	s.ServeHTTP(first, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	second := httptest.NewRecorder()
	s.ServeHTTP(second, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)))
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("auth cooling status = %d, want 503", second.Code)
	}
	if retry := second.Header().Get("Retry-After"); retry != "" {
		t.Fatalf("auth cooling 503 advertised Retry-After %q; a client that honours it sleeps the bench in silence", retry)
	}
}

// TestModelVisibilitySelectorGrammar: hidden entries parse through the
// config selector, so "*/id" is global, "provider/id" is one row and a bare
// id hides every provider serving it.
func TestModelVisibilitySelectorGrammar(t *testing.T) {
	cfg := config.Default()
	cfg.CustomProviders = map[string]config.CustomProvider{"acme": {BaseURL: "https://acme.example"}}
	cfg.Models = &config.Models{Hidden: []string{"*/shared", "acme/owned", "codex/gpt-5.5", "bare"}}
	v := modelVisibilityFromConfig(cfg)

	cases := []struct {
		provider, id string
		want         bool
	}{
		{"codex", "shared", true},
		{"acme", "shared", true},
		{"acme", "owned", true},
		{"codex", "owned", false},
		{"codex", "gpt-5.5", true},
		{"acme", "gpt-5.5", false},
		{"acme", "bare", true},
		{"codex", "other", false},
	}
	for _, tc := range cases {
		if got := v.rowHidden(tc.provider, tc.id); got != tc.want {
			t.Errorf("rowHidden(%s,%s) = %v, want %v", tc.provider, tc.id, got, tc.want)
		}
	}
}
