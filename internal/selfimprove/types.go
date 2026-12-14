// Package selfimprove implements the skill self-improvement loop.
//
// It is deliberately a leaf package: it imports model, skill and summarize,
// never service/handler/plugin. The HTTP surface lives in
// internal/plugin/selfimprove; the nightly scheduler calls RunNow from
// internal/service's startup path.
//
// The loop is: a nightly job reads archived / soft-deleted sessions one by one
// and asks a cheap model to turn each into INTENT suggestions (never a diff) —
// skills ("how to do it") and memories ("what is true"). The user accepts or
// rejects them, and only an explicit "apply" (or the timer) writes: skills go
// through the in-process writer that re-reads the target and patches one
// segment, memories go through memory_store.
// Every write is preceded by a full-file snapshot so it can be reverted.
package selfimprove

import "time"

// SectionID is the config section this feature owns ("self_improve"). Exported
// so the plugin registration can declare its ConfigFields without spelling the
// string a second time.
const SectionID = "self_improve"

// Status is the lifecycle state of one suggestion.
//
// "writing" is transient and only ever set while the serial applier owns the
// record; a crash leaves it as "agreed" on the next load (see RecoverWriting).
type Status string

const (
	StatusPending  Status = "pending"
	StatusAgreed   Status = "agreed"
	StatusWriting  Status = "writing"
	StatusApplied  Status = "applied"
	StatusRejected Status = "rejected"
)

// Scope decides where a managed skill lives and who sees it.
type Scope string

const (
	// ScopeProject is a skill visible only to one project's sessions.
	ScopeProject Scope = "project"
	// ScopeGlobal is visible to every project (project_id = 0).
	ScopeGlobal Scope = "global"
)

// Confidence separates "this happened and I can point at it" from "I think
// this is probably true". A guess never becomes a suggestion on its own: the
// nightly pass either attaches evidence or drops it (design 4.3/4.4).
type Confidence string

const (
	ConfidenceFact  Confidence = "fact"
	ConfidenceGuess Confidence = "guess"
)

// SuggestionType tells the review UI (and the applier) which half of the loop
// a record belongs to. Empty in old records means "skill": that is all the
// queue held before memory existed.
type SuggestionType string

const (
	SuggestionSkill  SuggestionType = "skill"
	SuggestionMemory SuggestionType = "memory"
)

// SuggestionAction is what applying a record will do to its target.
//
//   - skill: "add" only today (write a rule into the skill).
//   - memory add / revise / merge / promote: see design 8.1 and 8.7.
type SuggestionAction string

// Suggestion is one intent-level proposal. It says which skill, which section,
// what is wrong, and what it should become — never "change line N", because a
// line number stops being true the moment anyone edits the file.
//
// Memory suggestions reuse the same queue (design 7.11: "建议相关接口不变，靠
// type 字段区分"), carrying Memory instead of the skill fields.
type Suggestion struct {
	ID        string           `json:"id"`
	ProjectID int64            `json:"projectId"`
	Scope     Scope            `json:"scope"`
	Type      SuggestionType   `json:"type,omitempty"`
	Action    SuggestionAction `json:"action,omitempty"`
	// Memory is set when Type == memory: subject / kind / content to write.
	Memory *MemoryProposal `json:"memory,omitempty"`
	// MemorySource is the message this memory was learned from.
	MemorySource *MemorySource `json:"memorySource,omitempty"`
	// MemoryID is the existing entry a revise touches ("" for an add).
	MemoryID string `json:"memoryId,omitempty"`
	// Replaces is the existing entry a revise/merge/promote will change, so
	// the card can show "old → new" without a second lookup.
	Replaces   *MemoryEntry `json:"replaces,omitempty"`
	Skill      string       `json:"skill"`
	Section    string       `json:"section"`
	Problem    string       `json:"problem"`
	Desired    string       `json:"desired"`
	Evidence   string       `json:"evidence"`
	Confidence Confidence   `json:"confidence"`
	Status     Status       `json:"status"`
	// RejectReason is filled when the user rejects; it is shown in the
	// "rejected" list so the user can decide whether to undo.
	RejectReason string     `json:"rejectReason,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	DecidedAt    *time.Time `json:"decidedAt,omitempty"`
	AppliedAt    *time.Time `json:"appliedAt,omitempty"`
	// Error is the last apply failure, kept on an "agreed" record so the UI
	// can explain why it did not land.
	Error string `json:"error,omitempty"`
	// VersionID points at the history snapshot created by a successful apply.
	VersionID string `json:"versionId,omitempty"`
	// NewSkill marks a suggestion that proposes creating a skill that does not
	// exist yet. Only possible when allow_create_skill is on; the description
	// becomes the new skill's frontmatter description.
	NewSkill            bool   `json:"newSkill,omitempty"`
	NewSkillDescription string `json:"newSkillDescription,omitempty"`
	// MemoryKeep is set on a merge: the entry whose content survives.
	MemoryKeep string `json:"memoryKeep,omitempty"`
	// MemoryDrop lists the entries a merge folds into MemoryKeep.
	MemoryDrop []string `json:"memoryDrop,omitempty"`
}

// MemoryProposal is the memory payload of a suggestion. It mirrors the subset
// of MemoryEntry a candidate carries before it is written.
type MemoryProposal struct {
	Kind    MemoryKind `json:"kind"`
	Subject string     `json:"subject"`
	Content string     `json:"content"`
}

// RunState is the outcome of the last nightly pass, surfaced in the UI so a
// failed pass is never silently "there was nothing to learn".
type RunState struct {
	At *time.Time `json:"at,omitempty"`
	// ScheduledAt is when the last SCHEDULED pass ran. At is updated by manual
	// runs too, and using it to compute the next slot let a manual run push the
	// nightly pass a whole day out.
	ScheduledAt *time.Time `json:"scheduledAt,omitempty"`
	Status      string     `json:"status"` // ok | failed | running | never
	Suggestions int        `json:"suggestions"`
	// Sessions / FailedSessions / Memory count the pass over conversations.
	Sessions       int    `json:"sessions,omitempty"`
	FailedSessions int    `json:"failedSessions,omitempty"`
	Memories       int    `json:"memories,omitempty"`
	Applied        int    `json:"applied"`
	Error          string `json:"error,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
}

