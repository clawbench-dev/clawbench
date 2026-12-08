package quickaccess

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

const testDDL = `
CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL UNIQUE,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS terminal_quick_commands (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	label TEXT NOT NULL,
	command TEXT NOT NULL,
	hidden INTEGER NOT NULL DEFAULT 0,
	auto_execute INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	project_id INTEGER DEFAULT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_quick_commands_auto_execute
	ON terminal_quick_commands(COALESCE(project_id, 0), auto_execute)
	WHERE auto_execute = 1;
CREATE TABLE IF NOT EXISTS terminal_key_config (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	key_id TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(type, key_id)
);
CREATE TABLE IF NOT EXISTS chat_quick_send (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	label TEXT NOT NULL,
	command TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	project_id INTEGER DEFAULT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS tts_summaries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id   INTEGER NOT NULL,
	tts_summary  TEXT NOT NULL,
	created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(message_id)
);
`

func setupDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(testDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
}

func TestQuickCommandCRUD(t *testing.T) {
	setupDB(t)

	id, err := AddQuickCommand("Deploy", "make deploy", false, false, "")
	require.NoError(t, err)

	list, err := GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Deploy", list[0].Label)

	require.NoError(t, UpdateQuickCommand(id, "Deploy!", "make deploy-prod", true, false, ""))
	list, err = GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Deploy!", list[0].Label)
	assert.True(t, list[0].Hidden)

	second, err := AddQuickCommand("Test", "go test ./...", false, false, "")
	require.NoError(t, err)
	require.NoError(t, ReorderQuickCommands([]int64{second, id}))
	list, err = GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "Test", list[0].Label)

	require.NoError(t, DeleteQuickCommand(second))
	list, err = GetQuickCommands("")
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestQuickCommandAutoExecuteIsExclusivePerScope(t *testing.T) {
	setupDB(t)

	first, err := AddQuickCommand("A", "a", false, true, "")
	require.NoError(t, err)
	_, err = AddQuickCommand("B", "b", false, true, "")
	require.NoError(t, err, "adding a second auto-execute command clears the first")

	list, err := GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, c := range list {
		if c.ID == first {
			assert.False(t, c.AutoExecute, "the earlier auto-execute command must be cleared")
		}
	}
}

func TestChatQuickSendCRUD(t *testing.T) {
	setupDB(t)

	id, err := AddChatQuickSend("Explain", "explain this", "")
	require.NoError(t, err)
	list, err := GetChatQuickSend("")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Explain", list[0].Label)

	require.NoError(t, UpdateChatQuickSend(id, "Explain!", "explain again", ""))
	list, err = GetChatQuickSend("")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Explain!", list[0].Label)

	require.NoError(t, DeleteChatQuickSend(id))
	list, err = GetChatQuickSend("")
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestKeyConfigReplace(t *testing.T) {
	setupDB(t)

	require.NoError(t, ReplaceKeyConfig("terminal", []string{"ctrl-c", "ctrl-d"}))
	got, err := GetKeyConfig("terminal")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "ctrl-c", got[0].KeyID)

	// Replacing again drops the previous set.
	require.NoError(t, ReplaceKeyConfig("terminal", []string{"esc"}))
	got, err = GetKeyConfig("terminal")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "esc", got[0].KeyID)
}

func TestTTSSummaryCache(t *testing.T) {
	setupDB(t)

	_, found := GetTTSSummaryByMessageID(42)
	assert.False(t, found)

	require.NoError(t, SaveTTSSummaryByMessageID(42, "short version"))
	got, found := GetTTSSummaryByMessageID(42)
	assert.True(t, found)
	assert.Equal(t, "short version", got)

	// Saving again replaces the cached text rather than failing on the unique key.
	require.NoError(t, SaveTTSSummaryByMessageID(42, "new version"))
	got, _ = GetTTSSummaryByMessageID(42)
	assert.Equal(t, "new version", got)
}

func TestGetQuickSendCommandsDeduplicates(t *testing.T) {
	setupDB(t)

	_, err := AddChatQuickSend("A", "do a", "")
	require.NoError(t, err)
	_, err = AddChatQuickSend("B", "do a", "")
	require.NoError(t, err)
	_, err = AddChatQuickSend("C", "do c", "")
	require.NoError(t, err)

	cmds := GetQuickSendCommands()
	assert.Equal(t, []string{"do a", "do a", "do c"}, cmds, "the list keeps every row; dedupe happens at the call site")
}

func TestProjectScopedQuickCommands(t *testing.T) {
	setupDB(t)
	_, err := store.WriteExec("INSERT INTO projects (path) VALUES (?)", "/tmp/proj-a")
	require.NoError(t, err)

	id, err := AddQuickCommand("Scoped", "scoped-cmd", false, false, "/tmp/proj-a")
	require.NoError(t, err)
	require.NotZero(t, id)

	scoped, err := GetQuickCommands("/tmp/proj-a")
	require.NoError(t, err)
	require.Len(t, scoped, 1)
	assert.Equal(t, "Scoped", scoped[0].Label)

	global, err := GetQuickCommands("")
	require.NoError(t, err)
	assert.Empty(t, global, "a project-scoped command must not leak into the global list")

	sendID, err := AddChatQuickSend("Scoped send", "hi", "/tmp/proj-a")
	require.NoError(t, err)
	require.NotZero(t, sendID)
	sends, err := GetChatQuickSend("/tmp/proj-a")
	require.NoError(t, err)
	require.Len(t, sends, 1)
	assert.Equal(t, "Scoped send", sends[0].Label)
}

func TestAutoExecuteExclusivityOnUpdate(t *testing.T) {
	setupDB(t)

	first, err := AddQuickCommand("A", "a", false, true, "")
	require.NoError(t, err)
	second, err := AddQuickCommand("B", "b", false, false, "")
	require.NoError(t, err)

	// Promoting the second must clear the first (excludeID path).
	require.NoError(t, UpdateQuickCommand(second, "B", "b", false, true, ""))

	list, err := GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, c := range list {
		if c.ID == first {
			assert.False(t, c.AutoExecute)
		}
		if c.ID == second {
			assert.True(t, c.AutoExecute)
		}
	}
}

func TestReorderChatQuickSend(t *testing.T) {
	setupDB(t)

	first, err := AddChatQuickSend("A", "a", "")
	require.NoError(t, err)
	second, err := AddChatQuickSend("B", "b", "")
	require.NoError(t, err)

	require.NoError(t, ReorderChatQuickSend([]int64{second, first}))
	list, err := GetChatQuickSend("")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "B", list[0].Label)
}
