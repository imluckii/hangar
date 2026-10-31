package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// enrollTokenPrefix marks hangar connect enroll tokens (cpa-style: prefix +
// random hex). Distinct from consumer keys so a token can never be
// accidentally used as an API key or vice versa.
const enrollTokenPrefix = "hgt-"

// enrollTokenEntropyBytes is the random body of an enroll token: 24 bytes
// -> 48 hex chars, 192 bits of entropy. Tokens live minutes and burn on
// first use, but the ceiling stays brute-proof regardless.
const enrollTokenEntropyBytes = 24

// GenerateEnrollToken mints a single-use enrollment token. Like consumer
// keys it returns (raw, hash): raw is shown exactly once (the panel's
// copy-paste one-liner), only the sha256 is stored.
func GenerateEnrollToken() (raw, hash string, err error) {
	buf := make([]byte, enrollTokenEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("auth: generate enroll token: %w", err)
	}
	raw = enrollTokenPrefix + hex.EncodeToString(buf)
	return raw, HashKey(raw), nil
}
