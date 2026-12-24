package workflow

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 本文件覆盖 P2「路由标签」与 P4「并行调度」两块（规格 8.2 / 9.2）。

// ---------------------------------------------------------------------------
// 路由标签（P2）
// ---------------------------------------------------------------------------

// routeGraph：a 三条出边——e_pass→b（条件提示词）、e_fix→c（条件提示词）、default→d。
func routeGraph() Graph {
	g := Graph{Version: 1, Nodes: []Node{
		node("a", NodeTypeAgent), node("b", NodeTypeAgent),
		node("c", NodeTypeAgent), node("d", NodeTypeAgent),
	}}
	g.Edges = []Edge{
		{ID: "e_pass", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
		{ID: "e_fix", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "需要修改时"}},
		{ID: "e_def", From: "a", To: "d", Default: true},
	}
	return g.normalized()
}

func TestEngine_RouteTagFollowsEdge(t *testing.T) {
	useFixtureDB(t)

	g := routeGraph()
	run := &Run{ID: "rr1", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"a": {Status: NodeSucceeded, Output: "改完了\n" + routeBlock("e_fix")},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"a", "c"}, exec.called(), "标签 need_fix 必须走 need_fix 边，不走 default")
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["b"])
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["d"])
}

func TestEngine_RouteNoTagFallsBackToDefault(t *testing.T) {
	useFixtureDB(t)

	g := routeGraph()
	run := &Run{ID: "rr2", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{"a": {Status: NodeSucceeded, Output: "没有标签"}}}
	e := newFakeEngine(t, run, exec)

	require.Equal(t, RunSucceeded, e.drive(context.Background(), run).status)
	require.Equal(t, []string{"a", "d"}, exec.called(), "没提交标签走 default")
}

func TestEngine_RouteNoTagNoDefaultFailsWithLabels(t *testing.T) {
	useFixtureDB(t)

	// 只有两条 route 边，没有 default：不提交标签 ⇒ 源节点失败，错误列出可用标签。
	g := Graph{Version: 1, Nodes: []Node{node("a", NodeTypeAgent), node("b", NodeTypeAgent), node("c", NodeTypeAgent)}}
	g.Edges = []Edge{
		{ID: "e_pass", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
		{ID: "e_fix", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "需要修改时"}},
	}
	g = g.normalized()
	run := &Run{ID: "rr3", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{"a": {Status: NodeSucceeded, Output: "什么都没说"}}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status)
	require.Contains(t, res.errMsg, "没有命中任何出边")
	require.Contains(t, res.errMsg, "带条件提示词的出边：e_pass, e_fix")
	require.Equal(t, NodeFailed, run.State.NodeStatuses["a"], "没命中出边的成功节点改判失败")
	errText := nodeErrorOf(t, "rr3", "a")
	require.Contains(t, errText, "e_pass, e_fix")
}

func TestEngine_RouteNoMatchStillFails(t *testing.T) {
	useFixtureDB(t)

	g := routeGraph()
	// 去掉 default，提交一个不命中任何边的值。
	g.Edges = g.Edges[:2]
	run := &Run{ID: "rr4", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"a": {Status: NodeSucceeded, Output: routeBlock("approved")},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status)
	require.Contains(t, res.errMsg, "没有命中任何出边")
}

func TestParseRoutes_QuoteVariants(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"ok\n" + routeBlock("pass"), []string{"pass"}},
		{"正文\n" + routeBlock("a") + "\n" + routeBlock("b") + "\n" + routeBlock("a"), []string{"a", "b"}},
		{`没有标签`, nil},
		// 旧 XML 标签不再识别。
		{`ok <clawbench-route value="pass"/>`, nil},
		// JSON 不合格 / 缺 route 的块不产出路由值。
		{"```cb-schedule\n{\"schedule\":\"workflow-route\"\n```", nil},
		{"```cb-schedule\n{\"schedule\":\"workflow-route\",\"data\":{}}\n```", nil},
		// 别的 card 名不是路由块。
		{"```cb-schedule\n{\"card\":\"todo\",\"data\":{\"route\":\"pass\"}}\n```", nil},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, parseRoutes(tt.in), tt.in)
	}
}

