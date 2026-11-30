package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The skills config carries three kinds of scope: global, per-project repos and
// per-project directories. These accessors are what the scanner and the settings
// handler use to split them, so a mix-up here leaks one project's skills into
// every session.

func TestConfigProjectSkillDirs(t *testing.T) {
	cfg := Config{Skills: SkillsConfig{ProjectDirs: []SkillDir{
		{Path: "/g/one"},                 // ProjectID 0: global, not a project dir
		{Path: "/p/one", ProjectID: 7},   // matches
		{Path: "", ProjectID: 7},         // blank path is dropped
		{Path: "/p/two", ProjectID: 8},   // another project
		{Path: "/p/one-b", ProjectID: 7}, // matches, order preserved
	}}}

	assert.Equal(t, []string{"/p/one", "/p/one-b"}, cfg.ProjectSkillDirs(7))
	assert.Nil(t, cfg.ProjectSkillDirs(0), "global scope is not a project")
	assert.Nil(t, cfg.ProjectSkillDirs(-1))
	assert.Nil(t, cfg.ProjectSkillDirs(9))
}

func TestConfigSkillReposByScope(t *testing.T) {
	cfg := Config{Skills: SkillsConfig{Repos: []SkillRepo{
		{URL: "https://example.com/g.git"},
		{URL: "https://example.com/p7.git", ProjectID: 7},
		{URL: "https://example.com/p8.git", ProjectID: 8},
	}}}

	global := cfg.GlobalSkillRepos()
	assert.Len(t, global, 1)
	assert.Equal(t, "https://example.com/g.git", global[0].URL)

	project := cfg.ProjectSkillRepos(7)
	assert.Len(t, project, 1)
	assert.Equal(t, "https://example.com/p7.git", project[0].URL)

	assert.Nil(t, cfg.ProjectSkillRepos(0), "global repos belong to no project")
	assert.Nil(t, cfg.ProjectSkillRepos(-3))
}

func TestCanonicalSkillName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  /MySkill ", "myskill"},
		{"SKILL", "skill"},
		{"/skill", "skill"},
		{"skill", "skill"},
		{"/", ""},
		{"", ""},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, CanonicalSkillName(tc.in), "CanonicalSkillName(%q)", tc.in)
	}
}

func TestConfigDisabledSkillSet(t *testing.T) {
	assert.Nil(t, (&Config{}).DisabledSkillSet(), "nothing disabled means no set")

	cfg := Config{Skills: SkillsConfig{Disabled: []string{"/Noisy", " other ", ""}}}
	set := cfg.DisabledSkillSet()
	assert.Len(t, set, 2, "blank entries are not names")
	assert.True(t, set["noisy"])
	assert.True(t, set["other"])
}
