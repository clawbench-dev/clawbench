package service

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/dbschema"
	"clawbench/internal/plugin/delegate"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func setupPauseQueue(t *testing.T) (string, *[]LaunchConfig) {
	t.Helper()
	db := setupTestDBForSessionCommand(t)
	t.Cleanup(func() { _ = db.Close() })
	_, err := db.Exec(dbschema.DelegateDDL)
	require.NoError(t, err)
	sid := t.Name()
	insertReaperSession(t, db, sid, 0)
	_, err = db.Exec(`INSERT INTO delegate_sessions(session_id,group_id,group_name,snapshot_json) VALUES (?,'g','g','{}')`, sid)
	require.NoError(t, err)
	calls := stubConsumer(t)
	paused, launch := QueuePaused, launchSessionExecution
	QueuePaused, launchSessionExecution = delegate.Paused, launchConsumerExecution
	t.Cleanup(func() {
		FinishSessionRun(sid)
		GetAndClearCancelReason(sid)
		QueuePaused, launchSessionExecution = paused, launch
	})
	return sid, calls
}

func setQueuePause(t *testing.T, sid string, paused bool) {
	t.Helper()
	query := "DELETE FROM delegate_pauses WHERE lead_session_id=?"
	if paused {
		query = "INSERT INTO delegate_pauses(lead_session_id) VALUES(?)"
	}
	_, err := store.WriteExec(query, sid)
	require.NoError(t, err)
}

func TestDelegatePauseBlocksClaimsAndKeepsQueue(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	member := sid + "-member"
	insertReaperSession(t, store.UnsafeDBForTest(), member, 0)
	_, err := store.WriteExec("INSERT INTO delegate_members(session_id,lead_session_id,member_id) VALUES(?,?,'m')", member, sid)
	require.NoError(t, err)
	owner, ok := TryClaimSessionRun(sid)
	require.True(t, ok)
	id, err := AddQueuedMessage("/proj", "claude", sid, "result", nil, "result", "", "delegate")
	require.NoError(t, err)
	setQueuePause(t, sid, true)

	// The pause is committed, but the cancellation has not reached the owner.
	msg, err := AddClaimedUserMessage(owner, "/proj", "claude", sid, "late", nil, "")
	require.NoError(t, err)
	require.Zero(t, msg)
	_, _, ok, err = ClaimByIDAndMaterialize(sid, id)
	require.NoError(t, err)
	require.False(t, ok)
	_, _, ok, err = ClaimByQueueIDAndMaterialize(sid, "result", true)
	require.NoError(t, err)
	require.False(t, ok)
	_, _, ok, err = ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.False(t, ok)
	require.False(t, BeginSessionTurn(owner, sid))
	cfg := DrainConfig{SessionID: sid, Owner: owner, MarkDoneAndSendFinal: func(ai.StreamEvent) { t.Fatal("paused drain emitted a terminal event") }}
	drainHandleTerminal(cfg, DrainResult{CancelReason: cancelReasonUser})
	require.True(t, PauseSession(sid))
	require.ErrorIs(t, context.Cause(owner), errRunPaused)
	require.Empty(t, GetCancelReason(sid))
	require.False(t, TrySetSessionRunning(sid))
	_, ok = TryClaimSessionRun(member)
	require.False(t, ok)
	started, msg, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID: sid, ProjectPath: "/proj", BackendName: "claude", Message: "late", QueueID: "late",
	})
	require.NoError(t, err)
	require.False(t, started)
	require.Zero(t, msg)
	WakeSessionRunner(sid)
	require.False(t, EnsureConsumer(sid))
	reaper := QueueReaper{grace: -time.Minute, reapFn: func(string) bool { t.Fatal("reaper woke paused lead"); return false }}
	reaper.reap()
	require.Empty(t, *calls)
	ids, err := GetQueuedQueueIDs(sid)
	require.NoError(t, err)
	require.Equal(t, []string{"late"}, ids)
	require.Equal(t, 2, GetQueuedCount(sid), "pause also retains the hidden delivery")
	require.Zero(t, LastChatMessageID(sid))
}

func TestDelegatePauseOwnerlessClaimWithActiveRunner(t *testing.T) {
	sid, _ := setupPauseQueue(t)
	owner, ok := TryClaimSessionRun(sid)
	require.True(t, ok)
	_, err := AddQueuedMessage("/proj", "claude", sid, "pending", nil, "pending", "")
	require.NoError(t, err)

	row, msgID, ok, err := ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "pending", row.QueueID)
	require.Positive(t, msgID)
	require.Same(t, owner, runnerContext(sid))
}

