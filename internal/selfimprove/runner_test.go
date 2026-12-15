package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
	useFakeLearner(t, &fakeLearner{})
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
