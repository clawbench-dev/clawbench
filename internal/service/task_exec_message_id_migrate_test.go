package service

import (
	"testing"

	dbmig "clawbench/internal/db"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertAssistantReply writes one finalized assistant message and returns its id.
func insertAssistantReply(t *testing.T, sessionID, content string) int64 {
	t.Helper()
	res, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES (1, 'assistant', ?, ?, 'claude')",
		content, sessionID,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func insertExecution(t *testing.T, sessionID string, messageID int64) int64 {
	t.Helper()
	res, err := store.WriteExec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, message_id) VALUES (1, ?, 'auto', 'completed', ?)",
		sessionID, messageID,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func TestMigrateTaskExecutionMessageIDs_BackfillsOnlyTheUnambiguousCase(t *testing.T) {
	setupSchedulerExecDB(t)

	// One reply, one execution: the run can only have produced that reply.
	soloReply := insertAssistantReply(t, "s-solo", `{"blocks":[{"type":"text","text":"唯一的结论"}]}`)
	soloExec := insertExecution(t, "s-solo", 0)

	// Two replies in one session: cannot be resolved without guessing.
	insertAssistantReply(t, "s-multi", `{"blocks":[{"type":"text","text":"第一次"}]}`)
	insertAssistantReply(t, "s-multi", `{"blocks":[{"type":"text","text":"第二次"}]}`)
	multiExec := insertExecution(t, "s-multi", 0)

	// One reply but two executions: also ambiguous.
	insertAssistantReply(t, "s-twoexec", `{"blocks":[{"type":"text","text":"回复"}]}`)
	twoExecA := insertExecution(t, "s-twoexec", 0)
	twoExecB := insertExecution(t, "s-twoexec", 0)

	// One reply, but it produced nothing: pinning it would recreate the very
	// "no text output" row this migration exists to fix.
	insertAssistantReply(t, "s-empty", `{"blocks":[]}`)
	emptyExec := insertExecution(t, "s-empty", 0)

	// Already pinned: must not be touched.
	keptReply := insertAssistantReply(t, "s-pinned", `{"blocks":[{"type":"text","text":"旧结论"}]}`)
	keptExec := insertExecution(t, "s-pinned", keptReply)

	// A script-gated run has no session at all and must be skipped.
	noSessionExec := insertExecution(t, "", 0)

	assert.True(t, dbmig.MigrateTaskExecutionMessageIDs())

	assert.Equal(t, soloReply, pinnedMessageIDOf(t, soloExec), "the only reply of the only run must be pinned")
	assert.Zero(t, pinnedMessageIDOf(t, multiExec), "a session with several replies must stay unresolved")
	assert.Zero(t, pinnedMessageIDOf(t, twoExecA), "several runs on one reply must stay unresolved")
	assert.Zero(t, pinnedMessageIDOf(t, twoExecB))
	assert.Zero(t, pinnedMessageIDOf(t, emptyExec), "an empty reply is not a reply")
	assert.Equal(t, keptReply, pinnedMessageIDOf(t, keptExec), "an existing pin must survive")
	assert.Zero(t, pinnedMessageIDOf(t, noSessionExec))
}

// Re-running must be a no-op: every converted row leaves the candidate set, and
// a row that is still ambiguous must not drift into a guess on a later start.
func TestMigrateTaskExecutionMessageIDs_IsIdempotent(t *testing.T) {
	setupSchedulerExecDB(t)

	reply := insertAssistantReply(t, "s-again", `{"blocks":[{"type":"text","text":"结论"}]}`)
	execID := insertExecution(t, "s-again", 0)

	require.True(t, dbmig.MigrateTaskExecutionMessageIDs())
	assert.Equal(t, reply, pinnedMessageIDOf(t, execID))

	// A second reply arrives afterwards. The row is already pinned, so the
	// migration must leave it alone even though the session is now ambiguous.
	insertAssistantReply(t, "s-again", `{"blocks":[{"type":"text","text":"后来的"}]}`)
	require.True(t, dbmig.MigrateTaskExecutionMessageIDs())
	assert.Equal(t, reply, pinnedMessageIDOf(t, execID))
}

// Content that is not JSON still counts as a reply: the user can see it, so the
// migration must pin it rather than treat the row as empty. An empty string is
// the only "nothing to show" case.
func TestMessageContentHasBlocks(t *testing.T) {
	assert.True(t, dbmig.MessageContentHasBlocksForTest(`{"blocks":[{"type":"text","text":"结论"}]}`))
	assert.False(t, dbmig.MessageContentHasBlocksForTest(`{"blocks":[]}`))
	assert.True(t, dbmig.MessageContentHasBlocksForTest("不是 JSON 的历史内容"),
		"unparseable content is still a visible reply")
	assert.False(t, dbmig.MessageContentHasBlocksForTest(""))
}
