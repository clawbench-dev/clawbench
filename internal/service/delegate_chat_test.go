package service

import (
	"errors"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func TestDelegateDeliveryYieldsToUserAndPreservesTurn(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	send := func(id string) {
		t.Helper()
		require.NoError(t, EnqueueDelegateMessage(sid, "/proj", "claude", "claude", id, "report "+id))
	}
	// Even an idle lead may have a user's message committed before its wake.
	_, err := AddQueuedMessage("/proj", "claude", sid, "mine", nil, "mine", "")
	require.NoError(t, err)
	send("first")
	require.Len(t, *calls, 1)
	run := (*calls)[0]
	require.Equal(t, "mine", run.Message)
	send("second")
	require.Len(t, *calls, 1)
	require.NoError(t, run.RunCtx.Err())
	_, err = AddQueuedMessage("/proj", "claude", sid, "follow-up", nil, "user", "")
	require.NoError(t, err)
	pending, err := GetQueuedMessages(sid)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, "user", pending[0].QueueID)
	require.Equal(t, 3, GetQueuedCount(sid))
	for _, id := range []string{"user", "first", "second"} {
		row, msgID, ok, err := dequeueForRun(run.RunCtx, sid)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, id, row.QueueID)
		if id != "user" {
			var source, content string
			var injected int
			require.NoError(t, store.ReadDB().QueryRow("SELECT source,content,injected FROM chat_history WHERE id=?", msgID).Scan(&source, &content, &injected))
			require.Equal(t, "delegate", source)
			require.Equal(t, "report "+id, content)
			require.Zero(t, injected)
		}
	}
	require.Zero(t, GetQueuedCount(sid))
}

func TestDelegateDeliveryRespectsPause(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	setQueuePause(t, sid, true)
	require.NoError(t, EnqueueDelegateMessage(sid, "/proj", "claude", "claude", "id", "report"))
	require.Error(t, EnqueueDelegateMessage(sid, "/proj", "claude", "claude", "id", "duplicate"))
	require.Empty(t, *calls)
	setQueuePause(t, sid, false)
	require.True(t, EnsureConsumer(sid))
	require.Len(t, *calls, 1)
	require.Equal(t, "report", (*calls)[0].Message)
	require.Zero(t, GetQueuedCount(sid))
}

func setupMemberQueue(t *testing.T) (string, EnqueueStartConfig, *int) {
	t.Helper()
	lead, _ := setupPauseQueue(t)
	member := lead + "-member"
	insertReaperSession(t, store.UnsafeDBForTest(), member, 0)
	_, err := store.WriteExec("UPDATE chat_sessions SET group_id=?, session_type=? WHERE id=?", lead, store.SessionTypeDelegateMember, member)
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO delegate_members(session_id,lead_session_id,member_id) VALUES(?,?,'writer')", member, lead)
	require.NoError(t, err)

	count := 0
	old := WakeDelegateQueue
	WakeDelegateQueue = func() { count++ }
	t.Cleanup(func() {
		FinishSessionRun(member)
		WakeDelegateQueue = old
	})
	return lead, EnqueueStartConfig{
		SessionID: member, AgentID: "claude", BackendName: "claude", ProjectPath: "/proj",
		Message: "Please review", Files: []model.FileEntry{{Path: "/proj/file.go"}},
	}, &count
}

func TestMemberQueueKeepsAttachmentsAndChecksOwner(t *testing.T) {
	lead, cfg, wakes := setupMemberQueue(t)
	started, id, err := EnqueueAndMaybeStart(cfg)
	require.NoError(t, err)
	require.False(t, started)
	require.Zero(t, id)
	require.False(t, IsSessionRunning(cfg.SessionID))
	require.Equal(t, 1, *wakes)
	// The queue reaper can wake the scheduler, but cannot consume a member row itself.
	require.False(t, EnsureConsumer(cfg.SessionID))
	require.Equal(t, 2, *wakes)
	require.Zero(t, LastChatMessageID(cfg.SessionID))
	queued, err := GetQueuedMessages(cfg.SessionID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.NotEmpty(t, queued[0].QueueID)
	require.Equal(t, cfg.Message, queued[0].Text)
	require.Equal(t, cfg.Files, queued[0].Files)

	for _, mutate := range []func(*EnqueueStartConfig){
		func(c *EnqueueStartConfig) { c.AgentID = "another-agent" },
		func(c *EnqueueStartConfig) { c.ProjectPath = "/proj2" },
		func(c *EnqueueStartConfig) { c.BackendName = "another-backend" },
		func(c *EnqueueStartConfig) { c.QueueID = queued[0].QueueID },
	} {
		bad := cfg
		mutate(&bad)
		require.Error(t, enqueueMemberChat(bad))
	}
	setQueuePause(t, lead, true)
	require.Error(t, enqueueMemberChat(cfg))
	// The transactional guard must catch a pause racing the initial lookup.
	QueuePaused = func(string) bool { return false }
	require.Error(t, enqueueMemberChat(cfg))
	setQueuePause(t, lead, false)
	_, err = store.WriteExec("UPDATE chat_sessions SET deleted_at=CURRENT_TIMESTAMP WHERE id=?", lead)
	require.NoError(t, err)
	require.Error(t, enqueueMemberChat(cfg))
	require.Equal(t, 2, *wakes)
	require.Equal(t, 1, GetQueuedCount(cfg.SessionID))
	require.Zero(t, GetQueuedCount(lead))
}

func TestMemberChatPreparationFailureReleasesClaim(t *testing.T) {
	lead, cfg, _ := setupMemberQueue(t)
	require.NoError(t, enqueueMemberChat(cfg))
	require.False(t, EnsureConsumer(cfg.SessionID))
	owner, ok := TryClaimSessionRun(cfg.SessionID)
	require.True(t, ok)
	calls := 0
	RunMemberChat(owner, cfg.SessionID, cfg.ProjectPath, "", func() (string, string, string, string, error) {
		calls++
		return "", "", "", "", errors.New("member unavailable")
	})
	require.Equal(t, 1, calls)
	require.False(t, IsSessionRunning(cfg.SessionID))
	require.Zero(t, GetQueuedCount(cfg.SessionID))
	require.Positive(t, LastChatMessageID(cfg.SessionID))
	require.Zero(t, LastChatMessageID(lead))
}
