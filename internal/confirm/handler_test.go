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

// TestDescribeConfigNamesIdentitySkillsAndDefault 确认同一接口上的新写入也会说清
// 改的是什么，而不是笼统的「各项服务配置」。
func TestDescribeConfigNamesIdentitySkillsAndDefault(t *testing.T) {
	rule, ok := Match(http.MethodPatch, "/api/config")
	require.True(t, ok)

	identity := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"user":{"nickname":"阿泽","profile":"产品经理"}}`))
	got := Describe(rule, identity)
	require.Contains(t, got, "称谓改为「阿泽」")
	require.Contains(t, got, "自我介绍改为 4 字")
	require.NotContains(t, got, "产品经理", "自我介绍正文不回显（可能很长或含隐私）")

	cleared := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"user":{"nickname":"","profile":""}}`))
	got = Describe(rule, cleared)
	require.Contains(t, got, "清空称谓")
	require.Contains(t, got, "清空自我介绍")

	skills := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"skills":{"dirs":["/a","/b"],"repos":[{"url":"https://x"}]}}`))
	got = Describe(rule, skills)
	require.Contains(t, got, "技能目录：2 个")
	require.Contains(t, got, "技能仓库：1 个")

	def := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"default_agent":"claude"}`))
	require.Contains(t, Describe(rule, def), "默认智能体改为「claude」")
}

// TestDescribeToolSwitchesAndProjectSkills 确认走独立端点的写入也会说清对象。
func TestDescribeToolSwitchesAndProjectSkills(t *testing.T) {
	rule, ok := Match(http.MethodPut, "/api/mcp/tools")
	require.True(t, ok)
	got := Describe(rule, httptest.NewRequest(http.MethodPut, "/api/mcp/tools",
		strings.NewReader(`{"enabled":["list_tasks","delete_task"]}`)))
	require.Contains(t, got, "启用 2 个工具")
	require.Contains(t, got, "delete_task")

	got = Describe(rule, httptest.NewRequest(http.MethodPut, "/api/mcp/tools",
		strings.NewReader(`{"enabled":[]}`)))
	require.Contains(t, got, "关闭全部内置工具")

	rule, ok = Match(http.MethodPut, "/api/skills/project-dirs")
	require.True(t, ok)
	got = Describe(rule, httptest.NewRequest(http.MethodPut, "/api/skills/project-dirs",
		strings.NewReader(`{"dirs":["a","b"]}`)))
	require.Contains(t, got, "项目技能目录：2 个")

	rule, ok = Match(http.MethodPut, "/api/skills/project-repos")
	require.True(t, ok)
	got = Describe(rule, httptest.NewRequest(http.MethodPut, "/api/skills/project-repos",
		strings.NewReader(`{"repos":[{"url":"https://example.com/x.git"}]}`)))
	require.Contains(t, got, "项目技能仓库：1 个")
	require.Contains(t, got, "example.com")
}

// 知识库的危险动作弹窗必须说清动的是哪个库、哪份文档——只写
// 「DELETE /api/kb/documents」用户没法判断该不该点允许。
func TestDescribeKBObjects(t *testing.T) {
	origColl, origDoc := kbCollectionLookup, kbDocumentLookup
	t.Cleanup(func() { kbCollectionLookup, kbDocumentLookup = origColl, origDoc })
	kbCollectionLookup = func(id int64) (string, bool) {
		if id == 7 {
			return "制度", true
		}
		return "", false
	}
	kbDocumentLookup = func(id int64) (string, bool) {
		if id == 9 {
			return "handbook.md", true
		}
		return "", false
	}

	// 删除文档：名字在查询串里。
	req := httptest.NewRequest(http.MethodDelete, "/api/kb/documents?id=9", http.NoBody)
	require.Contains(t, Describe(Rule{}, req), "文档「handbook.md」")

	// 查不到名字时退回 id，弹窗照常显示。
	req = httptest.NewRequest(http.MethodDelete, "/api/kb/documents?id=404", http.NoBody)
	require.Contains(t, Describe(Rule{}, req), "文档 #404")

	// 删除知识库：库名 + id。
	req = httptest.NewRequest(http.MethodDelete, "/api/kb/collections?id=7", http.NoBody)
	require.Contains(t, Describe(Rule{}, req), "知识库「制度」")

	// 往库里加文件：文件名与目标库都要出现。
	req = httptest.NewRequest(http.MethodPost, "/api/kb/documents",
		strings.NewReader(`{"collection_id":7,"path":"docs/handbook.md"}`))
	detail := Describe(Rule{}, req)
	require.Contains(t, detail, "文件「handbook.md」")
	require.Contains(t, detail, "知识库「制度」")

	// 新建知识库：名字在请求体里。
	req = httptest.NewRequest(http.MethodPost, "/api/kb/collections", strings.NewReader(`{"name":"新库"}`))
	require.Contains(t, Describe(Rule{}, req), "知识库「新库」")

	// 重建索引：目标库。
	req = httptest.NewRequest(http.MethodPost, "/api/kb/reindex", strings.NewReader(`{"collection_id":7}`))
	require.Contains(t, Describe(Rule{}, req), "知识库「制度」")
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
