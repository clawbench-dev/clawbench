package service

import (
	"testing"
	"time"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A project filter also shows the GLOBAL rows (project_id = 0), the same way the
// todo and knowledge-base lists read: a due-date reminder for a global todo
// would otherwise disappear from the notification center the moment the user
// picks a project. Both the list and the count must apply the same predicate —
// a mismatch makes the "N items" readout disagree with the page.
func TestListNotifications_ProjectFilterIncludesGlobalRows(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	p1 := store.ProjectIDForTest(t, "/proj1")
	p2 := store.ProjectIDForTest(t, "/proj2")
	now := notificationTimestamp(time.Now())

	insert := func(eventID string, projectID int64) {
		_, err := store.WriteExec(
			`INSERT INTO notifications (event_id, kind, event_type, title, body, project_id, created_at)
			 VALUES (?, 'app', 'todo_due', 't', '', ?, ?)`,
			eventID, projectID, now,
		)
		require.NoError(t, err)
	}
	insert("p1", p1)
	insert("global", 0)
	insert("p2", p2)

	rows, err := ListNotifications(NotificationFilter{ProjectID: p1})
	require.NoError(t, err)
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, eventIDOf(t, r.ID))
	}
	assert.ElementsMatch(t, []string{"p1", "global"}, ids,
		"a project filter must include the global (project_id = 0) rows and nothing from another project")

	n, err := CountNotifications(NotificationFilter{ProjectID: p1})
	require.NoError(t, err)
	assert.Equal(t, len(rows), n, "the count must use the same project predicate as the list")
}
