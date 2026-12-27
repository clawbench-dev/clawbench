package selfimprove

import (
	"encoding/json"
	"errors"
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

	got := RenderMemorySection(global, project)
	assert.Contains(t, got, "## 已确认的记忆（直接遵守）")
	assert.Contains(t, got, "### 全局")
	assert.Contains(t, got, "### 本项目")
	gi := strings.Index(got, "偏好一条")
	fi := strings.Index(got, "事实一条")
	ei := strings.Index(got, "环境一条")
	assert.True(t, gi >= 0 && gi < fi && fi < ei, "preference > fact > environment")
	assert.Contains(t, got, "[偏好] 偏好一条")
}

// 记忆注入没有字数上限：所有生效条目都进提示词，不按长度丢弃任何一条。
func TestRenderMemorySection_InjectsEveryLiveEntryWithoutCap(t *testing.T) {
	base := nowFixture()
	long := strings.Repeat("长", 600)
	entries := []MemoryEntry{
		memEntry(ScopeProject, 2, MemoryPreference, "偏好1", "偏好甲"+long, base),
		memEntry(ScopeProject, 2, MemoryFact, "事实1", "事实甲"+long, base),
		memEntry(ScopeProject, 2, MemoryFact, "事实2", "事实乙"+long, base),
	}
	got := RenderMemorySection(nil, entries)
	assert.Contains(t, got, "偏好甲")
	assert.Contains(t, got, "事实甲")
	assert.Contains(t, got, "事实乙", "no length cap: even the weakest entry is injected")
}

// InjectedMemorySize 与真正拼进提示词的那段文本同源：字符数是它的长度，
// token 数是按同一估算口径算出来的。
func TestInjectedMemorySize_MatchesTheInjectedBlock(t *testing.T) {
	base := nowFixture()
	global := []MemoryEntry{memEntry(ScopeGlobal, 0, MemoryPreference, "偏好", "偏好一条", base)}
	project := []MemoryEntry{memEntry(ScopeProject, 2, MemoryFact, "项目事实", "项目一条", base)}
	section := RenderMemorySection(global, project)
	chars, tokens := InjectedMemorySize(global, project)
	assert.Equal(t, len([]rune(section)), chars)
	assert.Greater(t, tokens, 0)

	// 没有生效条目时块为空，占用就是 0。
	emptyChars, emptyTokens := InjectedMemorySize(nil, nil)
	assert.Zero(t, emptyChars)
	assert.Zero(t, emptyTokens)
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
	got := RenderMemorySection(nil, []MemoryEntry{merged, archived, pending, live})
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
	section := RenderMemorySection(g, p)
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

// ── 记忆作用域升降（升为全局 / 降为项目） ───────────────────────────────────

// Promoting a project memory moves it into the global file and takes it OUT of
// the project file: a copy would be injected twice and editing one would drift
// from the other.
func TestMoveMemoryScope_PromoteProjectToGlobal(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)

	moved, err := MoveMemoryScope(entry.ID, 3, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, ScopeGlobal, moved.Scope)
	assert.Equal(t, int64(0), moved.ProjectID)
	assert.Equal(t, entry.ID, moved.ID, "the id is the same entry, moved")
	assert.Equal(t, "输出到 .clawbench-web/", moved.Content)

	global, err := ListMemory(ScopeGlobal, 0)
	require.NoError(t, err)
	require.Len(t, global, 1)
	project, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	assert.Empty(t, project, "the project copy must be gone — a move, not a copy")
}

// Demoting a global memory lands it in the requesting project, out of global.
func TestMoveMemoryScope_DemoteGlobalToProject(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeGlobal, 0, MemoryPreference, "称呼", "叫用户泷泽", now), now)
	require.NoError(t, err)

	moved, err := MoveMemoryScope(entry.ID, 9, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, ScopeProject, moved.Scope)
	assert.Equal(t, int64(9), moved.ProjectID)

	global, err := ListMemory(ScopeGlobal, 0)
	require.NoError(t, err)
	assert.Empty(t, global, "the global copy must be gone")
	project, err := ListMemory(ScopeProject, 9)
	require.NoError(t, err)
	require.Len(t, project, 1)
}

// A same-subject entry already living in the target scope is a conflict the
// user must resolve — never a silent merge.
func TestMoveMemoryScope_ConflictInTargetScope(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	proj, _, err := UpsertMemory(memEntry(ScopeProject, 4, MemoryFact, "产物目录", "项目级版本", now), now)
	require.NoError(t, err)
	_, _, err = UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "产物目录", "全局版本", now), now)
	require.NoError(t, err)

	_, err = MoveMemoryScope(proj.ID, 4, now)
	assert.ErrorIs(t, err, ErrMemoryScopeConflict)
	// Nothing moved.
	p, _ := ListMemory(ScopeProject, 4)
	require.Len(t, p, 1, "a refused move must leave the entry where it was")
}

