// Package selfimprove implements the skill self-improvement loop.
//
// It is deliberately a leaf package: it imports model, skill and summarize,
// never service/handler/plugin. The HTTP surface lives in
// internal/plugin/selfimprove; the turn-end draft hook is called from
// internal/service.
//
// The loop is: a turn records a raw draft (cheap, no model call), a nightly job
// asks a cheap model to turn drafts into INTENT suggestions (never a diff), the
// user accepts/rejects them, and only an explicit "apply" (or the timer) asks
// the in-process writer to re-read the target skill and patch one segment.
// Every write is preceded by a full-file snapshot so it can be reverted.
package selfimprove

import "time"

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

// Suggestion is one intent-level proposal. It says which skill, which section,
// what is wrong, and what it should become — never "change line N", because a
// line number stops being true the moment anyone edits the file.
type Suggestion struct {
	ID         string     `json:"id"`
	ProjectID  int64      `json:"projectId"`
	Scope      Scope      `json:"scope"`
	Skill      string     `json:"skill"`
	Section    string     `json:"section"`
	Problem    string     `json:"problem"`
	Desired    string     `json:"desired"`
	Evidence   string     `json:"evidence"`
	Confidence Confidence `json:"confidence"`
	Status     Status     `json:"status"`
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
}

// Draft is the raw material recorded at the end of a turn. It carries no
// conclusion: judging "is this worth a rule" at the moment the words were said
// is too close to the event (design 3.1).
type Draft struct {
	At        time.Time `json:"at"`
	ProjectID int64     `json:"projectId"`
	SessionID string    `json:"sessionId,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	User      string    `json:"user,omitempty"`
	Assistant string    `json:"assistant,omitempty"`
	// Tools lists tool names that ran, with a short status suffix when they
	// failed ("bash:error"). It is raw material, not a conclusion.
	Tools   []string `json:"tools,omitempty"`
	Outcome string   `json:"outcome,omitempty"` // ok | cancelled | error
}

// RunState is the outcome of the last nightly pass, surfaced in the UI so a
// failed pass is never silently "there was nothing to learn".
type RunState struct {
	At          *time.Time `json:"at,omitempty"`
	Status      string     `json:"status"` // ok | failed | running | never
	Suggestions int        `json:"suggestions"`
	Applied     int        `json:"applied"`
	Error       string     `json:"error,omitempty"`
	DurationMs  int64      `json:"durationMs,omitempty"`
}

// Summary is the aggregate the dock badge and the panel header read.
type Summary struct {
	Enabled         bool       `json:"enabled"`
	Running         bool       `json:"running"`
	Pending         int        `json:"pending"`
	Agreed          int        `json:"agreed"`
	Rejected        int        `json:"rejected"`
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
	Kind         string    `json:"kind"` // apply | revert | manual
	SuggestionID string    `json:"suggestionId,omitempty"`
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
