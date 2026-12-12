package opencodego

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	// ProviderName is the provider identifier everywhere: config value,
	// account ids, labels, headers, CLI.
	ProviderName = "opencode-go"

	// defaultBaseURL is opencode's Go gateway (OpenAI-compatible).
	defaultBaseURL = "https://opencode.ai/zen/v1"

	chatPath   = "/chat/completions"
	modelsPath = "/models"

	// apiKeyEnv feeds `hangar login opencode-go` without a prompt.
	apiKeyEnv = "OPENCODE_GO_API_KEY"

	// clientSessionHeader is what opencode clients may send; its value
	// rides upstream as x-opencode-session (the gateway requires one).
	clientSessionHeader   = "X-OpenCode-Session"
	upstreamSessionHeader = "x-opencode-session"
)

// Client talks to the opencode-go gateway for one Hangar install. It is
// safe for concurrent use; the only shared state is the model catalog
// cache of native /models listings.
type Client struct {
	baseURL    string
	zenBaseURL string // pay-per-token gate; empty = not configured
	zenIDs     map[string]bool
	dataDir    string
	httpClient *http.Client

	mu     sync.Mutex
	cat    *catalog
	catAt  time.Time
	catErr error
	zenCat *catalog
	zenAt  time.Time
	zenErr error
}

// New builds an opencode-go client from config settings. Configured Zen
// ids are taken from Zen's native catalog and routed to Zen
// when the Go gateway does not also serve them.
func New(settings config.OpencodeGoSettings, dataDir string) *Client {
	if settings.BaseURL == "" {
		settings.BaseURL = defaultBaseURL
	}
	c := &Client{
		baseURL:    strings.TrimSuffix(settings.BaseURL, "/"),
		dataDir:    dataDir,
		httpClient: provider.NewHTTPClient(), // streaming: no overall timeout
	}
	zenBase := strings.TrimSuffix(strings.TrimSpace(settings.ZenBaseURL), "/")
	if zenBase != "" && len(settings.ZenModels) > 0 {
		c.zenBaseURL = zenBase
		c.zenIDs = make(map[string]bool, len(settings.ZenModels))
		for _, id := range settings.ZenModels {
			id = strings.TrimSpace(id)
			if id == "" || c.zenIDs[id] {
				continue
			}
			c.zenIDs[id] = true
		}
	}
	return c
}

// Name implements provider.Provider.
func (c *Client) Name() string { return ProviderName }

// Login runs the non-interactive key login: the API key comes from the
// OPENCODE_GO_API_KEY environment variable or stdin (paste prompt via
// ui.Progress). Keys are validated cheaply — the gateway's /models must
// parse — before anything is persisted. Callers that already hold the
// key (CLI --api-key flag) use LoginWithKey directly.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	key := strings.TrimSpace(os.Getenv(apiKeyEnv))
	if key == "" {
		ui.Progress("paste the opencode-go API key (starts with oc_sk_):")
		line, err := readStdinLine()
		if err != nil {
			return nil, fmt.Errorf("opencode-go: read key: %w", err)
		}
		key = strings.TrimSpace(line)
	}
	if key == "" {
		return nil, fmt.Errorf("opencode-go: no API key provided (set %s, pass --api-key, or paste one)", apiKeyEnv)
	}
	return c.LoginWithKey(ctx, ui, key, opts)
}

// LoginWithKey validates and persists a caller-supplied API key.
func (c *Client) LoginWithKey(ctx context.Context, ui provider.LoginUI, apiKey string, opts provider.LoginOptions) (*provider.LoginResult, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, fmt.Errorf("opencode-go: empty API key")
	}
	ui.Progress("checking the key against the opencode-go gateway...")
	if _, err := c.fetchCatalog(ctx); err != nil {
		return nil, fmt.Errorf("opencode-go: key check failed (%s unreachable): %w", c.baseURL, err)
	}

	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = ProviderName
	}
	id := accountID(label)
	authFile := filepath.Join(c.dataDir, id+".json")
	if opts.AccountID != "" {
		id = opts.AccountID
		if strings.TrimSpace(opts.AuthFile) != "" {
			authFile = opts.AuthFile
		} else {
			authFile = filepath.Join(c.dataDir, id+".json")
		}
	}
	if err := SaveAuth(authFile, newAuth(key, label)); err != nil {
		return nil, fmt.Errorf("opencode-go: persist credentials: %w", err)
	}
	return &provider.LoginResult{
		Provider: ProviderName,
		ID:       id,
		Label:    label,
		AuthFile: authFile,
		Email:    "",
		PlanType: ProviderName,
	}, nil
}

// accountID builds the account id / auth-file stem: "opencode-go" for
// the default label, "opencode-go-<slug>" otherwise (filesystem-safe).
func accountID(label string) string {
	if label == ProviderName || label == "" {
		return ProviderName
	}
	return ProviderName + "-" + sanitizeSlug(label)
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

// readStdinLine reads one pasted line from the terminal.
func readStdinLine() (string, error) {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return line, nil
}

// Refresh implements provider.Provider. The credential is a static API
// key with no client-side expiry: nothing to do.
func (c *Client) Refresh(ctx context.Context, acct provider.Account) error { return nil }

// AccessToken exposes the same static account key to the allowlisted usage
// relay. OpenCode's Go quota endpoint accepts the inference key as Bearer.
func (c *Client) AccessToken(_ context.Context, acct provider.Account) (string, string, error) {
	credential, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return "", "", err
	}
	return credential.APIKey, "", nil
}

// Execute implements provider.Provider: native chat, responses and messages are proxied
// byte-for-byte with the account's bearer key and an x-opencode-session
// header (client-supplied when present, fresh UUID otherwise). SSE and
// JSON replies stream back unchanged; upstream errors relay verbatim at
// the original status.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	path := "/" + string(req.Face)
	switch req.Face {
	case provider.FaceChatCompletions, provider.FaceResponses, provider.FaceMessages:
	default:
		return nil, &provider.StatusError{Code: 400, Body: "unsupported API face"}
	}
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, fmt.Errorf("opencode-go: load credentials: %w", err)
	}

	base := c.baseURL
	if c.zenIDs[req.Model] {
		cat, err := c.catalogSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		if !cat.ids[req.Model] {
			base = c.zenBaseURL
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(req.Body))
	if err != nil {
		return nil, err
	}
	session := strings.TrimSpace(req.Header.Get(clientSessionHeader))
	if session == "" {
		session = newSessionID()
	}
	provider.CopyRequestHeaders(httpReq.Header, req.Header)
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
	httpReq.Header.Set("Authorization", "Bearer "+auth.APIKey)
	if req.Face == provider.FaceMessages {
		httpReq.Header.Set("X-Api-Key", auth.APIKey)
	}
	httpReq.Header.Set(upstreamSessionHeader, session)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("opencode-go: upstream: %w", err)
	}
	out, err := provider.HTTPResponse(resp)
	if out != nil {
		out.Stream = req.Stream
		// capture the gateway's limit headers the same way the zai client
		// does, so opencode-go accounts join the quota story
		out.RateLimits = provider.RateLimitsFromOpenAIHeaders(resp.Header)
	}
	return out, err
}

// newSessionID mints a random UUID v4 (the gateway requires one
// x-opencode-session per conversation; no dependency pulled for this).
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
