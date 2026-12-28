package deviceaccess

import (
	"database/sql"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// testDeviceDDL mirrors the post-refactor connection_devices table: no
// network_id, and local_id carrying the client's stable installation id with a
// partial unique index over the non-empty values.
const testDeviceDDL = `
CREATE TABLE connection_devices (
    id TEXT PRIMARY KEY,
    local_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('native', 'connector')),
    platform TEXT NOT NULL DEFAULT '',
    capabilities TEXT NOT NULL DEFAULT '[]',
    credential_hash TEXT NOT NULL DEFAULT '',
    name_customized INTEGER NOT NULL DEFAULT 0,
    generation INTEGER NOT NULL DEFAULT 1,
    revoked INTEGER NOT NULL DEFAULT 0,
    last_seen_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX idx_connection_devices_local ON connection_devices(local_id) WHERE local_id != '';
`

func setupDeviceDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(testDeviceDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
}

func countDevices(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM connection_devices").Scan(&n))
	return n
}

func credentialHashOf(t *testing.T, deviceID string) string {
	t.Helper()
	var hash string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT credential_hash FROM connection_devices WHERE id = ?", deviceID).Scan(&hash))
	return hash
}

func TestRegisterDeviceCredentialWithAndWithoutLocalID(t *testing.T) {
	setupDeviceDB(t)

	// A separately deployed connector has no local id, holds a credential and
	// can be authenticated with it.
	c, cred, err := RegisterDeviceCredential("", "工位桥接器", "connector", "linux-amd64", []string{"tcp_probe", "lan_scan"})
	require.NoError(t, err)
	require.Len(t, cred, 64)
	assert.NotEmpty(t, c.ID)
	assert.Equal(t, "", c.LocalID)
	assert.Equal(t, "工位桥接器", c.Name)
	assert.Equal(t, "connector", c.Kind)
	assert.Equal(t, "linux-amd64", c.Platform)
	assert.Equal(t, int64(1), c.Generation)
	assert.False(t, c.Revoked)
	assert.Equal(t, []string{"tcp_probe", "lan_scan"}, c.Capabilities)
	assert.Equal(t, hashCredential(cred), credentialHashOf(t, c.ID), "only the hash is stored")

	auth, err := AuthenticateDevice(cred)
	require.NoError(t, err)
	assert.Equal(t, c.ID, auth.ID)
	assert.Equal(t, "connector", auth.Kind)
	assert.Equal(t, []string{"tcp_probe", "lan_scan"}, auth.Capabilities)
	_, err = AuthenticateDevice(strings.Repeat("0", 64))
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = AuthenticateDevice("too-short")
	assert.ErrorIs(t, err, ErrNotFound)

	// A native client carries its local id; it is persisted and read back.
	n, _, err := RegisterDeviceCredential("install-abc", "我的电脑", "native", "windows", []string{"tcp_stream", "serial"})
	require.NoError(t, err)
	assert.Equal(t, "install-abc", n.LocalID)
	got, err := GetDevice(n.ID)
	require.NoError(t, err)
	assert.Equal(t, "install-abc", got.LocalID)
	assert.Equal(t, "native", got.Kind)
	assert.False(t, got.Online, "no live command channel yet")

	all, err := ListDevices()
	require.NoError(t, err)
	require.Len(t, all, 2)
}

func TestRegisterDeviceRejectsInvalidKindCapabilityAndInput(t *testing.T) {
	setupDeviceDB(t)

	_, err := RegisterDevice("", "bad", "shell", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid, "unknown kind")
	_, err = RegisterDevice("", "", "connector", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid, "empty name")
	_, err = RegisterDevice("", strings.Repeat("长", 101), "connector", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid, "name over 100 runes")
	_, err = RegisterDevice("", "bad", "native", "linux", []string{"shell"})
	assert.ErrorIs(t, err, ErrInvalid, "unknown capability bit")
	_, err = RegisterDevice("", "bad", "native", "linux", []string{"tcp_probe", "tcp_probe"})
	assert.ErrorIs(t, err, ErrInvalid, "duplicate capability bit")
	_, err = RegisterDevice("has space", "bad", "native", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid, "local id with whitespace")
	_, err = RegisterDevice(strings.Repeat("x", maxLocalIDLen+1), "bad", "native", "linux", nil)
	assert.ErrorIs(t, err, ErrInvalid, "local id too long")
	assert.Equal(t, 0, countDevices(t), "no invalid registration is stored")

	// localID is preserved when valid, and name/platform are trimmed.
	d, err := RegisterDevice("local-1", "  device  ", "connector", " linux ", []string{"tcp_stream"})
	require.NoError(t, err)
	assert.Equal(t, "local-1", d.LocalID)
	assert.Equal(t, "device", d.Name)
	assert.Equal(t, "linux", d.Platform)
}

func TestEnsureNativeDeviceInsertsThenReusesSameID(t *testing.T) {
	setupDeviceDB(t)

	first, err := EnsureNativeDevice("install-abc", "书房的电脑", "linux", []string{"tcp_stream", "lan_scan", "bogus", "tcp_stream"})
	require.NoError(t, err)
	assert.NotEmpty(t, first.ID)
	assert.Equal(t, "install-abc", first.LocalID)
	assert.Equal(t, "书房的电脑", first.Name)
	assert.Equal(t, "native", first.Kind)
	assert.Equal(t, "linux", first.Platform)
	assert.Equal(t, int64(1), first.Generation)
	assert.False(t, first.Revoked)
	assert.Equal(t, []string{"tcp_stream", "lan_scan"}, first.Capabilities, "unknown and repeated bits are dropped")
	assert.Equal(t, "", credentialHashOf(t, first.ID), "auto-registration issues no credential")
	require.Equal(t, 1, countDevices(t))

	// A reconnect under the same local id keeps the identity and updates only
	// the supplied fields.
	second, err := EnsureNativeDevice("install-abc", "书房的新名字", "windows", []string{"serial"})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID, "the same local id must resolve to the same device")
	assert.Equal(t, "书房的新名字", second.Name, "an un-customized name follows the reported value")
	assert.Equal(t, "windows", second.Platform)
	assert.Equal(t, []string{"serial"}, second.Capabilities)
	require.Equal(t, 1, countDevices(t), "no second row for the same local id")

	// Empty fields are "not reported": name, platform and capabilities stay.
	third, err := EnsureNativeDevice("install-abc", "", "", nil)
	require.NoError(t, err)
	assert.Equal(t, first.ID, third.ID)
	assert.Equal(t, "书房的新名字", third.Name)
	assert.Equal(t, "windows", third.Platform)
	assert.Equal(t, []string{"serial"}, third.Capabilities)
	require.Equal(t, 1, countDevices(t))

	// A different local id is a different device.
	other, err := EnsureNativeDevice("install-other", "另一台", "macos", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, other.ID)
	require.Equal(t, 2, countDevices(t))

	// The inserted row reads back through the normal device queries.
	got, err := GetDevice(first.ID)
	require.NoError(t, err)
	assert.Equal(t, "install-abc", got.LocalID)
	assert.Equal(t, "native", got.Kind)
}

