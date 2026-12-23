package service_test

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupTestDBForAgents creates an in-memory SQLite with the agents table.
//
// The agent store's own tests live with it (internal/agentstore); the service
// tests still need the same fixture for the flows that create agents as part of
// a session or a config-copy operation.
func setupTestDBForAgents(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	// Use the production DDL so the fixture cannot drift from the real schema.
	_, err = db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	return db
}
