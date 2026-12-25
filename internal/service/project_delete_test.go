package service

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/rag"
	"clawbench/internal/skill"
	"clawbench/internal/store"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupProjectDeleteDB installs the REAL schema (via InitDB) so the delete
// touches the same tables production does. A hand-written schema would keep
// passing after a table gained a project_id column that the delete forgot to
// cover — the exact class of bug this test exists to catch.
func setupProjectDeleteDB(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(func() {
		model.BinDir, model.DataDir = origBinDir, origDataDir
		store.Close()
		restoreDB()
		store.ResetProjectIDCacheForTest()
	})
	require.NoError(t, InitDB())
}

// seedProjectRow registers a project and returns its id.
func seedProjectRow(t *testing.T, path string) int64 {
	t.Helper()
	return store.ProjectIDForTest(t, path)
}

// countRows returns how many rows in table have the given project_id.
func countRows(t *testing.T, table string, projectID int64) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM "+table+" WHERE project_id = ?", projectID,
	).Scan(&n))
	return n
}

func TestDeleteProjectData_RemovesAllProjectScopedRows(t *testing.T) {
	setupProjectDeleteDB(t)
	const path = "/proj/delete-me"
	id := seedProjectRow(t, path)
	// A second project whose rows must survive untouched. Without it, a delete
	// that wiped the whole table would still pass every "no rows left" assert.
	otherID := seedProjectRow(t, "/proj/keep-me")

	// Seed one row into every table the delete is supposed to cover.
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := store.WriteExec(q, args...)
		require.NoError(t, err)
	}
	exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('sess-1', ?, 'claude', 't', 'chat', 0)", id)
	exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('sess-other', ?, 'claude', 't', 'chat', 0)", otherID)
	exec("INSERT INTO chat_history (id, project_id, backend, session_id, role, content) VALUES (101, ?, 'claude', 'sess-1', 'user', 'hi')", id)
	exec("INSERT INTO chat_history (id, project_id, backend, session_id, role, content) VALUES (201, ?, 'claude', 'sess-other', 'user', 'yo')", otherID)
	// A historic row whose project_id disagrees with its session's project:
	// belongs to the deleted project's session but carries project_id=0. Its
	// summary/TTS rows must still be removed.
	exec("INSERT INTO chat_history (id, project_id, backend, session_id, role, content) VALUES (102, 0, 'claude', 'sess-1', 'assistant', 'mis-attributed')")
	exec("INSERT INTO tts_summaries (message_id, tts_summary) VALUES (101, 'tts1')")
	exec("INSERT INTO tts_summaries (message_id, tts_summary) VALUES (102, 'tts-mis')")
	exec("INSERT INTO tts_summaries (message_id, tts_summary) VALUES (201, 'tts-other')")
	exec("INSERT INTO chat_metadata (message_id, project_id) VALUES (101, ?)", id)
	exec("INSERT INTO chat_metadata (message_id, project_id) VALUES (201, ?)", otherID)
	exec("INSERT INTO chat_recommendations (session_id, project_id, message_id, recommendation) VALUES ('sess-1', ?, 101, 'r')", id)
	exec("INSERT INTO chat_quick_send (project_id, label, command) VALUES (?, 'l', 'c')", id)
	exec("INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content) VALUES ('sess-1', ?, 'claude', 'q1', 'x')", id)
	exec("INSERT INTO recent_projects (project_id) VALUES (?)", id)
	exec("INSERT INTO file_shares (token, path, name, project_id) VALUES ('tok', '/f', 'f', ?)", id)
	exec("INSERT INTO project_forges (project_id, platform, host, owner, repo) VALUES (?, 'github', 'h', 'o', 'r')", id)
	exec("INSERT INTO btw_questions (session_id, project_id, question, answer) VALUES ('sess-1', ?, 'q', 'a')", id)
	exec("INSERT INTO session_tags (name, scope, project_id) VALUES ('tag', 'project', ?)", id)
	exec("INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt) VALUES (?, 'task', '* * * * *', 'a', 'p')", id)
	exec("INSERT INTO terminal_quick_commands (project_id, label, command) VALUES (?, 'l', 'c')", id)
	exec("INSERT INTO chat_thinking (message_id, session_id, think_id, seq, text) VALUES (101, 'sess-1', 'th', 0, 'thinking')")
	exec("INSERT INTO chat_tool_calls (message_id, session_id, tool_id, name) VALUES (101, 'sess-1', 'tool', 'n')")
	exec("INSERT INTO task_executions (task_id, session_id) VALUES ((SELECT id FROM scheduled_tasks WHERE project_id = ?), 'sess-1')", id)
	exec("INSERT INTO session_shares (token, session_id, message_ids) VALUES ('stok', 'sess-1', '[101]')")
	exec("INSERT INTO session_tag_links (session_id, tag_id) VALUES ('sess-1', (SELECT id FROM session_tags WHERE project_id = ?))", id)
	// A group's undelivered private notes are keyed by the GROUP session id and
	// carry no project_id, so nothing else in this delete reaches them.
	exec("INSERT INTO group_pending_bcc (group_id, target_name, content) VALUES ('sess-1', 'Alice', 'note')")
	// Meeting records: the row, the transcript, the chat, the file timeline and
	// the screen-share log are five separate tables. The last two are only ever
	// written by the meeting itself, so a delete that forgets them orphans them
	// permanently — nothing else in the codebase deletes from them.
	exec("INSERT INTO live_notes (token, project_id, title) VALUES ('ln-tok', ?, 'm')", id)
	exec("INSERT INTO live_notes (token, project_id, title) VALUES ('ln-other', ?, 'm')", otherID)
	exec("INSERT INTO live_notes_segments (token, project_id, channel, text) VALUES ('ln-tok', ?, 'mic', 'x')", id)
	exec("INSERT INTO live_notes_chat (token, project_id, client_msg_id, text) VALUES ('ln-tok', ?, 'c1', 'x')", id)
	exec("INSERT INTO live_notes_files (token, project_id, path, opened_at) VALUES ('ln-tok', ?, '/p', 1)", id)
	exec("INSERT INTO live_notes_screen (token, project_id, sharer, started_at) VALUES ('ln-tok', ?, 'host', 1)", id)
	exec("INSERT INTO live_notes_screen (token, project_id, sharer, started_at) VALUES ('ln-other', ?, 'host', 1)", otherID)
	// Diarization is token-scoped with no project_id: only the token subquery
	// can remove it, and it must not touch another project's token.
	exec("INSERT INTO live_notes_diarization (token, channel, result) VALUES ('ln-tok', 'mic', '[]')")
	exec("INSERT INTO live_notes_diarization (token, channel, result) VALUES ('ln-other', 'mic', '[]')")
	// Rows belonging to the OTHER project, to prove isolation.
	exec("INSERT INTO chat_history (project_id, backend, session_id, role, content) VALUES (?, 'claude', 'sess-other', 'assistant', 'keep')", otherID)
	exec("INSERT INTO recent_projects (project_id) VALUES (?)", otherID)
	exec("INSERT INTO session_tags (name, scope, project_id) VALUES ('other-tag', 'project', ?)", otherID)
	// A waiting timed message: it has no foreign key to chat_sessions, so only
	// this sweep removes it.
	exec("INSERT INTO scheduled_messages (session_id, project_id, content, send_at) VALUES ('sess-1', ?, 'later', 0)", id)
	exec("INSERT INTO scheduled_messages (session_id, project_id, content, send_at) VALUES ('sess-other', ?, 'keep', 0)", otherID)

	require.NoError(t, DeleteProjectData(id))

	for _, table := range []string{
		"chat_sessions", "chat_history", "chat_metadata", "chat_recommendations",
		"chat_quick_send", "queued_messages", "recent_projects", "file_shares",
		"project_forges", "btw_questions", "session_tags", "scheduled_tasks",
		"terminal_quick_commands", "scheduled_messages",
		"live_notes", "live_notes_segments", "live_notes_chat",
		"live_notes_files", "live_notes_screen",
	} {
		assert.Zerof(t, countRows(t, table, id), "%s must have no rows left for the project", table)
	}

	// Child tables without project_id, checked via their parent's absence.
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_thinking WHERE session_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "chat_thinking rows must be deleted")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_tool_calls WHERE session_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "chat_tool_calls rows must be deleted")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM task_executions WHERE session_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "task_executions rows must be deleted")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM session_shares WHERE session_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "session_shares rows must be deleted")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM session_tag_links WHERE session_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "session_tag_links rows must be deleted")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM group_pending_bcc WHERE group_id = 'sess-1'").Scan(&n))
	assert.Zero(t, n, "a group's pending private notes must be deleted with the project")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM live_notes_diarization WHERE token = 'ln-tok'").Scan(&n))
	assert.Zero(t, n, "diarization rows must be deleted with the meeting's project")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM live_notes_diarization WHERE token = 'ln-other'").Scan(&n))
	assert.Equal(t, 1, n, "another project's diarization rows must survive")

	// tts_summaries keys on chat_history.id — including the mis-attributed row
	// (project_id=0 but session in the deleted project).
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM tts_summaries WHERE message_id IN (101, 102)").Scan(&n))
	assert.Zero(t, n, "tts_summaries of the project's messages must be deleted, including the mis-attributed one")

	// The OTHER project's rows must be untouched.
	assert.Equal(t, 1, countRows(t, "chat_sessions", otherID), "other project's session must survive")
	assert.Equal(t, 2, countRows(t, "chat_history", otherID), "other project's history must survive")
	assert.Equal(t, 1, countRows(t, "recent_projects", otherID), "other project's recent entry must survive")
	assert.Equal(t, 1, countRows(t, "session_tags", otherID), "other project's tag must survive")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM tts_summaries WHERE message_id = 201").Scan(&n))
	assert.Equal(t, 1, n, "other project's tts summary must survive")
	// The other project's meeting rows must survive the delete as well.
	assert.Equal(t, 1, countRows(t, "live_notes_screen", otherID), "other project's screen log must survive")

	// The registry row itself is gone.
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM projects WHERE id = ?", id).Scan(&n))
	assert.Zero(t, n, "the projects row must be deleted")
}

