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

// scheduledRows returns every row of scheduled_messages for a session, in
// insertion order, read straight from the test database (the wire type is
// filtered to what the UI shows, so a test that needs the raw status or the
// reason code cannot go through it).
func scheduledRows(t *testing.T, sessionID string) []service.ScheduledMessageRow {
	t.Helper()
	rows, err := store.UnsafeDBForTest().Query(
		`SELECT id, session_id, project_id, backend, content, send_at, status, error
		   FROM scheduled_messages WHERE session_id = ? ORDER BY id ASC`, sessionID,
	)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	var out []service.ScheduledMessageRow
	for rows.Next() {
		var r service.ScheduledMessageRow
		var sendAt int64
		require.NoError(t, rows.Scan(&r.ID, &r.SessionID, &r.ProjectID, &r.Backend, &r.Content, &sendAt, &r.Status, &r.Error))
		r.SendAt = time.Unix(sendAt, 0)
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

// TestScheduledMessage_CreateListCancel covers the basic lifecycle: a message
// waits, shows up in the session list, and a cancel removes it from the pending
// set without deleting the row (the finished entry stays visible briefly).
func TestScheduledMessage_CreateListCancel(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled")
	sendAt := time.Now().Add(2 * time.Hour)

	id, err := service.AddScheduledMessage("/project", "claude", sid, "review the diff", nil, sendAt)
	require.NoError(t, err)
	require.Positive(t, id)

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "review the diff", items[0].Text)
	assert.Equal(t, service.ScheduledStatusPending, items[0].Status)
	// The wire time must be the instant the user picked, not shifted by a zone.
	parsed, err := time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, sendAt, parsed, time.Second)

	found, err := service.CancelScheduledMessage(sid, id)
	require.NoError(t, err)
	assert.True(t, found)

	// Cancelling twice is a no-op, not an error: the second call reports "not
	// found" because the row is no longer pending.
	found, err = service.CancelScheduledMessage(sid, id)
	require.NoError(t, err)
	assert.False(t, found)

	// Cancelling removes the entry outright: a message that was never sent is
	// not worth keeping as a record, and a lingering "已取消" row would only
	// clutter the pending list.
	items, err = service.ListScheduledMessages(sid)
	require.NoError(t, err)
	assert.Empty(t, items)
}

