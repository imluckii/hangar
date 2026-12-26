package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	defaultBaseURL      = "https://chatgpt.com/backend-api/codex"
	defaultClientVer    = "0.177.3"
	defaultUserAgent    = "codex_cli_rs/0.159.0 (Mac OS 26.3.1; arm64) iTerm.app/3.6.9"
	defaultOriginator   = "codex_cli_rs"
	betaHeader          = "responses=experimental"
	accountIDHeader     = "chatgpt-account-id"
	responsesPath       = "/responses"
	modelsPath          = "/models"
	promptCacheHeader   = "prompt_cache_key"
	sessionHeader       = "Session-Id"
	modelsQueryParam    = "client_version"
	refreshRetryTimeout = 10 * time.Minute // background refresh cadence floor
)

// Client talks to the codex backend for one Hangar install. It is safe for
// concurrent use; token state per account is cached and refreshed under a
// per-account lock.
type Client struct {
	baseURL       string
	authBaseURL   string
	clientID      string
	clientVersion string
	dataDir       string
	httpClient    *http.Client

	// authLog throttles credential lifecycle WARN events per account.
	authLog provider.AuthEventLog

	mu       sync.Mutex
	sessions map[string]*session // keyed by absolute auth file path

	catMu   sync.Mutex
	catalog map[string]bool // model slugs this backend serves (live ∪ seed)
}

// seedCatalogSlugs bootstraps codex ownership before any catalog has been
// read (a fresh install's first request, with no persisted snapshot). The
// first live listing, or a snapshot restored at boot, replaces it: the
// seed is a bootstrap, never a claim a stale list keeps making.
var seedCatalogSlugs = []string{
	"codex-auto-review",
	"gpt-5.6-luna",
	"gpt-5.6-sol",
	"gpt-5.6-terra",
	"gpt-6-astra",
	"gpt-6-luna",
	"gpt-6-sol",
	"gpt-6.1-sol",
	"gpt-6.1-terra",
	"gpt-reserve",
}

// ServesModel reports whether the codex backend catalog lists a model
// slug: the most recent listing seen (live or restored), else the seed
// list above. Routing uses it to keep models both codex and the
// opencode-go gateway serve on the codex pool; it never dials upstream.
func (c *Client) ServesModel(model string) bool {
	if model == "" {
		return false
	}
	c.catMu.Lock()
	set := c.catalog
	c.catMu.Unlock()
	if set != nil {
		return set[model]
	}
	for _, s := range seedCatalogSlugs {
		if s == model {
			return true
		}
	}
	return false
}

// RestoreCatalog installs a persisted last-good listing as the ownership
// set until the next live read replaces it. The server calls it at boot so
// a restart against an unreadable backend keeps routing on the catalog it
// last served instead of the built-in seed.
func (c *Client) RestoreCatalog(slugs []string) { c.rememberCatalog(slugs) }

// rememberCatalog replaces the cached ownership set with one live listing.
// Once any listing has been seen the set is exactly that listing: the
// seed stops adding ids the backend does not serve, and a later listing
// supersedes an earlier one. An empty answer keeps the previous set (the
// backend gates its catalog by client_version and returns [] for a version
// it does not know; that is not a catalog).
func (c *Client) rememberCatalog(slugs []string) {
	if len(slugs) == 0 {
		return
	}
	set := make(map[string]bool, len(slugs))
	for _, s := range slugs {
		set[s] = true
	}
	c.catMu.Lock()
	c.catalog = set
	c.catMu.Unlock()
}

type session struct {
	mu         sync.Mutex
	token      *Token
	diskDigest [32]byte
	hasDigest  bool
}

