package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// 续跑短提示词（docs/plans/2026-12-24-workflow-resume-prompt-design.md），
// 按 docs/plans/2026-12-24-workflow-node-session-and-unattended-design.md 第 5
// 节收窄过：
//
//	只有「回答提问后续跑」与「服务重启后继续」这两种**同一次执行的延续**
//	才复用自己的节点会话、发短提示词（一句开头 + 人工补充 + 路由说明）。
//	其余（首次、循环回边、自动失败重试）都是全新的一次执行：
//	新开一条会话、重拼完整任务书。

// resumeFixture 造一个带节点会话与后端会话 id 的运行。
func resumeFixture(t *testing.T, nodeID string) (*Run, *engine) {
	t.Helper()
	useWorkflowRunDB(t)
	quietStreamsAll(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: nodeID, Type: NodeTypeAgent, Name: "执行", AgentID: "ag1", Prompt: "做一件事 {{input}}"},
	}}
	g = g.normalized()

	run := &Run{ID: "r_resume", WorkflowID: "wf", WorkflowName: "续跑", Snapshot: g, Status: RunRunning, TotalNodes: 1, ProjectPath: t.TempDir()}
	run.State.NodeStatuses = map[string]NodeStatus{nodeID: NodePending}
	require.NoError(t, insertRun(run))

	// 节点会话行 + 记录行（decideLaunch 读 workflow_run_nodes.session_id）。
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: nodeID, NodeName: "执行", NodeType: string(NodeTypeAgent),
		Status: NodeSucceeded, SessionID: "node_sess_1",
	}))
	_, err := writeExec(`INSERT INTO chat_sessions (id, session_type, external_session_id) VALUES (?, ?, ?)`,
		"node_sess_1", "workflow_node", "ext-abc")
	require.NoError(t, err)

	oldAlive := nodeSessionAlive
	nodeSessionAlive = func(sid string) bool { return sid == "node_sess_1" }
	t.Cleanup(func() { nodeSessionAlive = oldAlive })

	e := newEngine(run, run.ProjectPath, "sess_run")
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	return run, e
}

func TestResumePrompt_AnswerUsesShortPromptWithManual(t *testing.T) {
	run, e := resumeFixture(t, "a")
	markResume(run, "a", "answer")
	appendManual(run, "a", "用方案 A")

	d := e.decideLaunch(&run.State, "a")
	require.Equal(t, "node_sess_1", d.sessionID, "回答提问沿用同一次执行的会话")
	require.Equal(t, "answer", d.resumeReason)

	prompt, err := e.nodePromptFor(run, e.nodeByID["a"], &run.State, d)
	require.NoError(t, err)
	require.Contains(t, prompt, "继续这一步")
	require.Contains(t, prompt, "用方案 A")
	require.NotContains(t, prompt, "做一件事", "续跑不再重拼任务书正文")
	require.Equal(t, "", run.State.Resume["a"], "标记必须被消费掉")
}

func TestResumePrompt_RestartOpening(t *testing.T) {
	run, e := resumeFixture(t, "a")
	markResume(run, "a", "restart")

	d := e.decideLaunch(&run.State, "a")
	require.Equal(t, "node_sess_1", d.sessionID, "重启后继续沿用同一次执行的会话")
	prompt, err := e.nodePromptFor(run, e.nodeByID["a"], &run.State, d)
	require.NoError(t, err)
	require.Contains(t, prompt, "请从刚才中断的位置继续执行")
	require.NotContains(t, prompt, "人工补充：", "没有补充时不出现这一段")
}

// 没有续跑标记（首次执行、循环回边）→ 新会话 + 完整任务书。
func TestDecideLaunch_NoFlagStartsFresh(t *testing.T) {
	run, e := resumeFixture(t, "a")

	d := e.decideLaunch(&run.State, "a")
	require.Empty(t, d.sessionID)
	require.Empty(t, d.resumeReason)
	prompt, err := e.nodePromptFor(run, e.nodeByID["a"], &run.State, d)
	require.NoError(t, err)
	require.Contains(t, prompt, "做一件事")
}

