package selfimprove

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// 技能的手工编辑与删除 —— 记忆那边对应的是 EditMemory / ArchiveMemory。
//
// 为什么要有：记忆的每一条都能「改一句话」「删除」，技能却只能看历史。两个
// 页签既然对等（记忆看记忆、技能看技能），卡片上的动作也该对等。
//
// 这里只碰托管技能（ManagedSkillsRoot 之下），改动立即生效，没有历史版本
// 也不提供回退。

// ErrSkillNotFound means the named managed skill does not exist (or was deleted).
var ErrSkillNotFound = errors.New("selfimprove: skill not found")

// ErrSkillNameTaken means a rename would collide with an existing skill.
var ErrSkillNameTaken = errors.New("selfimprove: skill name already used")

// ErrSkillRestoreConflict means a live skill with that name already exists,
// so restoring the deleted one would overwrite it.
var ErrSkillRestoreConflict = errors.New("selfimprove: skill restore conflict")

// EditManagedSkill updates a skill's description and/or its directory name.
//
//   - description: the frontmatter `description` (what the injected skill table
//     shows). The body is left byte-for-byte untouched.
//   - name: a NEW directory name, i.e. a rename. Empty = keep the current name.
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
	return ManagedSkill{
		Name:        name,
		Scope:       scope,
		ProjectID:   projectID,
		Path:        path,
		Description: desc,
		UpdatedAt:   fileModTime(path),
	}, nil
}

// renameManagedSkill moves the skill directory to the new name.
func renameManagedSkill(scope Scope, projectID int64, from, to string) error {
	fromDir := filepath.Dir(mustSkillPath(scope, projectID, from))
	toDir := filepath.Dir(mustSkillPath(scope, projectID, to))
	if err := os.Rename(fromDir, toDir); err != nil {
		return fmt.Errorf("重命名技能失败：%w", err)
	}
	return nil
}

func mustSkillPath(scope Scope, projectID int64, name string) string {
	p, _ := ManagedSkillPath(scope, projectID, name)
	return p
}

// DeletedSkill records one deleted managed skill: what it was and when it went.
// The skill's directory is moved under the deleted root, so it leaves the skill
// list (and injection) at once but is still on disk until the retention window
// runs out — the same rule as a deleted memory.
type DeletedSkill struct {
	Name      string    `json:"name"`
	Scope     Scope     `json:"scope"`
	ProjectID int64     `json:"projectId"`
	DeletedAt time.Time `json:"deletedAt"`
	// DeletedBy is who deleted it (user click or the review agent).
	DeletedBy DeletedBy `json:"deletedBy"`
	// Reason is why, when the deletion was not the user's own click.
	Reason      string `json:"reason,omitempty"`
	Description string `json:"description,omitempty"`
}

// DeletedSkillsRoot is where deleted-but-not-yet-purged skills wait out their
// retention window.
func DeletedSkillsRoot() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "self-improve", "deleted-skills")
}

// DeleteManagedSkill takes a managed skill out of the skill list.
//
// It is NOT a purge: the skill's directory is moved under
// DeletedSkillsRoot with a sidecar recording who deleted it and when. The
// skill is gone from injection and from the list immediately, and RestoreSkill
// can bring it back while the retention window is still open; PurgeDeletedSkills
// throws it away for good once that window passes.
func DeleteManagedSkill(scope Scope, projectID int64, name string, by DeletedBy, reason string) error {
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
	deleted, err := readManagedDescription(scope, projectID, name)
	if err != nil {
		deleted = ""
	}
	dst := filepath.Join(DeletedSkillsRoot(), fmt.Sprintf("%s-p%d", scope, projectID), name)
	if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("删除技能失败：%w", err)
	}
	meta := DeletedSkill{
		Name: name, Scope: scope, ProjectID: projectID,
		DeletedAt: time.Now(), DeletedBy: by, Reason: strings.TrimSpace(reason),
		Description: deleted,
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("删除技能失败：%w", err)
	}
	// Write the sidecar FIRST, under a temporary name: if the directory move
	// then fails the sidecar is removed again, so a failure never leaves a
	// directory in the deleted area without the metadata that lists/restores it.
	tmpMeta := dst + ".json.tmp"
	if err := os.WriteFile(tmpMeta, data, 0o644); err != nil {
		return fmt.Errorf("删除技能失败：%w", err)
	}
	if err := os.Rename(dir, dst); err != nil {
		_ = os.Remove(tmpMeta)
		return fmt.Errorf("删除技能失败：%w", err)
	}
	if err := os.Rename(tmpMeta, dst+".json"); err != nil {
		// The skill is out of the live list already; keep going rather than
		// moving it back under the user. The orphan sweep in Purge/Clear
		// cleans up the directory left without metadata.
		_ = os.Remove(tmpMeta)
		return fmt.Errorf("删除技能失败：%w", err)
	}
	skill.Global().Invalidate()
	return nil
}

// readManagedDescription reads the description of a skill about to be deleted,
// so the 已删除 row can still say what it was. A missing or malformed file is
// not an error here: the deletion must not be refused because the note is lost.
func readManagedDescription(scope Scope, projectID int64, name string) (string, error) {
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	_, description, ok := skill.ParseFrontmatter(data)
	if !ok {
		return "", errors.New("skill frontmatter is not readable")
	}
	return description, nil
}

