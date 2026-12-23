package livenotes

import (
	"testing"

	"clawbench/internal/db"
	"clawbench/internal/testfixtures"
)

// setupGroupDB builds a real database (full schema) in a private data
// directory.
//
// The migration hooks belong to the service package (db_hooks.go). These tests
// only exercise the schema, so the no-op hooks are the right stand-in: a hook
// that does nothing is recorded as applied, which is exactly what a
// schema-only fixture wants. This is the one reason the fixture can't simply be
// testfixtures.GroupDB.
func setupGroupDB(t *testing.T) {
	t.Helper()
	db.InstallNoopMigrationHooksForTest()
	testfixtures.GroupDB(t)
}
