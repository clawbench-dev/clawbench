package selfimprove

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// Managed skills live in two places:
//
//	global:  {DataDir}/self-improve/skills/global/<name>/SKILL.md   project_id = 0
//	project: <project>/.clawbench/skills/<name>/SKILL.md            project_id = id
//
// The project scope lives INSIDE the project directory so the skills are
// versioned with the project (and deleted with it); the global scope lives in
// the data directory. Both are scanned by internal/skill as entries with
// Source.Managed set, which is also the write boundary: nothing outside these
// two roots can ever be edited by this package.
var managedSkillNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// projectManagedSkillsRelDir is where the project-scoped managed skills live,
// relative to the project root.
const projectManagedSkillsRelDir = ".clawbench/skills"

// ManagedSkillsRoot is the parent of the global scope.
func ManagedSkillsRoot() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "self-improve", "skills")
}

// ManagedScopeDir is the root of one scope. ProjectID is ignored for global.
// A project's skills live under its own directory (.clawbench/skills); when
// the project path cannot be resolved the project scope has no directory at
// all (never fall back to the data directory — a project skill must never be
// written into the global tree).
func ManagedScopeDir(scope Scope, projectID int64) string {
	if scope == ScopeGlobal {
		root := ManagedSkillsRoot()
		if root == "" {
			return ""
		}
		return filepath.Join(root, "global")
	}
	projectDir := projectPathFor(projectID)
	if projectDir == "" {
		return ""
	}
	return filepath.Join(projectDir, filepath.FromSlash(projectManagedSkillsRelDir))
}

// ManagedSkillPath returns the SKILL.md path for one skill, validating the name
// so a suggestion can never escape the managed root with "../".
func ManagedSkillPath(scope Scope, projectID int64, name string) (string, error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	dir := ManagedScopeDir(scope, projectID)
	if dir == "" {
		if scope == ScopeProject {
			return "", errors.New("project directory not resolved for this project")
		}
		return "", errors.New("data directory not configured")
	}
	return filepath.Join(dir, name, "SKILL.md"), nil
}

// ListManagedSkills returns every managed skill visible to projectID: the
// global set plus that project's own set. ProjectID 0 yields globals only.
// When the project's directory cannot be resolved the project scope is simply
// empty (the global set still lists).
func ListManagedSkills(projectID int64) ([]ManagedSkill, error) {
	var out []ManagedSkill
	scopes := []struct {
		scope Scope
		id    int64
	}{{ScopeGlobal, 0}}
	if projectID > 0 {
		scopes = append(scopes, struct {
			scope Scope
			id    int64
		}{ScopeProject, projectID})
	}
	for _, sc := range scopes {
		dir := ManagedScopeDir(sc.scope, sc.id)
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		// Reuse the project's skill scanner: it parses the frontmatter and
		// reports a description exactly the way the injected table does, so
		// the panel and the model see the same text.
		found, _ := skill.ScanDirReport(dir, skill.Source{Kind: skill.SourceUserDir, Label: "self-improve", Dir: dir, Managed: true})
		for _, s := range found {
			// The directory name is the identity every path-based operation
			// uses (edit / delete / rename); the frontmatter name is display
			// only and may drift from it. Report the directory name, and keep
			// the frontmatter one alongside when the two disagree.
			dirName := filepath.Base(filepath.Dir(s.Path))
			if dirName == "." || dirName == string(filepath.Separator) {
				dirName = s.Name
			}
			fmName := s.Name
			if fmName == dirName {
				fmName = ""
			}
			out = append(out, ManagedSkill{
				Name:            dirName,
				FrontmatterName: fmName,
				Scope:           sc.scope,
				ProjectID:       sc.id,
				Path:            s.Path,
				Description:     s.Description,
				UpdatedAt:       fileModTime(s.Path),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == ScopeGlobal
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// fileModTime returns the file's modification time in UTC, or nil when it
// cannot be read. Used as a skill's "last changed" stamp: a SKILL.md has no
// timestamp of its own, and its mtime moves on every write (create, patch,
// manual edit, rename keeps the file).
func fileModTime(path string) *time.Time {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	at := st.ModTime().UTC()
	return &at
}

// ReadManagedSkill reads one SKILL.md. The returned name is the directory name
// (the identity used by suggestions), not the frontmatter name: they can drift
// and the directory is what the scanner and the path use.
func ReadManagedSkill(scope Scope, projectID int64, name string) (string, string, error) {
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	return path, string(data), nil
}

// CreateManagedSkill writes a new SKILL.md under the managed root, generating
// its frontmatter (name + description) so the scanner always sees it.
func CreateManagedSkill(scope Scope, projectID int64, name, description, body string) (string, error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	if strings.TrimSpace(description) == "" {
		return "", errors.New("skill description is required")
	}
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(path); statErr == nil {
		return "", fmt.Errorf("skill %q already exists", name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n",
		name, strings.TrimSpace(description), strings.TrimSpace(body))
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return "", err
	}
	return path, nil
}

// truncateRunes caps s at limit runes, with an ellipsis when cut.
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
