package selfimprove

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 技能的手工编辑 / 删除 —— 记忆那侧对应的测试在 memory_test.go 里。

func TestEditManagedSkill_DescriptionOnly(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "旧简介", "# 开发约定\n\n## 测试\n\n- 跑测试前先评估成本\n")
	require.NoError(t, err)
	_, before, err := ReadManagedSkill(ScopeProject, 4, "dev")
	require.NoError(t, err)

	got, err := EditManagedSkill(ScopeProject, 4, "dev", "", "新简介：这个项目的开发约定")
	require.NoError(t, err)
	assert.Equal(t, "新简介：这个项目的开发约定", got.Description)

	_, after, err := ReadManagedSkill(ScopeProject, 4, "dev")
	require.NoError(t, err)
	assert.Contains(t, after, "description: 新简介：这个项目的开发约定")
	// The body is byte-identical: only the description line changed.
	assert.Contains(t, after, "## 测试\n\n- 跑测试前先评估成本")
	assert.NotEqual(t, before, after)
}

func TestEditManagedSkill_RenameMovesSkill(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n\n## 测试\n")
	require.NoError(t, err)

	got, err := EditManagedSkill(ScopeProject, 4, "dev", "dev-rules", "")
	require.NoError(t, err)
	assert.Equal(t, "dev-rules", got.Name)

	// Old name is gone, new name exists …
	_, _, err = ReadManagedSkill(ScopeProject, 4, "dev")
	assert.Error(t, err)
	_, content, err := ReadManagedSkill(ScopeProject, 4, "dev-rules")
	require.NoError(t, err)
	assert.Contains(t, content, "## 测试")

	// A rename must not land on top of an existing skill.
	_, err = CreateManagedSkill(ScopeProject, 4, "other", "别的", "# 别的\n")
	require.NoError(t, err)
	_, err = EditManagedSkill(ScopeProject, 4, "dev-rules", "other", "")
	assert.ErrorIs(t, err, ErrSkillNameTaken)
}

func TestEditManagedSkill_RejectsBadName(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)

	_, err = EditManagedSkill(ScopeProject, 4, "dev", "../escape", "")
	assert.Error(t, err)
	_, err = EditManagedSkill(ScopeProject, 4, "missing", "", "x")
	assert.ErrorIs(t, err, ErrSkillNotFound)
}

func TestDeleteManagedSkill_LeavesListButStaysRestorable(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)

	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))

	// Out of the list (and injection) at once...
	_, _, err = ReadManagedSkill(ScopeProject, 4, "dev")
	assert.Error(t, err)
	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	assert.Empty(t, skills)

	// ...but still recorded as deleted, with who deleted it.
	deleted := ListDeletedSkills(4)
	require.Len(t, deleted, 1)
	assert.Equal(t, "dev", deleted[0].Name)
	assert.Equal(t, DeletedByUser, deleted[0].DeletedBy)
	assert.Equal(t, "开发约定", deleted[0].Description)

	// Deleting again says "not found" rather than succeeding silently.
	assert.ErrorIs(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""), ErrSkillNotFound)
}

func TestRestoreSkill_PutsItBack(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))

	require.NoError(t, RestoreSkill(ScopeProject, 4, "dev"))

	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "dev", skills[0].Name)
	assert.Empty(t, ListDeletedSkills(4))
}

func TestPurgeDeletedSkills_OnlyPastTheWindow(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))

	// Move the recorded deletion time back past a 7-day window.
	metaPath := filepath.Join(DeletedSkillsRoot(), "project-p4", "dev.json")
	old := DeletedSkill{
		Name: "dev", Scope: ScopeProject, ProjectID: 4,
		DeletedAt: time.Now().AddDate(0, 0, -8), DeletedBy: DeletedByUser,
	}
	encoded, err := json.MarshalIndent(old, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(metaPath, encoded, 0o600))
	removed, err := PurgeDeletedSkills(time.Now().AddDate(0, 0, -7))
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.Empty(t, ListDeletedSkills(4))
}

func TestReplaceFrontmatterDescription_KeepsOtherKeys(t *testing.T) {
	in := "---\nname: dev\ndescription: 旧\ntags: [a, b]\n---\n\n# 标题\n"
	out, err := replaceFrontmatterDescription(in, "新：简介")
	require.NoError(t, err)
	assert.Contains(t, out, `description: 新：简介`)
	assert.Contains(t, out, "tags: [a, b]", "unknown frontmatter keys are left alone")
	assert.Contains(t, out, "# 标题", "body untouched")
	// Quoting: a colon inside the value must not break the YAML line.
	assert.True(t, strings.Contains(out, `description: "新：简介"`) || strings.Contains(out, `description: 新：简介`))
}

// TestEditManagedSkill_RenameUpdatesFrontmatterName: the scanner reads a
// skill's NAME from the frontmatter, so a rename that only moved the directory
// would make the skill vanish from the list (name != dir → warned and treated
// as unusable for the slash-command menu).
func TestEditManagedSkill_RenameUpdatesFrontmatterName(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)

	got, err := EditManagedSkill(ScopeProject, 4, "dev", "dev-rules", "")
	require.NoError(t, err)
	assert.Equal(t, "dev-rules", got.Name)

	_, content, err := ReadManagedSkill(ScopeProject, 4, "dev-rules")
	require.NoError(t, err)
	assert.Contains(t, content, "name: dev-rules")

	// And it is listed under the new name.
	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, s.Name)
	}
	assert.Contains(t, names, "dev-rules")
	assert.NotContains(t, names, "dev")
}

