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
	Enabled bool `json:"enabled"`
	Running bool `json:"running"`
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
	// SessionID is the conversation this change came from. It is what lets the
	// history say "this rule came out of that chat" and offer a jump back to it
	// — the only link to the origin now that there is no suggestion record
	// holding it.
	//
	// Empty for a change made outside a learning pass (a manual edit, a revert,
	// the very first snapshot).
	SessionID string `json:"sessionId,omitempty"`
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
	At    time.Time `json:"at"`
	Summary string  `json:"summary"`
	Kind    string  `json:"kind"`
	// SessionID is the conversation this version came from (empty for a manual
	// change); the history panel offers a jump back to it.
	SessionID string `json:"sessionId,omitempty"`
	Current   bool   `json:"current"`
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
