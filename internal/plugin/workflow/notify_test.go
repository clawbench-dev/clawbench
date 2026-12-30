package workflow

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/ws"
)

// notify_test.go 验证「运行/节点状态落库后广播 workflow_run_update」这条链路。
//
// 两层：
//   - 写入接缝：broadcastRunUpdate 是唯一的广播出口，测试用 runUpdateSink
//     截住发出去的帧（断言 Event/Type/载荷字段，以及「没写成功就不发」）；
//   - 调用点：各写函数（updateRun / setRunStatusIf / writeBackNode / ...）是否
//     在写成功后才调用 broadcastRunUpdate，用 sink 的帧数断言。
//
// 本包用例不许 t.Parallel()：runUpdateSink 是包级原子指针，并行用例会互相串。

func captureRunFrames(t *testing.T) *[]ws.ServerMessage {
	t.Helper()
	var got []ws.ServerMessage
	fn := func(msg ws.ServerMessage) { got = append(got, msg) }
	old := runUpdateSink.Load()
	runUpdateSink.Store(&fn)
	t.Cleanup(func() { runUpdateSink.Store(old) })
	return &got
}

// runIDsOf 把截到的帧拆成 run_id 列表（顺序即广播顺序）。
func runIDsOf(frames []ws.ServerMessage) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		if d, ok := f.Data.(*WorkflowRunUpdateData); ok {
			out = append(out, d.RunID)
		}
	}
	return out
}

func TestNotify_FrameShape(t *testing.T) {
	// 帧长什么样：type=event、event=workflow_run_update、data 四个 snake_case
	// 字段 —— 前端按事件名与 run_id 过滤（web/src/components/workflow/runUpdates.ts），
	// 任何一处漂了前端就再也收不到。
	useFixtureDB(t)
	frames := captureRunFrames(t)
	run := &Run{ID: "r_shape", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_x"}
	require.NoError(t, insertRun(run))
	*frames = nil

	require.NoError(t, updateRun(run.ID, runUpdate{}))
	require.Len(t, *frames, 1)
	msg := (*frames)[0]
	require.Equal(t, ws.MessageTypeEvent, msg.Type)
	require.Equal(t, "workflow_run_update", msg.Event)
	require.Equal(t, WorkflowRunUpdateEvent, msg.Event)

	b, err := json.Marshal(msg.Data)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	require.Equal(t, map[string]any{
		"run_id":      "r_shape",
		"workflow_id": "wf",
		"session_id":  "sess_x",
		"status":      "running",
	}, m)
}

func TestNotify_MissingRunIsNotBroadcast(t *testing.T) {
	// 查不到运行行：静默返回，不发帧、不 panic。
	useFixtureDB(t)
	frames := captureRunFrames(t)
	broadcastRunUpdate("missing-run")
	broadcastRunUpdate("")
	require.Empty(t, *frames)
}

func TestNotify_UpdateRunBroadcasts(t *testing.T) {
	useFixtureDB(t)
	frames := captureRunFrames(t)

	run := &Run{ID: "r_notify", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "s1"}
	require.NoError(t, insertRun(run))
	// insertRun 本身就广播（新运行建出来列表就能看到）。
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	*frames = nil
	status := RunSucceeded
	require.NoError(t, updateRun(run.ID, runUpdate{Status: &status}))
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	// 不存在的 run：一行都没改到，不广播。
	*frames = nil
	require.NoError(t, updateRun("no-such-run", runUpdate{Status: &status}))
	require.Empty(t, *frames)

	// 条件状态迁移：真的更新了一行才广播。
	*frames = nil
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning}, RunFailed, runUpdate{})
	require.NoError(t, err)
	require.False(t, ok, "状态不匹配时不该更新")
	require.Empty(t, *frames)

	ok, err = setRunStatusIf(run.ID, []RunStatus{RunSucceeded}, RunFailed, runUpdate{})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))
}

func TestNotify_NodeStatusWritesBroadcast(t *testing.T) {
	useFixtureDB(t)
	frames := captureRunFrames(t)

	run := &Run{ID: "r_nodes", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "s1"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))

	*frames = nil
	ok, err := writeBackNode(row.ID, row.ExecSeq, NodeSucceeded, "out", "", "", 1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	// 写回被条件拦住（旧执行晚到）时不广播。
	*frames = nil
	ok, err = writeBackNode(row.ID, row.ExecSeq, NodeFailed, "", "late", FailureKindBusiness, 2)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, *frames)

	// 节点会话 id 落库后广播（前端靠它建「节点 → 会话」映射）。
	*frames = nil
	require.NoError(t, setRunNodeSession(row.ID, row.ExecSeq, "ns1", 0))
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	// 续跑：把记录改回 waiting_input 后 resumeRunNode 才算改了一行。
	_, err = writeExec(`UPDATE workflow_run_nodes SET status = 'waiting_input' WHERE id = ?`, row.ID)
	require.NoError(t, err)
	*frames = nil
	ok, err = resumeRunNode(row.ID, row.ExecSeq)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	// 复位 / 收尾：改到行才广播；一行都没改到（状态已经不在范围内）不广播。
	*frames = nil
	require.NoError(t, resetNodesPending(run.ID, []string{"a"}))
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))

	*frames = nil
	// 已不是 running / waiting_input：markRunningNodesFailed 改 0 行，不广播。
	markRunningNodesFailed(run.ID, "已取消")
	require.Empty(t, *frames)

	*frames = nil
	resetRunningNodesPending(run.ID)
	require.Empty(t, *frames)

	// 真的改到了才广播。
	_, err = writeExec(`UPDATE workflow_run_nodes SET status = 'running' WHERE id = ?`, row.ID)
	require.NoError(t, err)
	*frames = nil
	markRunningNodesFailed(run.ID, "已取消")
	require.Equal(t, []string{run.ID}, runIDsOf(*frames))
}
