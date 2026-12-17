package skill

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// setTestHome isolates the home directory the skill scanner resolves against.
//
// Both variables are set: os.UserHomeDir reads $HOME on POSIX but $USERPROFILE
// on Windows, so setting only HOME leaves the real profile in play on Windows
// and the shared-directory assertions fail there (and worse, a developer's own
// ~/.agents/skills leaks into the scan).
func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

// setupRegistry installs a fresh registry plus two agents whose native dirs
// point at temp directories, and restores the globals afterwards.
//
// The dedup logic depends on model.ConfigInstance, model.DataDir and the agent
// list, so all three are stubbed here rather than relying on the real machine.
func setupRegistry(t *testing.T) (ownDir, otherDir string, reg *Registry) {
	t.Helper()

	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origAgents := model.GetAgentList()
	// GetBackendRegistry() is filled once per process via sync.Once, so an
	// override of LoadBackendSpecs is ignored after the first call. Assign the
	// registry variable directly instead (same approach as
	// internal/model/discovery_db_test.go).
	origSpecs := model.GetBackendRegistry()
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		model.BackendRegistry = origSpecs
		model.ReplaceAgents(nil, origAgents)
		ResetForTest()
	})

	root := t.TempDir()
	model.DataDir = root
	// Isolate the home directory: scanSources always scans the shared
	// ~/.agents/skills, so without this the tests would pick up whatever the
	// developer happens to have installed there.
	setTestHome(t, t.TempDir())
	// Injection is configured per agent now; a zero-value SkillsConfig is fine.
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{Dirs: []string{filepath.Join(root, "user")}},
	}

	ownDir = filepath.Join(root, "own")
	otherDir = filepath.Join(root, "other")
	require.NoError(t, os.MkdirAll(ownDir, 0o755))
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	// Give each agent its own backend spec so they have distinct native dirs.
	setSpecs(ownDir, otherDir, false)

	model.ReplaceAgents(map[string]*model.Agent{
		"me":   {ID: "me", Backend: "me"},
		"them": {ID: "them", Backend: "them"},
	}, []*model.Agent{
		{ID: "me", Backend: "me"},
		{ID: "them", Backend: "them"},
	})

	ResetForTest()
	reg = Global()
	return ownDir, otherDir, reg
}

// allowSkills sets the "me" agent's skill whitelist and drops the cached
// injection table, mirroring what the PATCH handler does.
func allowSkills(t *testing.T, names ...string) {
	t.Helper()
	model.UpdateAgent("me", func(a *model.Agent) {
		a.SkillAllow = append([]string(nil), names...)
	})
	Global().Invalidate()
}

// unpickSkills marks skills as explicitly unticked on the test agent.
func unpickSkills(t *testing.T, names ...string) {
	t.Helper()
	model.UpdateAgent("me", func(a *model.Agent) {
		a.SkillUnpicked = append([]string(nil), names...)
	})
	Global().Invalidate()
}

// setSpecs installs the two fake backend specs used by these tests.
func setSpecs(ownDir, otherDir string, ownAutoLoads bool) {
	// Force the lazy once to fire first: assigning BackendRegistry before the
	// first GetBackendRegistry() call would be overwritten by the real specs.
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{ownDir}, AutoLoadsNativeSkills: ownAutoLoads},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{otherDir}},
	}
}

func TestInjectedFor_OwnNativeWinsButIsNeverInjected(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)

	writeSkill(t, ownDir, "shared", "---\nname: shared\ndescription: own version\n---\n")
	writeSkill(t, otherDir, "shared", "---\nname: shared\ndescription: other version\n---\n")

	reg.ScanAll()
	// The own copy wins the dedup (so the other agent's copy must not sneak
	// in), but built-in skills are never injected: the agent already has it.
	assert.Empty(t, reg.InjectedFor("me"))
}

func TestInjectedFor_OwnNativeAutoLoadIsSkipped(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)

	// "me" auto-loads its own directory.
	setSpecs(ownDir, otherDir, true)

	writeSkill(t, ownDir, "mine", "---\nname: mine\ndescription: own\n---\n")
	writeSkill(t, otherDir, "theirs", "---\nname: theirs\ndescription: other\n---\n")
	allowSkills(t, "theirs")

	reg.ScanAll()
	got := reg.InjectedFor("me")

	// Own skill is skipped (built-in, never injected); another agent's skill is
	// injected because it is whitelisted.
	require.Len(t, got, 1)
	assert.Equal(t, "theirs", got[0].Name)
}

func TestInjectedFor_OwnNativeNotAutoLoadedIsStillNotInjected(t *testing.T) {
	ownDir, _, reg := setupRegistry(t)

	// Built-in skills are never injected, even for a backend that does not scan
	// its own directory: writing the same table into its prompt would duplicate
	// context (and current CodeBuddy builds scan it themselves).
	writeSkill(t, ownDir, "mine", "---\nname: mine\ndescription: own\n---\n")
	allowSkills(t, "mine")
	reg.ScanAll()

	assert.Empty(t, reg.InjectedFor("me"))
}

func TestInjectedFor_OwnNativeShadowsLowerPriorityCopy(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	// Auto-load is irrelevant now: built-in skills are always skipped, and they
	// must still shadow a same-named lower-priority copy.
	setSpecs(ownDir, otherDir, false)

	writeSkill(t, ownDir, "shared", "---\nname: shared\ndescription: own\n---\n")
	writeSkill(t, otherDir, "shared", "---\nname: shared\ndescription: other\n---\n")
	allowSkills(t, "shared")

	reg.ScanAll()
	// The own skill wins the dedup and is then skipped, so the other agent's
	// same-named skill must NOT sneak back in.
	assert.Empty(t, reg.InjectedFor("me"))
}

func TestInjectedFor_UserDirBeatsOtherNative(t *testing.T) {
	_, otherDir, reg := setupRegistry(t)

	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	allowSkills(t, "shared")

	writeSkill(t, userDir, "shared", "---\nname: shared\ndescription: user\n---\n")
	writeSkill(t, otherDir, "shared", "---\nname: shared\ndescription: other\n---\n")

	reg.ScanAll()
	got := reg.InjectedFor("me")

	require.Len(t, got, 1)
	assert.Equal(t, "user", got[0].Description)
	assert.Equal(t, SourceUserDir, got[0].Source.Kind)
}

func TestInjectedFor_GitBeatsOtherNativeButLosesToUserDir(t *testing.T) {
	_, otherDir, reg := setupRegistry(t)

	repoSlug := "team-skills-abc"
	gitDir := filepath.Join(model.DataDir, "skills", repoSlug)
	require.NoError(t, os.MkdirAll(gitDir, 0o755))
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))

	model.ConfigInstance.Skills = model.SkillsConfig{
		Dirs:  []string{userDir},
		Repos: []model.SkillRepo{{URL: "https://example.com/team/skills.git", Slug: repoSlug}},
	}
	allowSkills(t, "shared", "git-only")

	writeSkill(t, gitDir, "shared", "---\nname: shared\ndescription: git\n---\n")
	writeSkill(t, otherDir, "shared", "---\nname: shared\ndescription: other\n---\n")
	writeSkill(t, otherDir, "git-only", "---\nname: git-only\ndescription: only git has this\n---\n")
	writeSkill(t, gitDir, "git-only", "---\nname: git-only\ndescription: git version\n---\n")

	reg.ScanAll()
	got := reg.InjectedFor("me")

	byName := map[string]Skill{}
	for _, s := range got {
		byName[s.Name] = s
	}
	require.Contains(t, byName, "shared")
	assert.Equal(t, "git", byName["shared"].Description)
	assert.Equal(t, SourceGit, byName["shared"].Source.Kind)

	require.Contains(t, byName, "git-only")
	assert.Equal(t, "git version", byName["git-only"].Description)

	// Now add the same name to the user dir: it must take over from git.
	writeSkill(t, userDir, "shared", "---\nname: shared\ndescription: user\n---\n")
	reg.ScanAll()
	got = reg.InjectedFor("me")
	byName = map[string]Skill{}
	for _, s := range got {
		byName[s.Name] = s
	}
	assert.Equal(t, "user", byName["shared"].Description)
	assert.Equal(t, SourceUserDir, byName["shared"].Source.Kind)
}

