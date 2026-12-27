package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Stream data plane on the bridge side.
//
// The server opens a stream with a stream_open frame naming an endpoint the
// bridge should dial (or a serial port to open). The bridge dials it, answers
// stream_ready, then pumps bytes both ways as stream_data frames until either
// side closes.
//
// The bridge does NOT trust a host/port from the caller blindly: the target is
// whatever the server registered for that mapping (the bridge only ever dials
// what the server tells it to), and it re-checks the shape (a host and a
// 1-65535 port) before dialing.

// Stream frame types (the wire values). Named so a typo cannot silently send a
// frame nobody parses.
const (
	frameOpen   = "stream_open"
	frameReady  = "stream_ready"
	frameData   = "stream_data"
	frameClose  = "stream_close"
	frameCredit = "stream_credit"
)

// streamFrame is one stream frame in either direction.
type streamFrame struct {
	Type      string `json:"type"` // stream_open | stream_data | stream_close | stream_ready | stream_credit
	StreamID  string `json:"stream_id"`
	ServiceID string `json:"service_id,omitempty"`
	// Protocol is ssh or serial; Params is the protocol-specific open payload
	// (serial: port path + baud/format). Both come from the server's registered
	// service record, which the device treats as authoritative.
	Protocol string         `json:"protocol,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
	Host     string         `json:"host,omitempty"`
	Port     int            `json:"port,omitempty"`
	Data     []byte         `json:"data,omitempty"`
	// Bytes is the credit granted to the peer (stream_credit).
	Bytes int    `json:"bytes,omitempty"`
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

// streams owns the bridge's open streams. A single write mutex serializes
// every frame on the device socket (commands and stream frames alike).
type streams struct {
	mu      sync.Mutex
	writeMu *sync.Mutex
	// send writes one stream frame to the device socket. Injected so the pump
	// logic can be unit-tested without a websocket.
	send func(streamFrame) error
	open map[string]*connStream
}

// connStream is one dialed socket plus its pump goroutine.
type connStream struct {
	id   string
	conn net.Conn
	// done is closed when the pump ends (target closed or a stream_close came).
	done chan struct{}
	once sync.Once

	// credit is how many bytes this side may still send before the server has
	// to grant more (stream_credit). Guarded by streams.mu: the pump goroutine
	// and the read loop both touch it.
	credit int

	// Inbound streams (a connection accepted on a listener the server asked for)
	// start unready: the pump waits for the server's stream_ready before moving
	// bytes. listenPort is the port the connection arrived on (0 = dialed).
	listenPort int
	readyCh    chan bool
	ready      bool
}

// streamCreditInitial is the send credit a stream starts with (design §3.3:
// 256 KB each way). The sender stops reading its source at zero and resumes on
// a stream_credit frame.
const streamCreditInitial = 256 * 1024

func (c *connStream) close() {
	c.once.Do(func() {
		close(c.done)
		// conn is nil for a slot reserved before dialing (and after a dial that
		// never happened) — closing such a slot must not panic.
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

func newStreams(conn *websocket.Conn, writeMu *sync.Mutex) *streams {
	return &streams{writeMu: writeMu, open: map[string]*connStream{}, send: func(f streamFrame) error {
		payload, err := json.Marshal(f)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return conn.Write(ctx, websocket.MessageText, payload)
	}}
}

// newStreamsWithSender builds a streams whose frames go to an injected sender
// (tests). No websocket involved.
func newStreamsWithSender(send func(streamFrame) error) *streams {
	return &streams{writeMu: &sync.Mutex{}, open: map[string]*connStream{}, send: send}
}

// write sends one stream frame (the injected sender owns the mutex).
func (s *streams) write(f streamFrame) error {
	return s.send(f)
}

// maxBridgeStreams caps how many streams this bridge will hold open at once.
// The server already caps per-device streams (64) and globally (512); this is
// the device-side backstop so a misbehaving server cannot make the bridge open
// an unbounded number of sockets/goroutines. 32 was far too tight: one browser
// page opens half a dozen connections by itself, and serial streams kept open
// after a disconnect count too.
const maxBridgeStreams = 256

// handleOpen dials the endpoint and starts the device → server pump.
func (s *streams) handleOpen(ctx context.Context, f streamFrame) {
	if f.Host == "" || f.Port <= 0 || f.Port > 65535 {
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "invalid target"})
		return
	}
	// Reserve a slot BEFORE dialing: several stream_open frames run in their
	// own goroutines, so checking the cap, dialing and inserting under three
	// separate locks let that many dials pass the check together and push the
	// open count past the cap. A pending entry (conn == nil) holds the slot;
	// a duplicate id drops the old stream first (otherwise its socket leaks).
	s.mu.Lock()
	if prev, dup := s.open[f.StreamID]; dup {
		delete(s.open, f.StreamID)
		s.mu.Unlock()
		prev.close()
		s.mu.Lock()
	}
	if len(s.open) >= maxBridgeStreams {
		s.mu.Unlock()
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "too many open streams"})
		return
	}
	pending := &connStream{id: f.StreamID, done: make(chan struct{})}
	s.open[f.StreamID] = pending
	s.mu.Unlock()

	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := (&netDialer{}).DialContext(dctx, "tcp", net.JoinHostPort(f.Host, fmt.Sprintf("%d", f.Port)))
	if err != nil {
		s.drop(f.StreamID)
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "目标端口不可达"})
		return
	}
	s.mu.Lock()
	if s.open[f.StreamID] != pending {
		// A stream_close (or a duplicate open) took the slot while we dialed.
		s.mu.Unlock()
		_ = raw.Close()
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "stream closed"})
		return
	}
	cs := &connStream{id: f.StreamID, conn: raw, done: make(chan struct{}), credit: streamCreditInitial}
	s.open[f.StreamID] = cs
	s.mu.Unlock()
	if err := s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: true}); err != nil {
		s.drop(f.StreamID)
		return
	}
	go s.pump(f.StreamID, cs)
}

// pump reads the dialed socket and forwards chunks to the server as
// stream_data, then tells the server the stream ended.
func (s *streams) pump(id string, cs *connStream) {
	buf := make([]byte, 32*1024)
	for {
		// Credit gate (design §3.3): stop reading the source when the server
		// has not granted room. Wait on the stream's done so a close wakes us.
		if !s.waitForCredit(cs) {
			return
		}
		n, err := cs.conn.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if wErr := s.write(streamFrame{Type: frameData, StreamID: id, Data: chunk}); wErr != nil {
				s.drop(id)
				return
			}
			s.mu.Lock()
			cs.credit -= n
			s.mu.Unlock()
		}
		if err != nil {
			_ = s.write(streamFrame{Type: frameClose, StreamID: id})
			s.drop(id)
			return
		}
	}
}

// waitForCredit blocks until the stream has send credit again, or returns
// false when the stream was closed while waiting.
func (s *streams) waitForCredit(cs *connStream) bool {
	for {
		s.mu.Lock()
		credit := cs.credit
		s.mu.Unlock()
		if credit > 0 {
			return true
		}
		select {
		case <-cs.done:
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// handleData writes caller bytes to the dialed socket.
//
// The write is bounded by a deadline: this runs on the device's single
// WebSocket read loop, so a target that stops reading must not freeze
// probe/scan and every other stream on this bridge. A timed-out write fails
// the stream instead.
func (s *streams) handleData(f streamFrame) {
	s.mu.Lock()
	cs := s.open[f.StreamID]
	s.mu.Unlock()
	if cs == nil {
		return
	}
	_ = cs.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := cs.conn.Write(f.Data); err != nil {
		_ = s.write(streamFrame{Type: frameClose, StreamID: f.StreamID})
		s.drop(f.StreamID)
		return
	}
	// The bytes are consumed: hand the credit back to the server (design §3.3).
	// Without this the server stops after its initial 256KB.
	if n := len(f.Data); n > 0 {
		_ = s.write(streamFrame{Type: frameCredit, StreamID: f.StreamID, Bytes: n})
	}
}

// ── inbound streams (a connection accepted on a listener the server asked for) ──

// registerInbound reserves a slot for an accepted connection and announces it
// to the server. It reports false when the stream cap is reached or the frame
// could not be written.
func (s *streams) registerInbound(id string, conn net.Conn, listenPort int) bool {
	s.mu.Lock()
	if len(s.open) >= maxBridgeStreams {
		s.mu.Unlock()
		return false
	}
	cs := &connStream{
		id:         id,
		conn:       conn,
		done:       make(chan struct{}),
		credit:     streamCreditInitial,
		listenPort: listenPort,
		readyCh:    make(chan bool, 1),
	}
	s.open[id] = cs
	s.mu.Unlock()

	if err := s.write(streamFrame{Type: frameOpen, StreamID: id, Port: listenPort}); err != nil {
		s.drop(id)
		return false
	}
	return true
}

// waitReady blocks until the server confirmed the target was dialed.
func (s *streams) waitReady(id string, timeout time.Duration) bool {
	s.mu.Lock()
	cs := s.open[id]
	s.mu.Unlock()
	if cs == nil || cs.readyCh == nil {
		return false
	}
	select {
	case ok := <-cs.readyCh:
		if !ok {
			return false
		}
		s.mu.Lock()
		cs.ready = true
		s.mu.Unlock()
		return true
	case <-time.After(timeout):
		return false
	case <-cs.done:
		return false
	}
}

// stream returns the slot for id (nil when absent).
func (s *streams) stream(id string) *connStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[id]
}

// dropByListenPort drops every stream accepted on listenPort (listener closed).
func (s *streams) dropByListenPort(listenPort int) {
	s.mu.Lock()
	var ids []string
	for id, cs := range s.open {
		if cs.listenPort == listenPort {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.drop(id)
	}
}

// dropAllInbound drops every inbound stream (device socket died).
func (s *streams) dropAllInbound() {
	s.mu.Lock()
	var ids []string
	for id, cs := range s.open {
		if cs.listenPort > 0 {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.drop(id)
	}
}

// drop closes and forgets one stream.
func (s *streams) drop(id string) {
	s.mu.Lock()
	cs := s.open[id]
	delete(s.open, id)
	s.mu.Unlock()
	if cs != nil {
		cs.close()
	}
}

// closeAll closes every open stream (used when the device socket dies).
func (s *streams) closeAll() {
	s.mu.Lock()
	items := s.open
	s.open = map[string]*connStream{}
	s.mu.Unlock()
	for _, cs := range items {
		cs.close()
	}
}

// dispatch handles one stream frame; returns true when the frame was a stream
// frame (so the caller does not treat it as a command).
func (s *streams) dispatch(ctx context.Context, f streamFrame) bool {
	switch f.Type {
	case frameOpen:
		if f.Protocol == "serial" {
			go s.handleSerialOpen(f)
			return true
		}
		go s.handleOpen(ctx, f)
		return true
	case frameReady:
		// Server's answer to an inbound stream_open (a connection we accepted).
		s.mu.Lock()
		cs := s.open[f.StreamID]
		s.mu.Unlock()
		if cs != nil && cs.readyCh != nil {
			select {
			case cs.readyCh <- f.OK:
			default:
			}
		}
		return true
	case frameData:
		s.handleData(f)
		return true
	case frameClose:
		s.drop(f.StreamID)
		return true
	case frameCredit:
		// The server consumed what we sent and grants more send credit.
		s.mu.Lock()
		if cs := s.open[f.StreamID]; cs != nil {
			cs.credit += f.Bytes
		}
		s.mu.Unlock()
		return true
	}
	return false
}
