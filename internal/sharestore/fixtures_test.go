package sharestore

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// setupShareTTLDB builds an in-memory database holding every table the share
// store reads: the three share tables plus the project registry and the
// session metadata the session-share reads JOIN against.
func setupShareTTLDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	for _, ddl := range []string{
		store.ProjectsDDL,
		dbschema.FileSharesDDL,
		dbschema.SessionSharesDDL,
		dbschema.LiveNotesDDL,
		dbschema.ShareViewsDDL,
	} {
		_, err = db.Exec(ddl)
		require.NoError(t, err)
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS chat_sessions (
		id TEXT PRIMARY KEY,
		project_id INTEGER NOT NULL,
		backend TEXT NOT NULL,
		title TEXT NOT NULL,
		agent_name TEXT NOT NULL DEFAULT '',
		archived INTEGER NOT NULL DEFAULT 0,
		deleted_at DATETIME
	)`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

func withShareTTL(t *testing.T, days int) {
	t.Helper()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = days
}

func expireRow(t *testing.T, table, keyCol, token string) {
	t.Helper()
	_, err := store.WriteExec(
		"UPDATE "+table+" SET expires_at = datetime('now', '-1 hour') WHERE "+keyCol+" = ?", token,
	)
	require.NoError(t, err)
}

// setupShareHelperDB is the fixture for the session-share storage helpers: the
// project registry, chat_sessions (the reads JOIN its title / backend /
// archived) and the two share tables.
func setupShareHelperDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	for _, ddl := range []string{
		store.ProjectsDDL,
		dbschema.SessionSharesDDL,
		dbschema.ShareViewsDDL,
		`CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL DEFAULT 0,
			backend TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			transport TEXT NOT NULL DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME
		)`,
	} {
		_, err = db.Exec(ddl)
		require.NoError(t, err)
	}

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}