// 没有携带后端会话 id 的节点会话 → 退回完整任务书（否则模型手里没有任务书）。
func TestResumePrompt_FallsBackWithoutExternalSession(t *testing.T) {
	run, e := resumeFixture(t, "a")
	_, err := writeExec(`UPDATE chat_sessions SET external_session_id = '' WHERE id = ?`, "node_sess_1")
	require.NoError(t, err)
	markResume(run, "a", "answer")

	d := e.decideLaunch(&run.State, "a")
	require.Empty(t, d.sessionID)
	require.Empty(t, d.resumeReason)
	prompt, err := e.nodePromptFor(run, e.nodeByID["a"], &run.State, d)
	require.NoError(t, err)
	require.Contains(t, prompt, "做一件事", "退回完整任务书")
	require.Equal(t, "", run.State.Resume["a"])
}

// 内置专家没有 external_session_id，但会话里已有助手回复就能接着聊。
func TestDecideLaunch_BuiltinResumesFromHistoryWithoutExternalSession(t *testing.T) {
	run, e := resumeFixture(t, "a")
	_, err := writeExec(`UPDATE chat_sessions SET external_session_id = '', backend = 'builtin' WHERE id = ?`, "node_sess_1")
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO chat_history (session_id, role, content, streaming) VALUES (?, 'assistant', '上一轮产出', 0)`, "node_sess_1")
	require.NoError(t, err)
	markResume(run, "a", "answer")

	d := e.decideLaunch(&run.State, "a")
	require.Equal(t, "node_sess_1", d.sessionID, "内置专家按自己的会话历史续跑")
	require.Equal(t, "answer", d.resumeReason)
	require.NotNil(t, d.row, "续跑要复用原节点记录")
}

// 续跑复用同一条节点记录，而不是另起一行。
func TestResumeRunNode_ReusesSameRecord(t *testing.T) {
	useFixtureDB(t)

	row := &RunNode{RunID: "r1", NodeID: "a", NodeName: "执行", NodeType: "agent", ExecSeq: 0, Status: NodeWaitingInput, SessionID: "s1"}
	require.NoError(t, insertRunNode(row))

	ok, err := resumeRunNode(row.ID, row.ExecSeq)
	require.NoError(t, err)
	require.True(t, ok)

	got, err := latestRunNode("r1", "a", 0)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, NodeRunning, got.Status)
	require.Equal(t, "s1", got.SessionID)

	ok, err = resumeRunNode(row.ID, row.ExecSeq+1)
	require.NoError(t, err)
	require.False(t, ok, "exec_seq 对不上不能续跑")
}

// 会话行已经不在了 → 同样退回完整任务书。
func TestResumePrompt_FallsBackWhenSessionGone(t *testing.T) {
	run, e := resumeFixture(t, "a")
	nodeSessionAlive = func(string) bool { return false }
	markResume(run, "a", "answer")

	d := e.decideLaunch(&run.State, "a")
	require.Empty(t, d.sessionID)
	prompt, err := e.nodePromptFor(run, e.nodeByID["a"], &run.State, d)
	require.NoError(t, err)
	require.Contains(t, prompt, "做一件事")
}

// 续跑时交接卡说明必须照旧追加，否则模型下一轮不再写交接卡。
func TestResumePrompt_KeepsRouteLabels(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "执行", AgentID: "ag1", Prompt: "做一件事"},
		{ID: "b", Type: NodeTypeAgent, Name: "后续", AgentID: "ag1", Prompt: "接着"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "a", To: "b", When: WhenSuccess, Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}}}
	g = g.normalized()

	run := &Run{ID: "r_route", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, ProjectPath: t.TempDir()}
	require.NoError(t, insertRun(run))
	e := newEngine(run, run.ProjectPath, "sess_run")
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()

	run.State.ensure()
	prompt := e.buildResumePrompt(run, e.nodeByID["a"], "answer")
	require.Contains(t, prompt, `"card":"handoff"`, "续跑也要给交接卡说明")
	require.Contains(t, prompt, "通过时")
}

// 人工补充落在 state_json 里，服务重启后还在。
func TestRunStateManualPersists(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r_man", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(run))
	appendManual(run, "a", "第一句")
	appendManual(run, "a", "第二句")
	require.NoError(t, updateRun(run.ID, runUpdate{State: &run.State}))

	got, err := getRun("r_man")
	require.NoError(t, err)
	require.Equal(t, "第一句\n\n第二句", got.State.Manual["a"])
}

// 续跑标记只消费一次：下一次启动回到完整任务书。
func TestDecideLaunch_FlagConsumedOnce(t *testing.T) {
	run, e := resumeFixture(t, "a")
	markResume(run, "a", "answer")

	d := e.decideLaunch(&run.State, "a")
	require.Equal(t, "answer", d.resumeReason)
	d2 := e.decideLaunch(&run.State, "a")
	require.Empty(t, d2.sessionID)
	require.Empty(t, d2.resumeReason)
}

// 无人值守开关是运行级的：打开 / 关闭只改这一条运行，已结束的运行 409。
func TestSetRunUnattended_TogglesThisRunOnly(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)

	require.ErrorIs(t, SetRunUnattended("missing", true), errNotFound)

	run := &Run{ID: "r_mode", WorkflowID: "wf", WorkflowName: "模式", Snapshot: agentGraph("a"),
		Status: RunRunning, SessionID: "sess_mode", ProjectID: 0, ProjectPath: project}
	require.NoError(t, insertRun(run))
	require.False(t, run.Unattended, "手动运行默认交互式")

	require.NoError(t, SetRunUnattended(run.ID, true))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.True(t, got.Unattended)

	// 再关回去（幂等：同一个值不重复写）。
	require.NoError(t, SetRunUnattended(run.ID, false))
	got, _ = getRun(run.ID)
	require.False(t, got.Unattended)
	require.NoError(t, SetRunUnattended(run.ID, false), "同值重复设置是幂等的")

	// 已结束的运行不能改模式。
	done := &Run{ID: "r_done", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded, SessionID: "s_done"}
	require.NoError(t, insertRun(done))
	err = SetRunUnattended(done.ID, true)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, 409, ge.Status)
}

// 定时触发的运行建出来就是无人值守；手动运行是交互式。
func TestCreateRun_TriggerSetsUnattended(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_mode", ProjectID: projectID, Name: "模式流", Graph: agentGraph("a")}))

	manual, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_mode"})
	require.NoError(t, err)
	require.False(t, manual.Unattended, "手动运行默认交互式")

	cron, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_mode", Trigger: TriggerCron})
	require.NoError(t, err)
	require.True(t, cron.Unattended, "定时触发默认无人值守")

	// 落库也带上了（不是只有内存字段）。
	got, err := getRun(cron.ID)
	require.NoError(t, err)
	require.True(t, got.Unattended)
}

// 节点轮的配置：会话里用户改过的值优先，没改过回落画布配置。
func TestNodeTurnConfig_SessionPickBeatsNodeConfig(t *testing.T) {
	useWorkflowRunDB(t)
	n := Node{Model: "canvas-model", ThinkingEffort: "low", ModeID: "ask"}

	// 会话行在但没改过任何配置 → 画布配置。
	_, err := writeExec(`INSERT INTO chat_sessions (id, session_type, model) VALUES (?, ?, ?)`,
		"sess_untouched", "workflow_node", "")
	require.NoError(t, err)
	model, effort, modeID := nodeTurnConfig("sess_untouched", n)
	require.Equal(t, "canvas-model", model, "没改过就用画布上的模型")
	require.Equal(t, "low", effort)
	require.Equal(t, "ask", modeID)

	// 用户在节点会话里换了模型 → 这条会话用新模型，画布配置不动。
	_, err = writeExec(`UPDATE chat_sessions SET model = ? WHERE id = ?`, "picked-model", "sess_untouched")
	require.NoError(t, err)
	model, effort, modeID = nodeTurnConfig("sess_untouched", n)
	require.Equal(t, "picked-model", model, "会话里改过的模型优先")
	require.Equal(t, "low", effort, "没改过的仍用画布配置")
	require.Equal(t, "ask", modeID)
	require.Equal(t, "canvas-model", n.Model, "节点（画布）上的配置不被改写")
}

// 档位是在某个模型下选的：换了模型之后旧档位不再成立，回落画布配置。
// 这条与单聊同一份规则（resolveTurnSelection 的绑定判断）；节点轮是显式
// override 传下去的，那边的判断对显式值不生效，所以必须在取的时候就判掉。
func TestNodeTurnConfig_EffortPickBoundToAnotherModelIsDropped(t *testing.T) {
	useWorkflowRunDB(t)
	n := Node{Model: "canvas-model", ThinkingEffort: "low", ModeID: "ask"}

	_, err := writeExec(`INSERT INTO chat_sessions (id, session_type, model, context_state) VALUES (?, ?, ?, ?)`,
		"sess_bound", "workflow_node", "model-b",
		`{"thinkingEffort":{"currentId":"high","userPicked":true,"modelId":"model-a"}}`)
	require.NoError(t, err)

	_, effort, _ := nodeTurnConfig("sess_bound", n)
	require.Equal(t, "low", effort, "在 model-a 下选的档位不能带到 model-b 上，回落画布配置")

	// 同一模型下选的档位照旧生效。
	_, err = writeExec(`UPDATE chat_sessions SET context_state = ? WHERE id = ?`,
		`{"thinkingEffort":{"currentId":"high","userPicked":true,"modelId":"model-b"}}`, "sess_bound")
	require.NoError(t, err)
	_, effort, _ = nodeTurnConfig("sess_bound", n)
	require.Equal(t, "high", effort)
}

// 运行总览的执行列表按实际发生的先后排序，不按轮次分组。
func TestListRunNodes_OrdersByWhenItHappened(t *testing.T) {
	useFixtureDB(t)
	require.NoError(t, insertRun(&Run{ID: "r_order", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunSucceeded}))

	// a 的第 1 轮、b 的第 1 轮、a 的第 2 轮（循环回来）：开始时间递增。
	rows := []*RunNode{
		{RunID: "r_order", NodeID: "a", NodeType: "agent", Iteration: 0, Status: NodeSucceeded, StartedAt: "2026-01-01T00:00:00Z"},
		{RunID: "r_order", NodeID: "b", NodeType: "agent", Iteration: 0, Status: NodeSucceeded, StartedAt: "2026-01-01T00:00:02Z"},
		{RunID: "r_order", NodeID: "a", NodeType: "agent", Iteration: 1, Status: NodeSucceeded, StartedAt: "2026-01-01T00:00:04Z"},
	}
	for _, r := range rows {
		require.NoError(t, insertRunNode(r))
	}

	got, err := listRunNodes("r_order")
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, []string{"a", "b", "a"}, []string{got[0].NodeID, got[1].NodeID, got[2].NodeID},
		"按发生先后列：a → b → a，不按轮次分组")
	require.Equal(t, 0, got[0].Iteration)
	require.Equal(t, 1, got[2].Iteration)
}

// 同一秒内先后开始的两条（时间戳秒级精度）：用插入顺序兜底。
func TestListRunNodes_SameSecondFallsBackToInsertOrder(t *testing.T) {
	useFixtureDB(t)
	require.NoError(t, insertRun(&Run{ID: "r_order2", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunSucceeded}))
	same := "2026-01-01T00:00:00Z"
	for _, id := range []string{"b", "a"} {
		require.NoError(t, insertRunNode(&RunNode{RunID: "r_order2", NodeID: id, NodeType: "agent", Status: NodeSucceeded, StartedAt: same}))
	}
	got, err := listRunNodes("r_order2")
	require.NoError(t, err)
	require.Equal(t, []string{"b", "a"}, []string{got[0].NodeID, got[1].NodeID}, "同一秒内按插入顺序")
}

// 无人值守时模型仍写出 ask 卡片：按卡片判定，不当作成功。
func TestMessageHasAskCard(t *testing.T) {
	useWorkflowRunDB(t)

	insert := func(sid, content string) int64 {
		res, err := writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, ?, 'assistant', 'workflow', ?, 0)`, sid, content)
		require.NoError(t, err)
		id, _ := res.LastInsertId()
		return id
	}

	askContent, err := marshalBlocks([]model.ContentBlock{{Type: "card", Name: "ask", Input: map[string]any{"questions": []any{}}}}, "")
	require.NoError(t, err)
	textContent, err := marshalBlocks([]model.ContentBlock{{Type: "text", Text: "结论"}}, "")
	require.NoError(t, err)

	require.True(t, messageHasAskCard("s_ask", insert("s_ask", askContent)))
	require.False(t, messageHasAskCard("s_text", insert("s_text", textContent)))
	require.False(t, messageHasAskCard("s_ask", 0))
	require.False(t, messageHasAskCard("s_ask", 99999))
	// 别的会话的消息不算。
	require.False(t, messageHasAskCard("other", 0))
}

