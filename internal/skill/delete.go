package skill

import (
	"errors"
	"os"
	"path/filepath"
)

// ErrSkillNotFound is returned when the path names no discovered skill.
var ErrSkillNotFound = errors.New("skill: not found")

// ErrSkillNotDeletable is returned for a skill whose source is read-only:
// git checkouts, the project working tree, app-shipped and built-in skills,
// and the self-improvement loop's managed skills (they have their own trash).
var ErrSkillNotDeletable = errors.New("skill: not deletable")

// Deletable reports whether the settings page may offer a delete button for
// this skill. Only copies that live on this machine and are not recreated by
// a sync are deletable: market installs, user-configured directories and
// agent-native directories. Git repos, project directories (they travel with
// the working tree), app skills, built-in skills and managed skills stay
// read-only.
func Deletable(s Skill) bool {
	if s.Source.Managed {
		return false
	}
	switch s.Source.Kind {
	case SourceMarket, SourceUserDir, SourceOwnNative, SourceOtherNative:
		return true
	}
	return false
}

// DeleteSkill removes one discovered skill's directory from disk and rescans.
// It returns the deleted skill so the caller can drop its market ledger row.
//
// The path must be one the registry itself reported (looked up by exact
// SKILL.md path) — a client-supplied path that matches nothing is refused
// instead of being removed blindly. A skill that sits at its scan root (a
// repository or configured directory that IS a single skill) is refused too:
// removing that directory would delete the user's whole source.
func DeleteSkill(projectPath, skillPath string) (Skill, error) {
	var target Skill
	found := false
	for _, s := range Global().AllForProject(projectPath) {
		if s.Path == skillPath {
			target = s
			found = true
			break
		}
	}
	if !found {
		return Skill{}, ErrSkillNotFound
	}
	if !Deletable(target) {
		return Skill{}, ErrSkillNotDeletable
	}
	dir := filepath.Dir(skillPath)
	if samePath(dir, target.Source.Dir) {
		return Skill{}, ErrSkillNotDeletable
	}
	// RemoveAll does not follow a symlink: a linked skill loses its link and
	// the directory it points at stays untouched.
	if err := os.RemoveAll(dir); err != nil {
		return Skill{}, err
	}
	RescanFilesystem()
	return target, nil
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
