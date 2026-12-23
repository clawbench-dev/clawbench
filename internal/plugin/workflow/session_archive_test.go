// 会话归档 / 删除 / 硬删后，对应的工作流运行必须被结束。
package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 一条运行会话被归档/删除后，它对应的未结束运行要落 cancelled——否则那条
// 运行永远停在 waiting_input 之类的非终态，画布「有未结束运行就只读」的
// 判断一直成立，流程再也编不了。别的会话的运行不受影响。
func TestCancelRunsForSession_StopsOnlyThatSessionsRuns(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := lineGraph("a").normalized()
	for _, tc := range []struct {
		id, session string
		status      RunStatus
	}{
		{"r_hidden", "sess_hidden", RunWaitingInput},
		{"r_other", "sess_other", RunWaitingInput},
		{"r_done", "sess_hidden", RunSucceeded},
	} {
		run := &Run{ID: tc.id, WorkflowID: "wf_arch", WorkflowName: "归档", Snapshot: g, Status: tc.status, TotalNodes: 1, SessionID: tc.session}
		require.NoError(t, insertRun(run))
	}

	cancelRunsForSession("sess_hidden")

	hidden, err := getRun("r_hidden")
	require.NoError(t, err)
	require.Equal(t, RunCancelled, hidden.Status, "被归档会话的未结束运行必须结束")

	other, err := getRun("r_other")
	require.NoError(t, err)
	require.Equal(t, RunWaitingInput, other.Status, "别的会话的运行不受影响")

	done, err := getRun("r_done")
	require.NoError(t, err)
	require.Equal(t, RunSucceeded, done.Status, "已结束的运行不受影响")

	// 空会话 id 是空操作，不能误伤任何运行。
	cancelRunsForSession("")
	other, _ = getRun("r_other")
	require.Equal(t, RunWaitingInput, other.Status)
}
