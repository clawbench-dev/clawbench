package workflow

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// store_test.go 用内存 SQLite 建三张表，验证读写与条件写回。
//
// dbHooks 是本包自己的接缝（见 dbio.go）：:memory: 每个连接一份库，读池与
// 写池必须是同一个连接，所以这里直接换读写实现，而不是依赖 store 的全局。

const workflowFixtureSchema = `
CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS workflows (
	id TEXT PRIMARY KEY, project_id INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', graph_json TEXT NOT NULL,
	source_app TEXT NOT NULL DEFAULT '', source_key TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS workflow_runs (
	id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
	project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL, state_json TEXT NOT NULL DEFAULT '{}',
	input TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, wait_reason TEXT NOT NULL DEFAULT '',
	unattended INTEGER NOT NULL DEFAULT 0,
	trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '',
	total_nodes INTEGER NOT NULL DEFAULT 0, done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
	current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, finished_at TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS workflow_run_nodes (
	id TEXT PRIMARY KEY, run_id TEXT NOT NULL, node_id TEXT NOT NULL, node_name TEXT NOT NULL DEFAULT '',
	node_type TEXT NOT NULL DEFAULT 'agent', agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
	iteration INTEGER NOT NULL DEFAULT 0, exec_seq INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '', message_id INTEGER NOT NULL DEFAULT 0,
	input_prompt TEXT NOT NULL DEFAULT '', output TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT ''
);
`

// useFixtureDB 建一个内存库并切到本包的 db 钩子上。
func useFixtureDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(workflowFixtureSchema)
	require.NoError(t, err)

	old := dbHooks
	dbHooks.read = func() dbReader { return db }
	dbHooks.write = func() dbWriter { return db }
	t.Cleanup(func() {
		dbHooks = old
		_ = db.Close()
	})
	return db
}

func TestStore_WorkflowCRUD(t *testing.T) {
	useFixtureDB(t)

	wf := &Workflow{
		ID:        "wf_1",
		ProjectID: 7,
		Name:      "评审",
		Graph:     lineGraph("a", "b", "c").normalized(),
	}
	require.NoError(t, insertWorkflow(wf))

	got, err := getWorkflow("wf_1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "评审", got.Name)
	require.Len(t, got.Graph.Nodes, 3)
	require.Equal(t, 0, got.Graph.Nodes[0].TimeoutSec, "节点没填超时就是 0（跟随流程默认），不把默认值烤进图")

	list, err := listWorkflows(7)
	require.NoError(t, err)
	require.Len(t, list, 1)
	other, err := listWorkflows(8)
	require.NoError(t, err)
	require.Empty(t, other, "按项目过滤")

	require.NoError(t, updateWorkflow("wf_1", "改名", "d", lineGraph("x").normalized(), 7))
	got, _ = getWorkflow("wf_1")
	require.Equal(t, "改名", got.Name)
	require.Len(t, got.Graph.Nodes, 1)

	require.NoError(t, deleteWorkflow("wf_1"))
	got, _ = getWorkflow("wf_1")
	require.Nil(t, got)
	require.ErrorIs(t, deleteWorkflow("wf_1"), errNotFound)
}

func TestStore_NodeWriteBackFencesStaleExecution(t *testing.T) {
	useFixtureDB(t)

	row := &RunNode{RunID: "r1", NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))

	// 正常写回。
	ok, err := writeBackNode(row.ID, 0, NodeSucceeded, "out", "", 11)
	require.NoError(t, err)
	require.True(t, ok)

	// 同一 exec_seq 再写：状态已不是执行中，被条件 UPDATE 拦住。
	ok, err = writeBackNode(row.ID, 0, NodePaused, "late", "late", 12)
	require.NoError(t, err)
	require.False(t, ok, "已完成节点的晚到结果必须被丢弃")

	latest, err := latestRunNode("r1", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, latest.Status)
	require.Equal(t, "out", latest.Output)

	// exec_seq 不匹配（新执行已开）也丢弃。
	next := &RunNode{RunID: "r1", NodeID: "a", ExecSeq: 1, Status: NodeRunning}
	require.NoError(t, insertRunNode(next))
	ok, _ = writeBackNode(row.ID, 0, NodePaused, "stale", "stale", 0)
	require.False(t, ok, "旧 exec_seq 的结果必须被丢弃")
}

