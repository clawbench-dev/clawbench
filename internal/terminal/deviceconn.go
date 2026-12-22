package terminal

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"clawbench/internal/deviceaccess"
)

// deviceStream is the part of a deviceaccess stream this adapter needs.
// deviceaccess.OpenStream returns an unexported *stream whose methods are
// exported, so the value satisfies this interface directly.
type deviceStream interface {
	ID() string
	Read(ctx context.Context) ([]byte, bool)
}

// deviceStreamConn adapts a deviceaccess stream (a byte pipe through a device)
// to net.Conn, so internal/sshclient can run an SSH handshake over it exactly as
// it would over TCP.
//
// Design §10-2: reuse the connection-manager byte stream, do not invent a
// second protocol. The device dials the endpoint of a REGISTERED service and
// the server only ever sees bytes.
type deviceStreamConn struct {
	broker *deviceaccess.Broker
	stream deviceStream
	// readCtx is cancelled by Close so a blocked Read returns instead of
	// hanging on a dead device.
	readCtx    context.Context
	cancelRead context.CancelFunc

	mu       sync.Mutex
	deadline time.Time
	closed   bool
	buf      []byte // tail of a chunk that did not fit the caller's slice
}

func newDeviceStreamConn(broker *deviceaccess.Broker, stream deviceStream) *deviceStreamConn {
	ctx, cancel := context.WithCancel(context.Background())
	return &deviceStreamConn{
		broker:     broker,
		stream:     stream,
		readCtx:    ctx,
		cancelRead: cancel,
	}
}

func (c *deviceStreamConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		c.mu.Unlock()
		return n, nil
	}
	deadline := c.deadline
	closed := c.closed
	c.mu.Unlock()

	if closed {
		return 0, io.EOF
	}

	ctx := c.readCtx
	if !deadline.IsZero() {
		d := time.Until(deadline)
		if d <= 0 {
			return 0, errDeviceReadTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	chunk, ok := c.stream.Read(ctx)
	if !ok {
		// Distinguish "the deadline fired" from "the device closed": a timeout
		// is retryable, an EOF is the end of the session.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, errDeviceReadTimeout
		}
		return 0, io.EOF
	}
	// Credit-based backpressure (design §3.3): the chunk is consumed here, so
	// hand its bytes back to the device as send credit. Without this the
	// device stops after its initial 256KB and the stream stalls.
	c.broker.GrantStreamCredit(c.stream.ID(), len(chunk))

	n := copy(p, chunk)
	if n < len(chunk) {
		c.mu.Lock()
		c.buf = append(c.buf[:0], chunk[n:]...)
		c.mu.Unlock()
	}
	return n, nil
}

// errDeviceReadTimeout is returned when a Read deadline fires. It satisfies
// net.Error so callers treat it as a timeout rather than an EOF.
var errDeviceReadTimeout = deviceTimeoutError{}

type deviceTimeoutError struct{}

func (deviceTimeoutError) Error() string   { return "device stream read timed out" }
func (deviceTimeoutError) Timeout() bool   { return true }
func (deviceTimeoutError) Temporary() bool { return true }

func (c *deviceStreamConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	if !c.broker.DeliverStreamToDevice(c.stream.ID(), p) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

// Close ends the stream on the broker and unblocks a pending Read. Idempotent.
func (c *deviceStreamConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	c.cancelRead()
	c.broker.CloseStream(c.stream.ID())
	return nil
}

// The stream has no addresses of its own; stubs keep net.Conn's contract.
func (c *deviceStreamConn) LocalAddr() net.Addr {
	return deviceStreamAddr{network: "device-stream", addr: "local"}
}

func (c *deviceStreamConn) RemoteAddr() net.Addr {
	return deviceStreamAddr{network: "device-stream", addr: c.stream.ID()}
}

func (c *deviceStreamConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *deviceStreamConn) SetReadDeadline(t time.Time) error { return c.SetDeadline(t) }

// SetWriteDeadline is accepted and ignored: a write is a synchronous frame push
// into the device channel, so there is nothing to bound.
func (c *deviceStreamConn) SetWriteDeadline(time.Time) error { return nil }

type deviceStreamAddr struct{ network, addr string }

func (a deviceStreamAddr) Network() string { return a.network }
func (a deviceStreamAddr) String() string  { return a.addr }