// 用户自己配的目录（skills.dirs）是「你主动加的」→ 默认勾上，不用逐个勾。
func TestInjectedFor_UserDirSkillsAreOnByDefault(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}

	writeSkill(t, userDir, "mine", "---\nname: mine\ndescription: user\n---\n")
	reg.ScanAll()

	names := map[string]bool{}
	for _, s := range reg.InjectedFor("me") {
		names[s.Name] = true
	}
	assert.True(t, names["mine"], "你主动加的技能默认勾上")
}

// 取消之后就不注入了（清单里显式取消的那份）。
func TestInjectedFor_UntickedSkillIsNotInjected(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}

	writeSkill(t, userDir, "mine", "---\nname: mine\ndescription: user\n---\n")
	unpickSkills(t, "mine")
	reg.ScanAll()

	assert.Empty(t, reg.InjectedFor("me"), "显式取消的技能不注入")
}

func TestInjectedFor_DeterministicOrder(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	writeSkill(t, userDir, "zeta", "---\nname: zeta\ndescription: z\n---\n")
	writeSkill(t, userDir, "alpha", "---\nname: alpha\ndescription: a\n---\n")
	writeSkill(t, userDir, "mid", "---\nname: mid\ndescription: m\n---\n")
	allowSkills(t, "zeta", "alpha", "mid")

	reg.ScanAll()
	got := reg.InjectedFor("me")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"alpha", "mid", "zeta"}, []string{got[0].Name, got[1].Name, got[2].Name})
}

func TestInjectedFor_UnknownAgent(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()
	assert.Nil(t, reg.InjectedFor("nobody"))
	assert.Nil(t, reg.InjectedFor(""))
}

func TestInvalidateDropsCache(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	allowSkills(t, "new")
	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"))

	writeSkill(t, userDir, "new", "---\nname: new\ndescription: added later\n---\n")
	// Without a rescan the cached (empty) result is still returned...
	assert.Empty(t, reg.InjectedFor("me"))

	reg.ScanAll()
	require.Len(t, reg.InjectedFor("me"), 1)
}

func TestOwnNative(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	writeSkill(t, ownDir, "mine", "---\nname: mine\ndescription: own\n---\n")
	writeSkill(t, otherDir, "theirs", "---\nname: theirs\ndescription: other\n---\n")
	reg.ScanAll()

	own := reg.OwnNative("me")
	require.Len(t, own, 1)
	assert.Equal(t, "mine", own[0].Name)

	assert.Nil(t, reg.OwnNative("nobody"))
}

func TestAll(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	writeSkill(t, ownDir, "mine", "---\nname: mine\ndescription: own\n---\n")
	writeSkill(t, otherDir, "theirs", "---\nname: theirs\ndescription: other\n---\n")
	reg.ScanAll()

	all := reg.All()
	require.Len(t, all, 2)
	assert.Equal(t, "mine", all[0].Name)
	assert.Equal(t, "theirs", all[1].Name)
}

func TestRepoDirRejectsEscapingSlug(t *testing.T) {
	origDataDir := model.DataDir
	t.Cleanup(func() { model.DataDir = origDataDir })
	model.DataDir = t.TempDir()

	assert.Equal(t, filepath.Join(model.DataDir, "skills", "ok"), RepoDir("ok"))
	assert.Equal(t, "", RepoDir("../escape"))
	assert.Equal(t, "", RepoDir(""))
	assert.Equal(t, "", RepoDir("a/b"))
}

// TestInjectedFor_MultipleUserDirs pins that every configured user directory is
// scanned, not just the first.
func TestInjectedFor_MultipleUserDirs(t *testing.T) {
	_, _, reg := setupRegistry(t)

	dirA := filepath.Join(model.DataDir, "user-a")
	dirB := filepath.Join(model.DataDir, "user-b")
	require.NoError(t, os.MkdirAll(dirA, 0o755))
	require.NoError(t, os.MkdirAll(dirB, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{dirA, dirB}}
	allowSkills(t, "from-a", "from-b")

	writeSkill(t, dirA, "from-a", "---\nname: from-a\ndescription: a\n---\n")
	writeSkill(t, dirB, "from-b", "---\nname: from-b\ndescription: b\n---\n")

	reg.ScanAll()
	got := reg.InjectedFor("me")

	names := map[string]bool{}
	for _, s := range got {
		names[s.Name] = true
	}
	assert.True(t, names["from-a"], "the first user dir must be scanned")
	assert.True(t, names["from-b"], "the second user dir must be scanned")
	assert.Len(t, got, 2)
}

// TestInjectedFor_MultipleUserDirsDedupe pins that a name present in two user
// directories collapses to one entry, deterministically (all user dirs share
// SourceUserDir priority, so the directory path breaks the tie).
func TestInjectedFor_MultipleUserDirsDedupe(t *testing.T) {
	_, _, reg := setupRegistry(t)

	dirA := filepath.Join(model.DataDir, "user-a")
	dirB := filepath.Join(model.DataDir, "user-b")
	require.NoError(t, os.MkdirAll(dirA, 0o755))
	require.NoError(t, os.MkdirAll(dirB, 0o755))

	writeSkill(t, dirA, "shared", "---\nname: shared\ndescription: from-a\n---\n")
	writeSkill(t, dirB, "shared", "---\nname: shared\ndescription: from-b\n---\n")
	allowSkills(t, "shared")

	// Both orders must produce the same winner: the tie-break is the directory
	// path, not the list order.
	for _, dirs := range [][]string{{dirA, dirB}, {dirB, dirA}} {
		model.ConfigInstance.Skills = model.SkillsConfig{Dirs: dirs}
		reg.ScanAll()
		got := reg.InjectedFor("me")
		require.Len(t, got, 1, "same-named skills in two user dirs must collapse")
		// dirA < dirB lexically, so "from-a" always wins.
		assert.Equal(t, "from-a", got[0].Description)
		assert.Equal(t, SourceUserDir, got[0].Source.Kind)
	}
}

// TestResolveSkillsDirs covers blank filtering and the absence of a default
// fallback: an empty list stays empty.
func TestResolveSkillsDirs(t *testing.T) {
	origDataDir := model.DataDir
	t.Cleanup(func() { model.DataDir = origDataDir })
	model.DataDir = t.TempDir()

	t.Run("empty list stays empty", func(t *testing.T) {
		cfg := model.Config{}
		assert.Empty(t, cfg.ResolveSkillsDirs())
	})

	t.Run("configured dirs are returned in order", func(t *testing.T) {
		cfg := model.Config{Skills: model.SkillsConfig{Dirs: []string{"/a", "/b"}}}
		assert.Equal(t, []string{"/a", "/b"}, cfg.ResolveSkillsDirs())
	})

	t.Run("blank entries are dropped", func(t *testing.T) {
		cfg := model.Config{Skills: model.SkillsConfig{Dirs: []string{"/a", "", "/b"}}}
		assert.Equal(t, []string{"/a", "/b"}, cfg.ResolveSkillsDirs())
	})

	t.Run("an all-blank list resolves to empty", func(t *testing.T) {
		cfg := model.Config{Skills: model.SkillsConfig{Dirs: []string{"", ""}}}
		assert.Empty(t, cfg.ResolveSkillsDirs())
	})
}

// TestInjectedFor_SharedSkillsDirAlwaysScanned pins that ~/.agents/skills is
// discovered even when no installed agent declares it — it is where
// `npx skills` installs, so a Claude-only setup must still see those skills.
func TestInjectedFor_SharedSkillsDirAlwaysScanned(t *testing.T) {
	_, _, reg := setupRegistry(t)

	home := os.Getenv("HOME")
	shared := filepath.Join(home, SharedSkillsDir)
	writeSkill(t, shared, "shared-skill", "---\nname: shared-skill\ndescription: from npx skills\n---\n")
	allowSkills(t, "shared-skill")

	// Neither fake backend declares .agents/skills.
	reg.ScanAll()
	got := reg.InjectedFor("me")

	require.Len(t, got, 1)
	assert.Equal(t, "shared-skill", got[0].Name)
	// Compare the path against the resolved shared dir, not the literal
	// ".agents/skills": on Windows filepath.Join uses backslashes, so a
	// slash-literal Contains would fail even though the path is correct.
	assert.Equal(t, filepath.Join(home, SharedSkillsDir, "shared-skill", skillFileName), got[0].Path)
}

// TestInjectedFor_SharedDirScannedOnceForManyAgents pins that a directory
// declared by several agents is scanned once and stored once — otherwise its
// skills would be listed once per agent in the UI and re-read on every scan.
func TestInjectedFor_SharedDirScannedOnceForManyAgents(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)

	home := os.Getenv("HOME")
	shared := filepath.Join(home, SharedSkillsDir)
	writeSkill(t, shared, "everywhere", "---\nname: everywhere\ndescription: shared\n---\n")
	// Give each agent's own dir a skill too, so all three directories have
	// content and therefore a registry entry.
	writeSkill(t, ownDir, "only-me", "---\nname: only-me\ndescription: own\n---\n")
	writeSkill(t, otherDir, "only-them", "---\nname: only-them\ndescription: other\n---\n")

	// Both agents declare the shared directory.
	setSpecsShared(ownDir, otherDir, shared)
	reg.ScanAll()

	// One registry entry per distinct directory: own + other + shared.
	reg.mu.RLock()
	entries := len(reg.bySource)
	// The shared source must record BOTH agents. This is what pins the grouping
	// in scanSources: scanning per agent instead would still collapse to one
	// entry (the key is the directory), so only the recorded agent list
	// distinguishes "scanned once, declared by two" from "scanned twice".
	var sharedAgents string
	for _, skills := range reg.bySource {
		for _, s := range skills {
			if s.Name == "everywhere" {
				sharedAgents = s.Source.AgentID
			}
		}
	}
	reg.mu.RUnlock()
	assert.Equal(t, 3, entries, "own + other + shared = 3 distinct directories")
	assert.Equal(t, "me,them", sharedAgents,
		"the shared directory must be recorded as declared by both agents")

	// And the UI listing shows it once, not once per agent.
	var n int
	for _, s := range reg.All() {
		if s.Name == "everywhere" {
			n++
		}
	}
	assert.Equal(t, 1, n, "a shared skill must be listed once")
}

