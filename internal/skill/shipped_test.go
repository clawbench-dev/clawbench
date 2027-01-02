package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestExtractShippedSkills_FixedDirAndMigratesOldLayout(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() { SetShippedSkillsDir("") })

	// The previous layout was shipped-skills/<version>/: it must be replaced,
	// not left beside the new tree.
	oldDir := filepath.Join(dataDir, shippedBaseDir, "v0.1.0")
	require.NoError(t, os.MkdirAll(oldDir, 0o755))

	dir, err := ExtractShippedSkills(dataDir, "v1.2.3")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dataDir, shippedBaseDir), dir)
	assert.Equal(t, dir, ShippedSkillsDir())
	assert.NotContains(t, dir, "v1.2.3",
		"the directory name must not carry the version: it lands in every skill's prompt path")

	_, statErr := os.Stat(dir)
	require.NoError(t, statErr, "extracted dir exists")
	_, oldErr := os.Stat(oldDir)
	assert.True(t, os.IsNotExist(oldErr), "the old version subdirectory is gone")

	version, err := os.ReadFile(filepath.Join(dir, shippedVersionFile))
	require.NoError(t, err)
	assert.Equal(t, "v1.2.3", strings.TrimSpace(string(version)))

	// Re-extracting the same version keeps the same path and leaves the tree
	// alone (a restart must not look like a source change to the scanner).
	info, err := os.Stat(dir)
	require.NoError(t, err)
	dir2, err := ExtractShippedSkills(dataDir, "v1.2.3")
	require.NoError(t, err)
	assert.Equal(t, dir, dir2)
	info2, err := os.Stat(dir2)
	require.NoError(t, err)
	assert.Equal(t, info.ModTime(), info2.ModTime())

	// A new version replaces the content in place, still at the same path.
	dir3, err := ExtractShippedSkills(dataDir, "v1.2.4")
	require.NoError(t, err)
	assert.Equal(t, dir, dir3)
	version, err = os.ReadFile(filepath.Join(dir, shippedVersionFile))
	require.NoError(t, err)
	assert.Equal(t, "v1.2.4", strings.TrimSpace(string(version)))
}

func TestSafeShippedVersion_SanitizesPathCharacters(t *testing.T) {
	assert.Equal(t, "feature_x_y", safeShippedVersion("feature/x y"))
	assert.Equal(t, "v1.2.3-abc", safeShippedVersion("v1.2.3-abc"))
	assert.Equal(t, "unknown", safeShippedVersion(""))
}

func TestSourceShipped_RanksLastAndIsDefaultPicked(t *testing.T) {
	shipped := Source{Kind: SourceShipped, Dir: "/shipped"}
	other := Source{Kind: SourceOtherNative, Dir: "/other"}
	app := Source{Kind: SourceApp, AppID: "todo", Dir: "/app"}
	assert.False(t, sourceLess(shipped, other), "shipped loses to every other source")
	assert.False(t, sourceLess(shipped, app))

	s := Skill{Name: "factory", Source: shipped}
	assert.True(t, SkillPicked(s, &model.Agent{ID: "a"}))
	assert.False(t, SkillPicked(s, &model.Agent{ID: "a", SkillUnpicked: []string{"factory"}}))
	assert.True(t, SkillPicked(s, &model.Agent{ID: "a", SkillAllow: []string{"factory"}, SkillUnpicked: []string{"factory"}}),
		"explicit tick wins over untick")
}

// 出厂技能必须真的能被扫描到、并按「ClawBench 自带」默认勾上、去重优先级最低。
// 机制里最容易坏的一段（扫描来源 + 默认勾选 + 优先级）靠这条钉住。
func TestShippedSkills_ScannedAndInjectedByDefault(t *testing.T) {
	_, _, reg := setupRegistry(t)
	t.Cleanup(func() { SetShippedSkillsDir("") })

	shippedDir := filepath.Join(model.DataDir, "shipped-skills", "v1")
	writeSkill(t, shippedDir, "factory-rule", "---\nname: factory-rule\ndescription: factory\n---\nbody")
	SetShippedSkillsDir(shippedDir)
	reg.ScanAll()

	found := reg.AllForProject("")
	var shipped *Skill
	for i := range found {
		if found[i].Name == "factory-rule" {
			shipped = &found[i]
		}
	}
	require.NotNil(t, shipped, "出厂技能必须被扫描到")
	assert.Equal(t, SourceShipped, shipped.Source.Kind)
	assert.Equal(t, "shipped", shipped.Source.Kind.String())

	// 默认勾上（ClawBench 自带），用户取消后就不注入。
	names := func() []string {
		out := make([]string, 0, 2)
		for _, s := range reg.InjectedFor("me") {
			out = append(out, s.Name)
		}
		return out
	}
	assert.Contains(t, names(), "factory-rule", "出厂技能默认勾上")
	unpickSkills(t, "factory-rule")
	assert.NotContains(t, names(), "factory-rule", "取消后不注入")
}