func TestStore_StateRoundTrip(t *testing.T) {
	useFixtureDB(t)

	run := &Run{
		ID: "r1", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(),
		Status: RunRunning, Trigger: TriggerManual, TotalNodes: 2,
	}
	run.State.EdgeCounts = map[string]int{"e1": 2}
	run.State.Counted = map[string]bool{"a": true}
	require.NoError(t, insertRun(run))

	got, err := getRun("r1")
	require.NoError(t, err)
	require.Equal(t, 2, got.State.EdgeCounts["e1"])
	require.True(t, got.State.Counted["a"])
	require.NotNil(t, got.State.Verdicts, "空账本读回时 map 已初始化")
}

func TestStore_SetRunStatusIf(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run))

	ok, err := setRunStatusIf("r1", []RunStatus{RunRunning}, RunPaused, runUpdate{})
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = setRunStatusIf("r1", []RunStatus{RunRunning}, RunSucceeded, runUpdate{})
	require.NoError(t, err)
	require.False(t, ok, "状态机不允许 running→succeeded 越过 waiting")

	got, _ := getRun("r1")
	require.Equal(t, RunPaused, got.Status)
}

func TestStore_ActiveRunForTask(t *testing.T) {
	useFixtureDB(t)

	for _, st := range []RunStatus{RunSucceeded, RunRunning} {
		run := &Run{ID: "r_" + string(st), WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: st, Trigger: TriggerCron, TriggerRef: "42"}
		require.NoError(t, insertRun(run))
	}
	n, err := activeRunsForTask("42")
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// ---------------------------------------------------------------------------
// engine 用假执行器（不起任何 CLI）
// ---------------------------------------------------------------------------

// fakeExec 按节点 id 预置结局。
//
// 引擎并发执行时 run 会在多个协程里同时调用，calls 必须加锁（-race 会抓到）。
type fakeExec struct {
	mu      sync.Mutex
	results map[string]nodeOutcome
	// seq 按调用顺序返回同一节点的不同结局（入口澄清的多轮）。
	seq    map[string][]nodeOutcome
	calls  []string
	starts []nodeStart
}

func (f *fakeExec) run(_ context.Context, st nodeStart) nodeOutcome {
	f.mu.Lock()
	f.calls = append(f.calls, st.Node.ID)
	f.starts = append(f.starts, st)
	var res nodeOutcome
	var ok bool
	if q := f.seq[st.Node.ID]; len(q) > 0 {
		res = q[0]
		f.seq[st.Node.ID] = q[1:]
		ok = true
	} else {
		res, ok = f.results[st.Node.ID]
	}
	f.mu.Unlock()
	if !ok {
		res = nodeOutcome{Status: NodeSucceeded, Output: "out-" + st.Node.ID}
	}
	if res.Output == "" && res.Status == NodeSucceeded {
		res.Output = "out-" + st.Node.ID
	}
	// 成功 = 交出交接卡（新模型）：测试里写「成功」的结局默认带一张卡。
	if res.Status == NodeSucceeded && res.Handoff == nil {
		res.Handoff = &handoffInfo{Content: res.Output}
	}
	return res
}

// called 返回已调用节点（副本；并发用例在 drive 返回后读）。
func (f *fakeExec) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// started 返回每次执行的 nodeStart（副本；并发用例在 drive 返回后读）。
func (f *fakeExec) started() []nodeStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]nodeStart(nil), f.starts...)
}

// quietStreams 把运行会话的写入换成空实现（进度断言只看账本，不看广播）。
func quietStreams(t *testing.T) {
	t.Helper()
	old := streamHooks
	streamHooks.system = func(_, _, _ string) {}
	streamHooks.user = func(_, _, _ string) {}
	streamHooks.done = func(string) {}
	streamHooks.finup = func(string, int64) {}
	t.Cleanup(func() { streamHooks = old })
}

// newFakeEngine 建一个引擎并换掉 execute。
//
// 既有用例都按串行断言调用顺序（例如「汇聚节点最后执行」），所以这里固定
// concurrency=1；并发用例用 newFakeEngineAt 显式给上限。
func newFakeEngine(t *testing.T, run *Run, exec *fakeExec) *engine {
	t.Helper()
	return newFakeEngineAt(t, run, exec, 1)
}

