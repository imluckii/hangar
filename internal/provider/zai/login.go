package zai

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/provider"
)

// Login reads the plan key from ZAI_API_KEY, or prompts for it.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	key := strings.TrimSpace(os.Getenv(apiKeyEnv))
	if key == "" {
		ui.Progress("paste the zai coding plan API key:")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return nil, fmt.Errorf("zai: read key: %w", err)
		}
		key = strings.TrimSpace(line)
	}
	if key == "" {
		return nil, fmt.Errorf("zai: no API key provided (set %s, pass --api-key, or paste one)", apiKeyEnv)
	}
	return c.LoginWithKey(ctx, ui, key, opts)
}

// LoginWithKey validates the key against the plan's /models and persists it.
func (c *Client) LoginWithKey(ctx context.Context, ui provider.LoginUI, apiKey string, opts provider.LoginOptions) (*provider.LoginResult, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, fmt.Errorf("zai: empty API key")
	}
	if _, err := c.catalogWithKey(ctx, key); err != nil {
		return nil, fmt.Errorf("zai: key check failed (%s): %w", c.baseURL, err)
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
	if err := SaveAuth(authFile, NewAuth(key, label)); err != nil {
		return nil, fmt.Errorf("zai: persist credentials: %w", err)
	}
	c.InvalidateCredentials(authFile)
	return &provider.LoginResult{
		Provider: ProviderName,
		ID:       id,
		Label:    label,
		AuthFile: authFile,
		PlanType: ProviderName,
	}, nil
}

// accountID builds the account id / auth-file stem.
func accountID(label string) string {
	if label == "" || label == ProviderName {
		return ProviderName
	}
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, label)
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "account"
	}
	return ProviderName + "-" + slug
}
