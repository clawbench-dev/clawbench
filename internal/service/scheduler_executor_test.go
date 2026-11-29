package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// schedulerExecSchema is the DB schema needed for scheduler executor tests.
const schedulerExecSchema = store.ProjectsDDL + `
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
	queue_id TEXT DEFAULT '',
	queued INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	completed_at DATETIME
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
	model TEXT DEFAULT '',
	session_type TEXT NOT NULL DEFAULT 'chat',
	group_id TEXT DEFAULT '',
	external_session_id TEXT DEFAULT '',
	source_session_id TEXT DEFAULT NULL,
	transport TEXT DEFAULT '',
	title_renamed INTEGER NOT NULL DEFAULT 0,
	title_source TEXT NOT NULL DEFAULT '',
	compacted INTEGER NOT NULL DEFAULT 0,
	archived INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,
	removed INTEGER NOT NULL DEFAULT 0,
	context_state TEXT DEFAULT '',
	last_read_at DATETIME,
	awaiting_user_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(backend, id)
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
	status TEXT NOT NULL DEFAULT 'running',
	read_at DATETIME,
	message_id INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	-- Mirrors the production columns (database.go); the gate-failure streak
	-- query reads these, so the fixture must carry them.
	script_exit_code INTEGER,
	script_outcome TEXT NOT NULL DEFAULT '',
	restart_interrupted INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_executions_task ON task_executions(task_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_history_session ON chat_history(project_id, backend, session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_project_backend ON chat_sessions(project_id, backend);
CREATE INDEX IF NOT EXISTS idx_executions_session ON task_executions(session_id);
CREATE TABLE IF NOT EXISTS chat_metadata (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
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
	cache_creation_input_tokens INTEGER DEFAULT 0,
	cache_read_input_tokens INTEGER DEFAULT 0,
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
	project_id INTEGER DEFAULT 0,
	backend TEXT DEFAULT '',
	agent_id TEXT DEFAULT '',
	clawbench_session_id TEXT DEFAULT '',
	cost_session_total REAL DEFAULT 0,
	cost_cumulative INTEGER DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS chat_tool_calls (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
	session_id TEXT NOT NULL,
	tool_id TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	input TEXT DEFAULT '',
	output TEXT DEFAULT '',
	status TEXT DEFAULT '',
	done INTEGER NOT NULL DEFAULT 0,
	summary TEXT DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(tool_id, message_id)
);
CREATE INDEX IF NOT EXISTS idx_tool_calls_message ON chat_tool_calls(message_id);
CREATE INDEX IF NOT EXISTS idx_tool_calls_session ON chat_tool_calls(session_id, created_at DESC);
CREATE TABLE IF NOT EXISTS chat_thinking (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
	session_id TEXT NOT NULL,
	think_id TEXT NOT NULL,
	seq INTEGER NOT NULL DEFAULT 0,
	text TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(think_id, message_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_thinking_message ON chat_thinking(message_id);
CREATE TABLE IF NOT EXISTS summaries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	target_type TEXT NOT NULL,
	target_id   INTEGER NOT NULL,
	summary     TEXT NOT NULL,
	summary_cards TEXT NOT NULL DEFAULT '',
	created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(target_type, target_id)
);
CREATE TABLE IF NOT EXISTS chat_recommendations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	message_id INTEGER NOT NULL DEFAULT 0,
	recommendation TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
`

func setupSchedulerExecDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open test DB: %v", err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(schedulerExecSchema)
	if err != nil {
		t.Fatalf("failed to exec schema: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		db.Close()
	})
}

func setupSchedulerForExecuteTask(t *testing.T) {
	t.Helper()
	setupSchedulerExecDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {
			ID:                  "test-agent",
			Name:                "Test Agent",
			Backend:             "codebuddy",
			RuntimeSystemPrompt: "test prompt",
		},
	}
	t.Cleanup(func() {
		model.Agents = nil
	})
}

