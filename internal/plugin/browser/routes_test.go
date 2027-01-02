package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/middleware"
	"clawbench/internal/plugins"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withBroker 把进程级通道换成测试专用的一份（在线），结束后恢复。
func withBroker(t *testing.T) (*Broker, *sentCommands) {
	t.Helper()
	b, sent := newTestBroker(t, true)
	t.Cleanup(SetDefaultForTest(b))
	return b, sent
}

// postJSON 造一个本机来的 POST 请求。
//
// RemoteAddr 必须是回环地址：middleware.IsMCPTokenRequest 只认本机来的
// 请求（令牌文件本来就只有本机进程读得到），httptest 默认的 192.0.2.1
// 会让每个带令牌的用例都被判成「非本机」。
func postJSON(path, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	return req
}

// postJSONWithMCPToken 是带 MCP 令牌的 POST（AI 子进程发来的那条路）。
func postJSONWithMCPToken(body string) *http.Request {
	req := postJSON("/api/browser/exec", body)
	req.Header.Set(middleware.MCPTokenHeader, "test-token")
	return req
}

func TestServeClaimAndRelease(t *testing.T) {
	b, _ := withBroker(t)

	rec := httptest.NewRecorder()
	serveClaim(rec, postJSON("/api/browser/claim", `{"client_id":"dev-1","label":"laptop","platform":"electron"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	clients := b.Clients()
	require.Len(t, clients, 1)
	assert.Equal(t, "dev-1", clients[0].ClientID)
	assert.Equal(t, "laptop", clients[0].Name)
	assert.Equal(t, "electron", clients[0].Platform)
	assert.True(t, clients[0].TabOpen)

	rec = httptest.NewRecorder()
	serveRelease(rec, postJSON("/api/browser/release", `{"client_id":"dev-1"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	clients = b.Clients()
	if len(clients) == 1 {
		assert.False(t, clients[0].TabOpen, "release 之后这台设备不再开着页签")
	}
}

// TestServeClaim_SecondClientDoesNotTakeOver 第二台设备认领不再接管：两台都在
// 名单里，谁也不会收到「被接管」。
func TestServeClaim_SecondClientDoesNotTakeOver(t *testing.T) {
	b, _ := withBroker(t)

	for _, id := range []string{"dev-1", "dev-2"} {
		rec := httptest.NewRecorder()
		serveClaim(rec, postJSON("/api/browser/claim", `{"client_id":"`+id+`"}`))
		require.Equal(t, http.StatusOK, rec.Code)
	}
	clients := b.Clients()
	require.Len(t, clients, 2, "多台设备可以同时开着浏览器页签")
}

// TestServeMode：/api/browser/mode 记下这台设备的网络模式；非法值 400。
func TestServeMode(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-1", "laptop", "electron")

	rec := httptest.NewRecorder()
	serveMode(rec, postJSON("/api/browser/mode", `{"client_id":"dev-1","mode":"server"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	clients := b.Clients()
	require.Len(t, clients, 1)
	assert.Equal(t, ModeServer, clients[0].Mode)

	// 认领时带的 mode 也生效（老壳不带就保留上次记下的）。
	rec = httptest.NewRecorder()
	serveClaim(rec, postJSON("/api/browser/claim", `{"client_id":"dev-1","mode":"client"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, ModeClient, b.Clients()[0].Mode)

	for _, body := range []string{`{"client_id":"dev-1","mode":"sideways"}`, `{"client_id":"dev-1"}`, `{"mode":"server"}`} {
		rec = httptest.NewRecorder()
		serveMode(rec, postJSON("/api/browser/mode", body))
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
}

func TestServeClaim_RejectsMissingClientID(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveClaim(rec, postJSON("/api/browser/claim", `{}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestServeState(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-2", "laptop", "electron")

	rec := httptest.NewRecorder()
	serveState(rec, httptest.NewRequest(http.MethodGet, "/api/browser/state", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var got struct {
		Clients []ClientInfo `json:"clients"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Clients, 1)
	assert.Equal(t, "dev-2", got.Clients[0].ClientID)
	assert.True(t, got.Clients[0].TabOpen)

	// 状态里不再有单个 owner 与 paused：多台设备各有各的页签状态。
	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	_, hasOwner := raw["owner"]
	assert.False(t, hasOwner, "多客户端之后没有「唯一主人」这个字段")
	_, hasPaused := raw["paused"]
	assert.False(t, hasPaused, "暂停按钮已删掉，状态里不该再有 paused")
}

// TestServeClients_ListsClientsForTheModel browser_clients 工具拿到的是设备清单。
func TestServeClients_ListsClientsForTheModel(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-2", "laptop", "electron")
	defer tokenForTest(t)()

	req := httptest.NewRequest(http.MethodGet, "/api/browser/clients", http.NoBody)
	req.Header.Set(middleware.MCPTokenHeader, "test-token")
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	serveClients(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Contains(t, got["text"], "laptop")
	assert.Contains(t, got["text"], "dev-2")
}

// TestServeClients_RequiresMCPToken 列设备是给 AI 用的入口。
func TestServeClients_RequiresMCPToken(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveClients(rec, httptest.NewRequest(http.MethodGet, "/api/browser/clients", http.NoBody))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// TestServeSelect_PicksTheClientForThisSession browser_use_client 把这次会话的
// 目标定下来，之后同一会话的命令发给它。
func TestServeSelect_PicksTheClientForThisSession(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-2", "Pixel 9", "android")
	defer tokenForTest(t)()

	req := postJSON("/api/browser/select", `{"client":"Pixel 9"}`)
	req.Header.Set(middleware.MCPTokenHeader, "test-token")
	rec := httptest.NewRecorder()
	serveSelect(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Contains(t, got["text"], "Pixel 9")
	assert.Equal(t, "dev-2", b.Selected(""))
}

// TestServeSelect_UnknownClientIsConflict 选一台不存在的设备：409 且带清单。
func TestServeSelect_UnknownClientIsConflict(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-1", "laptop", "electron")
	defer tokenForTest(t)()

	req := postJSON("/api/browser/select", `{"client":"ghost"}`)
	req.Header.Set(middleware.MCPTokenHeader, "test-token")
	rec := httptest.NewRecorder()
	serveSelect(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "laptop")
}

// TestServeSelect_RequiresMCPToken 选设备也是给 AI 用的入口。
func TestServeSelect_RequiresMCPToken(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveSelect(rec, postJSON("/api/browser/select", `{"client":"dev-1"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// /api/browser/exec 只接受带 MCP 令牌的调用方：浏览器自己没有理由调它，
// 而它是给 AI 用的入口，被网页调到就等于任意页面都能驱动那个浏览器。
func TestServeExec_RequiresMCPToken(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveExec(rec, postJSON("/api/browser/exec", `{"name":"click"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestServeExec_ExecutesThroughBroker(t *testing.T) {
	b, sent := withBroker(t)
	b.Claim("dev-1", "", "")

	// 测试里绕过令牌校验那一层（它属于 middleware 的职责，已有自己的测试），
	// 直接验证「命令被转出去、结果被交回来」。
	origToken := tokenForTest(t)
	defer origToken()

	done := make(chan *httptest.ResponseRecorder)
	go func() {
		rec := httptest.NewRecorder()
		serveExec(rec, postJSONWithMCPToken(`{"name":"snapshot"}`))
		done <- rec
	}()

	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	cmd := sent.at(0)
	assert.Equal(t, "snapshot", cmd.Name)
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "url: https://example.com"}))

	rec := <-done
	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Contains(t, got["text"], "example.com")
}

// 没有客户端开着页签时，接口给 409（「这次没做成」）而不是 403（「你没权限」）：
// 模型会据此决定要不要让用户开页签，而不是以为自己没权限就放弃。
func TestServeExec_NoOwnerIsConflict(t *testing.T) {
	withBroker(t)
	defer tokenForTest(t)()

	rec := httptest.NewRecorder()
	serveExec(rec, postJSONWithMCPToken(`{"name":"click"}`))
	assert.Equal(t, http.StatusConflict, rec.Code)
}

func TestServeResult_AnswersWaitingCommand(t *testing.T) {
	b, sent := withBroker(t)
	b.Claim("dev-1", "", "")

	done := make(chan Result)
	go func() {
		res, err := b.Exec(context.Background(), "s1", "", "click", nil)
		require.NoError(t, err)
		done <- res
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	id := sent.at(0).ID

	rec := httptest.NewRecorder()
	serveResult(rec, postJSON("/api/browser/result", `{"id":"`+id+`","ok":true,"text":"done"}`))
	require.Equal(t, http.StatusOK, rec.Code)

	select {
	case res := <-done:
		assert.Equal(t, "done", res.Text)
	case <-time.After(time.Second):
		t.Fatal("结果没有交回给等待中的命令")
	}
}

func TestServeResult_UnknownIDIs404(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveResult(rec, postJSON("/api/browser/result", `{"id":"nope","ok":true}`))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestServeResult_MissingIDIsBadRequest(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveResult(rec, postJSON("/api/browser/result", `{"ok":true}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestServeExec_RejectsGet(t *testing.T) {
	withBroker(t)
	rec := httptest.NewRecorder()
	serveExec(rec, httptest.NewRequest(http.MethodGet, "/api/browser/exec", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// MountRoutes 必须把 8 条接口都挂上（少挂一条就等于「功能开着但那条 404」）。
func TestMountRoutes_DeclaresEveryEndpoint(t *testing.T) {
	var paths []string
	MountRoutes(plugins.Mount{Auth: func(pattern string, _ http.HandlerFunc) {
		paths = append(paths, pattern)
	}})
	assert.Equal(t, []string{
		"/api/browser/claim",
		"/api/browser/mode",
		"/api/browser/release",
		"/api/browser/state",
		"/api/browser/clients",
		"/api/browser/select",
		"/api/browser/exec",
		"/api/browser/result",
	}, paths)
}

// tokenForTest 让 middleware 认一个测试令牌，返回恢复函数。
//
// 直接改 middleware 的包级变量会让这个包的单测依赖另一个包的内部状态；
// 这里走它自己的 SetMCPToken，并在结束时清掉。
func tokenForTest(t *testing.T) func() {
	t.Helper()
	middleware.SetMCPToken("test-token")
	return func() { middleware.SetMCPToken("") }
}