func newFakeEngineAt(t *testing.T, run *Run, exec *fakeExec, concurrency int) *engine {
	t.Helper()
	quietStreams(t)
	// 绝大多数引擎用例验证的是「怎么调度」，不是「什么时候停下来等人」。
	// 交互模式会停在每个节点的流转确认点（那由 newInteractiveEngine 的用例
	// 专门验证），这里默认按无人值守跑。
	run.Unattended = true
	e := newEngine(run, "/tmp/proj", "sess-run")
	e.execute = exec.run
	e.concurrency = concurrency
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()
	return e
}

// newInteractiveEngine 是交互模式的引擎（每次流转前停在确认点）。
func newInteractiveEngine(t *testing.T, run *Run, exec *fakeExec) *engine {
	t.Helper()
	e := newFakeEngineAt(t, run, exec, 1)
	run.Unattended = false
	return e
}

func TestEngine_LinearRunSucceeds(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "线性", Snapshot: lineGraph("a", "b", "c").normalized(), Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"a", "b", "c"}, exec.called())

	got, _ := getRun("r1")
	require.Equal(t, 3, got.DoneNodes)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["a"])
}

func TestEngine_BranchSkipsOtherPath(t *testing.T) {
	useFixtureDB(t)

	// a 成功；两条出边：ok（无条件）→ b；cond（条件提示词，这轮没命中）→ c。
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{
		{ID: "ok", From: "a", To: "b"},
		{ID: "cond", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "要走 c 时"}},
	}
	g = g.normalized()
	run := &Run{ID: "r2", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"a", "b"}, exec.called())
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["c"])
	require.Equal(t, 1, run.SkippedNodes)
	require.Equal(t, 3, run.DoneNodes, "跳过也计入分子")
}

// 没交出交接卡（没写卡 / 卡坏 / 走向没命中）：节点落 paused 写原因，下游不启动、
// 也不被判跳过（paused 的上游不算结束），运行落 paused（等你处理）。
func TestEngine_NoHandoffPausesRunAndKeepsDownstream(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r3", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{"a": {Status: NodePaused, Error: "boom"}}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)
	require.Equal(t, "boom", res.errMsg)
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
	require.Equal(t, NodePending, run.State.NodeStatuses["b"], "paused 的上游不算结束，下游不能跳过")
	require.Equal(t, []string{"a"}, exec.called())
	require.Equal(t, "boom", nodeError(t, "a"))
}

// 条件边的走向一条都没命中（又没有无条件边）：节点落 paused 写「交出的走向没有
// 命中任何连线」，下游不启动。
func TestEngine_NoEdgeHitPausesWithReason(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "走 b 时"}},
		{ID: "e2", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "走 c 时"}},
	}
	g = g.normalized()
	run := &Run{ID: "r4", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
	require.Equal(t, reasonNoEdge, nodeError(t, "a"))
	require.Equal(t, []string{"a"}, exec.called())
}

func TestEngine_LoopRespectsMaxLoops(t *testing.T) {
	useFixtureDB(t)

	// 入口 s → a → b → a（回边 e_loop，上限 1）。第二轮回边超限 → 运行失败。
	g := Graph{Version: 1, Nodes: []Node{node("s"), node("a"), node("b")}}
	g.Edges = []Edge{edge("es", "s", "a"), edge("e1", "a", "b"), {ID: "e_loop", From: "b", To: "a", MaxLoops: 1}}
	g = g.normalized()
	run := &Run{ID: "r5", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Contains(t, res.errMsg, reasonLoopLimit)
	// a, b, a, b … 直到超限。
	require.GreaterOrEqual(t, len(exec.called()), 4)
}

// 回边上配的 MaxLoops 要真的生效：环里只有收口的那条边算回边，前进边按它自己的
// 默认上限不该抢先撞限。探针：s→a→b→c→a，只在收口边 c→a 上设 MaxLoops=10，
// 应该跑到第 11 圈才因 c→a 超限失败，而不是「边 eab 超过循环上限 3 次」。
func TestEngine_BackEdgeMaxLoopsAppliesToClosingEdgeOnly(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		node("s"), node("a"), node("b"), node("c"),
	}}
	g.Edges = []Edge{
		edge("es", "s", "a"),
		edge("eab", "a", "b"),
		edge("ebc", "b", "c"),
		{ID: "eca", From: "c", To: "a", MaxLoops: 10},
	}
	g = g.normalized()
	run := &Run{ID: "r_backloop", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Contains(t, res.errMsg, "eca", "超限的是收口边 eca（MaxLoops=10），不是前进边")
	require.Equal(t, withDetail(reasonLoopLimit, "eca"), res.errMsg)
	require.NotContains(t, res.errMsg, "eab")
	// 收口边被走了 11 次才撞上 MaxLoops=10（第 11 次超过上限）。
	require.Equal(t, 11, run.State.EdgeCounts["eca"])
	require.Equal(t, 1, run.State.EdgeCounts["es"])
	// 环里的每个节点都被反复执行（每圈重新进入），不是只跑一次。
	require.GreaterOrEqual(t, run.State.Rounds["b"], 10)
	require.GreaterOrEqual(t, run.State.Rounds["c"], 10)
	require.GreaterOrEqual(t, len(exec.called()), 20)
}

