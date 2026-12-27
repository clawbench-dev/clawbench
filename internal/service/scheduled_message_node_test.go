package service_test

import (
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 定时投给节点会话的消息：到点时那次节点执行已经结束，这条消息要落成
// 「已取消 + 原因 node_execution_ended」，不能一律记成已发送再静默丢掉。
//
// 以前 deliverScheduledMessage 把 hook 丢进 goroutine、紧接着无条件记 sent，
// 插件返回的取消原因只进了一条 slog.Warn —— 库里的状态与界面看到的都是错的。
func TestScheduledMessage_NodeSessionDeliveryHonoursCancelReason(t *testing.T) {
	setupDB(t)
	project := "/project"
	sid := "sess-node-sched"
	insertSessionWithTypeAndTime(t, project, sid, "流程 · 步骤", store.SessionTypeWorkflowNode, "2026-01-01 00:00:00", false)

	orig := service.WorkflowNodeSessionChatHook
	t.Cleanup(func() { service.WorkflowNodeSessionChatHook = orig })

	// 插件侧同步判定：那次执行已结束 → 返回取消原因。
	service.SetWorkflowNodeSessionChatHook(func(sessionID, content string, _ []model.FileEntry) string {
		return service.ScheduledReasonNodeExecutionEnded
	})

	id, err := service.AddScheduledMessage(project, "claude", sid, "到点了", nil, time.Now().Add(-10*time.Second))
	require.NoError(t, err)

	service.DeliverDueScheduledMessages(time.Now())

	rows := scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, id, rows[0].ID)
	assert.Equal(t, service.ScheduledStatusCancelled, rows[0].Status, "判定为取消就必须落 cancelled，不能记成已发送")
	assert.Equal(t, service.ScheduledReasonNodeExecutionEnded, rows[0].Error)
}

// 反过来：钩子判定「这次执行还在」时，消息照常记成已发送。
func TestScheduledMessage_NodeSessionDeliverySentWhenAccepted(t *testing.T) {
	setupDB(t)
	project := "/project"
	sid := "sess-node-sched-ok"
	insertSessionWithTypeAndTime(t, project, sid, "流程 · 步骤", store.SessionTypeWorkflowNode, "2026-01-01 00:00:00", false)

	orig := service.WorkflowNodeSessionChatHook
	t.Cleanup(func() { service.WorkflowNodeSessionChatHook = orig })
	service.SetWorkflowNodeSessionChatHook(func(sessionID, content string, _ []model.FileEntry) string {
		return ""
	})

	id, err := service.AddScheduledMessage(project, "claude", sid, "到点了", nil, time.Now().Add(-10*time.Second))
	require.NoError(t, err)

	service.DeliverDueScheduledMessages(time.Now())

	rows := scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, id, rows[0].ID)
	assert.Equal(t, service.ScheduledStatusSent, rows[0].Status)
	assert.Equal(t, "", rows[0].Error)
}
