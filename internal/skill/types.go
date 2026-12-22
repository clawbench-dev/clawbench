// Package skill implements a backend-agnostic skill discovery and aggregation
// framework.
//
// A "skill" is a directory containing a SKILL.md file with YAML frontmatter
// (name + description), the convention shared by CodeBuddy, Claude Code,
// Qoder, Codex and others. ClawBench scans several kinds of skill sources and
// makes every discovered skill visible to every agent, so a skill installed
// for one agent can be used by the others.
//
// Import rule: this package may import internal/model but MUST NOT import
// internal/ai or internal/ai/backends — internal/ai imports this package to
// turn skills into slash commands, so the reverse edge would be a cycle.
package skill

import (
	"sync"
	"time"

	"clawbench/internal/model"
)

// SourceKind classifies where a skill entry came from.
//
// The numeric values ARE the dedup priority (lower wins) — see
// Registry.InjectedFor. Do not reorder without updating the dedup logic and
// its tests.
type SourceKind int

const (
	// SourceOwnNative is the skill directory owned by the agent being served.
	SourceOwnNative SourceKind = 0
	// SourceUserDir is a directory the user configured explicitly
	// (config skills.dirs).
	//
	// It outranks SourceProject deliberately: a project directory comes from the
	// working tree and may be a freshly cloned repository the user never read,
	// so a same-named skill committed there must not shadow the one the user
	// wrote and configured themselves.
	SourceUserDir SourceKind = 1
	// SourceProject is the project-scoped skill directory
	// (<projectPath>/.agents/skills) of the session's working directory.
	SourceProject SourceKind = 2
	// SourceGit is a skill repository cloned from a remote git URL
	// (config skills.repos).
	SourceGit SourceKind = 3
	// SourceMarket is a skill installed from a market into
	// {DataDir}/skills/market/<source>/... . It ranks below the user's own
	// directories, project and git repos (those are deliberate choices the user
	// still manages by hand) and above another agent's native directory.
	SourceMarket SourceKind = 4
	// SourceOtherNative is another agent's native skill directory.
	SourceOtherNative SourceKind = 5
	// SourceApp is a skill shipped inside an installed app
	// ({DataDir}/apps/<id>/skills). It ranks below everything the user added
	// (a skill the user wrote or configured themselves must win over one that
	// arrived with an app); only SourceShipped sits below it.
	SourceApp SourceKind = 6
	// SourceShipped is a skill that ships WITH ClawBench itself
	// ({DataDir}/shipped-skills/, extracted from the binary on startup). It is
	// the factory default content: it ranks last of all so any skill the user
	// installed or wrote themselves wins on a name clash.
	SourceShipped SourceKind = 7
)

// String returns a stable identifier used by the HTTP API and tests.
func (k SourceKind) String() string {
	switch k {
	case SourceOwnNative:
		return "own"
	case SourceProject:
		return "project"
	case SourceUserDir:
		return "user"
	case SourceGit:
		return "git"
	case SourceMarket:
		return "market"
	case SourceOtherNative:
		return "other"
	case SourceApp:
		return "app"
	case SourceShipped:
		return "shipped"
	default:
		return "unknown"
	}
}

// Source describes where a scan came from.
type Source struct {
	Kind SourceKind
	// AgentID is the agent(s) whose spec declares this directory, for display
	// only — own-ness is decided per agent in InjectedFor, not from this field.
	// A directory read by several agents (the shared ".agents/skills") carries
	// them joined, because the directory is scanned once and its content does
	// not depend on who is asking.
	AgentID string
	// Label is a human-readable origin ("codebuddy native", "user dir",
	// "repo:team-skills") shown in the UI.
	Label string
	// Dir is the absolute directory that was scanned.
	Dir string
	// Shared marks the cross-tool shared directory (".agents/skills"). It is a
	// property of the DIRECTORY, not of the observer: the same skills are "own"
	// for a backend that reads that directory and "other" for one that does not,
	// but they are always generic/shared skills. Consumers use this to label
	// them by what they are rather than by which agent happened to declare it.
	Shared bool
	// AppID is the installed app that ships this skill (SourceApp only). It
	// decides which app's agents may receive it once the app declares agents.
	AppID string
	// Managed marks a skill owned by the self-improvement loop
	// ({DataDir}/self-improve/skills/global/... or <project>/.clawbench/skills/...). Managed skills are the user's
	// standing rules, curated by the loop, not an optional install. They are
	// also the ONLY skills the loop may ever write.
	//
	// 勾选状态上它们与其它技能一视同仁（默认勾上，能取消）：见 SkillPicked。
	Managed bool
}

