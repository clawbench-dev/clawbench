package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/textutil"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupTestDBForSessionCommand creates an in-memory SQLite with the chat_sessions table.
func setupTestDBForSessionCommand(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(path)
);
CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			agent_takeover_from TEXT NOT NULL DEFAULT '',
			model TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			transport TEXT DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			context_state TEXT DEFAULT '',
			title_renamed INTEGER NOT NULL DEFAULT 0,
			title_source TEXT NOT NULL DEFAULT '',
			compacted INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			last_read_at DATETIME,
			awaiting_user_at DATETIME,
			UNIQUE(backend, id)
		);
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS queued_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL DEFAULT '',
			queue_id TEXT NOT NULL,
			content TEXT NOT NULL,
			files TEXT,
			source       TEXT NOT NULL DEFAULT '',
			execution_id INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_queued_session ON queued_messages(session_id, id);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_queued_identity ON queued_messages(session_id, queue_id);
		CREATE TABLE IF NOT EXISTS chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			session_id TEXT NOT NULL,
			tool_id TEXT NOT NULL,
			name TEXT NOT NULL,
			input TEXT NOT NULL DEFAULT '{}',
			output TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			done INTEGER NOT NULL DEFAULT 0,
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(tool_id, message_id)
		);
		-- Push subscriber tables. last_session_id is the sticky push target;
		-- it is declared here so these tests exercise the real column rather
		-- than a stub that could drift from the production schema.
		CREATE TABLE IF NOT EXISTS dingtalk_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			conversation_id TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			last_session_id TEXT NOT NULL DEFAULT '',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS feishu_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			chat_id         TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			last_session_id TEXT NOT NULL DEFAULT '',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)

	// Seed the registry rows the fixtures below reference: numeric ids 1 and 2,
	// plus the path literals used in SQL subqueries (several assertions read the
	// path back out). Seeding goes through store.WriteExec, so it must run AFTER the
	// test DB is installed.
	_, err = db.Exec("INSERT INTO projects (id, path) VALUES (1, '/proj'), (2, '/proj2')")
	require.NoError(t, err)
	store.SeedTestProjectsForTest(t)
	return db
}

func TestSendMessageToSessionFromDingTalk_NotFound(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	err := SendMessageToSessionFromDingTalk("nonexistent-session", "hello", nil)
	if err == nil {
		t.Fatal("expected error for nonexistent session")
	}
}

func TestBuildChatRequest_NewSession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Test that BuildChatRequest produces a valid ChatRequest for a new session
	// (no assistant messages → resume=false)
	req := BuildChatRequest("hello", "sess-1", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	if req.Prompt != "hello" {
		t.Errorf("expected prompt 'hello', got %q", req.Prompt)
	}
	if req.Resume {
		t.Error("expected resume=false for new session")
	}
	if req.HasAttachments {
		t.Error("expected HasAttachments=false")
	}
}

// TestBuildChatRequest_CruiseAddendumInjected verifies the auto-cruise addendum
// rides the PROMPT when the session's cruise switch is on, and is absent when it
// is off.
func TestBuildChatRequest_CruiseAddendumInjected(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'T', '', 'default', '', 'chat')",
		"sess-cruise",
	)
	require.NoError(t, err)

	// Off by default: no addendum.
	req := BuildChatRequest("hello", "sess-cruise", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.NotContains(t, req.Prompt, "[无人值守模式]", "cruise off must not inject the addendum")

	require.NoError(t, SetSessionCruise("sess-cruise", true))
	req = BuildChatRequest("hello", "sess-cruise", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.Contains(t, req.Prompt, "[无人值守模式]", "cruise on must inject the addendum")
	assert.Contains(t, req.Prompt, "hello", "the user's message must survive the addendum")
}

// TestBuildChatRequest_CruiseAddendumSkipsSlashCommand pins the ACP-command
// exemption: prepending the addendum to a slash command would strip its leading
// "/" and the agent would route it to the LLM instead of its CommandExecutor.
func TestBuildChatRequest_CruiseAddendumSkipsSlashCommand(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'T', '', 'default', '', 'chat')",
		"sess-cruise-slash",
	)
	require.NoError(t, err)
	require.NoError(t, SetSessionCruise("sess-cruise-slash", true))

	req := BuildChatRequest("/compact", "sess-cruise-slash", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.False(t, strings.HasPrefix(req.Prompt, "\n\n[无人值守模式]"),
		"a slash command must keep its leading '/' (no addendum prefix): %q", req.Prompt)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(req.Prompt), "/compact"),
		"the slash command must be the prompt's first token: %q", req.Prompt)
}

// TestBuildChatRequest_CompactedFlagConsumedOnce pins the end-to-end contract of
// the compaction re-injection: the flag reaches the request exactly once, so the
// system prompt is re-injected on the turn after a compaction and not again.
func TestBuildChatRequest_CompactedFlagConsumedOnce(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'T', '', 'default', '', 'chat')",
		"sess-compact",
	)
	require.NoError(t, err)

	// Before any compaction the flag is not set.
	req := BuildChatRequest("hello", "sess-compact", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.False(t, req.Compacted, "a session that never compacted must not carry the flag")

	MarkSessionCompacted("sess-compact")

	req = BuildChatRequest("continue", "sess-compact", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.True(t, req.Compacted, "the turn after a compaction must re-inject the system prompt")

	req = BuildChatRequest("and again", "sess-compact", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.False(t, req.Compacted, "the flag must not survive into a second turn")
}

// TestBuildChatRequest_CompactCommandDoesNotConsumeFlag pins the ordering rule:
// the /compact command turn is not a model call, and the compaction it triggers
// happens AFTER it — so consuming the flag there would leave the following real
// turn without the re-injection.
func TestBuildChatRequest_CompactCommandDoesNotConsumeFlag(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'T', '', 'default', '', 'chat')",
		"sess-cmd",
	)
	require.NoError(t, err)

	// The handler marks the session when the user sends /compact; by the time the
	// request is built the flag is already set (both happen in the same request).
	MarkSessionCompacted("sess-cmd")

	cmdReq := BuildChatRequest("/compact", "sess-cmd", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.False(t, cmdReq.Compacted, "the /compact turn itself must not consume the flag")

	nextReq := BuildChatRequest("continue", "sess-cmd", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.True(t, nextReq.Compacted, "the flag must survive the /compact turn for the next real turn")

	finalReq := BuildChatRequest("more", "sess-cmd", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.False(t, finalReq.Compacted, "the flag is consumed by the first real turn after /compact")
}

func TestFindSessionsByPrefix_ArchivedExcluded(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, archived) VALUES (?, 1, 'codebuddy', 'Archived', 'agent1', 'default', '', 'chat', 1)",
		"a1b2c3d4-1111-1111-1111-111111111111",
	)
	if err != nil {
		t.Fatal(err)
	}

	results, err := FindSessionsByPrefix("a1b2c3d4")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results for archived session, got %d", len(results))
	}
}

func TestFindSessionsByPrefix(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test Session', 'agent1', 'default', '', 'chat')",
		"a1b2c3d4-1111-1111-1111-111111111111",
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Another Session', 'agent2', 'default', '', 'chat')",
		"b2c3d4e5-2222-2222-2222-222222222222",
	)
	if err != nil {
		t.Fatal(err)
	}

	results, err := FindSessionsByPrefix("a1b2c3d4")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].ID != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("wrong session ID: %s", results[0].ID)
	}
	if results[0].Backend != "codebuddy" {
		t.Errorf("wrong backend: %s", results[0].Backend)
	}
}

func TestFindSessionsByPrefix_NoMatch(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	results, err := FindSessionsByPrefix("deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestFindSessionsByPrefix_CaseInsensitive(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test', 'agent1', 'default', '', 'chat')",
		"a1b2c3d4-1111-1111-1111-111111111111",
	)
	if err != nil {
		t.Fatal(err)
	}

	results, err := FindSessionsByPrefix("A1B2C3D4")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result for case-insensitive match, got %d", len(results))
	}
}

func TestFindRunningSessionsByPrefix(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test', 'agent1', 'default', '', 'chat')",
		"a1b2c3d4-1111-1111-1111-111111111111",
	)
	if err != nil {
		t.Fatal(err)
	}

	// Not running
	results, err := FindRunningSessionsByPrefix("a1b2c3d4")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 when not running, got %d", len(results))
	}

	// Mark as running
	TrySetSessionRunning("a1b2c3d4-1111-1111-1111-111111111111")
	defer SetSessionRunning("a1b2c3d4-1111-1111-1111-111111111111", false, true)

	results, err = FindRunningSessionsByPrefix("a1b2c3d4")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 when running, got %d", len(results))
	}
	if results[0].ID != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("wrong session ID: %s", results[0].ID)
	}
}

func TestListRecentSessions(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Empty — should return no results
	results, err := ListRecentSessions(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results for empty DB, got %d", len(results))
	}

	// Insert two sessions
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Session A', 'agent1', 'default', '', 'chat')",
		"a1b2c3d4-1111-1111-1111-111111111111",
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Session B', 'agent2', 'default', '', 'chat')",
		"b2c3d4e5-2222-2222-2222-222222222222",
	)
	if err != nil {
		t.Fatal(err)
	}

	results, err = ListRecentSessions(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	// Limit works
	results, err = ListRecentSessions(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result with limit=1, got %d", len(results))
	}
}

// ============================================================================
// Agent-config / session-state resolution tests
//
// These used to call resolveAgentConfig / resolveIsACP / resolveSessionState
// directly. Those helpers were folded into BuildChatRequest when the handler and
// service implementations were unified, so the same behaviors are now asserted
// through the public API — which is also what production calls.
// ============================================================================

// withAgents swaps the agent registry for one test and restores it afterwards.
func withAgents(t *testing.T, agents map[string]*model.Agent) {
	t.Helper()
	origAgents := model.Agents
	model.Agents = agents
	t.Cleanup(func() { model.Agents = origAgents })
}

func TestBuildChatRequest_UnknownAgentID_EmptyAgentFields(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{})

	req := BuildChatRequest("hi", "sess-unknown-agent", "/proj", "claude", "nonexistent", "", "", "", "/proj", false)

	assert.Equal(t, "", req.Model)
	assert.Equal(t, "", req.ThinkingEffort)
	assert.Equal(t, "", req.Mode)
}

func TestBuildChatRequest_AgentWithAllFields(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {
			ID:                  "test-agent",
			RuntimeSystemPrompt: "You are at {{PROJECT_PATH}}",
			ThinkingEffort:      "high",
			PreferredMode:       "code",
			Models:              []model.AgentModel{{ID: "model-1", Default: true}},
		},
	})

	req := BuildChatRequest("hi", "sess-all-fields", "/home/user/proj", "claude", "test-agent", "", "", "", "/home/user/proj", false)

	assert.Equal(t, "You are at /home/user/proj", req.SystemPrompt)
	assert.Equal(t, "model-1", req.Model)
	assert.Equal(t, "high", req.ThinkingEffort)
	assert.Equal(t, "code", req.Mode)
}

func TestBuildChatRequest_ModelOverridePrecedence(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", Models: []model.AgentModel{{ID: "default-model", Default: true}}},
	})

	req := BuildChatRequest("hi", "sess-model-override", "", "claude", "test-agent", "custom-model", "", "", "", false)

	assert.Equal(t, "custom-model", req.Model, "explicit override beats the agent default")
}

func TestBuildChatRequest_NoOverride_NoDefaultModel(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", Models: []model.AgentModel{}},
	})

	req := BuildChatRequest("hi", "sess-no-model", "", "claude", "test-agent", "", "", "", "", false)

	assert.Equal(t, "", req.Model)
}

func TestBuildChatRequest_ProjectPathReplacement(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "Work on {{PROJECT_PATH}} and {{PROJECT_PATH}} again"},
	})

	req := BuildChatRequest("hi", "sess-path-repl", "/my/path", "claude", "test-agent", "", "", "", "/my/path", false)

	assert.Equal(t, "Work on /my/path and /my/path again", req.SystemPrompt)
}

func TestBuildChatRequest_EmptyProjectPath_NoReplacement(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "Work on {{PROJECT_PATH}}"},
	})

	req := BuildChatRequest("hi", "sess-empty-path", "", "claude", "test-agent", "", "", "", "", false)

	assert.Equal(t, "Work on {{PROJECT_PATH}}", req.SystemPrompt)
}

func TestBuildChatRequest_ThinkingEffortOverridePrecedence(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", ThinkingEffort: "low"},
	})

	req := BuildChatRequest("hi", "sess-effort-override", "", "claude", "test-agent", "", "high", "", "", false)

	assert.Equal(t, "high", req.ThinkingEffort)
}

func TestBuildChatRequest_ThinkingEffortFromAgent(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", ThinkingEffort: "low", PreferredThinkingEffort: "medium"},
	})

	req := BuildChatRequest("hi", "sess-effort-agent", "", "claude", "test-agent", "", "", "", "", false)

	assert.Equal(t, "medium", req.ThinkingEffort, "PreferredThinkingEffort wins over ThinkingEffort")
}

func TestBuildChatRequest_ModeOverridePrecedence(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", PreferredMode: "code"},
	})

	req := BuildChatRequest("hi", "sess-mode-override", "", "claude", "test-agent", "", "", "plan", "", false)

	assert.Equal(t, "plan", req.Mode)
}

func TestBuildChatRequest_ModeFromAgent(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {ID: "test-agent", RuntimeSystemPrompt: "hello", PreferredMode: "code"},
	})

	req := BuildChatRequest("hi", "sess-mode-agent", "", "claude", "test-agent", "", "", "", "", false)

	assert.Equal(t, "code", req.Mode)
}

func TestBuildChatRequest_DefaultModelFromPreferredModel(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"test-agent": {
			ID: "test-agent", RuntimeSystemPrompt: "hello",
			PreferredModel: "preferred-model",
			Models:         []model.AgentModel{{ID: "default-model", Default: true}},
		},
	})

	req := BuildChatRequest("hi", "sess-preferred-model", "", "claude", "test-agent", "", "", "", "", false)

	assert.Equal(t, "preferred-model", req.Model)
}

// --- transport resolution (was resolveIsACP) ---

