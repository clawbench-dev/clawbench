package selfimprove

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func memEntry(scope Scope, pid int64, kind MemoryKind, subject, content string, at time.Time) MemoryEntry {
	return MemoryEntry{
		Scope: scope, ProjectID: pid, Kind: kind, Subject: subject, Content: content,
		Confidence: ConfidenceFact, Status: MemoryApplied,
		Sources:   []MemorySource{{SessionID: "s", MessageID: 1, Quote: "q"}},
		CreatedAt: at,
	}
}

func TestUpsertMemory_SameSubjectReplacesDifferentAppends(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	e1, replaced, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 dist/", now), now)
	require.NoError(t, err)
	assert.Nil(t, replaced)
	assert.Equal(t, 1, e1.Version)

	e2, replaced, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now.Add(time.Hour)), now.Add(time.Hour))
	require.NoError(t, err)
	require.NotNil(t, replaced)
	assert.Equal(t, "输出到 dist/", replaced.Content)
	assert.Equal(t, e1.ID, e2.ID, "same subject keeps the id")
	assert.Equal(t, 2, e2.Version)

	_, _, err = UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "测试运行", "用 npx vitest", now), now)
	require.NoError(t, err)

	list, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	assert.Len(t, list, 2, "different subject appends")
	assert.Len(t, e2.Sources, 2, "replacement keeps prior sources")
}

func TestUpsertMemory_RequiresSourceAndFields(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(MemoryEntry{Scope: ScopeProject, ProjectID: 1, Subject: "x", Content: "y"}, now)
	assert.Error(t, err)
	_, _, err = UpsertMemory(MemoryEntry{Scope: ScopeProject, ProjectID: 1, Content: "y", Sources: []MemorySource{{SessionID: "s"}}}, now)
	assert.Error(t, err)
}

func TestUpsertMemory_AtomicFileAndMarkdownMirror(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 5, MemoryPreference, "沟通偏好", "先给结论", now), now)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "端口", "20000 是主服务端口", now), now)
	require.NoError(t, err)

	dir := filepath.Join(model.DataDir, "self-improve", "memory")
	for _, name := range []string{"p5.json", "global.json", "p5.md", "global.md"} {
		_, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err, name)
	}
	md, err := os.ReadFile(filepath.Join(dir, "global.md"))
	require.NoError(t, err)
	assert.Contains(t, string(md), "20000 是主服务端口")

	// The JSON parses as a plain array: no half-written file remains.
	raw, err := os.ReadFile(filepath.Join(dir, "p5.json"))
	require.NoError(t, err)
	var parsed []MemoryEntry
	require.NoError(t, json.Unmarshal(raw, &parsed))
	assert.Len(t, parsed, 1)
	_, err = os.Stat(filepath.Join(dir, "p5.json.tmp"))
	assert.True(t, os.IsNotExist(err), "temp file is renamed, not left behind")
}

func TestRenderMemorySection_OrderCapAndScopes(t *testing.T) {
	base := nowFixture()
	global := []MemoryEntry{
		memEntry(ScopeGlobal, 0, MemoryEnvironment, "环境", "环境一条", base),
		memEntry(ScopeGlobal, 0, MemoryFact, "事实", "事实一条", base),
		memEntry(ScopeGlobal, 0, MemoryPreference, "偏好", "偏好一条", base),
	}
	project := []MemoryEntry{memEntry(ScopeProject, 2, MemoryFact, "项目事实", "项目一条", base)}

	got := RenderMemorySection(global, project, 1500)
	assert.Contains(t, got, "## 已确认的记忆（直接遵守）")
	assert.Contains(t, got, "### 全局")
	assert.Contains(t, got, "### 本项目")
	gi := strings.Index(got, "偏好一条")
	fi := strings.Index(got, "事实一条")
	ei := strings.Index(got, "环境一条")
	assert.True(t, gi >= 0 && gi < fi && fi < ei, "preference > fact > environment")
	assert.Contains(t, got, "[偏好] 偏好一条")
}

