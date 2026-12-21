package deviceaccess

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupDeviceDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
}

func TestRegisterAndListDeviceServiceScopedToProject(t *testing.T) {
	setupDeviceDB(t)
	n, err := CreateNetwork("办公室")
	require.NoError(t, err)
	d, err := RegisterDevice(n.ID, "开发机", "native", "linux", []string{"tcp_probe", "lan_scan"})
	require.NoError(t, err)
	assert.NotEmpty(t, d.ID)
	assert.NotEqual(t, "开发机", d.ID)

	s, err := RegisterService(41, d.ID, "SSH", "192.168.1.10", 22, "ssh")
	require.NoError(t, err)
	got, err := ListDeviceServices(41, d.ID)
	require.NoError(t, err)
	require.Equal(t, []Service{s}, got)
	otherProject, err := ListDeviceServices(42, d.ID)
	require.NoError(t, err)
	assert.Empty(t, otherProject)
	_, err = GetDeviceService(42, s.ID)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestDeviceRegistrationRejectsInvalidKindCapabilityAndTarget(t *testing.T) {
	setupDeviceDB(t)
	n, err := CreateNetwork("home")
	require.NoError(t, err)
	_, err = RegisterDevice(n.ID, "bad", "shell", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid)
	_, err = RegisterDevice(n.ID, "bad", "native", "linux", []string{"shell"})
	assert.ErrorIs(t, err, ErrInvalid)
	d, err := RegisterDevice(n.ID, "device", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	for _, target := range []struct {
		host string
		port int
	}{
		{"", 22}, {"http://host", 22}, {"localhost/path", 22}, {"0.0.0.0", 22}, {"224.0.0.1", 22}, {"host", 0}, {"host", 65536},
	} {
		_, err := RegisterService(1, d.ID, "bad", target.host, target.port, "ssh")
		assert.ErrorIs(t, err, ErrInvalid, "%+v", target)
	}
	_, err = RegisterService(1, d.ID, "web", "host", 80, "http")
	assert.ErrorIs(t, err, ErrInvalid, "first release only permits SSH TCP reachability")
}

func TestDeviceRevokeAdvancesGenerationAndBlocksTouch(t *testing.T) {
	setupDeviceDB(t)
	n, err := CreateNetwork("home")
	require.NoError(t, err)
	d, err := RegisterDevice(n.ID, "device", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.NoError(t, TouchDevice(d.ID, d.Generation))
	assert.NoError(t, RevokeDevice(d.ID))
	assert.ErrorIs(t, TouchDevice(d.ID, d.Generation), ErrNotFound)
	devices, err := ListDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.True(t, devices[0].Revoked)
	assert.Equal(t, d.Generation+1, devices[0].Generation)
}

func TestDeleteServiceCannotCrossProjectBoundary(t *testing.T) {
	setupDeviceDB(t)
	n, err := CreateNetwork("home")
	require.NoError(t, err)
	d, err := RegisterDevice(n.ID, "device", "native", "linux", nil)
	require.NoError(t, err)
	s, err := RegisterService(7, d.ID, "SSH", "dev.local", 22, "ssh")
	require.NoError(t, err)
	assert.ErrorIs(t, DeleteDeviceService(8, s.ID), ErrNotFound)
	_, err = GetDeviceService(7, s.ID)
	assert.NoError(t, err)
	assert.NoError(t, DeleteDeviceService(7, s.ID))
	assert.ErrorIs(t, DeleteDeviceService(7, s.ID), ErrNotFound)
}

func TestConnectionEventsAreRecordedFilteredAndBounded(t *testing.T) {
	setupDeviceDB(t)
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "scan", Actor: "mcp", OK: true, Detail: "subnet=10.0.0.0/24; devices=2"}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{ProjectID: 7, DeviceID: "d1", ServiceID: "s1", Action: "probe", Actor: "user", OK: false, Detail: "via=server"}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{ProjectID: 8, DeviceID: "d2", ServiceID: "s2", Action: "probe", Actor: "user", OK: true}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "revoke", Actor: "user", OK: true}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "pair", Actor: "device", OK: true, Detail: "kind=connector"}))

	// An unknown action is rejected rather than silently stored.
	require.ErrorIs(t, RecordConnectionEvent(ConnectionEvent{Action: "shell"}), ErrInvalid)

	all, err := ListConnectionEvents(0, 50)
	require.NoError(t, err)
	require.Len(t, all, 5)
	// Newest first.
	assert.Equal(t, "pair", all[0].Action)
	assert.Equal(t, "revoke", all[1].Action)

	// Project 7 sees its own row plus the installation-wide ones (project_id 0).
	project7, err := ListConnectionEvents(7, 50)
	require.NoError(t, err)
	for _, ev := range project7 {
		assert.Contains(t, []int64{0, 7}, ev.ProjectID)
	}
	assert.Len(t, project7, 4, "its own probe + the three installation-wide rows")

	// limit is clamped and applied.
	limited, err := ListConnectionEvents(0, 2)
	require.NoError(t, err)
	assert.Len(t, limited, 2)

	// The audit row carries the outcome and actor, and no credential.
	assert.Equal(t, "user", all[1].Actor)
	assert.True(t, all[1].OK)
	assert.NotEmpty(t, all[0].CreatedAt)
}

// TestConnectionEventsAcceptConnectAndDisconnect: the command-channel up/down
// actions are audited too, and the list can be narrowed to one device.
func TestConnectionEventsAcceptConnectAndDisconnect(t *testing.T) {
	setupDeviceDB(t)
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "connect", Actor: "device", OK: true, Detail: "kind=connector; generation=1"}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d2", Action: "connect", Actor: "device", OK: true}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "disconnect", Actor: "device", OK: true}))
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "stream", Actor: "user", OK: true, Detail: "open"}))

	all, err := ListConnectionEvents(0, 50)
	require.NoError(t, err)
	require.Len(t, all, 4)

	onlyD1, err := ListConnectionEventsFor(0, "d1", 50)
	require.NoError(t, err)
	require.Len(t, onlyD1, 3)
	for _, ev := range onlyD1 {
		assert.Equal(t, "d1", ev.DeviceID)
	}

	// An empty device filter is "no filter", not "device with the empty id".
	unfiltered, err := ListConnectionEventsFor(0, "", 50)
	require.NoError(t, err)
	assert.Len(t, unfiltered, 4)
}

// TestPruneConnectionEvents drops only rows past the retention window.
func TestPruneConnectionEvents(t *testing.T) {
	setupDeviceDB(t)
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "scan", Actor: "user", OK: true}))
	// Backdate one row far enough that the default window must remove it.
	_, err := store.WriteExec(
		"UPDATE device_connection_events SET created_at = datetime('now', '-500 days') WHERE id = 1")
	require.NoError(t, err)
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "probe", Actor: "user", OK: true}))

	removed, err := PruneConnectionEvents(ConnectionEventRetentionDays)
	require.NoError(t, err)
	assert.Equal(t, int64(1), removed, "only the backdated row is past the window")

	left, err := ListConnectionEvents(0, 50)
	require.NoError(t, err)
	assert.Len(t, left, 1)
	assert.Equal(t, "probe", left[0].Action)

	// A zero retention falls back to the default window rather than deleting
	// everything (the "0 = keep forever" reading would silently wipe the log).
	removed, err = PruneConnectionEvents(0)
	require.NoError(t, err)
	assert.Equal(t, int64(0), removed)
}
