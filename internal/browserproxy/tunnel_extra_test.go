package browserproxy

import (
	"testing"
	"time"
)

func TestDefaultAndSetDefaultForTest(t *testing.T) {
	if Default() == nil {
		t.Fatal("Default() returned nil")
	}
	h := NewHub()
	restore := SetDefaultForTest(h)
	if Default() != h {
		t.Fatal("SetDefaultForTest did not swap the hub")
	}
	restore()
	if Default() == h {
		t.Fatal("restore did not put the original hub back")
	}
}

func TestHub_DuplicateTunnelIDRefused(t *testing.T) {
	h := NewHub()
	frames := make(chan Frame, 8)
	send := func(f Frame) bool { frames <- f; return true }

	// First open succeeds in registering (dial may fail; we only care that the
	// second open with the same id is refused as a duplicate).
	h.Open("dev-1", "dev-1", "dup", "127.0.0.1", 1, send)
	h.Open("dev-1", "dev-1", "dup", "127.0.0.1", 1, send)

	dup := waitFrame(t, frames, func(f Frame) bool {
		return f.Type == FrameReady && f.TunnelID == "dup" && f.Error == "duplicate tunnel id"
	})
	if dup.OK {
		t.Fatalf("duplicate open reported ok: %+v", dup)
	}
}

func TestHub_DeliverEmptyDataIsIgnored(t *testing.T) {
	h := NewHub()
	frames := make(chan Frame, 8)
	send := func(f Frame) bool { frames <- f; return true }
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", 1, send)
	// Wait for the tunnel to be registered (or dial to fail and remove it).
	time.Sleep(20 * time.Millisecond)

	// An empty chunk must be a no-op: no panic, no state change.
	h.Deliver("dev-1", "t1", nil)
	h.Deliver("dev-1", "t1", []byte{})

	// ApplyCredit with a non-positive value and unknown ids are no-ops.
	h.ApplyCredit("dev-1", "t1", 0)
	h.ApplyCredit("dev-1", "t1", -5)
	h.ApplyCredit("dev-1", "unknown", 100)
	h.ApplyCredit("other-device", "t1", 100)

	// CloseFromDevice for an unknown id is a no-op.
	h.CloseFromDevice("dev-1", "unknown")
	h.Close()
}

func TestHub_ApplyCreditWakesSender(t *testing.T) {
	h := NewHub()
	tun := &tunnel{
		id:         "t1",
		deviceID:   "dev-1",
		send:       func(Frame) bool { return true },
		sendCredit: 0,
		fromDevice: make(chan []byte, 4),
		done:       make(chan struct{}),
		creditWake: make(chan struct{}, 1),
	}
	h.tunnels["t1"] = tun

	got := make(chan bool, 1)
	go func() { got <- h.sendToDevice(tun, []byte("hello")) }()

	// Give the sender a moment to block on the credit wait, then grant credit.
	time.Sleep(30 * time.Millisecond)
	h.ApplyCredit("dev-1", "t1", 100)

	select {
	case ok := <-got:
		if !ok {
			t.Fatal("sendToDevice returned false after credit")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sendToDevice did not wake after credit")
	}
}

func TestSendToDevice_ClosedTunnelReturnsFalse(t *testing.T) {
	h := NewHub()
	tun := &tunnel{
		id:         "t1",
		deviceID:   "dev-1",
		send:       func(Frame) bool { return true },
		sendCredit: 0,
		closed:     true,
		done:       make(chan struct{}),
		creditWake: make(chan struct{}, 1),
	}
	if h.sendToDevice(tun, []byte("x")) {
		t.Fatal("closed tunnel should not send")
	}
}

func TestSendToDevice_DoneChannelStopsWait(t *testing.T) {
	h := NewHub()
	done := make(chan struct{})
	tun := &tunnel{
		id:         "t1",
		deviceID:   "dev-1",
		send:       func(Frame) bool { return true },
		sendCredit: 0,
		done:       done,
		creditWake: make(chan struct{}, 1),
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(done)
	}()
	if h.sendToDevice(tun, []byte("x")) {
		t.Fatal("sendToDevice should stop on tunnel done")
	}
}

func TestHub_OpenReadySendFailureCleansUp(t *testing.T) {
	h := NewHub()
	port := echoServer(t)
	// send returns false for the ready frame, simulating a dead device socket.
	send := func(f Frame) bool { return f.Type != FrameReady }
	h.Open("dev-1", "dev-1", "t1", "127.0.0.1", port, send)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.Active() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tunnel leaked after ready send failure: active=%d", h.Active())
}
