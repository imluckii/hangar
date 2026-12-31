package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// repoRoot resolves the checkout root from the package directory. The test is
// deliberately relative to the source tree: the documentation and the
// generated notice constants are release artifacts, not library values.
func repoRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "README.md")); err != nil {
		t.Fatalf("repository root not found from %s: %v", root, err)
	}
	return root
}

var yamlFence = regexp.MustCompile("(?ms)^```yaml\\n(.*?)^```")

// TestDocumentationConfigs strict-parses every runnable YAML block in the
// public documentation and checks the two published Tinygrad migration forms.
// A block that is only prose is written as text or left unfenced; every yaml
// fence in these files must be a real config document.
func TestDocumentationConfigs(t *testing.T) {
	root := repoRoot(t)
	documents := []string{
		"README.md",
		"SECURITY.md",
		"docs/providers.md",
		"docs/security.md",
	}
	blocks := 0
	for _, rel := range documents {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, match := range yamlFence.FindAllStringSubmatch(string(raw), -1) {
			blocks++
			body := match[1]
			if strings.TrimSpace(body) == "" {
				t.Errorf("%s yaml block %d is empty", rel, i+1)
				continue
			}
			if _, err := Parse([]byte(body)); err != nil {
				t.Errorf("%s yaml block %d does not strict-parse: %v\n%s", rel, i+1, err, body)
			}
		}
	}
	// The README, the providers guide and the security guide carry three
	// runnable examples between them; a config reference that restated the
	// schema was removed (the Go structs and the panel's form are the schema).
	if blocks < 3 {
		t.Fatalf("found only %d yaml blocks; the documentation lost its runnable examples", blocks)
	}

	// An explicit value must be accepted and must beat the default: codex
	// and claude run unless turned off, the other three wait for an opt-in.
	enabled, err := Parse([]byte("providers:\n  codex:\n    enabled: true\n"))
	if err != nil {
		t.Fatalf("opt-in example: %v", err)
	}
	if !enabled.ProviderEnabled("codex") {
		t.Error("providers.codex.enabled: true did not enable codex")
	}
	if got := enabled.DisabledProviders(); len(got) != 3 {
		t.Errorf("enabling codex left disabled providers %v, want three", got)
	}
	if def := Default(); !def.ProviderEnabled("codex") || !def.ProviderEnabled("claude") || len(def.DisabledProviders()) != 3 {
		t.Errorf("the default config must leave codex and claude on and the other three off: %v", def.DisabledProviders())
	}

	migrationLegacy := `providers:
  tinygrad:
    base_url: https://llm.tinygrad.win/v1
accounts:
  - id: tinygrad-work
    provider: tinygrad
    label: Tinygrad
    auth_file: tinygrad-work.json
`
	legacy, err := Parse([]byte(migrationLegacy))
	if err != nil {
		t.Fatalf("legacy tinygrad form: %v", err)
	}
	legacyProvider, ok := legacy.EffectiveCustomProviders()["tinygrad"]
	if !ok {
		t.Fatal("legacy providers.tinygrad did not resolve to a custom provider")
	}
	if legacyProvider.BaseURL != "https://llm.tinygrad.win/v1" {
		t.Errorf("legacy base = %q", legacyProvider.BaseURL)
	}
	if legacyProvider.ResponsesCompat != ResponsesCompatChatPassthru {
		t.Errorf("legacy responses_compat = %q", legacyProvider.ResponsesCompat)
	}
	if !legacy.ProviderEnabled("tinygrad") {
		t.Error("a legacy tinygrad identity must stay enabled")
	}

	migrationRelease := `custom_providers:
  tinygrad:
    label: Tinygrad
    base_url: https://llm.tinygrad.win/v1
    auth: bearer
    quota: none
    responses_compat: chat-passthrough
accounts:
  - id: tinygrad-work
    provider: tinygrad
    label: Tinygrad
    auth_file: tinygrad-work.json
`
	migrated, err := Parse([]byte(migrationRelease))
	if err != nil {
		t.Fatalf("release tinygrad form: %v", err)
	}
	releaseProvider, ok := migrated.EffectiveCustomProviders()["tinygrad"]
	if !ok {
		t.Fatal("custom_providers.tinygrad did not resolve")
	}
	if releaseProvider.ResponsesCompat != ResponsesCompatChatPassthru ||
		releaseProvider.Auth != CustomProviderAuthBearer {
		t.Errorf("release provider = %+v", releaseProvider)
	}
	if len(migrated.Accounts) != 1 || migrated.Accounts[0].ID != "tinygrad-work" {
		t.Errorf("migration changed the account row: %+v", migrated.Accounts)
	}

	// A fresh boot with neither form is valid and leaves the identity
	// unavailable rather than failing the whole config.
	fresh, err := Parse([]byte("server:\n  bind: 127.0.0.1:8080\n"))
	if err != nil {
		t.Fatalf("fresh config: %v", err)
	}
	if fresh.ProviderEnabled("tinygrad") {
		t.Error("tinygrad must be off when neither form is present")
	}
}

