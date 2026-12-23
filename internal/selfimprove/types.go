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
	// Stopped marks a pass the user cancelled from the panel: the sessions
	// already processed keep their ledger rows, the rest stay pending. It is
	// NOT a failure — the work done stands, so the line stays neutral.
	Stopped bool `json:"stopped,omitempty"`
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
	// Pending is how many archived / soft-deleted chat sessions still have
	// work (never reviewed, failed last time, or new messages since). This is
	// the DENOMINATOR of the panel's progress line: without it the user sees
	// 「这次处理了 3 个」 and cannot tell whether that was 3 of 3 or 3 of 90.
	//
	// Not capped by max_sessions_per_run: a pass takes N a night, but the
	// backlog is the honest number for 「还有多少待处理」.
	Pending int `json:"pending"`
	// Improved is how many sessions have a successful ledger row.
	Improved int `json:"improved"`
	// CountsKnown is false when the counts could not be read (no session
	// source, database error). The panel then omits the progress line instead
	// of printing a 0 that reads as "nothing left to do".
	CountsKnown bool `json:"countsKnown"`
	// CanStop says whether THIS project may stop the pass in flight. The 停止
	// button is process-wide, so a panel for another project must not offer to
	// kill a pass it does not own — the server decides, since only it knows
	// both ids. NOT omitempty: `false` is a real answer (and the client reads
	// an absent field as "nothing to stop").
	CanStop bool `json:"canStop"`
	// Progress is how far the pass IN FLIGHT has got, set only while
	// Running. Absent when idle — a finished pass reports itself through
	// LastRun, and a stale 12/12 bar would read as still working.
	Progress *RunProgress `json:"progress,omitempty"`
	// MaxSessions is the configured per-run cap (self_improve.max_sessions_per_run,
	// defaulted). The run dialog defaults its input to it: "the default the user
	// can then change" without the client having to read the whole config.
	MaxSessions int `json:"maxSessions,omitempty"`
}

// RunProgress is one pass in flight: how many sessions it took on, and how
// many it has finished. The panel renders 「本轮 3 / 12」 from this (the main
// number stays the database total).
//
// StartedAt is when the pass began, so a panel that was reloaded mid-pass can
// still show a truthful stopwatch instead of restarting from 0:00.
type RunProgress struct {
	Total     int        `json:"total"`
	Done      int        `json:"done"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
}

// ManagedSkill is one skill under the managed roots.
type ManagedSkill struct {
	// Name is the skill's DIRECTORY name — the identity PATCH/DELETE/rename
	// address it by.
	Name string `json:"name"`
	// FrontmatterName is set only when the SKILL.md frontmatter disagrees with
	// the directory name (hand-edited / imported skills); empty otherwise.
	FrontmatterName string `json:"frontmatterName,omitempty"`
	Scope           Scope  `json:"scope"`
	ProjectID       int64  `json:"projectId"`
	Path            string `json:"path"`
	Description     string `json:"description"`
	// UpdatedAt is when SKILL.md was last written (its file mtime): created,
	// patched by the loop, or edited by hand. A skill has no other timestamp,
	// so this is what the panel's 「最近改动」 sort orders by. Absent when the
	// file could not be stat'ed.
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}
