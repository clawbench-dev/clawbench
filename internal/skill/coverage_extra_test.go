package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestSkillNameSetAndPruneCallbacks(t *testing.T) {
	ownDir, _, reg := setupRegistry(t)
	origPruner := pruneSkills
	origPaths := projectPathsForPrune
	t.Cleanup(func() {
		pruneSkills = origPruner
		projectPathsForPrune = origPaths
	})

	// 未扫描（空注册表）时返回 nil，不能拿空集合去清理。
	require.Nil(t, reg.SkillNameExists())

	writeSkill(t, ownDir, "mine", "---\nname: mine\ndescription: own\n---\n")

	// 注册清理回调与项目路径回调。
	var prunedExists func(string) bool
	pruneCalls := 0
	RegisterSkillPruner(func(exists func(string) bool) {
		pruneCalls++
		prunedExists = exists
	})
	require.NotNil(t, pruneSkills)

	projectDir := t.TempDir()
	writeSkill(t, filepath.Join(projectDir, ".agents", "skills"), "projskill", "---\nname: projskill\ndescription: p\n---\n")
	RegisterProjectPathsForPrune(func() []string { return []string{projectDir} })
	require.NotNil(t, projectPathsForPrune)

	reg.ScanAll()
	require.Equal(t, 1, pruneCalls)
	require.NotNil(t, prunedExists)
	require.True(t, prunedExists("mine"))
	require.False(t, prunedExists("ghost"))
	require.True(t, prunedExists("projskill"))

	// 直接调用 SkillNameExists 也返回可用判据。
	exists := reg.SkillNameExists()
	require.NotNil(t, exists)
	require.True(t, exists("mine"))

	// 空项目路径回调列表也能工作。
	RegisterProjectPathsForPrune(func() []string { return nil })
	exists = reg.SkillNameExists()
	require.NotNil(t, exists)
	require.False(t, exists("projskill"))
}

func TestManagedDirsEmptyCases(t *testing.T) {
	origDataDir := model.DataDir
	t.Cleanup(func() { model.DataDir = origDataDir })

	model.DataDir = ""
	require.Equal(t, "", managedSkillsRoot())
	require.Equal(t, "", managedScopeDir(0))
	require.Equal(t, "", managedScopeDir(5))

	model.DataDir = t.TempDir()
	require.Equal(t, "", managedScopeDir(5))
	require.NotEmpty(t, managedScopeDir(0))
	require.Equal(t, "", managedProjectSkillsDir(""))
	require.NotEmpty(t, managedProjectSkillsDir("/tmp/proj"))
}

func TestPruneStaleShippedStagingReadDirError(t *testing.T) {
	// 路径不存在时静默返回。
	pruneStaleShippedStaging(filepath.Join(t.TempDir(), "missing", "child"))

	// 正常清理只删 .tmp-shipped-* 目录。
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".tmp-shipped-abc"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "keep"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".tmp-shipped-file"), []byte("x"), 0o644))
	pruneStaleShippedStaging(dir)
	_, err := os.Stat(filepath.Join(dir, ".tmp-shipped-abc"))
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dir, "keep"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, ".tmp-shipped-file"))
	require.NoError(t, err)
}
