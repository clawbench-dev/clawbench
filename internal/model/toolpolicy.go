package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Tool capabilities granted to a built-in agent.
//
// Capabilities are deliberately coarser than tool names. A per-tool allowlist
// ("enable read, disable bash") reads as a safety boundary but is not one: bash
// alone can write files (`cat > f`, `sed -i`, `git checkout`), so an agent with
// bash but without fs.write is not read-only — it is read-only by promise. The
// capability set states the truth, and the tool list is derived from it.
const (
	// CapFSRead allows reading files inside the working directory.
	CapFSRead = "fs.read"
	// CapFSWrite allows creating and modifying files inside the working
	// directory. Implied by CapExec, which can do the same thing.
	CapFSWrite = "fs.write"
	// CapExec allows spawning a shell. This is the widest grant: it implies
	// CapFSWrite and CapFSRead, and nothing short of an OS sandbox narrows it
	// afterwards.
	CapExec = "exec"
)

// toolCapabilityOrder is the canonical display/serialization order: least
// privilege first, so a policy's JSON reads as an increasing grant.
var toolCapabilityOrder = []string{CapFSRead, CapFSWrite, CapExec}

// Modes the built-in agent offers in the session picker.
//
// A mode NARROWS the agent's tool grant; it never widens it. The grant in the
// agent settings is the ceiling, and a session can ask for less (a read-only
// pass over a repository) but not for more. Making the mode authoritative
// instead would turn a single click in the chat drawer into a permission
// escalation past the switch the user deliberately set.
const (
	// ModeRead allows only fs.read.
	ModeRead = "read"
	// ModeWrite allows fs.read + fs.write.
	ModeWrite = "write"
	// ModeFull applies no extra narrowing — the agent's own grant is the limit.
	ModeFull = "full"
)

// ToolMode is one selectable mode: the id stored/compared, and the label the
// client renders. The label is English because every other agent's mode names
// come from the agent itself and are English too; a Chinese-only label here
// would be the odd one out.
type ToolMode struct {
	ID   string
	Name string
}

var builtinModes = []ToolMode{
	{ID: ModeRead, Name: "Read only"},
	{ID: ModeWrite, Name: "Read & write"},
	{ID: ModeFull, Name: "Full access"},
}

// BuiltinModes returns the mode list for the built-in agent, least privilege
// first. The slice is a copy: callers register it into the AI capability
// registry, and a shared backing array would let one caller's append corrupt
// another's view.
func BuiltinModes() []ToolMode {
	out := make([]ToolMode, len(builtinModes))
	copy(out, builtinModes)
	return out
}

// ToolBudgets is the per-harness budget set for the built-in backend's tools.
//
// These five knobs describe how hard one TURN may push (rounds, tool calls,
// sub-agents, concurrency, per-command timeout). They belong to the AI harness
// rather than to one expert: the concurrency cap is the model endpoint's rate
// limit and the timeout is the machine's, and every expert running on the same
// harness shares both. The three capability switches (fs.read / fs.write /
// exec) and the work-dir fence stay on the agent — they are that expert's
// safety boundary.
//
// The zero value means "no ceiling" for all but the concurrency cap, which
// falls back to DefaultParallelSubagents (see ToolPolicy's methods).
type ToolBudgets struct {
	MaxRounds            int `json:"maxRounds,omitempty"`
	MaxToolCalls         int `json:"maxToolCalls,omitempty"`
	MaxSubagents         int `json:"maxSubagents,omitempty"`
	MaxParallelSubagents int `json:"maxParallelSubagents,omitempty"`
	BashTimeoutSec       int `json:"bashTimeoutSec,omitempty"`
}

// Normalized clamps negatives to 0 and the timeout to MaxBashTimeoutSec.
func (b ToolBudgets) Normalized() ToolBudgets {
	if b.MaxRounds < 0 {
		b.MaxRounds = 0
	}
	if b.MaxToolCalls < 0 {
		b.MaxToolCalls = 0
	}
	if b.MaxSubagents < 0 {
		b.MaxSubagents = 0
	}
	if b.MaxParallelSubagents < 0 {
		b.MaxParallelSubagents = 0
	}
	if b.BashTimeoutSec < 0 {
		b.BashTimeoutSec = 0
	}
	if b.BashTimeoutSec > MaxBashTimeoutSec {
		b.BashTimeoutSec = MaxBashTimeoutSec
	}
	return b
}

