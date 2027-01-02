// Package db owns the ClawBench SQLite schema: the DDL for every table, the
// startup-time column probes, and the one-time data migrations recorded in
// schema_migrations.
//
// It depends on internal/store (connections + the single global write lock)
// and on internal/dbschema (the DDL strings). It must not depend on
// internal/service: InitDB is called once from cmd/server before any service
// state exists, and the pieces of startup that need service semantics (the
// restart-resume scan) are injected as a callback instead.
//
//nolint:noctx,govet,goconst,rowserrcheck // db global singleton, context not applicable; shadowed err is standard Go pattern; JSON/SQL field names are domain strings; legacy store.ReadDB().Query pattern
//nolint:noctx,govet,goconst,rowserrcheck // db global singleton, context not applicable; shadowed err is standard Go pattern; JSON/SQL field names are domain strings; legacy store.ReadDB().Query pattern
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/ai"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/voiceprint"

	_ "modernc.org/sqlite" // register SQLite driver
)

// StartupRecovery is the half of InitDB that needs service semantics: it
// rewrites messages left mid-stream and records which sessions the restart
// interrupted. It runs only when InitDB is called with runFromServer set.
// An error aborts startup.
type StartupRecovery func() error

// doStartupRecovery is injected by the service package at init time. InitDB is
// also called from CLI subcommands and tests, where no recovery should run.
var doStartupRecovery StartupRecovery

// SetStartupRecovery installs the recovery hook. Passing nil disables it.
func SetStartupRecovery(fn StartupRecovery) { doStartupRecovery = fn }

// MigrationHooks carries the two WRITE HELPERS the data migrations call back
// into: writing the metadata ledger row and upserting a tool call live in the
// service package (db cannot import service — that would be a cycle). They are
// not migrations themselves; every migration body lives in this package (see
// data_migrations.go for the ordered list). The service package installs the
// hooks from an init function; InitDB refuses to run when one is missing.
type MigrationHooks struct {
	SaveMetadata   func(messageID int64, meta *ai.Metadata) error
	UpsertToolCall func(messageID int64, sessionID, toolID, name string, input []byte, output, status, summary string, done bool, durationMs int) error
}

var migrationHooks MigrationHooks

// SetMigrationHooks installs the two write helpers the migrations call back into.
// Called once from the service package's init.
func SetMigrationHooks(h MigrationHooks) { migrationHooks = h }

// missingMigrationHooks names the hooks that were not installed. InitDB refuses
// to run when any is missing: a nil hook used to mean "skip and record as
// applied", which permanently lost the data conversion for that migration while
// startup looked healthy.
func missingMigrationHooks() []string {
	var missing []string
	if migrationHooks.SaveMetadata == nil {
		missing = append(missing, "SaveMetadata")
	}
	if migrationHooks.UpsertToolCall == nil {
		missing = append(missing, "UpsertToolCall")
	}
	return missing
}

// InstallNoopMigrationHooksForTest lets tests that only exercise the schema or
// the ledger run InitDB without the service package. It is a deliberate opt-out:
// the hooks do nothing, so a migration that needs them is recorded without
// converting anything.
func InstallNoopMigrationHooksForTest() {
	SetMigrationHooks(MigrationHooks{
		SaveMetadata: func(int64, *ai.Metadata) error { return nil },
		UpsertToolCall: func(int64, string, string, string, []byte, string, string, string, bool, int) error {
			return nil
		},
	})
}

func saveMetadata(messageID int64, meta *ai.Metadata) error {
	if migrationHooks.SaveMetadata == nil {
		return nil
	}
	return migrationHooks.SaveMetadata(messageID, meta)
}

func upsertToolCall(messageID int64, sessionID, toolID, name string, input json.RawMessage, output, status, summary string, done bool, durationMs int) error {
	if migrationHooks.UpsertToolCall == nil {
		return nil
	}
	return migrationHooks.UpsertToolCall(messageID, sessionID, toolID, name, input, output, status, summary, done, durationMs)
}