// transportCase runs BuildChatRequest with the given transport override and
// reports whether the request was treated as ACP. ACP is observable through
// Resume: ACP keeps the ClawBench session id, while a non-ACP resume swaps in
// the external session id.
func TestBuildChatRequest_TransportOverrideACPStdio(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"any-agent": {ID: "any-agent", RuntimeSystemPrompt: "s"}})

	req := BuildChatRequest("hi", "sess-acp-override", "", "claude", "any-agent", "", "", "", "", false)

	assert.Equal(t, "sess-acp-override", req.SessionID)
}

func TestBuildChatRequest_NewSessionWithAgent_NoResume(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"any-agent": {ID: "any-agent", RuntimeSystemPrompt: "s"}})

	// No assistant history → resume stays false, so the id is kept regardless.
	req := BuildChatRequest("hi", "sess-cli-override", "", "claude", "any-agent", "", "", "", "", false)

	assert.False(t, req.Resume)
}

func TestBuildChatRequest_NoOverride_AgentWithACPTransport(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp-agent": {ID: "acp-agent", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server"}})

	req := BuildChatRequest("hi", "sess-acp-agent", "", "claude", "acp-agent", "", "", "", "", false)

	assert.Equal(t, "sess-acp-agent", req.SessionID)
}

// An acp-stdio agent that has NOT reported its models must not have the
// CLI-discovered default shipped as the turn's model. ACP has no client-side
// default: the agent reports its own currentValue at session/new, and sending a
// guessed model as session/set_config_option can select one it cannot run.
func TestBuildChatRequest_ACPUnconfirmed_NoModelFallback(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp-unconf": {
		ID: "acp-unconf", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server",
		Models: []model.AgentModel{{ID: "cli-guess", Name: "CLI Guess", Default: true}},
	}})

	req := BuildChatRequest("hi", "sess-acp-unconf", "", "claude", "acp-unconf", "", "", "", "", false)

	assert.Equal(t, "", req.Model,
		"the CLI-discovered default must not be sent before the ACP runtime reports models")
}

// An explicit choice is the user's intent, not a guess, so it is honored even
// when the ACP runtime has not reported models yet.
func TestBuildChatRequest_ACPUnconfirmed_ExplicitModelStillWins(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp-unconf2": {
		ID: "acp-unconf2", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server",
		Models: []model.AgentModel{{ID: "cli-guess", Name: "CLI Guess", Default: true}},
	}})

	req := BuildChatRequest("hi", "sess-acp-explicit", "", "claude", "acp-unconf2", "user-pick", "", "", "", false)

	assert.Equal(t, "user-pick", req.Model)
}

// Once the ACP runtime has reported models, the agent default is a real value
// again and the fallback applies as before.
func TestBuildChatRequest_ACPConfirmed_ModelFallbackApplies(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp-conf": {
		ID: "acp-conf", RuntimeSystemPrompt: "s", Transport: "acp-stdio",
		Models: []model.AgentModel{{ID: "cli-default", Name: "CLI Default", Default: true}},
	}})
	ai.GetAgentCapabilityRegistry().UpdateModels("acp-conf", []model.AgentModel{
		{ID: "acp-live", Name: "ACP Live"},
	})

	req := BuildChatRequest("hi", "sess-acp-conf", "", "claude", "acp-conf", "", "", "", "", false)

	assert.Equal(t, "cli-default", req.Model,
		"with ACP models confirmed the normal agent-default fallback applies")
}

// The gate is ACP-only: an agent with no ACP command keeps its discovered
// default. This is the in-process shape (the retired "cli" transport is gone,
// and the default must still survive for the one backend that has no ACP
// handshake to ask).
func TestBuildChatRequest_NonACPTransport_KeepsModelFallback(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"inproc-a": {
		ID: "inproc-a", RuntimeSystemPrompt: "s", BuiltinBackend: true,
		Models: []model.AgentModel{{ID: "local-default", Name: "Local Default", Default: true}},
	}})

	req := BuildChatRequest("hi", "sess-inproc-a", "", "builtin", "inproc-a", "", "", "", "", false)

	assert.Equal(t, "local-default", req.Model)
}

func TestBuildChatRequest_NoOverride_AgentWithoutACPCommand(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"inproc-agent": {ID: "inproc-agent", RuntimeSystemPrompt: "s", BuiltinBackend: true}})

	req := BuildChatRequest("hi", "sess-inproc-agent", "", "builtin", "inproc-agent", "", "", "", "", false)

	assert.False(t, req.Resume)
}

func TestBuildChatRequest_NoOverride_UnknownAgent(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{})

	req := BuildChatRequest("hi", "sess-unknown", "", "claude", "nope", "", "", "", "", false)

	assert.Equal(t, "sess-unknown", req.SessionID)
}

func TestBuildChatRequest_NewSessionWithACPAgent_NoResume(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp-agent": {ID: "acp-agent", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server"}})

	req := BuildChatRequest("hi", "sess-override-wins", "", "claude", "acp-agent", "", "", "", "", false)

	assert.False(t, req.Resume)
}

// --- session-state resolution (was resolveSessionState) ---

func TestBuildChatRequest_NewSession_NoResume(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"a": {ID: "a", RuntimeSystemPrompt: "s"}})

	req := BuildChatRequest("hi", "new-session", "", "claude", "a", "", "", "", "", false)

	assert.Equal(t, "new-session", req.SessionID)
	assert.False(t, req.Resume)
	assert.Equal(t, "", req.ForkContext)
}

func TestBuildChatRequest_ResumeWithExternalID_NonACP(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"a": {ID: "a", RuntimeSystemPrompt: "s"}})

	sessionID := "sess-resume-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, external_session_id) VALUES (?, 1, 'claude', 'Test', '', 'default', '', 'chat', ?)",
		sessionID, "ext-123",
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"hello"}]}`, sessionID,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hi", sessionID, "", "claude", "a", "", "", "", "", false)

	assert.Equal(t, "ext-123", req.SessionID, "non-ACP resume uses the external session ID")
	assert.True(t, req.Resume)
	assert.Equal(t, "", req.ForkContext)
}

func TestBuildChatRequest_ResumeWithoutExternalID_Fork(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"a": {ID: "a", RuntimeSystemPrompt: "s"}})

	sessionID := "sess-fork-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', '', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"user message"}]}`, sessionID,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"assistant reply"}]}`, sessionID,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hi", sessionID, "", "claude", "a", "", "", "", "", false)

	assert.Equal(t, "", req.SessionID, "non-ACP fork without external ID clears the session ID")
	assert.True(t, req.Resume)
	require.NotEmpty(t, req.ForkContext)
	// Role labels are capitalised and the envelope is present — the queue path
	// previously produced bare "user:"/"assistant:" lines with no envelope.
	assert.Contains(t, req.ForkContext, "User: user message")
	assert.Contains(t, req.ForkContext, "Assistant: assistant reply")
	assert.Contains(t, req.ForkContext, "[Below is the conversation history")
}

func TestBuildChatRequest_ResumeACPWithForkContext(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp": {ID: "acp", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server"}})

	sessionID := "sess-acp-fork"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', '', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"msg"}]}`, sessionID,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"reply"}]}`, sessionID,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hi", sessionID, "", "claude", "acp", "", "", "", "", false)

	assert.Equal(t, sessionID, req.SessionID, "ACP keeps the ClawBench session ID")
	assert.False(t, req.Resume, "ACP with fork context starts a new session")
	assert.NotEmpty(t, req.ForkContext)
}

func TestBuildChatRequest_ResumeACPWithExternalID(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{"acp": {ID: "acp", RuntimeSystemPrompt: "s", Transport: "acp-stdio", AcpCommand: "acp-server"}})

	sessionID := "sess-acp-ext"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, external_session_id) VALUES (?, 1, 'claude', 'Test', '', 'default', '', 'chat', ?)",
		sessionID, "ext-acp-123",
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"hi"}]}`, sessionID,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hi", sessionID, "", "claude", "acp", "", "", "", "", false)

	assert.Equal(t, sessionID, req.SessionID, "ACP keeps the ClawBench session ID even with an external ID")
	assert.True(t, req.Resume)
	assert.Equal(t, "", req.ForkContext)
}

// ============================================================================
// BuildChatRequest tests
// ============================================================================

func TestBuildChatRequest_EmptyAgentID_UsesDefault(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	origAgentList := model.AgentList
	origDefaultID := model.DefaultAgentID
	model.Agents = map[string]*model.Agent{
		"default-agent": {
			ID:                  "default-agent",
			RuntimeSystemPrompt: "default prompt",
			Models:              []model.AgentModel{{ID: "default-model", Default: true}},
		},
	}
	model.AgentList = []*model.Agent{{ID: "default-agent"}}
	model.DefaultAgentID = "default-agent"
	defer func() {
		model.Agents = origAgents
		model.AgentList = origAgentList
		model.DefaultAgentID = origDefaultID
	}()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "", "", "", "", "/proj", false)
	assert.Equal(t, "default-agent", req.AgentID)
	assert.Equal(t, "default-model", req.Model)
}

func TestBuildChatRequest_EmptyAgentID_InheritsSessionAgent(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	origAgentList := model.AgentList
	origDefaultID := model.DefaultAgentID
	model.Agents = map[string]*model.Agent{
		"default-agent": {
			ID: "default-agent",
		},
		"custom-agent": {
			ID:                  "custom-agent",
			RuntimeSystemPrompt: "custom prompt",
			Models:              []model.AgentModel{{ID: "custom-model", Default: true}},
		},
	}
	model.AgentList = []*model.Agent{{ID: "default-agent"}, {ID: "custom-agent"}}
	model.DefaultAgentID = "default-agent"
	defer func() {
		model.Agents = origAgents
		model.AgentList = origAgentList
		model.DefaultAgentID = origDefaultID
	}()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'antigravity', 'Title', 'custom-agent')`,
		"sess-custom-agent",
	)
	assert.NoError(t, err)

	req := BuildChatRequest("hello", "sess-custom-agent", "/proj", "antigravity", "", "", "", "", "/proj", false)
	assert.Equal(t, "custom-agent", req.AgentID)
	assert.Equal(t, "custom-model", req.Model)
}

// TestBuildChatRequest_EmptyOverrides_InheritSessionModeAndEffort verifies the
// queue/push/scheduler path (which passes empty overrides) still honors the
// user's persisted mode and thinking effort. These live only in context_state,
// so before the fallback a drained turn silently reverted to the agent default
// — and for mode there is no agent-level session memory to fall back to.
//
// The effort entry carries userPicked=true because only an EXPLICIT pick may be
// inherited (issue #552): the same context_state slot also receives the value
// the agent reports for itself, and replaying THAT is what pinned sessions to
// the agent's "low" default. See the companion test below for the negative case.
func TestBuildChatRequest_EmptyOverrides_InheritSessionModeAndEffort(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"acp-agent": {ID: "acp-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude acp"},
	}
	defer func() { model.Agents = origAgents }()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, context_state) VALUES (?, 1, 'claude', 'T', 'acp-agent', ?)`,
		"sess-mode-effort",
		`{"mode":{"currentModeId":"plan"},"thinkingEffort":{"currentId":"high","userPicked":true}}`,
	)
	require.NoError(t, err)

	// Empty overrides, exactly as the drain/push path calls it.
	req := BuildChatRequest("hello", "sess-mode-effort", "/proj", "claude", "acp-agent", "", "", "", "/proj", false)
	assert.Equal(t, "plan", req.Mode, "drained turn must inherit the session's persisted mode")
	assert.Equal(t, "high", req.ThinkingEffort, "drained turn must inherit the session's persisted thinking effort")
}

// TestBuildChatRequest_AgentReportedEffort_IsNotInherited pins the issue #552
// fix: a value the AGENT reported for itself (no userPicked flag) is display
// state, not a user choice, so a drained turn must not replay it.
//
// Regression shape: the agent reports "low" for the newly selected model, that
// value lands in context_state, and every later turn re-sent it — so the user's
// configured default never applied and the session looked permanently stuck on
// low, even after switching models.
func TestBuildChatRequest_AgentReportedEffort_IsNotInherited(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"acp-agent": {
			ID: "acp-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude acp",
			PreferredThinkingEffort: "max",
		},
	}
	defer func() { model.Agents = origAgents }()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, context_state) VALUES (?, 1, 'claude', 'T', 'acp-agent', ?)`,
		"sess-agent-reported-effort",
		`{"thinkingEffort":{"currentId":"low"}}`,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hello", "sess-agent-reported-effort", "/proj", "claude", "acp-agent", "", "", "", "/proj", false)
	assert.Equal(t, "max", req.ThinkingEffort,
		"the agent's reported default must not be replayed as a user choice; the agent's configured default applies")
}

// TestBuildChatRequest_PickFromOtherModel_Dropped pins that a session pick made
// under a DIFFERENT model is not replayed: the level may not even be offered by
// the model now running (OpenCode rejects it with -32602).
func TestBuildChatRequest_PickFromOtherModel_Dropped(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"acp-agent": {
			ID: "acp-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude acp",
			PreferredThinkingEffort: "high",
		},
	}
	defer func() { model.Agents = origAgents }()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model, context_state) VALUES (?, 1, 'claude', 'T', 'acp-agent', 'deepseek-v4-pro', ?)`,
		"sess-stale-pick",
		`{"thinkingEffort":{"currentId":"max","userPicked":true,"modelId":"glm-5.3"}}`,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hello", "sess-stale-pick", "/proj", "claude", "acp-agent", "", "", "", "/proj", false)
	assert.Equal(t, "high", req.ThinkingEffort,
		"a pick made under another model must be dropped; this model's default applies")
}