func TestRenderMemorySection_DropsWholeLinesAtLimit(t *testing.T) {
	base := nowFixture()
	long := strings.Repeat("长", 60)
	entries := []MemoryEntry{
		memEntry(ScopeProject, 2, MemoryPreference, "偏好1", "偏好甲"+long, base),
		memEntry(ScopeProject, 2, MemoryFact, "事实1", "事实甲"+long, base),
		memEntry(ScopeProject, 2, MemoryFact, "事实2", "事实乙"+long, base),
	}
	// Room for roughly two lines.
	got := RenderMemorySection(nil, entries, 160)
	assert.NotEmpty(t, got)
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "- [") {
			assert.True(t, strings.HasSuffix(line, strings.Repeat("长", 60)), "every kept line is whole")
		}
	}
	assert.Contains(t, got, "偏好甲", "preferences are the last to be dropped")
	assert.NotContains(t, got, "事实乙", "the weakest fact goes first")
}

func TestRenderMemorySection_PreferenceDroppedWholeLast(t *testing.T) {
	base := nowFixture()
	entries := []MemoryEntry{memEntry(ScopeProject, 2, MemoryPreference, "p", strings.Repeat("字", 500), base)}
	got := RenderMemorySection(nil, entries, 50)
	assert.Empty(t, got, "a single over-long line is dropped whole, never cut in half")
}

func TestRenderMemorySection_SkipsNonLive(t *testing.T) {
	base := nowFixture()
	now := base
	// memEntry leaves Status empty; mark the live one applied so the filter
	// decision rests on merged/archived/pending alone.
	merged := memEntry(ScopeProject, 2, MemoryFact, "合并了", "不该出现", base)
	merged.Status = MemoryApplied
	merged.MergedInto = "x"
	archived := memEntry(ScopeProject, 2, MemoryFact, "归档了", "不该出现", base)
	archived.Status = MemoryApplied
	archived.ArchivedAt = &now
	pending := memEntry(ScopeProject, 2, MemoryFact, "待审", "不该出现", base)
	pending.Status = MemoryPending
	live := memEntry(ScopeProject, 2, MemoryFact, "在用的", "该出现", base)
	live.Status = MemoryApplied
	got := RenderMemorySection(nil, []MemoryEntry{merged, archived, pending, live}, 1500)
	assert.Contains(t, got, "该出现")
	assert.NotContains(t, got, "不该出现")
}

func TestListLiveMemory_SplitsScopes(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "g", "全局的", now), now)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeProject, 4, MemoryFact, "p", "项目4的", now), now)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeProject, 9, MemoryFact, "q", "项目9的", now), now)
	require.NoError(t, err)

	g, p := ListLiveMemory(4)
	require.Len(t, g, 1)
	require.Len(t, p, 1)
	assert.Equal(t, "项目4的", p[0].Content)
}

func TestArchiveRestoreAndEdit(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	e, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "端口", "20000", now), now)
	require.NoError(t, err)

	require.NoError(t, ArchiveMemory(ScopeProject, 2, e.ID, now.Add(time.Hour)))
	g, p := ListLiveMemory(2)
	assert.Empty(t, g)
	assert.Empty(t, p, "archived entry is out of injection")

	require.NoError(t, RestoreMemory(ScopeProject, 2, e.ID, now.Add(2*time.Hour)))
	_, p = ListLiveMemory(2)
	require.Len(t, p, 1)

	edited, err := EditMemory(ScopeProject, 2, e.ID, "主端口", "30000", now.Add(3*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, edited.Version)
	assert.Equal(t, "30000", edited.Content)

	versions := ListMemoryVersions(ScopeProject, 2)
	require.NotEmpty(t, versions)
}

func TestRevertMemoryScope_WholeScopeSnapshot(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "a", "第一版", now), now)
	require.NoError(t, err)
	// Snapshots are taken after the write: the first one holds 第一版.
	versions := ListMemoryVersions(ScopeProject, 2)
	require.Len(t, versions, 1)
	first := versions[0]

	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "a", "第二版", now.Add(time.Hour)), now.Add(time.Hour))
	require.NoError(t, err)

	require.NoError(t, RevertMemoryScope(ScopeProject, 2, first.ID, now.Add(2*time.Hour)))
	list, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "第一版", list[0].Content)
}