// 同名时用户自己的技能赢（出厂技能排在最后）。
func TestShippedSkills_LoseToUserSkill(t *testing.T) {
	_, _, reg := setupRegistry(t)
	t.Cleanup(func() { SetShippedSkillsDir("") })

	shippedDir := filepath.Join(model.DataDir, "shipped-skills", "v1")
	writeSkill(t, shippedDir, "same", "---\nname: same\ndescription: factory\n---\nbody")
	SetShippedSkillsDir(shippedDir)

	userDir := filepath.Join(model.DataDir, "user")
	writeSkill(t, userDir, "same", "---\nname: same\ndescription: mine\n---\nbody")
	reg.ScanAll()

	got := reg.InjectedFor("me")
	var winner *Skill
	for i := range got {
		if got[i].Name == "same" {
			winner = &got[i]
		}
	}
	require.NotNil(t, winner)
	assert.Equal(t, "mine", winner.Description, "用户自己的同名技能赢")
}

// SkillPicked 的完整判据：显式勾上 > 显式取消 > 按来源默认。
// 这是注入与设置页勾选框共用的唯一判据，两处说法不能不一致。
func TestSkillPicked_ExplicitAndDefaultRules(t *testing.T) {
	agent := &model.Agent{ID: "a"}

	// 显式勾上：即使来源是"扫描发现"（默认不勾）也要勾。
	scanned := Skill{Name: "s", Source: Source{Kind: SourceProject}}
	assert.False(t, SkillPicked(scanned, agent), "扫描发现默认不勾")
	agent.SkillAllow = []string{"s"}
	assert.True(t, SkillPicked(scanned, agent), "显式勾上胜过来源默认")

	// 显式取消：即使来源是"主动加的"（默认勾）也不勾。
	userDir := Skill{Name: "u", Source: Source{Kind: SourceUserDir}}
	assert.True(t, SkillPicked(userDir, agent), "用户目录默认勾上")
	agent.SkillUnpicked = []string{"u"}
	assert.False(t, SkillPicked(userDir, agent), "显式取消胜过来源默认")

	// 两边都写了：勾上优先（与主进程 ServerPicked 同序）。
	agent.SkillAllow = []string{"both"}
	agent.SkillUnpicked = []string{"both"}
	assert.True(t, SkillPicked(Skill{Name: "both"}, agent), "同时出现时按勾上算")

	// 默认表的每一类来源。
	defaults := []struct {
		name string
		s    Skill
		want bool
	}{
		{"managed", Skill{Name: "m", Source: Source{Managed: true}}, true},
		{"shipped", Skill{Name: "m", Source: Source{Kind: SourceShipped}}, true},
		{"app", Skill{Name: "m", Source: Source{Kind: SourceApp}}, true},
		{"userdir", Skill{Name: "m", Source: Source{Kind: SourceUserDir}}, true},
		{"git", Skill{Name: "m", Source: Source{Kind: SourceGit}}, true},
		{"market", Skill{Name: "m", Source: Source{Kind: SourceMarket}}, true},
		{"native-other-agent", Skill{Name: "m", Source: Source{Kind: SourceOtherNative}}, false},
		{"project-worktree", Skill{Name: "m", Source: Source{Kind: SourceProject}}, false},
	}
	for _, tc := range defaults {
		assert.Equal(t, tc.want, SkillPicked(tc.s, agent), tc.name)
	}

	// agent 为 nil 时只看默认表（不 panic）。
	assert.True(t, SkillPicked(Skill{Name: "x", Source: Source{Kind: SourceShipped}}, nil))
	assert.False(t, SkillPicked(Skill{Name: "x", Source: Source{Kind: SourceProject}}, nil))
}

// 名称大小写/空白归一后再查名单：别让「同一个技能换个写法」绕过勾选。
func TestSkillPicked_CanonicalNameMatching(t *testing.T) {
	agent := &model.Agent{ID: "a", SkillUnpicked: []string{"my-skill"}}
	assert.False(t, SkillPicked(Skill{Name: " My-Skill ", Source: Source{Kind: SourceShipped}}, agent))
}

