package terminal

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	gossh "golang.org/x/crypto/ssh"

	"clawbench/internal/model"
)

// sshTestServer is a minimal SSH server for the SSH-tab tests: password auth,
// pty-req + shell, echo input back. No port forwarding, no exec.
type sshTestServer struct {
	addr     string
	listener net.Listener
	mu       sync.Mutex
	lastSize [2]int // rows, cols
}

// testSSHPassword is the one password every stub server in this package accepts.
const testSSHPassword = "secret"

func newSSHTestServer(t *testing.T) *sshTestServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	cfg := &gossh.ServerConfig{
		PasswordCallback: func(_ gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
			if string(pw) == testSSHPassword {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &sshTestServer{addr: ln.Addr().String(), listener: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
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
					go s.serve(channel, requests)
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *sshTestServer) serve(ch gossh.Channel, requests <-chan *gossh.Request) {
	defer ch.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			var payload struct{ Cols, Rows, W, H uint32 }
			if len(req.Payload) == 16 {
				_ = gossh.Unmarshal(req.Payload, &payload)
				s.mu.Lock()
				s.lastSize = [2]int{int(payload.Rows), int(payload.Cols)}
				s.mu.Unlock()
			}
		case "shell":
			_ = req.Reply(true, nil)
			go func() {
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						_, _ = ch.Write(buf[:n])
						if strings.Contains(string(buf[:n]), "exit") {
							_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{3}))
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

func (s *sshTestServer) hostPort(t *testing.T) (string, int) {
	t.Helper()
	h, p, err := net.SplitHostPort(s.addr)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}

func (s *sshTestServer) size() [2]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSize
}

func sshTestConfig() TerminalConfig {
	return TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "5m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}
}

// ---------- NewSSHSession ----------

func TestNewSSHSession_ReadWriteAndResize(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	session, err := NewSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, sshTestConfig(), 100, 30)
	if err != nil {
		t.Fatalf("NewSSHSession: %v", err)
	}
	defer session.Close()

	if session.Kind() != KindSSH {
		t.Errorf("Kind() = %q, want %q", session.Kind(), KindSSH)
	}

	// Input reaches the remote shell and its echo comes back through the
	// ring buffer, exactly like a local PTY's output.
	if err := session.HandleInput("ping"); err != nil {
		t.Fatalf("HandleInput: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(session.buffer.Replay()), "ping") {
		if time.Now().After(deadline) {
			t.Fatalf("echo never arrived; buffer=%q", string(session.buffer.Replay()))
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := session.HandleResize(90, 25); err != nil {
		t.Fatalf("HandleResize: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		if got := srv.size(); got == [2]int{25, 90} {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window-change never arrived: %v", srv.size())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNewSSHSession_ExitEndsSession(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	session, err := NewSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, sshTestConfig(), 80, 24)
	if err != nil {
		t.Fatalf("NewSSHSession: %v", err)
	}
	defer session.Close()

	if err := session.HandleInput("exit"); err != nil {
		t.Fatalf("HandleInput: %v", err)
	}
	select {
	case <-session.done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the SSH session to end")
	}
	if session.IsRunning() {
		t.Error("session still reports running after the remote shell exited")
	}
}

func TestNewSSHSession_AuthFailureIsClassified(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	_, err := NewSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "wrong"}, sshTestConfig(), 80, 24)
	if err == nil {
		t.Fatal("expected an error for a wrong password")
	}
	if code := classifySSHError(err); code != ErrCodeSSHAuthFailed {
		t.Errorf("classifySSHError = %q, want %q (err: %v)", code, ErrCodeSSHAuthFailed, err)
	}
}

func TestNewSSHSession_UnreachableIsClassified(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	h, p, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}

	_, err = NewSSHSession("/tmp", SSHTarget{Host: h, Port: port, User: "dev", Password: "x"}, sshTestConfig(), 80, 24)
	if err == nil {
		t.Fatal("expected an error for a closed port")
	}
	if code := classifySSHError(err); code != ErrCodeSSHUnreachable {
		t.Errorf("classifySSHError = %q, want %q (err: %v)", code, ErrCodeSSHUnreachable, err)
	}
}

// ---------- SSH sessions degrade the PTY-only probes ----------

func TestSSHSession_HasNoLocalPTYProbes(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	session, err := NewSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, sshTestConfig(), 80, 24)
	if err != nil {
		t.Fatalf("NewSSHSession: %v", err)
	}
	defer session.Close()

	if session.localPTY() != nil {
		t.Error("an SSH session must not expose a local PTY")
	}
	// A remote prompt is not this machine's shell: recording the line would
	// pollute the local command history with whatever the remote user typed.
	if session.IsForegroundShell() {
		t.Error("IsForegroundShell must be false for an SSH session")
	}
	// Cwd falls back to the (empty) launch directory instead of probing /proc.
	if got := session.Cwd(); got != "" {
		t.Errorf("Cwd() = %q, want empty", got)
	}
}

// ---------- Manager.StartSSHSession ----------

func TestManager_StartSSHSession_RegistersAndConnects(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	mgr := NewManager(model.TerminalConfig{
		Enabled: true, IdleTimeout: "5m", BufferLines: 100,
		MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 10,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	sid, errCode, err := mgr.StartSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, 80, 24)
	if err != nil {
		t.Fatalf("StartSSHSession: %v (code %q)", err, errCode)
	}
	if sid == "" {
		t.Fatal("no session id returned")
	}

	mgr.mu.Lock()
	session, ok := mgr.sessions[sid]
	mgr.mu.Unlock()
	if !ok {
		t.Fatal("session not registered in the manager")
	}
	if session.Kind() != KindSSH {
		t.Errorf("registered session kind = %q, want %q", session.Kind(), KindSSH)
	}
}

func TestManager_StartSSHSession_ReportsErrorCode(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	mgr := NewManager(model.TerminalConfig{
		Enabled: true, BufferLines: 100, MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 10,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	_, errCode, err := mgr.StartSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "wrong"}, 80, 24)
	if err == nil {
		t.Fatal("expected a dial error")
	}
	if errCode != ErrCodeSSHAuthFailed {
		t.Errorf("errCode = %q, want %q", errCode, ErrCodeSSHAuthFailed)
	}
}

func TestManager_StartSSHSession_SessionLimit(t *testing.T) {
	srv := newSSHTestServer(t)
	host, port := srv.hostPort(t)

	mgr := NewManager(model.TerminalConfig{
		Enabled: true, BufferLines: 100, MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 1,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	firstID, _, err := mgr.StartSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, 80, 24)
	if err != nil {
		t.Fatalf("first SSH session: %v", err)
	}

	// A slot held by a session that still HAS a client is not reclaimable —
	// eviction only reclaims orphans. Attach one so the limit is what rejects
	// the second request rather than the orphan-reclaim path.
	attachTestClient(t, mgr, firstID)

	_, errCode, err := mgr.StartSSHSession("/tmp", SSHTarget{Host: host, Port: port, User: "dev", Password: "secret"}, 80, 24)
	if err == nil {
		t.Fatal("expected the session limit to reject the second session")
	}
	if errCode != ErrCodeSessionLimit {
		t.Errorf("errCode = %q, want %q", errCode, ErrCodeSessionLimit)
	}
}

// attachTestClient gives a registered session a live WebSocket client so it
// counts as occupied (HasClient() == true).
func attachTestClient(t *testing.T, mgr *Manager, sessionID string) {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.HandleWebSocketKind(w, r, "/tmp", "/tmp", sessionID, 0, 0, ""); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn, _, err := websocket.Dial(t.Context(), "ws://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })

	deadline := time.Now().Add(3 * time.Second)
	for {
		mgr.mu.Lock()
		s := mgr.sessions[sessionID]
		mgr.mu.Unlock()
		if s != nil && s.HasClient() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("client never attached to the session")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---------- kind=ssh never falls back to a local shell ----------

func TestManager_HandleWebSocketKind_SSHMissingSessionDoesNotStartLocalShell(t *testing.T) {
	mgr := NewManager(model.TerminalConfig{
		Enabled: true, BufferLines: 100, MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 10,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A stale SSH tab reconnecting: the session is gone.
		if err := mgr.HandleWebSocketKind(w, r, "/tmp", "/tmp", "gone-session-id", 0, 0, KindSSH); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn, _, err := websocket.Dial(t.Context(), "ws://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	readCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, data, err := conn.Read(readCtx)
	if err != nil {
		t.Fatalf("read error frame: %v", err)
	}
	if !strings.Contains(string(data), ErrCodeSSHSessionEnded) {
		t.Errorf("expected an ssh_session_ended error frame, got %s", string(data))
	}

	// The whole point: no local shell was started in its place.
	mgr.mu.Lock()
	count := len(mgr.sessions)
	mgr.mu.Unlock()
	if count != 0 {
		t.Errorf("a session was created for a stale SSH tab (%d sessions)", count)
	}
}

// ---------- kind=local / empty still creates a local session ----------
func TestManager_HandleWebSocketKind_EmptyKindStillCreatesLocalSession(t *testing.T) {
	if PlatformSupported() == false {
		t.Skip("PTY not supported on this platform")
	}
	mgr := NewManager(model.TerminalConfig{
		Enabled: true, BufferLines: 100, MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 10,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.HandleWebSocketKind(w, r, "/tmp", "/tmp", "", 0, 0, ""); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn, _, err := websocket.Dial(t.Context(), "ws://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	deadline := time.Now().Add(3 * time.Second)
	for {
		mgr.mu.Lock()
		n := len(mgr.sessions)
		mgr.mu.Unlock()
		if n == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a local session was not created (sessions=%d)", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
