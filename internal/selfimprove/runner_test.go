package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/summarize"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSource is a SessionSource over in-memory data, with per-session errors
// so "one session fails, the rest proceed" can be tested.
type fakeSource struct {
	sessions []SourceSession
	messages map[string][]SourceMessage
	readErr  map[string]error
	listErr  error
	// readIDs records which sessions were actually read, in order. Tests assert
	// on it: "the summary only looked at THIS conversation" is the property the
	// on-demand path promises, and counting the suggestions alone cannot prove
	// that a second session was never touched.
	readIDs []string
}

func (f *fakeSource) ListPending(projectID int64, limit int) ([]SourceSession, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []SourceSession
	for _, s := range f.sessions {
		if projectID > 0 && s.ProjectID != projectID {
			continue
		}
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeSource) ReadMessages(sessionID string) ([]SourceMessage, error) {
	f.readIDs = append(f.readIDs, sessionID)
	if err := f.readErr[sessionID]; err != nil {
		return nil, err
	}
	return f.messages[sessionID], nil
}

// useFakeModel swaps the summarizer factory and restores the config afterwards.
func useFakeModel(t *testing.T, f *fakeSummarizer) {
	t.Helper()
	origFactory := summarizerFactory
	origCfg := model.ConfigInstance.SelfImprove
	summarizerFactory = func() (summarize.Summarizer, string) { return f, "fake-model" }
	model.ConfigInstance.SelfImprove.Enabled = true
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 5
	t.Cleanup(func() {
		summarizerFactory = origFactory
		model.ConfigInstance.SelfImprove = origCfg
	})
}

func msgText(role string, id int64, text string) SourceMessage {
	if role == "user" {
		return SourceMessage{ID: id, Role: role, Content: text}
	}
	return SourceMessage{ID: id, Role: role, Content: fmt.Sprintf(`{"blocks":[{"type":"text","text":%q}]}`, text)}
}

func TestTruncateSessionMessages_PerMessageCap(t *testing.T) {
	long := ""
	for range 2000 {
		long += "字"
	}
	got := truncateSessionMessages([]SourceMessage{msgText("user", 1, long)})
	require.Len(t, got, 1)
	// "[#1] 用户：" prefix + 800 runes + ellipsis.
	assert.LessOrEqual(t, len([]rune(got[0])), messageRuneLimit+16)
}

func TestTruncateSessionMessages_KeepsHeadAndTail(t *testing.T) {
	var msgs []SourceMessage
	for i := int64(1); i <= 200; i++ {
		text := fmt.Sprintf("消息%d ", i)
		// 200 runes each -> 40k total, over the 30k cap.
		for range 195 {
			text += "x"
		}
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		msgs = append(msgs, msgText(role, i, text))
	}
	got := truncateSessionMessages(msgs)
	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "消息1", "head must be kept")
	assert.Contains(t, got[len(got)-1], "消息200", "tail must be kept")
	joined := ""
	for _, l := range got {
		joined += l
	}
	assert.Contains(t, joined, "省略")
	assert.NotContains(t, joined, "消息100", "middle must be elided")
	total := 0
	for _, l := range got {
		total += len([]rune(l)) + 1
	}
	// The marker line adds a little; the budget itself must be respected.
	assert.LessOrEqual(t, total, sessionRuneLimit+40)
}

func TestMessageText_AssistantDropsThinkingKeepsToolNames(t *testing.T) {
	m := SourceMessage{
		ID:      3,
		Role:    "assistant",
		Content: `{"blocks":[{"type":"thinking","text":"secret scratchpad"},{"type":"text","text":"修好了"},{"type":"tool_use","name":"bash","status":"error"},{"type":"tool_use","name":"read","status":"success"}]}`,
	}
	got := messageText(m)
	assert.Contains(t, got, "修好了")
	assert.Contains(t, got, "bash")
	assert.Contains(t, got, "失败")
	assert.NotContains(t, got, "scratchpad", "thinking is the model's scratchpad, not its conclusion")
}

