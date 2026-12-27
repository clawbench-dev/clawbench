package workflow

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

func noopResponseWriter() *httptest.ResponseRecorder { return httptest.NewRecorder() }

func noopRequest() *http.Request { return httptest.NewRequest(http.MethodPost, "/", http.NoBody) }

// 节点追问（ChatWithNode）与单聊一样收附件：文件路径要落在允许的根目录内
// 且存在，URL 只收 http(s)，引用原样透传。这里覆盖校验函数本身与路由层。
func TestValidateNodeChatFiles(t *testing.T) {
	project := newProjectDir(t)
	origRoots := model.RootPaths
	// 生产口径是「整个盘都允许」：Unix 是 "/"，Windows 是当前盘根（C:\）。
	// 直接写 "/" 在 Windows 上不是任何盘的根，绝对路径会被边界校验判成越界。
	model.RootPaths = []string{filepath.VolumeName(project) + string(filepath.Separator)}
	t.Cleanup(func() { model.RootPaths = origRoots })
	file := filepath.Join(project, "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("hi"), 0o644))

	// 相对路径按项目目录解析、存在即通过。
	got, ok := validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Path: "a.txt"},
	})
	require.True(t, ok)
	require.Len(t, got, 1)
	require.Equal(t, file, got[0].Path)
	require.False(t, got[0].IsDir)

	// 目录：IsDir 按实际 stat 判定。
	dir := filepath.Join(project, "sub")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	got, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{{Path: "sub"}})
	require.True(t, ok)
	require.True(t, got[0].IsDir)

	// 越界路径（../）被拒——且原因必须是「越界」（403），不是「不存在」（404）。
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("x"), 0o644))
	rel, err := filepath.Rel(project, outsideFile)
	require.NoError(t, err)
	rec := noopResponseWriter()
	_, ok = validateNodeChatFiles(rec, noopRequest(), project, []model.FileEntry{{Path: rel}})
	require.False(t, ok)
	require.Equal(t, http.StatusForbidden, rec.Code, "相对路径逃出项目必须被边界校验拦住")

	// 项目内相对路径成功（上面的 a.txt 已覆盖），再验一条项目内绝对路径。
	got, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{{Path: file}})
	require.True(t, ok)
	require.Equal(t, file, got[0].Path)

	// 不存在的文件被拒（404）。
	rec = noopResponseWriter()
	_, ok = validateNodeChatFiles(rec, noopRequest(), project, []model.FileEntry{{Path: "missing.txt"}})
	require.False(t, ok)
	require.Equal(t, http.StatusNotFound, rec.Code)

	// URL：只收 http(s)。
	got, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Kind: "url", Path: "example", URL: "https://example.com/a"},
	})
	require.True(t, ok)
	require.Equal(t, "https://example.com/a", got[0].URL)
	_, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Kind: "url", Path: "bad", URL: "javascript:alert(1)"},
	})
	require.False(t, ok)

	// 引用：原样透传，不做路径校验。
	quote := model.FileEntry{Kind: "quote", Path: "label", Text: "引用正文", ID: "q1"}
	got, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{quote})
	require.True(t, ok)
	require.Equal(t, quote, got[0])

	// 条目图片只收平台上传目录（.clawbench/uploads 下的哈希文件名）：
	// 任意绝对路径（/etc/passwd）或目录外路径一律拒绝。
	_, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Kind: "item", Title: "t", Images: []string{"/etc/passwd"}},
	})
	require.False(t, ok)
	_, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Kind: "item", Title: "t", Images: []string{"../etc/passwd"}},
	})
	require.False(t, ok)

	// 合法的平台上传图片被接受（写进 .clawbench/uploads 的哈希文件名）。
	uploads := filepath.Join(project, ".clawbench", "uploads")
	require.NoError(t, os.MkdirAll(uploads, 0o755))
	imgName := strings.Repeat("a", 64) + ".png"
	require.NoError(t, os.WriteFile(filepath.Join(uploads, imgName), []byte("png"), 0o644))
	got, ok = validateNodeChatFiles(noopResponseWriter(), noopRequest(), project, []model.FileEntry{
		{Kind: "item", Title: " 待办 ", Images: []string{".clawbench/uploads/" + imgName}},
	})
	require.True(t, ok)
	require.Equal(t, "待办", got[0].Title)
	require.Equal(t, filepath.Join(uploads, imgName), got[0].Images[0])
}