// ValidateToolBudgets rejects a budget set this build cannot honor.
func ValidateToolBudgets(b ToolBudgets) error {
	if b.MaxRounds < 0 {
		return fmt.Errorf("tool budgets: maxRounds must not be negative")
	}
	if b.MaxToolCalls < 0 {
		return fmt.Errorf("tool budgets: maxToolCalls must not be negative")
	}
	if b.MaxSubagents < 0 {
		return fmt.Errorf("tool budgets: maxSubagents must not be negative")
	}
	if b.MaxParallelSubagents < 0 {
		return fmt.Errorf("tool budgets: maxParallelSubagents must not be negative")
	}
	if b.BashTimeoutSec < 0 || b.BashTimeoutSec > MaxBashTimeoutSec {
		return fmt.Errorf("tool budgets: bashTimeoutSec must be between 0 and %d", MaxBashTimeoutSec)
	}
	return nil
}

// EncodeToolBudgets renders the budgets for storage, normalized.
func EncodeToolBudgets(b ToolBudgets) (string, error) {
	b = b.Normalized()
	encoded, err := json.Marshal(b)
	if err != nil {
		return "", fmt.Errorf("encode tool budgets: %w", err)
	}
	return string(encoded), nil
}

// DecodeToolBudgets parses a stored budget set. An unreadable value degrades
// to the zero (unlimited) set rather than failing the load.
func DecodeToolBudgets(raw string) ToolBudgets {
	if raw == "" || raw == "null" {
		return ToolBudgets{}
	}
	var b ToolBudgets
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return ToolBudgets{}
	}
	return b.Normalized()
}

// ToolPolicy is an agent's tool grant.
//
// The zero value grants NOTHING: a freshly created agent can chat but cannot
// touch the filesystem or spawn a process. That direction is deliberate — a
// forgotten policy must fail closed, and every existing backend defaults to
// full access, so an agent that quietly inherited "everything" would be the
// one failure mode users never notice.
type ToolPolicy struct {
	// Allow lists the granted capabilities (see CapFSRead/CapFSWrite/CapExec).
	Allow []string `json:"allow"`
	// MaxRounds bounds model round-trips per turn (0 = unlimited).
	MaxRounds int `json:"maxRounds,omitempty"`
	// MaxToolCalls bounds tool invocations per turn (0 = unlimited).
	MaxToolCalls int `json:"maxToolCalls,omitempty"`
	// MaxSubagents bounds how many sub-agents one turn may spawn (0 =
	// unlimited). It is a per-agent setting rather than a constant because the
	// right number depends on the work: a survey of ten files may want ten,
	// while a chat agent may want none.
	MaxSubagents int `json:"maxSubagents,omitempty"`
	// MaxParallelSubagents bounds how many sub-agents run AT THE SAME TIME in
	// one turn (0 = DefaultParallelSubagents). It is a different question from
	// MaxSubagents: that one counts how many a turn may spawn in total and
	// REFUSES the rest, this one caps how many run side by side and QUEUES the
	// rest. The two are set separately because the reason for each is
	// different — the total is about cost, the concurrency is about the
	// provider's rate limit (every running sub-agent holds a model stream).
	MaxParallelSubagents int `json:"maxParallelSubagents,omitempty"`
	// BashTimeoutSec bounds one shell command (0 = DefaultBashTimeoutSec).
	BashTimeoutSec int `json:"bashTimeoutSec,omitempty"`
	// RestrictToWorkDir confines the file tools to the working directory.
	//
	// It is phrased as the RESTRICTION rather than as the permission so the
	// zero value means "not confined", which is the behavior this field was
	// added with (the switch is on for every agent that never touched it).
	// Storing the permission instead would make the zero value "confined" and
	// silently change what existing agents can do on upgrade.
	//
	// false (default) — the file tools may reach anywhere the process can:
	// absolute paths, `..` outside the project, symlinks pointing out. That is
	// what the user asked for by default: the project directory is a starting
	// point, not a fence, and an agent told "no" spends rounds hunting for a
	// way around it.
	// true — every path must resolve inside the working directory; anything
	// else is refused with an explanation. This is the sandbox: use it when
	// the agent runs on a machine with files the user does not want read.
	//
	// Exec is not affected either way — a shell can read the whole disk
	// whatever this says, which is why the setting is described in the UI as
	// covering the file tools only.
	RestrictToWorkDir bool `json:"restrictToWorkDir,omitempty"`
}

