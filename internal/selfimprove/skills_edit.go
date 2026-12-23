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

// 技能的删除与回收站 —— 记忆那边对应的是 ArchiveMemory。
//
// 技能卡片不再提供改名 / 改简介：技能是一个 markdown 文件，内容多，直接在
// 文件里改（面板上的「打开」跳到文件查看器）。这里只碰托管技能
// （ManagedSkillsRoot 之下），删除立即生效，保留期内可恢复。

// ErrSkillNotFound means the named managed skill does not exist (or was deleted).
var ErrSkillNotFound = errors.New("selfimprove: skill not found")

// ErrSkillRestoreConflict means a live skill with that name already exists,
// so restoring the deleted one would overwrite it.
var ErrSkillRestoreConflict = errors.New("selfimprove: skill restore conflict")

// ErrSkillScopeConflict means the target scope already has a skill with that
// name, so moving this one over would overwrite it.
var ErrSkillScopeConflict = errors.New("selfimprove: skill name already used in the target scope")

// ErrSkillNeedsProject means a scope move needed a registered project (demote
// to a project, or promote from one) and the caller has none.
var ErrSkillNeedsProject = errors.New("selfimprove: skill scope move needs a project")

// skillDirFor resolves the skill directory for callers that already validated
// the name. A project scope whose directory cannot be resolved (no project
// path) is an error, never filepath.Dir("") — that is ".", the process CWD,
// and deleting or moving that would be catastrophic.
func skillDirFor(scope Scope, projectID int64, name string) (string, error) {
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", err
	}
	return filepath.Dir(path), nil
}

// MoveManagedSkillScope moves one managed skill between 项目 and 全局, keeping
// its directory (the SKILL.md body is untouched; only the scope folder changes).
//
// It is a move, not a copy: the skill leaves its old scope folder, so the same
// name does not appear twice (once in each scope) with one copy silently
// drifting from the other. The direction is decided by the target: moving to
// global takes the project's copy, moving to project takes the global one.
// A same-named skill already in the target scope is refused rather than
// overwritten.
func MoveManagedSkillScope(name string, projectID int64, target Scope) (ManagedSkill, error) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !managedSkillNameRE.MatchString(name) {
		return ManagedSkill{}, fmt.Errorf("invalid skill name %q", name)
	}
	if target != ScopeGlobal && target != ScopeProject {
		return ManagedSkill{}, fmt.Errorf("unknown scope %q", target)
	}
	if projectID <= 0 {
		return ManagedSkill{}, ErrSkillNeedsProject
	}
	var srcScope Scope
	if target == ScopeGlobal {
		srcScope = ScopeProject
	} else {
		srcScope = ScopeGlobal
	}
	srcDir, err := skillDirFor(srcScope, projectID, name)
	if err != nil {
		return ManagedSkill{}, err
	}
	dstDir, err := skillDirFor(target, projectID, name)
	if err != nil {
		return ManagedSkill{}, err
	}
	if _, err = os.Stat(srcDir); err != nil {
		if os.IsNotExist(err) {
			return ManagedSkill{}, ErrSkillNotFound
		}
		return ManagedSkill{}, err
	}
	if _, err = os.Stat(dstDir); err == nil {
		return ManagedSkill{}, ErrSkillScopeConflict
	}
	if err = os.MkdirAll(filepath.Dir(dstDir), 0o755); err != nil {
		return ManagedSkill{}, fmt.Errorf("移动技能失败：%w", err)
	}
	if err = os.Rename(srcDir, dstDir); err != nil {
		return ManagedSkill{}, fmt.Errorf("移动技能失败：%w", err)
	}
	skill.Global().Invalidate()

	skills, err := ListManagedSkills(projectID)
	if err != nil {
		return ManagedSkill{}, err
	}
	for _, s := range skills {
		if s.Name == name && s.Scope == target {
			return s, nil
		}
	}
	return ManagedSkill{}, ErrSkillNotFound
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
	dir, err := skillDirFor(scope, projectID, name)
	if err != nil {
		return err
	}
	if _, err = os.Stat(dir); err != nil {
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
	dst, err := skillDirFor(scope, projectID, name)
	if err != nil {
		return err
	}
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
