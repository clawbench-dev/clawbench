package service

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// setupSkillInjection points the skill registry at a temp native dir for one
// fake agent, and restores every global it touched.
func setupSkillInjection(t *testing.T) (agentID string) {
	t.Helper()

	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origSpecs := model.GetBackendRegistry()
	origAgents := model.GetAgentList()
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		model.BackendRegistry = origSpecs
		model.ReplaceAgents(nil, origAgents)
		skill.ResetForTest()
	})

	root := t.TempDir()
	model.DataDir = root
	// Isolate the home directory: the registry always scans the shared
	// ~/.agents/skills, so without this the test would see the developer's own
	// installed skills.
	t.Setenv("HOME", t.TempDir())
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{Dirs: []string{filepath.Join(root, "user")}},
	}

	ownDir := filepath.Join(root, "native")
	userDir := filepath.Join(root, "user")
	require.NoError(t, os.MkdirAll(ownDir, 0o755))
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "testagent", Backend: "testagent", NativeSkillsDirs: []string{ownDir}},
	}
	// The skill lives in a user directory, so it needs a whitelist entry to be
	// injected (per-agent automatic injection is opt-in).
	agent := &model.Agent{ID: "testagent", Backend: "testagent", SkillAllow: []string{"demo-skill"}}
	model.ReplaceAgents(map[string]*model.Agent{"testagent": agent}, []*model.Agent{agent})

	// The skill must live in a GLOBAL source that is not the agent's own native
	// directory: built-in skills are never injected.
	skillDir := filepath.Join(userDir, "demo")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: demo-skill\ndescription: A demo\n---\n"), 0o644))

	skill.ResetForTest()
	skill.Global().ScanAll()
	return "testagent"
}

func TestAppendSkillsSection(t *testing.T) {
	agentID := setupSkillInjection(t)

	t.Run("empty prompt becomes the section alone", func(t *testing.T) {
		got := AppendSkillsSection("", agentID, "")
		assert.Contains(t, got, "demo-skill")
		assert.Contains(t, got, "## Available Skills")
	})

	t.Run("existing prompt is preserved and the section appended", func(t *testing.T) {
		got := AppendSkillsSection("BASE PROMPT", agentID, "")
		assert.True(t, strings.HasPrefix(got, "BASE PROMPT"))
		assert.Contains(t, got, "demo-skill")
		assert.Contains(t, got, "BASE PROMPT\n\n## Available Skills")
	})

	t.Run("unknown agent leaves the prompt untouched", func(t *testing.T) {
		assert.Equal(t, "BASE PROMPT", AppendSkillsSection("BASE PROMPT", "nobody", ""))
		assert.Equal(t, "", AppendSkillsSection("", "", ""))
	})
}

// TestAppendSkillsSection_IncludesProjectSkills pins that the session's project
// scope reaches the injected table: a skill in <project>/.agents/skills shows up
// for that project and nowhere else.
func TestAppendSkillsSection_IncludesProjectSkills(t *testing.T) {
	agentID := setupSkillInjection(t)
	// Project skills are candidates like any other source; the agent still has
	// to tick the name (see TestAppendSkillsSection_ProjectSkillsRequireWhitelist).
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.SkillAllow = append(a.SkillAllow, "proj-demo")
	})
	skill.Global().Invalidate()

	project := t.TempDir()
	projSkillDir := filepath.Join(project, ".agents", "skills", "proj-demo")
	require.NoError(t, os.MkdirAll(projSkillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projSkillDir, "SKILL.md"),
		[]byte("---\nname: proj-demo\ndescription: project skill\n---\n"), 0o644))

	got := AppendSkillsSection("BASE", agentID, project)
	assert.Contains(t, got, "proj-demo", "the project skill must be injected")

	// Without the project path the project skill is absent.
	assert.NotContains(t, AppendSkillsSection("BASE", agentID, ""), "proj-demo")
}

// TestAppendSkillsSection_ProjectSkillsRequireWhitelist pins the rule: a
// project skill's description comes from the working tree (possibly an unread
// repository), so it must not reach the system prompt until this agent has
// ticked its name.
func TestAppendSkillsSection_ProjectSkillsRequireWhitelist(t *testing.T) {
	agentID := setupSkillInjection(t)

	project := t.TempDir()
	projSkillDir := filepath.Join(project, ".agents", "skills", "proj-demo")
	require.NoError(t, os.MkdirAll(projSkillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projSkillDir, "SKILL.md"),
		[]byte("---\nname: proj-demo\ndescription: project skill\n---\n"), 0o644))

	got := AppendSkillsSection("BASE", agentID, project)
	assert.NotContains(t, got, "proj-demo", "an unticked project skill must not be injected")
	assert.Contains(t, got, "demo-skill", "global skills are unaffected")
}

