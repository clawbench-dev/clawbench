package model

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupTestDBForDiscovery creates an in-memory SQLite with the agents table.
func setupTestDBForDiscovery(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	// A single connection: an in-memory SQLite database is per-connection, so
	// allowing a second one would silently give queries an empty schema.
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS harnesses (
			id TEXT PRIMARY KEY,
			vendor TEXT NOT NULL,
			name TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			acp_command TEXT NOT NULL DEFAULT '',
			detected INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			models TEXT NOT NULL DEFAULT '[]',
			models_auto_detected INTEGER NOT NULL DEFAULT 0,
			thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
			acp_available_modes TEXT NOT NULL DEFAULT '[]',
			acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
			acp_available_commands TEXT NOT NULL DEFAULT '[]',
			acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_initialized INTEGER NOT NULL DEFAULT 0,
			acp_config_options TEXT NOT NULL DEFAULT '',
			acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
			acp_mcp_http INTEGER NOT NULL DEFAULT 0,
			acp_mcp_sse INTEGER NOT NULL DEFAULT 0,
			acp_load_session INTEGER NOT NULL DEFAULT 0,
			acp_list_sessions INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_confirmed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_confirmed INTEGER NOT NULL DEFAULT 0,
			tool_budgets TEXT NOT NULL DEFAULT '{}',
			base_prompt TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_harnesses_vendor ON harnesses(vendor);
		CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			harness_id TEXT NOT NULL DEFAULT '',
			thinking_effort TEXT NOT NULL DEFAULT '',
			preferred_mode TEXT NOT NULL DEFAULT '',
			preferred_model TEXT NOT NULL DEFAULT '',
			preferred_thinking_effort TEXT NOT NULL DEFAULT '',
			preferred_config_options TEXT NOT NULL DEFAULT '{}',
			custom_system_prompt TEXT NOT NULL DEFAULT '',
			avatar TEXT NOT NULL DEFAULT '',
			avatar_style TEXT NOT NULL DEFAULT '',
			avatar_seed TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			auto_approve INTEGER NOT NULL DEFAULT 0,
			disabled INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			provider_id INTEGER DEFAULT NULL,
			mcp_servers TEXT NOT NULL DEFAULT '{}',
			tool_policy TEXT NOT NULL DEFAULT '{"allow":[]}',
			skill_allow TEXT NOT NULL DEFAULT '[]',
			skill_unpicked TEXT NOT NULL DEFAULT '[]',
			kb_collections TEXT NOT NULL DEFAULT '{"picked":[],"unpicked":[]}',
			delegation_models TEXT NOT NULL DEFAULT '[]',
			source_app TEXT NOT NULL DEFAULT '',
			source_key TEXT NOT NULL DEFAULT '',
			tool_policy_custom INTEGER NOT NULL DEFAULT 0,
			skip_project_context INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_agents_harness ON agents(harness_id);
		CREATE INDEX IF NOT EXISTS idx_agents_sort ON agents(sort_order);
	`)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// isolateAgentGlobals saves and clears the package-level agent state, restoring
// it after the test.
func isolateAgentGlobals(t *testing.T) {
	t.Helper()
	origAgents := Agents
	origList := AgentList
	t.Cleanup(func() {
		Agents = origAgents
		AgentList = origList
	})
	Agents = make(map[string]*Agent)
	AgentList = nil
}

// withBackendSpec registers an extra BackendSpec for the duration of a test.
//
// The registry is built lazily by a sync.Once, so appending before the first
// GetBackendRegistry() call would be discarded when the once fires. Calling
// GetBackendRegistry() first forces initialization, making the append reliable
// regardless of which test ran before.
func withBackendSpec(t *testing.T, spec BackendSpec) {
	t.Helper()
	orig := GetBackendRegistry()
	BackendRegistry = append(append([]BackendSpec{}, orig...), spec)
	t.Cleanup(func() { BackendRegistry = orig })
}

// ---------------------------------------------------------------------------
// TestLoadAgentsIntoMemoryFromDB_SortsBySortOrder pins the user-order contract:
// AgentList is ordered by (sort_order, id), so the settings-page drag order is
// what every in-memory consumer sees. All-equal sort_order (the upgrade case)
// falls back to id, keeping the pre-existing order.
func TestLoadAgentsIntoMemoryFromDB_SortsBySortOrder(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// Inserted in an order that differs from both id and sort_order so the test
	// distinguishes "as inserted", "by id" and "by sort_order".
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES ('hx', 'x', 'X')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id, sort_order) VALUES
		('b', 'B', 'hx', 0),
		('a', 'A', 'hx', 2),
		('c', 'C', 'hx', 1)`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))

	list := GetAgentList()
	got := make([]string, 0, len(list))
	for _, a := range list {
		got = append(got, a.ID)
	}
	assert.Equal(t, []string{"b", "c", "a"}, got, "ordered by sort_order, not id")

	// All-equal sort_order falls back to id.
	_, err = db.Exec(`UPDATE agents SET sort_order = 0`)
	require.NoError(t, err)
	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	list = GetAgentList()
	got = make([]string, 0, len(list))
	for _, a := range list {
		got = append(got, a.ID)
	}
	assert.Equal(t, []string{"a", "b", "c"}, got, "equal sort_order falls back to id")
}

