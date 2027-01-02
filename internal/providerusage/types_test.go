package providerusage

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func floatPtr(v float64) *float64 { return &v }

func TestMonitorNormalized_DefaultsAndClamps(t *testing.T) {
	m := Monitor{}.Normalized()
	assert.Equal(t, ProviderCommand, m.Provider)
	assert.Equal(t, DefaultIntervalSeconds, m.IntervalSeconds)
	assert.Equal(t, DefaultTimeoutSeconds, m.TimeoutSeconds)
	assert.Equal(t, 0, m.NotifyThreshold)

	// Whitespace is trimmed everywhere.
	m = Monitor{Name: "  a  ", Provider: "  CLAUDE ", Command: "  echo 1 ", Secret: " s "}.Normalized()
	assert.Equal(t, "a", m.Name)
	assert.Equal(t, ProviderClaude, m.Provider)
	assert.Equal(t, "echo 1", m.Command)
	assert.Equal(t, "s", m.Secret)

	// Below-minimum values clamp up.
	m = Monitor{IntervalSeconds: 1, TimeoutSeconds: 0}.Normalized()
	assert.Equal(t, MinIntervalSeconds, m.IntervalSeconds)
	assert.Equal(t, DefaultTimeoutSeconds, m.TimeoutSeconds)

	m = Monitor{IntervalSeconds: MinIntervalSeconds - 1}.Normalized()
	assert.Equal(t, MinIntervalSeconds, m.IntervalSeconds)

	m = Monitor{TimeoutSeconds: -5}.Normalized()
	assert.Equal(t, DefaultTimeoutSeconds, m.TimeoutSeconds)

	m = Monitor{TimeoutSeconds: 0, IntervalSeconds: 10}.Normalized()
	assert.Equal(t, DefaultTimeoutSeconds, m.TimeoutSeconds)

	// Above-maximum values clamp down.
	m = Monitor{IntervalSeconds: MaxIntervalSeconds + 1, TimeoutSeconds: MaxTimeoutSeconds + 1}.Normalized()
	assert.Equal(t, MaxIntervalSeconds, m.IntervalSeconds)
	assert.Equal(t, MaxTimeoutSeconds, m.TimeoutSeconds)

	// Timeout below min but > 0 clamps to min (reachable only via explicit tiny value).
	m = Monitor{TimeoutSeconds: 1}.Normalized()
	assert.Equal(t, MinTimeoutSeconds, m.TimeoutSeconds)

	// Threshold clamps to [0, 100].
	assert.Equal(t, 0, Monitor{NotifyThreshold: -3}.Normalized().NotifyThreshold)
	assert.Equal(t, 100, Monitor{NotifyThreshold: 300}.Normalized().NotifyThreshold)
	assert.Equal(t, 80, Monitor{NotifyThreshold: 80}.Normalized().NotifyThreshold)
}