// Summary is the aggregate the dock badge and the panel header read.
type Summary struct {
	Enabled  bool `json:"enabled"`
	Running  bool `json:"running"`
	Pending  int  `json:"pending"`
	Agreed   int  `json:"agreed"`
	Rejected int  `json:"rejected"`
	// PendingMemory / PendingSkill split Pending by type for the filter.
	PendingMemory int `json:"pendingMemory"`
	PendingSkill  int `json:"pendingSkill"`
	// Memories is how many memory entries are live (injected) right now.
	Memories        int        `json:"memories"`
	LastRun         RunState   `json:"lastRun"`
	ModelConfigured bool       `json:"modelConfigured"`
	Model           string     `json:"model,omitempty"`
	ManagedSkills   int        `json:"managedSkills"`
	NextRunAt       *time.Time `json:"nextRunAt,omitempty"`
}

// Version is one snapshot of a managed skill. Content lives in a sibling file
// named <id>.md; this struct is the <id>.json sidecar.
type Version struct {
	ID           string    `json:"id"`
	Skill        string    `json:"skill"`
	Scope        Scope     `json:"scope"`
	ProjectID    int64     `json:"projectId"`
	At           time.Time `json:"at"`
	Summary      string    `json:"summary"`
	Kind         string    `json:"kind"` // apply | revert | manual | snapshot
	SuggestionID string    `json:"suggestionId,omitempty"`
	// Current marks the newest snapshot of a scope. Only the memory timeline
	// sets it (the skill timeline computes "current" when it builds the group).
	Current bool `json:"current,omitempty"`
}

// ManagedSkill is one skill under the managed roots.
type ManagedSkill struct {
	Name        string `json:"name"`
	Scope       Scope  `json:"scope"`
	ProjectID   int64  `json:"projectId"`
	Path        string `json:"path"`
	Description string `json:"description"`
	// Versions is the number of retained snapshots (0 = never changed).
	Versions int `json:"versions"`
	// LatestAt / LatestKind describe the newest snapshot, i.e. the last change.
	// They mirror what a memory entry shows (确认次数 / 最后确认 / 来源数): the
	// skill tab lists skills the same way the memory tab lists entries, and a
	// row that says only "2 versions" leaves "when was it last touched, and by
	// what" unanswerable. Zero / empty when the skill was never changed.
	LatestAt   *time.Time `json:"latestAt,omitempty"`
	LatestKind string     `json:"latestKind,omitempty"`
}

// DiffLine is one line of the "compare with the previous version" view.
type DiffLine struct {
	Type string `json:"type"` // add | del | ctx
	Text string `json:"text"`
}

// VersionView is one row in the history timeline.
type VersionView struct {
	ID           string    `json:"id"`
	At           time.Time `json:"at"`
	Summary      string    `json:"summary"`
	Kind         string    `json:"kind"`
	SuggestionID string    `json:"suggestionId,omitempty"`
	Current      bool      `json:"current"`
}

// HistorySkill is one skill group in the history tab.
type HistorySkill struct {
	Name      string        `json:"name"`
	Scope     Scope         `json:"scope"`
	ProjectID int64         `json:"projectId"`
	Path      string        `json:"path"`
	LatestAt  time.Time     `json:"latestAt"`
	Versions  []VersionView `json:"versions"`
}

// VersionDetail is one opened version: its content, the previous version's
// content, and the diff between them.
type VersionDetail struct {
	Version         Version    `json:"version"`
	Content         string     `json:"content"`
	PreviousContent string     `json:"previousContent"`
	PreviousVersion *Version   `json:"previousVersion,omitempty"`
	Diff            []DiffLine `json:"diff"`
}