// A backend that declares QRLoginCmd must surface it as a capability on the
// loaded agent, so the client can offer "scan to sign in" next to a terminal
// command (doubao is the only one today).
func TestLoadAgentsIntoMemoryFromDB_SetsSupportsQRLogin(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)
	withBackendSpec(t, BackendSpec{Backend: "qr-backend", QRLoginCmd: "x login --qr=png", LoginHint: "运行 x login", LoginCmd: "x login"})
	withBackendSpec(t, BackendSpec{Backend: "plain-backend"})

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES
		('hqr', 'qr-backend', 'QR'),
		('hplain', 'plain-backend', 'Plain')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES
		('qr', 'QR', 'hqr'),
		('plain', 'Plain', 'hplain')`)
	require.NoError(t, err)
	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))

	qr := GetAgent("qr")
	require.NotNil(t, qr)
	assert.True(t, qr.SupportsQRLogin, "a backend with QRLoginCmd must surface the capability")
	assert.Equal(t, "运行 x login", qr.LoginHint, "the backend's login hint must reach the agent record")
	assert.Equal(t, "x login", qr.LoginCmd,
		"the structured login command must reach the agent record too, so the client can offer \"run in terminal\"")
	plain := GetAgent("plain")
	require.NotNil(t, plain)
	assert.False(t, plain.SupportsQRLogin, "a backend without one must not offer the action")
	assert.Empty(t, plain.LoginCmd, "a backend without a declared command must not invent one")
}

// TestSortAgentsByOrder pins the shared comparator used by BOTH the DB load
// path and the reorder handler: sort_order ascending, id ascending as tiebreak.
// It sorts in place and is stable, so equal sort_order keeps insertion order
// only as far as the id tiebreak is deterministic.
func TestSortAgentsByOrder(t *testing.T) {
	agents := []*Agent{
		{ID: "b", SortOrder: 2},
		{ID: "a", SortOrder: 0},
		{ID: "c", SortOrder: 1},
		{ID: "d", SortOrder: 0},
	}
	SortAgentsByOrder(agents)

	got := make([]string, 0, len(agents))
	for _, a := range agents {
		got = append(got, a.ID)
	}
	// sort_order 0 → a,d (id order), then c (1), then b (2).
	assert.Equal(t, []string{"a", "d", "c", "b"}, got)
}

// RefreshAgents — the single pipeline entry point
// ---------------------------------------------------------------------------

// The registry is loaded once per process (sync.Once), so a test cannot append to
// it reliably. Seed the DB directly instead and assert on the derived map, which
// is what RefreshAgents actually reports.
func TestRefreshAgents_ReportsPresentCLIs(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// A vendor that only exists in the database still counts as present.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES ('db-only', 'db-only-backend', 'DB only')`)
	require.NoError(t, err)

	result, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	assert.True(t, result.PresentCLIs["db-only-backend"],
		"a backend with a DB record must be reported present even without a registry entry")
}

func TestRefreshAgents_InsertsAgentsForPresentBackends(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// Register a backend whose "CLI" always exists, with a distinctive ID.
	const backendID = "refresh-test-present"
	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource(backendID, "", []AgentModel{{ID: "m1", Name: "M1"}}))

	withBackendSpec(t, BackendSpec{ID: backendID, Backend: backendID, DefaultCmd: "definitely-not-a-real-cli-xyz", Name: "Refresh Test", NoCLI: true})

	result, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	assert.Contains(t, result.InsertedHarnesses, backendID,
		"a newly detected vendor gets a harness row")
	assert.NotContains(t, result.InsertedAgents, backendID,
		"the default agent is reported in CreatedDefaultAgents, not InsertedAgents")

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM harnesses WHERE id = ?", backendID).Scan(&count))
	assert.Equal(t, 1, count)
	// The new harness is born with a default agent pointing at it, named after
	// the harness.
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM agents WHERE harness_id = ?", backendID).Scan(&count))
	assert.Equal(t, 1, count, "a newly detected vendor's harness is born with a default agent")
	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM agents WHERE harness_id = ?", backendID).Scan(&name))
	assert.Equal(t, "Refresh Test", name)
	assert.NotEmpty(t, result.CreatedDefaultAgents, "the created agent id is reported")

	// The built-in vendor keeps its own ensured agent (this product's own
	// in-process agent, addressed by id from three background paths) and gets
	// NO second default agent.
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'builtin'").Scan(&count))
	assert.Equal(t, 1, count, "the built-in agent must exist on a fresh install")
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM agents WHERE harness_id = 'builtin'").Scan(&count))
	assert.Equal(t, 1, count, "the built-in harness must not gain a second default agent")
}

// A harness that already exists is never given a default agent on a later scan:
// the default is created only at the moment the harness is born, so deleting it
// stays deleted.
func TestRefreshAgents_ExistingHarnessGetsNoDefaultAgent(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	const backendID = "refresh-existing-harness"
	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource(backendID, "", []AgentModel{{ID: "m1", Name: "M1"}}))
	withBackendSpec(t, BackendSpec{ID: backendID, Backend: backendID, DefaultCmd: "definitely-not-a-real-cli-xyz", Name: "Existing", NoCLI: true})

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES (?, ?, ?)`, backendID, backendID, "Existing")
	require.NoError(t, err)

	result, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)
	assert.NotContains(t, result.InsertedHarnesses, backendID)

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM agents WHERE harness_id = ?", backendID).Scan(&count))
	assert.Equal(t, 0, count, "an existing harness must not be given a default agent again")
}

func TestRefreshAgents_DoesNotDuplicateExistingHarnesses(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// A harness row the user already has: the scan must keep its name and must
	// not add a second row for the same vendor.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES ('dup', 'dup-backend', 'Custom Name', '/my/own/path')`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	withBackendSpec(t, BackendSpec{ID: "dup", Backend: "dup-backend", DefaultCmd: "definitely-not-a-real-cli-xyz", Name: "Spec Name", NoCLI: true})

	result, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	assert.NotContains(t, result.InsertedHarnesses, "dup")

	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM harnesses WHERE id = 'dup'").Scan(&name))
	assert.Equal(t, "Custom Name", name, "a user-renamed harness must not be renamed back")

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM harnesses WHERE vendor = 'dup-backend'").Scan(&count))
	assert.Equal(t, 1, count, "an existing vendor must not get a second harness")
}

func TestRefreshAgents_SyncsACPCommandFromSpec(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES ('acp', 'acp-backend', 'ACP', '')`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	withBackendSpec(t, BackendSpec{ID: "acp", Backend: "acp-backend", DefaultCmd: "definitely-not-a-real-cli-xyz", Name: "ACP", AcpCommand: "acp-server --stdio"})

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	var acpCommand string
	require.NoError(t, db.QueryRow("SELECT acp_command FROM harnesses WHERE id = 'acp'").Scan(&acpCommand))
	assert.Equal(t, "acp-server --stdio", acpCommand, "a newly available ACP command must be recorded")
}

func TestRefreshAgents_ClearsRemovedACPCommand(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES ('gone', 'gone-backend', 'Gone', 'old-acp')`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	// No AcpCommand: the spec withdraws ACP for this vendor.
	withBackendSpec(t, BackendSpec{ID: "gone", Backend: "gone-backend", DefaultCmd: "definitely-not-a-real-cli-xyz", Name: "Gone", NoCLI: true})

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	var acpCommand string
	require.NoError(t, db.QueryRow("SELECT acp_command FROM harnesses WHERE id = 'gone'").Scan(&acpCommand))
	assert.Empty(t, acpCommand, "a removed ACP command must be cleared, not left stale")
}