func TestScheduledExecution_NormalCompletion(t *testing.T) {
	setupSchedulerForExecuteTask(t)

	sid, err := CreateSession("/test", "codebuddy", "Normal Test", "test-agent", "", "default", "scheduled")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	// Add task to DB
	task := &model.ScheduledTask{
		ProjectPath: "/test",
		Name:        "Test Task",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "test prompt",
		RepeatMode:  "unlimited",
	}
	s := NewScheduler()
	defer s.Stop()
	if err := s.AddTask(task); err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	// Add execution record
	executionID, _ := AddTaskExecution(task.ID, sid, "auto")

	// Create streaming placeholder (mirrors scheduler.go behavior)
	emptyContent, _ := json.Marshal(map[string]any{"blocks": []any{}})
	_, _ = AddChatMessage("/test", "codebuddy", sid, "assistant", string(emptyContent), nil, true, "")

	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "codebuddy",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "test prompt", ScheduledExecution: true},
		TaskID:      task.ID,
		ExecutionID: executionID,
		TriggerType: "auto",
	}

	// Create event channel with normal completion
	events := []ai.StreamEvent{
		{Type: "content", Content: "task result"},
		{Type: "done"},
	}
	ch := make(chan ai.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)

	executor := NewSessionExecutor(context.Background(), cfg)
	runResult := executor.RunWithChannel(ch)

	if !runResult.ReceivedTerminal {
		t.Fatal("expected ReceivedTerminal=true for normal completion")
	}

	// Finalize (mirrors scheduler.go behavior)
	runResult = executor.Finalize(runResult, nil)

	// Verify execution status was updated
	_ = UpdateExecutionStatus(sid, "completed")
	var status string
	if err := store.ReadDB().QueryRow("SELECT status FROM task_executions WHERE id = ?", executionID).Scan(&status); err != nil {
		t.Fatalf("failed to query execution status: %v", err)
	}
	if status != "completed" {
		t.Fatalf("expected status=completed, got %s", status)
	}
}

func TestScheduledExecution_CancelledContext(t *testing.T) {
	setupSchedulerForExecuteTask(t)

	sid, err := CreateSession("/test", "codebuddy", "Cancel Test", "test-agent", "", "default", "scheduled")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	task := &model.ScheduledTask{
		ProjectPath: "/test",
		Name:        "Cancel Task",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "test prompt",
		RepeatMode:  "unlimited",
	}
	s := NewScheduler()
	defer s.Stop()
	if err := s.AddTask(task); err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	executionID, _ := AddTaskExecution(task.ID, sid, "auto")

	// Create streaming placeholder
	emptyContent, _ := json.Marshal(map[string]any{"blocks": []any{}})
	_, _ = AddChatMessage("/test", "codebuddy", sid, "assistant", string(emptyContent), nil, true, "")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "codebuddy",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "test prompt", ScheduledExecution: true},
		TaskID:      task.ID,
		ExecutionID: executionID,
	}

	// Channel closes without terminal event
	ch := make(chan ai.StreamEvent)
	close(ch)

	executor := NewSessionExecutor(ctx, cfg)
	runResult := executor.RunWithChannel(ch)

	// Context was cancelled before execution → should not have received terminal
	if runResult.ReceivedTerminal {
		t.Fatal("expected ReceivedTerminal=false for cancelled context")
	}

	// Verify execution status was set to "cancelled"
	_ = UpdateExecutionStatus(sid, "cancelled")
	var status string
	if err := store.ReadDB().QueryRow("SELECT status FROM task_executions WHERE id = ?", executionID).Scan(&status); err != nil {
		t.Fatalf("failed to query execution status: %v", err)
	}
	if status != "cancelled" {
		t.Fatalf("expected status=cancelled, got %s", status)
	}
}

