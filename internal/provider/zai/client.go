// Package zai serves the zai coding plan (GLM models) through Hangar.
//
// The plan key is a static bearer (curl v4 API, not OAuth), the wire is
// OpenAI chat completions, and /models lists the plan's catalog. Like
// opencode-go this client is thin on purpose: no login flow, no refresh.
package zai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	// ProviderName is the provider identifier in config, account ids and
	// routing decisions.
	ProviderName = "zai"

	// defaultBaseURL is the coding plan's OpenAI-compatible API.
	defaultBaseURL = "https://api.z.ai/api/coding/paas/v4"

	chatPath   = "/chat/completions"
	modelsPath = "/models"

	// apiKeyEnv feeds `hangar login zai` without a prompt.
	apiKeyEnv = "ZAI_API_KEY"
)

// Client talks to the zai coding plan for one Hangar install.
type Client struct {
	baseURL    string
	dataDir    string
	catMu      sync.Mutex
	catalogs   map[string]zaiCatalogCache
	httpClient *http.Client
}

// New builds a zai client from config settings.
func New(settings config.ZaiSettings, dataDir string) *Client {
	base := strings.TrimSuffix(strings.TrimSpace(settings.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	return &Client{baseURL: base, dataDir: dataDir, catalogs: make(map[string]zaiCatalogCache), httpClient: provider.NewHTTPClient()}
}

// Name identifies the provider.
func (c *Client) Name() string { return ProviderName }

// Refresh is a no-op: the plan key has no lifetime.
func (c *Client) Refresh(context.Context, provider.Account) error { return nil }

// InvalidateCredentials drops cached catalog state for authFile so the next
// lookup uses the refreshed key. Implements provider.CredentialInvalidator.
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

var _ provider.CredentialInvalidator = (*Client)(nil)

// AccessToken exposes the static plan key to the usage relay.
func (c *Client) AccessToken(_ context.Context, acct provider.Account) (string, string, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return "", "", err
	}
	return auth.APIKey, "", nil
}

// Execute proxies chat completions byte for byte. The coding plan speaks
// OpenAI chat, so stream bytes, statuses and error bodies stay native.
// The /responses face is served over the same chat endpoint with a
// minimal translation because zai has no responses API.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, fmt.Errorf("zai: load credentials: %w", err)
	}
	path := chatPath
	body := req.Body
	if req.Face == provider.FaceResponses {
		body, err = chatBodyFromResponses(req.Body)
		if err != nil {
			return nil, err
		}
	} else if req.Face != provider.FaceChatCompletions {
		return nil, &provider.StatusError{Code: 400, Body: "zai: unsupported API face"}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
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

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("zai: upstream: %w", err)
	}
	out, err := provider.HTTPResponse(resp)
	if out != nil {
		out.Stream = req.Stream
		// the coding endpoint rides OpenAI-compatible limit headers; capture
		// them so the panel's quota story covers zai accounts too
		out.RateLimits = provider.RateLimitsFromOpenAIHeaders(resp.Header)
	}
	return out, err
}

// Models implements provider.Provider.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	return c.Catalog(ctx, acct)
}

// Catalog fetches the plan's native /models listing.
func (c *Client) Catalog(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, fmt.Errorf("zai: load credentials: %w", err)
	}
	return c.catalogWithKey(ctx, auth.APIKey)
}

// catalogWithKey lists the plan catalog with an explicit bearer key.
func (c *Client) catalogWithKey(ctx context.Context, key string) ([]provider.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("zai: models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("zai: models: upstream %d", resp.StatusCode)
	}
	var envelope struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("zai: models: %w", err)
	}
	out := make([]provider.Model, 0, len(envelope.Data))
	for _, raw := range envelope.Data {
		var props struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &props); err != nil || props.ID == "" {
			continue
		}
		out = append(out, provider.Model{ID: props.ID, Raw: raw})
	}
	return out, nil
}

// chatBodyFromResponses rewrites a responses-dialect body into chat
// completions: instructions become a system message, input items become
// messages, and responses-only fields are dropped.
func chatBodyFromResponses(body []byte) ([]byte, error) {
	var in map[string]any
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("zai: parse responses body: %w", err)
	}
	out := map[string]any{}
	for _, key := range []string{"model", "stream", "temperature", "top_p", "max_output_tokens", "user"} {
		if v, ok := in[key]; ok {
			if key == "max_output_tokens" {
				out["max_tokens"] = v
				continue
			}
			out[key] = v
		}
	}
	if streamOptions, ok := in["stream_options"]; ok {
		out["stream_options"] = streamOptions
	}
	messages := []map[string]any{}
	if instructions, ok := in["instructions"].(string); ok && strings.TrimSpace(instructions) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	}
	switch input := in["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": input})
	case []any:
		for _, item := range input {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := entry["role"].(string)
			if role == "" {
				role = "user"
			}
			messages = append(messages, map[string]any{"role": role, "content": entry["content"]})
		}
	}
	out["messages"] = messages
	return json.Marshal(out)
}