// schemaMigrationsDDL 是「已应用迁移」的台账。数据转换类迁移无法用列探针
// 判断是否已完成（它们的守卫是 LIKE 扫描 + NOT EXISTS，而某些行按设计永远
// 无法转换），所以改为按名字记账：跑完一次就不再重扫。
//
// 加列 / 建索引类迁移不在这里记账——它们已由 pragma_table_info / sqlite_master
// 探针天然只跑一次，且探针比台账更能反映真实 schema（例如用户手工 DROP 过列）。
const schemaMigrationsDDL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    name       TEXT PRIMARY KEY,
    applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);`

const (
	migMetadataFromContent  = "2026-09-29_migrate_metadata_from_content"
	migToolCallsFromContent = "2026-09-29_migrate_tool_calls_from_content"
	migThinkingFromContent  = "2026-09-29_migrate_thinking_from_content"
	migEffortPickFlag       = "2026-10-18_mark_legacy_effort_picks"
	migUsageLedgerHeal      = "2026-10-19_heal_usage_ledger"
	migLedgerWallClock      = "2026-10-25_backfill_ledger_wall_clock"
	migGroupMemberDisabled  = "2026-10-28_group_member_disabled"
	migBlankThinking        = "2026-11-13_drop_blank_thinking_blocks"
	migTaskExecMessageID    = "2026-11-29_backfill_task_execution_message_id"
	migChatPreviews         = "2026-12-02_backfill_chat_message_previews"
	migDropChatSummaries    = "2026-12-02_drop_chat_summaries"
	migForgeEventKeys       = "2026-12-19_forge_event_kind_scoped_keys"
	migLegacyFilesColumn    = "2026-12-19_normalize_legacy_files_column"
	migLiveNoteArtifactSt   = "2026-12-19_backfill_live_notes_artifacts"
	migCardSettlements      = "2026-12-20_card_settlements"
	// 名字里的日期是「这一版逻辑」的日期，不是功能上线的日期：上一版
	// （2026-12-20_interactive_tool_cards）只看块里的 input，对已被
	// migToolCallsFromContent 瘦身的老库整批放弃，而记账是「跑过一次就不再
	// 跑」。换名让那些库重跑一遍；本迁移幂等（扫的是块里的工具名，转完就没
	// 了），重跑安全。
	migInteractiveToolCards = "2026-12-21_interactive_tool_cards"
	// 把 agents 的 AI 事实搬到 harnesses 行，专家改用 harness_id。
	migHarnessSplit = "2026-12-21_harness_split"
)

func ensureSchemaMigrationsTable() error {
	_, err := store.WriteExec(schemaMigrationsDDL)
	return err
}

// isMigrationApplied 报告某个具名迁移是否已成功记账。
func isMigrationApplied(name string) bool {
	var n int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM schema_migrations WHERE name = ?", name,
	).Scan(&n); err != nil {
		// 读失败按「未应用」处理：宁可重跑一次（幂等迁移无副作用），
		// 也不要因为一次读错误永久跳过迁移。
		slog.Warn("schema_migrations: probe failed", "name", name, "err", err)
		return false
	}
	return n > 0
}

// markMigrationApplied 记账。INSERT OR IGNORE 使并发/重复调用安全。
func markMigrationApplied(name string) {
	if _, err := store.WriteExec(
		"INSERT OR IGNORE INTO schema_migrations (name) VALUES (?)", name,
	); err != nil {
		slog.Warn("schema_migrations: mark failed", "name", name, "err", err)
	}
}

// runOnce 只在 name 未记账时执行 fn。fn 返回 true 表示「本轮已完成」——包括
// 「没有需要转换的行」和「扫描循环正常跑完但留下了按设计无法转换的行」两种
// 情况。返回 false 表示硬失败（查询/事务错误），此时不记账，下次启动重试。
// runOnce 跑一条按名字记账的迁移，返回「这条已经完成」。
//
// 已经记过账的算完成；fn 返回 true 才记账；返回 false 表示没跑完（不记账，
// 下次启动重试）。调用方据此决定能不能继续做破坏性的收尾动作。
func runOnce(name string, fn func() bool) bool {
	if isMigrationApplied(name) {
		return true
	}
	if fn() {
		markMigrationApplied(name)
		return true
	}
	slog.Warn("migration did not complete; will retry on next start", "name", name)
	return false
}

// ResetSchemaMigrationsForTest 清空台账，让测试能重新走迁移路径。
func ResetSchemaMigrationsForTest() {
	_, _ = store.WriteExec("DELETE FROM schema_migrations")
}

// InitDB initializes the SQLite database with latest schema.
// When runFromServer is true (server startup), orphaned streaming messages
// from previous crashes are cleaned up. When false (CLI subcommand), cleanup

func InitDB(runFromServer ...bool) error { //nolint:gocognit,gocyclo // multi-table schema migration
	// Fail closed: a missing hook used to mean "this migration is done", which
	// silently skipped the conversion. The service package installs them from
	// its init(), so any caller that bypasses it is a bug, not a supported mode.
	if missing := missingMigrationHooks(); len(missing) > 0 {
		return fmt.Errorf("db.InitDB: migration hooks not installed (%s); call db.SetMigrationHooks from the service package", strings.Join(missing, ", "))
	}
	isServerStartup := len(runFromServer) > 0 && runFromServer[0]
	if isServerStartup && doStartupRecovery == nil {
		return fmt.Errorf("db.InitDB: startup recovery hook not installed; call db.SetStartupRecovery from the service package")
	}

	dbDir := model.DataDir
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return fmt.Errorf("failed to create db directory: %w", err)
	}

	dbPath := filepath.Join(dbDir, "ClawBench.db")
	// Open (or re-open) both connection pools and apply the PRAGMAs. Open closes
	// any previously opened handles first, so InitDB may be called more than once
	// (migration rerun tests, restart flows) without leaking the old pool. The
	// read pool is opened up front so every reader below can use store.ReadDB()
	// from the first statement.
	if err := store.Open(dbPath); err != nil {
		return err
	}
	var err error

	// 迁移台账：数据转换类迁移按名字记账，只跑一次。
	if err := ensureSchemaMigrationsTable(); err != nil {
		return fmt.Errorf("failed to create schema_migrations: %w", err)
	}

	// Pre-migration: add columns that must exist before createTables runs
	// (because createTables creates indexes referencing these columns).
	// Only apply when the table already exists (upgrading from an older schema).
	// chat_history.indexed — added for RAG indexing progress tracking
	var chatHistoryExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_history'").Scan(&chatHistoryExists)
	if chatHistoryExists > 0 {
		var hasIndexed int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name='indexed'").Scan(&hasIndexed)
		if hasIndexed == 0 {
			if _, err := store.WriteExec("ALTER TABLE chat_history ADD COLUMN indexed INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add indexed column: %w", err)
			}
		}

		// chat_history.external_message_id — external ACP messageId for incremental ACP sync dedup
		var hasExternalMsgID int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name='external_message_id'").Scan(&hasExternalMsgID)
		if hasExternalMsgID == 0 {
			if _, err := store.WriteExec("ALTER TABLE chat_history ADD COLUMN external_message_id TEXT DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add external_message_id column: %w", err)
			}
		}

		// chat_history.completed_at — when the assistant reply finished streaming
		// (streaming=1 -> 0). NULL for user messages and for rows finalized
		// before this column existed.
		//
		// The unread check compares a reply's timestamp against
		// chat_sessions.last_read_at. Using created_at is wrong for a reply:
		// created_at is stamped when the turn STARTS (the streaming placeholder
		// row is inserted up front), while the reply only becomes visible to the
		// user minutes later when it is finalized. Reading the session while its
		// turn is still running therefore pushes last_read_at past created_at,
		// and the finished reply can never be unread again — the completion
		// popup fires but no badge ever appears. completed_at fixes the
		// comparison by timestamping the moment the reply actually landed.
		//
		// No backfill: rows predating the column keep completed_at NULL and the
		// unread queries fall back to created_at via COALESCE, which is exactly
		// the old behavior for them.
		var hasCompletedAt int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name='completed_at'").Scan(&hasCompletedAt)
		if hasCompletedAt == 0 {
			if _, err := store.WriteExec("ALTER TABLE chat_history ADD COLUMN completed_at DATETIME"); err != nil {
				return fmt.Errorf("failed to add completed_at column: %w", err)
			}
		}
	}

	// Pre-migration: rename chat_sessions.deleted to archived.
	// Session "delete" is actually an archive; the column name
	// should reflect that. Must run before createTables because its indexes
	// reference the archived column. SQLite RENAME COLUMN also rewrites any
	// index definitions referencing the old column name.
	//
	// Databases from before soft-delete existed carry NEITHER `deleted` nor
	// `archived` (the RENAME below only fires when `deleted` is present), so add
	// `archived` directly for them — createTables' idx_sessions_type and
	// idx_sessions_order reference it and would otherwise abort the Exec.
	var hasSessionDeleted int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='deleted'").Scan(&hasSessionDeleted)
	if hasSessionDeleted > 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions RENAME COLUMN deleted TO archived"); err != nil {
			return fmt.Errorf("failed to rename chat_sessions.deleted to archived: %w", err)
		}
		slog.Info("renamed chat_sessions.deleted column to archived")
	} else {
		var hasArchived int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='archived'").Scan(&hasArchived)
		if hasArchived == 0 {
			var sessionsExists int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_sessions'").Scan(&sessionsExists)
			if sessionsExists > 0 {
				if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN archived INTEGER NOT NULL DEFAULT 0"); err != nil {
					return fmt.Errorf("failed to add chat_sessions.archived: %w", err)
				}
			}
		}
	}

	// Pre-migration: add project_meta.forge_bind_opt_out before createTables runs.
	// The CREATE TABLE below is a no-op on an existing database, so the column
	// would never appear there. On a fresh database the table does not exist yet
	// and the CREATE TABLE (which now includes the column) covers it — hence the
	// existence guard rather than an unconditional ALTER.
	var projectMetaExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='project_meta'").Scan(&projectMetaExists)
	if projectMetaExists > 0 {
		var hasCol int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('project_meta') WHERE name='forge_bind_opt_out'").Scan(&hasCol)
		if hasCol == 0 {
			if _, err := store.WriteExec("ALTER TABLE project_meta ADD COLUMN forge_bind_opt_out INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add project_meta.forge_bind_opt_out column: %w", err)
			}
		}
	}

	// Pre-migration: providers.wire_api. The CREATE TABLE is a no-op on an
	// existing database, so the column would never appear there; a fresh one
	// gets it from the DDL. Existing rows default to "responses", which is what
	// the codex block always wrote before the column existed.
	var providersExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='providers'").Scan(&providersExists)
	if providersExists > 0 {
		var hasWireAPI int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='wire_api'").Scan(&hasWireAPI)
		if hasWireAPI == 0 {
			if _, err := store.WriteExec("ALTER TABLE providers ADD COLUMN wire_api TEXT NOT NULL DEFAULT 'responses'"); err != nil {
				return fmt.Errorf("failed to add providers.wire_api: %w", err)
			}
		}
		// providers.deployment: the edition of the backend's own service an
		// own-service provider talks to. Empty means the default edition, which
		// is exactly what every existing row was doing before the column.
		var hasDeployment int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='deployment'").Scan(&hasDeployment)
		if hasDeployment == 0 {
			if _, err := store.WriteExec("ALTER TABLE providers ADD COLUMN deployment TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add providers.deployment: %w", err)
			}
		}
		// providers.backend: which backend an own-service (private) row belongs
		// to. Four backends share that protocol, so without it a Cursor key
		// could be bound to a CodeBuddy agent.
		var hasBackend int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='backend'").Scan(&hasBackend)
		if hasBackend == 0 {
			if _, err := store.WriteExec("ALTER TABLE providers ADD COLUMN backend TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add providers.backend: %w", err)
			}
			// Existing rows can only be attributed when the agents bound to them
			// agree on one backend; otherwise they stay unassigned and the user
			// picks the owner the next time the account is saved.
			//
			// The vendor comes from the agent's HARNESS row now (the split moved
			// agents.backend there). This backfill runs before MigrateHarnessSplit
			// on an upgrading database, so the join falls back to the legacy
			// agents.backend column when harnesses is still empty.
			var agentsExists int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='agents'").Scan(&agentsExists)
			if agentsExists > 0 {
				vendorExpr := "a.backend"
				if tableHasColumn("agents", "harness_id") && !tableHasColumn("agents", "backend") {
					vendorExpr = "(SELECT h.vendor FROM harnesses h WHERE h.id = a.harness_id)"
				}
				if _, err := store.WriteExec(`UPDATE providers SET backend = COALESCE((
					SELECT MIN(` + vendorExpr + `) FROM agents a WHERE a.provider_id = providers.id
					HAVING COUNT(DISTINCT ` + vendorExpr + `) = 1
				), '') WHERE protocol = 'private'`); err != nil {
					return fmt.Errorf("failed to backfill providers.backend: %w", err)
				}
			}
		}
		// providers.kind: custom (a service the user configured) vs official
		// (the backend vendor's own token, shown as "<Backend> 官方 Token").
		// Existing private rows are own-service credentials, so they are
		// official; everything else stays custom.
		var hasProviderKind int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='kind'").Scan(&hasProviderKind)
		if hasProviderKind == 0 {
			if _, err := store.WriteExec("ALTER TABLE providers ADD COLUMN kind TEXT NOT NULL DEFAULT 'custom'"); err != nil {
				return fmt.Errorf("failed to add providers.kind: %w", err)
			}
			if _, err := store.WriteExec("UPDATE providers SET kind = 'official' WHERE protocol = 'private' AND backend != ''"); err != nil {
				return fmt.Errorf("failed to backfill providers.kind: %w", err)
			}
		}
	}
	// indexes it. A database can hold file_shares WITHOUT any project-scoped
	// chat table (an install that only ever used file sharing), in which case the
	// projects migration above does not run and CREATE TABLE IF NOT EXISTS leaves
	// the legacy table untouched — so its index would reference a missing column
	// and abort the whole Exec.
	var fileSharesExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='file_shares'").Scan(&fileSharesExists)
	if fileSharesExists > 0 {
		var hasShareProject int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('file_shares') WHERE name='project_id'").Scan(&hasShareProject)
		if hasShareProject == 0 {
			if _, err := store.WriteExec("ALTER TABLE file_shares ADD COLUMN project_id INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add file_shares.project_id column: %w", err)
			}
		}
	}

	// Pre-migration: make sure the quick-command / quick-send tables carry
	// project_id before createTables builds idx_quick_commands_auto_execute over
	// it.
	//
	// These two tables are the one project-scoped pair that migrateProjectsToIDs
	// cannot cover on its own. That migration converts a table only when it finds
	// a project_path column; a database from before project scoping entirely
	// (terminal_quick_commands/chat_quick_send existed but had neither
	// project_path nor project_id) is therefore skipped. Yet the same migration
	// unconditionally DROPs idx_quick_commands_auto_execute (it is in
	// legacyProjectPathIndexes, to free the column for the DROP COLUMN on tables
	// that DO have project_path). With the old index gone, the CREATE UNIQUE
	// INDEX IF NOT EXISTS below no longer short-circuits on the name, so it
	// resolves COALESCE(project_id, 0) against a table that never got the column
	// and aborts the whole multi-statement Exec — the server refuses to start
	// (main exits on an InitDB error). migrateQuickProjectScope() runs too late
	// for this: it is called after createTables.
	//
	// Guarded on BOTH columns being absent: when project_path is present,
	// migrateProjectsToIDs (below) adds project_id itself, and adding it here too
	// would make that ALTER fail with a duplicate-column error.
	for _, c := range []struct{ table, ddl string }{
		{"terminal_quick_commands", "ALTER TABLE terminal_quick_commands ADD COLUMN project_id INTEGER DEFAULT NULL"},
		{"chat_quick_send", "ALTER TABLE chat_quick_send ADD COLUMN project_id INTEGER DEFAULT NULL"},
	} {
		var tblExists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", c.table).Scan(&tblExists)
		if tblExists == 0 {
			continue
		}
		var cols int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name IN ('project_id','project_path')", c.table,
		).Scan(&cols)
		if cols == 0 {
			if _, err := store.WriteExec(c.ddl); err != nil {
				return fmt.Errorf("failed to add %s.project_id column: %w", c.table, err)
			}
		}
	}

	// Pre-migration: replace every project *path* column with a project *id*,
	// backed by the new projects registry.
	//
	// This MUST run before createTables: createTables is a no-op for existing
	// tables (CREATE TABLE IF NOT EXISTS) but its CREATE INDEX statements still
	// run and now name project_id, so on an old database they would reference a
	// column that does not exist and abort the whole Exec. Same hazard the
	// chat_history.indexed and chat_metadata blocks above handle.
	//
	// Detected by ANY project-scoped table still carrying project_path: a fresh
	// install creates them with project_id already, so it skips this entirely.
	// Checking every candidate rather than just chat_history matters because a
	// database can hold a subset of the tables (a test fixture, or an install
	// that only ever used file sharing), and createTables would then abort on
	// the missing project_id column of whichever table does exist.
	var hasLegacyProjectPath int
	for _, tbl := range legacyProjectPathTables {
		var n int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name='project_path'", tbl,
		).Scan(&n)
		if n > 0 {
			hasLegacyProjectPath = 1
			break
		}
	}
	if hasLegacyProjectPath > 0 {
		if err := migrateProjectsToIDs(); err != nil {
			return fmt.Errorf("failed to migrate project paths to ids: %w", err)
		}
	}

	// Pre-migration: add the chat_metadata ledger attribution columns before
	// createTables runs. On an existing database the CREATE TABLE below is a
	// no-op, so the new index on (project_id, created_at) would reference a
	// column that does not exist yet and abort the whole multi-statement Exec,
	// breaking startup. Mirrors the chat_history.indexed handling above.
	var chatMetadataExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_metadata'").Scan(&chatMetadataExists)
	if chatMetadataExists > 0 {
		for _, col := range []struct{ name, ddl string }{
			{"project_id", "ALTER TABLE chat_metadata ADD COLUMN project_id INTEGER DEFAULT 0"},
			{"backend", "ALTER TABLE chat_metadata ADD COLUMN backend TEXT DEFAULT ''"},
			{"agent_id", "ALTER TABLE chat_metadata ADD COLUMN agent_id TEXT DEFAULT ''"},
			{"clawbench_session_id", "ALTER TABLE chat_metadata ADD COLUMN clawbench_session_id TEXT DEFAULT ''"},
		} {
			var hasCol int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_metadata') WHERE name=?", col.name).Scan(&hasCol)
			if hasCol == 0 {
				if _, err := store.WriteExec(col.ddl); err != nil {
					return fmt.Errorf("failed to add chat_metadata.%s column: %w", col.name, err)
				}
			}
		}
	}

	// Pre-migration: group-chat columns. On an existing database the CREATE
	// TABLE below is a no-op, so the new idx_sessions_group index would
	// reference a column that does not exist yet and abort the whole
	// multi-statement Exec, breaking startup. Add the columns first.
	// (chatHistoryExists is declared in the earlier pre-migration block above.)
	if chatHistoryExists > 0 {
		for _, col := range []struct{ name, ddl string }{
			{"agent_id", "ALTER TABLE chat_history ADD COLUMN agent_id TEXT DEFAULT ''"},
			// injected marks a user message that was injected into the RUNNING
			// assistant reply (mid-turn steering) rather than starting its own
			// turn. The frontend renders a "回复已并入上一轮" hint on such a
			// bubble — needed because a merge-only injection (claude/codex)
			// leaves the bubble AFTER the still-streaming reply with nothing
			// following it, which reads as "sent but ignored".
			{"injected", "ALTER TABLE chat_history ADD COLUMN injected INTEGER NOT NULL DEFAULT 0"},
		} {
			var hasCol int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name=?", col.name).Scan(&hasCol)
			if hasCol == 0 {
				if _, err := store.WriteExec(col.ddl); err != nil {
					return fmt.Errorf("failed to add chat_history.%s: %w", col.name, err)
				}
			}
		}
	}
	var chatSessionsExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_sessions'").Scan(&chatSessionsExists)
	if chatSessionsExists > 0 {
		var hasGroupID int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='group_id'").Scan(&hasGroupID)
		if hasGroupID == 0 {
			if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN group_id TEXT DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add chat_sessions.group_id: %w", err)
			}
		}
		// session_type predates the automatic migration path: it was introduced
		// together with idx_sessions_type but its backfill shipped only as the
		// one-time "clawbench migrate" CLI subcommand (since removed), so a
		// database from before that feature was never upgraded by simply
		// starting the server. createTables' CREATE INDEX idx_sessions_type
		// references the column, so without this ALTER an upgrade aborts the
		// whole Exec and the server refuses to start.
		//
		// The chat_sessions rebuild in migrateProjectsToIDs cannot cover this:
		// it copies only the source table's existing columns, so a table that
		// never had session_type stays without it.
		var hasSessionType int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='session_type'").Scan(&hasSessionType)
		if hasSessionType == 0 {
			if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN session_type TEXT NOT NULL DEFAULT 'chat'"); err != nil {
				return fmt.Errorf("failed to add chat_sessions.session_type: %w", err)
			}
		}
	}

	// Pre-migration: group_pending_bcc.sender_role / sender_name. The CREATE
	// TABLE below is a no-op on an existing database, so an upgraded install
	// would keep the two-column table and every INSERT naming the new columns
	// would fail. Add them first (same shape as the chat_history block above).
	// Existing rows keep '' for both: pendingBccHeader falls back to the old
	// "主持人密送给你" wording for an empty role, so an undelivered note written
	// before the upgrade still reads correctly.
	var pendingBccExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='group_pending_bcc'").Scan(&pendingBccExists)
	if pendingBccExists > 0 {
		for _, col := range []struct{ name, ddl string }{
			{"sender_role", "ALTER TABLE group_pending_bcc ADD COLUMN sender_role TEXT NOT NULL DEFAULT ''"},
			{"sender_name", "ALTER TABLE group_pending_bcc ADD COLUMN sender_name TEXT NOT NULL DEFAULT ''"},
		} {
			var hasCol int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('group_pending_bcc') WHERE name=?", col.name).Scan(&hasCol)
			if hasCol == 0 {
				if _, err := store.WriteExec(col.ddl); err != nil {
					return fmt.Errorf("failed to add group_pending_bcc.%s: %w", col.name, err)
				}
			}
		}
	}

	// Pre-migration: task_executions.session_id / status. Same story as
	// chat_sessions.session_type above: the columns replaced the old `content`
	// column in the same reshape, whose backfill shipped only as the one-time
	// "clawbench migrate" CLI subcommand (since removed). createTables'
	// CREATE INDEX idx_executions_session references session_id, so an older
	// database would abort the whole Exec without these.
	var taskExecutionsExists int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='task_executions'").Scan(&taskExecutionsExists)
	if taskExecutionsExists > 0 {
		for _, col := range []struct{ name, ddl string }{
			{"session_id", "ALTER TABLE task_executions ADD COLUMN session_id TEXT NOT NULL DEFAULT ''"},
			{"status", "ALTER TABLE task_executions ADD COLUMN status TEXT NOT NULL DEFAULT 'completed'"},
			{"workflow_run_id", "ALTER TABLE task_executions ADD COLUMN workflow_run_id TEXT NOT NULL DEFAULT ''"},
		} {
			var hasCol int
			_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('task_executions') WHERE name=?", col.name).Scan(&hasCol)
			if hasCol == 0 {
				if _, err := store.WriteExec(col.ddl); err != nil {
					return fmt.Errorf("failed to add task_executions.%s column: %w", col.name, err)
				}
			}
		}
	}

	// Create tables with latest schema
	_, err = store.WriteExec(`
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			-- role='system' carries group-chat system events (member joins and
			-- leaves). It is NOT an AI reply: the unread subquery counts only
			-- role='assistant', so system events never register as unread.
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			-- preview is the conversation-index line for an assistant reply,
			-- derived from its conclusion at write time so reading the index
			-- never parses every message body. Empty for user/system rows.
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			-- injected=1 marks a user message that joined the RUNNING assistant
			-- reply (mid-turn steering) instead of starting its own turn; the
			-- frontend shows a "回复已并入上一轮" hint on it.
			injected INTEGER NOT NULL DEFAULT 0,
			-- source names the producer of a message that was not typed by the
			-- user here: 'scheduled' for a task run posted into this
			-- conversation ("in-chat" mode). Empty for everything else.
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			external_message_id TEXT DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			-- deleted_at marks a conversation the user DELETED. Delete is a soft
			-- delete: the row keeps archived=1 (so every existing "visible
			-- session" query already hides it) and waits for the cleanup worker
			-- to hard-delete it after the retention period. Archived sessions
			-- have archived=1 with deleted_at NULL and are kept forever.
			deleted_at DATETIME,
			-- disabled marks a group MEMBER row the user has disabled (禁用): it
			-- stays a full member — its row, context window and history are
			-- untouched — but the orchestrator never schedules it to speak.
			-- Re-enabling is a plain flag flip, so a member disabled for a while
			-- resumes with everything that happened in between (its cursor was
			-- never advanced while disabled, so its next turn injects the whole
			-- backlog). Always 0 for non-member rows.
			disabled INTEGER NOT NULL DEFAULT 0,
			-- removed marks a group MEMBER row the user deleted (移出群聊). The
			-- row is kept so its past speech in the group timeline still
			-- resolves to its own name/avatar (chat_history.agent_id points at
			-- this row), but the member is gone from the roster, the @-mention
			-- menu and every scheduling path. Unlike disabled it is one-way:
			-- re-adding the same agent creates a NEW instance. Always 0 for
			-- non-member rows.
			removed INTEGER NOT NULL DEFAULT 0,
			last_read_at DATETIME,
			-- awaiting_user_at marks a GROUP session whose last finished turn
			-- handed the floor back to the human and that the user has not read
			-- yet. It is a FLAG, not a watermark: set when the turn ends, cleared
			-- by UpdateLastRead. Group unread is therefore "is the group waiting
			-- on me" (0 or 1), never a count of member speeches — see
			-- unreadCountSubquery. Always NULL for non-group sessions.
			awaiting_user_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
		CREATE INDEX IF NOT EXISTS idx_sessions_group ON chat_sessions(group_id, session_type);
		-- Private notes (密送) whose target was NOT named in the round that
		-- carried them. A note is delivered with its target's next turn, so a
		-- host can "hand everyone a word, then call on one player first"
		-- (the Who-Is-The-Spy setup). Rows are DELETED on successful delivery;
		-- a failed/cancelled turn leaves them for the next attempt (decision
		-- #69 semantics). target_name is the trimmed display name; the human
		-- user is addressed by the reserved name 'User'.
		--
		-- sender_role / sender_name attribute the note. Without them every note
		-- rendered as "主持人密送给你", which mis-attributed a free-mode member's
		-- note AND the user's own note to the host.
		CREATE TABLE IF NOT EXISTS group_pending_bcc (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id      TEXT NOT NULL,
			target_name   TEXT NOT NULL,
			content       TEXT NOT NULL,
			sender_role   TEXT NOT NULL DEFAULT '',
			sender_name   TEXT NOT NULL DEFAULT '',
			created_at    DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_group_pending_bcc ON group_pending_bcc(group_id, target_name, id);
		CREATE TABLE IF NOT EXISTS recent_projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			is_default INTEGER NOT NULL DEFAULT 0,
			UNIQUE(project_id)
		);
		-- The project registry. Every project-scoped table stores project_id
		-- (an integer) instead of the project path, so renaming or moving a
		-- project directory is a single UPDATE here rather than a rewrite of
		-- every table. path is canonical (see store.NormalizeProjectPath), and
		-- UNIQUE(path) is what collapses two spellings of one directory.
		--
		-- forge_bind_opt_out is folded in from the former project_meta table,
		-- which had exactly one live column; its next_session_number was dead.
		--
		-- No foreign key is declared from the other tables: project_id = 0 is a
		-- reserved sentinel (global tags, unattributable file shares) that has
		-- no row here. See store.ProjectsDDL in projects.go.
		CREATE TABLE IF NOT EXISTS projects (
			id                 INTEGER PRIMARY KEY AUTOINCREMENT,
			path               TEXT NOT NULL,
			forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
			created_at         DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at         DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(path)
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
			session_id TEXT DEFAULT '',
			target_session_id TEXT NOT NULL DEFAULT '',
			-- workflow tasks: target_kind='workflow' runs a workflow instead of
			-- a prompt; workflow_id is required in that case.
			target_kind TEXT NOT NULL DEFAULT 'prompt',
			workflow_id TEXT NOT NULL DEFAULT '',
			status TEXT DEFAULT 'active',
			repeat_mode TEXT DEFAULT 'unlimited',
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
			event_url TEXT NOT NULL DEFAULT '',
			event_summary TEXT NOT NULL DEFAULT '',
			script_exit_code INTEGER,
			script_stdout TEXT NOT NULL DEFAULT '',
			script_stderr TEXT NOT NULL DEFAULT '',
			script_duration_ms INTEGER NOT NULL DEFAULT 0,
			restart_interrupted INTEGER NOT NULL DEFAULT 0,
			-- links a task execution to the workflow run it started (empty for
			-- prompt tasks). The workflow engine settles the row and sends the
			-- notification, because the trigger returns before the run ends.
			workflow_run_id TEXT NOT NULL DEFAULT '',
			-- message_id pins this run to the assistant reply it produced. Without
			-- it, every run in the same conversation resolves to the LATEST
			-- assistant message, so an in-chat task's whole history shows the
			-- newest answer. 0 means "not recorded" (older rows, script-only
			-- runs); the query falls back to the latest message for those.
			message_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);

		-- Create indexes for efficient queries
		CREATE INDEX IF NOT EXISTS idx_executions_task ON task_executions(task_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_history_session ON chat_history(project_id, backend, session_id, created_at);
		CREATE INDEX IF NOT EXISTS idx_sessions_project_backend ON chat_sessions(project_id, backend);
		CREATE INDEX IF NOT EXISTS idx_executions_session ON task_executions(session_id);
		CREATE INDEX IF NOT EXISTS idx_sessions_type ON chat_sessions(session_type, project_id, archived);

		-- Covering index for session-based queries (GetChatMessageCount, GetAssistantMessageCount,
		-- unread subquery, GetChatHistoryPaged) — avoids full table scan through large content rows.
		CREATE INDEX IF NOT EXISTS idx_history_session_id ON chat_history(session_id, role, streaming, created_at);
		-- Serves the "whole session, oldest first" read (GetMessagesBySessionIDRaw,
		-- the built-in agent's per-turn replay) with a seek AND an ordered scan.
		--
		-- Without it the planner picks idx_history_indexing(streaming) — one
		-- equality column — and scans EVERY finalized message in the database,
		-- then filters by session_id and sorts. Measured on the real DB: 0.10s
		-- per turn, versus under 5ms with this index. The cost grew with the
		-- whole table, not with the session.
		--
		-- streaming is included so the index itself answers the predicate, and
		-- the implicit rowid (id) makes ORDER BY id a forward scan instead of a
		-- temp B-tree.
		CREATE INDEX IF NOT EXISTS idx_history_session_stream ON chat_history(session_id, streaming);
		-- Index for task listing by project
		CREATE INDEX IF NOT EXISTS idx_tasks_project ON scheduled_tasks(project_id, created_at DESC);
		-- Covering index for unread count subquery in GetSessions/GetSessionsPaged:
		-- WHERE project_id = ? AND role = 'assistant' AND streaming = 0 AND created_at > ?
		-- Without this, the unread subquery can only use the project_id prefix of idx_history_session,
		-- requiring a full scan of all messages in the project to filter by role and streaming.
		CREATE INDEX IF NOT EXISTS idx_history_unread ON chat_history(project_id, role, streaming, created_at);
		-- Covering index for the PER-SESSION unread count subquery (GetSessions,
		-- GetSessionsPaged, GetOverviewSessions). Those queries ask "how many unread
		-- replies does THIS session have", so session_id must lead.
		--
		-- session_id must come first, and that is the whole point of this index.
		-- idx_history_unread leads with project_id, and the moment the subquery
		-- mentions project_id (which it must — a message row's project_id is
		-- not guaranteed to equal its session's, see the ISS-420 note below) the
		-- planner prefers idx_history_unread and rescans the whole project for
		-- EVERY listed session. That turned a 0.0ms seek into a 186ms scan.
		--
		-- The column list stops at project_id deliberately. Adding completed_at
		-- or created_at (to make it fully covering) was measured to be no faster
		-- (0.01ms either way — the seek already narrows to a handful of rows), and
		-- it BREAKS the completed_at migration: SQLite refuses
		-- "ALTER TABLE ... DROP COLUMN completed_at" while any index references
		-- that column, and TestSchema_CompletedAtMigration simulates exactly that
		-- pre-completed_at database. Keep this list to columns that migrations
		-- never drop.
		--
		-- NOTE: the equality on h.project_id = s.project_id is kept even though
		-- it is redundant for rows written by current code. Historic rows can
		-- disagree (messages persisted under the cookie's project rather than the
		-- session's), and dropping the predicate would count those as unread here
		-- while UpdateLastRead anchors on a different set — the two sides must
		-- agree or the badge never clears.
		CREATE INDEX IF NOT EXISTS idx_history_sess_unread ON chat_history(session_id, role, streaming, project_id);
		-- Covering index for RAG indexing progress queries:
		-- TotalMessageCount (WHERE streaming = 0) and IndexedMessageCount (WHERE indexed = 1 AND streaming = 0)
		CREATE INDEX IF NOT EXISTS idx_history_indexing ON chat_history(streaming, indexed);

		-- Queued (pending) user messages, held OUTSIDE chat_history until the
		-- drain loop picks them up.
		--
		-- A queued message is materialized into chat_history only when it is
		-- dequeued (or injected mid-turn). That is what makes DB id order equal
		-- conversational order: the user row gets its id immediately before the
		-- assistant reply it produces, so no reply-anchoring token is needed.
		-- Previously a queued message was a chat_history row with queued=1,
		-- persisted at ENQUEUE time (before its reply existed), which forced a
		-- queue_id anchor through the whole stack.
		--
		-- UNIQUE(session_id, queue_id) makes the client-generated queue id a real
		-- identity key: the frontend addresses a queued message by it (cancel /
		-- inject) and the backend echoes it back on user_message.
		CREATE TABLE IF NOT EXISTS queued_messages (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id   TEXT NOT NULL,
			project_id   INTEGER NOT NULL,
			backend      TEXT NOT NULL DEFAULT '',
			queue_id     TEXT NOT NULL,
			content      TEXT NOT NULL,
			files        TEXT,
			source       TEXT NOT NULL DEFAULT '',
			execution_id INTEGER NOT NULL DEFAULT 0,
			-- Manual send order within the session. 0 means "never explicitly
			-- ordered" (the upgrade migration backfills it to id, preserving the
			-- historical oldest-first behavior). Enqueue writes MAX+1; a drag
			-- rewrites 1..N. ORDER BY sort_order, id is what makes a reordered
			-- queue drain in the order the user sees.
			sort_order   INTEGER NOT NULL DEFAULT 0,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_queued_session ON queued_messages(session_id, id);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_queued_identity ON queued_messages(session_id, queue_id);

		-- Future-dated user messages ("send this at 12:30"), kept separate from
		-- queued_messages on purpose.
		--
		-- queued_messages means "the session is busy, send as soon as it frees
		-- up"; its claim path is what guarantees chat_history id order equals
		-- conversational order. A scheduled message instead has a send_at and its
		-- own lifecycle, and is handed to the SAME EnqueueAndMaybeStart entry as a
		-- manual send when its time comes — so it only ever enters queued_messages
		-- at delivery, never before.
		--
		-- send_at / sent_at / created_at are Unix seconds (INTEGER), not DATETIME:
		-- the due scan compares them with a bound integer, which cannot be thrown
		-- off by the driver's time formatting or by a mixed-zone stored string.
		--
		-- status: pending → sending → sent | failed; pending → cancelled. A
		-- conditional UPDATE (… WHERE status='pending') decides the cancel-vs-
		-- deliver race: whoever flips the row first wins, the loser sees 0 rows.
		CREATE TABLE IF NOT EXISTS scheduled_messages (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id   TEXT NOT NULL,
			project_id   INTEGER NOT NULL,
			backend      TEXT NOT NULL DEFAULT '',
			content      TEXT NOT NULL,
			files        TEXT,
			send_at      INTEGER NOT NULL,
			status       TEXT NOT NULL DEFAULT 'pending',
			error        TEXT NOT NULL DEFAULT '',
			created_at   INTEGER NOT NULL DEFAULT 0,
			sent_at      INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_scheduled_due ON scheduled_messages(status, send_at);
		CREATE INDEX IF NOT EXISTS idx_scheduled_session ON scheduled_messages(session_id, status, send_at);

		-- Tool call detail storage (input/output split from chat_history.content for performance)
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

		-- Thinking block detail storage (text split from chat_history.content for performance)
		-- seq: chunk sequence for incremental streaming persistence — the streaming
		-- flush appends delta segments (seq 0,1,2,...) instead of rewriting the full
		-- text each 500ms window. Readers concatenate rows ordered by seq. Finalize
		-- deletes all rows and rewrites a single seq=0 row with the complete text.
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
		-- Covering index for session list ORDER BY + cursor pagination:
		-- WHERE session_type = 'chat' AND project_id = ? AND archived = 0 ORDER BY created_at DESC, id DESC
		-- Without this, idx_sessions_type covers WHERE but requires a filesort for ORDER BY.
		CREATE INDEX IF NOT EXISTS idx_sessions_order ON chat_sessions(session_type, project_id, archived, created_at DESC, id DESC);

		CREATE TABLE IF NOT EXISTS forwarded_ports (
			local_port INTEGER PRIMARY KEY,
			port INTEGER NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http',
			direction TEXT NOT NULL DEFAULT 'forward',
			source TEXT NOT NULL DEFAULT 'manual',
			target_kind TEXT NOT NULL DEFAULT 'local',
			device_id TEXT NOT NULL DEFAULT '',
			serial_spec TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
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

		-- One auto_execute command per project scope: COALESCE(NULL->0) lets a
		-- single global command and one per project coexist. (0 is the reserved
		-- global-scope sentinel; see store.GlobalScopeProjectID.)
		CREATE UNIQUE INDEX IF NOT EXISTS idx_quick_commands_auto_execute
			ON terminal_quick_commands(COALESCE(project_id, 0), auto_execute)
			WHERE auto_execute = 1;

		CREATE TABLE IF NOT EXISTS terminal_key_config (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			type TEXT NOT NULL,
			key_id TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(type, key_id)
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

		-- Usage ledger. Deliberately has NO foreign key to chat_history: a row
		-- records tokens/cost that were actually consumed and must survive the
		-- session/message being deleted (hard-delete, rewind, ACP replay
		-- replace) so usage statistics never under-count. project_id/backend/
		-- agent_id are denormalized at write time so the stats query needs no
		-- join back to the (possibly deleted) session; agent_name is still
		-- resolved live via LEFT JOIN agents.
		--
		-- session_id holds the EXTERNAL ACP session id (may be empty for CLI
		-- agents); clawbench_session_id holds the ClawBench chat_sessions.id.
		CREATE TABLE IF NOT EXISTS chat_metadata (
			message_id INTEGER PRIMARY KEY,
			mode TEXT DEFAULT '',
			thinking_effort TEXT DEFAULT '',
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
			project_id INTEGER DEFAULT 0,
			backend TEXT DEFAULT '',
			agent_id TEXT DEFAULT '',
			clawbench_session_id TEXT DEFAULT '',
			-- cost_session_total is the raw CUMULATIVE cost the agent reported
			-- (ACP usage_update.cost is defined as the session running total).
			-- cost_usd holds the per-turn DELTA so SUM(cost_usd) is a true
			-- total; the raw value is kept so the next turn can diff against it
			-- even after a restart.
			cost_session_total REAL DEFAULT 0,
			cost_cumulative INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_model ON chat_metadata(model);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_created ON chat_metadata(created_at);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_project_created ON chat_metadata(project_id, created_at);

		-- Pending events for offline push notifications (added 2026-07)
		CREATE TABLE IF NOT EXISTS pending_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL UNIQUE,
			event_type TEXT NOT NULL,
			payload TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_event_id ON pending_events(event_id);
		CREATE INDEX IF NOT EXISTS idx_pending_expires ON pending_events(expires_at);
		CREATE INDEX IF NOT EXISTS idx_pending_created ON pending_events(created_at);

		-- Card settlements: the outcome of a user's interaction with a card.
		--   kind='answer'  — the structured answer to an answerable card
		--                   (ask / confirm). First write wins; answers holds the
		--                   JSON batch; state is settled / expired / cancelled.
		--   kind='action'  — the latest action on a content card (dismiss /
		--                   complete / reopen). verb is the action verb; later
		--                   actions replace the row.
		-- The next model request carries every undelivered row as a status
		-- notice, then marks it delivered.
		CREATE TABLE IF NOT EXISTS card_settlements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			card_id TEXT NOT NULL,
			tag TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'settled',
			verb TEXT NOT NULL DEFAULT '',
			answers TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			data TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			notified_at DATETIME
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_card_settlement_card ON card_settlements(session_id, card_id);
		CREATE INDEX IF NOT EXISTS idx_card_settlement_pending ON card_settlements(session_id, notified_at);

		-- DingTalk subscriber management (added 2026-07)
		CREATE TABLE IF NOT EXISTS dingtalk_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			conversation_id TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_dingtalk_user ON dingtalk_subscribers(user_id);

		-- Feishu subscriber management (added 2026-07)
		CREATE TABLE IF NOT EXISTS feishu_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			chat_id         TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_feishu_user ON feishu_subscribers(user_id);

		-- WeChat (iLink Bot) subscriber management (added 2026-10)
		CREATE TABLE IF NOT EXISTS wechat_subscribers (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id         TEXT NOT NULL UNIQUE,
			conversation_id TEXT NOT NULL DEFAULT '',
			user_name       TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'stream',
			context_token   TEXT NOT NULL DEFAULT '',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_wechat_user ON wechat_subscribers(user_id);

		-- Cluster cache: stores precomputed cluster results for quick-send suggestions
		CREATE TABLE IF NOT EXISTS message_clusters_cache (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			representative TEXT NOT NULL,
			variants TEXT NOT NULL,
			total_count INTEGER NOT NULL,
			representative_count INTEGER NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);

		-- Cluster meta: single-row (id=1) tracking computation state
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

		-- Conversation recommendations (推荐回复), persisted so recommendations
		-- generated while the client was offline can be shown later.
		CREATE TABLE IF NOT EXISTS chat_recommendations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			project_id INTEGER NOT NULL DEFAULT 0,
			message_id INTEGER NOT NULL DEFAULT 0,
			recommendation TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_chat_rec_session ON chat_recommendations(session_id, id);

		-- Public file share links (capability tokens). A row maps an opaque,
		-- unguessable token to an absolute file path. Public endpoints accept the
		-- token WITHOUT auth; removing the row revokes the link immediately.
		-- root confines the link to a directory (resolved at creation time,
		-- while the request is still authenticated); see dbschema.FileSharesDDL.
		--
		-- project_id scopes the management list to the project the file was
		-- shared FROM (so the "shared files" drawer matches the project-scoped
		-- "shared conversations" drawer). It is 0 when the share predates the
		-- column and could not be attributed. root stays a frozen PATH, not an
		-- id: it is the security boundary the unauthenticated read endpoints
		-- enforce, and resolving it through a mutable projects row would
		-- silently retarget a live link when a project is renamed.
		CREATE TABLE IF NOT EXISTS file_shares (
			token TEXT PRIMARY KEY,
			path TEXT NOT NULL,
			name TEXT NOT NULL,
			root TEXT NOT NULL DEFAULT '',
			project_id INTEGER NOT NULL DEFAULT 0,
			expires_at DATETIME,
			password_hash TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_file_shares_path ON file_shares(path);
		CREATE INDEX IF NOT EXISTS idx_file_shares_project ON file_shares(project_id);

		-- market_installs records where an installed market entry came from
		-- (source + item + version/hash), so an update check can tell whether a
		-- newer version exists. It is provenance only: the real state is the MCP
		-- config / skill directory / app directory. A missing row just means
		-- "installed before markets existed" or "added by hand".
		CREATE TABLE IF NOT EXISTS market_installs (
			kind TEXT NOT NULL,
			local_key TEXT NOT NULL,
			source_id TEXT NOT NULL,
			item_id TEXT NOT NULL,
			version TEXT NOT NULL DEFAULT '',
			hash TEXT NOT NULL DEFAULT '',
			installed_at INTEGER NOT NULL,
			checked_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (kind, local_key)
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create tables: %w", err)
	}

	// Unified connection manager: one global device/bridge identity table
	// (connection_devices). Old databases convert device_services rows into
	// bridge mappings on forwarded_ports, rewrite ssh_connections.via_service_id
	// to via_mapping_local_port, rebuild connection_devices without network_id,
	// and drop the retired network/service/audit tables. MUST run before the DDL
	// below: its CREATE UNIQUE INDEX names local_id, which an old table lacks.
	if err := migrateConnectionManagerSchema(); err != nil {
		return err
	}
	if _, err := store.WriteExec(dbschema.DeviceNetworkDDL); err != nil {
		return fmt.Errorf("failed to create connection device tables: %w", err)
	}

	// Forge repo bindings (GitHub / GitLab). Defined in project_forges.go as a
	// constant so tests share one source of truth for the schema.
	if _, err := store.WriteExec(dbschema.ProjectForgesDDL); err != nil {
		return fmt.Errorf("failed to create project_forges table: %w", err)
	}
	// Public conversation-share links (capability tokens). Defined in
	// session_shares.go as a constant so tests share one source of truth.
	if _, err := store.WriteExec(dbschema.SessionSharesDDL); err != nil {
		return fmt.Errorf("failed to create session_shares table: %w", err)
	}
	// Share access password (bcrypt hash). Empty means no password.
	if _, err := store.WriteExec(dbschema.ShareViewsDDL); err != nil {
		return fmt.Errorf("failed to create share_views table: %w", err)
	}
	// Link expiry (share.link_ttl_days). NULL means "never expires", which is
	// the right value for every row created before the setting existed.
	for _, m := range []struct{ table, col, stmt string }{
		{"file_shares", "expires_at", "ALTER TABLE file_shares ADD COLUMN expires_at DATETIME"},
		{"session_shares", "expires_at", "ALTER TABLE session_shares ADD COLUMN expires_at DATETIME"},
		{"file_shares", "password_hash", "ALTER TABLE file_shares ADD COLUMN password_hash TEXT NOT NULL DEFAULT ''"},
		{"session_shares", "password_hash", "ALTER TABLE session_shares ADD COLUMN password_hash TEXT NOT NULL DEFAULT ''"},
	} {
		var present int
		_ = store.ReadDB().QueryRow(
			fmt.Sprintf("SELECT COUNT(*) FROM pragma_table_info('%s') WHERE name = ?", m.table), m.col,
		).Scan(&present)
		if present > 0 {
			continue
		}
		if _, err := store.WriteExec(m.stmt); err != nil {
			return fmt.Errorf("failed to add %s.%s column: %w", m.table, m.col, err)
		}
	}
	// Migrate: queued_messages gained a manual sort order (the queue panel's
	// drag-to-reorder). The DDL above only helps a fresh database; an upgraded
	// one needs the column added, and every existing row backfilled to its id so
	// the queue keeps draining oldest-first until someone reorders it.
	//
	// Probed rather than recorded in schema_migrations (the repo's rule for
	// shape-only migrations: a column probe is self-healing). The backfill is
	// idempotent — a reordered queue has no 0 rows, so it updates nothing.
	{
		var hasSortOrder int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('queued_messages') WHERE name = 'sort_order'",
		).Scan(&hasSortOrder)
		if hasSortOrder == 0 {
			if _, err := store.WriteExec("ALTER TABLE queued_messages ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add queued_messages.sort_order: %w", err)
			}
		}
		if _, err := store.WriteExec("UPDATE queued_messages SET sort_order = id WHERE sort_order = 0"); err != nil {
			return fmt.Errorf("failed to backfill queued_messages.sort_order: %w", err)
		}
	}
	// AI 听记 transcripts and generated minutes for live shares. Defined in
	// live_notes.go so the handler tests can create the same schema.
	//
	// Tables first, indexes after the column migration below: one of the
	// indexes covers started_at, a column an upgraded database only gains from
	// that migration. Creating it here would fail on every existing install.
	if _, err := store.WriteExec(dbschema.LiveNotesTablesDDL); err != nil {
		return fmt.Errorf("failed to create live_notes tables: %w", err)
	}
	// Migrate: live_notes grew the artifact columns. CREATE TABLE IF NOT EXISTS
	// is a no-op on an existing table, so a database that ran an earlier build
	// only gets them from here. Probed one by one (rather than recording a
	// schema_migrations row) because a column probe is self-healing.
	// Remember whether this database predates the meeting-record columns: the
	// one-time cleanup below must run exactly once, on the upgrade that adds
	// them. A row without a start time is a pre-record-model row — invisible to
	// the list, never cleaned by anything else, so it would linger forever.
	var hadStartedAt int
	_ = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('live_notes') WHERE name = 'started_at'",
	).Scan(&hadStartedAt)

	for col, stmt := range map[string]string{
		"revised": "ALTER TABLE live_notes ADD COLUMN revised TEXT NOT NULL DEFAULT ''",
		// The meeting-record columns. INTEGER, not TEXT: these are epoch
		// milliseconds and SQLite would happily store "0" as text, which then
		// breaks every comparison against a bound integer.
		"started_at": "ALTER TABLE live_notes ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0",
		"ended_at":   "ALTER TABLE live_notes ADD COLUMN ended_at INTEGER NOT NULL DEFAULT 0",
		"dir_name":   "ALTER TABLE live_notes ADD COLUMN dir_name TEXT NOT NULL DEFAULT ''",
		// What the room carried ("voice"/"video"). Empty on records written
		// before the column existed — the UI shows no type tag for those rather
		// than guessing from the artifacts.
		"kind": "ALTER TABLE live_notes ADD COLUMN kind TEXT NOT NULL DEFAULT ''",
		// hidden marks a row the meeting list must not show. Only the
		// pre-record rows described below are hidden; everything the current
		// model writes stays visible. A column (rather than a delete) keeps the
		// transcript recoverable — see the note on the one-time pass.
		"hidden": "ALTER TABLE live_notes ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0",
		// The owner's opt-in for keeping the meeting link readable after the
		// meeting ends. Existing rows default to 0 (off), which is the honest
		// reading: those meetings were never explicitly shared by their owner,
		// and their links only worked because nothing checked.
		"share_enabled": "ALTER TABLE live_notes ADD COLUMN share_enabled INTEGER NOT NULL DEFAULT 0",
		// Bounds the publication when share.link_ttl_days is set. NULL on every
		// existing row: those links were created under "never expire" and must
		// not be retroactively killed.
		"share_expires_at": "ALTER TABLE live_notes ADD COLUMN share_expires_at DATETIME",
		// Optional access password (bcrypt) for the meeting link.
		"share_password_hash": "ALTER TABLE live_notes ADD COLUMN share_password_hash TEXT NOT NULL DEFAULT ''",
		// Whether share_expires_at was set explicitly by the owner; publishing
		// must not overwrite an explicit expiry with the global default.
		"share_expiry_explicit": "ALTER TABLE live_notes ADD COLUMN share_expiry_explicit INTEGER NOT NULL DEFAULT 0",
		// Per-meeting switch for splitting a channel that carries several
		// people. Existing meetings default to off: their transcripts already
		// carry the participant label and re-running diarization is a choice.
		"diarize_enabled": "ALTER TABLE live_notes ADD COLUMN diarize_enabled INTEGER NOT NULL DEFAULT 0",
	} {
		var present int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('live_notes') WHERE name = ?", col,
		).Scan(&present)
		if present > 0 {
			continue
		}
		if _, err := store.WriteExec(stmt); err != nil {
			return fmt.Errorf("failed to add live_notes.%s column: %w", col, err)
		}
	}
	if hadStartedAt == 0 {
		// Rows that predate the meeting-record model have no start time, so the
		// list can never place them on a timeline. They used to be DELETEd here
		// together with their live_notes_segments — irreversible, silent, and
		// the transcript is not recoverable from the Markdown artifacts (those
		// are written only on success, and the user may have removed the
		// folder). Hide them instead: nothing is lost, and the meeting list
		// filters on hidden = 0 (ListMeetingRecords / GetMeetingRecord).
		//
		// The pass stays gated on "this database had no started_at column":
		// started_at = 0 is also the value of a share whose publisher has not
		// attached yet (EnsureLiveNote), so running this on every startup would
		// hide live meetings.
		res, err := store.WriteExec(`UPDATE live_notes SET hidden = 1 WHERE started_at = 0 AND hidden = 0`)
		if err != nil {
			return fmt.Errorf("failed to hide pre-record live_notes rows: %w", err)
		}
		if n, rowsErr := res.RowsAffected(); rowsErr == nil && n > 0 {
			slog.Info("hid pre-record live notes rows instead of deleting them",
				slog.Int64("rows", n))
		}
	}
	// Only now are every indexed column guaranteed to exist, on both a fresh
	// database and one upgraded by the ALTERs above.
	if _, err := store.WriteExec(dbschema.LiveNotesIndexesDDL); err != nil {
		return fmt.Errorf("failed to create live_notes indexes: %w", err)
	}

	// 会议产物表的旧状态回填：登记在 data_migrations.go（MigrateLiveNotesArtifactStates）。

	// Migrate: session shares no longer freeze a JSON snapshot. The DDL above is
	// a no-op on an existing database, so the probe has to run AFTER it — the
	// table is guaranteed to exist by this point, and the rebuild below is the
	// only thing that can bring an old install to the id-only shape.
	//
	// Deliberately not recorded in schema_migrations: a column probe is
	// self-healing (it re-runs if the column ever reappears) and cannot go stale,
	// which is the repo's stated rule for shape-only migrations.
	{
		var hasPayload int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('session_shares') WHERE name='payload'",
		).Scan(&hasPayload)
		if hasPayload > 0 {
			if err := migrateSessionSharesToIDOnly(); err != nil {
				return fmt.Errorf("failed to migrate session_shares to id-only: %w", err)
			}
		}
	}
	// "/btw" side questions. Defined in btw.go as a constant so tests share one
	// source of truth for the schema.
	if _, err := store.WriteExec(dbschema.BtwQuestionsDDL); err != nil {
		return fmt.Errorf("failed to create btw_questions table: %w", err)
	}
	// Self-improve: which sessions have been improved, and how many items each
	// produced. Kept in the database (not a file per session) so the nightly
	// pass can ask for "the sessions not improved yet" in one query.
	if _, err := store.WriteExec(dbschema.SelfImproveSessionLedgerDDL); err != nil {
		return fmt.Errorf("failed to create self_improve_sessions table: %w", err)
	}
	// Terminal command history. Defined in terminal_history.go as a constant so
	// tests share one source of truth for the schema.
	if _, err := store.WriteExec(dbschema.TerminalHistoryDDL); err != nil {
		return fmt.Errorf("failed to create terminal_command_history table: %w", err)
	}
	// Notification-center log. Defined in notifications.go as a constant so
	// tests share one source of truth for the schema.
	if err := voiceprint.EnsureSchema(); err != nil {
		return fmt.Errorf("failed to create voiceprint tables: %w", err)
	}
	if _, err := store.WriteExec(dbschema.LiveNoteDiarizationDDL); err != nil {
		return fmt.Errorf("failed to create live_notes_diarization table: %w", err)
	}
	if _, err := store.WriteExec(dbschema.NotificationsDDL); err != nil {
		return fmt.Errorf("failed to create notifications table: %w", err)
	}
	if _, err := store.WriteExec(dbschema.TodosDDL); err != nil {
		return fmt.Errorf("failed to create todos table: %w", err)
	}
	// todos.created_by: who created it — manual (user), ai_auto (the agent
	// decided to record it) or ai_assisted (the user asked the agent to). The
	// CREATE TABLE above is a no-op on an existing database, so existing rows
	// need the column added; they were all created before the distinction
	// existed and default to manual.
	{
		var hasCreatedBy int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('todos') WHERE name='created_by'").Scan(&hasCreatedBy)
		if hasCreatedBy == 0 {
			if _, err := store.WriteExec("ALTER TABLE todos ADD COLUMN created_by TEXT NOT NULL DEFAULT 'manual'"); err != nil {
				return fmt.Errorf("failed to add todos.created_by: %w", err)
			}
		}
	}
	// notifications.subject_id: the ONE subject identity column. The per-kind
	// columns this replaced (session_id / task_id / forge_item_key /
	// meeting_token / mail_message_id) are migrated into it and dropped here;
	// see notification_subjects_migrate.go. The CREATE TABLE above is a no-op on an
	// existing database, which is why the column addition lives in the helper.
	if err := MigrateNotificationSubjects(); err != nil {
		return err
	}
	// Model providers (endpoint + credential shared by agents). Defined in
	// providers.go as a constant so tests share one source of truth.
	if _, err := store.WriteExec(dbschema.ProvidersDDL); err != nil {
		return fmt.Errorf("failed to create providers table: %w", err)
	}
	// Usage monitor sources (built-in provider adapters + custom commands).
	if _, err := store.WriteExec(dbschema.UsageMonitorsDDL); err != nil {
		return fmt.Errorf("failed to create usage_monitors table: %w", err)
	}
	// usage_monitors.is_default: the CREATE above is a no-op on an existing
	// database, so the column would never appear there.
	if !tableHasColumn("usage_monitors", "is_default") {
		if _, err := store.WriteExec("ALTER TABLE usage_monitors ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add usage_monitors.is_default: %w", err)
		}
	}
	// Mail client (accounts, folders, cached headers, attachments, drafts).
	// Defined in mail_store.go so tests share one source of truth.
	if _, err := store.WriteExec(dbschema.MailDDL); err != nil {
		return fmt.Errorf("failed to create mail tables: %w", err)
	}
	// mail_translations.body_html: translations were plain text only before the
	// reader kept the mail's markup. The CREATE above is a no-op on an existing
	// database, which is why the column addition lives here.
	if err := ensureMailTranslationBodyHTML(); err != nil {
		return err
	}
	// Generic text translations (issue/PR bodies and comments), keyed by the
	// hash of the source text.
	if _, err := store.WriteExec(dbschema.TextTranslationsDDL); err != nil {
		return fmt.Errorf("failed to create text_translations table: %w", err)
	}
	// Dedupe ledger for email-triggered tasks: one row per (task, message) so a
	// message that matches can never fire the same task twice, no matter how
	// many times its folder is re-synced.
	if _, err := store.WriteExec(dbschema.MailTaskTriggerDDL); err != nil {
		return fmt.Errorf("failed to create mail_task_triggers table: %w", err)
	}
	// Relay (LiveKit) endpoint + credential. One row; see live_sfu.go.
	if _, err := store.WriteExec(dbschema.LiveSFUDDL); err != nil {
		return fmt.Errorf("failed to create live_sfu_config table: %w", err)
	}
	// project_forges.scheme: the API scheme the binding's host is reached with.
	//
	// Existing rows backfill to '' (unknown) rather than 'https'. The distinction
	// is load-bearing: '' means "the remote did not say", which lets the resolver
	// fall back to the instance hint and then https, whereas writing 'https'
	// would freeze a guess into the row and silently override a later http hint.
	// No existing binding can have known its scheme — the column did not exist,
	// and every remote parsed before this change dropped it.
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('project_forges') WHERE name='scheme'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE project_forges ADD COLUMN scheme TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add project_forges.scheme column: %w", err)
			}
		}
	}
	// Forge sync state: snapshot rows, watermark, derived events, and the CI
	// run ledger.
	for _, ddl := range []string{dbschema.ForgeItemsDDL, dbschema.ForgeSyncStateDDL, dbschema.ForgeEventDDL, dbschema.ForgePipelineRunsDDL} {
		if _, err := store.WriteExec(ddl); err != nil {
			return fmt.Errorf("failed to create forge sync tables: %w", err)
		}
	}
	// Workflow definitions, runs and per-node execution records. The graph is
	// one JSON column (see docs/plans/2026-12-09-workflow-design.md §7).
	for _, ddl := range []string{dbschema.WorkflowsDDL, dbschema.WorkflowRunsDDL, dbschema.WorkflowRunNodesDDL} {
		if _, err := store.WriteExec(ddl); err != nil {
			return fmt.Errorf("failed to create workflow tables: %w", err)
		}
	}
	// workflows.source_app / source_key：应用自带的工作流的归属（老库没有这两列）。
	// 在 DDL 之后逐列补，顺序与上面 forge_sync_state 的理由相同：新库的 CREATE
	// TABLE 已经声明了，老库的 IF NOT EXISTS 是空操作、只能靠 pragma 判断。
	for _, col := range []string{"source_app", "source_key"} {
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('workflows') WHERE name=?", col).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE workflows ADD COLUMN " + col + " TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add workflows.%s column: %w", col, err)
			}
		}
	}
	if _, err := store.WriteExec("CREATE INDEX IF NOT EXISTS idx_workflows_source ON workflows(source_app)"); err != nil {
		return fmt.Errorf("failed to create workflows source index: %w", err)
	}
	// workflow_runs.unattended：运行级「无人值守」开关。老库没有这一列；老运行
	// 一律按 0（交互式）处理，定时触发的那些在首次读取时按 trigger 兜底（见
	// Run.Unattended 的注释）。
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('workflow_runs') WHERE name='unattended'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE workflow_runs ADD COLUMN unattended INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add workflow_runs.unattended column: %w", err)
			}
		}
	}
	// forge_sync_state split the single `watermark` column into one cursor per
	// item type. The split is what stops the PR half of a sync (which cannot be
	// time-filtered on GitHub and therefore walks the whole history every pass)
	// from pushing the shared cursor past issues the issue half had not fetched
	// yet — those issues were then permanently skipped.
	//
	// This runs AFTER the DDL above, and that ordering is load-bearing: on a
	// fresh database the CREATE TABLE already declares both new columns, so both
	// guards below find the column and skip. On an existing database the CREATE
	// TABLE IF NOT EXISTS is a no-op (the old table, with the old column, is
	// kept), so the guards see the old shape and migrate it. Running this before
	// the DDL would make the guards misread an empty pragma_table_info on a
	// fresh database as "column missing" and try to rename a nonexistent table.
	//
	// `watermark` is not part of the primary key, so RENAME COLUMN is safe here
	// (the repo already relies on this for chat_sessions.deleted → archived).
	{
		var hasOld, hasNew int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_sync_state') WHERE name='watermark'").Scan(&hasOld)
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_sync_state') WHERE name='issue_watermark'").Scan(&hasNew)
		if hasOld > 0 && hasNew == 0 {
			if _, err := store.WriteExec("ALTER TABLE forge_sync_state RENAME COLUMN watermark TO issue_watermark"); err != nil {
				return fmt.Errorf("failed to rename forge_sync_state.watermark: %w", err)
			}
		}
	}
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_sync_state') WHERE name='pr_watermark'").Scan(&exists)
		if exists == 0 {
			// Deliberately NOT backfilled from the old shared watermark. A NULL
			// pr_watermark means "no PR baseline yet", so the first PR pass
			// baselines silently instead of dispatching an event for every
			// already-merged historical PR. Copying the old value here would
			// open a window over the repository's whole PR history.
			if _, err := store.WriteExec("ALTER TABLE forge_sync_state ADD COLUMN pr_watermark DATETIME"); err != nil {
				return fmt.Errorf("failed to add forge_sync_state.pr_watermark column: %w", err)
			}
		}
	}
	// forge_sync_state.last_error / last_error_at: why the last poll of this
	// repository failed, if it did. Written by the poller and cleared on the
	// next successful pass, so the panel can say "this repository has not been
	// read since X, because Y" instead of showing a repository whose polling
	// is broken as if nothing were wrong. Without it a failing poll is
	// indistinguishable from "nothing changed": live reads still work, so the
	// user sees their issues while event tasks never fire.
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_sync_state') WHERE name='last_error'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE forge_sync_state ADD COLUMN last_error TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add forge_sync_state.last_error column: %w", err)
			}
		}
	}
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_sync_state') WHERE name='last_error_at'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE forge_sync_state ADD COLUMN last_error_at DATETIME"); err != nil {
				return fmt.Errorf("failed to add forge_sync_state.last_error_at column: %w", err)
			}
		}
	}
	// forge_items.comments_baselined: distinguishes "comments fetched, none
	// exist" from "comments never fetched". Without it, a first pass that
	// skipped comments leaves a zero baseline and the next pass replays every
	// historical comment as new. Existing rows are backfilled to 1 only when
	// they already have a comment id, so genuinely unbaselined items stay
	// unbaselined and are silently absorbed on their next comment pass.
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_items') WHERE name='comments_baselined'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE forge_items ADD COLUMN comments_baselined INTEGER NOT NULL DEFAULT 0"); err != nil {
				return fmt.Errorf("failed to add forge_items.comments_baselined column: %w", err)
			}
			if _, err := store.WriteExec("UPDATE forge_items SET comments_baselined = 1 WHERE last_comment_id > 0"); err != nil {
				return fmt.Errorf("failed to backfill forge_items.comments_baselined: %w", err)
			}
		}
	}
	// forge_events.item_key: identifies the item an event is about, so the unread
	// badge can count distinct ITEMS rather than raw events (and so a row can be
	// marked read on its own). It cannot be derived from (item_type, number)
	// because pipeline events carry Number 0 for every run.
	//
	// The backfill reconstructs the key from the columns that are already there.
	// A pipeline row's run id only exists inside its dedupe_key ("...|run:<id>"),
	// so it is parsed out; if that parse fails the row is marked read rather than
	// given a junk key, since a wrong key would create a phantom unread item that
	// the user could never clear by opening anything.
	{
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forge_events') WHERE name='item_key'").Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec("ALTER TABLE forge_events ADD COLUMN item_key TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("failed to add forge_events.item_key column: %w", err)
			}
			if _, err := store.WriteExec(
				"UPDATE forge_events SET item_key = item_type || '/' || number WHERE item_type != 'pipeline'",
			); err != nil {
				return fmt.Errorf("failed to backfill forge_events.item_key: %w", err)
			}
			if _, err := store.WriteExec(
				`UPDATE forge_events SET item_key = 'pipeline/run:' || substr(dedupe_key, instr(dedupe_key, 'run:') + 4)
				 WHERE item_type = 'pipeline' AND instr(dedupe_key, 'run:') > 0`,
			); err != nil {
				return fmt.Errorf("failed to backfill forge_events.item_key (pipeline): %w", err)
			}
			// Rows whose key could not be reconstructed are retired instead of
			// left with an empty key (they would be invisible to the badge but
			// permanently unread).
			if _, err := store.WriteExec(
				"UPDATE forge_events SET read_at = COALESCE(read_at, CURRENT_TIMESTAMP) WHERE item_key = ''",
			); err != nil {
				return fmt.Errorf("failed to retire keyless forge_events rows: %w", err)
			}
		}
		// The index is created AFTER the column exists (on a fresh database the
		// column is already in the CREATE TABLE, so this is a no-op there).
		if _, err := store.WriteExec(dbschema.ForgeEventItemIndexDDL); err != nil {
			return fmt.Errorf("failed to create forge_events item index: %w", err)
		}
	}

	// Create agent store tables.
	// Defined in agent_store.go as dbschema.AgentDDL constant.
	if _, err := store.WriteExec(dbschema.AgentDDL); err != nil {
		return fmt.Errorf("failed to create agent tables: %w", err)
	}

	// Create the harnesses table (one row per AI harness instance). Its DDL is
	// the source of truth for the capability columns agents no longer carry.
	if _, err := store.WriteExec(dbschema.HarnessesDDL); err != nil {
		return fmt.Errorf("failed to create harnesses table: %w", err)
	}

	// Create the credential vault table.
	if _, err := store.WriteExec(dbschema.SecretsDDL); err != nil {
		return fmt.Errorf("failed to create secrets table: %w", err)
	}

	// Saved SSH connections for the terminal's SSH tabs (installation-wide, no
	// project scope). Credentials live in the secretstore vault, not here.
	if _, err := store.WriteExec(dbschema.SSHConnectionsDDL); err != nil {
		return fmt.Errorf("failed to create ssh_connections table: %w", err)
	}
	// P3: a saved connection may go THROUGH a bridge (via = device id,
	// via_mapping_local_port = the port mapping that reaches the target; 0
	// = direct dial). via_service_id (the retired device service reference) is
	// converted by migrateConnectionManagerSchema above before this point.
	for _, col := range []struct{ name, ddl string }{
		{"via", "ALTER TABLE ssh_connections ADD COLUMN via TEXT NOT NULL DEFAULT ''"},
		{"via_mapping_local_port", "ALTER TABLE ssh_connections ADD COLUMN via_mapping_local_port INTEGER NOT NULL DEFAULT 0"},
	} {
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('ssh_connections') WHERE name=?", col.name).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add ssh_connections.%s column: %w", col.name, err)
			}
		}
	}

	// Schema migrations: add columns that may not exist in older databases.
	// NOTE: Migration reads go through store.ReadDB(); the read pool is opened by
	// store.Open before any migration runs, so reads here see the write pool's
	// committed rows under WAL.
	// Forge event-triggered tasks: trigger_mode selects cron vs event, and
	// event_types scopes which forge events fire the task. The watched
	// repository is always the task project's binding, so no repo column exists.
	for _, col := range []struct{ name, ddl string }{
		{"trigger_mode", "ALTER TABLE scheduled_tasks ADD COLUMN trigger_mode TEXT NOT NULL DEFAULT 'cron'"},
		{"event_types", "ALTER TABLE scheduled_tasks ADD COLUMN event_types TEXT NOT NULL DEFAULT ''"},
		{"script", "ALTER TABLE scheduled_tasks ADD COLUMN script TEXT NOT NULL DEFAULT ''"},
		{"script_timeout", "ALTER TABLE scheduled_tasks ADD COLUMN script_timeout INTEGER NOT NULL DEFAULT 0"},
		// Email-triggered tasks: which mailbox to watch and the substring gates.
		{"mail_account_id", "ALTER TABLE scheduled_tasks ADD COLUMN mail_account_id INTEGER NOT NULL DEFAULT 0"},
		{"mail_folder", "ALTER TABLE scheduled_tasks ADD COLUMN mail_folder TEXT NOT NULL DEFAULT ''"},
		{"mail_from", "ALTER TABLE scheduled_tasks ADD COLUMN mail_from TEXT NOT NULL DEFAULT ''"},
		{"mail_subject", "ALTER TABLE scheduled_tasks ADD COLUMN mail_subject TEXT NOT NULL DEFAULT ''"},
		{"mail_body", "ALTER TABLE scheduled_tasks ADD COLUMN mail_body TEXT NOT NULL DEFAULT ''"},
		{"mail_has_attachment", "ALTER TABLE scheduled_tasks ADD COLUMN mail_has_attachment INTEGER NOT NULL DEFAULT 0"},
		// App-owned tasks: which hosted app created this task ("" = the user).
		// Apps may only see and manage their own rows, and their tasks are
		// limited to running their own script — see internal/handler/apps_task.go.
		{"app_id", "ALTER TABLE scheduled_tasks ADD COLUMN app_id TEXT NOT NULL DEFAULT ''"},
		// In-chat mode: the existing conversation the task posts into. Empty is
		// the classic standalone behavior, so old rows need no backfill.
		{"target_session_id", "ALTER TABLE scheduled_tasks ADD COLUMN target_session_id TEXT NOT NULL DEFAULT ''"},
		{"target_kind", "ALTER TABLE scheduled_tasks ADD COLUMN target_kind TEXT NOT NULL DEFAULT 'prompt'"},
		{"workflow_id", "ALTER TABLE scheduled_tasks ADD COLUMN workflow_id TEXT NOT NULL DEFAULT ''"},
		// Webhook-triggered tasks: the per-task secret carried in the public
		// webhook URL. Empty for every other trigger mode, and empty for rows
		// created before this column existed (they were never webhook tasks).
		{"webhook_token", "ALTER TABLE scheduled_tasks ADD COLUMN webhook_token TEXT NOT NULL DEFAULT ''"},
	} {
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks') WHERE name=?", col.name).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add scheduled_tasks.%s column: %w", col.name, err)
			}
		}
	}

	// Webhook lookup by token: the public endpoint resolves a task from the
	// token in the URL alone (there is no project cookie). Created after the
	// column migration above, because a fresh database gets the column from the
	// ALTER loop rather than the base DDL.
	if _, err := store.WriteExec(
		"CREATE INDEX IF NOT EXISTS idx_tasks_webhook_token ON scheduled_tasks(webhook_token) WHERE webhook_token <> ''",
	); err != nil {
		return fmt.Errorf("failed to create idx_tasks_webhook_token: %w", err)
	}

	// Message source (in-chat scheduled runs) and the execution that posted the
	// message. Added after the fact because both arrived later; existing rows
	// are user-typed, so the defaults are correct for them.
	for _, col := range []struct{ table, name, ddl string }{
		{"chat_history", "source", "ALTER TABLE chat_history ADD COLUMN source TEXT NOT NULL DEFAULT ''"},
		{"chat_history", "preview", "ALTER TABLE chat_history ADD COLUMN preview TEXT NOT NULL DEFAULT ''"},
		{"queued_messages", "source", "ALTER TABLE queued_messages ADD COLUMN source TEXT NOT NULL DEFAULT ''"},
		{"queued_messages", "execution_id", "ALTER TABLE queued_messages ADD COLUMN execution_id INTEGER NOT NULL DEFAULT 0"},
	} {
		var exists int
		// Table names here are compile-time constants; pragma_table_info does not
		// accept a bound table name on every SQLite build.
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('"+col.table+"') WHERE name=?", col.name).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add %s.%s column: %w", col.table, col.name, err)
			}
		}
	}

	var hasReadAt int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('task_executions') WHERE name='read_at'").Scan(&hasReadAt)
	if hasReadAt == 0 {
		if _, err := store.WriteExec("ALTER TABLE task_executions ADD COLUMN read_at DATETIME"); err != nil {
			return fmt.Errorf("failed to add read_at column: %w", err)
		}
	}

	// Unread became per-execution: scheduled_tasks.last_read_at is no longer
	// consulted, so a task's watermark can no longer suppress anything.
	//
	// That REMOVES a suppression, which would otherwise inflate the badge on
	// upgrade: executions that finished before the user last opened the task and
	// were never individually opened were counted read only by virtue of the
	// watermark. Without this backfill a long-lived task would suddenly report
	// every run it ever made as unread.
	//
	// So the exact set that the watermark was suppressing is marked read once,
	// and then the watermark is cleared. Clearing it is what makes the step
	// one-time: a second boot finds nothing to migrate (and would otherwise be
	// harmless, since read_at is already set).
	//
	// Only executions strictly at or before the watermark are touched; anything
	// after it was already unread and must stay that way.
	//
	// Guarded on the column existing: `last_read_at` is declared in the
	// scheduled_tasks CREATE TABLE, so a database old enough to predate it has
	// no watermark to migrate at all (CREATE TABLE IF NOT EXISTS leaves such a
	// table untouched).
	var hasTaskLastRead int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks') WHERE name='last_read_at'").Scan(&hasTaskLastRead)
	if hasTaskLastRead > 0 {
		var pending int
		if err := store.ReadDB().QueryRow(
			`SELECT COUNT(*) FROM task_executions e
			 JOIN scheduled_tasks s ON s.id = e.task_id
			 WHERE e.read_at IS NULL AND e.status != 'running' AND s.last_read_at IS NOT NULL`,
		).Scan(&pending); err != nil {
			return fmt.Errorf("failed to count executions pending the unread migration: %w", err)
		}
		if pending > 0 {
			if _, err := store.WriteExec(
				`UPDATE task_executions SET read_at = CURRENT_TIMESTAMP
				 WHERE read_at IS NULL AND status != 'running'
				   AND task_id IN (SELECT id FROM scheduled_tasks WHERE last_read_at IS NOT NULL)
				   AND created_at <= (SELECT last_read_at FROM scheduled_tasks WHERE id = task_id)`,
			); err != nil {
				return fmt.Errorf("failed to backfill per-execution read state: %w", err)
			}
			if _, err := store.WriteExec(
				"UPDATE scheduled_tasks SET last_read_at = NULL WHERE last_read_at IS NOT NULL",
			); err != nil {
				return fmt.Errorf("failed to clear the retired last_read_at watermark: %w", err)
			}
			slog.Info("migrated task unread state to per-execution", slog.Int("executions", pending))
		}
	}

	// Migrate: record the forge event that triggered an execution, so the run is
	// traceable back to the originating issue/PR; and the gating script's
	// result, so the execution detail can show what the gate saw.
	for _, col := range []struct{ name, ddl string }{
		{"event_url", "ALTER TABLE task_executions ADD COLUMN event_url TEXT NOT NULL DEFAULT ''"},
		{"event_summary", "ALTER TABLE task_executions ADD COLUMN event_summary TEXT NOT NULL DEFAULT ''"},
		{"script_exit_code", "ALTER TABLE task_executions ADD COLUMN script_exit_code INTEGER"},
		{"script_outcome", "ALTER TABLE task_executions ADD COLUMN script_outcome TEXT NOT NULL DEFAULT ''"},
		{"script_stdout", "ALTER TABLE task_executions ADD COLUMN script_stdout TEXT NOT NULL DEFAULT ''"},
		{"script_stderr", "ALTER TABLE task_executions ADD COLUMN script_stderr TEXT NOT NULL DEFAULT ''"},
		{"script_duration_ms", "ALTER TABLE task_executions ADD COLUMN script_duration_ms INTEGER NOT NULL DEFAULT 0"},
		{"restart_interrupted", "ALTER TABLE task_executions ADD COLUMN restart_interrupted INTEGER NOT NULL DEFAULT 0"},
		{"message_id", "ALTER TABLE task_executions ADD COLUMN message_id INTEGER NOT NULL DEFAULT 0"},
	} {
		var exists int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('task_executions') WHERE name=?", col.name).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add task_executions.%s column: %w", col.name, err)
			}
		}
	}

	// Migrate: chat_metadata extended token/trace columns (per-agent _meta
	// extensions — CodeBuddy cache detail + trace identity, Claude/Codex
	// reasoning tokens). All default to zero/empty so existing rows remain valid.
	chatMetaCols := []struct {
		name string
		ddl  string
	}{
		{"cached_read_tokens", "ALTER TABLE chat_metadata ADD COLUMN cached_read_tokens INTEGER DEFAULT 0"},
		{"cached_write_tokens", "ALTER TABLE chat_metadata ADD COLUMN cached_write_tokens INTEGER DEFAULT 0"},
		{"thought_tokens", "ALTER TABLE chat_metadata ADD COLUMN thought_tokens INTEGER DEFAULT 0"},
		{"total_tokens", "ALTER TABLE chat_metadata ADD COLUMN total_tokens INTEGER DEFAULT 0"},
		{"request_id", "ALTER TABLE chat_metadata ADD COLUMN request_id TEXT DEFAULT ''"},
		{"trace_id", "ALTER TABLE chat_metadata ADD COLUMN trace_id TEXT DEFAULT ''"},
		{"response_model_id", "ALTER TABLE chat_metadata ADD COLUMN response_model_id TEXT DEFAULT ''"},
		// Per-agent _meta cache splits, cost, category breakdown and full trace
		// identity (added for statistics). All default so old rows stay valid.
		{"cache_creation_tokens", "ALTER TABLE chat_metadata ADD COLUMN cache_creation_tokens INTEGER DEFAULT 0"},
		{"cache_hit_tokens", "ALTER TABLE chat_metadata ADD COLUMN cache_hit_tokens INTEGER DEFAULT 0"},
		{"cache_miss_tokens", "ALTER TABLE chat_metadata ADD COLUMN cache_miss_tokens INTEGER DEFAULT 0"},
		{"credit", "ALTER TABLE chat_metadata ADD COLUMN credit REAL DEFAULT 0"},
		{"usage_by_category", "ALTER TABLE chat_metadata ADD COLUMN usage_by_category TEXT DEFAULT ''"},
		{"session_id", "ALTER TABLE chat_metadata ADD COLUMN session_id TEXT DEFAULT ''"},
		{"agent_message_id", "ALTER TABLE chat_metadata ADD COLUMN agent_message_id TEXT DEFAULT ''"},
		{"message_request_id", "ALTER TABLE chat_metadata ADD COLUMN message_request_id TEXT DEFAULT ''"},
		{"request_model_name", "ALTER TABLE chat_metadata ADD COLUMN request_model_name TEXT DEFAULT ''"},
		{"finish_reason", "ALTER TABLE chat_metadata ADD COLUMN finish_reason TEXT DEFAULT ''"},
		{"outcome", "ALTER TABLE chat_metadata ADD COLUMN outcome TEXT DEFAULT ''"},
		{"agent_phase", "ALTER TABLE chat_metadata ADD COLUMN agent_phase TEXT DEFAULT ''"},
		// Cumulative-cost bookkeeping: cost_usd stores a per-turn delta, these
		// keep the raw running total the agent reported so the next turn (and
		// the migration below) can diff against it.
		{"cost_session_total", "ALTER TABLE chat_metadata ADD COLUMN cost_session_total REAL DEFAULT 0"},
		{"cost_cumulative", "ALTER TABLE chat_metadata ADD COLUMN cost_cumulative INTEGER DEFAULT 0"},
		// NOTE: project_id/backend/agent_id/clawbench_session_id (the ledger
		// attribution columns) are added in the pre-migration block before
		// createTables, because createTables creates an index over them.
	}
	for _, col := range chatMetaCols {
		var hasCol int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_metadata') WHERE name=?", col.name).Scan(&hasCol)
		if hasCol == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add chat_metadata.%s column: %w", col.name, err)
			}
		}
	}

	// Migrate: drop the chat_metadata → chat_history foreign key so the usage
	// ledger survives message/session deletion, and backfill the denormalized
	// attribution columns. Runs after the column additions above.
	if err := migrateChatMetadataLedger(); err != nil {
		return fmt.Errorf("failed to migrate chat_metadata to standalone ledger: %w", err)
	}

	// Migrate: add source_session_id column for "continue conversation" feature
	var hasSourceSessionID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='source_session_id'").Scan(&hasSourceSessionID)
	if hasSourceSessionID == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN source_session_id TEXT DEFAULT NULL"); err != nil {
			return fmt.Errorf("failed to add source_session_id column: %w", err)
		}
		if _, err := store.WriteExec("CREATE INDEX IF NOT EXISTS idx_sessions_source_session ON chat_sessions(source_session_id) WHERE source_session_id IS NOT NULL"); err != nil {
			return fmt.Errorf("failed to create source_session_id index: %w", err)
		}
	}

	// Migrate: add auto_approve column for per-session auto-approve (甩手掌柜) mode
	var hasAutoApprove int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='auto_approve'").Scan(&hasAutoApprove)
	if hasAutoApprove == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN auto_approve INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add auto_approve column: %w", err)
		}
	}

	// Migrate: add context_state column for persisting session context info (mode, thinking, usage)
	var hasContextState int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='context_state'").Scan(&hasContextState)
	if hasContextState == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN context_state TEXT DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add context_state column: %w", err)
		}
	}

	// Migrate: add agent_name column — the authoritative DISPLAY NAME of a group
	// member row. Members used to reuse `title` for this, which overloaded a
	// session-title column with a member-name meaning and let the speaker
	// resolver fall back to the live agents.name (so renaming an agent silently
	// renamed its past speech in share snapshots, and duplicate instances could
	// not carry distinct names). agent_name is the member's own snapshot; `title`
	// is left empty for member rows. Only member rows use it; ordinary sessions
	// leave it empty.
	var hasAgentName int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='agent_name'").Scan(&hasAgentName)
	if hasAgentName == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN agent_name TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add agent_name column: %w", err)
		}
	}
	// Backfill (idempotent, re-entrant): move each existing member row's display
	// name from `title` into `agent_name` and clear `title`. Guarded by
	// agent_name='' so it is a no-op once migrated (and on a DB that never had
	// group members), and safe to run unconditionally in case the process died
	// between the ALTER above and this statement.
	if _, err := store.WriteExec("UPDATE chat_sessions SET agent_name = title, title = '' WHERE session_type = 'group_member' AND agent_name = ''"); err != nil {
		return fmt.Errorf("failed to backfill agent_name: %w", err)
	}

	// Migrate: add agent_avatar column — the per-MEMBER avatar SVG snapshot of a
	// group member row. Unlike agent_name (a name snapshot), the avatar is
	// generated CLIENT-side (DiceBear) from the member's own name and frozen
	// here so the public share/export snapshot (built server-side) can render
	// the exact same icon without a JS runtime. Non-member rows leave it ''.
	// Guarded by column existence so it is a no-op on re-run.
	var hasSessionAgentAvatar int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='agent_avatar'").Scan(&hasSessionAgentAvatar)
	if hasSessionAgentAvatar == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN agent_avatar TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add agent_avatar column: %w", err)
		}
	}

	// Migrate: add agent_takeover_from column — the DISPLAY NAME snapshot of the
	// agent this session was taken over FROM when that agent was deleted (see
	// DeleteAgentWithTakeover). It is not a display-only field: BuildChatRequest
	// uses it (together with an empty external_session_id) to force a FRESH
	// native session on the first turn after the swap. Without that, CLI backends
	// whose resume fallback is "--continue" (pi) would attach
	// the new agent to whatever session that CLI last ran in the working
	// directory — an unrelated transcript, silently.
	//
	// Empty means "never taken over". It stays set after the new agent captures
	// its own session id; the ext id alone decides whether the rebuild is still
	// pending.
	var hasAgentTakeoverFrom int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='agent_takeover_from'").Scan(&hasAgentTakeoverFrom)
	if hasAgentTakeoverFrom == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN agent_takeover_from TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add agent_takeover_from column: %w", err)
		}
	}

	// Migrate: add compacted column — set when the agent compacts the session's
	// context (auto or user-triggered /compact). Compaction rewrites the
	// conversation into a summary, so the injected system prompt (tool rules,
	// user-interaction contract) may no longer be present in context; the next
	// turn re-injects it once regardless of the periodic interval setting.
	// The flag is consumed (cleared) by BuildChatRequest, so it never becomes a
	// permanent per-turn injection.
	var hasCompacted int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='compacted'").Scan(&hasCompacted)
	if hasCompacted == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN compacted INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add compacted column: %w", err)
		}
	}

	// Migrate: add title_source column — the source/priority of the session
	// title: 'placeholder' (auto placeholder like "New Session 3", replaceable
	// by the first message) < 'auto' (derived from the first user message) <
	// 'custom' (deliberately chosen: manual rename, meaningful title at
	// creation, task name, fork, imported title). A write may only overwrite a
	// title of strictly lower rank, so a custom title is never clobbered by the
	// first-message auto-title.
	var hasTitleSource int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='title_source'").Scan(&hasTitleSource)
	if hasTitleSource == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN title_source TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add title_source column: %w", err)
		}
		// Backfill existing rows: a session with at least one user message was
		// auto-titled -> auto; a session with no user messages still holds its
		// creation placeholder -> placeholder. Manual renames are carried over
		// from the retired title_renamed flag by dropRetiredColumns, which runs
		// after this backfill and before the flag is dropped.
		if _, err := store.WriteExec(`UPDATE chat_sessions SET title_source = CASE
			WHEN EXISTS (SELECT 1 FROM chat_history h WHERE h.session_id = chat_sessions.id AND h.role = 'user') THEN 'auto'
			ELSE 'placeholder' END`); err != nil {
			return fmt.Errorf("failed to backfill title_source: %w", err)
		}
	}

	// Migrate: add pinned column for session pin-to-top feature
	var hasPinned int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='pinned'").Scan(&hasPinned)
	if hasPinned == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add pinned column: %w", err)
		}
		// Rebuild covering index to include pinned for optimal ORDER BY pinned DESC, created_at DESC
		if _, err := store.WriteExec("DROP INDEX IF EXISTS idx_sessions_order"); err != nil {
			return fmt.Errorf("failed to drop old idx_sessions_order: %w", err)
		}
		if _, err := store.WriteExec("CREATE INDEX IF NOT EXISTS idx_sessions_order ON chat_sessions(session_type, project_id, archived, pinned DESC, created_at DESC, id DESC)"); err != nil {
			return fmt.Errorf("failed to create new idx_sessions_order: %w", err)
		}
	}

	// Migrate: add sort_order column for manual session drag-reordering (#492).
	//
	// Ordering is now purely manual: `ORDER BY sort_order ASC, created_at DESC,
	// id DESC`. `pinned` keeps its marker but loses its sort privilege (the user
	// chose a pure manual order), so the list is no longer pinned-first.
	//
	// Every pre-existing row is backfilled with 0 — i.e. "no manual order yet".
	// The created_at DESC tiebreak then reproduces the previous newest-first
	// list exactly; pinned rows do move down, which is the intended consequence
	// of dropping the pin privilege. New sessions also default to 0 and win the
	// tiebreak on being newest, so they land on top.
	//
	// The covering index is rebuilt to lead with sort_order. It deliberately
	// keeps `pinned` out of the key: the column is no longer part of the sort
	// order. That also matters because SQLite refuses to DROP a column
	// referenced by an index — the same reason this index must not gain new
	// droppable columns.
	var hasSortOrder int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='sort_order'").Scan(&hasSortOrder)
	if hasSortOrder == 0 {
		// ADD COLUMN with a non-null default already backfills every existing
		// row with that default, so no separate UPDATE is needed.
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add sort_order column: %w", err)
		}
		if _, err := store.WriteExec("DROP INDEX IF EXISTS idx_sessions_order"); err != nil {
			return fmt.Errorf("failed to drop old idx_sessions_order: %w", err)
		}
		if _, err := store.WriteExec("CREATE INDEX IF NOT EXISTS idx_sessions_order ON chat_sessions(session_type, project_id, archived, sort_order ASC, created_at DESC, id DESC)"); err != nil {
			return fmt.Errorf("failed to create new idx_sessions_order: %w", err)
		}
	}

	// Migrate: pinned leads the session sort order again.
	//
	// Pinned sessions are a fixed block at the top (`ORDER BY pinned DESC,
	// sort_order ASC, created_at DESC`); a plain session can never sort above
	// them and they are excluded from drag-reordering. The covering index must
	// therefore lead with pinned, so this rebuilds it when the existing
	// definition does not already match.
	//
	// Detected from sqlite_master rather than guarded on a column's existence:
	// installs that already ran the sort_order migration have the column but an
	// index WITHOUT the pinned prefix, so a column check would skip the rebuild.
	// The desired definition is compared by its full SQL text, so this is a
	// no-op on every subsequent startup.
	if err := rebuildSessionOrderIndexIfNeeded(); err != nil {
		return err
	}

	// Migrate: add awaiting_user_at column — the group "the floor is with you"
	// flag (see the DDL comment).
	//
	// Additive and nullable, so existing rows need no backfill: a group with no
	// recorded hand-back simply never lights the badge, which is the safe
	// direction (a stale unread badge is worse than a missing one, and the next
	// finished turn sets it).
	var hasAwaitingUserAt int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='awaiting_user_at'").Scan(&hasAwaitingUserAt)
	if hasAwaitingUserAt == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN awaiting_user_at DATETIME"); err != nil {
			return fmt.Errorf("failed to add awaiting_user_at column: %w", err)
		}
	}

	// Migrate: add chat_sessions.disabled — the group member "禁用" flag (see the
	// DDL comment). Additive with a 0 default, so no backfill is needed here; the
	// legacy "removed member" rows are converted by MigrateGroupMemberDisabled below.
	var hasDisabled int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='disabled'").Scan(&hasDisabled)
	if hasDisabled == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add disabled column: %w", err)
		}
	}

	// Migrate: add chat_sessions.removed — the group member "移出群聊" flag (see
	// the DDL comment). Additive with a 0 default, so existing rows need no
	// backfill: no member was ever removed through this flag before it existed.
	var hasRemoved int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='removed'").Scan(&hasRemoved)
	if hasRemoved == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN removed INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add removed column: %w", err)
		}
	}

	// Migrate: add chat_sessions.deleted_at — the soft-delete timestamp (see the
	// DDL comment). Additive and nullable, so existing rows need no backfill:
	// rows deleted before this column existed are already gone, and archived
	// rows must stay archived forever, which NULL expresses.
	var hasDeletedAt int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='deleted_at'").Scan(&hasDeletedAt)
	if hasDeletedAt == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_sessions ADD COLUMN deleted_at DATETIME"); err != nil {
			return fmt.Errorf("failed to add deleted_at column: %w", err)
		}
	}
	// The index is created here, not in the main DDL block: on an existing
	// database `CREATE TABLE IF NOT EXISTS` is a no-op, so the index would run
	// before the ALTER above and fail with "no such column".
	if _, err := store.WriteExec("CREATE INDEX IF NOT EXISTS idx_sessions_deleted_at ON chat_sessions(deleted_at)"); err != nil {
		return fmt.Errorf("failed to create deleted_at index: %w", err)
	}

	// Migrate: create session tag registry + session↔tag links.
	//
	// Tags are a separate registry (not a JSON column on chat_sessions) so a
	// label can be deleted globally and so the candidate list for a project is
	// a cheap indexed lookup. `scope` is 'project' or 'global':
	//   - project tags are visible/selectable only inside their project_id
	//   - global tags are visible/selectable in every project (project_id = 0)
	//
	// Uniqueness is (name, project_id), NOT name alone: two projects may each
	// own a label called "bug" without one leaking into the other's candidate
	// list. Global tags live at project_id = 0 (store.GlobalScopeProjectID) and
	// therefore never collide with a project row.
	//
	// project_id is NOT NULL deliberately. SQLite treats NULLs as distinct in a
	// UNIQUE constraint, so a nullable column would let two global tags named
	// "bug" coexist and silently break this uniqueness.
	// Both tables are created unconditionally (CREATE TABLE IF NOT EXISTS), so
	// existing databases pick them up on the next startup.
	if _, err := store.WriteExec(`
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
		CREATE INDEX IF NOT EXISTS idx_session_tags_project ON session_tags(project_id, name);
		CREATE INDEX IF NOT EXISTS idx_session_tag_links_session ON session_tag_links(session_id);
		CREATE INDEX IF NOT EXISTS idx_session_tag_links_tag ON session_tag_links(tag_id);
	`); err != nil {
		return fmt.Errorf("failed to create session tag tables: %w", err)
	}

	// Migrate: add host column to forwarded_ports for custom target host
	var hasForwardedPortHost int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forwarded_ports') WHERE name='host'").Scan(&hasForwardedPortHost)
	if hasForwardedPortHost == 0 {
		if _, err := store.WriteExec("ALTER TABLE forwarded_ports ADD COLUMN host TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add host column to forwarded_ports: %w", err)
		}
	}

	// Migrate: add local_port column for auto-assigned local port
	// For existing rows, local_port = port (backward compatible)
	var hasForwardedPortLocalPort int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forwarded_ports') WHERE name='local_port'").Scan(&hasForwardedPortLocalPort)
	if hasForwardedPortLocalPort == 0 {
		if _, err := store.WriteExec("ALTER TABLE forwarded_ports ADD COLUMN local_port INTEGER"); err != nil {
			return fmt.Errorf("failed to add local_port column to forwarded_ports: %w", err)
		}
		// Backfill: local_port = port for existing rows
		if _, err := store.WriteExec("UPDATE forwarded_ports SET local_port = port WHERE local_port IS NULL"); err != nil {
			return fmt.Errorf("failed to backfill local_port in forwarded_ports: %w", err)
		}
	}

	// Migrate: add enabled column for user-controlled enable/disable.
	// Existing ports default to enabled=true (backward compatible).
	var hasForwardedPortEnabled int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forwarded_ports') WHERE name='enabled'").Scan(&hasForwardedPortEnabled)
	if hasForwardedPortEnabled == 0 {
		if _, err := store.WriteExec("ALTER TABLE forwarded_ports ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1"); err != nil {
			return fmt.Errorf("failed to add enabled column to forwarded_ports: %w", err)
		}
	}

	// Migrate: add direction column for reverse (ssh -R) port mappings.
	// Existing rows are classic ssh -L forwards (backward compatible).
	var hasForwardedPortDirection int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('forwarded_ports') WHERE name='direction'").Scan(&hasForwardedPortDirection)
	if hasForwardedPortDirection == 0 {
		if _, err := store.WriteExec("ALTER TABLE forwarded_ports ADD COLUMN direction TEXT NOT NULL DEFAULT 'forward'"); err != nil {
			return fmt.Errorf("failed to add direction column to forwarded_ports: %w", err)
		}
	}

	// Migrate: add custom_system_prompt column to agents for user-editable system prompt
	var hasCustomSystemPrompt int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='custom_system_prompt'").Scan(&hasCustomSystemPrompt)
	if hasCustomSystemPrompt == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN custom_system_prompt TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add custom_system_prompt column to agents: %w", err)
		}
	}

	// Migrate: drop the legacy agents.system_prompt column (see the function for why).
	if err := migrateLegacyAgentPrompts(store.WriteDBRaw()); err != nil {
		return err
	}

	// Migrate: drop the dead ACP state columns from agents (see the function for why).
	if err := migrateLegacyAgentCapabilityColumns(store.WriteDBRaw()); err != nil {
		return err
	}

	// Migrate: drop deleted column from chat_history.
	// Archival is handled at the session level (chat_sessions.archived),
	// so chat_history.deleted is redundant. Removing it simplifies queries
	// and eliminates the need to restore messages when restoring a session.
	var hasHistoryDeleted int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name='deleted'").Scan(&hasHistoryDeleted)
	if hasHistoryDeleted > 0 {
		// SQLite DROP COLUMN fails if any index references the column.
		// Drop and recreate idx_history_session_id to avoid the error.
		_, _ = store.WriteExec("DROP INDEX IF EXISTS idx_history_session_id")
		if _, err := store.WriteExec("ALTER TABLE chat_history DROP COLUMN deleted"); err != nil {
			return fmt.Errorf("failed to drop deleted column from chat_history: %w", err)
		}
		_, _ = store.WriteExec("CREATE INDEX IF NOT EXISTS idx_history_session_id ON chat_history(session_id, role, streaming, created_at)")
		slog.Info("dropped redundant deleted column from chat_history")
	}

	// Migrate: move queued messages out of chat_history into the dedicated
	// queued_messages table, then drop the now-dead queue_id/queued columns.
	//
	// Runs as ONE transaction so a crash cannot drop the columns without having
	// moved the data (which would silently lose every in-flight queued message
	// on the upgrade). The NOT EXISTS guard makes it idempotent if a previous
	// attempt committed the INSERT but failed before the DROP.
	if err := migrateQueuedMessagesToOwnTable(); err != nil {
		return fmt.Errorf("failed to migrate queued messages to own table: %w", err)
	}

	// Migrate: widen chat_history's role CHECK to allow 'system' (group-chat
	// system events). SQLite cannot ALTER a CHECK, so the table is rebuilt.
	//
	// MUST run AFTER migrateQueuedMessagesToOwnTable: that migration reads the
	// legacy queue_id/queued columns, which the rebuild's explicit column list
	// does not carry — running first would lose every queued message.
	if err := rebuildChatHistoryRoleCheckIfNeeded(); err != nil {
		return fmt.Errorf("failed to rebuild chat_history role CHECK: %w", err)
	}

	// device_connection_events (the old connections audit table) is retired and
	// dropped by migrateConnectionManagerSchema; no migration path reads it.

	// Clean up orphaned streaming messages from previous crashes/restarts.
	// Any message with streaming=1 at startup can never be finalized since
	// its stream no longer exists. Mark them as cancelled so the UI shows
	// an interrupted state instead of silently completing.
	// SKIP when called from CLI subcommands (task/rag) — the server process
	// may still be actively streaming, and these are NOT orphaned messages.

	// Migrate: replace old tts_summaries table (cache_key) with new schema (message_id).
	// The old table has cache_key as primary key; the new table uses message_id.
	// Since we don't do backward compatibility, drop the old table if it exists
	// and recreate with the new schema.
	var hasTTSCacheKey int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('tts_summaries') WHERE name='cache_key'").Scan(&hasTTSCacheKey)
	if hasTTSCacheKey > 0 {
		// Old table exists with cache_key — drop and recreate
		if _, err := store.WriteExec("DROP TABLE tts_summaries"); err != nil {
			return fmt.Errorf("failed to drop old tts_summaries table: %w", err)
		}
		if _, err := store.WriteExec(`
			CREATE TABLE tts_summaries (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				message_id   INTEGER NOT NULL,
				tts_summary  TEXT NOT NULL,
				created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
				UNIQUE(message_id)
			);
		`); err != nil {
			return fmt.Errorf("failed to create new tts_summaries table: %w", err)
		}
	}
	// Migrate: drop the legacy ai_raw_responses table. Raw ACP/CLI backend
	// output used to be persisted there for debugging, but a single turn could
	// produce a multi-hundred-MB row whose INSERT held the global write lock for
	// tens of seconds — stalling other sessions' streaming flushes and causing
	// their stream events to be dropped (silent assistant-output truncation).
	// The feature is removed, so drop any leftover table (and its indexes).
	// NOTE: DROP TABLE only frees pages to the freelist — the DB file keeps its
	// high-water mark. Reclaiming disk requires an offline `VACUUM`, which is
	// deliberately NOT run here (a full-file rewrite holding writeMu at startup
	// would be the very kind of long blocking write this removal is fixing).
	var hasRawResponses int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='ai_raw_responses'").Scan(&hasRawResponses)
	if hasRawResponses > 0 {
		_, _ = store.WriteExec("DROP INDEX IF EXISTS idx_raw_responses_session")
		_, _ = store.WriteExec("DROP INDEX IF EXISTS idx_raw_responses_message")
		if _, err := store.WriteExec("DROP TABLE ai_raw_responses"); err != nil {
			slog.Warn("failed to drop legacy ai_raw_responses table", slog.String("err", err.Error()))
		} else {
			slog.Info("dropped legacy ai_raw_responses table")
		}
	}

	// Create new tts_summaries table if it doesn't exist yet (fresh install)
	var hasTTSSummaries int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='tts_summaries'").Scan(&hasTTSSummaries)
	if hasTTSSummaries == 0 {
		if _, err := store.WriteExec(`
			CREATE TABLE tts_summaries (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				message_id   INTEGER NOT NULL,
				tts_summary  TEXT NOT NULL,
				created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
				UNIQUE(message_id)
			);
		`); err != nil {
			return fmt.Errorf("failed to create tts_summaries table: %w", err)
		}
	}

	// The read connection pool was opened by store.Open before schema creation,
	// so readers throughout InitDB use store.ReadDB() uniformly.
	if isServerStartup {
		var err error
		if doStartupRecovery != nil {
			err = doStartupRecovery()
		}
		if err != nil {
			return fmt.Errorf("startup recovery: %w", err)
		}
	}

	// Migrate: per-model agent-config-option picks (issue #746). Keyed by model
	// because the option LIST is model-scoped, so a pick made under one model
	// must not leak to another.
	var hasPreferredConfigOptions int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='preferred_config_options'").Scan(&hasPreferredConfigOptions)
	if hasPreferredConfigOptions == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN preferred_config_options TEXT NOT NULL DEFAULT '{}'"); err != nil {
			return fmt.Errorf("failed to add preferred_config_options column to agents: %w", err)
		}
	}

	// Migrate: add is_default column to recent_projects for server-side default project.
	var hasIsDefault int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('recent_projects') WHERE name='is_default'").Scan(&hasIsDefault)
	if hasIsDefault == 0 {
		if _, err := store.WriteExec("ALTER TABLE recent_projects ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add is_default column: %w", err)
		}
		// Backfill: set the most recently accessed project as default
		_, _ = store.WriteExec("UPDATE recent_projects SET is_default = 1 WHERE id = (SELECT id FROM recent_projects ORDER BY accessed_at DESC LIMIT 1)")
	}

	// Migrate: add preferred_mode column to agents for user's default ACP mode preference.
	var hasPreferredMode int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='preferred_mode'").Scan(&hasPreferredMode)
	if hasPreferredMode == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN preferred_mode TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add preferred_mode column: %w", err)
		}
	}

	// Migrate: add auto_approve column to agents for per-agent default of the
	// new-session auto-approve toggle (front-end default only; the session's
	// real flag lives in chat_sessions.auto_approve).
	var hasAgentAutoApprove int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='auto_approve'").Scan(&hasAgentAutoApprove)
	if hasAgentAutoApprove == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN auto_approve INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add auto_approve column: %w", err)
		}
	}

	// Migrate: add avatar column to agents for user-configured DiceBear avatars
	// (raw SVG string; "" = use the built-in per-backend icon).
	var hasAgentAvatar int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='avatar'").Scan(&hasAgentAvatar)
	if hasAgentAvatar == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN avatar TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add avatar column to agents: %w", err)
		}
	}

	// Migrate: add avatar provenance columns. A generated avatar's rendered SVG
	// alone cannot tell the picker which style/seed produced it, so reopening it
	// fell back to a default tile. These record that source; both are empty for
	// an uploaded image and for avatars created before this migration.
	var hasAgentAvatarStyle int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='avatar_style'").Scan(&hasAgentAvatarStyle)
	if hasAgentAvatarStyle == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN avatar_style TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add avatar_style column to agents: %w", err)
		}
	}
	var hasAgentAvatarSeed int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='avatar_seed'").Scan(&hasAgentAvatarSeed)
	if hasAgentAvatarSeed == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN avatar_seed TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add avatar_seed column to agents: %w", err)
		}
	}

	// Migrate: add disabled column to agents. A disabled agent is hidden from
	// every new-entry picker (new session / task / group member) while its
	// existing sessions and tasks keep running. Default 0 = enabled.
	var hasAgentDisabled int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='disabled'").Scan(&hasAgentDisabled)
	if hasAgentDisabled == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add disabled column to agents: %w", err)
		}
	}

	// Migrate: add project_id column to agents. NULL = global (visible in every
	// project); a value scopes the agent to that project only. Existing agents
	// default to NULL so they stay globally visible after the upgrade.
	var hasAgentProjectID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='project_id'").Scan(&hasAgentProjectID)
	if hasAgentProjectID == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN project_id INTEGER DEFAULT NULL"); err != nil {
			return fmt.Errorf("failed to add project_id column to agents: %w", err)
		}
	}

	// Migrate: add preset_id to providers — the models.dev id the row was
	// created from, used to fall back to the authoritative catalog when the
	// endpoint does not expose /models. Existing rows default to '' (unknown).
	var hasProviderPresetID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='preset_id'").Scan(&hasProviderPresetID)
	if hasProviderPresetID == 0 {
		if _, err := store.WriteExec("ALTER TABLE providers ADD COLUMN preset_id TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add preset_id to providers: %w", err)
		}
	}

	// Migrate: providers own the model list their endpoint serves. Existing
	// rows get an empty list, which means "not curated" (discovery decides).
	for _, col := range []struct{ name, ddl string }{
		{"models", "ALTER TABLE providers ADD COLUMN models TEXT NOT NULL DEFAULT '[]'"},
		{"default_model", "ALTER TABLE providers ADD COLUMN default_model TEXT NOT NULL DEFAULT ''"},
		// model_windows: the context windows the endpoint reported for its
		// models when its model list was probed (JSON object id → tokens).
		{"model_windows", "ALTER TABLE providers ADD COLUMN model_windows TEXT NOT NULL DEFAULT '{}'"},
		// context_windows: the context windows the USER configured per model
		// (JSON object id → tokens); outranks the endpoint report and catalog.
		{"context_windows", "ALTER TABLE providers ADD COLUMN context_windows TEXT NOT NULL DEFAULT '{}'"},
		// vision_overrides: the USER's per-model "can this model read images"
		// answers (JSON object id → bool); outranks the models.dev catalog.
		{"vision_overrides", "ALTER TABLE providers ADD COLUMN vision_overrides TEXT NOT NULL DEFAULT '{}'"},
	} {
		var has int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name=?", col.name).Scan(&has)
		if has == 0 {
			if _, err := store.WriteExec(col.ddl); err != nil {
				return fmt.Errorf("failed to add %s to providers: %w", col.name, err)
			}
		}
	}

	// Migrate: add provider_id column to agents. NULL = use the CLI's own
	// configuration (no injection); a value points at a row in providers.
	// Existing agents default to NULL, so nothing changes after the upgrade.
	var hasAgentProviderID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='provider_id'").Scan(&hasAgentProviderID)
	if hasAgentProviderID == 0 {
		if _, err := store.WriteExec("ALTER TABLE agents ADD COLUMN provider_id INTEGER DEFAULT NULL"); err != nil {
			return fmt.Errorf("failed to add provider_id column to agents: %w", err)
		}
	}

	// Migrate: per-agent MCP policy. Stores only WHICH global servers the agent
	// may use ({"mode":"all"|"none"|"selected","names":[...]}); the server
	// definitions live in config.yaml so API keys stay in one place.
	//
	// Default is the empty checklist: an empty row follows the default table
	// (built-in, app-provided and user-configured servers on), so a fresh
	// install picks up every server the user adds without ticking each agent.
	var hasAgentMCPServers int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='mcp_servers'").Scan(&hasAgentMCPServers)
	if hasAgentMCPServers == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN mcp_servers TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return fmt.Errorf("failed to add mcp_servers column to agents: %w", err)
		}
	}

	// Migrate: per-agent tool grant. Only the built-in backend reads it; every
	// external backend's tools live inside its own CLI, where a column here
	// would do nothing.
	//
	// Default is the empty grant (no read, no write, no exec): a fresh agent
	// can chat but cannot touch anything. The built-in backend is new, so no
	// existing row needs a backfill — an agent that was never granted tools
	// must not silently acquire them on upgrade.
	var hasAgentToolPolicy int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='tool_policy'").Scan(&hasAgentToolPolicy)
	if hasAgentToolPolicy == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN tool_policy TEXT NOT NULL DEFAULT '{"allow":[]}'`); err != nil {
			return fmt.Errorf("failed to add tool_policy column to agents: %w", err)
		}
	}

	// Migrate: the built-in agent's "do not read AGENTS.md" switch.
	//
	// Default 0 = inject. That is the safe direction: a row written before the
	// column existed keeps behaving exactly as it did, and turning injection
	// off has to be a deliberate act — a failed migration must never cost an
	// agent the rules that govern its project.
	var hasAgentSkipProjectContext int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='skip_project_context'").Scan(&hasAgentSkipProjectContext)
	if hasAgentSkipProjectContext == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN skip_project_context INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("failed to add skip_project_context column to agents: %w", err)
		}
	}

	// Migrate: per-agent skill whitelist.
	//
	// Default '[]' = inject NO cross-agent skill. That is the safe direction:
	// automatic injection spends prompt context and copies a skill's description
	// verbatim, so it must be an explicit choice per agent. Scanning, the
	// listing and the explicit "#name" reference are unaffected.
	var hasAgentSkillAllow int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='skill_allow'").Scan(&hasAgentSkillAllow)
	if hasAgentSkillAllow == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN skill_allow TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return fmt.Errorf("failed to add skill_allow column to agents: %w", err)
		}
	}

	// Migrate: the "unticked" half of the per-agent skill checklist. Default
	// '[]' means "nothing explicitly unticked", so every row written before the
	// column existed reads exactly as it did before (the whitelist in
	// skill_allow still decides).
	var hasAgentSkillUnpicked int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='skill_unpicked'").Scan(&hasAgentSkillUnpicked)
	if hasAgentSkillUnpicked == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN skill_unpicked TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return fmt.Errorf("failed to add skill_unpicked column to agents: %w", err)
		}
	}

	// Migrate: per-agent knowledge-base checklist (collection ids). Default is
	// an empty checklist, which by the default table reads as "every collection
	// on" — the same direction as MCP: a row written before the column existed
	// keeps behaving as it did (it could reach every collection), and a new
	// collection is automatically reachable without touching any agent row.
	var hasAgentKBCollections int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='kb_collections'").Scan(&hasAgentKBCollections)
	if hasAgentKBCollections == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN kb_collections TEXT NOT NULL DEFAULT '{"picked":[],"unpicked":[]}'`); err != nil {
			return fmt.Errorf("failed to add kb_collections column to agents: %w", err)
		}
	}

	// Migrate: per-agent delegation models (models a sub-task may run on, each
	// with the user's condition). Default '[]' = none, so a row written before
	// the column existed behaves exactly as before: sub-tasks run on the
	// parent's own model.
	var hasAgentDelegationModels int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='delegation_models'").Scan(&hasAgentDelegationModels)
	if hasAgentDelegationModels == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN delegation_models TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return fmt.Errorf("failed to add delegation_models column to agents: %w", err)
		}
	}

	// Migrate: agents materialized from an installed app's manifest. The pair
	// is the ownership key used by app upgrade/uninstall, so it must survive a
	// backend switch (the id does too, but the pair is what the sync looks up).
	var hasAgentSourceApp int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='source_app'").Scan(&hasAgentSourceApp)
	if hasAgentSourceApp == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN source_app TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("failed to add source_app column to agents: %w", err)
		}
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN source_key TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("failed to add source_key column to agents: %w", err)
		}
	}
	var hasAgentToolPolicyCustom int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='tool_policy_custom'").Scan(&hasAgentToolPolicyCustom)
	if hasAgentToolPolicyCustom == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN tool_policy_custom INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("failed to add tool_policy_custom column to agents: %w", err)
		}
	}
	if _, err := store.WriteExec(dbschema.AgentSourceIndexDDL); err != nil {
		return fmt.Errorf("failed to create agents source index: %w", err)
	}

	// Migrate: ensure the project scope column on the quick-send /
	// quick-command tables (project-scoped / 仅本项目 items). NULL means global;
	// a value scopes the item to that project only.
	if err := migrateQuickProjectScope(); err != nil {
		return err
	}

	// Migrate: agents reference an AI harness instance (harnesses.id) instead of
	// carrying the vendor name plus every capability column themselves. The
	// column is in dbschema.AgentDDL for fresh installs; an existing data dir
	// gets it here, and MigrateHarnessSplit fills it from the old backend column
	// and moves the capability columns to harnesses.
	var hasAgentHarnessID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='harness_id'").Scan(&hasAgentHarnessID)
	if hasAgentHarnessID == 0 {
		if _, err := store.WriteExec(`ALTER TABLE agents ADD COLUMN harness_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("failed to add harness_id column to agents: %w", err)
		}
	}
	if _, err := store.WriteExec(dbschema.AgentHarnessIndexDDL); err != nil {
		return fmt.Errorf("failed to create agents harness index: %w", err)
	}

	// Migrate: harnesses.tool_budgets — the per-turn tool budget set moved from
	// the agent to the harness (see model.ToolBudgets). The column is in
	// dbschema.HarnessesDDL for fresh installs; an existing data dir gets it
	// here.
	var hasHarnessToolBudgets int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('harnesses') WHERE name='tool_budgets'").Scan(&hasHarnessToolBudgets)
	if hasHarnessToolBudgets == 0 {
		if _, err := store.WriteExec(`ALTER TABLE harnesses ADD COLUMN tool_budgets TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return fmt.Errorf("failed to add tool_budgets column to harnesses: %w", err)
		}
	}

	// Migrate: harnesses.base_prompt — the built-in agent's base prompt became
	// editable per harness (see model.Harness.BasePrompt). '' means the default.
	var hasHarnessBasePrompt int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('harnesses') WHERE name='base_prompt'").Scan(&hasHarnessBasePrompt)
	if hasHarnessBasePrompt == 0 {
		if _, err := store.WriteExec(`ALTER TABLE harnesses ADD COLUMN base_prompt TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("failed to add base_prompt column to harnesses: %w", err)
		}
	}

	// Migrate: drop source column from agents — no longer used for agent origin tracking.
	var hasAgentSource int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='source'").Scan(&hasAgentSource)
	if hasAgentSource > 0 {
		_, _ = store.WriteExec("DROP INDEX IF EXISTS idx_agents_source")
		if _, err := store.WriteExec("ALTER TABLE agents DROP COLUMN source"); err != nil {
			return fmt.Errorf("failed to drop source column from agents: %w", err)
		}
		slog.Info("dropped source column from agents table")
	}

	// Migrate: add duration_ms column to chat_tool_calls for per-tool execution time.
	var hasToolCallDuration int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_tool_calls') WHERE name='duration_ms'").Scan(&hasToolCallDuration)
	if hasToolCallDuration == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_tool_calls ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add duration_ms column to chat_tool_calls: %w", err)
		}
	}

	// Migrate: add message_id column to chat_recommendations so a recommendation
	// can be bound to the exact assistant message it was generated for. This lets
	// the client reject stale recommendations (from an earlier reply) instead of
	// briefly showing the previous reply's recommendation.
	var hasRecMessageID int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_recommendations') WHERE name='message_id'").Scan(&hasRecMessageID)
	if hasRecMessageID == 0 {
		if _, err := store.WriteExec("ALTER TABLE chat_recommendations ADD COLUMN message_id INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("failed to add message_id column to chat_recommendations: %w", err)
		}
	}

	// Migrate: add root column to file_shares. Pre-existing rows get '' and
	// readers fall back to the shared file's own directory — the safe
	// direction, since it can only narrow what the link exposes.
	var hasShareRoot int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('file_shares') WHERE name='root'").Scan(&hasShareRoot)
	if hasShareRoot == 0 {
		if _, err := store.WriteExec("ALTER TABLE file_shares ADD COLUMN root TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("failed to add root column to file_shares: %w", err)
		}
	}

	// Migrate: add last_session_id to the push subscriber tables. This is the
	// sticky target for messages that carry no "@{shortID}" prefix — a plain
	// text or a file/image sent from DingTalk/Feishu goes to the session the
	// user last addressed. Pre-existing rows get '' and the handler falls back
	// to the "/ls" hint rather than guessing a target.
	for _, tbl := range []string{"dingtalk_subscribers", "feishu_subscribers", "wechat_subscribers"} {
		var exists int
		_ = store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name='last_session_id'", tbl,
		).Scan(&exists)
		if exists == 0 {
			if _, err := store.WriteExec(fmt.Sprintf(
				"ALTER TABLE %s ADD COLUMN last_session_id TEXT NOT NULL DEFAULT ''", tbl,
			)); err != nil {
				return fmt.Errorf("failed to add %s.last_session_id column: %w", tbl, err)
			}
		}
	}

	// Migrate: add context_token to wechat_subscribers. WeChat refuses an
	// outbound message that carries no context_token, and the platform only
	// mints one on an inbound message. The SDK caches them in a process-local
	// sync.Map, so without this column every server restart silently disables
	// push until each user happens to message the bot again.
	//
	// CREATE TABLE IF NOT EXISTS is a no-op on an existing table, so a database
	// created before this column existed only gets it from here.
	var hasContextToken int
	_ = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('wechat_subscribers') WHERE name='context_token'",
	).Scan(&hasContextToken)
	if hasContextToken == 0 {
		if _, err := store.WriteExec(
			"ALTER TABLE wechat_subscribers ADD COLUMN context_token TEXT NOT NULL DEFAULT ''",
		); err != nil {
			return fmt.Errorf("failed to add wechat_subscribers.context_token column: %w", err)
		}
	}

	// 结构重建类步骤（每次启动探针自查，不记账）：给 chat_thinking 补 seq 列。
	// 必须在数据迁移里「抽思考文本」那条之前跑完，它的插入要满足新约束。
	if err := migrateChatThinkingSeq(); err != nil {
		return fmt.Errorf("failed to migrate chat_thinking schema: %w", err)
	}

	// 全部按名字记账的数据转换迁移：名单与先后顺序统一写在 data_migrations.go。
	// 返回值是没跑完的那几条（runOnce 已经记了日志、没记账，下次启动重试）。
	//
	// 两种处理：
	//   - **harness 拆分**没跑完 → 拒绝启动。它是唯一一条「半迁移的库不能跑」的
	//     迁移：agents.harness_id 是空的（每个专家的 Backend 变空，会话全挂），
	//     而 agents.backend 仍是 NOT NULL 无默认值、新代码又不再写它，建/复制
	//     专家直接失败。报错退出让人看见原因，修好后重启会重跑这条迁移。
	//   - 其它迁移没跑完 → 跳过 dropRetiredColumns（列被删掉而数据还没搬走就是
	//     不可恢复的丢失），本次启动照常。dropRetiredColumns 是探针自愈的，下次
	//     启动会补上。
	failed := runDataMigrations()
	if harnessSplitFailed(failed) {
		return fmt.Errorf("harness split migration did not complete; refusing to start so no data is lost")
	}
	if len(failed) > 0 {
		slog.Warn("data migrations did not complete; skipping retired-column drop so no data is lost",
			"failed", strings.Join(failed, ", "))
		return nil
	}

	// Migrate: drop columns nothing reads or writes any more. Runs last: every
	// earlier migration (and the title_source backfill) may still touch them.
	if err := dropRetiredColumns(); err != nil {
		return err
	}

	return nil
}

// harnessSplitFailed reports whether the harness split migration is among the
// ones that did not complete this boot.
func harnessSplitFailed(failed []string) bool {
	for _, n := range failed {
		if n == migHarnessSplit {
			return true
		}
	}
	return false
}

// retiredColumn is one column that no longer exists in the current DDL.
type retiredColumn struct {
	table  string
	column string
}

// retiredColumns are columns the schema no longer defines. Each is probed and
// dropped in place rather than recorded in schema_migrations: a column probe is
// self-healing, so a half-applied upgrade simply finishes on the next start.
//
// Dropping is deliberate and one-way. These columns are either never read or
// written (leftovers from the persona-era and the old transport selector), or
// write-only duplicates of data that is already persisted in the message's own
// content JSON. Older binaries that still SELECT them will fail against a
// migrated database — that is the accepted cost of removing them.
var retiredColumns = []retiredColumn{
	// agents: superseded by acp_command (transport is derived), by the avatar
	// columns (icon), and by acp_thinking_efforts_by_model (the agent-level
	// effort list). command was a CLI binary override that the upsert merely
	// reset to '' on every save.
	{"agents", "icon"},
	{"agents", "command"},
	{"agents", "transport"},
	{"agents", "acp_available_thinking_efforts"},
	// agents.thinking_effort_by_model: a per-model effort memory that chat
	// sessions wrote on every pick. It made one conversation's choice the
	// default for every other conversation on the same model ("I changed one
	// chat and all of them changed"). The agent's default effort is
	// preferred_thinking_effort, configured in Settings; a session's own pick
	// lives in that session's context_state.
	{"agents", "thinking_effort_by_model"},
	// chat_sessions: transport was never populated (0 of 2375 rows) and the
	// path is derived from the agent's acp_command; title_renamed was replaced
	// by title_source.
	{dbschema.TableChatSessions, "transport"},
	{dbschema.TableChatSessions, "title_renamed"},
	// chat_metadata: transport was written but never queried. The same value is
	// still persisted in the message content JSON and displayed from there.
	{dbschema.TableChatMetadata, "transport"},
	// live_notes: the recorder writes dir_name; dir_path only ever appeared on
	// old test rows and went stale as soon as a project was renamed.
	{"live_notes", "dir_path"},
	// live_notes: the pre-artifact job state. Every one of these is superseded
	// by live_notes_artifacts (job_status / error / content_at); file_path was
	// only where the minutes had been written, which the payload derives from
	// the meeting folder instead. Their values are carried into the artifact
	// table by MigrateLiveNotesArtifactStates before this pass drops them.
	{"live_notes", "status"},
	{"live_notes", "error"},
	{"live_notes", "file_path"},
	{"live_notes", "revise_status"},
	{"live_notes", "revise_error"},
	// voiceprint_settings: the global on/off switch is gone. Diarization is
	// gated by the meeting's own toggle, so a second global switch had no
	// reader left.
	{"voiceprint_settings", "enabled"},
	// agents: AI-side facts that moved to harnesses (MigrateHarnessSplit copies
	// them there first; this pass drops them from the agents row, which keeps
	// only persona and preferences). `backend` is the vendor slug whose values
	// became harness ids; `acp_command` and the capability columns are the
	// harness's own snapshot now.
	{"agents", "backend"},
	{"agents", "acp_command"},
	{"agents", "models"},
	{"agents", "models_auto_detected"},
	{"agents", "thinking_effort_levels"},
	{"agents", "acp_available_modes"},
	{"agents", "acp_thinking_efforts_by_model"},
	{"agents", "acp_available_commands"},
	{"agents", "acp_available_models"},
	{"agents", "acp_initialized"},
	{"agents", "acp_config_options"},
	{"agents", "acp_extra_config_options"},
	{"agents", "acp_mcp_http"},
	{"agents", "acp_mcp_sse"},
	{"agents", "acp_load_session"},
	{"agents", "acp_list_sessions"},
	{"agents", "acp_delete_session_probed"},
	{"agents", "acp_delete_session_confirmed"},
	{"agents", "acp_fork_session_probed"},
	{"agents", "acp_fork_session_confirmed"},
	// harnesses.specialty: the vendor preset's short description was copied
	// onto the harness row at split time but described the expert's persona,
	// not the runnable AI. It is no longer read or written anywhere.
	{"harnesses", "specialty"},
	// harnesses.sort_order: the harness list is no longer drag-reorderable
	// (the default agent created for each harness removes the need to keep
	// favorites on top). Nothing reads or writes the column any more.
	{"harnesses", "sort_order"},
	// workflow_run_nodes: the old state model's three columns (failure_kind / attempt /
	// origin) are gone — a node has no "failure" any more (every non-handoff ending is
	// paused, with the reason in the error column), retries were never implemented
	// (attempt stayed 0), and reruns no longer exist (origin was only ever 'rerun').
	{"workflow_run_nodes", "failure_kind"},
	{"workflow_run_nodes", "attempt"},
	{"workflow_run_nodes", "origin"},
	// todos: the "which conversation recorded this" columns were never used
	// (the feature shipped without a reader) and are gone from the DDL. Dropped
	// unconditionally — no data migration, the values were only ever a link to
	// the source session and the feature is not released.
	{"todos", "source_session_id"},
	{"todos", "source_message_id"},
	{"todos", "source_agent_id"},
}

func dropRetiredColumns() error {
	// Carry the one fact title_renamed alone recorded into title_source before
	// dropping it: rows the user had manually renamed. The backfill above has
	// already given every row a source, so this only upgrades the rows that were
	// really custom. Probed because fresh databases never create the column.
	if tableHasColumn(dbschema.TableChatSessions, "title_renamed") {
		if _, err := store.WriteExec(
			`UPDATE chat_sessions SET title_source = 'custom'
			  WHERE title_renamed = 1 AND title_source <> 'custom'`,
		); err != nil {
			return fmt.Errorf("failed to carry title_renamed into title_source: %w", err)
		}
	}
	// Agents lost their `backend` column to the harness split: the old index
	// references a column that is about to be dropped, and SQLite refuses to
	// drop a column an index still names. The replacement index is created by
	// the harness_id column migration above.
	if tableHasColumn("agents", "backend") {
		if _, err := store.WriteExec("DROP INDEX IF EXISTS idx_agents_backend"); err != nil {
			return fmt.Errorf("failed to drop idx_agents_backend: %w", err)
		}
	}
	for _, rc := range retiredColumns {
		if !tableHasColumn(rc.table, rc.column) {
			continue
		}
		if _, err := store.WriteExec(
			fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", rc.table, rc.column),
		); err != nil {
			return fmt.Errorf("failed to drop %s.%s: %w", rc.table, rc.column, err)
		}
	}
	return nil
}

// tableHasColumn reports whether table has the named column. Table and column
// come from retiredColumns, never from user input.
func tableHasColumn(table, column string) bool {
	var n int
	_ = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column,
	).Scan(&n)
	return n > 0
}

// dropChatSummariesTable removes the reading-summary table. The feature was
// removed; rows are derived data, so nothing irreplaceable is lost.
func dropChatSummariesTable() bool {
	if _, err := store.WriteExec("DROP TABLE IF EXISTS summaries"); err != nil {
		slog.Error("drop summaries table failed", slog.String("err", err.Error()))
		return false
	}
	return true
}

// migrateChatMetadataLedger converts chat_metadata into a standalone usage
// ledger that outlives the messages it describes.
//
// Older databases declared `FOREIGN KEY (message_id) REFERENCES chat_history(id)
// ON DELETE CASCADE`, so hard-deleting a session (or rewinding / replacing its
// history) silently destroyed the token/cost record for work that really was
// performed, under-counting usage statistics. SQLite cannot drop a constraint
// with ALTER TABLE, so the table is rebuilt without the FK. Denormalized
// attribution columns (project_id/backend/agent_id/clawbench_session_id) are
// then backfilled from the still-present chat_history/chat_sessions rows.
//
// Idempotent: skips when the table has no foreign key (fresh installs create it
// without one, and a rerun after a partial migration is a no-op). Runs inside a
// single write transaction — any failure rolls back to the original table.
func migrateChatMetadataLedger() error {
	var tableExists int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_metadata'").Scan(&tableExists); err != nil {
		return err
	}
	if tableExists == 0 {
		return nil
	}

	// PRAGMA foreign_key_list returns one row per FK; empty means the ledger is
	// already standalone.
	var fkCount int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_list('chat_metadata')").Scan(&fkCount); err != nil {
		return err
	}
	if fkCount > 0 {
		if err := rebuildChatMetadataWithoutFK(); err != nil {
			return err
		}
		slog.Info("migrated chat_metadata to standalone usage ledger (foreign key removed)")
	}

	// Backfill attribution for rows written before these columns existed. Only
	// rows whose chat_history row still exists can be recovered; rows already
	// orphaned by a past cascade delete stay empty. The `h.project_id != 0`
	// term keeps this a true no-op on later startups: a row whose history
	// project is itself unattributed (0) cannot be recovered, so it must not
	// match the predicate again (otherwise the UPDATE would re-run every boot).
	var needsBackfill int
	if err := store.ReadDB().QueryRow(`
		SELECT COUNT(*) FROM chat_metadata m
		WHERE m.project_id = 0
		  AND EXISTS (SELECT 1 FROM chat_history h WHERE h.id = m.message_id AND h.project_id != 0)
	`).Scan(&needsBackfill); err != nil {
		return err
	}
	if needsBackfill == 0 {
		return nil
	}

	_, err := store.WriteExec(`
		UPDATE chat_metadata SET
			project_id = COALESCE((SELECT h.project_id FROM chat_history h WHERE h.id = chat_metadata.message_id), 0),
			backend = COALESCE((SELECT h.backend FROM chat_history h WHERE h.id = chat_metadata.message_id), ''),
			clawbench_session_id = COALESCE((SELECT h.session_id FROM chat_history h WHERE h.id = chat_metadata.message_id), ''),
			agent_id = COALESCE((SELECT s.agent_id FROM chat_history h JOIN chat_sessions s ON s.id = h.session_id WHERE h.id = chat_metadata.message_id), '')
		WHERE project_id = 0
		  AND EXISTS (SELECT 1 FROM chat_history h WHERE h.id = chat_metadata.message_id AND h.project_id != 0)
	`)
	if err != nil {
		return fmt.Errorf("backfill ledger attribution: %w", err)
	}
	slog.Info("backfilled chat_metadata ledger attribution", slog.Int("rows", needsBackfill))
	return nil
}

