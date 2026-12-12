package claude

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// OAuth wire constants for the claude.ai login. The client id and redirect
// URI are the claude CLI's public OAuth application values; every endpoint
// is overridable via config (tests point them at fakes).
const (
	oauthScope         = "user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload"
	loginTimeout       = 15 * time.Minute
	callbackDeadline   = 30 * time.Second // graceful callback-server shutdown
	refreshTimeout     = 30 * time.Second
	accessLeeway       = 60 * time.Second // refresh this long before expiry
	backgroundMargin   = 5 * time.Minute  // background refresher margin
	maxCallbackBody    = 1 << 20
	stateMismatchError = "state mismatch on OAuth callback"
)

// pkcePair is an RFC 7636 verifier/challenge pair.
type pkcePair struct {
	Verifier  string
	Challenge string
}

func newPKCE() (*pkcePair, error) {
	buf := make([]byte, 96)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("claude: pkce: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	return &pkcePair{Verifier: verifier, Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

func randomState() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("claude: state: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// authorizeURL builds the claude.ai OAuth authorize link the human opens.
func (c *Client) authorizeURL(state string, pkce *pkcePair) string {
	params := url.Values{
		"code":                  {"true"},
		"client_id":             {c.clientID},
		"response_type":         {"code"},
		"redirect_uri":          {c.redirectURI},
		"scope":                 {oauthScope},
		"code_challenge":        {pkce.Challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
	}
	return c.authorizeBase + "?" + params.Encode()
}

// callbackResult is what the local callback server captured.
type callbackResult struct {
	code  string
	state string
	err   string
}

// callbackServer listens on the redirect URI's port for the OAuth callback.
type callbackServer struct {
	ln     net.Listener
	srv    *http.Server
	result chan callbackResult
}

// startCallbackServer binds the redirect URI's host:port and serves /callback.
func startCallbackServer(redirectURI string) (*callbackServer, error) {
	u, err := url.Parse(redirectURI)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("claude: invalid redirect_uri %q", redirectURI)
	}
	ln, err := net.Listen("tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("claude: cannot listen on %s for the OAuth callback (is another login running?): %w", u.Host, err)
	}

	cs := &callbackServer{ln: ln, result: make(chan callbackResult, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc(u.Path, cs.handle)
	mux.HandleFunc("/", cs.handle)
	cs.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: callbackDeadline,
	}
	go func() { _ = cs.srv.Serve(ln) }()
	return cs, nil
}

func (cs *callbackServer) handle(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res := callbackResult{
		code:  q.Get("code"),
		state: q.Get("state"),
		err:   q.Get("error"),
	}
	select {
	case cs.result <- res:
	default:
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if res.err != "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "<html><body><h3>Authorization failed</h3><p>You can close this tab and retry the login.</p></body></html>")
		return
	}
	_, _ = io.WriteString(w, "<html><body><h3>Authorized ✔</h3><p>Hangar received the code. You can close this tab.</p></body></html>")
}

// wait blocks for the callback, the context, or the overall login timeout.
func (cs *callbackServer) wait(ctx context.Context) (callbackResult, error) {
	select {
	case res := <-cs.result:
		return res, nil
	case <-ctx.Done():
		return callbackResult{}, ctx.Err()
	case <-time.After(loginTimeout):
		return callbackResult{}, fmt.Errorf("claude: login timed out after %v", loginTimeout)
	}
}

func (cs *callbackServer) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
	defer cancel()
	_ = cs.srv.Shutdown(ctx)
}

// tokenResponse is the OAuth token endpoint reply.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Organization struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
	} `json:"organization"`
	Account struct {
		UUID         string `json:"uuid"`
		EmailAddress string `json:"email_address"`
	} `json:"account"`
}

// oauthProfile is the account identity from /api/oauth/profile.
type oauthProfile struct {
	Account struct {
		UUID  string `json:"uuid"`
		Email string `json:"email"`
	} `json:"account"`
	Organization struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
	} `json:"organization"`
}

// postTokenJSON posts a JSON body to the OAuth token endpoint.
func (c *Client) postTokenJSON(ctx context.Context, body any) (*tokenResponse, []byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(string(payload)))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", claudeUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("claude: token endpoint: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCallbackBody))
	if err != nil {
		return nil, nil, fmt.Errorf("claude: token endpoint: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, raw, &provider.StatusError{Code: resp.StatusCode, Body: string(raw)}
	}
	var tr tokenResponse
	if err := json.Unmarshal(raw, &tr); err != nil {
		return nil, raw, fmt.Errorf("claude: token response: %w", err)
	}
	return &tr, raw, nil
}