// ListDeletedSkills returns the deleted skills still inside their retention
// window, for the panel's 已删除 section.
func ListDeletedSkills(projectID int64) []DeletedSkill {
	root := DeletedSkillsRoot()
	if root == "" {
		return nil
	}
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
	var out []DeletedSkill
	for _, sc := range scopes {
		dir := filepath.Join(root, fmt.Sprintf("%s-p%d", sc.scope, sc.id))
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			var d DeletedSkill
			if err := json.Unmarshal(data, &d); err != nil {
				continue
			}
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	return out
}

// LocateDeletedSkill finds which scope a deleted skill belongs to: the project's
// own set is checked before the global one, like the managed skill lookup.
func LocateDeletedSkill(name string, projectID int64) (Scope, int64, bool, error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", 0, false, nil
	}
	if projectID > 0 {
		dir := filepath.Join(DeletedSkillsRoot(), fmt.Sprintf("%s-p%d", ScopeProject, projectID), name)
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return ScopeProject, projectID, true, nil
		}
	}
	dir := filepath.Join(DeletedSkillsRoot(), fmt.Sprintf("%s-p%d", ScopeGlobal, 0), name)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return ScopeGlobal, 0, true, nil
	}
	return "", 0, false, nil
}

// RestoreSkill puts a deleted skill back, while it is still inside its
// retention window.
func RestoreSkill(scope Scope, projectID int64, name string) error {
	if !managedSkillNameRE.MatchString(name) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	dir := filepath.Join(DeletedSkillsRoot(), fmt.Sprintf("%s-p%d", scope, projectID), name)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return ErrSkillNotFound
		}
		return err
	}
	dst := filepath.Dir(mustSkillPath(scope, projectID, name))
	if _, statErr := os.Stat(dst); statErr == nil {
		return ErrSkillRestoreConflict
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("恢复技能失败：%w", err)
	}
	if err := os.Rename(dir, dst); err != nil {
		return fmt.Errorf("恢复技能失败：%w", err)
	}
	_ = os.Remove(dir + ".json")
	skill.Global().Invalidate()
	return nil
}

// PurgeDeletedSkills removes the deleted skills whose retention window ran out.
// This is the only place a skill is really thrown away.
func PurgeDeletedSkills(cutoff time.Time) (int, error) {
	root := DeletedSkillsRoot()
	if root == "" {
		return 0, nil
	}
	scopeDirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, sd := range scopeDirs {
		removed += purgeExpiredInScope(root, sd, cutoff)
	}
	// Orphan directories (no sidecar at all: a delete that died between moving
	// the directory and writing the JSON) are never listed or restorable —
	// remove them too so they cannot linger forever. They have no deletion
	// time, so they only go once some deletion has actually passed cutoff.
	if removed > 0 {
		for _, sd := range scopeDirs {
			removeOrphanSkillDirs(root, sd)
		}
	}
	return removed, nil
}

// purgeExpiredInScope removes the expired entries of one scope directory and
// returns how many went. Any read failure skips that entry rather than aborting
// the sweep: one unreadable sidecar must not keep the rest alive.
func purgeExpiredInScope(root string, sd os.DirEntry, cutoff time.Time) int {
	if !sd.IsDir() {
		return 0
	}
	dir := filepath.Join(root, sd.Name())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if !skillDeletedBefore(filepath.Join(dir, e.Name()), cutoff) {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if name == "" {
			continue
		}
		_ = os.RemoveAll(filepath.Join(dir, name))
		_ = os.Remove(filepath.Join(dir, e.Name()))
		removed++
	}
	return removed
}

// skillDeletedBefore reports whether one sidecar file describes a deletion that
// happened before cutoff. Unreadable or malformed sidecars answer false.
func skillDeletedBefore(metaPath string, cutoff time.Time) bool {
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return false
	}
	var d DeletedSkill
	if err := json.Unmarshal(data, &d); err != nil {
		return false
	}
	return d.DeletedAt.Before(cutoff)
}

// removeOrphanSkillDirs deletes the skill directories in one scope that have no
// sidecar at all.
func removeOrphanSkillDirs(root string, sd os.DirEntry) {
	if !sd.IsDir() {
		return
	}
	dir := filepath.Join(root, sd.Name())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, e.Name()+".json")); err == nil {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()+".json.tmp"))
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// PurgeDeletedSkill throws away ONE deleted skill (its directory plus the
// sidecar metadata), right now, without waiting for the retention window — the
// per-card 删除 button in the trash.
//
// Like ClearDeletedSkills it removes the directory and the .json sidecar; the
// difference is scope: only the named skill of the given scope goes.
func PurgeDeletedSkill(scope Scope, projectID int64, name string) error {
	if !managedSkillNameRE.MatchString(name) {
		return ErrSkillNotFound
	}
	dir := filepath.Join(DeletedSkillsRoot(), fmt.Sprintf("%s-p%d", scope, projectID), name)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return ErrSkillNotFound
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除技能失败：%w", err)
	}
	_ = os.Remove(dir + ".json")
	skill.Global().Invalidate()
	return nil
}

// ClearDeletedSkills throws away every deleted skill, right now, without waiting
// for the retention window — the 清空 button's backend on the skill tab.
//
// projectID 0 clears only the global set; a project clears the global set plus
// its own (the deleted skills that project can see).
func ClearDeletedSkills(projectID int64) (int, error) {
	root := DeletedSkillsRoot()
	if root == "" {
		return 0, nil
	}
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
	removed := 0
	for _, sc := range scopes {
		dir := filepath.Join(root, fmt.Sprintf("%s-p%d", sc.scope, sc.id))
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".json")
			if name != "" {
				_ = os.RemoveAll(filepath.Join(dir, name))
			}
			if os.Remove(filepath.Join(dir, e.Name())) == nil && name != "" {
				removed++
			}
		}
		// Orphan directories (no sidecar) are thrown away too, on the same
		// one-per-removed-skill counting as above.
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, e.Name()+".json")); err == nil {
				continue
			}
			_ = os.Remove(filepath.Join(dir, e.Name()+".json.tmp"))
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	if removed > 0 {
		skill.Global().Invalidate()
	}
	return removed, nil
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
