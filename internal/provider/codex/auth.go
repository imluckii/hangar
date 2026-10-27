package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

// Wire endpoints and identity for the codex CLI. Values are defaults; every
// one is overridable via config (tests point them at fakes).
const (
	defaultAuthBaseURL      = "https://auth.openai.com"
	defaultClientID         = "app_EMoamEEZ73f0CkXaXp7hrann"
	deviceUserCodePath      = "/api/accounts/deviceauth/usercode"
	deviceTokenPath         = "/api/accounts/deviceauth/token"
	deviceVerificationURL   = "https://auth.openai.com/codex/device"
	deviceExchangeRedirect  = "https://auth.openai.com/deviceauth/callback"
	tokenPath               = "/oauth/token"
	devicePollDefault       = 5 * time.Second
	deviceOverallTimeout    = 15 * time.Minute
	refreshTimeout          = 30 * time.Second
	accessLeeway            = 60 * time.Second // refresh this long before expiry
	backgroundRefreshMargin = 5 * time.Minute  // background refresher margin
)

// deviceUserCodeResponse is the first device-flow reply.
type deviceUserCodeResponse struct {
	DeviceAuthID string          `json:"device_auth_id"`
	UserCode     string          `json:"user_code"`
	UserCodeAlt  string          `json:"usercode"`
	Interval     json.RawMessage `json:"interval"`
}

// deviceTokenResponse arrives once the user approves the code.
type deviceTokenResponse struct {
	AuthorizationCode string `json:"authorization_code"`
	CodeVerifier      string `json:"code_verifier"`
}

// tokenEndpointResponse is the OAuth token reply (exchange and refresh).
type tokenEndpointResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
}

// deviceUserCode starts a device login: OpenAI issues a short code and an
// id to poll with.
func (c *Client) deviceUserCode(ctx context.Context) (*deviceUserCodeResponse, error) {
	body, err := json.Marshal(map[string]string{"client_id": c.clientID})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authBaseURL+deviceUserCodePath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	respBody, status, err := c.doRaw(req)
	if err != nil {
		return nil, fmt.Errorf("codex: device code request failed: %w", err)
	}
	if status != http.StatusOK {
		return nil, &provider.StatusError{Code: status, Body: string(respBody)}
	}
	var out deviceUserCodeResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("codex: device code response: %w", err)
	}
	return &out, nil
}

// pollDeviceToken polls until the user approves (2xx) or the context ends.
// 403/404 mean "not approved yet"; anything else is fatal.
func (c *Client) pollDeviceToken(ctx context.Context, deviceAuthID, userCode string, interval time.Duration, ui provider.LoginUI) (*deviceTokenResponse, error) {
	if interval <= 0 {
		interval = devicePollDefault
	}
	deadline := time.Now().Add(deviceOverallTimeout)
	announced := false
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("codex: device login timed out after %v", deviceOverallTimeout)
		}
		body, err := json.Marshal(map[string]string{
			"device_auth_id": deviceAuthID,
			"user_code":      userCode,
		})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authBaseURL+deviceTokenPath, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		respBody, status, err := c.doRaw(req)
		if err != nil {
			return nil, fmt.Errorf("codex: device poll failed: %w", err)
		}
		switch {
		case status >= 200 && status < 300:
			var out deviceTokenResponse
			if err := json.Unmarshal(respBody, &out); err != nil {
				return nil, fmt.Errorf("codex: device token response: %w", err)
			}
			return &out, nil
		case status == http.StatusForbidden || status == http.StatusNotFound:
			if !announced && ui != nil {
				ui.Progress("waiting for approval...")
				announced = true
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(interval):
				continue
			}
		default:
			return nil, &provider.StatusError{Code: status, Body: string(respBody)}
		}
	}
}

// exchangeCode trades the device-flow authorization code (plus its PKCE
// verifier, which OpenAI's device server generated) for OAuth tokens.
func (c *Client) exchangeCode(ctx context.Context, code, codeVerifier string) (*Token, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {c.clientID},
		"code":          {code},
		"redirect_uri":  {deviceExchangeRedirect},
		"code_verifier": {codeVerifier},
	}
	return c.tokenRequest(ctx, form)
}

// refreshTokens refreshes an access token. An invalid_grant is reported as an
// auth-classified error so the pool can cooldown + rebind.
func (c *Client) refreshTokens(ctx context.Context, refreshToken string) (*Token, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, fmt.Errorf("codex: refresh token is required")
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	form := url.Values{
		"client_id":     {c.clientID},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"scope":         {"openid profile email"},
	}
	tok, err := c.tokenRequest(ctx, form)
	if err != nil {
		return nil, err
	}
	// Rotation is optional; keep the old refresh token when absent.
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	return tok, nil
}

// tokenRequest posts an OAuth form to the token endpoint and builds a Token.
func (c *Client) tokenRequest(ctx context.Context, form url.Values) (*Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authBaseURL+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	body, status, err := c.doRaw(req)
	if err != nil {
		return nil, fmt.Errorf("codex: token endpoint: %w", err)
	}
	if status != http.StatusOK {
		return nil, &provider.StatusError{Code: status, Body: string(body)}
	}
	var tr tokenEndpointResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("codex: token response: %w", err)
	}
	if strings.TrimSpace(tr.AccessToken) == "" {
		return nil, fmt.Errorf("codex: token response missing access_token")
	}
	tok := &Token{
		IDToken:      tr.IDToken,
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
		LastRefresh:  time.Now(),
	}
	tok.AccountID, tok.Email, tok.PlanType = accountInfo(tr.IDToken)
	return tok, nil
}

// parsePollInterval accepts the interval field as string or number seconds.
func parsePollInterval(raw json.RawMessage) time.Duration {
	if len(raw) == 0 {
		return devicePollDefault
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return devicePollDefault
}

// doRaw executes req and returns the full body (bounded) with its status.
func (c *Client) doRaw(req *http.Request) ([]byte, int, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