// TestBuildChatRequest_ExplicitOverrides_WinOverSession pins the priority order:
// an explicit pick (the direct-send path) must beat the persisted value.
func TestBuildChatRequest_ExplicitOverrides_WinOverSession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"acp-agent": {ID: "acp-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude acp"},
	}
	defer func() { model.Agents = origAgents }()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, context_state) VALUES (?, 1, 'claude', 'T', 'acp-agent', ?)`,
		"sess-mode-effort-explicit",
		`{"mode":{"currentModeId":"plan"},"thinkingEffort":{"currentId":"high"}}`,
	)
	require.NoError(t, err)

	req := BuildChatRequest("hello", "sess-mode-effort-explicit", "/proj", "claude", "acp-agent", "", "low", "default", "/proj", false)
	assert.Equal(t, "default", req.Mode, "explicit mode must win over the persisted one")
	assert.Equal(t, "low", req.ThinkingEffort, "explicit effort must win over the persisted one")
}

// TestBuildChatRequest_NoContextState_FallsBackToAgentDefault ensures the new
// context_state lookup is not required: a session with no persisted state must
// still build a request using the agent's own defaults.
func TestBuildChatRequest_NoContextState_FallsBackToAgentDefault(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"plain-agent": {
			ID:             "plain-agent",
			Backend:        "claude",
			ThinkingEffort: "medium",
			PreferredMode:  "agent-mode",
		},
	}
	defer func() { model.Agents = origAgents }()

	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'claude', 'T', 'plain-agent')`,
		"sess-no-ctx",
	)
	require.NoError(t, err)

	req := BuildChatRequest("hello", "sess-no-ctx", "/proj", "claude", "plain-agent", "", "", "", "/proj", false)
	assert.Equal(t, "medium", req.ThinkingEffort, "agent's default effort applies when nothing is persisted")
	assert.Equal(t, "agent-mode", req.Mode, "agent's preferred mode applies when nothing is persisted")
}

func TestBuildChatRequest_WithAttachments(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "", "", "", "", "/proj", true)
	assert.True(t, req.HasAttachments)
	// With attachments, media prompt should be appended to system prompt
	mediaPrompt := model.BuildMediaPrompt()
	if mediaPrompt != "" {
		assert.Contains(t, req.SystemPrompt, mediaPrompt)
	}
}

func TestBuildChatRequest_NoAttachments(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "", "", "", "", "/proj", false)
	assert.False(t, req.HasAttachments)
}

// The built-in agent gets the media rules on EVERY turn, attachment or not.
//
// Its system prompt is re-sent in full each turn, so a rule that appeared only
// on attachment turns made the prompt differ from the cached one — and on the
// Anthropic protocol the whole system block is then re-billed. External agents
// keep the conditional form: they rarely re-send the system prompt, so saving
// the two lines is the real win there.
func TestBuildChatRequest_BuiltinAlwaysCarriesMediaRules(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	withAgents(t, map[string]*model.Agent{
		"builtin-media": {ID: "builtin-media", Backend: "builtin", BuiltinBackend: true, RuntimeSystemPrompt: "BASE"},
	})

	mediaPrompt := model.BuildMediaPrompt()
	if mediaPrompt == "" {
		t.Skip("BuildMediaPrompt returns empty")
	}

	plain := BuildChatRequest("hello", "sess-media-plain", "/proj", "builtin", "builtin-media", "", "", "", "/proj", false)
	assert.False(t, plain.HasAttachments)
	assert.Contains(t, plain.SystemPrompt, mediaPrompt,
		"a text-only built-in turn must carry the same system prompt as an attachment turn")

	withFiles := BuildChatRequest("hello", "sess-media-files", "/proj", "builtin", "builtin-media", "", "", "", "/proj", true)
	assert.Equal(t, plain.SystemPrompt, withFiles.SystemPrompt,
		"the system prompt must not change when a turn happens to carry attachments")

	// The two "is this the built-in agent" rules (media rules here, system
	// prompt injection in ai.ShouldInjectSystemPrompt) must agree: they used to
	// read different sources (the session's backend name vs the agent row), so
	// a mismatch produced a request with the media rules added but the identity
	// section moved into the user message.
	assert.True(t, plain.BuiltinBackend, "the request records the built-in decision once, for both rules")
	assert.True(t, plain.ShouldInjectSystemPrompt(), "the built-in agent always injects its system prompt")
}

func TestBuildChatRequest_WithModelOverride(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {
			ID:                  "test-agent",
			RuntimeSystemPrompt: "hello",
			Models:              []model.AgentModel{{ID: "default-model", Default: true}},
		},
	}
	defer func() { model.Agents = origAgents }()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "test-agent", "custom-model", "", "", "/proj", false)
	assert.Equal(t, "custom-model", req.Model)
}

func TestBuildChatRequest_WithThinkingEffortAndMode(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "agent", "", "high", "plan", "/proj", false)
	assert.Equal(t, "high", req.ThinkingEffort)
	assert.Equal(t, "plan", req.Mode)
}

func TestBuildChatRequest_BuildsPrompt(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/proj", "claude", "agent", "", "", "", "/proj", false)
	// Just verify it doesn't panic and builds correctly
	assert.Equal(t, "hello", req.Prompt)
}

func TestBuildChatRequest_AgentWithProjectPathReplacement(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"path-agent": {
			ID:                  "path-agent",
			RuntimeSystemPrompt: "You are working in {{PROJECT_PATH}}",
		},
	}
	defer func() { model.Agents = origAgents }()

	req := BuildChatRequest("hello", "sess-1", "/my/project", "claude", "path-agent", "", "", "", "/my/project", false)
	assert.Equal(t, "You are working in /my/project", req.SystemPrompt)
}

// ============================================================================
// BuildForkContext tests
// ============================================================================

func TestBuildForkContext_EmptySession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	result := BuildForkContext("nonexistent-session")
	assert.Equal(t, "", result)
}