func TestMergeMemory(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	a, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "产物目录", "输出到 dist/", now), now)
	require.NoError(t, err)
	b, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "构建输出位置", "输出到 dist/", now), now)
	require.NoError(t, err)

	require.NoError(t, MergeMemory(ScopeProject, 2, a.ID, []string{b.ID}, now))
	_, p := ListLiveMemory(2)
	require.Len(t, p, 1)
	assert.Equal(t, a.ID, p[0].ID)
	assert.Error(t, MergeMemory(ScopeProject, 2, "missing", []string{b.ID}, now))
}

func TestWeakestMemory(t *testing.T) {
	base := nowFixture()
	old := base.AddDate(0, 0, -200)
	recent := base.AddDate(0, 0, -1)
	weak := memEntry(ScopeProject, 2, MemoryFact, "弱", "最久没确认", old)
	weak.ConfirmedCount = 0
	weak.LastConfirmedAt = &old
	strong := memEntry(ScopeProject, 2, MemoryFact, "强", "刚确认", recent)
	strong.ConfirmedCount = 5
	strong.LastConfirmedAt = &recent
	pref := memEntry(ScopeProject, 2, MemoryPreference, "偏好", "偏好最不该丢", old)
	pref.ConfirmedCount = 0
	pref.LastConfirmedAt = &old

	// liveOnly filters by status; a bare struct is "pending" and would be
	// ignored, so mark them applied.
	for _, e := range []*MemoryEntry{&strong, &pref, &weak} {
		e.Status = MemoryApplied
	}
	got, ok := WeakestMemory([]MemoryEntry{strong, pref, weak})
	require.True(t, ok)
	assert.Equal(t, "弱", got.Subject, "oldest confirmation, fewest confirmations, non-preference first")
	_, ok = WeakestMemory(nil)
	assert.False(t, ok)
}

func TestStaleMarking(t *testing.T) {
	base := nowFixture()
	e := memEntry(ScopeProject, 2, MemoryFact, "x", "y", base.AddDate(0, 0, -91))
	assert.True(t, e.StaleBefore(base.AddDate(0, 0, -staleDays)))
	e.ConfirmedCount = 1
	at := base
	e.LastConfirmedAt = &at
	assert.False(t, e.StaleBefore(base.AddDate(0, 0, -staleDays)))

	c := CountMemory(ScopeProject, 2, base.AddDate(0, 0, -staleDays))
	_ = c
}

func TestConfirmMemory_MetadataOnly(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	e, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "端口", "20000", now), now)
	require.NoError(t, err)

	src := MemorySource{SessionID: "later", MessageID: 42, Quote: "还是 20000"}
	require.NoError(t, ConfirmMemory(ScopeProject, 2, e.ID, src, now.Add(time.Hour)))
	require.NoError(t, ConfirmMemory(ScopeProject, 2, e.ID, src, now.Add(2*time.Hour)))

	list, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "20000", list[0].Content)
	assert.Equal(t, 1, list[0].Version, "content did not change")
	assert.Equal(t, 2, list[0].ConfirmedCount)
	require.NotNil(t, list[0].LastConfirmedAt)
	assert.Len(t, list[0].Sources, 2, "the same message is not recorded twice")
}

func TestCheckup_HintsOnly(t *testing.T) {
	useTempDataDir(t)
	base := nowFixture()
	old := base.AddDate(0, 0, -120)
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "旧事", "很久没确认", old), old)
	require.NoError(t, err)
	// Same subject in two project scopes -> promotion hint.
	_, _, err = UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "共用", "两个项目都有", base), base)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeProject, 4, MemoryFact, "共用", "两个项目都有", base), base)
	require.NoError(t, err)

	origPromote := model.ConfigInstance.SelfImprove.AllowPromoteGlobal
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.AllowPromoteGlobal = origPromote })
	model.ConfigInstance.SelfImprove.AllowPromoteGlobal = true

	before, _ := ListMemory(ScopeProject, 2)
	rep := RunCheckup(2, memoryProjectIDs(), base)
	assert.Contains(t, rep.Stale, rep.Stale[0])
	found := false
	for _, s := range rep.Stale {
		if s.Subject == "旧事" {
			found = true
		}
	}
	assert.True(t, found, "120 days without confirmation is stale")
	found = false
	for _, p := range rep.PromoteHints {
		if p.Subject == "共用" && len(p.ProjectIDs) == 2 {
			found = true
		}
	}
	assert.True(t, found, "same subject confirmed in two projects is a promotion hint")

	after, _ := ListMemory(ScopeProject, 2)
	assert.Equal(t, len(before), len(after), "checkup changes nothing")
	assert.Equal(t, before[0].Content, after[0].Content)
}