// rebuildChatMetadataWithoutFK recreates chat_metadata without the message_id
// foreign key, preserving every row. Must run after the ALTER TABLE column
// additions so the source table already carries all current columns.
func rebuildChatMetadataWithoutFK() error {
	const cols = "message_id, mode, thinking_effort, model, input_tokens, output_tokens, " +
		"duration_ms, wall_ms, cost_usd, stop_reason, is_error, error_message, " +
		"cached_read_tokens, cached_write_tokens, thought_tokens, total_tokens, " +
		"cache_creation_tokens, cache_hit_tokens, cache_miss_tokens, credit, " +
		"usage_by_category, session_id, request_id, trace_id, agent_message_id, " +
		"message_request_id, request_model_name, response_model_id, finish_reason, " +
		"outcome, agent_phase, project_id, backend, agent_id, clawbench_session_id, created_at"

	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`CREATE TABLE chat_metadata_new (
		message_id INTEGER PRIMARY KEY,
		mode TEXT DEFAULT '',
		thinking_effort TEXT DEFAULT '',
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
		project_id INTEGER DEFAULT 0,
		backend TEXT DEFAULT '',
		agent_id TEXT DEFAULT '',
		clawbench_session_id TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("create chat_metadata_new: %w", err)
	}

	if _, err := tx.Exec("INSERT INTO chat_metadata_new (" + cols + ") SELECT " + cols + " FROM chat_metadata"); err != nil {
		return fmt.Errorf("copy chat_metadata rows: %w", err)
	}

	if _, err := tx.Exec("DROP TABLE chat_metadata"); err != nil {
		return fmt.Errorf("drop chat_metadata: %w", err)
	}
	if _, err := tx.Exec("ALTER TABLE chat_metadata_new RENAME TO chat_metadata"); err != nil {
		return fmt.Errorf("rename chat_metadata_new: %w", err)
	}

	// Indexes are dropped with the old table — recreate them on the renamed one.
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_chat_metadata_model ON chat_metadata(model)",
		"CREATE INDEX IF NOT EXISTS idx_chat_metadata_created ON chat_metadata(created_at)",
		"CREATE INDEX IF NOT EXISTS idx_chat_metadata_project_created ON chat_metadata(project_id, created_at)",
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("recreate chat_metadata index: %w", err)
		}
	}

	return tx.Commit()
}

// migrateChatThinkingSeq rebuilds chat_thinking with a seq column for
// incremental streaming persistence. Older databases created chat_thinking
// without seq and with UNIQUE(think_id, message_id) (one full-text row per
// think block). SQLite cannot alter a UNIQUE constraint, so the table is
// rebuilt atomically: existing rows become seq=0 single-chunk records.
//
// Idempotent: skips when the seq column already exists (fresh installs get the
// new schema directly from CREATE TABLE; a rerun after a partial migration is
// a no-op). Runs inside a single write transaction — any failure rolls back to
// the original table.
func migrateChatThinkingSeq() error {
	// Only relevant when the table exists (fresh installs create it with seq).
	var tableExists int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='chat_thinking'").Scan(&tableExists); err != nil {
		return err
	}
	if tableExists == 0 {
		return nil
	}
	var hasSeq int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('chat_thinking') WHERE name='seq'").Scan(&hasSeq); err != nil {
		return err
	}
	if hasSeq > 0 {
		return nil
	}

	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`CREATE TABLE chat_thinking_new (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id INTEGER NOT NULL REFERENCES chat_history(id) ON DELETE CASCADE,
		session_id TEXT NOT NULL,
		think_id TEXT NOT NULL,
		seq INTEGER NOT NULL DEFAULT 0,
		text TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(think_id, message_id, seq)
	)`); err != nil {
		return fmt.Errorf("create chat_thinking_new: %w", err)
	}

	// Existing rows: one per (think_id, message_id) under the old UNIQUE —
	// safe 1:1 copy as seq=0. Preserve ids so AUTOINCREMENT counters don't jump.
	// Orphan rows (message_id with no chat_history row, possible in databases
	// created before foreign keys were enforced) are skipped rather than making
	// the migration fail under the new table's FK constraint.
	if _, err := tx.Exec(`INSERT INTO chat_thinking_new
		(id, message_id, session_id, think_id, seq, text, created_at)
		SELECT t.id, t.message_id, t.session_id, t.think_id, 0, t.text, t.created_at
		FROM chat_thinking t
		WHERE EXISTS (SELECT 1 FROM chat_history h WHERE h.id = t.message_id)`); err != nil {
		return fmt.Errorf("copy chat_thinking rows: %w", err)
	}

	if _, err := tx.Exec("DROP TABLE chat_thinking"); err != nil {
		return fmt.Errorf("drop chat_thinking: %w", err)
	}
	if _, err := tx.Exec("ALTER TABLE chat_thinking_new RENAME TO chat_thinking"); err != nil {
		return fmt.Errorf("rename chat_thinking_new: %w", err)
	}

	// Indexes are dropped with the old table — recreate them on the renamed one.
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_thinking_message ON chat_thinking(message_id)"); err != nil {
		return fmt.Errorf("recreate idx_thinking_message: %w", err)
	}
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_thinking_session ON chat_thinking(session_id, created_at DESC)"); err != nil {
		return fmt.Errorf("recreate idx_thinking_session: %w", err)
	}

	slog.Info("migrated chat_thinking to chunked storage (seq column added)")
	return tx.Commit()
}

// dbschema.ChatHistoryRoleCheckMigrationCols is the canonical chat_history column set,
// in production order. The rebuilt table always declares exactly these columns;
// the copy step populates only the subset the source actually carries (see
// rebuildChatHistoryRoleCheckIfNeeded), so a legacy database that predates an
// optional column is migrated rather than rejected.

// chatHistoryRoleCheckMigrationDDL is the rebuilt table: identical to the
// production CREATE TABLE except the relaxed CHECK. Only the CHECK changes —
// every column, default and NOT NULL must match the production DDL exactly, or
// the migrated database diverges from a fresh one.
const chatHistoryRoleCheckMigrationDDL = `
	CREATE TABLE chat_history_new (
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
		external_message_id TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		completed_at DATETIME
	)`

// chatHistoryRoleCheckMigrationIndexes recreates every index on chat_history.
// DROP TABLE drops the table's indexes with it, so they must be rebuilt by hand.
var chatHistoryRoleCheckMigrationIndexes = []string{
	"CREATE INDEX IF NOT EXISTS idx_history_session ON chat_history(project_id, backend, session_id, created_at)",
	"CREATE INDEX IF NOT EXISTS idx_history_session_id ON chat_history(session_id, role, streaming, created_at)",
	"CREATE INDEX IF NOT EXISTS idx_history_session_stream ON chat_history(session_id, streaming)",
	"CREATE INDEX IF NOT EXISTS idx_history_unread ON chat_history(project_id, role, streaming, created_at)",
	"CREATE INDEX IF NOT EXISTS idx_history_sess_unread ON chat_history(session_id, role, streaming, project_id)",
	"CREATE INDEX IF NOT EXISTS idx_history_indexing ON chat_history(streaming, indexed)",
}

// chatHistoryExistingColumns returns the set of columns currently on
// chat_history. Used by the rebuild to copy only columns that exist, so a
// database predating an optional column migrates instead of failing.
func chatHistoryExistingColumns() (map[string]bool, error) {
	rows, err := store.ReadDB().Query("SELECT name FROM pragma_table_info('chat_history')")
	if err != nil {
		return nil, fmt.Errorf("read chat_history columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	cols := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan chat_history column: %w", err)
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat_history columns: %w", err)
	}
	return cols, nil
}

// rebuildChatHistoryRoleCheckIfNeeded widens chat_history's role CHECK from
// ('user','assistant') to include 'system', so group-chat system events (member
// joins/leaves) can be persisted without masquerading as assistant replies
// (which would pollute unread counts, auto-titles and resume detection).
//
// SQLite cannot ALTER a CHECK constraint, so the table is rebuilt atomically:
// CREATE new → INSERT SELECT → DROP → RENAME, all in one transaction.
//
// Two hazards make the naive rebuild wrong, and both are handled here:
//
//  1. DROP TABLE chat_history with PRAGMA foreign_keys=ON performs an implicit
//     DELETE FROM, which fires the ON DELETE CASCADE of chat_thinking and
//     chat_tool_calls — silently destroying every thought and tool call in the
//     database. The rebuild therefore runs on a single pinned connection with
//     foreign_keys=OFF (the procedure the SQLite docs prescribe for ALTER
//     TABLE), restoring it before the connection returns to the pool.
//
//  2. This must run AFTER migrateQueuedMessagesToOwnTable. That migration reads
//     the legacy queue_id/queued columns; the rebuild's explicit column list
//     does not carry them, so running first would make its SELECT fail and
//     permanently lose every in-flight queued message on the upgrade.
//
// Idempotent: skips when the stored DDL already contains 'system' (fresh
// installs get the new CHECK directly from CREATE TABLE). A crash mid-rebuild
// rolls back to the original table because the whole thing is one transaction.
func rebuildChatHistoryRoleCheckIfNeeded() error {
	if !store.DBReady() {
		return nil
	}
	needed, err := chatHistoryRoleCheckRebuildNeeded()
	if err != nil {
		return err
	}
	if !needed {
		return nil
	}
	colList, err := chatHistoryCopyColumnList()
	if err != nil {
		return err
	}
	if colList == "" {
		return nil
	}

	// Row count before the copy, for the lossless-copy check after COMMIT.
	var rowsBefore int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history").Scan(&rowsBefore); err != nil {
		return fmt.Errorf("count chat_history rows: %w", err)
	}

	ctx := context.Background()
	// Take the global write mutex, then pin a single connection for the whole
	// rebuild: PRAGMA foreign_keys is per-connection, so it must be toggled on
	// the exact connection that runs DROP TABLE, and that connection must not
	// return to the pool with FK off.
	store.WriteLock()
	conn, err := store.WriteDBRaw().Conn(ctx)
	if err != nil {
		store.WriteUnlock()
		return fmt.Errorf("acquire write connection for chat_history rebuild: %w", err)
	}
	defer func() {
		// Restore FK enforcement before the connection goes back to the pool.
		_, _ = conn.ExecContext(ctx, "PRAGMA foreign_keys=ON")
		_ = conn.Close()
		store.WriteUnlock()
	}()

	if err := execChatHistoryRoleCheckRebuild(ctx, conn, colList); err != nil {
		return err
	}

	// Sanity: the copy must be lossless. A row-count mismatch here means the
	// INSERT SELECT silently dropped rows (e.g. a NULL in a NOT NULL column) —
	// fail loudly rather than serve a half-populated history.
	var rowsAfter int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history").Scan(&rowsAfter); err != nil {
		return fmt.Errorf("verify chat_history row count: %w", err)
	}
	if rowsAfter != rowsBefore {
		return fmt.Errorf("chat_history rebuild lost rows: before=%d after=%d", rowsBefore, rowsAfter)
	}
	slog.Info("rebuilt chat_history to allow role='system'", slog.Int("rows", rowsAfter))
	return nil
}

// chatHistoryRoleCheckRebuildNeeded reports whether chat_history still carries a
// role CHECK that lacks 'system'. A missing table, an already-widened CHECK, or
// a table with no role CHECK at all all return false (nothing to do).
func chatHistoryRoleCheckRebuildNeeded() (bool, error) {
	var ddl string
	if err := store.ReadDB().QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='chat_history'",
	).Scan(&ddl); err != nil {
		if err == sql.ErrNoRows {
			return false, nil // no chat_history yet (fresh DB, created by createTables)
		}
		return false, fmt.Errorf("read chat_history DDL: %w", err)
	}
	// A table that already accepts 'system' is left untouched.
	if strings.Contains(ddl, "'system'") {
		return false, nil
	}
	// Only rebuild when there is actually a role CHECK to widen: a table with no
	// role CHECK already accepts 'system', so rebuilding it would be pure churn
	// (and would needlessly rewrite test fixtures that omit the constraint).
	if !strings.Contains(ddl, "CHECK(role") && !strings.Contains(ddl, "CHECK (role") {
		return false, nil
	}
	return true, nil
}

// chatHistoryCopyColumnList returns the comma-separated intersection of the
// canonical column set and the columns the live table actually carries.
//
// Production always has every column by now (the ALTERs in InitDB add the late
// ones), but a very old database can still predate an optional column such as
// files; naming a column that does not exist would make the INSERT ... SELECT
// fail and the server refuse to start after an upgrade.
func chatHistoryCopyColumnList() (string, error) {
	srcCols, err := chatHistoryExistingColumns()
	if err != nil {
		return "", err
	}
	if len(srcCols) == 0 {
		return "", nil
	}
	// id/project_id/role/content are NOT NULL and must be present; a table
	// missing any of them is not a chat_history we can safely rebuild.
	for _, required := range []string{"id", "project_id", "role", "content"} {
		if !srcCols[required] {
			return "", fmt.Errorf("chat_history missing required column %q; refusing to rebuild", required)
		}
	}
	copyCols := make([]string, 0, len(srcCols))
	for _, c := range dbschema.ChatHistoryRoleCheckMigrationCols {
		if srcCols[c] {
			copyCols = append(copyCols, c)
		}
	}
	return strings.Join(copyCols, ", "), nil
}

// execChatHistoryRoleCheckRebuild runs the CREATE → INSERT SELECT → DROP →
// RENAME sequence plus index recreation in one transaction on conn. The caller
// has pinned conn and disabled foreign keys on it.
func execChatHistoryRoleCheckRebuild(ctx context.Context, conn *sql.Conn, colList string) error {
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return fmt.Errorf("disable foreign keys for chat_history rebuild: %w", err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin chat_history rebuild: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, chatHistoryRoleCheckMigrationDDL); err != nil {
		return fmt.Errorf("create chat_history_new: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO chat_history_new ("+colList+") SELECT "+colList+" FROM chat_history"); err != nil {
		return fmt.Errorf("copy chat_history rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DROP TABLE chat_history"); err != nil {
		return fmt.Errorf("drop chat_history: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE chat_history_new RENAME TO chat_history"); err != nil {
		return fmt.Errorf("rename chat_history_new: %w", err)
	}
	// Indexes are dropped with the old table — recreate them on the renamed one.
	for _, stmt := range chatHistoryRoleCheckMigrationIndexes {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("recreate chat_history index: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit chat_history rebuild: %w", err)
	}
	return nil
}

// migrateQuickProjectScope ensures the quick-send and quick-command tables carry
// the project scope column and rebuilds the per-project auto_execute unique
// index. Idempotent: skips if the column already exists.
//
// The column is project_id, not project_path: migrateProjectsToIDs converts
// these tables along with every other project-scoped one. This function only
// has to cover databases old enough to predate project scoping entirely.
func migrateQuickProjectScope() error {
	for _, table := range []string{"terminal_quick_commands", "chat_quick_send"} {
		var hasCol int
		_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM pragma_table_info('" + table + "') WHERE name='project_id'").Scan(&hasCol)
		if hasCol == 0 {
			if _, err := store.WriteExec("ALTER TABLE " + table + " ADD COLUMN project_id INTEGER DEFAULT NULL"); err != nil {
				return fmt.Errorf("failed to add project_id column to %s: %w", table, err)
			}
		}
	}
	// Rebuild the auto_execute unique index to be per-project scope. 0 stands in
	// for the NULL (global) scope so a global row and one per project coexist.
	_, _ = store.WriteExec("DROP INDEX IF EXISTS idx_quick_commands_auto_execute")
	if _, err := store.WriteExec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_quick_commands_auto_execute
		ON terminal_quick_commands(COALESCE(project_id, 0), auto_execute)
		WHERE auto_execute = 1`); err != nil {
		return fmt.Errorf("failed to rebuild auto_execute index: %w", err)
	}
	return nil
}

