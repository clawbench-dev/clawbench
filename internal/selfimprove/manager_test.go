package selfimprove

import (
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
