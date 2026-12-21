package deviceaccess

import (
	"context"
	"errors"
	"sync"
	"time"
)

// This file is the device data plane: a bidirection TCP stream that the server
// opens THROUGH a device (connector / native client) to a service the user has
// registered on that device.
//
// Shape: the stream rides the SAME authenticated device WebSocket that carries
// probe/scan commands, as three extra control frames
//
//	stream_open  server → device  {stream_id, service_id, host, port}
//	stream_ready device → server  {stream_id, ok, error}     (dial result)
//	stream_close either  → other  {stream_id}
//
// and two data frames carrying raw bytes (base64 in a JSON text frame, so the
// one-text-frame channel stays uniform — a binary frame would need a second
// code path on every client):
//
//	stream_data  both directions {stream_id, data}
//
// No raw host:port from a caller ever reaches the device: the open frame names
// a service_id, and the device only dials the host/port the server already
// vetted as that service's registered endpoint. A stream is bound to the live
// session that was current when it opened — a superseded/revoked connection is
// closed and every stream on it dies with it.

// ErrStreamRefused means the device could not dial the service endpoint.
var ErrStreamRefused = errors.New("the device could not open the stream")

// ErrStreamLimit means the device (or the server) is at its stream cap.
var ErrStreamLimit = errors.New("too many open streams")

// ErrStreamNotFound means no live stream carries that id.
var ErrStreamNotFound = errors.New("stream not found")

// StreamCommand is the server → device open/dial frame. It mirrors the probe
// command's narrowness: a service id plus the endpoint the device should dial
// (the device re-checks that this matches the service it knows).
type StreamCommand struct {
	StreamID  string `json:"stream_id"`
	ServiceID string `json:"service_id"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
}

// StreamFrame is one server ↔ device stream frame after the open handshake.
// Kind is "data" or "close". Data is base64 (encoding/json does standard
// base64 for []byte) so a text frame can carry arbitrary bytes.
type StreamFrame struct {
	StreamID string `json:"stream_id"`
	Kind     string `json:"kind"` // "open" | "data" | "close"
	// ServiceID / Host / Port are filled only for "open": the target endpoint
	// the server already vetted as that registered service. A data/close frame
	// carries none of them.
	ServiceID string `json:"service_id,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	Data      []byte `json:"data,omitempty"`
}

// stream is one open device stream inside liveSession.
type stream struct {
	id        string
	serviceID string
	deviceID  string

	// fromDevice is fed by the device → server frames; the caller reads it as
	// the response body. Closed when the device sends "close" or the session
	// dies.
	fromDevice chan []byte
	// deviceClosed is closed when the device ended its side (the response body
	// is complete) — separate from the session dying, so the caller can tell
	// "target finished" from "channel died".
	deviceClosed chan struct{}
	// serverClosed is closed when the server side gave up on the stream
	// (caller cancelled / wrote EOF); the device is told "close".
	serverClosed bool
	mu           sync.Mutex
	closeOnce    sync.Once
	done         chan struct{}
}

// StreamSender writes one stream frame to a device connection. The session
// supplies it (it owns the socket's write mutex).
type StreamSender func(StreamFrame) bool

// liveStreams is the per-broker stream table.
type liveStreams struct {
	mu    sync.Mutex
	items map[string]*stream
}

func newLiveStreams() *liveStreams {
	return &liveStreams{items: map[string]*stream{}}
}

// maxStreamsPerDevice caps concurrent streams on one device. A stream holds a
// socket on the device side and two pump goroutines here; without a cap a
// misbehaving caller (or a retry loop) exhausts both.
const maxStreamsPerDevice = 16

// add registers s, refusing when the device is already at its cap.
func (t *liveStreams) add(s *stream) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, cur := range t.items {
		if cur.deviceID == s.deviceID {
			n++
		}
	}
	if n >= maxStreamsPerDevice {
		return ErrStreamLimit
	}
	t.items[s.id] = s
	return nil
}

func (t *liveStreams) get(id string) *stream {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.items[id]
}

func (t *liveStreams) remove(id string) {
	t.mu.Lock()
	delete(t.items, id)
	t.mu.Unlock()
}

