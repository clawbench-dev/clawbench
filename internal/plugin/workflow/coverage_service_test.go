package workflow

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// coverage_service_test.go 补齐 service / hooks / 状态机路径的覆盖率：
// 用内存/临时文件 SQLite + 假 AI 后端（fakeai_test.go）跑通整条运行链路，不依赖真实 CLI。

const chatSessionsSchema = `
CREATE TABLE IF NOT EXISTS chat_sessions (
	id TEXT PRIMARY KEY,
	project_id INTEGER NOT NULL DEFAULT 0,
	backend TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	agent_id TEXT NOT NULL DEFAULT '',
	agent_source TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	session_type TEXT NOT NULL DEFAULT 'chat',
	archived INTEGER NOT NULL DEFAULT 0,
	title_source TEXT NOT NULL DEFAULT '',
	external_session_id TEXT NOT NULL DEFAULT '',
	auto_approve INTEGER NOT NULL DEFAULT 0,
	agent_name TEXT NOT NULL DEFAULT '',
	context_state TEXT NOT NULL DEFAULT '',
	source_session_id TEXT NOT NULL DEFAULT '',
	fork_context TEXT NOT NULL DEFAULT '',
	seen_cursor INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);`

const chatHistorySchema = `
CREATE TABLE IF NOT EXISTS chat_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL DEFAULT 1,
	role TEXT NOT NULL,
	content TEXT NOT NULL DEFAULT '',
	preview TEXT NOT NULL DEFAULT '',
	files TEXT,
	session_id TEXT,
	backend TEXT NOT NULL DEFAULT '',
	agent_id TEXT DEFAULT '',
	injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	streaming INTEGER NOT NULL DEFAULT 0,
	indexed INTEGER NOT NULL DEFAULT 0,
	external_message_id TEXT DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	completed_at DATETIME
);`

// useWorkflowRunDB 准备真实 store 连接（含 chat_sessions / chat_history）。
func useWorkflowRunDB(t *testing.T) {
	t.Helper()
	useRouteFixtureDB(t)
	for _, ddl := range []string{chatSessionsSchema, chatHistorySchema} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
}

// quietStreamsAll 把运行会话的写入（含 nodeUser / card）全换成空实现。
func quietStreamsAll(t *testing.T) {
	t.Helper()
	old := streamHooks
	streamHooks.system = func(_, _, _ string) {}
	streamHooks.user = func(_, _, _ string) {}
	streamHooks.nodeUser = func(_, _, _, _ string) int64 { return 0 }
	streamHooks.nodeUserFiles = func(_, _, _, _ string, _ []model.FileEntry) int64 { return 0 }
	streamHooks.nodePrompt = func(_, _, _, _ string) int64 { return 0 }
	streamHooks.done = func(string) {}
	streamHooks.finup = func(string, int64) {}
	t.Cleanup(func() { streamHooks = old })
}

// withTestAgents 临时替换内存专家集合（清理时恢复为空）。
func withTestAgents(t *testing.T, agents ...*model.Agent) {
	t.Helper()
	m := make(map[string]*model.Agent, len(agents))
	list := make([]*model.Agent, 0, len(agents))
	for _, a := range agents {
		m[a.ID] = a
		list = append(list, a)
	}
	model.ReplaceAgents(m, list)
	t.Cleanup(func() { model.ReplaceAgents(nil, nil) })
}

// agentGraph 全专家节点直线图（跑假 AI 后端，不碰真实 CLI）。
func agentGraph(ids ...string) Graph {
	g := Graph{Version: 1}
	for _, id := range ids {
		g.Nodes = append(g.Nodes, node(id))
	}
	for i := 0; i+1 < len(ids); i++ {
		g.Edges = append(g.Edges, edge("e"+ids[i], ids[i], ids[i+1]))
	}
	return g.normalized()
}

