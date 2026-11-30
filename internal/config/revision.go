package config

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Revision fingerprints everything a config editor's draft would overwrite
// when it is saved: accounts, keys, routing, providers, models, the lot,
// with credentials masked (a save restores them from the live snapshot, so
// they are never the draft's to clobber) and the volatile fields zeroed —
// a key's last_used moves with traffic and must not read as "the config
// changed". The settings GET hands it out with the document; a PUT that
// carries a different one started from an older document and is refused
// instead of dropping whatever landed since (an account that logged in, a
// key that was minted). A draft loaded before a device
// login finished was saved after it, and the new account vanished.
func Revision(cfg *Config) string {
	c := MaskedCopy(cfg)
	for i := range c.APIKeys {
		c.APIKeys[i].LastUsed = time.Time{}
	}
	raw, err := Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}