func TestUpsertMemory_CapacityIsAHardStop(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.SelfImprove.MemoryMaxEntries
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.MemoryMaxEntries = orig })
	model.ConfigInstance.SelfImprove.MemoryMaxEntries = 1

	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "一", "第一条", now), now)
	require.NoError(t, err)
	// Replacing the existing subject is still allowed at capacity.
	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "一", "改过的第一条", now), now)
	require.NoError(t, err)

	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "二", "第二条", now), now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "记忆已满")
	assert.Contains(t, err.Error(), "一", "the error names the entry to archive")
}

func TestCheckupDue(t *testing.T) {
	useTempDataDir(t)
	orig := model.ConfigInstance.SelfImprove.MemoryCheckupDays
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.MemoryCheckupDays = orig })
	model.ConfigInstance.SelfImprove.MemoryCheckupDays = 7

	now := nowFixture()
	assert.True(t, CheckupDue(now), "never run -> due")
	_, err := RunAndSaveCheckup(0, now)
	require.NoError(t, err)
	assert.False(t, CheckupDue(now.AddDate(0, 0, 6)))
	assert.True(t, CheckupDue(now.AddDate(0, 0, 7)))
}

func TestRedactMemoryText(t *testing.T) {
	cases := map[string]bool{
		"API key 是 sk-abcdefgh12345678":   true,
		"用 Bearer abcdefghijkl 调用":        true,
		"password= hunter2":               true,
		"-----BEGIN RSA PRIVATE KEY-----": true,
		"手机号 13800138000":                 true,
		"主服务端口 20000":                     false,
		"产物输出到 .clawbench-web/":           false,
	}
	for text, wantHit := range cases {
		_, hit := RedactMemoryText(text)
		assert.Equal(t, wantHit, hit, text)
	}
}

func TestMemoryIDShape(t *testing.T) {
	id := NewMemoryID(nowFixture())
	assert.Regexp(t, `^mem-20261214-[0-9a-f]{4}$`, id)
	assert.NotEqual(t, id, NewMemoryID(nowFixture().Add(time.Nanosecond)))
}

