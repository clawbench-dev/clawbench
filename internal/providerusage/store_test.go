package providerusage

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateMonitor_ValidationFailures(t *testing.T) {
	setupDB(t)

	_, err := CreateMonitor(Monitor{Name: "", Provider: ProviderClaude})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)

	_, err = CreateMonitor(Monitor{Name: "x", Provider: "unknown"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)

	_, err = CreateMonitor(Monitor{Name: "x", Provider: ProviderCommand})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestUpdateMonitor_ErrorsAndAllFields(t *testing.T) {
	setupDB(t)

	// Updating a missing monitor returns ErrNotFound.
	name := "whatever"
	_, err := UpdateMonitor(999, MonitorPatch{Name: &name})
	assert.ErrorIs(t, err, ErrNotFound)

	a, err := CreateMonitor(Monitor{Name: "alpha", Provider: ProviderCommand, Command: "echo 1", Secret: "s1"})
	require.NoError(t, err)
	_, err = CreateMonitor(Monitor{Name: "beta", Provider: ProviderClaude})
	require.NoError(t, err)

	// Invalid patch (unknown provider) is rejected.
	bad := "bogus"
	_, err = UpdateMonitor(a.ID, MonitorPatch{Provider: &bad})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)

	// Renaming onto an existing name is rejected.
	taken := "BETA"
	_, err = UpdateMonitor(a.ID, MonitorPatch{Name: &taken})
	assert.ErrorIs(t, err, ErrNameTaken)

	// Patch every field at once.
	newName := "alpha2"
	newProvider := ProviderGLM
	newCmd := "echo 2"
	newSecret := "s2"
	interval := 30
	timeout := 15
	enabled := true
	threshold := 70
	notifyExhausted := true
	updated, err := UpdateMonitor(a.ID, MonitorPatch{
		Name:            &newName,
		Provider:        &newProvider,
		Command:         &newCmd,
		Secret:          &newSecret,
		IntervalSeconds: &interval,
		TimeoutSeconds:  &timeout,
		Enabled:         &enabled,
		NotifyThreshold: &threshold,
		NotifyExhausted: &notifyExhausted,
	})
	require.NoError(t, err)
	assert.Equal(t, newName, updated.Name)
	assert.Equal(t, newProvider, updated.Provider)
	assert.Equal(t, newCmd, updated.Command)
	assert.Equal(t, newSecret, updated.Secret)
	assert.True(t, updated.HasSecret)
	assert.Equal(t, interval, updated.IntervalSeconds)
	assert.Equal(t, timeout, updated.TimeoutSeconds)
	assert.True(t, updated.Enabled)
	assert.Equal(t, threshold, updated.NotifyThreshold)
	assert.True(t, updated.NotifyExhausted)

	// Disabling via patch.
	disabled := false
	updated, err = UpdateMonitor(a.ID, MonitorPatch{Enabled: &disabled})
	require.NoError(t, err)
	assert.False(t, updated.Enabled)

	// ClearSecret wins over Secret.
	replacement := "ignored"
	updated, err = UpdateMonitor(a.ID, MonitorPatch{Secret: &replacement, ClearSecret: true})
	require.NoError(t, err)
	assert.Empty(t, updated.Secret)
	assert.False(t, updated.HasSecret)

	// Clearing then setting works again.
	updated, err = UpdateMonitor(a.ID, MonitorPatch{Secret: &replacement})
	require.NoError(t, err)
	assert.Equal(t, replacement, updated.Secret)
}

func TestDeleteMonitor_NotFound(t *testing.T) {
	setupDB(t)
	err := DeleteMonitor(12345)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestMonitorNameTaken(t *testing.T) {
	setupDB(t)
	assert.False(t, monitorNameTaken("nope", 0))
	mon, err := CreateMonitor(Monitor{Name: "Dup", Provider: ProviderClaude})
	require.NoError(t, err)
	assert.True(t, monitorNameTaken("dup", 0))
	assert.False(t, monitorNameTaken("dup", mon.ID))
}

func TestSaveNotifyState(t *testing.T) {
	setupDB(t)
	mon, err := CreateMonitor(Monitor{Name: "n", Provider: ProviderClaude})
	require.NoError(t, err)
	require.NoError(t, SaveNotifyState(mon.ID, `{"5h":"warning"}`))
	got, err := GetMonitor(mon.ID)
	require.NoError(t, err)
	assert.Equal(t, `{"5h":"warning"}`, got.NotifyState)
}

func TestListMonitors_EmptyAndOrder(t *testing.T) {
	setupDB(t)
	list, err := ListMonitors()
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = CreateMonitor(Monitor{Name: "first", Provider: ProviderClaude})
	require.NoError(t, err)
	_, err = CreateMonitor(Monitor{Name: "second", Provider: ProviderClaude})
	require.NoError(t, err)
	list, err = ListMonitors()
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "first", list[0].Name)
	assert.Equal(t, "second", list[1].Name)
}

func TestIsUniqueConstraint(t *testing.T) {
	assert.False(t, isUniqueConstraint(nil))
	assert.False(t, isUniqueConstraint(errors.New("other error")))
	assert.True(t, isUniqueConstraint(errors.New("UNIQUE constraint failed: usage_monitors.name")))
	assert.True(t, isUniqueConstraint(errors.New("duplicate key")))
}

func TestStore_ClosedDBErrorBranches(t *testing.T) {
	db := setupDB(t)
	mon, err := CreateMonitor(Monitor{Name: "c", Provider: ProviderClaude})
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = ListMonitors()
	assert.Error(t, err)

	_, err = GetMonitor(mon.ID)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotFound)

	_, err = CreateMonitor(Monitor{Name: "d", Provider: ProviderClaude})
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrNameTaken)

	assert.Error(t, DeleteMonitor(mon.ID))
	assert.Error(t, SaveNotifyState(mon.ID, "{}"))
}
