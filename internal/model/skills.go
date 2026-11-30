package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// maxSkillSlugLen bounds the human-readable part of a derived slug. The hash
// suffix is appended after truncation so it always survives.
const maxSkillSlugLen = 64

// SkillSlug derives a filesystem-safe, collision-resistant directory name for a
// remote skill repository URL.
//
// The readable prefix is the URL's last path segment (the repository name) with
// every character outside [a-z0-9._-] replaced by "-". A short hash of the full
// URL is appended so two different repositories whose names sanitize to the
// same prefix (e.g. "team/skills" and "org/skills") still get distinct
// directories. The result never contains a path separator or "..", so it is
// safe to join under the skills root.
func SkillSlug(url string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(url), "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	name := trimmed
	if i := strings.LastIndexAny(name, "/:"); i >= 0 {
		name = name[i+1:]
	}

	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	prefix := strings.Trim(b.String(), "-.")
	if len(prefix) > maxSkillSlugLen {
		prefix = prefix[:maxSkillSlugLen]
	}
	if prefix == "" {
		prefix = "repo"
	}

	sum := sha256.Sum256([]byte(trimmed))
	return prefix + "-" + hex.EncodeToString(sum[:4])
}

// SkillsConfig configures the cross-agent skill discovery framework.
//
// Skills are directories containing SKILL.md. ClawBench scans the native
// directory of every installed agent, plus the user's own directory and any
// cloned git repositories, and makes all of them visible to every agent (see
// internal/skill). Which directory a skill came from only affects dedup
// priority, not visibility.
type SkillsConfig struct {
	// Enabled is the master switch for AUTOMATIC injection. It defaults to
	// false (opt-in): injecting every discovered skill spends context on every
	// turn, so the user must turn it on. When false, no skills section is
	// injected into any system prompt (scanning and the UI listing still work),
	// but an explicit "#skill" reference is unaffected — it is a direct user
	// instruction, not automatic injection.
	Enabled bool `yaml:"enabled"`
	// ProjectAutoInject controls whether the session project's
	// <projectPath>/.agents/skills entries are injected into the system prompt
	// automatically.
	//
	// Default false. A project skill comes from the working directory, which may
	// be a freshly cloned repository the user has never read, and its
	// frontmatter description is copied verbatim into the system prompt on every
	// turn — a permanent channel into the model's instructions. The listing
	// (GET /api/skills) still shows these skills, and an explicit "#name"
	// reference still resolves them; only the automatic table is off.
	ProjectAutoInject bool `yaml:"project_auto_inject"`
	// Disabled lists skill names (canonical form: lowercased, no leading "/")
	// that must NOT be injected automatically.
	//
	// It is a per-skill version of Enabled: the master switch is all-or-nothing,
	// and a user with thirty skills needs to silence one noisy row without
	// losing the rest. Like Enabled, this governs AUTOMATIC injection only — an
	// explicit "#name" reference is a direct user instruction and keeps working.
	Disabled []string `yaml:"disabled"`
	// Dirs are the user's own skill directories, scanned in order. Each is an
	// absolute path; a skill found in more than one is deduplicated by name
	// (all of them share SourceUserDir priority, so the first in this list
	// wins).
	//
	// An empty list means "no user directories" — it is NOT replaced by a
	// default. The legacy single-directory key (`dir`) is migrated into this
	// list on load — see main.go.
	Dirs []string `yaml:"dirs"`
	// ProjectDirs are skill directories scoped to one project, like Repos: a
	// ProjectID of 0 is global (i.e. an entry of Dirs), a positive id makes the
	// directory visible only to that project's sessions.
	//
	// Same absolute-path rule as Dirs. An entry whose ProjectID is invalid or
	// whose project no longer exists is dropped at scan time — a leftover must
	// not leak another project's skills into every session.
	ProjectDirs []SkillDir `yaml:"project_dirs,omitempty"`
	// LegacyDir is the pre-multi-directory key, kept ONLY so a config written
	// by an older build still parses. Never read at runtime: main.go moves a
	// non-empty value into Dirs on load, and the next save drops the key.
	LegacyDir string `yaml:"dir,omitempty"`
	// RefreshHours is the periodic git pull interval. 0 disables periodic
	// refresh (the startup pull still runs).
	RefreshHours int `yaml:"refresh_hours"`
	// Repos are the remote git repositories to clone and scan. A repo carries
	// its own scope: ProjectID 0 is global (visible to every project), a
	// positive id scopes it to that one project.
	Repos []SkillRepo `yaml:"repos"`
	// LastError / LastSyncAt are server-owned sync state, mirroring
	// BingWallpaperConfig — a failed sync keeps the previous checkout and
	// records why.
	LastError  string `yaml:"last_error"`
	LastSyncAt int64  `yaml:"last_sync_at"`
}

