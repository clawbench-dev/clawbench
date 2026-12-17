package selfimprove

import (
	"path/filepath"
	"strings"
	"testing"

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
	assert.True(t, strings.HasSuffix(path, filepath.Join("self-improve", "skills", "p7", "dev-conventions", "SKILL.md")),
		"skill path = %q", path)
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
