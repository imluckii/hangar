package server

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/usage"
)

// TestShutdownMarksInterrupted: a request whose context carries the drain
// cause records "interrupted / server_shutdown", never a client cancel,
// even though the provider returned context.Canceled.
func TestShutdownMarksInterrupted(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	s, sink := relayHarness(t, "codex", func(_ provider.Account, _ *provider.Request) (*provider.Response, error) {
		once.Do(func() { close(entered) })
		<-release
		return nil, context.Canceled
	})
	ctx, cancel := context.WithCancelCause(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(httptest.NewRecorder(), req)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider was never invoked")
	}
	cancel(errServerShutdown)
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not return after the drain")
	}

	events := sink.Snapshot()
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want one", len(events))
	}
	ev := events[0]
	if ev.Outcome != string(usage.OutcomeInterrupted) || ev.ErrorCode != usage.CodeServerShutdown {
		t.Fatalf("drain event outcome=%q code=%q, want interrupted/server_shutdown", ev.Outcome, ev.ErrorCode)
	}
}

// TestShutdownCloseSSEIdempotent: the drain hook can run twice (OnShutdown
// plus Run) without panicking or closing twice.
func TestShutdownCloseSSEIdempotent(t *testing.T) {
	s, _ := relayHarness(t, "codex", nil)
	s.closeSSESubscribers()
	s.closeSSESubscribers() // sync.Once must absorb the repeat
	select {
	case <-s.sseDone:
	default:
		t.Fatal("sseDone was not closed")
	}
}

// TestShutdownBudgetConstant pins the E4 drain window.
func TestShutdownBudgetConstant(t *testing.T) {
	if shutdownDrainBudget != 5*time.Second {
		t.Fatalf("shutdownDrainBudget = %v, want 5s", shutdownDrainBudget)
	}
}

// drainProvider implements both faces the drain fixture holds open: a chat
// completion whose body stays streaming until the request is cancelled, and
// the codex websocket dial.
type drainProvider struct {
	name  string
	wsURL string
}

func (p *drainProvider) Name() string { return p.name }
func (p *drainProvider) Login(context.Context, provider.LoginUI, provider.LoginOptions) (*provider.LoginResult, error) {
	return nil, nil
}
func (p *drainProvider) Refresh(context.Context, provider.Account) error { return nil }
func (p *drainProvider) Models(context.Context, provider.Account) ([]provider.Model, error) {
	return []provider.Model{{ID: "gpt-5.5"}}, nil
}
func (p *drainProvider) Execute(ctx context.Context, _ provider.Account, _ *provider.Request) (*provider.Response, error) {
	return &provider.Response{StatusCode: 200, ContentType: "text/event-stream", Body: &drainBody{ctx: ctx}}, nil
}
func (p *drainProvider) DialResponsesWebsocket(ctx context.Context, _ provider.Account, _ http.Header) (*websocket.Conn, http.Header, error) {
	conn, _, err := websocket.Dial(ctx, p.wsURL, nil)
	return conn, nil, err
}

// drainBody emits one SSE chunk, then blocks until the request context is
// cancelled. A real upstream stream behaves the same way: no more frames
// arrive until the client or the server goes away.
type drainBody struct {
	ctx  context.Context
	sent bool
}

func (b *drainBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "data: {\"choices\":[{\"delta\":{\"content\":\"held\"}}]}\n\n"), nil
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *drainBody) Close() error { return nil }

// TestRunDrainsStreamWebsocketAndSSE holds all three long-lived shapes open
// while Run stops: a streaming completion, an upgraded websocket and an
// admin SSE subscriber. Each connection must close and Run must return nil
// inside the drain budget.
func TestRunDrainsStreamWebsocketAndSSE(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dataDir, "codex-drain.json")
	if err := os.WriteFile(authFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	wsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	defer wsUpstream.Close()

	prov := &drainProvider{
		name:  "codex",
		wsURL: "ws" + strings.TrimPrefix(wsUpstream.URL, "http") + "/ws",
	}

	cfg := config.Default()
	cfg.DataDir = dataDir
	cfg.Accounts = []config.Account{{ID: "drain", Provider: "codex", AuthFile: authFile}}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(cfgPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	store, err := usage.Open(filepath.Join(dir, "usage.db"), usage.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	providers := map[string]provider.Provider{"codex": prov}
	s := New(Options{
		Config:     mgr,
		Pool:       pool.New(mgr, providers, logger),
		Providers:  providers,
		Usage:      store,
		UsageQuery: store,
		QuotaStore: store,
		EnvStore:   store,
		Logger:     logger,
	})

	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- s.Run(ctx, addr) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("Run never started serving")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 1. A streaming completion that holds its body open.
	streamReq, err := http.NewRequest("POST", "http://"+addr+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	streamReq.Header.Set("Content-Type", "application/json")
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	defer streamResp.Body.Close()
	streamReader := bufio.NewReader(streamResp.Body)
	if line, err := streamReader.ReadString('\n'); err != nil || !strings.HasPrefix(line, "data:") {
		t.Fatalf("stream never produced a chunk: %q err=%v", line, err)
	}

	// 2. An upgraded responses connection.
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 10*time.Second)
	clientWS, _, err := websocket.Dial(wsCtx, "ws://"+addr+"/v1/responses", nil)
	wsCancel()
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer clientWS.Close(websocket.StatusNormalClosure, "")

	// 3. An admin SSE subscriber.
	sseResp, err := http.Get("http://" + addr + "/api/admin/events/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sseReader := bufio.NewReader(sseResp.Body)
	if line, err := sseReader.ReadString('\n'); err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("sse preamble = %q err=%v", line, err)
	}

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned %v, want nil on a drained stop", err)
		}
	case <-time.After(shutdownDrainBudget + 2*time.Second):
		t.Fatal("Run did not return within the drain budget")
	}

	closed := func(name string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case <-done:
		case <-time.After(shutdownDrainBudget):
			t.Fatalf("%s stayed open past the drain", name)
		}
	}
	closed("stream", func() error {
		for {
			if _, err := streamReader.ReadString('\n'); err != nil {
				return nil
			}
		}
	})
	closed("websocket", func() error {
		readCtx, readCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer readCancel()
		if _, _, err := clientWS.Read(readCtx); err == nil {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
	closed("sse", func() error {
		for {
			if _, err := sseReader.ReadString('\n'); err != nil {
				return nil
			}
		}
	})
}