// removeDevice drops every stream belonging to deviceID (used when its session
// dies). Each stream is closed so its reader sees the end.
func (t *liveStreams) removeDevice(deviceID string) {
	t.mu.Lock()
	var gone []*stream
	for id, s := range t.items {
		if s.deviceID == deviceID {
			gone = append(gone, s)
			delete(t.items, id)
		}
	}
	t.mu.Unlock()
	for _, s := range gone {
		s.finish()
	}
}

// removeAll drops every stream (broker shutdown). Each one is finished so any
// reader unblocks.
func (t *liveStreams) removeAll() {
	t.mu.Lock()
	items := t.items
	t.items = map[string]*stream{}
	t.mu.Unlock()
	for _, s := range items {
		s.finish()
	}
}

func (t *liveStreams) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.items)
}

// finish closes the stream exactly once: the reader sees the end of the
// response body and every waiter unblocks.
func (s *stream) finish() {
	s.closeOnce.Do(func() {
		close(s.deviceClosed)
		close(s.done)
	})
}

// deliver hands bytes from the device to the reader. Returns false when the
// stream is already finished (the caller should stop reading).
//
// It NEVER blocks: it runs on the device's single WebSocket read loop, and a
// caller that stops reading (a slow browser) must not freeze probe/scan and
// every other stream on that device. When the buffer is full the stream is
// failed instead — the reader sees the end, the caller closes it, and the
// device is told to drop its dialed socket.
func (s *stream) deliver(b []byte) bool {
	select {
	case <-s.deviceClosed:
		return false
	default:
	}
	select {
	case s.fromDevice <- b:
		return true
	case <-s.deviceClosed:
		return false
	default:
		// Buffer full: fail the stream rather than blocking the read loop.
		s.finish()
		return false
	}
}

// Read waits for the next chunk of the response direction. ok=false means the
// device ended the stream.
//
// Buffered chunks are drained BEFORE the closed signal is honoured: the device
// can send data and then close, and a plain select over both ready cases would
// pick randomly and silently drop the tail of the response.
func (s *stream) Read(ctx context.Context) ([]byte, bool) {
	select {
	case b := <-s.fromDevice:
		return b, true
	default:
	}
	select {
	case b := <-s.fromDevice:
		return b, true
	case <-s.deviceClosed:
		// One last drain: a chunk may have landed between the first check and
		// the close becoming visible.
		select {
		case b := <-s.fromDevice:
			return b, true
		default:
			return nil, false
		}
	case <-ctx.Done():
		return nil, false
	}
}

// Done is closed when the stream ends (either side).
func (s *stream) Done() <-chan struct{} { return s.done }

// ID is the stream's opaque id (shared with the device).
func (s *stream) ID() string { return s.id }

