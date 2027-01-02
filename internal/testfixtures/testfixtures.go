// Package testfixtures 是跨包复用的测试夹具。
//
// 这些夹具原先在 internal/service、internal/livenotes、internal/builtintask、
// internal/sharestore、internal/mailwork 各自留着一份拷贝：包一拆开，测试文件
// 里的符号跨包不可见，每个包只好照抄一份。拷贝会漂移——withBuiltinAgent 一度
// 有 4 份，其中 builtintask 那份的 Backend 已经从 "builtin" 改成了常量。
//
// 这里只放「两个包及以上都用到、且内容一致」的夹具；某包独有的（比如 livenotes
// 的 setupGroupDB 需要 noop 迁移钩子）留在那个包自己的 _test.go 里。
package testfixtures

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
)

// BuiltinAgentID mirrors builtintask.BuiltinAgentID.
//
// 不能直接引 internal/builtintask：那个包自己的测试要用本包的
// WithBuiltinAgent，反向 import 就成环了。internal/builtintask 里有一条漂移
// 测试钉住两个常量相等。
const BuiltinAgentID = "builtin"

// InMemoryDB creates an in-memory SQLite database with the agents table plus
// the minimal chat_sessions / scheduled_tasks / task_executions tables the
// agent usage guard reads (deletion is refused while an agent still has
// sessions, tasks, or group memberships). Returns the db handle. The caller is
// responsible for closing it and for setting/restoring the store handles
// (store.SetDBForTest).
func InMemoryDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(context.Background(), dbschema.HarnessesDDL); err != nil {
		_ = db.Close()
		return nil, err
	}

	if _, err := db.ExecContext(context.Background(), dbschema.AgentDDL); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Model providers: agent PATCH validates the binding and the delete guard
	// counts references, so the table must exist in the shared fixture.
	if _, err := db.ExecContext(context.Background(), dbschema.ProvidersDDL); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(context.Background(), dbschema.UsageMonitorsDDL); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Relay configuration: the live-share handler reads it on every create, so
	// the fixture has to have it or every meeting test fails on a missing table.
	if _, err := db.ExecContext(context.Background(), dbschema.LiveSFUDDL); err != nil {
		_ = db.Close()
		return nil, err
	}

	// The projects registry: agent project-scope resolution (ProjectIDForPath /
	// ProjectIDByPath) reads it, so handler tests that exercise scoping need it.
	if _, err := db.ExecContext(context.Background(), store.ProjectsDDL); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Workflow tables: app install / uninstall syncs the manifest's workflows
	// into the workflows table, so the fixture must carry the real schema.
	for _, ddl := range []string{
		dbschema.WorkflowsDDL,
		dbschema.WorkflowRunsDDL,
		dbschema.WorkflowRunNodesDDL,
	} {
		if _, err := db.ExecContext(context.Background(), ddl); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	// Minimal tables for the agent usage / session-listing queries. Only the
	// columns those queries read are needed; defaults mirror production so a
	// test cannot pass on a shape the real schema does not have.
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL DEFAULT 0,
			backend TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			agent_source TEXT NOT NULL DEFAULT 'default',
			agent_takeover_from TEXT NOT NULL DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			transport TEXT NOT NULL DEFAULT '',
			external_session_id TEXT NOT NULL DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			disabled INTEGER NOT NULL DEFAULT 0,
			removed INTEGER NOT NULL DEFAULT 0,
			context_state TEXT DEFAULT '',
			compacted INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS task_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			read_at DATETIME,
			status TEXT NOT NULL DEFAULT 'running',
			workflow_run_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL DEFAULT '',
			cron_expr TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '',
			prompt TEXT NOT NULL DEFAULT '',
			script TEXT NOT NULL DEFAULT '',
			script_timeout INTEGER NOT NULL DEFAULT 0,
			session_id TEXT NOT NULL DEFAULT '',
			target_session_id TEXT NOT NULL DEFAULT '',
			target_kind TEXT NOT NULL DEFAULT 'prompt',
			workflow_id TEXT NOT NULL DEFAULT '',
			trigger_mode TEXT NOT NULL DEFAULT 'cron',
			event_types TEXT NOT NULL DEFAULT '',
			mail_account_id INTEGER NOT NULL DEFAULT 0,
			mail_folder TEXT NOT NULL DEFAULT '',
			mail_from TEXT NOT NULL DEFAULT '',
			mail_subject TEXT NOT NULL DEFAULT '',
			mail_body TEXT NOT NULL DEFAULT '',
			mail_has_attachment INTEGER NOT NULL DEFAULT 0,
			webhook_token TEXT NOT NULL DEFAULT '',
			app_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			repeat_mode TEXT NOT NULL DEFAULT 'unlimited',
			max_runs INTEGER NOT NULL DEFAULT 0,
			last_run_at DATETIME,
			next_run_at DATETIME,
			run_count INTEGER NOT NULL DEFAULT 0,
			last_read_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`); err != nil {
		_ = db.Close()
		return nil, err
	}

	return db, nil
}

// WithAgentMap installs a fresh agent map for the duration of a test and
// restores the previous one.
//
// The global map is nil in a bare test binary (nothing loaded agents), so
// writing to it panics — the failure mode is "assignment to entry in nil map",
// which reads like a product bug rather than a fixture gap.
func WithAgentMap(t *testing.T) {
	t.Helper()
	prevMap := model.Agents
	prevList := model.AgentList
	model.Agents = map[string]*model.Agent{}
	model.AgentList = nil
	t.Cleanup(func() {
		model.Agents = prevMap
		model.AgentList = prevList
	})
}

// WithBuiltinAgent installs a built-in agent bound to a test endpoint.
func WithBuiltinAgent(t *testing.T, baseURL string, policy model.ToolPolicy) {
	t.Helper()
	WithAgentMap(t)

	provider := &model.Provider{
		ID: 1, Name: "test", Protocol: model.ProviderProtocolOpenAI,
		// The fake endpoint every caller wires up speaks chat completions. A
		// provider that names no wire API defaults to the Responses endpoint,
		// so the fixture has to say which one it is.
		WireAPI: model.ProviderWireChat,
		BaseURL: baseURL, APIKey: "k", Models: []string{"test-model"}, DefaultModel: "test-model",
	}
	prevProvider := model.GetProvider(1)
	model.ReplaceProviders([]*model.Provider{provider})
	t.Cleanup(func() {
		if prevProvider != nil {
			model.ReplaceProviders([]*model.Provider{prevProvider})
			return
		}
		model.ReplaceProviders(nil)
	})

	pid := int64(1)
	model.Agents[BuiltinAgentID] = &model.Agent{
		ID:             BuiltinAgentID,
		Name:           "ClawBench Agent",
		Backend:        BuiltinAgentID,
		ProviderID:     &pid,
		PreferredModel: "test-model",
		ToolPolicy:     policy,
	}
}

// WithLanguage pins the configured UI language for one test.
//
// Background paths have no HTTP request in scope, so artifact wording is
// rendered from model.Language.
func WithLanguage(t *testing.T, lang string) {
	t.Helper()
	prev := model.Language
	model.Language = lang
	t.Cleanup(func() { model.Language = prev })
}

// ResolveCanon resolves symlinks so a test-constructed path and the value the
// DB stored compare equal on platforms where /tmp is a symlink.
func ResolveCanon(t *testing.T, p string) string {
	t.Helper()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// TableColumns returns the column names of one table.
func TableColumns(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "PRAGMA table_info('"+table+"')")
	assert.NoError(t, err)
	defer func() { _ = rows.Close() }()

	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dfltVal sql.NullString
		var pk int
		assert.NoError(t, rows.Scan(&cid, &name, &typ, &notNull, &dfltVal, &pk))
		cols[name] = true
	}
	assert.NoError(t, rows.Err())
	return cols
}
