package terminal

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
)

// ── the net.Conn adapter on its own ────────────────────────────────────────

// fakeStream is a deviceStream backed by channels: the test pushes chunks and
// reads what the adapter writes.
type fakeStream struct {
	id     string
	chunks chan []byte
	closed chan struct{}
}

func (f *fakeStream) ID() string { return f.id }
func (f *fakeStream) Read(ctx context.Context) ([]byte, bool) {
	select {
	case b := <-f.chunks:
		return b, true
	case <-f.closed:
		select {
		case b := <-f.chunks:
			return b, true
		default:
			return nil, false
		}
	case <-ctx.Done():
		return nil, false
	}
}

func TestDeviceStreamConn_ReadsChunksAndBuffersTheTail(t *testing.T) {
	fs := &fakeStream{id: "s1", chunks: make(chan []byte, 4), closed: make(chan struct{})}
	fs.chunks <- []byte("hello world")
	c := newDeviceStreamConn(deviceaccess.DefaultBroker(), fs)

	buf := make([]byte, 5)
	n, err := c.Read(buf)
	if err != nil || n != 5 || string(buf) != "hello" {
		t.Fatalf("first Read = %q err=%v", string(buf[:n]), err)
	}
	// The remainder of the chunk is buffered for the next Read.
	n, err = c.Read(buf)
	if err != nil || string(buf[:n]) != " worl" {
		t.Fatalf("second Read = %q err=%v", string(buf[:n]), err)
	}
	n, err = c.Read(buf)
	if err != nil || string(buf[:n]) != "d" {
		t.Fatalf("third Read = %q err=%v", string(buf[:n]), err)
	}
}

func TestDeviceStreamConn_EOFWhenTheDeviceCloses(t *testing.T) {
	fs := &fakeStream{id: "s1", chunks: make(chan []byte, 1), closed: make(chan struct{})}
	close(fs.closed)
	c := newDeviceStreamConn(deviceaccess.DefaultBroker(), fs)

	if _, err := c.Read(make([]byte, 8)); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF after the device closed, got %v", err)
	}
}

func TestDeviceStreamConn_ReadDeadlineIsATimeout(t *testing.T) {
	fs := &fakeStream{id: "s1", chunks: make(chan []byte, 1), closed: make(chan struct{})}
	c := newDeviceStreamConn(deviceaccess.DefaultBroker(), fs)

	_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	_, err := c.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("want a net.Error timeout, got %v", err)
	}
}

func TestDeviceStreamConn_WriteAfterCloseFails(t *testing.T) {
	fs := &fakeStream{id: "s1", chunks: make(chan []byte, 1), closed: make(chan struct{})}
	c := newDeviceStreamConn(deviceaccess.DefaultBroker(), fs)
	_ = c.Close()
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatal("write after close must fail")
	}
}
