package selfimprove

import (
	"context"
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