func TestRenameDeviceCustomizedNameWinsOverReportedName(t *testing.T) {
	setupDeviceDB(t)

	d, err := EnsureNativeDevice("install-abc", "HZ-NET02-0003", "win32-x64", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.False(t, d.NameCustomized)

	renamed, err := RenameDevice(d.ID, "  书房的电脑  ")
	require.NoError(t, err)
	assert.Equal(t, "书房的电脑", renamed.Name, "the name is trimmed")
	assert.True(t, renamed.NameCustomized)
	assert.Equal(t, d.ID, renamed.ID, "renaming never changes the identity")
	assert.Equal(t, "install-abc", renamed.LocalID)

	// A reconnect reporting the machine name must not overwrite the user's name.
	again, err := EnsureNativeDevice("install-abc", "HZ-NET02-0003", "win32-x64", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.Equal(t, "书房的电脑", again.Name, "a customized name wins over the reported name")
	assert.True(t, again.NameCustomized)

	// A standalone bridge reporting its hostname is also a no-op after rename.
	conn, _, err := RegisterDeviceCredential("", "Bridge", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)
	require.NoError(t, ReportDeviceName(conn.ID, "lab-box"))
	got, err := GetDevice(conn.ID)
	require.NoError(t, err)
	assert.Equal(t, "lab-box", got.Name, "an un-customized bridge takes the reported hostname")
	_, err = RenameDevice(conn.ID, "机房那台电脑")
	require.NoError(t, err)
	require.NoError(t, ReportDeviceName(conn.ID, "lab-box-renamed"))
	got, err = GetDevice(conn.ID)
	require.NoError(t, err)
	assert.Equal(t, "机房那台电脑", got.Name, "a customized bridge name is not overwritten by the reported hostname")

	// Validation: empty / over-long names are invalid; unknown id is not found.
	_, err = RenameDevice(d.ID, "   ")
	assert.ErrorIs(t, err, ErrInvalid, "empty name")
	_, err = RenameDevice(d.ID, strings.Repeat("长", 101))
	assert.ErrorIs(t, err, ErrInvalid, "name over 100 runes")
	_, err = RenameDevice("nope", "x")
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = RenameDevice("", "x")
	assert.ErrorIs(t, err, ErrInvalid)

	// ReportDeviceName ignores an empty name and an unknown device.
	require.NoError(t, ReportDeviceName(conn.ID, "   "))
	require.NoError(t, ReportDeviceName("nope", "x"))

	// A revoked (deleted) device is not found: it is no longer in the list, so
	// renaming it must not succeed behind the user's back.
	require.NoError(t, RevokeDevice(conn.ID))
	_, err = RenameDevice(conn.ID, "改名已删设备")
	assert.ErrorIs(t, err, ErrNotFound, "a revoked device cannot be renamed")
	after, err := GetDevice(conn.ID)
	require.NoError(t, err)
	assert.Equal(t, "机房那台电脑", after.Name, "the revoked device keeps its previous name")
}

func TestEnsureNativeDeviceRejectsInvalidLocalID(t *testing.T) {
	setupDeviceDB(t)

	for _, bad := range []string{"", "   ", "has space", "a/b", "a\\b", strings.Repeat("x", maxLocalIDLen+1)} {
		_, err := EnsureNativeDevice(bad, "name", "linux", nil)
		assert.ErrorIs(t, err, ErrInvalid, "%q", bad)
	}
	assert.Equal(t, 0, countDevices(t))
}

// TestEnsureNativeDeviceConcurrentCallIsSerialized: a reconnect storm from the
// same installation must not create two rows (or fail on the unique index).
func TestEnsureNativeDeviceConcurrentCallIsSerialized(t *testing.T) {
	setupDeviceDB(t)

	const n = 4
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := EnsureNativeDevice("install-same", "same", "linux", []string{"tcp_stream"})
			ids[i], errs[i] = d.ID, err
		}(i)
	}
	wg.Wait()

	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i])
	}
	assert.Equal(t, 1, countDevices(t))
}

