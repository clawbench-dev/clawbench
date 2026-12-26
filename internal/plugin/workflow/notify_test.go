package workflow

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// notify_test.go 验证「运行/节点状态落库后广播 workflow_run_update」这条链路
// 的接缝：用 runUpdateBroadcaster 换一个记录器，断言哪些写入会广播。

func captureRunUpdates(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := runUpdateBroadcaster
	runUpdateBroadcaster = func(runID string) { got = append(got, runID) }
	t.Cleanup(func() { runUpdateBroadcaster = old })
	return &got
}

func TestNotify_UpdateRunBroadcasts(t *testing.T) {
	useFixtureDB(t)
	got := captureRunUpdates(t)

	run := &Run{ID: "r_notify", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "s1"}
	require.NoError(t, insertRun(run))

	status := RunSucceeded
	require.NoError(t, updateRun(run.ID, runUpdate{Status: &status}))
	require.Contains(t, *got, run.ID)

	// 条件状态迁移：真的更新了一行才广播。
	*got = nil
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning}, RunFailed, runUpdate{})
	require.NoError(t, err)
	require.False(t, ok, "状态不匹配时不该更新")
	require.Empty(t, *got)

	ok, err = setRunStatusIf(run.ID, []RunStatus{RunSucceeded}, RunFailed, runUpdate{})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, *got)
}

func TestNotify_NodeStatusWritesBroadcast(t *testing.T) {
	useFixtureDB(t)
	got := captureRunUpdates(t)

	run := &Run{ID: "r_nodes", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "s1"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))

	*got = nil
	ok, err := writeBackNode(row.ID, row.ExecSeq, NodeSucceeded, "out", "", 1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, *got)

	// 写回被条件拦住（旧执行晚到）时不广播。
	*got = nil
	ok, err = writeBackNode(row.ID, row.ExecSeq, NodeFailed, "", "late", 2)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, *got)

	// 续跑、复位、取消收尾这几条节点写入同样广播。
	_, err = writeExec(`UPDATE workflow_run_nodes SET status = 'waiting_input' WHERE id = ?`, row.ID)
	require.NoError(t, err)
	*got = nil
	ok, err = resumeRunNode(row.ID, row.ExecSeq)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{run.ID}, *got)

	*got = nil
	markRunningNodesFailed(run.ID)
	resetRunningNodesPending(run.ID)
	require.Equal(t, []string{run.ID, run.ID}, *got)

	*got = nil
	require.NoError(t, resetNodesPending(run.ID, []string{"a"}, 0))
	require.Equal(t, []string{run.ID}, *got)
}

func TestNotify_PayloadShape(t *testing.T) {
	// 载荷带 run_id / workflow_id / session_id / status —— 前端按事件名
	// `workflow_run_update` 与 `run_id` 过滤（web/src/components/workflow/runUpdates.ts），
	// 字段名或事件名漂了前端就再也收不到。
	require.Equal(t, "workflow_run_update", WorkflowRunUpdateEvent)
	data := runUpdatePayload("r_shape", "wf", "sess_x", "running")
	b, err := json.Marshal(data)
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

func TestNotify_BroadcastReadsRunRow(t *testing.T) {
	// broadcastRunUpdate 用的是轻量查询（只取四个字段，不解析快照图）：验证它读
	// 得到刚写入的运行行，并且不存在的运行 id 不会 panic。
	useFixtureDB(t)
	run := &Run{ID: "r_read", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_y"}
	require.NoError(t, insertRun(run))

	var workflowID, sessionID, status string
	require.NoError(t, readDB().QueryRow(
		`SELECT workflow_id, session_id, status FROM workflow_runs WHERE id = ?`, run.ID,
	).Scan(&workflowID, &sessionID, &status))
	require.Equal(t, "wf", workflowID)
	require.Equal(t, "sess_y", sessionID)
	require.Equal(t, "running", status)

	// 不存在的 run id：查不到就返回，不 panic、不广播。
	got := captureRunUpdates(t)
	broadcastRunUpdate("missing-run")
	require.Empty(t, *got)
	// 空 id 直接返回。
	broadcastRunUpdate("")
	require.Empty(t, *got)
}