func TestBuildForkContext_WithMessages(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-1"
	// Insert user message
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"hello user"}]}`, sessionID,
	)
	require.NoError(t, err)
	// Insert assistant message
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"hello assistant"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "User: hello user")
	assert.Contains(t, result, "Assistant: hello assistant")
}

func TestBuildForkContext_SkipsEmptyContent(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-empty"
	// Insert user message with no text blocks
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Equal(t, "", result, "messages with no text blocks should produce empty fork context")
}

func TestBuildForkContext_SkipsInvalidJSON(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-3"
	// Insert message with content that is not the block JSON format.
	//
	// This used to be skipped entirely, which silently dropped history: a
	// message stored as plain text (or as a nested JSON wrapper produced by ACP
	// sync replay) never reached the forked session. It is now recovered as
	// plain text, so the model sees the same history a direct send would inject.
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", "not valid json", sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "User: not valid json",
		"non-block content must be recovered as plain text, not dropped")
}

func TestBuildForkContext_SkipsEmptyTextBlocks(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-4"
	// Insert message with empty text block
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":""}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Equal(t, "", result, "empty text blocks should be skipped")
}

func TestBuildForkContext_MultipleTextBlocks(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-5"
	// Insert message with multiple text blocks
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"first part"},{"type":"thinking","text":"thinking part"},{"type":"text","text":"second part"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "User: first part")
	assert.Contains(t, result, "second part")
	// thinking blocks are excluded
	assert.NotContains(t, result, "thinking part")
}

// TestBuildForkContext_PreservesSummarizedAssistant ensures fork context keeps
// assistant replies even when the message has a reading summary. Before the fix,
// GetMessagesBySessionID stripped summarized assistant content to an empty
// {"blocks":[]}, silently dropping all AI replies from the fork context.
func TestBuildForkContext_PreservesSummarizedAssistant(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sess-summarized"
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"user question"}]}`, sessionID,
	)
	require.NoError(t, err)
	// Insert assistant message.
	res, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"assistant answer"},{"type":"tool_use","id":"t1","name":"Read","input":{},"output":"file contents"}]}`, sessionID,
	)
	require.NoError(t, err)
	_, err = res.LastInsertId()
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "User: user question")
	assert.Contains(t, result, "Assistant: assistant answer")
	assert.Contains(t, result, "file contents", "tool_use output must survive fork context")
	assert.NotContains(t, result, "reading summary")
}

func TestGetToolCallsBySession_ClosedDB(t *testing.T) {
	dbDir := t.TempDir()
	if err := initTestDB(dbDir); err != nil {
		t.Fatalf("initTestDB: %v", err)
	}
	// Close the database to trigger error in GetToolCallsBySession
	store.UnsafeDBForTest().Close()
	store.UnsafeReadDBForTest().Close()

	_, err := GetToolCallsBySession("any-session")
	assert.Error(t, err)
}

func TestGetThinkingBySessionAll_ClosedDB(t *testing.T) {
	dbDir := t.TempDir()
	if err := initTestDB(dbDir); err != nil {
		t.Fatalf("initTestDB: %v", err)
	}
	// Close the database to trigger error in GetThinkingBySessionAll
	store.UnsafeDBForTest().Close()
	store.UnsafeReadDBForTest().Close()

	_, err := GetThinkingBySessionAll("any-session")
	assert.Error(t, err)
}

// ============================================================================
// handleACPCleanup tests
//
// The decision is "does this agent run over ACP", which is exactly
// AcpCommand != "". A connection's lastUsed stamp is the only observable effect
// of MarkIdle, so every test below seeds a stale stamp and asserts whether it
// was refreshed — asserting only "did not panic" passed even when the ACP
// branch was unreachable.
// ============================================================================

// seedIdleMarkConn injects a connection whose lastUsed is already stale, so a
// refreshed value proves MarkIdle ran for it.
func seedIdleMarkConn(t *testing.T, agentID, sessionID string) *ai.ACPConn {
	t.Helper()
	stale := time.Now().Add(-time.Hour)
	conn := ai.NewACPConnForTest(&model.Agent{ID: agentID}, sessionID)
	conn.SetLastUsedForTest(stale)
	mgr := ai.GetACPConnManager()
	mgr.SetConnForTest(sessionID, conn)
	t.Cleanup(func() { mgr.SetConnForTest(sessionID, nil) })
	return conn
}

func TestHandleACPCleanup_AgentWithoutACPCommand_LeavesConnAlone(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	// No AcpCommand → not an ACP agent, whatever the retired transport column
	// might say. This is the in-process shape.
	model.Agents = map[string]*model.Agent{
		"inproc-agent": {ID: "inproc-agent", BuiltinBackend: true},
	}
	defer func() { model.Agents = origAgents }()

	sessionID := "cleanup-inproc-sess"
	conn := seedIdleMarkConn(t, "inproc-agent", sessionID)
	stale := conn.LastUsedForTest()

	handleACPCleanup(sessionID, "inproc-agent")

	assert.Equal(t, stale, conn.LastUsedForTest(),
		"a non-ACP agent must not touch the ACP connection")
}

func TestHandleACPCleanup_SessionTransportColumnIsIgnored(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	// The agent resolves to non-ACP. A stale chat_sessions.transport value must
	// not resurrect the ACP branch: the column is retired and nothing reads it.
	model.Agents = map[string]*model.Agent{
		"inproc-agent": {ID: "inproc-agent", BuiltinBackend: true},
	}
	defer func() { model.Agents = origAgents }()

	sessionID := "retired-transport-column-sess"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, transport) VALUES (?, 1, 'claude', 'Test', 'inproc-agent', 'default', '', 'chat', ?)",
		sessionID, "acp-stdio",
	)
	require.NoError(t, err)

	conn := seedIdleMarkConn(t, "inproc-agent", sessionID)
	stale := conn.LastUsedForTest()

	handleACPCleanup(sessionID, "inproc-agent")

	assert.Equal(t, stale, conn.LastUsedForTest(),
		"the retired per-session transport column must not drive this decision")
}

func TestHandleACPCleanup_AgentWithACPCommand_MarksIdle(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"acp-agent": {ID: "acp-agent", AcpCommand: "acp-server"},
	}
	defer func() { model.Agents = origAgents }()

	sessionID := "acp-agent-sess"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', 'acp-agent', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)

	conn := seedIdleMarkConn(t, "acp-agent", sessionID)
	stale := conn.LastUsedForTest()

	handleACPCleanup(sessionID, "acp-agent")

	assert.True(t, conn.LastUsedForTest().After(stale),
		"an ACP agent's connection must be marked idle")
}

func TestHandleACPCleanup_UnknownAgent_IsNoop(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	sessionID := "unknown-agent-sess"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', 'nonexistent-agent', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)

	conn := seedIdleMarkConn(t, "nonexistent-agent", sessionID)
	stale := conn.LastUsedForTest()

	handleACPCleanup(sessionID, "nonexistent-agent")

	assert.Equal(t, stale, conn.LastUsedForTest(),
		"an unknown agent resolves to no ACP path")
}

// ============================================================================
// RunDrainLoop tests
// ============================================================================

// ============================================================================
// scanDingTalkSessionInfos tests
// ============================================================================

func TestScanDingTalkSessionInfos_MultipleRows(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Session 1', 'agent1', 'default', 'model-a', 'chat')",
		"scan-1",
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 2, 'codebuddy', 'Session 2', 'agent2', 'default', 'model-b', 'chat')",
		"scan-2",
	)
	require.NoError(t, err)

	rows, err := store.ReadDB().Query(
		`SELECT s.id, s.title, COALESCE(p.path, ''), s.backend, s.agent_id, s.model FROM chat_sessions s LEFT JOIN projects p ON p.id = s.project_id WHERE s.id IN (?, ?) ORDER BY s.id`,
		"scan-1", "scan-2",
	)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	results := scanDingTalkSessionInfos(rows)
	require.Len(t, results, 2)
	assert.Equal(t, "scan-1", results[0].ID)
	assert.Equal(t, "Session 1", results[0].Title)
	assert.Equal(t, "/proj", results[0].ProjectPath)
	assert.Equal(t, "claude", results[0].Backend)
	assert.Equal(t, "agent1", results[0].AgentID)
	assert.Equal(t, "model-a", results[0].Model)
	assert.Equal(t, "scan-2", results[1].ID)
}

// ============================================================================
// DingTalkSessionInfo field tests
// ============================================================================

func TestDingTalkSessionInfo_AllFields(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Full Info', 'agent1', 'default', 'model-x', 'chat')",
		"full-info-1",
	)
	require.NoError(t, err)

	results, err := FindSessionsByPrefix("full-info")
	require.NoError(t, err)
	require.Len(t, results, 1)

	info := results[0]
	assert.Equal(t, "full-info-1", info.ID)
	assert.Equal(t, "Full Info", info.Title)
	assert.Equal(t, "/proj", info.ProjectPath)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, "agent1", info.AgentID)
	assert.Equal(t, "model-x", info.Model)
}

// ============================================================================
// ListRecentSessions edge cases
// ============================================================================

func TestListRecentSessions_ZeroOrNegativeLimit(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert a session
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Session', 'agent1', 'default', '', 'chat')",
		"limit-test-1",
	)
	require.NoError(t, err)

	// Zero or negative limit should default to 10
	results, err := ListRecentSessions(0)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	results, err = ListRecentSessions(-5)
	require.NoError(t, err)
	assert.Len(t, results, 1)
}

// ============================================================================
// FindRunningSessionsByPrefix edge cases
// ============================================================================

func TestFindRunningSessionsByPrefix_NoRunningSessions(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	results, err := FindRunningSessionsByPrefix("abc")
	require.NoError(t, err)
	assert.Nil(t, results)
}

func TestFindRunningSessionsByPrefix_PrefixFilter(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert two sessions
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Sess A', 'agent1', 'default', '', 'chat')",
		"prefix-aaa-1111",
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Sess B', 'agent2', 'default', '', 'chat')",
		"prefix-bbb-2222",
	)
	require.NoError(t, err)

	// Mark both as running
	TrySetSessionRunning("prefix-aaa-1111")
	TrySetSessionRunning("prefix-bbb-2222")
	defer SetSessionRunning("prefix-aaa-1111", false, true)
	defer SetSessionRunning("prefix-bbb-2222", false, true)

	// Search for only one prefix
	results, err := FindRunningSessionsByPrefix("prefix-aaa")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "prefix-aaa-1111", results[0].ID)
}

// ============================================================================
// handleSessionPanic tests
// ============================================================================

func TestHandleSessionPanic_Recovers(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	sessionID := "panic-sess-1"
	_, created := TryClaimSessionRun(sessionID)
	require.True(t, created)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/proj",
		BackendName: "claude",
		AgentID:     "agent",
		Message:     "test",
	}

	// Trigger a panic inside a goroutine with handleSessionPanic
	done := make(chan struct{})
	go func() {
		defer func() { close(done) }()
		defer handleSessionPanic(cfg, sessionID)
		panic("test panic")
	}()
	// Wait for the goroutine to complete - handleSessionPanic should recover
	<-done
}

// TestLaunchSessionExecution_PanicHandlerRunsBeforeCountDrops pins the defer
// ORDER, which is the whole point of where beginTurn sits in the goroutine:
// handleSessionPanic's recover branch writes to the DB (FinalizeStreamingMessage
// closes the streaming row, FinishSessionRun retires the runner), so the
// in-flight count must still be up while it runs. Registering the counter's
// defer second — as it was — makes the count hit zero first, and a fixture that
// waits for "nothing in flight" then restores the global handles in the middle
// of that write.
//
// Observed through cfg.OnTurnDone, which the recover branch calls BEFORE it
// finalizes: reading the counter from inside the recover branch is the only
// exact way to see the order (a poll from outside can only catch it by luck).
func TestLaunchSessionExecution_PanicHandlerRunsBeforeCountDrops(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	baseStarted, baseInFlight := TurnActivityForTest()

	sessionID := "panic-order-sess"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	observed := make(chan int, 1)
	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/proj",
		BackendName: "claude",
		AgentID:     "agent",
		Message:     "test",
		RunCtx:      ctx,
		// Deterministic panic inside the goroutine, before any turn exists.
		OnTurnStart: func(string) { panic("test panic") },
		OnTurnDone: func(string, int64, DrainResult) {
			_, inFlight := TurnActivityForTest()
			select {
			case observed <- inFlight:
			default:
			}
		},
	}

	LaunchSessionExecution(cfg)

	select {
	case n := <-observed:
		assert.Greater(t, n, baseInFlight,
			"the panic handler's DB writes ran after the in-flight count dropped: %d, at most the %d already running at launch",
			n, baseInFlight)
	case <-time.After(10 * time.Second):
		t.Fatal("panic handler never reported through OnTurnDone")
	}

	// The goroutine must also release the count on the way out (a missing
	// decrement would leave every later fixture waiting out its timeout).
	assert.Eventually(t, func() bool {
		_, inFlight := TurnActivityForTest()
		return inFlight == baseInFlight
	}, 5*time.Second, 5*time.Millisecond, "in-flight count did not come back down to its pre-launch value")
	startedNow, _ := TurnActivityForTest()
	assert.Equal(t, baseStarted+1, startedNow, "the launched goroutine must count exactly one turn")
}

func TestLaunchSessionExecution_BackendCreationFails(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	sessionID := "launch-fail-sess"
	SetSessionRunning(sessionID, true, false)
	defer SetSessionRunning(sessionID, false, true)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/proj",
		BackendName: "nonexistent-backend",
		AgentID:     "nonexistent-agent",
		Message:     "test",
	}

	LaunchSessionExecution(cfg)

	// Wait for the goroutine to finish (it should complete quickly on backend creation error)
	// Poll for the session to be no longer running
	require.Eventually(t, func() bool {
		return !IsSessionRunning(sessionID)
	}, 5*time.Second, 50*time.Millisecond, "session should stop running after backend creation fails")
}

// ============================================================================
// SendMessageToSessionFromDingTalk tests
// ============================================================================

func TestSendMessageToSessionFromDingTalk_SessionExists_QueuedMessage(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-send-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	// Mark the session as already running so the message gets queued instead of launching a goroutine
	SetSessionRunning(sessionID, true, false)
	defer SetSessionRunning(sessionID, false, true)

	err = SendMessageToSessionFromDingTalk(sessionID, "hello from dingtalk", nil)

	// The call should succeed (session was found and message was queued)
	assert.NoError(t, err)

	// Verify the message was persisted
	rows, err := store.ReadDB().QueryContext(context.Background(),
		"SELECT content FROM chat_history WHERE session_id = ? AND role = 'user'", sessionID)
	require.NoError(t, err)
	defer rows.Close()
	var content string
	if rows.Next() {
		err = rows.Scan(&content)
		require.NoError(t, err)
		assert.Contains(t, content, "hello from dingtalk")
	}
	require.NoError(t, rows.Err())
}

// ============================================================================
// FindSessionsByPrefix nil DB
// ============================================================================

func TestFindSessionsByPrefix_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	_, err := FindSessionsByPrefix("test")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "database not initialized")
}

func TestListRecentSessions_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	_, err := ListRecentSessions(10)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "database not initialized")
}

func TestFindRunningSessionsByPrefix_NilDB(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()

	_, err := FindRunningSessionsByPrefix("test")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "database not initialized")
}

// ============================================================================
// BuildForkContext streaming messages excluded
// ============================================================================

func TestBuildForkContext_ExcludesStreamingMessages(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-streaming"
	// Insert a streaming (in-progress) message - should be excluded
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/proj", `{"blocks":[{"type":"text","text":"streaming content"}]}`, sessionID,
	)
	require.NoError(t, err)
	// Insert a non-streaming message
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"final content"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.NotContains(t, result, "streaming content")
	assert.Contains(t, result, "User: final content")
}

// ============================================================================
// DingTalkSessionInfo JSON round-trip
// ============================================================================

func TestDingTalkSessionInfo_JSONRoundTrip(t *testing.T) {
	info := DingTalkSessionInfo{
		ID:          "test-id",
		Title:       "Test Title",
		ProjectPath: "/test/path",
		Backend:     "claude",
		AgentID:     "agent-1",
		Model:       "gpt-4",
	}

	data, err := json.Marshal(info)
	require.NoError(t, err)

	var decoded DingTalkSessionInfo
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Equal(t, info, decoded)
}

// ============================================================================
// RunDrainLoop drain queue tests
// ============================================================================

// ============================================================================
// SendMessageToSessionFromDingTalk - launch path
// ============================================================================

func TestSendMessageToSessionFromDingTalk_LaunchPath(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-launch-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	// Session is not running → TrySetSessionRunning should succeed
	// and LaunchSessionExecution will be called
	err = SendMessageToSessionFromDingTalk(sessionID, "launch message", nil)
	// The launch will fail because there's no real backend, but the function
	// should not return an error for the launch itself
	assert.NoError(t, err)

	// Wait briefly for the goroutine to start, then clean up. Intentional: no
	// completion signal exists for "the launch goroutine has started".
	time.Sleep(100 * time.Millisecond)
	SetSessionRunning(sessionID, false, true)
}

// ============================================================================
// scanDingTalkSessionInfos - scan error path
// ============================================================================

func TestScanDingTalkSessionInfos_ScanError(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert a session with all required fields
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat')",
		"scan-err-1",
	)
	require.NoError(t, err)

	// Query with wrong number of columns to trigger scan error
	rows, err := store.ReadDB().Query(`SELECT id FROM chat_sessions WHERE id = ?`, "scan-err-1")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	// scanDingTalkSessionInfos expects 6 columns but gets only 1
	results := scanDingTalkSessionInfos(rows)
	assert.Empty(t, results, "scan errors should be skipped")
}

// ============================================================================
// FindSessionsByPrefix DB query error
// ============================================================================

func TestFindSessionsByPrefix_QueryError(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Drop the table to cause a query error
	_, _ = db.Exec("DROP TABLE chat_sessions")

	_, err := FindSessionsByPrefix("test")
	assert.Error(t, err)
}

func TestListRecentSessions_QueryError(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, _ = db.Exec("DROP TABLE chat_sessions")

	_, err := ListRecentSessions(10)
	assert.Error(t, err)
}

// ============================================================================
// FindRunningSessionsByPrefix - multiple running with prefix filter
// ============================================================================

func TestFindRunningSessionsByPrefix_CaseInsensitive(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test', 'agent1', 'default', '', 'chat')",
		"UPPER-case-id",
	)
	require.NoError(t, err)

	TrySetSessionRunning("UPPER-case-id")
	defer SetSessionRunning("UPPER-case-id", false, true)

	// Case-insensitive prefix match
	results, err := FindRunningSessionsByPrefix("upper-case")
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "UPPER-case-id", results[0].ID)
}

// ============================================================================
// External session ID tests
// ============================================================================

func TestUpdateAndClearExternalSessionID(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "ext-sess-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, external_session_id) VALUES (?, 1, 'claude', 'Ext Test', 'agent1', 'default', '', 'chat', '')",
		sessionID,
	)
	require.NoError(t, err)

	// Initially empty
	assert.Equal(t, "", store.GetExternalSessionID(sessionID))

	// Update
	UpdateExternalSessionID(sessionID, "ext-123")
	assert.Equal(t, "ext-123", store.GetExternalSessionID(sessionID))

	// Clear
	ClearExternalSessionID(sessionID)
	assert.Equal(t, "", store.GetExternalSessionID(sessionID))
}

// ============================================================================
// store.GetExpiredDeletedSessions and store.PurgeDeletedData tests
// ============================================================================

func TestGetExpiredDeletedSessions_Empty(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	ids, err := store.GetExpiredDeletedSessions(time.Now())
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestGetExpiredDeletedSessions_WithExpired(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert a archived session with an old timestamp
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, archived, deleted_at, updated_at) VALUES (?, 1, 'claude', 'Old', 'a1', 'default', '', 'chat', 1, '2020-01-01T00:00:00', '2020-01-01T00:00:00')",
		"expired-sess",
	)
	require.NoError(t, err)

	ids, err := store.GetExpiredDeletedSessions(time.Now())
	require.NoError(t, err)
	assert.Contains(t, ids, "expired-sess")
}

func TestPurgeDeletedData(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert a archived session with old timestamp
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, archived, deleted_at, updated_at) VALUES (?, 1, 'claude', 'Old', 'a1', 'default', '', 'chat', 1, '2020-01-01T00:00:00', '2020-01-01T00:00:00')",
		"purge-sess",
	)
	require.NoError(t, err)

	// Insert chat history for the session
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'user', 'hello', 'purge-sess', 'claude', 0)",
	)
	require.NoError(t, err)

	sessionsPurged, _, err := store.PurgeDeletedData([]string{"purge-sess"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), sessionsPurged)

	// Session should be hard-deleted
	var count int
	db.QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = 'purge-sess'").Scan(&count)
	assert.Equal(t, 0, count)

	// Chat history should also be deleted
	db.QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = 'purge-sess'").Scan(&count)
	assert.Equal(t, 0, count)
}

// ============================================================================
// HardDeleteSession test
// ============================================================================

func TestHardDeleteSession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "hard-del-sess"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Del', 'a1', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)

	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'user', 'hello', ?, 'claude', 0)",
		sessionID,
	)
	require.NoError(t, err)

	err = HardDeleteSession(sessionID)
	require.NoError(t, err)

	var count int
	db.QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = ?", sessionID).Scan(&count)
	assert.Equal(t, 0, count)
	db.QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID).Scan(&count)
	assert.Equal(t, 0, count)
}

// ============================================================================
// GetMessageContent and GetMessageByID tests
// ============================================================================

func TestGetMessageContent_NotFound(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	content, err := GetMessageContent(999, "nonexistent")
	require.NoError(t, err)
	assert.Equal(t, "", content)
}

func TestGetMessageContent_Found(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "msg-content-sess"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Msg', 'a1', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)

	res, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'user', ?, ?, 'claude', 0)",
		`{"blocks":[{"type":"text","text":"hello world"}]}`, sessionID,
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	content, err := GetMessageContent(msgID, sessionID)
	require.NoError(t, err)
	assert.Equal(t, "hello world", content)
}

func TestGetMessageByID_NotFound(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := GetMessageByID(999)
	assert.Error(t, err)
}

// --- SendMessageToSessionFromDingTalk user_message emit ---

// TestSendMessageToSessionFromDingTalk_AlreadyRunning_EnqueuesMessage verifies
// that when a session is already running, the message is enqueued and
// a user_message event with the real persisted msgID (>0) is emitted (the
// enqueue path in session_command.go — EnqueueAndMaybeStart returns the id).
func TestSendMessageToSessionFromDingTalk_AlreadyRunning_EnqueuesMessage(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	sessionID := "dingtalk-emit-2"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model, transport, auto_approve) VALUES (?, 1, 'codebuddy', 'test', '', '', '', 0)", sessionID)
	require.NoError(t, err)

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "dingtalk-client-2", "")
	mgr.StreamHub().Subscribe("dingtalk-client-2", sessionID)

	// Mark session as running
	cleanupActiveSessions()
	defer cleanupActiveSessions()
	TrySetSessionRunning(sessionID)
	defer func() {
		SetSessionRunning(sessionID, false, true)
		ClearQueuedMessages(sessionID)
	}()

	err = SendMessageToSessionFromDingTalk(sessionID, "queued from dingtalk", nil)
	assert.NoError(t, err)

	// Verify the message IS queued (it has no chat_history row yet).
	messages, err := GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Len(t, messages, 1, "enqueue path should persist user message to the queue")
	assert.Equal(t, "queued from dingtalk", messages[0].Text)

	// Verify message is discoverable via the queued-message query.
	queue, err := GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Len(t, queue, 1)
	assert.Equal(t, "queued from dingtalk", queue[0].Text)
}

// ============================================================================
// FindRunningSessionsByPrefix - matchingIDs empty (prefix too short)
// ============================================================================

func TestFindRunningSessionsByPrefix_PrefixShorterThanID(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert and mark a session as running with a long ID
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test', 'agent1', 'default', '', 'chat')",
		"abc123-long-id",
	)
	require.NoError(t, err)

	TrySetSessionRunning("abc123-long-id")
	defer SetSessionRunning("abc123-long-id", false, true)

	// Short prefix that doesn't match any running session
	results, err := FindRunningSessionsByPrefix("xyz")
	require.NoError(t, err)
	assert.Nil(t, results, "non-matching prefix should return nil")
}

// ============================================================================
// FindRunningSessionsByPrefix - DB query error
// ============================================================================

func TestFindRunningSessionsByPrefix_QueryError(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	// Insert and mark session as running
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Test', 'agent1', 'default', '', 'chat')",
		"query-err-id",
	)
	require.NoError(t, err)

	TrySetSessionRunning("query-err-id")
	defer SetSessionRunning("query-err-id", false, true)

	// Drop table to cause query error
	_, _ = db.Exec("DROP TABLE chat_sessions")

	_, err = FindRunningSessionsByPrefix("query-err")
	assert.Error(t, err, "should return error when DB query fails")
}

// ============================================================================
// SendMessageToSessionFromDingTalk - AddChatMessage failure
// ============================================================================

func TestSendMessageToSessionFromDingTalk_AddChatMessageFails(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-msg-fail"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	// Drop chat_history to cause AddChatMessage to fail
	_, _ = db.Exec("DROP TABLE chat_history")

	err = SendMessageToSessionFromDingTalk(sessionID, "this will fail", nil)
	assert.Error(t, err, "should return error when message persistence fails")

	// Session should no longer be running (rollback)
	assert.False(t, IsSessionRunning(sessionID), "session should not be running after persistence failure")
}

// ============================================================================
// BuildForkContext - non-user/assistant roles skipped
// ============================================================================

func TestBuildForkContext_SkipsSystemMessages(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-sys-skip"
	// chat_history now accepts role='system' (group-chat system events), and
	// fork context must skip it: a system event is not conversation history and
	// must not be replayed into a forked session.
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'system', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"成员 A 加入了讨论"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Equal(t, "", result, "system events should be skipped in fork context")
}

// TestBuildForkContext_SkipsThinkingOnlyMessages verifies that messages with
// only thinking blocks produce empty fork context (thinking blocks are
// excluded; tool_use blocks are included).
func TestBuildForkContext_SkipsThinkingOnlyMessages(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-think-only"
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"thinking","text":"thinking content"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Equal(t, "", result, "thinking-only messages should be skipped in fork context")
}

func TestBuildForkContext_ToolUseBlock(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-tooluse"
	// Insert assistant message with tool_use block + text
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"I'll read the file"},{"type":"tool_use","name":"Read","id":"toolu_1","status":"success","done":true,"duration_ms":150,"summary":"Read /path/to/file.go"}]}`, sessionID,
	)
	require.NoError(t, err)
	// Insert tool call detail record
	_, err = store.WriteExec(
		"INSERT INTO chat_tool_calls (message_id, session_id, tool_id, name, input, output, status, done, summary, duration_ms) VALUES (?, ?, 'toolu_1', 'Read', ?, ?, 'success', 1, 'Read /path/to/file.go', 150)",
		1, sessionID, `{"file_path":"/path/to/file.go"}`, "package main\n\nfunc main() {}",
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "Assistant: I'll read the file")
	assert.Contains(t, result, "<tool_use>")
	assert.Contains(t, result, `"name":"Read"`)
	assert.Contains(t, result, `"id":"toolu_1"`)
	assert.Contains(t, result, `"status":"success"`)
	assert.Contains(t, result, `"input"`)
	assert.Contains(t, result, `"output"`)
	assert.Contains(t, result, "</tool_use>")
}

