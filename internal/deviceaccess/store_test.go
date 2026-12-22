package deviceaccess

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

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
	d, err := RegisterDevice(n.ID, "开发机", "native", "linux", []string{"tcp_probe", "lan_scan", "tcp_stream"})
	require.NoError(t, err)
	assert.NotEmpty(t, d.ID)
	assert.NotEqual(t, "开发机", d.ID)

	s, err := RegisterService(41, d.ID, "SSH", ProtoSSH, ServiceSpec{Host: "192.168.1.10", Port: 22})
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
	d, err := RegisterDevice(n.ID, "device", "native", "linux", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	for _, target := range []struct {
		host string
		port int
	}{
		{"", 22}, {"http://host", 22}, {"localhost/path", 22}, {"0.0.0.0", 22}, {"224.0.0.1", 22}, {"host", 0}, {"host", 65536},
	} {
		_, err := RegisterService(1, d.ID, "bad", ProtoSSH, ServiceSpec{Host: target.host, Port: target.port})
		assert.ErrorIs(t, err, ErrInvalid, "%+v", target)
	}
	_, err = RegisterService(1, d.ID, "web", "http", ServiceSpec{Host: "host", Port: 80})
	assert.ErrorIs(t, err, ErrInvalid, "only ssh and serial protocols exist")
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
	d, err := RegisterDevice(n.ID, "device", "native", "linux", []string{"tcp_stream"})
	require.NoError(t, err)
	s, err := RegisterService(7, d.ID, "SSH", ProtoSSH, ServiceSpec{Host: "dev.local", Port: 22})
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

	// projectID 0 means "installation-wide rows only" (project_id = 0), never
	// "every project": the query has no "? = 0 means no filter" shortcut, so a
	// zero project id cannot read another project's audit log.
	inst, err := ListConnectionEvents(0, 50)
	require.NoError(t, err)
	require.Len(t, inst, 3, "the three installation-wide rows")
	// Newest first.
	assert.Equal(t, "pair", inst[0].Action)
	assert.Equal(t, "revoke", inst[1].Action)

	// Project 7 sees its own row plus the installation-wide ones (project_id 0).
	project7, err := ListConnectionEvents(7, 50)
	require.NoError(t, err)
	for _, ev := range project7 {
		assert.Contains(t, []int64{0, 7}, ev.ProjectID)
	}
	assert.Len(t, project7, 4, "its own probe + the three installation-wide rows")

	// Project 8 does not see project 7's row.
	project8, err := ListConnectionEvents(8, 50)
	require.NoError(t, err)
	for _, ev := range project8 {
		assert.NotEqual(t, int64(7), ev.ProjectID)
	}
	assert.Len(t, project8, 4, "its own probe + the three installation-wide rows")

	// limit is clamped and applied.
	limited, err := ListConnectionEvents(0, 2)
	require.NoError(t, err)
	assert.Len(t, limited, 2)

	// The audit row carries the outcome and actor, and no credential.
	assert.Equal(t, "user", inst[1].Actor)
	assert.True(t, inst[1].OK)
	assert.NotEmpty(t, inst[0].CreatedAt)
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

// TestValidTargetHostRefusesLoopbackAndMetadata pins the SSRF boundary: a
// connector's job is to reach a LAN target, so private ranges stay allowed,
// but the device's own loopback / the cloud metadata link-local address /
// "localhost" are refused.
func TestValidTargetHostRefusesLoopbackAndMetadata(t *testing.T) {
	allowed := []string{"192.168.1.10", "10.0.0.5", "172.16.0.9", "8.8.8.8", "nas.lan", "host-1.example.com"}
	for _, h := range allowed {
		if !validTargetHost(h) {
			t.Errorf("%q must stay allowed (a LAN target is the connector's purpose)", h)
		}
	}
	refused := []string{
		"127.0.0.1", "127.1.2.3", "::1", "0.0.0.0", "::", "224.0.0.1",
		"169.254.169.254", "169.254.0.1", "fe80::1", "ff02::1",
		"localhost", "LOCALHOST", "foo.localhost",
		"::ffff:127.0.0.1", // IPv4-mapped loopback must not slip past
		// inet_aton spellings that net.ParseIP rejects but every resolver
		// turns into an address: 127.1 -> 127.0.0.1, 2130706433 -> 127.0.0.1,
		// 0x7f000001 -> 127.0.0.1, 0177.0.0.1 -> 127.0.0.1, 0 -> 0.0.0.0.
		"127.1", "127.0.1", "2130706433", "0x7f000001", "0177.0.0.1", "0",
		"0x7f.1", "017700000001", "169.254.43518",
	}
	for _, h := range refused {
		if validTargetHost(h) {
			t.Errorf("%q must be refused (loopback/link-local/metadata/multicast)", h)
		}
	}
}

// TestDetailTruncationIsRuneSafe: a multi-byte detail cut at 500 bytes would
// leave invalid UTF-8 in the audit table.
func TestDetailTruncationIsRuneSafe(t *testing.T) {
	setupDeviceDB(t)
	long := strings.Repeat("中", 600) // 1800 bytes, 600 runes
	require.NoError(t, RecordConnectionEvent(ConnectionEvent{DeviceID: "d1", Action: "scan", Detail: long}))
	events, err := ListConnectionEvents(0, 5)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, 500, len([]rune(events[0].Detail)))
	assert.True(t, utf8.ValidString(events[0].Detail), "truncated detail must stay valid UTF-8")
}