// New builds a codex client from config settings.
func New(settings config.CodexSettings, dataDir string) *Client {
	if settings.BaseURL == "" {
		settings.BaseURL = defaultBaseURL
	}
	if settings.AuthBaseURL == "" {
		settings.AuthBaseURL = defaultAuthBaseURL
	}
	if settings.ClientID == "" {
		settings.ClientID = defaultClientID
	}
	if settings.ClientVersion == "" {
		settings.ClientVersion = defaultClientVer
	}
	return &Client{
		baseURL:       strings.TrimSuffix(settings.BaseURL, "/"),
		authBaseURL:   strings.TrimSuffix(settings.AuthBaseURL, "/"),
		clientID:      settings.ClientID,
		clientVersion: settings.ClientVersion,
		dataDir:       dataDir,
		httpClient:    provider.NewHTTPClient(), // streaming: no overall timeout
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

// InvalidateCredentials drops any cached in-memory token for authFile and
// re-arms credential error throttling so the next request reloads from disk.
// Implements provider.CredentialInvalidator.
func (c *Client) InvalidateCredentials(authFile string) {
	if strings.TrimSpace(authFile) == "" {
		return
	}
	s := c.sess(authFile)
	s.mu.Lock()
	s.token = nil
	s.hasDigest = false
	s.mu.Unlock()
	c.authLog.Cleared(provider.AccountIDFromAuthFile(authFile), provider.AuthRefreshFailed, provider.AuthPersistFailed)
}

var _ provider.CredentialInvalidator = (*Client)(nil)

// accessToken returns a usable access token and account id, loading from the
// auth file and refreshing (and persisting) when near expiry. Concurrent
// callers for the same account share one refresh.
func (c *Client) accessToken(ctx context.Context, authFile string) (token, accountID string, err error) {
	return c.accessTokenMargin(ctx, authFile, accessLeeway)
}

// accessTokenMargin is accessToken with a caller-chosen refresh margin; the
// background refresher refreshes earlier than the request path.
func (c *Client) accessTokenMargin(ctx context.Context, authFile string, leeway time.Duration) (token, accountID string, err error) {
	s := c.sess(authFile)
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check the auth file on disk so credentials rewritten by an in-panel
	// re-auth or an out-of-process `hangar login` take effect without a
	// restart. When a previous refresh succeeded in memory but failed to
	// persist (read-only disk), the file bytes still match s.diskDigest so
	// the refreshed in-memory token is kept.
	raw, err := os.ReadFile(authFile)
	if err != nil {
		s.token = nil
		s.hasDigest = false
		return "", "", fmt.Errorf("codex: load credentials: %w", err)
	}
	digest := sha256.Sum256(raw)
	if s.token == nil || !s.hasDigest || digest != s.diskDigest {
		tok, err := parseToken(authFile, raw)
		if err != nil {
			return "", "", fmt.Errorf("codex: load credentials: %w", err)
		}
		if s.hasDigest && digest != s.diskDigest {
			accountID := provider.AccountIDFromAuthFile(authFile)
			c.authLog.Cleared(accountID, provider.AuthRefreshFailed, provider.AuthPersistFailed)
		}
		s.token = tok
		s.diskDigest = digest
		s.hasDigest = true
	}
	if s.token.Expired(leeway) {
		accountID := provider.AccountIDFromAuthFile(authFile)
		tok, err := c.refreshTokens(ctx, s.token.RefreshToken)
		if err != nil {
			c.authLog.Failed(nil, "codex", accountID, provider.AuthRefreshFailed, provider.AuthRefreshErrCode)
			return "", "", fmt.Errorf("codex: refresh: %w", err)
		}
		c.authLog.Cleared(accountID, provider.AuthRefreshFailed)
		if tok.AccountID == "" {
			tok.AccountID = s.token.AccountID
		}
		if tok.Email == "" {
			tok.Email = s.token.Email
		}
		s.token = tok
		// Persist failure is non-fatal: the refresh already succeeded and the
		// in-memory token is good; the next refresh retries the write. The
		// failure is still logged (throttled) so a read-only data dir or a
		// full disk cannot hide (LOG-19).
		if newDigest, err := saveTokenWithDigest(authFile, tok); err != nil {
			c.authLog.Failed(nil, "codex", accountID, provider.AuthPersistFailed, provider.AuthWriteErrorCode)
		} else {
			s.diskDigest = newDigest
			s.hasDigest = true
			c.authLog.Cleared(accountID, provider.AuthPersistFailed)
		}
	}
	return s.token.AccessToken, s.token.AccountID, nil
}

// Name implements provider.Provider.
func (c *Client) Name() string { return "codex" }

// AccessToken implements provider.TokenSource: a usable bearer token plus
// the chatgpt account id, through the shared per-account session cache
// (load, refresh and persist included).
func (c *Client) AccessToken(ctx context.Context, acct provider.Account) (string, string, error) {
	return c.accessToken(ctx, acct.AuthFile)
}

// Login runs the device-code flow: prints the verification URL + code via ui,
// polls until the human approves, exchanges tokens and persists them under
// dataDir. It never enters any code itself.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	userCode, err := c.deviceUserCode(ctx)
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(userCode.UserCode)
	if code == "" {
		code = strings.TrimSpace(userCode.UserCodeAlt)
	}
	deviceAuthID := strings.TrimSpace(userCode.DeviceAuthID)
	if code == "" || deviceAuthID == "" {
		return nil, fmt.Errorf("codex: device flow response missing user_code/device_auth_id")
	}

	if err := ui.DeviceCode(deviceVerificationURL, code); err != nil {
		return nil, err
	}

	approval, err := c.pollDeviceToken(ctx, deviceAuthID, code, parsePollInterval(userCode.Interval), ui)
	if err != nil {
		return nil, err
	}
	authCode := strings.TrimSpace(approval.AuthorizationCode)
	verifier := strings.TrimSpace(approval.CodeVerifier)
	if authCode == "" || verifier == "" {
		return nil, fmt.Errorf("codex: device approval missing authorization_code/code_verifier")
	}

	tok, err := c.exchangeCode(ctx, authCode, verifier)
	if err != nil {
		return nil, err
	}

	derivedID := accountSlug(tok.Email, tok.AccountID)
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
			existingSubject = existing.AccountID
		}
		if err := provider.VerifyReauthIdentity("codex", opts.AccountID, derivedID, existingEmail, existingSubject, tok.Email, tok.AccountID); err != nil {
			return nil, err
		}
		id = opts.AccountID
		authFile = targetFile
	}
	digest, err := saveTokenWithDigest(authFile, tok)
	if err != nil {
		return nil, fmt.Errorf("codex: persist credentials: %w", err)
	}
	// Replace any cached in-memory session right away so concurrent/next calls
	// use the refreshed credential immediately.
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
		Provider: "codex",
		ID:       id,
		Label:    label,
		AuthFile: authFile,
		Email:    tok.Email,
		PlanType: tok.PlanType,
	}, nil
}

