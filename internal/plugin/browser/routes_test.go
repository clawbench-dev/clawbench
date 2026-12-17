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

// withBroker 把进程级通道换成测试专用的一份，结束后恢复。
func withBroker(t *testing.T, online bool) (*Broker, *sentCommands) {
	t.Helper()
	b, sent := newTestBroker(t, online)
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
func postJSONWithMCPToken(path, body string) *http.Request {
	req := postJSON(path, body)
	req.Header.Set(middleware.MCPTokenHeader, "test-token")
	return req
}

func TestServeClaimAndRelease(t *testing.T) {
	b, _ := withBroker(t, true)

	rec := httptest.NewRecorder()
	serveClaim(rec, postJSON("/api/browser/claim", `{"client_id":"dev-1"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	owner, _ := b.State()
	assert.Equal(t, "dev-1", owner)

	rec = httptest.NewRecorder()
	serveRelease(rec, postJSON("/api/browser/release", `{"client_id":"dev-1"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	owner, _ = b.State()
	assert.Empty(t, owner)
}

func TestServeClaim_RejectsMissingClientID(t *testing.T) {
	withBroker(t, true)
	rec := httptest.NewRecorder()
	serveClaim(rec, postJSON("/api/browser/claim", `{}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestServeControl_PauseAndResume(t *testing.T) {
	b, _ := withBroker(t, true)
	b.Claim("dev-1")

	rec := httptest.NewRecorder()
	serveControl(rec, postJSON("/api/browser/control", `{"paused":true}`))
	require.Equal(t, http.StatusOK, rec.Code)
	_, paused := b.State()
	assert.True(t, paused)

	rec = httptest.NewRecorder()
	serveControl(rec, postJSON("/api/browser/control", `{"paused":false}`))
	require.Equal(t, http.StatusOK, rec.Code)
	_, paused = b.State()
	assert.False(t, paused)
}

// 「没传 paused」不能当成「恢复」：那会让一次写错字段的请求悄悄解除了暂停。
func TestServeControl_MissingFieldIsBadRequest(t *testing.T) {
	b, _ := withBroker(t, true)
	b.SetPaused(true)
	rec := httptest.NewRecorder()
	serveControl(rec, postJSON("/api/browser/control", `{}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	_, paused := b.State()
	assert.True(t, paused, "缺字段的请求不该改状态")
}

func TestServeState(t *testing.T) {
	b, _ := withBroker(t, true)
	b.Claim("dev-2")

	rec := httptest.NewRecorder()
	serveState(rec, httptest.NewRequest(http.MethodGet, "/api/browser/state", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "dev-2", got["owner"])
	assert.Equal(t, false, got["paused"])
}

// /api/browser/exec 只接受带 MCP 令牌的调用方：浏览器自己没有理由调它，
// 而它是给 AI 用的入口，被网页调到就等于任意页面都能驱动那个浏览器。
func TestServeExec_RequiresMCPToken(t *testing.T) {
	withBroker(t, true)
	rec := httptest.NewRecorder()
	serveExec(rec, postJSON("/api/browser/exec", `{"name":"click"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestServeExec_ExecutesThroughBroker(t *testing.T) {
	b, sent := withBroker(t, true)
	b.Claim("dev-1")

	// 测试里绕过令牌校验那一层（它属于 middleware 的职责，已有自己的测试），
	// 直接验证「命令被转出去、结果被交回来」。
	origToken := tokenForTest(t)
	defer origToken()

	done := make(chan *httptest.ResponseRecorder)
	go func() {
		rec := httptest.NewRecorder()
		serveExec(rec, postJSONWithMCPToken("/api/browser/exec", `{"name":"snapshot"}`))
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
	withBroker(t, true)
	defer tokenForTest(t)()

	rec := httptest.NewRecorder()
	serveExec(rec, postJSONWithMCPToken("/api/browser/exec", `{"name":"click"}`))
	assert.Equal(t, http.StatusConflict, rec.Code)
}

func TestServeResult_AnswersWaitingCommand(t *testing.T) {
	b, sent := withBroker(t, true)
	b.Claim("dev-1")

	done := make(chan Result)
	go func() {
		res, err := b.Exec(context.Background(), "click", nil)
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
	withBroker(t, true)
	rec := httptest.NewRecorder()
	serveResult(rec, postJSON("/api/browser/result", `{"id":"nope","ok":true}`))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestServeResult_MissingIDIsBadRequest(t *testing.T) {
	withBroker(t, true)
	rec := httptest.NewRecorder()
	serveResult(rec, postJSON("/api/browser/result", `{"ok":true}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestServeExec_RejectsGet(t *testing.T) {
	withBroker(t, true)
	rec := httptest.NewRecorder()
	serveExec(rec, httptest.NewRequest(http.MethodGet, "/api/browser/exec", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// MountRoutes 必须把 6 条接口都挂上（少挂一条就等于「功能开着但那条 404」）。
func TestMountRoutes_DeclaresEveryEndpoint(t *testing.T) {
	var paths []string
	MountRoutes(plugins.Mount{Auth: func(pattern string, _ http.HandlerFunc) {
		paths = append(paths, pattern)
	}})
	assert.Equal(t, []string{
		"/api/browser/claim",
		"/api/browser/release",
		"/api/browser/control",
		"/api/browser/state",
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
