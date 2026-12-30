package portregistry

import (
	"database/sql"
	"fmt"
	"net"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/model"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getFreePort returns a free TCP port on localhost.
func getFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewProxyRegistry(0)
	// Every registry installs a global device-attach hook; tear it down with
	// the test so hooks of earlier tests cannot react to a later test's
	// device sessions (they would dispatch commands to a stale fake bridge).
	t.Cleanup(r.Stop)
	return r
}

// isPortRegistered is a test helper that checks if a port is in the registry via ListPorts.
func isPortRegistered(r *Registry, port int) bool {
	for _, p := range r.ListPorts() {
		if p.Port == port {
			return true
		}
	}
	return false
}

// getPortProtocol is a test helper that returns the protocol for a registered port.
func getPortProtocol(r *Registry, port int) string {
	for _, p := range r.ListPorts() {
		if p.Port == port {
			return p.Protocol
		}
	}
	return ""
}

func TestProxyRegistry_RegisterPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "test", "http", "")
	assert.NoError(t, err)
	assert.True(t, isPortRegistered(r, 8080))
}

func TestProxyRegistry_RegisterPort_Invalid(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	tests := []struct {
		name string
		port int
	}{
		{"zero", 0},
		{"negative", -1},
		{"too large", 70000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := r.RegisterPort(tt.port, "", "", "", "")
			assert.Error(t, err)
		})
	}
}

func TestProxyRegistry_RegisterPort_Duplicate(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	localPort1, err := r.RegisterPort(3000, "", "first", "", "")
	assert.NoError(t, err)

	// Duplicate (same port + same host) should be idempotent — return existing localPort
	localPort2, err := r.RegisterPort(3000, "", "second", "", "")
	assert.NoError(t, err)
	assert.Equal(t, localPort1, localPort2, "duplicate registration should return same localPort")
}

func TestProxyRegistry_UnregisterPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, _ = r.RegisterPort(9090, "", "metrics", "", "")

	err := r.UnregisterPort(9090)
	assert.NoError(t, err)
	assert.False(t, isPortRegistered(r, 9090))
}

func TestProxyRegistry_UnregisterPort_NotRegistered(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	err := r.UnregisterPort(9999)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not registered")
}

func TestProxyRegistry_RebindPort_MovesKeyAndKeepsFields(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPort(5173, "", "Vite Dev", "https", "")
	assert.NoError(t, err)

	assert.NoError(t, r.RebindPort(local, local+1))

	// Old key gone, new key present.
	assert.Nil(t, r.ports[local], "the old local port must no longer be registered")
	moved := r.ports[local+1]
	assert.NotNil(t, moved)
	// Target and metadata are untouched — only the listen port moved.
	assert.Equal(t, 5173, moved.Port)
	assert.Equal(t, "Vite Dev", moved.Name)
	assert.Equal(t, "tcp", moved.Protocol)
	assert.Equal(t, local+1, moved.LocalPort, "the struct's own field must track the new key")
}

func TestProxyRegistry_RebindPort_NotFound(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	err := r.RebindPort(9999, 10000)
	assert.ErrorIs(t, err, ErrRebindPortNotFound)
}

func TestProxyRegistry_RebindPort_TargetTaken(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	first, err := r.RegisterPort(5173, "", "one", "", "")
	assert.NoError(t, err)
	second, err := r.RegisterPort(8080, "", "two", "", "")
	assert.NoError(t, err)

	// Moving `first` onto `second`'s key must be refused with the retryable
	// sentinel, not silently overwrite the other mapping.
	err = r.RebindPort(first, second)
	assert.ErrorIs(t, err, ErrRebindTargetTaken)
	// Both entries survive.
	assert.NotNil(t, r.ports[first])
	assert.NotNil(t, r.ports[second])
}

func TestProxyRegistry_RebindPort_SamePortIsNoOp(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPort(5173, "", "one", "", "")
	assert.NoError(t, err)
	assert.NoError(t, r.RebindPort(local, local))
	assert.NotNil(t, r.ports[local])
}

func TestProxyRegistry_RebindPort_RejectsReverse(t *testing.T) {
	// A reverse mapping's localPort is the SERVER-side bind port chosen by
	// allocateServerPort; the client never rebinds it, so a request to do so is
	// a caller bug and must not silently move the server's listener.
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPort(5173, "", "rev", "", model.DirectionReverse)
	assert.NoError(t, err)
	err = r.RebindPort(local, local+1)
	assert.Error(t, err)
	assert.Nil(t, r.ports[local+1])
}

func TestProxyRegistry_RebindPort_PersistsUnderNewKey(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	local, err := r.RegisterPort(5173, "", "Vite Dev", "http", "")
	assert.NoError(t, err)
	assert.NoError(t, r.RebindPort(local, local+1))

	// The DB row must move with the registry key, or a restart would resurrect
	// the stale port and drop the live one.
	var newCount, oldCount int
	assert.NoError(t, testDB.QueryRow("SELECT COUNT(*) FROM forwarded_ports WHERE local_port = ?", local+1).Scan(&newCount))
	assert.NoError(t, testDB.QueryRow("SELECT COUNT(*) FROM forwarded_ports WHERE local_port = ?", local).Scan(&oldCount))
	assert.Equal(t, 1, newCount)
	assert.Equal(t, 0, oldCount)
}

func TestProxyRegistry_ListPorts_Sorted(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, _ = r.RegisterPort(8080, "", "api", "", "")
	_, _ = r.RegisterPort(3000, "", "app", "", "")
	_, _ = r.RegisterPort(5173, "", "vite", "", "")

	ports := r.ListPorts()
	assert.Len(t, ports, 3)
	assert.Equal(t, 3000, ports[0].Port)
	assert.Equal(t, 5173, ports[1].Port)
	assert.Equal(t, 8080, ports[2].Port)
}

func TestProxyRegistry_ListPorts_Empty(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	ports := r.ListPorts()
	assert.Empty(t, ports)
}

func TestProxyRegistry_IsPortAllowed(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	assert.False(t, isPortRegistered(r, 8080))
	_, _ = r.RegisterPort(8080, "", "", "", "")
	assert.True(t, isPortRegistered(r, 8080))
}

func TestIsPortInRange(t *testing.T) {
	tests := []struct {
		name     string
		port     int
		rangeStr string
		expected bool
	}{
		{"in range", 3000, "1024-65535", true},
		{"below range", 80, "1024-65535", false},
		{"above range", 70000, "1024-65535", false},
		{"exact match", 8080, "3000,8080,9090", true},
		{"not in list", 4000, "3000,8080,9090", false},
		{"mixed range+single in range", 5000, "1024-5000,8080", true},
		{"mixed range+single exact", 8080, "1024-5000,8080", true},
		{"mixed range+single not match", 6000, "1024-5000,8080", false},
		{"empty range allows all", 1234, "", true},
		{"boundary low", 1024, "1024-65535", true},
		{"boundary high", 65535, "1024-65535", true},
		{"just below boundary", 1023, "1024-65535", false},
		{"just above boundary", 65536, "1024-65535", false},
		{"single port match", 3000, "3000", true},
		{"single port no match", 3001, "3000", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isPortInRange(tt.port, tt.rangeStr)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestProxyRegistry_RegisterPort_Protocol(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(4443, "", "secure", "https", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "tcp", ports[0].Protocol)

	_, err = r.RegisterPort(8080, "", "plain", "http", "")
	assert.NoError(t, err)

	protocol := getPortProtocol(r, 4443)
	assert.Equal(t, "tcp", protocol)

	protocol = getPortProtocol(r, 8080)
	assert.Equal(t, "tcp", protocol)

	// An unregistered port has no mapping at all
	protocol = getPortProtocol(r, 9999)
	assert.Equal(t, "", protocol)
}

func TestProxyRegistry_RegisterPort_InvalidProtocolDefaultsToHTTP(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "test", "ftp", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Equal(t, "tcp", ports[0].Protocol) // unknown protocols clamp to tcp
}

// --- DB Persistence Tests ---

// setupTestDB creates an in-memory SQLite database with the forwarded_ports table.
func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA journal_mode=WAL")
	assert.NoError(t, err)
	_, err = db.Exec("PRAGMA busy_timeout=5000")
	assert.NoError(t, err)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS forwarded_ports (
			local_port INTEGER PRIMARY KEY,
			port INTEGER NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http',
			direction TEXT NOT NULL DEFAULT 'forward',
			enabled INTEGER NOT NULL DEFAULT 1,
			source TEXT NOT NULL DEFAULT 'manual',
			target_kind TEXT NOT NULL DEFAULT 'local',
			device_id TEXT NOT NULL DEFAULT '',
			serial_spec TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)

	return db
}

func TestProxyRegistry_PortPersistence_RegisterAndLoad(t *testing.T) {
	// Set up in-memory DB and make it available globally
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	// Create registry and register ports — should persist to DB
	r := NewProxyRegistry(0)
	defer r.Stop()

	_, err := r.RegisterPort(5173, "", "Vite Dev", "http", "")
	assert.NoError(t, err)
	_, err = r.RegisterPort(8080, "", "API", "https", "")
	assert.NoError(t, err)

	// Verify ports are in the database
	var count int
	err = testDB.QueryRow("SELECT COUNT(*) FROM forwarded_ports").Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 2, count)

	// Verify individual records
	var name, protocol string
	err = testDB.QueryRow("SELECT name, protocol FROM forwarded_ports WHERE port = 5173").Scan(&name, &protocol)
	assert.NoError(t, err)
	assert.Equal(t, "Vite Dev", name)
	assert.Equal(t, "tcp", protocol)

	err = testDB.QueryRow("SELECT name, protocol FROM forwarded_ports WHERE port = 8080").Scan(&name, &protocol)
	assert.NoError(t, err)
	assert.Equal(t, "API", name)
	assert.Equal(t, "tcp", protocol)
}

func TestProxyRegistry_SetPortEnabled_PersistsAndReloads(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "API", "http", "")
	assert.NoError(t, err)
	assert.True(t, r.ListPorts()[0].Enabled, "newly registered port should be enabled by default")

	// Disable
	err = r.SetPortEnabled(8080, false)
	assert.NoError(t, err)
	assert.False(t, r.ListPorts()[0].Enabled)
	assert.False(t, r.ListPorts()[0].Active, "disabling should mark the port inactive")

	// Verify DB persisted enabled=false
	var enabled bool
	err = testDB.QueryRow("SELECT enabled FROM forwarded_ports WHERE local_port = 8080").Scan(&enabled)
	assert.NoError(t, err)
	assert.False(t, enabled)

	// New registry reloads disabled state from DB
	r2 := NewProxyRegistry(0)
	defer r2.Stop()
	ports := r2.ListPorts()
	assert.Len(t, ports, 1)
	assert.False(t, ports[0].Enabled, "reloaded port should retain disabled state")
}

