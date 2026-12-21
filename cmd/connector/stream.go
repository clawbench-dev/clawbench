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

// Stream data plane on the connector side.
//
// The server opens a stream with a stream_open frame naming a service id and
// the endpoint the device should dial. The connector dials it, answers
// stream_ready, then pumps bytes both ways as stream_data frames until either
// side closes.
//
// The connector does NOT trust a host/port from the caller: it only dials the
// endpoint the server named as a registered service, and it re-checks the
// shape (a host and a 1-65535 port) before dialing.

// streamFrame is one stream frame in either direction.
type streamFrame struct {
	Type      string `json:"type"` // stream_open | stream_data | stream_close | stream_ready
	StreamID  string `json:"stream_id"`
	ServiceID string `json:"service_id,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	Data      []byte `json:"data,omitempty"`
	OK        bool   `json:"ok,omitempty"`
	Error     string `json:"error,omitempty"`
}

// streams owns the connector's open streams. A single write mutex serialises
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
}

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

// maxConnectorStreams caps how many streams this connector will hold open at
// once. The server already caps per-device streams (16); this is the device-side
// backstop, so a misbehaving or hostile server cannot make the connector open
// an unbounded number of sockets/goroutines.
const maxConnectorStreams = 32

// handleOpen dials the endpoint and starts the device → server pump.
func (s *streams) handleOpen(ctx context.Context, f streamFrame) {
	if f.Host == "" || f.Port <= 0 || f.Port > 65535 {
		_ = s.write(streamFrame{Type: "stream_ready", StreamID: f.StreamID, OK: false, Error: "invalid target"})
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
	if len(s.open) >= maxConnectorStreams {
		s.mu.Unlock()
		_ = s.write(streamFrame{Type: "stream_ready", StreamID: f.StreamID, OK: false, Error: "too many open streams"})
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
		_ = s.write(streamFrame{Type: "stream_ready", StreamID: f.StreamID, OK: false, Error: "目标端口不可达"})
		return
	}
	s.mu.Lock()
	if s.open[f.StreamID] != pending {
		// A stream_close (or a duplicate open) took the slot while we dialed.
		s.mu.Unlock()
		_ = raw.Close()
		_ = s.write(streamFrame{Type: "stream_ready", StreamID: f.StreamID, OK: false, Error: "stream closed"})
		return
	}
	cs := &connStream{id: f.StreamID, conn: raw, done: make(chan struct{})}
	s.open[f.StreamID] = cs
	s.mu.Unlock()
	if err := s.write(streamFrame{Type: "stream_ready", StreamID: f.StreamID, OK: true}); err != nil {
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
		n, err := cs.conn.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if wErr := s.write(streamFrame{Type: "stream_data", StreamID: id, Data: chunk}); wErr != nil {
				s.drop(id)
				return
			}
		}
		if err != nil {
			_ = s.write(streamFrame{Type: "stream_close", StreamID: id})
			s.drop(id)
			return
		}
	}
}

// handleData writes caller bytes to the dialed socket.
//
// The write is bounded by a deadline: this runs on the device's single
// WebSocket read loop, so a target that stops reading must not freeze
// probe/scan and every other stream on this connector. A timed-out write fails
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
		_ = s.write(streamFrame{Type: "stream_close", StreamID: f.StreamID})
		s.drop(f.StreamID)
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
	case "stream_open":
		go s.handleOpen(ctx, f)
		return true
	case "stream_data":
		s.handleData(f)
		return true
	case "stream_close":
		s.drop(f.StreamID)
		return true
	}
	return false
}
