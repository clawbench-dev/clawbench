package liveturn

import (
	"crypto/rand"
	"encoding/hex"
)

// randomSecret returns the per-process HMAC key for TURN credentials. It is not
// persisted: a restart invalidates every outstanding credential, which matches
// the rooms themselves (also in memory).
func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