func TestProxyRegistry_SetPortEnabled_ReEnableRestores(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "API", "http", "")
	assert.NoError(t, err)
	assert.NoError(t, r.SetPortEnabled(8080, false))
	assert.NoError(t, r.SetPortEnabled(8080, true))
	assert.True(t, r.ListPorts()[0].Enabled, "re-enabling should restore enabled state")

	var enabled bool
	err = testDB.QueryRow("SELECT enabled FROM forwarded_ports WHERE local_port = 8080").Scan(&enabled)
	assert.NoError(t, err)
	assert.True(t, enabled)
}

func TestProxyRegistry_SetPortEnabled_NotRegistered(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	err := r.SetPortEnabled(9999, false)
	assert.Error(t, err)
}

func TestProxyRegistry_PortPersistence_UnregisterDeletesFromDB(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	r.RegisterPort(3000, "", "app", "http", "")
	r.RegisterPort(8080, "", "api", "http", "")

	// Unregister one port
	err := r.UnregisterPort(3000)
	assert.NoError(t, err)

	// Verify only one port remains in DB
	var count int
	err = testDB.QueryRow("SELECT COUNT(*) FROM forwarded_ports").Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 1, count)

	// Verify the right port remains
	var port int
	err = testDB.QueryRow("SELECT port FROM forwarded_ports").Scan(&port)
	assert.NoError(t, err)
	assert.Equal(t, 8080, port)
}

func TestProxyRegistry_PortPersistence_RestoreOnStartup(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	// First registry: register ports (persists to DB)
	r1 := NewProxyRegistry(0)
	r1.RegisterPort(5173, "", "Vite Dev", "http", "")
	r1.RegisterPort(8080, "", "API", "https", "")
	r1.Stop()

	// Second registry: should load ports from DB
	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	ports := r2.ListPorts()
	assert.Len(t, ports, 2)
	assert.Equal(t, 5173, ports[0].Port)
	assert.Equal(t, "Vite Dev", ports[0].Name)
	assert.Equal(t, "tcp", ports[0].Protocol)
	assert.Equal(t, 8080, ports[1].Port)
	assert.Equal(t, "API", ports[1].Name)
	assert.Equal(t, "tcp", ports[1].Protocol)

	assert.True(t, isPortRegistered(r2, 5173))
	assert.True(t, isPortRegistered(r2, 8080))
}

func TestProxyRegistry_PortPersistence_FullLifecycle(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	// Phase 1: Create, register, verify
	r1 := NewProxyRegistry(0)
	r1.RegisterPort(3000, "", "frontend", "http", "")
	r1.RegisterPort(4000, "", "backend", "http", "")
	r1.RegisterPort(5432, "", "database", "http", "")
	r1.Stop()

	// Phase 2: Load, remove one, add another, verify
	r2 := NewProxyRegistry(0)
	assert.True(t, isPortRegistered(r2, 3000))
	assert.True(t, isPortRegistered(r2, 4000))
	assert.True(t, isPortRegistered(r2, 5432))

	r2.UnregisterPort(4000)                          // remove one
	r2.RegisterPort(9090, "", "metrics", "http", "") // add new
	r2.Stop()

	// Phase 3: Load again, verify final state
	r3 := NewProxyRegistry(0)
	defer r3.Stop()

	ports := r3.ListPorts()
	assert.Len(t, ports, 3)

	portMap := make(map[int]model.ForwardedPort)
	for _, p := range ports {
		portMap[p.Port] = p
	}

	assert.Contains(t, portMap, 3000)
	assert.Equal(t, "frontend", portMap[3000].Name)
	assert.Contains(t, portMap, 5432)
	assert.Equal(t, "database", portMap[5432].Name)
	assert.Contains(t, portMap, 9090)
	assert.Equal(t, "metrics", portMap[9090].Name)
	assert.NotContains(t, portMap, 4000) // was removed
}

func TestProxyRegistry_PortPersistence_SkipsOutOfAllowedRange(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	// A reverse row whose SERVER-side bind port (local_port) is outside the
	// default allowed range (1024-65535) must be skipped.
	_, err := testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol, direction) VALUES (80, 80, '', 'system', 'http', 'reverse')")
	assert.NoError(t, err)

	// A forward row with the same out-of-range TARGET port is fine: the server
	// never listens on a target port, so allowed_ports does not apply to it.
	_, err = testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol, direction) VALUES (9922, 80, '', 'forward-target-80', 'http', 'forward')")
	assert.NoError(t, err)

	r := NewProxyRegistry(0)
	defer r.Stop()

	assert.Nil(t, findPort(r, 80), "reverse mapping on a disallowed server port must be skipped")
	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, 80, ports[0].Port, "a forward mapping's target port is not bounded by allowed_ports")
	assert.Equal(t, 9922, ports[0].LocalPort)
	assert.Equal(t, model.DirectionForward, ports[0].Direction)
}

func TestProxyRegistry_PortPersistence_NoDB(t *testing.T) {
	// When DB is nil, persistence methods should be no-ops (not panic)
	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()
	store.SetDBForTest(nil, nil)

	r := NewProxyRegistry(0)
	defer r.Stop()

	// Register should work (in-memory only)
	_, err := r.RegisterPort(8080, "", "test", "http", "")
	assert.NoError(t, err)
	assert.True(t, isPortRegistered(r, 8080))

	// Unregister should work
	err = r.UnregisterPort(8080)
	assert.NoError(t, err)
	assert.False(t, isPortRegistered(r, 8080))
}

// ---------- Stop ----------

func TestProxyRegistry_Stop_CancelsContext(t *testing.T) {
	r := NewProxyRegistry(0)

	// Stop should not panic
	r.Stop()

	// Calling Stop again should be safe (cancel is nil or already called)
	r.Stop()
}

func TestProxyRegistry_Stop_DoubleStop(t *testing.T) {
	// Calling Stop twice should be safe
	r := NewProxyRegistry(0)
	r.Stop()
	r.Stop() // should not panic
}

// ---------- GetPortProtocol ----------

func TestProxyRegistry_GetPortProtocol_Registered(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(8443, "", "secure", "https", "")
	assert.NoError(t, err)

	protocol := getPortProtocol(r, 8443)
	assert.Equal(t, "tcp", protocol)
}

func TestProxyRegistry_GetPortProtocol_Unregistered(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	protocol := getPortProtocol(r, 9999)
	assert.Equal(t, "", protocol, "an unregistered port has no mapping")
}

func TestProxyRegistry_GetPortProtocol_EmptyProtocol(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Register with http (default protocol)
	_, err := r.RegisterPort(8080, "", "web", "http", "")
	assert.NoError(t, err)

	protocol := getPortProtocol(r, 8080)
	assert.Equal(t, "tcp", protocol)
}

// ---------- hostDisplayName ----------

func TestHostDisplayName_Empty(t *testing.T) {
	assert.Equal(t, "localhost", hostDisplayName(""))
}

