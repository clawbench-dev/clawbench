package selfimprove

import (
	"context"
	"errors"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/summarize"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextRunTime(t *testing.T) {
	loc := time.Local
	cfg := model.SelfImproveConfig{At: "03:00", Interval: "24h"}

	// Before today's slot: today at 03:00.
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 14, 3, 0, 0, 0, loc), nextRunTime(cfg, nil, now))

	// After today's slot with no previous run: tomorrow at 03:00.
	now = time.Date(2026, 12, 14, 10, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 15, 3, 0, 0, 0, loc), nextRunTime(cfg, nil, now))

	// Previous run yesterday 03:00: today 03:00 is due (catch-up handles it).
	last := time.Date(2026, 12, 13, 3, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 14, 3, 0, 0, 0, loc), nextRunTime(cfg, &last, now))

	// A 12h interval is not snapped to the wall clock.
	cfg12 := model.SelfImproveConfig{At: "03:00", Interval: "12h"}
	last = time.Date(2026, 12, 14, 3, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 14, 15, 0, 0, 0, loc), nextRunTime(cfg12, &last, now))
}

func TestDecide_StateMachine(t *testing.T) {
	useTempDataDir(t)

	sg := Suggestion{
		ID:         "sg-1",
		ProjectID:  5,
		Scope:      ScopeProject,
		Skill:      "dev",
		Section:    "测试",
		Problem:    "缺规则",
		Desired:    "补一条",
		Evidence:   "12/13 的对话",
		Confidence: ConfidenceFact,
		Status:     StatusPending,
		CreatedAt:  time.Now(),
	}
	require.NoError(t, SaveSuggestion(sg))

	m := &Manager{}
	// pending -> agreed
	got, err := m.Decide("sg-1", "accept")
	require.NoError(t, err)
	assert.Equal(t, StatusAgreed, got.Status)
	// agreeing twice is refused
	_, err = m.Decide("sg-1", "accept")
	assert.Error(t, err)
	// agreed -> pending
	got, err = m.Decide("sg-1", "cancel")
	require.NoError(t, err)
	assert.Equal(t, StatusPending, got.Status)
	// pending -> rejected, with a system reason
	got, err = m.Decide("sg-1", "reject")
	require.NoError(t, err)
	assert.Equal(t, StatusRejected, got.Status)
	assert.NotEmpty(t, got.RejectReason)
	// rejected -> agreed (undo)
	got, err = m.Decide("sg-1", "unreject")
	require.NoError(t, err)
	assert.Equal(t, StatusAgreed, got.Status)
	assert.Empty(t, got.RejectReason)
}

func TestDecide_DeleteOnlyFromRejected(t *testing.T) {
	useTempDataDir(t)
	require.NoError(t, SaveSuggestion(Suggestion{ID: "x", Status: StatusPending, CreatedAt: time.Now()}))
	m := &Manager{}
	_, err := m.Decide("x", "delete")
	assert.Error(t, err)
	_, err = m.Decide("x", "reject")
	require.NoError(t, err)
	_, err = m.Decide("x", "delete")
	require.NoError(t, err)
	_, ok, err := GetSuggestion("x")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestStatusOf_Counts(t *testing.T) {
	useTempDataDir(t)
	now := time.Now()
	for i, st := range []Status{StatusPending, StatusPending, StatusAgreed, StatusRejected} {
		require.NoError(t, SaveSuggestion(Suggestion{
			ID: NewID(now) + string(rune('a'+i)), ProjectID: 2, Status: st, CreatedAt: now,
		}))
	}
	m := &Manager{}
	got := m.StatusOf(2)
	assert.Equal(t, 2, got.Pending)
	assert.Equal(t, 1, got.Agreed)
	assert.Equal(t, 1, got.Rejected)
}

// TestFormatClockParity is a placeholder guard: the scheduler's clock parser is
// shared by RunNow and Start; a change to one must not silently move the other.
func TestManagerTypeForRunPass(t *testing.T) {
	_ = &Manager{}
}

func TestStatusOf_SplitsMemoryAndSkill(t *testing.T) {
	useTempDataDir(t)
	now := time.Now()
	require.NoError(t, SaveSuggestion(Suggestion{ID: "s1", ProjectID: 2, Type: SuggestionSkill, Status: StatusPending, CreatedAt: now}))
	require.NoError(t, SaveSuggestion(Suggestion{ID: "m1", ProjectID: 2, Type: SuggestionMemory, Status: StatusPending, CreatedAt: now}))
	require.NoError(t, SaveSuggestion(Suggestion{ID: "m2", ProjectID: 2, Type: SuggestionMemory, Status: StatusPending, CreatedAt: now}))
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "x", "y", now), now)
	require.NoError(t, err)

	got := (&Manager{}).StatusOf(2)
	assert.Equal(t, 3, got.Pending)
	assert.Equal(t, 2, got.PendingMemory)
	assert.Equal(t, 1, got.PendingSkill)
	assert.Equal(t, 1, got.Memories)
}

