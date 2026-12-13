package provider

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// Upstream HTTP deadlines. Every inference client shares them through
// NewHTTPClient: a connection that accepts and never answers is cut at the
// response-header deadline, while a stream that has already delivered its
// head keeps flowing (the header deadline only covers the wait for the
// head, and the client's total timeout stays zero for SSE bodies).
const (
	// UpstreamDialTimeout bounds one upstream TCP connect.
	UpstreamDialTimeout = 10 * time.Second
	// UpstreamTLSHandshakeTimeout bounds the TLS handshake after the dial.
	UpstreamTLSHandshakeTimeout = 10 * time.Second
	// UpstreamResponseHeaderTimeout bounds the wait between a written
	// request and the first response byte of its head. A max-reasoning
	// model on a large context (GLM 5.4 through the coding plan) can think
	// for well over a minute before its first byte; at 60s those requests
	// died as "timeout awaiting response headers" and took the client's
	// whole turn with them.
	UpstreamResponseHeaderTimeout = 300 * time.Second
	// upstreamIdleConnTimeout reaps idle keep-alive connections.
	upstreamIdleConnTimeout = 90 * time.Second
)

// upstreamTimeouts groups the deadlines so tests can shorten them without
// touching the exported defaults.
type upstreamTimeouts struct {
	dial    time.Duration
	tls     time.Duration
	headers time.Duration
}

var defaultUpstreamTimeouts = upstreamTimeouts{
	dial:    UpstreamDialTimeout,
	tls:     UpstreamTLSHandshakeTimeout,
	headers: UpstreamResponseHeaderTimeout,
}

// sharedTransport is cloned per client so each one owns its connection
// pool and can replace the dialer with its destination policy.
var sharedTransport = sync.OnceValue(func() *http.Transport {
	return newTransport(defaultUpstreamTimeouts)
})

// NewTransport returns a fresh upstream transport carrying Hangar's
// deadlines: dial 10s, TLS handshake 10s, response headers 60s, pooled
// keep-alive 90s, no delivery timeout (streams own their body lifetime).
//
// The returned transport is the caller's to modify. A client that must
// apply a destination policy (the custom provider's public-HTTPS check)
// sets DialContext on it; the dial itself keeps the 10s timeout when it
// wraps UpstreamDialer.
func NewTransport() *http.Transport {
	return sharedTransport().Clone()
}

// NewHTTPClient is the client every provider uses for upstream calls. Its
// total timeout is zero on purpose: Go would otherwise cut an established
// SSE body. The transport's header deadline is what bounds a stalled
// upstream.
func NewHTTPClient() *http.Client {
	return &http.Client{Transport: NewTransport(), Timeout: 0}
}

// UpstreamDialer is the dialer NewTransport installs: 10s connect, 30s
// keep-alive probes. A composable destination policy wraps its DialContext
// and rejects disallowed addresses before connecting.
func UpstreamDialer() *net.Dialer {
	return &net.Dialer{Timeout: UpstreamDialTimeout, KeepAlive: 30 * time.Second}
}

func newTransport(t upstreamTimeouts) *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: t.dial, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       upstreamIdleConnTimeout,
		TLSHandshakeTimeout:   t.tls,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: t.headers,
	}
}
