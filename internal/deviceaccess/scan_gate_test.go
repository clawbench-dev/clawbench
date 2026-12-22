package deviceaccess

import (
	"errors"
	"testing"
)

func TestScanGateAllowsOneAtATimeAndIsPerDevice(t *testing.T) {
	g := NewScanGate(1)

	release, err := g.Acquire("dev-a")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if g.Active() != 1 {
		t.Fatalf("active = %d, want 1", g.Active())
	}

	// Same device or another device: both refused while the slot is taken.
	if _, err := g.Acquire("dev-a"); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("same device must be refused, got %v", err)
	}
	if _, err := g.Acquire("dev-b"); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("global cap must refuse a second device, got %v", err)
	}

	// Release is idempotent and frees the slot.
	release()
	release()
	if g.Active() != 0 {
		t.Fatalf("active = %d after release, want 0", g.Active())
	}
	rel2, err := g.Acquire("dev-b")
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	rel2()
}

func TestScanGatePerDeviceWithWiderGlobalCap(t *testing.T) {
	g := NewScanGate(2)
	ra, err := g.Acquire("dev-a")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := g.Acquire("dev-b")
	if err != nil {
		t.Fatal(err)
	}
	// Same device twice is still refused even though the global cap is 2.
	if _, err := g.Acquire("dev-a"); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("second scan for the same device must be refused, got %v", err)
	}
	// A third device hits the global cap.
	if _, err := g.Acquire("dev-c"); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("global cap must refuse a third device, got %v", err)
	}
	ra()
	rb()
}
