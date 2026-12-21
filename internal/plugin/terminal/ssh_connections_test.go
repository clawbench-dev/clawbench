package terminal

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/sshconn"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupSSHConnEnv prepares DB (ssh_connections + secrets) and a data dir for
// the credential vault, which needs {DataDir}/secret.key.
func setupSSHConnEnv(t *testing.T) {
	t.Helper()
	setupTestEnv(t)
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
}

func TestServeSSHConnections_CreateThenList(t *testing.T) {
	setupSSHConnEnv(t)

	req := newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "开发机", "host": "192.168.1.20", "port": 22, "username": "dev",
		"auth": "password", "password": "secret",
	})
	w := callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)

	var created struct {
		OK         bool              `json:"ok"`
		Connection sshconn.Connection `json:"connection"`
	}
	decodeRespJSON(t, w.Body, &created)
	require.True(t, created.OK)
	assert.NotEmpty(t, created.Connection.ID)
	assert.True(t, created.Connection.HasSecret)

	// The list returns it, and never the credential VALUE. (The JSON does
	// contain the field name "has_secret", so check for the value itself.)
	req = newRequest(t, http.MethodGet, "/api/ssh-connections", nil)
	w = callHandler(ServeSSHConnections, req)
	assertOK(t, w)
	body := w.Body.String()
	assert.Contains(t, body, "开发机")
	assert.NotContains(t, body, `"secret"`, "the credential value must never be returned")
}

func TestServeSSHConnections_CreateRequiresCredentialOrIdentityFile(t *testing.T) {
	setupSSHConnEnv(t)

	// auth=password with nothing to authenticate with → 400.
	req := newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "x", "host": "h", "username": "u", "auth": "password",
	})
	w := callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusBadRequest)

	// An identity_file counts as a credential source.
	req = newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "withkey", "host": "h", "username": "u", "auth": "key",
		"identity_file": "/home/u/.ssh/id_ed25519",
	})
	w = callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)
}

func TestServeSSHConnections_CreateRejectsBadFields(t *testing.T) {
	setupSSHConnEnv(t)
	cases := []map[string]any{
		{"host": "h", "username": "u", "password": "p"},                                  // no name
		{"name": "n", "username": "u", "password": "p"},                                  // no host
		{"name": "n", "host": "h", "password": "p"},                                      // no user
		{"name": "n", "host": "h", "username": "u", "auth": "magic", "password": "p"},     // bad auth
		{"name": "n", "host": "h", "username": "u", "port": 70000, "password": "p"},       // bad port
	}
	for i, body := range cases {
		req := newRequest(t, http.MethodPost, "/api/ssh-connections", body)
		w := callHandler(ServeSSHConnections, req)
		assertStatusf(t, w, http.StatusBadRequest, "case %d", i)
	}
}

func TestServeSSHConnectionByID_PatchAndDelete(t *testing.T) {
	setupSSHConnEnv(t)
	created := mustCreateConn(t, sshconn.Connection{
		Name: "old", Host: "10.0.0.1", Port: 22, Username: "u", Auth: sshconn.AuthPassword,
	}, "pw")

	req := newRequest(t, http.MethodPatch, "/api/ssh-connections/"+created.ID, map[string]any{
		"name": "renamed", "host": "10.0.0.2", "port": 2222, "username": "u2",
		"auth": "password", "password": "newpw",
	})
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.Equal(t, "10.0.0.2", got.Host)
	assert.Equal(t, 2222, got.Port)
	cred, err := sshconn.Secret(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "newpw", cred)

	req = newRequest(t, http.MethodDelete, "/api/ssh-connections/"+created.ID, nil)
	w = callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	_, err = sshconn.Get(created.ID)
	assert.ErrorIs(t, err, sshconn.ErrNotFound)
}

func TestServeSSHConnectionByID_UnknownIs404(t *testing.T) {
	setupSSHConnEnv(t)

	req := newRequest(t, http.MethodDelete, "/api/ssh-connections/nope", nil)
	w := callHandler(ServeSSHConnectionByID, req)
	assertStatus(t, w, http.StatusNotFound)

	req = newRequest(t, http.MethodPatch, "/api/ssh-connections/nope", map[string]any{"name": "x"})
	w = callHandler(ServeSSHConnectionByID, req)
	assertStatus(t, w, http.StatusNotFound)
}

