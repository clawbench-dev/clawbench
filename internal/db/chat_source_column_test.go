package db

import (
	"testing"

	"clawbench/internal/dbschema"

	"github.com/stretchr/testify/require"
)

// The role-check migration REBUILDS chat_history from its own DDL. If the
// rebuilt table is missing a column the production schema has, every database
// that runs the migration silently loses it — which is exactly what happened to
// `source` while it was being added. Pin both the column list and the DDL.
func TestChatHistoryRoleCheckMigrationCarriesSource(t *testing.T) {
	found := false
	for _, col := range dbschema.ChatHistoryRoleCheckMigrationCols {
		if col == "source" {
			found = true
			break
		}
	}
	require.True(t, found, "the rebuilt table's copy list must include source")
	require.Contains(t, dbschema.ChatHistoryRoleCheckMigrationDDL, "source TEXT NOT NULL DEFAULT ''",
		"the rebuilt table must declare source, or the migration drops the column")
}
