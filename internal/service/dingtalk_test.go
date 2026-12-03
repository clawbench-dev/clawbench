package service_test

import (
	"database/sql"
	"errors"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupTestDBForDingTalk creates an in-memory SQLite with dingtalk tables.
func setupTestDBForDingTalk(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS dingtalk_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			conversation_id TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			last_session_id TEXT NOT NULL DEFAULT '',
			bound_session_id TEXT NOT NULL DEFAULT '',
			sync_session_id TEXT NOT NULL DEFAULT '',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

func TestDingTalkSubscribers_CRUD(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Test Upsert
	err := service.UpsertDingTalkSubscriber("test_user1", "conv_1", "Test User 1", "stream")
	require.NoError(t, err)

	// Test Get
	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	found := false
	for _, s := range subs {
		if s.UserID == "test_user1" {
			found = true
			if s.ConversationID != "conv_1" {
				t.Errorf("expected conversation_id conv_1, got %s", s.ConversationID)
			}
			if s.Source != "stream" {
				t.Errorf("expected source stream, got %s", s.Source)
			}
			break
		}
	}
	if !found {
		t.Error("test_user1 not found")
	}

	// Test Upsert update
	err = service.UpsertDingTalkSubscriber("test_user1", "conv_1_updated", "Updated", "manual")
	require.NoError(t, err)

	subs, _ = service.GetDingTalkSubscribers()
	for _, s := range subs {
		if s.UserID == "test_user1" {
			if s.ConversationID != "conv_1_updated" {
				t.Errorf("expected updated conv_id, got %s", s.ConversationID)
			}
			break
		}
	}

	// Test Delete
	err = service.DeleteDingTalkSubscriber("test_user1")
	require.NoError(t, err)
}

// --- GetDingTalkSubscribers nil db ---

func TestGetDingTalkSubscribers_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	subs, err := service.GetDingTalkSubscribers()
	assert.NoError(t, err)
	assert.Nil(t, subs)
}

// --- UpsertDingTalkSubscriber nil db ---

func TestUpsertDingTalkSubscriber_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	err := service.UpsertDingTalkSubscriber("user1", "conv1", "name", "stream")
	assert.NoError(t, err)
}

// --- DeleteDingTalkSubscriber nil db ---

func TestDeleteDingTalkSubscriber_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	err := service.DeleteDingTalkSubscriber("user1")
	assert.NoError(t, err)
}

// --- DeleteDingTalkSubscriber not found ---

func TestDeleteDingTalkSubscriber_NotFound(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	err := service.DeleteDingTalkSubscriber("nonexistent_user")
	assert.True(t, errors.Is(err, sql.ErrNoRows))
}

// --- MergeDingTalkConfigSubscribers ---

func TestMergeDingTalkConfigSubscribers_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	// Should not panic
	service.MergeDingTalkConfigSubscribers([]string{"user1"})
}

func TestMergeDingTalkConfigSubscribers_AddNewUsers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	service.MergeDingTalkConfigSubscribers([]string{"manual_user1", "manual_user2"})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)

	found1, found2 := false, false
	for _, s := range subs {
		if s.UserID == "manual_user1" {
			found1 = true
			assert.Equal(t, "manual", s.Source)
		}
		if s.UserID == "manual_user2" {
			found2 = true
			assert.Equal(t, "manual", s.Source)
		}
	}
	assert.True(t, found1, "manual_user1 should be present")
	assert.True(t, found2, "manual_user2 should be present")
}

func TestMergeDingTalkConfigSubscribers_RemoveStaleUsers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// First merge adds user1 and user2 as manual
	service.MergeDingTalkConfigSubscribers([]string{"manual_user1", "manual_user2"})

	// Second merge removes user2 and keeps only user1
	service.MergeDingTalkConfigSubscribers([]string{"manual_user1"})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)

	found1, found2 := false, false
	for _, s := range subs {
		if s.UserID == "manual_user1" {
			found1 = true
		}
		if s.UserID == "manual_user2" {
			found2 = true
		}
	}
	assert.True(t, found1, "manual_user1 should still be present")
	assert.False(t, found2, "manual_user2 should be removed")
}

func TestMergeDingTalkConfigSubscribers_EmptyUsers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// First add a manual user
	service.MergeDingTalkConfigSubscribers([]string{"manual_user1"})

	// Then merge with empty list — should remove the manual user
	service.MergeDingTalkConfigSubscribers([]string{})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	assert.Empty(t, subs, "no subscribers expected after removing all manual users")
}

func TestMergeDingTalkConfigSubscribers_SkipsEmptyUserID(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Merge with a mix of empty and non-empty user IDs
	service.MergeDingTalkConfigSubscribers([]string{"", "valid_user"})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)

	// Only valid_user should be present
	found := false
	for _, s := range subs {
		if s.UserID == "" {
			t.Error("empty user_id should be skipped")
		}
		if s.UserID == "valid_user" {
			found = true
		}
	}
	assert.True(t, found, "valid_user should be present")
}