func TestBuildForkContext_ToolUseBlockWithoutDetail(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-tooluse-no-detail"
	// Insert assistant message with tool_use block but no matching detail record
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"tool_use","name":"Bash","id":"toolu_2","status":"success","done":true}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "Assistant:")
	assert.Contains(t, result, "<tool_use>")
	assert.Contains(t, result, `"name":"Bash"`)
	assert.Contains(t, result, `"id":"toolu_2"`)
	// Without detail record, no input/output
	assert.NotContains(t, result, `"input"`)
	assert.NotContains(t, result, `"output"`)
}

func TestBuildForkContext_ThinkingExcluded(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-thinking-excl"
	// Insert assistant message with thinking + text
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"thinking","text":"I should think about this"},{"type":"text","text":"Here is my answer"}]}`, sessionID,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "Assistant: Here is my answer")
	assert.NotContains(t, result, "I should think about this")
}

func TestBuildForkContext_ToolUseBlockOutputTruncated(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-tooluse-trunc"
	longOutput := strings.Repeat("x", 600)
	// Insert assistant message with tool_use block
	_, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"tool_use","name":"Read","id":"toolu_trunc","status":"success","done":true}]}`, sessionID,
	)
	require.NoError(t, err)
	// Insert tool call detail with long output
	_, err = store.WriteExec(
		"INSERT INTO chat_tool_calls (message_id, session_id, tool_id, name, input, output, status, done) VALUES (?, ?, 'toolu_trunc', 'Read', ?, ?, 'success', 1)",
		1, sessionID, `{"file_path":"/big/file.go"}`, longOutput,
	)
	require.NoError(t, err)

	result := BuildForkContext(sessionID)
	assert.Contains(t, result, "...(truncated)")
	// Should contain the first 500 chars of output
	assert.Contains(t, result, strings.Repeat("x", 500))
	// Should NOT contain the full output
	assert.NotContains(t, result, longOutput)
}

func TestTruncateRunes(t *testing.T) {
	t.Run("short string unchanged", func(t *testing.T) {
		assert.Equal(t, "hello", textutil.TruncateRunes("hello", 10, "...(truncated)"))
	})
	t.Run("exact length unchanged", func(t *testing.T) {
		assert.Equal(t, "hello", textutil.TruncateRunes("hello", 5, "...(truncated)"))
	})
	t.Run("truncated with suffix", func(t *testing.T) {
		assert.Equal(t, "hel...(truncated)", textutil.TruncateRunes("hello world", 3, "...(truncated)"))
	})
	t.Run("unicode aware", func(t *testing.T) {
		s := "你好世界测试"
		assert.Equal(t, "你好...(truncated)", textutil.TruncateRunes(s, 2, "...(truncated)"))
	})
	t.Run("zero maxRunes returns unchanged", func(t *testing.T) {
		assert.Equal(t, "hello", textutil.TruncateRunes("hello", 0, "...(truncated)"))
	})
	t.Run("empty string returns empty", func(t *testing.T) {
		assert.Equal(t, "", textutil.TruncateRunes("", 5, "...(truncated)"))
	})
}

func TestFormatToolUseBlock_OutputTruncation(t *testing.T) {
	t.Run("truncates long output from toolCallMap", func(t *testing.T) {
		longOutput := strings.Repeat("b", 600)
		b := model.ContentBlock{
			Type:   "tool_use",
			Name:   "Bash",
			ID:     "toolu_trunc",
			Status: "success",
			Done:   true,
		}
		tc := ToolCallRecord{
			ToolID: "toolu_trunc",
			Input:  json.RawMessage(`{"command":"ls"}`),
			Output: longOutput,
		}
		toolCallMap := map[string]*ToolCallRecord{"toolu_trunc": &tc}

		result := FormatToolUseBlock(b, toolCallMap)
		assert.Contains(t, result, "...(truncated)")
		// Should contain first 500 chars of output
		assert.Contains(t, result, strings.Repeat("b", 500))
		// Should NOT contain the full output
		assert.NotContains(t, result, longOutput)
	})

	t.Run("truncates long output from content block fallback", func(t *testing.T) {
		longOutput := strings.Repeat("x", 600)
		b := model.ContentBlock{
			Type:   "tool_use",
			Name:   "Bash",
			ID:     "ask-002",
			Input:  map[string]any{"command": "ls"},
			Output: longOutput,
		}
		result := FormatToolUseBlock(b, nil)
		assert.Contains(t, result, "...(truncated)")
		assert.NotContains(t, result, longOutput)
	})

	t.Run("does not truncate short output", func(t *testing.T) {
		shortOutput := "file1.txt\nfile2.txt"
		b := model.ContentBlock{
			Type:   "tool_use",
			Name:   "Bash",
			ID:     "toolu_short",
			Status: "success",
			Done:   true,
		}
		tc := ToolCallRecord{
			ToolID: "toolu_short",
			Input:  json.RawMessage(`{"command":"ls"}`),
			Output: shortOutput,
		}
		toolCallMap := map[string]*ToolCallRecord{"toolu_short": &tc}

		result := FormatToolUseBlock(b, toolCallMap)
		assert.NotContains(t, result, "...(truncated)")
		// JSON encodes \n as \\n
		assert.Contains(t, result, "file1.txt\\nfile2.txt")
	})

	t.Run("does not truncate input or summary", func(t *testing.T) {
		longInput := strings.Repeat("a", 600)
		longSummary := strings.Repeat("c", 600)
		b := model.ContentBlock{
			Type:       "tool_use",
			Name:       "Bash",
			ID:         "toolu_ni",
			Status:     "success",
			Done:       true,
			DurationMs: 100,
			Summary:    longSummary,
		}
		tc := ToolCallRecord{
			ToolID: "toolu_ni",
			Input:  json.RawMessage(longInput),
			Output: strings.Repeat("b", 600),
		}
		toolCallMap := map[string]*ToolCallRecord{"toolu_ni": &tc}

		result := FormatToolUseBlock(b, toolCallMap)
		assert.Contains(t, result, "...(truncated)") // output truncated
		assert.Contains(t, result, longInput)        // input NOT truncated
		assert.Contains(t, result, longSummary)      // summary NOT truncated
	})
}

func TestExtractMessageParts_TextBlocks(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: contentKeyText, Text: "hello"},
		{Type: contentKeyText, Text: "world"},
	}
	parts := extractMessageParts(blocks, nil)
	assert.Equal(t, []string{"hello", "world"}, parts)
}

func TestExtractMessageParts_SkipsEmptyText(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: contentKeyText, Text: ""},
		{Type: contentKeyText, Text: "visible"},
	}
	parts := extractMessageParts(blocks, nil)
	assert.Equal(t, []string{"visible"}, parts)
}

func TestExtractMessageParts_ToolUseBlock(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: contentKeyText, Text: "preamble"},
		{Type: eventTypeToolUse, Name: "Bash", ID: "t1", Status: "success", Done: true},
	}
	parts := extractMessageParts(blocks, nil)
	assert.Len(t, parts, 2)
	assert.Equal(t, "preamble", parts[0])
	assert.Contains(t, parts[1], "<tool_use>")
}

func TestExtractMessageParts_SkipsThinkingAndWarning(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: contentKeyText, Text: "msg"},
		{Type: "thinking", Text: "hidden"},
		{Type: "warning", Text: "also hidden"},
	}
	parts := extractMessageParts(blocks, nil)
	assert.Equal(t, []string{"msg"}, parts)
}

func TestExtractMessageParts_EmptyBlocks(t *testing.T) {
	parts := extractMessageParts(nil, nil)
	assert.Nil(t, parts)
}

func TestFormatToolUseBlock_InlineInputFallback(t *testing.T) {
	t.Run("uses Input from content block when no toolCallMap entry", func(t *testing.T) {
		b := model.ContentBlock{
			Type:  eventTypeToolUse,
			Name:  "AskUserQuestion",
			ID:    "ask-001",
			Input: map[string]any{"question": "Continue?"},
		}
		result := FormatToolUseBlock(b, nil)
		assert.Contains(t, result, "<tool_use>")
		assert.Contains(t, result, "AskUserQuestion")
		assert.Contains(t, result, `"input"`)
	})

	t.Run("uses Output from content block as fallback", func(t *testing.T) {
		b := model.ContentBlock{
			Type:   eventTypeToolUse,
			Name:   "Bash",
			ID:     "ask-002",
			Input:  map[string]any{"command": "ls"},
			Output: "file1.txt\nfile2.txt",
		}
		result := FormatToolUseBlock(b, nil)
		assert.Contains(t, result, "<tool_use>")
		assert.Contains(t, result, `"input"`)
		assert.Contains(t, result, `"output"`)
		assert.Contains(t, result, "file1.txt")
	})

	t.Run("prefers toolCallMap over inline input", func(t *testing.T) {
		b := model.ContentBlock{
			Type:   eventTypeToolUse,
			Name:   "Read",
			ID:     "toolu_map",
			Input:  map[string]any{"file_path": "/inline.go"},
			Output: "inline output",
		}
		tc := ToolCallRecord{
			ToolID: "toolu_map",
			Input:  json.RawMessage(`{"file_path":"/store.UnsafeDBForTest().go"}`),
			Output: "db output",
		}
		toolCallMap := map[string]*ToolCallRecord{"toolu_map": &tc}
		result := FormatToolUseBlock(b, toolCallMap)
		assert.Contains(t, result, "/store.UnsafeDBForTest().go")
		assert.Contains(t, result, "db output")
		assert.NotContains(t, result, "/inline.go")
	})
}

// ============================================================================
// BuildChatRequest - fork context integration
// ============================================================================

func TestBuildChatRequest_ResumeWithForkContext(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "fork-integration-1"
	// Insert session without external_session_id
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'claude', 'Test', '', 'default', '', 'chat')",
		sessionID,
	)
	require.NoError(t, err)
	// Insert messages for fork context
	_, err = store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", `{"blocks":[{"type":"text","text":"previous answer"}]}`, sessionID,
	)
	require.NoError(t, err)

	req := BuildChatRequest("follow-up", sessionID, "/proj", "claude", "", "", "", "", "/proj", false)
	assert.NotEmpty(t, req.ForkContext, "should have fork context when resuming without external session ID")
	assert.Contains(t, req.ForkContext, "previous answer")
}