// TestInjectedFor_NativeDirContainment pins that a skill nested below a declared
// native directory counts as that agent's own (a declared directory is a tree,
// not a single skill).
func TestInjectedFor_NativeDirContainment(t *testing.T) {
	_, _, reg := setupRegistry(t)

	ownRoot := filepath.Join(os.Getenv("HOME"), "contain")
	setSpecsNested(ownRoot)
	// Nested two levels below the declared root.
	writeSkill(t, filepath.Join(ownRoot, "group"), "deep", "---\nname: deep\ndescription: nested\n---\n")

	reg.ScanAll()
	own := reg.OwnNative("me")
	require.Len(t, own, 1, "a skill below the declared dir is still the agent's own")
	assert.Equal(t, "deep", own[0].Name)

	// Built-in skills are never injected (regardless of auto-load), so the
	// nested skill must not appear in the table.
	setSpecsNestedAutoLoad(ownRoot)
	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"))
}

// TestInjectedFor_SharedDirDeclaredByAgent pins the shared-directory rule: it
// is NOT built in, so it stays injectable by whitelist — unless the backend
// loads that directory itself (AutoLoadsNativeSkills), in which case injecting
// it would duplicate the agent's own table.
func TestInjectedFor_SharedDirDeclaredByAgent(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	shared := filepath.Join(os.Getenv("HOME"), SharedSkillsDir)
	writeSkill(t, shared, "shared-skill", "---\nname: shared-skill\ndescription: shared\n---\n")
	allowSkills(t, "shared-skill")

	// Declared by the agent, but NOT auto-loaded: ClawBench must inject it.
	setSpecsShared(ownDir, otherDir, shared)
	reg.ScanAll()
	got := reg.InjectedFor("me")
	require.Len(t, got, 1)
	assert.Equal(t, "shared-skill", got[0].Name)

	cat := reg.CatalogFor("me", "")
	assert.False(t, cat.AutoLoads)
	var inOthers bool
	for _, s := range cat.Others {
		if s.Name == "shared-skill" {
			inOthers = true
		}
	}
	assert.True(t, inOthers, "a shared skill is not built in")

	// Now the backend loads its own directories: the shared copy is the
	// agent's own and must not be injected again.
	setSpecsSharedAutoLoad(ownDir, otherDir, shared)
	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"))
	assert.True(t, reg.CatalogFor("me", "").AutoLoads)
}

// setSpecsShared installs specs where both agents also read the shared dir.
func setSpecsShared(ownDir, otherDir, shared string) {
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{ownDir, shared}},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{otherDir, shared}},
	}
}

// setSpecsSharedAutoLoad is setSpecsShared with AutoLoadsNativeSkills on: the
// backends read their declared directories themselves.
func setSpecsSharedAutoLoad(ownDir, otherDir, shared string) {
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{ownDir, shared}, AutoLoadsNativeSkills: true},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{otherDir, shared}, AutoLoadsNativeSkills: true},
	}
}

func setSpecsNested(root string) {
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{root}},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{filepath.Join(os.Getenv("HOME"), "unused")}},
	}
}

func setSpecsNestedAutoLoad(root string) {
	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{root}, AutoLoadsNativeSkills: true},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{filepath.Join(os.Getenv("HOME"), "unused")}},
	}
}

// TestSharedDirIsFlagged pins that the shared directory is marked on the Source.
// The flag is what lets the UI label those skills "generic" instead of naming
// whichever backend happens to read the directory — the own/other kind is
// observer-dependent, but "shared" is not.
func TestSharedDirIsFlagged(t *testing.T) {
	_, _, reg := setupRegistry(t)

	home := os.Getenv("HOME")
	shared := filepath.Join(home, SharedSkillsDir)
	ownDir := filepath.Join(home, "own")

	writeSkill(t, shared, "shared-skill", "---\nname: shared-skill\ndescription: s\n---\n")
	writeSkill(t, ownDir, "own-skill", "---\nname: own-skill\ndescription: o\n---\n")

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{ownDir}},
	}
	model.ReplaceAgents(map[string]*model.Agent{"me": {ID: "me", Backend: "me"}}, []*model.Agent{{ID: "me", Backend: "me"}})
	ResetForTest()
	reg.ScanAll()

	byName := map[string]skill2Source{}
	for _, s := range reg.All() {
		byName[s.Name] = skill2Source{shared: s.Source.Shared, kind: s.Source.Kind}
	}

	require.Contains(t, byName, "shared-skill")
	assert.True(t, byName["shared-skill"].shared, "the shared directory must be flagged")
	assert.False(t, byName["own-skill"].shared, "an ordinary native dir must not be flagged")
}