// MigrateMetadataFromContent scans chat_history rows with metadata embedded in
// the content JSON and inserts them into the chat_metadata table.
// Rows already present in chat_metadata are skipped.
// Runs in batches of 500 to avoid excessive memory usage on large databases.
//
// Copy-origin sessions are excluded: ForkSession / continue-conversation copy
// assistant content verbatim (including the embedded metadata), so their
// messages would otherwise be re-migrated here and double-count usage that the
// source session already contributed. ACP replay-replace messages carry only
// {"transport":"acp"} and are likewise skipped.
func MigrateMetadataFromContent() bool {
	// Count how many rows need migration
	var needed int
	if err := store.ReadDB().QueryRow(`
		SELECT COUNT(*) FROM chat_history h
		WHERE h.role = 'assistant'
		  AND h.content LIKE '%"metadata"%'
		  AND NOT EXISTS (SELECT 1 FROM chat_metadata m WHERE m.message_id = h.id)
		  AND NOT EXISTS (
			SELECT 1 FROM chat_sessions s
			WHERE s.id = h.session_id AND s.source_session_id IS NOT NULL
		  )
	`).Scan(&needed); err != nil {
		slog.Error("metadata migration: count failed", slog.String("err", err.Error()))
		return false
	}
	if needed == 0 {
		return true
	}
	slog.Info("migrating metadata from chat_history to chat_metadata", slog.Int("rows", needed))

	batchSize := 500
	offset := 0
	migrated := 0

	for {
		batch, err := migrateMetadataBatch(batchSize, offset)
		if err != nil {
			slog.Error("metadata migration: query failed", slog.String("err", err.Error()))
			return false
		}

		if len(batch) == 0 {
			break
		}

		for _, r := range batch {
			var contentMap struct {
				Metadata *ai.Metadata `json:"metadata"`
			}
			if err := json.Unmarshal([]byte(r.Content), &contentMap); err != nil || contentMap.Metadata == nil {
				continue
			}
			// SaveMetadata writes every chat_metadata column from the Metadata
			// struct (token splits, cost, category breakdown, trace identity).
			// INSERT OR IGNORE is implied: SaveMetadata uses INSERT OR REPLACE,
			// which is safe here because the batch only picks rows NOT already
			// present in chat_metadata (see migrateMetadataBatch predicate).
			if err := saveMetadata(r.ID, contentMap.Metadata); err != nil {
				slog.Warn("metadata migration: insert failed", slog.Int64("message_id", r.ID), slog.String("err", err.Error()))
				continue
			}
			migrated++
		}

		if len(batch) < batchSize {
			break
		}
		offset += batchSize
	}

	slog.Info("metadata migration complete", slog.Int("migrated", migrated), slog.Int("needed", needed))
	return true
}