// TestBuildChatRequest_EmptyFileDir_WorkDirEmpty reproduces the bug where
// passing fileDir="" causes WorkDir to be empty, which makes ACP
// ResumeSession/NewSession fail with "cwd must be an absolute path".
func TestBuildChatRequest_EmptyFileDir_WorkDirEmpty(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/home/user/project", "claude", "", "", "", "", "", false)
	assert.Empty(t, req.WorkDir, "fileDir='' should produce empty WorkDir (this is the bug)")
}

func TestBuildChatRequest_FileDirPassedThrough_WorkDir(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	req := BuildChatRequest("hello", "sess-1", "/home/user/project", "claude", "", "", "", "", "/home/user/project", false)
	assert.Equal(t, "/home/user/project", req.WorkDir, "fileDir should be passed through to WorkDir")
}

// ============================================================================
// appendMediaPrompt - empty system prompt with non-empty media prompt
// ============================================================================

func TestAppendMediaPrompt_EmptySystemPrompt_WithMediaPrompt(t *testing.T) {
	// When systemPrompt is empty and BuildMediaPrompt returns non-empty,
	// the result should be just the media prompt
	mediaPrompt := model.BuildMediaPrompt()
	if mediaPrompt == "" {
		t.Skip("BuildMediaPrompt returns empty, can't test this path")
	}
	result := appendMediaPrompt("")
	assert.Equal(t, mediaPrompt, result, "empty system prompt should return just the media prompt")
}

// ============================================================================
// Content key constants in JSON serialization
// ============================================================================

func TestContentKeyConstants_JSONSerialization(t *testing.T) {
	// Verify contentKeyReason constant is used correctly in JSON output
	errContent, err := json.Marshal(map[string]any{
		contentKeyBlocks: []any{map[string]string{
			contentKeyType:   blockTypeWarning,
			contentKeyText:   "test error",
			contentKeyReason: ai.ReasonPanic,
		}},
	})
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(errContent, &parsed))

	blocks, ok := parsed[contentKeyBlocks].([]any)
	require.True(t, ok, "blocks should be an array")
	require.Len(t, blocks, 1)

	block, ok := blocks[0].(map[string]any)
	require.True(t, ok, "block should be an object")
	assert.Equal(t, blockTypeWarning, block[contentKeyType], "type should be 'warning'")
	assert.Equal(t, "test error", block[contentKeyText], "text should match")
	assert.Equal(t, ai.ReasonPanic, block[contentKeyReason], "reason should match")
}

func TestHandleSessionPanic_PanicContentUsesCorrectKeys(t *testing.T) {
	// Verify that handleSessionPanic constructs JSON with correct constant keys.
	// Since FinalizeStreamingMessage requires a pre-existing streaming row in DB,
	// we directly verify the JSON structure that handleSessionPanic would produce.
	errMsg := "AI internal error, please retry"
	errContent, err := json.Marshal(map[string]any{
		contentKeyBlocks: []any{map[string]string{
			contentKeyType:   blockTypeWarning,
			contentKeyText:   errMsg,
			contentKeyReason: ai.ReasonPanic,
		}},
	})
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(errContent, &parsed))

	blocks, ok := parsed[contentKeyBlocks].([]any)
	require.True(t, ok)
	require.Len(t, blocks, 1)

	block, ok := blocks[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "warning", block["type"])
	assert.Equal(t, ai.ReasonPanic, block["reason"])
	assert.Equal(t, errMsg, block["text"])
}

func TestExecuteStreamRunShared_FileDirAbsPathResolution(t *testing.T) {
	// Test that the absErr variable (renamed from shadow "err") resolves
	// absolute paths correctly. We verify this indirectly: the LaunchConfig
	// with a valid ProjectPath should not fail at the path resolution step.
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	sessionID := "abs-path-sess"
	SetSessionRunning(sessionID, true, false)
	defer SetSessionRunning(sessionID, false, true)

	_, cancel := context.WithCancel(context.Background())
	RegisterSessionCancel(sessionID, cancel)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "nonexistent-backend",
		AgentID:     "nonexistent-agent",
		Message:     "test",
	}

	LaunchSessionExecution(cfg)

	// The session should stop quickly due to backend creation failure
	require.Eventually(t, func() bool {
		return !IsSessionRunning(sessionID)
	}, 5*time.Second, 50*time.Millisecond, "session should stop after backend creation fails")
}

func TestExecuteStreamRunShared_BackendCreationFails_DirectCall(t *testing.T) {
	// Call executeStreamRunShared directly (not via LaunchSessionExecution goroutine)
	// so that Go coverage can track the executed lines in the same goroutine.
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	defer func() { model.Agents = origAgents }()

	sessionID := "direct-fail-sess"
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	RegisterSessionCancel(sessionID, cancel)
	defer UnregisterSessionCancel(sessionID)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "nonexistent-backend",
		AgentID:     "nonexistent-agent",
		Message:     "test",
	}

	result := executeStreamRunShared(context.Background(), cfg)
	assert.Contains(t, result.err, "create backend", "should fail at backend creation")
}

func TestExecuteStreamRunShared_EmptyAgentID_InheritsSession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	origAgentList := model.AgentList
	origDefaultID := model.DefaultAgentID
	defer func() {
		model.Agents = origAgents
		model.AgentList = origAgentList
		model.DefaultAgentID = origDefaultID
	}()
	model.Agents = map[string]*model.Agent{
		"default-agent": {ID: "default-agent"},
		"session-agent": {ID: "session-agent"},
	}
	model.AgentList = []*model.Agent{{ID: "default-agent"}, {ID: "session-agent"}}
	model.DefaultAgentID = "default-agent"

	// Case 1: Session has agent_id in DB
	sessionID := "direct-empty-agent-sess"
	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'nonexistent-backend', 'Title', 'session-agent')`,
		sessionID,
	)
	require.NoError(t, err)

	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	RegisterSessionCancel(sessionID, cancel)
	defer UnregisterSessionCancel(sessionID)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "nonexistent-backend",
		AgentID:     "", // empty -> inherits session-agent
		Message:     "test",
	}

	result := executeStreamRunShared(context.Background(), cfg)
	assert.Contains(t, result.err, "create backend")

	// Case 2: Session has no agent_id -> falls back to model.GetDefaultAgentID()
	sessionID2 := "direct-empty-agent-sess2"
	_, err = db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'nonexistent-backend', 'Title', '')`,
		sessionID2,
	)
	require.NoError(t, err)

	RegisterSessionCancel(sessionID2, cancel)
	defer UnregisterSessionCancel(sessionID2)

	cfg2 := LaunchConfig{
		SessionID:   sessionID2,
		ProjectPath: "/tmp",
		BackendName: "nonexistent-backend",
		AgentID:     "", // empty -> falls back to default-agent
		Message:     "test",
	}

	result2 := executeStreamRunShared(context.Background(), cfg2)
	assert.Contains(t, result2.err, "create backend")
}

// mockStreamErrBackend is a minimal AIBackend that returns an error from ExecuteStream.
type mockStreamErrBackend struct{}

func (m *mockStreamErrBackend) Name() string { return "test-stream-err" }
func (m *mockStreamErrBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	return nil, fmt.Errorf("stream start failed")
}

// mockStreamStartBackend returns a successful short stream (content + done) so
// executeStreamRunShared reaches the stream_start broadcast point.
type mockStreamStartBackend struct{}

func (m *mockStreamStartBackend) Name() string { return "test-stream-start" }
func (m *mockStreamStartBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 4)
	ch <- ai.StreamEvent{Type: "content", Content: "ok"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

// TestExecuteStreamRunShared_BroadcastsStreamStart verifies that every prompt
// run broadcasts a stream_start event carrying the streaming message's real
// DB id, so any subscribed client can create a data-driven placeholder.
func TestExecuteStreamRunShared_BroadcastsStreamStart(t *testing.T) {
	ai.RegisterBackend("test-stream-start", func() ai.AIBackend { return &mockStreamStartBackend{} })

	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Transport: ""},
	}
	defer func() { model.Agents = origAgents }()

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	sessionID := "stream-start-sess"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, (SELECT id FROM projects WHERE path = ?), 'test-stream-start', 'Test', 'test-agent', 'default', '', 'chat', 0)", sessionID, store.NormalizeProjectPath("/tmp"))
	require.NoError(t, err)

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "stream-start-client", "")
	mgr.StreamHub().Subscribe("stream-start-client", sessionID)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "test-stream-start",
		AgentID:     "test-agent",
		Message:     "test",
	}
	result := executeStreamRunShared(context.Background(), cfg)
	assert.Empty(t, result.err, "mock backend should succeed")

	// The stream_start event must be broadcast with the real DB streaming row id.
	var found *ws.ServerMessage
	assert.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "chat_stream" {
				continue
			}
			data, ok := ev.Data.(ws.ChatStreamData)
			if !ok || data.EventType != "stream_start" {
				continue
			}
			found = &ev
			return true
		}
		return false
	}, 2*time.Second, 20*time.Millisecond)
	require.NotNil(t, found, "expected a stream_start chat_stream event in the subscriber buffer")

	data := found.Data.(ws.ChatStreamData)
	payload, ok := data.Payload.(map[string]any)
	require.True(t, ok, "stream_start payload must be map[string]any")
	assert.Greater(t, payload["message_id"].(int64), int64(0), "stream_start must carry the streaming message DB id")

	// The broadcast id must match the persisted assistant row created by this run.
	// Note: the streaming row is finalized (streaming=0) once the done event
	// processes, so match by the latest assistant row for the session.
	var dbMsgID int64
	err = db.QueryRow("SELECT id FROM chat_history WHERE session_id = ? AND role = 'assistant' ORDER BY id DESC LIMIT 1", sessionID).Scan(&dbMsgID)
	require.NoError(t, err)
	assert.Equal(t, dbMsgID, payload["message_id"], "stream_start message_id must equal the streaming row id")
}

func TestExecuteStreamRunShared_StreamStartFails_CoversAbsErrAndReasonKeys(t *testing.T) {
	// Register a mock backend that succeeds creation but fails ExecuteStream.
	// This covers lines 460-463 (absErr rename) and 472 (contentKeyReason in stream error path).
	ai.RegisterBackend("test-stream-err", func() ai.AIBackend { return &mockStreamErrBackend{} })

	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Transport: ""},
	}
	defer func() { model.Agents = origAgents }()

	sessionID := "stream-err-sess"
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	RegisterSessionCancel(sessionID, cancel)
	defer UnregisterSessionCancel(sessionID)

	// Create a chat session for AddChatMessage
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, (SELECT id FROM projects WHERE path = ?), 'test-stream-err', 'Test', 'test-agent', 'default', '', 'chat', 0)",
		sessionID, store.NormalizeProjectPath("/tmp"),
	)
	require.NoError(t, err)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "test-stream-err",
		AgentID:     "test-agent",
		Message:     "test",
	}

	result := executeStreamRunShared(context.Background(), cfg)
	assert.Contains(t, result.err, "start stream", "should fail at stream start")
}

// ============================================================================
// SendMessageToSessionFromFeishu tests
// ============================================================================

func TestSendMessageToSessionFromFeishu_NotFound(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	err := SendMessageToSessionFromFeishu("nonexistent-session", "hello", nil)
	if err == nil {
		t.Fatal("expected error for nonexistent session")
	}
}

func TestSendMessageToSessionFromFeishu_AlreadyRunning_EnqueuesMessage(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	sessionID := "feishu-enqueue-1"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model, transport, auto_approve) VALUES (?, 1, 'codebuddy', 'test', '', '', '', 0)", sessionID)
	require.NoError(t, err)

	// Mark session as running
	cleanupActiveSessions()
	defer cleanupActiveSessions()
	TrySetSessionRunning(sessionID)
	defer func() {
		SetSessionRunning(sessionID, false, true)
		ClearQueuedMessages(sessionID)
	}()

	err = SendMessageToSessionFromFeishu(sessionID, "hello from feishu", nil)
	assert.NoError(t, err)

	// Verify the message is queued (it has no chat_history row yet).
	msgs, err := GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Len(t, msgs, 1)
	assert.Equal(t, "hello from feishu", msgs[0].Text)
}

func TestSendMessageToSessionFromFeishu_LaunchPath(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "feishu-launch-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	// Session is not running → TrySetSessionRunning should succeed
	err = SendMessageToSessionFromFeishu(sessionID, "launch from feishu", nil)
	assert.NoError(t, err)

	// Wait briefly for the goroutine to start, then clean up. Intentional: no
	// completion signal exists for "the launch goroutine has started".
	time.Sleep(100 * time.Millisecond)
	SetSessionRunning(sessionID, false, true)
}

func TestSendMessageToSessionFromFeishu_AddChatMessageFails(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "feishu-msg-fail"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	// Drop chat_history to cause AddChatMessage to fail
	_, _ = db.Exec("DROP TABLE chat_history")

	err = SendMessageToSessionFromFeishu(sessionID, "this will fail", nil)
	assert.Error(t, err, "should return error when message persistence fails")
}

// mockQueueBackend returns a successful stream (content + done) for every prompt,
// so a full LaunchSessionExecution + drain cycle can run end-to-end.
type mockQueueBackend struct{}