// WithBudgets returns a copy of p with the harness-level budgets applied.
//
// The budgets are the harness's now: whatever an agent row still carries in
// those fields (older rows, an MCP update_agent call) is overridden, so there
// is exactly one place they can come from.
func (p ToolPolicy) WithBudgets(b ToolBudgets) ToolPolicy {
	p.MaxRounds = b.MaxRounds
	p.MaxToolCalls = b.MaxToolCalls
	p.MaxSubagents = b.MaxSubagents
	p.MaxParallelSubagents = b.MaxParallelSubagents
	p.BashTimeoutSec = b.BashTimeoutSec
	return p
}

// Budgets returns the budget fields as a ToolBudgets value.
func (p ToolPolicy) Budgets() ToolBudgets {
	return ToolBudgets{
		MaxRounds:            p.MaxRounds,
		MaxToolCalls:         p.MaxToolCalls,
		MaxSubagents:         p.MaxSubagents,
		MaxParallelSubagents: p.MaxParallelSubagents,
		BashTimeoutSec:       p.BashTimeoutSec,
	}
}

// ForMode narrows the grant to what the mode allows.
//
// The empty string means "no mode chosen" and leaves the policy untouched, so a
// turn from a caller that never had a mode (a background task, an older client)
// runs with exactly the grant the agent was configured with.
//
// An UNKNOWN non-empty mode narrows to read-only rather than passing through:
// mode ids are backend-specific, and a leftover ACP mode ("code", "ask") must
// not silently mean "everything". Failing closed here is the only direction
// that cannot hand out more access than the user asked for.
func (p ToolPolicy) ForMode(mode string) ToolPolicy {
	allowed := map[string]bool{}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", ModeFull:
		return p
	case ModeRead:
		allowed[CapFSRead] = true
	case ModeWrite:
		allowed[CapFSRead] = true
		allowed[CapFSWrite] = true
	default:
		allowed[CapFSRead] = true
	}

	out := p
	out.Allow = []string{}
	for _, c := range toolCapabilityOrder {
		// Intersection: the mode can only remove capabilities, never add one
		// the agent was not granted.
		if allowed[c] && p.Has(c) {
			out.Allow = append(out.Allow, c)
		}
	}
	return out.Normalized()
}

// DefaultMode reports the narrowest mode that still expresses the grant.
//
// Used as the selected mode for a session that has never picked one, so the
// drawer highlights the grant the agent will actually run instead of an empty
// selection. An empty grant reports ModeFull: every mode is equivalent there,
// and "full" is the one that promises no extra narrowing rather than
// advertising a read permission the agent does not have.
func (p ToolPolicy) DefaultMode() string {
	switch {
	case p.Has(CapExec):
		return ModeFull
	case p.Has(CapFSWrite):
		return ModeWrite
	case p.Has(CapFSRead):
		return ModeRead
	default:
		return ModeFull
	}
}

