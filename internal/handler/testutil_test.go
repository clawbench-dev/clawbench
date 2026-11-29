package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/platform/source"
	"clawbench/internal/service"

	_ "modernc.org/sqlite"
)

// testEnv holds test environment state for setup/teardown.
type testEnv struct {
	ProjectDir      string
	WatchDir        string
	OrigToken       string
	OrigCookieToken string
	OrigRootPaths   []string
	OrigDB          *sql.DB
}

// setupTestEnv creates a temporary project directory, initializes an in-memory DB,
// and saves/restores global state. Returns env and teardown function.
func setupTestEnv(t *testing.T) (*testEnv, func()) {
	t.Helper()

	// Create temp directories — project must be under WatchDir to match production.
	//
	// watchDir is CANONICALIZED (symlinks resolved): the projects registry stores
	// canonical paths, and handlers now compare the cookie path against them, so
	// a raw t.TempDir() path would differ on macOS (/var is a symlink to
	// /private/var) and every ownership/path assertion would fail. Canonicalizing
	// the root once makes every path derived from it canonical too.
	watchDir := canonPath(t.TempDir())
	projectDir := filepath.Join(watchDir, "project")
	_ = os.MkdirAll(projectDir, 0o755)

	// Save original globals
	origToken := model.SessionToken
	origCookieToken := model.CookieToken
	origRootPaths := model.RootPaths
	origAgents := model.Agents
	origAgentList := model.AgentList
	origDefaultAgentID := model.DefaultAgentID
	origProbe := probeNpmPackage
	origSources := installSourceCandidates

	// Deterministic install-source selection: the test machine's ~/.npmrc must
	// not decide what an install command looks like. Tests that exercise
	// selection override these with withInstallSources/stubNpmProbe.
	installSourceCandidates = func() []source.Candidate {
		return []source.Candidate{{Name: "region-mirror", Base: source.NpmMirrorBase}}
	}
	probeNpmPackage = func(context.Context, string, string) error { return nil }

	// Set test globals
	model.SessionToken = ""
	model.CookieToken = ""
	model.RootPaths = []string{watchDir}

	// Init in-memory SQLite
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	_, _ = db.Exec("PRAGMA journal_mode=WAL")
	_, _ = db.Exec("PRAGMA busy_timeout=5000")

	// Create tables
	_, err = db.Exec(store.ProjectsDDL)
	if err != nil {
		t.Fatalf("failed to create projects table: %v", err)
	}
	// Meeting records are project-scoped and deleted with the project, so the
	// schema has to exist here even for tests that never touch a meeting.
	if _, err = db.Exec(service.LiveNotesDDL); err != nil {
		t.Fatalf("failed to create live notes tables: %v", err)
	}
	// Terminal command history — same reasoning: project-scoped rows are purged
	// with the project, so the table must exist for project-delete tests too.
	if _, err = db.Exec(service.TerminalHistoryDDL); err != nil {
		t.Fatalf("failed to create terminal command history table: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			external_message_id TEXT DEFAULT '',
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
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_queued_session ON queued_messages(session_id, id);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_queued_identity ON queued_messages(session_id, queue_id);
		CREATE TABLE IF NOT EXISTS scheduled_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			files TEXT,
			send_at INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0,
			sent_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
			agent_name TEXT NOT NULL DEFAULT '',
			agent_avatar TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			agent_takeover_from TEXT NOT NULL DEFAULT '',
			model TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			context_state TEXT DEFAULT '',
			source_session_id TEXT DEFAULT NULL,
			transport TEXT DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			title_renamed INTEGER NOT NULL DEFAULT 0,
			title_source TEXT NOT NULL DEFAULT '',
			compacted INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			disabled INTEGER NOT NULL DEFAULT 0,
			removed INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			last_read_at DATETIME,
			awaiting_user_at DATETIME,
			UNIQUE(backend, id)
		);
		CREATE TABLE IF NOT EXISTS recent_projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			is_default INTEGER NOT NULL DEFAULT 0,
			UNIQUE(project_id)
		);
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			cron_expr TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			prompt TEXT NOT NULL,
			script TEXT NOT NULL DEFAULT '',
			script_timeout INTEGER NOT NULL DEFAULT 0,
			session_id TEXT,
			target_session_id TEXT NOT NULL DEFAULT '',
			trigger_mode TEXT NOT NULL DEFAULT 'cron',
			event_types TEXT NOT NULL DEFAULT '',
			mail_account_id INTEGER NOT NULL DEFAULT 0,
			mail_folder TEXT NOT NULL DEFAULT '',
			mail_from TEXT NOT NULL DEFAULT '',
			mail_subject TEXT NOT NULL DEFAULT '',
			mail_body TEXT NOT NULL DEFAULT '',
			mail_has_attachment INTEGER NOT NULL DEFAULT 0,
			app_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			repeat_mode TEXT NOT NULL DEFAULT 'unlimited',
			max_runs INTEGER DEFAULT 0,
			last_run_at DATETIME,
			next_run_at DATETIME,
			run_count INTEGER DEFAULT 0,
			last_read_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS task_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			session_id TEXT NOT NULL,
			trigger_type TEXT NOT NULL DEFAULT 'auto',
			status TEXT NOT NULL DEFAULT 'completed',
			read_at DATETIME,
			summary TEXT,
			event_url TEXT NOT NULL DEFAULT '',
			event_summary TEXT NOT NULL DEFAULT '',
			script_exit_code INTEGER,
			script_outcome TEXT NOT NULL DEFAULT '',
			script_stdout TEXT NOT NULL DEFAULT '',
			script_stderr TEXT NOT NULL DEFAULT '',
			script_duration_ms INTEGER NOT NULL DEFAULT 0,
			message_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_executions_task ON task_executions(task_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_history_session ON chat_history(project_id, backend, session_id, created_at);
		CREATE INDEX IF NOT EXISTS idx_sessions_project_backend ON chat_sessions(project_id, backend);
		CREATE INDEX IF NOT EXISTS idx_sessions_source_session ON chat_sessions(source_session_id) WHERE source_session_id IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_executions_session ON task_executions(session_id);
		CREATE TABLE IF NOT EXISTS chat_recommendations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			project_id INTEGER NOT NULL DEFAULT 0,
			message_id INTEGER NOT NULL DEFAULT 0,
			recommendation TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			target_type TEXT NOT NULL,
			target_id   INTEGER NOT NULL,
			summary     TEXT NOT NULL,
			summary_cards TEXT NOT NULL DEFAULT '',
			created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(target_type, target_id)
		);
		CREATE TABLE IF NOT EXISTS tts_summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id   INTEGER NOT NULL,
			tts_summary  TEXT NOT NULL,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(message_id)
		);
		CREATE TABLE IF NOT EXISTS terminal_quick_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			hidden INTEGER NOT NULL DEFAULT 0,
			auto_execute INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS terminal_key_config (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			type TEXT NOT NULL,
			key_id TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(type, key_id)
		);
		CREATE TABLE IF NOT EXISTS chat_metadata (
			message_id INTEGER PRIMARY KEY,
			mode TEXT DEFAULT '',
			thinking_effort TEXT DEFAULT '',
			transport TEXT DEFAULT '',
			model TEXT DEFAULT '',
			input_tokens INTEGER DEFAULT 0,
			output_tokens INTEGER DEFAULT 0,
			duration_ms INTEGER DEFAULT 0,
			wall_ms INTEGER DEFAULT 0,
			cost_usd REAL DEFAULT 0,
			stop_reason TEXT DEFAULT '',
			is_error INTEGER DEFAULT 0,
			error_message TEXT DEFAULT '',
			cached_read_tokens INTEGER DEFAULT 0,
			cached_write_tokens INTEGER DEFAULT 0,
			thought_tokens INTEGER DEFAULT 0,
			total_tokens INTEGER DEFAULT 0,
			cache_creation_tokens INTEGER DEFAULT 0,
			cache_hit_tokens INTEGER DEFAULT 0,
			cache_miss_tokens INTEGER DEFAULT 0,
			credit REAL DEFAULT 0,
			usage_by_category TEXT DEFAULT '',
			session_id TEXT DEFAULT '',
			request_id TEXT DEFAULT '',
			trace_id TEXT DEFAULT '',
			agent_message_id TEXT DEFAULT '',
			message_request_id TEXT DEFAULT '',
			request_model_name TEXT DEFAULT '',
			response_model_id TEXT DEFAULT '',
			finish_reason TEXT DEFAULT '',
			outcome TEXT DEFAULT '',
			agent_phase TEXT DEFAULT '',
			project_id INTEGER DEFAULT '',
			backend TEXT DEFAULT '',
			agent_id TEXT DEFAULT '',
			clawbench_session_id TEXT DEFAULT '',
			cost_session_total REAL DEFAULT 0,
			cost_cumulative INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_model ON chat_metadata(model);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_created ON chat_metadata(created_at);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_project_created ON chat_metadata(project_id, created_at);
		CREATE TABLE IF NOT EXISTS chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL REFERENCES chat_history(id) ON DELETE CASCADE,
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
		CREATE INDEX IF NOT EXISTS idx_tool_calls_message ON chat_tool_calls(message_id);
		CREATE INDEX IF NOT EXISTS idx_tool_calls_session ON chat_tool_calls(session_id, created_at DESC);
		CREATE TABLE IF NOT EXISTS chat_thinking (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL REFERENCES chat_history(id) ON DELETE CASCADE,
			session_id TEXT NOT NULL,
			think_id TEXT NOT NULL,
			seq INTEGER NOT NULL DEFAULT 0,
			text TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(think_id, message_id, seq)
		);
		CREATE INDEX IF NOT EXISTS idx_thinking_message ON chat_thinking(message_id);
		CREATE INDEX IF NOT EXISTS idx_thinking_session ON chat_thinking(session_id, created_at DESC);
		CREATE TABLE IF NOT EXISTS session_tags (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT 'project',
			project_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(name, project_id)
		);
		CREATE TABLE IF NOT EXISTS session_tag_links (
			session_id TEXT NOT NULL,
			tag_id INTEGER NOT NULL REFERENCES session_tags(id) ON DELETE CASCADE,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(session_id, tag_id)
		);
		CREATE TABLE IF NOT EXISTS file_shares (
			token TEXT PRIMARY KEY,
			path TEXT NOT NULL,
			name TEXT NOT NULL,
			root TEXT NOT NULL DEFAULT '',
			project_id INTEGER NOT NULL DEFAULT 0,
			expires_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS project_forges (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			platform TEXT NOT NULL,
			host TEXT NOT NULL,
			scheme TEXT NOT NULL DEFAULT '',
			owner TEXT NOT NULL,
			repo TEXT NOT NULL,
			source TEXT NOT NULL DEFAULT 'auto',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS btw_questions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			project_id INTEGER NOT NULL DEFAULT 0,
			anchor_message_id INTEGER NOT NULL DEFAULT 0,
			question TEXT NOT NULL,
			answer TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS session_shares (
			token TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			message_ids TEXT NOT NULL DEFAULT '[]',
			expires_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		-- DeleteProjectData cleans this table by group_id; without it here the
		-- handler's project delete would fail with "no such table".
		CREATE TABLE IF NOT EXISTS group_pending_bcc (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id TEXT NOT NULL,
			target_name TEXT NOT NULL,
			content TEXT NOT NULL,
			sender_role TEXT NOT NULL DEFAULT '',
			sender_name TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS message_clusters_cache (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			representative TEXT NOT NULL,
			variants TEXT NOT NULL,
			total_count INTEGER NOT NULL,
			representative_count INTEGER NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS message_clusters_meta (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			mode TEXT NOT NULL DEFAULT '',
			progress TEXT NOT NULL DEFAULT 'idle',
			phase TEXT NOT NULL DEFAULT '',
			msg_count INTEGER NOT NULL DEFAULT 0,
			cluster_count INTEGER NOT NULL DEFAULT 0,
			elapsed_ms INTEGER NOT NULL DEFAULT 0,
			error_msg TEXT NOT NULL DEFAULT '',
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	` + service.NotificationsDDL + `
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	// Create agent store tables
	if _, err := db.Exec(service.AgentDDL); err != nil {
		t.Fatalf("failed to create agent tables: %v", err)
	}

	// Create file share tables
	if _, err := db.Exec(service.FileSharesDDL); err != nil {
		t.Fatalf("failed to create file share tables: %v", err)
	}

	// Create conversation (session) share tables
	if _, err := db.Exec(service.SessionSharesDDL); err != nil {
		t.Fatalf("failed to create session share tables: %v", err)
	}

	// Create /btw side-question table (production DDL, so it cannot drift)
	if _, err := db.Exec(service.BtwQuestionsDDL); err != nil {
		t.Fatalf("failed to create btw_questions table: %v", err)
	}

	// Create forge binding + sync tables
	for _, ddl := range []string{service.ProjectForgesDDL, service.ForgeItemsDDL, service.ForgeSyncStateDDL, service.ForgeEventDDL, service.ForgePipelineRunsDDL} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("failed to create forge tables: %v", err)
		}
	}

	store.SetDBForTest(db, db)

	// Register mock agents so GetDefaultAgentID() works
	model.Agents = map[string]*model.Agent{
		"codebuddy": {ID: "codebuddy", Name: "Test", Backend: "codebuddy", Models: []model.AgentModel{{ID: "glm-5.1", Name: "GLM 5.1", Default: true}}},
		"claude":    {ID: "claude", Name: "Claude", Backend: "claude", Models: []model.AgentModel{{ID: "claude-sonnet-4-6", Name: "Claude Sonnet", Default: true}}},
	}
	model.AgentList = []*model.Agent{model.Agents["codebuddy"], model.Agents["claude"]}
	model.DefaultAgentID = ""

	env := &testEnv{
		ProjectDir:      projectDir,
		WatchDir:        watchDir,
		OrigToken:       origToken,
		OrigCookieToken: origCookieToken,
		OrigRootPaths:   origRootPaths,
		OrigDB:          store.UnsafeDBForTest(),
	}

	teardown := func() {
		model.SessionToken = origToken
		model.CookieToken = origCookieToken
		model.RootPaths = origRootPaths
		model.Agents = origAgents
		model.AgentList = origAgentList
		model.DefaultAgentID = origDefaultAgentID
		probeNpmPackage = origProbe
		installSourceCandidates = origSources
		store.SetDBForTest(env.OrigDB, env.OrigDB)
		_ = db.Close()
	}

	return env, teardown
}

// newRequest creates an HTTP request with optional body.
func newRequest(t *testing.T, method, path string, body interface{}) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("failed to marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// withProjectCookie adds the clawbench_project cookie to the request.
func withProjectCookie(req *http.Request, projectPath string) *http.Request {
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: url.QueryEscape(projectPath),
	})
	return req
}

// withAuthCookie adds the clawbench_session cookie to the request.
func withAuthCookie(req *http.Request, token string) *http.Request {
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName(model.SessionCookie),
		Value: token,
	})
	return req
}

// withAIToken adds a freshly signed AI token header to the request, modeling a
// local AI subprocess calling back into the API. The caller must have set
// model.CookieToken, since that is the signing key. The request is mutated in
// place; callers pass the same request on to the handler.
func withAIToken(req *http.Request) {
	req.Header.Set(model.AITokenHeader, model.SignAIToken(time.Now()))
}

// withSessionCookie adds the chat_session_id cookie to the request.
func withSessionCookie(req *http.Request, sessionID string) *http.Request {
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("chat_session_id"),
		Value: sessionID,
	})
	return req
}