// migrateMetadataBatch fetches one batch of assistant messages with metadata
// that haven't been migrated to chat_metadata yet.
func migrateMetadataBatch(batchSize, offset int) ([]struct {
	ID      int64
	Content string
}, error,
) {
	rows, err := store.ReadDB().Query(
		`
		SELECT h.id, h.content FROM chat_history h
		WHERE h.role = 'assistant'
		  AND h.content LIKE '%"metadata"%'
		  AND NOT EXISTS (SELECT 1 FROM chat_metadata m WHERE m.message_id = h.id)
		  AND NOT EXISTS (
			SELECT 1 FROM chat_sessions s
			WHERE s.id = h.session_id AND s.source_session_id IS NOT NULL
		  )
		ORDER BY h.id
		LIMIT ? OFFSET ?`,
		batchSize, offset,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var batch []struct {
		ID      int64
		Content string
	}
	for rows.Next() {
		var r struct {
			ID      int64
			Content string
		}
		if err := rows.Scan(&r.ID, &r.Content); err != nil {
			slog.Error("metadata migration: scan failed", slog.String("err", err.Error()))
		}
		batch = append(batch, r)
	}
	return batch, nil
}

// MigrateLegacyAgentPrompts drops the legacy agents.system_prompt column on the
// package database. Exported for tests; InitDB uses migrateLegacyAgentPrompts so
// it can act on the handle it is currently opening.
func MigrateLegacyAgentPrompts() error {
	return migrateLegacyAgentPrompts(store.WriteDBRaw())
}

// migrateLegacyAgentPrompts drops the legacy agents.system_prompt column and
// clears the prompt text it left behind in custom_system_prompt.
//
// That column used to hold the composed prompt (shared prefix + user text), and
// the read path treated the stored string as the user's own prompt. The frozen
// copy was appended after the freshly composed one, so it won — which made every
// change to the built-in prompt a silent no-op on existing installs. An earlier
// migration then copied that same stored text into custom_system_prompt, so
// clearing only the dropped column would leave the stale copy injected from the
// other one.
//
// The guard is deliberately broad: any row carrying a non-empty legacy
// system_prompt has its custom_system_prompt cleared, because the stored value
// cannot be reliably split back into "shared prefix" and "what the user wrote"
// (recognizing old prefix versions is exactly what the previous migration got
// wrong). Prompts configured under the old scheme are discarded rather than
// guessed at. Only custom_system_prompt is authoritative now, and the shared
// prompt is composed fresh on every read, so anything a user sets from here on
// is unaffected.
//
// The outer guard is the column's existence, so this is a no-op once the column
// is gone.
//
// Writes go through the raw *sql.DB rather than store.WriteExec: this runs only
// from InitDB at startup, before any goroutine can write, so there is no
// concurrent writer for writeMu to serialize against. (The exported
// MigrateLegacyAgentPrompts wrapper exists for tests.)
func migrateLegacyAgentPrompts(d *sql.DB) error {
	var hasLegacy int
	if err := d.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='system_prompt'",
	).Scan(&hasLegacy); err != nil {
		return fmt.Errorf("check legacy system_prompt column: %w", err)
	}
	if hasLegacy == 0 {
		return nil
	}

	if _, err := d.Exec("UPDATE agents SET custom_system_prompt = '' WHERE system_prompt != ''"); err != nil {
		return fmt.Errorf("failed to clear legacy agent prompts: %w", err)
	}
	if _, err := d.Exec("ALTER TABLE agents DROP COLUMN system_prompt"); err != nil {
		return fmt.Errorf("failed to drop system_prompt column from agents: %w", err)
	}
	slog.Info("dropped legacy agents.system_prompt column")
	return nil
}

