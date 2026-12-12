package custom

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imluckii/hangar/internal/provider"
)

// Login obtains a key for a registered custom provider. The key comes from
// <ID>_API_KEY (uppercase, hyphens replaced by underscores), or the caller's
// --api-key, or a prompt on stdin, then LoginWithKey validates and stores it.
func (c *Client) Login(ctx context.Context, ui provider.LoginUI, opts provider.LoginOptions) (*provider.LoginResult, error) {
	env := c.APIKeyEnv()
	key := strings.TrimSpace(os.Getenv(env))
	if key == "" {
		if ui != nil {
			ui.Progress(fmt.Sprintf("paste the %s API key:", c.settings.Label))
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return nil, fmt.Errorf("custom: read key: %w", err)
		}
		key = strings.TrimSpace(line)
	}
	if key == "" {
		return nil, fmt.Errorf("custom: no API key provided (set %s, pass --api-key, or paste one)", env)
	}
	return c.LoginWithKey(ctx, ui, key, opts)
}

// LoginWithKey validates the key against this provider's own catalog and
// persists it as an account credential. It is the extra-account path for an
// already registered custom provider: the wire shape (bearer or x-api-key)
// and the provider id come from the definition, never from the caller.
func (c *Client) LoginWithKey(ctx context.Context, _ provider.LoginUI, apiKey string, opts provider.LoginOptions) (*provider.LoginResult, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, fmt.Errorf("custom: empty API key")
	}
	if _, err := c.ProbeCatalog(ctx, key); err != nil {
		return nil, fmt.Errorf("custom: key check failed (%s): %w", c.baseURL, err)
	}

	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = c.settings.Label
	}
	id := c.accountID(label)
	path := c.AuthPath(label)
	if opts.AccountID != "" {
		id = opts.AccountID
		if strings.TrimSpace(opts.AuthFile) != "" {
			path = opts.AuthFile
		} else {
			path = filepath.Join(c.dataDir, id+".json")
		}
	}
	if err := SaveAuth(path, NewAuth(c.id, key, label)); err != nil {
		return nil, fmt.Errorf("custom: persist credentials: %w", err)
	}
	c.InvalidateCredentials(path)
	return &provider.LoginResult{
		Provider: c.id,
		ID:       id,
		Label:    label,
		AuthFile: path,
		PlanType: c.id,
	}, nil
}

// APIKeyEnv is the environment variable that feeds `hangar login ID` without
// a prompt: the provider id, uppercased, with hyphens replaced by
// underscores, plus _API_KEY.
func (c *Client) APIKeyEnv() string {
	return strings.ToUpper(strings.ReplaceAll(c.id, "-", "_")) + "_API_KEY"
}
