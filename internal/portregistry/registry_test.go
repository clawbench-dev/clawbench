package portregistry

import (
	"database/sql"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/model"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/assert"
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
	return NewProxyRegistry(0)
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
	return "http"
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
	assert.Equal(t, "https", moved.Protocol)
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
	assert.Equal(t, "https", ports[0].Protocol)

	_, err = r.RegisterPort(8080, "", "plain", "http", "")
	assert.NoError(t, err)

	protocol := getPortProtocol(r, 4443)
	assert.Equal(t, "https", protocol)

	protocol = getPortProtocol(r, 8080)
	assert.Equal(t, "http", protocol)

	// Unregistered port defaults to http
	protocol = getPortProtocol(r, 9999)
	assert.Equal(t, "http", protocol)
}

func TestProxyRegistry_RegisterPort_InvalidProtocolDefaultsToHTTP(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "test", "ftp", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Equal(t, "http", ports[0].Protocol) // non-https defaults to http
}

func TestParseProcNetTCPData(t *testing.T) {
	data := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1394 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 67890 1 0000000000000000 20 0 0 10 -1
   2: 00000000:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 11111 1 0000000000000000 100 0 0 10 0
   3: 00000000:1F90 00000000:0000 06 00000000:00000000 00:00000000 00000000     0        0 22222 1 0000000000000000 100 0 0 10 0
`
	// 0x1F90 = 8080 (LISTEN), 0x1394 = 5012 (LISTEN), 0x0050 = 80 (LISTEN)
	// Line 3 has state 06 (TIME_WAIT), should be skipped
	portInodes := parseProcNetTCPData(data)
	assert.Contains(t, portInodes, 8080)
	assert.Contains(t, portInodes, 5012)
	assert.Contains(t, portInodes, 80)
	assert.Len(t, portInodes, 3)
	// Verify inode values
	assert.Equal(t, uint64(12345), portInodes[8080])
	assert.Equal(t, uint64(67890), portInodes[5012])
	assert.Equal(t, uint64(11111), portInodes[80])
}

func TestParseProcNetTCPData_Empty(t *testing.T) {
	portInodes := parseProcNetTCPData("")
	assert.Empty(t, portInodes)
}

func TestParseProcNetTCPData_HeaderOnly(t *testing.T) {
	data := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
`
	portInodes := parseProcNetTCPData(data)
	assert.Empty(t, portInodes)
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
	assert.Equal(t, "http", protocol)

	err = testDB.QueryRow("SELECT name, protocol FROM forwarded_ports WHERE port = 8080").Scan(&name, &protocol)
	assert.NoError(t, err)
	assert.Equal(t, "API", name)
	assert.Equal(t, "https", protocol)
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
	assert.Equal(t, "http", ports[0].Protocol)
	assert.Equal(t, 8080, ports[1].Port)
	assert.Equal(t, "API", ports[1].Name)
	assert.Equal(t, "https", ports[1].Protocol)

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

	// Insert a port directly into DB that is outside the default allowed range (1024-65535)
	_, err := testDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (80, 80, '', 'system', 'http')")
	assert.NoError(t, err)

	// Create registry — port 80 should be skipped by default (ISS-186)
	r := NewProxyRegistry(0)
	defer r.Stop()

	assert.False(t, isPortRegistered(r, 80))
	ports := r.ListPorts()
	assert.Empty(t, ports)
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
	assert.Equal(t, "https", protocol)
}

func TestProxyRegistry_GetPortProtocol_Unregistered(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	protocol := getPortProtocol(r, 9999)
	assert.Equal(t, "http", protocol, "unregistered port should default to http")
}