func TestStripRouteTags(t *testing.T) {
	in := "结论如下\n\n" + routeBlock("pass") + "\n"
	require.Equal(t, "结论如下", stripRouteTags(in))
	require.Equal(t, "只有正文", stripRouteTags("只有正文\n"+routeBlock("pass")))
	// JSON 不合格的路由块也不能漏给用户（引擎标记 fail-closed）。
	require.Equal(t, "正文", stripRouteTags("正文\n```cb-schedule\n{\"schedule\":\"workflow-route\"\n```"))
	require.Equal(t, "原样", stripRouteTags("原样"), "没有块的正文一个字都不动")
	// 别的 card 原样保留。
	other := "```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n```"
	require.Equal(t, other, stripRouteTags(other))
}

func TestBuildPrompt_InjectsRouteInstruction(t *testing.T) {
	g := routeGraph()
	run := &Run{ID: "rr5", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Contains(t, prompt, "如果：通过时")
	require.Contains(t, prompt, `{"schedule":"workflow-route","data":{"route":"e_pass"}}`)

	// 叶子节点没有 route 出边：不长说明。
	leaf, err := e.buildNodePrompt(run, e.nodeByID["b"], &run.State)
	require.NoError(t, err)
	require.NotContains(t, leaf, "完成这一步后，根据结果")
}

func TestBuildPrompt_DoesNotDoubleInject(t *testing.T) {
	g := routeGraph()
	g.Nodes[0].Prompt = "做评审，末尾输出\n" + routeBlock("pass") + "\n或\n" + routeBlock("need_fix")
	run := &Run{ID: "rr6", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Equal(t, 0, stringsCount(prompt, "完成这一步后，根据结果"), "用户提示词里已经写了块格式就不再追加")
	require.Equal(t, 2, stringsCount(prompt, `"schedule":"workflow-route"`), "只有用户自己写的那两处")
}

func TestCleanNodeOutput_StripsMessageAndParsesRoutes(t *testing.T) {
	db := useFixtureDB(t)
	quietStreams(t)

	// 落一条带标签的助手消息，模拟 RunTurn 定稿后的形状。
	_, err := db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
		content TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)
	// 用真实落库形状（对象信封 + metadata）。
	rawBlocks, err := json.Marshal(map[string]any{
		"blocks":   []map[string]any{{"type": "text", "text": "改完了\n" + routeBlock("e_fix")}},
		"metadata": map[string]any{"model": "mock-pro"},
	})
	require.NoError(t, err)
	content := string(rawBlocks)
	res, err := db.Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s', ?)`, content)
	require.NoError(t, err)
	msgID, err := res.LastInsertId()
	require.NoError(t, err)

	run := &Run{ID: "rr7", Snapshot: routeGraph().normalized()}
	e := newEngine(run, "/tmp/proj", "sess")
	out := e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: "改完了\n" + routeBlock("e_fix"), MsgID: msgID})
	require.Equal(t, []string{"e_fix"}, out.Routes)
	require.Equal(t, "改完了", out.Output)

	var got string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	require.NotContains(t, got, "workflow-route", "落库正文里的块必须被删掉")
	require.Contains(t, got, "改完了")
	require.Contains(t, got, `"metadata"`, "改写块列表不能丢掉 metadata")
}

// ---------------------------------------------------------------------------
// 并行调度（P4）
// ---------------------------------------------------------------------------

// sleepExec 每个节点睡固定时长再成功，用来测「是不是真并行」。
type sleepExec struct {
	d    time.Duration
	mu   sync.Mutex
	live int
	peak int
}

func (s *sleepExec) run(ctx context.Context, st nodeStart) nodeOutcome {
	s.mu.Lock()
	s.live++
	if s.live > s.peak {
		s.peak = s.live
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.live--
		s.mu.Unlock()
	}()
	select {
	case <-time.After(s.d):
	case <-ctx.Done():
		return nodeOutcome{Status: NodeFailed, Error: "cancelled"}
	}
	return nodeOutcome{Status: NodeSucceeded, Output: "out-" + st.Node.ID}
}

