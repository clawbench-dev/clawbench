package sshclient

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// testServer is a minimal SSH server: it accepts one password ("secret") or
// the test key, honors pty-req / window-change / shell, and echoes whatever
// it is sent. Enough to drive Dial/Read/Write/Resize/Wait without a real host.
type testServer struct {
	addr     string
	listener net.Listener
	wg       sync.WaitGroup

	mu       sync.Mutex
	lastSize [2]int // rows, cols from the last window-change
	// fingerprint is the SHA256 fingerprint of this server's host key, in the
	// ssh.FingerprintSHA256 form the TOFU tests compare against.
	fingerprint string
}

// testSSHPassword is the one password every stub server in this package accepts.
const testSSHPassword = "secret"

func newTestServer(t *testing.T, clientKey gossh.PublicKey) *testServer {
	t.Helper()
	hostKey := mustSigner(t)
	fingerprint := gossh.FingerprintSHA256(hostKey.PublicKey())

	cfg := &gossh.ServerConfig{
		PasswordCallback: func(c gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
			if string(pw) == testSSHPassword {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	if clientKey != nil {
		cfg.PublicKeyCallback = func(c gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		}
	}
	cfg.AddHostKey(hostKey)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &testServer{addr: ln.Addr().String(), listener: ln, fingerprint: fingerprint}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer conn.Close()
				_, chans, reqs, err := gossh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				go gossh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(gossh.UnknownChannelType, "session only")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					go s.serveSession(channel, requests)
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *testServer) serveSession(ch gossh.Channel, requests <-chan *gossh.Request) {
	defer ch.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			// The wire payload is (cols, rows, widthPx, heightPx) — note the
			// order, which is where the client's (rows, cols) argument lands.
			var payload struct{ Cols, Rows, W, H uint32 }
			if len(req.Payload) == 16 {
				_ = gossh.Unmarshal(req.Payload, &payload)
				s.mu.Lock()
				s.lastSize = [2]int{int(payload.Rows), int(payload.Cols)}
				s.mu.Unlock()
			}
		case "shell":
			_ = req.Reply(true, nil)
			// Echo input back and exit when the client sends "exit".
			go func() {
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						_, _ = ch.Write(buf[:n])
						if strings.Contains(string(buf[:n]), "exit") {
							_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{7}))
							_ = ch.Close()
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (s *testServer) hostPort() (string, int) {
	h, p, _ := net.SplitHostPort(s.addr)
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}

func (s *testServer) size() [2]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSize
}

func mustSigner(t *testing.T) gossh.Signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer
}

// ---------- tests ----------

func TestDial_PasswordAuth_ReadWrite(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	shell, err := Dial(Config{Host: host, Port: port, User: "dev", Password: "secret", Cols: 120, Rows: 40})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer shell.Close()

	if _, err := shell.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := io.ReadFull(shell, buf); err != nil {
			t.Errorf("ReadFull: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for echoed bytes")
	}
	if string(buf) != "ping" {
		t.Errorf("echoed %q, want %q", string(buf), "ping")
	}
}

func TestDial_InitialPTYSize(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	shell, err := Dial(Config{Host: host, Port: port, User: "dev", Password: "secret", Cols: 132, Rows: 43})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer shell.Close()

	if err := shell.Resize(90, 30); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if got := srv.size(); got == [2]int{30, 90} {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("window-change never arrived with rows=30 cols=90, got %v", srv.size())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDial_WrongPasswordIsErrAuth(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	_, err := Dial(Config{Host: host, Port: port, User: "dev", Password: "wrong"})
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("want ErrAuth, got %v", err)
	}
}

func TestDial_NoCredentialsIsErrAuth(t *testing.T) {
	_, err := Dial(Config{Host: "127.0.0.1", Port: 1, User: "dev"})
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("want ErrAuth for a form with no password or key, got %v", err)
	}
}

func TestDial_BadPrivateKeyIsErrKeyInvalid(t *testing.T) {
	_, err := Dial(Config{Host: "127.0.0.1", Port: 1, User: "dev", PrivateKey: "not a key"})
	if !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("want ErrKeyInvalid, got %v", err)
	}
}

func TestDial_PrivateKeyAuthSucceeds(t *testing.T) {
	// A real key auth: generate a client key, let the stub server accept only
	// that key, and hand the PEM to Dial. (The clientKey parameter of
	// newTestServer exists for exactly this case.)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("client signer: %v", err)
	}
	block, err := gossh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	pemText := string(pem.EncodeToMemory(block))

	srv := newTestServer(t, signer.PublicKey())
	host, port := srv.hostPort()

	shell, err := Dial(Config{Host: host, Port: port, User: "dev", PrivateKey: pemText})
	if err != nil {
		t.Fatalf("Dial with a valid private key: %v", err)
	}
	shell.Close()
}