// DefaultToolPolicyBudgets are the limits applied when a policy leaves a
// budget at zero.
//
// The round and tool-call budgets are UNLIMITED by default: a turn runs until
// the model stops calling tools or the user presses stop. That is how the
// mainstream coding agents behave (Claude Code, Codex, Cursor all keep going
// until the task is done), and any fixed number is a guess that eventually cuts
// a real task off mid-way — 24/60 did exactly that, then 100/300 did it again.
// A user who wants a ceiling sets one per agent (settings → tool permissions);
// zero keeps meaning "no ceiling".
const (
	DefaultBashTimeoutSec = 120
	// MaxBashTimeoutSec caps the per-command timeout a policy may request.
	MaxBashTimeoutSec = 3600
	// DefaultParallelSubagents is how many sub-agents run at once when the
	// policy leaves MaxParallelSubagents empty.
	//
	// NOT unlimited, unlike the other budgets: those are ceilings a runaway
	// loop hits and a real task rarely reaches; this one is a capability knob
	// where the failure mode is immediate and external — every sub-agent in
	// flight is its own model stream, so an unbounded fan-out turns a normal
	// provider into a wall of 429s (and a retry only covers a call that has
	// forwarded nothing yet, so a mid-stream refusal just kills that child).
	// Four is enough to make a survey visibly parallel without a burst the
	// provider would trip over.
	DefaultParallelSubagents = 4
)

// ConfinesToWorkDir reports whether file paths are limited to the working
// directory. The negation lives here so callers never have to remember which
// way the field points.
func (p ToolPolicy) ConfinesToWorkDir() bool {
	return p.RestrictToWorkDir
}

// Normalized returns a copy with unknown capabilities dropped, the implied ones
// added, and the order made canonical.
//
// Implication is closed here rather than validated-and-rejected because the two
// shapes it fixes ("exec without write", "write without read") are not typos a
// user can be talked out of — they are what a UI produces when someone ticks
// "run commands" and leaves "write files" off. Rejecting the request would make
// the switch feel broken; silently keeping it would make the UI lie about what
// the agent can do. Closing the set means the stored policy is always the
// truth, and the frontend renders the closure so the user sees what they got.
//
// Allow is always a non-nil slice: it is serialized to JSON and read by the
// client, where a null would become `undefined` and break `new Set(allow)`.
func (p ToolPolicy) Normalized() ToolPolicy {
	have := make(map[string]bool, len(p.Allow))
	for _, c := range p.Allow {
		have[strings.TrimSpace(c)] = true
	}
	if have[CapExec] {
		have[CapFSWrite] = true
	}
	if have[CapFSWrite] {
		have[CapFSRead] = true
	}

	out := ToolPolicy{
		Allow:                []string{},
		MaxRounds:            p.MaxRounds,
		MaxToolCalls:         p.MaxToolCalls,
		MaxSubagents:         p.MaxSubagents,
		MaxParallelSubagents: p.MaxParallelSubagents,
		BashTimeoutSec:       p.BashTimeoutSec,
		// Carried over, not defaulted: Normalized runs on every save and every
		// load, so dropping it here would silently reset the switch to "off"
		// the first time a user touched any other field on this panel.
		RestrictToWorkDir: p.RestrictToWorkDir,
	}
	for _, c := range toolCapabilityOrder {
		if have[c] {
			out.Allow = append(out.Allow, c)
		}
	}
	if out.MaxRounds < 0 {
		out.MaxRounds = 0
	}
	if out.MaxToolCalls < 0 {
		out.MaxToolCalls = 0
	}
	if out.MaxSubagents < 0 {
		out.MaxSubagents = 0
	}
	if out.MaxParallelSubagents < 0 {
		out.MaxParallelSubagents = 0
	}
	if out.BashTimeoutSec < 0 {
		out.BashTimeoutSec = 0
	}
	if out.BashTimeoutSec > MaxBashTimeoutSec {
		out.BashTimeoutSec = MaxBashTimeoutSec
	}
	return out
}

// Equal reports whether two policies grant the same thing after normalization.
// Used by the app sync to skip no-op writes and by the agent PATCH to decide
// whether the user changed the three allow bits (as opposed to a budget).
func (p ToolPolicy) Equal(other ToolPolicy) bool {
	a, b := p.Normalized(), other.Normalized()
	if len(a.Allow) != len(b.Allow) {
		return false
	}
	for i := range a.Allow {
		if a.Allow[i] != b.Allow[i] {
			return false
		}
	}
	return a.MaxRounds == b.MaxRounds &&
		a.MaxToolCalls == b.MaxToolCalls &&
		a.MaxSubagents == b.MaxSubagents &&
		a.MaxParallelSubagents == b.MaxParallelSubagents &&
		a.BashTimeoutSec == b.BashTimeoutSec &&
		a.RestrictToWorkDir == b.RestrictToWorkDir
}

