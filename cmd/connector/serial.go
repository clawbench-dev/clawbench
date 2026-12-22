package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"go.bug.st/serial"
)

// Serial data plane on the connector side.
//
// A serial service is opened exactly like a TCP one: the server sends a
// stream_open naming the service id plus the serial parameters, the connector
// opens the port and answers stream_ready, then pumps bytes both ways as
// stream_data frames.
//
// The port is EXCLUSIVE (design §4.4): a second open of the same port must fail
// with serial_busy, not appear to work and do nothing. The device also reports
// the other failure kinds separately (serial_not_found / serial_no_permission /
// serial_params_invalid / serial_io_error) so the UI can say what went wrong.

// Serial error codes the device reports (design §4.4). The server passes them
// through verbatim; they are a closed set the UI maps to sentences.
const (
	serialErrBusy       = "serial_busy"
	serialErrNotFound   = "serial_not_found"
	serialErrPermission = "serial_no_permission"
	serialErrParams     = "serial_params_invalid"
	serialErrIO         = "serial_io_error"
)

// serialOpenParams is the serial half of a stream_open frame.
type serialOpenParams struct {
	Port     string `json:"port"`
	Baud     int    `json:"baud"`
	DataBits int    `json:"data_bits"`
	Parity   string `json:"parity"`
	StopBits int    `json:"stop_bits"`
	Flow     string `json:"flow"`
}

// openSerial opens one serial port with the given parameters, returning a
// reader/writer (a serial.Port) or a classified serial_* error.
//
// openSerialPort is a variable so tests can inject a fake port (no real UART on
// CI). It returns (io.ReadWriteCloser, error).
var openSerialPort = func(p serialOpenParams) (io.ReadWriteCloser, error) {
	mode := &serial.Mode{
		BaudRate: p.Baud,
		DataBits: p.DataBits,
		Parity:   parityOf(p.Parity),
		StopBits: stopBitsOf(p.StopBits),
	}
	port, err := serial.Open(p.Port, mode)
	if err != nil {
		return nil, classifySerialOpenErr(p.Port, err)
	}
	// Flow control: go.bug.st/serial sets RTS/CTS via SetMode or the port's
	// own controls; the library exposes no direct "flow control" field in
	// Mode, so RTS/CTS is not enabled here and the port runs with none.
	// (A future revision can enable it through the platform-specific API.)
	_ = p.Flow
	return port, nil
}

func parityOf(p string) serial.Parity {
	switch p {
	case "even":
		return serial.EvenParity
	case "odd":
		return serial.OddParity
	default:
		return serial.NoParity
	}
}

func stopBitsOf(n int) serial.StopBits {
	if n == 2 {
		return serial.TwoStopBits
	}
	return serial.OneStopBit
}

// classifySerialOpenErr turns a serial.Open failure into one of the closed
// serial_* codes. The library's errors are plain strings on Linux/Windows, so
// the classification matches on the text ("no such file", "permission denied",
// "busy"/"in use").
func classifySerialOpenErr(port string, err error) error {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no such file") || strings.Contains(msg, "not found") ||
		strings.Contains(msg, "cannot find") || strings.Contains(msg, "does not exist"):
		return fmt.Errorf("%s: %s", serialErrNotFound, port)
	case strings.Contains(msg, "permission") || strings.Contains(msg, "access is denied"):
		return fmt.Errorf("%s: %s", serialErrPermission, port)
	case strings.Contains(msg, "busy") || strings.Contains(msg, "in use") ||
		strings.Contains(msg, "resource temporarily unavailable"):
		return fmt.Errorf("%s: %s", serialErrBusy, port)
	case strings.Contains(msg, "invalid") || strings.Contains(msg, "unsupported"):
		return fmt.Errorf("%s: %s", serialErrParams, err.Error())
	default:
		return fmt.Errorf("%s: %w", serialErrIO, err)
	}
}

