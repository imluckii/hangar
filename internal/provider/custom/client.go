// Package custom serves an operator-defined OpenAI-compatible gateway
// through Hangar.
//
// A definition is a config-owned record (id, label, base URL, auth header,
// optional model allowlist, optional quota capture); this package is the
// runtime half: it probes the gateway's own /models with that provider's
// credential, proxies chat completions byte for byte, and rejects the wire
// dialects it cannot honour locally instead of guessing.
//
// # Responses compatibility mode
//
// A definition may set responses_compat to one of two modes. native is for
// a gateway that serves the OpenAI Responses API itself: the client's
// request is forwarded byte for byte to the gateway's own /responses, so
// tool calls, structured output, reasoning controls and a proxy policy
// that inspects the request shape all see exactly what the client sent.
// chat-passthrough is accepted only for the legacy tinygrad identity, where
// the operator keeps the account the old built-in used. It is a
// deliberately small translation: text input and instructions are rewritten
// to chat messages and the response comes back in the upstream's chat
// format, not as a Responses object. Tool calling, structured output,
// reasoning controls, non-text inputs and conversation continuation are
// refused with a terminal 400 before any inference request is sent, because
// a chat-only upstream cannot represent them faithfully. Clients that need
// those features must use a provider that implements the Responses API
// natively.
package custom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	// chatPath is the OpenAI-compatible completion endpoint, appended to the
	// configured base (which already carries its version segment).
	chatPath = "/chat/completions"
	// responsesPath is the OpenAI Responses endpoint, for a definition in
	// native responses mode (the gateway serves it itself).
	responsesPath = "/responses"
	// modelsPath is the catalog endpoint used for probes and routing.
	modelsPath = "/models"

	// errRedirectDenied names the refusal a 3xx meets. A credential is only
	// ever sent to the configured base, never to a redirect target.
	errRedirectDenied = "custom: upstream redirect not followed"
)

// Client talks to one configured OpenAI-compatible gateway. The base URL,
// auth shape and allowlist come from the config definition; credentials are
// per account and read from that account's auth file.
type Client struct {
	id       string
	settings config.CustomProvider
	baseURL  string
	// responsesBaseURL is the Responses face's own prefix when the gateway
	// keeps it apart from the chat base; empty means baseURL.
	responsesBaseURL string
	dataDir          string

	httpClient *http.Client

	// Catalog snapshot cache, one entry per credential (auth file path).
	catMu    sync.Mutex
	catalogs map[string]catalogCacheEntry

	// Test seams: production always uses the defaults above.
	catalogTTL     time.Duration
	catalogTimeout time.Duration
	ownershipGrace time.Duration
	now            func() time.Time

	// quotaHeaders mirrors settings.Quota so the hot path compares one
	// string.
	quotaHeaders bool
}

// Client is a provider.Provider (one runtime client per custom id).
var _ provider.Provider = (*Client)(nil)
var _ provider.CredentialInvalidator = (*Client)(nil)

// InvalidateCredentials drops cached catalog entries for authFile so a
// rotated key immediately triggers a fresh catalog probe.
func (c *Client) InvalidateCredentials(authFile string) {
	if strings.TrimSpace(authFile) == "" {
		return
	}
	key, err := filepath.Abs(authFile)
	if err != nil {
		key = authFile
	}
	c.catMu.Lock()
	delete(c.catalogs, key)
	c.catMu.Unlock()
}

// New builds a client for one config-owned definition. The definition is
// normalized here (label default, one trailing slash stripped, auth/quota
// defaults) so every reader sees the same effective values.
func New(id string, settings config.CustomProvider, dataDir string) *Client {
	def := settings.Normalized(id)
	c := &Client{
		id:               id,
		settings:         def,
		baseURL:          def.BaseURL,
		responsesBaseURL: def.ResponsesBaseURL,
		dataDir:          dataDir,
		catalogs:         make(map[string]catalogCacheEntry),
		catalogTTL:       defaultCatalogTTL,
		catalogTimeout:   defaultCatalogTimeout,
		ownershipGrace:   defaultOwnershipGrace,
		now:              time.Now,
		quotaHeaders:     def.Quota == config.CustomProviderQuotaHeaders,
	}
	c.httpClient = &http.Client{
		Transport:     c.transport(),
		Timeout:       0, // SSE bodies own their lifetime; the transport bounds the head
		CheckRedirect: denyRedirect,
	}
	return c
}

// Name identifies the provider ("acme"). It is the runtime registry key.
func (c *Client) Name() string { return c.id }

// Settings returns the effective definition the client serves. It carries
// the label, base host and quota mode the admin and account metadata need.
func (c *Client) Settings() config.CustomProvider { return c.settings }

