package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"clawbench/internal/model"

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
	// improvements is the ledger this fake keeps in memory: the same "which
	// session was improved, and how many items it proposed" the real source
	// records in the database.
	improvements []SessionImprovement
	// recordErrs are the errors RecordImprovement returns, one per call in
	// order; once exhausted calls succeed. Tests use it to drive the retry.
	recordErrs []error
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

// Counts counts the same sessions ListPending would hand back, without the
// cap. The real source answers it with COUNT queries.
func (f *fakeSource) Counts(projectID int64) (WorkCounts, error) {
	if f.listErr != nil {
		return WorkCounts{}, f.listErr
	}
	var out WorkCounts
	done := map[string]bool{}
	for _, rec := range f.improvements {
		if rec.OK {
			done[rec.SessionID] = true
		}
	}
	for _, s := range f.sessions {
		if projectID > 0 && s.ProjectID != projectID {
			continue
		}
		if done[s.ID] {
			out.Improved++
		} else {
			out.Pending++
		}
	}
	return out, nil
}

// RecordImprovement keeps the ledger row in memory, the way the real source
// writes it to the database.
func (f *fakeSource) RecordImprovement(rec SessionImprovement) error {
	if len(f.recordErrs) > 0 {
		err := f.recordErrs[0]
		f.recordErrs = f.recordErrs[1:]
		if err != nil {
			return err
		}
	}
	f.improvements = append(f.improvements, rec)
	return nil
}

// improved reports whether this fake has a ledger row for the session.
func (f *fakeSource) improved(sessionID string) (SessionImprovement, bool) {
	for i := len(f.improvements) - 1; i >= 0; i-- {
		if f.improvements[i].SessionID == sessionID {
			return f.improvements[i], true
		}
	}
	return SessionImprovement{}, false
}

// useFakeModel swaps the summarizer factory and restores the config afterwards.
// fakeSummarizer is kept only because several tests still pass one to
// useFakeModel. The loop no longer calls a model directly — a learning pass
// hands the conversation to a SessionLearner (fakeLearner) — so the type has no
// behaviour left; it is the argument the helper still accepts.
type fakeSummarizer struct {
	reply string
}

// useFakeModel turns the feature on and restores the config afterwards.
//
// It used to swap the summarizer factory as well (the loop called a model
// directly). That path is gone: the pass hands each conversation to a
// SessionLearner, and tests that exercise the pass install a fakeLearner
// instead (see useFakeLearner). The config restore is what still matters here.
func useFakeModel(t *testing.T, _ *fakeSummarizer) {
	t.Helper()
	origCfg := model.ConfigInstance.SelfImprove
	model.ConfigInstance.SelfImprove.Enabled = true
	model.ConfigInstance.SelfImprove.MaxSkillWrites = 5
	t.Cleanup(func() {
		model.ConfigInstance.SelfImprove = origCfg
	})
}

func msgText(role string, id int64, text string) SourceMessage {
	if role == "user" {
		return SourceMessage{ID: id, Role: role, Content: text}
	}
	return SourceMessage{ID: id, Role: role, Content: fmt.Sprintf(`{"blocks":[{"type":"text","text":%q}]}`, text)}
}
func TestRunPass_OneSessionFailsOthersProceed(t *testing.T) {
	useTempDataDir(t)
	t.Cleanup(func() { SetSessionSource(nil) })
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	useFakeLearner(t, &fakeLearner{})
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
	st := m.runPass(context.Background(), 0, 0, nowFixture())
	assert.Equal(t, "ok", st.Status, "one failure is not a failed pass")
	assert.Equal(t, 2, st.Sessions)
	assert.Equal(t, 1, st.FailedSessions)

	bad, ok := src.improved("bad")
	require.True(t, ok, "the failed session still gets a ledger row")
	assert.False(t, bad.OK)
	assert.NotEmpty(t, bad.Error)
	good, ok := src.improved("good")
	require.True(t, ok)
	assert.True(t, good.OK)
}