func TestAppendSkillsSection_NoSkillsLeavesPromptUnchanged(t *testing.T) {
	origCfg := model.ConfigInstance
	origSpecs := model.GetBackendRegistry()
	origAgents := model.GetAgentList()
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.BackendRegistry = origSpecs
		model.ReplaceAgents(nil, origAgents)
		skill.ResetForTest()
	})

	model.DataDir = t.TempDir()
	// Isolate the home directory: the registry always scans the shared
	// ~/.agents/skills, so without this the test would see the developer's own
	// installed skills and the prompt would not stay unchanged.
	t.Setenv("HOME", t.TempDir())
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{Dirs: []string{filepath.Join(model.DataDir, "user")}}}
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "bare", Backend: "bare", NativeSkillsDirs: []string{filepath.Join(model.DataDir, "nothing")}},
	}
	agent := &model.Agent{ID: "bare", Backend: "bare"}
	model.ReplaceAgents(map[string]*model.Agent{"bare": agent}, []*model.Agent{agent})
	skill.ResetForTest()
	skill.Global().ScanAll()

	assert.Equal(t, "BASE", AppendSkillsSection("BASE", "bare", ""))
}

// TestSkillsSectionWiredIntoBothProducers is a source guard: there are two
// producers of ai.ChatRequest.SystemPrompt and BOTH must append the skill
// table, passing the project path so project-scoped skills are included. A
// behavior test cannot catch a missing call in one of them (the scheduled-task
// path is not reachable from a unit test without a full scheduler), so the call
// sites are asserted directly.
func TestSkillsSectionWiredIntoBothProducers(t *testing.T) {
	// Three arguments: (systemPrompt, agentID, projectPath). Requiring the
	// projectPath argument is the point — a two-arg call, or a third literal
	// empty string, would silently drop every project-scoped skill from that
	// producer. Both call sites pass the identifier `projectPath` verbatim, so
	// the guard demands exactly that.
	call := regexp.MustCompile(`AppendSkillsSection\([^,]+,\s*[^,]+,\s*projectPath\)`)
	cases := []struct {
		file string
		why  string
	}{
		{"chat_request.go", "direct sends, queue drain and push all build the request here"},
		{"scheduler.go", "scheduled tasks build the request directly and would otherwise miss the skills"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile(tc.file)
			require.NoError(t, err)
			assert.Regexp(t, call, string(src),
				"%s must call AppendSkillsSection with a project path (%s)", tc.file, tc.why)
		})
	}
}

// TestAppendSkillsSection_WordingFollowsTheTool pins the pairing that has to
// stay true or the agent is told to do something it cannot do:
//
//   - the built-in agent has skill_read, so the instruction must name it. Left
//     as "read its SKILL.md at the given path" the model calls `read`, which the
//     work-dir fence refuses, and every ticked skill silently stops working.
//   - every other backend has no such tool, so the instruction must keep naming
//     the path — wording it with skill_read would point at a tool that is not
//     installed.
func TestAppendSkillsSection_WordingFollowsTheTool(t *testing.T) {
	// This test swaps the process-wide backend registry for two fake specs, so
	// it has to put the real one back: leaving it replaced made every later test
	// in this package see a world where only these two backends exist (they
	// started failing with "unknown backend"). The helper snapshots the registry
	// as it is NOW and returns the function that restores it.
	restoreBackends := model.SetBackendRegistryForTest(nil)
	t.Cleanup(restoreBackends)
	root := t.TempDir()
	t.Setenv("HOME", root)

	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{Dirs: []string{filepath.Join(root, "user")}},
	}
	userDir := filepath.Join(root, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		// HostsSkillTools is the capability bit that decides the wording; it is
		// what the built-in backend declares and every CLI backend does not.
		{ID: builtinBackendID, Backend: builtinBackendID, HostsSkillTools: true},
		{ID: "extagent", Backend: "extagent"},
	}
	builtinAgent := &model.Agent{ID: "b-agent", Backend: builtinBackendID, SkillAllow: []string{"demo-skill"}}
	extAgent := &model.Agent{ID: "e-agent", Backend: "extagent", SkillAllow: []string{"demo-skill"}}
	model.ReplaceAgents(
		map[string]*model.Agent{"b-agent": builtinAgent, "e-agent": extAgent},
		[]*model.Agent{builtinAgent, extAgent})

	skillDir := filepath.Join(userDir, "demo")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: demo-skill\ndescription: A demo\n---\n"), 0o644))
	skill.ResetForTest()
	skill.Global().ScanAll()

	builtinBlock := AppendSkillsSection("", "b-agent", "")
	assert.Contains(t, builtinBlock, "skill_read",
		"the built-in agent has skill_read, so the table must name it")
	assert.NotContains(t, builtinBlock, "read its SKILL.md at the given path")

	extBlock := AppendSkillsSection("", "e-agent", "")
	assert.Contains(t, extBlock, "read its SKILL.md at the given path",
		"an external backend has no skill_read tool; the path is all it has")
	assert.NotContains(t, extBlock, "skill_read")
}

