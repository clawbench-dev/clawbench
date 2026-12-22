package deviceaccess

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// ErrPairingInvalid means the pairing code is unknown, used or expired.
var ErrPairingInvalid = errors.New("pairing code is invalid or expired")

const pairingTTL = 10 * time.Minute

// pairingEntry is one outstanding pairing code. It carries no scope: with
// networks gone a code is no longer bound to anything — redeeming it authorises
// registering one separately deployed connector.
type pairingEntry struct {
	expires time.Time
}

// PairingStore holds short-lived, single-use pairing codes in memory. A code
// is never persisted: restarting the server invalidates outstanding pairings,
// which is the safe default for a credential-issuing flow.
type PairingStore struct {
	mu      sync.Mutex
	entries map[string]pairingEntry
	now     func() time.Time
}

func newPairingStore() *PairingStore {
	return &PairingStore{entries: map[string]pairingEntry{}, now: time.Now}
}

var defaultPairings = newPairingStore()

// CreatePairing issues one short-lived single-use pairing code.
func CreatePairing() (string, time.Time, error) {
	return defaultPairings.Create()
}

// ConsumePairing validates and consumes a code.
func ConsumePairing(code string) error {
	return defaultPairings.Consume(code)
}

// SetDefaultPairingsForTest swaps the process-wide pairing store.
func SetDefaultPairingsForTest(p *PairingStore) func() {
	orig := defaultPairings
	defaultPairings = p
	return func() { defaultPairings = orig }
}

func normalizePairingCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, "-", "")
	code = strings.ReplaceAll(code, " ", "")
	return code
}

// Create issues a code formatted XXXX-XXXX-XXXX-XXXX (8 random bytes = 64
// bits of entropy).
//
// The first release used 4 bytes (32 bits): /api/connections/pair is PUBLIC and
// had no rate limit, so 4 bytes was brute-forceable inside the 10-minute window
// — and guessing one grants a device credential that can probe the LAN and open
// streams. 8 bytes puts the guess space out of reach while still being typed
// by a human; normalizePairingCode accepts it with or without dashes/spaces.
func (p *PairingStore) Create() (string, time.Time, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	normalized := strings.ToUpper(hex.EncodeToString(raw[:]))
	code := normalized[:4] + "-" + normalized[4:8] + "-" + normalized[8:12] + "-" + normalized[12:16]
	now := p.now()
	expires := now.Add(pairingTTL)
	p.mu.Lock()
	// Expired codes are only removed when consumed; a signed-in user asking for
	// codes in a loop would grow the map without bound. Sweep them on each
	// create (the map is small — one entry per issued-but-unused code).
	for k, e := range p.entries {
		if now.After(e.expires) {
			delete(p.entries, k)
		}
	}
	p.entries[normalized] = pairingEntry{expires: expires}
	p.mu.Unlock()
	return code, expires, nil
}

// Consume removes the code if valid and unexpired. A failed attempt also burns
// the code so a guessed code cannot be retried.
func (p *PairingStore) Consume(code string) error {
	normalized := normalizePairingCode(code)
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.entries[normalized]
	if !ok {
		return ErrPairingInvalid
	}
	delete(p.entries, normalized)
	if p.now().After(entry.expires) {
		return ErrPairingInvalid
	}
	return nil
}