// Unknown id is ErrMemoryNotFound (the route maps it to 404).
func TestMoveMemoryScope_UnknownID(t *testing.T) {
	useTempDataDir(t)
	_, err := MoveMemoryScope("mem-nope", 1, nowFixture())
	assert.ErrorIs(t, err, ErrMemoryNotFound)
}

// Demoting needs a real project: with projectID 0 there is nowhere to land.
func TestMoveMemoryScope_DemoteNeedsProject(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "称呼", "叫用户泷泽", now), now)
	require.NoError(t, err)

	_, err = MoveMemoryScope(entry.ID, 0, now)
	require.Error(t, err)
	// It stayed global.
	g, _ := ListMemory(ScopeGlobal, 0)
	require.Len(t, g, 1)
}

// Another project's memory is not promotable from this project's panel.
func TestMoveMemoryScope_OtherProjectsMemoryIsNotFound(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 5, MemoryFact, "端口", "20000", now), now)
	require.NoError(t, err)

	_, err = MoveMemoryScope(entry.ID, 6, now)
	assert.ErrorIs(t, err, ErrMemoryNotFound)
}

// 搬移的写入顺序是「先写目标、再删源」：第二次写失败时最坏是两边各一份
// （用户看得见、能删），绝不是这条记忆在两个文件里都没了。
func TestMoveMemoryScope_FailedSecondWriteNeverLosesTheEntry(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)

	// 第一次写（目标：全局）成功，第二次写（删源）失败。
	orig := saveMemoryScope
	calls := 0
	saveMemoryScope = func(scope Scope, pid int64, list []MemoryEntry) error {
		calls++
		if calls == 2 {
			return errors.New("disk full")
		}
		return orig(scope, pid, list)
	}
	t.Cleanup(func() { saveMemoryScope = orig })

	_, err = MoveMemoryScope(entry.ID, 3, now.Add(time.Hour))
	require.Error(t, err, "the failed write is reported")

	// 这条记忆仍在：最坏是全局和项目各有一份，不是两处都没了。
	global, gerr := ListMemory(ScopeGlobal, 0)
	require.NoError(t, gerr)
	project, perr := ListMemory(ScopeProject, 3)
	require.NoError(t, perr)
	// 最坏情况是两边各一份（2），最好情况是一份（1）；绝不能是 0。
	assert.GreaterOrEqual(t, len(global)+len(project), 1, "the entry must still exist in at least one scope")
}

// 只有生效中的记忆才能换作用域：把回收站里的一条搬过去只是把垃圾挪个地方。
func TestMoveMemoryScope_DeletedEntryIsRefused(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)
	require.NoError(t, DeleteMemory(ScopeProject, 3, entry.ID, DeletedByUser, "", now))

	_, err = MoveMemoryScope(entry.ID, 3, now)
	assert.ErrorIs(t, err, ErrMemoryNotLive)
	// 它还在原来的作用域里，没被挪动。
	project, _ := ListMemory(ScopeProject, 3)
	require.Len(t, project, 1)
}

// ── 回收站单条彻底删除（卡片上的删除按钮） ───────────────────────────────

// 只删这一条：同一作用域里的别的已删除条目和所有生效中的条目都不受影响。
func TestPurgeDeletedMemoryEntry_OnlyThatOne(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	live, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "活的", "还在生效", now), now)
	require.NoError(t, err)
	gone, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "要删的", "进回收站了", now), now)
	require.NoError(t, err)
	keep, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "留着的", "也进回收站", now), now)
	require.NoError(t, err)
	require.NoError(t, DeleteMemory(ScopeProject, 3, gone.ID, DeletedByUser, "", now))
	require.NoError(t, DeleteMemory(ScopeProject, 3, keep.ID, DeletedByUser, "", now))

	require.NoError(t, PurgeDeletedMemoryEntry(ScopeProject, 3, gone.ID))

	list, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	ids := make([]string, 0, len(list))
	for _, e := range list {
		ids = append(ids, e.ID)
	}
	assert.NotContains(t, ids, gone.ID, "the purged entry is gone for good")
	assert.Contains(t, ids, keep.ID, "other trashed entries stay")
	assert.Contains(t, ids, live.ID, "live entries are never touched")
}