// SetClock redirects the clock the catalog TTL and the ownership grace
// read. A test crosses the grace with it; production never calls it, and
// it must not run concurrently with a request.
func (c *Client) SetClock(now func() time.Time) { c.now = now }

// BaseHost renders the provider's host for display: host alone on the
// scheme's default port, host:port otherwise.
func (c *Client) BaseHost() string {
	u, err := url.Parse(c.baseURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host, port := u.Hostname(), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return host
	}
	return net.JoinHostPort(host, port)
}

// Refresh is a no-op: a custom key has no lifetime the client can extend.
func (c *Client) Refresh(context.Context, provider.Account) error { return nil }

// Execute proxies the request to the gateway. Chat completions are passed
// through unchanged, including SSE bytes, so the upstream's own status,
// headers and error bodies reach the caller exactly as sent. Responses is
// served one of two ways by definition: native forwards it untouched to the
// gateway's own /responses; chat-passthrough (tinygrad alone) translates
// it to chat completions. Messages and any other face are refused locally.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	auth, err := c.LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, err
	}

	body := req.Body
	path := chatPath
	switch req.Face {
	case provider.FaceChatCompletions:
		// Native passthrough.
	case provider.FaceResponses:
		switch c.settings.ResponsesCompat {
		case config.ResponsesCompatNative:
			// Native passthrough: the gateway serves the Responses API
			// itself and sees the client's body byte for byte, so a proxy
			// policy that reads the request shape (system prompt as a
			// developer message inside input[], no instructions field)
			// sees exactly what the client sent.
			path = responsesPath
		case config.ResponsesCompatChatPassthru:
			body, err = chatBodyFromResponses(req.Body)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errorResponse(http.StatusBadRequest, "this provider does not serve the Responses API")
		}
	default:
		return nil, errorResponse(http.StatusBadRequest, fmt.Sprintf("provider %q does not serve the %s API", c.id, req.Face))
	}

	// Each face has its own prefix when the gateway keeps them apart.
	base := c.baseURL
	if req.Face == provider.FaceResponses && c.responsesBaseURL != "" {
		base = c.responsesBaseURL
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if err := c.checkDestination(base); err != nil {
		return nil, err
	}
	// CopyRequestHeaders already drops client credentials (Authorization,
	// X-API-Key, Cookie) and Hangar-private headers; the configured auth is
	// applied below, after the copy, so a client can never override it.
	provider.CopyRequestHeaders(httpReq.Header, req.Header)
	scrubCredentialHeaders(httpReq.Header)
	if httpReq.Header.Get("Content-Type") == "" {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if httpReq.Header.Get("Accept") == "" {
		if req.Stream {
			httpReq.Header.Set("Accept", "text/event-stream")
		} else {
			httpReq.Header.Set("Accept", "application/json")
		}
	}
	setAuthHeader(httpReq.Header, c.settings.Auth, auth.APIKey)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("custom: upstream: %w", err)
	}
	out, err := provider.HTTPResponse(resp)
	if out != nil {
		out.Stream = req.Stream
		// Quota capture is opt-in per definition and passive: nothing is
		// requested from the provider, only headers it already sent.
		if c.quotaHeaders {
			out.RateLimits = provider.RateLimitsFromOpenAIHeaders(resp.Header)
		}
	}
	return out, err
}

// scrubCredentialHeaders removes the credential-bearing header names that
// are not part of the shared CopyRequestHeaders block list. A consumer's key
// must never ride along beside the provider's own credential.
func scrubCredentialHeaders(h http.Header) {
	for _, name := range []string{"Api-Key", "X-Auth-Token", "X-Access-Token", "Proxy-Authorization"} {
		h.Del(name)
	}
}

// checkDestination enforces the definition's destination rule at request
// time: without allow_private the base the request goes to must be HTTPS,
// exactly as config validation requires. The dial policy below covers the
// resolved address.
func (c *Client) checkDestination(base string) error {
	if c.settings.AllowPrivate {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("custom: a public provider must use https")
	}
	return nil
}

// setAuthHeader applies the configured credential header. Bearer is the
// default; x-api-key is the other accepted shape.
func setAuthHeader(h http.Header, auth, key string) {
	if auth == config.CustomProviderAuthXAPIKey {
		h.Del("Authorization")
		h.Set("X-API-Key", key)
		return
	}
	h.Del("X-API-Key")
	h.Set("Authorization", "Bearer "+key)
}

