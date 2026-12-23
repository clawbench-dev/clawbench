package sshclient

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestDialValidationAndDefaultPort(t *testing.T) {
	if _, err := Dial(Config{User: "u", Password: "p"}); !errors.Is(err, ErrHandshake) {
		t.Fatalf("missing host = %v", err)
	}
	if _, err := Dial(Config{Host: "127.0.0.1", Password: "p"}); !errors.Is(err, ErrHandshake) {
		t.Fatalf("missing user = %v", err)
	}
	// Port 0 默认 22：无论本机 22 端口拒绝连接还是不是 SSH，都应失败。
	_, err := Dial(Config{Host: "127.0.0.1", User: "u", Password: "p", Timeout: 200 * time.Millisecond})
	if err == nil {
		t.Fatal("default port dial should fail on localhost")
	}
	// Some runners (Windows) already have an SSH daemon on 22, which answers
	// with ErrAuth instead of refusing the connection.
	if !errors.Is(err, ErrUnreachable) && !errors.Is(err, ErrHandshake) && !errors.Is(err, ErrAuth) {
		t.Fatalf("default port dial = %v", err)
	}
}

func TestDialConn_Validation(t *testing.T) {
	if _, err := DialConn(nil, "h:22", Config{Password: "p"}); !errors.Is(err, ErrHandshake) {
		t.Fatalf("missing user = %v", err)
	}
	a, b := net.Pipe()
	defer b.Close()
	_, err := DialConn(a, "h:22", Config{User: "u", PrivateKey: "not a pem"})
	if !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("bad key = %v", err)
	}
}

type deadlineErrConn struct {
	net.Conn
	closed bool
}

func (c *deadlineErrConn) SetDeadline(time.Time) error { return errors.New("deadline unsupported") }
func (c *deadlineErrConn) Close() error {
	c.closed = true
	return c.Conn.Close()
}

func TestDialConn_SetDeadlineError(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	wrapped := &deadlineErrConn{Conn: a}
	_, err := DialConn(wrapped, "h:22", Config{User: "u", Password: "p"})
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("deadline error = %v", err)
	}
	if !wrapped.closed {
		t.Fatal("connection should be closed on SetDeadline failure")
	}
}

func TestDialConn_SuccessAndShell(t *testing.T) {
	srv := newTestServer(t, nil)
	raw, err := net.Dial("tcp", srv.addr)
	if err != nil {
		t.Fatalf("dial test server: %v", err)
	}
	var seen string
	sh, err := DialConn(raw, srv.addr, Config{
		User:        "u",
		Password:    testSSHPassword,
		SeenHostKey: func(fp string) { seen = fp },
	})
	if err != nil {
		t.Fatalf("DialConn: %v", err)
	}
	if seen != srv.fingerprint {
		t.Fatalf("seen fingerprint = %q, want %q", seen, srv.fingerprint)
	}
	// 默认 PTY 尺寸 80x24 与 Resize 分支。
	if err := sh.Resize(0, 0); err != nil {
		t.Fatalf("Resize(0,0) = %v", err)
	}
	if err := sh.Resize(100, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := srv.size(); got == [2]int{40, 100} {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window-change not seen, size = %v", srv.size())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := sh.Write([]byte("hi\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, 16)
	if _, err := sh.Read(buf); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if _, err := sh.Write([]byte("exit\n")); err != nil {
		t.Fatalf("Write exit: %v", err)
	}
	if code := sh.Wait(); code != 7 {
		t.Fatalf("Wait = %d, want 7", code)
	}
	sh.Close()
}

func TestShellCloseNilAndWaitZero(t *testing.T) {
	var s *Shell
	s.Close() // 不 panic

	srv := newTestServer(t, nil)
	host, port := srv.hostPort()
	sh, err := Dial(Config{Host: host, Port: port, User: "u", Password: testSSHPassword})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sh.Close()
	if _, err := sh.Write([]byte("exit\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// 正常退出码 7 已在上面覆盖；这里只确认 Wait 不阻塞且返回已知值。
	if code := sh.Wait(); code != 7 {
		t.Fatalf("Wait = %d", code)
	}
}
