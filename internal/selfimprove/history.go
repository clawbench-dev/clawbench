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
)

// Version history is a directory of plain-text snapshots plus a JSON sidecar.
// No git, no database: these are a handful of small text files, and git's
// branches/locks would add failure modes for nothing.
//
//	{DataDir}/self-improve/history/global/<skill>/<id>.md + <id>.json
//	{DataDir}/self-improve/history/p<id>/<skill>/<id>.md + <id>.json
//
// Every apply stores the RESULTING content (kind=apply). A revert stores the
// current content first (kind=revert-backup) and then the restored content
// (kind=revert), so undoing an undo is still possible. Snapshots are taken
// before the file is replaced, and the write itself is atomic, so a crash
// leaves either the old or the new file — never a half one.

func historyDir(scope Scope, projectID int64, skillName string) string {
	if model.DataDir == "" || !managedSkillNameRE.MatchString(skillName) {
		return ""
	}
	root := filepath.Join(model.DataDir, "self-improve", "history")
	if scope == ScopeGlobal {
		return filepath.Join(root, "global", skillName)
	}
	return filepath.Join(root, fmt.Sprintf("p%d", projectID), skillName)
}

// Snapshot stores one version and its sidecar. Caller must hold storeMu when
// this is part of an apply/revert (the exported helpers below do).
func snapshotLocked(scope Scope, projectID int64, skillName, content, summary, kind, suggestionID string) (Version, error) {
	dir := historyDir(scope, projectID, skillName)
	if dir == "" {
		return Version{}, errors.New("history directory not available")
	}
	now := time.Now()
	v := Version{
		ID:           NewID(now),
		Skill:        skillName,
		Scope:        scope,
		ProjectID:    projectID,
		At:           now,
		Summary:      strings.TrimSpace(summary),
		Kind:         kind,
		SuggestionID: suggestionID,
	}
	meta, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return Version{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, v.ID+".md"), []byte(content)); err != nil {
		return Version{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, v.ID+".json"), meta); err != nil {
		return Version{}, err
	}
	return v, nil
}

// Snapshot is snapshotLocked with the package lock taken.
func Snapshot(scope Scope, projectID int64, skillName, content, summary, kind, suggestionID string) (Version, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	return snapshotLocked(scope, projectID, skillName, content, summary, kind, suggestionID)
}

// ListVersions returns the skill's snapshots, newest first. Corrupt sidecars are
// skipped rather than failing the whole history: one bad file must not hide
// every other version.
func ListVersions(scope Scope, projectID int64, skillName string) ([]Version, error) {
	dir := historyDir(scope, projectID, skillName)
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Version, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if readErr != nil {
			continue
		}
		var v Version
		if json.Unmarshal(data, &v) != nil || v.ID == "" {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At.Equal(out[j].At) {
			return out[i].ID > out[j].ID
		}
		return out[i].At.After(out[j].At)
	})
	return out, nil
}