func TestProxyRegistry_GetPortProtocol_EmptyProtocol(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Register with http (default protocol)
	_, err := r.RegisterPort(8080, "", "web", "http", "")
	assert.NoError(t, err)

	protocol := getPortProtocol(r, 8080)
	assert.Equal(t, "http", protocol)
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
	assert.Equal(t, "https", ports[0].Protocol)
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

func TestProxyRegistry_UpdatePort_PortNotAllowed(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.SetAllowedPorts("8000-9000")
	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 80, "", "test", "http", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not in the allowed range")
}

func TestProxyRegistry_UpdatePort_ProtocolDefault(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	r.RegisterPort(8080, "", "api", "http", "")

	err := r.UpdatePort(8080, 8080, "", "api", "ftp", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Equal(t, "http", ports[0].Protocol, "non-https should default to http")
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
	assert.Equal(t, "https", protocol)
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

func TestProxyRegistry_RegisterPort_PrivilegedPort(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Port 80 should be blocked by default (ISS-186 — default is now 1024-65535)
	_, err := r.RegisterPort(80, "", "http-server", "http", "")
	assert.Error(t, err, "port 80 should be blocked by default")
	assert.Contains(t, err.Error(), "not in the allowed range")
}

func TestProxyRegistry_RegisterPort_Port443(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	// Port 443 should be blocked by default (ISS-186 — default is now 1024-65535)
	_, err := r.RegisterPort(443, "", "https-server", "https", "")
	assert.Error(t, err, "port 443 should be blocked by default")
	assert.Contains(t, err.Error(), "not in the allowed range")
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

// ---------- classifyPort ----------

// noProbe fails the test if it is ever called. Used to prove that the
// known-service early returns never fall through to a TLS probe.
func noProbe(t *testing.T) tlsProbe {
	t.Helper()
	return func(port int) bool {
		t.Fatalf("probe must not be called for port %d (early return expected)", port)
		return false
	}
}

func TestClassifyPort_WellKnownNonHTTP(t *testing.T) {
	tests := []struct {
		name     string
		port     int
		procName string
		expected string
	}{
		{"SSH 22", 22, "", "other"},
		{"SSH 2222", 2222, "", "other"},
		{"SMTP 25", 25, "", "other"},
		{"SMTP 465", 465, "", "other"},
		{"SMTP 587", 587, "", "other"},
		{"MySQL 3306", 3306, "", "other"},
		{"PostgreSQL 5432", 5432, "", "other"},
		{"Redis 6379", 6379, "", "other"},
		{"MongoDB 27017", 27017, "", "other"},
		{"FTP 21", 21, "", "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, classifyPort(tt.port, tt.procName, noProbe(t)))
		})
	}
}

func TestClassifyPort_ProcessName(t *testing.T) {
	tests := []struct {
		name     string
		port     int
		procName string
		expected string
	}{
		{"sshd process", 1234, "sshd", "other"},
		{"ssh process", 1234, "ssh", "other"},
		{"mysql process", 1234, "mysql", "other"},
		{"mysqld process", 1234, "mysqld", "other"},
		{"postgres process", 1234, "postgres", "other"},
		{"redis-server process", 1234, "redis-server", "other"},
		{"mongod process", 1234, "mongod", "other"},
		{"case insensitive SSH", 1234, "SSHD", "other"},
		{"partial match sshd", 1234, "/usr/sbin/sshd", "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, classifyPort(tt.port, tt.procName, noProbe(t)))
		})
	}
}

func TestClassifyPort_EarlyReturnDoesNotProbe(t *testing.T) {
	// A process name match must short-circuit BEFORE the TLS probe. If the
	// implementation probed first, noProbe would fail this test.
	assert.Equal(t, "other", classifyPort(6379, "redis-server", noProbe(t)))
	assert.Equal(t, "other", classifyPort(22, "", noProbe(t)))
}

func TestClassifyPort_UnknownProcessUsesProbe(t *testing.T) {
	// Unknown process on an unknown port falls through to the probe.
	assert.Equal(t, "http", classifyPort(8080, "myapp", func(int) bool { return false }))
	assert.Equal(t, "https", classifyPort(8080, "myapp", func(int) bool { return true }))
	assert.Equal(t, "http", classifyPort(3000, "node", func(int) bool { return false }))
}

// ---------- classifyPorts (parallel probing) ----------

// TestClassifyPorts_ConcurrencyBounded proves two things at once that are
// invisible from the outside: that probing actually runs in parallel, and that
// the parallelism is capped. The probe blocks until released, so with more
// inputs than the bound exactly `detectProbeConcurrency` probes must be in
// flight simultaneously — a serial implementation would stall after the first.
func TestClassifyPorts_ConcurrencyBounded(t *testing.T) {
	const n = detectProbeConcurrency * 3
	infos := make([]detectedPortInfo, n)
	for i := range infos {
		infos[i] = detectedPortInfo{Port: 10000 + i}
	}

	entered := make(chan struct{}, n)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	// Deferred so a t.Fatal cannot leak goroutines blocked on release.
	defer unblock()

	var inFlight, maxSeen atomic.Int64
	probe := func(int) bool {
		cur := inFlight.Add(1)
		for {
			seen := maxSeen.Load()
			if cur <= seen || maxSeen.CompareAndSwap(seen, cur) {
				break
			}
		}
		entered <- struct{}{}
		<-release
		inFlight.Add(-1)
		return false
	}

	done := make(chan struct{})
	var got []DetectedPort
	go func() {
		defer close(done)
		got = classifyPorts(infos, probe)
	}()

	for i := range detectProbeConcurrency {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d probes ran concurrently; expected %d (serial regression?)", i, detectProbeConcurrency)
		}
	}

	// Exact equality also proves the bound is not exceeded.
	assert.Equal(t, int64(detectProbeConcurrency), maxSeen.Load(), "probe concurrency must equal the configured bound")

	unblock()
	<-done

	assert.Len(t, got, n)
}

// TestClassifyPorts_OrderPreserved pins that results line up with the input
// slice rather than completion order (a real risk once probes run in parallel
// with varying latencies).
func TestClassifyPorts_OrderPreserved(t *testing.T) {
	// Deliberately unsorted, and the probe's latency varies with the port so
	// completion order differs from input order.
	infos := []detectedPortInfo{
		{Port: 9000, ProcessName: "c"},
		{Port: 1000, ProcessName: "a"},
		{Port: 5000, ProcessName: "b"},
	}
	probe := func(port int) bool {
		time.Sleep(time.Duration(port%3) * 10 * time.Millisecond)
		return port == 5000
	}

	got := classifyPorts(infos, probe)

	assert.Len(t, got, len(infos))
	for i, info := range infos {
		assert.Equal(t, info.Port, got[i].Port, "index %d must hold input port", i)
		assert.Equal(t, info.ProcessName, got[i].ProcessName, "index %d must hold input process", i)
	}
	// Probe results must land on the right entries.
	assert.Equal(t, "http", got[0].Protocol)  // 9000
	assert.Equal(t, "http", got[1].Protocol)  // 1000
	assert.Equal(t, "https", got[2].Protocol) // 5000
}

func TestClassifyPorts_EmptyInput(t *testing.T) {
	got := classifyPorts(nil, func(int) bool {
		t.Fatal("probe must not run for an empty input")
		return false
	})
	assert.Empty(t, got)
}

// TestClassifyPorts_NonProbedPortsDoNotUseProbe confirms known services are
// classified without touching the network even in the parallel path.
func TestClassifyPorts_NonProbedPortsDoNotUseProbe(t *testing.T) {
	infos := []detectedPortInfo{
		{Port: 22, ProcessName: ""},
		{Port: 6379, ProcessName: "redis-server"},
	}
	got := classifyPorts(infos, noProbe(t))
	assert.Len(t, got, 2)
	assert.Equal(t, "other", got[0].Protocol)
	assert.Equal(t, "other", got[1].Protocol)
}

// ---------- probe timeout budget ----------

// TestDetectProbeTimeoutBudget guards the invariant that one port's probe can
// never blow the request budget. The frontend aborts the scan after 10s, and a
// busy host can expose 100+ ports, so a per-port budget approaching seconds
// would make the endpoint unusable (the original bug: 1s dial + 2s handshake).
func TestDetectProbeTimeoutBudget(t *testing.T) {
	perPort := detectDialTimeout + detectHandshakeTimeout
	assert.LessOrEqual(t, perPort, 1*time.Second,
		"per-port probe budget must stay small; see the frontend detect timeout")
}

// TestDetectTLS_NonTLSListenerReturnsFalse is the behavioral counterpart: a
// listener that accepts TCP but never speaks TLS must be reported as non-TLS.
func TestDetectTLS_NonTLSListenerReturnsFalse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	defer ln.Close()

	// Accept and hold connections open so the client waits for a reply that
	// never comes (the realistic shape of an HTTP listener being TLS-probed).
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	defer func() {
		for {
			select {
			case c := <-accepted:
				c.Close()
			default:
				return
			}
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	assert.False(t, detectTLS(port), "a non-TLS listener must not be classified as https")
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
	err = r.startReverseProxy(localPort, 9090, "192.168.1.200", "http")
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
	assert.Equal(t, "https", p.Protocol)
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

// ---------- source (manual / auto) + idle reclamation ----------

func TestProxyRegistry_RegisterPort_DefaultsToManual(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(8080, "", "api", "http", "")
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceManual, ports[0].Source,
		"the plain RegisterPort is the user-initiated path and must register a manual mapping")
}

func TestProxyRegistry_RegisterPortWithSource_Auto(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceAuto, ports[0].Source)
	assert.True(t, ports[0].IsAuto())
}

func TestProxyRegistry_RegisterPortWithSource_UnknownSourceIsManual(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPortWithSource(8080, "", "api", "http", "", "whatever")
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"an unrecognized source must fall back to manual — the side that is never reclaimed")
}