// handleSerialOpen opens the serial port for a stream_open frame whose protocol
// is "serial". It mirrors handleOpen's slot discipline (reserve before opening,
// cap enforced) but reads the parameters from the frame instead of dialing TCP.
func (s *streams) handleSerialOpen(f streamFrame) {
	params, err := serialParamsOf(f)
	if err != nil {
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: serialErrParams})
		return
	}

	// Reserve the slot before opening, same reason as handleOpen: several opens
	// run concurrently and a check-then-open would let them all pass.
	s.mu.Lock()
	if prev, dup := s.open[f.StreamID]; dup {
		delete(s.open, f.StreamID)
		s.mu.Unlock()
		prev.close()
		s.mu.Lock()
	}
	if len(s.open) >= maxConnectorStreams {
		s.mu.Unlock()
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "too many open streams"})
		return
	}
	pending := &connStream{id: f.StreamID, done: make(chan struct{})}
	s.open[f.StreamID] = pending
	s.mu.Unlock()

	port, oErr := openSerialPort(params)
	if oErr != nil {
		s.drop(f.StreamID)
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: oErr.Error()})
		return
	}

	s.mu.Lock()
	if s.open[f.StreamID] != pending {
		// A stream_close (or a duplicate open) took the slot while we opened.
		s.mu.Unlock()
		_ = port.Close()
		_ = s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: false, Error: "stream closed"})
		return
	}
	cs := &connStream{id: f.StreamID, conn: portConn{port}, done: make(chan struct{}), credit: streamCreditInitial}
	s.open[f.StreamID] = cs
	s.mu.Unlock()
	if wErr := s.write(streamFrame{Type: frameReady, StreamID: f.StreamID, OK: true}); wErr != nil {
		s.drop(f.StreamID)
		return
	}
	go s.pumpSerial(f.StreamID, cs)
}

// serialParamsOf reads the serial open parameters out of an open frame.
func serialParamsOf(f streamFrame) (serialOpenParams, error) {
	raw := f.Params
	if raw == nil {
		return serialOpenParams{}, errors.New("missing serial params")
	}
	str := func(k string) string {
		if v, ok := raw[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string, def int) int {
		switch v := raw[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return def
	}
	p := serialOpenParams{
		Port:     strings.TrimSpace(str("port")),
		Baud:     num("baud", 115200),
		DataBits: num("data_bits", 8),
		Parity:   str("parity"),
		StopBits: num("stop_bits", 1),
		Flow:     str("flow"),
	}
	if p.Port == "" {
		return serialOpenParams{}, errors.New("no serial port path")
	}
	if p.Parity == "" {
		p.Parity = "none"
	}
	if p.Flow == "" {
		p.Flow = "none"
	}
	return p, nil
}

// pumpSerial reads the serial port and forwards chunks to the server as
// stream_data, then tells the server the stream ended.
func (s *streams) pumpSerial(id string, cs *connStream) {
	buf := make([]byte, 32*1024)
	for {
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

// portConn adapts a serial port (io.ReadWriteCloser) to the net.Conn-ish shape
// connStream holds: it only needs Read/Write/SetWriteDeadline/Close.
type portConn struct {
	port io.ReadWriteCloser
}

func (c portConn) Read(p []byte) (int, error)  { return c.port.Read(p) }
func (c portConn) Write(p []byte) (int, error) { return c.port.Write(p) }
func (c portConn) Close() error                { return c.port.Close() }
func (c portConn) SetWriteDeadline(time.Time) error {
	// A serial port has no write deadline; the write is bounded by the
	// device-side pump. Accepting and ignoring keeps the shared pump code.
	return nil
}

// The rest of net.Conn: a serial port has no addresses or deadlines, so these
// are stubs that keep the shared pump code (which takes a net.Conn) happy.
func (c portConn) SetDeadline(time.Time) error     { return nil }
func (c portConn) SetReadDeadline(time.Time) error { return nil }
func (c portConn) LocalAddr() net.Addr             { return serialAddr{} }
func (c portConn) RemoteAddr() net.Addr            { return serialAddr{} }

type serialAddr struct{}

func (serialAddr) Network() string { return "serial" }
func (serialAddr) String() string  { return "serial" }
