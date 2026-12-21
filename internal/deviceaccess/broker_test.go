package deviceaccess

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestBrokerDispatchesOnlyToCurrentSessionAndSupersedesOld(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	var got []DeviceCommand
	send := func(cmd DeviceCommand) bool {
		mu.Lock()
		got = append(got, cmd)
		mu.Unlock()
		return true
	}
	old := b.Attach("dev-1", 1, send)
	if !b.IsOnline("dev-1") {
		t.Fatal("device must be online after attach")
	}

	done := make(chan DeviceResult, 1)
	go func() {
		res, err := b.Dispatch(context.Background(), "dev-1", DeviceCommand{Type: "probe", Host: "10.0.0.2", Port: 22}, 2*time.Second)
		if err != nil {
			t.Errorf("dispatch: %v", err)
			return
		}
		done <- res
	}()

	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command was not delivered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	cmd := got[0]
	mu.Unlock()
	if cmd.ID == "" || cmd.Host != "10.0.0.2" || cmd.Port != 22 {
		t.Fatalf("unexpected command %+v", cmd)
	}
	if !old.Resolve(DeviceResult{ID: cmd.ID, OK: true, Reachable: true}) {
		t.Fatal("resolve should succeed")
	}
	select {
	case res := <-done:
		if !res.OK || !res.Reachable {
			t.Fatalf("unexpected result %+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("dispatch did not return")
	}

	// A second connection for the same device supersedes the first.
	_ = b.Attach("dev-1", 2, send)
	if old.Resolve(DeviceResult{ID: "x"}) {
		t.Fatal("stale session must not resolve")
	}
	b.Detach(old)
	if !b.IsOnline("dev-1") {
		t.Fatal("detaching a stale session must not clear the current one")
	}
}

func TestBrokerOfflineAndTimeout(t *testing.T) {
	b := NewBroker()
	if _, err := b.Dispatch(context.Background(), "missing", DeviceCommand{Type: "probe"}, time.Second); err != ErrDeviceOffline {
		t.Fatalf("want ErrDeviceOffline, got %v", err)
	}
	blocked := b.Attach("dev-2", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(blocked)
	if _, err := b.Dispatch(context.Background(), "dev-2", DeviceCommand{Type: "probe"}, 30*time.Millisecond); err != ErrDispatchTimeout {
		t.Fatalf("want ErrDispatchTimeout, got %v", err)
	}
}
