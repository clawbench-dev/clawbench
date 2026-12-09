package confirm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

func TestHandlerMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler(rec, httptest.NewRequest(http.MethodGet, "/api/mcp/confirm", http.NoBody))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Equal(t, http.MethodPost, rec.Header().Get("Allow"))
}

func TestHandlerBadBody(t *testing.T) {
	for _, body := range []string{`{`, `{"allow":true}`, `{}`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/mcp/confirm", strings.NewReader(body))
		Handler(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
}

func TestHandlerUnknownID(t *testing.T) {
	orig := defaultBroker
	defaultBroker = NewBroker()
	t.Cleanup(func() { defaultBroker = orig })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/confirm", strings.NewReader(`{"id":"nope","allow":true}`))
	Handler(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHandlerResolves(t *testing.T) {
	guardEnv(t, true)
	errCh := make(chan error, 1)
	go func() { errCh <- defaultBroker.Request(t.Context(), "/api/tasks/1", "删除任务", "x") }()
	id := waitOnePending(t, defaultBroker)

	rec := httptest.NewRecorder()
	body, _ := json.Marshal(ConfirmRequest{ID: id, Allow: true})
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/confirm", strings.NewReader(string(body)))
	Handler(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"ok":true}`, rec.Body.String())
	require.NoError(t, <-errCh)

	// 第二次点击同一个卡：404，不会重复执行。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/mcp/confirm", strings.NewReader(string(body)))
	Handler(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDescribeTaskFallbackAndLookup(t *testing.T) {
	orig := taskLookup
	t.Cleanup(func() { taskLookup = orig })

	rule, ok := Match(http.MethodDelete, "/api/tasks/7")
	require.True(t, ok)

	// 没有查询函数时退回 id。
	taskLookup = nil
	require.Equal(t, "任务 #7", Describe(rule, httptest.NewRequest(http.MethodDelete, "/api/tasks/7", http.NoBody)))

	// 查不到也退回 id。
	SetTaskLookup(func(int64) (*model.ScheduledTask, error) { return nil, errNotFound })
	require.Equal(t, "任务 #7", Describe(rule, httptest.NewRequest(http.MethodDelete, "/api/tasks/7", http.NoBody)))

	// 查到了就写名字与触发时间。
	SetTaskLookup(func(int64) (*model.ScheduledTask, error) {
		return &model.ScheduledTask{Name: "每日备份", CronExpr: "0 18 * * *"}, nil
	})
	got := Describe(rule, httptest.NewRequest(http.MethodDelete, "/api/tasks/7", http.NoBody))
	require.Equal(t, "任务「每日备份」，触发时间：每天 18:00", got)
}

func TestDescribeEventAndEmailTask(t *testing.T) {
	orig := taskLookup
	t.Cleanup(func() { taskLookup = orig })
	rule, _ := Match(http.MethodDelete, "/api/tasks/7")

	SetTaskLookup(func(int64) (*model.ScheduledTask, error) {
		return &model.ScheduledTask{Name: "PR 回复", TriggerMode: "event", EventTypes: "pr.opened"}, nil
	})
	require.Contains(t, Describe(rule, httptest.NewRequest(http.MethodDelete, "/api/tasks/7", http.NoBody)), "仓库事件触发")

	SetTaskLookup(func(int64) (*model.ScheduledTask, error) {
		return &model.ScheduledTask{Name: "邮件摘要", TriggerMode: "email"}, nil
	})
	require.Contains(t, Describe(rule, httptest.NewRequest(http.MethodDelete, "/api/tasks/7", http.NoBody)), "邮件触发")
}

func TestDescribeConfigShowsMCPDiff(t *testing.T) {
	orig := mcpServerNamesLookup
	t.Cleanup(func() { mcpServerNamesLookup = orig })

	rule, ok := Match(http.MethodPatch, "/api/config")
	require.True(t, ok)

	body := `{"mcp":{"servers":[{"name":"git"}]}}`
	req := func() *http.Request {
		return httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	}

	// 旧 [fs, db] → 新增 git、删除 fs 与 db：用户必须看到会少哪个服务。
	SetMCPServerNamesLookup(func() []string { return []string{"fs", "db"} })
	got := Describe(rule, req())
	require.Contains(t, got, "新增 MCP 服务：git")
	require.Contains(t, got, "删除 MCP 服务：fs、db")

	// 名字完全一致时明确说没变化，而不是空着。
	SetMCPServerNamesLookup(func() []string { return []string{"git"} })
	require.Contains(t, Describe(rule, req()), "无变化")

	// 请求没带 mcp.servers（改的是别的配置）时退回原描述。
	other := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{"language":"zh"}`))
	require.Equal(t, "各项服务配置", Describe(rule, other))
}

func TestReadAndRestoreBodyTooLarge(t *testing.T) {
	big := strings.Repeat("a", maxPeekBody+10)
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(big))
	_, err := readAndRestoreBody(r)
	require.ErrorIs(t, err, errBodyTooLarge)
	// 放回去的仍然是可以被 handler 完整读到的原始内容。
	buf := make([]byte, 16)
	n, _ := r.Body.Read(buf)
	require.Equal(t, 16, n)
}

var errNotFound = notFoundErr{}

type notFoundErr struct{}

func (notFoundErr) Error() string { return "not found" }
