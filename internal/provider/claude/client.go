package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	claudeUserAgent    = "claude-cli/2.1.220 (external, cli)"
	anthropicVersion   = "2023-06-01"
	anthropicOAuthBeta = "oauth-2025-04-20"
	messagesPath       = "/v1/messages"
	modelsAPIPath      = "/v1/models"
	profileAPIPath     = "/api/oauth/profile"
	defaultMaxTokens   = 8192 // chat-face clients rarely send one; anthropic requires it
)

// Client talks to the Anthropic API for one Hangar install. It is safe for
// concurrent use; token state per account is cached and refreshed under a
// per-account lock.
type Client struct {
	baseURL       string
	authorizeBase string
	tokenURL      string
	clientID      string
	redirectURI   string
	dataDir       string
	httpClient    *http.Client

	mu       sync.Mutex
	sessions map[string]*session // keyed by absolute auth file path
}

type session struct {
	mu    sync.Mutex
	token *Token
}

// New builds a claude client from config settings.
func New(settings config.ClaudeSettings, dataDir string) *Client {
	if settings.BaseURL == "" {
		settings.BaseURL = "https://api.anthropic.com"
	}
	if settings.AuthorizeURL == "" {
		settings.AuthorizeURL = "https://claude.ai/oauth/authorize"
	}
	if settings.TokenURL == "" {
		settings.TokenURL = "https://platform.claude.com/v1/oauth/token"
	}
	if settings.ClientID == "" {
		settings.ClientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	}
	if settings.RedirectURI == "" {
		settings.RedirectURI = "http://localhost:54545/callback"
	}
	return &Client{
		baseURL:       strings.TrimSuffix(settings.BaseURL, "/"),
		authorizeBase: strings.TrimSuffix(settings.AuthorizeURL, "/"),
		tokenURL:      settings.TokenURL,
		clientID:      settings.ClientID,
		redirectURI:   settings.RedirectURI,
		dataDir:       dataDir,
		httpClient:    &http.Client{Timeout: 0}, // streaming: no overall timeout
		sessions:      make(map[string]*session),
	}
}

// sess returns (creating if needed) the token session for an auth file.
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

// accessToken returns a usable access token, loading from the auth file and
// refreshing (and persisting) when near expiry. Concurrent callers for the
// same account share one refresh.
func (c *Client) accessToken(ctx context.Context, authFile string, leeway time.Duration) (string, error) {
	s := c.sess(authFile)
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.token == nil {
		tok, err := LoadToken(authFile)
		if err != nil {
			return "", fmt.Errorf("claude: load credentials: %w", err)
		}
		s.token = tok
	}
	if s.token.Expired(leeway) {
		tok, err := c.refreshTokens(ctx, s.token.RefreshToken)
		if err != nil {
			return "", fmt.Errorf("claude: refresh: %w", err)
		}
		// Keep labels from the previous file when the endpoint omitted them.
		if tok.Email == "" {
			tok.Email = s.token.Email
		}
		if tok.AccountUUID == "" {
			tok.AccountUUID = s.token.AccountUUID
		}
		if tok.OrganizationUUID == "" {
			tok.OrganizationUUID = s.token.OrganizationUUID
		}
		if tok.OrganizationName == "" {
			tok.OrganizationName = s.token.OrganizationName
		}
		if tok.PlanType == "" {
			tok.PlanType = s.token.PlanType
		}
		s.token = tok
		// Persist failure is non-fatal: the in-memory token is good; the
		// next refresh retries the write.
		_ = SaveToken(authFile, tok)
	}
	return s.token.AccessToken, nil
}

// Name implements provider.Provider.
func (c *Client) Name() string { return "claude" }

// AccessToken implements provider.TokenSource: a usable bearer token
// through the shared per-account session cache (load, refresh and persist
// included). Claude credentials carry no chatgpt-style account id, so the
// id returns empty.
func (c *Client) AccessToken(ctx context.Context, acct provider.Account) (string, string, error) {
	tok, err := c.accessToken(ctx, acct.AuthFile, accessLeeway)
	return tok, "", err
}

// Refresh implements provider.Provider: make sure stored credentials are
// usable, refreshing well before expiry (background margin).
func (c *Client) Refresh(ctx context.Context, acct provider.Account) error {
	_, err := c.accessToken(ctx, acct.AuthFile, backgroundMargin)
	return err
}