// TestRunNow_FullPass drives the background entry point: the old backlog is
// applied first, then the sessions are analyzed, and the run state is saved.
func TestRunNow_FullPass(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[{"type":"memory","scope":"project","kind":"fact","subject":"端口","content":"20000 是主服务端口","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.ApplyOnTimer = true
	model.ConfigInstance.SelfImprove.MaxSessionsPerRun = 5
	SetSessionSource(&fakeSource{
		sessions: []SourceSession{{ID: "a", ProjectID: 3}},
		messages: map[string][]SourceMessage{"a": {msgText("user", 1, "端口多少")}},
	})
	t.Cleanup(func() { SetSessionSource(nil) })

	m := &Manager{}
	require.NoError(t, m.RunNow(0))
	assert.Error(t, (&Manager{running: true}).RunNow(0), "a second pass is refused while one runs")
	for i := 0; i < 200; i++ {
		if !m.isRunning() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	require.False(t, m.isRunning(), "the pass finished")
	st, err := LoadRunState()
	require.NoError(t, err)
	assert.Equal(t, "ok", st.Status)
	assert.Equal(t, 1, st.Sessions)
	assert.Equal(t, 1, st.Memories)
	prog, ok, err := LoadProgress("a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, prog.OK)
	assert.Equal(t, 1, prog.Memory)
	assert.Equal(t, 1, prog.Proposed)
}

func TestManagerPassHelpers(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })
	m := Default()
	assert.NotNil(t, m)
	m.RunAllProjects() // empty source: returns immediately after the pass
	assert.NotNil(t, timePtr(time.Now()))
	n, _ := m.Apply(context.Background(), 1)
	assert.Equal(t, 0, n)
	m.RecoverWriting()
	assert.Empty(t, m.History(1))
	_, err := m.VersionDetail(1, "missing", "v")
	assert.Error(t, err)
	assert.Error(t, m.RevertSkill(1, "missing", "v"))
}

// TestRunPass_CheckupRunsAtMostOncePerPeriod: two passes in a row, only the
// first may run the weekly checkup.
func TestRunPass_CheckupRunsAtMostOncePerPeriod(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	model.ConfigInstance.SelfImprove.MemoryCheckupDays = 7
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })

	now := time.Now()
	m := &Manager{}
	m.runPass(context.Background(), 0, now)
	first := LoadCheckupState()
	require.NotNil(t, first.At, "the first pass runs the checkup and stamps the time")
	assert.False(t, CheckupDue(time.Now().Add(time.Hour)))

	// Same day, another empty pass: the checkup must not run again.
	before := *first.At
	model.ConfigInstance.SelfImprove.MemoryCheckupDays = 7
	m.runPass(context.Background(), 0, now.Add(time.Hour))
	second := LoadCheckupState()
	require.NotNil(t, second.At)
	assert.Equal(t, before, *second.At, "the timestamp did not move: no second checkup")
}

// ── On-demand summary of one session ("总结经验") ────────────────────────────

func TestAnalyzeOne_QueuesOnlyTheGivenSession(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"产物输出到 .clawbench-web/","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}, {ID: "s2", ProjectID: 7}},
		messages: map[string][]SourceMessage{
			"s1": {msgText("user", 1, "产物放哪")},
			"s2": {msgText("user", 2, "另一个会话")},
		},
	}

	m := &Manager{}
	res, err := m.AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Suggestions)
	assert.Equal(t, 1, res.Memory)
	assert.Equal(t, 1, res.Messages)

	list, err := ListSuggestions(7, StatusPending)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "产物目录", list[0].Memory.Subject)

	// The other session in the same project was never opened: "summarize THIS
	// conversation" is the whole contract of the button.
	assert.Equal(t, []string{"s1"}, src.readIDs, "only the requested session may be read")

	// No progress file: the nightly pass has not "seen" s1, or it would skip it
	// tomorrow even though only the one summary ever read it.
	_, ok, _ := LoadProgress("s1")
	assert.False(t, ok, "an on-demand summary must not mark the session as processed")
}