func TestProgressRoundtrip(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	p := SessionProgress{SessionID: "sess-1", ProjectID: 3, LastMessageID: 88, Messages: 10, Proposed: 2, Memory: 1, Skills: 1, OK: true, Processed: now}
	require.NoError(t, SaveProgress(p))
	got, ok, err := LoadProgress("sess-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, p.LastMessageID, got.LastMessageID)
	assert.Equal(t, 2, got.Proposed)

	_, ok, err = LoadProgress("nope")
	require.NoError(t, err)
	assert.False(t, ok)

	all := ListProgress()
	require.Len(t, all, 1)
}

func TestPruneOrphanProgress(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	require.NoError(t, SaveProgress(SessionProgress{SessionID: "gone", OK: true, Processed: now}))
	require.NoError(t, SaveProgress(SessionProgress{SessionID: "live", OK: true, Processed: now}))
	// Age both files past the cutoff.
	dir := processedDir()
	for _, id := range []string{"gone", "live"} {
		path := filepath.Join(dir, id+".json")
		old := time.Now().AddDate(0, 0, -100)
		require.NoError(t, os.Chtimes(path, old, old))
	}
	removed := PruneOrphanProgress(map[string]bool{"live": true}, time.Now().AddDate(0, 0, -90))
	assert.Equal(t, 1, removed)
	_, ok, _ := LoadProgress("gone")
	assert.False(t, ok)
	_, ok, _ = LoadProgress("live")
	assert.True(t, ok)
}

// TestApplyMemory_SuggestionsByAction covers design 9.3 for each action the
// applier can see: add, revise, merge and promote.
func TestApplyMemory_SuggestionsByAction(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	existing, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "产物目录", "输出到 dist/", now), now)
	require.NoError(t, err)
	second, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "构建输出", "输出到 dist/", now), now)
	require.NoError(t, err)

	src := &MemorySource{SessionID: "s9", MessageID: 7, Quote: "改到 .clawbench-web"}
	mk := func(id string, action SuggestionAction, subject, content string) Suggestion {
		return Suggestion{
			ID: id, ProjectID: 2, Scope: ScopeProject, Type: SuggestionMemory, Action: action,
			Memory:       &MemoryProposal{Kind: MemoryFact, Subject: subject, Content: content},
			MemorySource: src, Confidence: ConfidenceFact, Status: StatusAgreed, CreatedAt: now,
		}
	}
	revise := mk("rev-1", SuggestionAction(memRevise), "产物目录", "输出到 .clawbench-web/")
	revise.MemoryID = existing.ID
	add := mk("add-1", SuggestionAction(memAdd), "测试运行", "用 npx vitest")
	merge := mk("merge-1", SuggestionAction(memMerge), "产物目录", "输出到 .clawbench-web/")
	merge.MemoryKeep, merge.MemoryDrop = existing.ID, []string{second.ID}
	promote := mk("pro-1", SuggestionAction(memPromote), "沟通", "先给结论")
	promote.Scope = ScopeGlobal
	for _, sg := range []Suggestion{revise, add, merge, promote} {
		require.NoError(t, SaveSuggestion(sg))
	}

	n, failed := ApplyAgreed(context.Background(), 2)
	assert.Empty(t, failed)
	assert.Equal(t, 4, n)

	list, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	bySubject := map[string]MemoryEntry{}
	for _, e := range list {
		bySubject[e.Subject] = e
	}
	assert.Equal(t, "输出到 .clawbench-web/", bySubject["产物目录"].Content, "revise replaced the content")
	assert.Equal(t, "用 npx vitest", bySubject["测试运行"].Content, "add appended")
	assert.Equal(t, existing.ID, bySubject["构建输出"].MergedInto, "merge folded the loser in")
	_, p := ListLiveMemory(2)
	assert.Len(t, p, 2, "merged entry is out of injection")
	g, _ := ListLiveMemory(2)
	assert.Len(t, g, 1, "promote wrote the global scope")

	// Each suggestion is now applied, so a second apply is a no-op instead of
	// re-writing the same entries.
	n, _ = ApplyAgreed(context.Background(), 2)
	assert.Equal(t, 0, n)
}

func TestApplyMemory_RequiresSource(t *testing.T) {
	useTempDataDir(t)
	sg := Suggestion{
		ID: "x", ProjectID: 2, Scope: ScopeProject, Type: SuggestionMemory, Action: SuggestionAction(memAdd),
		Memory: &MemoryProposal{Kind: MemoryFact, Subject: "s", Content: "c"}, Status: StatusAgreed,
	}
	require.NoError(t, SaveSuggestion(sg))
	_, failed := ApplyAgreed(context.Background(), 2)
	require.Len(t, failed, 1)
	got, ok, err := GetSuggestion("x")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, StatusAgreed, got.Status, "a failed write stays agreed and explains why")
	assert.NotEmpty(t, got.Error)
}

func TestApplyMemory_ThenInjected(t *testing.T) {
	useTempDataDir(t)
	sg := Suggestion{
		ID: "m1", ProjectID: 2, Scope: ScopeProject, Type: SuggestionMemory, Action: SuggestionAction(memAdd),
		Memory:       &MemoryProposal{Kind: MemoryFact, Subject: "端口", Content: "20000 是主服务端口"},
		MemorySource: &MemorySource{SessionID: "s", MessageID: 3, Quote: "20000"}, Confidence: ConfidenceFact, Status: StatusAgreed,
	}
	require.NoError(t, SaveSuggestion(sg))
	_, failed := ApplyAgreed(context.Background(), 2)
	require.Empty(t, failed)
	g, p := ListLiveMemory(2)
	assert.Empty(t, g)
	section := RenderMemorySection(g, p, 1500)
	assert.Contains(t, section, "20000 是主服务端口")
}

