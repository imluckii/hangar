package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

type relayProvider struct {
	name string
	exec func(provider.Account, *provider.Request) (*provider.Response, error)
}

func (p relayProvider) Name() string { return p.name }
func (p relayProvider) Login(context.Context, provider.LoginUI, provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, nil
}
func (p relayProvider) Refresh(context.Context, provider.Account) error { return nil }
func (p relayProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return nil, nil
}
func (p relayProvider) Execute(_ context.Context, a provider.Account, r *provider.Request) (*provider.Response, error) {
	return p.exec(a, r)
}

func relayHarness(t *testing.T, name string, exec func(provider.Account, *provider.Request) (*provider.Response, error)) (*Server, *usage.MemorySink) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	for _, id := range []string{"a", "b"} {
		file := filepath.Join(dir, id+".json")
		if err := os.WriteFile(file, []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg.Accounts = append(cfg.Accounts, config.Account{ID: id, Provider: name, AuthFile: file})
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := config.NewManager(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	provs := map[string]provider.Provider{name: relayProvider{name, exec}}
	sink := usage.NewMemorySink(10)
	return New(Options{Config: m, Pool: pool.New(m, provs, nil), Providers: provs, Usage: sink, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}), sink
}

func TestMessagesFailoverAndUsage(t *testing.T) {
	var attempts []string
	body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":4}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\n\n"
	s, sink := relayHarness(t, "claude", func(a provider.Account, _ *provider.Request) (*provider.Response, error) {
		attempts = append(attempts, a.ID)
		if a.ID == "a" {
			return nil, &provider.StatusError{Code: 500, Body: "try backup"}
		}
		return &provider.Response{StatusCode: 200, ContentType: "text/event-stream", Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Anthropic-Ratelimit-Requests-Remaining": []string{"10"}}}, nil
	})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if strings.Join(attempts, ",") != "a,b" || w.Code != 200 || w.Body.String() != body {
		t.Fatalf("attempts %v, response %d %s", attempts, w.Code, w.Body.String())
	}
	if w.Header().Get("Anthropic-Ratelimit-Requests-Remaining") != "10" {
		t.Fatal("success lost limit headers")
	}
	ev := sink.Snapshot()[0]
	if ev.InputTok != 14 || ev.OutputTok != 5 || ev.CachedTok != 4 || ev.AccountID != "b" {
		t.Fatalf("usage = %+v", ev)
	}
}

func TestEveryFaceRelaysErrorBodyAndHeaders(t *testing.T) {
	for _, path := range []string{"/v1/messages", "/v1/chat/completions", "/v1/responses"} {
		for _, body := range []string{"", `{"error":{"message":"` + strings.Repeat("quota ", 100) + `"}}`} {
			t.Run(path+body[:min(len(body), 12)], func(t *testing.T) {
				s, _ := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
					return nil, &provider.StatusError{Code: 429, Body: body, Headers: http.Header{"Retry-After": []string{"60"}, "X-Ratelimit-Reset": []string{"120"}, "Anthropic-Ratelimit-Unified-Reset": []string{"180"}}}
				})
				w := httptest.NewRecorder()
				s.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"model":"m","input":"hi"}`)))
				if w.Code != 429 || w.Header().Get("Retry-After") != "60" || w.Header().Get("X-Ratelimit-Reset") != "120" || w.Header().Get("Anthropic-Ratelimit-Unified-Reset") != "180" {
					t.Fatalf("head = %d %v", w.Code, w.Header())
				}
				if body != "" && w.Body.String() != body {
					t.Fatal("upstream body was rewritten")
				}
			})
		}
	}
}

type brokenBody struct {
	data string
	err  error
}

func (b *brokenBody) Read(p []byte) (int, error) {
	if b.data != "" {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	return 0, b.err
}
func (*brokenBody) Close() error { return nil }

func TestFirstBytePreservesQuotaClass(t *testing.T) {
	want := &provider.StatusError{Code: 429, Body: `{"error":{"type":"rate_limit_error"}}`}
	_, err := ensureNonEmpty(&provider.Response{Body: &brokenBody{err: want}})
	if !errors.Is(err, want) || provider.Classify(err) != provider.ClassQuota {
		t.Fatalf("first-byte error changed class: %v", err)
	}
}

func TestBrokenStreamsSignalFailureAndRecordIt(t *testing.T) {
	for _, path := range []string{"/v1/messages", "/v1/chat/completions", "/v1/responses"} {
		t.Run(path, func(t *testing.T) {
			body := "data: {\"delta\":\"partial\"}\n\n"
			s, sink := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
				return &provider.Response{StatusCode: 200, ContentType: "text/event-stream", Body: &brokenBody{data: body, err: io.ErrUnexpectedEOF}}, nil
			})
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"model":"m","stream":true,"input":"hi"}`)))
			if !strings.HasPrefix(w.Body.String(), body) || !strings.Contains(w.Body.String(), "event: error\n") {
				t.Fatalf("truncation went silent: %q", w.Body.String())
			}
			ev := sink.Snapshot()[0]
			if ev.Status != 502 || ev.ErrorKind != "stream" {
				t.Fatalf("stream failure recorded as success: %+v", ev)
			}
		})
	}
}

func TestTruncatedJSONDoesNotReturnEmptySuccess(t *testing.T) {
	s, _ := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return &provider.Response{StatusCode: 200, ContentType: "application/json", Body: &brokenBody{data: `{"partial":`, err: io.ErrUnexpectedEOF}}, nil
	})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"m","input":"hi"}`)))
	if w.Code != 502 || w.Body.Len() == 0 {
		t.Fatalf("truncated JSON = %d %q", w.Code, w.Body.String())
	}
}

type brokenQuotaStore struct{ usage.QuotaStore }

func (brokenQuotaStore) QuotaSeries(context.Context, time.Time) ([]usage.QuotaSnapshot, time.Time, bool, error) {
	return nil, time.Time{}, false, errors.New("database unavailable")
}
func TestQuotaHistoryDatabaseFailureIsVisible(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	s.quota = brokenQuotaStore{}
	w := httptest.NewRecorder()
	s.handleAdminQuotaHistory(w, httptest.NewRequest("GET", "/api/admin/quota-history", nil))
	if w.Code != 500 || !strings.Contains(w.Body.String(), "retry") {
		t.Fatalf("DB failure hidden: %d %s", w.Code, w.Body)
	}
}

// TestClientCancelRecords499 pins the cancel contract: a caller who walked
// away is recorded as 499 / error_kind=cancel, never as an upstream 502 or
// a stream error (the upstream did not fail).
func TestClientCancelRecords499(t *testing.T) {
	s, sink := relayHarness(t, "codex", func(provider.Account, *provider.Request) (*provider.Response, error) {
		return nil, context.Canceled
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","input":"hi"}`)).WithContext(ctx))
	ev := sink.Snapshot()[0]
	if ev.Status != 499 || ev.ErrorKind != "cancel" {
		t.Fatalf("client cancel recorded as %d/%q, want 499/cancel (%+v)", ev.Status, ev.ErrorKind, ev)
	}
}