func TestRestoreSkill_ConflictWhenNameTaken(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))
	// Recreate a live skill with the same name before restoring the old one.
	_, err = CreateManagedSkill(ScopeProject, 4, "dev", "新的", "# 新的\n")
	require.NoError(t, err)

	err = RestoreSkill(ScopeProject, 4, "dev")
	assert.ErrorIs(t, err, ErrSkillRestoreConflict)
	// The live one is untouched and the deleted one is still waiting.
	_, content, err := ReadManagedSkill(ScopeProject, 4, "dev")
	require.NoError(t, err)
	assert.Contains(t, content, "# 新的")
	assert.Len(t, ListDeletedSkills(4), 1)
}

func TestClearDeletedSkills_RemovesOrphanDirectory(t *testing.T) {
	useTempDataDir(t)
	orphan := filepath.Join(DeletedSkillsRoot(), "project-p4", "ghost")
	require.NoError(t, os.MkdirAll(orphan, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(orphan, "SKILL.md"), []byte("---\nname: ghost\ndescription: x\n---\n\nb\n"), 0o644))

	_, err := ClearDeletedSkills(4)
	require.NoError(t, err)
	_, err = os.Stat(orphan)
	assert.True(t, os.IsNotExist(err), "orphan directory must be removed by clear")
}

func TestPurgeDeletedSkills_RemovesExpiredOrphanDirectory(t *testing.T) {
	useTempDataDir(t)
	orphan := filepath.Join(DeletedSkillsRoot(), "project-p4", "ghost")
	require.NoError(t, os.MkdirAll(orphan, 0o755))
	// No expired deletion in this scope: the orphan has no deletion time of
	// its own, so it waits for the next purge that does expire something.
	removed, err := PurgeDeletedSkills(time.Now().AddDate(0, 0, -7))
	require.NoError(t, err)
	assert.Equal(t, 0, removed)
	_, err = os.Stat(orphan)
	assert.False(t, os.IsNotExist(err))

	// With an expired deletion in the same scope the orphan goes too.
	_, err = CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))
	metaPath := filepath.Join(DeletedSkillsRoot(), "project-p4", "dev.json")
	encoded, err := json.MarshalIndent(DeletedSkill{Name: "dev", Scope: ScopeProject, ProjectID: 4, DeletedAt: time.Now().AddDate(0, 0, -8), DeletedBy: DeletedByUser}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(metaPath, encoded, 0o600))
	removed, err = PurgeDeletedSkills(time.Now().AddDate(0, 0, -7))
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	_, err = os.Stat(orphan)
	assert.True(t, os.IsNotExist(err), "orphan directory must be purged")
}

// Directory name is the identity: a frontmatter name that drifted from the
// directory must not hide or mis-address the skill.
func TestListManagedSkills_DirNameIsIdentity(t *testing.T) {
	useTempDataDir(t)
	dir := filepath.Join(ManagedScopeDir(ScopeProject, 4), "deploy-dir")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: other-name\ndescription: drifted\n---\n\n# body\n"), 0o644))

	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "deploy-dir", skills[0].Name)
	assert.Equal(t, "other-name", skills[0].FrontmatterName)

	// PATCH / DELETE address the skill by its directory name.
	got, err := EditManagedSkill(ScopeProject, 4, skills[0].Name, "", "新简介")
	require.NoError(t, err)
	assert.Equal(t, "deploy-dir", got.Name)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, skills[0].Name, DeletedByUser, ""))
	deleted := ListDeletedSkills(4)
	require.Len(t, deleted, 1)
	assert.Equal(t, "deploy-dir", deleted[0].Name)
}

// ── 回收站单条彻底删除（卡片上的删除按钮） ───────────────────────────────

// 只删这一个技能：它的目录和元数据都没了，同一作用域里别的已删除技能留着。
func TestPurgeDeletedSkill_OnlyThatOne(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "gone", "要删的", "# 要删的\n")
	require.NoError(t, err)
	_, err = CreateManagedSkill(ScopeProject, 4, "keep", "留着的", "# 留着的\n")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "gone", DeletedByUser, ""))
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "keep", DeletedByUser, ""))

	require.NoError(t, PurgeDeletedSkill(ScopeProject, 4, "gone"))

	deleted := ListDeletedSkills(4)
	require.Len(t, deleted, 1)
	assert.Equal(t, "keep", deleted[0].Name, "other trashed skills stay")
	// 目录和元数据都真的没了。
	dir := filepath.Join(DeletedSkillsRoot(), "project-p4", "gone")
	_, statErr := os.Stat(dir)
	assert.True(t, os.IsNotExist(statErr), "the skill directory must be gone")
	_, metaErr := os.Stat(dir + ".json")
	assert.True(t, os.IsNotExist(metaErr), "the metadata sidecar must be gone too")
}

// 不存在的技能报 ErrSkillNotFound（路由映射成 404），不静默成功。
func TestPurgeDeletedSkill_UnknownIsNotFound(t *testing.T) {
	useTempDataDir(t)
	assert.ErrorIs(t, PurgeDeletedSkill(ScopeProject, 4, "nope"), ErrSkillNotFound)
	// 非法名字也是 not found，不会去删别的路径。
	assert.ErrorIs(t, PurgeDeletedSkill(ScopeProject, 4, "../escape"), ErrSkillNotFound)
}
