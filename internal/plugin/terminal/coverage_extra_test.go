package terminal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/portregistry"
	"clawbench/internal/sshconn"
	"clawbench/internal/store"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rawJSONRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestSerialConnect_HandlerEdgeCases(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	// 方法不对。
	withTerminalManager(t)
	req := newRequest(t, http.MethodGet, "/api/terminal/serial/connect", nil)
	withProjectCookie(req, t.TempDir())
	assertStatus(t, callHandler(ServeSerialConnect, req), http.StatusMethodNotAllowed)

	// 终端被禁用。
	orig := GetTerminalManager()
	SetTerminalManager(nil)
	t.Cleanup(func() { SetTerminalManager(orig) })
	req = newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{"local_port": 1})
	withProjectCookie(req, t.TempDir())
	assertStatus(t, callHandler(ServeSerialConnect, req), http.StatusServiceUnavailable)
	SetTerminalManager(orig)

	// 未选项目。
	req = newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{"local_port": 1})
	assertStatus(t, callHandler(ServeSerialConnect, req), http.StatusForbidden)

	// 坏 JSON。
	req = rawJSONRequest(http.MethodPost, "/api/terminal/serial/connect", "{bad")
	withProjectCookie(req, t.TempDir())
	assertStatus(t, callHandler(ServeSerialConnect, req), http.StatusBadRequest)

	// 校验工具分支。
	origReg := portregistry.ProxyService
	portregistry.ProxyService = nil
	code, err := validateSerialMapping(1)
	require.Error(t, err)
	assert.Equal(t, "InternalError", code)
	portregistry.ProxyService = origReg

	assert.Equal(t, "TerminalSerialDeviceOffline", serialErrorMsgKey(terminal.ErrCodeSerialOffline))
	assert.Equal(t, "TerminalSerialUnsupported", serialErrorMsgKey(terminal.ErrCodeSerialUnsupported))
	assert.Equal(t, "TerminalSerialRefused", serialErrorMsgKey(terminal.ErrCodeSerialRefused))
	assert.Equal(t, "TerminalSSHSessionFailed", serialErrorMsgKey("other"))

	// 映射表里有别的端口时循环继续。
	reg := withProxyRegistry(t)
	dev := serialDevice(t, "Bridge")
	registerSerialMapping(t, reg, dev.ID)
	code, err = validateSerialMapping(freeLocalPort(t))
	require.Error(t, err)
	assert.Equal(t, terminal.ErrCodeSerialRefused, code)
}