func TestDelegatePauseFastResumeWaitsForOwner(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	old, ok := TryClaimSessionRun(sid)
	require.True(t, ok)
	require.True(t, BeginSessionTurn(old, sid))
	RegisterSessionTurnCancel(sid, func() {})
	for _, id := range []string{"first", "second"} {
		_, err := AddQueuedMessage("/proj", "claude", sid, id, nil, id, "")
		require.NoError(t, err)
	}
	setQueuePause(t, sid, true)
	require.True(t, PauseSession(sid))
	require.False(t, IsSessionRunning(sid))
	require.NotContains(t, GetRunningSessionIDs(), sid)
	require.Empty(t, CurrentTurnOwner(sid))
	setQueuePause(t, sid, false)
	require.False(t, EnsureConsumer(sid))
	require.False(t, EnsureConsumer(sid))
	require.Empty(t, *calls)
	require.Equal(t, 2, GetQueuedCount(sid))

	// A late executor unregister and terminal cleanup precede the handoff.
	UnregisterSessionTurnCancel(sid)
	cfg := DrainConfig{SessionID: sid, Owner: old}
	RunDrainLoop(cfg, DrainResult{CancelReason: cancelReasonUser})
	FinishClaimedSessionRun(old, sid)
	require.Len(t, *calls, 1)
	next := (*calls)[0]
	require.Equal(t, "first", next.QueueID)
	require.Positive(t, next.MessageID)
	require.Empty(t, GetCancelReason(sid))
	require.True(t, BeginSessionTurn(next.RunCtx, sid))
	turn := RegisterSessionTurnCancel(sid, func() {})
	RunDrainLoop(cfg, DrainResult{Err: "late failure"})
	require.True(t, retireClaimedRunner(old, sid))
	require.False(t, FinishClaimedSessionRun(old, sid))
	require.False(t, EnsureConsumer(sid))
	require.Len(t, *calls, 1)
	require.NoError(t, next.RunCtx.Err())
	require.Equal(t, TurnOwnerID(turn), CurrentTurnOwner(sid))
	ids, err := GetQueuedQueueIDs(sid)
	require.NoError(t, err)
	require.Equal(t, []string{"second"}, ids)
}

func TestDelegatePauseAgainBeforeOwnerExits(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	old, ok := TryClaimSessionRun(sid)
	require.True(t, ok)
	require.True(t, BeginSessionTurn(old, sid))
	_, err := AddQueuedMessage("/proj", "claude", sid, "pending", nil, "pending", "")
	require.NoError(t, err)
	setQueuePause(t, sid, true)
	PauseSession(sid)
	setQueuePause(t, sid, false)
	require.False(t, EnsureConsumer(sid))

	setQueuePause(t, sid, true)
	PauseSession(sid)
	FinishClaimedSessionRun(old, sid)
	require.Empty(t, *calls)
	require.False(t, IsSessionRunning(sid))
	require.Equal(t, 1, GetQueuedCount(sid))
	require.Zero(t, LastChatMessageID(sid))

	setQueuePause(t, sid, false)
	require.True(t, EnsureConsumer(sid))
	require.Len(t, *calls, 1)
	require.Equal(t, "pending", (*calls)[0].QueueID)
}

func TestDelegatePauseDuringDrainHook(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		name := "dequeue"
		if terminal {
			name = "clear"
		}
		t.Run(name, func(t *testing.T) {
			sid, calls := setupPauseQueue(t)
			old, ok := TryClaimSessionRun(sid)
			require.True(t, ok)
			var next context.Context
			hook := func(_ int, prev DrainResult) (DrainResult, bool) {
				setQueuePause(t, sid, true)
				PauseSession(sid)
				_, err := AddQueuedMessage("/proj", "claude", sid, "pending", nil, "pending", "")
				require.NoError(t, err)
				setQueuePause(t, sid, false)
				next, ok = TryClaimSessionRun(sid)
				require.True(t, ok)
				return prev, false
			}
			result := DrainResult{}
			if terminal {
				result = DrainResult{Err: "failed", AbnormalReason: abnormalNoTerminal}
			}
			RunDrainLoop(DrainConfig{
				SessionID: sid, Owner: old, AutoContinue: hook, CruiseContinue: hook,
				MarkDoneAndSendFinal: func(ai.StreamEvent) { t.Fatal("late terminal") },
				ExecuteRunWithMessage: func(int64, QueuedRow) DrainResult {
					t.Fatal("late dequeue")
					return DrainResult{}
				},
			}, result)
			require.NotNil(t, next)
			require.Same(t, next, runnerContext(sid))
			require.NoError(t, next.Err())
			require.Empty(t, *calls)
			require.Equal(t, 1, GetQueuedCount(sid))
		})
	}
}

func TestDelegatePauseOrdinaryStopStillDropsQueue(t *testing.T) {
	sid, calls := setupPauseQueue(t)
	owner, ok := TryClaimSessionRun(sid)
	require.True(t, ok)
	msgID, err := AddClaimedUserMessage(owner, "/proj", "claude", sid, "sending", nil, "")
	require.NoError(t, err)
	require.Positive(t, msgID)
	require.True(t, BeginSessionTurn(owner, sid))
	_, err = AddQueuedMessage("/proj", "claude", sid, "pending", nil, sid, "")
	require.NoError(t, err)
	waiter := make(chan DrainResult, 1)
	queuedWaiters.Store(sid, waiter)
	defer queuedWaiters.Delete(sid)
	require.True(t, CancelSession(sid))
	require.ErrorIs(t, context.Cause(owner), context.Canceled)
	require.Equal(t, 1, GetQueuedCount(sid))
	var event ai.StreamEvent
	RunDrainLoop(DrainConfig{
		SessionID: sid, Owner: owner, MarkDoneAndSendFinal: func(e ai.StreamEvent) { event = e },
	}, DrainResult{CancelReason: GetAndClearCancelReason(sid)})
	require.Equal(t, statusCancelled, event.Type)
	require.Zero(t, GetQueuedCount(sid))
	require.Len(t, waiter, 1)
	require.Equal(t, cancelReasonDropped, (<-waiter).CancelReason)
	require.Empty(t, *calls)
}