// OpenStream sends a stream_open command to deviceID and waits for the
// device's stream_ready answer (via ResolveStreamReady). It returns a handle
// whose Read drains the response direction and whose Close tells the device to
// close its dialed socket.
//
// timeout bounds the dial handshake only; the stream itself lives until either
// side closes it or the device session dies.
func (b *Broker) OpenStream(ctx context.Context, deviceID string, cmd StreamCommand, timeout time.Duration) (*stream, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	session := b.Session(deviceID)
	if session == nil {
		return nil, ErrDeviceOffline
	}
	send := session.streamSender()
	if send == nil {
		return nil, ErrUnsupportedCommand
	}
	if cmd.StreamID == "" {
		id, err := newID()
		if err != nil {
			return nil, err
		}
		cmd.StreamID = id
	}

	s := &stream{
		id:           cmd.StreamID,
		serviceID:    cmd.ServiceID,
		deviceID:     deviceID,
		fromDevice:   make(chan []byte, 16),
		deviceClosed: make(chan struct{}),
		done:         make(chan struct{}),
	}
	if err := b.streams.add(s); err != nil {
		return nil, err
	}

	// The open handshake reuses the session's pending table: the device answers
	// stream_ready with the same id, which ResolveStreamReady completes.
	ready := make(chan DeviceResult, 1)
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		b.streams.remove(s.id)
		return nil, ErrDeviceOffline
	}
	session.pending[cmd.StreamID] = ready
	session.mu.Unlock()
	defer func() {
		session.mu.Lock()
		delete(session.pending, cmd.StreamID)
		session.mu.Unlock()
	}()

	if !send(StreamFrame{
		StreamID: cmd.StreamID, Kind: "open",
		ServiceID: cmd.ServiceID, Host: cmd.Host, Port: cmd.Port,
	}) {
		b.streams.remove(s.id)
		return nil, ErrDeviceOffline
	}

	// abandon forgets the stream and tells the device to drop its dialed socket.
	// A timeout/cancel can happen AFTER the device already dialed (stream_ready
	// in flight), and without this close the device would keep the socket and
	// its pump goroutine alive for a stream the server no longer tracks.
	abandon := func() {
		b.streams.remove(s.id)
		s.finish()
		send(StreamFrame{StreamID: cmd.StreamID, Kind: "close"})
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res, ok := <-ready:
		if !ok {
			abandon()
			return nil, ErrDeviceOffline
		}
		if !res.OK {
			// The device refused to dial: the stream never existed, so finish it
			// too (not just remove it from the table) — otherwise anyone holding
			// Done() would wait forever. No close frame is needed: the device
			// already said it did not open anything.
			b.streams.remove(s.id)
			s.finish()
			if res.Error != "" {
				return nil, errors.New(res.Error)
			}
			return nil, ErrStreamRefused
		}
		return s, nil
	case <-timer.C:
		abandon()
		return nil, ErrDispatchTimeout
	case <-session.done:
		abandon()
		return nil, ErrDeviceOffline
	case <-ctx.Done():
		abandon()
		return nil, ctx.Err()
	}
}

// CloseStream tells the device to close its dialed socket for streamID and
// forgets the stream here. Idempotent.
func (b *Broker) CloseStream(streamID string) {
	s := b.streams.get(streamID)
	if s == nil {
		return
	}
	s.mu.Lock()
	already := s.serverClosed
	s.serverClosed = true
	s.mu.Unlock()
	if !already {
		if session := b.Session(s.deviceID); session != nil {
			if send := session.streamSender(); send != nil {
				send(StreamFrame{StreamID: streamID, Kind: "close"})
			}
		}
	}
	b.streams.remove(streamID)
	s.finish()
}

// DeliverStreamToDevice sends caller bytes down to the device's dialed socket
// as a stream_data frame. Returns false when the session is gone or refuses the
// frame (the caller's stream is then dead too).
func (b *Broker) DeliverStreamToDevice(streamID string, data []byte) bool {
	s := b.streams.get(streamID)
	if s == nil {
		return false
	}
	session := b.Session(s.deviceID)
	if session == nil {
		return false
	}
	send := session.streamSender()
	if send == nil {
		return false
	}
	return send(StreamFrame{StreamID: streamID, Kind: "data", Data: data})
}

// DeliverStreamData feeds a device → server stream_data frame to its stream,
// but only when the frame came from the device the stream belongs to. A stream
// is bound to the device that opened it: a different device must not be able to
// inject bytes into (or close) someone else's stream. Returns false when the
// stream is unknown, owned by another device, or already finished.
func (b *Broker) DeliverStreamData(deviceID, streamID string, data []byte) bool {
	s := b.streams.get(streamID)
	if s == nil || s.deviceID != deviceID {
		return false
	}
	return s.deliver(data)
}

// CloseStreamFromDevice marks the response direction complete: the device's
// dialed socket closed. Only the owning device may do this. The stream stays in
// the table until the caller's Close (so a Read drains what is buffered first).
func (b *Broker) CloseStreamFromDevice(deviceID, streamID string) {
	s := b.streams.get(streamID)
	if s == nil || s.deviceID != deviceID {
		return
	}
	// finish() ends the response direction (the caller's Read drains what is
	// buffered, then sees the end). The stream stays in the table until the
	// caller's CloseStream removes it — that is what keeps the per-device cap
	// honest while the caller is still draining, and what makes its deferred
	// CloseStream a real teardown instead of a no-op.
	s.finish()
}

// ActiveStreams reports the number of live streams (tests / diagnostics).
func (b *Broker) ActiveStreams() int { return b.streams.count() }
