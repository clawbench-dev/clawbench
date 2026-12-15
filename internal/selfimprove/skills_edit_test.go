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

// 技能的手工编辑 / 删除 / 体检 —— 记忆那侧对应的测试在 memory_test.go 里。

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

	// A snapshot was taken, so the edit can be reverted.
	versions, err := ListVersions(ScopeProject, 4, "dev")
	require.NoError(t, err)
	require.NotEmpty(t, versions)
	assert.Equal(t, "manual", versions[0].Kind)
}

func TestEditManagedSkill_RenameMovesHistory(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n\n## 测试\n")
	require.NoError(t, err)
	_, err = Snapshot(ScopeProject, 4, "dev", "旧内容", "手工修改", "manual", "")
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

	// … and the timeline moved with it, so "看历史" is not empty after a rename.
	versions, err := ListVersions(ScopeProject, 4, "dev-rules")
	require.NoError(t, err)
	assert.NotEmpty(t, versions)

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
	_, err = Snapshot(ScopeProject, 4, "dev", "旧内容", "手工修改", "manual", "")
	require.NoError(t, err)

	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))

	// Out of the list (and injection) at once...
	_, _, err = ReadManagedSkill(ScopeProject, 4, "dev")
	assert.Error(t, err)
	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	assert.Empty(t, skills)
	assert.Empty(t, historyDirExists(t, ScopeProject, 4, "dev"))

	// ...but still recorded as deleted, with who deleted it.
	deleted := ListDeletedSkills(4)
	require.Len(t, deleted, 1)
	assert.Equal(t, "dev", deleted[0].Name)
	assert.Equal(t, DeletedByUser, deleted[0].DeletedBy)
	assert.Equal(t, "开发约定", deleted[0].Description)

	// Deleting again says "not found" rather than succeeding silently.
	assert.ErrorIs(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""), ErrSkillNotFound)
}

func TestRestoreSkill_PutsItBackWithItsHistory(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	_, err = Snapshot(ScopeProject, 4, "dev", "旧内容", "手工修改", "manual", "")
	require.NoError(t, err)
	require.NoError(t, DeleteManagedSkill(ScopeProject, 4, "dev", DeletedByUser, ""))

	require.NoError(t, RestoreSkill(ScopeProject, 4, "dev"))

	skills, err := ListManagedSkills(4)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "dev", skills[0].Name)
	assert.NotEmpty(t, historyDirExists(t, ScopeProject, 4, "dev"), "the history came back too")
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

func historyDirExists(t *testing.T, scope Scope, projectID int64, name string) []string {
	t.Helper()
	dir := historyDir(scope, projectID, name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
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

func TestRunSkillCheckup_StaleAndMismatchAndDuplicates(t *testing.T) {
	useTempDataDir(t)

	// A skill never edited: named as "从没改动过".
	_, err := CreateManagedSkill(ScopeProject, 4, "never-touched", "这套规则讲前端构建产物放哪", "# 规则\n\n## 构建\n\n- 产物放 .clawbench-web\n")
	require.NoError(t, err)

	// A skill edited long ago: "很久没改动".
	_, err = CreateManagedSkill(ScopeProject, 4, "old", "很老的规则讲测试怎么跑", "# 规则\n\n## 测试\n\n- 先评估成本\n")
	require.NoError(t, err)
	old := time.Now().AddDate(0, 0, -(skillStaleDays + 10))
	_, err = Snapshot(ScopeProject, 4, "old", "旧内容", "手工修改", "manual", "")
	require.NoError(t, err)
	// Rewrite the snapshot's timestamp so it is beyond the stale threshold.
	backdateSnapshots(t, ScopeProject, 4, "old", old)

	// Two skills whose descriptions are almost the same sentence.
	_, err = CreateManagedSkill(ScopeProject, 4, "dup-a", "这个项目的开发约定与测试怎么跑", "# A\n\n## 测试\n\n- 先评估成本\n")
	require.NoError(t, err)
	_, err = CreateManagedSkill(ScopeProject, 4, "dup-b", "这个项目的开发约定与测试怎么跑一", "# B\n\n## 测试\n\n- 先评估成本\n")
	require.NoError(t, err)

	// A description naming something the body never mentions.
	_, err = CreateManagedSkill(ScopeProject, 4, "mismatch", "讲发布流程", "# 规则\n\n## 构建\n\n- 产物放 .clawbench-web\n")
	require.NoError(t, err)

	rep := RunSkillCheckup(4, time.Now())
	assert.Equal(t, 5, rep.Total)
	assert.GreaterOrEqual(t, rep.NeverEdited, 1)

	names := func(items []SkillCheckupItem) []string {
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.Name)
		}
		return out
	}
	assert.Contains(t, names(rep.Stale), "old", "edited long ago")
	assert.Contains(t, names(rep.Stale), "never-touched", "never edited")
	// Both "never edited" and "not edited for ages" land in the same list (they
	// are the same actionable hint: go look at it); the counters tell them apart.
	// Only "old" has a backdated snapshot, the other four were just created.
	assert.Equal(t, 4, rep.NeverEdited)
	assert.Equal(t, 1, rep.StaleCount)

	require.NotEmpty(t, rep.Duplicates)
	assert.Equal(t, []string{"dup-a", "dup-b"}, rep.Duplicates[0].Names)

	assert.Contains(t, names(rep.Mismatched), "mismatch", "description names 发布流程, body does not")
}

// backdateSnapshots rewrites a skill's snapshot timestamps so a test can create
// an old version without waiting.
func backdateSnapshots(t *testing.T, scope Scope, projectID int64, name string, at time.Time) {
	t.Helper()
	dir := historyDir(scope, projectID, name)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		require.NoError(t, err)
		var v Version
		require.NoError(t, json.Unmarshal(raw, &v))
		v.At = at
		out, err := json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, out, 0o600))
	}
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