func TestHostDisplayName_NonEmpty(t *testing.T) {
	assert.Equal(t, "192.168.1.1", hostDisplayName("192.168.1.1"))
	assert.Equal(t, "my-server", hostDisplayName("my-server"))
}

// ---------- SetAllowedPorts ----------

func TestProxyRegistry_SetAllowedPorts(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.SetAllowedPorts("3000-4000")

	// Port in range should be allowed
	assert.True(t, r.IsPortAllowed(3000))
	assert.True(t, r.IsPortAllowed(4000))

	// Port outside range should be rejected
	assert.False(t, r.IsPortAllowed(8080))
	assert.False(t, r.IsPortAllowed(1024))
}

func TestProxyRegistry_SetAllowedPorts_OverridesDefault(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Default allows 1024-65535 (ISS-186)
	assert.True(t, r.IsPortAllowed(8080))
	assert.False(t, r.IsPortAllowed(80))

	// Override to restricted range
	r.SetAllowedPorts("5000-5010")
	assert.False(t, r.IsPortAllowed(8080))
	assert.True(t, r.IsPortAllowed(5005))
}

// ---------- RegisterPort with host ----------

func TestProxyRegistry_RegisterPort_WithHost(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	_, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, port, ports[0].Port)
	assert.Equal(t, "192.168.1.100", ports[0].Host)
	assert.Equal(t, "remote-api", ports[0].Name)
}

func TestProxyRegistry_RegisterPort_SamePortDifferentHost(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Same port, different hosts should both succeed
	port := getFreePort(t)
	_, err := r.RegisterPort(port, "", "local-api", "http", "")
	assert.NoError(t, err)

	_, err = r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 2)
}

func TestProxyRegistry_RegisterPort_SamePortSameHost_Duplicate(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort1, err := r.RegisterPort(port, "192.168.1.100", "api", "http", "")
	assert.NoError(t, err)

	// Duplicate (same port + same host) should be idempotent — return existing localPort
	localPort2, err := r.RegisterPort(port, "192.168.1.100", "api-2", "http", "")
	assert.NoError(t, err)
	assert.Equal(t, localPort1, localPort2, "duplicate registration should return same localPort")
}

func TestProxyRegistry_RegisterPort_EmptyHostDuplicate(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	localPort1, err := r.RegisterPort(3000, "", "app1", "http", "")
	assert.NoError(t, err)

	// Same port + empty host should be idempotent — return existing localPort
	localPort2, err := r.RegisterPort(3000, "", "app2", "http", "")
	assert.NoError(t, err)
	assert.Equal(t, localPort1, localPort2, "duplicate registration should return same localPort")
}

// ---------- allocateLocalPort ----------

func TestProxyRegistry_AllocateLocalPort_PreferRequested(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// First registration on 8080 should get local port 8080
	_, err := r.RegisterPort(8080, "", "api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Equal(t, 8080, ports[0].LocalPort)
	assert.Equal(t, 8080, ports[0].Port)
}

func TestProxyRegistry_AllocateLocalPort_AutoAssignWhenTaken(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Register port 3000 on localhost — gets local port 3000
	_, err := r.RegisterPort(3000, "", "local-app", "http", "")
	assert.NoError(t, err)

	// Register same port on different host — local 3000 is taken, should auto-assign
	_, err = r.RegisterPort(3000, "192.168.1.100", "remote-app", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 2)

	// Find the remote entry — its local port should not be 3000
	for _, p := range ports {
		if p.Host == "192.168.1.100" {
			assert.NotEqual(t, 3000, p.LocalPort, "remote entry should have a different local port")
			assert.Equal(t, 3000, p.Port, "target port should still be 3000")
		}
	}
}

// ---------- UpdatePort ----------

func TestProxyRegistry_UpdatePort_BasicUpdate(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 8080, "", "api-v2", "https", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "api-v2", ports[0].Name)
	assert.Equal(t, "tcp", ports[0].Protocol)
}

func TestProxyRegistry_UpdatePort_ChangeHost(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 8080, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "192.168.1.100", ports[0].Host)
	assert.Equal(t, "remote-api", ports[0].Name)
}

func TestProxyRegistry_UpdatePort_NotRegistered(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	err := r.UpdatePort(9999, 8080, "", "test", "http", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not registered")
}

func TestProxyRegistry_UpdatePort_DuplicateTarget(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api1", "http", "")
	r.RegisterPort(9090, "", "api2", "http", "")

	// Updating 9090 to target (8080, "") would conflict with the existing entry
	err := r.UpdatePort(9090, 8080, "", "api-updated", "http", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already registered")
}

func TestProxyRegistry_UpdatePort_InvalidPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 0, "", "test", "http", "")
	assert.Error(t, err)
}

// allowed_ports only bounds ports the SERVER listens on. A forward mapping's
// target port is dialed, never listened on, so updating it outside the
// whitelist must succeed.
func TestProxyRegistry_UpdatePort_TargetOutsideAllowedRange(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.SetAllowedPorts("8000-9000")
	_, err := r.RegisterPort(8080, "", "api", "http", "")
	assert.NoError(t, err)

	err = r.UpdatePort(8080, 80, "", "web", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, 80, ports[0].Port)
	assert.Equal(t, 80, ports[0].LocalPort)
}

func TestProxyRegistry_UpdatePort_ProtocolDefault(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 8080, "", "api", "ftp", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Equal(t, "tcp", ports[0].Protocol, "unknown protocols clamp to tcp")
}

func TestProxyRegistry_UpdatePort_ChangeTargetPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	// Change target port from 8080 to 9090
	err := r.UpdatePort(8080, 9090, "", "api-v2", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, 9090, ports[0].Port)
}

func TestProxyRegistry_UpdatePort_WithDB(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 8080, "192.168.1.100", "remote-api", "https", "")
	assert.NoError(t, err)

	// Verify the DB was updated
	var host, name, protocol string
	err = testDB.QueryRow("SELECT host, name, protocol FROM forwarded_ports WHERE local_port = 8080").Scan(&host, &name, &protocol)
	assert.NoError(t, err)
	assert.Equal(t, "192.168.1.100", host)
	assert.Equal(t, "remote-api", name)
	assert.Equal(t, "tcp", protocol)
}

// ---------- Host persistence in DB ----------

func TestProxyRegistry_PortPersistence_HostSavedAndRestored(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r1 := NewProxyRegistry(0)
	r1.RegisterPort(8080, "192.168.1.100", "remote-api", "http", "")
	r1.Stop()

	// Load from DB in a new registry
	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	ports := r2.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, 8080, ports[0].Port)
	assert.Equal(t, "192.168.1.100", ports[0].Host)
	assert.Equal(t, "remote-api", ports[0].Name)
}

func TestProxyRegistry_PortPersistence_DifferentHostsSamePort(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r1 := NewProxyRegistry(0)
	r1.RegisterPort(8080, "", "local-api", "http", "")
	r1.RegisterPort(8080, "192.168.1.100", "remote-api", "http", "")
	r1.Stop()

	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	ports := r2.ListPorts()
	assert.Len(t, ports, 2)

	// Build map for easier assertions
	portMap := make(map[string]model.ForwardedPort)
	for _, p := range ports {
		key := fmt.Sprintf("%d:%s", p.Port, p.Host)
		portMap[key] = p
	}
	assert.Contains(t, portMap, "8080:")
	assert.Contains(t, portMap, "8080:192.168.1.100")
}

// ---------- Default allowed ports: all ports allowed ----------

func TestProxyRegistry_DefaultAllowsNonPrivilegedPorts(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Default should allow non-privileged ports only (1024-65535) (ISS-186)
	assert.False(t, r.IsPortAllowed(80), "port 80 should NOT be allowed by default")
	assert.False(t, r.IsPortAllowed(443), "port 443 should NOT be allowed by default")
	assert.False(t, r.IsPortAllowed(22), "port 22 should NOT be allowed by default")
	assert.True(t, r.IsPortAllowed(8080), "port 8080 should be allowed by default")
	assert.True(t, r.IsPortAllowed(1024), "port 1024 should be allowed by default")
	assert.False(t, r.IsPortAllowed(1), "port 1 should NOT be allowed by default")
}

// allowed_ports only bounds ports the server listens on (the bind port of a
// reverse mapping). Target ports — forward or bridge — are dialed, not
// listened on, so privileged/well-known targets such as 22/80/443 register
// fine under the default whitelist.
func TestProxyRegistry_RegisterPort_TargetPortOutsideAllowedRange(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	for _, port := range []int{22, 80, 443} {
		_, err := r.RegisterPort(port, "", fmt.Sprintf("target-%d", port), "http", "")
		assert.NoError(t, err, "target port %d must be registerable", port)
		assert.False(t, r.IsPortAllowed(port), "port %d is still outside the server-side whitelist", port)
	}

	ports := r.ListPorts()
	assert.Len(t, ports, 3)
	for _, p := range ports {
		assert.GreaterOrEqual(t, p.LocalPort, 1024, "privileged targets remap the forward listen port")
	}
}