func TestDial_UnreachableIsErrUnreachable(t *testing.T) {
	// Grab a port and close it, so nothing is listening there.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, port := splitHostPort(t, addr)

	_, err = Dial(Config{Host: host, Port: port, User: "dev", Password: "x", Timeout: 2 * time.Second})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("want ErrUnreachable, got %v", err)
	}
}

func TestDial_NonSSHPortIsErrHandshake(t *testing.T) {
	// A listener that accepts and immediately closes: the TCP connect works but
	// no SSH banner arrives.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	host, port := splitHostPort(t, ln.Addr().String())

	_, err = Dial(Config{Host: host, Port: port, User: "dev", Password: "x", Timeout: 3 * time.Second})
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("want ErrHandshake, got %v", err)
	}
}

func TestWait_ReturnsRemoteExitCode(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	shell, err := Dial(Config{Host: host, Port: port, User: "dev", Password: "secret"})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer shell.Close()

	// The test server exits with status 7 when it sees "exit".
	go func() { _, _ = shell.Write([]byte("exit")) }()
	if code := shell.Wait(); code != 7 {
		t.Errorf("Wait() = %d, want 7", code)
	}
}

func splitHostPort(t *testing.T, addr string) (string, int) {
	t.Helper()
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}

// ---------- TOFU ----------

func TestTOFU_EmptyKnownAcceptsAndReportsTheSeenKey(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	var seen string
	shell, err := Dial(Config{
		Host: host, Port: port, User: "dev", Password: "secret",
		HostKeyCallback: TOFU(""), // first connect: nothing recorded yet
		SeenHostKey:     func(fp string) { seen = fp },
	})
	if err != nil {
		t.Fatalf("Dial with a first-time TOFU callback: %v", err)
	}
	defer shell.Close()

	if seen != srv.fingerprint {
		t.Errorf("SeenHostKey reported %q, want %q", seen, srv.fingerprint)
	}
}

func TestTOFU_RecordedFingerprintMatchingAccepts(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	shell, err := Dial(Config{
		Host: host, Port: port, User: "dev", Password: "secret",
		HostKeyCallback: TOFU(srv.fingerprint),
	})
	if err != nil {
		t.Fatalf("Dial with the recorded fingerprint: %v", err)
	}
	shell.Close()
}

func TestTOFU_ChangedFingerprintIsRejected(t *testing.T) {
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	var seen string
	_, err := Dial(Config{
		Host: host, Port: port, User: "dev", Password: "secret",
		HostKeyCallback: TOFU("SHA256:somethingelse"),
		SeenHostKey:     func(fp string) { seen = fp },
	})
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("want ErrHostKeyChanged, got %v", err)
	}
	// The fingerprint is reported even on rejection — the UI shows both the
	// recorded and the presented value to explain the mismatch.
	if seen != srv.fingerprint {
		t.Errorf("SeenHostKey on rejection = %q, want %q", seen, srv.fingerprint)
	}
}

func TestNilHostKeyCallbackStillAcceptsAnyKey(t *testing.T) {
	// The "connect once, don't save" path keeps working: nil callback accepts.
	srv := newTestServer(t, nil)
	host, port := srv.hostPort()

	shell, err := Dial(Config{Host: host, Port: port, User: "dev", Password: "secret"})
	if err != nil {
		t.Fatalf("Dial with nil HostKeyCallback: %v", err)
	}
	shell.Close()
}

// TestAuthMethodsNeverRetries: design §4.3 — a failed login is not retried
// automatically. authMethods hands the library exactly one method, so after the
// first rejection there is nothing to try again with.
func TestAuthMethodsNeverRetries(t *testing.T) {
	cfg := Config{Host: "h", User: "u", Password: "pw"}
	methods, err := authMethods(cfg)
	if err != nil {
		t.Fatalf("authMethods: %v", err)
	}
	if len(methods) != 1 {
		t.Fatalf("want exactly 1 auth method (no retry chain), got %d", len(methods))
	}
	if maxAuthAttempts > 3 {
		t.Fatalf("maxAuthAttempts = %d, design §4.3 caps it at 3", maxAuthAttempts)
	}
}