// transport builds the upstream transport. The shared deadline set (dial
// 10s, TLS handshake 10s, headers 60s) comes from provider.NewTransport; a
// definition without allow_private adds the public-destination policy bound
// to the dial, so a hostname that resolves into a private network cannot be
// reached even if the URL looks public.
func (c *Client) transport() *http.Transport {
	tr := provider.NewTransport()
	if c.settings.AllowPrivate {
		return tr
	}
	// A forward proxy would resolve the target itself and defeat the dial
	// check, so public-only definitions dial directly.
	tr.Proxy = nil
	tr.DialContext = publicDialContext(provider.UpstreamDialer())
	return tr
}

// publicDialContext resolves the destination and refuses to connect unless
// every address it returns is public. The approved IP is dialled literally,
// so a second DNS answer between the check and the connect cannot redirect
// the connection. TLS still verifies the URL hostname (the transport keeps
// it as ServerName).
func publicDialContext(d *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("custom: destination %s has no address", host)
		}
		for _, ip := range ips {
			if !isPublicIP(ip.IP) {
				return nil, fmt.Errorf("custom: destination %s resolves to a private or reserved address", host)
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// Non-public ranges that net.IP's helpers do not cover. Anything listed
// here can never host an operator's public gateway.
var nonPublicNets = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8",       // "this" network
		"100.64.0.0/10",   // carrier-grade NAT
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"240.0.0.0/4",     // reserved, includes 255.255.255.255
		"2001:db8::/32",   // documentation
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		if _, block, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, block)
		}
	}
	return out
}()

// isPublicIP reports whether ip is a globally routable unicast address.
func isPublicIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, block := range nonPublicNets {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

// denyRedirect refuses every redirect. Go returns the 3xx head together
// with this error, and no request is made to the target.
func denyRedirect(*http.Request, []*http.Request) error {
	return errors.New(errRedirectDenied)
}

// errorResponse is a provider-local refusal shaped as an OpenAI error so
// the server can relay it unchanged with its status code.
func errorResponse(code int, message string) *provider.StatusError {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errorType(code),
		},
	})
	return &provider.StatusError{
		Code:    code,
		Body:    string(body),
		Headers: http.Header{"Content-Type": {"application/json"}},
	}
}

// errorType maps a local refusal status onto the OpenAI error type
// vocabulary the rest of the engine uses.
func errorType(code int) string {
	switch {
	case code == http.StatusTooManyRequests:
		return "rate_limit_error"
	case code >= 500:
		return "server_error"
	default:
		return "invalid_request_error"
	}
}

// ---- /responses -> /chat/completions translation ----

// chatBodyFromResponses rewrites a Responses request into chat completions:
// instructions become a system message, text input items become messages and
// the scalar chat fields are carried over, with max_output_tokens renamed to
// max_tokens. Anything a chat-only upstream cannot represent faithfully is a
// terminal 400 before inference.
func chatBodyFromResponses(body []byte) ([]byte, error) {
	var in map[string]any
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, badRequest("the request body is not valid JSON")
	}
	if err := rejectUnsupportedResponsesRequest(in); err != nil {
		return nil, err
	}

	out := make(map[string]any, 8)
	for _, key := range []string{"model", "stream", "temperature", "top_p", "user"} {
		if v, ok := in[key]; ok {
			out[key] = v
		}
	}
	if v, ok := in["max_output_tokens"]; ok {
		out["max_tokens"] = v
	}
	if v, ok := in["stream_options"]; ok {
		out["stream_options"] = v
	}

	messages := make([]map[string]any, 0, 4)
	if instructions, ok := in["instructions"].(string); ok && strings.TrimSpace(instructions) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	}
	items, err := messagesFromResponsesInput(in["input"])
	if err != nil {
		return nil, err
	}
	messages = append(messages, items...)
	out["messages"] = messages
	return json.Marshal(out)
}

// rejectUnsupportedResponsesRequest is the local capability gate. Default or
// empty tool selection and store:false are allowed; everything that would
// change meaning (or need state the upstream does not keep for us) is not.
func rejectUnsupportedResponsesRequest(in map[string]any) error {
	if v, ok := in["tools"]; ok && v != nil {
		if tools, isArray := v.([]any); !isArray || len(tools) > 0 {
			return badRequest("tool calling is not supported by this provider")
		}
	}
	if v, ok := in["tool_choice"]; ok && !allowedToolChoice(v) {
		return badRequest("a tool choice requiring a tool is not supported by this provider")
	}
	if v, ok := in["text"]; ok && !plainTextFormat(v) {
		return badRequest("structured output is not supported by this provider")
	}
	if v, ok := in["reasoning"]; ok && !emptyObject(v) {
		return badRequest("reasoning controls are not supported by this provider")
	}
	if v, ok := in["previous_response_id"]; ok && !blankValue(v) {
		return badRequest("continuing from a previous response is not supported by this provider")
	}
	if v, ok := in["conversation"]; ok && !nilValue(v) {
		return badRequest("conversations are not supported by this provider")
	}
	if v, ok := in["store"]; ok && v != nil {
		if stored, isBool := v.(bool); !isBool || stored {
			return badRequest("stored responses are not supported by this provider")
		}
	}
	return nil
}