func TestRefreshAgents_PersistsDiscoveredModelsForAutoManagedAgents(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// models_auto_detected = 1 means "discovery owns this list".
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected) VALUES ('disc', 'disc', 'Disc', '[]', 1)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("disc", "", []AgentModel{
		{ID: "model-1", Name: "Model 1", Default: true},
		{ID: "model-2", Name: "Model 2"},
	}))

	result, err := RefreshAgents(db, RefreshOptions{})
	require.NoError(t, err)

	assert.Contains(t, result.ModelRefreshedBackends, "disc")

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'disc'").Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "model-1")
	assert.Contains(t, modelsJSON, "model-2")
}

func TestRefreshAgents_DoesNotOverwriteUserModels(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// models_auto_detected = 0 with a non-empty list means the user chose these.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES ('disc2', 'disc2', 'Disc2', '[{"id":"my-model","name":"My Model","default":true}]', 0)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("disc2", "", []AgentModel{{ID: "discovered", Name: "Discovered"}}))

	_, err = RefreshAgents(db, RefreshOptions{})
	require.NoError(t, err)

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'disc2'").Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "my-model")
	assert.NotContains(t, modelsJSON, "discovered", "a user-defined model list must never be replaced by discovery")
}

func TestRefreshAgents_SkipDiscoveryLeavesModelsAlone(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected) VALUES ('disc3', 'disc3', 'Disc3', '[]', 1)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("disc3", "", []AgentModel{{ID: "model-x", Name: "Model X"}}))

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'disc3'").Scan(&modelsJSON))
	assert.Equal(t, "[]", modelsJSON, "SkipDiscovery must not probe or persist models")
}

// TestRefreshAgents_DiscoveryBackendsNarrowsProbes pins the install path's
// option.
//
// A caller that caused exactly ONE backend to become available must not pay for
// (or hold its lock across) a probe of every other backend: each probe forks a
// vendor CLI and antigravity alone hangs out its timeout when logged out
// (~18s in total). The narrowing is about which sources actually RUN, so it is
// asserted on the probes' own observations, not on the option struct.
func TestRefreshAgents_DiscoveryBackendsNarrowsProbes(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	for _, id := range []string{"probed", "skipped"} {
		_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected) VALUES (?, ?, ?, '[]', 1)`, id, id, id)
		require.NoError(t, err)
	}

	restore := isolateModelSources(t)
	defer restore()
	var mu sync.Mutex
	var probed []string
	for _, id := range []string{"probed", "skipped"} {
		modelID := id
		RegisterModelSource(PluginSource(modelID, func() ([]AgentModel, string) {
			mu.Lock()
			probed = append(probed, modelID)
			mu.Unlock()
			return []AgentModel{{ID: modelID + "-model", Name: modelID}}, ""
		}))
	}

	_, err := RefreshAgents(db, RefreshOptions{DiscoveryBackends: []string{"probed"}})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"probed"}, probed,
		"only the named backend may be probed; probing the rest is the 18s the install path triggered")

	var skippedModels string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'skipped'").Scan(&skippedModels))
	assert.Equal(t, "[]", skippedModels, "an unprobed backend's list must be left untouched")
}

func TestRefreshAgents_LoadsAgentsIntoMemory(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, thinking_effort_levels)
		VALUES ('mem-h', 'mem-backend', 'Mem', '["low","high"]')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id, custom_system_prompt)
		VALUES ('mem', 'Memory', 'mem-h', 'be terse')`)
	require.NoError(t, err)

	result, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	assert.Equal(t, len(AgentList), result.LoadedAgents)
	require.Contains(t, Agents, "mem")

	agent := Agents["mem"]
	assert.Contains(t, agent.RuntimeSystemPrompt, "be terse", "custom prompt must be composed into the runtime prompt")
	assert.Contains(t, agent.RuntimeSystemPrompt, "User Interaction", "the shared prompt prefix must be present")
}

func TestRefreshAgents_LoadsYamlAgents(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "custom.yaml"), []byte(`
id: yaml-agent
name: YAML Agent
backend: yaml-backend
acp_command: npx -y yaml-acp
models:
  - id: yaml-model
    name: YAML Model
    default: true
`), 0o644))

	result, err := RefreshAgents(db, RefreshOptions{ConfigDir: configDir, SkipDiscovery: true})
	require.NoError(t, err)

	assert.Contains(t, result.InsertedAgents, "yaml-agent")
	require.Contains(t, Agents, "yaml-agent")
	require.Len(t, Agents["yaml-agent"].Models, 1)
	assert.Equal(t, "yaml-model", Agents["yaml-agent"].Models[0].ID)
	assert.Equal(t, "YAML Model", Agents["yaml-agent"].Models[0].Name)
}

func TestRefreshAgents_YamlAgentWithoutModelsOptsIntoDiscovery(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "nomodels.yaml"), []byte(`
id: yaml-nomodels
name: No Models
backend: yaml-nm-backend
`), 0o644))

	_, err := RefreshAgents(db, RefreshOptions{ConfigDir: configDir, SkipDiscovery: true})
	require.NoError(t, err)

	var autoDetected int
	require.NoError(t, db.QueryRow("SELECT models_auto_detected FROM harnesses WHERE vendor = 'yaml-nm-backend'").Scan(&autoDetected))
	assert.Equal(t, 1, autoDetected, "a YAML harness that declares no models should be discoverable")
}

// ---------------------------------------------------------------------------
// YAML loading details
// ---------------------------------------------------------------------------

func TestLoadYamlAgents_SkipsInvalidFiles(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	agentsDir := filepath.Join(t.TempDir(), "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "bad.yaml"), []byte("not: [valid"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "noid.yaml"), []byte("name: No ID\nbackend: x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "ignored.txt"), []byte("id: x\nbackend: y\n"), 0o644))

	inserted := LoadYamlAgents(db, filepath.Dir(agentsDir))

	assert.Empty(t, inserted, "malformed, id-less and non-YAML files must all be skipped")
}

