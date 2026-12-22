package deviceaccess

import (
	"errors"
	"testing"
	"time"
)

func TestPairingCodeSingleUseAndExpiry(t *testing.T) {
	p := newPairingStore()
	restore := SetDefaultPairingsForTest(p)
	defer restore()

	code, _, err := CreatePairing("net-1")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// XXXX-XXXX-XXXX-XXXX: 16 hex digits in 4 groups.
	if len(code) != 19 || code[4] != '-' || code[9] != '-' || code[14] != '-' {
		t.Fatalf("unexpected code format %q", code)
	}
	got, err := ConsumePairing(code)
	if err != nil || got != "net-1" {
		t.Fatalf("consume: %q %v", got, err)
	}
	if _, err := ConsumePairing(code); !errors.Is(err, ErrPairingInvalid) {
		t.Fatalf("reuse must fail, got %v", err)
	}

	p.now = func() time.Time { return time.Now().Add(2 * pairingTTL) }
	code2, _, _ := CreatePairing("net-2")
	p.now = func() time.Time { return time.Now().Add(3 * pairingTTL) }
	if _, err := ConsumePairing(code2); !errors.Is(err, ErrPairingInvalid) {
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
		if _, _, err := p.Create("net-1"); err != nil {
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
	if _, _, err := p.Create("net-1"); err != nil {
		t.Fatalf("create after expiry: %v", err)
	}
	p.mu.Lock()
	n = len(p.entries)
	p.mu.Unlock()
	if n != 1 {
		t.Fatalf("expired codes must be swept on create; got %d entries", n)
	}
}