// A manual registration of an existing auto mapping takes it over, so it stops
// being reclaimable.
func TestProxyRegistry_RegisterPort_ManualTakesOverAuto(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceAuto, r.ListPorts()[0].Source)

	// The user adds the same mapping from the panel: same (direction, port, host).
	again, err := r.RegisterPort(5173, "", "Vite", "http", model.DirectionForward)
	assert.NoError(t, err)
	assert.Equal(t, local, again, "the same mapping must keep its local port")
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"a manual registration must promote the auto mapping")
}

// The other direction is forbidden: an automatic registration never downgrades
// a mapping the user created.
func TestProxyRegistry_RegisterPort_AutoDoesNotDowngradeManual(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	_, err := r.RegisterPort(5173, "", "Vite", "http", model.DirectionForward)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source)

	_, err = r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"an automatic registration must never make a manual mapping reclaimable")
}

// Editing a mapping is the user taking it over, so it becomes manual.
func TestProxyRegistry_UpdatePort_PromotesAutoToManual(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	assert.NoError(t, r.UpdatePort(local, 5173, "", "Vite", "http", model.DirectionForward))
	assert.Equal(t, model.PortSourceManual, r.ListPorts()[0].Source,
		"editing an auto mapping must make it permanent")
}

// Rebind keeps the source: a client-side port conflict must not change who owns
// the mapping.
func TestProxyRegistry_RebindPort_KeepsSource(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	assert.NoError(t, r.RebindPort(local, local+1))
	assert.Equal(t, model.PortSourceAuto, r.ListPorts()[0].Source,
		"a rebind is a transport detail, not a change of ownership")
}