// ...and the whitelist still bounds the server-side port a reverse mapping binds.
func TestProxyRegistry_RegisterReverse_ServerPortBoundedByAllowedPorts(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Whitelist a narrow range that neither contains the preferred port nor
	// anything above it: allocation must fail rather than bind out of range.
	clientPort := getFreePort(t)
	r.SetAllowedPorts("1024-1024")
	_, err := r.RegisterPort(clientPort, "", "local", "http", model.DirectionReverse)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "allowed")

	// With the range covering the preferred port the same registration works
	// and the server-side bind port lands inside the whitelist.
	r.SetAllowedPorts(fmt.Sprintf("%d-%d", clientPort, clientPort+20))
	localPort, err := r.RegisterPort(clientPort, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, localPort, clientPort)
	assert.LessOrEqual(t, localPort, clientPort+20)
}

// ---------- RegisterPort returns localPort ----------

func TestProxyRegistry_RegisterPort_ReturnsLocalPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// When no collision, localPort == port
	localPort, err := r.RegisterPort(8080, "", "test", "http", "")
	assert.NoError(t, err)
	assert.Equal(t, 8080, localPort)
}

func TestProxyRegistry_RegisterPort_ReturnsAutoAssignedLocalPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Register port 8080 on localhost
	localPort1, err := r.RegisterPort(8080, "", "local-api", "http", "")
	assert.NoError(t, err)
	assert.Equal(t, 8080, localPort1)

	// Register same port 8080 on a different host — should auto-assign 8081
	localPort2, err := r.RegisterPort(8080, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)
	assert.Equal(t, 8081, localPort2)
}

func TestProxyRegistry_RegisterPort_PrivilegedPort_ReturnsLocalPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Allow privileged ports for this test (default now blocks them per ISS-186)
	r.SetAllowedPorts("1-65535")

	// Port 80 is a privileged port — it must be remapped to a non-privileged localPort
	localPort, err := r.RegisterPort(80, "", "http-server", "http", "")
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, localPort, 1024, "privileged port should be remapped to >= 1024")
	assert.NotEqual(t, 80, localPort, "localPort should not equal the privileged target port")
}

// ---------- loadPortsFromDB reverse proxy ----------

func TestProxyRegistry_LoadPortsFromDB_NonLocalhostHostStartsReverseProxy(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	port := getFreePort(t)

	// Insert a port with non-localhost host directly into DB
	_, err := testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (?, ?, '192.168.1.100', 'remote-api', 'http')", port, port)
	assert.NoError(t, err)

	// Load from DB — should start a reverse proxy for the non-localhost target
	r := NewProxyRegistry(0)
	defer r.Stop()

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "192.168.1.100", ports[0].Host)

	// Verify reverse proxy was started
	r.mu.RLock()
	_, hasProxy := r.proxies[port]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be started for non-localhost host on DB load")
}

func TestProxyRegistry_LoadPortsFromDB_LocalhostHostNoReverseProxy(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	// Insert a port with localhost/empty host
	_, err := testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (8080, 8080, '', 'local-api', 'http')")
	assert.NoError(t, err)

	r := NewProxyRegistry(0)
	defer r.Stop()

	// No reverse proxy for localhost targets
	r.mu.RLock()
	_, hasProxy := r.proxies[8080]
	r.mu.RUnlock()
	assert.False(t, hasProxy, "reverse proxy should NOT be started for localhost host on DB load")
}

// ---------- stopReverseProxy ----------

func TestProxyRegistry_StopReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a port with non-localhost host — starts a reverse proxy
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	// Verify reverse proxy was started
	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be started after RegisterPort with non-localhost host")

	// Unregister — should stop the reverse proxy
	err = r.UnregisterPort(localPort)
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxyAfter := r.proxies[localPort]
	r.mu.RUnlock()
	assert.False(t, hasProxyAfter, "reverse proxy should be stopped after UnregisterPort")
}

// ---------- allocateLocalPort privileged port scan ----------

func TestProxyRegistry_AllocateLocalPort_PrivilegedPortScansUpward(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Allow privileged ports for this test (default now blocks them per ISS-186)
	r.SetAllowedPorts("1-65535")

	// Port 22 (SSH) should be remapped to >=1024
	localPort, err := r.RegisterPort(22, "", "ssh", "http", "")
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, localPort, 1024)

	// Port 443 should also be remapped
	localPort2, err := r.RegisterPort(443, "", "https-server", "https", "")
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, localPort2, 1024)
	assert.NotEqual(t, localPort, localPort2, "two privileged ports should get different local ports")
}

// ---------- IsNonLocalhostTarget ----------

func TestIsNonLocalhostTarget(t *testing.T) {
	assert.False(t, IsNonLocalhostTarget(""), "empty host is localhost")
	assert.False(t, IsNonLocalhostTarget("localhost"), "localhost is not non-localhost")
	assert.False(t, IsNonLocalhostTarget("127.0.0.1"), "127.0.0.1 is not non-localhost")
	assert.False(t, IsNonLocalhostTarget("::1"), "::1 is not non-localhost")
	assert.True(t, IsNonLocalhostTarget("192.168.1.1"), "LAN IP is non-localhost")
	assert.True(t, IsNonLocalhostTarget("10.0.0.1"), "private IP is non-localhost")
	assert.True(t, IsNonLocalhostTarget("example.com"), "domain is non-localhost")
}

// ---------- RegisterPort reverse proxy for non-localhost ----------

func TestProxyRegistry_RegisterPort_NonLocalhostStartsReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a port with a non-localhost host — should start reverse proxy
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be started for non-localhost host")

	// Verify the port is listed with correct host
	ports := r.ListPorts()
	found := false
	for _, p := range ports {
		if p.Port == port && p.Host == "192.168.1.100" {
			found = true
			assert.Equal(t, localPort, p.LocalPort)
		}
	}
	assert.True(t, found, "port with non-localhost host should be listed")
}

func TestProxyRegistry_RegisterPort_LocalhostNoReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	localPort, err := r.RegisterPort(8080, "", "local-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.False(t, hasProxy, "no reverse proxy for localhost target")
}

func TestProxyRegistry_StartReverseProxy_FailsOnUsedPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// First register a non-localhost port to start a reverse proxy on localPort
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	// Manually start another reverse proxy on the same localPort — should fail
	err = r.startReverseProxy(localPort, 9090, "192.168.1.200")
	assert.Error(t, err, "starting reverse proxy on already-used port should fail")
	assert.Contains(t, err.Error(), "failed to create reverse proxy")
}

// ---------- ISS-185: IsPortAllowed synchronization ----------

func TestProxyRegistry_IsPortAllowed_ConcurrentWithSetAllowedPorts(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Verify IsPortAllowed reads under RLock by running concurrent SetAllowedPorts + IsPortAllowed
	done := make(chan struct{})

	// Writer: rapidly changes allowed ports
	go func() {
		defer close(done)
		for range 100 {
			r.SetAllowedPorts("1024-65535")
			r.SetAllowedPorts("1-65535")
		}
	}()

	// Reader: checks IsPortAllowed concurrently (should not panic due to data race)
	for range 1000 {
		_ = r.IsPortAllowed(8080)
	}
	<-done
}

// ---------- ISS-186: Default AllowedPorts is 1024-65535 ----------

func TestProxyRegistry_DefaultAllowedPorts_NonPrivilegedOnly(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Default should be "1024-65535" — privileged ports blocked (ISS-186)
	assert.False(t, r.IsPortAllowed(80), "port 80 (HTTP) should be blocked by default")
	assert.False(t, r.IsPortAllowed(443), "port 443 (HTTPS) should be blocked by default")
	assert.False(t, r.IsPortAllowed(22), "port 22 (SSH) should be blocked by default")
	assert.True(t, r.IsPortAllowed(1024), "port 1024 should be allowed by default")
	assert.True(t, r.IsPortAllowed(3306), "port 3306 (MySQL) should be allowed by default (non-privileged)")
	assert.True(t, r.IsPortAllowed(8080), "port 8080 should be allowed by default")
	assert.True(t, r.IsPortAllowed(65535), "port 65535 should be allowed by default")
}

func TestProxyRegistry_DefaultAllowedPorts_CanBeOverriddenToAllowAll(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Override to allow all ports (backward compatibility)
	r.SetAllowedPorts("1-65535")
	assert.True(t, r.IsPortAllowed(80), "port 80 should be allowed after override")
	assert.True(t, r.IsPortAllowed(22), "port 22 should be allowed after override")
	assert.True(t, r.IsPortAllowed(8080), "port 8080 should be allowed after override")
}