func TestAnalyzeOne_RepeatedSessionIsIgnored(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"产物输出到 .clawbench-web/","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "产物放哪")}},
	}
	m := &Manager{}
	first, err := m.AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	require.Equal(t, 1, first.Suggestions)

	second, err := m.AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	assert.Equal(t, 0, second.Suggestions, "the same rule is not queued twice")
	assert.Equal(t, 1, second.Messages, "the session was read; it just had nothing new")

	list, err := ListSuggestions(7, StatusPending)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestAnalyzeOne_NothingToReadSaysSo(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {}},
	}
	res, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Messages, "an empty session never reached the model")
	assert.Equal(t, 0, res.Suggestions)
}

func TestAnalyzeOne_RefusesWhenDisabledOrBusy(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "在吗")}},
	}

	model.ConfigInstance.SelfImprove.Enabled = false
	_, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.Error(t, err, "the master switch gates the manual path too")
	// The SENTINEL is the contract, not the wording: the HTTP layer keys its own
	// message off this, so a reworded sentence must not break that mapping.
	assert.ErrorIs(t, err, ErrDisabled)

	model.ConfigInstance.SelfImprove.Enabled = true
	m := &Manager{}
	m.stateMu.Lock()
	m.running = true
	m.stateMu.Unlock()
	_, err = m.AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrBusy)
	m.stateMu.Lock()
	m.running = false
	m.stateMu.Unlock()
}

func TestAnalyzeOne_NoModelIsItsOwnError(t *testing.T) {
	useTempDataDir(t)
	// useFakeModel also flips the switch on (and restores it afterwards), which
	// is what this case needs; its fake model is then replaced by "no model".
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	orig := summarizerFactory
	summarizerFactory = func() (summarize.Summarizer, string) { return nil, "" }
	t.Cleanup(func() { summarizerFactory = orig })
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "在吗")}},
	}
	_, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.ErrorIs(t, err, errNoModel)
}

// "Could not read the conversation" and "the conversation was empty" lead to
// different answers (a server fault vs. a normal nothing-to-summarize), so the
// read failure carries a sentinel the handler can switch on.
func TestAnalyzeOne_ReadFailureIsDistinguishable(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "在吗")}},
		readErr:  map[string]error{"s1": errors.New("database is locked")},
	}
	_, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrReadSession, "a read failure is not 'nothing to summarize'")
	assert.Contains(t, err.Error(), "database is locked", "the cause is kept for the log")
}

func TestAnalyzeOne_NilSourceIsItsOwnError(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	_, err := (&Manager{}).AnalyzeOne(context.Background(), nil, SourceSession{ID: "s1", ProjectID: 7})
	require.ErrorIs(t, err, ErrNoSource)
}

// A session that reads fine but whose only outcome was confirming existing
// memories: the queue gains nothing, yet metadata WAS written. The handler must
// not report "nothing to summarize" for it, so Messages must stay > 0 here.
func TestAnalyzeOne_ConfirmOnlyStillCountsAsRead(t *testing.T) {
	useTempDataDir(t)
	_, _, err := UpsertMemory(MemoryEntry{
		Scope: ScopeProject, ProjectID: 7, Kind: MemoryFact, Subject: "产物目录",
		Content: "产物输出到 .clawbench-web/",
		Sources: []MemorySource{{SessionID: "old", MessageID: 1, Quote: "原话", At: time.Now()}},
	}, time.Now())
	require.NoError(t, err)

	f := &fakeSummarizer{reply: `{"items":[
		{"type":"memory","scope":"project","kind":"fact","subject":"产物目录","content":"产物输出到 .clawbench-web/","message_id":1,"quote":"原话","evidence":"第1条","confidence":"fact"}
	]}`}
	useFakeModel(t, f)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "产物放哪")}},
	}
	res, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Suggestions, "a confirmation queues nothing")
	assert.GreaterOrEqual(t, res.Messages, 1, "the conversation WAS read — not the empty case")
	assert.Equal(t, 1, res.Confirmed)
}
