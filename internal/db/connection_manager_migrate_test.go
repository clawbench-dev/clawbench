package db

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// legacyConnectionManagerSchema is the pre-unification shape of the connection
// manager tables (device_networks + device_services + device_connection_events,
// connection_devices with network_id) as written into a hand-built old
// database by TestInitDBMigratesLegacyConnectionManagerTables.
const legacyConnectionManagerSchema = `
CREATE TABLE device_networks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE connection_devices (
    id TEXT PRIMARY KEY,
    network_id TEXT NOT NULL REFERENCES device_networks(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('native', 'connector')),
    platform TEXT NOT NULL DEFAULT '',
    capabilities TEXT NOT NULL DEFAULT '[]',
    credential_hash TEXT NOT NULL DEFAULT '',
    generation INTEGER NOT NULL DEFAULT 1,
    revoked INTEGER NOT NULL DEFAULT 0,
    last_seen_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_connection_devices_network ON connection_devices(network_id, revoked, name);
CREATE TABLE device_services (
    id TEXT PRIMARY KEY,
    project_id INTEGER NOT NULL,
    device_id TEXT NOT NULL REFERENCES connection_devices(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN ('ssh', 'serial')),
    spec TEXT NOT NULL DEFAULT '',
    spec_key TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    port INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, device_id, spec_key)
);
CREATE INDEX idx_device_services_scope ON device_services(project_id, device_id, enabled);
CREATE TABLE device_connection_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id INTEGER NOT NULL DEFAULT 0,
    device_id TEXT NOT NULL DEFAULT '',
    service_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL CHECK (action IN ('probe', 'scan', 'pair', 'revoke', 'connect', 'disconnect', 'stream')),
    actor TEXT NOT NULL DEFAULT '',
    ok INTEGER NOT NULL DEFAULT 0,
    detail TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE forwarded_ports (
    local_port INTEGER PRIMARY KEY,
    port INTEGER NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    protocol TEXT NOT NULL DEFAULT 'http',
    direction TEXT NOT NULL DEFAULT 'forward',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE ssh_connections (
    id                 TEXT PRIMARY KEY,
    name               TEXT NOT NULL,
    host               TEXT NOT NULL,
    port               INTEGER NOT NULL DEFAULT 22,
    username           TEXT NOT NULL,
    auth               TEXT NOT NULL DEFAULT 'password',
    secret_ref         TEXT NOT NULL DEFAULT '',
    identity_file      TEXT NOT NULL DEFAULT '',
    host_key           TEXT NOT NULL DEFAULT '',
    via                TEXT NOT NULL DEFAULT '',
    via_service_id     TEXT NOT NULL DEFAULT '',
    last_connected_at  DATETIME,
    created_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_ssh_connections_name ON ssh_connections(name);
`