// TestRevokeDeviceRemovesNativeAndReconnectRestores: a native client can be
// deleted like any device; the next time it connects EnsureNativeDevice clears
// the flag and the same row (same id) comes back.
func TestRevokeDeviceRemovesNativeAndReconnectRestores(t *testing.T) {
	setupDeviceDB(t)

	native, err := EnsureNativeDevice("install-abc", "本机", "linux", []string{"tcp_stream"})
	require.NoError(t, err)
	assert.NoError(t, RevokeDevice(native.ID))
	after, err := GetDevice(native.ID)
	require.NoError(t, err)
	assert.True(t, after.Revoked)
	assert.Equal(t, native.Generation+1, after.Generation, "a delete advances the generation")

	again, err := EnsureNativeDevice("install-abc", "本机", "linux", []string{"tcp_stream"})
	require.NoError(t, err)
	assert.Equal(t, native.ID, again.ID)
	assert.False(t, again.Revoked, "reconnecting brings a deleted client back")

	assert.ErrorIs(t, RevokeDevice("no-such-device"), ErrNotFound)
	assert.ErrorIs(t, RevokeDevice(""), ErrNotFound)
}

func TestConnectorRevokeAdvancesGenerationAndBlocksTouch(t *testing.T) {
	setupDeviceDB(t)

	d, err := RegisterDevice("", "device", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.NoError(t, TouchDevice(d.ID, d.Generation))
	assert.NoError(t, RevokeDevice(d.ID))
	assert.ErrorIs(t, TouchDevice(d.ID, d.Generation), ErrNotFound, "revoked device is not touched")
	devices, err := ListDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.True(t, devices[0].Revoked)
	assert.Equal(t, d.Generation+1, devices[0].Generation)
}

func TestTouchDeviceAndOnlineTracking(t *testing.T) {
	setupDeviceDB(t)

	b := NewBroker()
	restore := SetDefaultBrokerForTest(b)
	defer restore()

	d, err := RegisterDevice("install-1", "device", "native", "linux", nil)
	require.NoError(t, err)
	assert.ErrorIs(t, TouchDevice("missing", 1), ErrNotFound)
	assert.ErrorIs(t, TouchDevice(d.ID, d.Generation+9), ErrNotFound, "a stale generation cannot touch")
	require.NoError(t, TouchDevice(d.ID, d.Generation))

	got, err := GetDevice(d.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, got.LastSeenAt)
	assert.False(t, got.Online, "a heartbeat is not a live command channel")

	sess := b.Attach(d.ID, got.Generation, func(DeviceCommand) bool { return true })
	defer b.Detach(sess)
	got, err = GetDevice(d.ID)
	require.NoError(t, err)
	assert.True(t, got.Online)
	listed, err := ListDevices()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].Online)

	assert.ErrorIs(t, func() error { _, err := GetDevice(""); return err }(), ErrNotFound)
}

func TestHasCapability(t *testing.T) {
	d := Device{Capabilities: []string{"tcp_stream", "serial"}}
	assert.True(t, d.HasCapability("serial"))
	assert.False(t, d.HasCapability("lan_scan"))
}