func TestProxyRegistry_ReapIdleAutoPorts_RemovesIdleAutoMapping(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	// Not idle yet: one minute has not passed.
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now()))
	assert.True(t, isPortRegistered(r, 5173))

	reaped := r.ReapIdleAutoPorts(time.Now().Add(2 * time.Minute))
	assert.Equal(t, []int{local}, reaped)
	assert.False(t, isPortRegistered(r, 5173), "the idle auto mapping must be removed")
}

func TestProxyRegistry_ReapIdleAutoPorts_KeepsManualMapping(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterPort(5173, "", "Vite", "http", model.DirectionForward)
	assert.NoError(t, err)

	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)))
	assert.True(t, isPortRegistered(r, 5173), "a manual mapping is never reclaimed")
}

// An open connection keeps an auto mapping alive no matter how old the clock is.
func TestProxyRegistry_ReapIdleAutoPorts_KeepsAutoWithOpenConnection(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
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
func TestProxyRegistry_BeginForwardConnection_UnknownPortIsNoOp(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	endConn := r.BeginForwardConnection("127.0.0.1", 9999)
	assert.NotNil(t, endConn)
	endConn()
	endConn() // idempotent
	assert.Empty(t, r.ListPorts())
}

// An empty host and "localhost" both mean the server's own loopback, which is
// how the tunnel paths dial, so usage must match either spelling.
func TestProxyRegistry_BeginForwardConnection_MatchesHostSpellings(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	endConn := r.BeginForwardConnection("localhost", 5173)
	defer endConn()
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)),
		"a connection dialed as localhost belongs to the entry whose host is empty")
}

// Reclaimed ports are reported to the hook so connected clients can drop their
// local listeners.
func TestProxyRegistry_ReapIdleAutoPorts_NotifiesHook(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	var notified []int
	r.SetPortsReclaimedHook(func(localPorts []int) { notified = localPorts })

	r.ReapIdleAutoPorts(time.Now().Add(2 * time.Minute))
	assert.Equal(t, []int{local}, notified)
}