// TestDeleteProjectData_DeletesScopedAgents verifies that agents scoped to the
// deleted project are removed with it, while global agents and agents scoped to
// another project survive.
func TestDeleteProjectData_DeletesScopedAgents(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/agents-owner")
	otherID := seedProjectRow(t, "/proj/agents-other")

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := store.WriteExec(q, args...)
		require.NoError(t, err)
	}
	exec("INSERT INTO agents (id, name, harness_id, project_id) VALUES ('scoped-a', 'Scoped A', 'claude', ?)", id)
	exec("INSERT INTO agents (id, name, harness_id, project_id) VALUES ('scoped-b', 'Scoped B', 'claude', ?)", otherID)
	exec("INSERT INTO agents (id, name, harness_id, project_id) VALUES ('global-a', 'Global A', 'claude', NULL)")

	require.NoError(t, DeleteProjectData(id))

	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'scoped-a'").Scan(&n))
	assert.Zero(t, n, "agent scoped to the deleted project must be removed")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'scoped-b'").Scan(&n))
	assert.Equal(t, 1, n, "agent scoped to another project must survive")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'global-a'").Scan(&n))
	assert.Equal(t, 1, n, "global agent must survive")
}

// TestDeleteProjectData_PromotesStillReferencedScopedAgent verifies the orphan
// guard: an agent scoped to the deleted project but still referenced by a
// session in ANOTHER project is promoted back to global (project_id = NULL)
// rather than deleted, so those sessions keep resolving their agent.
func TestDeleteProjectData_PromotesStillReferencedScopedAgent(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/promote-owner")
	otherID := seedProjectRow(t, "/proj/promote-other")

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := store.WriteExec(q, args...)
		require.NoError(t, err)
	}
	// Agent scoped to the project being deleted.
	exec("INSERT INTO agents (id, name, harness_id, project_id) VALUES ('shared-agent', 'Shared', 'claude', ?)", id)
	// A session in ANOTHER project that references it (created while global).
	exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, archived) VALUES ('sess-other', ?, 'claude', 't', 'shared-agent', 'chat', 0)", otherID)

	require.NoError(t, DeleteProjectData(id))

	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'shared-agent'").Scan(&n))
	assert.Equal(t, 1, n, "a still-referenced scoped agent must NOT be deleted")

	var projectID sql.NullInt64
	require.NoError(t, store.ReadDB().QueryRow("SELECT project_id FROM agents WHERE id = 'shared-agent'").Scan(&projectID))
	assert.False(t, projectID.Valid, "a still-referenced scoped agent must be promoted to global (NULL)")
}