type skill2Source struct {
	shared bool
	kind   SourceKind
}

// projectSkillsDir returns the project-scoped skill directory under a project
// root: <project>/.agents/skills.
func projectSkillsDir(project string) string {
	return filepath.Join(project, ".agents", "skills")
}

// TestInjectedForProject_ScansProjectDir pins the basic contract: the session's
// <project>/.agents/skills entries appear in the injected table, tagged
// SourceProject, and no other project's do.
func TestInjectedForProject_ScansProjectDir(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	projA := t.TempDir()
	projB := t.TempDir()
	writeSkill(t, projectSkillsDir(projA), "only-a", "---\nname: only-a\ndescription: from a\n---\n")
	writeSkill(t, projectSkillsDir(projB), "only-b", "---\nname: only-b\ndescription: from b\n---\n")
	allowSkills(t, "only-a")

	gotA := reg.InjectedForProject("me", projA)
	namesA := map[string]SourceKind{}
	for _, s := range gotA {
		namesA[s.Name] = s.Source.Kind
	}
	assert.Contains(t, namesA, "only-a")
	assert.NotContains(t, namesA, "only-b", "another project's skills must not leak in")
	assert.Equal(t, SourceProject, namesA["only-a"])

	// And the empty project path must NOT include project skills at all.
	gotGlobal := reg.InjectedForProject("me", "")
	for _, s := range gotGlobal {
		assert.NotEqual(t, "only-a", s.Name, "an empty project path must not include project skills")
	}
}

// TestInjectedForProject_RequiresWhitelist pins the rule for project skills:
// they are candidates like any other source, and are injected only when the
// agent's whitelist contains the name. The listing and "#name" resolution keep
// working regardless.
func TestInjectedForProject_RequiresWhitelist(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	project := t.TempDir()
	writeSkill(t, projectSkillsDir(project), "proj-skill", "---\nname: proj-skill\ndescription: p\n---\n")

	assert.Empty(t, reg.InjectedForProject("me", project), "an unticked project skill is not injected")

	listed := false
	for _, s := range reg.AllForProject(project) {
		if s.Name == "proj-skill" {
			listed = true
		}
	}
	assert.True(t, listed, "the listing must still include project skills")

	_, ok := reg.ResolveForProject("proj-skill", project)
	assert.True(t, ok, "an explicit #name reference must still resolve")

	allowSkills(t, "proj-skill")
	got := reg.InjectedForProject("me", project)
	require.Len(t, got, 1)
	assert.Equal(t, "proj-skill", got[0].Name)
}

// TestInjectedForProject_LosesToUserDirButBeatsNative pins the priority
// placement: the agent's own native dir wins, then the user's own directory,
// and the project copy only beats another agent's native dir.
//
// A project directory is working-tree content (possibly a repository the user
// never read), so it deliberately does NOT outrank a skill the user configured
// themselves.
func TestInjectedForProject_LosesToUserDirButBeatsNative(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	// The agent's own native dir (highest) and a user dir (below own, above
	// project).
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills.Dirs = []string{userDir}
	allowSkills(t, "user-skill", "other-skill", "own-skill")

	writeSkill(t, ownDir, "own-skill", "---\nname: own-skill\ndescription: own\n---\n")
	writeSkill(t, userDir, "user-skill", "---\nname: user-skill\ndescription: user\n---\n")
	writeSkill(t, otherDir, "other-skill", "---\nname: other-skill\ndescription: other\n---\n")

	project := t.TempDir()
	// Same names as the global sources: the project copy must LOSE to the user
	// dir and to the agent's own native dir, and only win over another agent's
	// native dir.
	writeSkill(t, projectSkillsDir(project), "user-skill", "---\nname: user-skill\ndescription: project\n---\n")
	writeSkill(t, projectSkillsDir(project), "other-skill", "---\nname: other-skill\ndescription: project\n---\n")
	writeSkill(t, projectSkillsDir(project), "own-skill", "---\nname: own-skill\ndescription: project\n---\n")

	reg.ScanAll()
	byName := map[string]Skill{}
	for _, s := range reg.InjectedForProject("me", project) {
		byName[s.Name] = s
	}

	require.Contains(t, byName, "user-skill")
	assert.Equal(t, "user", byName["user-skill"].Description, "a user dir must beat the project copy")
	assert.Equal(t, SourceUserDir, byName["user-skill"].Source.Kind)

	require.Contains(t, byName, "other-skill")
	assert.Equal(t, "project", byName["other-skill"].Description, "project must beat another agent's native dir")

	// The built-in copy wins the dedup and is then dropped (built-in skills are
	// never injected), so the project copy must not sneak back in.
	assert.NotContains(t, byName, "own-skill")
}

// TestInjectedForProject_AlwaysInjectedForAutoLoadBackend pins the deliberate
// "always inject" decision: unlike a declared native dir, the project directory
// is never treated as own, so a backend that auto-loads its own skills still
// receives the project table.
func TestInjectedForProject_AlwaysInjectedForAutoLoadBackend(t *testing.T) {
	ownDir, otherDir, reg := setupRegistry(t)
	// Turn "me" into an auto-loading backend: its own native dir is skipped...
	setSpecs(ownDir, otherDir, true)
	// ...but a project skill is NOT a declared native dir, so it is still
	// injected. Populate the own dir to prove the two are treated differently.
	writeSkill(t, ownDir, "own-skill", "---\nname: own-skill\ndescription: o\n---\n")

	project := t.TempDir()
	writeSkill(t, projectSkillsDir(project), "proj-skill", "---\nname: proj-skill\ndescription: p\n---\n")
	allowSkills(t, "proj-skill")

	reg.ScanAll()
	got := reg.InjectedForProject("me", project)

	names := map[string]bool{}
	for _, s := range got {
		names[s.Name] = true
	}
	assert.True(t, names["proj-skill"], "the project skill must be injected even when the backend auto-loads its own")
	assert.False(t, names["own-skill"], "the agent's own native skill must still be skipped for an auto-loading backend")
}

// TestInjectedForProject_RefreshesWhenDirChanges pins that the project scan is
// stamp-validated rather than cached forever: a skill added or removed while
// the session is open appears (or disappears) on the next lookup, without the
// user clicking "rescan".
func TestInjectedForProject_RefreshesWhenDirChanges(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	project := t.TempDir()
	writeSkill(t, projectSkillsDir(project), "cached", "---\nname: cached\ndescription: c\n---\n")
	allowSkills(t, "cached", "later")

	first := reg.InjectedForProject("me", project)
	require.Len(t, first, 1)

	// Unchanged directory: the same table is returned (no rescan needed).
	assert.Equal(t, first, reg.InjectedForProject("me", project))

	// Remove it: the next lookup must NOT return the stale entry.
	require.NoError(t, os.RemoveAll(projectSkillsDir(project)))
	assert.Empty(t, reg.InjectedForProject("me", project))

	// Add a different one: it must appear immediately.
	writeSkill(t, projectSkillsDir(project), "later", "---\nname: later\ndescription: l\n---\n")
	got := reg.InjectedForProject("me", project)
	require.Len(t, got, 1)
	assert.Equal(t, "later", got[0].Name)
}