// fanGraph：入口 a → b/c/d 三条并行分支 → 汇聚 e。
func fanGraph() Graph {
	g := Graph{Version: 1, Nodes: []Node{
		node("s", NodeTypeScript), node("b", NodeTypeScript), node("c", NodeTypeScript),
		node("d", NodeTypeScript), node("e", NodeTypeScript),
	}}
	// s → b、s → c、s → d，然后 b/c/d → e（三路并行后汇聚）。
	g.Edges = []Edge{
		{ID: "e1", From: "s", To: "b", When: WhenSuccess},
		{ID: "e2", From: "s", To: "c", When: WhenSuccess},
		{ID: "e3", From: "s", To: "d", When: WhenSuccess},
		{ID: "e4", From: "b", To: "e", When: WhenSuccess},
		{ID: "e5", From: "c", To: "e", When: WhenSuccess},
		{ID: "e6", From: "d", To: "e", When: WhenSuccess},
	}
	return g.normalized()
}

func newSleepRun(t *testing.T, id string) (*Run, *sleepExec) {
	t.Helper()
	g := fanGraph()
	run := &Run{ID: id, WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	return run, &sleepExec{d: 150 * time.Millisecond}
}

// spawnFake 把 sleepExec 接到引擎上（引擎按 script 节点执行，真实执行器会跑
// shell；这里整体换掉 execute）。
func spawnFake(t *testing.T, run *Run, fn func(context.Context, nodeStart) nodeOutcome, concurrency int) *engine {
	t.Helper()
	// 并发 / 调度用例看的是「怎么调度」，不是「什么时候停下来等人」；交互模式
	// 会停在每个节点的流转确认点（由 newInteractiveEngine 的用例专门验证）。
	run.Unattended = true
	e := newEngine(run, "/tmp/proj", "sess-run")
	e.execute = fn
	e.concurrency = concurrency
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()
	return e
}

func TestEngine_ParallelRunsThreeAtATime(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	run, exec := newSleepRun(t, "rp1")
	e := spawnFake(t, run, exec.run, DefaultConcurrency)

	start := time.Now()
	res := e.drive(context.Background(), run)
	elapsed := time.Since(start)

	require.Equal(t, RunSucceeded, res.status)
	// s, 然后 b/c/d 并行（150ms），最后 e（150ms）≈ 300ms；串行要 5×150=750ms。
	require.Less(t, elapsed, 500*time.Millisecond, "三个并行节点应当同时跑，实际 %s", elapsed)
	require.Equal(t, 3, exec.peak, "三个分支节点同时在跑")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["e"], "汇聚节点等三条入边到齐")
}

func TestEngine_SerialConcurrencyOneIsSlower(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	run, exec := newSleepRun(t, "rp2")
	e := spawnFake(t, run, exec.run, 1)

	start := time.Now()
	res := e.drive(context.Background(), run)
	elapsed := time.Since(start)

	require.Equal(t, RunSucceeded, res.status)
	require.GreaterOrEqual(t, elapsed, 600*time.Millisecond, "串行 5 个节点至少 750ms，实际 %s", elapsed)
	require.Equal(t, 1, exec.peak, "串行时最多一个节点在跑")
}

func TestEngine_ConcurrencyCapsFanOut(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	run, exec := newSleepRun(t, "rp3")
	e := spawnFake(t, run, exec.run, 2)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, 2, exec.peak, "上限 2 时同时最多两个")
}

// waitExec 让指定节点立即进等待态，其余节点睡一小会儿。
type waitExec struct {
	waitOn string
	d      time.Duration
	mu     sync.Mutex
	calls  []string
}

