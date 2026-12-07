package main

// Tests for the operator-facing login command: the installed service's
// config is the default (REL-09), custom provider ids appear in the help
// list, and a custom key is resolved in the documented order.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

// writeLoginConfig writes a config.yaml in dir whose custom providers are
// the given ids, and returns its path.
func writeLoginConfig(t *testing.T, dir string, custom ...string) string {
	t.Helper()
	cfg := config.Default()
	for _, id := range custom {
		if cfg.CustomProviders == nil {
			cfg.CustomProviders = map[string]config.CustomProvider{}
		}
		cfg.CustomProviders[id] = config.CustomProvider{
			Label:   strings.ToUpper(id),
			BaseURL: "https://" + id + ".example/v1",
			Auth:    config.CustomProviderAuthBearer,
		}
	}
	path := filepath.Join(dir, "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoginProviderNamesListsCustomSorted: the usage text offers the
// built-ins in picker order and registered custom ids after them, sorted.
func TestLoginProviderNamesListsCustomSorted(t *testing.T) {
	dir := t.TempDir()
	writeLoginConfig(t, dir, "zeta", "alpha")
	t.Chdir(dir)
	// Ignore any hangar unit installed on the machine running the tests:
	// a missing unit is the "not installed" branch, which falls back to
	// ./config.yaml.
	t.Setenv("HANGAR_UNIT", "hangar-test-no-such-unit")

	got := strings.Join(loginProviderNames(), ",")
	// Custom ids follow the built-ins in sorted order.
	want := "codex,claude,grok,opencode-go,zai,alpha,zeta"
	if got != want {
		t.Fatalf("names = %s, want %s", got, want)
	}
}

// TestResolveCustomAPIKeyPrecedence: --api-key beats the environment, the
// environment beats stdin, and piped stdin is accepted as one value.
func TestResolveCustomAPIKeyPrecedence(t *testing.T) {
	const envName = "ACME_API_KEY"
	t.Setenv(envName, "from-env")

	if got, err := resolveCustomAPIKey("from-flag", envName); err != nil || got != "from-flag" {
		t.Fatalf("explicit = %q, %v", got, err)
	}
	if got, err := resolveCustomAPIKey("", envName); err != nil || got != "from-env" {
		t.Fatalf("env = %q, %v", got, err)
	}

	t.Setenv(envName, "")
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = read
	t.Cleanup(func() { os.Stdin = oldStdin })
	if _, err := write.WriteString("  from-stdin\n"); err != nil {
		t.Fatal(err)
	}
	write.Close()
	if got, err := resolveCustomAPIKey("", envName); err != nil || got != "from-stdin" {
		t.Fatalf("stdin = %q, %v", got, err)
	}

	// An empty pipe is a clear error naming the environment variable.
	read2, write2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = read2
	write2.Close()
	_, err = resolveCustomAPIKey("", envName)
	if err == nil || !strings.Contains(err.Error(), envName) {
		t.Fatalf("empty stdin error = %v, want mention of %s", err, envName)
	}
}

// TestLoginCustomProviderEndToEnd drives `hangar login` for a configured
// custom provider against a loopback catalog: the key is validated, the
// auth file is written 0600 and the account lands in config.yaml.
func TestLoginCustomProviderEndToEnd(t *testing.T) {
	cases := []struct {
		name    string
		args    func(path string) []string
		env     string
		wantKey string
	}{
		{
			name: "flag",
			args: func(path string) []string {
				return []string{"--config", path, "--label", "acme", "--api-key", "sk-flag", "acme"}
			},
			wantKey: "sk-flag",
		},
		{
			name: "env",
			args: func(path string) []string {
				return []string{"--config", path, "--label", "acme", "acme"}
			},
			env:     "sk-env",
			wantKey: "sk-env",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotKey string
			fake := newLocalCatalog(t, &gotKey)
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			if err := os.MkdirAll(dataDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.DataDir = dataDir
			cfg.CustomProviders = map[string]config.CustomProvider{
				"acme": {
					Label:        "Acme",
					BaseURL:      fake.URL + "/v1",
					Auth:         config.CustomProviderAuthBearer,
					AllowPrivate: true,
				},
			}
			path := filepath.Join(dir, "config.yaml")
			if err := config.Save(path, cfg); err != nil {
				t.Fatal(err)
			}
			if tc.env != "" {
				t.Setenv("ACME_API_KEY", tc.env)
			} else {
				t.Setenv("ACME_API_KEY", "")
			}
			t.Setenv("HANGAR_UNIT", "hangar-test-no-such-unit")
			if err := cmdLogin(tc.args(path)); err != nil {
				t.Fatalf("login: %v", err)
			}
			if gotKey != tc.wantKey {
				t.Fatalf("probe key = %q, want %q", gotKey, tc.wantKey)
			}
			disk, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			acct, ok := disk.AccountByID("acme")
			if !ok {
				t.Fatalf("account not registered: %+v", disk.Accounts)
			}
			if acct.Provider != "acme" {
				t.Errorf("account provider = %q", acct.Provider)
			}
			info, err := os.Stat(acct.AuthFile)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("auth file mode = %o, want 600", info.Mode().Perm())
			}
		})
	}
}

// newLocalCatalog serves an OpenAI-compatible /models listing at a loopback
// address and records the bearer token it received.
func newLocalCatalog(t *testing.T, gotKey *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		*gotKey = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}