func TestEngine_ConvergeWaitsForAll(t *testing.T) {
	useFixtureDB(t)

	// 并行分支串行跑：a → b、a → c、b→d、c→d。d 两个上游都到齐才跑。
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c"), node("d")}}
	g.Edges = []Edge{edge("e1", "a", "b"), edge("e2", "a", "c"), edge("e3", "b", "d"), edge("e4", "c", "d")}
	g = g.normalized()
	run := &Run{ID: "r6", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 4}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, "d", exec.called()[len(exec.called())-1], "汇聚节点在两条上游都跑完后才执行")
	require.Len(t, exec.called(), 4)
}

func TestEngine_WaitingInputStopsWithoutAdvancing(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r7", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{"a": {Status: NodePaused}}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, []string{"a"}, exec.called(), "停在提问上时不推进下游")
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
}

func TestEngine_CancelStopsScheduling(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r8", WorkflowID: "wf", Snapshot: lineGraph("a", "b", "c").normalized(), Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 一开始就取消
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)
	res := e.drive(ctx, run)
	require.Equal(t, RunCancelled, res.status)
	require.Empty(t, exec.called())
}

func TestEngine_SkipPropagatesDownstream(t *testing.T) {
	useFixtureDB(t)

	// a 成功但只走了 ok→b；c 只能从 cond（条件提示词，没命中）→c 来 ⇒ c 跳过；c→d ⇒ d 也跳过。
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c"), node("d")}}
	g.Edges = []Edge{
		{ID: "ok", From: "a", To: "b"},
		{ID: "cond", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "要走 c 时"}},
		edge("e3", "c", "d"),
	}
	g = g.normalized()
	run := &Run{ID: "r9", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 4}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["c"])
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["d"])
}

// 跳过不是终态（规格 8.3 末段）：评审先判「不通过」把定稿跳过，下一轮
// 改判「通过」后定稿必须被重新激活并真的执行（无人值守时每步都判跳过，
// 以前定稿会一直停在 skipped，运行直接带着「已跳过」收尾）。
func TestEngine_SkippedNodeReactivatesWhenEdgeTaken(t *testing.T) {
	useFixtureDB(t)

	// s → 起草 → 评审 --e_rewrite(prompt)--> 起草
	//                 └─ e_pass(prompt) --> 定稿
	g := Graph{Version: 1, Nodes: []Node{
		node("s"), node("draft"),
		node("review"), node("final"),
	}}
	g.Edges = []Edge{
		edge("e1", "s", "draft"),
		edge("e2", "draft", "review"),
		{
			ID: "e_rewrite", From: "review", To: "draft",
			Condition: Condition{Type: ConditionPrompt, Prompt: "需要改进"}, MaxLoops: 3,
		},
		{ID: "e_pass", From: "review", To: "final", Condition: Condition{Type: ConditionPrompt, Prompt: "通过"}, MaxLoops: 3},
	}
	g = g.normalized()
	run := &Run{ID: "r_reenter", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 4}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{
		results: map[string]nodeOutcome{},
		seq: map[string][]nodeOutcome{
			"review": {
				{Status: NodeSucceeded, Output: "需要改进", Routes: []string{"e_rewrite"}, Handoff: &handoffInfo{Content: "需要改进", Routes: []string{"e_rewrite"}}},
				{Status: NodeSucceeded, Output: "通过", Handoff: &handoffInfo{Content: "通过", Routes: []string{"e_pass"}}},
			},
		},
	}
	e := newFakeEngine(t, run, exec)
	var systems []string
	streamHooks.system = func(_, _, text string) { systems = append(systems, text) }

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["final"], "定稿最终必须执行，不能停在 skipped")
	require.Equal(t, 0, run.SkippedNodes, "定稿最终执行了，不再计为跳过")
	require.Contains(t, exec.called(), "final")
	require.Equal(t, "final", exec.called()[len(exec.called())-1], "定稿在评审通过后才执行")
	require.Contains(t, systems, "第 4 步 · final 重新进入")
}