// TestAnalyzeSession_Validation is the core of design 6.5/6.6: no evidence ->
// dropped, guess alone -> dropped, duplicate subject -> kept once.
func TestAnalyzeSession_Validation(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"前端产物目录","content":"产物必须输出到 .clawbench-web/","message_id":2,"quote":"原话","evidence":"第2条","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"fact","subject":"前端产物目录","content":"同主题再来一条","message_id":3,"quote":"原话","evidence":"第3条","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"fact","subject":"无依据","content":"没有证据的话","quote":"原话","evidence":"","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"preference","subject":"沟通偏好","content":"先给结论","quote":"原话","evidence":"感觉如此","confidence":"guess"},
		{"type":"skill","skill":"nope","section":"测试","problem":"缺","desired":"补","evidence":"第2条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {
			msgText("user", 1, "前端构建产物放哪"),
			msgText("assistant", 2, "输出到 .clawbench-web/"),
		}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 1, res.Memory, "duplicate subject and no-evidence items are dropped")
	assert.Equal(t, 0, res.Skills, "unknown skill without creation is rejected")

	list, err := ListSuggestions(7, StatusPending)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, SuggestionMemory, list[0].Type)
	assert.Equal(t, "前端产物目录", list[0].Memory.Subject)
	assert.Equal(t, SuggestionAction(memAdd), list[0].Action)
}

func TestAnalyzeSession_RedactsSecrets(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"environment","subject":"密钥","content":"API key 是 sk-abcdefghijklmnop","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"fact","subject":"端口","content":"主服务端口 20000","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "端口多少")}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 1, res.Memory, "the secret is dropped, the port stays")
	list, _ := ListSuggestions(7, StatusPending)
	require.Len(t, list, 1)
	assert.Equal(t, "端口", list[0].Memory.Subject)
}

// TestAnalyzeSession_ReviseAgainstExisting pins design 8.3: same subject,
// different content -> a revise suggestion that shows old -> new.
func TestAnalyzeSession_ReviseAgainstExisting(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(MemoryEntry{
		Scope: ScopeProject, ProjectID: 7, Kind: MemoryFact, Subject: "产物目录",
		Content: "输出到 dist/", Confidence: ConfidenceFact,
		Sources: []MemorySource{{SessionID: "old", MessageID: 1, Quote: "dist"}},
	}, now)
	require.NoError(t, err)

	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"输出到 .clawbench-web/","message_id":5,"quote":"原话","evidence":"第5条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s2", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s2": {msgText("user", 5, "改到 .clawbench-web 了")}},
	}
	_, err = AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	list, _ := ListSuggestions(7, StatusPending)
	require.Len(t, list, 1)
	assert.Equal(t, SuggestionAction(memRevise), list[0].Action)
	require.NotNil(t, list[0].Replaces)
	assert.Equal(t, "输出到 dist/", list[0].Replaces.Content, "card shows the old content")
	assert.Equal(t, "输出到 .clawbench-web/", list[0].Memory.Content)
	assert.NotEmpty(t, list[0].MemoryID)
	assert.Contains(t, f.context, "产物目录", "existing subjects are given to the model")
}

func TestAnalyzeSession_ConfirmOnlyTouchesMetadata(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(MemoryEntry{
		Scope: ScopeProject, ProjectID: 7, Kind: MemoryFact, Subject: "产物目录",
		Content: "输出到 .clawbench-web/。", Confidence: ConfidenceFact,
		Sources: []MemorySource{{SessionID: "old", MessageID: 1}},
	}, now)
	require.NoError(t, err)

	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"输出到 .clawbench-web","message_id":9,"quote":"原话","evidence":"第9条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s3", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s3": {msgText("user", 9, "还是 .clawbench-web")}},
	}
	_, err = AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)

	list, _ := ListSuggestions(7, StatusPending)
	assert.Empty(t, list, "a confirmation never enters the review queue")
	entries, err := ListMemory(ScopeProject, 7)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "输出到 .clawbench-web/。", entries[0].Content, "content is untouched")
	// Creation counts as the first confirmation; this pass adds the second.
	assert.Equal(t, 2, entries[0].ConfirmedCount)
	require.NotNil(t, entries[0].LastConfirmedAt)
	assert.Len(t, entries[0].Sources, 2)
}