// 出厂技能解包的错误路径：空 dataDir 直接拒；目录建不出来也报错。
func TestExtractShippedSkills_Errors(t *testing.T) {
	t.Cleanup(func() { SetShippedSkillsDir("") })

	_, err := ExtractShippedSkills("", "v1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty data dir")

	// dataDir 本身是个文件：建 shipped-skills 目录必然失败。
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	_, err = ExtractShippedSkills(blocker, "v1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create")

	// 失败时不能把 ShippedSkillsDir 改成坏路径。
	assert.Empty(t, ShippedSkillsDir())
}

// A crash mid-extract leaves a .old backup or a .tmp-shipped-* dir beside the
// real tree. The next extract must clean up after it and still install the
// fixed directory; nothing under the temp name may be served.
func TestExtractShippedSkills_RecoversFromInterruptedExtract(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() { SetShippedSkillsDir("") })

	final := filepath.Join(dataDir, shippedBaseDir)
	require.NoError(t, os.MkdirAll(final, 0o755))
	require.NoError(t, os.MkdirAll(final+".old", 0o755))
	leftover := filepath.Join(dataDir, ".tmp-shipped-123")
	require.NoError(t, os.MkdirAll(leftover, 0o755))

	dir, err := ExtractShippedSkills(dataDir, "v2")
	require.NoError(t, err)
	assert.Equal(t, final, dir)
	assert.Equal(t, final, ShippedSkillsDir())

	_, oldErr := os.Stat(final + ".old")
	assert.True(t, os.IsNotExist(oldErr), "stale backup is removed")
	_, tmpErr := os.Stat(leftover)
	assert.True(t, os.IsNotExist(tmpErr), "stale temp dir is removed")
}

// The fast path (same version already extracted) must clean up leftovers too.
//
// It returns before touching the tree — that is what keeps a restart from
// changing the tree's mtime — but a run killed AFTER the swap left a
// shipped-skills.old copy beside a perfectly good tree, and one killed DURING
// staging left a .tmp-shipped-* dir. Returning early on the fast path left both
// there forever, which is exactly the crash-loop pile-up the cleanup exists to
// prevent.
func TestExtractShippedSkills_FastPathStillCleansLeftovers(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() { SetShippedSkillsDir("") })

	// First run: a good tree at the fixed path.
	final, err := ExtractShippedSkills(dataDir, "v2")
	require.NoError(t, err)

	// Simulate leftovers from an interrupted run of the SAME version.
	require.NoError(t, os.MkdirAll(final+".old", 0o755))
	leftover := filepath.Join(dataDir, ".tmp-shipped-999")
	require.NoError(t, os.MkdirAll(leftover, 0o755))

	dir, err := ExtractShippedSkills(dataDir, "v2")
	require.NoError(t, err)
	assert.Equal(t, final, dir)

	_, oldErr := os.Stat(final + ".old")
	assert.True(t, os.IsNotExist(oldErr), "the fast path must still drop a stale backup")
	_, tmpErr := os.Stat(leftover)
	assert.True(t, os.IsNotExist(tmpErr), "the fast path must still drop a stale staging dir")
}

// 嵌在二进制里的出厂技能必须能被解包、扫描成合法技能（name 等于目录名、
// description 非空）。出厂技能是二进制内嵌的，没有别的测试会在它写坏时报错：
// 写坏的症状是"设置页里看不到它"，而不是任何一条测试变红。
func TestEmbeddedShippedSkillsAreScannable(t *testing.T) {
	t.Cleanup(func() { SetShippedSkillsDir("") })

	dir, err := ExtractShippedSkills(t.TempDir(), "v1")
	require.NoError(t, err)

	skills := ScanDir(dir, Source{Kind: SourceShipped, Dir: dir})
	byName := make(map[string]Skill, len(skills))
	for _, s := range skills {
		assert.False(t, s.NameMismatch, "%s: frontmatter name must equal its directory name", s.Name)
		assert.NotEmpty(t, s.Description, "%s: description is required", s.Name)
		byName[s.Name] = s
	}
	for _, want := range []string{"workflow-authoring", "hosted-app-authoring", "usage-monitor-authoring"} {
		_, ok := byName[want]
		assert.True(t, ok, "embedded shipped skills must include %s; got %v", want, byName)
	}
}
