package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/provider"
)

const (
	deviceCodePath = "/oauth2/device/code"
	tokenPath      = "/oauth2/token"
)

// tokenResponse is the OAuth token reply for both the refresh and the
// device-code grant.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

// oauthError is the RFC 6749 error body, also used by device polling.
type oauthError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// deviceCodeResponse starts an RFC 8628 device login.
type deviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// refreshCredential trades a refresh token for a fresh access token. An
// invalid_grant arrives as a 400 StatusError, which provider.Classify puts
// in the auth class so the pool cools the account and asks for a re-login.
func (c *Client) refreshCredential(ctx context.Context, cred *Credential) (*Credential, error) {
	if strings.TrimSpace(cred.RefreshToken) == "" {
		return nil, fmt.Errorf("grok: refresh token is required")
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	issuer := strings.TrimSuffix(cred.Issuer, "/")
	if issuer == "" {
		issuer = c.authURL
	}
	clientID := cred.ClientID
	if clientID == "" {
		clientID = c.clientID
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {cred.RefreshToken},
	}
	tok, err := c.tokenRequest(ctx, issuer, form)
	if err != nil {
		return nil, fmt.Errorf("grok: refresh: %w", err)
	}
	return mergeToken(cred, tok, issuer, clientID), nil
}

// mergeToken folds a token response into the stored credential. Rotation
// is optional: an empty refresh_token in the reply keeps the old one.
func mergeToken(base *Credential, tok *tokenResponse, issuer, clientID string) *Credential {
	out := *base
	out.Key = strings.TrimSpace(tok.AccessToken)
	if strings.TrimSpace(tok.RefreshToken) != "" {
		out.RefreshToken = strings.TrimSpace(tok.RefreshToken)
	}
	out.ExpiresAt = expiryFrom(tok.ExpiresIn)
	out.Issuer = strings.TrimSuffix(issuer, "/")
	out.ClientID = clientID
	if tok.IDToken != "" {
		if claims := parseIDToken(tok.IDToken); claims != nil {
			if claims.Email != "" {
				out.Email = claims.Email
			}
			if claims.Subject != "" {
				out.UserID = claims.Subject
			}
		}
	}
	return &out
}

// expiryFrom turns expires_in into an absolute time. A reply without the
// field gets a conservative 30 minute lifetime.
func expiryFrom(seconds int) time.Time {
	if seconds <= 0 {
		seconds = 30 * 60
	}
	return time.Now().Add(time.Duration(seconds) * time.Second)
}

// tokenRequest posts an OAuth form and parses the token reply.
func (c *Client) tokenRequest(ctx context.Context, issuer string, form url.Values) (*tokenResponse, error) {
	body, status, err := c.postForm(ctx, issuer, tokenPath, form)
	if err != nil {
		return nil, fmt.Errorf("grok: token endpoint: %w", err)
	}
	if status != http.StatusOK {
		return nil, &provider.StatusError{Code: status, Body: string(body)}
	}
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, fmt.Errorf("grok: token response: %w", err)
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return nil, fmt.Errorf("grok: token response missing access_token")
	}
	return &tok, nil
}

// postForm posts a form body and returns the raw reply with its status.
func (c *Client) postForm(ctx context.Context, issuer, path string, form url.Values) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(issuer, "/")+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return c.doRaw(req)
}

