package selfimprove

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistory_SnapshotListAndPrevious(t *testing.T) {
	useTempDataDir(t)
	scope, pid, name := ScopeProject, int64(3), "dev-conventions"

	v1, err := Snapshot(scope, pid, name, "a\nb", "最初创建", "initial", "")
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	v2, err := Snapshot(scope, pid, name, "a\nb\nc", "补了一行", "apply", "sg-1")
	require.NoError(t, err)

	versions, err := ListVersions(scope, pid, name)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, v2.ID, versions[0].ID, "newest first")

	prev, ok := PreviousVersion(scope, pid, name, v2.ID)
	require.True(t, ok)
	assert.Equal(t, v1.ID, prev.ID)

	_, ok = PreviousVersion(scope, pid, name, v1.ID)
	assert.False(t, ok, "oldest version has no previous")

	_, content, err := ReadVersion(scope, pid, name, v1.ID)
	require.NoError(t, err)
	assert.Equal(t, "a\nb", content)
}

func TestHistory_PruneByCountAndAge(t *testing.T) {
	useTempDataDir(t)
	scope, pid, name := ScopeGlobal, int64(0), "rules"

	for range 5 {
		_, err := Snapshot(scope, pid, name, "v", "x", "apply", "")
		require.NoError(t, err)
		time.Sleep(2 * time.Millisecond)
	}
	// Manually age one snapshot beyond 30 days.
	versions, err := ListVersions(scope, pid, name)
	require.NoError(t, err)
	oldest := versions[len(versions)-1]
	meta := filepath.Join(historyDir(scope, pid, name), oldest.ID+".json")
	aged := oldest
	aged.At = time.Now().AddDate(0, 0, -40)
	raw, err := json.MarshalIndent(aged, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(meta, raw, 0o644))

	require.NoError(t, PruneHistory(scope, pid, name, 3, 30))
	left, err := ListVersions(scope, pid, name)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(left), 3, "count limit")
	for _, v := range left {
		assert.True(t, v.At.After(time.Now().AddDate(0, 0, -31)), "aged version removed")
	}
}

func TestHistory_RevertKeepsCurrentAsSnapshot(t *testing.T) {
	useTempDataDir(t)
	scope, pid, name := ScopeProject, int64(9), "dev-conventions"
	if _, err := CreateManagedSkill(scope, pid, name, "开发约定", "## 测试\n\n- 旧规则"); err != nil {
		t.Fatal(err)
	}
	first, err := Snapshot(scope, pid, name, "# 旧\n\n- 旧规则", "最初创建", "initial", "")
	require.NoError(t, err)
	// Current file differs from the snapshot; reverting must bring it back and
	// must first snapshot the current content.
	path, _ := ManagedSkillPath(scope, pid, name)
	require.NoError(t, writeFileAtomic(path, []byte("# 新\n\n- 新规则")))

	v, err := Revert(scope, pid, name, first.ID)
	require.NoError(t, err)
	assert.Equal(t, "revert", v.Kind)

	_, content, err := ReadManagedSkill(scope, pid, name)
	require.NoError(t, err)
	assert.Equal(t, "# 旧\n\n- 旧规则", content)

	versions, err := ListVersions(scope, pid, name)
	require.NoError(t, err)
	// initial + revert-backup + revert
	assert.Len(t, versions, 3)
	kinds := map[string]bool{}
	for _, ver := range versions {
		kinds[ver.Kind] = true
	}
	assert.True(t, kinds["revert-backup"])
	assert.True(t, kinds["revert"])
}

func TestManager_HistoryVersionDetailRevert(t *testing.T) {
	useTempDataDir(t)
	// Create a managed skill and two snapshots under it.
	dir := ManagedScopeDir(ScopeProject, 1)
	require.NotEmpty(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "cli"), 0o755))
	skillPath := filepath.Join(dir, "cli", "SKILL.md")
	v1Content := "---\nname: cli\ndescription: d\n---\n\n# cli\n\n- a\n"
	v2Content := "---\nname: cli\ndescription: d\n---\n\n# cli\n\n- a\n- b\n"
	require.NoError(t, os.WriteFile(skillPath, []byte(v1Content), 0o600))
	v1, err := Snapshot(ScopeProject, 1, "cli", v1Content, "v1", "apply", "")
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	require.NoError(t, os.WriteFile(skillPath, []byte(v2Content), 0o600))
	v2, err := Snapshot(ScopeProject, 1, "cli", v2Content, "v2", "apply", "")
	require.NoError(t, err)

	m := Default()
	history := m.History(1)
	require.Len(t, history, 1)
	assert.Equal(t, "cli", history[0].Name)
	assert.Equal(t, v2.ID, history[0].Versions[0].ID)
	assert.True(t, history[0].Versions[0].Current)

	detail, err := m.VersionDetail(1, "cli", v2.ID)
	require.NoError(t, err)
	assert.Equal(t, v2Content, detail.Content)
	require.NotNil(t, detail.PreviousVersion)
	assert.Equal(t, v1.ID, detail.PreviousVersion.ID)
	assert.NotEmpty(t, detail.Diff)

	// Unknown skill and unknown version both fail.
	_, err = m.VersionDetail(1, "nope", v2.ID)
	assert.Error(t, err)
	_, err = m.VersionDetail(1, "cli", "20990101-000000")
	assert.Error(t, err)

	// Revert restores the v1 content on disk.
	require.NoError(t, m.RevertSkill(1, "cli", v1.ID))
	got, err := os.ReadFile(skillPath)
	require.NoError(t, err)
	assert.Equal(t, v1Content, string(got))
	assert.Error(t, m.RevertSkill(1, "cli", "20990101-000000"))
}

func TestManager_StopAndRecoverWriting(t *testing.T) {
	useTempDataDir(t)
	m := Default()
	m.Stop() // idempotent on a manager that never started
	// A suggestion stuck in "writing" (the process died mid-apply) goes back
	// to "agreed" on recovery.
	require.NoError(t, SaveSuggestion(Suggestion{ID: "w1", ProjectID: 1, Status: StatusWriting, CreatedAt: time.Now()}))
	m.RecoverWriting()
	list, _ := ListSuggestions(1, StatusAgreed)
	for _, s := range list {
		if s.ID == "w1" {
			return
		}
	}
	t.Fatal("writing suggestion was not moved back to agreed")
}
