// Package tinygrad serves tiny corp's LLM gateway (llm.tinygrad.win)
// through Hangar.
//
// The account token is a static bearer minted on the GitHub-authed account
// page, the wire is
// OpenAI chat completions, and /models lists the plan's catalog. Like
// OpenAI chat completions, and /models lists the served catalog. Like zai
// this client is thin on purpose: no login flow, no refresh.
package tinygrad

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

const (
	// ProviderName is the provider identifier in config, account ids and
	// routing decisions.
	ProviderName = "tinygrad"

	// defaultBaseURL is tiny corp's OpenAI-compatible API.
	defaultBaseURL = "https://llm.tinygrad.win/v1"

	chatPath   = "/chat/completions"
	modelsPath = "/models"

	// apiKeyEnv feeds `hangar login tinygrad` without a prompt.
	apiKeyEnv = "TINYGRAD_API_KEY"
)

// Client talks to the tiny corp LLM gateway for one Hangar install.
type Client struct {
	baseURL    string
	dataDir    string
	catMu      sync.Mutex
	catalogs   map[string]tinygradCatalogCache
	httpClient *http.Client
}

// New builds a tiny corp client from config settings.
func New(settings config.TinygradSettings, dataDir string) *Client {
	base := strings.TrimSuffix(strings.TrimSpace(settings.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	return &Client{baseURL: base, dataDir: dataDir, catalogs: make(map[string]tinygradCatalogCache), httpClient: &http.Client{Timeout: 0}}
}

// Name identifies the provider.
func (c *Client) Name() string { return ProviderName }

// Refresh is a no-op: the account token has no lifetime.
func (c *Client) Refresh(context.Context, provider.Account) error { return nil }

// AccessToken exposes the static account token to the usage relay.
func (c *Client) AccessToken(_ context.Context, acct provider.Account) (string, string, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return "", "", err
	}
	return auth.APIKey, "", nil
}

// Execute proxies chat completions byte for byte. The gateway speaks
// OpenAI chat, so stream bytes, statuses and error bodies stay native.
// The /responses face is served over the same chat endpoint with a
// minimal translation because tinygrad has no responses API.
func (c *Client) Execute(ctx context.Context, acct provider.Account, req *provider.Request) (*provider.Response, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, fmt.Errorf("tinygrad: load credentials: %w", err)
	}
	path := chatPath
	body := req.Body
	if req.Face == provider.FaceResponses {
		body, err = chatBodyFromResponses(req.Body)
		if err != nil {
			return nil, err
		}
	} else if req.Face != provider.FaceChatCompletions {
		return nil, &provider.StatusError{Code: 400, Body: "tinygrad: unsupported API face"}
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
		return nil, fmt.Errorf("tinygrad: upstream: %w", err)
	}
	out, err := provider.HTTPResponse(resp)
	if out != nil {
		out.Stream = req.Stream
		// the coding endpoint rides OpenAI-compatible limit headers; capture
		// them so the panel's quota story covers tinygrad accounts too
		out.RateLimits = provider.RateLimitsFromOpenAIHeaders(resp.Header)
	}
	return out, err
}

// Models implements provider.Provider.
func (c *Client) Models(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	return c.Catalog(ctx, acct)
}

// Catalog fetches the gateway's native /models listing.
func (c *Client) Catalog(ctx context.Context, acct provider.Account) ([]provider.Model, error) {
	auth, err := LoadAuth(acct.AuthFile)
	if err != nil {
		return nil, fmt.Errorf("tinygrad: load credentials: %w", err)
	}
	return c.catalogWithKey(ctx, auth.APIKey)
}

// catalogWithKey lists the gateway catalog with an explicit bearer key.
func (c *Client) catalogWithKey(ctx context.Context, key string) ([]provider.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+modelsPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tinygrad: models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tinygrad: models: upstream %d", resp.StatusCode)
	}
	var envelope struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("tinygrad: models: %w", err)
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
		return nil, fmt.Errorf("tinygrad: parse responses body: %w", err)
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