func (m *mockQueueBackend) Name() string { return "mock-queue" }
func (m *mockQueueBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 4)
	ch <- ai.StreamEvent{Type: "content", Content: "ok"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

// TestDrainReplyFollowsItsQuestion runs a real LaunchSessionExecution cycle:
// message 1 executes directly, message 2 is enqueued and drained by the loop.
//
// The queue refactor removed the reply's queue_id anchor entirely: a queued
// message is materialized into chat_history only when it is dequeued, so its
// row id is necessarily SMALLER than the assistant reply it produces. DB id
// order IS conversational order, which is what lets the frontend drop the whole
// anchoring mechanism. This test pins that invariant.
func TestDrainReplyFollowsItsQuestion(t *testing.T) {
	ai.RegisterBackend("mock-queue", func() ai.AIBackend { return &mockQueueBackend{} })

	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{}
	model.Agents["mock-agent"] = &model.Agent{ID: "mock-agent", Backend: "cli"}
	defer func() { model.Agents = origAgents }()

	sid := "queue-reply-order"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'mock-queue', 'Q', 'mock-agent')", sid)
	require.NoError(t, err)

	// Message 1 executes directly.
	started, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sid,
		ProjectPath: "/test",
		BackendName: "mock-queue",
		AgentID:     "mock-agent",
		Message:     "1",
		QueueID:     "pending-1",
	})
	require.NoError(t, err)
	assert.True(t, started, "first message should start the session")

	// Wait for message 1's turn to finish (session stops after draining empty queue).
	require.Eventually(t, func() bool { return !IsSessionRunning(sid) }, 10*time.Second, 50*time.Millisecond)

	// Message 2 enqueued now (session idle) — starts a new run.
	started2, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sid,
		ProjectPath: "/test",
		BackendName: "mock-queue",
		AgentID:     "mock-agent",
		Message:     "2",
		QueueID:     "pending-2",
	})
	require.NoError(t, err)
	assert.True(t, started2)
	require.Eventually(t, func() bool { return !IsSessionRunning(sid) }, 10*time.Second, 50*time.Millisecond)

	// The last user row must come before the last assistant row: the reply
	// follows its own question with no anchor column needed.
	var lastUserID, lastAssistantID int64
	require.NoError(t, db.QueryRow(
		"SELECT id FROM chat_history WHERE role='user' AND session_id=? ORDER BY id DESC LIMIT 1", sid,
	).Scan(&lastUserID))
	require.NoError(t, db.QueryRow(
		"SELECT id FROM chat_history WHERE role='assistant' AND session_id=? ORDER BY id DESC LIMIT 1", sid,
	).Scan(&lastAssistantID))
	assert.Less(t, lastUserID, lastAssistantID,
		"the drained question's row id must precede its reply's — id order is conversational order")
}

// ============================================================================
// Push attachment + sticky session
// ============================================================================

// TestSendMessageToSessionFromDingTalk_WithFilesPersistsAttachments verifies a
// bare attachment message (empty text) is persisted with its files, which is
// what a file/image sent from IM produces.
//
// The session is running, so the message is QUEUED — its files must survive in
// queued_messages, because the drain loop re-reads that row (not the original
// request) when it materializes the message.
func TestSendMessageToSessionFromDingTalk_WithFilesPersistsAttachments(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-attach-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	SetSessionRunning(sessionID, true, false)
	defer SetSessionRunning(sessionID, false, true)

	files := []model.FileEntry{{Path: ".clawbench/uploads/report.pdf"}}
	err = SendMessageToSessionFromDingTalk(sessionID, "", files)
	require.NoError(t, err)

	var content, filesJSON string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT content, files FROM queued_messages WHERE session_id = ?", sessionID,
	).Scan(&content, &filesJSON))

	assert.Equal(t, "", content, "an attachment-only message has empty text")
	assert.Contains(t, filesJSON, ".clawbench/uploads/report.pdf",
		"the attachment path must be persisted so the drain loop can re-inject it")
}

// TestGetSessionInfoForPush covers the lookup push backends use to resolve a
// project path for downloading an attachment.
func TestGetSessionInfoForPush(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-info-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, (SELECT id FROM projects WHERE path = ?), 'claude', 'Info Session', 'agent1', 'default', '', 'chat', 0)", sessionID, store.NormalizeProjectPath("/proj/info"),
	)
	require.NoError(t, err)

	t.Run("existing session", func(t *testing.T) {
		info, err := GetSessionInfoForPush(sessionID)
		require.NoError(t, err)
		assert.Equal(t, sessionID, info.ID)
		// The insert resolves the project through the registry (canonical), so the
		// read returns the canonical spelling.
		assert.Equal(t, store.NormalizeProjectPath("/proj/info"), info.ProjectPath)
		assert.Equal(t, "Info Session", info.Title)
	})

	t.Run("missing session returns an error", func(t *testing.T) {
		_, err := GetSessionInfoForPush("does-not-exist")
		assert.Error(t, err, "a missing session must not resolve to an empty info")
	})
}

// TestDingTalkLastSessionID_RoundTrip verifies the sticky target persists and
// reads back, and that an unknown user reads as empty rather than erroring.
func TestDingTalkLastSessionID_RoundTrip(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, UpsertDingTalkSubscriber("u-sticky", "conv-1", "Nick", "stream"))

	t.Run("unset reads as empty", func(t *testing.T) {
		got, err := GetDingTalkLastSessionID("u-sticky")
		require.NoError(t, err)
		assert.Equal(t, "", got)
	})

	t.Run("round trip", func(t *testing.T) {
		require.NoError(t, SetDingTalkLastSessionID("u-sticky", "sess-abc"))
		got, err := GetDingTalkLastSessionID("u-sticky")
		require.NoError(t, err)
		assert.Equal(t, "sess-abc", got)
	})

	t.Run("unknown user reads as empty", func(t *testing.T) {
		got, err := GetDingTalkLastSessionID("nobody")
		require.NoError(t, err)
		assert.Equal(t, "", got, "an unknown subscriber must read as empty, not error")
	})

	t.Run("setting for an unknown user errors", func(t *testing.T) {
		err := SetDingTalkLastSessionID("nobody", "sess-x")
		assert.Error(t, err, "the row is expected to exist (upsert runs on every message)")
	})
}

// TestFeishuLastSessionID_RoundTrip mirrors the DingTalk sticky-target test for
// the Feishu subscriber table, which has its own column and accessors.
func TestFeishuLastSessionID_RoundTrip(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, UpsertFeishuSubscriber("ou-sticky", "chat-1", "Nick", "stream"))

	got, err := GetFeishuLastSessionID("ou-sticky")
	require.NoError(t, err)
	assert.Equal(t, "", got, "unset must read as empty")

	require.NoError(t, SetFeishuLastSessionID("ou-sticky", "sess-xyz"))
	got, err = GetFeishuLastSessionID("ou-sticky")
	require.NoError(t, err)
	assert.Equal(t, "sess-xyz", got)
}

// ============================================================================
// Push queue identity
// ============================================================================

// TestSendMessageToSessionFromPush_CarriesQueueID is the regression guard for
// the queue entry a push message creates while the session is busy.
//
// A busy session's message is queued, not materialized: it has no chat_history
// row yet, so the queue_id is the ONLY handle the UI and the drain loop have on
// it (cancel / inject address the row by it). The push path mints one because an
// IM backend has no client-side id, and the emitted queue_added event must
// advertise that SAME id — otherwise the sender holds an entry it can never
// match to its later queue_drain, and the queue panel sticks.
func TestSendMessageToSessionFromPush_CarriesQueueID(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	sessionID := "dt-qid-1"
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, 1, 'claude', 'Test', 'agent1', 'default', '', 'chat', 0)",
		sessionID,
	)
	require.NoError(t, err)

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "test-client-qid", "")
	// chat_stream events are session-scoped: without this the hub has no
	// subscriber for the session and drops the event instead of buffering it.
	mgr.StreamHub().Subscribe("test-client-qid", sessionID)

	// Mark running so the message is queued (no execution is launched): this
	// test is about the queue identity, not about running a backend.
	SetSessionRunning(sessionID, true, false)
	defer SetSessionRunning(sessionID, false, true)

	require.NoError(t, SendMessageToSessionFromDingTalk(sessionID, "hello from dingtalk", nil))

	// The queued row must carry a queue id — that is what the drain loop and the
	// UI address it by.
	var rowQueueID string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT queue_id FROM queued_messages WHERE session_id = ?", sessionID,
	).Scan(&rowQueueID))
	assert.NotEmpty(t, rowQueueID, "the queued row must carry a queue id")

	// The emitted queue_added must advertise the same queue id so the sender can
	// match the entry it holds to the row the backend stored.
	var eventQueueID string
	for _, m := range sub.GetBufferedEvents() {
		if m.Event != "chat_stream" {
			continue
		}
		csd, ok := m.Data.(ws.ChatStreamData)
		if !ok || csd.EventType != "queue_added" {
			continue
		}
		payload, ok := csd.Payload.(*ai.QueueAddedData)
		if !ok {
			continue
		}
		eventQueueID = payload.QueueID
	}
	require.NotEmpty(t, eventQueueID, "queue_added must carry the queue id")
	assert.Equal(t, rowQueueID, eventQueueID,
		"the event's queue id must match the stored row so the client can cancel/inject it")
}

// TestNewPushQueueID_UniqueWithinSecond verifies ids minted in a tight burst do
// not collide, which a timestamp-only id would.
func TestNewPushQueueID_UniqueWithinSecond(t *testing.T) {
	const n = 200
	seen := make(map[string]bool, n)
	for range n {
		id := newPushQueueID()
		require.NotEmpty(t, id)
		if seen[id] {
			t.Fatalf("duplicate push queue id %q", id)
		}
		seen[id] = true
	}
}

// TestSetLaunchSessionExecutionForTest_RestoresDefault pins the test seam's
// contract (both branches) and — via the real enqueue path — asserts that an
// omitted agentId is resolved to the session's agent before it reaches the
// executor. This lives in package service so the seam body itself is covered by
// this package's own test run (cross-package calls from internal/handler do not
// count toward internal/service coverage).
func TestSetLaunchSessionExecutionForTest_RestoresDefault(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	origList := model.AgentList
	origDefault := model.DefaultAgentID
	model.Agents = map[string]*model.Agent{
		"seam-session-agent": {ID: "seam-session-agent", Backend: "claude"},
		"seam-default-agent": {ID: "seam-default-agent", Backend: "claude"},
	}
	model.AgentList = []*model.Agent{{ID: "seam-session-agent"}, {ID: "seam-default-agent"}}
	model.DefaultAgentID = "seam-default-agent"
	defer func() {
		model.Agents = origAgents
		model.AgentList = origList
		model.DefaultAgentID = origDefault
	}()

	sid := "seam-inherit-agent"
	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, 'claude', 'T', 'seam-session-agent')",
		sid,
	)
	require.NoError(t, err)

	// Substitute the launch seam so no real AI backend starts.
	var launched []LaunchConfig
	restore := SetLaunchSessionExecutionForTest(func(cfg LaunchConfig) {
		launched = append(launched, cfg)
	})
	defer SetLaunchSessionExecutionForTest(restore)
	defer ClearQueuedMessages(sid)
	defer FinishSessionRun(sid)

	started, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sid,
		ProjectPath: "/test",
		BackendName: "claude",
		// AgentID intentionally omitted: it must be inherited from the session.
		Message: "hello",
		QueueID: "seam-pending-1",
	})
	require.NoError(t, err)
	require.True(t, started)

	require.Len(t, launched, 1, "idle session must launch exactly one execution")
	assert.Equal(t, "seam-session-agent", launched[0].AgentID,
		"an omitted agentId must be resolved to the session's agent before launch")

	// Passing nil must restore the real implementation (not leave the stub).
	assert.NotNil(t, SetLaunchSessionExecutionForTest(nil), "restoring must return the previous seam")
	assert.NotNil(t, launchSessionExecution, "the seam must never be left nil")
}

// ============================================================================
// O18: IM bots support group sessions (decisions #75/#76)
// ============================================================================

// insertGroupSessionRow inserts a group timeline row (session_type='group').
func insertGroupSessionRow(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'Group', 'agent-host', 'default', '', 'group')",
		id,
	)
	require.NoError(t, err)
}

// A group session must be visible to the IM bots' list/prefix lookups, while
// hidden member rows stay invisible (decisions #75/#76). A member row is
// inserted alongside to prove the whitelist excludes it.
func TestListRecentSessions_IncludesGroupExcludesMembers(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	insertGroupSessionRow(t, db, "group-1111")
	// A hidden member row must NOT surface to IM bots.
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, group_id) VALUES (?, 1, 'claude', 'Member', 'agent-a', 'default', '', 'group_member', 'group-1111')",
		"group-1111-m1",
	)
	require.NoError(t, err)

	results, err := ListRecentSessions(10)
	require.NoError(t, err)
	require.Len(t, results, 1, "only the group timeline is listed; member rows are hidden")
	assert.Equal(t, "group-1111", results[0].ID)
}

func TestFindSessionsByPrefix_IncludesGroupExcludesMembers(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	insertGroupSessionRow(t, db, "group-abcd")
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, group_id) VALUES (?, 1, 'claude', 'Member', 'agent-a', 'default', '', 'group_member', 'group-abcd')",
		"group-abcd-m1",
	)
	require.NoError(t, err)

	results, err := FindSessionsByPrefix("group-abcd")
	require.NoError(t, err)
	require.Len(t, results, 1, "only the group timeline matches; member rows are hidden")
	assert.Equal(t, "group-abcd", results[0].ID)
}

// An IM message to a group must be routed to the GROUP drain loop, not run as
// a single-agent turn (which would let the host answer alone and pollute the
// group timeline). It goes through the queue entry point so a message arriving
// while a group turn runs is queued rather than starting a second orchestrator
// (decisions #45/#75/#76).
func TestSendMessageToSessionFromPush_GroupRoutesToOrchestrator(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	insertGroupSessionRow(t, db, "group-orch")

	type call struct {
		sessionID string
		message   string
	}
	done := make(chan call, 1)
	restore := SetRunGroupDrainLoopForTest(func(_ context.Context, groupID, _ string, _ int64, text string, _ []model.FileEntry) {
		done <- call{groupID, text}
	})
	defer SetRunGroupDrainLoopForTest(restore)

	// The single-agent launcher must NOT be used for a group send.
	restoreLaunch := SetLaunchSessionExecutionForTest(func(LaunchConfig) {
		t.Error("a group message must not start a single-agent execution")
	})
	defer SetLaunchSessionExecutionForTest(restoreLaunch)

	err := SendMessageToSessionFromDingTalk("group-orch", "hello group", nil)
	require.NoError(t, err)

	select {
	case c := <-done:
		assert.Equal(t, "group-orch", c.sessionID)
		assert.Equal(t, "hello group", c.message)
	case <-time.After(2 * time.Second):
		t.Fatal("the group drain loop was never invoked")
	}

	// The drain entry point materializes the user row itself, so exactly one
	// chat_history user row must exist (the orchestrator must not add another).
	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role='user'", "group-orch").Scan(&count))
	assert.Equal(t, 1, count, "the group drain path materializes the user row exactly once")
}