// TestDeleteProjectData_ReloadsAgentsEvenWhenReloadFails pins the post-commit
// best-effort reload: a broken agents table (here, a malformed `disabled` value
// the loader's Scan rejects) must NOT turn a successful delete into a failure —
// the rows are already gone, so reporting an error would invite a retry that
// finds nothing. It also exercises the reload-failure branch itself.
func TestDeleteProjectData_ReloadsAgentsEvenWhenReloadFails(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/reload-fail")

	// A GLOBAL (project_id NULL) agent with a non-integer disabled value: it
	// survives the project-scoped delete (NULL never equals the id), so the
	// post-commit reload hits it and fails to Scan.
	_, err := store.WriteExec(
		"INSERT INTO agents (id, name, harness_id, disabled) VALUES ('bad-global', 'Bad', 'b', 'not-an-int')",
	)
	require.NoError(t, err)

	require.NoError(t, DeleteProjectData(id),
		"a failed post-commit agent reload must be logged, not returned")

	// The malformed row is global, so it is still there.
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'bad-global'").Scan(&n))
	assert.Equal(t, 1, n)
}

// TestDeleteProjectData_ScopedAgentDeleteErrorIsSurfaced pins that a failure in
// the project-scoped-agent cleanup aborts the whole transaction (the delete must
// be atomic — a half-applied project delete would strand rows). A BEFORE UPDATE
// trigger forces the promote step to fail.
func TestDeleteProjectData_ScopedAgentDeleteErrorIsSurfaced(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/agent-cleanup-fail")
	otherID := seedProjectRow(t, "/proj/agent-cleanup-other")

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := store.WriteExec(q, args...)
		require.NoError(t, err)
	}
	// A scoped agent still referenced from ANOTHER project: this is the row the
	// promote UPDATE targets, so the trigger below actually fires.
	exec("INSERT INTO agents (id, name, harness_id, project_id) VALUES ('shared', 'Shared', 'claude', ?)", id)
	exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, archived) VALUES ('sess-o', ?, 'claude', 't', 'shared', 'chat', 0)", otherID)

	exec("CREATE TRIGGER block_agent_update BEFORE UPDATE ON agents BEGIN SELECT RAISE(ABORT, 'blocked by test'); END")

	err := DeleteProjectData(id)
	require.Error(t, err, "a failure cleaning up project-scoped agents must abort the delete")
	assert.Contains(t, err.Error(), "promote still-referenced", "the error must name the failing step")

	// The transaction rolled back: the project and its agent must survive.
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM projects WHERE id = ?", id).Scan(&n))
	assert.Equal(t, 1, n, "a failed delete must roll back and keep the project row")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'shared'").Scan(&n))
	assert.Equal(t, 1, n, "a failed delete must roll back and keep the scoped agent")
}