func TestLoadYamlAgents_SkipsInvalidAvatar(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	agentsDir := filepath.Join(t.TempDir(), "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "bad-avatar.yaml"), []byte(`
id: bad-avatar
name: Bad Avatar
backend: claude
avatar: "<svg><script>alert(1)</script></svg>"
`), 0o644))

	assert.Empty(t, LoadYamlAgents(db, filepath.Dir(agentsDir)),
		"an avatar that fails the same gate as the HTTP path must skip the agent")

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM agents").Scan(&count))
	assert.Zero(t, count)
}

func TestLoadYamlAgents_NeverOverwritesExisting(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('yaml-existing', 'User Name', 'b')`)
	require.NoError(t, err)

	agentsDir := filepath.Join(t.TempDir(), "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "existing.yaml"), []byte("id: yaml-existing\nname: From YAML\nbackend: b\n"), 0o644))

	inserted := LoadYamlAgents(db, filepath.Dir(agentsDir))

	assert.Empty(t, inserted)
	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM agents WHERE id = 'yaml-existing'").Scan(&name))
	assert.Equal(t, "User Name", name, "YAML is a bootstrap, not a sync source")
}

func TestLoadYamlAgents_MissingDirectoryIsNotAnError(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	assert.Empty(t, LoadYamlAgents(db, t.TempDir()))
}

// A user-defined ACP harness's command must survive the discovery sync. This is
// the entire reason CustomACPBackend exists: syncHarnessInfrastructure rewrites
// acp_command for every harness whose vendor matches a registered spec, so a
// custom harness that borrowed a built-in vendor id would have its
// user-supplied command replaced on the next rescan or startup.
func TestCustomACPHarness_CommandSurvivesDiscoverySync(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	const customCmd = "/opt/my-tool acp --stdio"
	_, err := db.Exec(
		`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES (?, ?, ?, ?)`,
		"custom-1", CustomACPBackend, "My Tool", customCmd,
	)
	require.NoError(t, err)

	// syncHarnessInfrastructure is the function RefreshAgents runs per spec.
	// Run it for EVERY registered spec, exactly as a real refresh would.
	for _, spec := range GetBackendRegistry() {
		syncHarnessInfrastructure(db, spec)
	}

	var gotCmd string
	require.NoError(t, db.QueryRow(
		"SELECT acp_command FROM harnesses WHERE id = 'custom-1'",
	).Scan(&gotCmd))
	assert.Equal(t, customCmd, gotCmd, "the discovery sync must not touch a custom ACP harness's command")
}

// The counter-case: a harness carrying a REGISTERED vendor id IS overwritten by
// the same sync. Pinning both directions is what makes the test above
// meaningful — without it, a sync that silently did nothing at all would also
// pass.
func TestRegisteredVendor_CommandIsOverwrittenByDiscoverySync(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	spec := FindSpecByBackend("claude")
	require.NotNil(t, spec)
	require.NotEmpty(t, spec.AcpCommand)

	_, err := db.Exec(
		`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES (?, ?, ?, ?)`,
		"claude", "claude", "Claude", "/my/own/claude --acp",
	)
	require.NoError(t, err)

	syncHarnessInfrastructure(db, *spec)

	var gotCmd string
	require.NoError(t, db.QueryRow(
		"SELECT acp_command FROM harnesses WHERE id = 'claude'",
	).Scan(&gotCmd))
	assert.Equal(t, spec.AcpCommand, gotCmd,
		"a registered vendor's command is discovery-owned — this is why custom harnesses must not reuse one")
}

// ---------------------------------------------------------------------------
// System prompt composition
// ---------------------------------------------------------------------------

// ComposeSystemPrompt must always apply the *current* shared prompt, so a
// change to the built-in text takes effect on every load. The bug this guards
// against: a composed prompt persisted by an older scheme was appended after the
// fresh one and overrode it, making every built-in-prompt change a no-op on
// existing installs.
func TestComposeSystemPrompt(t *testing.T) {
	common := BuildCommonPrompt()
	guard := BuildACPAskToolGuard()
	require.NotEmpty(t, common)
	require.NotEmpty(t, guard)

	assert.Equal(t, common+"\n\n"+guard, ComposeSystemPrompt("", false), "no custom text yields the shared prompt plus the external-agent guard")
	assert.Equal(t, common+"\n\n"+guard+"\n\nmy instructions", ComposeSystemPrompt("my instructions", false))

	// The shared prompt appears exactly once — no frozen copy can be appended.
	assert.Equal(t, 1, strings.Count(ComposeSystemPrompt("my instructions", false), common))

	// The custom text is always present.
	assert.Contains(t, ComposeSystemPrompt("my instructions", false), "my instructions")
}

// The shared prompt is composed on every read, so changing the built-in prompt
// takes effect immediately. The bug this guards against: a composed prompt
// persisted by an older scheme was appended after the fresh one and overrode it,
// which made every built-in prompt change a no-op on existing installs.
func TestComposeSystemPrompt_SharedPromptIsAlwaysFresh(t *testing.T) {
	commonPrompt := BuildCommonPrompt()
	guard := BuildACPAskToolGuard()
	require.NotEmpty(t, commonPrompt)
	require.NotEmpty(t, guard)

	// A user with no custom text gets exactly the current shared prompt (plus
	// the external-agent guard, which is part of the composed prompt, not of
	// the shared block itself).
	assert.Equal(t, commonPrompt+"\n\n"+guard, ComposeSystemPrompt("", false))

	// A user with custom text gets the current shared prompt plus their text —
	// never a previously stored composition.
	got := ComposeSystemPrompt("my instructions", false)
	assert.Contains(t, got, "my instructions")
	assert.NotContains(t, got, "OLD-COMMON")
}

// The in-process agent gets its own base prompt ahead of the shared prefix, and
// only it does: an ACP agent brings its own prompt, so a second set of
// behavioral rules would fight the one it already has.
func TestComposeSystemPrompt_BuiltinBasePrompt(t *testing.T) {
	base := BuildBuiltinPrompt()
	common := BuildCommonPrompt()
	require.NotEmpty(t, base)
	require.NotEmpty(t, common)

	got := ComposeSystemPrompt("my instructions", true)
	assert.True(t, strings.HasPrefix(got, base), "the built-in base must lead, got:\n%s", got)
	assert.True(t, strings.HasSuffix(got, "my instructions"), "the user's own text stays last, got:\n%s", got)
	assert.Less(t, strings.Index(got, base), strings.Index(got, common))
	assert.Less(t, strings.Index(got, common), strings.Index(got, "my instructions"))

	acp := ComposeSystemPrompt("my instructions", false)
	assert.NotContains(t, acp, "ClawBench built-in agent")
	assert.Equal(t, common+"\n\n"+BuildACPAskToolGuard()+"\n\nmy instructions", acp)
}

// The in-process agent has no question tool at all, so its prompt must never
// name one: telling it "NEVER call the AskUserQuestion tool" taught the model
// that such a tool exists, and it then called it (42 AskUserQuestion + 33
// `clawbench-ask-question` hallucinated calls in production, each rendering as
// a failed "提问 ✕" card). External agents DO have the tool, so they keep the
// warning by name.
func TestComposeSystemPrompt_AskToolNameOnlyForExternalAgents(t *testing.T) {
	builtinPrompt := ComposeSystemPrompt("", true)
	assert.NotContains(t, builtinPrompt, "AskUserQuestion",
		"naming the tool in the in-process prompt is what made the model call it")
	assert.Contains(t, builtinPrompt, "An ask card is NOT a tool call")
	assert.Contains(t, builtinPrompt, `"card":"ask"`,
		"the ask card block is the only correct way to ask")
	assert.NotContains(t, builtinPrompt, "<clawbench-ask-question>",
		"the retired tag must not be taught")
	assert.NotContains(t, builtinPrompt, "cb-card\n{\"card\":\"confirm\"",
		"the platform-only confirm card must not be taught")

	externalPrompt := ComposeSystemPrompt("", false)
	assert.Contains(t, externalPrompt, "NEVER call the AskUserQuestion tool",
		"external backends expose that tool and still need the warning")
}

// ---------------------------------------------------------------------------
// DB round-trip
// ---------------------------------------------------------------------------

func TestLoadAgentsFromDBRows_PreferredModeRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id, preferred_mode, preferred_thinking_effort, custom_system_prompt)
		VALUES ('claude', 'Claude', 'claude', 'code', 'high', 'my custom instructions')`)
	require.NoError(t, err)

	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)

	var found *Agent
	for _, a := range agents {
		if a.ID == "claude" {
			found = a
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "code", found.PreferredMode)
	assert.Equal(t, "high", found.PreferredThinkingEffort)
	assert.Equal(t, "my custom instructions", found.CustomSystemPrompt)
}

// TestLoadAgentsFromDBRows_ConfigOptionPicksRoundTrip pins that the per-model
// generic config-option picks (issue #746) are read by the loader that builds
// the LIVE agent list.
//
// This is the regression guard for "在 A 项目配过，换个新项目就没了": the pick was
// written to the column and published in memory, but this SELECT omitted the
// column, so every LoadAgentsIntoMemory (agent create/edit/refresh, restart)
// silently reset it — and a new session then started on the agent's defaults.
func TestLoadAgentsFromDBRows_ConfigOptionPicksRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id, preferred_config_options)
		VALUES ('codebuddy', 'Codebuddy', 'codebuddy', '{"m1":{"sandbox":"false","multitask":"false"}}')`)
	require.NoError(t, err)

	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, map[string]string{"sandbox": "false", "multitask": "false"},
		agents[0].ConfigOptionsForModel("m1"))

	// The published list must carry it too, not just the raw loader result.
	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	t.Cleanup(func() { Agents = map[string]*Agent{} })
	live := GetAgent("codebuddy")
	require.NotNil(t, live)
	assert.Equal(t, map[string]string{"sandbox": "false", "multitask": "false"},
		live.ConfigOptionsForModel("m1"))
}

