package backends_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"clawbench/internal/ai/backends"
	_ "clawbench/internal/ai/backends/all"
)

// skillAwareBackends is the EXPECTED mapping of backend → does it load its own
// skill directory. It is the reviewed source of truth, so a backend cannot
// change this behavior by accident.
//
// A missing entry fails the test in BOTH directions, which is the point: the
// dangerous mistake is silently flipping AutoLoadsNativeSkills to false for a
// skill-aware backend, because that makes ClawBench inject a second copy of the
// table the agent already built. The values were verified against the installed
// CLIs (grep their binary/package for "SKILL.md" / "available_skills"), not
// inferred from the vendor's marketing.
var skillAwareBackends = map[string]bool{
	// Load their own skills → ClawBench must NOT re-inject.
	"claude":      true, // .claude/skills (claude.exe)
	"codex":       true, // core-skills crate; .codex/skills + .agents/skills
	"opencode":    true, // .config/opencode/skill + .opencode/skills + .agents/skills
	"mimo":        true, // OpenCode fork: .mimocode/skills + .agents/skills
	"qoder":       true, // .qoder/skills + .agents/skills
	"qodercn":     true, // .qoder-cn/skills + .agents/skills (user root follows the brand; project root stays .qoder)
	"dsh":         true, // .dsh/skills + .agents/skills
	"pi":          true, // ~/.pi/agent/skills + <available_skills> injection
	"omp":         true, // .omp/agent/skills + .agents/skills + project .omp/skills; renders its own <skills> listing
	"hermes":      true, // ~/.hermes/skills (hermes-acp toolset: skills_list/skill_view/skill_manage); does NOT read ~/.agents/skills by default
	"commandcode": true, // .commandcode/skills + .agents/skills (cli.mjs resolveSkillLoadPlan adds both at the user tier)
	"cursor":      true, // .cursor/skills + .claude/skills + .codex/skills + .grok/skills + .agents/skills (verified with marker SKILL.md files; skills also surface as ACP slash commands)
	"openclaw":    true, // <workspace>/skills + <workspace>/.agents/skills + ~/.agents/skills + ~/.openclaw/skills + per-agent workshop-skills (verified with marker SKILL.md files: the model listed marker-oc-probe and marker-agents-probe by name)
	"qwen":        true, // .qwen/skills + .agents/skills (real user skills showed up in the model request; project-level dirs did not)
	"cline":       true, // .cline/skills + .agents/skills (+ project .clinerules/.claude skills); skills register as a use_skill TOOL, not as prompt text
	"copilot":     true, // .copilot/skills + .agents/skills (+ project .github/.agents/.claude skills); verified per-directory with marker skills in ACP availableCommands
	"kiro":        true, // .kiro/skills only (project .kiro/skills is per-cwd); marker skills appear as progressive_context items of type "skill". It does NOT read .agents/skills (0 hits in the binary)

	// Do NOT load their own skills → ClawBench must inject.
	//
	// codebuddy: the "ACP does not scan ~/.codebuddy/skills" premise this row
	// was originally written on is no longer accurate — measured on 2.177.0,
	// `codebuddy --acp` DOES report user (source="user") and project
	// (source="project") skills, both keyed off the process cwd. The row stays
	// false on purpose: injection is the fallback for older builds that did not
	// scan, and MergeCommands dedupes the overlap on the canonical command name,
	// so the only cost on current builds is a redundant scan.
	"codebuddy": false,

	// No skill directory at all (nothing to load, nothing to inject).
	"antigravity": false, // skills bundled read-only inside the CLI
	"kimi":        false,
	"grok":        false,
	"zcode":       false,
	// builtin has no skill directory of its own: its tools are ClawBench's,
	// not a CLI's, and it never reads SKILL.md on its own. It therefore takes
	// the shared table through ClawBench's normal injection (or gets nothing
	// when skills are disabled globally) — which is why this is false and not
	// a "no directory" case with special handling.
	"builtin": false,
	"minimax": true, // <home>/.minimax/skills (the bundle resolves it beside the data dir); skills also surface as slash commands

	"trae": true, // <TRAE_HOME>/.trae/skills (the shipped binary resolves "${TRAE_HOME:-$HOME/.trae}/skills")

	// doubao: skills surface as ACP slash commands, but the only paths seen in
	// its bundle are a project-level `.doubao/skills` and service-provided
	// personal/official skills — no home-level directory was verified. Injection
	// is the safe side of that unknown: declaring a directory it does not read
	// would silently remove the skill table from the prompt.
	"doubao": false,
}

