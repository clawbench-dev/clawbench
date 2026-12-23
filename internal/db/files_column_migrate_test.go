package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupLegacyFilesDB 建一个只有三张带 files 列的表的内存库。
func setupLegacyFilesDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	_, err = d.Exec(`
		CREATE TABLE chat_history (id INTEGER PRIMARY KEY AUTOINCREMENT, files TEXT);
		CREATE TABLE queued_messages (id INTEGER PRIMARY KEY AUTOINCREMENT, files TEXT);
		CREATE TABLE scheduled_messages (id INTEGER PRIMARY KEY AUTOINCREMENT, files TEXT);
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	return d
}

// 旧形状（裸路径字符串数组）改写成 FileEntry 数组，新形状与无法解码的值原样
// 保留。
func TestMigrateLegacyFilesColumn(t *testing.T) {
	d := setupLegacyFilesDB(t)

	_, err := d.Exec(`INSERT INTO chat_history (id, files) VALUES
		(1, '[".clawbench/uploads/a.png","src/b.go"]'),
		(2, '[{"path":"x.png","isDir":false}]'),
		(3, 'null'),
		(4, ''),
		(5, '[]'),
		(6, 'not json')`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO queued_messages (id, files) VALUES (1, '[".clawbench/uploads/q.png"]')`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO scheduled_messages (id, files) VALUES (1, '[".clawbench/uploads/s.png"]')`)
	require.NoError(t, err)

	require.True(t, MigrateLegacyFilesColumn())

	var got string
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 1`).Scan(&got))
	assert.JSONEq(t, `[{"path":".clawbench/uploads/a.png","isDir":false},{"path":"src/b.go","isDir":false}]`, got)

	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 2`).Scan(&got))
	assert.JSONEq(t, `[{"path":"x.png","isDir":false}]`, got, "an entry array is left alone")

	for _, id := range []int{3, 4, 5, 6} {
		var want string
		require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = ?`, id).Scan(&want))
		require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = ?`, id).Scan(&got))
		assert.Equal(t, want, got)
	}
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 3`).Scan(&got))
	assert.Equal(t, "null", got)
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 4`).Scan(&got))
	assert.Equal(t, "", got)
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 5`).Scan(&got))
	assert.Equal(t, "[]", got)
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 6`).Scan(&got))
	assert.Equal(t, "not json", got)

	require.NoError(t, d.QueryRow(`SELECT files FROM queued_messages WHERE id = 1`).Scan(&got))
	assert.JSONEq(t, `[{"path":".clawbench/uploads/q.png","isDir":false}]`, got)
	require.NoError(t, d.QueryRow(`SELECT files FROM scheduled_messages WHERE id = 1`).Scan(&got))
	assert.JSONEq(t, `[{"path":".clawbench/uploads/s.png","isDir":false}]`, got)

	// Idempotent: converted rows are no longer candidates.
	require.True(t, MigrateLegacyFilesColumn())
	require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 1`).Scan(&got))
	assert.JSONEq(t, `[{"path":".clawbench/uploads/a.png","isDir":false},{"path":"src/b.go","isDir":false}]`, got)
}

// 一个空库（没有需要转换的行）也要报告成功，账本才会记上这次通过。
func TestMigrateLegacyFilesColumn_NoRowsIsSuccess(t *testing.T) {
	setupLegacyFilesDB(t)
	assert.True(t, MigrateLegacyFilesColumn())
}

// 查询失败必须报 false，否则账本会把没做完的迁移记成已完成。
func TestMigrateLegacyFilesColumn_MissingTableFails(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	assert.False(t, MigrateLegacyFilesColumn(), "a missing table must not be recorded as done")
}