func TestLoadAgentsFromDBRows_ToleratesEmptyJSONColumns(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, thinking_effort_levels)
		VALUES ('empty', 'b', 'Empty', '', '')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('empty', 'Empty', 'empty')`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	a := GetAgent("empty")
	require.NotNil(t, a)
	assert.Nil(t, a.Models)
	assert.Nil(t, a.ThinkingEffortLevels)
}

// TestLoadAgentsFromDBRows_DisabledRoundTrip pins that the disabled flag
// survives the save → load round trip through the model layer's own SQL (the
// service layer has a parallel path). Both true and false must round-trip: a
// missing column in the upsert would silently pin the flag at its old value.
func TestLoadAgentsFromDBRows_DisabledRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	require.NoError(t, saveAgentToDB(db, &Agent{ID: "pi", Name: "Pi", Backend: "pi", Disabled: true}))
	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].Disabled, "disabled=true must persist through saveAgentToDB")

	// Re-save the SAME id with disabled=false (the upsert path). A column
	// omitted from the INSERT list would leave the row at 1.
	_, err = db.Exec(`DELETE FROM agents`)
	require.NoError(t, err)
	require.NoError(t, saveAgentToDB(db, &Agent{ID: "pi", Name: "Pi", Backend: "pi", Disabled: false}))
	agents, err = loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].Disabled, "disabled=false must persist through saveAgentToDB")
}

// TestLoadAgentsFromDBRows_AvatarProvenanceRoundTrip pins that the style/seed
// pair survives the model layer's own save → load SQL. Missing either column
// from the INSERT or the SELECT would silently drop the picker's ability to
// reopen an avatar on the tile that produced it.
func TestLoadAgentsFromDBRows_AvatarProvenanceRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	require.NoError(t, saveAgentToDB(db, &Agent{
		ID:          "pi",
		Name:        "Pi",
		Backend:     "pi",
		Avatar:      "<svg/>",
		AvatarStyle: "bottts",
		AvatarSeed:  "Alice",
	}))
	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "bottts", agents[0].AvatarStyle)
	assert.Equal(t, "Alice", agents[0].AvatarSeed)
}

// TestLoadAgentsFromDBRows_MalformedDisabledErrors pins the scan-error path: a
// non-integer disabled value must surface as an error rather than being
// silently coerced (the loader's contract is to fail loudly on a broken row).
func TestLoadAgentsFromDBRows_MalformedDisabledErrors(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id, disabled) VALUES ('bad', 'Bad', 'b', 'not-an-int')`)
	require.NoError(t, err)

	_, err = loadAgentsFromDBRows(db)
	require.Error(t, err, "a malformed disabled column must surface as a scan error")
	assert.Contains(t, err.Error(), "disabled")
}

// TestLoadAgentsFromDBRows_ProjectScopeRoundTrip pins that a non-NULL project_id
// decodes into ProjectID (and NULL leaves it nil), so the project-scope filter
// sees exactly what the DB holds. A NULL-only test would still pass if the
// decoder never populated the field, so both shapes are seeded.
func TestLoadAgentsFromDBRows_ProjectScopeRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id, project_id) VALUES ('scoped', 'Scoped', 'b', 42)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id, project_id) VALUES ('global', 'Global', 'b', NULL)`)
	require.NoError(t, err)

	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 2)

	byID := map[string]*Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	require.NotNil(t, byID["scoped"].ProjectID, "a project-scoped row must decode its project_id")
	assert.Equal(t, int64(42), *byID["scoped"].ProjectID)
	assert.Nil(t, byID["global"].ProjectID, "a NULL project_id must decode to nil (global)")
}

// ---------------------------------------------------------------------------
// Infrastructure sync helper
// ---------------------------------------------------------------------------

func TestSyncHarnessInfrastructure_NoChangeIsNoOp(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command) VALUES ('same', 'b', 'Same', 'cmd')`)
	require.NoError(t, err)

	syncHarnessInfrastructure(db, BackendSpec{Backend: "b", AcpCommand: "cmd", Name: "Same"})

	var got string
	require.NoError(t, db.QueryRow("SELECT acp_command FROM harnesses WHERE id = 'same'").Scan(&got))
	assert.Equal(t, "cmd", got, "no drift means the command is untouched")
}

