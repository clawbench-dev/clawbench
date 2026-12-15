package selfimprove

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A delete is not a purge: it marks the entry, starts the retention clock, and
// keeps the record visible with who deleted it and why.
func TestDeleteMemory_RecordsWhoAndWhy(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	ai, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "产物目录", "构建产物输出到 .clawbench-web/。", now), now)
	require.NoError(t, err)
	user, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "端口", "主服务端口是 20000。", now), now)
	require.NoError(t, err)

	require.NoError(t, DeleteMemory(ScopeProject, 2, ai.ID, DeletedByAI, "跟已有的这条冲突", now.Add(time.Hour)))
	require.NoError(t, DeleteMemory(ScopeProject, 2, user.ID, DeletedByUser, "", now.Add(time.Hour)))

	entries, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	byID := map[string]MemoryEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	assert.Equal(t, DeletedByAI, byID[ai.ID].DeletedBy)
	assert.Equal(t, "跟已有的这条冲突", byID[ai.ID].DeletedReason)
	assert.Equal(t, DeletedByUser, byID[user.ID].DeletedBy)
	assert.Empty(t, byID[user.ID].DeletedReason)

	// Deleted entries leave injection right away.
	g, p := ListLiveMemory(2)
	assert.Empty(t, g)
	assert.Empty(t, p)
}

// Restoring clears the whole deleted state, so the entry is exactly a live one
// again (not a half-restored row that still carries a reason or a label).
func TestRestoreMemory_ClearsDeletedState(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	e, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "端口", "20000", now), now)
	require.NoError(t, err)

	require.NoError(t, DeleteMemory(ScopeProject, 2, e.ID, DeletedByAI, "为什么", now.Add(time.Hour)))
	require.NoError(t, RestoreMemory(ScopeProject, 2, e.ID, now.Add(2*time.Hour)))

	entries, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Nil(t, entries[0].ArchivedAt)
	assert.Empty(t, entries[0].DeletedBy)
	assert.Empty(t, entries[0].DeletedReason)
	assert.True(t, entries[0].Live())
}

// The purge is the only place an entry is really thrown away, and it only
// touches entries whose retention window has run out.
func TestPurgeDeletedMemory_OnlyPastTheWindow(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	old, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "旧的", "旧的这条", now), now)
	require.NoError(t, err)
	fresh, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "新的", "新的这条", now), now)
	require.NoError(t, err)
	live, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "活的", "还在生效", now), now)
	require.NoError(t, err)

	require.NoError(t, DeleteMemory(ScopeProject, 2, old.ID, DeletedByUser, "", now.AddDate(0, 0, -8)))
	require.NoError(t, DeleteMemory(ScopeProject, 2, fresh.ID, DeletedByUser, "", now.AddDate(0, 0, -1)))

	// With a 7-day window, the one deleted 8 days ago is past it and the one
	// deleted yesterday is not.
	cutoff := now.AddDate(0, 0, -7)
	removed, err := PurgeDeletedMemory(ScopeProject, 2, cutoff)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	entries, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	assert.NotContains(t, ids, old.ID, "an entry past its window is really gone")
	assert.Contains(t, ids, fresh.ID, "an entry still inside the window stays")
	assert.Contains(t, ids, live.ID, "a live entry is never touched")
}

// PurgeExpiredDeletions walks every memory file and the deleted skills, using
// the configured window (default 7 days).
func TestPurgeExpiredDeletions_UsesTheConfiguredWindow(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	globalOld, _, err := UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "全局旧", "旧的", now), now)
	require.NoError(t, err)
	require.NoError(t, DeleteMemory(ScopeGlobal, 0, globalOld.ID, DeletedByUser, "", now))

	// Default window is 7 days: a delete 8 days ago is past it, 6 is not.
	removed, err := PurgeExpiredDeletions(now.AddDate(0, 0, 6))
	require.NoError(t, err)
	assert.Equal(t, 0, removed)

	removed, err = PurgeExpiredDeletions(now.AddDate(0, 0, 8))
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
}

// parseMemoryScopeFile is what lets the purge find the memory files without
// guessing project ids: every name shape maps to a scope.
func TestParseMemoryScopeFile(t *testing.T) {
	scope, pid, ok := parseMemoryScopeFile("global.json")
	assert.True(t, ok)
	assert.Equal(t, ScopeGlobal, scope)
	assert.Equal(t, int64(0), pid)

	scope, pid, ok = parseMemoryScopeFile("p7.json")
	assert.True(t, ok)
	assert.Equal(t, ScopeProject, scope)
	assert.Equal(t, int64(7), pid)

	_, _, ok = parseMemoryScopeFile("global.md")
	assert.False(t, ok)
	_, _, ok = parseMemoryScopeFile("notes.json")
	assert.False(t, ok)
}

// The 清空 button: every deleted entry is thrown away right now, without waiting
// for the retention window. Live entries are never touched — that is the whole
// difference between "delete" and "clear".
func TestClearDeletedMemory_DropsOnlyDeleted(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	kept, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "还在", "还在生效", now), now)
	require.NoError(t, err)
	gone, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "删了", "已经删了", now), now)
	require.NoError(t, err)
	require.NoError(t, DeleteMemory(ScopeProject, 2, gone.ID, DeletedByUser, "", now))

	removed, err := ClearDeletedMemory(ScopeProject, 2)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	entries, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, kept.ID, entries[0].ID, "a live entry survives a clear")
}

// Clear only touches the scope it was asked about: one project's 清空 does not
// reach another project's deleted entries.
func TestClearDeletedMemory_ScopeIsolated(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	mine, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "我的", "本项目删的", now), now)
	require.NoError(t, err)
	theirs, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "他的", "别的项目删的", now), now)
	require.NoError(t, err)
	require.NoError(t, DeleteMemory(ScopeProject, 2, mine.ID, DeletedByUser, "", now))
	require.NoError(t, DeleteMemory(ScopeProject, 3, theirs.ID, DeletedByUser, "", now))

	removed, err := ClearDeletedMemory(ScopeProject, 2)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	other, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	require.Len(t, other, 1, "the other project's deleted entry is untouched")
}

// The 清空 button on the skill tab: deleted skills disappear at once.
func TestClearDeletedSkills(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))
	require.Len(t, ListDeletedSkills(4), 1)

	removed, err := ClearDeletedSkills(4)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.Empty(t, ListDeletedSkills(4))
}