func TestEngine_ProgressNeverDecreases(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r10", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)
	require.Equal(t, RunSucceeded, e.drive(context.Background(), run).status)
	done := run.DoneNodes

	// 人为把 a 改回 pending 再跑一遍：分子不能回退。
	run.State.NodeStatuses["a"] = NodePending
	exec.mu.Lock()
	exec.calls = nil
	exec.mu.Unlock()
	require.Equal(t, RunSucceeded, e.drive(context.Background(), run).status)
	require.GreaterOrEqual(t, run.DoneNodes, done)
}

// ---------------------------------------------------------------------------
// 变量替换
// ---------------------------------------------------------------------------

func TestResolvePrompt(t *testing.T) {
	g := lineGraph("a", "b").normalized()
	idx := newNodeIndex(g)

	out, err := resolvePrompt("输入：{{input}}\n\n{{prev}}\n\n参考：{{step:a}}", varResolver{
		idx:      idx,
		input:    "做评审",
		outputs:  map[string]string{"a": "A 的产出"},
		incoming: []string{"a"},
	})
	require.NoError(t, err)
	require.Contains(t, out, "做评审")
	require.Contains(t, out, "A 的产出")
	require.Equal(t, 2, stringsCount(out, "A 的产出"), "{{prev}} 与 {{step:a}} 各拼一次")
}

func TestResolvePrompt_UnknownNodeFails(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	_, err := resolvePrompt("{{step:ghost}}", varResolver{idx: idx, outputs: map[string]string{}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "ghost")
}

func TestResolvePrompt_Truncates(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	long := ""
	for range maxStepChars + 50 {
		long += "字"
	}
	out, err := resolvePrompt("{{step:a}}", varResolver{idx: idx, outputs: map[string]string{"a": long}})
	require.NoError(t, err)
	require.Contains(t, out, "已截断")
	require.Less(t, len([]rune(out)), len([]rune(long))+100)
}

func TestResolvePrompt_ManualAppendedOnce(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	out, err := resolvePrompt("做事", varResolver{idx: idx, outputs: map[string]string{}, manual: "请再检查一遍"})
	require.NoError(t, err)
	require.Contains(t, out, "人工补充：")
	require.Equal(t, 1, stringsCount(out, "请再检查一遍"))
}

func TestResolvePrompt_NowRoundTrigger(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	now := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)

	out, err := resolvePrompt("时间 {{now}}，第 {{round}} 轮，来源 {{trigger}}", varResolver{
		idx:     idx,
		outputs: map[string]string{},
		round:   2,
		trigger: TriggerCron,
		now:     now,
	})
	require.NoError(t, err)
	require.Contains(t, out, "2026-12-20 10:30")
	require.Contains(t, out, weekdayLabels[now.Weekday()])
	require.Contains(t, out, "第 2 轮")
	require.Contains(t, out, "定时触发")
}

func TestResolvePrompt_RoundDefaultsToOne(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	out, err := resolvePrompt("第 {{round}} 轮，{{trigger}}", varResolver{idx: idx, outputs: map[string]string{}, trigger: TriggerManual})
	require.NoError(t, err)
	require.Contains(t, out, "第 1 轮")
	require.Contains(t, out, "手动")
}

func TestResolvePrompt_NowIsNotClipped(t *testing.T) {
	// {{now}} 不能被当成长文本截断，也不该带上截断标记。
	idx := newNodeIndex(lineGraph("a").normalized())
	now := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	out, err := resolvePrompt("{{now}}", varResolver{idx: idx, outputs: map[string]string{}, now: now})
	require.NoError(t, err)
	require.Equal(t, "2026-12-20 10:30 "+weekdayLabels[now.Weekday()], out)
}