// 节点会话（隐藏行）的定时消息：到点那次执行已经结束就取消并写明原因；
// 还在等回答时把消息作为追问送进同一条节点会话。
func TestDeliverScheduledToNodeSession(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	run := &Run{
		ID: "r_sched_node", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded,
		ProjectID: projectID, SessionID: "s_sched_node",
	}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeSucceeded,
		SessionID: "node_sched", AgentID: "ghost-agent",
	}))

	// 执行已结束 → 返回取消原因，不复活它。
	require.Equal(t, service.ScheduledReasonNodeExecutionEnded,
		deliverScheduledToNodeSession("node_sched", "到点了", nil))

	// 未知会话 / 空内容。
	require.Equal(t, service.ScheduledReasonSessionMissing,
		deliverScheduledToNodeSession("missing", "hi", nil))
	require.Equal(t, service.ScheduledReasonSessionMissing,
		deliverScheduledToNodeSession("node_sched", "   ", nil))

	// 执行还在等回答：受理投递（返回空串 = 已交给投递，真正跑的那一轮是异步的）。
	// 运行终态时（节点行可能残留 running）同样不复活。
	running := &Run{
		ID: "r_sched_running", WorkflowID: "wf", Snapshot: agentGraph("b"), Status: RunRunning,
		ProjectID: projectID, SessionID: "s_sched_running",
	}
	require.NoError(t, insertRun(running))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: running.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodeWaitingInput,
		SessionID: "node_waiting", AgentID: "ghost-agent",
	}))
	require.Equal(t, "", deliverScheduledToNodeSession("node_waiting", "继续", nil))

	cancelled := &Run{
		ID: "r_sched_cancelled", WorkflowID: "wf", Snapshot: agentGraph("c"), Status: RunCancelled,
		ProjectID: projectID, SessionID: "s_sched_cancelled",
	}
	require.NoError(t, insertRun(cancelled))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: cancelled.ID, NodeID: "c", NodeName: "c", NodeType: "agent", Status: NodeRunning,
		SessionID: "node_stale_running", AgentID: "ghost-agent",
	}))
	require.Equal(t, service.ScheduledReasonNodeExecutionEnded,
		deliverScheduledToNodeSession("node_stale_running", "继续", nil))
}

func TestNodeUserPrompt_AppliesAttachments(t *testing.T) {
	project := newProjectDir(t)
	files := []model.FileEntry{{Path: "a.txt"}}
	got := nodeUserPrompt("看看这个", files, project, "s1")
	require.Contains(t, got, "看看这个")
	require.Contains(t, got, "a.txt", "附件路径要拼进提示词")
	require.NotEqual(t, "看看这个", got)
	// 无附件时原样返回。
	require.Equal(t, "看看这个", nodeUserPrompt("看看这个", nil, project, "s1"))
	// slash 命令不拼附件前缀（ACP 靠开头的 "/" 识别命令）。
	got = nodeUserPrompt("/compact", files, project, "s1")
	require.Equal(t, "/compact", got)
}

// 节点追问带附件：附件要落在节点会话的 user 行上（files 列），事件也带 files。
func TestDefaultNodeUserMessageWithFiles(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	files := []model.FileEntry{{Path: "a.txt"}}
	id := defaultNodeUserMessageWithFiles(project, "run-sess", "node-sess", "看看这个", files)
	require.Greater(t, id, int64(0))

	var filesJSON string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT files FROM chat_history WHERE id = ? AND session_id = ?`, id, "node-sess",
	).Scan(&filesJSON))
	require.Contains(t, filesJSON, "a.txt", "附件要写进节点会话的用户消息")
}

// 路由层：节点追问带附件时，附件经过校验后落库到节点会话的用户消息上。
func TestRoutes_NodeChatWithFiles(t *testing.T) {
	useWorkflowRunDB(t)
	useRouteFixtureDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	file := filepath.Join(project, "note.txt")
	require.NoError(t, os.WriteFile(file, []byte("hello"), 0o644))

	run := &Run{
		ID: "r_node_files", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded,
		ProjectID: projectID, SessionID: "s_node_files",
	}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeSucceeded,
		SessionID: "node_files", AgentID: "ghost-agent",
	}))

	// 越界附件被拒（403）——用一个真实存在于项目目录之外的文件，并显式把
	// RootPaths 设成生产值 ["/"]，否则测的只是「roots 为空」。
	origRoots := model.RootPaths
	model.RootPaths = []string{filepath.VolumeName(project) + string(filepath.Separator)}
	t.Cleanup(func() { model.RootPaths = origRoots })
	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))
	rel, err := filepath.Rel(project, outside)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+run.ID+"/nodes/a/chat", project,
		map[string]any{"message": "hi", "files": []map[string]any{{"path": rel}}}))
	require.Equal(t, http.StatusForbidden, w.Code)
}