// Login reuses an existing CLI login when the auth store already holds a
// usable credential, and falls back to the device-code flow when it does
// not. The device grant writes the same store key the CLI uses, so both
// keep sharing one session.
func (c *Client) loginDevice(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	// The wizard (NoReuse) always gets a fresh device flow: returning an
	// existing credential here ends the session without ever showing a
	// code, which the panel reads as a failed login. The CLI keeps the
	// reuse so an already-logged-in box re-logins as a no-op.
	if !opts.NoReuse {
		if cred, err := c.credential(ctx, c.authFile, 0); err == nil {
			return c.loginResult(cred, opts), nil
		}
	}

	code, err := c.deviceCode(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(code.DeviceCode) == "" || strings.TrimSpace(code.UserCode) == "" {
		return nil, fmt.Errorf("grok: device flow response missing device_code/user_code")
	}
	if err := ui.DeviceCode(code.VerificationURI, code.UserCode); err != nil {
		return nil, err
	}

	tok, err := c.pollDeviceToken(ctx, code, ui)
	if err != nil {
		return nil, err
	}
	issuer := strings.TrimSuffix(c.authURL, "/")
	cred := &Credential{
		StoreKey:     StoreKey(issuer, c.clientID),
		Key:          strings.TrimSpace(tok.AccessToken),
		RefreshToken: strings.TrimSpace(tok.RefreshToken),
		ExpiresAt:    expiryFrom(tok.ExpiresIn),
		Issuer:       issuer,
		ClientID:     c.clientID,
	}
	if tok.IDToken != "" {
		if claims := parseIDToken(tok.IDToken); claims != nil {
			cred.Email = claims.Email
			cred.UserID = claims.Subject
		}
	}
	targetFile := c.authFile
	if opts.AccountID != "" {
		if strings.TrimSpace(opts.AuthFile) != "" {
			targetFile = opts.AuthFile
		}
		var existingEmail, existingSubject string
		if doc, err := readAuthDoc(targetFile); err == nil {
			if _, raw, err := doc.selectEntry(c.authURL, c.clientID); err == nil {
				existingEmail = credentialField(raw, "email")
				existingSubject = credentialField(raw, "user_id")
			}
		}
		derivedID := accountID(cred.Email, cred.UserID)
		if err := provider.VerifyReauthIdentity(ProviderName, opts.AccountID, derivedID, existingEmail, existingSubject, cred.Email, cred.UserID); err != nil {
			return nil, err
		}
		if cred.Email == "" {
			cred.Email = existingEmail
		}
		if cred.UserID == "" {
			cred.UserID = existingSubject
		}
	}
	if err := c.saveCredentialTo(targetFile, cred); err != nil {
		return nil, fmt.Errorf("grok: persist credentials: %w", err)
	}
	c.InvalidateCredentials(targetFile)
	return c.loginResultAt(cred, targetFile, opts), nil
}

// deviceCode asks the issuer for a short user code and the device id to
// poll with.
func (c *Client) deviceCode(ctx context.Context) (*deviceCodeResponse, error) {
	form := url.Values{
		"client_id": {c.clientID},
		"scope":     {deviceScope},
	}
	body, status, err := c.postForm(ctx, c.authURL, deviceCodePath, form)
	if err != nil {
		return nil, fmt.Errorf("grok: device code request failed: %w", err)
	}
	if status != http.StatusOK {
		return nil, &provider.StatusError{Code: status, Body: string(body)}
	}
	var out deviceCodeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("grok: device code response: %w", err)
	}
	return &out, nil
}

// pollDeviceToken polls the token endpoint until the human approves the
// code. authorization_pending keeps waiting, slow_down widens the interval,
// and every other OAuth error is fatal.
func (c *Client) pollDeviceToken(ctx context.Context, code *deviceCodeResponse, ui provider.LoginUI) (*tokenResponse, error) {
	interval := time.Duration(code.Interval) * time.Second
	if interval <= 0 {
		interval = devicePollDefault
	}
	deadline := time.Now().Add(deviceOverallTimeout)
	if code.ExpiresIn > 0 {
		expires := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
		if expires.Before(deadline) {
			deadline = expires
		}
	}
	announced := false

	for {
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("grok: device login timed out")
		}
		form := url.Values{
			"grant_type":  {deviceGrant},
			"client_id":   {c.clientID},
			"device_code": {code.DeviceCode},
		}
		body, status, err := c.postForm(ctx, c.authURL, tokenPath, form)
		if err != nil {
			return nil, fmt.Errorf("grok: device poll failed: %w", err)
		}
		if status == http.StatusOK {
			var tok tokenResponse
			if err := json.Unmarshal(body, &tok); err != nil {
				return nil, fmt.Errorf("grok: device token response: %w", err)
			}
			if strings.TrimSpace(tok.AccessToken) == "" {
				return nil, fmt.Errorf("grok: device token response missing access_token")
			}
			return &tok, nil
		}

		var oe oauthError
		_ = json.Unmarshal(body, &oe)
		switch oe.Error {
		case "authorization_pending":
			if !announced && ui != nil {
				ui.Progress("waiting for approval...")
				announced = true
			}
		case "slow_down":
			interval += 5 * time.Second
		default:
			return nil, &provider.StatusError{Code: status, Body: string(body)}
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}