func TestResolvePrompt_ProjectPath(t *testing.T) {
	idx := newNodeIndex(lineGraph("a").normalized())
	out, err := resolvePrompt("在 {{project.path}} 里改代码，{{ project.path }} 和 {{now}} 不冲突", varResolver{
		idx:         idx,
		outputs:     map[string]string{},
		projectPath: "/home/me/proj",
		now:         time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	require.Contains(t, out, "在 /home/me/proj 里改代码")
	require.Equal(t, 2, stringsCount(out, "/home/me/proj"))
	require.NotContains(t, out, "{{project.path}}")
}

// ---------------------------------------------------------------------------
// 测试辅助
// ---------------------------------------------------------------------------

func stringsCount(s, sub string) int {
	n, i := 0, 0
	for {
		j := indexFrom(s, sub, i)
		if j < 0 {
			return n
		}
		n++
		i = j + len(sub)
	}
}

func indexFrom(s, sub string, from int) int {
	if from >= len(s) {
		return -1
	}
	for i := from; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// nodeError 取某节点最新记录的 error 列（断言「没有命中出边」这类细节）。
func nodeError(t *testing.T, nodeID string) string {
	t.Helper()
	var runID string
	require.NoError(t, readDB().QueryRow(
		`SELECT run_id FROM workflow_run_nodes WHERE node_id = ? ORDER BY rowid DESC LIMIT 1`, nodeID,
	).Scan(&runID))
	n, err := latestRunNode(runID, nodeID, 0)
	require.NoError(t, err)
	require.NotNil(t, n)
	return n.Error
}

// 人工补充（回答提问 / 打回意见）必须拼进被打回节点下一轮的提示词。
// 以前 buildPrompt 根本没把 run.Manual 传给变量解析器，回答后重跑看到的
// 还是原提示词——节点会再问一遍，永远推进不下去。
func TestBuildPrompt_IncludesManual(t *testing.T) {
	useFixtureDB(t)
	g := lineGraph("a").normalized()
	run := &Run{ID: "rm", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	run.State.Manual = map[string]string{"a": "按 A 方案做"}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Contains(t, prompt, "人工补充：")
	require.Contains(t, prompt, "按 A 方案做")

	// 没有补充的节点不受影响。
	require.NotContains(t, prompt, "人工补充：\n\n")
}

// 引擎必须把轮次、触发方式和当前时间真的传进变量解析器（不只是 resolvePrompt 单元可用）。
func TestBuildPrompt_NowRoundTriggerWired(t *testing.T) {
	useFixtureDB(t)
	g := lineGraph("a").normalized()
	g.Nodes[0].Prompt = "第 {{round}} 轮 / {{trigger}} / {{now}} / {{project.path}}"
	run := &Run{ID: "rt", WorkflowID: "wf", Snapshot: g, Status: RunRunning, Trigger: TriggerCron}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()
	run.State.Rounds["a"] = 2 // 第三轮

	old := clockNow
	clockNow = func() time.Time { return time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC) }
	t.Cleanup(func() { clockNow = old })

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Contains(t, prompt, "第 3 轮")
	require.Contains(t, prompt, "定时触发")
	require.Contains(t, prompt, "2026-12-20 10:30")
	require.Contains(t, prompt, "/tmp/proj")
}

// 节点一开始执行就要把 running 写进账本（state_json）并广播：只插节点行不够，
// 前端阶段条 / 画布节点读的是 nodeStatuses，不落库的话这一步一直显示成灰色的
// pending 圆点，看起来「正在跑的那个节点没有任何呼吸」。
func TestLaunch_PersistsRunningStatusBeforeExecuting(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	g := lineGraph("a").normalized()
	run := &Run{ID: "r_launch_persist", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	require.NoError(t, insertRun(run))
	run.State.ensure()
	e := newEngine(run, "/tmp/proj", "sess")
	e.execute = func(_ context.Context, _ nodeStart) nodeOutcome {
		return nodeOutcome{Status: NodeSucceeded, Output: "out-a"}
	}

	e.launch(context.Background(), run, &run.State, "a")
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, NodeRunning, got.State.NodeStatuses["a"], "节点刚开始跑，账本里就得是 running")
	require.Equal(t, "a", got.CurrentNode, "当前节点名也要跟着落库")
	// 收掉执行协程塞回的结果，别让它挂在 channel 上。
	<-e.jobs
}
