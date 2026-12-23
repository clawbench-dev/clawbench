package store

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These read-only lookups moved here from internal/service/chat.go. Each test
// pins one behavior a caller depends on — most of them the difference between
// "archived" and "gone", which is the whole reason both variants exist.

// seedSession inserts one chat_sessions row with the columns the lookups read.
func seedSession(t *testing.T, id, backend, title, projectPath string, archived bool, titleSource string) {
	t.Helper()
	arch := 0
	if archived {
		arch = 1
	}
	pid := int64(0)
	if projectPath != "" {
		pid = ProjectIDForTest(t, projectPath)
	}
	_, err := UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model, auto_approve,
		                            session_type, archived, title_source)
		 VALUES (?, ?, ?, ?, 'agent-1', 'm1', 0, 'chat', ?, ?)`,
		id, pid, backend, title, arch, titleSource,
	)
	require.NoError(t, err)
}

func TestGetSessionFullInfo_ReadsEveryField(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "周报", "/proj/a", false, "")

	info := GetSessionFullInfo("s1")
	require.NotNil(t, info)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, "周报", info.Title)
	assert.Equal(t, "agent-1", info.AgentID)
	assert.Equal(t, "m1", info.Model)
	assert.Equal(t, NormalizeProjectPath("/proj/a"), info.ProjectPath)
	assert.Equal(t, "chat", info.SessionType)
}

// An archived session is invisible to the plain lookup but visible to the "Any"
// one: a share outlives archiving, an ownership check must not.
func TestGetSessionFullInfo_ArchivedIsHiddenButAnySeesIt(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s-arch", "claude", "T", "/proj/b", true, "")

	assert.Nil(t, GetSessionFullInfo("s-arch"), "the plain lookup filters archived rows out")
	info := GetSessionFullInfoAny("s-arch")
	require.NotNil(t, info)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, NormalizeProjectPath("/proj/b"), info.ProjectPath, "the Any variant still resolves the owning project")
}

func TestGetSessionFullInfo_MissingIsNil(t *testing.T) {
	setupStoreTestDB(t)
	assert.Nil(t, GetSessionFullInfo("nope"))
}

func TestGetSessionBackend_ActiveOnly(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "codex", "T", "/proj/a", false, "")
	seedSession(t, "s-arch", "codex", "T", "/proj/a", true, "")

	assert.Equal(t, "codex", GetSessionBackend("s1"))
	assert.Equal(t, "", GetSessionBackend("s-arch"), "archived sessions have no backend here")
	assert.Equal(t, "", GetSessionBackend("nope"))
}

func TestGetSessionProjectPath_ArchivedVariants(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "T", "/proj/a", false, "")
	seedSession(t, "s-arch", "claude", "T", "/proj/a", true, "")

	assert.Equal(t, NormalizeProjectPath("/proj/a"), GetSessionProjectPath("s1"))
	assert.Equal(t, "", GetSessionProjectPath("s-arch"))

	assert.Equal(t, NormalizeProjectPath("/proj/a"), GetSessionProjectPathIncludeArchived("s-arch"))
	assert.Equal(t, "", GetSessionProjectPathIncludeArchived("nope"))

	// The Any variant also reports whether the row exists at all — the
	// distinction ownership checks rely on.
	p, ok := GetSessionProjectPathAny("s-arch")
	assert.True(t, ok)
	assert.Equal(t, NormalizeProjectPath("/proj/a"), p)
	_, ok = GetSessionProjectPathAny("nope")
	assert.False(t, ok)
}

func TestGetSessionAgentID_ActiveOnly(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "T", "/proj/a", false, "")
	seedSession(t, "s-arch", "claude", "T", "/proj/a", true, "")

	assert.Equal(t, "agent-1", GetSessionAgentID("s1"))
	assert.Equal(t, "", GetSessionAgentID("s-arch"))
	assert.Equal(t, "", GetSessionAgentID("nope"))
}

func TestGetSessionTitleAndSource(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "自动标题", "/proj/a", false, "")
	seedSession(t, "s2", "claude", "手动标题", "/proj/a", false, TitleSourceCustom)

	title, err := GetSessionTitle("s1")
	require.NoError(t, err)
	assert.Equal(t, "自动标题", title)
	_, err = GetSessionTitle("nope")
	assert.Error(t, err, "a missing session is an error here, not an empty title")

	renamed, err := GetSessionTitleRenamed("s1")
	require.NoError(t, err)
	assert.False(t, renamed)
	renamed, err = GetSessionTitleRenamed("s2")
	require.NoError(t, err)
	assert.True(t, renamed, "title_source='custom' means the user named it")
}

func TestGetSessionTitlesBatch_ActiveOnlyAndSkipsEmptyTitles(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "一", "/proj/a", false, "")
	seedSession(t, "s2", "claude", "", "/proj/a", false, "")
	seedSession(t, "s-arch", "claude", "归档", "/proj/a", true, "")

	titles, err := GetSessionTitlesBatch([]string{"s1", "s2", "s-arch", "nope"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"s1": "一"}, titles)

	empty, err := GetSessionTitlesBatch(nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestGetMessagesBySessionIDRaw_Variants(t *testing.T) {
	setupStoreTestDB(t)

	db := UnsafeDBForTest()
	_, err := db.Exec(`INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming)
		VALUES (1, 'user', 'hi', 's1', 'claude', 0)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming)
		VALUES (1, 'assistant', 'partial', 's1', 'claude', 1)`)
	require.NoError(t, err)

	msgs, err := GetMessagesBySessionIDRaw("s1")
	require.NoError(t, err)
	require.Len(t, msgs, 1, "the plain view excludes the in-flight reply")
	assert.Equal(t, "hi", msgs[0].Content)
	assert.Equal(t, "s1", msgs[0].SessionID)

	withStreaming, err := GetMessagesBySessionIDRawIncludingStreaming("s1")
	require.NoError(t, err)
	assert.Len(t, withStreaming, 2, "the btw path needs the reply being written")

	after, err := GetMessagesBySessionIDRawAfter("s1", msgs[0].ID)
	require.NoError(t, err)
	assert.Empty(t, after, "streaming rows are excluded here too")
}

func TestGetExternalSessionID(t *testing.T) {
	setupStoreTestDB(t)

	seedSession(t, "s1", "claude", "T", "/proj/a", false, "")
	_, err := UnsafeDBForTest().Exec(
		`UPDATE chat_sessions SET external_session_id = 'ext-9' WHERE id = 's1'`)
	require.NoError(t, err)

	assert.Equal(t, "ext-9", GetExternalSessionID("s1"))
	assert.Equal(t, "", GetExternalSessionID("nope"))
}

// The files column is a FileEntry array. A value that does not decode into one
// yields nothing rather than a half-filled slice — the pre-2026-07 bare string
// array ("["/p/b.md"]") is converted at startup by the DB migration, so the
// reader no longer accepts it.
func TestUnmarshalFilesJSON(t *testing.T) {
	entries := UnmarshalFilesJSON(`[{"path":"/p/a.md","name":"a.md"}]`)
	require.Len(t, entries, 1)
	assert.Equal(t, "/p/a.md", entries[0].Path)

	assert.Nil(t, UnmarshalFilesJSON(`["/p/b.md"]`), "the bare path array is migrated, not read")
	assert.Nil(t, UnmarshalFilesJSON("not json"))
}

// ScanChatMessage decodes the streaming/indexed/injected flags and the files
// column, and stamps the session id the caller passed in.
func TestScanChatMessage_DecodesFlagsAndFiles(t *testing.T) {
	setupStoreTestDB(t)

	_, err := UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (project_id, role, content, files, session_id, backend,
		                           streaming, indexed, injected, source)
		 VALUES (1, 'user', 'hi', '[{"path":"/p/a.md","isDir":false}]', 's1', 'claude', 1, 1, 1, 'manual')`)
	require.NoError(t, err)

	rows, err := ReadDB().Query("SELECT "+ChatMessageColumns+" FROM chat_history WHERE session_id = ?", "s1")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	msgs, err := ScanChatMessageRows(rows, "s1")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	m := msgs[0]
	assert.True(t, m.Streaming)
	assert.True(t, m.Indexed)
	assert.True(t, m.Injected)
	assert.Equal(t, "manual", m.Source)
	assert.Equal(t, "s1", m.SessionID)
	require.Len(t, m.Files, 1)
	assert.Equal(t, "/p/a.md", m.Files[0].Path)
}

// A closed read handle must surface as an error rather than an empty list: a
// broken database and an empty conversation must not look alike.
func TestGetMessagesBySessionIDRaw_ClosedDBSurfaces(t *testing.T) {
	setupStoreTestDB(t)
	closed, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	cleanup := SetDBForTest(closed, closed)
	defer cleanup()

	_, err = GetMessagesBySessionIDRaw("s1")
	assert.Error(t, err)
	_, err = GetMessagesBySessionIDRawIncludingStreaming("s1")
	assert.Error(t, err)
	_, err = GetMessagesBySessionIDRawAfter("s1", 0)
	assert.Error(t, err)
}
