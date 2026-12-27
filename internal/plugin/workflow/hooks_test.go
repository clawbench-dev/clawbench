package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 提问卡的答案必须认到「这条节点会话正卡在哪一次执行」，否则只能落回普通聊天。
func TestFindWaitingNodeForSession(t *testing.T) {
	db := useFixtureDB(t)

	run := &Run{ID: "r1", WorkflowID: "wf", Status: RunWaitingInput, TotalNodes: 1}
	require.NoError(t, insertRun(run))
	row := &RunNode{
		ID: "rn1", RunID: "r1", NodeID: "n1", NodeName: "澄清",
		ExecSeq: 0, Status: NodeWaitingInput, SessionID: "node-sess",
	}
	require.NoError(t, insertRunNode(row))

	runID, nodeID, ok := findWaitingNodeForSession("node-sess")
	require.True(t, ok)
	require.Equal(t, "r1", runID)
	require.Equal(t, "n1", nodeID)

	_, _, ok = findWaitingNodeForSession("other-sess")
	require.False(t, ok, "别的会话不该被接管")

	// 节点不再等待（运行已往下走）时，旧卡片不能把运行拽回等待态。
	_, err := db.Exec(`UPDATE workflow_run_nodes SET status = 'succeeded' WHERE id = 'rn1'`)
	require.NoError(t, err)
	_, _, ok = findWaitingNodeForSession("node-sess")
	require.False(t, ok)
}
