package selfimprove

import (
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

	require.NoError(t, DeleteMemory(ScopeProject, 2, e.ID, DeletedByUser, "", now.Add(time.Hour)))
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

// TestMemoryStore_ReviseAddMergePromote covers design 9.3 for the store's own
// operations. It used to go through the suggestion applier; that path is gone
// (the loop writes as it goes), so the four outcomes are asserted against the
// store directly — which is what the agent's memory_write tool reaches.
func TestMemoryStore_ReviseAddMergePromote(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "产物目录", "输出到 dist/", now), now)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "构建输出", "输出到 dist/", now), now)
	require.NoError(t, err)

	// revise: same subject, new content replaces in place.
	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)
	// add: a new subject appends.
	_, _, err = UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "测试运行", "用 npx vitest", now), now)
	require.NoError(t, err)

	list, err := ListMemory(ScopeProject, 2)
	require.NoError(t, err)
	bySubject := map[string]MemoryEntry{}
	for _, e := range list {
		bySubject[e.Subject] = e
	}
	assert.Equal(t, "输出到 .clawbench-web/", bySubject["产物目录"].Content, "revise replaced the content")
	assert.Equal(t, "用 npx vitest", bySubject["测试运行"].Content, "add appended")

	// promote: write the same thing into the global scope.
	_, _, err = UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "沟通", "先给结论", now), now)
	require.NoError(t, err)
	g, _ := ListLiveMemory(2)
	assert.Len(t, g, 1, "promote wrote the global scope")
}

// TestMemoryStore_ThenInjected pins the other end: what the store holds is what
// the prompt shows.
func TestMemoryStore_ThenInjected(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "端口", "20000 是主服务端口", now), now)
	require.NoError(t, err)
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
	assert.Error(t, DeleteMemory(ScopeGlobal, 0, "x", DeletedByAI, "", now))
	assert.Error(t, RestoreMemory(ScopeGlobal, 0, "x", now))
	_, err = EditMemory(ScopeGlobal, 0, "x", "a", "b", now)
	assert.Error(t, err)
}

func TestArchiveRestoreEdit_MissingEntry(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	assert.Error(t, DeleteMemory(ScopeProject, 2, "nope", DeletedByUser, "", now))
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
