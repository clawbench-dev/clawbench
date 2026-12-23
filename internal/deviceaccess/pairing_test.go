package deviceaccess

import (
	"errors"
	"testing"
	"time"
)

func TestPairingCodeSingleUseAndExpiry(t *testing.T) {
	p := newPairingStore()
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return base }
	restore := SetDefaultPairingsForTest(p)
	defer restore()

	code, expires, err := CreatePairing()
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// XXXX-XXXX-XXXX-XXXX: 16 hex digits in 4 groups.
	if len(code) != 19 || code[4] != '-' || code[9] != '-' || code[14] != '-' {
		t.Fatalf("unexpected code format %q", code)
	}
	if !expires.Equal(base.Add(pairingTTL)) {
		t.Fatalf("expiry = %v, want %v", expires, base.Add(pairingTTL))
	}
	if err := ConsumePairing(code); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if err := ConsumePairing(code); !errors.Is(err, ErrPairingInvalid) {
		t.Fatalf("reuse must fail, got %v", err)
	}

	// A code is accepted with or without dashes and in any case.
	code2, _, err := CreatePairing()
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stripped := " " + code2[:4] + code2[5:9] + code2[10:14] + code2[15:]
	if err := ConsumePairing(stripped); err != nil {
		t.Fatalf("normalized code must be accepted, got %v", err)
	}

	// Past the TTL the code is refused (and burnt).
	p.now = func() time.Time { return base.Add(2 * pairingTTL) }
	code3, _, err := CreatePairing()
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	p.now = func() time.Time { return base.Add(4 * pairingTTL) }
	if err := ConsumePairing(code3); !errors.Is(err, ErrPairingInvalid) {
		t.Fatalf("expired code must fail, got %v", err)
	}
}

// TestPairingStoreSweepsExpiredCodes: unused codes used to stay in the map
// forever (only Consume deleted them), so a loop of pairing-code requests grew
// it without bound. Creating a code must drop the expired ones.
func TestPairingStoreSweepsExpiredCodes(t *testing.T) {
	p := newPairingStore()
	base := time.Now()
	p.now = func() time.Time { return base }
	for range 5 {
		if _, _, err := p.Create(); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	p.mu.Lock()
	n := len(p.entries)
	p.mu.Unlock()
	if n != 5 {
		t.Fatalf("expected 5 live codes, got %d", n)
	}

	// Time moves past the TTL; the next Create must sweep the 5 stale ones.
	p.now = func() time.Time { return base.Add(2 * pairingTTL) }
	if _, _, err := p.Create(); err != nil {
		t.Fatalf("create after expiry: %v", err)
	}
	p.mu.Lock()
	n = len(p.entries)
	p.mu.Unlock()
	if n != 1 {
		t.Fatalf("expired codes must be swept on create; got %d entries", n)
	}
}