// TestAnalyzeSession_FindingsBudget covers "一个会话最多产出 N 条" (6.5).
func TestAnalyzeSession_FindingsBudget(t *testing.T) {
	useTempDataDir(t)
	items := `{"items":[`
	for i := range 8 {
		if i > 0 {
			items += ","
		}
		items += fmt.Sprintf(`{"type":"memory","scope":"project","kind":"fact","subject":"主题%d","content":"内容%d","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}`, i, i)
	}
	items += `]}`
	f := &fakeSummarizer{reply: items}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 3
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s4", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s4": {msgText("user", 1, "x")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	list, _ := ListSuggestions(7, StatusPending)
	assert.Len(t, list, 3)
}

func TestParseItems_RejectsGarbage(t *testing.T) {
	_, err := parseItems("这不是 JSON")
	assert.Error(t, err)
	got, err := parseItems("```json\n{\"items\":[{\"type\":\"memory\"}]}\n```")
	require.NoError(t, err)
	require.Len(t, got, 1)
}

func TestRunPass_OneSessionFailsOthersProceed(t *testing.T) {
	useTempDataDir(t)
	t.Cleanup(func() { SetSessionSource(nil) })
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "bad", ProjectID: 1},
			{ID: "good", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{
			"bad":  {msgText("user", 1, "x")},
			"good": {msgText("user", 1, "y")},
		},
		readErr: map[string]error{"bad": errors.New("db gone")},
	}
	SetSessionSource(src)
	m := &Manager{}
	st := m.runPass(context.Background(), 0, nowFixture())
	assert.Equal(t, "ok", st.Status, "one failure is not a failed pass")
	assert.Equal(t, 2, st.Sessions)
	assert.Equal(t, 1, st.FailedSessions)

	bad, ok, err := LoadProgress("bad")
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, bad.OK)
	assert.NotEmpty(t, bad.Error)
	good, ok, err := LoadProgress("good")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, good.OK)
}

func TestRunPass_SkipsProcessedAndAppliesCap(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	t.Cleanup(func() { SetSessionSource(nil) })
	require.NoError(t, SaveProgress(SessionProgress{SessionID: "done", ProjectID: 1, LastMessageID: 5, OK: true}))
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "done", ProjectID: 1},
			{ID: "newer", ProjectID: 1}, // has messages past the cursor
			{ID: "a", ProjectID: 1},
			{ID: "b", ProjectID: 1},
			{ID: "c", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{
			"done":  {msgText("user", 5, "old")},
			"newer": {msgText("user", 5, "old"), msgText("user", 6, "new")},
			"a":     {msgText("user", 1, "a")},
			"b":     {msgText("user", 1, "b")},
			"c":     {msgText("user", 1, "c")},
		},
	}
	SetSessionSource(src)
	// RunNow reads the config; runPass reads it too, so set it right before.
	model.ConfigInstance.SelfImprove.MaxSessionsPerRun = 2
	m := &Manager{}
	st := m.runPass(context.Background(), 0, nowFixture())
	assert.Equal(t, 2, st.Sessions, "cap limits the pass")
	assert.Equal(t, 0, st.FailedSessions)
}