// hashPassword computes the SHA-256 hash with salt, matching the auth logic.
func hashPassword(password string) string {
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	return hex.EncodeToString(hash[:])
}

// decodeRespJSON decodes the response body into target.
func decodeRespJSON(t *testing.T, body io.Reader, target interface{}) {
	t.Helper()
	if err := json.NewDecoder(body).Decode(target); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
}

// canonPath resolves a test path the way production canonicalizes repo roots
// (filepath.Abs + Clean, then EvalSymlinks with a Clean fallback). On macOS
// every t.TempDir() lives under /var, a symlink to /private/var, so the raw test
// path never matches the value the handler returns; Linux hides this because
// /tmp has no symlinked ancestor.
func canonPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}

// callHandler calls a handler function with the given request and returns the response recorder.
func callHandler(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}

// callHandlerWithAuth calls a handler wrapped with Auth middleware.
func callHandlerWithAuth(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	middleware.Auth(handler)(w, req)
	return w
}

// createTestFile creates a file with the given content in the project directory.
func createTestFile(t *testing.T, projectDir, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(projectDir, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("failed to create directories: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}
}

// assertOK asserts that the response status code is 200.
func assertOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d; body: %s", w.Code, w.Body.String())
	}
}

// assertStatus asserts the response status code.
func assertStatus(t *testing.T, w *httptest.ResponseRecorder, expected int) {
	t.Helper()
	if w.Code != expected {
		t.Errorf("expected status %d, got %d; body: %s", expected, w.Code, w.Body.String())
	}
}