// accountSlug builds a stable filesystem-safe account id.
func accountSlug(email, accountUUID string) string {
	if email != "" {
		local := email
		if i := strings.Index(local, "@"); i > 0 {
			local = local[:i]
		}
		return "claude-" + sanitizeSlug(local)
	}
	if accountUUID != "" {
		sum := sha256.Sum256([]byte(accountUUID))
		return "claude-" + hex.EncodeToString(sum[:])[:8]
	}
	return "claude-" + fmt.Sprintf("%d", time.Now().UnixNano())
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "account"
	}
	return out
}

// Models implements provider.Provider: the live per-account model list from
// GET /v1/models, falling back to the static catalog when the account or
// endpoint does not serve one.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	access, err := c.accessToken(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return nil, err
	}
	if ids, err := c.liveModelIDs(ctx, access); err == nil && len(ids) > 0 {
		out := make([]provider.Model, 0, len(ids))
		for _, id := range ids {
			out = append(out, provider.Model{ID: id, Raw: []byte(`{"id":"` + id + `","type":"model"}`)})
		}
		return out, nil
	}
	out := make([]provider.Model, 0)
	for _, m := range staticModels() {
		out = append(out, provider.Model{ID: m.ID, Raw: modelRawJSON(m)})
	}
	return out, nil
}

// liveModelIDs fetches the account's real model ids from /v1/models.
func (c *Client) liveModelIDs(ctx context.Context, accessToken string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsAPIPath, nil)
	if err != nil {
		return nil, err
	}
	c.applyAPIHeaders(req, accessToken, "", false)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("claude: models: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(body), Headers: resp.Header}
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("claude: models response: %w", err)
	}
	ids := make([]string, 0, len(payload.Data))
	for _, m := range payload.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// Execute implements provider.Provider. The messages face is proxied
// natively to Anthropic with the account's OAuth token; the chat
// completions face rides the anthropic<->openai translation.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	access, err := c.accessToken(ctx, acct.AuthFile, accessLeeway)
	if err != nil {
		return nil, err
	}

	var upstreamBody []byte
	switch req.Face {
	case provider.FaceMessages:
		upstreamBody = req.Body
	case provider.FaceChatCompletions:
		upstreamBody, err = ChatToMessagesRequest(req.Model, req.Body)
	default:
		return nil, fmt.Errorf("claude: unsupported face %q", req.Face)
	}
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+messagesPath, bytes.NewReader(upstreamBody))
	if err != nil {
		return nil, err
	}
	clientBetas := req.Header.Get("Anthropic-Beta")
	if req.Face != provider.FaceMessages {
		clientBetas = "" // translated requests own their beta set
	}
	c.applyAPIHeaders(httpReq, access, clientBetas, req.Stream)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("claude: upstream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(body), Headers: resp.Header}
	}

	switch {
	case req.Face == provider.FaceMessages:
		// Native passthrough in both directions (SSE stays SSE).
		contentType := resp.Header.Get("Content-Type")
		if contentType == "" {
			if req.Stream {
				contentType = "text/event-stream"
			} else {
				contentType = "application/json"
			}
		}
		return &provider.Response{
			StatusCode:  http.StatusOK,
			ContentType: contentType,
			Body:        resp.Body,
			Header:      resp.Header,
		}, nil

	case req.Stream:
		pr, pw := io.Pipe()
		go func() {
			err := StreamMessagesToChat(resp.Body, pw, req.Model)
			resp.Body.Close()
			pw.CloseWithError(err)
		}()
		return &provider.Response{
			StatusCode:  http.StatusOK,
			ContentType: "text/event-stream",
			Body:        pr,
			Header:      resp.Header,
		}, nil

	default:
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("claude: read upstream: %w", err)
		}
		out, err := MessagesToChatCompletion(body, req.Model)
		if err != nil {
			return nil, err
		}
		return &provider.Response{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        io.NopCloser(bytes.NewReader(out)),
			Header:      resp.Header,
		}, nil
	}
}

// applyAPIHeaders sets the Anthropic wire headers on req. OAuth credentials
// authenticate as Bearer and must declare the oauth beta.
func (c *Client) applyAPIHeaders(req *http.Request, access, clientBetas string, stream bool) {
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("User-Agent", claudeUserAgent)
	req.Header.Set("x-app", "cli")
	betas := anthropicOAuthBeta
	if clientBetas != "" && !strings.Contains(clientBetas, anthropicOAuthBeta) {
		betas = clientBetas + "," + anthropicOAuthBeta
	} else if clientBetas != "" {
		betas = clientBetas
	}
	req.Header.Set("anthropic-beta", betas)
	req.Header.Set("Connection", "Keep-Alive")
}
