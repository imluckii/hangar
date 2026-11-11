package grok

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	chatPath      = "/chat/completions"
	responsesPath = "/responses"
	modelsPath    = "/models"

	// clientVersionHeader is required by the CLI proxy on inference calls.
	// Without it every chat request answers 426 "CLI version outdated".
	clientVersionHeader = "x-grok-client-version"
)

// Client talks to the Grok CLI proxy for one Hangar install. It is safe for
// concurrent use; credential refreshes are serialized per auth file and the
// model catalog is cached in-process.
type Client struct {
	baseURL       string
	authURL       string
	clientID      string
	clientVersion string
	authFile      string
	httpClient    *http.Client

	mu       sync.Mutex
	sessions map[string]*session // keyed by absolute auth file path

	catMu    sync.Mutex
	catalogs map[string]catalogCache
}

// New builds a Grok client from config settings. An empty auth_file resolves
// to the Grok CLI's own store at ~/.grok/auth.json, which is what keeps the
// CLI and Hangar on one shared session.
func New(settings config.GrokSettings, dataDir string) *Client {
	baseURL := strings.TrimSpace(settings.BaseURL)
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	authURL := strings.TrimSpace(settings.AuthURL)
	if authURL == "" {
		authURL = defaultAuthURL
	}
	clientID := strings.TrimSpace(settings.ClientID)
	if clientID == "" {
		clientID = defaultClientID
	}
	clientVersion := strings.TrimSpace(settings.ClientVersion)
	if clientVersion == "" {
		clientVersion = defaultClientVersion
	}

	authFile := expandHome(strings.TrimSpace(settings.AuthFile))
	if authFile == "" {
		if home, err := os.UserHomeDir(); err == nil {
			authFile = filepath.Join(home, ".grok", "auth.json")
		} else {
			authFile = filepath.Join(dataDir, "grok-auth.json")
		}
	}

	return &Client{
		baseURL:       strings.TrimSuffix(baseURL, "/"),
		authURL:       strings.TrimSuffix(authURL, "/"),
		clientID:      clientID,
		clientVersion: clientVersion,
		authFile:      authFile,
		httpClient:    &http.Client{Timeout: 0}, // streaming: no overall timeout
		sessions:      make(map[string]*session),
		catalogs:      make(map[string]catalogCache),
	}
}

// Name implements provider.Provider.
func (c *Client) Name() string { return ProviderName }

// sess returns (creating if needed) the refresh lock for one auth file.
func (c *Client) sess(authFile string) *session {
	key, err := filepath.Abs(authFile)
	if err != nil {
		key = authFile
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[key]
	if !ok {
		s = &session{}
		c.sessions[key] = s
	}
	return s
}

// Refresh implements provider.Provider. The background refresher calls this
// every minute; it acts only inside the 5 minute expiry margin.
func (c *Client) Refresh(ctx context.Context, acct provider.Account) error {
	_, err := c.credential(ctx, acct.AuthFile, backgroundRefreshMargin)
	return err
}

var _ provider.TokenSource = (*Client)(nil)

// AccessToken uses the same shared CLI store and refresh path as inference.
// Grok has no codex workspace claim to supply to the management relay.
func (c *Client) AccessToken(ctx context.Context, acct provider.Account) (string, string, error) {
	cred, err := c.credential(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return "", "", err
	}
	return cred.Key, "", nil
}

// AccountEmail reads display metadata from the selected CLI login without
// refreshing or exposing credentials to the management auth-files response.
func (c *Client) AccountEmail(acct provider.Account) (string, error) {
	path := acct.AuthFile
	if path == "" {
		path = c.authFile
	}
	doc, err := readAuthDoc(path)
	if err != nil {
		return "", err
	}
	_, raw, err := doc.selectEntry(c.authURL, c.clientID)
	if err != nil {
		return "", err
	}
	return credentialField(raw, "email"), nil
}

// Execute implements provider.Provider. Both OpenAI faces are proxied
// byte-for-byte: the CLI proxy already speaks chat/completions and
// responses. Streaming chat requests get stream_options.include_usage so
// the terminal usage chunk arrives and Hangar can record token counts. The
// anthropic face is rejected up front because the proxy has no such wire.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	var path string
	switch req.Face {
	case provider.FaceChatCompletions:
		path = chatPath
	case provider.FaceResponses:
		path = responsesPath
	default:
		return nil, &provider.StatusError{
			Code: http.StatusBadRequest,
			Body: "grok serves /v1/chat/completions and /v1/responses only",
		}
	}

	body := req.Body
	if req.Face == provider.FaceChatCompletions && req.Stream {
		body = withStreamUsage(req.Body)
	}

	cred, err := c.credential(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+cred.Key)
	httpReq.Header.Set(clientVersionHeader, c.clientVersion)
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("grok: upstream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(errBody), Headers: resp.Header}
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		if req.Stream {
			contentType = "text/event-stream"
		} else {
			contentType = "application/json"
		}
	}
	return &provider.Response{
		StatusCode:  resp.StatusCode,
		ContentType: contentType,
		Body:        resp.Body,
		RateLimits:  nil, // the proxy ships token/request headers, not window percentages
		Header:      resp.Header,
	}, nil
}

// withStreamUsage adds stream_options.include_usage=true when the client did
// not set it, so the proxy emits the terminal usage chunk. Every other body
// field is preserved; an unparseable body rides upstream untouched and lets
// the proxy report the bad request.
func withStreamUsage(body []byte) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return body
	}
	opts := map[string]json.RawMessage{}
	if raw, ok := fields["stream_options"]; ok {
		if err := json.Unmarshal(raw, &opts); err != nil || opts == nil {
			return body
		}
	}
	if _, ok := opts["include_usage"]; ok {
		return body
	}
	opts["include_usage"] = json.RawMessage("true")
	merged, err := json.Marshal(opts)
	if err != nil {
		return body
	}
	fields["stream_options"] = merged
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}

// doRaw executes req and returns the bounded body with its status.
func (c *Client) doRaw(req *http.Request) ([]byte, int, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
