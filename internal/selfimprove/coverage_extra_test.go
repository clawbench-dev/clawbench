package selfimprove

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestManagedSkillPath_UnresolvedScope(t *testing.T) {
	orig := model.DataDir
	model.DataDir = ""
	t.Cleanup(func() { model.DataDir = orig })
	assert.Equal(t, "", ManagedSkillsRoot())
	assert.Equal(t, "", ManagedScopeDir(ScopeGlobal, 0))
	_, err := ManagedSkillPath(ScopeGlobal, 0, "ok")
	require.Error(t, err)

	SetProjectPathResolver(nil)
	assert.Equal(t, "", ManagedScopeDir(ScopeProject, 42))
	_, err = ManagedSkillPath(ScopeProject, 42, "ok")
	require.Error(t, err)
}

func TestFileModTime_MissingFile(t *testing.T) {
	assert.Nil(t, fileModTime(filepath.Join(t.TempDir(), "nope", "SKILL.md")))
}

func TestMoveManagedSkillScope_Validation(t *testing.T) {
	useTempDataDir(t)
	_, err := MoveManagedSkillScope("Bad Name", 7, ScopeGlobal)
	require.Error(t, err)
	_, err = MoveManagedSkillScope("ok", 7, Scope("weird"))
	require.Error(t, err)
	_, err = MoveManagedSkillScope("ok", 7, ScopeGlobal)
	assert.ErrorIs(t, err, ErrSkillNotFound)

	// Resolver cannot resolve the project: the move fails before touching disk.
	SetProjectPathResolver(func(int64) (string, bool) { return "", false })
	_, err = MoveManagedSkillScope("ok", 7, ScopeGlobal)
	require.Error(t, err)

	// Conflict: same-named skill already in the target scope.
	useTempDataDir(t)
	_, err = CreateManagedSkill(ScopeGlobal, 0, "dup", "g", "body")
	require.NoError(t, err)
	_, err = CreateManagedSkill(ScopeProject, 7, "dup", "p", "body")
	require.NoError(t, err)
	_, err = MoveManagedSkillScope("dup", 7, ScopeProject)
	assert.ErrorIs(t, err, ErrSkillScopeConflict)
}

func TestMoveManagedSkillScope_MkdirFailure(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeGlobal, 0, "mv", "g", "body")
	require.NoError(t, err)
	proj := filepath.Join(model.DataDir, "projects", "p7")
	require.NoError(t, os.MkdirAll(proj, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, ".clawbench"), []byte("x"), 0o644))
	_, err = MoveManagedSkillScope("mv", 7, ScopeProject)
	require.Error(t, err)
}

func TestDeleteAndRestore_InvalidInputs(t *testing.T) {
	useTempDataDir(t)
	require.Error(t, DeleteManagedSkill(ScopeGlobal, 0, "Bad Name", DeletedByUser, ""))
	assert.ErrorIs(t, DeleteManagedSkill(ScopeGlobal, 0, "missing", DeletedByUser, ""), ErrSkillNotFound)
	require.Error(t, RestoreSkill(ScopeGlobal, 0, "Bad Name"))
	assert.ErrorIs(t, RestoreSkill(ScopeGlobal, 0, "missing"), ErrSkillNotFound)
}

func TestDeleteManagedSkill_UnresolvedProject(t *testing.T) {
	useTempDataDir(t)
	SetProjectPathResolver(nil)
	err := DeleteManagedSkill(ScopeProject, 9, "skill", DeletedByUser, "")
	require.Error(t, err)
}

func TestRestoreSkill_UnresolvedProject(t *testing.T) {
	useTempDataDir(t)
	deletedDir := filepath.Join(DeletedSkillsRoot(), "project-p9", "orphan")
	require.NoError(t, os.MkdirAll(deletedDir, 0o755))
	SetProjectPathResolver(nil)
	err := RestoreSkill(ScopeProject, 9, "orphan")
	require.Error(t, err)
}

func TestLearnOne_NoLearnerWired(t *testing.T) {
	orig := DefaultLearner()
	SetSessionLearner(nil)
	t.Cleanup(func() { SetSessionLearner(orig) })
	_, err := learnOne(context.Background(), nil, SourceSession{}, model.SelfImproveConfig{})
	require.Error(t, err)
}