func TestRunPass_NoSourceFailsLoud(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(nil)
	m := &Manager{}
	st := m.runPass(context.Background(), 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.NotEmpty(t, st.Error)
}

func nowFixture() time.Time { return time.Date(2026, 12, 14, 3, 0, 0, 0, time.Local) }

// TestAnalyzeSession_SkillIsQueuedToo covers the skill half: a valid proposal
// becomes a skill suggestion, and the same rule is not queued twice.
func TestAnalyzeSession_SkillIsQueuedToo(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 7, "dev", "开发约定", "# 开发约定\n\n## 测试\n\n- 跑测试前先评估成本\n")
	require.NoError(t, err)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"skill","skill":"dev","scope":"project","section":"测试","problem":"没写测试文件放哪","desired":"单元测试文件放在代码旁边","evidence":"第2条","confidence":"fact"},
		{"type":"skill","skill":"dev","scope":"project","section":"测试","problem":"没写测试文件放哪","desired":"单元测试文件放在代码旁边","evidence":"第2条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s5", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s5": {msgText("user", 1, "测试放哪"), msgText("assistant", 2, "放代码旁边")}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 1, res.Skills)
	assert.Equal(t, 0, res.Memory)
	list, _ := ListSuggestions(7, StatusPending)
	require.Len(t, list, 1, "the duplicate is deduped by skill+section+desired")
	assert.Equal(t, SuggestionSkill, list[0].Type)
	assert.Equal(t, "dev", list[0].Skill)

	// Running the same session again must not queue it a second time.
	_, err = AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	list, _ = ListSuggestions(7, StatusPending)
	assert.Len(t, list, 1)
}

func TestAnalyzeSession_NoModelFails(t *testing.T) {
	useTempDataDir(t)
	orig := summarizerFactory
	summarizerFactory = func() (summarize.Summarizer, string) { return nil, "" }
	t.Cleanup(func() { summarizerFactory = orig })
	src := &fakeSource{messages: map[string][]SourceMessage{"s": {msgText("user", 1, "x")}}}
	_, err := AnalyzeSession(context.Background(), src, SourceSession{ID: "s", ProjectID: 1})
	assert.Error(t, err)
}