// legacyAgentCapabilityColumns are dead ACP state columns left over from the
// pre-registry scheme, when each agent's mode/thinking/plan/model state was
// serialized straight into its own row.
//
// That state now lives in the in-memory AgentCapabilityRegistry, persisted via
// the acp_available_* columns (see internal/ai/agent_capability.go). Nothing
// reads or writes these six columns any more, so they are pure dead weight —
// including the JSON blobs (and a cached usage snapshot) they still hold on
// existing installs.
var legacyAgentCapabilityColumns = []string{
	"acp_mode_state",
	"acp_commands",
	"acp_thinking_state",
	"acp_model_list_state",
	"acp_plan_state",
	"acp_cached_usage_state",
}

// MigrateLegacyAgentCapabilityColumns drops the dead ACP state columns on the
// package database. Exported for tests; InitDB uses
// migrateLegacyAgentCapabilityColumns so it can act on the handle it is
// currently opening.
func MigrateLegacyAgentCapabilityColumns() error {
	return migrateLegacyAgentCapabilityColumns(store.WriteDBRaw())
}

// migrateLegacyAgentCapabilityColumns drops the six dead ACP state columns from
// the agents table (see legacyAgentCapabilityColumns for why).
//
// Each column is guarded by its own existence check so the migration is
// idempotent and tolerates databases that only ever received some of them
// (the columns were added piecemeal by separate migrations). SQLite refuses
// "ALTER TABLE ... DROP COLUMN" while an index, trigger, view or constraint
// references the column; none do here — the only agents indexes are on backend
// and sort_order — so no index dance is needed.
func migrateLegacyAgentCapabilityColumns(d *sql.DB) error {
	for _, col := range legacyAgentCapabilityColumns {
		var exists int
		if err := d.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col,
		).Scan(&exists); err != nil {
			return fmt.Errorf("check legacy agents.%s column: %w", col, err)
		}
		if exists == 0 {
			continue
		}
		if _, err := d.Exec("ALTER TABLE agents DROP COLUMN " + col); err != nil {
			return fmt.Errorf("failed to drop legacy agents.%s column: %w", col, err)
		}
		slog.Info("dropped legacy agents column", slog.String("column", col))
	}
	return nil
}

