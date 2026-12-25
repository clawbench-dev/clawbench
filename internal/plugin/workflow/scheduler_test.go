package workflow

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 本文件覆盖 P2「条件走向（交接卡的 routes）」与 P4「并行调度」两块（规格 8.2 / 9.2）。

// ---------------------------------------------------------------------------
// 条件走向（P2）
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
		"a": handoffOutcome("改完了", "e_fix"),
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"a", "c"}, exec.called(), "交接卡的 routes 命中 e_fix 就走 e_fix 边，不走 default")
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["b"])
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["d"])
}

func TestEngine_RouteNoTagFallsBackToDefault(t *testing.T) {
	useFixtureDB(t)

	g := routeGraph()
	run := &Run{ID: "rr2", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{"a": handoffOutcome("没有写走向")}}
	e := newFakeEngine(t, run, exec)

	require.Equal(t, RunSucceeded, e.drive(context.Background(), run).status)
	require.Equal(t, []string{"a", "d"}, exec.called(), "交接卡没写 routes 就走 default")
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
	exec := &fakeExec{results: map[string]nodeOutcome{"a": handoffOutcome("什么都没说")}}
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
		"a": handoffOutcome("approved", "e_not_an_edge"),
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status)
	require.Contains(t, res.errMsg, "没有命中任何出边")
}

func TestBuildPrompt_InjectsRouteInstruction(t *testing.T) {
	useFixtureDB(t)
	g := routeGraph()
	run := &Run{ID: "rr5", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Contains(t, prompt, "e_pass：通过时")
	require.Contains(t, prompt, "e_fix：需要修改时")
	require.Contains(t, prompt, `"card":"handoff"`)

	// 叶子节点没有条件出边：仍有交接卡说明，但不列边。
	leaf, err := e.buildNodePrompt(run, e.nodeByID["b"], &run.State)
	require.NoError(t, err)
	require.Contains(t, leaf, `"card":"handoff"`)
	require.NotContains(t, leaf, "e_pass")
}

// 交接卡说明必须把两件事说死（否则模型把成品写正文、卡里只放梗概，下一步
// 拿到的就只有梗概）：
//   - 下一步唯一能看到的是卡里的 handoff（看不到回复正文），要交的东西必须
//     完整写进 handoff；
//   - 要交接时正文尽量简短；想跟用户聊天 / 澄清时不用写交接卡，正文让用户
//     看懂就行。
func TestHandoffInstruction_SaysNextStepSeesOnlyTheCard(t *testing.T) {
	note := handoffInstruction(routeSpec{})
	require.Contains(t, note, "下一步唯一能看到的")
	require.Contains(t, note, "看不到你的回复正文")
	require.Contains(t, note, "必须**完整**写进 handoff")
	require.Contains(t, note, "不要只写摘要、大纲")
	require.Contains(t, note, "正文尽量简短")
	require.Contains(t, note, "不用写交接卡")
	require.Contains(t, note, `"card":"handoff"`, "示例块仍在")

	// 催卡那句同样提醒「下一步只看卡」。
	nudge := handoffNudgeText()
	require.Contains(t, nudge, "只能看到 handoff 里的内容")
	require.Contains(t, nudge, "完整写进 handoff")
}

// 用户提示词里只是举例提到 "card":"handoff" 不算已经教过模型：引擎的交接卡
// 说明照常追加；但条件边对照表只追加一次。
func TestBuildPrompt_DoesNotDoubleInject(t *testing.T) {
	useFixtureDB(t)
	g := routeGraph()
	g.Nodes[0].Prompt = "做评审，末尾写 handoff 卡：\n" + `{"card":"handoff","data":{"handoff":"..."}}`
	run := &Run{ID: "rr6", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["a"], &run.State)
	require.NoError(t, err)
	require.Equal(t, 1, stringsCount(prompt, "完成这一步后，在回复末尾写一张 handoff 交接卡"), "引擎的说明照常追加（判重只认引擎自己的哨兵）")
	require.Equal(t, 1, stringsCount(prompt, "e_pass：通过时"), "条件边对照表在")
	// 再注一次不重复。
	require.Equal(t, prompt, injectHandoffNote(prompt, e.routeLabels("a")))
}

// 用户自己教过模型写交接卡（写了引擎的哨兵句）时，说明不追加，但条件边对照表
// 不能缺——否则条件边永远命中不了。
func TestInjectHandoffNote_KeepsRouteTableWhenUserWroteNote(t *testing.T) {
	useFixtureDB(t)
	g := routeGraph()
	run := &Run{ID: "rr7", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	e := newEngine(run, "/tmp/proj", "sess")
	run.State.ensure()

	userPrompt := "按这个格式写交接卡。\n" + handoffNoteSentinel + "（见下）"
	got := injectHandoffNote(userPrompt, e.routeLabels("a"))
	require.Equal(t, 1, stringsCount(got, handoffNoteSentinel), "用户已写说明，引擎不再追加")
	require.Contains(t, got, "e_pass：通过时", "条件边对照表必须补上")
	require.Contains(t, got, "e_fix：需要修改时")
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
		node("s", NodeTypeAgent), node("b", NodeTypeAgent), node("c", NodeTypeAgent),
		node("d", NodeTypeAgent), node("e", NodeTypeAgent),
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

// spawnFake 把 sleepExec 接到引擎上（整体换掉 execute，不碰真实 AI 后端）。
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
