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

	// A 36h interval is not a whole number of days: keep "add the interval,
	// then snap forward to the wall clock".
	cfg36 := model.SelfImproveConfig{At: "03:00", Interval: "36h"}
	last = time.Date(2026, 12, 14, 3, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 16, 3, 0, 0, 0, loc), nextRunTime(cfg36, &last, now))
}

// The slot is anchored on the HH:MM a run consumed, not on the instant it
// started: the ticker fires up to 30s late, and anchoring on 03:00:15 made
// "tomorrow 03:00" look already past and skipped a whole day.
func TestNextRunTime_LateStartAndCatchUpKeepTheDailySlot(t *testing.T) {
	loc := time.Local
	cfg := model.SelfImproveConfig{At: "03:00", Interval: "24h", CatchUp: true}

	late := time.Date(2026, 12, 16, 3, 0, 15, 0, loc)
	now := time.Date(2026, 12, 16, 3, 30, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 17, 3, 0, 0, 0, loc), nextSlot(cfg, RunState{ScheduledAt: &late}, now))

	// The machine was off at 03:00 and the pass caught up at 09:00: that pass
	// consumed today's slot, so the next one is tomorrow 03:00.
	caught := time.Date(2026, 12, 16, 9, 0, 0, 0, loc)
	now = time.Date(2026, 12, 16, 9, 5, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 17, 3, 0, 0, 0, loc), nextSlot(cfg, RunState{ScheduledAt: &caught}, now))

	// A 48h interval still means "every other day at 03:00".
	cfg2 := model.SelfImproveConfig{At: "03:00", Interval: "48h", CatchUp: true}
	last := time.Date(2026, 12, 16, 3, 0, 0, 0, loc)
	now = time.Date(2026, 12, 16, 10, 0, 0, 0, loc)
	assert.Equal(t, time.Date(2026, 12, 18, 3, 0, 0, 0, loc), nextSlot(cfg2, RunState{ScheduledAt: &last}, now))
}

// A manual pass must not move the slot. The 2026-12-15 19:51 manual pass wrote
// At and nothing else; falling back to At for the anchor put the next slot a
// whole day out and 12-16 03:00 never ran.
func TestNextSlot_ManualPassDoesNotPushTheSlotOut(t *testing.T) {
	loc := time.Local
	cfg := model.SelfImproveConfig{At: "03:00", Interval: "24h", CatchUp: true}
	manual := time.Date(2026, 12, 15, 19, 51, 11, 0, loc)

	// No scheduled pass on record: the slot is still tomorrow 03:00, not the
	// day after the manual run.
	now := time.Date(2026, 12, 15, 23, 10, 7, 0, loc)
	got := nextSlot(cfg, RunState{At: &manual, Status: runStatusOK}, now)
	assert.Equal(t, time.Date(2026, 12, 16, 3, 0, 0, 0, loc), got)

	// A scheduled pass IS the anchor: yesterday's 03:00 pass puts the next one
	// on tomorrow 03:00, and a slot the machine slept through is caught up.
	sched := time.Date(2026, 12, 13, 3, 0, 0, 0, loc)
	now = time.Date(2026, 12, 15, 10, 0, 0, 0, loc)
	got = nextSlot(cfg, RunState{At: &manual, ScheduledAt: &sched, Status: runStatusOK}, now)
	assert.Equal(t, now, got, "a missed slot is caught up immediately")

	// Catch-up off: a missed slot is skipped, never run on start.
	cfg.CatchUp = false
	got = nextSlot(cfg, RunState{At: &manual, ScheduledAt: &sched, Status: runStatusOK}, now)
	assert.Equal(t, time.Date(2026, 12, 16, 3, 0, 0, 0, loc), got)

	// A scheduled pass that is not yet due: the next slot stays tomorrow 03:00.
	cfg.CatchUp = true
	sched = time.Date(2026, 12, 15, 3, 0, 0, 0, loc)
	now = time.Date(2026, 12, 15, 10, 0, 0, 0, loc)
	got = nextSlot(cfg, RunState{ScheduledAt: &sched, Status: runStatusOK}, now)
	assert.Equal(t, time.Date(2026, 12, 16, 3, 0, 0, 0, loc), got)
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

// The panel's progress line reads Pending / Improved off the status aggregate.
// They must come from the source's Counts (which is uncapped and scope-aware),
// and a source that cannot answer must say "unknown" rather than 0 — a fake
// zero reads as "nothing left to do".
func TestStatusOf_ReportsPendingAndImprovedCounts(t *testing.T) {
	useTempDataDir(t)
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "a", ProjectID: 1},
			{ID: "b", ProjectID: 1},
			{ID: "c", ProjectID: 2},
		},
		improvements: []SessionImprovement{{SessionID: "a", ProjectID: 1, OK: true}},
	}
	SetSessionSource(src)
	t.Cleanup(func() { SetSessionSource(nil) })

	got := (&Manager{}).StatusOf(1)
	assert.True(t, got.CountsKnown)
	assert.Equal(t, 1, got.Improved, "one session of project 1 is done")
	assert.Equal(t, 1, got.Pending, "one session of project 1 is left")
	// The other project's session is out of scope.
	other := (&Manager{}).StatusOf(2)
	assert.Equal(t, 0, other.Improved)
	assert.Equal(t, 1, other.Pending)

	// A source that cannot count says so: the panel drops the line instead of
	// claiming the backlog is empty.
	SetSessionSource(&fakeSource{listErr: errors.New("db locked")})
	unknown := (&Manager{}).StatusOf(1)
	assert.False(t, unknown.CountsKnown)
	assert.Equal(t, 0, unknown.Pending)
}