// assertSaveErrorBody asserts an upload 500 response is a JSON ErrorResponse
// whose error message is the localized UploadSaveFailed text carrying the
// underlying cause — NOT the generic "internal server error".
func assertSaveErrorBody(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusInternalServerError {
		return
	}
	var resp model.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("500 body is not a JSON error: %v; body: %s", err, w.Body.String())
	}
	if resp.MsgKey != "UploadSaveFailed" {
		t.Errorf("expected msgKey UploadSaveFailed, got %q; body: %s", resp.MsgKey, w.Body.String())
	}
	if strings.Contains(resp.Error, "internal server error") {
		t.Errorf("500 error must carry the underlying cause, got generic message; body: %s", w.Body.String())
	}
}

// assertJSONField asserts a specific field value in the JSON response.
func assertJSONField(t *testing.T, w *httptest.ResponseRecorder, field string, expected interface{}) {
	t.Helper()
	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v; body: %s", err, w.Body.String())
	}
	val, ok := result[field]
	if !ok {
		t.Errorf("field %q not found in response; body: %s", field, w.Body.String())
		return
	}
	if fmt.Sprintf("%v", val) != fmt.Sprintf("%v", expected) {
		t.Errorf("field %q: expected %v, got %v", field, expected, val)
	}
}

// DB returns the in-memory database for the test environment.
//
// 这个方法原先定义在 session_share_test.go 里，随分享测试搬走了；handler 里
// 仍有多个用例直接写库（迁移、历史保留），所以在这里保留一份。
func (e *testEnv) DB() *sql.DB { return e.OrigDB }
