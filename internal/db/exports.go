package db

// Test-only exports for migrations that are only callable from inside the
// schema package (their tests live in package db_test so they can assert
// against a database they build by hand).

// MigrateChatMetadataLedger converts chat_metadata into a standalone usage
// ledger (drops the chat_history foreign key). Exported for tests; InitDB calls
// the unexported function at the right point in the sequence.
func MigrateChatMetadataLedger() error { return migrateChatMetadataLedger() }

// DropChatSummariesTable drops the retired reading-summary table. It is called
// through runOnce at startup; exported for the test that asserts the drop.
func DropChatSummariesTableForTest() bool { return dropChatSummariesTable() }

// RunOnce and the probes behind it are exercised by the ledger tests. They are
// unexported because everything in production goes through InitDB.
func RunOnce(name string, fn func() bool) { runOnce(name, fn) }
func IsMigrationApplied(name string) bool { return isMigrationApplied(name) }
func EnsureSchemaMigrationsTable() error  { return ensureSchemaMigrationsTable() }

// MessageContentHasBlocksForTest exposes the "does this legacy content carry
// blocks" predicate its table-driven test asserts on.
func MessageContentHasBlocksForTest(content string) bool { return messageContentHasBlocks(content) }