// SkillDir is one user skill directory with a scope, the directory twin of
// SkillRepo.
//
// Global directories keep living in SkillsConfig.Dirs; this type exists only
// for project-scoped ones, but it carries ProjectID so the same "0 means
// global" sentinel applies everywhere in the skills config.
type SkillDir struct {
	Path string `yaml:"path"`
	// ProjectID scopes this directory to one project. 0 means global.
	ProjectID int64 `yaml:"project_id,omitempty"`
}

// ProjectSkillDirs returns the directories scoped to one project. A
// non-positive id yields nothing.
func (c *Config) ProjectSkillDirs(projectID int64) []string {
	dirs := c.projectSkillDirs(projectID)
	if len(dirs) == 0 {
		return nil
	}
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = d.Path
	}
	return out
}

func (c *Config) projectSkillDirs(projectID int64) []SkillDir {
	if projectID <= 0 {
		return nil
	}
	var out []SkillDir
	for _, d := range c.Skills.ProjectDirs {
		if d.ProjectID == projectID && d.Path != "" {
			out = append(out, d)
		}
	}
	return out
}

// SkillRepo is one remote git skill source.
type SkillRepo struct {
	URL string `yaml:"url"`
	// Token authenticates against a private repository over http(s). It is
	// optional: when empty, the per-host forge credential is used instead.
	// Never rendered back to the client.
	Token string `yaml:"token,omitempty"`
	// Slug is the local checkout directory name under {DataDir}/skills (global)
	// or {DataDir}/skills/projects/<project id> (project-scoped).
	// Derived from URL when the user did not set one.
	Slug string `yaml:"slug"`
	// ProjectID scopes this repository to one project: its skills are listed
	// and injected only for that project's sessions. 0 means global — the same
	// sentinel the rest of the codebase uses for "not project-scoped".
	ProjectID int64 `yaml:"project_id,omitempty"`
	// LastError records the most recent sync failure for this repo only.
	LastError string `yaml:"last_error,omitempty"`
}

// GlobalSkillRepos returns the repositories visible to every project.
func (c *Config) GlobalSkillRepos() []SkillRepo {
	var out []SkillRepo
	for _, r := range c.Skills.Repos {
		if r.ProjectID == 0 {
			out = append(out, r)
		}
	}
	return out
}

// ProjectSkillRepos returns the repositories scoped to one project. A
// non-positive id yields nothing: global repos are not "owned" by a project.
func (c *Config) ProjectSkillRepos(projectID int64) []SkillRepo {
	if projectID <= 0 {
		return nil
	}
	var out []SkillRepo
	for _, r := range c.Skills.Repos {
		if r.ProjectID == projectID {
			out = append(out, r)
		}
	}
	return out
}

// ResolveSkillsDirs returns the user's configured skill directories. Call this
// at scan time rather than reading Skills.Dirs directly, so blank entries are
// dropped uniformly.
//
// Blank entries are dropped: an empty string would otherwise resolve to the
// scan root itself and turn a whole project tree into skills.
//
// An empty list stays empty — there is no default directory. Removing every
// entry therefore genuinely disables user-directory scanning.
func (c *Config) ResolveSkillsDirs() []string {
	var out []string
	for _, d := range c.Skills.Dirs {
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

// CanonicalSkillName normalizes a skill name for cross-source identity
// comparison: lowercased with a single leading "/" stripped.
//
// Producers disagree on the slash prefix (CodeBuddy's ACP strips it, a
// frontmatter name may carry it), so comparing raw names would let one skill
// win twice. This is the ONE implementation: internal/skill and the settings
// handler both call it, so a name written by the UI always matches the one the
// registry compares.
func CanonicalSkillName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
}

// DisabledSkillSet returns the canonical names excluded from automatic
// injection. The map is rebuilt per call (the list is tiny); callers hold no
// config lock by convention, matching how Skills.Enabled is read elsewhere.
func (c *Config) DisabledSkillSet() map[string]bool {
	if len(c.Skills.Disabled) == 0 {
		return nil
	}
	out := make(map[string]bool, len(c.Skills.Disabled))
	for _, name := range c.Skills.Disabled {
		if key := CanonicalSkillName(name); key != "" {
			out[key] = true
		}
	}
	return out
}
