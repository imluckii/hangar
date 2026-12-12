package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteAuthFile atomically persists credential bytes to path with 0600
// permissions. Writing through a synced temp file in the same directory and
// renaming ensures concurrent readers never observe partial JSON and gives
// watchers/stat checks a clean replacement on disk.
func WriteAuthFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// VerifyReauthIdentity checks whether a completed OAuth sign-in belongs to the
// existing account targeted for re-authentication. When the existing auth file
// carried an email or provider subject ID, the new sign-in must match it; when
// the existing file is missing or lacks identity fields, a provider-prefixed
// target ID must match the newly derived ID. A sign-in carrying no identity
// claims at all is allowed because mismatch cannot be established.
func VerifyReauthIdentity(providerName, targetID, derivedID, existingEmail, existingSubject, newEmail, newSubject string) error {
	if targetID == "" {
		return nil
	}
	newEmail = strings.TrimSpace(newEmail)
	newSubject = strings.TrimSpace(newSubject)
	if newEmail == "" && newSubject == "" {
		return nil
	}
	existingEmail = strings.TrimSpace(existingEmail)
	existingSubject = strings.TrimSpace(existingSubject)
	const mismatchFmt = "%s: signed in with a different account than the one being re-authenticated; switch accounts in your browser and try again"
	if existingEmail != "" && newEmail != "" {
		if !strings.EqualFold(existingEmail, newEmail) {
			return fmt.Errorf(mismatchFmt, providerName)
		}
		return nil
	}
	if existingSubject != "" && newSubject != "" {
		if existingSubject != newSubject {
			return fmt.Errorf(mismatchFmt, providerName)
		}
		return nil
	}
	if derivedID != "" && derivedID != targetID && strings.HasPrefix(targetID, providerName+"-") {
		return fmt.Errorf(mismatchFmt, providerName)
	}
	return nil
}