// TestInitDBMigratesLegacyConnectionManagerTables builds an old database by
// hand (networks + services + audit table, connection_devices with network_id,
// ssh_connections with via_service_id, legacy forwarded_ports), runs InitDB and
// asserts the final §7.2 shape:
//   - device_services / device_networks / device_connection_events are gone;
//   - device_services became reverse bridge mappings on forwarded_ports with
//     the ssh target from its spec JSON and the serial spec converted;
//   - ssh_connections.via_service_id became via_mapping_local_port pointing at
//     the converted mapping (an unmappable reference falls back to direct);
//   - connection_devices lost network_id and gained local_id.
func TestInitDBMigratesLegacyConnectionManagerTables(t *testing.T) {
	withTempDataDir(t)
	t.Cleanup(store.Close)

	dbPath := filepath.Join(model.DataDir, "ClawBench.db")
	legacy, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	legacy.SetMaxOpenConns(1)
	_, err = legacy.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	_, err = legacy.Exec(legacyConnectionManagerSchema)
	require.NoError(t, err)
	_, err = legacy.Exec(`
		INSERT INTO device_networks(id, name) VALUES ('net1', 'Office LAN');
		INSERT INTO connection_devices(id, network_id, name, kind, platform)
		VALUES ('dev1', 'net1', 'Lab bridge', 'connector', 'linux');
		INSERT INTO device_services(id, project_id, device_id, name, protocol, spec, spec_key, host, port, enabled)
		VALUES
		  ('svc-ssh', 1, 'dev1', 'router ssh', 'ssh', '{"host":"192.168.1.10","port":22}', 'tcp:192.168.1.10:22', 'fallback-host', 22, 1),
		  ('svc-serial', 1, 'dev1', 'arduino', 'serial',
		   '{"port":"/dev/ttyUSB0","baud":115200,"data_bits":7,"parity":"none","stop_bits":2,"flow":"none"}',
		   'serial:/dev/ttyUSB0', '', 0, 1);
		INSERT INTO device_connection_events(device_id, action, actor) VALUES ('dev1', 'scan', 'user');
		INSERT INTO forwarded_ports(local_port, port, host, name, protocol, direction)
		VALUES (8080, 3000, '127.0.0.1', 'existing web', 'http', 'forward');
		INSERT INTO ssh_connections(id, name, host, port, username, via, via_service_id)
		VALUES
		  ('ssh-1', 'via router', '10.0.0.1', 22, 'root', 'dev1', 'svc-ssh'),
		  ('ssh-2', 'stale service', '10.0.0.2', 22, 'root', 'dev1', 'svc-missing');
	`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	require.NoError(t, InitDB(true))

	read := store.ReadDB()

	// --- retired tables are gone -------------------------------------------
	for _, tbl := range []string{"device_services", "device_networks", "device_connection_events"} {
		var n int
		require.NoError(t, read.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&n))
		assert.Equal(t, 0, n, "retired table %s must be dropped", tbl)
	}

	// --- forwarded_ports: old row kept, services became bridge mappings ----
	var (
		targetKind   string
		deviceID     string
		direction    string
		protocol     string
		host         string
		port         int
		serialSpec   string
		name         string
		enabled      int
		sshLocalPort int
		serialPort   int
	)
	require.NoError(t, read.QueryRow(`SELECT target_kind, device_id, direction, protocol, host, port, name, enabled
		FROM forwarded_ports WHERE local_port = 8080`).Scan(
		&targetKind, &deviceID, &direction, &protocol, &host, &port, &name, &enabled))
	assert.Equal(t, "local", targetKind, "existing mappings stay local-targeted")
	assert.Equal(t, "", deviceID)
	assert.Equal(t, "forward", direction)
	assert.Equal(t, 3000, port)
	assert.Equal(t, "existing web", name)

	require.NoError(t, read.QueryRow(`SELECT local_port, device_id, direction, protocol, host, port, name, enabled
		FROM forwarded_ports WHERE target_kind = 'bridge' AND protocol = 'ssh'`).Scan(
		&sshLocalPort, &deviceID, &direction, &protocol, &host, &port, &name, &enabled))
	assert.GreaterOrEqual(t, sshLocalPort, 1024)
	assert.LessOrEqual(t, sshLocalPort, 65535)
	assert.Equal(t, "dev1", deviceID)
	assert.Equal(t, "reverse", direction)
	assert.Equal(t, "192.168.1.10", host, "ssh target comes from the service spec JSON")
	assert.Equal(t, 22, port)
	assert.Equal(t, "router ssh", name)
	assert.Equal(t, 1, enabled)

	require.NoError(t, read.QueryRow(`SELECT local_port, device_id, direction, host, port, serial_spec, name
		FROM forwarded_ports WHERE target_kind = 'bridge' AND protocol = 'serial'`).Scan(
		&serialPort, &deviceID, &direction, &host, &port, &serialSpec, &name))
	assert.GreaterOrEqual(t, serialPort, 1024)
	assert.NotEqual(t, sshLocalPort, serialPort, "each service gets its own local port")
	assert.Equal(t, "dev1", deviceID)
	assert.Equal(t, "reverse", direction)
	assert.Equal(t, "", host, "serial mappings carry no host")
	assert.Equal(t, 0, port, "serial mappings carry no TCP port")
	assert.Equal(t, "arduino", name)

	var serial model.SerialSpec
	require.NoError(t, json.Unmarshal([]byte(serialSpec), &serial))
	assert.Equal(t, "/dev/ttyUSB0", serial.Port)
	assert.Equal(t, 115200, serial.Baud)
	assert.Equal(t, 7, serial.DataBits, "legacy data_bits must survive the key rename")
	assert.Equal(t, 2, serial.StopBits, "legacy stop_bits must survive the key rename")

	// --- ssh_connections: via_mapping_local_port replaces via_service_id ----
	var hasViaServiceID, hasViaMappingPort int
	require.NoError(t, read.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('ssh_connections') WHERE name = 'via_service_id'").Scan(&hasViaServiceID))
	require.NoError(t, read.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('ssh_connections') WHERE name = 'via_mapping_local_port'").Scan(&hasViaMappingPort))
	assert.Equal(t, 0, hasViaServiceID)
	assert.Equal(t, 1, hasViaMappingPort)

	var via string
	var viaPort int
	require.NoError(t, read.QueryRow(
		"SELECT via, via_mapping_local_port FROM ssh_connections WHERE id = 'ssh-1'").Scan(&via, &viaPort))
	assert.Equal(t, "dev1", via)
	assert.Equal(t, sshLocalPort, viaPort)

	require.NoError(t, read.QueryRow(
		"SELECT via, via_mapping_local_port FROM ssh_connections WHERE id = 'ssh-2'").Scan(&via, &viaPort))
	assert.Equal(t, "", via, "unmappable via_service_id falls back to a direct connection")
	assert.Equal(t, 0, viaPort)

	// --- connection_devices: network_id gone, local_id added ----------------
	var hasNetworkID, hasLocalID int
	require.NoError(t, read.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('connection_devices') WHERE name = 'network_id'").Scan(&hasNetworkID))
	require.NoError(t, read.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('connection_devices') WHERE name = 'local_id'").Scan(&hasLocalID))
	assert.Equal(t, 0, hasNetworkID)
	assert.Equal(t, 1, hasLocalID)

	var devName, localID string
	require.NoError(t, read.QueryRow(
		"SELECT name, local_id FROM connection_devices WHERE id = 'dev1'").Scan(&devName, &localID))
	assert.Equal(t, "Lab bridge", devName)
	assert.Equal(t, "", localID)

	var localIndexes int
	require.NoError(t, read.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name = 'idx_connection_devices_local'").Scan(&localIndexes))
	assert.Equal(t, 1, localIndexes)

	// --- second startup is a no-op ------------------------------------------
	var before int
	require.NoError(t, read.QueryRow("SELECT COUNT(*) FROM forwarded_ports").Scan(&before))
	require.NoError(t, InitDB(true))
	var after int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM forwarded_ports").Scan(&after))
	assert.Equal(t, before, after, "migration must be idempotent")
}
