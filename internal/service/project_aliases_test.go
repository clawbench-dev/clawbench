package service

import (
	"database/sql"
	"path/filepath"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestProjectAliasesAndSessionReads(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		CREATE TABLE projects (id INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL UNIQUE);
		CREATE TABLE chat_sessions (
			id TEXT PRIMARY KEY, backend TEXT, project_id INTEGER, title TEXT,
			agent_id TEXT, model TEXT, auto_approve INTEGER DEFAULT 0,
			session_type TEXT, archived INTEGER DEFAULT 0,
			deleted_at DATETIME
		);
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, indexed INTEGER DEFAULT 0,
			streaming INTEGER DEFAULT 0
		);
		CREATE TABLE message_clusters_cache (
			id INTEGER PRIMARY KEY, representative TEXT, variants TEXT,
			total_count INTEGER, representative_count INTEGER, sort_order INTEGER
		);
		CREATE TABLE message_clusters_meta (
			id INTEGER PRIMARY KEY, mode TEXT, progress TEXT, phase TEXT,
			msg_count INTEGER, cluster_count INTEGER, elapsed_ms INTEGER,
			error_msg TEXT, updated_at DATETIME
		);
		INSERT INTO chat_sessions(id, backend, project_id, title, agent_id, model, auto_approve, session_type, archived)
			VALUES ('s1', 'codebuddy', 0, '标题', 'a1', 'm1', 0, 'chat', 0),
			       ('s2', 'codex', 0, '归档', 'a2', 'm2', 0, 'chat', 1);
		INSERT INTO chat_history(session_id, indexed, streaming) VALUES ('s1', 1, 0), ('s1', 0, 1);
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})

	// project_aliases.go
	id, ok, err := ProjectIDByPath("")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, GlobalScopeProjectID, id)

	dir := t.TempDir()
	path := filepath.Join(dir, "proj")
	id2, err := ProjectIDForPath(path)
	require.NoError(t, err)
	assert.NotZero(t, id2)
	assert.Equal(t, NormalizeProjectPath(path), NormalizeProjectPath(path))
	assert.True(t, ReadDBReady())

	total, indexed, err := MessageIndexCounts()
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, 1, indexed)

	entries, mode, _, err := GetClusterCache()
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.Equal(t, "", mode)
	assert.Equal(t, "idle", GetClusterMeta().Progress)
	require.NoError(t, SaveClusterMetaError("50", "phase", "boom"))
	assert.Equal(t, "boom", GetClusterMeta().ErrorMsg)

	// session_reads_aliases.go
	require.NotNil(t, GetSessionFullInfo("s1"))
	assert.Nil(t, GetSessionFullInfo("s2"))
	require.NotNil(t, GetSessionFullInfoAny("s2"))
	assert.Equal(t, "codebuddy", GetSessionBackend("s1"))
	assert.Equal(t, "", GetSessionBackend("s2"))
	_ = GetSessionProjectPath("s1")
	_ = GetSessionProjectPathIncludeArchived("s2")
	_, exists := GetSessionProjectPathAny("s1")
	assert.True(t, exists)
	assert.Equal(t, "a1", GetSessionAgentID("s1"))
	// GetSessionAgentIDAny 不筛 archived：只读壳与设置抽屉要能读到归档会话的专家。
	assert.Equal(t, "a2", GetSessionAgentIDAny("s2"))
	assert.Equal(t, "a1", GetSessionAgentIDAny("s1"))
	assert.Equal(t, "", GetSessionAgentIDAny("nope"))
	title, err := GetSessionTitle("s1")
	require.NoError(t, err)
	assert.Equal(t, "标题", title)
}
