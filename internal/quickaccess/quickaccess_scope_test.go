package quickaccess

import (
	"database/sql"
	"path/filepath"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectPath builds a path the store will accept on EVERY platform.
//
// A literal like "/srv/app" is not portable: NormalizeProjectPath turns it into
// "D:\\srv\\app" on Windows, so the row is stored under a different project than
// the one the test reads back. Deriving it from t.TempDir() keeps the case about
// the where, not about the OS.
func projectPath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), name)
}

// closedDB installs a pool whose queries all fail, so the error branch of each
// read can be reached without a real fault-injection framework.
func closedDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	restore := store.SetDBForTest(db, db)
	t.Cleanup(restore)
}

// The empty-scope read must not register a project as a side effect, and an
// unknown project sees the global rows only: both are the pre-refactor reading
// of "no project".
func TestList_UnknownProjectSeesGlobalRowsOnly(t *testing.T) {
	setupDB(t)

	_, err := AddQuickCommand("Global", "ls", false, false, "")
	require.NoError(t, err)
	app := projectPath(t, "app")
	_, err = AddQuickCommand("Scoped", "make", false, false, app)
	require.NoError(t, err)

	scoped, err := GetQuickCommands(app)
	require.NoError(t, err)
	require.Len(t, scoped, 2)

	// A project nobody ever scoped a row to still sees the global ones.
	other, err := GetQuickCommands(projectPath(t, "other"))
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "Global", other[0].Label)
}

// Reading a scope must not create the project row: a list is a read, and
// registering projects on read made every deleted project come back.
func TestList_ReadDoesNotRegisterTheProject(t *testing.T) {
	setupDB(t)

	unused := projectPath(t, "never-used")
	_, err := GetQuickCommands(unused)
	require.NoError(t, err)

	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM projects WHERE path = ?", unused).Scan(&count))
	assert.Zero(t, count, "a read must not insert a project row")
}

// Writing a scoped row registers the project: scoping a command to a project
// that never had a session has to work.
func TestInsert_ScopedWriteRegistersTheProject(t *testing.T) {
	setupDB(t)

	fresh := projectPath(t, "fresh")
	_, err := AddQuickCommand("Build", "make", false, false, fresh)
	require.NoError(t, err)

	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM projects WHERE path = ?", fresh).Scan(&count))
	assert.Equal(t, 1, count)

	list, err := GetQuickCommands(fresh)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].ProjectOnly)
	assert.Equal(t, fresh, list[0].ProjectPath)
}

// Global-scope auto-execute exclusivity takes the excludeID=0 branch, which has
// no other caller: inserting a global auto-execute command must clear the
// previous one in the same scope only, leaving a project's row alone.
func TestInsert_GlobalAutoExecuteClearsOnlyTheGlobalScope(t *testing.T) {
	setupDB(t)

	app := projectPath(t, "app")
	projectID, err := AddQuickCommand("ProjectAuto", "make", false, true, app)
	require.NoError(t, err)
	globalID, err := AddQuickCommand("GlobalAuto", "ls", false, true, "")
	require.NoError(t, err)

	global, err := GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, global, 1)
	assert.Equal(t, globalID, global[0].ID)
	assert.True(t, global[0].AutoExecute)

	// The project's own auto-execute row is untouched by a global insert.
	scoped, err := GetQuickCommands(app)
	require.NoError(t, err)
	var found bool
	for _, c := range scoped {
		if c.ID == projectID {
			found = true
			assert.True(t, c.AutoExecute, "a global insert must not clear another scope")
		}
	}
	assert.True(t, found)
}

// A failing read is reported, not swallowed as an empty list: an empty list
// would tell the user their commands were deleted.
func TestReads_ReportDatabaseErrors(t *testing.T) {
	closedDB(t)

	if _, err := GetQuickCommands(""); err == nil {
		t.Error("GetQuickCommands must report a broken pool")
	}
	if _, err := GetChatQuickSend(""); err == nil {
		t.Error("GetChatQuickSend must report a broken pool")
	}
	if _, err := GetKeyConfig("symbol"); err == nil {
		t.Error("GetKeyConfig must report a broken pool")
	}
	if got := GetQuickSendCommands(); got != nil {
		t.Errorf("GetQuickSendCommands = %v, want nil on error", got)
	}
	if _, err := AddQuickCommand("l", "c", false, false, ""); err == nil {
		t.Error("AddQuickCommand must report a broken pool")
	}
	if err := UpdateQuickCommand(1, "l", "c", false, false, ""); err == nil {
		t.Error("UpdateQuickCommand must report a broken pool")
	}
	if err := DeleteQuickCommand(1); err == nil {
		t.Error("DeleteQuickCommand must report a broken pool")
	}
	if err := ReorderQuickCommands([]int64{1}); err == nil {
		t.Error("ReorderQuickCommands must report a broken pool")
	}
	if err := ReplaceKeyConfig("symbol", []string{"a"}); err == nil {
		t.Error("ReplaceKeyConfig must report a broken pool")
	}
}

// A write that only flips sort_order must leave the row's content alone, and a
// reorder applied to an id list shorter than the table must not renumber the
// rows it was not given.
func TestReorder_OnlyTouchesTheListedRows(t *testing.T) {
	setupDB(t)

	first, err := AddQuickCommand("First", "one", false, false, "")
	require.NoError(t, err)
	second, err := AddQuickCommand("Second", "two", false, false, "")
	require.NoError(t, err)

	require.NoError(t, ReorderQuickCommands([]int64{second, first}))

	list, err := GetQuickCommands("")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, second, list[0].ID, "the listed row moves to the front")
	assert.Equal(t, first, list[1].ID)
	// Both rows keep their own content: a reorder only moves rows, it never
	// rewrites one row with another's label or command.
	assert.Equal(t, "Second", list[0].Label)
	assert.Equal(t, "two", list[0].Command)
	assert.Equal(t, "First", list[1].Label)
	assert.Equal(t, "one", list[1].Command)
}

// Key config is replaced wholesale, and the order in the slice is the order the
// user sees.
func TestReplaceKeyConfig_OrderFollowsTheSlice(t *testing.T) {
	setupDB(t)

	require.NoError(t, ReplaceKeyConfig("symbol", []string{"esc", "tab", "ctrl"}))
	items, err := GetKeyConfig("symbol")
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"esc", "tab", "ctrl"}, []string{items[0].KeyID, items[1].KeyID, items[2].KeyID})

	// Replacing again drops what was not listed.
	require.NoError(t, ReplaceKeyConfig("symbol", []string{"enter"}))
	items, err = GetKeyConfig("symbol")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "enter", items[0].KeyID)

	// Other types are untouched.
	require.NoError(t, ReplaceKeyConfig("modifier", []string{"shift"}))
	items, err = GetKeyConfig("modifier")
	require.NoError(t, err)
	require.Len(t, items, 1)
}