// Key returns the registry map key for this source. It is stable across scans
// of the same directory so results can be replaced wholesale.
//
// Native sources are keyed by directory alone, NOT by agent: the same directory
// can be declared by several agents, and it must still be one entry (both to
// scan it once and to avoid listing its skills once per agent).
func (s Source) Key() string {
	switch s.Kind {
	case SourceOwnNative, SourceOtherNative:
		return "native:" + s.Dir
	default:
		return s.Kind.String() + ":" + s.Dir
	}
}

// Skill is one discovered skill.
type Skill struct {
	Name        string
	Description string
	// Path is the absolute path to the SKILL.md file. It is emitted in the
	// injected system-prompt table because an agent may not own the skill's
	// directory and needs the path to read it.
	Path string
	// NameMismatch is true when the frontmatter name disagrees with the skill's
	// directory name (the spec requires them to match). Such a skill is still
	// injected — the table carries an explicit Path, so it remains readable —
	// but it must NOT be advertised as a slash command: an agent resolves a
	// skill by directory, so the frontmatter name would be a dead entry.
	NameMismatch bool
	Source       Source
}

// Skip reasons. They are stable identifiers emitted by the API; the UI maps
// them to localized text, so the wire format does not depend on the server's
// language.
const (
	// SkipInvalidFrontmatter: the file does not start with a YAML frontmatter
	// block, or the block does not parse.
	SkipInvalidFrontmatter = "invalid_frontmatter"
	// SkipMissingName: the frontmatter parses but carries no string `name`.
	SkipMissingName = "missing_name"
	// SkipMissingDescription: the frontmatter parses but carries no string
	// `description`.
	SkipMissingDescription = "missing_description"
	// SkipUnreadable: SKILL.md exists but cannot be read.
	SkipUnreadable = "unreadable"
)

// Skipped is a directory that looks like a skill — it contains SKILL.md — but
// could not be loaded.
//
// It exists so the settings page can answer "I installed it, why is it not in
// the list?": before this, a malformed SKILL.md was dropped with a debug log
// nobody reads.
type Skipped struct {
	// Path is the SKILL.md path (not the directory), matching Skill.Path.
	Path string
	// Reason is one of the Skip* constants.
	Reason string
}

// canonicalName normalizes a skill name for cross-source identity comparison.
// It delegates to model.CanonicalSkillName so the settings handler (which
// writes the disabled list) and the registry (which applies it) can never
// disagree about what counts as the same name.
func canonicalName(name string) string {
	return model.CanonicalSkillName(name)
}

// Registry holds the aggregated scan results and the per-agent injection cache.
type Registry struct {
	mu sync.RWMutex
	// bySource maps Source.Key() to the skills found in that source.
	bySource map[string][]Skill
	// skippedBySource maps Source.Key() to the directories that look like a
	// skill (they contain SKILL.md) but could not be loaded. Reported by the
	// listing API so a skill that silently failed to parse is explainable.
	skippedBySource map[string][]Skipped
	// sourceStamps fingerprints each source root as of the last scan, so
	// EnsureFresh can tell whether a rescan is needed without walking.
	sourceStamps map[string]dirStamp
	// lastFreshCheck throttles EnsureFresh.
	lastFreshCheck time.Time
	// projectSources caches project-scoped scans keyed by project path. A
	// project's directories do not change between global rescans, so a scan is
	// reused until the next ScanAll. Cleared by ScanAll.
	projectSources map[string]projectScan
	// projectSkipped mirrors skippedBySource for the project directories.
	projectSkipped map[string][]Skipped
	// projectStamps records the stamps each cached project scan was taken at,
	// keyed by project path then source root, so a directory that changes
	// mid-session (including a project repo pulled by hand) is rescanned.
	projectStamps map[string]map[string]dirStamp
	// injectedProject caches injected results, keyed by
	// agentID + "\x00" + projectPath (the NUL cannot occur in either). An empty
	// project path is the global (project-less) view. Cleared by Invalidate and
	// ScanAll.
	injectedProject map[string][]Skill
}

var (
	globalRegistry     *Registry
	globalRegistryOnce sync.Once
)

// Global returns the process-wide registry singleton.
func Global() *Registry {
	globalRegistryOnce.Do(func() {
		globalRegistry = newRegistry()
	})
	return globalRegistry
}

// newRegistry returns an empty registry with every map allocated, so a lookup
// that happens before the first ScanAll cannot panic on a nil map write.
func newRegistry() *Registry {
	return &Registry{
		bySource:        make(map[string][]Skill),
		skippedBySource: make(map[string][]Skipped),
		sourceStamps:    make(map[string]dirStamp),
		projectSources:  make(map[string]projectScan),
		projectSkipped:  make(map[string][]Skipped),
		projectStamps:   make(map[string]map[string]dirStamp),
		injectedProject: make(map[string][]Skill),
	}
}
