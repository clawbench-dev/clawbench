package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestDeletable pins which sources the settings page may delete: only copies
// that live on this machine and are not recreated by a sync.
func TestDeletable(t *testing.T) {
	cases := map[SourceKind]bool{
		SourceMarket:      true,
		SourceUserDir:     true,
		SourceOwnNative:   true,
		SourceOtherNative: true,
		SourceGit:         false,
		SourceProject:     false,
		SourceApp:         false,
		SourceShipped:     false,
	}
	for kind, want := range cases {
		assert.Equal(t, want, Deletable(Skill{Source: Source{Kind: kind}}), kind.String())
	}
	assert.False(t, Deletable(Skill{Source: Source{Kind: SourceUserDir, Managed: true}}),
		"managed skills have their own trash, never a delete button here")
}

// TestDeleteSkill_RemovesUserDirSkillAndRescans pins the happy path: the skill
// directory goes, its siblings stay, and the registry no longer lists it.
func TestDeleteSkill_RemovesUserDirSkillAndRescans(t *testing.T) {
	setupWorkerEnv(t)
	dir := filepath.Join(model.DataDir, "user")
	model.ConfigInstance.Skills.Dirs = []string{dir}
	writeSkill(t, dir, "alpha", "---\nname: alpha\ndescription: A\n---\n")
	writeSkill(t, dir, "beta", "---\nname: beta\ndescription: B\n---\n")
	RescanFilesystem()

	removed, err := DeleteSkill("", filepath.Join(dir, "alpha", "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, "alpha", removed.Name)

	_, statErr := os.Stat(filepath.Join(dir, "alpha"))
	assert.True(t, os.IsNotExist(statErr), "the skill directory is gone")
	_, statErr = os.Stat(filepath.Join(dir, "beta", "SKILL.md"))
	assert.NoError(t, statErr, "siblings are untouched")
	for _, s := range Global().All() {
		assert.NotEqual(t, "alpha", s.Name, "the registry was rescanned")
	}
}

// TestDeleteSkill_RefusesReadOnlySources pins the guard: git, project, app,
// built-in and managed skills cannot be deleted through this path.
func TestDeleteSkill_RefusesReadOnlySources(t *testing.T) {
	setupWorkerEnv(t)
	dir := filepath.Join(model.DataDir, "user")
	writeSkill(t, dir, "managed", "---\nname: managed\ndescription: M\n---\n")

	s := Skill{
		Name: "managed", Path: filepath.Join(dir, "managed", "SKILL.md"),
		Source: Source{Kind: SourceUserDir, Dir: dir, Managed: true},
	}
	Global().mu.Lock()
	Global().bySource["user:"+dir] = []Skill{s}
	Global().mu.Unlock()

	_, err := DeleteSkill("", s.Path)
	assert.ErrorIs(t, err, ErrSkillNotDeletable)
	_, statErr := os.Stat(filepath.Join(dir, "managed", "SKILL.md"))
	assert.NoError(t, statErr, "a refused delete must not touch the disk")
}

// TestDeleteSkill_RefusesUnknownPath pins that a path the registry never
// reported is not removed blindly.
func TestDeleteSkill_RefusesUnknownPath(t *testing.T) {
	setupWorkerEnv(t)
	dir := filepath.Join(model.DataDir, "user")
	writeSkill(t, dir, "alpha", "---\nname: alpha\ndescription: A\n---\n")
	RescanFilesystem()

	_, err := DeleteSkill("", filepath.Join(dir, "nope", "SKILL.md"))
	assert.ErrorIs(t, err, ErrSkillNotFound)
}

// TestDeleteSkill_RefusesSkillAtScanRoot pins the guard against deleting the
// whole source directory when the configured directory IS a single skill.
func TestDeleteSkill_RefusesSkillAtScanRoot(t *testing.T) {
	setupWorkerEnv(t)
	root := filepath.Join(model.DataDir, "solo")
	writeSkill(t, root, "", "---\nname: solo\ndescription: S\n---\n")
	model.ConfigInstance.Skills.Dirs = []string{root}
	RescanFilesystem()

	_, err := DeleteSkill("", filepath.Join(root, "SKILL.md"))
	assert.ErrorIs(t, err, ErrSkillNotDeletable)
	_, statErr := os.Stat(filepath.Join(root, "SKILL.md"))
	assert.NoError(t, statErr, "the source directory itself must survive")
}
