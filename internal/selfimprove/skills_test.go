package selfimprove

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagedSkill_CreateReadAndTraversal(t *testing.T) {
	useTempDataDir(t)

	if _, err := CreateManagedSkill(ScopeProject, 7, "dev-conventions", "开发约定", "## 测试\n\n- 放代码旁边"); err != nil {
		t.Fatalf("create: %v", err)
	}
	path, content, err := ReadManagedSkill(ScopeProject, 7, "dev-conventions")
	require.NoError(t, err)
	// 用 filepath.Join 拼期望值：Windows 上的分隔符是反斜杠，写死正斜杠的
	// 后缀断言在那边永远不成立。
	assert.True(t, strings.HasSuffix(path, filepath.Join("projects", "p7", ".clawbench", "skills", "dev-conventions", "SKILL.md")),
		"project skill must live under the project directory, got %q", path)
	assert.Contains(t, content, "description: 开发约定")

	skills, err := ListManagedSkills(7)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "dev-conventions", skills[0].Name)
	assert.Equal(t, ScopeProject, skills[0].Scope)

	// A different project must not see it.
	other, err := ListManagedSkills(8)
	require.NoError(t, err)
	assert.Empty(t, other)

	// Path traversal is refused before touching the filesystem.
	_, err = CreateManagedSkill(ScopeProject, 7, "../escape", "x", "y")
	assert.Error(t, err)
}

// A skill has no timestamp of its own: the panel's 「最近改动」 sort orders by
// the SKILL.md mtime the list reports, so that field has to be filled in and
// has to move when the file is written again.
func TestManagedSkill_UpdatedAtTracksFileMtime(t *testing.T) {
	useTempDataDir(t)

	_, err := CreateManagedSkill(ScopeProject, 7, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)

	skills, err := ListManagedSkills(7)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	require.NotNil(t, skills[0].UpdatedAt, "updatedAt must be reported when the file can be stat'ed")

	// Writing SKILL.md again moves the stamp forward (and the list has to
	// report the new one, not a cached copy). The file is the editor now, so
	// the second write is a plain file write, like a hand edit.
	before := *skills[0].UpdatedAt
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, os.WriteFile(skills[0].Path, []byte("---\nname: dev\ndescription: 开发约定\n---\n\n# 开发约定\n\n## 步骤\n\n1. 跑测试\n"), 0o644))

	after, err := ListManagedSkills(7)
	require.NoError(t, err)
	require.Len(t, after, 1)
	require.NotNil(t, after[0].UpdatedAt)
	assert.True(t, after[0].UpdatedAt.After(before))
}