// ReadVersion returns one version's metadata and content.
func ReadVersion(scope Scope, projectID int64, skillName, id string) (Version, string, error) {
	dir := historyDir(scope, projectID, skillName)
	if dir == "" {
		return Version{}, "", errors.New("history directory not available")
	}
	if strings.ContainsAny(id, `/\`) || id == "" {
		return Version{}, "", errors.New("invalid version id")
	}
	meta, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return Version{}, "", err
	}
	var v Version
	if err := json.Unmarshal(meta, &v); err != nil {
		return Version{}, "", err
	}
	content, err := os.ReadFile(filepath.Join(dir, id+".md"))
	if err != nil {
		return Version{}, "", err
	}
	return v, string(content), nil
}

// PreviousVersion returns the version immediately BEFORE id in time order (the
// one the "what changed" diff compares against). ok=false for the oldest.
func PreviousVersion(scope Scope, projectID int64, skillName, id string) (Version, bool) {
	versions, err := ListVersions(scope, projectID, skillName)
	if err != nil {
		return Version{}, false
	}
	// ListVersions is newest first; walk from the end so "previous" means the
	// next older entry.
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].ID == id && i+1 < len(versions) {
			return versions[i+1], true
		}
	}
	return Version{}, false
}

// PruneHistory enforces both retention limits. Whichever is reached first wins
// (design 5.1b): 20 versions OR 30 days.
func PruneHistory(scope Scope, projectID int64, skillName string, keepVersions, keepDays int) error {
	dir := historyDir(scope, projectID, skillName)
	if dir == "" {
		return nil
	}
	versions, err := ListVersions(scope, projectID, skillName)
	if err != nil {
		return err
	}
	if keepVersions <= 0 {
		keepVersions = 20
	}
	if keepDays <= 0 {
		keepDays = 30
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays)
	for i, v := range versions {
		tooMany := i >= keepVersions
		tooOld := v.At.Before(cutoff)
		if !tooMany && !tooOld {
			continue
		}
		_ = os.Remove(filepath.Join(dir, v.ID+".md"))
		_ = os.Remove(filepath.Join(dir, v.ID+".json"))
	}
	return nil
}

// Revert restores one whole skill to a past version.
//
// Whole-file, not one suggestion: this is the disaster-recovery path. The
// current content is snapshotted first, so the revert itself can be undone.
func Revert(scope Scope, projectID int64, skillName, versionID string) (Version, error) {
	storeMu.Lock()
	defer storeMu.Unlock()

	target, targetContent, err := ReadVersion(scope, projectID, skillName, versionID)
	if err != nil {
		return Version{}, err
	}
	path, current, err := ReadManagedSkill(scope, projectID, skillName)
	if err != nil {
		return Version{}, err
	}
	if current == targetContent {
		return Version{}, errors.New("this version is already the current content")
	}
	if _, err := snapshotLocked(scope, projectID, skillName, current, "回退前自动保存", "revert-backup", ""); err != nil {
		return Version{}, err
	}
	if err := writeFileAtomic(path, []byte(targetContent)); err != nil {
		return Version{}, err
	}
	summary := fmt.Sprintf("你手工回退到 %s 那一版", target.At.Local().Format("01-02 15:04"))
	v, err := snapshotLocked(scope, projectID, skillName, targetContent, summary, "revert", "")
	if err != nil {
		return Version{}, err
	}
	_ = PruneHistory(scope, projectID, skillName,
		model.ConfigInstance.SelfImprove.HistoryKeepVersions,
		model.ConfigInstance.SelfImprove.HistoryKeepDays)
	return v, nil
}

// Memory snapshots reuse the same directory tree and diff as skills, with one
// file per snapshot:
//
//	{DataDir}/self-improve/history/memory/global/<version>.json
//	{DataDir}/self-improve/history/memory/p<id>/<version>.json
//
// A snapshot is the whole scope (a JSON array of entries), not one entry:
// v1 rolls back per scope, so the unit of history must match the unit of
// rollback. There is no sidecar: the file name carries the order and the
// metadata comes from the file itself.

// MemorySnapshot is a label used as a Version's Skill field so the history
// tab can group memory versions apart from skill versions.
const MemorySnapshot = "memory"

func memoryHistoryDir(scope Scope, projectID int64) string {
	root := Root()
	if root == "" {
		return ""
	}
	base := filepath.Join(root, "history", "memory")
	if scope == ScopeGlobal {
		return filepath.Join(base, "global")
	}
	if projectID <= 0 {
		return ""
	}
	return filepath.Join(base, fmt.Sprintf("p%d", projectID))
}

// memoryHistoryFile is the path of one memory snapshot.
func memoryHistoryFile(scope Scope, projectID int64, id string) (string, error) {
	dir := memoryHistoryDir(scope, projectID)
	if dir == "" {
		return "", errors.New("memory history directory not available")
	}
	if !validID(id) {
		return "", errors.New("invalid version id")
	}
	return filepath.Join(dir, id+".json"), nil
}

// snapshotMemoryScopeLocked stores the scope's current entries. Caller holds
// memoryMu (and that is enough: memory files are only written under it).
// summary/kind/suggestionID are kept for callers that already log them; the
// file itself has no room for them, so they are not persisted.
func snapshotMemoryScopeLocked(scope Scope, projectID int64, list []MemoryEntry, summary, kind, suggestionID string) error {
	dir := memoryHistoryDir(scope, projectID)
	if dir == "" {
		return errors.New("memory history directory not available")
	}
	if list == nil {
		list = []MemoryEntry{}
	}
	content, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	_ = summary
	_ = kind
	_ = suggestionID
	return writeFileAtomic(filepath.Join(dir, NewID(time.Now())+".json"), content)
}

// ListMemoryVersions returns one scope's memory snapshots, newest first. The
// file name is the snapshot id, which starts with the UTC timestamp, so a name
// sort is a time sort.
func ListMemoryVersions(scope Scope, projectID int64) []Version {
	dir := memoryHistoryDir(scope, projectID)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type snap struct {
		v  Version
		at time.Time
	}
	snaps := make([]snap, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if len(id) < 15 || strings.HasSuffix(id, ".meta") {
			// ".meta" files belong to an earlier layout; they are not snapshots.
			continue
		}
		n := 0
		if data, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			var list []MemoryEntry
			if json.Unmarshal(data, &list) == nil {
				n = len(list)
			}
		}
		// Two snapshots can share the same second (upsert + edit in one test or
		// one pass), so the id is not enough to order them. File mtime is.
		at, _ := time.Parse("20060102-150405", id[:15])
		if info, err := e.Info(); err == nil {
			at = info.ModTime()
		}
		snaps = append(snaps, snap{v: Version{
			ID:        id,
			Skill:     MemorySnapshot,
			Scope:     scope,
			ProjectID: projectID,
			Summary:   fmt.Sprintf("%d 条", n),
			Kind:      "snapshot",
		}, at: at})
	}
	sort.Slice(snaps, func(i, j int) bool {
		if !snaps[i].at.Equal(snaps[j].at) {
			return snaps[i].at.After(snaps[j].at)
		}
		return snaps[i].v.ID > snaps[j].v.ID
	})
	out := make([]Version, 0, len(snaps))
	for i, s := range snaps {
		s.v.At = s.at
		// The newest snapshot is what the current file was written from; the UI
		// uses this to disable "revert" on the row that changes nothing.
		s.v.Current = i == 0
		out = append(out, s.v)
	}
	return out
}

// ReadMemoryVersion returns one snapshot's entries.
func ReadMemoryVersion(scope Scope, projectID int64, id string) ([]MemoryEntry, error) {
	path, err := memoryHistoryFile(scope, projectID, id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []MemoryEntry
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}