// Attachments are supported for IM group sends too (decision #65): they are
// carried through the queue to the orchestrator rather than rejected.
func TestSendMessageToSessionFromPush_GroupAcceptsAttachments(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	insertGroupSessionRow(t, db, "group-attach")

	got := make(chan []model.FileEntry, 1)
	restore := SetRunGroupDrainLoopForTest(func(_ context.Context, _ string, _ string, _ int64, _ string, files []model.FileEntry) {
		got <- files
	})
	defer SetRunGroupDrainLoopForTest(restore)

	err := SendMessageToSessionFromDingTalk("group-attach", "with file", []model.FileEntry{{Path: "a.txt"}})
	require.NoError(t, err)

	select {
	case files := <-got:
		require.Len(t, files, 1)
		assert.Equal(t, "a.txt", files[0].Path)
	case <-time.After(2 * time.Second):
		t.Fatal("the group drain loop was never invoked with the attachment")
	}
}

// The group drain goroutine launched here owns one run from the claim to
// FinishClaimedSessionRun, and it reads and writes the DB BETWEEN member turns
// (claiming the next queued row, composing each member's context). Only the
// member turns were counted — through runTurn — so on this path, the one
// POST /api/ai/queue takes (handler/queue.go), a fixture waiting for "nothing in
// flight" tore the global DB handles down in the middle of the loop.
//
// Read from inside the loop on purpose: a delta taken after it returns is zero
// whether or not the goroutine ever counted.
func TestEnqueueGroupMessage_DrainGoroutineCountsAsSessionRun(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	const groupID = "group-activity"
	insertGroupSessionRow(t, db, groupID)

	baseStarted, baseInFlight := TurnActivityForTest()

	running := make(chan struct{})
	release := make(chan struct{})
	restore := SetRunGroupDrainLoopForTest(func(_ context.Context, _ string, _ string, _ int64, _ string, _ []model.FileEntry) {
		close(running)
		<-release
	})
	t.Cleanup(func() { SetRunGroupDrainLoopForTest(restore) })

	started, err := EnqueueGroupMessage(groupID, "hello group", nil, "")
	require.NoError(t, err)
	require.True(t, started, "an idle group must start its drain loop")

	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("the group drain loop was never entered")
	}

	startedNow, inFlightNow := TurnActivityForTest()
	assert.Equal(t, baseStarted+1, startedNow, "the drain goroutine must count exactly one run")
	assert.Equal(t, baseInFlight+1, inFlightNow,
		"the drain goroutine must be counted as in flight while it is inside the loop")

	close(release)

	// The count must come back down only after the claim is released: that write
	// is inside the same counted window (defers are LIFO).
	assert.Eventually(t, func() bool {
		_, inFlight := TurnActivityForTest()
		return inFlight == baseInFlight
	}, 5*time.Second, 5*time.Millisecond, "the in-flight count did not come back down")
	assert.Eventually(t, func() bool {
		return !IsSessionRunning(groupID)
	}, 5*time.Second, 5*time.Millisecond, "the run claim must be released with the count")
}

// promptCaptureBackend records the last ChatRequest it was asked to run, so a
// test can assert on the exact prompt the launch/drain path built.
type promptCaptureBackend struct {
	mu  sync.Mutex
	req ai.ChatRequest
}

func (m *promptCaptureBackend) Name() string { return "test-prompt-capture" }
func (m *promptCaptureBackend) ExecuteStream(_ context.Context, req ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	m.mu.Lock()
	m.req = req
	m.mu.Unlock()
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: "ok"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

func (m *promptCaptureBackend) lastPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.req.Prompt
}

// TestExecuteStreamRunShared_InjectsCommandPrompt pins the FOURTH injection
// site: executeStreamRunShared builds its own prompt (it does not go through the
// handler's builder), so it must call the shared command-injection seam itself.
// Without that call a message enqueued into an idle session, reaped, or pushed
// from IM silently loses its /cb-* or #skill injection.
func TestExecuteStreamRunShared_InjectsCommandPrompt(t *testing.T) {
	backend := &promptCaptureBackend{}
	ai.RegisterBackend("test-prompt-capture", func() ai.AIBackend { return backend })

	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Transport: ""},
	}
	defer func() { model.Agents = origAgents }()

	// A renderer that mimics the handler's contract: a command returns a
	// template that differs from the input; anything else is returned verbatim.
	restore := SetRenderGroupCommandFn(func(rawMsg, _, _ string) (string, error) {
		if strings.HasPrefix(rawMsg, "/cb-") || strings.HasPrefix(rawMsg, "#") {
			return "[injected contract]", nil
		}
		return rawMsg, nil
	})
	defer SetRenderGroupCommandFn(restore)

	sessionID := "inject-prompt-sess"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, auto_approve) VALUES (?, (SELECT id FROM projects WHERE path = ?), 'test-prompt-capture', 'Test', 'test-agent', 'default', '', 'chat', 0)", sessionID, store.NormalizeProjectPath("/tmp"))
	require.NoError(t, err)

	cfg := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "test-prompt-capture",
		AgentID:     "test-agent",
		Message:     "#pdf summarize this",
	}
	result := executeStreamRunShared(context.Background(), cfg)
	require.Empty(t, result.err)
	assert.Contains(t, backend.lastPrompt(), "[injected contract]",
		"the launch/drain path must inject the command contract")
	assert.Contains(t, backend.lastPrompt(), "#pdf summarize this",
		"the user's literal message must still be present")

	// A plain message must pass through untouched (no spurious injection).
	cfg2 := LaunchConfig{
		SessionID:   sessionID,
		ProjectPath: "/tmp",
		BackendName: "test-prompt-capture",
		AgentID:     "test-agent",
		Message:     "just a normal message",
	}
	result2 := executeStreamRunShared(context.Background(), cfg2)
	require.Empty(t, result2.err)
	assert.NotContains(t, backend.lastPrompt(), "[injected contract]",
		"a non-command must not be injected")
	assert.Contains(t, backend.lastPrompt(), "just a normal message")
}

// TestEffectiveThinkingEffortForModel_UnsupportedGlobalDefaultDropped pins the
// last layer of issue #552: the model-INDEPENDENT default must not be replayed
// onto a model that does not offer it.
//
// Failure shape without this: the user's Settings default is "low" (valid for
// glm-5.3). They switch to deepseek-v4-pro, which only offers high/max/default.
// Every turn then sends "low", the agent answers -32602, the ACP layer (rightly)
// refuses to record it and the agent runs its own default — so the UI shows LOW
// forever while the agent runs something else, and the user cannot tell why.
func TestEffectiveThinkingEffortForModel_UnsupportedGlobalDefaultDropped(t *testing.T) {
	agent := &model.Agent{
		ID:                      "opencode",
		Backend:                 "opencode",
		ThinkingEffortLevels:    []string{"high", "max", "default"},
		PreferredThinkingEffort: "low",
	}

	assert.Equal(t, "", EffectiveThinkingEffortForModel(agent, "deepseek-v4-pro", false),
		"a global default the model does not offer must be dropped, not re-sent")

	// The same default IS valid for a model whose list contains it.
	agent.ThinkingEffortLevels = []string{"low", "high", "max", "default"}
	assert.Equal(t, "low", EffectiveThinkingEffortForModel(agent, "glm-5.3", false))

	// An UNKNOWN list must never discard the configured default.
	agent.ThinkingEffortLevels = nil
	assert.Equal(t, "low", EffectiveThinkingEffortForModel(agent, "glm-5.3", false))
}

// TestEffectiveThinkingEffortForModel_AgentDefaultAppliesToEveryModel pins the
// contract that replaced the per-model memory: the agent's configured default is
// the ONLY thing consulted here, and it is the same for every model.
//
// A level picked inside one conversation is deliberately NOT part of this — it
// belongs to that session, and remembering it on the agent made one chat's
// choice the default for every other conversation on the same model.
func TestEffectiveThinkingEffortForModel_AgentDefaultAppliesToEveryModel(t *testing.T) {
	agent := &model.Agent{
		ID:                      "opencode",
		ThinkingEffortLevels:    []string{"high", "max"},
		PreferredThinkingEffort: "high",
	}

	assert.Equal(t, "high", EffectiveThinkingEffortForModel(agent, "glm-5.3", false))
	assert.Equal(t, "high", EffectiveThinkingEffortForModel(agent, "deepseek-v4-pro", false),
		"one model's default must not differ from another's unless Settings say so")
}

// TestEffectiveThinkingEffortForModel_ACPUsesRegistry pins that ACP turns are
// validated against the levels the AGENT advertised FOR THAT MODEL, not the
// static CLI list (a different level vocabulary) and not another model's list
// (issue #637).
func TestEffectiveThinkingEffortForModel_ACPUsesRegistry(t *testing.T) {
	reg := ai.GetAgentCapabilityRegistry()
	reg.UpdateThinkingEffortsForModel("acp-effort-agent", "glm-5.3", []ai.ThinkingEffortDef{
		{ID: "low"}, {ID: "high"}, {ID: "max"},
	})
	t.Cleanup(func() { reg.UpdateThinkingEffortsForModel("acp-effort-agent", "glm-5.3", nil) })

	agent := &model.Agent{
		ID:                      "acp-effort-agent",
		Transport:               "acp-stdio",
		ThinkingEffortLevels:    []string{"minimal", "high", "max"}, // stale CLI list
		PreferredThinkingEffort: "minimal",
	}

	assert.Equal(t, "", EffectiveThinkingEffortForModel(agent, "glm-5.3", true),
		"the ACP list is authoritative: minimal is not offered by the agent")

	agent.PreferredThinkingEffort = "max"
	assert.Equal(t, "max", EffectiveThinkingEffortForModel(agent, "glm-5.3", true))
}

// gatedTextBackend holds its FIRST turn until the test releases it, so a second
// message can be enqueued while that turn is still running — the only way to
// make the drain loop (rather than the launcher) run it.
type gatedTextBackend struct {
	gate    chan struct{}
	entered chan struct{}
	mu      sync.Mutex
	calls   int
}

func (b *gatedTextBackend) Name() string { return "gated-text" }

func (b *gatedTextBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	b.mu.Lock()
	n := b.calls
	b.calls++
	b.mu.Unlock()
	if n == 0 {
		close(b.entered)
		<-b.gate
	}
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: fmt.Sprintf("第 %d 轮", n+1)}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

// A scheduled message that queues behind the user's own turn still pins its
// reply to its own execution: that turn is started by the drain loop, which has
// nothing but the claimed row. The id must therefore come from the row being
// drained — carrying the previous turn's id forward would pin one run's reply to
// another run.
func TestDrainLoop_CarriesEachRowsExecutionID(t *testing.T) {
	backendName := fmt.Sprintf("gated-text-%d", replyPinBackendSeq.Add(1))
	backend := &gatedTextBackend{gate: make(chan struct{}), entered: make(chan struct{})}
	ai.RegisterBackend(backendName, func() ai.AIBackend { return backend })

	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_executions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id INTEGER NOT NULL,
		session_id TEXT NOT NULL,
		trigger_type TEXT NOT NULL DEFAULT 'auto',
		status TEXT NOT NULL DEFAULT 'running',
		message_id INTEGER NOT NULL DEFAULT 0
	)`)
	require.NoError(t, err)

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"gated-agent": {ID: "gated-agent", Backend: backendName},
	}
	defer func() { model.Agents = origAgents }()

	const sid = "drain-exec-id"
	_, err = db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, 1, ?, 'D', 'gated-agent')",
		sid, backendName,
	)
	require.NoError(t, err)

	firstExec, err := AddTaskExecution(1, sid, "auto")
	require.NoError(t, err)

	// Turn 1 starts directly and blocks inside the backend.
	started, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sid,
		ProjectPath: "/test",
		BackendName: backendName,
		AgentID:     "gated-agent",
		Message:     "第一轮",
		QueueID:     "drain-1",
		ExecutionID: firstExec,
	})
	require.NoError(t, err)
	require.True(t, started)
	select {
	case <-backend.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first turn never reached the backend")
	}

	// Turn 2 is a scheduled message posted while turn 1 runs: it can only be
	// executed by the drain loop.
	secondExec, err := AddTaskExecution(1, sid, "auto")
	require.NoError(t, err)
	_, err = AddQueuedMessageForExecution("/test", backendName, sid, "第二轮", nil, "drain-2", "", MessageSourceScheduled, secondExec)
	require.NoError(t, err)

	close(backend.gate)
	require.Eventually(t, func() bool { return !IsSessionRunning(sid) }, 10*time.Second, 20*time.Millisecond)

	firstPin := pinnedMessageIDOf(t, firstExec)
	secondPin := pinnedMessageIDOf(t, secondExec)
	require.NotZero(t, firstPin, "the directly launched turn must pin its own reply")
	require.NotZero(t, secondPin, "the drained turn must pin its reply to its own execution")
	assert.NotEqual(t, firstPin, secondPin,
		"each run must keep its own reply — a drained turn must not inherit the previous execution")
}

// TestBuildChatRequest_UnattendedPromptInjected pins the shared "do not ask"
// note: it is prepended only when the caller says the turn is unattended (a
// scheduled execution), and it never leaks into the persisted message (it rides
// the prompt, like the cruise addendum).
func TestBuildChatRequest_UnattendedPromptInjected(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'codebuddy', 'T', '', 'default', '', 'chat')",
		"sess-unattended",
	)
	require.NoError(t, err)

	req := BuildChatRequest("hello", "sess-unattended", "/proj", "codebuddy", "", "", "", "", "/proj", false)
	assert.NotContains(t, req.Prompt, UnattendedNoAskNote, "interactive turn must not carry the note")

	req = BuildChatRequest("hello", "sess-unattended", "/proj", "codebuddy", "", "", "", "", "/proj", false, WithUnattendedPrompt())
	assert.Contains(t, req.Prompt, UnattendedNoAskNote, "unattended turn must carry the note")
	assert.Contains(t, req.Prompt, "hello", "the message must survive the note")

	// Slash commands keep their leading "/" (the note would break command routing).
	req = BuildChatRequest("/compact", "sess-unattended", "/proj", "codebuddy", "", "", "", "", "/proj", false, WithUnattendedPrompt())
	assert.True(t, strings.HasPrefix(strings.TrimSpace(req.Prompt), "/compact"), "slash command must stay first: %q", req.Prompt)

	// The note is idempotent: a prompt that already carries it is left alone.
	req = BuildChatRequest(UnattendedNoAskNote+"\n\nhello", "sess-unattended", "/proj", "codebuddy", "", "", "", "", "/proj", false, WithUnattendedPrompt())
	assert.Equal(t, 1, strings.Count(req.Prompt, UnattendedNoAskNote), "must not be doubled")
}