// TestAllForProject pins the listing view: project skills are included only for
// the requested project.
func TestAllForProject(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	projA := t.TempDir()
	projB := t.TempDir()
	writeSkill(t, projectSkillsDir(projA), "a-skill", "---\nname: a-skill\ndescription: a\n---\n")
	writeSkill(t, projectSkillsDir(projB), "b-skill", "---\nname: b-skill\ndescription: b\n---\n")

	got := reg.AllForProject(projA)
	names := map[string]bool{}
	for _, s := range got {
		names[s.Name] = true
	}
	assert.True(t, names["a-skill"])
	assert.False(t, names["b-skill"], "another project's skills must not appear in the listing")

	// The global view (empty path) includes neither.
	global := reg.AllForProject("")
	for _, s := range global {
		assert.NotEqual(t, SourceProject, s.Source.Kind, "the global view must not include project skills")
	}
}

// TestAllForProject_NoDuplicateWhenProjectIsGlobalDir pins the dedup: when the
// project root is $HOME, <project>/.agents/skills IS the shared ~/.agents/skills
// that the global scan already covers, so the same SKILL.md must be listed
// exactly once (the UI keys rows by path).
func TestAllForProject_NoDuplicateWhenProjectIsGlobalDir(t *testing.T) {
	_, _, reg := setupRegistry(t)

	// The project root is the isolated home; its .agents/skills is the shared
	// dir scanned globally.
	home := os.Getenv("HOME")
	writeSkill(t, filepath.Join(home, SharedSkillsDir), "shared-skill",
		"---\nname: shared-skill\ndescription: s\n---\n")
	reg.ScanAll()

	got := reg.AllForProject(home)
	count := 0
	for _, s := range got {
		if s.Name == "shared-skill" {
			count++
		}
	}
	assert.Equal(t, 1, count, "a project dir that is also a global source must not be listed twice")
}

// --- ResolveForProject tests ---

// TestResolveForProject_FindsGlobalAndProject pins the two scopes: a global
// skill and the current project's skill both resolve, while another project's
// does not.
func TestResolveForProject_FindsGlobalAndProject(t *testing.T) {
	_, _, reg := setupRegistry(t)

	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills.Dirs = []string{userDir}
	writeSkill(t, userDir, "global-skill", "---\nname: global-skill\ndescription: g\n---\n")

	projA := t.TempDir()
	projB := t.TempDir()
	writeSkill(t, projectSkillsDir(projA), "proj-a-skill", "---\nname: proj-a-skill\ndescription: a\n---\n")
	writeSkill(t, projectSkillsDir(projB), "proj-b-skill", "---\nname: proj-b-skill\ndescription: b\n---\n")
	reg.ScanAll()

	s, ok := reg.ResolveForProject("global-skill", projA)
	require.True(t, ok)
	assert.Equal(t, "global-skill", s.Name)

	s, ok = reg.ResolveForProject("proj-a-skill", projA)
	require.True(t, ok)
	assert.Equal(t, SourceProject, s.Source.Kind)

	_, ok = reg.ResolveForProject("proj-b-skill", projA)
	assert.False(t, ok, "another project's skill must not resolve")

	// The global scope sees no project skills at all.
	_, ok = reg.ResolveForProject("proj-a-skill", "")
	assert.False(t, ok, "an empty project path must not resolve project skills")
}

// TestResolveForProject_CanonicalName pins the identity rule: matching is
// case-insensitive and tolerates a leading "/" on either side.
func TestResolveForProject_CanonicalName(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills.Dirs = []string{userDir}
	writeSkill(t, userDir, "mmx-cli", "---\nname: mmx-cli\ndescription: m\n---\n")
	reg.ScanAll()

	for _, query := range []string{"mmx-cli", "MMX-CLI", "/mmx-cli", "  MMX-Cli  "} {
		_, ok := reg.ResolveForProject(query, "")
		assert.True(t, ok, "query %q must resolve", query)
	}
	_, ok := reg.ResolveForProject("", "")
	assert.False(t, ok, "an empty name must not resolve")
	_, ok = reg.ResolveForProject("nope", "")
	assert.False(t, ok)
}

// TestResolveForProject_HighestPriorityWins pins that the resolved skill is the
// same entry the listing view would show for that name: the highest-priority
// source wins.
//
// Note the listing (AllForProject) reports every native dir as "other" — own-ness
// is relative to an agent, and this view has no agent in scope — so a project
// skill outranks a native-directory skill of the same name.
func TestResolveForProject_HighestPriorityWins(t *testing.T) {
	_, otherDir, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills.Dirs = []string{userDir}

	writeSkill(t, otherDir, "dup", "---\nname: dup\ndescription: other\n---\n")
	writeSkill(t, userDir, "dup", "---\nname: dup\ndescription: user\n---\n")
	reg.ScanAll()

	// A user dir outranks another agent's native dir.
	s, ok := reg.ResolveForProject("dup", "")
	require.True(t, ok)
	assert.Equal(t, "user", s.Description)
	assert.Equal(t, SourceUserDir, s.Source.Kind)

	// A user dir also outranks a project skill: the working tree may be an
	// unread repository, so it must not shadow what the user configured.
	project := t.TempDir()
	writeSkill(t, projectSkillsDir(project), "dup", "---\nname: dup\ndescription: project\n---\n")
	reg.ScanAll()
	s, ok = reg.ResolveForProject("dup", project)
	require.True(t, ok)
	assert.Equal(t, "user", s.Description)
	assert.Equal(t, SourceUserDir, s.Source.Kind)

	// And a project skill still resolves when it is the only copy.
	writeSkill(t, projectSkillsDir(project), "only-proj", "---\nname: only-proj\ndescription: project\n---\n")
	reg.ScanAll()
	s, ok = reg.ResolveForProject("only-proj", project)
	require.True(t, ok)
	assert.Equal(t, SourceProject, s.Source.Kind)
}

// TestResolveForProject_IgnoresWhitelist is the regression guard for the
// deliberate asymmetry: the whitelist gates AUTOMATIC injection, but an
// explicit "#name" reference must still resolve when the skill is not ticked.
func TestResolveForProject_IgnoresWhitelist(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills.Dirs = []string{userDir}
	writeSkill(t, userDir, "manual-only", "---\nname: manual-only\ndescription: m\n---\n")
	reg.ScanAll()

	unpickSkills(t, "manual-only")
	assert.Empty(t, reg.InjectedForProject("me", ""), "取消之后不自动注入")

	s, ok := reg.ResolveForProject("manual-only", "")
	require.True(t, ok, "an explicit reference must resolve even when unticked")
	assert.Equal(t, "manual-only", s.Name)
}

// TestInjectedFor_WhitelistFiltersSkills pins the whitelist contract: only the
// ticked names are injected, while an explicit "#name" reference still resolves
// an unticked one — the same asymmetry the old master switch had.
func TestInjectedFor_WhitelistFiltersSkills(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}

	writeSkill(t, userDir, "noisy", "---\nname: noisy\ndescription: n\n---\n")
	writeSkill(t, userDir, "keep", "---\nname: keep\ndescription: k\n---\n")

	// 用户自己配的目录默认勾上；显式取消一个之后只少那一个。
	// Names are canonicalized before comparison; a slash/case variant must match.
	unpickSkills(t, "/Noisy")
	reg.ScanAll()

	names := map[string]bool{}
	for _, s := range reg.InjectedFor("me") {
		names[s.Name] = true
	}
	assert.False(t, names["noisy"], "an unticked skill must not be injected")
	assert.True(t, names["keep"], "a ticked skill must be injected")

	_, ok := reg.ResolveForProject("noisy", "")
	assert.True(t, ok, "an explicit #name reference must still resolve an unticked skill")
}