// waitRunSettled 等运行的调度协程结束且状态落到终态 / 等待态 / 暂停态。
func waitRunSettled(t *testing.T, runID string) *Run {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		engineRegistry.Lock()
		_, running := engineRegistry.runs[runID]
		engineRegistry.Unlock()
		run, err := getRun(runID)
		require.NoError(t, err)
		if !running && run != nil && (run.Status.IsTerminal() || run.Status.IsPaused() || run.Status.IsClosed()) {
			return run
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("run %s did not settle", runID)
	return nil
}

func TestService_CreateRunAndExecuteAgentWorkflow(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_flow", ProjectID: projectID, Name: "专家流", Graph: withHandoffConfirm(agentGraph("a", "b"), "a"),
	}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_flow", Input: "跑一下"})
	require.NoError(t, err)
	require.Equal(t, TriggerManual, run.Trigger)
	require.Equal(t, RunPending, run.Status)
	require.NotEmpty(t, run.SessionID)
	require.Equal(t, 2, run.TotalNodes)
	require.Equal(t, "专家流", titleForSession(t, run.SessionID))

	StartRun(run)
	// 手动运行默认交互式：开着「交接前问我」的节点 a 交出交接卡后停在这里。
	got := waitRunSettled(t, run.ID)
	require.Equal(t, RunPaused, got.Status, "error=%s", got.Error)
	require.Equal(t, WaitReasonNode, got.WaitReason)
	require.Equal(t, "a", got.CurrentNode)

	// 同一流程改成无人值守再跑一次：不确认，一路跑完两个节点。
	un, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_flow", Input: "无人值守"})
	require.NoError(t, err)
	require.NoError(t, SetRunUnattended(un.ID, true))
	un, err = getRun(un.ID)
	require.NoError(t, err)
	require.True(t, un.Unattended)
	StartRun(un)
	done := waitRunSettled(t, un.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, 2, done.DoneNodes)

	nodes, err := listRunNodes(un.ID)
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	for _, n := range nodes {
		require.Equal(t, NodeSucceeded, n.Status)
	}

	// 标题就是流程名；同项目里重名时才加序号（取已占用最大序号 + 1）——
	// 上面已经建了三条同名运行会话，下一条是「专家流 3」。
	run2, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_flow"})
	require.NoError(t, err)
	require.Equal(t, "专家流 3", titleForSession(t, run2.SessionID))
}