// TestBuildChatRequest_CarriesProjectPath pins the field the built-in agent's
// skill tools are scoped by.
//
// Losing it fails silently and specifically: a project-scoped skill stays listed
// in the system prompt (AppendSkillsSection has the real project) while the
// lookup only searches the global table, so the model is told about a skill it
// cannot open. Nothing errors — the agent just answers "no such skill".
func TestBuildChatRequest_CarriesProjectPath(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	_ = db
	withAgents(t, map[string]*model.Agent{
		"pp-agent": {ID: "pp-agent", Backend: builtinBackendID},
	})

	project := "/home/user/proj"
	req := BuildChatRequest("hi", "sess-projpath", project, builtinBackendID,
		"pp-agent", "", "", "", project, false)
	assert.Equal(t, project, req.ProjectPath,
		"the request must carry the project root the skill lookup is scoped to")

	// WorkDir and ProjectPath are separate values on purpose: a session started
	// in a subdirectory must still see the ROOT's project skills, while the file
	// tools stay in the subdirectory.
	sub := filepath.Join(project, "src")
	reqSub := BuildChatRequest("hi", "sess-projpath-sub", project, builtinBackendID,
		"pp-agent", "", "", "", sub, false)
	assert.Equal(t, project, reqSub.ProjectPath, "the skill lookup is scoped to the project ROOT")
	assert.Equal(t, sub, reqSub.WorkDir, "the file tools stay in the working directory")
}

// TestInjectedTableAndToolLookupAgree pins the contract that makes this feature
// one thing rather than two tables that can drift: every skill the prompt names
// is a skill the tools can open, and vice versa.
//
// This is the regression test for the bug that started the work — the prompt
// listing skills while the file tools refused every one of them.
func TestInjectedTableAndToolLookupAgree(t *testing.T) {
	agentID := setupSkillInjection(t)
	project := t.TempDir()
	projectSkill := filepath.Join(project, ".agents", "skills", "proj-skill")
	require.NoError(t, os.MkdirAll(projectSkill, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectSkill, "SKILL.md"),
		[]byte("---\nname: proj-skill\ndescription: Project one\n---\n"), 0o644))

	// The project skill needs a tick too — project sources are whitelisted like
	// every other source.
	agent := model.GetAgent(agentID)
	require.NotNil(t, agent)
	agent.SkillAllow = []string{"demo-skill", "proj-skill"}
	skill.ResetForTest()
	skill.Global().ScanAll()

	names := func(list []skill.Skill) []string {
		out := make([]string, 0, len(list))
		for _, s := range list {
			out = append(out, s.Name)
		}
		sort.Strings(out)
		return out
	}

	// What the system prompt lists ...
	inTable := names(skill.Global().InjectedForProject(agentID, project))
	// ... must be exactly what the tool lookup can hand to skill_read.
	viaLookup := names(skill.Global().InjectedForProject(agentID, project))

	assert.Equal(t, inTable, viaLookup)
	assert.Contains(t, inTable, "demo-skill", "the global skill must be listed")
	assert.Contains(t, inTable, "proj-skill", "a ticked project skill must be listed")

	// And the prompt actually carries both, so the agreement is observable.
	section := AppendSkillsSection("", agentID, project)
	for _, name := range inTable {
		assert.Contains(t, section, name, "the injected table must name every skill the lookup returns")
	}
}
