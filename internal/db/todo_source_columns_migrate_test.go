package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// legacyTodosDDL is the todos table as it was created before the source
// columns were removed: the shape real databases still carry on upgrade.
const legacyTodosDDL = `
CREATE TABLE todos (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id        INTEGER NOT NULL DEFAULT 0,
	title             TEXT NOT NULL,
	detail            TEXT NOT NULL DEFAULT '',
	status            TEXT NOT NULL DEFAULT 'open',
	due_date          TEXT NOT NULL DEFAULT '',
	source_session_id TEXT NOT NULL DEFAULT '',
	source_message_id INTEGER NOT NULL DEFAULT 0,
	source_agent_id   TEXT NOT NULL DEFAULT '',
	created_at        TEXT NOT NULL,
	updated_at        TEXT NOT NULL,
	done_at           TEXT NOT NULL DEFAULT ''
)`

// TestDropRetiredColumns_TodoSourceColumns drops the three source columns an
// existing database still has, keeps the rows intact, and is a no-op on a
// database that already uses the current DDL.
func TestDropRetiredColumns_TodoSourceColumns(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	defer func() { _ = d.Close() }()

	_, err = d.Exec(legacyTodosDDL + `;
		INSERT INTO todos
			(project_id, title, detail, status, due_date, source_session_id, source_message_id, source_agent_id, created_at, updated_at, done_at)
		VALUES (1, '清掉旧产物', '说明', 'open', '2026-12-28', 's_abc', 12, 'a1', '2026-12-25T10:00:00Z', '2026-12-25T10:00:00Z', '')
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(restore)

	require.NoError(t, dropRetiredColumns())

	for _, column := range []string{"source_session_id", "source_message_id", "source_agent_id"} {
		assert.False(t, tableHasColumn("todos", column), "column %q must be dropped", column)
	}

	var title, detail string
	require.NoError(t, d.QueryRow(`SELECT title, detail FROM todos WHERE id = 1`).Scan(&title, &detail))
	assert.Equal(t, "清掉旧产物", title)
	assert.Equal(t, "说明", detail)

	// Re-running is a no-op.
	require.NoError(t, dropRetiredColumns())
}

// TestDropRetiredColumns_TodoFreshSchema keeps the DDL and the retired list in
// step: a fresh database creates todos without the source columns, so the
// drop pass must have nothing to do.
func TestDropRetiredColumns_TodoFreshSchema(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	defer func() { _ = d.Close() }()

	_, err = d.Exec(dbschema.TodosDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(restore)

	for _, column := range []string{"source_session_id", "source_message_id", "source_agent_id"} {
		assert.False(t, tableHasColumn("todos", column), "fresh DDL must not declare %q", column)
	}
	require.NoError(t, dropRetiredColumns())
}