// TestDocumentationNotices checks that the texts embedded in the binary are
// byte-identical to the release files and that the notice inventory names the
// shipped dependencies.
func TestDocumentationNotices(t *testing.T) {
	root := repoRoot(t)
	embedded := embeddedNotices(t, filepath.Join(root, "cmd", "hangar", "licenses.go"))

	for name, want := range map[string]string{
		"LICENSE":        embedded["licenseText"],
		"NOTICE":         embedded["noticeText"],
		"THIRD-PARTY.md": embedded["thirdPartyNotice"],
	} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if got := string(raw); got != want {
			t.Errorf("%s differs from the constant in cmd/hangar/licenses.go; regenerate the embed", name)
		}
	}

	license := embedded["licenseText"]
	if !strings.Contains(license, "Apache License") || !strings.Contains(license, "Version 2.0, January 2004") {
		t.Error("LICENSE is not the Apache License 2.0 text")
	}
	if strings.Contains(license, "Copyright 2026 imluckii") {
		t.Error("the project copyright belongs in NOTICE, not in the unmodified license text")
	}
	if notice := embedded["noticeText"]; !strings.Contains(notice, "Copyright 2026 imluckii") {
		t.Error("NOTICE must name the 2026 imluckii copyright")
	}

	thirdParty := embedded["thirdPartyNotice"]
	for _, want := range []string{
		"### github.com/coder/websocket ",
		"### github.com/fsnotify/fsnotify ",
		"### golang.org/x/crypto ",
		"### gopkg.in/yaml.v3 ",
		"### modernc.org/sqlite ",
		"### react ",
		"### react-dom ",
		"### react-router ",
		"### set-cookie-parser ",
		"### Funnel Sans ",
		"### Spline Sans Mono ",
	} {
		if !strings.Contains(thirdParty, want) {
			t.Errorf("THIRD-PARTY.md is missing %q", want)
		}
	}
}

// embeddedNotices evaluates the string constants in licenses.go without
// importing package main. Only literal concatenation is accepted, which is
// what the generator emits; anything else fails so the file cannot quietly
// grow a runtime expression the release audit cannot compare.
func embeddedNotices(t *testing.T, path string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	values := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range value.Names {
				if i >= len(value.Values) {
					continue
				}
				if text, ok := literalString(value.Values[i]); ok {
					values[name.Name] = text
				}
			}
		}
	}
	for _, name := range []string{"licenseText", "noticeText", "thirdPartyNotice"} {
		if _, ok := values[name]; !ok {
			t.Fatalf("%s: %s is missing or is not a literal concatenation", path, name)
		}
	}
	return values
}

func literalString(expr ast.Expr) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(node.Value)
		return text, err == nil
	case *ast.BinaryExpr:
		if node.Op != token.ADD {
			return "", false
		}
		left, ok := literalString(node.X)
		if !ok {
			return "", false
		}
		right, ok := literalString(node.Y)
		if !ok {
			return "", false
		}
		return left + right, true
	default:
		return "", false
	}
}
