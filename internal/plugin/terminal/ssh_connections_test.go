package terminal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/sshconn"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupSSHConnEnv prepares DB (ssh_connections + secrets) and a data dir for
// the credential vault, which needs {DataDir}/secret.key.
//
// It also points HOME at a temp dir with an empty ~/.ssh: identity_file is
// bounded to ~/.ssh (ValidateIdentityFile), so a test path must live there.
func setupSSHConnEnv(t *testing.T) {
	t.Helper()
	setupTestEnv(t)
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })

	home := t.TempDir()
	require.NoError(t, os.MkdirAll(home+"/.ssh", 0o700))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

// sshKeyPath returns a path inside the test HOME's ~/.ssh (the only place
// identity_file may point at).
func sshKeyPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")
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
		OK         bool               `json:"ok"`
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
		"identity_file": sshKeyPath(t),
	})
	w = callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)
}

func TestServeSSHConnections_CreateRejectsBadFields(t *testing.T) {
	setupSSHConnEnv(t)
	cases := []map[string]any{
		{"host": "h", "username": "u", "password": "p"},                               // no name
		{"name": "n", "username": "u", "password": "p"},                               // no host
		{"name": "n", "host": "h", "password": "p"},                                   // no user
		{"name": "n", "host": "h", "username": "u", "auth": "magic", "password": "p"}, // bad auth
		{"name": "n", "host": "h", "username": "u", "port": 70000, "password": "p"},   // bad port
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
	srv := newSSHStubServer(t)
	withTerminalManager(t)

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
		OK           bool   `json:"ok"`
		HostKey      string `json:"host_key"`
		ErrCode      string `json:"errcode"`
		SessionID    string `json:"sessionId"`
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
	srv := newSSHStubServer(t)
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
	srv := newSSHStubServer(t)
	withTerminalManager(t)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "accept", Host: srv.host(), Port: srv.port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")
	require.NoError(t, sshconn.SetHostKey(created.ID, "SHA256:oldfingerprint"))

	// The user confirms the fingerprint the server presents now.
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id":               created.ID,
		"accept_new_host_key":         true,
		"accept_host_key_fingerprint": srv.fingerprint,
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
	srv := newSSHStubServer(t)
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
	srv := newSSHStubServer(t)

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
	srv := newSSHStubServer(t)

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
	srv := newSSHStubServer(t)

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
	srv := newSSHStubServer(t)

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

// ── ~/.ssh/config import endpoints ────────────────────────────────────

// importTestConfig writes a config file and points CLAWBENCH_SSH_CONFIG at it
// (the env override the importer honors).
func importTestConfig(t *testing.T, content string) {
	t.Helper()
	path := t.TempDir() + "/ssh_config"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	t.Setenv("CLAWBENCH_SSH_CONFIG", path)
}

func TestServeSSHConfigImportPreview_ListsHostBlocks(t *testing.T) {
	setupSSHConnEnv(t)
	importTestConfig(t, `
Host devbox
  HostName 192.168.1.20
  Port 2222
  User dev
  IdentityFile ~/.ssh/id_dev

Host *
  User fallback
  ProxyJump bastion
`)

	req := newRequest(t, http.MethodGet, "/api/ssh-connections/import-preview", nil)
	w := callHandler(ServeSSHConfigImportPreview, req)
	assertOK(t, w)

	var out struct {
		Items []struct {
			Host         string `json:"host"`
			HostName     string `json:"hostname"`
			Port         int    `json:"port"`
			User         string `json:"user"`
			IdentityFile string `json:"identity_file"`
		} `json:"items"`
		Path string `json:"path"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.Len(t, out.Items, 1, "the wildcard block must not be listed")
	assert.Equal(t, "devbox", out.Items[0].Host)
	assert.Equal(t, "192.168.1.20", out.Items[0].HostName)
	assert.Equal(t, 2222, out.Items[0].Port)
	assert.Equal(t, "dev", out.Items[0].User)
	assert.Contains(t, out.Items[0].IdentityFile, "id_dev")
	assert.NotEmpty(t, out.Path)
}

func TestServeSSHConfigImportPreview_NoFileIsEmptyNotError(t *testing.T) {
	setupSSHConnEnv(t)
	t.Setenv("CLAWBENCH_SSH_CONFIG", t.TempDir()+"/does-not-exist")

	req := newRequest(t, http.MethodGet, "/api/ssh-connections/import-preview", nil)
	w := callHandler(ServeSSHConfigImportPreview, req)
	assertOK(t, w)

	var out struct {
		Items []json.RawMessage `json:"items"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.Empty(t, out.Items)
}

func TestServeSSHConfigImport_ImportsSelectedAndSkipsDuplicates(t *testing.T) {
	setupSSHConnEnv(t)

	// One host with an identity file (→ auth=key), one without (→ auth=password,
	// credential to be filled in later).
	body := map[string]any{
		"items": []map[string]any{
			{"host": "devbox", "hostname": "10.0.0.5", "port": 2222, "user": "dev", "identity_file": sshKeyPath(t)},
			{"host": "nas", "hostname": "10.0.0.9", "port": 22, "user": "admin", "identity_file": ""},
			{"host": "", "user": "nobody"},              // no host → skipped
			{"host": "nouser", "hostname": "10.0.0.10"}, // no user → skipped
		},
	}
	req := newRequest(t, http.MethodPost, "/api/ssh-connections/import", body)
	w := callHandler(ServeSSHConfigImport, req)
	assertOK(t, w)

	var out struct {
		OK       bool `json:"ok"`
		Imported int  `json:"imported"`
		Skipped  int  `json:"skipped"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK)
	assert.Equal(t, 2, out.Imported)
	assert.Equal(t, 2, out.Skipped)

	list, err := sshconn.List()
	require.NoError(t, err)
	require.Len(t, list, 2)

	byName := map[string]sshconn.Connection{}
	for _, c := range list {
		byName[c.Name] = c
	}
	dev := byName["devbox"]
	assert.Equal(t, "10.0.0.5", dev.Host)
	assert.Equal(t, 2222, dev.Port)
	assert.Equal(t, sshconn.AuthKey, dev.Auth, "an identity file makes it a key connection")
	assert.Equal(t, sshKeyPath(t), dev.IdentityFile)
	assert.False(t, dev.HasSecret)

	nas := byName["nas"]
	assert.Equal(t, sshconn.AuthPassword, nas.Auth, "no identity file → password auth, credential to add later")
	assert.Equal(t, 22, nas.Port)

	// Importing the same host again must NOT overwrite — it is skipped.
	req = newRequest(t, http.MethodPost, "/api/ssh-connections/import", map[string]any{
		"items": []map[string]any{{"host": "devbox", "hostname": "10.9.9.9", "user": "other"}},
	})
	w = callHandler(ServeSSHConfigImport, req)
	assertOK(t, w)
	decodeRespJSON(t, w.Body, &out)
	assert.Equal(t, 0, out.Imported)
	assert.Equal(t, 1, out.Skipped)

	got, err := sshconn.Get(dev.ID)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.5", got.Host, "a duplicate import must not overwrite the existing record")
}

// ── PATCH semantics ────────────────────────────────────────────────────

func TestServeSSHConnectionByID_RenameOnlyKeepsIdentityFile(t *testing.T) {
	setupSSHConnEnv(t)
	created := mustCreateConn(t, sshconn.Connection{
		Name: "orig", Host: "10.0.0.1", Port: 22, Username: "u",
		Auth: sshconn.AuthKey, IdentityFile: sshKeyPath(t),
	}, "")

	// A partial PATCH that only renames must not wipe identity_file.
	req := newRequest(t, http.MethodPatch, "/api/ssh-connections/"+created.ID, map[string]any{
		"name": "renamed",
	})
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.Equal(t, sshKeyPath(t), got.IdentityFile, "rename must keep the identity file")
}

func TestServeSSHConnectionByID_SwitchAuthKindRequiresNewCredential(t *testing.T) {
	setupSSHConnEnv(t)
	created := mustCreateConn(t, sshconn.Connection{
		Name: "pw", Host: "10.0.0.1", Port: 22, Username: "u", Auth: sshconn.AuthPassword,
	}, "my-password")

	// Switching to key auth WITHOUT a new key must be rejected: otherwise the
	// stored password would be parsed as a PEM key.
	req := newRequest(t, http.MethodPatch, "/api/ssh-connections/"+created.ID, map[string]any{
		"auth": "key",
	})
	w := callHandler(ServeSSHConnectionByID, req)
	assertStatus(t, w, http.StatusBadRequest)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, sshconn.AuthPassword, got.Auth, "the rejected switch must not change the record")

	// With a new private key it works, and the old password is replaced.
	req = newRequest(t, http.MethodPatch, "/api/ssh-connections/"+created.ID, map[string]any{
		"auth":        "key",
		"private_key": "-----BEGIN OPENSSH PRIVATE KEY-----",
	})
	w = callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	got, err = sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, sshconn.AuthKey, got.Auth)
	cred, err := sshconn.Secret(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "-----BEGIN OPENSSH PRIVATE KEY-----", cred)
}

func TestServeSSHConnectionByID_SwitchAuthKindWithClearCredential(t *testing.T) {
	setupSSHConnEnv(t)
	created := mustCreateConn(t, sshconn.Connection{
		Name: "pw", Host: "10.0.0.1", Port: 22, Username: "u", Auth: sshconn.AuthPassword,
	}, "my-password")

	// Explicit clear_credential lets the user switch kinds without a new secret.
	req := newRequest(t, http.MethodPatch, "/api/ssh-connections/"+created.ID, map[string]any{
		"auth":             "key",
		"identity_file":    sshKeyPath(t),
		"clear_credential": true,
	})
	w := callHandler(ServeSSHConnectionByID, req)
	assertOK(t, w)

	got, err := sshconn.Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, sshconn.AuthKey, got.Auth)
	assert.False(t, got.HasSecret, "the old credential must be gone after clear_credential")
	cred, err := sshconn.Secret(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "", cred)
}