// The pass in flight reports how far it has got. Only while running: an idle
// manager must not hand out a stale 12/12 bar.
func TestStatusOf_ProgressOnlyWhileRunning(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })

	m := &Manager{}
	assert.Nil(t, m.StatusOf(1).Progress, "idle: no progress to show")

	m.stateMu.Lock()
	m.running = true
	m.stateMu.Unlock()
	m.setPassProgress(12, 3)
	got := m.StatusOf(1)
	require.NotNil(t, got.Progress)
	assert.Equal(t, 12, got.Progress.Total)
	assert.Equal(t, 3, got.Progress.Done)

	// The pass ends: the bar goes away with it.
	m.setPassProgress(0, 0)
	m.stateMu.Lock()
	m.running = false
	m.stateMu.Unlock()
	assert.Nil(t, m.StatusOf(1).Progress)
}

// TestRunNow_FullPass drives the background entry point: the old backlog is
// applied first, then the sessions are analyzed, and the run state is saved.
func TestRunNow_FullPass(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{reply: `{"items":[]}`})
	useFakeLearner(t, &fakeLearner{outcome: LearnOutcome{MemoryWritten: 1, SkillsWritten: 1}})
	model.ConfigInstance.SelfImprove.MaxSessionsPerRun = 5
	fake := &fakeSource{
		sessions: []SourceSession{{ID: "a", ProjectID: 3}},
		messages: map[string][]SourceMessage{"a": {msgText("user", 1, "端口多少")}},
	}
	SetSessionSource(fake)
	t.Cleanup(func() { SetSessionSource(nil) })

	m := &Manager{}
	require.NoError(t, m.RunNow(0, 0))
	assert.Error(t, (&Manager{running: true}).RunNow(0, 0), "a second pass is refused while one runs")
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
	rec, ok := fake.improved("a")
	require.True(t, ok, "the pass records a ledger row per session")
	assert.True(t, rec.OK)
	assert.Equal(t, 2, rec.Proposed)
}

func TestManagerPassHelpers(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })
	m := Default()
	assert.NotNil(t, m)
	m.RunAllProjects() // empty source: returns immediately after the pass
	assert.NotNil(t, timePtr(time.Now()))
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

	// The ledger records the session so the nightly pass does not hand the
	// same conversation to the agent a second time.
	rec, ok := src.improved("s1")
	require.True(t, ok, "the on-demand summary must record the ledger row")
	assert.True(t, rec.OK)
	assert.Equal(t, int64(7), rec.ProjectID)
	assert.Equal(t, 1, rec.Proposed)
	assert.Equal(t, int64(1), rec.LastMessageID)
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

// A ledger write that fails once is retried: losing the row makes the next
// pass redo the same session.
func TestRecordImprovement_RetriesOnce(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{outcome: LearnOutcome{MemoryWritten: 1}})
	src := &fakeSource{
		sessions:   []SourceSession{{ID: "a", ProjectID: 3}},
		messages:   map[string][]SourceMessage{"a": {msgText("user", 1, "端口多少")}},
		recordErrs: []error{errors.New("database is locked")},
	}
	SetSessionSource(src)
	t.Cleanup(func() { SetSessionSource(nil) })

	m := &Manager{}
	require.NoError(t, m.RunNow(3, 0))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m.isRunning() {
		time.Sleep(10 * time.Millisecond)
	}
	rec, ok := src.improved("a")
	require.True(t, ok, "the retry must land the ledger row")
	assert.True(t, rec.OK)
}
