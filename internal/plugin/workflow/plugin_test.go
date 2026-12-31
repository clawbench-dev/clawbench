package workflow

import (
	"sync"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/plugins"

	"github.com/stretchr/testify/require"
)

// 服务重启恢复必须挂在插件的 Start 钩子上。
//
// 曾经整个仓库里没有任何地方调 PrepareStartup：重启后 running 的运行和节点
// 永远停在 running，既不会自己续跑，界面也给不出「继续」按钮（wait_reason
// 也没写成 restart）。这条用例钉住「注册出来的插件带 Start，Start 真的把
// running 收成 paused + restart」。
func TestRegister_StartRecoversRunningRuns(t *testing.T) {
	useFixtureDB(t)
	plugins.Reset()
	t.Cleanup(plugins.Reset)
	// startupOnce 保证进程内只跑一次；重置后这条用例才能真正执行一次。
	startupOnce = sync.Once{}

	Register()
	p := plugins.Lookup("workflow")
	require.NotNil(t, p)
	require.NotNil(t, p.Start, "workflow 插件必须声明 Start（调 PrepareStartup），否则重启后 running 永远卡住")

	run := &Run{ID: "r_plugin_restart", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "s_restart_plugin"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "ns_a"}))

	p.Start(model.Config{})

	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonRestart, got.WaitReason)
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonRestart, row.Error)
}