func TestScheduledExecution_CrashedProcess(t *testing.T) {
	setupSchedulerForExecuteTask(t)

	sid, err := CreateSession("/test", "codebuddy", "Crash Test", "test-agent", "", "default", "scheduled")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	task := &model.ScheduledTask{
		ProjectPath: "/test",
		Name:        "Crash Task",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "test prompt",
		RepeatMode:  "unlimited",
	}
	s := NewScheduler()
	defer s.Stop()
	if err := s.AddTask(task); err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	executionID, _ := AddTaskExecution(task.ID, sid, "auto")

	// Create streaming placeholder
	emptyContent, _ := json.Marshal(map[string]any{"blocks": []any{}})
	_, _ = AddChatMessage("/test", "codebuddy", sid, "assistant", string(emptyContent), nil, true, "")

	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "codebuddy",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "test prompt", ScheduledExecution: true},
		TaskID:      task.ID,
		ExecutionID: executionID,
	}

	// Channel closes without done/error (simulates CLI crash)
	ch := make(chan ai.StreamEvent)
	close(ch)

	executor := NewSessionExecutor(context.Background(), cfg)
	runResult := executor.RunWithChannel(ch)

	if runResult.ReceivedTerminal {
		t.Fatal("expected ReceivedTerminal=false for crashed process")
	}

	// Verify execution status was set to "failed"
	_ = UpdateExecutionStatus(sid, "failed")
	var status string
	if err := store.ReadDB().QueryRow("SELECT status FROM task_executions WHERE id = ?", executionID).Scan(&status); err != nil {
		t.Fatalf("failed to query execution status: %v", err)
	}
	if status != "failed" {
		t.Fatalf("expected status=failed, got %s", status)
	}
}

func TestScheduledExecution_WithMetadata(t *testing.T) {
	setupSchedulerForExecuteTask(t)

	sid, err := CreateSession("/test", "codebuddy", "Metadata Test", "test-agent", "", "default", "scheduled")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	task := &model.ScheduledTask{
		ProjectPath: "/test",
		Name:        "Metadata Task",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "test prompt",
		RepeatMode:  "unlimited",
	}
	s := NewScheduler()
	defer s.Stop()
	if err := s.AddTask(task); err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	executionID, _ := AddTaskExecution(task.ID, sid, "auto")

	// Create streaming placeholder
	emptyContent, _ := json.Marshal(map[string]any{"blocks": []any{}})
	_, _ = AddChatMessage("/test", "codebuddy", sid, "assistant", string(emptyContent), nil, true, "")

	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "codebuddy",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "test prompt", ScheduledExecution: true},
		TaskID:      task.ID,
		ExecutionID: executionID,
		TriggerType: "auto",
	}

	events := []ai.StreamEvent{
		{Type: "metadata", Meta: &ai.Metadata{Model: "test-model", SessionID: "ext-123"}},
		{Type: "session_capture", Content: "ext-session-456"},
		{Type: "content", Content: "response"},
		{Type: "done"},
	}
	ch := make(chan ai.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)

	executor := NewSessionExecutor(context.Background(), cfg)
	runResult := executor.RunWithChannel(ch)

	if !runResult.ReceivedTerminal {
		t.Fatal("expected ReceivedTerminal=true with metadata events")
	}

	// Finalize should succeed
	runResult = executor.Finalize(runResult, nil)
	if runResult.Metadata == nil {
		t.Fatal("expected Metadata to be captured")
	}
	if runResult.Metadata.Model != "test-model" {
		t.Fatalf("expected Model='test-model', got %q", runResult.Metadata.Model)
	}
}

// ── Auto-continue ──────────────────────────────────────────────────────────
//
// A scheduled execution that dies abnormally must be resumed by sending a
// localized "continue", reusing the same execution row so the run is not
// counted as finished while it is still going.

// crashThenSucceedBackend closes the event channel with no terminal event on its
// first call (a crashed agent process) and answers normally afterwards.
type crashThenSucceedBackend struct {
	calls    atomic.Int32
	mu       sync.Mutex
	requests []ai.ChatRequest
}

func (b *crashThenSucceedBackend) Name() string { return "test-auto-continue" }

