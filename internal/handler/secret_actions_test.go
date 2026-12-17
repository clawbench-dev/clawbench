package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/secretrequest"
	"clawbench/internal/secretstore"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMCPGatewayToken = "test-mcp-gateway-token"

func setupSecretActionsTest(t *testing.T) (*testEnv, func()) {
	t.Helper()
	env, teardown := setupTestEnv(t)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	middleware.SetMCPToken(testMCPGatewayToken)
	require.NoError(t, secretstore.Create("API_KEY", "Call API", "sk-action-secret-123456"))
	return env, func() {
		middleware.SetMCPToken("")
		model.DataDir = origDataDir
		teardown()
	}
}

func mcpRequest(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	req := newRequest(t, method, path, body)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(middleware.MCPTokenHeader, testMCPGatewayToken)
	return req
}

func TestSecretToolActionsRequireMCPToken(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusForbidden)

	// Wrong token is rejected too.
	req = newRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(middleware.MCPTokenHeader, "wrong")
	w = callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestSecretToolList(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError)
	assert.Contains(t, resp.Text, "API_KEY: Call API")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")
}

func TestSecretToolHTTPSubstitutesAndRedacts(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(w, "got=%s body=%s", gotAuth, b)
	}))
	defer srv.Close()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", map[string]any{
		"url":     srv.URL + "/echo",
		"headers": map[string]string{"Authorization": "Bearer $API_KEY"},
		"body":    "k=${API_KEY}",
	})
	w := callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError)
	assert.Equal(t, "Bearer sk-action-secret-123456", gotAuth)
	assert.Contains(t, resp.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")
}

func TestSecretToolRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		// 这条靠 `echo key=$API_KEY` 让 shell 展开注入的变量；Windows 上 bash 工具
		// 走 cmd.exe，$NAME 不是变量语法（那里是 %NAME%），命令只会回显字面量。
		t.Skip("POSIX shell $NAME expansion is not available in cmd.exe")
	}
	env, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/run", map[string]any{
		"command":     "echo key=$API_KEY",
		"description": "print key",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSecretToolRun, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError, resp.Text)
	assert.Contains(t, resp.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")

	// Without a project cookie the command must not run in the server's cwd.
	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/run", map[string]any{
		"command":     "echo key=$API_KEY",
		"description": "print key",
	})
	w = callHandler(ServeSecretToolRun, req)
	assertStatus(t, w, http.StatusOK)
	resp = secretToolResponse{}
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Text, "No project is selected")
}

func TestSecretToolActionsRejectWrongMethodAndBadBody(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)

	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", nil)
	req.Body = http.NoBody
	w = callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusBadRequest)

	// Ensure raw JSON body path still decodes valid args.
	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", map[string]any{"url": "://bad"})
	w = callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.IsError)
	_ = json.Valid(w.Body.Bytes())
}

func TestSecretRequestToolAndRespondFlow(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	events := make(chan secretrequest.Event, 4)
	broker := secretrequest.NewBrokerWithHooks(
		func() bool { return true },
		func(ev secretrequest.Event) bool { events <- ev; return true },
	)
	restore := secretrequest.SetDefaultForTest(broker)
	defer restore()

	recCh := make(chan *httptest.ResponseRecorder, 1)
	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "NEW_KEY", "description": "For tests", "reason": "Need it now",
	})
	go func() { recCh <- callHandler(ServeSecretToolRequest, req) }()

	var ev secretrequest.Event
	select {
	case ev = <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("secret_request card was not pushed")
	}
	assert.Equal(t, "NEW_KEY", ev.Name)
	assert.Equal(t, "For tests", ev.Description)
	assert.Equal(t, "Need it now", ev.Reason)

	// Invalid value keeps the request pending and returns a field error.
	respReq := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": ev.ID, "save": true, "value": "",
	})
	w := callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Equal(t, 1, broker.Pending())

	// Saving stores the value and unblocks the tool with a value-free result.
	respReq = newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": ev.ID, "save": true, "value": "new-secret-value-123456",
	})
	w = callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusOK)

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-recCh:
	case <-time.After(2 * time.Second):
		t.Fatal("secret_request tool did not return")
	}
	assertStatus(t, rec, http.StatusOK)
	assert.NotContains(t, rec.Body.String(), "new-secret-value-123456")
	var out secretToolResponse
	decodeRespJSON(t, rec.Body, &out)
	assert.False(t, out.IsError, out.Text)
	assert.Contains(t, out.Text, "saved credential NEW_KEY")

	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-secret-value-123456", vals["NEW_KEY"])

	// Answering the same card twice is 404.
	respReq = newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": ev.ID, "save": false,
	})
	w = callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusNotFound)
}

func TestSecretRequestToolDeclined(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	events := make(chan secretrequest.Event, 2)
	broker := secretrequest.NewBrokerWithHooks(
		func() bool { return true },
		func(ev secretrequest.Event) bool { events <- ev; return true },
	)
	restore := secretrequest.SetDefaultForTest(broker)
	defer restore()

	recCh := make(chan *httptest.ResponseRecorder, 1)
	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "DECLINED_KEY", "description": "d", "reason": "r",
	})
	go func() { recCh <- callHandler(ServeSecretToolRequest, req) }()
	ev := <-events

	respReq := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": ev.ID, "save": false,
	})
	w := callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusOK)

	rec := <-recCh
	assertStatus(t, rec, http.StatusOK)
	var out secretToolResponse
	decodeRespJSON(t, rec.Body, &out)
	assert.True(t, out.IsError)
	assert.Contains(t, out.Text, "declined")
	list, err := secretstore.List()
	require.NoError(t, err)
	for _, item := range list {
		assert.NotEqual(t, "DECLINED_KEY", item.Name)
	}
}

func TestSecretRequestRespondValidation(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{"save": false})
	w := callHandler(ServeSecretRequestRespond, req)
	assertStatus(t, w, http.StatusBadRequest)

	req = newRequest(t, http.MethodGet, "/api/secrets/request/respond", nil)
	w = callHandler(ServeSecretRequestRespond, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}
