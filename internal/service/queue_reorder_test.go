package service_test

import (
	"errors"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedQueue enqueues three plain messages (first/second/third) into a fresh
// session and returns the session id.
func seedQueue(t *testing.T) string {
	t.Helper()
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Queue Reorder")
	for _, m := range []struct{ id, text string }{
		{"q-1", "first"},
		{"q-2", "second"},
		{"q-3", "third"},
	} {
		_, err := service.AddQueuedMessage("/project", "claude", sid, m.text, nil, m.id, "")
		require.NoError(t, err)
	}
	return sid
}

// TestReorderQueuedMessages_ChangesDrainOrder pins the whole point of the
// feature: after a drag, the message the user put first is the one the drain
// loop claims first. Both the API's read path and the claim path must agree —
// they are separate queries, and a reorder that only fixed one of them would
// show the new order while still sending the old one.
func TestReorderQueuedMessages_ChangesDrainOrder(t *testing.T) {
	sid := seedQueue(t)

	require.NoError(t, service.ReorderQueuedMessages(sid, []string{"q-3", "q-1", "q-2"}))
	assert.Equal(t, []string{"third", "first", "second"}, queuedTexts(t, sid))

	row, _, ok, err := service.ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "q-3", row.QueueID, "the drag must decide which message runs next, not the row id")
	assert.Equal(t, "third", row.Content)

	// The rest keep their new relative order.
	assert.Equal(t, []string{"first", "second"}, queuedTexts(t, sid))
}

// TestReorderQueuedMessages_KeepsEveryOtherField: reordering is a pure move.
// Ids, text, attachments and creation stamps must survive, or a drag would
// silently rewrite the messages it moved.
func TestReorderQueuedMessages_KeepsEveryOtherField(t *testing.T) {
	sid := seedQueue(t)

	before := queueEntryByID(t, sid, "q-2")
	require.NotNil(t, before)

	require.NoError(t, service.ReorderQueuedMessages(sid, []string{"q-2", "q-3", "q-1"}))

	after := queueEntryByID(t, sid, "q-2")
	require.NotNil(t, after)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, before.Text, after.Text)
	assert.Equal(t, before.CreatedAt, after.CreatedAt)
}

// TestReorderQueuedMessages_RejectsStaleLists: the request must describe the
// WHOLE queue. A partial or padded list means the client's view is stale
// (another device enqueued, or a message was drained mid-drag); applying it
// would pin the wrong message to the next turn, so it must be refused whole
// and leave the stored order untouched.
func TestReorderQueuedMessages_RejectsStaleLists(t *testing.T) {
	cases := []struct {
		name  string
		order []string
	}{
		{"missing one", []string{"q-2", "q-1"}},
		{"extra unknown id", []string{"q-1", "q-2", "q-3", "q-ghost"}},
		{"duplicate instead of member", []string{"q-1", "q-1", "q-2"}},
		{"empty", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid := seedQueue(t)

			err := service.ReorderQueuedMessages(sid, tc.order)
			require.Error(t, err)
			assert.True(t, errors.Is(err, service.ErrQueueOrderMismatch),
				"a stale order must be reported as a mismatch, got %v", err)

			assert.Equal(t, []string{"first", "second", "third"}, queuedTexts(t, sid),
				"a rejected reorder must not partially apply")
		})
	}
}

// TestReorderQueuedMessages_NewEnqueueGoesLast: after a drag the next message
// the user sends must still queue behind everything, not jump to the front
// (which is what a naive "default 0" ordering would do).
func TestReorderQueuedMessages_NewEnqueueGoesLast(t *testing.T) {
	sid := seedQueue(t)
	require.NoError(t, service.ReorderQueuedMessages(sid, []string{"q-3", "q-1", "q-2"}))

	_, err := service.AddQueuedMessage("/project", "claude", sid, "fourth", nil, "q-4", "")
	require.NoError(t, err)

	assert.Equal(t, []string{"third", "first", "second", "fourth"}, queuedTexts(t, sid))
}

// TestReorderQueuedMessages_EmptyQueueIsANoOp: an empty queue has nothing to
// reorder. It must not error (the client can race a drain) and must stay empty.
func TestReorderQueuedMessages_EmptyQueueIsANoOp(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Queue Reorder Empty")

	require.NoError(t, service.ReorderQueuedMessages(sid, nil))
	msgs, err := service.GetQueuedMessages(sid)
	require.NoError(t, err)
	assert.Empty(t, msgs)
}