func TestServeSSHConnectionByID_MethodNotAllowed(t *testing.T) {
	setupSSHConnEnv(t)
	req := newRequest(t, http.MethodPut, "/api/ssh-connections/abc", nil)
	w := callHandler(ServeSSHConnectionByID, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}

// ── TOFU ────────────────────────────────────────────────────────────────

func TestServeSSHConnections_FirstConnectRecordsFingerprint(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")
	mgr := withTerminalManager(t)
	_ = mgr

	created := mustCreateConn(t, sshconn.Connection{
		Name: "first", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK          bool   `json:"ok"`
		HostKey     string `json:"host_key"`
		ErrCode     string `json:"errcode"`
		SessionID   string `json:"sessionId"`
		ConnectionID string `json:"connection_id"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.True(t, out.OK, "first connect to a saved connection should succeed, got errcode=%q", out.ErrCode)
	assert.Equal(t, srv.fingerprint, out.HostKey)

	// The fingerprint is now recorded on the connection.
	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, srv.fingerprint, got.HostKey)
	assert.NotEmpty(t, got.LastConnectedAt)
}

func TestServeSSHConnect_ChangedHostKeyIsRejected(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")
	withTerminalManager(t)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "changed", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")
	// Pretend a DIFFERENT fingerprint was recorded earlier.
	require.NoError(t, sshconn.SetHostKey(created.ID, "SHA256:thisisnotwhatserversends"))

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK              bool   `json:"ok"`
		ErrCode         string `json:"errcode"`
		SeenHostKey     string `json:"seen_host_key"`
		RecordedHostKey string `json:"recorded_host_key"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK, "a changed host key must never be accepted silently")
	assert.Equal(t, terminal.ErrCodeSSHHostKeyChange, out.ErrCode)
	assert.Equal(t, srv.fingerprint, out.SeenHostKey)
	assert.Equal(t, "SHA256:thisisnotwhatserversends", out.RecordedHostKey)

	// The recorded fingerprint is left alone until the user confirms.
	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "SHA256:thisisnotwhatserversends", got.HostKey)
}

func TestServeSSHConnect_AcceptNewHostKeyAfterConfirmation(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")
	withTerminalManager(t)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "accept", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")
	require.NoError(t, sshconn.SetHostKey(created.ID, "SHA256:oldfingerprint"))

	// The user confirms the fingerprint the server presents now.
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id":                  created.ID,
		"accept_new_host_key":            true,
		"accept_host_key_fingerprint":    srv.fingerprint,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK, "after confirmation the connect must proceed, got errcode=%q", out.ErrCode)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, srv.fingerprint, got.HostKey, "the confirmed fingerprint must be recorded")
}

func TestServeSSHConnect_AcceptNewHostKeyWithWrongFingerprintIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")
	withTerminalManager(t)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "stale", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")
	require.NoError(t, sshconn.SetHostKey(created.ID, "SHA256:oldfingerprint"))

	// A STALE confirmation: the user confirmed a fingerprint that is not the
	// one the server presents now.
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id":               created.ID,
		"accept_new_host_key":         true,
		"accept_host_key_fingerprint": "SHA256:differentstaleone",
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK, "a stale confirmation must not overwrite the record")
	assert.Equal(t, terminal.ErrCodeSSHHostKeyChange, out.ErrCode)
}

func TestServeSSHConnectionTrustNewHostKey_UpdatesFingerprint(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")

	created := mustCreateConn(t, sshconn.Connection{
		Name: "trust", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")
	require.NoError(t, sshconn.SetHostKey(created.ID, "SHA256:old"))

	req := newRequest(t, http.MethodPost, "/api/ssh-connections/"+created.ID+"/trust-new-host-key",
		map[string]any{"fingerprint": srv.fingerprint})
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, srv.fingerprint, got.HostKey)
}

func TestServeSSHConnectionTrustNewHostKey_RejectsStaleFingerprint(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")

	created := mustCreateConn(t, sshconn.Connection{
		Name: "trust2", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/ssh-connections/"+created.ID+"/trust-new-host-key",
		map[string]any{"fingerprint": "SHA256:notwhatserversends"})
	w := callHandler(ServeSSHConnectionByID, req)
	assertStatus(t, w, http.StatusConflict)
}

// ── test connection ────────────────────────────────────────────────────

func TestServeSSHConnectionTest_SuccessDoesNotRecordFingerprint(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")

	created := mustCreateConn(t, sshconn.Connection{
		Name: "测试", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/ssh-connections/"+created.ID+"/test", nil)
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	var out struct {
		OK       bool   `json:"ok"`
		SeenHost string `json:"seen_host_key"`
		ErrCode  string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK, "test connection should succeed, errcode=%q", out.ErrCode)
	assert.Equal(t, srv.fingerprint, out.SeenHost)

	// Testing is not trusting: the record still has no fingerprint.
	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "", got.HostKey, "a test must not record the fingerprint")
}

func TestServeSSHConnectionTest_WrongPasswordReportsAuthFailed(t *testing.T) {
	setupSSHConnEnv(t)
	srv := newSSHStubServer(t, "secret")

	created := mustCreateConn(t, sshconn.Connection{
		Name: "badpw", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "wrong")

	req := newRequest(t, http.MethodPost, "/api/ssh-connections/"+created.ID+"/test", nil)
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHAuthFailed, out.ErrCode)
}

// ── helpers ────────────────────────────────────────────────────────────

func mustCreateConn(t *testing.T, c sshconn.Connection, credential string) sshconn.Connection {
	t.Helper()
	got, err := sshconn.Create(c, credential)
	require.NoError(t, err)
	return got
}

// assertStatusf is a tiny wrapper so table cases can name their case.
func assertStatusf(t *testing.T, w *httptest.ResponseRecorder, want int, msg string, args ...any) {
	t.Helper()
	assert.Equal(t, want, w.Code, msg, args)
}
