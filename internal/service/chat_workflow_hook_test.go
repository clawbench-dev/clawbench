package service_test

import (
	"testing"
	"time"

	"clawbench/internal/service"
	"clawbench/internal/store"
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

// The real hook cancels the run through store.WriteExec, which takes the same
// global write mutex the delete transaction holds. writeMu is a non-reentrant
// Mutex, so a hook called before the unlock deadlocks the whole process: every
// later write (chat messages included) blocks forever with no error and no CPU.
// This test runs the delete with a DB-writing hook and fails instead of hanging.
func TestSessionArchiveDelete_HookMayWriteDBWithoutDeadlock(t *testing.T) {
	setupDB(t)

	old := service.WorkflowRunCancelHook
	t.Cleanup(func() { service.WorkflowRunCancelHook = old })

	hookDone := make(chan string, 4)
	service.WorkflowRunCancelHook = func(sessionID string) {
		// Stands in for CancelRun's setRunStatusIf -> store.WriteExec.
		_, _ = store.WriteExec("UPDATE chat_sessions SET pinned = 1 WHERE id = ?", sessionID)
		hookDone <- sessionID
	}

	deleted := helperCreateSession(t, "/project", "claude", "删除")
	hard := helperCreateSession(t, "/project", "claude", "硬删")
	archived := helperCreateSession(t, "/project", "claude", "归档")

	done := make(chan error, 1)
	go func() {
		if err := service.DeleteSession("/project", deleted); err != nil {
			done <- err
			return
		}
		if err := service.HardDeleteSession(hard); err != nil {
			done <- err
			return
		}
		done <- service.ArchiveSession("/project", "claude", archived)
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("delete/archive deadlocked with a DB-writing workflow hook: writeMu was held while the hook ran")
	}
	for i, want := range []string{deleted, hard, archived} {
		select {
		case got := <-hookDone:
			assert.Equal(t, want, got, "hook call #%d", i)
		case <-time.After(time.Second):
			t.Fatalf("hook was not called for %s", want)
		}
	}
}

// 工作流节点会话里的提问卡答案不能当普通聊天消息发出去——那会另起一轮对话，
// 而工作流运行永远停在「等你回答」。必须交给工作流钩子续跑。
func TestEnqueueCardAnswerMessage_RoutesToWorkflowHook(t *testing.T) {
	setupDB(t)

	old := service.WorkflowCardAnswerHook
	t.Cleanup(func() { service.WorkflowCardAnswerHook = old })

	var gotSession, gotContent string
	service.WorkflowCardAnswerHook = func(sessionID, content string) bool {
		gotSession, gotContent = sessionID, content
		return true
	}

	sid := helperCreateSession(t, "/project", "claude", "节点会话")
	require.NoError(t, service.EnqueueCardAnswerMessage(sid, "**1. 问题**\nAnswer: 答案"))

	require.Equal(t, sid, gotSession)
	require.Equal(t, "**1. 问题**\nAnswer: 答案", gotContent)
	// 被钩子接管后不能再按普通消息落库。
	msgs, err := store.GetMessagesBySessionIDRaw(sid)
	require.NoError(t, err)
	require.Empty(t, msgs)
}
