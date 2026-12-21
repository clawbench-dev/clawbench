package deviceaccess

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestOpenStreamHandshakeAndData runs the happy path: the device acknowledges,
// sends two chunks, then closes; the caller reads both chunks and sees the end.
func TestOpenStreamHandshakeAndData(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	var sent []StreamFrame
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)

	send := func(f StreamFrame) bool {
		mu.Lock()
		sent = append(sent, f)
		mu.Unlock()
		// Answer the open handshake like a real device would.
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	}
	session.SetStreamSender(send)

	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer b.CloseStream(s.id)

	// The open frame carries the service endpoint (never a caller-chosen one).
	mu.Lock()
	if len(sent) != 1 || sent[0].Kind != "open" {
		t.Fatalf("expected one open frame, got %+v", sent)
	}
	mu.Unlock()

	if !b.DeliverStreamData("dev-1", s.id, []byte("hello")) {
		t.Fatal("deliver first chunk")
	}
	if !b.DeliverStreamData("dev-1", s.id, []byte(" world")) {
		t.Fatal("deliver second chunk")
	}
	b.CloseStreamFromDevice("dev-1", s.id)

	var got []byte
	for {
		chunk, ok := s.Read(context.Background())
		if !ok {
			break
		}
		got = append(got, chunk...)
	}
	if string(got) != "hello world" {
		t.Fatalf("got %q", got)
	}
}

// TestOpenStreamRefusedByDevice: a device that cannot dial answers ok=false and
// OpenStream returns an error, not a dead stream.
func TestOpenStreamRefusedByDevice(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)

	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: false, Error: "connection refused"})
		}
		return true
	})
	_, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "svc-1", Host: "10.0.0.2", Port: 22}, 2*time.Second)
	if err == nil {
		t.Fatal("a refused dial must fail the open")
	}
	if b.ActiveStreams() != 0 {
		t.Fatalf("a refused stream must not linger: %d", b.ActiveStreams())
	}
}

// TestOpenStreamOffline: no live connection → ErrDeviceOffline, no stream.
func TestOpenStreamOffline(t *testing.T) {
	b := NewBroker()
	_, err := b.OpenStream(context.Background(), "nope", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, time.Second)
	if err != ErrDeviceOffline {
		t.Fatalf("want ErrDeviceOffline, got %v", err)
	}
}

// TestStreamsDieWithTheirSession: detaching (or revoking) the device ends every
// stream it carried, so a reader does not hang on a dead channel.
func TestStreamsDieWithTheirSession(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			mu.Lock()
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
			mu.Unlock()
		}
		return true
	})
	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}

	done := make(chan struct{})
	go func() {
		_, ok := s.Read(context.Background())
		if ok {
			t.Error("read must end when the session dies")
		}
		close(done)
	}()

	b.Disconnect("dev-1")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reader did not unblock when the device session died")
	}
	if b.ActiveStreams() != 0 {
		t.Fatalf("streams must be dropped with the session: %d", b.ActiveStreams())
	}
}

// TestStreamLimitPerDevice: the 17th concurrent stream on one device is refused
// (a stream holds a device-side socket and two pump goroutines).
func TestStreamLimitPerDevice(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			mu.Lock()
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
			mu.Unlock()
		}
		return true
	})
	var opened []*stream
	for i := 0; i < maxStreamsPerDevice; i++ {
		s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second)
		if err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
		opened = append(opened, s)
	}
	if _, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second); err != ErrStreamLimit {
		t.Fatalf("want ErrStreamLimit, got %v", err)
	}
	for _, s := range opened {
		b.CloseStream(s.id)
	}
}

// TestCloseStreamSendsCloseFrame: the device is told to close its dialed
// socket when the server tears the stream down.
func TestCloseStreamSendsCloseFrame(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	var sent []StreamFrame
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		mu.Lock()
		sent = append(sent, f)
		mu.Unlock()
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})
	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	b.CloseStream(s.id)
	b.CloseStream(s.id) // idempotent

	mu.Lock()
	defer mu.Unlock()
	closes := 0
	for _, f := range sent {
		if f.Kind == "close" {
			closes++
		}
	}
	if closes != 1 {
		t.Fatalf("want exactly one close frame, got %d (%+v)", closes, sent)
	}
}

// TestStreamDataForUnknownIDIsDropped: a late data frame (stream already gone)
// is ignored, not an error.
func TestStreamDataForUnknownIDIsDropped(t *testing.T) {
	b := NewBroker()
	if b.DeliverStreamData("dev-1", "ghost", []byte("x")) {
		t.Fatal("data for an unknown stream must be reported as undelivered")
	}
	b.CloseStreamFromDevice("dev-1", "ghost") // no panic
}

// TestStreamIsBoundToItsOwningDevice: a stream belongs to the device that
// opened it — another device cannot inject bytes into it or close it.
func TestStreamIsBoundToItsOwningDevice(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			mu.Lock()
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
			mu.Unlock()
		}
		return true
	})
	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "10.0.0.2", Port: 22}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer b.CloseStream(s.ID())

	// The owner can deliver; a different device cannot.
	if b.DeliverStreamData("dev-2", s.ID(), []byte("injected")) {
		t.Fatal("another device must not deliver into dev-1's stream")
	}
	b.CloseStreamFromDevice("dev-2", s.ID())
	select {
	case <-s.Done():
		t.Fatal("another device must not be able to close dev-1's stream")
	default:
	}
	if !b.DeliverStreamData("dev-1", s.ID(), []byte("ok")) {
		t.Fatal("the owning device must be able to deliver")
	}
}