func TestProxyRegistry_LoadPortsFromDB_NonLocalhostReverseProxyStarts(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	port := getFreePort(t)

	// Insert a port with non-localhost host into DB
	_, err := testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (?, ?, '10.0.0.1', 'remote', 'http')", port, port)
	assert.NoError(t, err)

	r := NewProxyRegistry(0)
	defer r.Stop()

	// Port should be loaded and reverse proxy should be started
	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "10.0.0.1", ports[0].Host)

	r.mu.RLock()
	rp, hasProxy := r.proxies[port]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be started for non-localhost host on DB load")
	if hasProxy && rp != nil {
		assert.Greater(t, rp.Port(), 0, "reverse proxy should be listening on a valid port")
	}
}

// ---------- Bug fix: UpdatePort restarts reverse proxy when host changes ----------

func TestProxyRegistry_UpdatePort_LocalhostToNonLocalhost_StartsReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a localhost port — no reverse proxy
	localPort, err := r.RegisterPort(port, "", "local-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.False(t, hasProxy, "no reverse proxy for localhost target")

	// Update host to non-localhost — should start reverse proxy
	err = r.UpdatePort(localPort, port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxyAfter := r.proxies[localPort]
	r.mu.RUnlock()
	assert.True(t, hasProxyAfter, "reverse proxy should be started after updating host to non-localhost")
}

func TestProxyRegistry_UpdatePort_NonLocalhostToLocalhost_StopsReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a non-localhost port — starts reverse proxy
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be started for non-localhost target")

	// Update host to localhost — should stop reverse proxy
	err = r.UpdatePort(localPort, port, "", "local-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxyAfter := r.proxies[localPort]
	r.mu.RUnlock()
	assert.False(t, hasProxyAfter, "reverse proxy should be stopped after updating host to localhost")
}

func TestProxyRegistry_UpdatePort_NonLocalhostToDifferentHost_RestartsReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a non-localhost port — starts reverse proxy
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	// Update to different non-localhost host — should restart reverse proxy
	err = r.UpdatePort(localPort, port, "10.0.0.1", "other-remote", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	_, hasProxy := r.proxies[localPort]
	r.mu.RUnlock()
	assert.True(t, hasProxy, "reverse proxy should be restarted after updating to different non-localhost host")

	// Verify the port info was updated
	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, "10.0.0.1", ports[0].Host)
}

func TestProxyRegistry_UpdatePort_SameHostNoChange_NoReverseProxyRestart(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// Register a non-localhost port — starts reverse proxy
	localPort, err := r.RegisterPort(port, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	rpBefore := r.proxies[localPort]
	r.mu.RUnlock()

	// Update name only — should NOT restart reverse proxy
	err = r.UpdatePort(localPort, port, "192.168.1.100", "remote-api-v2", "http", "")
	assert.NoError(t, err)

	r.mu.RLock()
	rpAfter := r.proxies[localPort]
	r.mu.RUnlock()
	assert.Equal(t, rpBefore, rpAfter, "reverse proxy should NOT be restarted when host/port/protocol unchanged")
}

// ---------- ListPorts ----------

func TestProxyRegistry_ListPorts_ReflectsReverseProxyState(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Register localhost port — no reverse proxy in registry
	localPort1, err := r.RegisterPort(3000, "", "local-app", "http", "")
	assert.NoError(t, err)

	// Register non-localhost port — reverse proxy started in registry
	port2 := getFreePort(t)
	localPort2, err := r.RegisterPort(port2, "192.168.1.100", "remote-api", "http", "")
	assert.NoError(t, err)

	// Verify reverse proxy presence via internal map
	r.mu.RLock()
	_, hasProxy1 := r.proxies[localPort1]
	_, hasProxy2 := r.proxies[localPort2]
	r.mu.RUnlock()

	assert.False(t, hasProxy1, "localhost port should not have reverse proxy")
	assert.True(t, hasProxy2, "non-localhost port should have reverse proxy")
}

// --- Reverse (ssh -R) direction tests ---

// findPort returns the registered entry for a server-side port, if any.
func findPort(r *Registry, localPort int) *model.ForwardedPort {
	for _, p := range r.ListPorts() {
		if p.LocalPort == localPort {
			cp := p
			return &cp
		}
	}
	return nil
}

func TestProxyRegistry_RegisterReverse_AllocatesServerPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort, err := r.RegisterPort(port, "", "local service", "http", model.DirectionReverse)
	assert.NoError(t, err)

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, model.DirectionReverse, p.Direction)
	assert.Equal(t, port, p.Port, "Port is the client-side port to expose")
	assert.Equal(t, localPort, p.LocalPort, "LocalPort is the server-side bind port")
	assert.False(t, p.Active, "reverse mapping starts inactive until the client binds it")
	assert.True(t, p.Enabled)
}

func TestProxyRegistry_Reverse_NoReverseProxy(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// A non-localhost target would trigger a reverse proxy for a forward
	// mapping; a reverse mapping's target lives on the client so it must not.
	port := getFreePort(t)
	localPort, err := r.RegisterPort(port, "192.168.1.50", "remote", "http", model.DirectionReverse)
	assert.NoError(t, err)
	assert.False(t, r.HasReverseProxy(localPort), "reverse mapping must not start a reverse proxy")
}

func TestProxyRegistry_Reverse_CheckAllPortsSkipsDial(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort, err := r.RegisterPort(port, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)

	r.SetReverseBound(localPort, true)
	assert.True(t, findPort(r, localPort).Active)

	// A health-check sweep must not clobber the SSH-driven Active flag: it has
	// no way to probe a client-side target.
	r.checkAllPorts()
	assert.True(t, findPort(r, localPort).Active, "reverse Active must survive checkAllPorts")
}

func TestProxyRegistry_SetReverseBound(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort, err := r.RegisterPort(port, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)

	r.SetReverseBound(localPort, true)
	assert.True(t, findPort(r, localPort).Active)
	r.SetReverseBound(localPort, false)
	assert.False(t, findPort(r, localPort).Active)

	// Unknown ports (e.g. a manual ssh -R the user never registered) are ignored.
	r.SetReverseBound(65000, true)
}

func TestProxyRegistry_SetAllowedPorts_ReverseUsesLocalPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	clientPort := getFreePort(t)
	localPort, err := r.RegisterPort(clientPort, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)

	// The server exposes LocalPort, not Port. A range that covers LocalPort but
	// not Port must keep the entry...
	assert.NoError(t, r.UpdatePort(localPort, clientPort, "", "local", "http", model.DirectionReverse))
	r.SetAllowedPorts(fmt.Sprintf("%d-%d", localPort, localPort))
	assert.NotNil(t, findPort(r, localPort), "reverse entry must survive when its server port is allowed")

	// ...and a range that excludes LocalPort must drop it, even though Port is
	// outside it too — this is the case that regressed when the check used Port.
	lo := localPort - 1
	if lo < 1 {
		lo = 1
	}
	r.SetAllowedPorts(fmt.Sprintf("%d-%d", lo, lo))
	assert.Nil(t, findPort(r, localPort), "reverse entry must be dropped when its server port is disallowed")
}

func TestProxyRegistry_ReverseIdempotent(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	first, err := r.RegisterPort(port, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)
	second, err := r.RegisterPort(port, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)
	assert.Equal(t, first, second, "same (direction, port, host) must be idempotent")

	// A forward mapping with the same target is a distinct entry.
	third, err := r.RegisterPort(port, "", "local", "http", model.DirectionForward)
	assert.NoError(t, err)
	assert.NotEqual(t, first, third, "forward and reverse are different mappings")
}

func TestProxyRegistry_UpdateReverse_KeepsServerPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	clientPort := getFreePort(t)
	localPort, err := r.RegisterPort(clientPort, "", "local", "http", model.DirectionReverse)
	assert.NoError(t, err)

	// Changing the client-side target port must NOT move the server bind port.
	newClientPort := getFreePort(t)
	assert.NoError(t, r.UpdatePort(localPort, newClientPort, "", "renamed", "http", model.DirectionReverse))

	p := findPort(r, localPort)
	assert.NotNil(t, p, "server bind port must stay the same")
	assert.Equal(t, newClientPort, p.Port)
	assert.Equal(t, "renamed", p.Name)
	assert.Equal(t, model.DirectionReverse, p.Direction)
}

func TestProxyRegistry_AllocateServerPort_SkipsReserved(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	reserved := getFreePort(t)
	r.SetReservedPorts(reserved)
	assert.True(t, r.IsPortReserved(reserved))

	allocated := r.allocateServerPort(reserved)
	assert.NotEqual(t, reserved, allocated, "must not hand out a reserved port")

	// A port already bound by an unrelated process must be skipped too.
	held, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer held.Close()
	heldPort := held.Addr().(*net.TCPAddr).Port

	allocated = r.allocateServerPort(heldPort)
	assert.NotEqual(t, heldPort, allocated, "must not hand out an OS-bound port")
}

