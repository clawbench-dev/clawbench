package terminal

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/sshconn"
	"clawbench/internal/store"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshStubServer is a password-only SSH server that accepts a shell request and
// echoes bytes. Enough to drive /api/terminal/ssh/connect end to end without a
// real machine.
type sshStubServer struct {
	addr string
	port int
	// fingerprint is the SHA256 fingerprint of this stub's host key, in the
	// ssh.FingerprintSHA256 form the TOFU tests record and compare.
	fingerprint string
}

// testSSHPassword is the one password every stub server in this package accepts.
const testSSHPassword = "secret"

func newSSHStubServer(t *testing.T) *sshStubServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(key)
	require.NoError(t, err)
	fingerprint := gossh.FingerprintSHA256(signer.PublicKey())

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
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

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
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					go func() {
						defer channel.Close()
						for req := range requests {
							_ = req.Reply(true, nil)
						}
					}()
				}
			}()
		}
	}()

	h, p, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	_ = h
	return &sshStubServer{addr: ln.Addr().String(), port: port, fingerprint: fingerprint}
}

func (s *sshStubServer) host() string {
	h, _, _ := net.SplitHostPort(s.addr)
	return h
}

// withTerminalManager installs a manager for the duration of one test.
func withTerminalManager(t *testing.T) {
	t.Helper()
	orig := GetTerminalManager()
	mgr := terminal.NewManager(model.TerminalConfig{
		Enabled: true, IdleTimeout: "5m", BufferLines: 100,
		MaxLineBytes: 65536, MaxBufferMB: 4, MaxSessions: 10,
	}, 20000)
	SetTerminalManager(mgr)
	t.Cleanup(func() {
		cur := GetTerminalManager()
		if cur != nil && cur != orig {
			cur.Close()
		}
		SetTerminalManager(orig)
	})
}

func TestServeSSHConnect_SuccessReturnsSessionID(t *testing.T) {
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "secret",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)

	assertOK(t, w)
	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Kind      string `json:"kind"`
		ErrCode   string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK, "expected ok:true, got errcode=%q", out.ErrCode)
	assert.NotEmpty(t, out.SessionID, "the dialog needs a session id to attach to")
	assert.Equal(t, terminal.KindSSH, out.Kind)
}

func TestServeSSHConnect_WrongPasswordReportsAuthFailed(t *testing.T) {
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "wrong",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)

	// The request was well-formed; the failure is about the target, so the
	// dialog shows it inline rather than as an HTTP error.
	assertOK(t, w)
	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHAuthFailed, out.ErrCode)
}

func TestServeSSHConnect_UnreachableReportsUnreachable(t *testing.T) {
	withTerminalManager(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	h, p, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": h, "port": port, "user": "dev", "auth": "password", "password": "x",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)

	assertOK(t, w)
	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHUnreachable, out.ErrCode)
}

func TestServeSSHConnect_RejectsMissingHostOrCredentials(t *testing.T) {
	withTerminalManager(t)
	cases := []struct {
		name string
		body map[string]any
	}{
		{"no host", map[string]any{"user": "dev", "auth": "password", "password": "x"}},
		{"no user", map[string]any{"host": "127.0.0.1", "auth": "password", "password": "x"}},
		{"no password", map[string]any{"host": "127.0.0.1", "user": "dev", "auth": "password"}},
		{"key mode with empty key", map[string]any{"host": "127.0.0.1", "user": "dev", "auth": "key"}},
		{"port out of range", map[string]any{"host": "127.0.0.1", "port": 70000, "user": "dev", "auth": "password", "password": "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", tc.body)
			withProjectCookie(req, t.TempDir())
			w := callHandler(ServeSSHConnect, req)
			assertStatus(t, w, http.StatusBadRequest)
		})
	}
}

func TestServeSSHConnect_RejectsGet(t *testing.T) {
	withTerminalManager(t)
	req := newRequest(t, http.MethodGet, "/api/terminal/ssh/connect", nil)
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}

func TestServeSSHConnect_RequiresProjectCookie(t *testing.T) {
	withTerminalManager(t)
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": "127.0.0.1", "user": "dev", "auth": "password", "password": "x",
	})
	w := callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestServeSSHConnect_DisabledTerminal(t *testing.T) {
	orig := GetTerminalManager()
	SetTerminalManager(nil)
	t.Cleanup(func() { SetTerminalManager(orig) })

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": "127.0.0.1", "user": "dev", "auth": "password", "password": "x",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusServiceUnavailable)
}

// The route must be behind auth: it dials arbitrary addresses, which is exactly
// the capability that must never be reachable without a login.
func TestSSHConnectRouteRequiresAuth(t *testing.T) {
	rec := &handlertest.MountRecorder{}
	MountTerminalRoutes(rec.Mount())
	assert.Contains(t, rec.Auth, "/api/terminal/ssh/connect")
	assert.NotContains(t, rec.Public, "/api/terminal/ssh/connect")
}

var _ = strings.TrimSpace

// ── dialog "test connection" and "save as" ──────────────────────────────

// TestServeSSHConnect_TestModeHandsakesOnly: a `test: true` request does a
// handshake + auth and returns ok, but creates NO session (no tab).
func TestServeSSHConnect_TestModeHandsakesOnly(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "secret",
		"test": true,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		ErrCode   string `json:"errcode"`
		SeenKey   string `json:"seen_host_key"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK, "a reachable host with the right password should test ok, errcode=%q", out.ErrCode)
	assert.Empty(t, out.SessionID, "a test must not create a session")
	assert.NotEmpty(t, out.SeenKey, "the test reports the fingerprint it saw")
}

func TestServeSSHConnect_TestModeWrongPasswordReportsAuthFailed(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "wrong",
		"test": true,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHAuthFailed, out.ErrCode)
}

// TestServeSSHConnect_SaveNamePersistsTheConnection: "save as" stores the
// ad-hoc target under the given name and returns its id.
func TestServeSSHConnect_SaveNamePersistsTheConnection(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "secret",
		"save_name": "dev box",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		ConnID    string `json:"connection_id"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK)
	assert.NotEmpty(t, out.ConnID, "the saved connection id should come back")

	list, err := sshconn.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "dev box", list[0].Name)
	assert.Equal(t, srv.port, list[0].Port)
	// The credential is stored (has_secret) and never echoed.
	assert.True(t, list[0].HasSecret)
}

// TestServeSSHConnect_SuccessIsAudited: design §8 — every connection records an
// audit row (and never the credential).
func TestServeSSHConnect_SuccessIsAudited(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	srv := newSSHStubServer(t)

	project := t.TempDir()
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "secret",
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	events, err := deviceaccess.ListConnectionEvents(projectID, 50)
	require.NoError(t, err)
	found := false
	for _, ev := range events {
		if ev.Action == "stream" && ev.OK && strings.Contains(ev.Detail, "ssh connect ") {
			found = true
			// The audit must not contain the credential.
			assert.NotContains(t, ev.Detail, "secret")
		}
	}
	assert.True(t, found, "a successful SSH connect should leave a stream audit row: %+v", events)
}