// accountSlug builds a stable filesystem-safe account id.
func accountSlug(email, accountID string) string {
	if email != "" {
		local := email
		if i := strings.Index(local, "@"); i > 0 {
			local = local[:i]
		}
		return "codex-" + sanitizeSlug(local)
	}
	if accountID != "" {
		sum := sha256.Sum256([]byte(accountID))
		return "codex-" + hex.EncodeToString(sum[:])[:8]
	}
	return "codex-" + fmt.Sprintf("%d", time.Now().UnixNano())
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

// Refresh implements provider.Provider. The background refresher calls this
// periodically; it acts well before expiry (5 minute margin).
func (c *Client) Refresh(ctx context.Context, acct provider.Account) error {
	_, _, err := c.accessTokenMargin(ctx, acct.AuthFile, backgroundRefreshMargin)
	return err
}

// Model is one catalog entry from the codex backend.
type Model struct {
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
	Raw        []byte `json:"-"`
}

// Models implements provider.Provider: GET /models?client_version=...
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	resp, err := c.ListModels(ctx, acct, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	out, err := provider.CatalogModels(body, "models", "slug")
	if err != nil {
		return nil, err
	}
	slugs := make([]string, 0, len(out))
	for _, m := range out {
		slugs = append(slugs, m.ID)
	}
	c.rememberCatalog(slugs)
	return out, nil
}

// ListModels relays the native catalog, including query negotiation and headers.
func (c *Client) ListModels(ctx context.Context, acct provider.Account, query string, header http.Header) (*provider.Response, error) {
	access, accountID, err := c.accessToken(ctx, acct.AuthFile)
	if err != nil {
		return nil, err
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	if !values.Has(modelsQueryParam) {
		values.Set(modelsQueryParam, c.clientVersion)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath+"?"+values.Encode(), nil)
	if err != nil {
		return nil, err
	}
	c.applyUpstreamHeaders(req, access, accountID, false, header)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	return provider.HTTPResponse(resp)
}

func (c *Client) ModelUnavailable(_ context.Context, _ provider.Account, model string) error {
	message := fmt.Sprintf("The '%s' model is not supported when using Codex with a ChatGPT account.", model)
	body, _ := json.Marshal(struct {
		Detail string `json:"detail"`
		Error  any    `json:"error"`
	}{message, struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}{"invalid_request_error", "model_not_found", message}})
	return &provider.StatusError{Code: 400, Body: string(body), Headers: http.Header{"Content-Type": {"application/json"}}}
}

// Execute implements provider.Provider: translate the client request to the
// codex responses wire, POST it, and translate the SSE reply back to the
// client's face. Native Responses calls pass through unchanged. Compatibility
// faces translate SSE or aggregate it into a non-streaming document.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	access, accountID, err := c.accessToken(ctx, acct.AuthFile)
	if err != nil {
		return nil, err
	}

	var upstreamBody []byte
	switch req.Face {
	case provider.FaceChatCompletions:
		upstreamBody, err = translateChatRequest(req.Model, req.Body)
	case provider.FaceResponses:
		upstreamBody = req.Body
	case provider.FaceMessages:
		upstreamBody, err = translateMessagesRequest(req.Model, req.Body)
	default:
		return nil, fmt.Errorf("codex: unsupported face %q", req.Face)
	}
	if err != nil {
		return nil, err
	}

	url := c.baseURL + responsesPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upstreamBody))
	if err != nil {
		return nil, err
	}
	c.applyUpstreamHeaders(httpReq, access, accountID, true, req.Header)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("codex: upstream: %w", err)
	}
	if req.Face == provider.FaceResponses {
		out, err := provider.HTTPResponse(resp)
		if out != nil {
			out.RateLimits = rateLimitsFromHeaders(resp.Header)
			out.Stream = req.Stream
		}
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		_, err := provider.HTTPResponse(resp)
		return nil, err
	}

	// The usage-window headers ride the 200 response head, before any body
	// byte streams; capture them now for the panel's per-account limit bars.
	limits := rateLimitsFromHeaders(resp.Header)

	if req.Stream {
		// Incremental pass-through / per-event translation to the client.
		pr, pw := io.Pipe()
		go func() {
			var err error
			switch req.Face {
			case provider.FaceMessages:
				err = streamMessages(resp.Body, pw, req.Model)
			default:
				err = streamChat(resp.Body, pw, req.Model)
			}
			resp.Body.Close()
			pw.CloseWithError(err)
		}()
		return &provider.Response{
			StatusCode:  http.StatusOK,
			ContentType: "text/event-stream",
			Body:        pr,
			RateLimits:  limits,
			Header:      resp.Header,
		}, nil
	}

	// Non-stream client: the backend streamed regardless; fold to one doc.
	agg, err := aggregateChat(resp.Body, req.Model)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}

	if req.Face == provider.FaceMessages {
		// Anthropic reply built from the folded chat completion.
		out, err := messagesJSON(agg, req.Model)
		if err != nil {
			return nil, err
		}
		out.RateLimits = limits
		out.Header = resp.Header
		return out, nil
	}

	out, err := chatCompletionDoc(agg)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &provider.Response{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        io.NopCloser(bytes.NewReader(body)),
		RateLimits:  limits,
		Header:      resp.Header,
	}, nil
}

// applyUpstreamHeaders sets the codex wire headers on req.
func (c *Client) applyUpstreamHeaders(req *http.Request, access, accountID string, stream bool, clientHeader http.Header) {
	provider.CopyRequestHeaders(req.Header, clientHeader)
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/event-stream")
	}
	req.Header.Set("Authorization", "Bearer "+access)
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", defaultUserAgent)
	}
	if req.Header.Get("Originator") == "" {
		req.Header.Set("Originator", defaultOriginator)
	}
	if req.Header.Get("OpenAI-Beta") == "" {
		req.Header.Set("OpenAI-Beta", betaHeader)
	}
	if accountID != "" {
		req.Header.Set(accountIDHeader, accountID)
	}
	if v := clientHeader.Get("Session-Id"); v != "" {
		req.Header.Set(sessionHeader, v)
	}
	req.Header.Set("Connection", "Keep-Alive")
}
