package service_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// setupTestDBForDingTalkGroups builds the two conversation-scoped tables the
// group feature needs, mirroring the production schema in database.go.
func setupTestDBForDingTalkGroups(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS dingtalk_group_targets (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			conversation_id  TEXT NOT NULL UNIQUE,
			group_name       TEXT NOT NULL DEFAULT '',
			last_session_id  TEXT NOT NULL DEFAULT '',
			bound_session_id TEXT NOT NULL DEFAULT '',
			sync_session_id  TEXT NOT NULL DEFAULT '',
			updated_at       DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_dingtalk_group_conv ON dingtalk_group_targets(conversation_id);
		CREATE TABLE IF NOT EXISTS dingtalk_group_members (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			conversation_id TEXT NOT NULL,
			user_id         TEXT NOT NULL,
			user_name       TEXT NOT NULL DEFAULT '',
			updated_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_dingtalk_group_member ON dingtalk_group_members(conversation_id, user_id);
	`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

func TestDingTalkGroupTargets_SharedSessionPerConversation(t *testing.T) {
	db := setupTestDBForDingTalkGroups(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-group-1", "研发大群"))
	// Re-upsert (every later message re-registers) must keep the row unique and
	// refresh the title rather than duplicating the group.
	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-group-1", "研发大群(改名)"))

	// The sticky target is per conversation: two members' turns advance the
	// same session, which is what "one group shares one session" means here.
	require.NoError(t, service.SetDingTalkGroupLastSessionID("cid-group-1", "session-shared"))
	got, err := service.GetDingTalkGroupLastSessionID("cid-group-1")
	require.NoError(t, err)
	assert.Equal(t, "session-shared", got)

	// The /bind pin lives beside it and wins over the sticky target.
	_, err = service.GetDingTalkGroupBoundSessionID("cid-group-1")
	require.NoError(t, err)
	require.NoError(t, service.SetDingTalkGroupBoundSessionID("cid-group-1", "session-pinned"))
	bound, err := service.GetDingTalkGroupBoundSessionID("cid-group-1")
	require.NoError(t, err)
	assert.Equal(t, "session-pinned", bound)

	// Only the explicit @ marker enables bidirectional sync. A sticky or
	// /bind-pinned group still routes inbound messages but must not receive a
	// session's reply or input mirror.
	sticky, err := service.GetDingTalkGroupsForSession("session-shared")
	require.NoError(t, err)
	require.Empty(t, sticky, "sticky target must not enable session sync")
	pinned, err := service.GetDingTalkGroupsForSession("session-pinned")
	require.NoError(t, err)
	require.Empty(t, pinned, "/bind target must not enable session sync")

	require.NoError(t, service.SetDingTalkGroupSyncSessionID("cid-group-1", "session-at"))
	synced, err := service.GetDingTalkGroupsForSession("session-at")
	require.NoError(t, err)
	require.Len(t, synced, 1)
	assert.Equal(t, "cid-group-1", synced[0].ConversationID)
	assert.Equal(t, "研发大群(改名)", synced[0].GroupName)

	// A newer @ replaces the old marker: one group syncs one session at a time.
	require.NoError(t, service.SetDingTalkGroupSyncSessionID("cid-group-1", "session-new"))
	old, err := service.GetDingTalkGroupsForSession("session-at")
	require.NoError(t, err)
	require.Empty(t, old, "an old @ session must stop being synced")
	fresh, err := service.GetDingTalkGroupsForSession("session-new")
	require.NoError(t, err)
	require.Len(t, fresh, 1)

	require.NoError(t, service.ClearDingTalkGroupBoundSessionID("cid-group-1"))
	bound, err = service.GetDingTalkGroupBoundSessionID("cid-group-1")
	require.NoError(t, err)
	assert.Empty(t, bound)
}

func TestDingTalkGroupMembers_DedupPerConversation(t *testing.T) {
	db := setupTestDBForDingTalkGroups(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, service.RecordDingTalkGroupMember("cid-group-1", "staff-a", "甲"))
	require.NoError(t, service.RecordDingTalkGroupMember("cid-group-1", "staff-a", "甲(改名)"))
	require.NoError(t, service.RecordDingTalkGroupMember("cid-group-1", "staff-b", "乙"))
	require.NoError(t, service.RecordDingTalkGroupMember("cid-group-2", "staff-c", "丙"))

	members, err := service.GetDingTalkGroupMembers("cid-group-1")
	require.NoError(t, err)
	require.Len(t, members, 2, "a member speaking twice must not double the fallback fan-out")
	byID := map[string]string{}
	for _, m := range members {
		byID[m.UserID] = m.UserName
	}
	assert.Equal(t, "甲(改名)", byID["staff-a"])
	assert.Equal(t, "乙", byID["staff-b"])

	other, err := service.GetDingTalkGroupMembers("cid-group-2")
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "staff-c", other[0].UserID)
}

func TestDingTalkGroupTargets_UnknownConversationIsEmpty(t *testing.T) {
	db := setupTestDBForDingTalkGroups(t)
	defer func() { _ = db.Close() }()

	last, err := service.GetDingTalkGroupLastSessionID("cid-never-seen")
	require.NoError(t, err)
	assert.Empty(t, last, "a group with no recorded turn must fall back to the /ls hint, not error")

	groups, err := service.GetDingTalkGroupsForSession("session-with-no-group")
	require.NoError(t, err)
	assert.Empty(t, groups)
}

func TestDingTalkGroupTargets_NilDBIsNoOp(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	assert.NoError(t, service.UpsertDingTalkGroupTarget("cid", "name"))
	assert.NoError(t, service.RecordDingTalkGroupMember("cid", "staff", "nick"))
	assert.NoError(t, service.SetDingTalkGroupBoundSessionID("cid", "session"))
	_, err := service.GetDingTalkGroupLastSessionID("cid")
	assert.NoError(t, err)
}