func TestValidateMonitor_ErrorBranches(t *testing.T) {
	assert.Error(t, ValidateMonitor(Monitor{Name: "", Provider: ProviderClaude}))

	longName := make([]rune, 101)
	for i := range longName {
		longName[i] = '名'
	}
	err := ValidateMonitor(Monitor{Name: string(longName), Provider: ProviderClaude})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too long")

	assert.Error(t, ValidateMonitor(Monitor{Name: "x", Provider: "bogus"}))

	longCmd := make([]byte, 8193)
	for i := range longCmd {
		longCmd[i] = 'a'
	}
	err = ValidateMonitor(Monitor{Name: "x", Provider: ProviderCommand, Command: string(longCmd)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "command is too long")

	// Exactly 100 runes is allowed (boundary).
	assert.NoError(t, ValidateMonitor(Monitor{Name: string(longName[:100]), Provider: ProviderClaude}))
}

func TestIsValidProvider(t *testing.T) {
	for _, p := range []string{
		ProviderCommand, ProviderClaude, ProviderCodex, ProviderCodeBuddy,
		ProviderOpenCodeGo, ProviderKimi, ProviderGLM, ProviderMiniMax,
	} {
		assert.True(t, IsValidProvider(p), p)
	}
	assert.False(t, IsValidProvider(""))
	assert.False(t, IsValidProvider("nope"))
}

func TestWindowNormalize(t *testing.T) {
	var nilWindow *Window
	assert.NoError(t, nilWindow.Normalize())

	// Status-only window is allowed.
	w := &Window{Status: "unlimited"}
	assert.NoError(t, w.Normalize())
	assert.Equal(t, "unlimited", w.Status)

	// Missing everything is rejected.
	assert.Error(t, (&Window{}).Normalize())

	// NaN / Inf are rejected.
	assert.Error(t, (&Window{UsedPercent: floatPtr(math.NaN())}).Normalize())
	assert.Error(t, (&Window{UsedPercent: floatPtr(math.Inf(1))}).Normalize())

	// Status is derived from the percentage; unit is lowercased; resetsAt is
	// normalized to UTC RFC3339.
	w = &Window{UsedPercent: floatPtr(85), Unit: " CREDITS ", ResetsAt: "2027-01-02T10:00:00+08:00"}
	require.NoError(t, w.Normalize())
	assert.Equal(t, "credits", w.Unit)
	assert.Equal(t, "warning", w.Status)
	assert.Equal(t, "2027-01-02T02:00:00Z", w.ResetsAt)

	// An unparseable resetsAt is left untouched.
	w = &Window{UsedPercent: floatPtr(10), ResetsAt: "not-a-time"}
	require.NoError(t, w.Normalize())
	assert.Equal(t, "not-a-time", w.ResetsAt)
	assert.Equal(t, "ok", w.Status)

	// Explicit status is preserved.
	w = &Window{UsedPercent: floatPtr(10), Status: "custom"}
	require.NoError(t, w.Normalize())
	assert.Equal(t, "custom", w.Status)

	// Percent derived from used/limit.
	w = &Window{Used: floatPtr(30), Limit: floatPtr(100)}
	require.NoError(t, w.Normalize())
	require.NotNil(t, w.UsedPercent)
	assert.InDelta(t, 30, *w.UsedPercent, 0.001)
	assert.Equal(t, 70.0, *w.Remaining)

	// Remaining derived from used/limit even when usedPercent already present.
	w = &Window{UsedPercent: floatPtr(20), Used: floatPtr(20), Limit: floatPtr(100)}
	require.NoError(t, w.Normalize())
	assert.Equal(t, 80.0, *w.Remaining)
}

func TestWindowFillDerived(t *testing.T) {
	// No limit -> nothing derived.
	w := &Window{Used: floatPtr(5)}
	w.fillDerived()
	assert.Nil(t, w.UsedPercent)
	assert.Nil(t, w.Remaining)

	// Limit 0 -> percent not derived but remaining still derived.
	w = &Window{Used: floatPtr(5), Limit: floatPtr(0)}
	w.fillDerived()
	assert.Nil(t, w.UsedPercent)
	assert.Equal(t, -5.0, *w.Remaining)

	// Used derived from limit - remaining.
	w = &Window{Limit: floatPtr(100), Remaining: floatPtr(25)}
	w.fillDerived()
	require.NotNil(t, w.Used)
	assert.Equal(t, 75.0, *w.Used)
	assert.Nil(t, w.UsedPercent)
}

func TestStatusForPercent(t *testing.T) {
	assert.Equal(t, "ok", statusForPercent(0))
	assert.Equal(t, "ok", statusForPercent(79.9))
	assert.Equal(t, "warning", statusForPercent(80))
	assert.Equal(t, "warning", statusForPercent(99.9))
	assert.Equal(t, statusExhausted, statusForPercent(100))
	assert.Equal(t, statusExhausted, statusForPercent(150))
}

func TestSnapshotNormalize(t *testing.T) {
	// Nil windows map gets filled with the three fixed keys.
	s := &Snapshot{}
	s.Normalize()
	assert.Contains(t, s.Windows, Window5h)
	assert.Contains(t, s.Windows, WindowWeek)
	assert.Contains(t, s.Windows, WindowMonth)
	assert.Nil(t, s.Windows[Window5h])

	// Missing fixed keys are added; present keys are normalized; extras are sorted.
	s = &Snapshot{
		Windows: map[string]*Window{Window5h: {UsedPercent: floatPtr(90)}},
		Extras: []*Window{
			{Label: "zeta", UsedPercent: floatPtr(10)},
			{Label: "alpha", UsedPercent: floatPtr(20)},
		},
		Balances: []*Window{{Label: "b", Used: floatPtr(1), Limit: floatPtr(10)}},
	}
	s.Normalize()
	assert.Contains(t, s.Windows, WindowWeek)
	assert.Contains(t, s.Windows, WindowMonth)
	assert.Equal(t, "warning", s.Windows[Window5h].Status)
	require.Len(t, s.Extras, 2)
	assert.Equal(t, "alpha", s.Extras[0].Label)
	assert.Equal(t, "zeta", s.Extras[1].Label)
	require.Len(t, s.Balances, 1)
	assert.InDelta(t, 10, *s.Balances[0].UsedPercent, 0.001)
}

func TestParseCommandOutput_MoreBranches(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

	// Empty output.
	_, err := ParseCommandOutput([]byte("   \n"), 1, now)
	assert.Error(t, err)

	// Nil window entry is skipped.
	snap, err := ParseCommandOutput([]byte(`{"windows":{"5h":null}}`), 1, now)
	require.NoError(t, err)
	assert.Nil(t, snap.Windows[Window5h])

	// Unknown window key with no label defaults its label to the key.
	snap, err = ParseCommandOutput([]byte(`{"windows":{"custom":{"usedPercent":40}}}`), 1, now)
	require.NoError(t, err)
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, "custom", snap.Extras[0].Label)

	// Invalid fixed window.
	_, err = ParseCommandOutput([]byte(`{"windows":{"5h":{"unit":"x"}}}`), 1, now)
	assert.Error(t, err)

	// Invalid extra.
	_, err = ParseCommandOutput([]byte(`{"extras":[{"label":"x"}]}`), 1, now)
	assert.Error(t, err)

	// Invalid balance.
	_, err = ParseCommandOutput([]byte(`{"balances":[{"label":"x"}]}`), 1, now)
	assert.Error(t, err)

	// Aliases are case/whitespace-insensitive.
	snap, err = ParseCommandOutput([]byte(`{"windows":{" FIVE_HOUR ":{"usedPercent":5},"30D":{"usedPercent":6},"7d":{"usedPercent":7}}}`), 1, now)
	require.NoError(t, err)
	assert.NotNil(t, snap.Windows[Window5h])
	assert.NotNil(t, snap.Windows[WindowWeek])
	assert.NotNil(t, snap.Windows[WindowMonth])

	// Percent triggers exhausted status.
	snap, err = ParseCommandOutput([]byte(`{"windows":{"5h":{"usedPercent":100}}}`), 1, now)
	require.NoError(t, err)
	assert.Equal(t, statusExhausted, snap.Windows[Window5h].Status)
}