// pluginsForSkillCheck snapshots the registry at package init.
//
// It cannot read backends.All() inside the test: registry_test.go clears the
// registry for its own cases, and Go runs tests in one process in file order,
// so a shuffled run would otherwise compare this table against an empty (or
// test-only) registry — vacuous in one order, failing in another.
var pluginsForSkillCheck = backends.All()

// TestBackendSkillAwarenessMatchesReviewedTable fails if a backend's actual
// skill behavior differs from the reviewed table, in either direction.
func TestBackendSkillAwarenessMatchesReviewedTable(t *testing.T) {
	if len(pluginsForSkillCheck) == 0 {
		t.Fatal("no backends registered at init; the review check would be vacuous")
	}
	for _, p := range pluginsForSkillCheck {
		// Test-only plugins register with an empty Backend stub.
		if p.Spec.Backend == "" {
			continue
		}
		expected, reviewed := skillAwareBackends[p.ID]
		if !reviewed {
			t.Errorf("backend %q has no entry in skillAwareBackends; review whether it loads its own skills, then add it (guessing risks either a duplicated skill table or a backend with no skills at all)", p.ID)
			continue
		}
		assert.Equal(t, expected, p.Spec.AutoLoadsNativeSkills,
			"backend %q: AutoLoadsNativeSkills must be %v (see the comment on its entry)", p.ID, expected)
	}
}

// TestSkillAwareBackendsDeclareTheirDirectory pins the other half: a backend
// that claims to load skills must say which directory it loads, otherwise
// ClawBench cannot dedup against it (the skill would be injected twice under a
// different source).
func TestSkillAwareBackendsDeclareTheirDirectory(t *testing.T) {
	for _, p := range pluginsForSkillCheck {
		if p.Spec.Backend == "" {
			continue
		}
		if p.Spec.AutoLoadsNativeSkills {
			assert.NotEmpty(t, p.Spec.NativeSkillsDirs,
				"backend %q loads its own skills, so it must declare NativeSkillsDirs", p.ID)
		}
	}
}

// TestNativeSkillsDirsAreHomeRelative pins the contract that each value is
// relative to the user's home (it is joined with os.UserHomeDir), so an
// absolute path would be silently mis-resolved.
func TestNativeSkillsDirsAreHomeRelative(t *testing.T) {
	for _, p := range pluginsForSkillCheck {
		for _, dir := range p.Spec.NativeSkillsDirs {
			assert.NotContains(t, dir, "\\", "backend %q: use forward slashes", p.ID)
			assert.NotEqual(t, byte('/'), dir[0],
				"backend %q: NativeSkillsDirs entries must be relative to the home directory", p.ID)
		}
	}
}

// TestSharedSkillsDirDeclaredWhereReadable pins that every backend known to read
// the cross-tool ~/.agents/skills declares it. Without the declaration the
// backend's own copy wins dedup and ClawBench injects a second one.
func TestSharedSkillsDirDeclaredWhereReadable(t *testing.T) {
	// Verified by grepping each shipped CLI for ".agents/skills".
	readsShared := map[string]bool{
		"codex": true, "opencode": true,
		"mimo": true, "qoder": true, "qodercn": true, "dsh": true,
		"cursor": true, "commandcode": true, "openclaw": true,
		"qwen": true, "cline": true, "copilot": true,
	}
	for _, p := range pluginsForSkillCheck {
		if !readsShared[p.ID] {
			continue
		}
		assert.Contains(t, p.Spec.NativeSkillsDirs, ".agents/skills",
			"backend %q reads the shared .agents/skills, so it must declare it", p.ID)
	}
}
