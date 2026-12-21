package deviceaccess

import (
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
	if _, err := ConsumePairing(code); err != ErrPairingInvalid {
		t.Fatalf("reuse must fail, got %v", err)
	}

	p.now = func() time.Time { return time.Now().Add(2 * pairingTTL) }
	code2, _, _ := CreatePairing("net-2")
	p.now = func() time.Time { return time.Now().Add(3 * pairingTTL) }
	if _, err := ConsumePairing(code2); err != ErrPairingInvalid {
		t.Fatalf("expired code must fail, got %v", err)
	}
}