// allowedToolChoice accepts the defaults ("auto", "none", empty) and rejects
// a required tool or an explicit function selection.
func allowedToolChoice(v any) bool {
	switch choice := v.(type) {
	case nil:
		return true
	case string:
		switch choice {
		case "", "auto", "none":
			return true
		}
		return false
	default:
		return false
	}
}

// plainTextFormat accepts an absent/default text block and rejects every
// structured format (json_schema, json_object, grammar).
func plainTextFormat(v any) bool {
	if v == nil {
		return true
	}
	text, ok := v.(map[string]any)
	if !ok {
		return false
	}
	format, ok := text["format"]
	if !ok || format == nil {
		return true
	}
	f, ok := format.(map[string]any)
	if !ok {
		return false
	}
	kind, _ := f["type"].(string)
	return kind == "" || kind == "text"
}

// emptyObject accepts an absent/null/empty object and rejects any populated
// one (the reasoning controls).
func emptyObject(v any) bool {
	if v == nil {
		return true
	}
	obj, ok := v.(map[string]any)
	return ok && len(obj) == 0
}

// nilValue accepts only an absent or JSON-null value.
func nilValue(v any) bool { return v == nil }

// blankValue accepts an absent, null or empty string.
func blankValue(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) == ""
}

// messagesFromResponsesInput converts text input into chat messages. Only
// message items with text content are representable; anything else is a 400.
func messagesFromResponsesInput(input any) ([]map[string]any, error) {
	switch value := input.(type) {
	case nil:
		return nil, nil
	case string:
		return []map[string]any{{"role": "user", "content": value}}, nil
	case map[string]any:
		msg, err := chatMessageFromResponsesItem(value)
		if err != nil {
			return nil, err
		}
		return []map[string]any{msg}, nil
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, raw := range value {
			item, ok := raw.(map[string]any)
			if !ok {
				return nil, badRequest("unsupported input item: expected an object or a string")
			}
			msg, err := chatMessageFromResponsesItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, msg)
		}
		return out, nil
	default:
		return nil, badRequest("unsupported input: expected text or message items")
	}
}

// chatMessageFromResponsesItem converts one Responses message item.
func chatMessageFromResponsesItem(item map[string]any) (map[string]any, error) {
	if kind, ok := item["type"].(string); ok {
		switch kind {
		case "", "message":
		default:
			return nil, badRequest(fmt.Sprintf("input item type %q is not supported by this provider", kind))
		}
	}
	role, _ := item["role"].(string)
	switch role {
	case "":
		role = "user"
	case "user", "assistant", "system", "developer":
	default:
		return nil, badRequest(fmt.Sprintf("message role %q is not supported by this provider", role))
	}
	content, err := chatContentFromResponses(item["content"])
	if err != nil {
		return nil, err
	}
	return map[string]any{"role": role, "content": content}, nil
}

// chatContentFromResponses converts message content: a string is kept, a
// list of text parts becomes chat text parts, and any non-text part (image,
// file, audio) is refused.
func chatContentFromResponses(content any) (any, error) {
	switch value := content.(type) {
	case string:
		return value, nil
	case nil:
		return "", nil
	case []any:
		parts := make([]map[string]any, 0, len(value))
		for _, raw := range value {
			part, ok := raw.(map[string]any)
			if !ok {
				return nil, badRequest("unsupported message content part")
			}
			kind, _ := part["type"].(string)
			switch kind {
			case "", "input_text", "output_text", "text":
			default:
				return nil, badRequest(fmt.Sprintf("message content type %q is not text and is not supported by this provider", kind))
			}
			text, _ := part["text"].(string)
			parts = append(parts, map[string]any{"type": "text", "text": text})
		}
		return parts, nil
	default:
		return nil, badRequest("unsupported message content: expected text")
	}
}

// badRequest builds the terminal 400 every refusal above returns.
func badRequest(message string) *provider.StatusError {
	return errorResponse(http.StatusBadRequest, message)
}

// readBounded reads at most limit bytes and reports whether the body was
// larger, so a catalog cannot balloon memory.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("custom: response exceeds %s", humanBytes(limit))
	}
	return data, nil
}

// humanBytes renders a byte count for bounded errors.
func humanBytes(n int64) string {
	if n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}