// 无人值守时提示词里带「不要提问」的说明；交互式不带。
// 交互式下节点「允许提问」关着时也带（节点级那句）；开着则不带。
func TestAppendNoAskNote(t *testing.T) {
	open := Node{ID: "a", Type: NodeTypeAgent, Name: "a"}
	off := false
	closed := Node{ID: "a", Type: NodeTypeAgent, Name: "a", AllowQuestion: &off}
	on := true
	explicitOn := Node{ID: "a", Type: NodeTypeAgent, Name: "a", AllowQuestion: &on}

	require.Contains(t, appendNoAskNote("做一件事", &Run{Unattended: true}, open), unattendedNote)
	require.Equal(t, "做一件事", appendNoAskNote("做一件事", &Run{}, open), "交互式 + 默认开：不追加")
	require.Equal(t, "做一件事", appendNoAskNote("做一件事", nil, open))
	require.Equal(t, "做一件事", appendNoAskNote("做一件事", &Run{}, explicitOn))
	// 交互式 + 节点开关关着：追加节点级那句。
	got := appendNoAskNote("做一件事", &Run{}, closed)
	require.Contains(t, got, nodeNoAskNote)
	require.NotContains(t, got, unattendedNote)
	// 无人值守是最高约束：节点开关开着也照样追加无人值守那句。
	un := appendNoAskNote("做一件事", &Run{Unattended: true}, explicitOn)
	require.Contains(t, un, unattendedNote)
	require.NotContains(t, un, nodeNoAskNote)
	// 已经写过的不重复追加。
	once := appendNoAskNote("做一件事", &Run{Unattended: true}, open)
	require.Equal(t, once, appendNoAskNote(once, &Run{Unattended: true}, open))
}

// 节点级「允许提问」：缺省是开；显式 false 才算关。
func TestNodeAllowsQuestion(t *testing.T) {
	off := false
	on := true
	require.True(t, nodeAllowsQuestion(Node{}), "缺省 = 开")
	require.True(t, nodeAllowsQuestion(Node{AllowQuestion: &on}))
	require.False(t, nodeAllowsQuestion(Node{AllowQuestion: &off}))
}

// 老图里的 allowQuestion 键现在重新有意义：false 解码成关闭，true 解码成打开。
func TestGraphParse_AllowQuestionDecoded(t *testing.T) {
	raw := []byte(`{"version":1,"nodes":[{"id":"a","type":"agent","name":"a","x":0,"y":0,"prompt":"p","allowQuestion":false},{"id":"b","type":"agent","name":"b","x":0,"y":0,"prompt":"p","allowQuestion":true}],"edges":[]}`)
	g, err := parseGraph(raw)
	require.NoError(t, err)
	require.False(t, nodeAllowsQuestion(g.Nodes[0]))
	require.True(t, nodeAllowsQuestion(g.Nodes[1]))
}