func TestProxyRegistry_ReversePersistenceRoundTrip(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort, err := r.RegisterPort(port, "10.0.0.5", "local svc", "https", model.DirectionReverse)
	assert.NoError(t, err)

	// A fresh registry restores from the same DB.
	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	p := findPort(r2, localPort)
	assert.NotNil(t, p, "reverse mapping must survive a registry restart")
	assert.Equal(t, model.DirectionReverse, p.Direction)
	assert.Equal(t, port, p.Port)
	assert.Equal(t, "10.0.0.5", p.Host)
	assert.Equal(t, "tcp", p.Protocol)
	assert.False(t, p.Active, "restored reverse mapping waits for the client to reconnect")
	assert.False(t, r2.HasReverseProxy(localPort), "restored reverse mapping must not start a reverse proxy")
}

// ---------- checkPortActive dialer seam ----------

// TestCheckPortActive_UsesInjectedDialer pins the seam that keeps the proxy
// tests off the network. Without it the suite dials real (usually unreachable)
// addresses: every non-localhost registration paid the full 5s budget, and on
// Windows the OS connect outlasted it, timing the package out at Go's 600s
// limit. The injected dialer must be the one actually consulted.
func TestCheckPortActive_UsesInjectedDialer(t *testing.T) {
	var gotAddr string
	var gotTimeout time.Duration
	restore := SetPortDialForTest(func(addr string, timeout time.Duration) bool {
		gotAddr, gotTimeout = addr, timeout
		return true
	})
	defer restore()

	assert.True(t, checkPortActive(8080, "192.168.1.100"),
		"the injected dialer's result must be returned")
	assert.Equal(t, "192.168.1.100:8080", gotAddr)
	assert.Equal(t, 5*time.Second, gotTimeout,
		"a non-localhost target keeps its longer budget")
}

// TestCheckPortActive_LocalhostUsesShorterTimeout pins the other half: an empty
// host is normalized to 127.0.0.1, and every loopback spelling probes with the
// shorter local budget, since a loopback connect either succeeds at once or is
// refused immediately.
func TestCheckPortActive_LocalhostUsesShorterTimeout(t *testing.T) {
	cases := []struct{ name, host, wantAddr string }{
		// Only an EMPTY host is rewritten to 127.0.0.1; an explicit "localhost"
		// is dialed as written (the resolver handles it).
		{"empty host defaults to loopback", "", "127.0.0.1:3000"},
		{"explicit loopback", "127.0.0.1", "127.0.0.1:3000"},
		{"localhost", "localhost", "localhost:3000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAddr string
			var gotTimeout time.Duration
			restore := SetPortDialForTest(func(addr string, timeout time.Duration) bool {
				gotAddr, gotTimeout = addr, timeout
				return false
			})
			defer restore()

			assert.False(t, checkPortActive(3000, tc.host))
			assert.Equal(t, tc.wantAddr, gotAddr)
			assert.Equal(t, 2*time.Second, gotTimeout, "loopback uses the shorter budget")
		})
	}
}

// TestCheckPortActive_DefaultDialerReachesRealListener is the one case that must
// touch the network: the production dialer has to actually detect a listener.
// It uses a real loopback listener (never a remote address), so it is fast and
// hermetic.
func TestCheckPortActive_DefaultDialerReachesRealListener(t *testing.T) {
	restore := SetPortDialForTest(dialPort)
	defer restore()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer func() { _ = l.Close() }()
	port := l.Addr().(*net.TCPAddr).Port

	assert.True(t, checkPortActive(port, ""), "a live loopback listener must be detected")

	// A port with nothing bound must report inactive rather than hang.
	freePort := getFreePort(t)
	assert.False(t, checkPortActive(freePort, ""), "a closed loopback port must be reported inactive")
}

// ---------- MappingInput: bridge / serial / protocol rules ----------

func TestProxyRegistry_RegisterMapping_Protocols(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Only two protocol kinds are stored now: tcp and serial. The retired
	// http / https / ssh spellings and any unknown value collapse to tcp —
	// what a tcp target speaks is probed, never stored.
	sshPort := getFreePort(t)
	_, err := r.RegisterMapping(MappingInput{Port: sshPort, Host: "", Name: "ssh-target", Protocol: "ssh"})
	assert.NoError(t, err)
	assert.Equal(t, model.ProtoTCP, getPortProtocol(r, sshPort), "the retired ssh spelling clamps to tcp")

	unknownPort := getFreePort(t)
	_, err = r.RegisterMapping(MappingInput{Port: unknownPort, Host: "", Name: "weird", Protocol: "gopher"})
	assert.NoError(t, err)
	assert.Equal(t, model.ProtoTCP, getPortProtocol(r, unknownPort), "unknown protocol clamps to tcp")
}

func TestProxyRegistry_RegisterMapping_BridgeRules(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)

	// A bridge mapping needs a device id, in either direction.
	_, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.20", Name: "bridge-nodevice",
		Protocol: "http", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge,
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "device id")

	// Valid bridge mapping: reverse + device id (the server listens, the device
	// dials the target).
	localPort, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.20", Name: "bridge-ok",
		Protocol: "http", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
	})
	assert.NoError(t, err)

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, model.TargetKindBridge, p.TargetKind)
	assert.Equal(t, "dev-1", p.DeviceID)
	assert.True(t, p.IsBridge())
	assert.True(t, p.IsReverse())
	assert.True(t, p.Active, "a bridge mapping is live as soon as the registry binds its loopback port")
	assert.False(t, r.HasReverseProxy(localPort), "a bridge mapping must not start a reverse proxy")
}

// A forward bridge mapping is the mirror image: the DEVICE listens and the
// server dials the target. It registers in the forward direction too, starts no
// server-side listener and starts inactive until the device confirms.
func TestProxyRegistry_RegisterMapping_BridgeForwardAllowed(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	restore := SetPortDialForTest(func(string, time.Duration) bool { return true })
	defer restore()

	port := getFreePort(t)
	localPort, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.20", Name: "bridge-fwd",
		Protocol: "tcp", Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
	})
	assert.NoError(t, err)

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, model.TargetKindBridge, p.TargetKind)
	assert.Equal(t, "dev-1", p.DeviceID)
	assert.Equal(t, model.DirectionForward, p.Direction)
	assert.False(t, p.IsReverse())
	assert.False(t, p.Active, "inactive until the device confirms it is listening")
	assert.Nil(t, r.bridgeListenerForTest(localPort), "the server must not listen for a forward bridge mapping")
	assert.False(t, r.HasReverseProxy(localPort), "a bridge mapping must not start a reverse proxy")
}

func TestProxyRegistry_RegisterMapping_BridgeTargetPortNotWhitelisted(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Whitelist only a narrow server-side range around a free port; the bridge
	// TARGET port (22) is outside it and must still register.
	base := getFreePort(t)
	r.SetAllowedPorts(fmt.Sprintf("%d-%d", base, base+20))

	localPort, err := r.RegisterMapping(MappingInput{
		Port: 22, Host: "192.168.1.30", Name: "bridge-ssh",
		Protocol: "tcp", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-2",
	})
	assert.NoError(t, err, "allowed_ports must not bound a bridge target port")

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, 22, p.Port)
	assert.Equal(t, "tcp", p.Protocol)
	assert.GreaterOrEqual(t, localPort, base)
	assert.LessOrEqual(t, localPort, base+20, "the server-side bind port must land inside the whitelist")
}

func TestProxyRegistry_RegisterMapping_SerialRules(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// serial without a spec is rejected.
	_, err := r.RegisterMapping(MappingInput{
		Port: 0, Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "serial spec")

	// An invalid spec (neither port nor usb, bad baud) is rejected.
	_, err = r.RegisterMapping(MappingInput{
		Port: 0, Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Baud: 3},
	})
	assert.ErrorIs(t, err, model.ErrInvalidSerial)

	// serial must be a bridge reverse mapping.
	_, err = r.RegisterMapping(MappingInput{
		Port: 0, Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindLocal,
		Serial:     &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "bridge")

	// Valid serial mapping: Port 0 and an empty host are allowed.
	localPort, err := r.RegisterMapping(MappingInput{
		Port: 0, Host: "ignored", Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	assert.NoError(t, err)

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, "serial", p.Protocol)
	assert.Equal(t, 0, p.Port, "a serial target has no TCP port")
	assert.Equal(t, "", p.Host, "a serial target has no TCP host")
	require.NotNil(t, p.Serial, "serial spec must be persisted on the entry")
	assert.Equal(t, "/dev/ttyUSB0", p.Serial.Port)
	assert.Equal(t, model.DefaultSerialBaud, p.Serial.Baud, "serial defaults are applied on registration")
	assert.True(t, p.Active, "the server binds the loopback port of a serial bridge mapping itself")
	assert.False(t, r.HasReverseProxy(localPort))

	// A serial spec on a non-serial mapping is rejected.
	_, err = r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Name: "http-with-serial", Protocol: "http",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "serial spec")
}

func TestProxyRegistry_RegisterMapping_DedupeIncludesDeviceID(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	first, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.40", Name: "a", Protocol: "http",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-a",
	})
	assert.NoError(t, err)

	// Same host:port behind a DIFFERENT bridge is a different target.
	second, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.40", Name: "b", Protocol: "http",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-b",
	})
	assert.NoError(t, err)
	assert.NotEqual(t, first, second, "same host:port on two bridges must be two mappings")
	assert.Len(t, r.ListPorts(), 2)

	// Same bridge + same target is idempotent.
	again, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.40", Name: "renamed", Protocol: "https",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-a",
	})
	assert.NoError(t, err)
	assert.Equal(t, first, again, "the same bridge target must be idempotent")
	p := findPort(r, first)
	assert.Equal(t, "a", p.Name, "idempotent hit must not overwrite the existing name")
	assert.Equal(t, "tcp", p.Protocol)
}