// ---------------------------------------------------------------------------
// RefreshAgents error and edge paths
// ---------------------------------------------------------------------------

func TestRefreshAgents_ReportsErrorOnBrokenDB(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// Drop the table so the final reload fails.
	_, err := db.Exec("DROP TABLE agents")
	require.NoError(t, err)

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	assert.Error(t, err, "a failed reload must surface as an error, not a silent empty agent set")
}

func TestRefreshAgents_MalformedYamlIsSkipped(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "bad.yaml"), []byte("not: [valid"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "good.yaml"), []byte(`
id: good-yaml
name: Good
backend: good-backend
`), 0o644))

	result, err := RefreshAgents(db, RefreshOptions{ConfigDir: configDir, SkipDiscovery: true})
	require.NoError(t, err)

	assert.Contains(t, result.InsertedAgents, "good-yaml", "a malformed sibling must not block valid YAML agents")
	assert.NotContains(t, result.InsertedAgents, "bad")
}

func TestDiscoverAndPersistModels_SkipsBackendWithNoModels(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected) VALUES ('empty-disc', 'empty-disc', 'A', '[]', 1)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("empty-disc", "", nil)) // yields nothing

	_, updated := discoverAndPersistModels(db, nil)

	assert.NotContains(t, updated, "empty-disc", "a backend that discovered nothing must not be reported as updated")
	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'empty-disc'").Scan(&modelsJSON))
	assert.Equal(t, "[]", modelsJSON, "the existing list must be left alone")
}

func TestDiscoverAndPersistModels_SkipsUserManagedAgents(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// models_auto_detected = 0: the user owns this list.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES ('disc-user', 'disc-user', 'U', '[{"id":"mine","name":"Mine"}]', 0)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("disc-user", "", []AgentModel{{ID: "theirs", Name: "Theirs"}}))

	_, updated := discoverAndPersistModels(db, nil)

	assert.Empty(t, updated, "a user-managed agent must not be updated by discovery")
	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'disc-user'").Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "mine")
	assert.NotContains(t, modelsJSON, "theirs")
}

// ---------------------------------------------------------------------------
// Regression: a freshly inserted agent must receive discovered models
// ---------------------------------------------------------------------------

// A brand-new install inserts agents in step 1 and discovers models in step 3 of
// the same refresh. The discovery write must therefore also match rows that have
// an empty list and are not yet flagged auto-managed, or the user sees an empty
// model picker until they manually refresh.
//
// The row is seeded directly rather than through CLI detection: detection depends
// on what is installed on the machine, and the bug under test is in the
// persistence predicate, not in detection.
func TestRefreshAgents_FreshInsertReceivesDiscoveredModels(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	const backendID = "fresh-install"
	// This is exactly the row shape step 1 writes for a newly detected vendor:
	// empty models, flag 0 (NewHarnessForSpec leaves ModelsAutoDetected false).
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES (?, ?, 'Fresh Install', '[]', 0)`, backendID, backendID)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource(backendID, "", []AgentModel{
		{ID: "fresh-1", Name: "Fresh 1", Default: true},
		{ID: "fresh-2", Name: "Fresh 2"},
	}))

	_, err = RefreshAgents(db, RefreshOptions{})
	require.NoError(t, err)

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = ?", backendID).Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "fresh-1", "a newly inserted harness must get the models discovered in the same refresh")
	assert.Contains(t, modelsJSON, "fresh-2")
}

// An empty list with flag 0 carries no user intent, so discovery may fill it.
// This is the same row shape as a freshly inserted agent; kept separate because
// it documents the predicate's other arm explicitly.
func TestRefreshAgents_EmptyListWithFlagZeroIsFilled(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// An empty list with flag 0 carries no user intent — it is the state of a
	// row nobody has populated yet, so discovery may fill it.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES ('fill-me', 'fill-me', 'Empty', '[]', 0)`)
	require.NoError(t, err)

	restore := isolateModelSources(t)
	defer restore()
	RegisterModelSource(StaticSource("fill-me", "", []AgentModel{{ID: "found", Name: "Found"}}))

	_, err = RefreshAgents(db, RefreshOptions{})
	require.NoError(t, err)

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id = 'fill-me'").Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "found")
}

// Thinking effort levels are spec-derived and not user-editable, so a spec that
// gains a level must reach the database. The in-memory fallback only fills an
// EMPTY list, so without the write the new level would never appear.
func TestRefreshAgents_SyncsThinkingEffortLevels(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	// A harness with a stale, non-empty level list.
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, thinking_effort_levels)
		VALUES ('levels', 'levels-backend', 'Levels', '["low"]')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('levels-agent', 'Levels', 'levels')`)
	require.NoError(t, err)

	withBackendSpec(t, BackendSpec{
		ID: "levels", Backend: "levels-backend", DefaultCmd: "definitely-not-a-real-cli-xyz",
		Name: "Levels", NoCLI: true,
		ThinkingEffortLevels: []string{"low", "medium", "high"},
	})

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	var levelsJSON string
	require.NoError(t, db.QueryRow("SELECT thinking_effort_levels FROM harnesses WHERE id = 'levels'").Scan(&levelsJSON))
	assert.Contains(t, levelsJSON, "high", "the spec's new level must reach the DB")

	require.Contains(t, Agents, "levels-agent")
	assert.Equal(t, []string{"low", "medium", "high"}, Agents["levels-agent"].ThinkingEffortLevels)
}

// A backend with no spec-declared levels must not have its column clobbered.
func TestRefreshAgents_DoesNotClearLevelsWithoutSpec(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, thinking_effort_levels)
		VALUES ('keep', 'no-spec-backend', 'Keep', '["xhigh"]')`)
	require.NoError(t, err)

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	var levelsJSON string
	require.NoError(t, db.QueryRow("SELECT thinking_effort_levels FROM harnesses WHERE id = 'keep'").Scan(&levelsJSON))
	assert.Contains(t, levelsJSON, "xhigh", "an absent spec must not wipe the stored levels")
}