func TestAnalyzeSession_ModelErrorIsReturned(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{err: errors.New("upstream 500")}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s", ProjectID: 1}},
		messages: map[string][]SourceMessage{"s": {msgText("user", 1, "x")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.Error(t, err)
	assert.Contains(t, err.Error(), "upstream 500")
}

func TestAnalyzeSession_OtherSkillsShownWhenNotManagedOnly(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.InjectManagedOnly = false
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s", ProjectID: 1}},
		messages: map[string][]SourceMessage{"s": {msgText("user", 1, "x")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Contains(t, f.context, "## 这一段对话")
}

func TestRunPass_NoPendingWorkIsOK(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })
	st := (&Manager{}).runPass(context.Background(), 0, nowFixture())
	assert.Equal(t, "ok", st.Status)
	assert.Equal(t, 0, st.Sessions)
}

func TestRunPass_ContextCancelledStops(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	SetSessionSource(&fakeSource{
		sessions: []SourceSession{{ID: "a", ProjectID: 1}},
		messages: map[string][]SourceMessage{"a": {msgText("user", 1, "x")}},
	})
	t.Cleanup(func() { SetSessionSource(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := (&Manager{}).runPass(ctx, 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.Contains(t, st.Error, "超时")
}

func TestRunPass_ListErrorFails(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{listErr: errors.New("db locked")})
	t.Cleanup(func() { SetSessionSource(nil) })
	st := (&Manager{}).runPass(context.Background(), 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.Contains(t, st.Error, "db locked")
}

func TestFallbackMemoryID(t *testing.T) {
	id := fallbackMemoryID(nowFixture())
	assert.Regexp(t, `^mem-20261214-[0-9a-f]{4}$`, id)
}

// TestPendingWork_OldProcessedSessionsDoNotStarveNewer pins the starvation fix:
// the source always returns the oldest rows, and once those are processed a
// small window would never reach the one unprocessed session behind them.
func TestPendingWork_OldProcessedSessionsDoNotStarveNewer(t *testing.T) {
	useTempDataDir(t)
	src := &fakeSource{messages: map[string][]SourceMessage{}}
	for i := range 120 {
		id := "old-" + strconv.Itoa(i)
		src.sessions = append(src.sessions, SourceSession{ID: id, ProjectID: 1})
		src.messages[id] = []SourceMessage{msgText("user", 5, "old")}
		require.NoError(t, SaveProgress(SessionProgress{SessionID: id, ProjectID: 1, LastMessageID: 5, OK: true}))
	}
	src.sessions = append(src.sessions, SourceSession{ID: "fresh", ProjectID: 1})
	src.messages["fresh"] = []SourceMessage{msgText("user", 1, "new")}

	got, err := pendingWork(src, 0, 20)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "fresh", got[0].ID)
}

func TestAnalyzeSession_MemoryWithoutQuoteIsDropped(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"没有原话","content":"会被丢弃","message_id":1,"evidence":"第1条","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"fact","subject":"有原话","content":"会保留","message_id":1,"quote":"端口是 20000","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "q1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"q1": {msgText("user", 1, "端口是 20000")}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 1, res.Memory)
	list, _ := ListSuggestions(7, StatusPending)
	require.Len(t, list, 1)
	assert.Equal(t, "有原话", list[0].Memory.Subject)
	require.NotNil(t, list[0].MemorySource)
	assert.Equal(t, "端口是 20000", list[0].MemorySource.Quote, "the quote is carried for the reviewer")
}

// TestAnalyzeSession_BudgetKeepsFirstAndCountsDropped: the budget is applied
// after processing, the first N survive in model order, and the cut is visible.
func TestAnalyzeSession_BudgetKeepsFirstAndCountsDropped(t *testing.T) {
	useTempDataDir(t)
	items := `{"items":[`
	for i := range 7 {
		if i > 0 {
			items += ","
		}
		items += fmt.Sprintf(`{"type":"memory","scope":"project","kind":"fact","subject":"主题%d","content":"内容%d","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}`, i, i)
	}
	items += `]}`
	f := &fakeSummarizer{reply: items}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 3
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s7", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s7": {msgText("user", 1, "x")}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 3, res.Memory)
	assert.Equal(t, 4, res.Dropped, "the cut count must be visible, not silent")
	list, _ := ListSuggestions(7, StatusPending)
	require.Len(t, list, 3)
	subjects := map[string]bool{}
	for _, sg := range list {
		subjects[sg.Memory.Subject] = true
	}
	for _, want := range []string{"主题0", "主题1", "主题2"} {
		assert.True(t, subjects[want], "the first %s survives", want)
	}
}

// TestAnalyzeSession_ConfirmDoesNotConsumeBudgetAndSurvivesCut: confirmations
// are processed even when the budget is already full.
func TestAnalyzeSession_ConfirmDoesNotConsumeBudgetAndSurvivesCut(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 7, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	require.NoError(t, err)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"新一","content":"a","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"},
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"输出到 .clawbench-web","message_id":1,"quote":"还是 .clawbench-web","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 1
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s8", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s8": {msgText("user", 1, "x")}},
	}
	res, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Equal(t, 1, res.Confirmed, "the confirmation is not cut by the budget")
	assert.Equal(t, 1, res.Memory)
	assert.Equal(t, 0, res.Dropped)
	_, live := ListLiveMemory(7)
	require.Len(t, live, 1, "the only live entry is the pre-existing one")
	assert.Equal(t, "产物目录", live[0].Subject)
	assert.Equal(t, 2, live[0].ConfirmedCount, "one bump from the upsert, one from the confirmation")
}

// TestSessionSystemPrompt_UserOverride pins both halves of self_improve.analyze_prompt:
// an empty value uses the built-in brief (which carries the JSON contract),
// and a non-empty one replaces it while the scope rule derived from the
// permission switches is still appended — the model cannot see those switches.
func TestSessionSystemPrompt_UserOverride(t *testing.T) {
	builtIn := sessionSystemPrompt(model.SelfImproveConfig{})
	assert.Contains(t, builtIn, `{"items":[`, "the built-in brief states the JSON shape")
	assert.Contains(t, builtIn, "只输出 JSON")
	assert.Contains(t, builtIn, "当前设置只允许 project", "the derived scope rule is always present")

	custom := sessionSystemPrompt(model.SelfImproveConfig{AnalyzePrompt: "只看用户说过的话，别管助手。"})
	assert.Contains(t, custom, "只看用户说过的话，别管助手。")
	assert.NotContains(t, custom, `{"items":[`, "the built-in text is replaced, not appended")
	assert.Contains(t, custom, "当前设置只允许 project", "the permission-derived scope rule still applies")

	// Whitespace-only is treated as "not set": an accidental newline in the
	// textarea must not silently wipe the built-in brief.
	blank := sessionSystemPrompt(model.SelfImproveConfig{AnalyzePrompt: "  \n\t "})
	assert.Equal(t, builtIn, blank)

	// Set on the OTHER field only: the analysis brief must stay untouched.
	other := sessionSystemPrompt(model.SelfImproveConfig{WritePrompt: "只在改技能文件时说的话。"})
	assert.Equal(t, builtIn, other, "write_prompt does not reach the analysis call")

	// Granting both permissions relaxes the derived rule.
	allowed := sessionSystemPrompt(model.SelfImproveConfig{AllowCrossProject: true, AllowPromoteGlobal: true})
	assert.NotContains(t, allowed, "当前设置只允许 project")
}

// TestAnalyzeSession_UsesCustomPrompt proves the override reaches the model
// call, not just the helper.
func TestAnalyzeSession_UsesCustomPrompt(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.AnalyzePrompt = "自定义整理说明：只看用户明确认可的事。"
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s-prompt", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s-prompt": {msgText("user", 1, "x")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Contains(t, f.systemPrompt, "自定义整理说明：只看用户明确认可的事。")
}

// TestAnalyzeSession_IncludesProjectDescription: the review must know what the
// project IS, so the project's own description file (AGENTS.md and siblings,
// falling back to README.md) is handed to the model alongside the transcript.
// Without it a rule like "产物输出到 .clawbench-web/" cannot be told apart from
// a global preference.
func TestAnalyzeSession_IncludesProjectDescription(t *testing.T) {
	useTempDataDir(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"),
		[]byte("本项目是 ClawBench，用的是 pnpm，产物输出到 .clawbench-web/。"), 0o644))

	orig := projectPathForIDFn
	SetProjectPathResolver(func(id int64) (string, bool) {
		if id == 7 {
			return dir, true
		}
		return "", false
	})
	t.Cleanup(func() { SetProjectPathResolver(orig) })

	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.ProjectContext = true
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s-doc", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s-doc": {msgText("user", 1, "产物放哪")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.Contains(t, f.context, "这个项目是什么")
	assert.Contains(t, f.context, "本项目是 ClawBench", "the AGENTS.md text reaches the model")
}

// TestAnalyzeSession_ProjectDescriptionSwitchOff: self_improve.project_context
// off means the file is not read at all — the review still runs, it just gets
// no project context. The switch exists because the file is project content
// leaving the machine on every review call.
func TestAnalyzeSession_ProjectDescriptionSwitchOff(t *testing.T) {
	useTempDataDir(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"),
		[]byte("本项目是 ClawBench。"), 0o644))

	SetProjectPathResolver(func(int64) (string, bool) { return dir, true })
	t.Cleanup(func() { SetProjectPathResolver(nil) })

	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.ProjectContext = false
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s-off", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s-off": {msgText("user", 1, "产物放哪")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.NotContains(t, f.context, "这个项目是什么")
	assert.NotContains(t, f.context, "本项目是 ClawBench")
}

// TestAnalyzeSession_NoProjectDescriptionStillRuns: a project with no
// description file (or a missing resolver) must not block the review — it just
// runs without the context block.
func TestAnalyzeSession_NoProjectDescriptionStillRuns(t *testing.T) {
	useTempDataDir(t)
	SetProjectPathResolver(func(int64) (string, bool) { return "", false })
	t.Cleanup(func() { SetProjectPathResolver(nil) })

	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.ProjectContext = true
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s-nodoc", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s-nodoc": {msgText("user", 1, "x")}},
	}
	_, err := AnalyzeSession(context.Background(), src, src.sessions[0])
	require.NoError(t, err)
	assert.NotContains(t, f.context, "这个项目是什么")
}
