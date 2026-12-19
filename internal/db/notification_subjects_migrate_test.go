package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// legacyNotificationsDDL is the shape this table had before subject_id: one
// identity column per kind. It is frozen here on purpose — the migration test
// must keep testing the shape real databases still have, not the shape the
// current DDL creates.
const legacyNotificationsDDL = `
CREATE TABLE notifications (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	event_id        TEXT NOT NULL UNIQUE,
	kind            TEXT NOT NULL,
	event_type      TEXT NOT NULL,
	title           TEXT NOT NULL,
	body            TEXT NOT NULL DEFAULT '',
	project_id      INTEGER NOT NULL DEFAULT 0,
	session_id      TEXT NOT NULL DEFAULT '',
	task_id         TEXT NOT NULL DEFAULT '',
	execution_id    TEXT NOT NULL DEFAULT '',
	forge_item_key  TEXT NOT NULL DEFAULT '',
	agent_id        TEXT NOT NULL DEFAULT '',
	meeting_token   TEXT NOT NULL DEFAULT '',
	mail_message_id INTEGER NOT NULL DEFAULT 0,
	created_at      TEXT NOT NULL
)`

// TestMigrateNotificationSubjects_BackfillsAndDropsLegacyColumns is the
// upgrade-path guard: an existing database must end up with every subject in
// subject_id and none of the per-kind columns left behind.
//
// It also pins idempotence (a second run is a no-op), which is what makes a
// crash between two drops safe to resume.
func TestMigrateNotificationSubjects_BackfillsAndDropsLegacyColumns(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	defer d.Close()

	_, err = d.Exec(legacyNotificationsDDL + `;
		INSERT INTO notifications
			(event_id, kind, event_type, title, session_id, task_id, forge_item_key, meeting_token, mail_message_id, created_at)
		VALUES
			('e1', 'session', 'completed',     'S', 's-1', '',      '',        '',   0,  '2026-01-01T00:00:00.000Z'),
			('e2', 'task',    'failed',        'T', '',    't-1',   '',        '',   0,  '2026-01-01T00:00:00.000Z'),
			('e3', 'forge',   'merged',        'F', '',    '',      'issue/1', '',   0,  '2026-01-01T00:00:00.000Z'),
			('e4', 'meeting', 'viewer_joined', 'M', '',    '',      '',        'tok-1', 0, '2026-01-01T00:00:00.000Z'),
			('e5', 'mail',    'received',      'N', '',    '',      '',        '',   42, '2026-01-01T00:00:00.000Z'),
			('e6', 'usage',   'over',          'U', '',    '',      '',        '',   0,  '2026-01-01T00:00:00.000Z')
	`)
	require.NoError(t, err)
	cleanup := store.SetDBForTest(d, d)
	defer cleanup()

	require.NoError(t, MigrateNotificationSubjects())

	rows, err := d.Query(`SELECT id, subject_id FROM notifications ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	got := map[int64]string{}
	for rows.Next() {
		var id int64
		var subject string
		require.NoError(t, rows.Scan(&id, &subject))
		got[id] = subject
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[int64]string{
		1: "s-1",
		2: "t-1",
		3: "issue/1",
		4: "tok-1",
		5: "42",
		6: "",
	}, got)

	for _, column := range []string{
		"session_id", "task_id", "forge_item_key", "meeting_token", "mail_message_id",
	} {
		has, err := notificationHasColumn(column)
		require.NoError(t, err)
		assert.False(t, has, "legacy column %q must be dropped", column)
	}

	// Re-running must be a no-op, not an error or a second rewrite.
	require.NoError(t, MigrateNotificationSubjects())
}

// TestMigrateNotificationSubjects_NewShapeIsUntouched covers a fresh database:
// the DDL already has subject_id, so the migration must leave it alone.
func TestMigrateNotificationSubjects_NewShapeIsUntouched(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	defer d.Close()
	_, err = d.Exec(dbschema.NotificationsDDL)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO notifications (event_id, kind, event_type, title, subject_id, created_at)
		VALUES ('e1', 'session', 'completed', 'S', 's-1', '2026-01-01T00:00:00.000Z')`)
	require.NoError(t, err)
	cleanup := store.SetDBForTest(d, d)
	defer cleanup()

	require.NoError(t, MigrateNotificationSubjects())

	var subject string
	require.NoError(t, d.QueryRow(`SELECT subject_id FROM notifications WHERE event_id = 'e1'`).Scan(&subject))
	assert.Equal(t, "s-1", subject, "an existing subject_id must not be touched")
}

// The kinds the migration writes must be the same constants the writers use.
func TestMigrateNotificationSubjects_UsesModelKinds(t *testing.T) {
	kinds := map[string]bool{}
	for _, e := range legacyNotificationSubjectColumns {
		kinds[e.kind] = true
	}
	for _, kind := range []string{
		model.NotificationKindSession, model.NotificationKindTask,
		model.NotificationKindForge, model.NotificationKindMeeting, model.NotificationKindMail,
	} {
		assert.True(t, kinds[kind], "kind %q must be covered by the migration", kind)
	}
}