// TestDiscoverAndPersistModels_RunsProbesConcurrently 断言各 backend 的探针
// 是并发跑的：3 个各 sleep 200ms 的探针，串行需 >=600ms，并发应 <400ms。
func TestDiscoverAndPersistModels_RunsProbesConcurrently(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	// The registry is global and already holds every real backend's source. Clear
	// it for the duration of the test, or the elapsed time would be dominated by
	// those probes (opencode/pi/codebuddy each take seconds) and the assertion
	// would measure them rather than the three slow probes under test.
	restore := isolateModelSources(t)
	defer restore()

	const n = 3
	const delay = 200 * time.Millisecond
	for i := range n {
		backend := fmt.Sprintf("slow-probe-%d", i)
		// 先插一个空 models、flag=0 的 agent，让 discovery 有行可写。
		_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
			VALUES (?, ?, ?, '[]', 0)`, backend, backend, backend)
		require.NoError(t, err)
		RegisterModelSource(PluginSource(backend, func() ([]AgentModel, string) {
			time.Sleep(delay)
			return []AgentModel{{ID: "m-" + backend, Name: "M"}}, ""
		}))
	}

	start := time.Now()
	discoverAndPersistModels(db, nil)
	elapsed := time.Since(start)

	assert.Less(t, elapsed, 3*delay,
		"探针应并发执行（串行为 %v，并发应明显更快）", 3*delay)
}

// TestStartModelDiscoveryAsync_PersistsAndReloads 断言后台发现完成时：
// 模型已落库、内存已重载、回调被调用。
func TestStartModelDiscoveryAsync_PersistsAndReloads(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	// 清空真实后端的 model source：否则后台发现会真的去 fork 各家 CLI，
	// 既拖慢测试（antigravity 未登录时挂满超时），又会往本 DB 的其它行写数据，
	// 让「只探测 async-probe」这一前提不成立。
	restore := isolateModelSources(t)
	defer restore()
	// 后台发现结束时会整体替换全局 Agents/AgentList，测完必须还原，
	// 否则污染同包其它测试。
	isolateAgentGlobals(t)

	const backend = "async-probe"
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES (?, ?, ?, '[]', 0)`, backend, backend, backend)
	require.NoError(t, err)
	// 第二个参数是 CLI 命令：留空表示该 backend 无 CLI（mock/ACP-only），
	// 否则 StaticSource 会去 PATH 查 "async-probe" 并返回空列表。
	RegisterModelSource(StaticSource(backend, "", []AgentModel{{ID: "m1", Name: "M1"}}))

	done := make(chan struct{})
	StartModelDiscoveryAsync(db, nil, func() { close(done) })

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("异步发现未在 5s 内完成")
	}

	var modelsJSON string
	require.NoError(t, db.QueryRow(
		`SELECT models FROM harnesses WHERE vendor = ?`, backend,
	).Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "m1", "发现的模型必须已落库")

	// 内存必须已重载：harnesses 按 id 索引。
	require.NotNil(t, GetHarness(backend), "harness 应已在内存中")
	assert.True(t, slices.ContainsFunc(GetHarness(backend).Models,
		func(m AgentModel) bool { return m.ID == "m1" }),
		"内存里的 harness 必须带上刚发现的模型")
}

// TestStartModelDiscoveryAsync_UsesInjectedLock 断言注入的锁被用来包裹内存重载，
// 这样后台重载才不会与 HTTP handler 读 Agents 竞争。
func TestStartModelDiscoveryAsync_UsesInjectedLock(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	restore := isolateModelSources(t)
	defer restore()
	isolateAgentGlobals(t)

	const backend = "lock-probe"
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, models, models_auto_detected)
		VALUES (?, ?, ?, '[]', 0)`, backend, backend, backend)
	require.NoError(t, err)
	RegisterModelSource(StaticSource(backend, "", []AgentModel{{ID: "m1", Name: "M1"}}))

	// 在两个时刻各记一次内存状态：进入锁时、fn() 返回后。
	//
	// 只在 fn() 之后断言是不够的：那样无法区分「重载在锁 runner 内」与
	// 「runner 被调用，但重载发生在它之前/之外」——例如把生产代码改成
	// `reload(); withAgentsLock(func(){})`，锁仍在，但重载已不再被包裹。
	// 进入锁时若已有 agent，正说明重载发生在锁外。
	var hadAgentBeforeLock bool
	var hasAgentAfterLock bool
	lock := func(fn func()) {
		hadAgentBeforeLock = GetHarness(backend) != nil
		fn()
		hasAgentAfterLock = GetHarness(backend) != nil
	}

	done := make(chan struct{})
	StartModelDiscoveryAsync(db, lock, func() { close(done) })

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("异步发现未在 5s 内完成")
	}
	assert.False(t, hadAgentBeforeLock,
		"进入锁时不应已有 harness——否则重载发生在锁外")
	assert.True(t, hasAgentAfterLock,
		"重载必须在锁内完成（否则与 handler 读 Agents 竞争）")
}

// TestLoadAgentsFromDBRows_MCPServersRoundTrip pins the per-agent MCP policy
// through saveAgentToDB → loadAgentsFromDBRows.
//
// This loader — not service.LoadAgentsFromDB — is the one behind the live
// model.Agents map (see the comment on loadAgentsFromDBRows). A column that is
// written but not read here survives until the next background reload and then
// silently reverts, which is exactly the #552 failure mode.
func TestLoadAgentsFromDBRows_MCPServersRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	policy := MCPServerPolicy{Picked: []string{"websearch"}, Unpicked: []string{"browser"}}
	require.NoError(t, saveAgentToDB(db, &Agent{ID: "a1", Name: "A1", Backend: "claude", MCPServers: policy}))

	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []string{"websearch"}, agents[0].MCPServers.Picked)
	assert.Equal(t, []string{"browser"}, agents[0].MCPServers.Unpicked)
}

// TestLoadAgentsFromDBRows_MCPServersDefaultIsAll pins the default for a row
// written without a policy. Reading it as "none" would strip MCP from every
// agent that existed before the column did.
func TestLoadAgentsFromDBRows_MCPServersDefaultIsAll(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	require.NoError(t, saveAgentToDB(db, &Agent{ID: "a1", Name: "A1", Backend: "claude"}))
	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, ServerPicked(agents[0].MCPServers, "anything"),
		"a fresh agent's checklist defaults to all-on, not none")
}

// TestLoadAgentsFromDBRows_MalformedMCPPolicyFallsBackToAll pins that a corrupt
// policy column degrades to the default instead of aborting the load — and does
// not become "none".
func TestLoadAgentsFromDBRows_MalformedMCPPolicyFallsBackToAll(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id, mcp_servers)
		VALUES ('a1', 'A1', 'claude', 'not json')`)
	require.NoError(t, err)

	agents, err := loadAgentsFromDBRows(db)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, ServerPicked(agents[0].MCPServers, "anything"),
		"a corrupt column degrades to the default (all on), never to none")
}