func TestMergeDingTalkConfigSubscribers_DoesNotRemoveStreamSource(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Add a stream-source subscriber directly
	err := service.UpsertDingTalkSubscriber("stream_user", "conv1", "Stream User", "stream")
	require.NoError(t, err)

	// Merge with empty config list — should NOT remove stream users
	service.MergeDingTalkConfigSubscribers([]string{})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)

	found := false
	for _, s := range subs {
		if s.UserID == "stream_user" {
			found = true
			assert.Equal(t, "stream", s.Source, "stream subscriber should not be removed by merge")
		}
	}
	assert.True(t, found, "stream_user should still be present")
}

func TestMergeDingTalkConfigSubscribers_NilUsers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Should not panic with nil users list
	service.MergeDingTalkConfigSubscribers(nil)
}

func TestMergeDingTalkConfigSubscribers_UpdatesExistingManual(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Add a manual subscriber with conversation_id
	err := service.UpsertDingTalkSubscriber("manual_user", "old_conv", "Old Name", "manual")
	require.NoError(t, err)

	// Re-merge with the same user — should upsert (overwrite)
	service.MergeDingTalkConfigSubscribers([]string{"manual_user"})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)

	for _, s := range subs {
		if s.UserID == "manual_user" {
			assert.Equal(t, "manual", s.Source)
			// After merge, conversation_id and user_name are cleared (empty strings)
			assert.Equal(t, "", s.ConversationID)
			assert.Equal(t, "", s.UserName)
		}
	}
}

func TestDingTalkSubscribers_DeleteNotFound(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	err := service.DeleteDingTalkSubscriber("nonexistent_user")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestDingTalkSubscribers_MergeConfigSubscribers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Merge config users
	service.MergeDingTalkConfigSubscribers([]string{"config_user1", "config_user2"})

	// Verify they exist
	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	userIDs := make(map[string]bool)
	for _, s := range subs {
		userIDs[s.UserID] = true
		if s.UserID == "config_user1" || s.UserID == "config_user2" {
			if s.Source != "manual" {
				t.Errorf("expected source manual, got %s", s.Source)
			}
		}
	}
	if !userIDs["config_user1"] {
		t.Error("config_user1 not found")
	}
	if !userIDs["config_user2"] {
		t.Error("config_user2 not found")
	}

	// Remove one user from config and merge again
	service.MergeDingTalkConfigSubscribers([]string{"config_user1"})

	// config_user2 should be removed (was manual, no longer in config)
	subs, _ = service.GetDingTalkSubscribers()
	userIDs = make(map[string]bool)
	for _, s := range subs {
		userIDs[s.UserID] = true
	}
	if userIDs["config_user2"] {
		t.Error("config_user2 should have been removed by merge")
	}
	if !userIDs["config_user1"] {
		t.Error("config_user1 should still exist")
	}
}

func TestDingTalkSubscribers_MergeEmptyUsers(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Add a manual user first
	err := service.UpsertDingTalkSubscriber("manual_user", "conv1", "Manual", "manual")
	require.NoError(t, err)

	// Merge empty list — manual user should be removed
	service.MergeDingTalkConfigSubscribers([]string{})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	for _, s := range subs {
		if s.UserID == "manual_user" {
			t.Error("manual_user should have been removed when merging empty config")
		}
	}
}

func TestDingTalkSubscribers_MergeSkipsEmpty(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Merge with empty string in the list
	service.MergeDingTalkConfigSubscribers([]string{"valid_user", ""})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	for _, s := range subs {
		if s.UserID == "" {
			t.Error("empty user_id should have been skipped")
		}
	}
}

func TestDingTalkSubscribers_StreamSourceNotRemoved(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Add a stream-source subscriber
	err := service.UpsertDingTalkSubscriber("stream_user", "conv1", "Stream", "stream")
	require.NoError(t, err)

	// Merge empty config — stream users should NOT be removed
	service.MergeDingTalkConfigSubscribers([]string{})

	subs, err := service.GetDingTalkSubscribers()
	require.NoError(t, err)
	found := false
	for _, s := range subs {
		if s.UserID == "stream_user" {
			found = true
		}
	}
	if !found {
		t.Error("stream_user should NOT be removed by merge (only manual users are)")
	}
}

// --- Error path tests ---

func TestGetDingTalkSubscribers_QueryError(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Drop the table to cause a query error
	_, _ = db.Exec("DROP TABLE dingtalk_subscribers")

	subs, err := service.GetDingTalkSubscribers()
	assert.Error(t, err)
	assert.Nil(t, subs)
}

func TestMergeDingTalkConfigSubscribers_QueryError(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Drop the table to cause a query error in MergeDingTalkConfigSubscribers
	_, _ = db.Exec("DROP TABLE dingtalk_subscribers")

	// Should not panic
	service.MergeDingTalkConfigSubscribers([]string{"user1"})
}

func TestUpsertDingTalkSubscriber_WriteError(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Drop the table to cause a write error
	_, _ = db.Exec("DROP TABLE dingtalk_subscribers")

	err := service.UpsertDingTalkSubscriber("user1", "conv1", "name", "stream")
	assert.Error(t, err)
}