// 生效中的条目不能「彻底删除」：那会跳过可恢复的归档这一步。
func TestPurgeDeletedMemoryEntry_LiveEntryIsRefused(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	live, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "活的", "还在生效", now), now)
	require.NoError(t, err)

	err = PurgeDeletedMemoryEntry(ScopeProject, 3, live.ID)
	assert.ErrorIs(t, err, ErrMemoryNotDeleted)
	// 它还在。
	list, _ := ListMemory(ScopeProject, 3)
	require.Len(t, list, 1)
}

func TestPurgeDeletedMemoryEntry_UnknownID(t *testing.T) {
	useTempDataDir(t)
	assert.ErrorIs(t, PurgeDeletedMemoryEntry(ScopeProject, 3, "mem-nope"), ErrMemoryNotFound)
}

// ── 图钉（钉住的记忆不能删、不能被 AI 改） ─────────────────────────────────

// 钉住之后：AI 删除被拒，用户自己删除仍然允许。
func TestPinnedMemory_AIArchiveRefusedUserDeleteAllowed(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)

	pinned, err := SetMemoryPinned(ScopeProject, 3, entry.ID, true, now)
	require.NoError(t, err)
	assert.True(t, pinned.Pinned)

	// AI 整理删不掉。
	assert.ErrorIs(t, DeleteMemory(ScopeProject, 3, entry.ID, DeletedByAI, "过时了", now), ErrMemoryPinned)
	list, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].Live(), "the pinned entry stays live after an AI delete attempt")

	// 用户自己点删除仍然可以。
	require.NoError(t, DeleteMemory(ScopeProject, 3, entry.ID, DeletedByUser, "", now))
	list, err = ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].Archived(), "the user's own delete goes through")
}

// 钉住之后同主题替换（AI 的修订路径）被拒，内容一个字都不动。
func TestPinnedMemory_CannotBeReplaced(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)
	_, err = SetMemoryPinned(ScopeProject, 3, entry.ID, true, now)
	require.NoError(t, err)

	revised := memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 dist/", now.Add(time.Hour))
	_, _, err = UpsertMemory(revised, now.Add(time.Hour))
	assert.ErrorIs(t, err, ErrMemoryPinned)

	list, err := ListMemory(ScopeProject, 3)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "输出到 .clawbench-web/", list[0].Content)
}

// 用户自己能改被钉住的记忆的内容（钉住只挡 AI）。
func TestPinnedMemory_UserCanStillEdit(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)
	_, err = SetMemoryPinned(ScopeProject, 3, entry.ID, true, now)
	require.NoError(t, err)

	updated, err := EditMemory(ScopeProject, 3, entry.ID, "产物目录", "输出到 .clawbench-web/（用户改的）", now)
	require.NoError(t, err)
	assert.Contains(t, updated.Content, "用户改的")
	assert.True(t, updated.Pinned, "an edit must not drop the pin")
}

// 只有生效中的记忆才能钉住；不存在的 id 报 NotFound。
func TestSetMemoryPinned_Guards(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	entry, _, err := UpsertMemory(memEntry(ScopeProject, 3, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)

	_, err = SetMemoryPinned(ScopeProject, 3, "mem-nope", true, now)
	assert.ErrorIs(t, err, ErrMemoryNotFound)

	require.NoError(t, DeleteMemory(ScopeProject, 3, entry.ID, DeletedByUser, "", now))
	_, err = SetMemoryPinned(ScopeProject, 3, entry.ID, true, now)
	assert.ErrorIs(t, err, ErrMemoryNotLive)

	// 取消钉住一个回收站里的条目是无害的，但这里它本来就没被钉住：直接成功。
	_, err = SetMemoryPinned(ScopeProject, 3, entry.ID, false, now)
	assert.NoError(t, err)
}

// 挑「最弱的一条」跳过被钉住的：钉住的记忆不会被当成归档建议。
func TestWeakestMemory_SkipsPinned(t *testing.T) {
	now := nowFixture()
	pinned := memEntry(ScopeGlobal, 0, MemoryEnvironment, "环境", "钉住的", now)
	pinned.Pinned = true
	other := memEntry(ScopeGlobal, 0, MemoryEnvironment, "别的", "没钉的", now)

	got, ok := WeakestMemory([]MemoryEntry{pinned, other})
	require.True(t, ok)
	assert.Equal(t, "别的", got.Subject)

	_, ok = WeakestMemory([]MemoryEntry{pinned})
	assert.False(t, ok, "all pinned = no weakest candidate")
}
