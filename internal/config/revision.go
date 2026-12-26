package config

import (
	"crypto/sha256"
	"encoding/hex"
)

// Revision fingerprints everything a config editor's draft would overwrite
// when it is saved: accounts, keys, routing, providers, models, the lot,
// with credentials masked (a save restores them from the live snapshot, so
// they are never the draft's to clobber). Only config state is marshalled,
// so a key's traffic never moves it. The settings GET hands the revision
// out with the document; a PUT that carries a different one started from an
// older document and is refused instead of dropping whatever landed since
// (an account that logged in, a key that was minted). A draft loaded before
// a device login finished was saved after it, and the new account vanished.
func Revision(cfg *Config) string {
	raw, err := Marshal(MaskedCopy(cfg))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}
