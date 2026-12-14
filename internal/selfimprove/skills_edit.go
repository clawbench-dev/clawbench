package selfimprove

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/skill"
)

// 技能的手工编辑与删除 —— 记忆那边对应的是 EditMemory / ArchiveMemory。
//
// 为什么要有：记忆的每一条都能「改一句话」「删除」，技能却只能看历史。两个
// 页签既然对等（记忆看记忆、技能看技能），卡片上的动作也该对等。
//
// 这里只碰托管技能（ManagedSkillsRoot 之下），写入前一律先存快照，和
// apply.go 的自动写入走同一条路：改坏了能退回。

// ErrSkillNotFound means the named managed skill does not exist (or was deleted).
var ErrSkillNotFound = errors.New("selfimprove: skill not found")

// ErrSkillNameTaken means a rename would collide with an existing skill.
var ErrSkillNameTaken = errors.New("selfimprove: skill name already used")

// EditManagedSkill updates a skill's description and/or its directory name.
//
//   - description: the frontmatter `description` (what the injected skill table
//     shows). The body is left byte-for-byte untouched.
//   - name: a NEW directory name, i.e. a rename. Empty = keep the current name.
//
// A rename moves the directory AND its history directory: leaving the history
// behind would make the timeline of the renamed skill look empty, and the old
// name could later be reused with someone else's snapshots attached.
func EditManagedSkill(scope Scope, projectID int64, name, newName, description string) (ManagedSkill, error) {
	path, current, err := readManagedSkillForEdit(scope, projectID, name)
	if err != nil {
		return ManagedSkill{}, err
	}
	newName = strings.TrimSpace(newName)
	if newName != "" && newName != name {
		if err := validateSkillRename(scope, projectID, newName); err != nil {
			return ManagedSkill{}, err
		}
	}
	if desc := strings.TrimSpace(description); desc != "" {
		next, editErr := replaceFrontmatterDescription(current, desc)
		if editErr != nil {
			return ManagedSkill{}, editErr
		}
		current = next
	}
	// Renaming moves the directory, so the frontmatter `name:` has to follow:
	// the scanner reads the NAME from the frontmatter, and a file whose name
	// and directory disagree is warned about and (for the slash-command menu)
	// unusable. Without this the renamed skill would vanish from the list.
	if newName != "" && newName != name {
		next, editErr := replaceFrontmatterName(current, newName)
		if editErr != nil {
			return ManagedSkill{}, editErr
		}
		current = next
	}

	// Snapshot first, for the same reason apply.go does: whoever edits by hand
	// needs a way back, and the revert path is already built.
	if _, snapErr := Snapshot(scope, projectID, name, current, "手工修改", "manual", ""); snapErr != nil {
		return ManagedSkill{}, snapErr
	}
	if err := writeFileAtomic(path, []byte(current)); err != nil {
		return ManagedSkill{}, err
	}
	if newName != "" && newName != name {
		if err := renameManagedSkill(scope, projectID, name, newName); err != nil {
			return ManagedSkill{}, err
		}
		name = newName
	}
	skill.Global().Invalidate()
	return readManagedSkillEntry(scope, projectID, name)
}

// readManagedSkillForEdit resolves the skill file and its current content.
func readManagedSkillForEdit(scope Scope, projectID int64, name string) (path, content string, err error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", "", fmt.Errorf("invalid skill name %q", name)
	}
	p, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", "", err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", ErrSkillNotFound
		}
		return "", "", err
	}
	return p, string(raw), nil
}

// validateSkillRename rejects a new name that is malformed or already taken.
func validateSkillRename(scope Scope, projectID int64, newName string) error {
	if !managedSkillNameRE.MatchString(newName) {
		return fmt.Errorf("invalid skill name %q", newName)
	}
	target, err := ManagedSkillPath(scope, projectID, newName)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(target); statErr == nil {
		return ErrSkillNameTaken
	}
	return nil
}

// ReadManagedSkillEntry reads one managed skill's listed row (name, description,
// version count, last change). Used to return the edited skill to the client.
func ReadManagedSkillEntry(scope Scope, projectID int64, name string) (ManagedSkill, error) {
	return readManagedSkillEntry(scope, projectID, name)
}

func readManagedSkillEntry(scope Scope, projectID int64, name string) (ManagedSkill, error) {
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return ManagedSkill{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ManagedSkill{}, ErrSkillNotFound
		}
		return ManagedSkill{}, err
	}
	_, desc, _ := parseSkillFrontmatter(string(raw))
	versions, _ := ListVersions(scope, projectID, name)
	entry := ManagedSkill{
		Name:        name,
		Scope:       scope,
		ProjectID:   projectID,
		Path:        path,
		Description: desc,
		Versions:    len(versions),
	}
	if len(versions) > 0 {
		at := versions[0].At
		entry.LatestAt = &at
		entry.LatestKind = versions[0].Kind
	}
	return entry, nil
}

// renameManagedSkill moves the skill directory (and its history) to the new name.
func renameManagedSkill(scope Scope, projectID int64, from, to string) error {
	fromDir := filepath.Dir(mustSkillPath(scope, projectID, from))
	toDir := filepath.Dir(mustSkillPath(scope, projectID, to))
	if err := os.Rename(fromDir, toDir); err != nil {
		return fmt.Errorf("重命名技能失败：%w", err)
	}
	// The history directory is keyed by skill name; move it with the skill so
	// the timeline survives the rename.
	if hFrom := historyDir(scope, projectID, from); hFrom != "" {
		if hTo := historyDir(scope, projectID, to); hTo != "" {
			if _, statErr := os.Stat(hFrom); statErr == nil {
				if err := os.Rename(hFrom, hTo); err != nil {
					return fmt.Errorf("重命名技能历史失败：%w", err)
				}
			}
		}
	}
	return nil
}

