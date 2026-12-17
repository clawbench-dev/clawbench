package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestExtractShippedSkills_CreatesVersionDirAndPrunesOld(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() { SetShippedSkillsDir("") })

	oldDir := filepath.Join(dataDir, shippedBaseDir, "old-version")
	require.NoError(t, os.MkdirAll(oldDir, 0o755))

	dir, err := ExtractShippedSkills(dataDir, "v1.2.3")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dataDir, shippedBaseDir, "v1.2.3"), dir)
	assert.Equal(t, dir, ShippedSkillsDir())

	_, statErr := os.Stat(dir)
	require.NoError(t, statErr, "extracted version dir exists")
	_, oldErr := os.Stat(oldDir)
	assert.True(t, os.IsNotExist(oldErr), "previous version dir is pruned")

	// Re-extracting the same version replaces it instead of failing.
	dir2, err := ExtractShippedSkills(dataDir, "v1.2.3")
	require.NoError(t, err)
	assert.Equal(t, dir, dir2)
}

func TestSafeShippedVersion_SanitizesPathCharacters(t *testing.T) {
	assert.Equal(t, "feature_x_y", safeShippedVersion("feature/x y"))
	assert.Equal(t, "v1.2.3-abc", safeShippedVersion("v1.2.3-abc"))
	assert.Equal(t, "unknown", safeShippedVersion(""))
}

func TestSourceShipped_RanksLastAndIsDefaultPicked(t *testing.T) {
	shipped := Source{Kind: SourceShipped, Dir: "/shipped"}
	other := Source{Kind: SourceOtherNative, Dir: "/other"}
	app := Source{Kind: SourceApp, AppID: "todo", Dir: "/app"}
	assert.False(t, sourceLess(shipped, other), "shipped loses to every other source")
	assert.False(t, sourceLess(shipped, app))

	s := Skill{Name: "factory", Source: shipped}
	assert.True(t, SkillPicked(s, &model.Agent{ID: "a"}))
	assert.False(t, SkillPicked(s, &model.Agent{ID: "a", SkillUnpicked: []string{"factory"}}))
	assert.True(t, SkillPicked(s, &model.Agent{ID: "a", SkillAllow: []string{"factory"}, SkillUnpicked: []string{"factory"}}),
		"explicit tick wins over untick")
}

// 出厂技能必须真的能被扫描到、并按「ClawBench 自带」默认勾上、去重优先级最低。
// 机制里最容易坏的一段（扫描来源 + 默认勾选 + 优先级）靠这条钉住。
func TestShippedSkills_ScannedAndInjectedByDefault(t *testing.T) {
	_, _, reg := setupRegistry(t)
	t.Cleanup(func() { SetShippedSkillsDir("") })

	shippedDir := filepath.Join(model.DataDir, "shipped-skills", "v1")
	writeSkill(t, shippedDir, "factory-rule", "---\nname: factory-rule\ndescription: factory\n---\nbody")
	SetShippedSkillsDir(shippedDir)
	reg.ScanAll()

	found := reg.AllForProject("")
	var shipped *Skill
	for i := range found {
		if found[i].Name == "factory-rule" {
			shipped = &found[i]
		}
	}
	require.NotNil(t, shipped, "出厂技能必须被扫描到")
	assert.Equal(t, SourceShipped, shipped.Source.Kind)
	assert.Equal(t, "shipped", shipped.Source.Kind.String())

	// 默认勾上（ClawBench 自带），用户取消后就不注入。
	names := func() []string {
		out := make([]string, 0, 2)
		for _, s := range reg.InjectedFor("me") {
			out = append(out, s.Name)
		}
		return out
	}
	assert.Contains(t, names(), "factory-rule", "出厂技能默认勾上")
	unpickSkills(t, "factory-rule")
	assert.NotContains(t, names(), "factory-rule", "取消后不注入")
}

// 同名时用户自己的技能赢（出厂技能排在最后）。
func TestShippedSkills_LoseToUserSkill(t *testing.T) {
	_, _, reg := setupRegistry(t)
	t.Cleanup(func() { SetShippedSkillsDir("") })

	shippedDir := filepath.Join(model.DataDir, "shipped-skills", "v1")
	writeSkill(t, shippedDir, "same", "---\nname: same\ndescription: factory\n---\nbody")
	SetShippedSkillsDir(shippedDir)

	userDir := filepath.Join(model.DataDir, "user")
	writeSkill(t, userDir, "same", "---\nname: same\ndescription: mine\n---\nbody")
	reg.ScanAll()

	got := reg.InjectedFor("me")
	var winner *Skill
	for i := range got {
		if got[i].Name == "same" {
			winner = &got[i]
		}
	}
	require.NotNil(t, winner)
	assert.Equal(t, "mine", winner.Description, "用户自己的同名技能赢")
}
