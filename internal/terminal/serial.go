package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
)

// ErrSerialDeviceOffline: nothing is listening on the mapping's local port
// (the mapping is disabled, or the bridge that owns the serial line is offline).
var ErrSerialDeviceOffline = errors.New("serial: the device is offline")

// ErrSerialUnsupported: the bridge does not support serial lines. Kept for
// compatibility with the serial error-code set; the mapping path never
// produces it (a serial mapping already implies a serial-capable bridge).
var ErrSerialUnsupported = errors.New("serial: the device does not support serial ports")

// ErrSerialRefused: the serial line could not be opened (busy / not found / no
// permission / bad params).
var ErrSerialRefused = errors.New("serial: the device could not open the port")

// SerialTarget is one serial mapping opened as a terminal tab (design §2.4/§5:
// the byte stream is shown raw — no shell, no echo, no cursor control; what the
// mapping sends is what appears).
type SerialTarget struct {
	// LocalPort is the mapping's loopback listening port. The terminal connects
	// to 127.0.0.1:<LocalPort> like any other TCP client; the server-side
	// listener owns "only one connection at a time" and the busy/offline
	// reporting.
	LocalPort int
}

// serialBackend shows a mapping's serial byte stream in an ordinary terminal
// Session: it implements the same `backend` interface as localBackend and
// sshBackend, so the ring buffer, replay, tabs and xterm rendering are reused
// unchanged.
//
// A serial port has no "process": Wait blocks until the stream ends (Read hits
// EOF), Resize is a no-op (a UART has no window size).
type serialBackend struct {
	conn net.Conn
	// ended is closed when the read loop sees EOF (the mapping closed its
	// side), which unblocks Wait.
	ended chan struct{}
	// closeOnce guards ended: both the EOF path and Terminate may try to close.
	closeOnce sync.Once
}

func (b *serialBackend) Read(p []byte) (int, error) {
	n, err := b.conn.Read(p)
	if err != nil {
		b.markEnded()
	}
	return n, err
}

func (b *serialBackend) Write(p []byte) (int, error) { return b.conn.Write(p) }

// Resize is a no-op: a serial port has no window size (design §5).
func (b *serialBackend) Resize(cols, rows uint16) error { return nil }

// Terminate closes the connection (the mapping ends the serial line).
func (b *serialBackend) Terminate() {
	_ = b.conn.Close()
	b.markEnded()
}

// ForceTerminate is a no-op: Terminate already closed the connection.
func (b *serialBackend) ForceTerminate() {}

// Wait blocks until the stream ends. A serial session has no exit code, so it
// always reports 0.
func (b *serialBackend) Wait() int {
	<-b.ended
	return 0
}

func (b *serialBackend) markEnded() { b.closeOnce.Do(func() { close(b.ended) }) }

func (b *serialBackend) Close() {
	_ = b.conn.Close()
	b.markEnded()
}

// ptyFile is nil: there is no local PTY, so the /proc probes degrade exactly
// as they do for an SSH session (no live cwd, no command-history recording).
func (b *serialBackend) ptyFile() *os.File { return nil }

// NewSerialSession connects to a serial mapping's loopback listener and wraps
// the byte stream in a Session.
//
// The dial happens here, so "nothing listening" (mapping disabled, bridge
// offline) comes back as an error the caller reports before any tab exists.
func NewSerialSession(projectPath string, target SerialTarget, cfg TerminalConfig) (*Session, error) {
	port := target.LocalPort
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("%w: local_port %d is out of range", ErrSerialRefused, port)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	dialer := net.Dialer{Timeout: egressDialTimeout}
	conn, err := dialer.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerialDeviceOffline, err)
	}
	be := &serialBackend{conn: conn, ended: make(chan struct{})}
	return newSession(projectPath, "", KindSerial, be, cfg), nil
}

// Error codes for a serial session open failure (the frontend maps them to its
// own localized sentences; the underlying error text is carried for the detail
// line).
const (
	ErrCodeSerialOffline     = "serial_device_offline"
	ErrCodeSerialUnsupported = "serial_unsupported"
	ErrCodeSerialRefused     = "serial_refused"
)

// classifySerialError turns an open failure into the error code the UI maps.
func classifySerialError(err error) string {
	switch {
	case errors.Is(err, ErrSerialDeviceOffline):
		return ErrCodeSerialOffline
	case errors.Is(err, ErrSerialUnsupported):
		return ErrCodeSerialUnsupported
	default:
		return ErrCodeSerialRefused
	}
}