func TestDeleteDingTalkSubscriber_WriteError(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	// Drop the table to cause a write error
	_, _ = db.Exec("DROP TABLE dingtalk_subscribers")

	err := service.DeleteDingTalkSubscriber("user1")
	assert.Error(t, err)
}

// The push reverse lookup is deliberately wider than the mirror one: a chat
// that bound or last used a session owns the turn it started, so it must
// receive that turn's cards, files and fallback text. Only an explicit @
// enables the desktop-input mirror.
func TestDingTalkPushTargets_IncludeBoundAndSticky(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, service.UpsertDingTalkSubscriber("u-sync", "conv", "同步", "stream"))
	require.NoError(t, service.SetDingTalkSyncSessionID("u-sync", "s-target"))
	require.NoError(t, service.UpsertDingTalkSubscriber("u-bound", "conv", "绑定", "stream"))
	require.NoError(t, service.SetDingTalkBoundSessionID("u-bound", "s-target"))
	require.NoError(t, service.UpsertDingTalkSubscriber("u-sticky", "conv", "粘性", "stream"))
	require.NoError(t, service.SetDingTalkLastSessionID("u-sticky", "s-target"))
	require.NoError(t, service.UpsertDingTalkSubscriber("u-other", "conv", "无关", "stream"))
	require.NoError(t, service.SetDingTalkLastSessionID("u-other", "s-other"))

	pushSubs, err := service.GetDingTalkPushSubscribersForSession("s-target")
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, s := range pushSubs {
		ids[s.UserID] = true
	}
	for _, want := range []string{"u-sync", "u-bound", "u-sticky"} {
		assert.True(t, ids[want], "push targets must include %s", want)
	}
	assert.False(t, ids["u-other"], "an unrelated session must not be a target")

	// The mirror lookup stays sync-only.
	mirrorSubs, err := service.GetDingTalkSubscribersForSession("s-target")
	require.NoError(t, err)
	require.Len(t, mirrorSubs, 1)
	assert.Equal(t, "u-sync", mirrorSubs[0].UserID)
}

func TestDingTalkPushGroups_IncludeBoundAndSticky(t *testing.T) {
	db := setupTestDBForDingTalkGroups(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-sync", "同步群"))
	require.NoError(t, service.SetDingTalkGroupSyncSessionID("cid-sync", "s-target"))
	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-bound", "绑定群"))
	require.NoError(t, service.SetDingTalkGroupBoundSessionID("cid-bound", "s-target"))
	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-sticky", "粘性群"))
	require.NoError(t, service.SetDingTalkGroupLastSessionID("cid-sticky", "s-target"))
	require.NoError(t, service.UpsertDingTalkGroupTarget("cid-other", "无关群"))
	require.NoError(t, service.SetDingTalkGroupLastSessionID("cid-other", "s-other"))

	pushGroups, err := service.GetDingTalkPushGroupsForSession("s-target")
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, g := range pushGroups {
		ids[g.ConversationID] = true
	}
	for _, want := range []string{"cid-sync", "cid-bound", "cid-sticky"} {
		assert.True(t, ids[want], "push groups must include %s", want)
	}
	assert.False(t, ids["cid-other"], "an unrelated session must not be a target")

	mirrorGroups, err := service.GetDingTalkGroupsForSession("s-target")
	require.NoError(t, err)
	require.Len(t, mirrorGroups, 1)
	assert.Equal(t, "cid-sync", mirrorGroups[0].ConversationID)
}

// Only the explicit @短ID marker makes a session eligible for bidirectional
// sync. Sticky and /bind targets address inbound messages but do not create a
// reverse lookup; a newer @ replaces the previous one.
func TestDingTalkSyncSession_ExplicitAtOnly(t *testing.T) {
	db := setupTestDBForDingTalk(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, service.UpsertDingTalkSubscriber("u1", "conv1", "甲", "stream"))
	require.NoError(t, service.SetDingTalkLastSessionID("u1", "s-sticky"))
	require.NoError(t, service.SetDingTalkBoundSessionID("u1", "s-bound"))

	for _, sid := range []string{"s-sticky", "s-bound"} {
		subs, err := service.GetDingTalkSubscribersForSession(sid)
		require.NoError(t, err)
		require.Empty(t, subs, "%s must not enable session sync", sid)
	}

	require.NoError(t, service.SetDingTalkSyncSessionID("u1", "s-at-1"))
	subs, err := service.GetDingTalkSubscribersForSession("s-at-1")
	require.NoError(t, err)
	require.Len(t, subs, 1)
	assert.Equal(t, "u1", subs[0].UserID)

	// A second @ to another session replaces the first; one chat syncs one.
	require.NoError(t, service.SetDingTalkSyncSessionID("u1", "s-at-2"))
	old, err := service.GetDingTalkSubscribersForSession("s-at-1")
	require.NoError(t, err)
	require.Empty(t, old, "the old @ session must stop being synced")
	fresh, err := service.GetDingTalkSubscribersForSession("s-at-2")
	require.NoError(t, err)
	require.Len(t, fresh, 1)
}