func TestDeleteProjectData_KeepsGlobalTags(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/tagged")

	_, err := store.WriteExec("INSERT INTO session_tags (name, scope, project_id) VALUES ('global', 'global', 0)")
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO session_tags (name, scope, project_id) VALUES ('mine', 'project', ?)", id)
	require.NoError(t, err)

	require.NoError(t, DeleteProjectData(id))

	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM session_tags WHERE project_id = 0").Scan(&n))
	assert.Equal(t, 1, n, "global tags (project_id=0) must survive a project deletion")
}

func TestDeleteProjectData_RejectsGlobalSentinel(t *testing.T) {
	setupProjectDeleteDB(t)
	err := DeleteProjectData(store.GlobalScopeProjectID)
	assert.ErrorIs(t, err, ErrProjectDeleteForbidden)
}

func TestDeleteProjectData_UnknownID(t *testing.T) {
	setupProjectDeleteDB(t)
	err := DeleteProjectData(999999)
	assert.ErrorIs(t, err, ErrProjectNotFound)
}

func TestDeleteProjectData_RejectsRunningSession(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/running")
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('sess-run', ?, 'claude', 't', 'chat', 0)", id,
	)
	require.NoError(t, err)

	SetSessionRunning("sess-run", true)
	t.Cleanup(func() { SetSessionRunning("sess-run", false) })

	err = DeleteProjectData(id)
	assert.ErrorIs(t, err, ErrProjectHasRunningSessions)

	// Nothing may have been deleted.
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = 'sess-run'").Scan(&n))
	assert.Equal(t, 1, n, "a refused delete must not remove any rows")
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM projects WHERE id = ?", id).Scan(&n))
	assert.Equal(t, 1, n, "a refused delete must keep the projects row")
}