func TestRunPass_SkipsProcessedAndAppliesCap(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	useFakeLearner(t, &fakeLearner{})
	t.Cleanup(func() { SetSessionSource(nil) })
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "newer", ProjectID: 1}, // has messages past the cursor
			{ID: "a", ProjectID: 1},
			{ID: "b", ProjectID: 1},
			{ID: "c", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{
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
	st := m.runPass(context.Background(), 0, 0, nowFixture())
	assert.Equal(t, 2, st.Sessions, "cap limits the pass")
	assert.Equal(t, 0, st.FailedSessions)
}

func TestRunPass_NoSourceFailsLoud(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(nil)
	m := &Manager{}
	st := m.runPass(context.Background(), 0, 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.NotEmpty(t, st.Error)
}

func nowFixture() time.Time { return time.Date(2026, 12, 14, 3, 0, 0, 0, time.Local) }
func TestRunPass_NoPendingWorkIsOK(t *testing.T) {
	useTempDataDir(t)
	f := &fakeSummarizer{reply: `{"items":[]}`}
	useFakeModel(t, f)
	SetSessionSource(&fakeSource{})
	t.Cleanup(func() { SetSessionSource(nil) })
	st := (&Manager{}).runPass(context.Background(), 0, 0, nowFixture())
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
	st := (&Manager{}).runPass(ctx, 0, 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.Contains(t, st.Error, "超时")
}

func TestRunPass_ListErrorFails(t *testing.T) {
	useTempDataDir(t)
	SetSessionSource(&fakeSource{listErr: errors.New("db locked")})
	t.Cleanup(func() { SetSessionSource(nil) })
	st := (&Manager{}).runPass(context.Background(), 0, 0, nowFixture())
	assert.Equal(t, "failed", st.Status)
	assert.Contains(t, st.Error, "db locked")
}

func TestFallbackMemoryID(t *testing.T) {
	id := fallbackMemoryID(nowFixture())
	assert.Regexp(t, `^mem-20261214-[0-9a-f]{4}$`, id)
}

// TestPendingWork_TakesTheSourceListAsIs pins the new contract: the source has
// already filtered to "sessions that still have work" (never improved, failed
// last time, or new messages), and pendingWork simply hands back what it asked
// for, capped at the limit. The starvation problem the old overscan solved is
// gone with it: the source no longer returns sessions that are already done, so
// there is nothing for them to hide behind.
func TestPendingWork_TakesTheSourceListAsIs(t *testing.T) {
	useTempDataDir(t)
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "fresh", ProjectID: 1},
			{ID: "older", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{},
	}

	got, err := pendingWork(src, 0, 20)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "fresh", got[0].ID, "newest first is the order the source returns")

	capped, err := pendingWork(src, 0, 1)
	require.NoError(t, err)
	require.Len(t, capped, 1)
}

// TestRunPass_RecordsImprovement pins the ledger write: after a session is
// improved, a row saying "improved, N items proposed" is recorded, and that is
// what keeps it out of the next pass.
func TestRunPass_RecordsImprovement(t *testing.T) {
	useTempDataDir(t)
	src := &fakeSource{
		sessions: []SourceSession{{ID: "s1", ProjectID: 7}},
		messages: map[string][]SourceMessage{"s1": {msgText("user", 1, "x")}},
	}
	SetSessionSource(src)
	t.Cleanup(func() { SetSessionSource(nil) })
	useFakeLearner(t, &fakeLearner{})

	(&Manager{}).runPass(context.Background(), 0, 0, nowFixture())

	rec, ok := src.improved("s1")
	require.True(t, ok, "the pass must record the improvement")
	assert.True(t, rec.OK)
	assert.Equal(t, int64(7), rec.ProjectID)
	assert.Equal(t, int64(1), rec.LastMessageID, "the cursor is the last message it read")
}

// ── 本次处理量（limit）与用户停止 ────────────────────────────────────────────

// The run dialog sends a per-pass limit: this pass takes on exactly that many
// sessions even though more are pending. 0 keeps the configured cap.
func TestRunPass_LimitTakesOnExactlyThatMany(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	useFakeLearner(t, &fakeLearner{})
	t.Cleanup(func() { SetSessionSource(nil) })
	model.ConfigInstance.SelfImprove.MaxSessionsPerRun = 5
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "a", ProjectID: 1}, {ID: "b", ProjectID: 1}, {ID: "c", ProjectID: 1}, {ID: "d", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{
			"a": {msgText("user", 1, "a")}, "b": {msgText("user", 1, "b")},
			"c": {msgText("user", 1, "c")}, "d": {msgText("user", 1, "d")},
		},
	}
	SetSessionSource(src)
	st := (&Manager{}).runPass(context.Background(), 1, 2, nowFixture())
	assert.Equal(t, 2, st.Sessions, "the per-pass limit caps this pass")
	// 0 falls back to the configured cap.
	st = (&Manager{}).runPass(context.Background(), 1, 0, nowFixture())
	assert.Equal(t, 4, st.Sessions, "limit 0 falls back to max_sessions_per_run")
}