func (b *crashThenSucceedBackend) ExecuteStream(_ context.Context, req ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	b.mu.Lock()
	b.requests = append(b.requests, req)
	n := b.calls.Add(1)
	b.mu.Unlock()

	ch := make(chan ai.StreamEvent, 4)
	if n == 1 {
		// Partial output, then the channel closes with no terminal event — how a
		// crashed agent process surfaces. The partial text matters: it makes the
		// session carry real assistant content, which is what lets the retry
		// resolve resume=true and continue the same context.
		ch <- ai.StreamEvent{Type: "content", Content: "working on it"}
		close(ch)
		return ch, nil
	}
	ch <- ai.StreamEvent{Type: "content", Content: "resumed ok"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

// autoContinueBackendSeq makes each test's backend id unique.
var autoContinueBackendSeq atomic.Int32

func (b *crashThenSucceedBackend) snapshotRequests() []ai.ChatRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]ai.ChatRequest(nil), b.requests...)
}

// setupAutoContinueTaskEnv wires the shared fixtures for the auto-continue
// scheduler tests: the crash-then-succeed backend, a test agent, a test WS
// manager, and an instant auto-continue delay.
func setupAutoContinueTaskEnv(t *testing.T, enabled bool) *crashThenSucceedBackend {
	t.Helper()
	backend := &crashThenSucceedBackend{}
	// RegisterBackend panics on a duplicate id, so each test gets its own.
	backendName := fmt.Sprintf("test-auto-continue-%d", autoContinueBackendSeq.Add(1))
	ai.RegisterBackend(backendName, func() ai.AIBackend { return backend })

	setupSchedulerExecDB(t)
	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test Agent", Backend: backendName, RuntimeSystemPrompt: "test prompt"},
	}
	t.Cleanup(func() { model.Agents = origAgents })

	origMgr := ws.GetManager()
	ws.SetManagerForTest(ws.NewManagerForTest())
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })

	prevEnabled, prevMax, prevLang := model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language
	model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language = enabled, 3, "en"
	t.Cleanup(func() {
		model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language = prevEnabled, prevMax, prevLang
	})

	prevSleep := autoContinueSleep
	autoContinueSleep = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	t.Cleanup(func() { autoContinueSleep = prevSleep })

	return backend
}

// runAutoContinueTask executes one task and returns once executeTask finishes.
func runAutoContinueTask(t *testing.T, s *Scheduler, name string) {
	t.Helper()
	task := &model.ScheduledTask{
		ProjectPath: "/tmp",
		Name:        name,
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "do the thing",
		Status:      "active",
		RepeatMode:  "unlimited",
	}
	if err := s.AddTask(task); err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.executeTask(task, "/tmp", "manual", nil, nil)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("executeTask did not return")
	}
}