func TestSSHConfigImportEdgeCases(t *testing.T) {
	setupSSHConnEnv(t)

	// preview 非 GET。
	req := newRequest(t, http.MethodPost, "/api/ssh-connections/import-preview", nil)
	assertStatus(t, callHandler(ServeSSHConfigImportPreview, req), http.StatusMethodNotAllowed)

	// 读取 config 失败（指向目录）。
	t.Setenv("CLAWBENCH_SSH_CONFIG", t.TempDir())
	req = newRequest(t, http.MethodGet, "/api/ssh-connections/import-preview", nil)
	assertStatus(t, callHandler(ServeSSHConfigImportPreview, req), http.StatusInternalServerError)

	// import 非 POST。
	req = newRequest(t, http.MethodGet, "/api/ssh-connections/import", nil)
	assertStatus(t, callHandler(ServeSSHConfigImport, req), http.StatusMethodNotAllowed)

	// 坏 JSON。
	req = rawJSONRequest(http.MethodPost, "/api/ssh-connections/import", "{bad")
	assertStatus(t, callHandler(ServeSSHConfigImport, req), http.StatusBadRequest)

	// 名称冲突跳过、hostname 为空回退、超长 hostname 创建失败跳过。
	req = newRequest(t, http.MethodPost, "/api/ssh-connections/import", map[string]any{
		"items": []map[string]any{
			{"host": "fallback", "user": "u"},
			{"host": "toolong", "hostname": strings.Repeat("a", 300), "user": "u"},
		},
	})
	w := callHandler(ServeSSHConfigImport, req)
	assertOK(t, w)
	var out struct {
		OK       bool `json:"ok"`
		Imported int  `json:"imported"`
		Skipped  int  `json:"skipped"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK)
	assert.Equal(t, 1, out.Imported)
	assert.Equal(t, 1, out.Skipped)

	// 列表失败 → 500。
	_, err := store.WriteExec(`DROP TABLE ssh_connections`)
	require.NoError(t, err)
	req = newRequest(t, http.MethodPost, "/api/ssh-connections/import", map[string]any{"items": []any{}})
	assertStatus(t, callHandler(ServeSSHConfigImport, req), http.StatusInternalServerError)
}

func TestSSHConnectHelpersAndMappings(t *testing.T) {
	for code, want := range map[string]string{
		terminal.ErrCodeSSHUnreachable:       "TerminalSSHUnreachable",
		terminal.ErrCodeSSHAuthFailed:        "TerminalSSHAuthFailed",
		terminal.ErrCodeSSHKeyInvalid:        "TerminalSSHKeyInvalid",
		terminal.ErrCodeSSHHandshake:         "TerminalSSHHandshakeFailed",
		terminal.ErrCodeSSHHostKeyChange:     "TerminalSSHHostKeyChanged",
		terminal.ErrCodeSSHSessionEnded:      "TerminalSSHSessionEnded",
		terminal.ErrCodeSSHEgressOffline:     "TerminalSSHEgressOffline",
		terminal.ErrCodeSSHEgressRefused:     "TerminalSSHEgressRefused",
		terminal.ErrCodeSSHEgressUnsupported: "TerminalSSHEgressUnsupported",
		"session_limit":                      "TerminalSSHSessionLimit",
		"other":                              "TerminalSSHSessionFailed",
	} {
		assert.Equal(t, want, sshErrorMsgKey(code))
	}
	assert.Equal(t, uint16(80), clampPTYDim(80))
	assert.Equal(t, uint16(0), clampPTYDim(-5))
	assert.Equal(t, uint16(0), clampPTYDim(maxPTYDim+1))

	// adHocTarget 的 key 分支。
	req := newRequest(t, http.MethodPost, "/x", nil)
	w := httptest.NewRecorder()
	target, ok := adHocTarget(w, req, sshConnectRequest{Host: "h", User: "u", Auth: sshconn.AuthKey, PrivateKey: "pem"})
	require.True(t, ok)
	assert.Equal(t, "pem", target.PrivateKey)
}

func TestSSHConnectionHelpers(t *testing.T) {
	setupSSHConnEnv(t)

	// 不存在的连接。
	_, _, code, err := resolveDialable("missing")
	assert.ErrorIs(t, err, sshconn.ErrNotFound)
	assert.Equal(t, "", code)

	// 有记录但无凭据且无 identity_file → ssh_auth_failed。
	noCred := mustCreateConn(t, sshconn.Connection{
		Name: "nocred", Host: "10.0.0.1", Port: 22, Username: "u", Auth: sshconn.AuthPassword,
	}, "")
	_, _, code, err = resolveDialable(noCred.ID)
	require.Error(t, err)
	assert.Equal(t, "ssh_auth_failed", code)

	// identity_file 存在时允许空凭据，并读出文件内容。
	home := os.Getenv("HOME")
	keyPath := filepath.Join(home, ".ssh", "id_test")
	require.NoError(t, os.WriteFile(keyPath, []byte("KEYDATA"), 0o600))
	keyConn := mustCreateConn(t, sshconn.Connection{
		Name: "keyconn", Host: "10.0.0.1", Port: 22, Username: "u",
		Auth: sshconn.AuthKey, IdentityFile: keyPath,
	}, "")
	c, cred, _, err := resolveDialable(keyConn.ID)
	require.NoError(t, err)
	assert.Equal(t, "", cred)
	target, seen := sshconnTarget(c, cred)
	assert.Equal(t, "KEYDATA", target.PrivateKey)
	require.NotNil(t, seen)
	assert.Equal(t, "", readIdentityFile(""))
	assert.Equal(t, "", readIdentityFile(filepath.Join(t.TempDir(), "missing")))
	assert.Equal(t, "KEYDATA", readIdentityFile(keyPath))

	// writeConnectionError 三个分支。
	rec := httptest.NewRecorder()
	writeConnectionError(rec, newRequest(t, http.MethodPost, "/x", nil), "", sshconn.ErrNotFound)
	assertStatus(t, rec, http.StatusNotFound)
	rec = httptest.NewRecorder()
	writeConnectionError(rec, newRequest(t, http.MethodPost, "/x", nil), "InternalError", assert.AnError)
	assertStatus(t, rec, http.StatusInternalServerError)
	rec = httptest.NewRecorder()
	writeConnectionError(rec, newRequest(t, http.MethodPost, "/x", nil), terminal.ErrCodeSSHAuthFailed, assert.AnError)
	assertOK(t, rec)

	// validateVia 各分支。
	_, err = validateVia(sshconn.Connection{ViaMappingLocalPort: 70000}, "")
	require.Error(t, err)
	orig := portregistry.ProxyService
	portregistry.ProxyService = nil
	_, err = validateVia(sshconn.Connection{ViaMappingLocalPort: 1234}, "")
	require.Error(t, err)
	portregistry.ProxyService = orig

	reg := withProxyRegistry(t)
	dev := serialDevice(t, "Bridge")
	port := registerSerialMapping(t, reg, dev.ID)
	code, err = validateVia(sshconn.Connection{ViaMappingLocalPort: port}, "")
	require.NoError(t, err)
	assert.Equal(t, "", code)
	_, err = validateVia(sshconn.Connection{ViaMappingLocalPort: freeLocalPort(t)}, "")
	require.Error(t, err)

	// probeHostKey / testSSHTarget 失败分支。
	_, _, err = testSSHTarget(terminal.SSHTarget{Host: "127.0.0.1", Port: 1, User: "u", Password: "p"}, nil)
	require.Error(t, err)
	code, _, err = probeHostKey(terminal.SSHTarget{Host: "127.0.0.1", Port: 1, User: "u", Password: "p"}, nil)
	require.Error(t, err)
	assert.NotEmpty(t, code)
}

func TestSSHConnect_TestModeSavedConnectionErrors(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	withProxyRegistry(t)

	// test 模式引用不存在的 saved 连接。
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": "missing", "test": true,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusNotFound)

	// test 模式缺少 host/user → 400。
	req = newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": "127.0.0.1", "test": true,
	})
	withProjectCookie(req, t.TempDir())
	w = callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusBadRequest)

	// 非 test 模式引用不存在的 saved 连接。
	req = newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": "missing",
	})
	withProjectCookie(req, t.TempDir())
	w = callHandler(ServeSSHConnect, req)
	assertStatus(t, w, http.StatusNotFound)

	// saved 连接 via 映射未配置 → 错误响应。
	viaConn := mustCreateConn(t, sshconn.Connection{
		Name: "via", Host: "10.0.0.1", Port: 22, Username: "u", Auth: sshconn.AuthPassword,
		ViaMappingLocalPort: 60000,
	}, "pw")
	req = newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": viaConn.ID, "test": true,
	})
	withProjectCookie(req, t.TempDir())
	w = callHandler(ServeSSHConnect, req)
	assertOK(t, w)
	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHEgressRefused, out.ErrCode)

	// saved 连接接受新指纹但服务器不可达 → probeHostKey 失败。
	unreach := mustCreateConn(t, sshconn.Connection{
		Name: "unreach", Host: "127.0.0.1", Port: 1, Username: "u", Auth: sshconn.AuthPassword,
	}, "pw")
	req = newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": unreach.ID, "accept_new_host_key": true,
	})
	withProjectCookie(req, t.TempDir())
	w = callHandler(ServeSSHConnect, req)
	assertOK(t, w)
	out = struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}{}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.NotEmpty(t, out.ErrCode)
}

func TestSSHConnect_SaveNameFailureIsBestEffort(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	srv := newSSHStubServer(t)
	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"host": srv.host(), "port": srv.port, "user": "dev", "auth": "password", "password": "secret",
		"save_name": strings.Repeat("n", 120), // 名称超长导致保存失败
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)
	var out struct {
		OK           bool   `json:"ok"`
		SessionID    string `json:"sessionId"`
		ConnectionID string `json:"connection_id"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK)
	assert.NotEmpty(t, out.SessionID)
	assert.Empty(t, out.ConnectionID)
}
