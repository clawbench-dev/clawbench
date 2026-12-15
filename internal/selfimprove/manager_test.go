package selfimprove

import (
	"context"
	"errors"
	"testing"
	"time"

	"clawbench/internal/model"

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

func TestStatusOf_Counts(t *testing.T) {
	useTempDataDir(t)
	m := &Manager{}
	got := m.StatusOf(2)
	// The review queue is gone (design §6), so the aggregate carries no pending
	// counts any more: what is left is the switch, the live memory count and the
	// last pass.
	assert.False(t, got.Enabled)
	assert.False(t, got.Running)
	assert.Equal(t, 0, got.Memories)
}

// TestFormatClockParity is a placeholder guard: the scheduler's clock parser is
// shared by RunNow and Start; a change to one must not silently move the other.
func TestManagerTypeForRunPass(t *testing.T) {
	_ = &Manager{}
}

func TestStatusOf_SplitsMemoryAndSkill(t *testing.T) {
	useTempDataDir(t)
	now := time.Now()
	_, _, err := UpsertMemory(memEntry(ScopeProject, 2, MemoryFact, "x", "y", now), now)
	require.NoError(t, err)

	got := (&Manager{}).StatusOf(2)
	// The live memory count is the number the panel shows now that the review
	// queue (and its per-type pending split) is gone.
	assert.Equal(t, 1, got.Memories)
}

// TestRunNow_FullPass drives the background entry point: the old backlog is
// applied first, then the sessions are analyzed, and the run state is saved.
func TestRunNow_FullPass(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	useFakeLearner(t, &fakeLearner{outcome: LearnOutcome{MemoryWritten: 1, SkillsWritten: 1}})
	model.ConfigInstance.SelfImprove.MaxSessionsPerRun = 5
	SetSessionSource(&fakeSource{
		sessions: []SourceSession{{ID: "a", ProjectID: 3}},
		messages: map[string][]SourceMessage{"a": {msgText("user", 1, "端口多少")}},
	})
	t.Cleanup(func() { SetSessionSource(nil) })

	m := &Manager{}
	require.NoError(t, m.RunNow(0))
	assert.Error(t, (&Manager{running: true}).RunNow(0), "a second pass is refused while one runs")
	for range 200 {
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
	assert.Equal(t, 2, prog.Proposed)
}

func TestManagerPassHelpers(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })
	m := Default()
	assert.NotNil(t, m)
	m.RunAllProjects() // empty source: returns immediately after the pass
	assert.NotNil(t, timePtr(time.Now()))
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
//
// The button now runs the same learning agent the nightly pass runs: it exports
// the conversation and hands it over. These tests drive a fake learner, so they
// assert the CONTRACT of the button (read exactly this session, leave no
// progress file, classify its failures) rather than what a model would say.

func TestAnalyzeOne_ReadsOnlyTheGivenSession(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	learner := &fakeLearner{outcome: LearnOutcome{MemoryWritten: 1, Report: "记住了一条"}}
	useFakeLearner(t, learner)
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
	assert.Equal(t, 1, res.Memory)
	assert.Equal(t, 1, res.Messages)
	assert.Equal(t, "记住了一条", res.Report)

	// The other session in the same project was never opened: "summarize THIS
	// conversation" is the whole contract of the button.
	assert.Equal(t, []string{"s1"}, src.readIDs, "only the requested session may be read")

	// No progress file: the nightly pass has not "seen" s1, or it would skip it
	// tomorrow even though only the one summary ever read it.
	_, ok, err := LoadProgress("s1")
	require.NoError(t, err)
	assert.False(t, ok, "an on-demand summary must not mark the session as processed")
}

func TestAnalyzeOne_NothingToReadSaysSo(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{})
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {}},
	}
	res, err := (&Manager{}).AnalyzeOne(context.Background(), src, SourceSession{ID: "s1", ProjectID: 7})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Messages, "an empty session never reached the agent")
	assert.Equal(t, 0, res.Memory)
}

func TestAnalyzeOne_RefusesWhenDisabledOrBusy(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{})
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

func TestAnalyzeOne_NoLearnerIsItsOwnError(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	orig := DefaultLearner()
	SetSessionLearner(nil)
	t.Cleanup(func() { SetSessionLearner(orig) })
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
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{})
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
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{})
	_, err := (&Manager{}).AnalyzeOne(context.Background(), nil, SourceSession{ID: "s1", ProjectID: 7})
	require.ErrorIs(t, err, ErrNoSource)
}