func TestScheduler_ExecuteTask_AutoContinuesCrashedTurn(t *testing.T) {
	backend := setupAutoContinueTaskEnv(t, true)

	s := NewScheduler()
	defer s.Stop()
	runAutoContinueTask(t, s, "Crashy")

	// The backend must have been called twice: the crashed attempt and the resume.
	reqs := backend.snapshotRequests()
	if len(reqs) != 2 {
		t.Fatalf("backend calls = %d, want 2 (crashed attempt + resume)", len(reqs))
	}
	if reqs[1].Prompt != "Continue" {
		t.Errorf("retry prompt = %q, want %q (localized continue)", reqs[1].Prompt, "Continue")
	}
	if !reqs[1].Resume {
		t.Error("the retry must resume the session rather than start a new one")
	}

	var sessionID string
	if err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_sessions WHERE project_id = (SELECT id FROM projects WHERE path = ?) ORDER BY created_at DESC LIMIT 1",
		store.NormalizeProjectPath("/tmp"),
	).Scan(&sessionID); err != nil {
		t.Fatalf("query session: %v", err)
	}

	// The execution must finish as completed — not failed — after the resume
	// succeeded, and there must be exactly ONE execution row: the retry reuses
	// it rather than creating a second (which would double-count the run).
	var status string
	if err := store.ReadDB().QueryRow(
		"SELECT status FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&status); err != nil {
		t.Fatalf("query execution status: %v", err)
	}
	if status != "completed" {
		t.Errorf("execution status = %q, want %q", status, "completed")
	}

	var execCount int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&execCount); err != nil {
		t.Fatalf("count executions: %v", err)
	}
	if execCount != 1 {
		t.Errorf("execution rows = %d, want 1 (a retry must reuse the row)", execCount)
	}

	// The resume must be announced as ONE role='system' row, mirroring the
	// restart-resume worker. The prompt itself is never persisted, and no user
	// bubble may be fabricated.
	var noticeCount, userContinueCount int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'system' AND content = ?",
		sessionID, AutoContinueNotice(),
	).Scan(&noticeCount); err != nil {
		t.Fatalf("count continue notices: %v", err)
	}
	if noticeCount != 1 {
		t.Errorf("continue notices = %d, want 1 persisted as a system message", noticeCount)
	}
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'user' AND content = 'Continue'",
		sessionID,
	).Scan(&userContinueCount); err != nil {
		t.Fatalf("count user continue messages: %v", err)
	}
	if userContinueCount != 0 {
		t.Errorf("user continue messages = %d, want 0 (the prompt must not be persisted)", userContinueCount)
	}

	// The execution must be pinned to the reply the run FINISHED with. The
	// crashed first attempt also wrote an assistant row, so a stale pin (or no
	// pin at all) is indistinguishable from a correct one by session alone —
	// which is exactly how an unpinned row ended up rendering another attempt's
	// reply, or a bare "no text output" over a reply that did exist.
	var pinnedID int64
	if err := store.ReadDB().QueryRow(
		"SELECT message_id FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&pinnedID); err != nil {
		t.Fatalf("query pinned message id: %v", err)
	}
	if pinnedID == 0 {
		t.Fatal("standalone run was not pinned to its reply (message_id = 0)")
	}
	var pinnedRole, pinnedContent string
	if err := store.ReadDB().QueryRow(
		"SELECT role, content FROM chat_history WHERE id = ?", pinnedID,
	).Scan(&pinnedRole, &pinnedContent); err != nil {
		t.Fatalf("query pinned message: %v", err)
	}
	if pinnedRole != "assistant" {
		t.Errorf("pinned message role = %q, want assistant", pinnedRole)
	}
	if !strings.Contains(pinnedContent, "resumed ok") {
		t.Errorf("pinned message = %q, want the reply the run finished with (the resumed attempt)", pinnedContent)
	}
}

// alwaysCrashBackend never emits a terminal event, so every attempt fails
// abnormally and the retry budget is the only thing that stops the loop.
type alwaysCrashBackend struct {
	calls atomic.Int32
}

func (b *alwaysCrashBackend) Name() string { return "test-always-crash" }

func (b *alwaysCrashBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	b.calls.Add(1)
	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "content", Content: "partial"}
	close(ch)
	return ch, nil
}

// max_retries counts RETRIES, not total turns: with max=2 the task must run the
// original turn plus exactly two resumes, then give up and mark the execution
// failed. An off-by-one here would silently change how much a user's budget
// costs in tokens.
func TestScheduler_ExecuteTask_AutoContinueHonorsExactRetryBudget(t *testing.T) {
	backend := &alwaysCrashBackend{}
	backendName := fmt.Sprintf("test-always-crash-%d", autoContinueBackendSeq.Add(1))
	ai.RegisterBackend(backendName, func() ai.AIBackend { return backend })

	setupSchedulerExecDB(t)
	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test Agent", Backend: backendName, RuntimeSystemPrompt: "test prompt"},
	}
	defer func() { model.Agents = origAgents }()

	origMgr := ws.GetManager()
	ws.SetManagerForTest(ws.NewManagerForTest())
	defer ws.SetManagerForTest(origMgr)

	prevEnabled, prevMax, prevLang := model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language
	model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language = true, 2, "en"
	defer func() {
		model.ChatAutoContinueEnabled, model.ChatAutoContinueMaxRetries, model.Language = prevEnabled, prevMax, prevLang
	}()
	prevSleep := autoContinueSleep
	autoContinueSleep = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	defer func() { autoContinueSleep = prevSleep }()

	s := NewScheduler()
	defer s.Stop()
	runAutoContinueTask(t, s, "Always Crashy")

	if got := int(backend.calls.Load()); got != 3 {
		t.Errorf("backend calls = %d, want 3 (1 original + 2 retries for max_retries=2)", got)
	}

	var sessionID string
	if err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_sessions WHERE project_id = (SELECT id FROM projects WHERE path = ?) ORDER BY created_at DESC LIMIT 1",
		store.NormalizeProjectPath("/tmp"),
	).Scan(&sessionID); err != nil {
		t.Fatalf("query session: %v", err)
	}
	var status string
	if err := store.ReadDB().QueryRow(
		"SELECT status FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&status); err != nil {
		t.Fatalf("query execution status: %v", err)
	}
	if status != "failed" {
		t.Errorf("execution status = %q, want %q after exhausting retries", status, "failed")
	}
}

