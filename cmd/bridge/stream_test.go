package main

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakeDeviceSocket captures the frames the bridge sends so a test can assert
// on stream_ready / stream_data without a websocket.
type fakeDeviceSocket struct {
	mu     sync.Mutex
	frames []streamFrame
}

func (f *fakeDeviceSocket) send(frame streamFrame) error {
	f.mu.Lock()
	f.frames = append(f.frames, frame)
	f.mu.Unlock()
	return nil
}

func (f *fakeDeviceSocket) of(typ string) []streamFrame {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []streamFrame
	for _, fr := range f.frames {
		if fr.Type == typ {
			out = append(out, fr)
		}
	}
	return out
}

// TestBridgeStreamDialsAndPumps: a stream_open makes the bridge dial the
// endpoint, answer stream_ready, and relay bytes both ways.
func TestBridgeStreamDialsAndPumps(t *testing.T) {
	// A local TCP echo server stands in for the registered SSH service.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 1024)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = c.Write(buf[:n])
					}
					if err != nil {
						_ = c.Close()
						return
					}
				}
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()

	st.handleOpen(context.Background(), streamFrame{
		Type: "stream_open", StreamID: "s1", ServiceID: "svc", Host: "127.0.0.1", Port: port,
	})

	// The bridge answers stream_ready ok=true.
	deadline := time.Now().Add(2 * time.Second)
	for len(sock.of("stream_ready")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no stream_ready answer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ready := sock.of("stream_ready")[0]
	if !ready.OK || ready.StreamID != "s1" {
		t.Fatalf("unexpected stream_ready: %+v", ready)
	}

	// Caller bytes go to the dialed socket, and the echo comes back as data.
	st.handleData(streamFrame{Type: "stream_data", StreamID: "s1", Data: []byte("hello")})
	deadline = time.Now().Add(2 * time.Second)
	for len(sock.of("stream_data")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no echo came back")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := string(sock.of("stream_data")[0].Data); got != "hello" {
		t.Fatalf("echo = %q, want hello", got)
	}

	st.drop("s1")
}

// TestBridgeStreamRejectsInvalidTarget: an open naming no host or a bad port
// answers ready ok=false rather than dialing something odd.
func TestBridgeStreamRejectsInvalidTarget(t *testing.T) {
	for _, f := range []streamFrame{
		{Type: "stream_open", StreamID: "a", Host: "", Port: 22},
		{Type: "stream_open", StreamID: "b", Host: "127.0.0.1", Port: 0},
		{Type: "stream_open", StreamID: "c", Host: "127.0.0.1", Port: 70000},
	} {
		sock := &fakeDeviceSocket{}
		st := newStreamsWithSender(sock.send)
		st.handleOpen(context.Background(), f)
		ready := sock.of("stream_ready")
		if len(ready) != 1 || ready[0].OK {
			t.Fatalf("invalid target %+v must be refused, got %+v", f, ready)
		}
		st.closeAll()
	}
}

// TestBridgeStreamRefusedDialReportsNotOK: dialing a closed port answers
// ready ok=false.
func TestBridgeStreamRefusedDialReportsNotOK(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close() // closed now → dial refused

	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	st.handleOpen(context.Background(), streamFrame{
		Type: "stream_open", StreamID: "s2", ServiceID: "svc", Host: "127.0.0.1", Port: port,
	})
	ready := sock.of("stream_ready")
	if len(ready) != 1 || ready[0].OK {
		t.Fatalf("refused dial must be reported not-ok: %+v (port %d)", ready, port)
	}
	if ready[0].StreamID != "s2" {
		t.Fatalf("ready must carry the stream id: %+v", ready[0])
	}
}

// TestBridgeStreamCloseDropsTheStream: a stream_close from the server closes
// the dialed socket and forgets the stream; a later data frame is ignored.
func TestBridgeStreamCloseDropsTheStream(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// 故意让连接保持打开一小时：模拟「远端一直不关闭」，不是等待断言。
			go func(c net.Conn) { time.Sleep(time.Hour); _ = c.Close() }(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()
	st.handleOpen(context.Background(), streamFrame{
		Type: "stream_open", StreamID: "s3", ServiceID: "svc", Host: "127.0.0.1", Port: port,
	})
	deadline := time.Now().Add(2 * time.Second)
	for len(sock.of("stream_ready")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no stream_ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st.dispatch(context.Background(), streamFrame{Type: "stream_close", StreamID: "s3"})
	if st.open["s3"] != nil {
		t.Fatal("stream must be forgotten after close")
	}
	st.handleData(streamFrame{Type: "stream_data", StreamID: "s3", Data: []byte("late")})
	_ = strconv.Itoa(port)
}
