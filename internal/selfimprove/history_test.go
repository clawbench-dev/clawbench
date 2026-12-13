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

	for i := 0; i < 5; i++ {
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