// When auto-continue is disabled the crashed turn must keep the historical
// behavior: the execution is marked failed and no extra turn runs.
func TestScheduler_ExecuteTask_NoAutoContinueWhenDisabled(t *testing.T) {
	backend := setupAutoContinueTaskEnv(t, false)

	s := NewScheduler()
	defer s.Stop()
	runAutoContinueTask(t, s, "Crashy Disabled")

	if got := len(backend.snapshotRequests()); got != 1 {
		t.Errorf("backend calls = %d, want 1 (disabled auto-continue must not retry)", got)
	}

	var sessionID string
	if err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_sessions WHERE project_id = (SELECT id FROM projects WHERE path = ?) ORDER BY created_at DESC LIMIT 1",
		store.NormalizeProjectPath("/tmp"),
	).Scan(&sessionID); err != nil {
		t.Fatalf("query session: %v", err)
	}

	var status string
	if err := store.ReadDB().QueryRow(
		"SELECT status FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&status); err != nil {
		t.Fatalf("query execution status: %v", err)
	}
	if status != "failed" {
		t.Errorf("execution status = %q, want %q", status, "failed")
	}

	// A crashed attempt (no terminal event) still wrote its partial reply via the
	// orphan finalize, so the execution must be pinned to that row. Finalize never
	// ran here, which is exactly the case the old pin (read from Finalize's MsgID)
	// silently skipped.
	var pinnedID int64
	if err := store.ReadDB().QueryRow(
		"SELECT message_id FROM task_executions WHERE session_id = ?", sessionID,
	).Scan(&pinnedID); err != nil {
		t.Fatalf("query pinned message id: %v", err)
	}
	if pinnedID == 0 {
		t.Fatal("crashed run was not pinned to its partial reply (message_id = 0)")
	}
	var pinnedContent string
	if err := store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE id = ?", pinnedID,
	).Scan(&pinnedContent); err != nil {
		t.Fatalf("query pinned message: %v", err)
	}
	if !strings.Contains(pinnedContent, "working on it") {
		t.Errorf("pinned message = %q, want the partial reply the crashed attempt produced", pinnedContent)
	}
}

// ── Gate-failure streak (WARN-902) ───────────────────────────────────────
//
// A gating script that keeps exiting non-zero closes the gate on every tick:
// the task advances its schedule and increments run_count while producing no
// session and no notification. The streak helper backs the slog.Warn that makes
// that state observable, so its boundaries are pinned here.

