package stt

import (
	"context"
	"io"

	"github.com/coder/websocket"
)

// fakeConn is a volcConn driven by a fixed list of frames. It lets the session
// tests exercise readLoop and the write guards without a socket, so the cases
// that need an exact frame sequence (malformed frame followed by a good one)
// are deterministic instead of racing a real peer.
type fakeConn struct {
	frames [][]byte
	read   int
	writes [][]byte
	closes int
}

func (c *fakeConn) Read(context.Context) (websocket.MessageType, []byte, error) {
	if c.read >= len(c.frames) {
		return 0, nil, io.EOF
	}
	frame := c.frames[c.read]
	c.read++
	return websocket.MessageBinary, frame, nil
}

func (c *fakeConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	c.writes = append(c.writes, append([]byte(nil), p...))
	return nil
}

func (c *fakeConn) Close(websocket.StatusCode, string) error {
	c.closes++
	return nil
}