// TestInjectedFor_DeletedSkillKeepsWhitelistEntry pins the user-visible
// contract for a removed skill: the whitelist is not rewritten (so the choice
// is not silently forgotten), nothing is injected while it is gone, and it
// resumes automatically when the skill comes back.
func TestInjectedFor_DeletedSkillKeepsWhitelistEntry(t *testing.T) {
	_, _, reg := setupRegistry(t)
	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	writeSkill(t, userDir, "ephemeral", "---\nname: ephemeral\ndescription: e\n---\n")
	allowSkills(t, "ephemeral")
	reg.ScanAll()

	require.Len(t, reg.InjectedFor("me"), 1)

	require.NoError(t, os.RemoveAll(filepath.Join(userDir, "ephemeral")))
	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"), "a deleted skill is not injected")
	assert.Equal(t, []string{"ephemeral"}, model.GetAgent("me").SkillAllow,
		"the whitelist entry must be kept, not garbage-collected")

	writeSkill(t, userDir, "ephemeral", "---\nname: ephemeral\ndescription: e2\n---\n")
	reg.ScanAll()
	got := reg.InjectedFor("me")
	require.Len(t, got, 1)
	assert.Equal(t, "ephemeral", got[0].Name, "a returning skill resumes without re-ticking")
}

// TestEnsureFresh_PicksUpHandInstalledSkill pins the refresh chain: a skill
// dropped into a watched root by hand shows up on the next lookup without any
// explicit rescan, and a removed one disappears.
func TestEnsureFresh_PicksUpHandInstalledSkill(t *testing.T) {
	_, _, reg := setupRegistry(t)
	prev := freshCheckInterval
	freshCheckInterval = 0
	t.Cleanup(func() { freshCheckInterval = prev })

	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"))

	userDir := filepath.Join(model.DataDir, "user")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	allowSkills(t, "late")
	reg.ScanAll()
	assert.Empty(t, reg.InjectedFor("me"))

	writeSkill(t, userDir, "late", "---\nname: late\ndescription: d\n---\n")
	got := reg.InjectedFor("me")
	require.Len(t, got, 1)
	assert.Equal(t, "late", got[0].Name)

	require.NoError(t, os.RemoveAll(filepath.Join(userDir, "late")))
	assert.Empty(t, reg.InjectedFor("me"), "a removed skill must disappear without a manual rescan")
}

// TestAllSkipped_ReportsBrokenProjectSkill pins the skip report surfaced by the
// listing API, including the project scope.
func TestAllSkipped_ReportsBrokenProjectSkill(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	project := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(projectSkillsDir(project), "broken"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectSkillsDir(project), "broken", skillFileName),
		[]byte("---\nname: broken\n---\n"), 0o644))

	skipped := reg.AllSkipped(project)
	require.Len(t, skipped, 1)
	assert.Equal(t, SkipMissingDescription, skipped[0].Reason)
	assert.Contains(t, skipped[0].Path, "broken")
}

// TestEffectivePathsFrom_MarksShadowed pins the helper the settings page uses
// to mark which of two same-named skills actually wins.
func TestEffectivePathsFrom_MarksShadowed(t *testing.T) {
	skills := []Skill{
		{Name: "dup", Path: "/git/dup/SKILL.md", Source: Source{Kind: SourceGit, Dir: "/git"}},
		{Name: "dup", Path: "/user/dup/SKILL.md", Source: Source{Kind: SourceUserDir, Dir: "/user"}},
		{Name: "solo", Path: "/user/solo/SKILL.md", Source: Source{Kind: SourceUserDir, Dir: "/user"}},
	}
	got := EffectivePathsFrom(skills)
	assert.Equal(t, "/user/dup/SKILL.md", got["dup"], "the user dir must win over a git repo")
	assert.Equal(t, "/user/solo/SKILL.md", got["solo"])
	assert.Len(t, got, 2)
}

// TestAllSkipped_ScopesToTheRequestedProject pins that one project's broken
// skills never appear in another project's view (projectSkipped holds an entry
// per scanned project).
func TestAllSkipped_ScopesToTheRequestedProject(t *testing.T) {
	_, _, reg := setupRegistry(t)
	reg.ScanAll()

	projA := t.TempDir()
	projB := t.TempDir()
	for _, p := range []string{projA, projB} {
		dir := filepath.Join(projectSkillsDir(p), "broken")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, skillFileName),
			[]byte("---\nname: broken\n---\n"), 0o644))
	}

	a := reg.AllSkipped(projA)
	require.Len(t, a, 1)
	assert.Contains(t, a[0].Path, projA)
	assert.NotContains(t, a[0].Path, projB)
}

// A project repo's checkout lives under its own root so the same URL can be
// configured globally and per project without the two checkouts colliding.
func TestRepoDirFor_ScopesProjectCheckouts(t *testing.T) {
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })

	global := RepoDirFor(model.SkillRepo{Slug: "team-1234"})
	assert.Equal(t, filepath.Join(model.DataDir, "skills", "team-1234"), global)

	project := RepoDirFor(model.SkillRepo{Slug: "team-1234", ProjectID: 7})
	assert.Equal(t, filepath.Join(model.DataDir, "skills", "projects", "7", "team-1234"), project)
	assert.NotEqual(t, global, project, "the same slug in two scopes must not share a checkout")

	assert.Equal(t, "", RepoDirFor(model.SkillRepo{Slug: "../escape", ProjectID: 7}),
		"a slug that is not one path segment is still rejected for project repos")
}

// stubProjectIDs installs a path→id resolver for the duration of a test.
func stubProjectIDs(t *testing.T, byPath map[string]int64) {
	t.Helper()
	SetProjectIDResolver(func(path string) (int64, bool) {
		id, ok := byPath[path]
		return id, ok
	})
	t.Cleanup(func() { SetProjectIDResolver(nil) })
}

// TestAllForProject_ProjectRepoIsScoped pins the core of the feature: a repo
// scoped to one project is listed for that project only — never in the global
// view, never for another project.
func TestAllForProject_ProjectRepoIsScoped(t *testing.T) {
	_, _, reg := setupRegistry(t)

	projA := t.TempDir()
	projB := t.TempDir()
	stubProjectIDs(t, map[string]int64{projA: 11, projB: 22})

	repo := model.SkillRepo{URL: "https://example.invalid/skills.git", Slug: "proj-repo", ProjectID: 11}
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{repo}
	writeSkill(t, RepoDirFor(repo), "alpha", "---\nname: alpha\ndescription: Alpha\n---\nBody")
	reg.ScanAll()

	names := func(skills []Skill) []string {
		out := make([]string, 0, len(skills))
		for _, s := range skills {
			out = append(out, s.Name)
		}
		return out
	}

	assert.Contains(t, names(reg.AllForProject(projA)), "alpha",
		"the owning project must see its own repo's skills")
	assert.NotContains(t, names(reg.AllForProject(projB)), "alpha",
		"another project must never see it")
	assert.NotContains(t, names(reg.All()), "alpha",
		"the global listing must not include project-scoped repos")
	assert.NotContains(t, names(reg.AllForProject("")), "alpha")
}

