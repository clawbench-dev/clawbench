package terminal

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// TestSerialBackend_ReadsAndWritesBytes: a serial tab is an ordinary Session
// whose bytes come from the mapping's TCP stream (raw bytes, no shell).
func TestSerialBackend_ReadsAndWritesBytes(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	be := &serialBackend{conn: local, ended: make(chan struct{})}

	// Mapping → backend: the bytes the serial line sent.
	go func() { _, _ = remote.Write([]byte("boot ok\r\n")) }()
	buf := make([]byte, 64)
	n, err := be.Read(buf)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(buf[:n]) != "boot ok\r\n" {
		t.Fatalf("read %q", string(buf[:n]))
	}

	// Backend → mapping: what the user typed reaches the line.
	got := make(chan string, 1)
	go func() {
		b := make([]byte, 16)
		n, _ := remote.Read(b)
		got <- string(b[:n])
	}()
	if _, err := be.Write([]byte("help\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	select {
	case s := <-got:
		if s != "help\n" {
			t.Errorf("mapping received %q, want %q", s, "help\n")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the typed bytes never reached the mapping side")
	}

	// Resize is a no-op for a serial line (a UART has no window size).
	if err := be.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
}

// TestSerialBackend_EndsOnRemoteClose: when the mapping closes its side the
// backend's Read hits EOF and Wait unblocks (a serial tab ends like a shell
// exiting).
func TestSerialBackend_EndsOnRemoteClose(t *testing.T) {
	local, remote := net.Pipe()
	be := &serialBackend{conn: local, ended: make(chan struct{})}
	_ = remote.Close()

	if _, err := be.Read(make([]byte, 8)); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF after the mapping closed, got %v", err)
	}
	select {
	case <-be.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not unblock after the mapping closed")
	}
	if code := be.Wait(); code != 0 {
		t.Errorf("Wait = %d, want 0 (a serial line has no exit code)", code)
	}
}

// TestSerialBackend_TerminateUnblocksWait: closing the tab ends the session
// even though the mapping is still open.
func TestSerialBackend_TerminateUnblocksWait(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	be := &serialBackend{conn: local, ended: make(chan struct{})}

	be.Terminate()
	be.ForceTerminate() // no-op, must not panic
	select {
	case <-be.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("Terminate did not end the session")
	}
	if _, err := be.Write([]byte("x")); err == nil {
		t.Error("write after Terminate must fail")
	}
}

// TestNewSerialSession_ConnectsToMappingPort: the tab connects to
// 127.0.0.1:<local_port> and shows whatever bytes the mapping relays.
func TestNewSerialSession_ConnectsToMappingPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("boot ok\r\n"))
		// Keep the stream open until the session closes.
		_, _ = io.Copy(io.Discard, conn)
	}()

	session, err := NewSerialSession("/tmp", SerialTarget{LocalPort: port}, sshTestConfig())
	if err != nil {
		t.Fatalf("NewSerialSession: %v", err)
	}
	defer session.Close()
	if session.Kind() != KindSerial {
		t.Errorf("Kind() = %q, want %q", session.Kind(), KindSerial)
	}

	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(session.buffer.Replay()), "boot ok") {
		if time.Now().After(deadline) {
			t.Fatalf("bytes from the mapping never arrived; buffer=%q", string(session.buffer.Replay()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestNewSerialSession_NoListenerIsOffline: nothing listening on the mapping
// port (mapping disabled / bridge offline) reports serial_device_offline.
func TestNewSerialSession_NoListenerIsOffline(t *testing.T) {
	port := closedLocalPort(t)

	_, err := NewSerialSession("/tmp", SerialTarget{LocalPort: port}, sshTestConfig())
	if err == nil {
		t.Fatal("expected an error when nothing listens on the mapping port")
	}
	if !errors.Is(err, ErrSerialDeviceOffline) {
		t.Errorf("err = %v, want ErrSerialDeviceOffline", err)
	}
	if code := classifySerialError(err); code != ErrCodeSerialOffline {
		t.Errorf("classifySerialError = %q, want %q", code, ErrCodeSerialOffline)
	}
}

// TestNewSerialSession_BadPortIsRefused: a nonsensical local port is rejected
// before any dial.
func TestNewSerialSession_BadPortIsRefused(t *testing.T) {
	for _, port := range []int{0, -1, 70000} {
		_, err := NewSerialSession("/tmp", SerialTarget{LocalPort: port}, sshTestConfig())
		if !errors.Is(err, ErrSerialRefused) {
			t.Errorf("port %d: err = %v, want ErrSerialRefused", port, err)
		}
	}
}

// TestClassifySerialError: the serial open failures map to their codes.
func TestClassifySerialError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrSerialDeviceOffline, ErrCodeSerialOffline},
		{ErrSerialUnsupported, ErrCodeSerialUnsupported},
		{ErrSerialRefused, ErrCodeSerialRefused},
		{errors.New("serial_busy: /dev/ttyUSB0"), ErrCodeSerialRefused},
	}
	for _, c := range cases {
		if got := classifySerialError(c.err); got != c.want {
			t.Errorf("classifySerialError(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