func TestDeleteProjectData_ForgetsPathCache(t *testing.T) {
	setupProjectDeleteDB(t)
	const path = "/proj/re-register"
	id := seedProjectRow(t, path)

	require.NoError(t, DeleteProjectData(id))

	// Re-registering the same path must produce a FRESH row, not the stale
	// cached id of the deleted one.
	newID, err := store.ProjectIDForPath(path)
	require.NoError(t, err)
	assert.NotEqual(t, id, newID, "the path→id cache must be evicted so re-registration gets a new id")
}

// TestDeleteProjectData_RAGPurgeDoesNotDeadlock guards the ordering between the
// DB transaction and the RAG purge. The RAG store opened by rag.Init serializes
// on the SAME global mutex as store.WriteBegin (via serviceWriteLocker), and
// that mutex is non-reentrant — so calling rag.DeleteProjectData while the
// write lock is still held self-deadlocks and wedges every later write in the
// process. The purge must run only after the lock is released.
//
// This needs a store whose locker is the production one: the default
// NewSQLiteStoreForTest uses a no-op locker and would never reproduce the
// deadlock, which is exactly how this regression slipped through the other
// tests (they leave rag.GlobalStore nil, so the purge is a no-op).
func TestDeleteProjectData_RAGPurgeDoesNotDeadlock(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/rag-deadlock")

	rs, err := rag.NewSQLiteStore(":memory:") // production locker → store.WriteLock
	require.NoError(t, err)
	defer func() { _ = rs.Close() }()

	origStore := rag.GlobalStore
	rag.GlobalStore = rs
	t.Cleanup(func() { rag.GlobalStore = origStore })

	done := make(chan error, 1)
	go func() { done <- DeleteProjectData(id) }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("DeleteProjectData deadlocked: the RAG purge ran while the write lock was still held")
	}
}