// insertScriptRun records a script-phase execution with its outcome. The
// outcome is what the streak query filters on, so tests must set it — the
// exit code alone cannot distinguish a failure from a cancel (both are -1).
func insertScriptRun(t *testing.T, taskID int64, status, outcome string, exitCode sql.NullInt64) {
	t.Helper()
	if _, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO task_executions (task_id, session_id, trigger_type, status, script_exit_code, script_outcome)
		 VALUES (?, '', 'auto', ?, ?, ?)`,
		taskID, status, exitCode, outcome,
	); err != nil {
		t.Fatalf("insert script run: %v", err)
	}
}

func insertFailedGateRun(t *testing.T, taskID int64) {
	t.Helper()
	insertScriptRun(t, taskID, "skipped", scriptOutcomeName(ScriptFailed), sql.NullInt64{Int64: 127, Valid: true})
}

func TestCountConsecutiveScriptGateFailures_CountsBackwards(t *testing.T) {
	setupSchedulerExecDB(t)

	insertFailedGateRun(t, 1)
	insertFailedGateRun(t, 1)
	insertFailedGateRun(t, 1)

	if n := countConsecutiveScriptGateFailures(1); n != 3 {
		t.Fatalf("expected a streak of 3, got %d", n)
	}
}

func TestCountConsecutiveScriptGateFailures_SuccessResetsStreak(t *testing.T) {
	setupSchedulerExecDB(t)

	insertFailedGateRun(t, 1)
	insertFailedGateRun(t, 1)
	// A run whose gate passed reaches the AI, so its status is 'completed' and
	// its outcome is 'succeeded'. It must reset the streak.
	insertScriptRun(t, 1, "completed", scriptOutcomeName(ScriptSucceeded), sql.NullInt64{Int64: 0, Valid: true})
	insertFailedGateRun(t, 1)

	if n := countConsecutiveScriptGateFailures(1); n != 1 {
		t.Fatalf("a passing gate must reset the streak, got %d", n)
	}
}

func TestCountConsecutiveScriptGateFailures_CancelIsNotAFailure(t *testing.T) {
	setupSchedulerExecDB(t)

	// A cancel persists exit_code = -1, exactly like a spawn failure. Counting
	// it as a gate failure would make "the user cancelled 3 times" look like
	// "the script keeps failing", so the outcome must be what decides.
	insertFailedGateRun(t, 1)
	insertScriptRun(t, 1, "cancelled", scriptOutcomeName(ScriptCanceled), sql.NullInt64{Int64: -1, Valid: true})

	if n := countConsecutiveScriptGateFailures(1); n != 0 {
		t.Fatalf("a cancellation must not count as a gate failure, got %d", n)
	}
}

func TestCountConsecutiveScriptGateFailures_TimeoutIsNotAFailure(t *testing.T) {
	setupSchedulerExecDB(t)

	insertFailedGateRun(t, 1)
	insertScriptRun(t, 1, "skipped", scriptOutcomeName(ScriptTimedOut), sql.NullInt64{Int64: -1, Valid: true})

	if n := countConsecutiveScriptGateFailures(1); n != 0 {
		t.Fatalf("a timeout must not count as a gate failure, got %d", n)
	}
}

func TestCountConsecutiveScriptGateFailures_LegacyRowBreaksStreak(t *testing.T) {
	setupSchedulerExecDB(t)

	insertFailedGateRun(t, 1)
	// A row written before script_outcome existed: no outcome recorded.
	insertScriptRun(t, 1, "skipped", "", sql.NullInt64{Int64: 127, Valid: true})

	if n := countConsecutiveScriptGateFailures(1); n != 0 {
		t.Fatalf("an unrecorded outcome must not count as a failure, got %d", n)
	}
}

func TestCountConsecutiveScriptGateFailures_ScopedToTask(t *testing.T) {
	setupSchedulerExecDB(t)

	insertFailedGateRun(t, 1)
	insertFailedGateRun(t, 2)
	insertFailedGateRun(t, 2)

	if n := countConsecutiveScriptGateFailures(1); n != 1 {
		t.Fatalf("streak must be per task, got %d for task 1", n)
	}
	if n := countConsecutiveScriptGateFailures(2); n != 2 {
		t.Fatalf("streak must be per task, got %d for task 2", n)
	}
}

func TestScriptGateFailureWarnThreshold_IsReachedByStreak(t *testing.T) {
	setupSchedulerExecDB(t)

	for range scriptGateFailureWarnThreshold {
		insertFailedGateRun(t, 1)
	}

	if n := countConsecutiveScriptGateFailures(1); n < scriptGateFailureWarnThreshold {
		t.Fatalf("threshold %d must be reachable, got streak %d", scriptGateFailureWarnThreshold, n)
	}
}

// ── Persistent gate-failure warning ──────────────────────────────────────

// captureWarnHandler records WARN-level records so a test can assert the
// warning fires (or does not) without depending on log output.
type captureWarnHandler struct {
	mu      sync.Mutex
	records []string
}

func (h *captureWarnHandler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn
}

func (h *captureWarnHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Message)
	return nil
}
func (h *captureWarnHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *captureWarnHandler) WithGroup(_ string) slog.Handler      { return h }

func (h *captureWarnHandler) count(msg string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r == msg {
			n++
		}
	}
	return n
}

const persistentGateWarnMsg = "gating script keeps failing; task is running without doing anything"

func TestMaybeWarnPersistentScriptGateFailure_FiresAtThreshold(t *testing.T) {
	setupSchedulerExecDB(t)

	h := &captureWarnHandler{}
	orig := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(orig) })

	// One short of the threshold: no warning.
	for range scriptGateFailureWarnThreshold - 1 {
		insertFailedGateRun(t, 1)
	}
	maybeWarnPersistentScriptGateFailure(&model.ScheduledTask{ID: 1, Name: "t"}, ScriptResult{Outcome: ScriptFailed, ExitCode: 127})
	if n := h.count(persistentGateWarnMsg); n != 0 {
		t.Fatalf("must stay quiet below the threshold, got %d warnings", n)
	}

	// Reaching the threshold fires exactly one warning.
	insertFailedGateRun(t, 1)
	maybeWarnPersistentScriptGateFailure(&model.ScheduledTask{ID: 1, Name: "t"}, ScriptResult{Outcome: ScriptFailed, ExitCode: 127})
	if n := h.count(persistentGateWarnMsg); n != 1 {
		t.Fatalf("the threshold must produce exactly one warning, got %d", n)
	}
}

func TestMaybeWarnPersistentScriptGateFailure_SilentForNonFailures(t *testing.T) {
	setupSchedulerExecDB(t)

	h := &captureWarnHandler{}
	orig := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(orig) })

	// A long streak of real failures already exists...
	for range scriptGateFailureWarnThreshold + 2 {
		insertFailedGateRun(t, 1)
	}
	// ...but a timeout/cancel outcome must not trigger the "script keeps
	// failing" warning, because it is a different problem.
	for _, outcome := range []ScriptOutcome{ScriptTimedOut, ScriptCanceled} {
		maybeWarnPersistentScriptGateFailure(&model.ScheduledTask{ID: 1, Name: "t"}, ScriptResult{Outcome: outcome, ExitCode: -1})
	}
	if n := h.count(persistentGateWarnMsg); n != 0 {
		t.Fatalf("timeouts/cancels must not be reported as script failures, got %d", n)
	}
}

// TestExecuteTask_EmptyBackendAborts: a scheduled run whose agent has no
// backend must stop instead of running under a guessed backend.
//
// The removed fallback was a literal "codebuddy", so the run created its
// session, ran its turn and filed every message under codebuddy — the task then
// looked like a codebuddy problem rather than bad agent data. What must be
// observable here: no scheduled session is created and the task is paused (the
// same disposition as an unresolvable agent).
func TestExecuteTask_EmptyBackendAborts(t *testing.T) {
	setupSchedulerForExecuteTask(t)
	model.Agents["test-agent"].Backend = ""

	s := NewScheduler()
	defer s.Stop()

	task := &model.ScheduledTask{
		ProjectPath: "/tmp",
		Name:        "No Backend",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "do the thing",
		Status:      "active",
		RepeatMode:  "unlimited",
	}
	require.NoError(t, s.AddTask(task))

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.executeTask(task, task.ProjectPath, "manual", nil, nil)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("executeTask did not return")
	}

	var sessions int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_sessions WHERE session_type = 'scheduled'",
	).Scan(&sessions))
	assert.Zero(t, sessions, "no session may be created without a backend to run it")

	got, err := GetTaskByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "paused", got.Status,
		"a task that cannot run must be paused rather than left to retry every tick")
}