// exchangeCode trades the authorization code (plus PKCE verifier and state)
// for OAuth tokens.
func (c *Client) exchangeCode(ctx context.Context, code, state, verifier string) (*tokenResponse, error) {
	tr, _, err := c.postTokenJSON(ctx, map[string]any{
		"grant_type":    "authorization_code",
		"code":          code,
		"redirect_uri":  c.redirectURI,
		"client_id":     c.clientID,
		"code_verifier": verifier,
		"state":         state,
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(tr.AccessToken) == "" {
		return nil, fmt.Errorf("claude: token response missing access_token")
	}
	return tr, nil
}

// refreshTokens refreshes an access token; the old refresh token survives
// when the endpoint does not rotate it.
func (c *Client) refreshTokens(ctx context.Context, refreshToken string) (*Token, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, fmt.Errorf("claude: refresh token is required")
	}
	tr, _, err := c.postTokenJSON(ctx, map[string]any{
		"client_id":     c.clientID,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
		"scope":         oauthScope,
	})
	if err != nil {
		return nil, err
	}
	tok := &Token{
		AccessToken:      tr.AccessToken,
		RefreshToken:     tr.RefreshToken,
		Email:            tr.Account.EmailAddress,
		AccountUUID:      tr.Account.UUID,
		OrganizationUUID: tr.Organization.UUID,
		OrganizationName: tr.Organization.Name,
		ExpiresAt:        time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
		LastRefresh:      time.Now(),
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	// The profile lookup keeps labels current (email/org can move); failure
	// is non-fatal — the tokens are already good.
	if profile, err := c.fetchProfile(ctx, tok.AccessToken); err == nil {
		if profile.Account.UUID != "" {
			tok.AccountUUID = profile.Account.UUID
		}
		if profile.Account.Email != "" {
			tok.Email = profile.Account.Email
		}
		if profile.Organization.UUID != "" {
			tok.OrganizationUUID = profile.Organization.UUID
		}
		if profile.Organization.Name != "" {
			tok.OrganizationName = profile.Organization.Name
		}
	}
	return tok, nil
}

// fetchProfile retrieves the account identity for an access token.
func (c *Client) fetchProfile(ctx context.Context, accessToken string) (*oauthProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/oauth/profile", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", claudeUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("claude: profile: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCallbackBody))
	if err != nil {
		return nil, fmt.Errorf("claude: profile: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &provider.StatusError{Code: resp.StatusCode, Body: string(body)}
	}
	var profile oauthProfile
	if err := json.Unmarshal(body, &profile); err != nil {
		return nil, fmt.Errorf("claude: profile response: %w", err)
	}
	return &profile, nil
}

// Login runs the claude.ai OAuth flow: build the authorize URL with PKCE,
// surface it via ui, run a local callback listener on the redirect port,
// exchange the code for tokens and persist them under the data dir. The
// human does all approving in their browser; hangar never enters anything.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	pkce, err := newPKCE()
	if err != nil {
		return nil, err
	}
	state, err := randomState()
	if err != nil {
		return nil, err
	}

	cs, err := startCallbackServer(c.redirectURI)
	if err != nil {
		return nil, err
	}
	defer cs.stop()

	if err := ui.DeviceCode(c.authorizeURL(state, pkce), ""); err != nil {
		return nil, err
	}
	ui.Progress("waiting for authorization (Ctrl-C to cancel)...")

	res, err := cs.wait(ctx)
	if err != nil {
		return nil, err
	}
	if res.err != "" {
		return nil, fmt.Errorf("claude: authorization failed: %s", res.err)
	}
	if res.code == "" {
		return nil, errors.New("claude: callback carried no authorization code")
	}
	if res.state != state {
		return nil, fmt.Errorf("claude: %s", stateMismatchError)
	}

	tr, err := c.exchangeCode(ctx, res.code, state, pkce.Verifier)
	if err != nil {
		return nil, err
	}

	tok := &Token{
		AccessToken:      tr.AccessToken,
		RefreshToken:     tr.RefreshToken,
		Email:            tr.Account.EmailAddress,
		AccountUUID:      tr.Account.UUID,
		OrganizationUUID: tr.Organization.UUID,
		OrganizationName: tr.Organization.Name,
		ExpiresAt:        time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
		LastRefresh:      time.Now(),
	}
	if profile, err := c.fetchProfile(ctx, tok.AccessToken); err == nil {
		if profile.Account.UUID != "" {
			tok.AccountUUID = profile.Account.UUID
		}
		if profile.Account.Email != "" {
			tok.Email = profile.Account.Email
		}
		if profile.Organization.UUID != "" {
			tok.OrganizationUUID = profile.Organization.UUID
		}
		if profile.Organization.Name != "" {
			tok.OrganizationName = profile.Organization.Name
		}
	}
	tok.PlanType = c.probePlan(ctx, tok.AccessToken)

	derivedID := accountSlug(tok.Email, tok.AccountUUID)
	id := derivedID
	authFile := filepath.Join(c.dataDir, id+".json")
	if opts.AccountID != "" {
		targetFile := opts.AuthFile
		if targetFile == "" {
			targetFile = filepath.Join(c.dataDir, opts.AccountID+".json")
		}
		var existingEmail, existingSubject string
		if existing, err := LoadToken(targetFile); err == nil {
			existingEmail = existing.Email
			existingSubject = existing.AccountUUID
		}
		if err := provider.VerifyReauthIdentity("claude", opts.AccountID, derivedID, existingEmail, existingSubject, tok.Email, tok.AccountUUID); err != nil {
			return nil, err
		}
		id = opts.AccountID
		authFile = targetFile
	}
	digest, err := saveTokenWithDigest(authFile, tok)
	if err != nil {
		return nil, fmt.Errorf("claude: persist credentials: %w", err)
	}
	s := c.sess(authFile)
	s.mu.Lock()
	s.token = tok
	s.diskDigest = digest
	s.hasDigest = true
	s.mu.Unlock()
	c.authLog.Cleared(provider.AccountIDFromAuthFile(authFile), provider.AuthRefreshFailed, provider.AuthPersistFailed)

	label := opts.Label
	if label == "" {
		label = tok.Email
	}
	if label == "" {
		label = id
	}
	return &provider.LoginResult{
		Provider: "claude",
		ID:       id,
		Label:    label,
		AuthFile: authFile,
		Email:    tok.Email,
		PlanType: tok.PlanType,
	}, nil
}
