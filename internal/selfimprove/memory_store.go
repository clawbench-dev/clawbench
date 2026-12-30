package selfimprove

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/model"
)

// Memory entries are the "what is true" half of the loop: user preferences,
// fixed project facts, and environment capabilities. They are injected into
// every system prompt, so they must stay few and exact.
//
// Storage (design 7.12):
//
//	{DataDir}/self-improve/memory/global.json
//	{DataDir}/self-improve/memory/p<id>.json
//	{DataDir}/self-improve/memory/global.md   (human-readable render)
//	{DataDir}/self-improve/memory/p<id>.md

// MemoryKind is one of the three kinds from design 7.1.
type MemoryKind string

const (
	MemoryPreference  MemoryKind = "preference"
	MemoryFact        MemoryKind = "fact"
	MemoryEnvironment MemoryKind = "environment"
)

// MemoryStatus mirrors the skill suggestion lifecycle, with "superseded" for
// an entry replaced by a newer one and "deleted" for a user removal.
type MemoryStatus string

const (
	MemoryPending    MemoryStatus = "pending"
	MemoryAgreed     MemoryStatus = "agreed"
	MemoryWriting    MemoryStatus = "writing"
	MemoryApplied    MemoryStatus = "applied"
	MemorySuperseded MemoryStatus = "superseded"
	MemoryDeleted    MemoryStatus = "deleted"
)

// DeletedBy is who deleted an entry: the user's own click, or the review agent
// finding it wrong. Both are deletions — the label only says whose it was.
type DeletedBy string

const (
	// DeletedByUser is the user pressing 删除.
	DeletedByUser DeletedBy = "user"
	// DeletedByAI is the review agent deleting an entry that no longer holds
	// (contradicts another entry, outdated, wrong sentence).
	DeletedByAI DeletedBy = "ai"
)

// MemoryAction is what applying a pending memory suggestion will do.
type MemoryAction string

const (
	MemoryActionAdd     MemoryAction = "add"
	MemoryActionRevise  MemoryAction = "revise"
	MemoryActionMerge   MemoryAction = "merge"
	MemoryActionPromote MemoryAction = "promote"
)

// MemorySource points at the message a memory was learned from.
type MemorySource struct {
	SessionID string    `json:"session_id"`
	MessageID int64     `json:"message_id"`
	Quote     string    `json:"quote"`
	At        time.Time `json:"at"`
}