func (w *waitExec) run(ctx context.Context, st nodeStart) nodeOutcome {
	w.mu.Lock()
	w.calls = append(w.calls, st.Node.ID)
	w.mu.Unlock()
	if st.Node.ID == w.waitOn {
		return nodeOutcome{Status: NodeWaitingInput}
	}
	select {
	case <-time.After(w.d):
	case <-ctx.Done():
		return nodeOutcome{Status: NodeFailed, Error: "cancelled"}
	}
	return nodeOutcome{Status: NodeSucceeded, Output: "out-" + st.Node.ID}
}

func (w *waitExec) called() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.calls...)
}

func TestEngine_WaitingStopsNewNodes(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	// s → b/c/d 并行；b 立即进等待，c/d 慢一点。等待后不得再启动 e。
	run, _ := newSleepRun(t, "rp4")
	exec := &waitExec{waitOn: "b", d: 60 * time.Millisecond}
	e := spawnFake(t, run, exec.run, DefaultConcurrency)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunWaitingInput, res.status)
	require.Equal(t, NodeWaitingInput, run.State.NodeStatuses["b"])
	require.NotContains(t, exec.called(), "e", "有节点在等待后不再启动新节点")
	require.Len(t, exec.called(), 4, "s 与 b/c/d 都跑过，在跑的 c/d 也收尾了")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["c"], "等待时在跑的节点仍要收尾落账")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["d"])
}

func TestEngine_CancelDrainsInFlight(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	run, _ := newSleepRun(t, "rp5")
	exec := &slowCancelExec{started: make(chan string, 8), d: 80 * time.Millisecond}
	e := spawnFake(t, run, exec.run, DefaultConcurrency)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// 等三个分支都起来了再取消。
		for range 4 {
			<-exec.started
		}
		cancel()
	}()

	res := e.drive(ctx, run)
	require.Equal(t, RunCancelled, res.status)
	require.Empty(t, e.running, "取消时在跑的必须全部收尾")
	// 取消后不再启动 e。
	require.NotContains(t, exec.called(), "e")
	require.Equal(t, NodeFailed, run.State.NodeStatuses["b"], "被取消的节点按失败落账")
}

// slowCancelExec 每个节点跑满 d（不理会 ctx；靠引擎自己的「等收尾」保证不丢）。
type slowCancelExec struct {
	d       time.Duration
	started chan string
	mu      sync.Mutex
	calls   []string
}

func (s *slowCancelExec) run(_ context.Context, st nodeStart) nodeOutcome {
	s.mu.Lock()
	s.calls = append(s.calls, st.Node.ID)
	s.mu.Unlock()
	select {
	case s.started <- st.Node.ID:
	default:
	}
	time.Sleep(s.d)
	if st.Node.ID == "s" {
		return nodeOutcome{Status: NodeSucceeded, Output: "out-s"}
	}
	return nodeOutcome{Status: NodeFailed, Error: "已取消"}
}

func (s *slowCancelExec) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// nodeErrorOf 读指定运行里某节点最新记录的 error 列。
func nodeErrorOf(t *testing.T, runID, nodeID string) string {
	t.Helper()
	n, err := latestRunNode(runID, nodeID, 0)
	require.NoError(t, err)
	require.NotNil(t, n)
	return n.Error
}

// 并行时一条分支失败、另一条成功：失败的没有失败分支就不能把整体判成功。
func TestEngine_ParallelBranchFailureSurfaces(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	g := fanGraph()
	run := &Run{ID: "rp6", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": {Status: NodeSucceeded, Output: "out-s"},
		"c": {Status: NodeFailed, Error: "boom"},
	}}
	e := newFakeEngineAt(t, run, exec, DefaultConcurrency)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status, "并行分支失败且没有失败出边 ⇒ 整体失败")
	require.Contains(t, res.errMsg, "boom")
	// 汇聚节点 e 因为 c 的入边没走到而跳过（仍有别的入边走通，但 c 失败不是 skipped，
	// 所以 e 只按「没走的入边」算，不会因为失败被硬跳过——这里只要求运行有结论）。
	require.NotEqual(t, NodePending, run.State.NodeStatuses["e"])
}
