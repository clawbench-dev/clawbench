package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestForgetProjectSkills_RemovesOnlyThatProject pins the cleanup a project
// deletion needs: the config entry goes, the checkout goes, and neither a
// global repo nor another project's repo is touched.
func TestForgetProjectSkills_RemovesOnlyThatProject(t *testing.T) {
	setupWorkerEnv(t)

	global := model.SkillRepo{URL: "https://example.invalid/global.git", Slug: "global-repo"}
	mine := model.SkillRepo{URL: "https://example.invalid/mine.git", Slug: "mine-repo", ProjectID: 11, Token: "tok"}
	theirs := model.SkillRepo{URL: "https://example.invalid/theirs.git", Slug: "theirs-repo", ProjectID: 22, Token: "keep-me"}
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{global, mine, theirs}
	writeSkill(t, RepoDirFor(mine), "alpha", "---\nname: alpha\ndescription: A\n---\nBody")
	writeSkill(t, RepoDirFor(theirs), "beta", "---\nname: beta\ndescription: B\n---\nBody")

	require.NoError(t, ForgetProjectSkills(11))

	slugs := make([]string, 0, len(model.ConfigInstance.Skills.Repos))
	for _, r := range model.ConfigInstance.Skills.Repos {
		slugs = append(slugs, r.Slug)
	}
	assert.Equal(t, []string{"global-repo", "theirs-repo"}, slugs,
		"only the deleted project's entry is removed")

	_, statErr := os.Stat(RepoDirFor(mine))
	assert.True(t, os.IsNotExist(statErr), "the deleted project's checkout is removed")
	_, statErr = os.Stat(RepoDirFor(theirs))
	assert.NoError(t, statErr, "another project's checkout is untouched")

	// The removal has to reach config.yaml too: an in-memory-only change would
	// resurrect the repos on the next restart.
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "mine-repo")
	assert.Contains(t, string(data), "theirs-repo")
	assert.Contains(t, string(data), "project_id: 22", "the other project's scope survives the rewrite")
	assert.Contains(t, string(data), "keep-me", "another project's token must survive the rewrite")
}

// TestForgetProjectSkills_NoopWhenNothingScoped pins the guards: the global
// sentinel and an unknown id must never touch the global list or the shared
// skills root.
func TestForgetProjectSkills_NoopWhenNothingScoped(t *testing.T) {
	setupWorkerEnv(t)

	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/global.git", Slug: "global-repo"},
	}
	shared := filepath.Join(model.DataDir, "skills")
	require.NoError(t, os.MkdirAll(shared, 0o755))

	require.NoError(t, ForgetProjectSkills(0), "the global sentinel is not a project")
	require.NoError(t, ForgetProjectSkills(99), "an id with no repos is a no-op")

	require.Len(t, model.ConfigInstance.Skills.Repos, 1)
	assert.Equal(t, "global-repo", model.ConfigInstance.Skills.Repos[0].Slug)
	_, err := os.Stat(shared)
	assert.NoError(t, err, "the shared skills root must survive")
}

// TestForgetProjectSkills_RemovesProjectDirs pins the directory half: a
// project's skills.project_dirs entries go with it, a global dir (in Dirs)
// and another project's entry are untouched, and a config that only carried
// dirs is left alone entirely.
func TestForgetProjectSkills_RemovesProjectDirs(t *testing.T) {
	setupWorkerEnv(t)

	t.Run("only the deleted project's dirs are removed", func(t *testing.T) {
		model.ConfigInstance.Skills.Dirs = []string{"/global/skills"}
		model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{
			{Path: "/mine/skills", ProjectID: 11},
			{Path: "/theirs/skills", ProjectID: 22},
		}
		require.NoError(t, ForgetProjectSkills(11))
		assert.Equal(t, []string{"/global/skills"}, model.ConfigInstance.Skills.Dirs,
			"the global directory list must be untouched")
		assert.Equal(t, []model.SkillDir{{Path: "/theirs/skills", ProjectID: 22}},
			model.ConfigInstance.Skills.ProjectDirs)
	})

	t.Run("an id with no scoped dirs is a no-op", func(t *testing.T) {
		model.ConfigInstance.Skills.Dirs = []string{"/global/skills"}
		model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{
			{Path: "/theirs/skills", ProjectID: 22},
		}
		require.NoError(t, ForgetProjectSkills(99))
		assert.Len(t, model.ConfigInstance.Skills.ProjectDirs, 1)
	})
}