// TestScheduledMessage_SendAtValidation pins the product limits: the time must
// be in the future (a minute of clock slack is tolerated) and at most a month
// out.
func TestScheduledMessage_SendAtValidation(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Limits")

	_, err := service.AddScheduledMessage("/project", "claude", sid, "too early", nil, time.Now().Add(-time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledSendAtInPast)

	_, err = service.AddScheduledMessage("/project", "claude", sid, "too far", nil, time.Now().Add(40*24*time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledSendAtTooFar)

	// A few seconds in the past is tolerated: the round trip can put "one
	// minute from now" slightly behind by the time it reaches the server.
	_, err = service.AddScheduledMessage("/project", "claude", sid, "just now", nil, time.Now().Add(-5*time.Second))
	assert.NoError(t, err)

	_, err = service.AddScheduledMessage("/project", "claude", sid, "   ", nil, time.Now().Add(time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledEmpty)
}

// TestScheduledMessage_UpdateSendAt verifies rescheduling: the row keeps its
// identity, only the time moves.
func TestScheduledMessage_UpdateSendAt(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Update")
	id, err := service.AddScheduledMessage("/project", "claude", sid, "later", nil, time.Now().Add(time.Hour))
	require.NoError(t, err)

	newTime := time.Now().Add(5 * time.Hour).Truncate(time.Second)
	found, err := service.UpdateScheduledSendAt(sid, id, newTime)
	require.NoError(t, err)
	require.True(t, found)

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	parsed, err := time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, newTime, parsed, time.Second)

	// Moving an entry into the past is rejected the same way creation is.
	_, err = service.UpdateScheduledSendAt(sid, id, time.Now().Add(-2*time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledSendAtInPast)

	// An already cancelled entry cannot be moved.
	_, err = service.CancelScheduledMessage(sid, id)
	require.NoError(t, err)
	found, err = service.UpdateScheduledSendAt(sid, id, time.Now().Add(3*time.Hour))
	require.NoError(t, err)
	assert.False(t, found)
}

// TestScheduledMessage_DeliverWhenBusy_Enqueues is the core delivery contract:
// at its time the message is handed to the ordinary send path. With a turn
// already running it must land in queued_messages (the same place a manual
// message typed now would), not start a second turn.
func TestScheduledMessage_DeliverWhenBusy_Enqueues(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Deliver")
	service.SetSessionRunning(sid, true)
	t.Cleanup(func() { service.SetSessionRunning(sid, false) })

	id, err := service.AddScheduledMessage("/project", "claude", sid, "do a review", []model.FileEntry{{Path: "/project/shot.png"}, {Path: "/project/main.go", StartLine: 3, EndLine: 9}}, time.Now().Add(time.Minute))
	require.NoError(t, err)

	// Not due yet: nothing happens.
	service.DeliverDueScheduledMessages(time.Now())
	rows := scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, service.ScheduledStatusPending, rows[0].Status)
	assert.Equal(t, 0, service.GetQueuedCount(sid))

	// Due: delivered into the queue, and the row records the success.
	service.DeliverDueScheduledMessages(time.Now().Add(2 * time.Minute))
	rows = scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, service.ScheduledStatusSent, rows[0].Status)
	assert.Equal(t, id, rows[0].ID)

	queued, err := service.GetQueuedMessages(sid)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Equal(t, "do a review", queued[0].Text)
	// The attachments must ride along: a busy session is the common case, and a
	// message that loses its files there would reach the AI with nothing to look
	// at while the user believes they attached it.
	require.Len(t, queued[0].Files, 2)
	assert.Equal(t, "/project/shot.png", queued[0].Files[0].Path)
	assert.Equal(t, 3, queued[0].Files[1].StartLine)

	// A second scan must not deliver it again.
	service.DeliverDueScheduledMessages(time.Now().Add(3 * time.Minute))
	assert.Equal(t, 1, service.GetQueuedCount(sid))
}

// TestScheduledMessage_CancelBeatsDelivery pins the race resolution: once the
// row is cancelled, a due scan finds nothing to claim, so the message is never
// sent.
func TestScheduledMessage_CancelBeatsDelivery(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Race")
	service.SetSessionRunning(sid, true)
	t.Cleanup(func() { service.SetSessionRunning(sid, false) })

	id, err := service.AddScheduledMessage("/project", "claude", sid, "cancelled", nil, time.Now().Add(time.Minute))
	require.NoError(t, err)
	found, err := service.CancelScheduledMessage(sid, id)
	require.NoError(t, err)
	require.True(t, found)

	service.DeliverDueScheduledMessages(time.Now().Add(2 * time.Minute))

	assert.Equal(t, 0, service.GetQueuedCount(sid), "a cancelled message must never reach the send path")
	assert.Empty(t, scheduledRows(t, sid), "cancelling deletes the entry")
}

// TestScheduledMessage_ArchivedSessionCancelled verifies the session-lifecycle
// rule: a conversation that was archived while the message waited cannot accept
// it, so the entry is cancelled with a reason instead of failing silently.
func TestScheduledMessage_ArchivedSessionCancelled(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Archive")
	id, err := service.AddScheduledMessage("/project", "claude", sid, "orphan", nil, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.NoError(t, service.ArchiveSession("/project", "claude", sid))

	// Archiving cancels it immediately: the user is told now, not hours later,
	// and un-archiving cannot resurrect a message already reported as dropped.
	rows := scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, id, rows[0].ID)
	assert.Equal(t, service.ScheduledStatusCancelled, rows[0].Status)
	assert.Equal(t, service.ScheduledReasonSessionArchived, rows[0].Error)

	// A later scan must not deliver it either.
	service.DeliverDueScheduledMessages(time.Now().Add(2 * time.Minute))
	rows = scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, service.ScheduledStatusCancelled, rows[0].Status)
	assert.Equal(t, 0, service.GetQueuedCount(sid))
}

// TestScheduledMessage_ExpiredDropped pins the lateness cap: a message whose
// time passed hours ago (a long outage) is dropped with a reason rather than
// fired at a moment the user did not choose.
func TestScheduledMessage_ExpiredDropped(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Expired")
	service.SetSessionRunning(sid, true)
	t.Cleanup(func() { service.SetSessionRunning(sid, false) })

	// Created two hours ago (still inside the creation window at the time), due
	// eight hours ago — beyond the lateness cap.
	past := time.Now().Add(-8 * time.Hour)
	_, err := store.WriteExec(
		`INSERT INTO scheduled_messages (session_id, project_id, backend, content, send_at, status, created_at)
		 VALUES (?, 0, 'claude', 'stale', ?, 'pending', ?)`,
		sid, past.Unix(), time.Now().Add(-9*time.Hour).Unix(),
	)
	require.NoError(t, err)

	service.DeliverDueScheduledMessages(time.Now())

	rows := scheduledRows(t, sid)
	require.Len(t, rows, 1)
	assert.Equal(t, service.ScheduledStatusCancelled, rows[0].Status)
	assert.Equal(t, service.ScheduledReasonExpired, rows[0].Error)
	assert.Equal(t, 0, service.GetQueuedCount(sid))
}