func TestParseTime(t *testing.T) {
	_, err := ParseTime("")
	assert.Error(t, err)

	got, err := ParseTime(" 2027-01-02T03:04:05Z ")
	require.NoError(t, err)
	assert.Equal(t, time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), got)

	got, err = ParseTime("1700000000")
	require.NoError(t, err)
	assert.Equal(t, time.Unix(1700000000, 0), got)

	got, err = ParseTime("1700000000000")
	require.NoError(t, err)
	assert.Equal(t, time.UnixMilli(1700000000000), got)

	_, err = ParseTime("0")
	assert.Error(t, err)

	_, err = ParseTime("not-a-time")
	assert.Error(t, err)
}

func TestTimeFromUnixPtrs(t *testing.T) {
	assert.Equal(t, "", timeFromUnixPtr(nil))
	assert.Equal(t, "", timeFromUnixPtr(floatPtr(0)))
	assert.Equal(t, "", timeFromUnixPtr(floatPtr(-1)))
	assert.Equal(t, time.Unix(1700000000, 0).UTC().Format(time.RFC3339), timeFromUnixPtr(floatPtr(1700000000)))

	assert.Equal(t, "", timeFromUnixMilliPtr(nil))
	assert.Equal(t, "", timeFromUnixMilliPtr(floatPtr(0)))
	assert.Equal(t, "", timeFromUnixMilliPtr(floatPtr(-1)))
	assert.Equal(t, time.UnixMilli(1700000000000).UTC().Format(time.RFC3339), timeFromUnixMilliPtr(floatPtr(1700000000000)))
}