// AllowEqual reports whether two policies grant the same capabilities,
// ignoring budgets and the work-dir restriction. This is the "did the user
// touch the three switches?" question the app sync keys on.
func (p ToolPolicy) AllowEqual(other ToolPolicy) bool {
	a, b := p.Normalized(), other.Normalized()
	if len(a.Allow) != len(b.Allow) {
		return false
	}
	for i := range a.Allow {
		if a.Allow[i] != b.Allow[i] {
			return false
		}
	}
	return true
}

func (p ToolPolicy) Has(c string) bool {
	for _, a := range p.Allow {
		if a == c {
			return true
		}
	}
	return false
}

// Rounds returns the effective round budget.
//
// Zero means unlimited: the caller must treat a non-positive result as "no
// ceiling" rather than comparing against it directly.
func (p ToolPolicy) Rounds() int {
	return p.MaxRounds
}

// ToolCalls returns the effective tool-call budget.
//
// Zero means unlimited, same as Rounds.
func (p ToolPolicy) ToolCalls() int {
	return p.MaxToolCalls
}

// Subagents returns the effective sub-agent budget.
//
// Zero means unlimited, same as Rounds and ToolCalls.
func (p ToolPolicy) Subagents() int {
	return p.MaxSubagents
}

// ParallelSubagents returns the effective concurrency ceiling for sub-agents.
//
// Zero means the DEFAULT (DefaultParallelSubagents), NOT unlimited like
// Rounds/ToolCalls/Subagents: an unbounded fan-out is a rate limit waiting to
// happen (see the constant). A caller that wants more sets a number.
func (p ToolPolicy) ParallelSubagents() int {
	if p.MaxParallelSubagents > 0 {
		return p.MaxParallelSubagents
	}
	return DefaultParallelSubagents
}

// CommandTimeout returns the effective per-command timeout.
func (p ToolPolicy) CommandTimeout() int {
	if p.BashTimeoutSec > 0 {
		return p.BashTimeoutSec
	}
	return DefaultBashTimeoutSec
}

// ValidateToolPolicy rejects a policy this build cannot honor.
//
// Only the budget range is enforced: capability names are closed by
// Normalized() instead, because an unknown name there means "a UI offered a
// switch this build does not have", which must not brick the agent.
func ValidateToolPolicy(p ToolPolicy) error {
	if p.MaxRounds < 0 {
		return fmt.Errorf("tool policy: maxRounds must not be negative")
	}
	if p.MaxToolCalls < 0 {
		return fmt.Errorf("tool policy: maxToolCalls must not be negative")
	}
	if p.MaxSubagents < 0 {
		return fmt.Errorf("tool policy: maxSubagents must not be negative")
	}
	if p.MaxParallelSubagents < 0 {
		return fmt.Errorf("tool policy: maxParallelSubagents must not be negative")
	}
	if p.BashTimeoutSec < 0 || p.BashTimeoutSec > MaxBashTimeoutSec {
		return fmt.Errorf("tool policy: bashTimeoutSec must be between 0 and %d", MaxBashTimeoutSec)
	}
	return nil
}

// EncodeToolPolicy renders a policy for storage, normalized so a row never
// stores a shape Normalized() would have to repair on read.
func EncodeToolPolicy(p ToolPolicy) (string, error) {
	p = p.Normalized()
	if p.Allow == nil {
		p.Allow = []string{}
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode tool policy: %w", err)
	}
	return string(encoded), nil
}

// DecodeToolPolicy parses a stored policy. An unreadable value degrades to the
// zero policy (no grants) rather than failing the load: refusing to start over
// one bad row is worse than an agent that needs its permissions re-ticked.
func DecodeToolPolicy(raw string) ToolPolicy {
	if raw == "" || raw == "null" {
		// Normalized (not the bare zero value) so Allow is an empty slice, not
		// nil: this value is serialized straight to the client, where null
		// becomes undefined and breaks `new Set(allow)`.
		return ToolPolicy{}.Normalized()
	}
	var p ToolPolicy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return ToolPolicy{}.Normalized()
	}
	return p.Normalized()
}