func TestProxyRegistry_RegisterMapping_SerialDedupeKey(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	mk := func(device, path string) (int, error) {
		return r.RegisterMapping(MappingInput{
			Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
			TargetKind: model.TargetKindBridge, DeviceID: device,
			Serial: &model.SerialSpec{Port: path},
		})
	}

	a1, err := mk("dev-1", "/dev/ttyUSB0")
	assert.NoError(t, err)
	a2, err := mk("dev-1", "/dev/ttyUSB0")
	assert.NoError(t, err)
	assert.Equal(t, a1, a2, "same device + same serial port is idempotent")

	b, err := mk("dev-1", "/dev/ttyUSB1")
	assert.NoError(t, err)
	assert.NotEqual(t, a1, b, "a different serial port on the same bridge is a new mapping")

	c, err := mk("dev-2", "/dev/ttyUSB0")
	assert.NoError(t, err)
	assert.NotEqual(t, a1, c, "the same serial port on a different bridge is a new mapping")
	assert.Len(t, r.ListPorts(), 3)
}

func TestProxyRegistry_UpdateMapping_BridgeToSerial(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	port := getFreePort(t)
	localPort, err := r.RegisterMapping(MappingInput{
		Port: port, Host: "192.168.1.50", Name: "target", Protocol: "http",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
	})
	assert.NoError(t, err)

	// Re-pointing the mapping at a serial port keeps the server-side bind port.
	err = r.UpdateMapping(localPort, MappingInput{
		Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0", Baud: 9600},
	})
	assert.NoError(t, err)

	p := findPort(r, localPort)
	assert.NotNil(t, p)
	assert.Equal(t, "serial", p.Protocol)
	assert.Equal(t, 0, p.Port)
	assert.Equal(t, "", p.Host)
	assert.Equal(t, model.TargetKindBridge, p.TargetKind)
	assert.Equal(t, "dev-1", p.DeviceID)
	require.NotNil(t, p.Serial)
	assert.Equal(t, "/dev/ttyUSB0", p.Serial.Port)
	assert.Equal(t, 9600, p.Serial.Baud)

	// An invalid update is rejected without touching the entry.
	err = r.UpdateMapping(localPort, MappingInput{
		Name: "uart", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{},
	})
	assert.ErrorIs(t, err, model.ErrInvalidSerial)
	assert.Equal(t, "serial", findPort(r, localPort).Protocol)
}

func TestProxyRegistry_MappingPersistence_RoundTrip(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r1 := NewProxyRegistry(0)
	bridgePort := getFreePort(t)
	bridgeLocal, err := r1.RegisterMapping(MappingInput{
		Port: bridgePort, Host: "192.168.1.60", Name: "bridge-ssh", Protocol: "ssh",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-9",
	})
	assert.NoError(t, err)

	serialLocal, err := r1.RegisterMapping(MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-9",
		Serial: &model.SerialSpec{Port: "/dev/ttyACM0", Baud: 9600, DataBits: 7, Parity: "even", StopBits: 2, Flow: "rtscts"},
	})
	assert.NoError(t, err)
	r1.Stop()

	// The new columns must be written.
	var targetKind, deviceID, serialSpec string
	assert.NoError(t, testDB.QueryRow(
		"SELECT target_kind, device_id, serial_spec FROM forwarded_ports WHERE local_port = ?", bridgeLocal,
	).Scan(&targetKind, &deviceID, &serialSpec))
	assert.Equal(t, model.TargetKindBridge, targetKind)
	assert.Equal(t, "dev-9", deviceID)
	assert.Equal(t, "", serialSpec, "a non-serial mapping stores an empty serial_spec")

	var serialRaw string
	assert.NoError(t, testDB.QueryRow(
		"SELECT serial_spec FROM forwarded_ports WHERE local_port = ?", serialLocal,
	).Scan(&serialRaw))
	assert.Contains(t, serialRaw, "/dev/ttyACM0")

	// A fresh registry restores both mappings with their new fields.
	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	bp := findPort(r2, bridgeLocal)
	assert.NotNil(t, bp, "bridge mapping must survive a restart")
	assert.Equal(t, model.TargetKindBridge, bp.TargetKind)
	assert.Equal(t, "dev-9", bp.DeviceID)
	assert.Equal(t, "tcp", bp.Protocol)
	assert.Equal(t, bridgePort, bp.Port)
	assert.Equal(t, "192.168.1.60", bp.Host)
	assert.Nil(t, bp.Serial)
	assert.False(t, r2.HasReverseProxy(bridgeLocal), "a restored bridge mapping must not start a reverse proxy")

	sp := findPort(r2, serialLocal)
	assert.NotNil(t, sp, "serial mapping must survive a restart")
	assert.Equal(t, "serial", sp.Protocol)
	assert.Equal(t, model.TargetKindBridge, sp.TargetKind)
	assert.Equal(t, "dev-9", sp.DeviceID)
	require.NotNil(t, sp.Serial, "serial spec must be decoded from serial_spec")
	assert.Equal(t, "/dev/ttyACM0", sp.Serial.Port)
	assert.Equal(t, 9600, sp.Serial.Baud)
	assert.Equal(t, 7, sp.Serial.DataBits)
	assert.Equal(t, "even", sp.Serial.Parity)
	assert.Equal(t, 2, sp.Serial.StopBits)
	assert.Equal(t, "rtscts", sp.Serial.Flow)
	assert.True(t, sp.Active, "a restored bridge mapping listens again")
	assert.True(t, bp.Active, "a restored bridge mapping listens again")
	assert.False(t, r2.HasReverseProxy(serialLocal))
}

func TestProxyRegistry_SetPortEnabled_PreservesBridgeColumns(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	localPort, err := r.RegisterMapping(MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-3",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB1"},
	})
	assert.NoError(t, err)

	assert.NoError(t, r.SetPortEnabled(localPort, false))
	assert.NoError(t, r.SetPortEnabled(localPort, true))

	var targetKind, deviceID, serialSpec string
	assert.NoError(t, testDB.QueryRow(
		"SELECT target_kind, device_id, serial_spec FROM forwarded_ports WHERE local_port = ?", localPort,
	).Scan(&targetKind, &deviceID, &serialSpec))
	assert.Equal(t, model.TargetKindBridge, targetKind)
	assert.Equal(t, "dev-3", deviceID)
	assert.Contains(t, serialSpec, "/dev/ttyUSB1")
}

func TestProxyRegistry_SetAllowedPorts_OnlyPrunesReverse(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// A forward mapping whose target is outside the whitelist survives.
	forwardTarget := getFreePort(t)
	forwardLocal, err := r.RegisterPort(forwardTarget, "", "forward", "http", model.DirectionForward)
	assert.NoError(t, err)

	// A reverse mapping's server-side port is bounded by the whitelist.
	reverseLocal, err := r.RegisterPort(getFreePort(t), "", "reverse", "http", model.DirectionReverse)
	assert.NoError(t, err)

	r.SetAllowedPorts(fmt.Sprintf("%d-%d", forwardLocal, forwardLocal))

	assert.NotNil(t, findPort(r, forwardLocal), "a forward mapping must survive whitelist changes")
	assert.Nil(t, findPort(r, reverseLocal), "a reverse mapping outside the whitelist must be dropped")
}