// 停止 is a normal outcome: the sessions processed keep their ledger rows and
// the run state reads ok with Stopped=true — never "failed".
func TestRunPass_UserStopIsNotAFailure(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	// A learner that blocks until the test releases it, so the stop lands
	// while the first session is still being processed.
	block := make(chan struct{})
	learner := &blockingLearner{entered: make(chan struct{}, 1), release: block}
	orig := DefaultLearner()
	SetSessionLearner(learner)
	t.Cleanup(func() { SetSessionLearner(orig) })
	t.Cleanup(func() { SetSessionSource(nil) })
	src := &fakeSource{
		sessions: []SourceSession{
			{ID: "a", ProjectID: 1}, {ID: "b", ProjectID: 1}, {ID: "c", ProjectID: 1},
		},
		messages: map[string][]SourceMessage{
			"a": {msgText("user", 1, "a")}, "b": {msgText("user", 1, "b")}, "c": {msgText("user", 1, "c")},
		},
	}
	SetSessionSource(src)
	m := &Manager{}
	// The stop must be armed AFTER the pass started (StopPass before run()
	// would hit nothing), so drive run() in the background like RunNow does.
	go func() { _ = m.run(1, 0, false) }()
	// Wait until the learner is inside the first session, then stop.
	<-learner.entered
	require.True(t, m.StopPass(1), "StopPass must find the pass in flight")
	close(block)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m.isRunning() {
		time.Sleep(5 * time.Millisecond)
	}
	require.False(t, m.isRunning())
	st, err := LoadRunState()
	require.NoError(t, err)
	assert.Equal(t, "ok", st.Status, "a user stop is not a failure")
	assert.True(t, st.Stopped, "the stop is visible in the run state")
	// Session a was cancelled mid-flight; the ledger row marks it not-OK so
	// the next pass picks it up again.
	rec, ok := src.improved("a")
	require.True(t, ok)
	assert.False(t, rec.OK, "the interrupted session is retried next time")
	// b and c were never taken on.
	_, ok = src.improved("b")
	assert.False(t, ok, "sessions after the stop were never processed")
}

// blockingLearner blocks inside Learn until released, so a test can stop the
// pass while a session is mid-flight.
type blockingLearner struct {
	entered chan struct{}
	release chan struct{}
}

func (f *blockingLearner) Learn(ctx context.Context, spec LearnSpec) (LearnOutcome, error) {
	f.entered <- struct{}{}
	<-f.release
	// Honor cancellation like the real learner would.
	if err := ctx.Err(); err != nil {
		return LearnOutcome{}, err
	}
	return LearnOutcome{}, nil
}

// StopPass with nothing running reports false rather than pretending to stop.
func TestStopPass_NothingRunningIsFalse(t *testing.T) {
	assert.False(t, (&Manager{}).StopPass(1))
}

// 停止落在最后一个会话上：循环不会再进下一轮去检查 ctx，所以这里必须补一次
// 判断——否则那一轮会被写成普通的 ok/failed（失败时还会显示「全部处理失败」）。
func TestRunPass_UserStopOnTheLastSessionStillCountsAsStopped(t *testing.T) {
	useTempDataDir(t)
	useFakeModel(t, &fakeSummarizer{})
	block := make(chan struct{})
	learner := &blockingLearner{entered: make(chan struct{}, 1), release: block}
	orig := DefaultLearner()
	SetSessionLearner(learner)
	t.Cleanup(func() { SetSessionLearner(orig); SetSessionSource(nil) })
	// 只有一个会话：它就是最后一个。
	src := &fakeSource{
		sessions: []SourceSession{{ID: "only", ProjectID: 1}},
		messages: map[string][]SourceMessage{"only": {msgText("user", 1, "x")}},
	}
	SetSessionSource(src)
	m := &Manager{}
	go func() { _ = m.run(1, 0, false) }()
	<-learner.entered
	require.True(t, m.StopPass(1))
	close(block)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && m.isRunning() {
		time.Sleep(5 * time.Millisecond)
	}
	st, err := LoadRunState()
	require.NoError(t, err)
	assert.True(t, st.Stopped, "a stop during the last session is still a stop")
	assert.Equal(t, "ok", st.Status, "a stop is never a failure")
}

// 运行标志是全进程一个，但停止要认项目：项目 B 的面板不能把项目 A 那一轮停掉。
func TestStopPass_AnotherProjectCannotStopIt(t *testing.T) {
	m := &Manager{}
	m.stateMu.Lock()
	m.running = true
	cancel := func() { t.Log("cancelled") }
	m.passCancel = cancel
	m.passProjectID = 7
	m.stateMu.Unlock()

	assert.False(t, m.StopPass(9), "another project must not stop this pass")
	assert.False(t, m.wasUserStopped(), "and it must not be marked as a user stop")
	assert.True(t, m.StopPass(7), "the owning project can stop it")
	assert.True(t, m.wasUserStopped())
	// 0 means "whatever is running" (the scheduled all-projects pass).
	m2 := &Manager{running: true, passCancel: func() {}, passProjectID: 7}
	assert.True(t, m2.StopPass(0))
}

// StatusOf 告诉前端「这个项目能不能停这一轮」：停止是全进程的，别的项目的
// 面板不该提供停掉别人那一轮的按钮。
func TestStatusOf_ReportsCanStopPerProject(t *testing.T) {
	useTempDataDir(t)
	m := &Manager{}
	assert.False(t, m.StatusOf(3).CanStop, "idle: nothing to stop")
	m.stateMu.Lock()
	m.running = true
	m.passProjectID = 7
	m.passTotal = 4
	m.stateMu.Unlock()
	assert.True(t, m.StatusOf(7).CanStop, "the owning project can stop it")
	assert.False(t, m.StatusOf(3).CanStop, "another project cannot")
	// 定时那趟是全项目的：谁都能停。
	m.stateMu.Lock()
	m.passProjectID = 0
	m.stateMu.Unlock()
	assert.True(t, m.StatusOf(3).CanStop)
}
