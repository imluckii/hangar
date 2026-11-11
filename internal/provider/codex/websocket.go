package codex

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/imluckii/hangar/internal/provider"
)

// responsesWebsocketsV2Beta mirrors codex-rs core/src/client.rs
// RESPONSES_WEBSOCKETS_V2_BETA_HEADER_VALUE: the OpenAI-Beta value that
// switches the responses endpoint into websocket mode. It replaces the
// "responses=experimental" beta the plain HTTP path sends.
const responsesWebsocketsV2Beta = "responses_websockets=2026-02-06"

// wsURL scheme-swaps the codex base URL for a websocket dial
// (https→wss, http→ws) on the same responses path the HTTP face POSTs.
func wsURL(baseURL string) string {
	ws := baseURL
	switch {
	case strings.HasPrefix(baseURL, "https://"):
		ws = "wss://" + strings.TrimPrefix(baseURL, "https://")
	case strings.HasPrefix(baseURL, "http://"):
		ws = "ws://" + strings.TrimPrefix(baseURL, "http://")
	}
	return ws + responsesPath
}

// RateLimitsFromHeader exposes the usage-window header parser for the
// websocket handshake head (same header set the HTTP 200 head carries).
func RateLimitsFromHeader(h http.Header) *provider.RateLimitSnapshot {
	return rateLimitsFromHeaders(h)
}

// DialResponsesWebsocket opens a websocket to the codex responses endpoint
// with the SAME OAuth headers the HTTP execute path sends (bearer access
// token, user agent, originator, chatgpt-account-id, session id), plus the
// responses_websockets v2 beta header. It exists for hangar's verbatim
// /v1/responses websocket relay; the returned conn is piped frame-by-frame,
// never interpreted here. The returned http.Header is the handshake
// response head (carries the x-codex-* usage-window set).
func (c *Client) DialResponsesWebsocket(ctx context.Context, acct provider.Account, clientHeader http.Header) (*websocket.Conn, http.Header, error) {
	access, accountID, err := c.accessToken(ctx, acct.AuthFile)
	if err != nil {
		return nil, nil, err
	}

	hdr := http.Header{}
	provider.CopyRequestHeaders(hdr, clientHeader)
	hdr.Set("Authorization", "Bearer "+access)
	if hdr.Get("User-Agent") == "" {
		hdr.Set("User-Agent", defaultUserAgent)
	}
	if hdr.Get("Originator") == "" {
		hdr.Set("Originator", defaultOriginator)
	}
	if hdr.Get("OpenAI-Beta") == "" {
		hdr.Set("OpenAI-Beta", responsesWebsocketsV2Beta)
	}
	if accountID != "" {
		hdr.Set(accountIDHeader, accountID)
	}
	if v := clientHeader.Get("Session-Id"); v != "" {
		hdr.Set(sessionHeader, v)
	}

	conn, resp, err := websocket.Dial(ctx, wsURL(c.baseURL), &websocket.DialOptions{
		HTTPClient: c.httpClient,
		HTTPHeader: hdr,
	})
	if err != nil {
		// 4xx/5xx at the handshake: surface the status so callers can
		// decide fallback behaviour without parsing the error string.
		if resp != nil {
			return nil, resp.Header, fmt.Errorf("codex: ws dial: %w (status %d)", err, resp.StatusCode)
		}
		return nil, nil, fmt.Errorf("codex: ws dial: %w", err)
	}
	// The handshake response head is fully read by Dial; keep the headers
	// (usage-window set) and drop the body reference.
	var handshake http.Header
	if resp != nil {
		handshake = resp.Header
	}
	return conn, handshake, nil
}