func TestProxyRegistry_BridgeAndSerial_SkipHealthCheckDial(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	serialLocal, err := r.RegisterMapping(MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	assert.NoError(t, err)

	r.SetReverseBound(serialLocal, true)
	r.checkAllPorts()
	assert.True(t, findPort(r, serialLocal).Active, "checkAllPorts must not clobber a serial mapping's Active flag")
}

// TestProxyRegistry_RegisterMapping_ExplicitLocalPort: a caller-supplied
// listening port is honored (reverse mappings bind it on the server) and is
// refused — not silently slid to another port — when already registered or
// outside allowed_ports.
func TestProxyRegistry_RegisterMapping_ExplicitLocalPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	p := getFreePort(t)
	if p < 1024 {
		t.Skipf("ephemeral port %d is privileged", p)
	}
	got, err := r.RegisterMapping(MappingInput{
		Port: 5000, Host: "", Name: "fixed", Protocol: "http",
		Direction: model.DirectionReverse, LocalPort: p,
	})
	require.NoError(t, err)
	assert.Equal(t, p, got, "the requested listening port must be used as-is")

	_, err = r.RegisterMapping(MappingInput{
		Port: 5001, Host: "", Name: "conflict", Protocol: "http",
		Direction: model.DirectionReverse, LocalPort: p,
	})
	require.Error(t, err, "an already-registered local port must be refused")

	_, err = r.RegisterMapping(MappingInput{
		Port: 5002, Host: "", Name: "privileged", Protocol: "http",
		Direction: model.DirectionReverse, LocalPort: 80,
	})
	require.Error(t, err, "a server listening port outside allowed_ports must be refused")
	require.False(t, isPortRegistered(r, 80))
}

// ---------- source (manual / auto) + idle reclamation ----------

func TestProxyRegistry_RegisterPort_DefaultsToManual(t *testing.T) {
	r := newTestRegistry(t)

	_, err := r.RegisterPort(8080, "", "api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceManual, ports[0].Source,
		"the plain RegisterPort is the user-initiated path and must register a manual mapping")
}

func TestProxyRegistry_RegisterMapping_Auto(t *testing.T) {
	r := newTestRegistry(t)

	_, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceAuto, ports[0].Source)
	assert.True(t, ports[0].IsAuto())
}

func TestProxyRegistry_RegisterMapping_UnknownSourceIsManual(t *testing.T) {
	r := newTestRegistry(t)

	_, err := r.RegisterMapping(MappingInput{Port: 8080, Host: "", Name: "api", Protocol: "tcp", Source: "whatever"})
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"an unrecognized source must fall back to manual — the side that is never reclaimed")
}

// A manual registration of an existing auto mapping takes it over, so it stops
// being reclaimable.
func TestProxyRegistry_RegisterPort_ManualTakesOverAuto(t *testing.T) {
	r := newTestRegistry(t)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceAuto, r.ListPorts()[0].Source)

	again, err := r.RegisterPort(5173, "", "Vite", "tcp", model.DirectionForward)
	assert.NoError(t, err)
	assert.Equal(t, local, again, "the same mapping must keep its local port")
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"a manual registration must promote the auto mapping")
}

// The other direction is forbidden: an automatic registration never downgrades
// a mapping the user created.
func TestProxyRegistry_RegisterPort_AutoDoesNotDowngradeManual(t *testing.T) {
	r := newTestRegistry(t)

	_, err := r.RegisterPort(5173, "", "Vite", "tcp", model.DirectionForward)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source)

	_, err = r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"an automatic registration must never make a manual mapping reclaimable")
}

// Editing a mapping is the user taking it over, so it becomes manual.
func TestProxyRegistry_UpdatePort_PromotesAutoToManual(t *testing.T) {
	r := newTestRegistry(t)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	assert.NoError(t, r.UpdatePort(local, 5173, "", "Vite", "tcp", model.DirectionForward))
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"editing an auto mapping must make it permanent")
}

// Rebind keeps the source: a client-side port conflict must not change who owns
// the mapping.
func TestProxyRegistry_RebindPort_KeepsSource(t *testing.T) {
	r := newTestRegistry(t)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	assert.NoError(t, r.RebindPort(local, local+1))
	assert.Equal(t, model.PortSourceAuto, r.ListPorts()[0].Source,
		"a rebind is a transport detail, not a change of ownership")
}

func TestProxyRegistry_ReapIdleAutoPorts_RemovesIdleAutoMapping(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	assert.Empty(t, r.ReapIdleAutoPorts(time.Now()), "not idle yet")
	assert.True(t, isPortRegistered(r, 5173))

	reaped := r.ReapIdleAutoPorts(time.Now().Add(2 * time.Minute))
	assert.Equal(t, []int{local}, reaped)
	assert.False(t, isPortRegistered(r, 5173), "the idle auto mapping must be removed")
}

func TestProxyRegistry_ReapIdleAutoPorts_KeepsManualMapping(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterPort(5173, "", "Vite", "tcp", model.DirectionForward)
	assert.NoError(t, err)

	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)))
	assert.True(t, isPortRegistered(r, 5173), "a manual mapping is never reclaimed")
}

// An open connection keeps an auto mapping alive no matter how old the clock is.
func TestProxyRegistry_ReapIdleAutoPorts_KeepsAutoWithOpenConnection(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	endConn := r.BeginForwardConnection("127.0.0.1", 5173)
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)),
		"a mapping with a live connection is in use, not idle")

	endConn()
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now()),
		"closing the connection restarts the idle clock rather than reclaiming at once")

	assert.Equal(t, 1, len(r.ReapIdleAutoPorts(time.Now().Add(2*time.Minute))),
		"once the clock runs out after the last connection closed, the mapping goes")
}

// A connection to a port that was never registered (a manual `ssh -L`) must be
// a no-op, not a crash or a phantom entry.
func TestProxyRegistry_BeginForwardConnection_UnknownPortIsNoop(t *testing.T) {
	r := newTestRegistry(t)

	end := r.BeginForwardConnection("127.0.0.1", 65530)
	end()
	end() // idempotent
	assert.Empty(t, r.ListPorts())
}

func TestProxyRegistry_ReapIdleAutoPorts_FiresReclaimedHook(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	var got []int
	r.SetPortsReclaimedHook(func(localPorts []int) { got = localPorts })

	reaped := r.ReapIdleAutoPorts(time.Now().Add(2 * time.Minute))
	assert.Equal(t, []int{local}, reaped)
	assert.Equal(t, []int{local}, got, "the hook tells clients which local ports were reclaimed")
}

func TestProxyRegistry_ReapIdleAutoPorts_SkipsReverseMapping(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterMapping(MappingInput{
		Port: 3000, Host: "", Name: "reverse", Protocol: "tcp",
		Direction: model.DirectionReverse, Source: model.PortSourceAuto,
	})
	assert.NoError(t, err)

	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)),
		"a reverse mapping is owned by the client's tunnel session, never reaped")
}

// An auto mapping survives a restart as auto (the source column round-trips),
// and a restored auto mapping gets a fresh idle window instead of being reaped
// on the first round.
func TestProxyRegistry_AutoSourcePersistsAcrossRestart(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	require.NoError(t, err)
	r.Stop()

	var source string
	require.NoError(t, testDB.QueryRow(
		"SELECT source FROM forwarded_ports WHERE local_port = ?", local).Scan(&source))
	assert.Equal(t, model.PortSourceAuto, source)

	restored := NewProxyRegistry(0)
	defer restored.Stop()
	ports := restored.ListPorts()
	require.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceAuto, ports[0].Source, "source must survive the DB round-trip")
	assert.True(t, ports[0].IsAuto())

	restored.SetIdleTimeoutForTest(time.Minute)
	assert.Empty(t, restored.ReapIdleAutoPorts(time.Now()),
		"a restored auto mapping starts with a full idle window")
}

// A manual registration that takes over an auto mapping writes the whole row,
// so the takeover survives a restart too.
func TestProxyRegistry_ManualTakeoverPersists(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	require.NoError(t, err)

	_, err = r.RegisterPort(5173, "", "Vite", "tcp", model.DirectionForward)
	require.NoError(t, err)
	r.Stop()

	var source string
	require.NoError(t, testDB.QueryRow(
		"SELECT source FROM forwarded_ports WHERE local_port = ?", local).Scan(&source))
	assert.Equal(t, model.PortSourceManual, source,
		"a manual takeover must be persisted, not only flipped in memory")
}

// Editing a mapping that moves its local port carries the usage clock along:
// an open connection stays counted, so the mapping is not reaped under it.
func TestProxyRegistry_UpdatePort_MovesActivityClock(t *testing.T) {
	r := newTestRegistry(t)
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterMapping(MappingInput{
		Port: 5173, Host: "", Name: "浏览器页签", Protocol: "tcp",
		Direction: model.DirectionForward, Source: model.PortSourceAuto,
	})
	require.NoError(t, err)

	endConn := r.BeginForwardConnection("127.0.0.1", 5173)
	// Retarget to another port: the local port changes (5173 → 5174), and the
	// mapping becomes manual anyway; the clock must follow the new key.
	require.NoError(t, r.UpdatePort(local, 5174, "", "Vite", "tcp", model.DirectionForward))

	r.mu.RLock()
	_, oldHas := r.activity[local]
	_, newHas := r.activity[local+1]
	r.mu.RUnlock()
	assert.False(t, oldHas, "the old key must not keep an activity entry")
	assert.True(t, newHas, "the usage clock must move to the new key")
	endConn()
}