func titleForSession(t *testing.T, sessionID string) string {
	t.Helper()
	var title string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT title FROM chat_sessions WHERE id = ?`, sessionID).Scan(&title))
	return title
}

func TestService_CreateRun_Errors(t *testing.T) {
	useRouteFixtureDB(t)
	dirA, dirB := newProjectDir(t), newProjectDir(t)
	idA, err := store.ProjectIDForPath(dirA)
	require.NoError(t, err)

	_, err = CreateRun(StartParams{ProjectPath: dirA, WorkflowID: "missing"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "workflow not found")

	// 配置缺失（空提示词）被运行前校验拦下。
	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_bad", ProjectID: idA, Name: "坏",
		Graph: Graph{Version: 1, Nodes: []Node{{ID: "a", Type: NodeTypeAgent, Name: "a", AgentID: "claude"}}}.normalized(),
	}))
	_, err = CreateRun(StartParams{ProjectPath: dirA, WorkflowID: "wf_bad"})
	require.Error(t, err)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusBadRequest, ge.Status)

	// 别的项目的流程不能跑。
	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_a", ProjectID: idA, Name: "A", Graph: agentGraph("a"),
	}))
	_, err = CreateRun(StartParams{ProjectPath: dirB, WorkflowID: "wf_a"})
	require.Error(t, err)
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusForbidden, ge.Status)

	// 建运行会话失败（这里没有 chat_sessions 表）要报错而不是静默成功。
	_, err = CreateRun(StartParams{ProjectPath: dirA, WorkflowID: "wf_a"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "create run session")
}

func TestService_StartRun_Guards(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_g", ProjectID: projectID, Name: "守卫", Graph: agentGraph("a")}))

	StartRun(nil)
	StartRun(&Run{})

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_g"})
	require.NoError(t, err)
	// 已在调度表里的运行重复启动是空操作。
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: make(chan struct{})}
	engineRegistry.Unlock()
	StartRun(run)
	engineRegistry.Lock()
	delete(engineRegistry.runs, run.ID)
	engineRegistry.Unlock()
	still, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPending, still.Status)

	// 空输入：写一条「运行开始」。
	var mu sync.Mutex
	var systems []string
	streamHooks.system = func(_, _, text string) {
		mu.Lock()
		systems = append(systems, text)
		mu.Unlock()
	}
	StartRun(run)
	got := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, got.Status)
	mu.Lock()
	require.Contains(t, systems, "运行开始")
	mu.Unlock()

	// 有输入：写「运行开始 · 输入「…」」并广播用户消息；InputEmitted 已写过的
	// 运行重新调度时不再重复写这两条。
	run2, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_g", Input: "跑起来"})
	require.NoError(t, err)
	StartRun(run2)
	got = waitRunSettled(t, run2.ID)
	require.Equal(t, RunSucceeded, got.Status)
	mu.Lock()
	found := false
	for _, s := range systems {
		if strings.Contains(s, "运行开始 · 输入「跑起来」") {
			found = true
		}
	}
	require.True(t, found)
	mu.Unlock()

	// InputEmitted 已写过的运行：StartRun 不再写输入/开始消息。
	mu.Lock()
	startsBefore := 0
	for _, s := range systems {
		if strings.HasPrefix(s, "运行开始") {
			startsBefore++
		}
	}
	mu.Unlock()
	StartRun(run2)
	got = waitRunSettled(t, run2.ID)
	require.Equal(t, RunSucceeded, got.Status)
	mu.Lock()
	startsAfter := 0
	for _, s := range systems {
		if strings.HasPrefix(s, "运行开始") {
			startsAfter++
		}
	}
	require.Equal(t, startsBefore, startsAfter)
	mu.Unlock()
}

// StartRun 起协程前要先抢状态：从「决定启动」到「协程真的起来」之间，用户
// 可能已经点了取消 / 暂停（那时 registry 里还没有句柄，CancelRun 会走「没有
// 调度协程」那条分支把状态落成 cancelled）。抢不到状态就不能再起调度，否则
// 一条已取消的运行又会被跑一遍。
func TestService_StartRun_DoesNotStartARunThatWasCancelledMeanwhile(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_cc", ProjectID: projectID, Name: "取消", Graph: agentGraph("a")}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_cc"})
	require.NoError(t, err)
	// 先模拟「用户在启动前点了取消」：状态已落 cancelled，没有调度协程。
	require.NoError(t, updateRun(run.ID, runUpdate{Status: statusPtr(RunCancelled)}))

	StartRun(run)
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunCancelled, got.Status, "已取消的运行不能被 StartRun 拉回 running")
	require.False(t, engineRegistryHas(run.ID), "不该留下调度协程")
	require.Empty(t, got.State.NodeStatuses["a"], "不该有节点被跑过")
}

func TestService_CancelRun_Paths(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	require.ErrorIs(t, CancelRun("missing"), errNotFound)

	terminal := &Run{ID: "r_term", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded, ProjectID: projectID}
	require.NoError(t, insertRun(terminal))
	err = CancelRun("r_term")
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusConflict, ge.Status)

	// 暂停态直接落 cancelled（含节点会话取消）。
	for i, st := range []RunStatus{RunPaused} {
		id := "r_wait_" + string(st)
		run := &Run{
			ID: id, WorkflowID: "wf", Snapshot: agentGraph("a"), Status: st,
			ProjectID: projectID, SessionID: "sess_" + id,
		}
		require.NoError(t, insertRun(run))
		require.NoError(t, insertRunNode(&RunNode{
			RunID: id, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "node_" + id,
		}))
		require.NoError(t, CancelRun(id), "case %d", i)
		got, err := getRun(id)
		require.NoError(t, err)
		require.Equal(t, RunCancelled, got.Status)
		require.NotEmpty(t, got.FinishedAt, "取消是已收尾的停着态，要写 finished_at")
	}

	// 有调度句柄：先 cancel 再等 done。
	withHandle := &Run{ID: "r_handle", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID}
	require.NoError(t, insertRun(withHandle))
	cancelled := false
	done := make(chan struct{})
	close(done)
	engineRegistry.Lock()
	engineRegistry.runs[withHandle.ID] = &runHandle{cancel: func() { cancelled = true }, done: done}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, withHandle.ID)
		engineRegistry.Unlock()
	})
	require.NoError(t, CancelRun(withHandle.ID))
	require.True(t, cancelled)

	// 重启后没有调度句柄：直接落 cancelled，并取消未结束节点会话。
	noHandle := &Run{ID: "r_nohandle", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID, SessionID: "sess_nh"}
	require.NoError(t, insertRun(noHandle))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: noHandle.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "node_nh",
	}))
	require.NoError(t, CancelRun(noHandle.ID))
	got, err := getRun(noHandle.ID)
	require.NoError(t, err)
	require.Equal(t, RunCancelled, got.Status)
}

func TestService_PauseRun_Paths(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	require.ErrorIs(t, PauseRun("missing"), errNotFound)

	term := &Run{ID: "r_term", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded, ProjectID: projectID}
	require.NoError(t, insertRun(term))
	err = PauseRun(term.ID)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusConflict, ge.Status)

	// 已取消：停着，再点暂停是空操作（状态不变）。
	cancelledRun := &Run{ID: "r_cancelled", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunCancelled, ProjectID: projectID}
	require.NoError(t, insertRun(cancelledRun))
	require.NoError(t, PauseRun(cancelledRun.ID))
	cancelledGot, _ := getRun(cancelledRun.ID)
	require.Equal(t, RunCancelled, cancelledGot.Status, "已取消的运行再点暂停不改状态")

	// 已暂停：只尝试打断节点会话，状态不变。
	paused := &Run{ID: "r_paused", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, ProjectID: projectID}
	require.NoError(t, insertRun(paused))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: paused.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "node_paused",
	}))
	require.NoError(t, PauseRun(paused.ID))
	got, _ := getRun(paused.ID)
	require.Equal(t, RunPaused, got.Status)

	// 等待态 → 暂停。
	waiting := &Run{ID: "r_waiting", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, ProjectID: projectID, SessionID: "sess_w"}
	require.NoError(t, insertRun(waiting))
	require.NoError(t, PauseRun(waiting.ID))
	got, _ = getRun(waiting.ID)
	require.Equal(t, RunPaused, got.Status)

	// running 且有句柄：先落 paused 再取消。
	withHandle := &Run{ID: "r_handle", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID}
	require.NoError(t, insertRun(withHandle))
	cancelled := false
	done := make(chan struct{})
	close(done)
	engineRegistry.Lock()
	engineRegistry.runs[withHandle.ID] = &runHandle{cancel: func() { cancelled = true }, done: done}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, withHandle.ID)
		engineRegistry.Unlock()
	})
	require.NoError(t, PauseRun(withHandle.ID))
	require.True(t, cancelled)
	got, _ = getRun(withHandle.ID)
	require.Equal(t, RunPaused, got.Status)

	// running 但没有句柄（刚重启）：复位在跑节点。
	noHandle := &Run{ID: "r_nh", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID, SessionID: "sess_nh"}
	require.NoError(t, insertRun(noHandle))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: noHandle.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning,
	}))
	require.NoError(t, PauseRun(noHandle.ID))
	got, _ = getRun(noHandle.ID)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonManual, got.WaitReason)
	row, err := latestRunNode(noHandle.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status, "暂停把 running 节点落 paused，不回 pending")
	require.Equal(t, reasonStoppedByUser, row.Error)
}

func TestService_ChatWithNode_Errors(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	err = ChatWithNode("r", "a", "   ", nil, "")
	require.Error(t, err)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusBadRequest, ge.Status)

	require.ErrorIs(t, ChatWithNode("missing", "a", "hi", nil, ""), errNotFound)

	run := &Run{
		ID: "r_chat", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded,
		ProjectID: projectID, SessionID: "sess_chat",
	}
	require.NoError(t, insertRun(run))
	err = ChatWithNode(run.ID, "a", "hi", nil, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "还没有可对话的会话")

	// 节点有会话但专家不存在。
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_sess", AgentID: "ghost-agent",
	}))
	err = ChatWithNode(run.ID, "a", "hi", nil, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "专家不存在")

	// 正在跑的运行里追问不存在的节点：只报节点没有会话，**不动整条运行**
	// （追问只进它自己那条节点会话，不暂停整条运行）。
	running := &Run{
		ID: "r_running", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_running",
	}
	require.NoError(t, insertRun(running))
	err = ChatWithNode(running.ID, "ghost", "hi", nil, "")
	require.Error(t, err)
	got, _ := getRun(running.ID)
	require.Equal(t, RunRunning, got.Status, "追问不该暂停整条运行")
}

func TestService_ResumeRun_Paths(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	_, err = ResumeRun("missing")
	require.ErrorIs(t, err, errNotFound)

	term := &Run{ID: "r_term", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded, ProjectID: projectID}
	require.NoError(t, insertRun(term))
	_, err = ResumeRun(term.ID)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusConflict, ge.Status)

	// 已取消也能继续（取消只是不显示等待样式的停着态）。
	cancelledRun := &Run{
		ID: "r_cancelled", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunCancelled,
		ProjectID: projectID, SessionID: "sess_cancelled", TotalNodes: 2, Unattended: true,
	}
	cancelledRun.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(cancelledRun))
	_, err = ResumeRun(cancelledRun.ID)
	require.NoError(t, err)
	resumedDone := waitRunSettled(t, cancelledRun.ID)
	require.Equal(t, RunSucceeded, resumedDone.Status, "error=%s", resumedDone.Error)

	// 暂停的节点（a 已暂停）→ 继续后按暂停原因选提示词、重新调度、跑完。
	waiting := &Run{
		ID: "r_wait", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_wait", TotalNodes: 2, Unattended: true,
	}
	waiting.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(waiting))
	got, err := ResumeRun(waiting.ID)
	require.NoError(t, err)
	require.Equal(t, RunRunning, got.Status)

	// 普通暂停：未完成节点回 pending 后重新调度，节点跑完。
	normal := &Run{
		ID: "r_resume", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_resume", TotalNodes: 2, Unattended: true,
	}
	normal.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodeRunning}
	normal.State.Rounds = map[string]int{"a": 1}
	require.NoError(t, insertRun(normal))
	_, err = ResumeRun(normal.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, normal.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)

	// 状态为空串的节点也会被重置（并触发 maxIteration 有轮次的路径）。
	empty := &Run{
		ID: "r_empty", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_empty", TotalNodes: 1, Unattended: true,
	}
	empty.State.NodeStatuses = map[string]NodeStatus{"a": ""}
	empty.State.Rounds = map[string]int{"a": 2}
	require.NoError(t, insertRun(empty))
	_, err = ResumeRun(empty.ID)
	require.NoError(t, err)
	done = waitRunSettled(t, empty.ID)
	require.Equal(t, RunSucceeded, done.Status)
}

func TestService_AnswerQuestion_Paths(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	_, err = AnswerQuestion("missing", "a", "x")
	require.ErrorIs(t, err, errNotFound)

	notWaiting := &Run{ID: "r_nw", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID}
	require.NoError(t, insertRun(notWaiting))
	_, err = AnswerQuestion(notWaiting.ID, "a", "x")
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusConflict, ge.Status)

	run := &Run{
		ID: "r_ans", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_ans", TotalNodes: 1,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(run))

	_, err = AnswerQuestion(run.ID, "b", "x")
	require.Error(t, err)
	require.Contains(t, err.Error(), "node is not waiting for an answer")

	_, err = AnswerQuestion(run.ID, "a", "  ")
	require.Error(t, err)
	require.Contains(t, err.Error(), "answer is empty")

	// 节点有会话行：回答走 emitNodeUser；然后继续调度跑完。
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_a",
	}))
	got, err := AnswerQuestion(run.ID, "a", "按方案一")
	require.NoError(t, err)
	require.Equal(t, "按方案一", got.State.Manual["a"])
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)

	// 没有节点会话行：回答走 emitUser。
	run2 := &Run{
		ID: "r_ans2", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_ans2", TotalNodes: 1,
	}
	run2.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(run2))
	_, err = AnswerQuestion(run2.ID, "a", "继续")
	require.NoError(t, err)
	done = waitRunSettled(t, run2.ID)
	require.Equal(t, RunSucceeded, done.Status)

	// appendManual 累加。
	m := &Run{}
	appendManual(m, "a", "继续")
	appendManual(m, "a", "第二条")
	require.Equal(t, "继续\n\n第二条", m.State.Manual["a"])
}

// 用户对交接内容接着聊（不点交接卡）：节点这一轮的最后一条消息带着交接卡，
// 所以续跑原因记成 "chat"（短提示词开头不同）；只是回答提问则记 "answer"。
func TestService_AnswerQuestion_ReasonFollowsHandoff(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// 带着交接卡的那条助手消息。
	insertNodeMessage(t, "node_chat", handoffBlock("card-c1", "交接内容"))
	var handoffMsgID int64
	require.NoError(t, readDB().QueryRow(
		`SELECT MAX(id) FROM chat_history WHERE session_id = 'node_chat' AND role = 'assistant'`,
	).Scan(&handoffMsgID))

	withCard := &Run{
		ID: "r_chat", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_chat", TotalNodes: 1,
	}
	withCard.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(withCard))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: withCard.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_chat", MessageID: handoffMsgID,
	}))
	got, err := AnswerQuestion(withCard.ID, "a", "再补一段")
	require.NoError(t, err)
	require.Equal(t, "chat", got.State.Resume["a"], "对交接内容接着聊 → chat")
	waitRunSettled(t, withCard.ID)

	// 没有交接卡（只是回答提问）：reason = answer。
	plain := &Run{
		ID: "r_plain", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_plain", TotalNodes: 1,
	}
	plain.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(plain))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: plain.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_plain",
	}))
	got, err = AnswerQuestion(plain.ID, "a", "选 A")
	require.NoError(t, err)
	require.Equal(t, "answer", got.State.Resume["a"])
	waitRunSettled(t, plain.ID)
}

func TestService_SubmitHandoff_Paths(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// SubmitHandoff：没有对应的等待执行 → 拒绝。
	require.NotEmpty(t, SubmitHandoff("ghost_session", "card-x"))
	require.NotEmpty(t, SubmitHandoff("", ""))

	// 等待态下提交一张不是交接卡的卡 → 拒绝。
	run := &Run{
		ID: "r_conf", WorkflowID: "wf", Snapshot: handoffGraph(), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_conf", TotalNodes: 3,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	run.State.Verdicts = map[string]bool{"es": true}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_a",
	}))
	require.NotEmpty(t, SubmitHandoff("node_a", "no-such-card"))

	// 正常提交：节点成功、出边走通、下游跑完。
	insertNodeMessage(t, "node_a", handoffBlock("card-a", "a 的交接", "ea"))
	require.Empty(t, SubmitHandoff("node_a", "card-a"))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["a"])
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)

	// 同一张卡再提交一次：节点已不在等待态 → 拒绝。
	require.NotEmpty(t, SubmitHandoff("node_a", "card-a"))
}

func TestService_HelperFunctions(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)

	g := handoffGraph()
	require.Equal(t, "a", nodeByName(g, "a"))
	// 没名字的节点回退到 id。
	noName := Graph{Version: 1, Nodes: []Node{{ID: "x", Type: NodeTypeAgent}}}
	require.Equal(t, "x", nodeByName(noName, "x"))
	require.Nil(t, nodeByID(noName, "missing"))

	// appendManual / markResume 只动账本（不 panic）。
	badRun := &Run{Snapshot: noName, SessionID: "s"}
	appendManual(badRun, "x", "理由")
	markResume(badRun, "x", "chat")
	require.Equal(t, "理由", badRun.State.Manual["x"])
	require.Equal(t, "chat", badRun.State.Resume["x"])

	// modelAvailableForAgent：模型列表命中 / 未命中。
	agent := &model.Agent{ID: "ag", Backend: "claude", Models: []model.AgentModel{{ID: "m1"}}}
	require.True(t, modelAvailableForAgent("ag", agent, "m1"))
	require.False(t, modelAvailableForAgent("ag", agent, "m2"))

	// checkGraphConfig：缺专家 / 空提示词 / 专家不存在 / 模型不在列表。
	withTestAgents(t, agent)
	bad := Graph{Version: 1, Nodes: []Node{
		{ID: "n1", Type: NodeTypeAgent, Name: "缺专家", Prompt: "p"},
		{ID: "n2", Type: NodeTypeAgent, Name: "空提示", AgentID: "ag"},
		{ID: "n3", Type: NodeTypeAgent, Name: "不存在", AgentID: "ghost", Prompt: "p"},
		{ID: "n4", Type: NodeTypeAgent, Name: "坏模型", AgentID: "ag", Prompt: "p", Model: "m2"},
		{ID: "n5", Type: NodeTypeAgent, Name: "好模型", AgentID: "ag", Prompt: "p", Model: "m1"},
	}}
	issues := checkGraphConfig(bad)
	messages := make([]string, 0, len(issues))
	for _, is := range issues {
		messages = append(messages, is.Message)
	}
	joined := strings.Join(messages, "|")
	require.Contains(t, joined, "还没有选择专家")
	require.Contains(t, joined, "提示词是空的")
	require.Contains(t, joined, "专家不存在：ghost")
	require.Contains(t, joined, "模型不在该专家的可用列表里：m2")
	require.NotContains(t, joined, "好模型")

	// finishPausedRun 落暂停态（带 wait_reason）。
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	run := &Run{ID: "r_finish", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID, SessionID: "sess_fin"}
	require.NoError(t, insertRun(run))
	finishPausedRun(run, WaitReasonNode, reasonNoHandoff)
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonNode, got.WaitReason)
	require.Equal(t, reasonNoHandoff, got.Error, "暂停原因写进 error 列（界面横幅就显示当前原因）")

	// 再停一次、这次没原因：error 列要清掉，不能留着上一次那句。
	finishPausedRun(run, WaitReasonManual, "")
	got, err = getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, "", got.Error, "每次落暂停按这次的原因重写，空就清掉")

	// runProjectPath：有路径用路径，空路径按 project_id 反查。
	require.Equal(t, "/x", runProjectPath(&Run{ProjectPath: "/x"}))
	require.Equal(t, "", runProjectPath(&Run{ProjectID: 99999}))
	require.Equal(t, project, runProjectPath(&Run{ProjectID: projectID}))

	// notifyTaskSettled：人工运行直接返回；定时运行走回写钩子（表不存在时只告警）。
	notifyTaskSettled(&Run{ID: "x", Trigger: TriggerManual}, runResult{status: RunSucceeded})
	notifyTaskSettled(&Run{ID: "x", Trigger: TriggerCron}, runResult{status: RunPaused, errMsg: "boom"})
	notifyTaskSettled(&Run{ID: "x", Trigger: TriggerCron}, runResult{status: RunSucceeded})

	// cancelRunsForWorkflow 取消该流程未结束的运行。
	active := &Run{ID: "r_active", WorkflowID: "wf_del", Snapshot: agentGraph("a"), Status: RunPending, ProjectID: projectID}
	require.NoError(t, insertRun(active))
	cancelRunsForWorkflow("wf_del")
	got, _ = getRun(active.ID)
	require.Equal(t, RunCancelled, got.Status)

	// 启动恢复：running 运行与节点记录标 interrupted。
	interrupted := &Run{ID: "r_int", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, ProjectID: projectID}
	require.NoError(t, insertRun(interrupted))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: interrupted.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning,
	}))
	n, err := markRunningRunsPaused()
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, int64(1))
	got, _ = getRun(interrupted.ID)
	require.Equal(t, RunPaused, got.Status)
	row, err := latestRunNode(interrupted.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	PrepareStartup()
}

func TestService_StartTaskRun(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_cron", ProjectID: projectID, Name: "定时", Graph: agentGraph("a")}))
	other := newProjectDir(t)

	_, err = startTaskRun(service.WorkflowTaskRequest{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "no workflow bound")

	_, err = startTaskRun(service.WorkflowTaskRequest{WorkflowID: "missing", ProjectPath: project})
	require.Error(t, err)
	require.Contains(t, err.Error(), "workflow deleted")

	_, err = startTaskRun(service.WorkflowTaskRequest{WorkflowID: "wf_cron", ProjectPath: other})
	require.Error(t, err)
	require.Contains(t, err.Error(), "belongs to another project")

	start, err := startTaskRun(service.WorkflowTaskRequest{
		WorkflowID: "wf_cron", ProjectPath: project, TaskID: 77, Input: "定时输入",
	})
	require.NoError(t, err)
	require.NotEmpty(t, start.RunID)
	require.NotEmpty(t, start.SessionID)
	require.NotNil(t, start.Cancel)
	done := waitRunSettled(t, start.RunID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, TriggerCron, done.Trigger)
	require.Equal(t, "77", done.TriggerRef)
	start.Cancel()
}

func TestService_ExecuteRun_PauseCancelAndWaiting(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// 暂停：DB 状态已是 paused，取消上下文后 executeRun 把在跑节点落 paused 并写「运行已暂停」。
	paused := &Run{
		ID: "r_exec_pause", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_pause", TotalNodes: 1,
	}
	paused.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(paused))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: paused.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning,
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executeRun(ctx, paused, nil)
	got, _ := getRun(paused.ID)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, NodePaused, got.State.NodeStatuses["a"])
	row, err := latestRunNode(paused.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonStoppedByUser, row.Error)

	// 取消：DB 状态仍是 running，取消后落 cancelled 并标失败节点。
	cancelledRun := &Run{
		ID: "r_exec_cancel", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_cancel", TotalNodes: 1,
	}
	cancelledRun.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(cancelledRun))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: cancelledRun.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning,
	}))
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	executeRun(ctx2, cancelledRun, nil)
	got, _ = getRun(cancelledRun.ID)
	require.Equal(t, RunCancelled, got.Status)
	row, err = latestRunNode(cancelledRun.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)

	// 等待态：交互模式下开着「交接前问我」的节点（a）交出交接卡后停在等待态 → paused。
	wf := &Workflow{ID: "wf_confirm", ProjectID: projectID, Name: "交接流", Graph: handoffGraph()}
	require.NoError(t, insertWorkflow(wf))
	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: wf.ID})
	require.NoError(t, err)
	require.False(t, run.Unattended, "手动运行默认交互式")
	StartRun(run)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunPaused, done.Status, "error=%s", done.Error)
	require.Equal(t, WaitReasonNode, done.WaitReason)
	require.Equal(t, "a", done.CurrentNode)
}

// 定时触发（trigger=cron）的运行会话是隐藏的 workflow_cron 类型（不在会话
// 列表白名单里）；手动运行仍是可见的 workflow。两者的「是不是工作流运行会话」
// 判定都要认（service.IsWorkflowRunSession）。
func TestCreateRun_CronSessionTypeIsHidden(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_st", ProjectID: projectID, Name: "定时流", Graph: agentGraph("a")}))

	manual, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_st"})
	require.NoError(t, err)
	cron, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_st", Trigger: TriggerCron})
	require.NoError(t, err)

	require.Equal(t, store.SessionTypeWorkflow, sessionTypeOf(t, manual.SessionID))
	require.Equal(t, store.SessionTypeWorkflowCron, sessionTypeOf(t, cron.SessionID))

	// 隐藏类型不在可见白名单里（会话列表/计数/检索都靠这个白名单）。
	require.NotContains(t, store.VisibleSessionTypeInClause, "'"+store.SessionTypeWorkflowCron+"'")
	require.NotContains(t, store.SessionTypeFilterTypes("all"), store.SessionTypeWorkflowCron)
}

// 标题去重（workflowSessionTitles）两种类型一起看：定时运行与手动运行同名时
// 仍要排「名字 2」，否则两条会话在列表/历史里重名。
func TestWorkflowSessionTitles_CoversCronSessions(t *testing.T) {
	useWorkflowRunDB(t)
	_, err := writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('s_wf', 1, 'workflow', '流程', 'workflow', 0)`)
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('s_cron', 1, 'workflow', '流程', 'workflow_cron', 0)`)
	require.NoError(t, err)

	taken := workflowSessionTitles(1, nil)
	require.True(t, taken["流程"], "cron 运行的会话标题也要参与判重")
}

func sessionTypeOf(t *testing.T, sessionID string) string {
	t.Helper()
	var st string
	require.NoError(t, readDB().QueryRow("SELECT session_type FROM chat_sessions WHERE id = ?", sessionID).Scan(&st))
	return st
}