// TestInjectedForProject_ProjectRepoRequiresWhitelist pins the rule for
// project-scoped repos: they are candidates like every other source, so the
// agent still has to tick the name. The repo itself is not a global switch.
func TestInjectedForProject_ProjectRepoRequiresWhitelist(t *testing.T) {
	_, _, reg := setupRegistry(t)

	proj := t.TempDir()
	stubProjectIDs(t, map[string]int64{proj: 11})

	writeSkill(t, filepath.Join(proj, ".agents", "skills"), "from-tree",
		"---\nname: from-tree\ndescription: Tree\n---\nBody")
	repo := model.SkillRepo{URL: "https://example.invalid/skills.git", Slug: "proj-repo", ProjectID: 11}
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{repo}
	writeSkill(t, RepoDirFor(repo), "from-repo", "---\nname: from-repo\ndescription: Repo\n---\nBody")
	reg.ScanAll()

	// 项目工作树里的技能是「扫描发现的」→ 默认不勾；项目仓库是你配的 → 默认勾上。
	names := func() []string {
		out := make([]string, 0, 2)
		for _, s := range reg.InjectedForProject("me", proj) {
			out = append(out, s.Name)
		}
		return out
	}
	assert.Contains(t, names(), "from-repo", "项目仓库默认勾上")
	assert.NotContains(t, names(), "from-tree", "项目工作树里的默认不勾")

	allowSkills(t, "from-tree")
	assert.Contains(t, names(), "from-tree", "勾上就注入")
}

// TestAllForProject_ProjectDirIsScoped pins the directory twin of the repo
// rule: a skills.project_dirs entry is listed for its own project only and
// resolves for "#name" there, never in the global view or another project.
func TestAllForProject_ProjectDirIsScoped(t *testing.T) {
	_, _, reg := setupRegistry(t)

	projA := t.TempDir()
	projB := t.TempDir()
	stubProjectIDs(t, map[string]int64{projA: 11, projB: 22})

	userDir := t.TempDir()
	model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{{Path: userDir, ProjectID: 11}}
	writeSkill(t, userDir, "alpha", "---\nname: alpha\ndescription: Alpha\n---\nBody")
	reg.ScanAll()

	names := func(skills []Skill) []string {
		out := make([]string, 0, len(skills))
		for _, s := range skills {
			out = append(out, s.Name)
		}
		return out
	}

	assert.Contains(t, names(reg.AllForProject(projA)), "alpha",
		"the owning project must see its own directory's skills")
	assert.NotContains(t, names(reg.AllForProject(projB)), "alpha",
		"another project must never see it")
	assert.NotContains(t, names(reg.All()), "alpha",
		"the global listing must not include project-scoped directories")

	s, ok := reg.ResolveForProject("alpha", projA)
	require.True(t, ok, "the owning project resolves the skill for #name")
	assert.Equal(t, SourceUserDir, s.Source.Kind,
		"a user-configured directory keeps user-dir priority even when scoped")
	_, ok = reg.ResolveForProject("alpha", projB)
	assert.False(t, ok)
}

// TestInjectedForProject_ProjectDirRequiresWhitelist is the directory twin:
// a project-scoped directory is still just a source, and the agent's whitelist
// decides what is injected.
func TestInjectedForProject_ProjectDirRequiresWhitelist(t *testing.T) {
	_, _, reg := setupRegistry(t)

	proj := t.TempDir()
	stubProjectIDs(t, map[string]int64{proj: 11})

	userDir := t.TempDir()
	model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{{Path: userDir, ProjectID: 11}}
	writeSkill(t, userDir, "from-dir", "---\nname: from-dir\ndescription: Dir\n---\nBody")
	writeSkill(t, filepath.Join(proj, ".agents", "skills"), "from-tree",
		"---\nname: from-tree\ndescription: Tree\n---\nBody")
	reg.ScanAll()

	// 你配的项目目录默认勾上；项目工作树里的默认不勾。
	names := func() []string {
		out := make([]string, 0, 2)
		for _, s := range reg.InjectedForProject("me", proj) {
			out = append(out, s.Name)
		}
		return out
	}
	assert.Contains(t, names(), "from-dir", "项目目录默认勾上")
	assert.NotContains(t, names(), "from-tree", "项目工作树里的默认不勾")

	allowSkills(t, "from-tree")
	assert.Contains(t, names(), "from-tree", "勾上就注入")
}

// TestAppSkillsInjectedWithoutAllow pins the promise an app install makes:
// its skills are available to every agent without ticking each one. Removing
// the app directory takes them away again on the next scan.
func TestAppSkillsInjectedWithoutAllow(t *testing.T) {
	_, _, reg := setupRegistry(t)
	appSkills := filepath.Join(model.DataDir, "apps", "demo", "skills")
	writeSkill(t, appSkills, "hello", "---\nname: hello\ndescription: from an app\n---\nbody")
	reg.ScanAll()

	names := func(skills []Skill) []string {
		out := make([]string, 0, len(skills))
		for _, s := range skills {
			out = append(out, canonicalName(s.Name))
		}
		return out
	}

	got := names(reg.InjectedForProject("me", ""))
	require.Contains(t, got, "hello", "an app skill must be injected without a per-agent tick")

	require.NoError(t, os.RemoveAll(filepath.Join(model.DataDir, "apps", "demo")))
	reg.ScanAll()
	got = names(reg.InjectedForProject("me", ""))
	require.NotContains(t, got, "hello", "removing the app must remove its skills")
}

// TestAppSkillLosesToUserSkill pins the priority: a skill the user configured
// themselves must not be shadowed by one that arrived with an app.
func TestAppSkillLosesToUserSkill(t *testing.T) {
	_, _, reg := setupRegistry(t)
	writeSkill(t, filepath.Join(model.DataDir, "apps", "demo", "skills"), "hello",
		"---\nname: hello\ndescription: from an app\n---\napp body")
	writeSkill(t, filepath.Join(model.DataDir, "user"), "hello",
		"---\nname: hello\ndescription: mine\n---\nmy body")
	reg.ScanAll()
	// 用户技能仍然要按智能体勾选，所以先允许它；然后看赢家是谁。
	allowSkills(t, "hello")

	got := reg.InjectedForProject("me", "")
	require.Len(t, got, 1)
	require.Equal(t, SourceUserDir, got[0].Source.Kind)
}

// TestFilterByAllow_AppScope pins the app-ownership rule: an app that declares
// agents only reaches its own agents; a legacy app (no agents) reaches every
// agent. 默认勾选规则下，应用自带的技能默认勾上（装应用就是「主动加的」）。
func TestFilterByAllow_AppScope(t *testing.T) {
	old := appAgentScopeFn
	RegisterAppAgentScope(func(id string) bool { return id == "scoped" })
	t.Cleanup(func() { appAgentScopeFn = old })

	skills := []Skill{
		{Name: "legacy-skill", Source: Source{Kind: SourceApp, AppID: "legacy"}},
		{Name: "scoped-skill", Source: Source{Kind: SourceApp, AppID: "scoped"}},
		{Name: "user-skill", Source: Source{Kind: SourceUserDir}},
	}
	// 普通智能体：老应用的技能给（默认勾上）；声明了 agents 的应用的技能不给。
	got := filterByAllow(skills, nil, &model.Agent{ID: "a"})
	names := make([]string, 0, len(got))
	for _, s := range got {
		names = append(names, s.Name)
	}
	require.ElementsMatch(t, []string{"legacy-skill", "user-skill"}, names)

	// 那个应用自己的智能体：拿到自己应用的技能（默认勾上），也能取消。
	own := &model.Agent{ID: "app-agent", SourceApp: "scoped"}
	got = filterByAllow(skills, nil, own)
	names = names[:0]
	for _, s := range got {
		names = append(names, s.Name)
	}
	require.ElementsMatch(t, []string{"scoped-skill", "user-skill"}, names)

	got = filterByAllow(skills, nil, &model.Agent{ID: "app-agent", SourceApp: "scoped", SkillUnpicked: []string{"scoped-skill"}})
	for _, s := range got {
		require.NotEqual(t, "scoped-skill", s.Name, "取消后不注入")
	}
}

