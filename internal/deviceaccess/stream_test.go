package deviceaccess

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	if !errors.Is(err, ErrDeviceOffline) {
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

// TestStreamLimitPerDevice: the 65th concurrent stream on one device is refused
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
	opened := make([]*stream, 0, maxStreamsPerDevice)
	for i := range maxStreamsPerDevice {
		s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second)
		if err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
		opened = append(opened, s)
	}
	if _, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{ServiceID: "s", Host: "h", Port: 22}, 2*time.Second); !errors.Is(err, ErrStreamLimit) {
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

// ── credit-based backpressure (design §3.3) ─────────────────────────────

// TestStreamCreditInitialAndOverflow: a stream starts with 256KB send credit;
// sending past it fails the stream (overflow) instead of buffering without
// bound.
func TestStreamCreditInitialAndOverflow(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})

	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	require.NoError(t, err)
	defer b.CloseStream(s.ID())

	// Sending exactly the initial credit is fine.
	chunk := make([]byte, 32*1024)
	for i := range streamCreditInitial / len(chunk) {
		require.True(t, b.DeliverStreamToDevice(s.ID(), chunk), "chunk %d must fit the initial credit", i)
	}
	// One more byte past the credit fails the stream (overflow): the send is
	// refused and the stream is closed rather than buffering more.
	require.False(t, b.DeliverStreamToDevice(s.ID(), []byte("x")))
	// The stream is gone from the table after the overflow close.
	_, ok := s.Read(context.Background())
	assert.False(t, ok, "an overflowed stream ends its read side")
}

// TestStreamCreditGrantRestoresRoom: the device grants credit back and the
// sender may continue.
func TestStreamCreditGrantRestoresRoom(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})

	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	require.NoError(t, err)
	defer b.CloseStream(s.ID())

	big := make([]byte, streamCreditInitial)
	require.True(t, b.DeliverStreamToDevice(s.ID(), big))
	// Credit exhausted: one more byte is refused.
	require.False(t, b.DeliverStreamToDevice(s.ID(), []byte("x")))

	// A new stream with credit granted back: open again and grant 1KB.
	s2, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	require.NoError(t, err)
	defer b.CloseStream(s2.ID())
	require.True(t, b.ApplyStreamCredit(s2.ID(), 1024))
	require.True(t, b.DeliverStreamToDevice(s2.ID(), make([]byte, 1024)))
}

// TestStreamReceiveCreditCapsTheDevice: the device may only send what the
// server granted; going past the receive credit finishes the stream.
func TestStreamReceiveCreditCapsTheDevice(t *testing.T) {
	b := NewBroker()
	session := b.Attach("dev-1", 1, func(DeviceCommand) bool { return true })
	defer b.Detach(session)
	session.SetStreamSender(func(f StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})

	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	require.NoError(t, err)
	defer b.CloseStream(s.ID())

	// The device sends more than its receive credit in one go: refused.
	huge := make([]byte, streamCreditInitial+1)
	require.False(t, b.DeliverStreamData("dev-1", s.ID(), huge))
	assert.True(t, b.StreamOverflowed(s.ID()))
}

// TestGrantStreamCreditSendsAFrame: granting credit back to the device sends a
// stream_credit frame with the byte count.
func TestGrantStreamCreditSendsAFrame(t *testing.T) {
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

	s, err := b.OpenStream(context.Background(), "dev-1", StreamCommand{
		ServiceID: "svc-1", Host: "10.0.0.2", Port: 22,
	}, 2*time.Second)
	require.NoError(t, err)
	defer b.CloseStream(s.ID())

	require.True(t, b.GrantStreamCredit(s.ID(), 4096))
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, f := range sent {
		if f.Kind == "credit" && f.Bytes == 4096 && f.StreamID == s.ID() {
			found = true
		}
	}
	assert.True(t, found, "a stream_credit frame with bytes=4096 should have been sent: %+v", sent)
}

// TestStreamLimitGlobal: the global cap (512) refuses new streams across devices.
func TestStreamLimitGlobal(t *testing.T) {
	b := NewBroker()
	// Open maxStreamsPerDevice streams on enough devices to reach the global cap.
	opened := 0
	var sessions []*liveSession
	defer func() {
		for _, s := range sessions {
			b.Detach(s)
		}
	}()
	for dev := 0; opened < maxStreamsTotal; dev++ {
		id := fmt.Sprintf("dev-%d", dev)
		sess := b.Attach(id, 1, func(DeviceCommand) bool { return true })
		sessions = append(sessions, sess)
		sess.SetStreamSender(func(f StreamFrame) bool {
			if f.Kind == "open" {
				go sess.Resolve(DeviceResult{ID: f.StreamID, OK: true})
			}
			return true
		})
		for i := 0; i < maxStreamsPerDevice && opened < maxStreamsTotal; i++ {
			if _, err := b.OpenStream(context.Background(), id, StreamCommand{
				ServiceID: "svc", Host: "h", Port: 22,
			}, 2*time.Second); err != nil {
				t.Fatalf("open %d on %s: %v", i, id, err)
			}
			opened++
		}
	}
	// One more on a fresh device is refused by the global cap.
	id := "dev-extra"
	sess := b.Attach(id, 1, func(DeviceCommand) bool { return true })
	sessions = append(sessions, sess)
	sess.SetStreamSender(func(f StreamFrame) bool { return true })
	_, err := b.OpenStream(context.Background(), id, StreamCommand{ServiceID: "svc", Host: "h", Port: 22}, 2*time.Second)
	assert.ErrorIs(t, err, ErrStreamLimit)
}
