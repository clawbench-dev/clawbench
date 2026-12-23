package service_test

import (
	"testing"

	"clawbench/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 归档 / 删除 / 硬删一条会话时，都要通知工作流插件结束对应的运行。
// 否则运行会话已经看不到，那条运行却还是非终态——它的工作流画布永远
// 只读，再也编不了。
func TestSessionArchiveDelete_NotifiesWorkflowRunHook(t *testing.T) {
	setupDB(t)

	old := service.WorkflowRunCancelHook
	t.Cleanup(func() { service.WorkflowRunCancelHook = old })

	var seen []string
	service.WorkflowRunCancelHook = func(sessionID string) { seen = append(seen, sessionID) }

	archived := helperCreateSession(t, "/project", "claude", "归档")
	require.NoError(t, service.ArchiveSession("/project", "claude", archived))
	require.Equal(t, []string{archived}, seen, "归档会话要通知工作流")

	deleted := helperCreateSession(t, "/project", "claude", "删除")
	require.NoError(t, service.DeleteSession("/project", deleted))
	assert.Contains(t, seen, deleted, "软删会话要通知工作流")

	hard := helperCreateSession(t, "/project", "claude", "硬删")
	require.NoError(t, service.HardDeleteSession(hard))
	assert.Contains(t, seen, hard, "硬删会话要通知工作流")
}