// TestAppAgentSkillCollision pins the app-agent rule: the app's own built-in
// skill beats the user's same-named skill, and legacy apps' global skills do
// not leak into an app agent. Ordinary agents keep "user wins".
func TestAppAgentSkillCollision(t *testing.T) {
	old := appAgentScopeFn
	RegisterAppAgentScope(func(id string) bool { return id == "scoped" })
	t.Cleanup(func() { appAgentScopeFn = old })

	skills := []Skill{
		{Name: "shared", Source: Source{Kind: SourceUserDir, Dir: "/user"}},
		{Name: "shared", Source: Source{Kind: SourceApp, AppID: "scoped", Dir: "/scoped"}},
		{Name: "shared", Source: Source{Kind: SourceApp, AppID: "legacy", Dir: "/legacy"}},
	}
	allow := map[string]bool{"shared": true}

	appAgent := &model.Agent{ID: "app-agent", SourceApp: "scoped", SkillAllow: []string{"shared"}}
	got := filterByAllow(dedupeForAgent(skills, nil, false, appAgent), allow, appAgent)
	require.Len(t, got, 1)
	require.Equal(t, SourceApp, got[0].Source.Kind)
	require.Equal(t, "scoped", got[0].Source.AppID, "the app's own skill must win")

	normal := &model.Agent{ID: "normal", SkillAllow: []string{"shared"}}
	got = filterByAllow(dedupeForAgent(skills, nil, false, normal), allow, normal)
	require.Len(t, got, 1)
	require.Equal(t, SourceUserDir, got[0].Source.Kind, "ordinary agents keep user-wins")

	legacyOnly := []Skill{{Name: "legacy-only", Source: Source{Kind: SourceApp, AppID: "legacy", Dir: "/legacy"}}}
	got = filterByAllow(dedupeForAgent(legacyOnly, nil, false, appAgent), map[string]bool{"legacy-only": true}, appAgent)
	require.Empty(t, got, "a legacy app's global skill is not an app agent's built-in")

	userOnly := []Skill{{Name: "mine", Source: Source{Kind: SourceUserDir, Dir: "/user"}}}
	got = filterByAllow(dedupeForAgent(userOnly, nil, false, appAgent), map[string]bool{"mine": true}, appAgent)
	require.Len(t, got, 1, "a user skill explicitly ticked is still allowed")
}

// TestCatalogFor_AppAgentKeepsBuiltinOnNameCollision pins the display rule:
// the agent's built-in skill cannot be removed, so it must stay in the catalog
// even when the app ships a same-named skill. The app's copy is the injected
// one and stays in Others; both are visible.
func TestCatalogFor_AppAgentKeepsBuiltinOnNameCollision(t *testing.T) {
	ownDir, _, reg := setupRegistry(t)

	writeSkill(t, ownDir, "shared", "---\nname: shared\ndescription: builtin\n---\n")
	appSkills := filepath.Join(model.DataDir, "apps", "todo-app", "skills")
	writeSkill(t, appSkills, "shared", "---\nname: shared\ndescription: app\n---\n")

	model.AddAgent(&model.Agent{ID: "app-agent", Backend: "me", SourceApp: "todo-app"})
	reg.ScanAll()

	cat := reg.CatalogFor("app-agent", "")
	require.Len(t, cat.Builtin, 1, "the built-in must stay visible")
	require.Equal(t, "shared", cat.Builtin[0].Name)
	require.Equal(t, SourceOwnNative, cat.Builtin[0].Source.Kind)

	require.Len(t, cat.Others, 1)
	require.Equal(t, SourceApp, cat.Others[0].Source.Kind)
	require.Equal(t, "todo-app", cat.Others[0].Source.AppID)
}

// TestMarketSkillsAreScanned pins that {DataDir}/skills/market is a scan
// source: market installs write there, and without this step the files exist
// but the page never lists them.
func TestMarketSkillsAreScanned(t *testing.T) {
	_, _, reg := setupRegistry(t)

	marketDir := filepath.Join(MarketSkillsRoot(), "skillssh", "owner", "repo", "demo")
	writeSkill(t, marketDir, "", "---\nname: demo\ndescription: Market skill\n---\nBody")
	reg.ScanAll()

	var found *Skill
	for i := range reg.All() {
		if reg.All()[i].Name == "demo" {
			s := reg.All()[i]
			found = &s
		}
	}
	if found == nil {
		t.Fatal("a skill under {DataDir}/skills/market was not scanned")
	}
	if found.Source.Kind != SourceMarket || found.Source.Kind.String() != "market" {
		t.Fatalf("source kind = %v/%q", found.Source.Kind, found.Source.Kind.String())
	}

	// A user-directory skill of the same name wins the dedup.
	userDir := filepath.Join(model.DataDir, "mine")
	writeSkill(t, userDir, "demo", "---\nname: demo\ndescription: Mine\n---\nMine")
	model.ConfigInstance.Skills.Dirs = []string{userDir}
	reg.ScanAll()
	winners := dedupeWinners(reg.All())
	found = nil
	for i := range winners {
		if winners[i].Name == "demo" {
			found = &winners[i]
		}
	}
	if found == nil || found.Source.Kind != SourceUserDir {
		t.Fatalf("user dir must win the dedup, got %+v", found)
	}

	// InstallSkill calls ScanAll explicitly after writing, so a nested install
	// is visible on the next scan. (EnsureFresh only stamps the market root's
	// immediate children, so a nested o/r/later does NOT change that stamp.)
	writeSkill(t, filepath.Join(MarketSkillsRoot(), "skillssh", "o", "r", "later"), "",
		"---\nname: later\ndescription: L\n---\nL")
	reg.ScanAll()
	names := map[string]bool{}
	for _, s := range reg.All() {
		names[s.Name] = true
	}
	if !names["later"] {
		t.Fatal("a new market install is not listed after a rescan")
	}

	// A whole new SOURCE directory under the market root is an immediate child,
	// which is what the freshness stamp watches.
	prevInterval := freshCheckInterval
	freshCheckInterval = 0
	reg.mu.Lock()
	reg.lastFreshCheck = time.Time{}
	reg.mu.Unlock()
	t.Cleanup(func() { freshCheckInterval = prevInterval })
	writeSkill(t, filepath.Join(MarketSkillsRoot(), "other-source", "x", "SKILL.md"), "",
		"---\nname: from-other-source\ndescription: O\n---\nO")
	reg.EnsureFresh()
	names = map[string]bool{}
	for _, s := range reg.All() {
		names[s.Name] = true
	}
	if !names["from-other-source"] {
		t.Fatal("EnsureFresh did not notice a new source directory under the market root")
	}
}

// 托管技能与别的技能一视同仁：默认勾上（ClawBench 自带），也能取消——不再有
// 「强制生效」的例外。
func TestManagedSkillIsOnByDefaultAndCanBeUnticked(t *testing.T) {
	skills := []Skill{
		{Name: "managed-rule", Source: Source{Kind: SourceUserDir, Label: "self-improve", Managed: true}},
		{Name: "user-rule", Source: Source{Kind: SourceUserDir, Label: "user dir"}},
	}
	// 没写过任何清单：两条都是「主动加的 / ClawBench 自带」→ 都勾上。
	got := filterByAllow(skills, nil, &model.Agent{ID: "a"})
	require.Len(t, got, 2)

	// 取消托管的这条 → 它不注入了。
	off := filterByAllow(skills, nil, &model.Agent{ID: "a", SkillUnpicked: []string{"managed-rule"}})
	require.Len(t, off, 1)
	assert.Equal(t, "user-rule", off[0].Name)
}