// A restart must not make every restored auto mapping look idle: usage lives in
// memory only, so the loaded entry gets a full idle window.
func TestProxyRegistry_LoadPortsFromDB_AutoGetsFullIdleWindow(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	_, err := testDB.Exec(
		"INSERT INTO forwarded_ports (local_port, port, host, name, protocol, direction, enabled, source) VALUES (5173, 5173, '', '浏览器页签', 'http', 'forward', 1, 'auto')")
	assert.NoError(t, err)

	r := NewProxyRegistry(0)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	ports := r.ListPorts()
	assert.Len(t, ports, 1)
	assert.Equal(t, model.PortSourceAuto, ports[0].Source, "the source must survive a restart")

	assert.Empty(t, r.ReapIdleAutoPorts(time.Now()),
		"a mapping restored from the DB must not be reaped on the first round")
}

// The source column must be persisted and read back.
func TestProxyRegistry_SourcePersistsToDB(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r := NewProxyRegistry(0)
	defer r.Stop()

	_, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	var source string
	err = testDB.QueryRow("SELECT source FROM forwarded_ports WHERE local_port = 5173").Scan(&source)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceAuto, source)

	// A manual takeover must be written back too.
	_, err = r.RegisterPort(5173, "", "Vite", "http", model.DirectionForward)
	assert.NoError(t, err)
	err = testDB.QueryRow("SELECT source FROM forwarded_ports WHERE local_port = 5173").Scan(&source)
	assert.NoError(t, err)
	assert.Equal(t, model.PortSourceManual, source)
}

// A connection that stays open across a re-key (RebindPort moves the same
// activity object to a new key) must still be released when it closes. If the
// closure were keyed by local port it would find nothing and leave conns > 0
// forever, making an auto mapping rebound mid-connection permanently unreapable.
func TestProxyRegistry_BeginForwardConnection_SurvivesRebind(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	local, err := r.RegisterPortWithSource(5173, "", "浏览器页签", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	endConn := r.BeginForwardConnection("127.0.0.1", 5173)
	assert.NoError(t, r.RebindPort(local, local+1))

	// Still open: the mapping is in use, wherever it is keyed now.
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)))

	endConn()
	assert.Equal(t, []int{local + 1}, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)),
		"after the connection closed, the rebind mapping must be reclaimable again")
}

// targetHostKey collapses every loopback spelling so a connection dialed as one
// of them matches an entry whose host is another.
func TestTargetHostKey_NormalizesLoopbackSpellings(t *testing.T) {
	for _, h := range []string{"", "localhost", "LOCALHOST", "localhost.", "127.0.0.1", "::1", "[::1]", "127.1.2.3", " 127.0.0.1 "} {
		assert.Equal(t, "127.0.0.1", targetHostKey(h), "%q 应当归一到 127.0.0.1", h)
	}
	assert.Equal(t, "192.168.1.10", targetHostKey("192.168.1.10"))
	assert.Equal(t, "example.com", targetHostKey("Example.COM"))
}

// A mapping whose host is a LAN address matches a connection dialed with that
// address, and does not match a loopback one.
func TestProxyRegistry_BeginForwardConnection_MatchesNonLoopbackHost(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()
	r.SetIdleTimeoutForTest(time.Minute)

	_, err := r.RegisterPortWithSource(8080, "192.168.1.10", "remote", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)

	// A loopback connection to the same port belongs to a different mapping.
	endLoop := r.BeginForwardConnection("127.0.0.1", 8080)
	endLoop()
	assert.Equal(t, 1, len(r.ReapIdleAutoPorts(time.Now().Add(time.Hour))),
		"a loopback connection must not keep a LAN-host mapping alive")

	// Re-register and check the real target keeps it alive.
	_, err = r.RegisterPortWithSource(8080, "192.168.1.10", "remote", "http", model.DirectionForward, model.PortSourceAuto)
	assert.NoError(t, err)
	end := r.BeginForwardConnection("192.168.1.10", 8080)
	assert.Empty(t, r.ReapIdleAutoPorts(time.Now().Add(time.Hour)),
		"a connection to the mapping's own host must keep it alive")
	end()
}