// MemoryEntry is one stored memory (design 7.2).
type MemoryEntry struct {
	ID        string     `json:"id"`
	Scope     Scope      `json:"scope"`
	ProjectID int64      `json:"project_id,omitempty"`
	Kind      MemoryKind `json:"kind"`
	// Subject is a stable short topic. Same scope + same subject = same entry;
	// a new statement replaces the old one (design 7.3).
	Subject    string         `json:"subject"`
	Content    string         `json:"content"`
	Sources    []MemorySource `json:"sources"`
	Confidence Confidence     `json:"confidence"`
	// Status is "applied" for live entries; pending entries live in the
	// suggestion queue, not here.
	Status MemoryStatus `json:"status"`
	// Version increments on every content change.
	Version         int        `json:"version"`
	ConfirmedCount  int        `json:"confirmed_count"`
	LastConfirmedAt *time.Time `json:"last_confirmed_at,omitempty"`
	MergedInto      string     `json:"merged_into,omitempty"`
	ArchivedAt      *time.Time `json:"archived_at,omitempty"`
	// DeletedBy records who took the entry out of injection: the user's own
	// click ("user") or the review agent finding it wrong ("ai"). Empty on
	// entries archived before this field existed.
	DeletedBy DeletedBy `json:"deleted_by,omitempty"`
	// DeletedReason is the note on why the entry left injection: what the
	// review agent saw wrong with it, empty when the user deleted it. The
	// record stays on the entry so the deletion is visible, not silent.
	DeletedReason string `json:"deleted_reason,omitempty"`
	// Pinned is the user's 图钉: the review agent may not delete a pinned
	// memory nor replace its content. The user can still edit or delete it
	// (and unpin it) at will.
	Pinned    bool       `json:"pinned"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	AppliedAt *time.Time `json:"applied_at,omitempty"`
}

// Archived reports whether the entry has left injection.
func (e MemoryEntry) Archived() bool { return e.ArchivedAt != nil }

// Live reports whether the entry participates in injection: applied, not
// merged, not archived.
func (e MemoryEntry) Live() bool {
	return e.Status == MemoryApplied && e.MergedInto == "" && e.ArchivedAt == nil
}

// ErrMemoryNotFound is returned by the entry-level operations when no entry
// with that id exists in the scope. The route layer maps it to 404; a bare
// string comparison would break the day the message changes.
var ErrMemoryNotFound = errors.New("selfimprove: memory not found")

// ErrMemoryScopeConflict is returned when a scope move would collide with an
// entry that already lives in the target scope with the same subject (the two
// would be the same topic, so one has to win — the user's call, not a silent
// merge).
var ErrMemoryScopeConflict = errors.New("selfimprove: memory subject already exists in the target scope")

// ErrMemoryNeedsProject is returned when a move needs a real project id (demoting
// a global entry, or promoting a project entry) and none was given. The route
// maps it to 400 with a sentence the user can act on.
var ErrMemoryNeedsProject = errors.New("selfimprove: this move needs a project")

// ErrMemoryNotLive is returned when a move is asked for an entry that is not in
// injection (deleted / archived / merged). Only live entries have a scope worth
// moving: carrying an archived one into the other file would just move a
// trash row around. The UI only offers the button on live cards, so this is
// the API's own guard.
var ErrMemoryNotLive = errors.New("selfimprove: only live memories can change scope")

// ErrMemoryNotDeleted is returned when a permanent delete is asked for an entry
// that is not in the trash. Deleting a live entry outright would skip the
// recoverable archive step the whole design rests on.
var ErrMemoryNotDeleted = errors.New("selfimprove: only deleted memories can be purged")

// ErrMemoryPinned is returned when the review agent (memory_write / the
// nightly pass) tries to delete or replace a memory the user pinned (图钉).
// The user's own delete and edit are still allowed.
var ErrMemoryPinned = errors.New("selfimprove: this memory is pinned")

// saveMemoryScope is the write step of a scope move. It is a package var so
// tests can inject a write failure and prove the move's ordering rule (target
// first, source second) never loses an entry.
var saveMemoryScope = saveMemoryLocked

// MoveMemoryScope moves one entry between 项目 and 全局, keeping everything
// about it (id, subject, content, confirmations, sources).
//
// It is a move, not a copy: promoting a project memory removes it from the
// project file, otherwise the same sentence would be injected twice (once in
// each scope) and editing one would silently drift from the other.
//
// projectID is the source project for a demotion (from global) and the target
// for a promotion (to global); the direction is decided by the entry's current
// scope, so the caller cannot promote a global entry by mistake.
func MoveMemoryScope(id string, projectID int64, now time.Time) (MemoryEntry, error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()

	global, err := loadMemoryLocked(ScopeGlobal, 0)
	if err != nil {
		return MemoryEntry{}, err
	}
	for i := range global {
		if global[i].ID == id {
			if !global[i].Live() {
				return MemoryEntry{}, ErrMemoryNotLive
			}
			return demoteLocked(global, i, projectID, now)
		}
	}
	return promoteLocked(global, id, projectID, now)
}

// demoteLocked moves global[i] into the project. Caller holds memoryMu and
// passes the loaded global list (it is replaced, not mutated in place).
//
// The TARGET file is written first and the source removed second: if the
// second write fails, the worst case is a duplicate the user can see and
// delete — never an entry that vanished from both files.
func demoteLocked(global []MemoryEntry, i int, projectID int64, now time.Time) (MemoryEntry, error) {
	if projectID <= 0 {
		return MemoryEntry{}, ErrMemoryNeedsProject
	}
	entry := global[i]
	project, perr := loadMemoryLocked(ScopeProject, projectID)
	if perr != nil {
		return MemoryEntry{}, perr
	}
	if _, dup := findLiveBySubject(project, entry.Subject); dup {
		return MemoryEntry{}, ErrMemoryScopeConflict
	}
	if cerr := checkMemoryCapacity(project); cerr != nil {
		return MemoryEntry{}, cerr
	}
	entry.Scope = ScopeProject
	entry.ProjectID = projectID
	entry.UpdatedAt = now
	if serr := saveMemoryScope(ScopeProject, projectID, append(project, entry)); serr != nil {
		return MemoryEntry{}, serr
	}
	remaining := append(append([]MemoryEntry{}, global[:i]...), global[i+1:]...)
	if serr := saveMemoryScope(ScopeGlobal, 0, remaining); serr != nil {
		return MemoryEntry{}, serr
	}
	return entry, nil
}

// promoteLocked moves one project entry into the global list. Same
// target-first write order as demoteLocked.
func promoteLocked(global []MemoryEntry, id string, projectID int64, now time.Time) (MemoryEntry, error) {
	// The entry must belong to this project: another project's memory is not
	// something this project's panel may promote.
	if projectID <= 0 {
		return MemoryEntry{}, ErrMemoryNotFound
	}
	project, perr := loadMemoryLocked(ScopeProject, projectID)
	if perr != nil {
		return MemoryEntry{}, perr
	}
	pi := -1
	for i := range project {
		if project[i].ID == id {
			pi = i
			break
		}
	}
	if pi < 0 {
		return MemoryEntry{}, ErrMemoryNotFound
	}
	entry := project[pi]
	if !entry.Live() {
		return MemoryEntry{}, ErrMemoryNotLive
	}
	if _, dup := findLiveBySubject(global, entry.Subject); dup {
		return MemoryEntry{}, ErrMemoryScopeConflict
	}
	if cerr := checkMemoryCapacity(global); cerr != nil {
		return MemoryEntry{}, cerr
	}
	entry.Scope = ScopeGlobal
	entry.ProjectID = 0
	entry.UpdatedAt = now
	if serr := saveMemoryScope(ScopeGlobal, 0, append(global, entry)); serr != nil {
		return MemoryEntry{}, serr
	}
	remaining := append(append([]MemoryEntry{}, project[:pi]...), project[pi+1:]...)
	if serr := saveMemoryScope(ScopeProject, projectID, remaining); serr != nil {
		return MemoryEntry{}, serr
	}
	return entry, nil
}

var memoryMu sync.RWMutex

func memoryDir() string { return filepath.Join(Root(), "memory") }

func memoryFile(scope Scope, projectID int64) (string, error) {
	if Root() == "" {
		return "", errors.New("selfimprove: data dir not resolved")
	}
	if scope == ScopeGlobal {
		return filepath.Join(memoryDir(), "global.json"), nil
	}
	if projectID <= 0 {
		return "", fmt.Errorf("selfimprove: project memory needs a project id")
	}
	return filepath.Join(memoryDir(), fmt.Sprintf("p%d.json", projectID)), nil
}

// loadMemoryLocked reads one scope's entries. Missing file = empty list.
func loadMemoryLocked(scope Scope, projectID int64) ([]MemoryEntry, error) {
	path, err := memoryFile(scope, projectID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("selfimprove: read memory: %w", err)
	}
	var list []MemoryEntry
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("selfimprove: decode memory %s: %w", path, err)
	}
	return list, nil
}

// saveMemoryLocked writes entries and refreshes the .md mirror. Caller holds
// memoryMu for writing.
func saveMemoryLocked(scope Scope, projectID int64, list []MemoryEntry) error {
	path, err := memoryFile(scope, projectID)
	if err != nil {
		return err
	}
	if list == nil {
		list = []MemoryEntry{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("selfimprove: encode memory: %w", err)
	}
	if err := writeFileAtomic(path, data); err != nil {
		return err
	}
	md := renderMemoryMarkdown(list)
	return writeFileAtomic(strings.TrimSuffix(path, ".json")+".md", []byte(md))
}

// ListMemory returns one scope's entries (all statuses). projectID is ignored
// for global.
func ListMemory(scope Scope, projectID int64) ([]MemoryEntry, error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	return loadMemoryLocked(scope, projectID)
}

// FindMemorySubject returns the subject (the entry's title) of the memory with
// this id, across every scope file. The confirm dialog uses it to name the
// entry being deleted instead of showing only its id; a miss returns false and
// the dialog degrades to the id.
func FindMemorySubject(id string) (string, bool) {
	id = strings.TrimSpace(id)
	if id == "" || Root() == "" {
		return "", false
	}
	memoryMu.Lock()
	defer memoryMu.Unlock()
	if list, err := loadMemoryLocked(ScopeGlobal, 0); err == nil {
		if subject, ok := memorySubjectIn(list, id); ok {
			return subject, true
		}
	}
	entries, err := os.ReadDir(memoryDir())
	if err != nil {
		return "", false
	}
	for _, de := range entries {
		scope, pid, ok := memoryScopeOfFile(de)
		if !ok {
			continue
		}
		list, err := loadMemoryLocked(scope, pid)
		if err != nil {
			continue
		}
		if subject, ok := memorySubjectIn(list, id); ok {
			return subject, true
		}
	}
	return "", false
}

// memorySubjectIn returns the subject of the entry with this id, when it has one.
func memorySubjectIn(list []MemoryEntry, id string) (string, bool) {
	for _, e := range list {
		if e.ID == id && e.Subject != "" {
			return e.Subject, true
		}
	}
	return "", false
}

// memoryScopeOfFile maps a directory entry to a project-scope memory file's
// (scope, project id); anything else (subdirs, non-json, the global file) is
// reported as not a project file.
func memoryScopeOfFile(de os.DirEntry) (Scope, int64, bool) {
	if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
		return "", 0, false
	}
	scope, pid, ok := parseMemoryScopeFile(de.Name())
	if !ok || scope == ScopeGlobal {
		return "", 0, false
	}
	return scope, pid, true
}

// ListLiveMemory returns the injectable entries for a project: globals plus the
// project's own, applied and neither merged nor archived.
func ListLiveMemory(projectID int64) (global, project []MemoryEntry) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	g, _ := loadMemoryLocked(ScopeGlobal, 0)
	for _, e := range g {
		if e.Live() {
			global = append(global, e)
		}
	}
	if projectID > 0 {
		p, _ := loadMemoryLocked(ScopeProject, projectID)
		for _, e := range p {
			if e.Live() {
				project = append(project, e)
			}
		}
	}
	return global, project
}

// FindLiveBySubject returns the live entry in the same scope with the same
// subject (case/space-insensitive), or false.
func findLiveBySubject(list []MemoryEntry, subject string) (int, bool) {
	key := subjectKey(subject)
	for i, e := range list {
		if !e.Archived() && e.MergedInto == "" && e.Status == MemoryApplied && subjectKey(e.Subject) == key {
			return i, true
		}
	}
	return -1, false
}

func subjectKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func fallbackMemoryID(now time.Time) string {
	return fmt.Sprintf("mem-%s-%04x", now.Format("20060102"), now.Nanosecond()%0x10000)
}

// UpsertMemory writes one entry into its scope. Same subject replaces (old
// version recorded through replaced), different subject appends. It returns the
// stored entry and the previous content when this was a replacement.
//
// Caller must NOT hold memoryMu or storeMu.
func UpsertMemory(entry MemoryEntry, now time.Time) (stored MemoryEntry, replaced *MemoryEntry, err error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	return upsertMemoryLocked(entry, now)
}

// upsertMemoryLocked is UpsertMemory for callers already holding memoryMu.
func upsertMemoryLocked(entry MemoryEntry, now time.Time) (stored MemoryEntry, replaced *MemoryEntry, err error) {
	entry, err = normalizeNewMemory(entry, now)
	if err != nil {
		return MemoryEntry{}, nil, err
	}
	list, err := loadMemoryLocked(entry.Scope, entry.ProjectID)
	if err != nil {
		return MemoryEntry{}, nil, err
	}
	if i, ok := findLiveBySubject(list, entry.Subject); ok {
		old := list[i]
		if old.Pinned {
			// A pinned memory is locked: the review agent / MCP tool may not
			// revise it (nor smuggle a change in through a same-subject add).
			return MemoryEntry{}, nil, ErrMemoryPinned
		}
		prev := old
		entry.ID = old.ID
		entry.CreatedAt = old.CreatedAt
		entry.Version = old.Version + 1
		entry.ConfirmedCount = old.ConfirmedCount
		entry.LastConfirmedAt = old.LastConfirmedAt
		// Keep prior sources; the new evidence is appended.
		entry.Sources = append(append([]MemorySource{}, old.Sources...), entry.Sources...)
		list[i] = entry
		replaced = &prev
	} else {
		if err := checkMemoryCapacity(list); err != nil {
			return MemoryEntry{}, nil, err
		}
		if entry.Version == 0 {
			entry.Version = 1
		}
		list = append(list, entry)
	}
	if err := saveMemoryLocked(entry.Scope, entry.ProjectID, list); err != nil {
		return MemoryEntry{}, nil, err
	}
	return entry, replaced, nil
}

// normalizeNewMemory fills the fields every new entry needs. A new entry is
// confirmed by the session that produced it: "confirmed 0 times" would read as
// "nobody ever said this". Revisions keep the old count — being restated
// differently is not a confirmation.
func normalizeNewMemory(entry MemoryEntry, now time.Time) (MemoryEntry, error) {
	if entry.Subject == "" || entry.Content == "" {
		return MemoryEntry{}, errors.New("selfimprove: memory subject and content are required")
	}
	if len(entry.Sources) == 0 {
		return MemoryEntry{}, errors.New("selfimprove: memory needs at least one source")
	}
	if entry.Kind == "" {
		entry.Kind = MemoryFact
	}
	entry.Status = MemoryApplied
	if entry.ID == "" {
		entry.ID = NewMemoryID(now)
	}
	if entry.Confidence == "" {
		entry.Confidence = ConfidenceFact
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	entry.UpdatedAt = now
	applied := now
	entry.AppliedAt = &applied
	if entry.ConfirmedCount == 0 && entry.LastConfirmedAt == nil {
		entry.ConfirmedCount = 1
		entry.LastConfirmedAt = &applied
	}
	return entry, nil
}

// checkMemoryCapacity refuses a NEW entry when the scope is full. Capacity is a
// hard stop, not a silent eviction: a memory is injected into every prompt, so
// dropping one to make room is the user's call. The error names the weakest
// entry so the fix is one click away.
func checkMemoryCapacity(list []MemoryEntry) error {
	limit := model.ConfigInstance.SelfImprove.MemoryMaxEntries
	if limit <= 0 {
		return nil
	}
	live := 0
	for _, e := range list {
		if e.Live() {
			live++
		}
	}
	if live < limit {
		return nil
	}
	if w, ok := WeakestMemory(list); ok {
		return fmt.Errorf("记忆已满（%d 条）：请先归档「%s」再继续", limit, w.Subject)
	}
	return fmt.Errorf("记忆已满（%d 条）：生效的记忆都被钉住了，取消钉住或归档一条再继续", limit)
}

// SetMemoryPinned toggles the user's 图钉 on one entry. Pinning is only
// meaningful on a live entry (a trashed entry is already gone); the user's own
// edit and delete stay allowed, the pin blocks the review agent from deleting
// or rewriting it.
func SetMemoryPinned(scope Scope, projectID int64, id string, pinned bool, now time.Time) (MemoryEntry, error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return MemoryEntry{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return MemoryEntry{}, ErrMemoryNotFound
	}
	if pinned && !list[idx].Live() {
		return MemoryEntry{}, ErrMemoryNotLive
	}
	list[idx].Pinned = pinned
	list[idx].UpdatedAt = now
	if err := saveMemoryLocked(scope, projectID, list); err != nil {
		return MemoryEntry{}, err
	}
	return list[idx], nil
}

// RedactMemoryText drops a candidate whose text carries a secret or personal
// identifier (design 7.9). The server applies this again after the model: a
// model can quote a key back at us even though the prompt forbade it. The
// returned reason names the pattern that matched, for the log.
func RedactMemoryText(s string) (reason string, hit bool) {
	for _, p := range sensitivePatterns {
		if p.re.MatchString(s) {
			return p.name, true
		}
	}
	return "", false
}

// DeleteMemory takes one entry out of injection. Deleting is not a purge: the
// entry stays in the list for the retention window (see MemoryRetentionDays)
// as a visible "已删除" row and only disappears when that window runs out.
func DeleteMemory(scope Scope, projectID int64, id string, by DeletedBy, reason string, now time.Time) error {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return ErrMemoryNotFound
	}
	if list[idx].Pinned && by == DeletedByAI {
		// 钉住只挡 AI 整理时的删除；用户自己点删除仍然允许。
		return ErrMemoryPinned
	}
	at := now
	list[idx].ArchivedAt = &at
	list[idx].DeletedBy = by
	list[idx].DeletedReason = strings.TrimSpace(reason)
	list[idx].UpdatedAt = now
	list[idx].Status = MemoryDeleted
	return saveMemoryLocked(scope, projectID, list)
}

// RestoreMemory undoes a delete, while the entry is still inside the
// retention window (once the purge has run there is nothing left to restore).
func RestoreMemory(scope Scope, projectID int64, id string, now time.Time) error {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].ID == id {
			list[i].ArchivedAt = nil
			list[i].DeletedBy = ""
			list[i].DeletedReason = ""
			list[i].Status = MemoryApplied
			list[i].UpdatedAt = now
			return saveMemoryLocked(scope, projectID, list)
		}
	}
	return ErrMemoryNotFound
}

// PurgeDeletedMemoryEntry throws away ONE deleted entry, right now, without
// waiting for the retention window — the per-card 删除 button in the trash.
//
// It only touches an entry that is ALREADY deleted: calling it on a live entry
// is a conflict, not a silent delete. Deleting is irreversible (unlike
// DeleteMemory, which is an archive) and the UI confirms first.
func PurgeDeletedMemoryEntry(scope Scope, projectID int64, id string) error {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrMemoryNotFound
	}
	if list[idx].ArchivedAt == nil {
		return ErrMemoryNotDeleted
	}
	kept := append(append([]MemoryEntry{}, list[:idx]...), list[idx+1:]...)
	return saveMemoryLocked(scope, projectID, kept)
}

// ClearDeletedMemory throws away every deleted entry of one scope, right now,
// without waiting for the retention window. This is the "清空" button's backend:
// the user has decided these are not coming back.
//
// It only touches entries ALREADY deleted; live entries are never affected.
func ClearDeletedMemory(scope Scope, projectID int64) (int, error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return 0, err
	}
	kept := make([]MemoryEntry, 0, len(list))
	removed := 0
	for _, e := range list {
		if e.ArchivedAt != nil {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	if removed == 0 {
		return 0, nil
	}
	if err := saveMemoryLocked(scope, projectID, kept); err != nil {
		return 0, err
	}
	return removed, nil
}

// PurgeDeletedMemory removes the entries whose retention window has run out,
// for one scope. This is the only place a memory is really thrown away — a
// delete only marks the entry and starts the clock.
func PurgeDeletedMemory(scope Scope, projectID int64, cutoff time.Time) (int, error) {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return 0, err
	}
	kept := make([]MemoryEntry, 0, len(list))
	removed := 0
	for _, e := range list {
		if e.ArchivedAt != nil && e.ArchivedAt.Before(cutoff) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	if removed == 0 {
		return 0, nil
	}
	if err := saveMemoryLocked(scope, projectID, kept); err != nil {
		return 0, err
	}
	return removed, nil
}

// EditMemory is the user's manual change of content (or subject). It takes
// effect immediately; there is no history or revert.
func EditMemory(scope Scope, projectID int64, id, subject, content string, now time.Time) (MemoryEntry, error) {
	subject = strings.TrimSpace(subject)
	content = strings.TrimSpace(content)
	if subject == "" || content == "" {
		return MemoryEntry{}, errors.New("selfimprove: subject and content cannot be empty")
	}
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return MemoryEntry{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return MemoryEntry{}, ErrMemoryNotFound
	}
	list[idx].Subject = subject
	list[idx].Content = content
	list[idx].Version++
	list[idx].UpdatedAt = now
	if err := saveMemoryLocked(scope, projectID, list); err != nil {
		return MemoryEntry{}, err
	}
	return list[idx], nil
}

// NewMemoryID builds a memory id from the date plus 4 hex chars, matching the
// design's "mem-20261214-1a2b" shape. It is an identifier, not a hash of
// anything secret: the suffix just has to differ between calls in one day.
func NewMemoryID(now time.Time) string {
	b := make([]byte, 2)
	if _, err := rand.Read(b); err != nil {
		// The random source being unavailable is the only reason to fall back.
		return fallbackMemoryID(now)
	}
	return "mem-" + now.Format("20060102") + "-" + hex.EncodeToString(b)
}

// sortedByInjectOrder is the injection ordering: preference > fact >
// environment; within a kind, newest confirmation first, then most confirmed.
func sortedByInjectOrder(list []MemoryEntry) []MemoryEntry {
	rank := func(k MemoryKind) int {
		switch k {
		case MemoryPreference:
			return 0
		case MemoryFact:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		ri, rj := rank(list[i].Kind), rank(list[j].Kind)
		if ri != rj {
			return ri < rj
		}
		ti, tj := confirmedAt(list[i]), confirmedAt(list[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return list[i].ConfirmedCount > list[j].ConfirmedCount
	})
	return list
}

func confirmedAt(e MemoryEntry) time.Time {
	if e.LastConfirmedAt != nil {
		return *e.LastConfirmedAt
	}
	return e.CreatedAt
}

func kindLabel(k MemoryKind) string {
	switch k {
	case MemoryPreference:
		return "偏好"
	case MemoryFact:
		return "事实"
	default:
		return "环境"
	}
}

// RenderMemorySection renders the two scopes into an injectable block.
//
// Rules (design 7.6): only live entries are injected, in inject order
// (preference > fact > environment). Every live entry is included: there is
// no length cap, so what the user sees in the memory panel is exactly what
// reaches the prompt. memory_max_entries bounds the count at write time.
func RenderMemorySection(global, project []MemoryEntry) string {
	g, p := memoryLines(global), memoryLines(project)
	if len(g) == 0 && len(p) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 已确认的记忆（直接遵守）\n\n")
	if len(g) > 0 {
		b.WriteString("### 全局\n")
		for _, l := range g {
			b.WriteString(l)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(p) > 0 {
		b.WriteString("### 本项目\n")
		for _, l := range p {
			b.WriteString(l)
			b.WriteString("\n")
		}
	}
	b.WriteString("\n")
	return b.String()
}

// InjectedMemorySize reports the size of the injected memory block for the
// memory panel: characters (runes) and an approximate token count, computed
// from the exact same text RenderMemorySection hands to the prompt. The panel
// shows it so the user can see how much room the memories take every turn.
func InjectedMemorySize(global, project []MemoryEntry) (chars, tokens int) {
	s := RenderMemorySection(global, project)
	if s == "" {
		return 0, 0
	}
	return len([]rune(s)), compaction.EstimateTokens(s)
}

// memoryLines renders one scope's live entries in inject order.
func memoryLines(entries []MemoryEntry) []string {
	ordered := sortedByInjectOrder(liveOnly(entries))
	if len(ordered) == 0 {
		return nil
	}
	lines := make([]string, len(ordered))
	for i, e := range ordered {
		lines[i] = "- [" + kindLabel(e.Kind) + "] " + strings.TrimSpace(e.Content)
	}
	return lines
}

// renderMemoryMarkdown is the human-readable mirror of one scope file.
func renderMemoryMarkdown(list []MemoryEntry) string {
	var b strings.Builder
	b.WriteString("# 记忆\n\n")
	if len(list) == 0 {
		b.WriteString("（暂无）\n")
		return b.String()
	}
	for _, e := range sortedByInjectOrder(liveOnly(list)) {
		b.WriteString("- [")
		b.WriteString(kindLabel(e.Kind))
		b.WriteString("] **")
		b.WriteString(e.Subject)
		b.WriteString("**：")
		b.WriteString(e.Content)
		if e.ConfirmedCount > 0 {
			fmt.Fprintf(&b, "（确认 %d 次）", e.ConfirmedCount)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func liveOnly(list []MemoryEntry) []MemoryEntry {
	out := make([]MemoryEntry, 0, len(list))
	for _, e := range list {
		if e.Live() {
			out = append(out, e)
		}
	}
	return out
}
