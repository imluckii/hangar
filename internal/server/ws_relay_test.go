package server_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/imluckii/hangar/internal/config"
)

// dialHangarWS opens a websocket to hangar's /v1/responses face.
func dialHangarWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	wsURL := strings.Replace(url, "http://", "ws://", 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL+"/v1/responses", nil)
	if err != nil {
		t.Fatalf("dial hangar ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })
	return conn
}

// wsRoundtrip sends one frame and returns the echo.
func wsRoundtrip(t *testing.T, conn *websocket.Conn, typ websocket.MessageType, payload []byte) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Write(ctx, typ, payload); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	rtyp, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if rtyp != typ {
		t.Fatalf("frame type changed in transit: got %v, want %v", rtyp, typ)
	}
	return data
}

func TestResponsesWebsocketRelay(t *testing.T) {
	h := newHarness(t, nil)

	conn := dialHangarWS(t, h.srv.URL)

	// Byte-identical relay both ways: a text frame (codex event shape) and
	// a binary frame must come back untouched, type included.
	text := []byte(`{"type":"response.create","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}]}`)
	if got := wsRoundtrip(t, conn, websocket.MessageText, text); string(got) != string(text) {
		t.Fatalf("text frame mutated:\n got %s\nwant %s", got, text)
	}
	bin := []byte{0x00, 0x01, 0xFE, 0xFF, 0x7f, 0x00, 0x42}
	if got := wsRoundtrip(t, conn, websocket.MessageBinary, bin); string(got) != string(bin) {
		t.Fatalf("binary frame mutated:\n got %x\nwant %x", got, bin)
	}

	// Close code forwarding: a clean 1000 client close must reach the
	// upstream with the same code.
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.fake.mu.Lock()
		code := h.fake.wsCloseCode
		h.fake.mu.Unlock()
		if code != 0 {
			if code != websocket.StatusNormalClosure {
				t.Fatalf("upstream close code = %d, want 1000", code)
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if h.fake.wsCloseCode == 0 {
		t.Fatal("upstream never observed the close")
	}

	// The dial carried the codex oauth headers plus the v2 ws beta value.
	h.fake.mu.Lock()
	hdr := h.fake.wsHeaders
	h.fake.mu.Unlock()
	if hdr == nil {
		t.Fatal("no ws handshake captured")
	}
	if got := hdr.Get("Authorization"); got != "Bearer tok-main" {
		t.Errorf("upstream Authorization = %q", got)
	}
	if got := hdr.Get("OpenAI-Beta"); got != "responses_websockets=2026-02-06" {
		t.Errorf("upstream OpenAI-Beta = %q, want the v2 ws beta value", got)
	}
	if got := hdr.Get("Originator"); got != "codex_cli_rs" {
		t.Errorf("upstream Originator = %q", got)
	}
	if got := hdr.Get("chatgpt-account-id"); got != "acct_test" {
		t.Errorf("upstream chatgpt-account-id = %q", got)
	}

	// One usage row for the connection, face responses-ws, clean close.
	// The terminal event is written as the connection winds down, so poll
	// for it like the close code above instead of racing the snapshot.
	events := h.sink.Snapshot()
	deadline = time.Now().Add(5 * time.Second)
	for len(events) != 1 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		events = h.sink.Snapshot()
	}
	if len(events) != 1 {
		t.Fatalf("usage events = %d, want 1", len(events))
	}
	ev := events[0]
	if ev.Face != "responses-ws" || ev.AccountID != "main" || ev.Status != http.StatusOK || ev.Error != "" {
		t.Fatalf("ws usage event = %+v", ev)
	}
}

func TestResponsesWebsocketAccountPinned(t *testing.T) {
	// Two accounts: every ws connection must land on exactly one upstream
	// token for its whole life (no mid-connection failover).
	h := newHarnessN(t, []string{"a", "b"}, nil, false)
	conn := dialHangarWS(t, h.srv.URL)
	_ = wsRoundtrip(t, conn, websocket.MessageText, []byte(`{"type":"response.create"}`))
	_ = wsRoundtrip(t, conn, websocket.MessageText, []byte(`{"type":"response.cancel"}`))

	h.fake.mu.Lock()
	a, b := h.fake.attempts["tok-a"], h.fake.attempts["tok-b"]
	h.fake.mu.Unlock()
	if a+b == 0 {
		t.Fatal("no upstream ws connection")
	}
	if a > 0 && b > 0 {
		t.Fatalf("ws connection spread across accounts: a=%d b=%d", a, b)
	}
}

func TestWSUpstreamRefusedFallsBackToHTTP(t *testing.T) {
	h := newHarness(t, nil)
	h.fake.setBehavior("tok-main", behaveNoWS)

	// A client probes ws (Upgrade headers) but can still read SSE: hangar
	// must answer the ordinary HTTP path when the upstream dial declines.
	req, err := http.NewRequest("POST", h.srv.URL+"/v1/responses",
		strings.NewReader(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fallback status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("fallback content type = %q, want SSE", ct)
	}
	body := readAll(t, resp.Body)
	if !strings.Contains(body, "response.output_text.delta") {
		t.Fatalf("fallback body is not the responses SSE stream: %s", body)
	}
}

func TestResponsesWebsocketPinsCodexProvider(t *testing.T) {
	h := newRoutingHarness(t, func(c *config.Config) {
		c.Accounts[1].Label = "0-first"
	})
	conn := dialHangarWS(t, h.srv.URL)
	payload := []byte(`{"type":"response.create","model":"sample"}`)
	if got := wsRoundtrip(t, conn, websocket.MessageText, payload); string(got) != string(payload) {
		t.Fatalf("frame changed: %s", got)
	}
}
func TestResponsesWebsocketRejectsHiddenModel(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{Hidden: []string{"codex/sample", "opencode-go/visible"}}
	})
	conn := dialHangarWS(t, h.srv.URL)
	allowed := []byte(`{"type":"response.create","model":"visible"}`)
	if got := wsRoundtrip(t, conn, websocket.MessageText, allowed); string(got) != string(allowed) {
		t.Fatal("unrelated provider blocked visible model")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"sample"}`)); err != nil {
		t.Fatal(err)
	}
	_, _, err := conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("hidden model was relayed: %v", err)
	}
}
