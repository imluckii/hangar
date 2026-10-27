package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
)

// scriptedSecret feeds fixed lines to promptNewPassword as if typed blind.
func scriptedSecret(lines ...string) func() ([]byte, error) {
	i := 0
	return func() ([]byte, error) {
		if i >= len(lines) {
			return nil, io.EOF
		}
		line := lines[i]
		i++
		return []byte(line + "\n"), nil
	}
}

func TestPromptNewPassword(t *testing.T) {
	cases := []struct {
		name    string
		input   []string
		want    string
		wantErr bool
	}{
		{
			name:  "clean first try",
			input: []string{"correct-horse", "correct-horse"},
			want:  "correct-horse",
		},
		{
			name:  "mismatch then success",
			input: []string{"correct-horse", "battery-staple", "correct-horse", "correct-horse"},
			want:  "correct-horse",
		},
		{
			name:  "too short then success",
			input: []string{"short", "short", "correct-horse", "correct-horse"},
			want:  "correct-horse",
		},
		{
			name:    "three mismatches abort",
			input:   []string{"aaa-111", "bbb-222", "ccc-333", "ddd-444", "eee-555", "fff-666"},
			wantErr: true,
		},
		{
			name:    "EOF on first prompt aborts",
			input:   []string{},
			wantErr: true,
		},
		{
			name:    "EOF on confirm aborts",
			input:   []string{"correct-horse"},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := promptNewPassword(&out, scriptedSecret(tc.input...))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got password %q", got)
				}
				if !errors.Is(err, errWizardAborted) {
					t.Fatalf("error = %v, want errWizardAborted", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("password = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateNewPassword(t *testing.T) {
	cases := []struct {
		first, second string
		ok            bool
	}{
		{"correct-horse", "correct-horse", true},
		{"correct-horse", "different", false},
		{"seven77", "seven77", false}, // 7 chars < 8
		{"12345678", "12345678", true},
		{"  padded-8  ", "  padded-8  ", false}, // leading/trailing spaces
	}
	for _, tc := range cases {
		err := validateNewPassword(tc.first, tc.second)
		if tc.ok && err != nil {
			t.Errorf("validateNewPassword(%q, %q) = %v, want nil", tc.first, tc.second, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("validateNewPassword(%q, %q) = nil, want error", tc.first, tc.second)
		}
	}
}

func TestRunFirstRunWizardWritesPassword(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgMgr, err := config.NewManager(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Not a TTY: headless start must be a no-op.
	var out bytes.Buffer
	if err := runFirstRunWizard(cfgMgr, os.Stdin, &out); err != nil {
		t.Fatalf("headless wizard: %v", err)
	}
	if cfgMgr.Current().Admin.PasswordHash != "" {
		t.Fatal("headless wizard must not write a password")
	}

	// TTY simulation is not portable in-unit; exercise the write path
	// through the same code the wizard uses after prompting.
	hash, err := auth.HashPassword("correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfgMgr.Edit(func(c *config.Config) { c.Admin.PasswordHash = hash }); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifyAdminPassword(cfgMgr.Current(), "correct-horse") {
		t.Fatal("password not verifiable after wizard write")
	}

	// With a password set the wizard becomes a no-op (idempotent reruns).
	out.Reset()
	if err := runFirstRunWizard(cfgMgr, os.Stdin, &out); err != nil {
		t.Fatalf("wizard with password set: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("wizard with password set printed %q, want silence", out.String())
	}

	// The file on disk carries the hash; never the plaintext.
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "correct-horse") {
		t.Fatal("config.yaml must never contain the plaintext password")
	}
	if !strings.Contains(string(raw), "password_hash:") {
		t.Fatal("config.yaml should contain the password_hash key")
	}
}