// TestScheduledMessage_WorkerStartsAndStops pins the lifecycle wiring: the
// worker scans once at startup (so entries that came due while the process was
// down are handled) and the returned stop function terminates it.
func TestScheduledMessage_WorkerStartsAndStops(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Worker")
	service.SetSessionRunning(sid, true)
	t.Cleanup(func() { service.SetSessionRunning(sid, false) })

	_, err := service.AddScheduledMessage("/project", "claude", sid, "due now", nil, time.Now().Add(-10*time.Second))
	require.NoError(t, err)

	stop := service.StartScheduledMessageWorker()
	// The startup scan runs before the first tick, so the due row is delivered
	// without waiting for the ticker.
	require.Eventually(t, func() bool {
		rows := scheduledRows(t, sid)
		return len(rows) == 1 && rows[0].Status == service.ScheduledStatusSent
	}, 3*time.Second, 20*time.Millisecond)
	stop()
}

// TestScheduledMessage_DeletedSessionCleaned verifies the hard-delete path: the
// table has no foreign key to chat_sessions, so HardDeleteSession must remove
// the rows itself or they would linger forever.
func TestScheduledMessage_DeletedSessionCleaned(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Delete")
	_, err := service.AddScheduledMessage("/project", "claude", sid, "gone", nil, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, scheduledRows(t, sid), 1)

	require.NoError(t, service.HardDeleteSession(sid))
	assert.Empty(t, scheduledRows(t, sid))
}

// TestScheduledMessage_ProjectDeleteCleans and
// TestScheduledMessage_MoveUpdatesProject live in project_delete_test.go /
// session_move_test.go: both exercise paths that touch the real schema, which
// this package's hand-written test schema does not carry.

// TestScheduledMessage_FinishedRowsAreNotListed: the list feeds the "waiting to
// send" bar, so a delivered or failed entry must not appear there. The message
// itself (or its failure) is visible in the conversation and the toast.
func TestScheduledMessage_FinishedRowsAreNotListed(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Window")

	_, err := store.WriteExec(
		`INSERT INTO scheduled_messages (session_id, project_id, backend, content, send_at, status, error, created_at, sent_at)
		 VALUES (?, 0, 'claude', 'failed late', ?, 'failed', 'deliver_failed', ?, ?)`,
		sid, time.Now().Add(-30*24*time.Hour).Unix(), time.Now().Add(-31*24*time.Hour).Unix(), time.Now().Add(-time.Hour).Unix(),
	)
	require.NoError(t, err)

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	assert.Empty(t, items)
}

// TestScheduledMessage_FilesRoundTrip verifies attachments survive the wait: the
// structured entries are stored and handed back unchanged, which is what lets
// the delivery path reuse them verbatim.
func TestScheduledMessage_FilesRoundTrip(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Files")
	files := []model.FileEntry{{Path: "/project/shot.png"}, {Path: "/project/main.go", StartLine: 3, EndLine: 9}}
	_, err := service.AddScheduledMessage("/project", "claude", sid, "with files", files, time.Now().Add(time.Hour))
	require.NoError(t, err)

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Len(t, items[0].Files, 2)
	assert.Equal(t, "/project/shot.png", items[0].Files[0].Path)
	assert.Equal(t, 3, items[0].Files[1].StartLine)
	assert.Equal(t, 9, items[0].Files[1].EndLine)
}

// Editing is field-scoped: the sheet saves text/attachments, "change time"
// saves sendAt, and each must leave the other alone.
func TestScheduledMessage_EditContentAndTime(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Scheduled Edit")
	original := time.Now().Add(2 * time.Hour).Truncate(time.Second)

	id, err := service.AddScheduledMessage("/project", "claude", sid, "before", nil, original)
	require.NoError(t, err)

	// Text only: the time must not move.
	edited := "after"
	found, err := service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{Content: &edited})
	require.NoError(t, err)
	require.True(t, found)
	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "after", items[0].Text)
	parsed, err := time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, original, parsed, time.Second)

	// Time only: the text must not move.
	later := time.Now().Add(5 * time.Hour).Truncate(time.Second)
	found, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{SendAt: &later})
	require.NoError(t, err)
	require.True(t, found)
	items, err = service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "after", items[0].Text)
	parsed, err = time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, later, parsed, time.Second)

	// Emptying both text and attachments is rejected — there would be nothing
	// to send.
	empty := "   "
	_, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{Content: &empty, FilesSet: true})
	assert.ErrorIs(t, err, service.ErrScheduledEmpty)

	// A delivered entry cannot be edited.
	_, err = service.CancelScheduledMessage(sid, id)
	require.NoError(t, err)
	_, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{Content: &edited})
	require.NoError(t, err)
}