// migrateQueuedMessagesToOwnTable moves every queued=1 row of chat_history into
// the dedicated queued_messages table, then drops chat_history.queue_id and
// chat_history.queued.
//
// Why a separate table: a queued message is not a conversation turn yet. While
// it lived in chat_history it needed a pre-allocated DB id (assigned at enqueue,
// before its reply existed) and a queue_id column to re-anchor the reply, which
// was the root of the queue's complexity. Held outside chat_history, the row is
// materialized only at dequeue time, so id order equals conversational order.
//
// The whole thing runs in ONE transaction: a crash between "INSERT moved rows"
// and "DROP columns" must not be possible, or the in-flight queue is lost. The
// NOT EXISTS guard additionally makes the INSERT idempotent for the case where
// a previous attempt committed the INSERT but failed before the DROP.
//
// A row with an empty queue_id (should not happen on current code — every
// enqueue mints one — but historic rows may) is given a deterministic
// q-migrated-<id> id so the NOT EXISTS guard can recognize it on a retry.
func migrateQueuedMessagesToOwnTable() error {
	if !store.DBReady() {
		return nil
	}
	var hasQueuedCol int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('chat_history') WHERE name='queued'",
	).Scan(&hasQueuedCol); err != nil {
		return fmt.Errorf("check chat_history.queued column: %w", err)
	}
	if hasQueuedCol == 0 {
		return nil // already migrated (or a fresh database)
	}

	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content, files, created_at)
		SELECT COALESCE(h.session_id, ''), h.project_id, h.backend,
		       CASE WHEN h.queue_id = '' OR h.queue_id IS NULL THEN 'q-migrated-' || h.id ELSE h.queue_id END,
		       h.content, h.files, h.created_at
		FROM chat_history h
		WHERE h.queued = 1
		  AND NOT EXISTS (
		      SELECT 1 FROM queued_messages q
		      WHERE q.session_id = COALESCE(h.session_id, '')
		        AND q.queue_id = CASE WHEN h.queue_id = '' OR h.queue_id IS NULL
		                              THEN 'q-migrated-' || h.id ELSE h.queue_id END
		  )`); err != nil {
		return fmt.Errorf("copy queued rows into queued_messages: %w", err)
	}
	// The copied rows carry no manual order (the column is new), and a 0 would
	// sort them AHEAD of any row that was ever reordered. Backfill from id —
	// the same idempotent rule the column migration uses — so these historic
	// messages keep their original relative order.
	if _, err := tx.Exec("UPDATE queued_messages SET sort_order = id WHERE sort_order = 0"); err != nil {
		return fmt.Errorf("backfill queued_messages.sort_order: %w", err)
	}

	// Delete the moved rows from chat_history. They are not conversation
	// records: they were never answered, and leaving them behind would surface
	// them as ordinary (duplicated) user messages once queued is gone.
	if _, err := tx.Exec("DELETE FROM chat_history WHERE queued = 1"); err != nil {
		return fmt.Errorf("delete moved queued rows from chat_history: %w", err)
	}

	// No index references queue_id/queued (verified against the index list in
	// InitDB), so DROP COLUMN needs no DROP INDEX dance here — unlike the
	// chat_history.deleted migration, which had to drop idx_history_session_id.
	if _, err := tx.Exec("ALTER TABLE chat_history DROP COLUMN queue_id"); err != nil {
		return fmt.Errorf("drop chat_history.queue_id: %w", err)
	}
	if _, err := tx.Exec("ALTER TABLE chat_history DROP COLUMN queued"); err != nil {
		return fmt.Errorf("drop chat_history.queued: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("migrated queued messages into queued_messages table")
	return nil
}

// MigrateToolCallsFromContent scans assistant messages that contain tool_use blocks
// with input/output still embedded in content JSON, extracts them into chat_tool_calls,
// and rewrites content to the slim format (no input/output).
// This is a one-time migration for data created before the tool-call-split feature.
// Runs in batches to avoid excessive memory usage on large databases.
func MigrateToolCallsFromContent() bool {
	// Find assistant messages that have tool_use blocks with input field in content,
	// but have no entries in chat_tool_calls yet.
	// We detect old-format data by checking for "input" key inside tool_use blocks,
	// which the slim format does not include.
	var needed int
	_ = store.ReadDB().QueryRow(`
		SELECT COUNT(*) FROM chat_history h
		WHERE h.role = 'assistant'
		  AND h.content LIKE '%"tool_use"%'
		  AND h.content LIKE '%"input"%'
		  AND h.streaming = 0
		  AND NOT EXISTS (
		    SELECT 1 FROM chat_tool_calls tc
		    WHERE tc.message_id = h.id
		    LIMIT 1
		  )
	`).Scan(&needed)
	if needed == 0 {
		return true
	}
	slog.Info("migrating tool_use input/output from chat_history to chat_tool_calls", slog.Int("rows", needed))

	batchSize := 200
	// Keyset cursor pagination: rows are slimmed (and thus removed from the
	// matching set) as they are processed, so a fixed OFFSET would drift ahead
	// and permanently skip rows. Cursor by id guarantees each row is visited
	// exactly once.
	lastID := int64(0)
	migrated := 0
	failed := 0

	for {
		rows, err := store.ReadDB().Query(
			`
			SELECT h.id, h.session_id, h.content FROM chat_history h
			WHERE h.role = 'assistant'
			  AND h.content LIKE '%"tool_use"%'
			  AND h.content LIKE '%"input"%'
			  AND h.streaming = 0
			  AND NOT EXISTS (
			    SELECT 1 FROM chat_tool_calls tc
			    WHERE tc.message_id = h.id
			    LIMIT 1
			  )
			  AND h.id > ?
			ORDER BY h.id
			LIMIT ?`,
			lastID, batchSize,
		)
		if err != nil {
			slog.Error("tool_use migration: query failed", slog.String("err", err.Error()))
			return false
		}

		type msgRow struct {
			ID        int64
			SessionID string
			Content   string
		}
		var batch []msgRow
		for rows.Next() {
			var r msgRow
			if err := rows.Scan(&r.ID, &r.SessionID, &r.Content); err != nil {
				slog.Error("tool_use migration: scan failed", slog.String("err", err.Error()))
				continue
			}
			batch = append(batch, r)
		}
		_ = rows.Close() //nolint:sqlclosecheck // batched loop: cannot defer inside for-loop

		if len(batch) == 0 {
			break
		}

		for _, r := range batch {
			if err := migrateToolCallsForRow(r.ID, r.SessionID, r.Content); err != nil {
				slog.Error("tool_use migration: row failed",
					slog.Int64("id", r.ID),
					slog.String("err", err.Error()))
				failed++
			} else {
				migrated++
			}
			// Advance the cursor for every visited row so a row that cannot be
			// migrated (e.g. a literal "tool_use"/"input" in a text block, or a
			// persistent DB error) is visited only once.
			lastID = r.ID
		}

		slog.Info("tool_use migration progress",
			slog.Int("migrated", migrated),
			slog.Int("failed", failed),
			slog.Int("total", needed),
			slog.Int("remaining", max(0, needed-migrated)))

		if len(batch) < batchSize {
			break
		}
	}

	slog.Info("tool_use migration complete",
		slog.Int("migrated", migrated),
		slog.Int("failed", failed),
		slog.Int("needed", needed))
	return true
}

// migrateToolCallsForRow processes a single chat_history row:
// 1. Parse content JSON, find tool_use blocks with input/output
// 2. Insert into chat_tool_calls
// 3. Rewrite content to slim format (remove input/output from tool_use blocks)
func migrateToolCallsForRow(msgID int64, sessionID, content string) error {
	var contentMap struct {
		Blocks []model.ContentBlock `json:"blocks"`
		Meta   any                  `json:"metadata,omitempty"`
	}
	if err := json.Unmarshal([]byte(content), &contentMap); err != nil {
		return fmt.Errorf("unmarshal content: %w", err)
	}

	hasToolUse := false
	needsRewrite := false
	for i := range contentMap.Blocks {
		b := &contentMap.Blocks[i]
		if b.Type != "tool_use" || b.ID == "" {
			continue
		}
		hasToolUse = true

		// Check if this block still has input (old format)
		// Slim format blocks have nil/empty input
		if len(b.Input) > 0 {
			needsRewrite = true

			// Extract metadata before stripping input/output
			meta := ai.ExtractToolCallMetaFromInput(b.Name, b.ID, b.Input)
			b.Summary = meta.Summary
			b.DisplayName = meta.DisplayName
			b.FilePath = meta.FilePath

			// Upsert to chat_tool_calls
			inputJSON, _ := json.Marshal(b.Input)
			if err := upsertToolCall(msgID, sessionID, b.ID, b.Name, inputJSON, b.Output, b.Status, b.Summary, b.Done, b.DurationMs); err != nil {
				// Log but continue — don't block the whole migration
				slog.Warn("tool_use migration: upsert failed",
					slog.String("toolID", b.ID),
					slog.String("err", err.Error()))
			}
		} else if b.Output != "" {
			// Block has no input but has output — still need to save output and strip it
			needsRewrite = true
			meta := ai.ExtractToolCallMetaFromInput(b.Name, b.ID, b.Input)
			b.Summary = meta.Summary
			b.DisplayName = meta.DisplayName
			b.FilePath = meta.FilePath
			inputJSON, _ := json.Marshal(b.Input)
			_ = upsertToolCall(msgID, sessionID, b.ID, b.Name, inputJSON, b.Output, b.Status, b.Summary, b.Done, b.DurationMs)
		}
	}

	if !hasToolUse || !needsRewrite {
		return nil
	}

	// Rewrite content in the stored (slim) shape: tool_use blocks keep their
	// identity/status/summary, input and output now live in chat_tool_calls.
	newContentMap := map[string]any{
		"blocks": model.SlimBlocks(contentMap.Blocks),
	}
	if contentMap.Meta != nil {
		newContentMap["metadata"] = contentMap.Meta
	}
	newContent, err := json.Marshal(newContentMap)
	if err != nil {
		return fmt.Errorf("marshal slim content: %w", err)
	}

	_, err = store.WriteExec("UPDATE chat_history SET content = ? WHERE id = ?", string(newContent), msgID)
	return err
}

// sessionOrderIndexSQL is the desired definition of idx_sessions_order: the
// covering index for the session list's DEFAULT ORDER BY (pinned DESC,
// sort_order ASC, created_at DESC, id DESC) under the WHERE (session_type,
// project_id, archived) prefix.
//
// It tracks created_at, not updated_at, because created_at is the default sort
// column. When chat.session_sort_recent is enabled the list orders by
// updated_at instead and SQLite sorts the (small) project-scoped result set in
// memory — an acceptable cost for an opt-in order, whereas indexing the
// non-default column would penalize every default-mode list.
const sessionOrderIndexSQL = "CREATE INDEX idx_sessions_order ON chat_sessions(session_type, project_id, archived, pinned DESC, sort_order ASC, created_at DESC, id DESC)"

// rebuildSessionOrderIndexIfNeeded rebuilds idx_sessions_order when its stored
// definition does not match sessionOrderIndexSQL.
//
// The index has been reshaped repeatedly (created_at-only → +pinned →
// +sort_order → pinned + sort_order → updated_at for #635 → back to created_at
// when that ordering became opt-in), and each shape change needs a rebuild
// because CREATE INDEX IF NOT EXISTS silently keeps whatever already exists.
// Comparing the stored SQL from sqlite_master is what makes the migration
// idempotent: an install already on the current shape is a no-op, while one on
// any older shape is rebuilt exactly once.
//
// Failure is returned, not swallowed: a missing/mismatched index only costs
// query planning (the list still returns correctly), but silently leaving a
// stale index would hide a broken migration from every future startup.
func rebuildSessionOrderIndexIfNeeded() error {
	var existing string
	err := store.ReadDB().QueryRow(
		"SELECT COALESCE(sql, '') FROM sqlite_master WHERE type='index' AND name='idx_sessions_order'",
	).Scan(&existing)
	if err == nil && existing == sessionOrderIndexSQL {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("failed to read idx_sessions_order definition: %w", err)
	}
	if _, err := store.WriteExec("DROP INDEX IF EXISTS idx_sessions_order"); err != nil {
		return fmt.Errorf("failed to drop old idx_sessions_order: %w", err)
	}
	if _, err := store.WriteExec(sessionOrderIndexSQL); err != nil {
		return fmt.Errorf("failed to create new idx_sessions_order: %w", err)
	}
	return nil
}

// ensureMailTranslationBodyHTML adds the column to databases created before the
// reader kept the mail's markup. Idempotent: the pragma check makes a second
// startup a no-op.
func ensureMailTranslationBodyHTML() error {
	var exists int
	_ = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('mail_translations') WHERE name='body_html'",
	).Scan(&exists)
	if exists != 0 {
		return nil
	}
	if _, err := store.WriteExec(
		"ALTER TABLE mail_translations ADD COLUMN body_html TEXT NOT NULL DEFAULT ''",
	); err != nil {
		return fmt.Errorf("failed to add mail_translations.body_html column: %w", err)
	}
	return nil
}

// migrateConnectionManagerSchema converts the retired "network + service"
// connection-manager tables into the unified port-mapping model
// (docs/plans/2026-12-22-port-mapping-bridge-unification-design.md §7.2).
//
// Shape migration (probe-driven, not recorded in schema_migrations): every step
// checks sqlite_master / pragma_table_info first, so a fresh database skips it,
// an upgrade interrupted half-way finishes on the next boot, and a second boot
// is a no-op.
//
// Steps, in order:
//  1. forwarded_ports gains target_kind / device_id / serial_spec (plus the
//     older host / local_port / enabled / direction columns the conversion
//     writes, so an ancient table cannot fail the INSERT).
//  2. Each device_services row becomes a reverse bridge mapping in
//     forwarded_ports (protocol ssh/serial; ssh target from the spec JSON with
//     the host/port columns as fallback; serial spec converted to the current
//     JSON keys). Identical targets share a local port and are not duplicated.
//     The old service id → local_port map feeds step 3.
//  3. ssh_connections.via_service_id is rewritten to via_mapping_local_port
//     and the column is dropped by rebuilding the table (rows whose service no
//     longer maps to a port fall back to a direct connection).
//  4. connection_devices is rebuilt without network_id (and gains local_id
//     when only that column is missing). The rebuild runs on a pinned
//     connection with foreign_keys=OFF (same procedure as the chat_history
//     role CHECK rebuild) so DROP TABLE cannot cascade away child rows.
//  5. device_services / device_connection_events / device_networks are dropped.
//
// Must run BEFORE dbschema.DeviceNetworkDDL: its unique index on local_id
// would otherwise fail against an old table that has no local_id yet.
func migrateConnectionManagerSchema() error {
	if !store.DBReady() {
		return nil
	}
	if err := ensureForwardedPortMappingColumns(); err != nil {
		return err
	}
	servicePorts, err := migrateDeviceServicesToMappings()
	if err != nil {
		return err
	}
	if err := migrateSSHConnectionsViaMapping(servicePorts); err != nil {
		return err
	}
	if err := migrateConnectionDevicesDropNetwork(); err != nil {
		return err
	}
	for _, tbl := range []string{"device_services", "device_connection_events", "device_networks"} {
		if _, err := store.WriteExec("DROP TABLE IF EXISTS " + tbl); err != nil {
			return fmt.Errorf("failed to drop retired table %s: %w", tbl, err)
		}
	}
	return nil
}

// ensureForwardedPortMappingColumns adds the mapping columns later versions of
// forwarded_ports need. A fresh database already has them from createTables; an
// old one gets them by ALTER (the same idempotent probe pattern the other
// forwarded_ports column migrations use further down InitDB).
func ensureForwardedPortMappingColumns() error {
	if !sqliteTableExists("forwarded_ports") {
		return nil
	}
	cols := []struct {
		name     string
		ddl      string
		backfill string
	}{
		{"host", "ALTER TABLE forwarded_ports ADD COLUMN host TEXT NOT NULL DEFAULT ''", ""},
		{"local_port", "ALTER TABLE forwarded_ports ADD COLUMN local_port INTEGER", "UPDATE forwarded_ports SET local_port = port WHERE local_port IS NULL"},
		{"enabled", "ALTER TABLE forwarded_ports ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1", ""},
		{"direction", "ALTER TABLE forwarded_ports ADD COLUMN direction TEXT NOT NULL DEFAULT 'forward'", ""},
		// source (manual / auto): idle auto-created mappings get reclaimed. Existing
		// rows are user-created mappings, so they default to manual — the side
		// that is never reclaimed.
		{"source", "ALTER TABLE forwarded_ports ADD COLUMN source TEXT NOT NULL DEFAULT 'manual'", ""},
		{"target_kind", "ALTER TABLE forwarded_ports ADD COLUMN target_kind TEXT NOT NULL DEFAULT 'local'", ""},
		{"device_id", "ALTER TABLE forwarded_ports ADD COLUMN device_id TEXT NOT NULL DEFAULT ''", ""},
		{"serial_spec", "ALTER TABLE forwarded_ports ADD COLUMN serial_spec TEXT NOT NULL DEFAULT ''", ""},
	}
	for _, c := range cols {
		if tableHasColumn("forwarded_ports", c.name) {
			continue
		}
		if _, err := store.WriteExec(c.ddl); err != nil {
			return fmt.Errorf("failed to add forwarded_ports.%s column: %w", c.name, err)
		}
		if c.backfill != "" {
			if _, err := store.WriteExec(c.backfill); err != nil {
				return fmt.Errorf("failed to backfill forwarded_ports.%s: %w", c.name, err)
			}
		}
	}
	return nil
}

// mappingTargetKey is the identity used to dedupe bridge mappings: one target
// on one bridge is one mapping row. Mirrors the dedupe rule in
// docs/plans/2026-12-22-port-mapping-bridge-unification-design.md §7.4.
type mappingTargetKey struct {
	targetKind string
	deviceID   string
	direction  string
	protocol   string
	host       string
	port       int
	serialSpec string
}

// migrateDeviceServicesToMappings turns every device_services row into a
// reverse bridge mapping on forwarded_ports and returns the old service id →
// local port map. No-op (empty map) when device_services does not exist, which
// is the case for a fresh database.
func migrateDeviceServicesToMappings() (map[string]int, error) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared migration flow
	servicePorts := map[string]int{}
	if !sqliteTableExists("device_services") {
		return servicePorts, nil
	}
	svcCols := tableColumnNames("device_services")
	if !svcCols["id"] || !svcCols["device_id"] || !svcCols["protocol"] {
		// Not a device_services table this code knows; leave it to the DROP
		// below rather than guessing at a SELECT that would fail at startup.
		return servicePorts, nil
	}
	colOr := func(name, fallback string) string {
		if svcCols[name] {
			return name
		}
		return fallback
	}
	// Select raw columns only (the inner shape changed once: spec/spec_key were
	// added later, so either may be absent).
	query := fmt.Sprintf(
		`SELECT id, %s, %s, %s, %s, %s, %s, %s FROM device_services ORDER BY id`,
		colOr("device_id", "''"),
		colOr("name", "''"),
		colOr("protocol", "''"),
		colOr("spec", "''"),
		colOr("host", "''"),
		colOr("port", "0"),
		colOr("enabled", "1"),
	)
	rows, err := store.ReadDB().Query(query)
	if err != nil {
		return nil, fmt.Errorf("read device_services: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type legacyService struct {
		id             string
		deviceID, name string
		protocol, spec string
		host           string
		port, enabled  int
	}
	var services []legacyService
	for rows.Next() {
		var s legacyService
		if err := rows.Scan(&s.id, &s.deviceID, &s.name, &s.protocol, &s.spec, &s.host, &s.port, &s.enabled); err != nil {
			return nil, fmt.Errorf("scan device_services: %w", err)
		}
		services = append(services, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read device_services: %w", err)
	}

	// Existing mappings: their local ports are taken, and an identical target
	// reuses its local port instead of inserting a duplicate row (this also
	// makes a retry after a crash before the DROP idempotent).
	usedPorts := map[int]bool{}
	byTarget := map[mappingTargetKey]int{}
	fpRows, err := store.ReadDB().Query(`SELECT local_port, COALESCE(target_kind, ''), COALESCE(device_id, ''),
		COALESCE(direction, ''), COALESCE(protocol, ''), COALESCE(host, ''), COALESCE(port, 0), COALESCE(serial_spec, '')
		FROM forwarded_ports WHERE local_port IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("read forwarded_ports: %w", err)
	}
	defer func() { _ = fpRows.Close() }()
	for fpRows.Next() {
		var lp int
		var k mappingTargetKey
		if err := fpRows.Scan(&lp, &k.targetKind, &k.deviceID, &k.direction, &k.protocol, &k.host, &k.port, &k.serialSpec); err != nil {
			return nil, fmt.Errorf("scan forwarded_ports: %w", err)
		}
		usedPorts[lp] = true
		if _, ok := byTarget[k]; !ok {
			byTarget[k] = lp
		}
	}
	if err := fpRows.Err(); err != nil {
		return nil, fmt.Errorf("read forwarded_ports: %w", err)
	}

	nextPort := 1024
	allocate := func() (int, error) {
		for ; nextPort <= 65535; nextPort++ {
			if usedPorts[nextPort] {
				continue
			}
			p := nextPort
			nextPort++
			usedPorts[p] = true
			return p, nil
		}
		return 0, fmt.Errorf("no free local port left to convert device_services")
	}

	for _, svc := range services {
		protocol := strings.ToLower(strings.TrimSpace(svc.protocol))
		host := svc.host
		port := svc.port
		serialSpec := ""
		switch protocol {
		case "ssh":
			if spec := strings.TrimSpace(svc.spec); spec != "" {
				var parsed struct {
					Host string `json:"host"`
					Port int    `json:"port"`
				}
				if err := json.Unmarshal([]byte(spec), &parsed); err == nil {
					if strings.TrimSpace(parsed.Host) != "" {
						host = parsed.Host
					}
					if parsed.Port > 0 {
						port = parsed.Port
					}
				} else {
					slog.Warn("device_services.spec is not valid JSON; falling back to its host/port columns",
						"service_id", svc.id, "err", err)
				}
			}
		case "serial":
			serialSpec = convertLegacySerialSpec(svc.spec)
			host, port = "", 0
		default:
			if protocol == "" {
				protocol = "http"
			}
		}
		key := mappingTargetKey{
			targetKind: "bridge",
			deviceID:   svc.deviceID,
			direction:  "reverse",
			protocol:   protocol,
			host:       host,
			port:       port,
			serialSpec: serialSpec,
		}
		localPort, ok := byTarget[key]
		if !ok {
			p, err := allocate()
			if err != nil {
				return nil, err
			}
			if _, err := store.WriteExec(`INSERT INTO forwarded_ports
				(local_port, port, host, name, protocol, direction, enabled, target_kind, device_id, serial_spec)
				VALUES(?, ?, ?, ?, ?, 'reverse', ?, 'bridge', ?, ?)`,
				p, port, host, svc.name, protocol, svc.enabled, svc.deviceID, serialSpec); err != nil {
				return nil, fmt.Errorf("convert device service %s to a bridge mapping: %w", svc.id, err)
			}
			byTarget[key] = p
			localPort = p
		}
		servicePorts[svc.id] = localPort
	}
	return servicePorts, nil
}