func TestMemoryFiles_ErrorPaths(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	// project memory needs a project id
	_, err := ListMemory(ScopeProject, 0)
	assert.Error(t, err)
	_, err = memoryFile(ScopeProject, 0)
	assert.Error(t, err)

	// no data dir -> writes fail loudly instead of landing in the CWD
	orig := model.DataDir
	model.DataDir = ""
	t.Cleanup(func() { model.DataDir = orig })
	_, err = ListMemory(ScopeGlobal, 0)
	assert.Error(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "a", "b", now), now)
	assert.Error(t, err)
	assert.Error(t, ArchiveMemory(ScopeGlobal, 0, "x", now))
	assert.Error(t, RestoreMemory(ScopeGlobal, 0, "x", now))
	_, err = EditMemory(ScopeGlobal, 0, "x", "a", "b", now)
	assert.Error(t, err)
	assert.Error(t, MergeMemory(ScopeGlobal, 0, "a", []string{"b"}, now))
}

func TestArchiveRestoreEdit_MissingEntry(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	assert.Error(t, ArchiveMemory(ScopeProject, 2, "nope", now))
	assert.Error(t, RestoreMemory(ScopeProject, 2, "nope", now))
	_, err := EditMemory(ScopeProject, 2, "nope", "s", "c", now)
	assert.Error(t, err)
	_, err = EditMemory(ScopeProject, 2, "nope", " ", "c", now)
	assert.Error(t, err)

	e, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "s", "c", now), now)
	require.NoError(t, err)
	_, err = EditMemory(ScopeProject, 2, e.ID, "", "", now)
	assert.Error(t, err)
}

func TestMemoryHistory_InvalidVersion(t *testing.T) {
	useTempDataDir(t)
	_, err := ReadMemoryVersion(ScopeProject, 2, "")
	assert.Error(t, err)
	_, err = ReadMemoryVersion(ScopeProject, 2, "../x")
	assert.Error(t, err)
	_, err = ReadMemoryVersion(ScopeProject, 0, "x")
	assert.Error(t, err)
	_, err = ReadMemoryVersion(ScopeProject, 2, "missing")
	assert.Error(t, err)
	assert.Empty(t, ListMemoryVersions(ScopeProject, 0))
}

func TestLoadCheckupState_Corrupt(t *testing.T) {
	dir := useTempDataDir(t)
	st := LoadCheckupState()
	assert.Nil(t, st.At)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "self-improve", "memory-health.json"), []byte("{broken"), 0o644))
	st = LoadCheckupState()
	assert.Nil(t, st.At, "a corrupt file reads as never, not a crash")
}

func TestProgressListOrderAndInvalidID(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	require.NoError(t, SaveProgress(SessionProgress{SessionID: "old", OK: true, Processed: now.Add(-time.Hour)}))
	require.NoError(t, SaveProgress(SessionProgress{SessionID: "new", OK: true, Processed: now}))
	all := ListProgress()
	require.Len(t, all, 2)
	assert.Equal(t, "new", all[0].SessionID)
	assert.Error(t, SaveProgress(SessionProgress{SessionID: "../x"}))
	_, _, err := LoadProgress("../x")
	assert.Error(t, err)
}

func TestDecideMemory_Pure(t *testing.T) {
	existing := []MemoryEntry{{
		ID: "m1", Scope: ScopeProject, Kind: MemoryFact, Subject: "端口", Content: "20000",
		Status: MemoryApplied,
	}}
	// Same subject, same content -> confirm.
	d := DecideMemory(candidateMemory{Scope: "project", Kind: "fact", Subject: "端口", Content: "20000。"}, existing)
	assert.Equal(t, memConfirm, d.outcome)
	assert.Equal(t, "m1", d.entry.ID)
	// Same subject, different content -> revise.
	d = DecideMemory(candidateMemory{Scope: "project", Kind: "fact", Subject: "端口", Content: "8080"}, existing)
	assert.Equal(t, memRevise, d.outcome)
	// New subject -> add, with the kind defaulted when unknown.
	d = DecideMemory(candidateMemory{Scope: "project", Kind: "bogus", Subject: "测试", Content: "用 go test"}, existing)
	assert.Equal(t, memAdd, d.outcome)
	assert.Equal(t, MemoryFact, d.entry.Kind)
}
