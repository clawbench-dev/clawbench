package confirm

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatch(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
		title        string
	}{
		{http.MethodDelete, "/api/tasks/12", true, "删除任务"},
		{http.MethodDelete, "/api/tasks/12/", true, "删除任务"},
		{http.MethodDelete, "/api/tasks//12", true, "删除任务"},
		{http.MethodDelete, "/api/tasks", false, ""},         // 列表/创建不是删除
		{http.MethodDelete, "/api/tasks-extra/1", false, ""}, // 段边界
		{http.MethodDelete, "/api/todos/5", true, "删除待办"},
		{http.MethodPost, "/api/todos/clear-done", true, "清空已完成待办"},
		{http.MethodPost, "/api/todos/5", false, ""},
		{http.MethodPost, "/api/todos", false, ""},
		{http.MethodDelete, "/api/todos", false, ""},
		{http.MethodDelete, "/api/todos-extra/5", false, ""},
		{http.MethodPatch, "/api/todos/5", false, ""},                       // 改/勾完成可逆，不弹
		{http.MethodDelete, "/api/apps/todo-app/api/todos/5", true, "删除待办"}, // 托管应用的路径仍命中旧规则
		{http.MethodDelete, "/api/workflows/wf1", true, "删除工作流"},
		{http.MethodDelete, "/api/workflows/wf1/", true, "删除工作流"},
		{http.MethodPut, "/api/workflows/wf1", false, ""}, // 改图可逆，不弹
		{http.MethodPost, "/api/workflows", false, ""},    // 新建不弹
		{http.MethodDelete, "/api/workflows-extra/1", false, ""},
		{http.MethodGet, "/api/tasks/12", false, ""}, // 只看不弹
		{http.MethodDelete, "/api/agents", true, "删除专家"},
		{http.MethodPatch, "/api/agents/foo", true, "修改专家配置"},
		{http.MethodPatch, "/api/agents", true, "修改专家配置"},
		{http.MethodPost, "/api/agents", false, ""}, // 创建不弹
		{http.MethodPost, "/api/agents/foo/refresh-models", false, ""},
		{http.MethodPatch, "/api/config", true, "修改配置"},
		{http.MethodGet, "/api/config", false, ""},
		{http.MethodPut, "/api/mcp/tools", true, "修改内置工具开关"},
		{http.MethodPut, "/api/skills/project-dirs", true, "修改项目技能目录"},
		{http.MethodPut, "/api/skills/project-repos", true, "修改项目技能仓库"},
		{http.MethodPost, "/api/skills/write", true, "写入技能"},
		{http.MethodGet, "/api/skills", false, ""},
		{http.MethodPost, "/api/skills/refresh", false, ""},
		{http.MethodPost, "/api/self-improve/memory", true, "写入记忆"},
		{http.MethodDelete, "/api/self-improve/memory/mem-1", true, "删除记忆"},
		{http.MethodGet, "/api/self-improve/memory", false, ""},
		{http.MethodPost, "/api/mail/send", true, "发送邮件"},
		{http.MethodPost, "/api/mail/drafts", false, ""},
		{http.MethodPost, "/api/file/delete", true, "删除文件"},
		{http.MethodDelete, "/api/file/delete", false, ""}, // 实际接口是 POST，DELETE 不算
		// 知识库：写接口弹窗，检索与读不弹。
		{http.MethodPost, "/api/kb/collections", true, "新建知识库"},
		{http.MethodPatch, "/api/kb/collections", true, "修改知识库"},
		{http.MethodDelete, "/api/kb/collections", true, "删除知识库"},
		{http.MethodPost, "/api/kb/documents", true, "往知识库添加文件"},
		{http.MethodDelete, "/api/kb/documents", true, "删除知识库文件"},
		{http.MethodPost, "/api/kb/documents/move", true, "移动知识库文件"},
		{http.MethodPost, "/api/kb/reindex", true, "重建知识库索引"},
		{http.MethodGet, "/api/kb/collections", false, ""},
		{http.MethodGet, "/api/kb/documents", false, ""},
		{http.MethodPost, "/api/kb/search", false, ""}, // 只读检索，不弹
		{http.MethodGet, "/api/kb/status", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rule, ok := Match(tc.method, tc.path)
			require.Equal(t, tc.want, ok)
			if tc.want {
				require.Equal(t, tc.title, rule.Title)
			}
		})
	}
}

func TestHumanizeCron(t *testing.T) {
	require.Equal(t, "每天 18:00", HumanizeCron("0 18 * * *"))
	require.Equal(t, "每周一 09:30", HumanizeCron("30 9 * * 1"))
	require.Equal(t, "每月 1 日 03:00", HumanizeCron("0 3 1 * *"))
	// 认不出就返回空串，由调用方原样展示 cron，绝不猜错。
	require.Equal(t, "", HumanizeCron("*/5 * * * *"))
	require.Equal(t, "", HumanizeCron("0 */2 * * *"))
	require.Equal(t, "", HumanizeCron("not a cron"))
	require.Equal(t, "", HumanizeCron("0 0 * * MON"))
}

func TestRulesHaveTitle(t *testing.T) {
	for _, r := range Rules() {
		require.NotEmpty(t, r.Title, "每条规则都要有中文标题")
		require.NotEmpty(t, r.Path)
		if r.Method != "*" {
			require.Contains(t, []string{http.MethodDelete, http.MethodPatch, http.MethodPost, http.MethodPut}, r.Method)
		}
	}
}

// 启动会话与运行工作流都要确认；工作流的运行只按 /run 结尾精确拦，
// 同一前缀下的改名、自动排版、生成名字不弹。
func TestMatchStartSessionAndWorkflowRun(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
		title        string
	}{
		{http.MethodPost, "/api/ai/sessions", true, "启动单聊会话"},
		{http.MethodGet, "/api/ai/sessions", false, ""},
		{http.MethodPost, "/api/workflows/wf1/run", true, "运行工作流"},
		{http.MethodPost, "/api/workflows/wf1/run/", true, "运行工作流"},
		{http.MethodPost, "/api/workflows/wf1/generate-name", false, ""},
		{http.MethodPost, "/api/workflows/wf1/layout", false, ""},
		{http.MethodPost, "/api/workflows", false, ""},
		{http.MethodGet, "/api/workflows/wf1/run", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rule, ok := Match(tc.method, tc.path)
			require.Equal(t, tc.want, ok)
			if tc.want {
				require.Equal(t, tc.title, rule.Title)
			}
		})
	}
}