// TestDeleteProjectData_ForgetsProjectSkillRepos pins the config/disk half of a
// project deletion. A project's skill repositories live in config.yaml and on
// disk, not in a table, so the row deletions cannot reach them — and a leftover
// entry is unreachable afterwards (the settings page lists only the CURRENT
// project's repos) while the background sync keeps pulling it forever.
func TestDeleteProjectData_ForgetsProjectSkillRepos(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/with-skills")
	otherID := seedProjectRow(t, "/proj/other-skills")

	origCfg := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		skill.ResetForTest()
	})

	mine := model.SkillRepo{URL: "https://example.invalid/mine.git", Slug: "mine-repo", ProjectID: id}
	theirs := model.SkillRepo{URL: "https://example.invalid/theirs.git", Slug: "theirs-repo", ProjectID: otherID}
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/global.git", Slug: "global-repo"},
		mine,
		theirs,
	}
	require.NoError(t, os.MkdirAll(skill.RepoDirFor(mine), 0o755))

	require.NoError(t, DeleteProjectData(id))

	slugs := make([]string, 0, len(model.ConfigInstance.Skills.Repos))
	for _, r := range model.ConfigInstance.Skills.Repos {
		slugs = append(slugs, r.Slug)
	}
	assert.Equal(t, []string{"global-repo", "theirs-repo"}, slugs,
		"the deleted project's repos are dropped, everyone else's survive")

	_, statErr := os.Stat(skill.RepoDirFor(mine))
	assert.True(t, os.IsNotExist(statErr), "the deleted project's checkout is removed")
}

// TestDeleteProjectData_SkillConfigWriteFailureIsNotFatal 确认配置文件写不进去
// 时删除仍然成功。项目的行已经删掉了，这时报失败只会让用户重试一次空操作，
// 而真正要留下的信息（技能源没清干净）应该进日志。
func TestDeleteProjectData_SkillConfigWriteFailureIsNotFatal(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/skill-cfg-fail")

	origSkills := model.ConfigInstance.Skills
	t.Cleanup(func() { model.ConfigInstance.Skills = origSkills })
	model.ConfigInstance.Skills = origSkills
	model.ConfigInstance.Skills.Repos = append([]model.SkillRepo(nil), origSkills.Repos...)
	model.ConfigInstance.Skills.Repos = append(model.ConfigInstance.Skills.Repos,
		model.SkillRepo{URL: "https://example.invalid/mine.git", Slug: "mine", ProjectID: id})

	// 用一个普通文件占住 config 目录名，cfgwrite.Patch 的 MkdirAll 必然失败。
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(model.DataDir, "config"), []byte("x"), 0o644))

	require.NoError(t, DeleteProjectData(id), "a config write failure must not fail the delete")
}

// A delegation leaves nothing behind: neither the saved group nor the tables
// that hang off its lead conversation.
func TestDeleteProjectData_RemovesDelegation(t *testing.T) {
	setupProjectDeleteDB(t)
	id := seedProjectRow(t, "/proj/delegate")
	otherID := seedProjectRow(t, "/proj/keep")
	for _, q := range []string{
		"INSERT INTO delegate_groups (id, project_id, name, config_json) VALUES ('g', ?1, 'G', '{}'), ('keep', ?2, 'G', '{}')",
		"INSERT INTO chat_sessions (id, project_id, backend, title, session_type, group_id) VALUES ('lead', ?1, 'claude', 't', 'chat', ''), ('dm', ?1, 'claude', 't', 'delegate_member', 'lead')",
		"INSERT INTO delegate_sessions (session_id, group_id, group_name, snapshot_json) SELECT 'lead', 'g', 'G', '{}' WHERE ?1 != ?2",
		"INSERT INTO delegate_members (session_id, lead_session_id, member_id) SELECT 'dm', 'lead', 'm' WHERE ?1 != ?2",
		"INSERT INTO delegate_batches (id, lead_session_id, queue_id) SELECT 'b', 'lead', 'q' WHERE ?1 != ?2",
		"INSERT INTO delegate_tasks (id, batch_id, lead_session_id, member_id, member_name, kind, task) SELECT 't', 'b', 'lead', 'm', 'M', 'execute', 'x' WHERE ?1 != ?2",
	} {
		_, err := store.WriteExec(q, id, otherID)
		require.NoError(t, err)
	}
	require.NoError(t, DeleteProjectData(id))
	for _, table := range []string{"delegate_sessions", "delegate_members", "delegate_batches", "delegate_tasks"} {
		var n int
		require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n))
		assert.Zero(t, n, table)
	}
	assert.Zero(t, countRows(t, "delegate_groups", id))
	assert.Equal(t, 1, countRows(t, "delegate_groups", otherID))
}
