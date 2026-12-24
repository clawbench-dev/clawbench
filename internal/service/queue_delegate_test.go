package service_test

import (
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/require"
)

func TestQueueDelegateLeavesTitleForFirstUserMessage(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Initial")
	checkTitle := func(want string) {
		t.Helper()
		title, err := service.GetSessionTitle(sid)
		require.NoError(t, err)
		require.Equal(t, want, title)
	}
	id, err := service.AddQueuedMessage("/project", "claude", sid, "report", nil, "internal", "fallback", "delegate")
	require.NoError(t, err)
	require.Positive(t, id)
	checkTitle("Initial")
	_, _, ok, err := service.ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.True(t, ok)
	checkTitle("Initial")
	_, err = service.AddQueuedMessage("/project", "claude", sid, "My request", nil, "user", "")
	require.NoError(t, err)
	checkTitle("My request")
}

func TestQueueDelegateForkPreservesSource(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sid, "assistant", "anchor", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage("/project", "claude", sid, "report", nil, "internal", "", "delegate")
	require.NoError(t, err)
	_, _, ok, err := service.ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = service.AddChatMessage("/project", "claude", sid, "user", "my input", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage("/project", "claude", sid, "waiting", nil, "pending", "", "delegate")
	require.NoError(t, err)

	fork, err := service.ForkSession(sid, "/project", "Fork", 0, "")
	require.NoError(t, err)
	history, err := service.GetChatHistory("/project", "claude", fork)
	require.NoError(t, err)
	require.Len(t, history, 3)
	require.Equal(t, "delegate", history[1].Source)
	require.Empty(t, history[2].Source)
	require.Zero(t, service.GetQueuedCount(fork))
	require.Equal(t, 1, service.GetQueuedCount(sid))
	res, err := service.TruncateSessionAfterMessage(fork, history[0].ID)
	require.NoError(t, err)
	require.Equal(t, "my input", res.RestoredText)
}

func TestQueueDelegateMixedOrderAndMerge(t *testing.T) {
	db := setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Mixed queue")
	for _, entry := range []struct{ id, source string }{
		{"result", "delegate"}, {"one", ""}, {"approval", "delegate"}, {"two", ""}, {"three", ""},
	} {
		_, err := service.AddQueuedMessage("/project", "claude", sid, entry.id, nil, entry.id, "", entry.source)
		require.NoError(t, err)
	}
	// Simulate a drag from an older client that exposed internal messages.
	_, err := db.Exec("UPDATE queued_messages SET sort_order=0 WHERE session_id=? AND queue_id='approval'", sid)
	require.NoError(t, err)
	require.Equal(t, 5, service.GetQueuedCount(sid))
	require.Equal(t, []string{"one", "two", "three"}, queuedTexts(t, sid))
	require.ErrorIs(t, service.ReorderQueuedMessages(sid, []string{"result", "three", "one", "two", "approval"}), service.ErrQueueOrderMismatch)
	require.NoError(t, service.ReorderQueuedMessages(sid, []string{"three", "two", "one"}))
	require.Equal(t, []string{"three", "two", "one"}, queuedTexts(t, sid))

	claim := func(id, source string) {
		t.Helper()
		row, msgID, ok, err := service.ClaimNextAndMaterialize(sid)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, id, row.QueueID)
		var stored string
		require.NoError(t, db.QueryRow("SELECT source FROM chat_history WHERE id=?", msgID).Scan(&stored))
		require.Equal(t, source, stored)
	}
	claim("three", "")
	merged, removed, ok, err := service.MergeQueuedMessages(sid, "merged")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"two", "one"}, removed)
	require.Equal(t, "two\n\none", merged.Content)
	_, _, ok, err = service.MergeQueuedMessages(sid, "")
	require.NoError(t, err)
	require.False(t, ok)
	claim("merged", "")
	require.Empty(t, queuedTexts(t, sid))
	claim("result", "delegate")
	claim("approval", "delegate")
	require.Zero(t, service.GetQueuedCount(sid))
}

func TestQueueDelegateProtectsSingleRow(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Private delivery")
	quote := model.FileEntry{Kind: "quote", ID: "quote", Text: "original", Note: "keep"}
	_, err := service.AddQueuedMessage("/project", "claude", sid, "same", []model.FileEntry{quote}, "private", "", "delegate")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage("/project", "claude", sid, "same", nil, "delegate-looking-id", "")
	require.NoError(t, err)
	_, found, err := service.GetQueuedMessage(sid, "private")
	require.NoError(t, err)
	require.False(t, found)
	_, found, err = service.UpdateQueuedMessage(sid, "private", "changed", []model.FileEntry{})
	require.NoError(t, err)
	require.False(t, found)
	_, err = service.UpdateQueuedMessageQuoteNote(sid, "private", "quote", "changed")
	require.ErrorIs(t, err, service.ErrChatQuoteNotFound)
	require.NoError(t, service.CancelQueuedMessage(sid, "private"))
	_, _, claimed, err := service.ClaimByQueueIDAndMaterialize(sid, "private", true)
	require.NoError(t, err)
	require.False(t, claimed)
	calls := stubInjector(t, ai.MidTurnInjectResult{Injected: true})
	ok, _, err := service.InjectQueuedMessage(sid, "private")
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, *calls)
	require.Zero(t, service.LastChatMessageID(sid))
	ok, _, err = service.InjectQueuedMessage(sid, "delegate-looking-id")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, *calls, 1)
	row, _, ok, err := service.ClaimByQueueIDAndMaterialize(sid, "private", false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "same", row.Content)
	require.Equal(t, "delegate", row.Source)
	require.Len(t, row.Files, 1)
	require.Equal(t, "keep", row.Files[0].Note)
}

func TestQueueDelegateSurvivesUserCleanup(t *testing.T) {
	for _, action := range []string{"stop", "clear", "rewind-queue", "rewind-history"} {
		t.Run(action, func(t *testing.T) {
			setupDB(t)
			sid := helperCreateSession(t, "/project", "claude", action)
			anchor, err := service.AddChatMessage("/project", "claude", sid, "assistant", "answer", nil, false, "")
			require.NoError(t, err)
			if action == "rewind-history" {
				_, err = service.AddQueuedMessage("/project", "claude", sid, "previous", nil, "previous", "", "delegate")
				require.NoError(t, err)
				_, _, ok, err := service.ClaimNextAndMaterialize(sid)
				require.NoError(t, err)
				require.True(t, ok)
			}
			_, err = service.AddQueuedMessage("/project", "claude", sid, "result", nil, "internal", "", "delegate")
			require.NoError(t, err)
			_, err = service.AddQueuedMessage("/project", "claude", sid, "draft", nil, "user", "")
			require.NoError(t, err)
			switch action {
			case "stop":
				service.RunDrainLoop(service.DrainConfig{
					SessionID: sid, MarkDoneAndSendFinal: func(ai.StreamEvent) {},
				}, service.DrainResult{CancelReason: "user"})
			case "clear":
				ids, err := service.ClearUserQueue(sid)
				require.NoError(t, err)
				require.Equal(t, []string{"user"}, ids)
			default:
				res, err := service.TruncateSessionAfterMessage(sid, anchor)
				require.NoError(t, err)
				require.Equal(t, "draft", res.RestoredText)
				require.EqualValues(t, 1, res.QueuedCount)
			}
			require.Empty(t, queuedTexts(t, sid))
			require.Equal(t, 1, service.GetQueuedCount(sid))
			row, _, ok, err := service.ClaimNextAndMaterialize(sid)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, "internal", row.QueueID)
		})
	}
}