// A path that exists but cannot be listed (a file where the directory should
// be) is a real misconfiguration and must be logged rather than treated as
// "no agents configured".
func TestLoadYamlAgents_UnreadableDirectoryIsReported(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.WriteFile(agentsDir, []byte("not a directory"), 0o644))

	assert.Empty(t, LoadYamlAgents(db, configDir))
}

// A YAML entry that cannot be read (a broken symlink still has the .yaml
// suffix, so it is not filtered by name) is skipped, not fatal.
func TestLoadYamlAgents_UnreadableFileIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	db := setupTestDBForDiscovery(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(agentsDir, "missing-target"), filepath.Join(agentsDir, "dangling.yaml")))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "good.yaml"), []byte("id: good\nbackend: b\n"), 0o644))

	inserted := LoadYamlAgents(db, configDir)

	assert.Equal(t, []string{"good"}, inserted, "the readable entry must still load")
}

// If the agents table cannot be queried, nothing can be inserted safely: the
// loader must stop for that file instead of blindly inserting a duplicate.
func TestLoadYamlAgents_QueryFailureSkipsEntry(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "a.yaml"), []byte("id: a\nbackend: b\n"), 0o644))

	require.NoError(t, db.Close())

	assert.Empty(t, LoadYamlAgents(db, configDir))
}

// A failing INSERT must be reported per file and must not abort the rest of the
// batch: one bad row would otherwise hide every later agent.
func TestLoadYamlAgents_InsertFailureIsSkipped(t *testing.T) {
	db := setupTestDBForDiscovery(t)

	_, err := db.Exec(`CREATE TRIGGER reject_insert BEFORE INSERT ON agents
		WHEN NEW.id = 'blocked'
		BEGIN SELECT RAISE(ABORT, 'insert blocked'); END`)
	require.NoError(t, err)

	configDir := t.TempDir()
	agentsDir := filepath.Join(configDir, "agents")
	require.NoError(t, os.MkdirAll(agentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "blocked.yaml"), []byte("id: blocked\nbackend: b\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "ok.yaml"), []byte("id: ok\nbackend: b\n"), 0o644))

	inserted := LoadYamlAgents(db, configDir)

	assert.Equal(t, []string{"ok"}, inserted)
}

// TestLoadAgentsIntoMemoryFromDB_KeepsAppSource pins the app-agent identity
// fields. Dropping source_app/source_key from the loader made every app agent
// look orphaned after a restart: the sync tried to create an agent whose id
// already existed, and the app page showed no agents.
func TestLoadAgentsIntoMemoryFromDB_KeepsAppSource(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO agents
		(id, name, harness_id, source_app, source_key, tool_policy_custom)
		VALUES ('app.demo.butler', 'Butler', 'hx', 'demo', 'butler', 1)`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	a := GetAgent("app.demo.butler")
	require.NotNil(t, a)
	assert.Equal(t, "demo", a.SourceApp)
	assert.Equal(t, "butler", a.SourceKey)
	assert.True(t, a.ToolPolicyCustom)
}

// Fresh install: the built-in agent exists, is not disabled, and carries the
// built-in vendor so the three background paths can resolve it.
func TestRefreshAgents_EnsuresTheBuiltinAgentOnAFreshInstall(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	a := GetAgent("builtin")
	require.NotNil(t, a, "a fresh install must have the built-in agent")
	assert.Equal(t, "ClawBench Agent", a.Name)
	assert.Equal(t, "builtin", a.Backend)
	assert.Equal(t, "builtin", a.HarnessID)
	assert.False(t, a.Disabled)
	assert.True(t, a.BuiltinBackend, "the in-process flag is derived from the vendor spec")
}

// A user who deletes the built-in agent gets it back on the next start: that is
// the documented contract of builtintask.BuiltinAgentID and the pre-split
// behavior (the vendor is NoCLI, so the scan always saw it as present). The
// user's off switch is disabling the agent, not deleting it.
func TestRefreshAgents_RestoresADeletedBuiltinAgent(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)
	require.NotNil(t, GetAgent("builtin"))

	// The user deletes it (row and memory).
	_, err = db.Exec("DELETE FROM agents WHERE id = 'builtin'")
	require.NoError(t, err)
	DeleteAgent("builtin")
	require.Nil(t, GetAgent("builtin"))

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)
	require.NotNil(t, GetAgent("builtin"), "the built-in agent is ensured on every start")
	assert.Equal(t, "builtin", GetAgent("builtin").HarnessID)

	// A user who DISABLED it keeps it disabled: the row exists, so nothing is
	// re-created and the disabled flag is left alone.
	_, err = db.Exec("UPDATE agents SET disabled = 1 WHERE id = 'builtin'")
	require.NoError(t, err)
	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)
	assert.True(t, GetAgent("builtin").Disabled, "a disabled built-in agent must stay disabled")
}

// The name-uniqueness rule reads the in-memory harness list, which is only
// loaded at the end of a refresh — so the scan must load it FIRST. Without that
// the check is a no-op on the startup path, which is the one that runs at every
// boot.
func TestRefreshAgents_AvoidsAnExistingHarnessNameAtStartup(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)
	resetHarnessGlobals(t)

	// A hand-added instance already carries the vendor's display name, and
	// memory is EMPTY here (a cold start).
	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name, detected)
		VALUES ('claude-manual', 'claude', 'Claude Code', 1)`)
	require.NoError(t, err)

	withBackendSpec(t, BackendSpec{
		ID: "claude-scan", Backend: "claude-scan", DefaultCmd: "no-such-cli", Name: "Claude Code", NoCLI: true,
	})
	// A second vendor whose name does not collide, to prove the scan still works.
	withBackendSpec(t, BackendSpec{
		ID: "other-scan", Backend: "other-scan", DefaultCmd: "no-such-cli-2", Name: "Other", NoCLI: true,
	})

	_, err = RefreshAgents(db, RefreshOptions{SkipDiscovery: true})
	require.NoError(t, err)

	names := map[string]int{}
	for _, h := range GetHarnessList() {
		names[h.Name]++
	}
	assert.Equal(t, 1, names["Claude Code"], "the scanned default must not duplicate a hand-added name")
	assert.Equal(t, 1, names["Other"], "an unrelated vendor keeps its own name")
}