func mustSkillPath(scope Scope, projectID int64, name string) string {
	p, _ := ManagedSkillPath(scope, projectID, name)
	return p
}

// DeleteManagedSkill removes a managed skill and its history.
//
// Delete is a real removal here, unlike memory's archive: a skill is a file the
// user can see in the skill list, and the panel has no "archived skills" view.
// The caller must confirm (the UI asks first) — this is the irreversible one.
func DeleteManagedSkill(scope Scope, projectID int64, name string) error {
	if !managedSkillNameRE.MatchString(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := filepath.Dir(mustSkillPath(scope, projectID, name))
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return ErrSkillNotFound
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除技能失败：%w", err)
	}
	if h := historyDir(scope, projectID, name); h != "" {
		_ = os.RemoveAll(h)
	}
	skill.Global().Invalidate()
	return nil
}

// replaceFrontmatterDescription rewrites only the `description:` line of the
// frontmatter, leaving every other byte of the file alone.
//
// It is line-based on purpose: a YAML round trip would reorder or reformat the
// frontmatter (and could drop keys it does not know about), i.e. a description
// edit would silently rewrite the user's file.
func replaceFrontmatterDescription(content, description string) (string, error) {
	if !strings.HasPrefix(content, "---") {
		return "", errors.New("技能文件缺少 frontmatter，无法改简介")
	}
	afterOpen := content[3:]
	closeIdx := strings.Index(afterOpen, "\n---")
	if closeIdx < 0 {
		return "", errors.New("技能文件的 frontmatter 没有结尾，无法改简介")
	}
	fm := afterOpen[:closeIdx]
	rest := afterOpen[closeIdx:]

	lines := strings.Split(fm, "\n")
	replaced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "description:") {
			lines[i] = "description: " + yamlScalar(description)
			replaced = true
			break
		}
	}
	if !replaced {
		// No description line: append one so the edit still lands (the scanner
		// requires the key, so the skill would otherwise stay invisible).
		lines = append(lines, "description: "+yamlScalar(description))
	}
	out := strings.Join(lines, "\n") + rest
	return "---" + out, nil
}

// replaceFrontmatterName rewrites only the `name:` line of the frontmatter,
// leaving every other byte alone — same line-based rule as the description
// rewrite above.
func replaceFrontmatterName(content, name string) (string, error) {
	if !strings.HasPrefix(content, "---") {
		return "", errors.New("技能文件缺少 frontmatter，无法改名")
	}
	afterOpen := content[3:]
	closeIdx := strings.Index(afterOpen, "\n---")
	if closeIdx < 0 {
		return "", errors.New("技能文件的 frontmatter 没有结尾，无法改名")
	}
	fm := afterOpen[:closeIdx]
	rest := afterOpen[closeIdx:]

	lines := strings.Split(fm, "\n")
	replaced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "name:") {
			lines[i] = "name: " + yamlScalar(name)
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, "name: "+yamlScalar(name))
	}
	return "---" + strings.Join(lines, "\n") + rest, nil
}

// yamlScalar quotes a description for a `key: value` line. Values that YAML
// would misread (leading punctuation, a colon followed by a space, a quote) are
// double-quoted with the quote and backslash escaped.
func yamlScalar(s string) string {
	needsQuote := s == "" ||
		strings.ContainsAny(s, ":#\"'") ||
		strings.HasPrefix(s, "- ") ||
		strings.HasPrefix(s, "? ") ||
		strings.HasPrefix(s, "[") ||
		strings.HasPrefix(s, "{") ||
		strings.HasPrefix(s, "*") ||
		strings.HasPrefix(s, "&") ||
		strings.HasPrefix(s, "!") ||
		strings.HasPrefix(s, "|") ||
		strings.HasPrefix(s, ">") ||
		strings.HasPrefix(s, "%") ||
		strings.HasPrefix(s, "@") ||
		strings.HasPrefix(s, "`")
	if !needsQuote {
		return s
	}
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// parseSkillFrontmatter reads the name and description out of a SKILL.md.
//
// It is a line scan rather than a YAML round trip for the same reason
// replaceFrontmatterDescription is: the file must not be reformatted. A buffer
// without frontmatter reports ok=false instead of empty strings, so "the file
// has no description" and "the file is broken" stay distinguishable.
func parseSkillFrontmatter(content string) (name, description string, ok bool) {
	if !strings.HasPrefix(content, "---") {
		return "", "", false
	}
	afterOpen := content[3:]
	closeIdx := strings.Index(afterOpen, "\n---")
	if closeIdx < 0 {
		return "", "", false
	}
	for _, l := range strings.Split(afterOpen[:closeIdx], "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "name:"):
			name = strings.Trim(strings.TrimSpace(t[len("name:"):]), `"'`)
		case strings.HasPrefix(t, "description:"):
			v := strings.TrimSpace(t[len("description:"):])
			v = strings.Trim(v, `"'`)
			v = strings.ReplaceAll(v, `\"`, `"`)
			v = strings.ReplaceAll(v, `\\`, `\`)
			description = v
		}
	}
	return name, description, true
}
