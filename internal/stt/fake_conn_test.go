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

// textConn replays fixed text frames. The read loops only decode JSON events, so
// a text-only connection is enough to drive them — and unlike a live socket it
// gives an exact, ordered frame sequence.
type textConn struct {
	frames [][]byte
	read   int
}

func (c *textConn) Read(context.Context) (websocket.MessageType, []byte, error) {
	if c.read >= len(c.frames) {
		return 0, nil, io.EOF
	}
	frame := c.frames[c.read]
	c.read++
	return websocket.MessageText, frame, nil
}

func (c *textConn) Write(context.Context, websocket.MessageType, []byte) error { return nil }

func (c *textConn) Close(websocket.StatusCode, string) error { return nil }