// convertLegacySerialSpec rewrites a device_services serial spec JSON into the
// model.SerialSpec shape (the old spec used snake_case data_bits/stop_bits;
// the current one uses dataBits/stopBits and carries keepSecs). Invalid JSON is
// kept verbatim so the value is not silently lost.
func convertLegacySerialSpec(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var legacy struct {
		Port        string         `json:"port"`
		USB         *model.USBSpec `json:"usb"`
		Baud        int            `json:"baud"`
		DataBitsOld int            `json:"data_bits"`
		DataBits    int            `json:"dataBits"`
		Parity      string         `json:"parity"`
		StopBitsOld int            `json:"stop_bits"`
		StopBits    int            `json:"stopBits"`
		Flow        string         `json:"flow"`
		KeepSecs    int            `json:"keepSecs"`
	}
	if err := json.Unmarshal([]byte(trimmed), &legacy); err != nil {
		slog.Warn("device_services serial spec is not valid JSON; keeping it verbatim", "err", err)
		return trimmed
	}
	dataBits := legacy.DataBits
	if dataBits == 0 {
		dataBits = legacy.DataBitsOld
	}
	stopBits := legacy.StopBits
	if stopBits == 0 {
		stopBits = legacy.StopBitsOld
	}
	ser := model.SerialSpec{
		Port:     legacy.Port,
		USB:      legacy.USB,
		Baud:     legacy.Baud,
		DataBits: dataBits,
		Parity:   legacy.Parity,
		StopBits: stopBits,
		Flow:     legacy.Flow,
		KeepSecs: legacy.KeepSecs,
	}
	ser.Normalize()
	encoded, err := json.Marshal(ser)
	if err != nil {
		return trimmed
	}
	return string(encoded)
}

// migrateSSHConnectionsViaMapping rewrites ssh_connections.via_service_id to
// via_mapping_local_port (using the service id → local port map produced from
// device_services) and rebuilds the table without the retired column. No-op
// when ssh_connections does not exist yet (fresh database; its DDL creates the
// new shape) or already lost via_service_id.
func migrateSSHConnectionsViaMapping(servicePorts map[string]int) error { //nolint:gocyclo // many independent branches; splitting would obscure the migration flow
	if !sqliteTableExists("ssh_connections") {
		return nil
	}
	for _, col := range []struct{ name, ddl string }{
		{"via", "ALTER TABLE ssh_connections ADD COLUMN via TEXT NOT NULL DEFAULT ''"},
		{"via_mapping_local_port", "ALTER TABLE ssh_connections ADD COLUMN via_mapping_local_port INTEGER NOT NULL DEFAULT 0"},
	} {
		if tableHasColumn("ssh_connections", col.name) {
			continue
		}
		if _, err := store.WriteExec(col.ddl); err != nil {
			return fmt.Errorf("failed to add ssh_connections.%s column: %w", col.name, err)
		}
	}
	if !tableHasColumn("ssh_connections", "via_service_id") {
		return nil
	}

	rows, err := store.ReadDB().Query(`SELECT id, COALESCE(via, ''), COALESCE(via_service_id, ''),
		COALESCE(via_mapping_local_port, 0) FROM ssh_connections`)
	if err != nil {
		return fmt.Errorf("read ssh_connections: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type sshConnectionRow struct {
		id, via, serviceID string
		localPort          int
	}
	var conns []sshConnectionRow
	for rows.Next() {
		var r sshConnectionRow
		if err := rows.Scan(&r.id, &r.via, &r.serviceID, &r.localPort); err != nil {
			return fmt.Errorf("scan ssh_connections: %w", err)
		}
		conns = append(conns, r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read ssh_connections: %w", err)
	}

	for _, r := range conns {
		if r.serviceID == "" {
			continue
		}
		if r.localPort > 0 {
			// Converted by an interrupted earlier pass that had not reached the
			// rebuild yet; keep the port and let the rebuild drop the column.
			continue
		}
		if p, ok := servicePorts[r.serviceID]; ok {
			if _, err := store.WriteExec(
				"UPDATE ssh_connections SET via_mapping_local_port = ? WHERE id = ?", p, r.id,
			); err != nil {
				return fmt.Errorf("rewrite ssh_connections.via_service_id for %s: %w", r.id, err)
			}
			continue
		}
		slog.Warn("ssh connection references a device service that no longer maps to a port; falling back to a direct connection",
			"connection_id", r.id, "via_service_id", r.serviceID)
		if _, err := store.WriteExec(
			"UPDATE ssh_connections SET via = '', via_mapping_local_port = 0 WHERE id = ?", r.id,
		); err != nil {
			return fmt.Errorf("clear unmappable ssh_connections.via for %s: %w", r.id, err)
		}
	}

	oldCols := tableColumnNames("ssh_connections")
	var copyCols []string
	for _, c := range []string{
		"id", "name", "host", "port", "username", "auth", "secret_ref", "identity_file",
		"host_key", "via", "via_mapping_local_port", "last_connected_at", "created_at", "updated_at",
	} {
		if oldCols[c] {
			copyCols = append(copyCols, c)
		}
	}
	if !oldCols["id"] {
		return fmt.Errorf("ssh_connections has no id column; refusing to rebuild")
	}
	ddlNew, err := tableDDLForRebuild(dbschema.SSHConnectionsDDL, "ssh_connections", "ssh_connections_new")
	if err != nil {
		return err
	}
	if err := rebuildTablePinned("ssh_connections", "ssh_connections_new", ddlNew, copyCols,
		[]string{"CREATE INDEX IF NOT EXISTS idx_ssh_connections_name ON ssh_connections(name)"}); err != nil {
		return err
	}
	slog.Info("rewrote ssh_connections.via_service_id to via_mapping_local_port", slog.Int("rows", len(conns)))
	return nil
}

// migrateConnectionDevicesDropNetwork rebuilds connection_devices without
// network_id (dropping the retired device_networks foreign key) and adds
// local_id when only that column is missing. No-op on a fresh database (the
// table does not exist yet; dbschema.DeviceNetworkDDL creates the new shape).
func migrateConnectionDevicesDropNetwork() error {
	if !sqliteTableExists("connection_devices") {
		return nil
	}
	oldCols := tableColumnNames("connection_devices")
	if oldCols["network_id"] {
		if !oldCols["id"] {
			return fmt.Errorf("connection_devices has no id column; refusing to rebuild")
		}
		var copyCols []string
		for _, c := range []string{
			"id", "name", "kind", "platform", "capabilities", "credential_hash", "local_id",
			"name_customized", "generation", "revoked", "last_seen_at", "created_at", "updated_at",
		} {
			if oldCols[c] {
				copyCols = append(copyCols, c)
			}
		}
		ddlNew, err := tableDDLForRebuild(dbschema.DeviceNetworkDDL, "connection_devices", "connection_devices_new")
		if err != nil {
			return err
		}
		if err := rebuildTablePinned("connection_devices", "connection_devices_new", ddlNew, copyCols,
			[]string{
				"CREATE UNIQUE INDEX IF NOT EXISTS idx_connection_devices_local ON connection_devices(local_id) WHERE local_id != ''",
				"CREATE INDEX IF NOT EXISTS idx_connection_devices_revoked_name ON connection_devices(revoked, name)",
			}); err != nil {
			return err
		}
		slog.Info("rebuilt connection_devices without network_id")
		return nil
	}
	if !oldCols["local_id"] {
		if _, err := store.WriteExec(
			"ALTER TABLE connection_devices ADD COLUMN local_id TEXT NOT NULL DEFAULT ''",
		); err != nil {
			return fmt.Errorf("failed to add connection_devices.local_id column: %w", err)
		}
	}
	if !oldCols["name_customized"] {
		if _, err := store.WriteExec(
			"ALTER TABLE connection_devices ADD COLUMN name_customized INTEGER NOT NULL DEFAULT 0",
		); err != nil {
			return fmt.Errorf("failed to add connection_devices.name_customized column: %w", err)
		}
	}
	return nil
}

// sqliteTableExists reports whether a table exists in the connected database.
func sqliteTableExists(table string) bool {
	var n int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table,
	).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// tableColumnNames returns the live column set of a table (empty when absent).
func tableColumnNames(table string) map[string]bool {
	cols := map[string]bool{}
	rows, err := store.ReadDB().Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return cols
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			cols[name] = true
		}
	}
	return cols
}

// tableDDLForRebuild extracts the CREATE TABLE block for table from a dbschema
// DDL constant and renames it to newTable, so the migration rebuild follows the
// shared schema definition instead of duplicating it.
func tableDDLForRebuild(ddl, table, newTable string) (string, error) {
	marker := "CREATE TABLE IF NOT EXISTS " + table + " ("
	start := strings.Index(ddl, marker)
	if start < 0 {
		return "", fmt.Errorf("CREATE TABLE for %s not found in schema DDL", table)
	}
	rest := ddl[start+len(marker):]
	end := strings.Index(rest, "\n);")
	if end < 0 {
		return "", fmt.Errorf("unterminated CREATE TABLE for %s in schema DDL", table)
	}
	return "CREATE TABLE " + newTable + " (" + rest[:end] + "\n)", nil
}

// rebuildTablePinned replaces table with the new DDL in one transaction on a
// pinned write connection with foreign_keys=OFF (the procedure SQLite
// prescribes for ALTER TABLE: with FK enforcement ON, DROP TABLE parent would
// fire ON DELETE CASCADE on child rows), renames the new table into place and
// recreates its indexes. Fails loudly if the copy loses rows.
func rebuildTablePinned(table, newTable, createNewDDL string, copyCols []string, indexes []string) error {
	if len(copyCols) == 0 {
		return fmt.Errorf("rebuild %s: no shared columns to copy", table)
	}
	var rowsBefore int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&rowsBefore); err != nil {
		return fmt.Errorf("count %s rows: %w", table, err)
	}
	ctx := context.Background()
	store.WriteLock()
	conn, err := store.WriteDBRaw().Conn(ctx)
	if err != nil {
		store.WriteUnlock()
		return fmt.Errorf("acquire write connection for %s rebuild: %w", table, err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "PRAGMA foreign_keys=ON")
		_ = conn.Close()
		store.WriteUnlock()
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return fmt.Errorf("disable foreign keys for %s rebuild: %w", table, err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin %s rebuild: %w", table, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, createNewDDL); err != nil {
		return fmt.Errorf("create %s: %w", newTable, err)
	}
	colList := strings.Join(copyCols, ", ")
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO "+newTable+" ("+colList+") SELECT "+colList+" FROM "+table); err != nil {
		return fmt.Errorf("copy %s rows: %w", table, err)
	}
	if _, err := tx.ExecContext(ctx, "DROP TABLE "+table); err != nil {
		return fmt.Errorf("drop %s: %w", table, err)
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+newTable+" RENAME TO "+table); err != nil {
		return fmt.Errorf("rename %s: %w", newTable, err)
	}
	for _, stmt := range indexes {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("recreate %s index: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s rebuild: %w", table, err)
	}

	var rowsAfter int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&rowsAfter); err != nil {
		return fmt.Errorf("verify %s row count: %w", table, err)
	}
	if rowsAfter != rowsBefore {
		return fmt.Errorf("%s rebuild lost rows: before=%d after=%d", table, rowsBefore, rowsAfter)
	}
	return nil
}
