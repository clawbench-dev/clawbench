// Package dbschema holds the CREATE TABLE / CREATE INDEX statements for every
// ClawBench table. They are plain strings with no imports so that both
// internal/db (which executes them at startup) and the test fixtures (which
// build an in-memory database with a subset of the schema) can reference the
// same text without a dependency edge.
package dbschema

const FileSharesDDL = `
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
`

// ShareViewsDDL records public visits to a share link (file / session /
// meeting). kind is one of file/session/meeting; token is the share token.
const ShareViewsDDL = `
CREATE TABLE IF NOT EXISTS share_views (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	kind TEXT NOT NULL,
	ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	viewed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_share_views_token ON share_views(token, kind, viewed_at);
`

const ForgeItemsDDL = `
CREATE TABLE IF NOT EXISTS forge_items (
	platform                TEXT NOT NULL,
	host                    TEXT NOT NULL,
	owner                   TEXT NOT NULL,
	repo                    TEXT NOT NULL,
	item_type               TEXT NOT NULL,
	number                  INTEGER NOT NULL,
	state                   TEXT NOT NULL,
	merged                  INTEGER NOT NULL DEFAULT 0,
	last_comment_id         INTEGER NOT NULL DEFAULT 0,
	last_comment_updated_at DATETIME,
	comments_baselined      INTEGER NOT NULL DEFAULT 0,
	item_updated_at         DATETIME,
	seen_at                 DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (platform, host, owner, repo, item_type, number)
);
CREATE INDEX IF NOT EXISTS idx_forge_items_repo ON forge_items(platform, host, owner, repo);
`

const ForgeSyncStateDDL = `
CREATE TABLE IF NOT EXISTS forge_sync_state (
	platform        TEXT NOT NULL,
	host            TEXT NOT NULL,
	owner           TEXT NOT NULL,
	repo            TEXT NOT NULL,
	issue_watermark DATETIME,
	pr_watermark    DATETIME,
	last_error      TEXT NOT NULL DEFAULT '',
	last_error_at   DATETIME,
	updated_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (platform, host, owner, repo)
);
`

const ForgePipelineRunsDDL = `
CREATE TABLE IF NOT EXISTS forge_pipeline_runs (
	platform TEXT NOT NULL,
	host     TEXT NOT NULL,
	owner    TEXT NOT NULL,
	repo     TEXT NOT NULL,
	run_id   INTEGER NOT NULL,
	seen_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (platform, host, owner, repo, run_id)
);
CREATE INDEX IF NOT EXISTS idx_forge_pipeline_runs_seen ON forge_pipeline_runs(platform, host, owner, repo, seen_at);
`

const ForgeEventDDL = `
CREATE TABLE IF NOT EXISTS forge_events (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	platform       TEXT NOT NULL,
	host           TEXT NOT NULL,
	owner          TEXT NOT NULL,
	repo           TEXT NOT NULL,
	item_type      TEXT NOT NULL,
	number         INTEGER NOT NULL,
	item_key       TEXT NOT NULL DEFAULT '',
	event_type     TEXT NOT NULL,
	dedupe_key     TEXT NOT NULL,
	payload        TEXT NOT NULL DEFAULT '',
	read_at        DATETIME,
	created_at     DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_forge_events_dedupe ON forge_events(dedupe_key);
CREATE INDEX IF NOT EXISTS idx_forge_events_unread ON forge_events(read_at);
CREATE INDEX IF NOT EXISTS idx_forge_events_repo ON forge_events(platform, host, owner, repo, id);
`

const ForgeEventItemIndexDDL = `
CREATE INDEX IF NOT EXISTS idx_forge_events_item ON forge_events(platform, host, owner, repo, item_key, read_at);
`

const LiveNotesTablesDDL = `
CREATE TABLE IF NOT EXISTS live_notes_segments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	channel TEXT NOT NULL,
	speaker TEXT NOT NULL DEFAULT '',
	started_at INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	text TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS live_notes (
	token TEXT PRIMARY KEY,
	project_id INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL DEFAULT '',
	-- minutes / revised are the CONTENT; the job status and the error live in
	-- live_notes_artifacts, one row per artifact.
	minutes TEXT NOT NULL DEFAULT '',
	revised TEXT NOT NULL DEFAULT '',
	started_at INTEGER NOT NULL DEFAULT 0,
	ended_at INTEGER NOT NULL DEFAULT 0,
	dir_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT '',
	-- hidden keeps a pre-record meeting (started_at = 0, from before the
	-- meeting-record model) out of the list without deleting its transcript.
	-- Production databases get this column from the ALTER probe in InitDB; it is
	-- declared here too so the DDL constant used by tests is self-contained.
	hidden INTEGER NOT NULL DEFAULT 0,
	-- share_enabled is the owner's opt-in for "this meeting's link keeps working
	-- after the meeting ends". DEFAULT 0 on purpose: the share token is minted
	-- automatically when the meeting starts (viewers need it to join), so
	-- without an explicit opt-in every finished meeting would be publicly
	-- readable forever just because it happened to be held.
	--
	-- It does NOT gate the live room: joining an in-progress meeting is the
	-- reason the link exists. Only the archived record endpoints check it.
	share_enabled INTEGER NOT NULL DEFAULT 0,
	-- share_expires_at bounds the publication when share.link_ttl_days is set.
	-- NULL means "no expiry" (the default, and every row created before the
	-- setting existed).
	share_expires_at DATETIME,
	-- share_expiry_explicit marks an expiry the owner chose explicitly (per-link
	-- ttlDays) so publishing later does not overwrite it with the global default.
	share_expiry_explicit INTEGER NOT NULL DEFAULT 0,
	-- share_password_hash is the optional access password (bcrypt) for the
	-- meeting link. Empty means the link needs no password.
	share_password_hash TEXT NOT NULL DEFAULT '',
	-- diarize_enabled asks the server to split each channel by speaker once the
	-- meeting ends. Off by default: a channel is one participant's microphone,
	-- and most of the time that is already the correct answer.
	diarize_enabled INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS live_notes_chat (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	client_msg_id TEXT NOT NULL,
	speaker TEXT NOT NULL DEFAULT '',
	viewer_id TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(token, client_msg_id)
);

CREATE TABLE IF NOT EXISTS live_notes_files (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	owner TEXT NOT NULL DEFAULT 'host',
	owner_name TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL,
	opened_at INTEGER NOT NULL,
	closed_at INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(token, owner, path, opened_at)
);

CREATE TABLE IF NOT EXISTS live_notes_screen (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	sharer TEXT NOT NULL,
	sharer_name TEXT NOT NULL DEFAULT '',
	started_at INTEGER NOT NULL,
	ended_at INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- One row per regenerable artifact (transcript / revised / minutes). Two axes
-- live here on purpose: content_at says when the content last CHANGED (drives
-- staleness), while job_status/job_at describe the last attempt (drives
-- "generating" and the 10-minute interruption rule). A single status cannot
-- express "regenerating while the old content is still on screen".
CREATE TABLE IF NOT EXISTS live_notes_artifacts (
	token      TEXT NOT NULL,
	kind       TEXT NOT NULL,
	job_status TEXT NOT NULL DEFAULT 'idle',
	error_code TEXT NOT NULL DEFAULT '',
	error      TEXT NOT NULL DEFAULT '',
	detail     TEXT NOT NULL DEFAULT '',
	content_at INTEGER NOT NULL DEFAULT 0,
	job_at     INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL DEFAULT 0,
	-- transcript only: ASR finished but the VTT has not been written yet. A
	-- retry renders instead of paying for the whole recognition again.
	pending_asr_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (token, kind)
);

-- The absolute time each merged channel file starts at. Leading silent chunks
-- never become live_notes_segments rows, so MIN(started_at) cannot reconstruct
-- this origin; re-recognition needs it to place the new segments on the
-- timeline. Filled by the merge, not by the recording path.
CREATE TABLE IF NOT EXISTS live_notes_audio (
	token       TEXT NOT NULL,
	channel     TEXT NOT NULL,
	file        TEXT NOT NULL,
	base_at     INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (token, channel)
);

-- live_notes_shots holds the key frames captured during a meeting. The file
-- itself lives in <meeting dir>/shots; this row is the timeline entry, so the
-- record can place a frame between two transcript lines.
CREATE TABLE IF NOT EXISTS live_notes_shots (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	project_id INTEGER NOT NULL DEFAULT 0,
	client_shot_id TEXT NOT NULL,
	at_ms INTEGER NOT NULL,
	reason TEXT NOT NULL,
	ref TEXT NOT NULL DEFAULT '',
	file_name TEXT NOT NULL,
	width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0,
	bytes INTEGER NOT NULL DEFAULT 0,
	hash TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(token, client_shot_id)
);
`

const LiveNotesIndexesDDL = `
CREATE INDEX IF NOT EXISTS idx_live_note_segments_token ON live_notes_segments(token, started_at);
CREATE INDEX IF NOT EXISTS idx_live_notes_updated ON live_notes(updated_at);
CREATE INDEX IF NOT EXISTS idx_live_notes_project_started ON live_notes(project_id, started_at);
CREATE INDEX IF NOT EXISTS idx_live_note_chat_token ON live_notes_chat(token, id);
CREATE INDEX IF NOT EXISTS idx_live_note_chat_project ON live_notes_chat(project_id, token);
CREATE INDEX IF NOT EXISTS idx_live_note_files_token ON live_notes_files(token, opened_at);
CREATE INDEX IF NOT EXISTS idx_live_note_screen_token ON live_notes_screen(token, started_at);
CREATE INDEX IF NOT EXISTS idx_live_note_artifacts_token ON live_notes_artifacts(token);
CREATE INDEX IF NOT EXISTS idx_live_note_audio_token ON live_notes_audio(token);
CREATE INDEX IF NOT EXISTS idx_live_note_shots_token ON live_notes_shots(token, at_ms);
`

const LiveSFUDDL = `
CREATE TABLE IF NOT EXISTS live_sfu_config (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	url TEXT NOT NULL DEFAULT '',
	api_key TEXT NOT NULL DEFAULT '',
	api_secret TEXT NOT NULL DEFAULT '',
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
`

const MailDDL = `
CREATE TABLE IF NOT EXISTS mail_accounts (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	name           TEXT NOT NULL DEFAULT '',
	email          TEXT NOT NULL DEFAULT '',
	username       TEXT NOT NULL DEFAULT '',
	password       TEXT NOT NULL DEFAULT '',
	imap_host      TEXT NOT NULL DEFAULT '',
	imap_port      INTEGER NOT NULL DEFAULT 993,
	imap_security  TEXT NOT NULL DEFAULT 'tls',
	smtp_host      TEXT NOT NULL DEFAULT '',
	smtp_port      INTEGER NOT NULL DEFAULT 465,
	smtp_security  TEXT NOT NULL DEFAULT 'tls',
	insecure_tls   INTEGER NOT NULL DEFAULT 0,
	enabled        INTEGER NOT NULL DEFAULT 1,
	sort_order     INTEGER NOT NULL DEFAULT 0,
	last_sync_at   INTEGER NOT NULL DEFAULT 0,
	last_error     TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS mail_folders (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id     INTEGER NOT NULL,
	path           TEXT NOT NULL,
	name           TEXT NOT NULL DEFAULT '',
	delimiter      TEXT NOT NULL DEFAULT '/',
	special_use    TEXT NOT NULL DEFAULT '',
	uid_validity   INTEGER NOT NULL DEFAULT 0,
	uid_next       INTEGER NOT NULL DEFAULT 0,
	last_seen_uid  INTEGER NOT NULL DEFAULT 0,
	unread         INTEGER NOT NULL DEFAULT 0,
	total          INTEGER NOT NULL DEFAULT 0,
	sort_order     INTEGER NOT NULL DEFAULT 0,
	UNIQUE(account_id, path)
);
CREATE INDEX IF NOT EXISTS idx_mail_folders_account ON mail_folders(account_id);

CREATE TABLE IF NOT EXISTS mail_messages (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id      INTEGER NOT NULL,
	folder_id       INTEGER NOT NULL,
	uid             INTEGER NOT NULL,
	message_id      TEXT NOT NULL DEFAULT '',
	subject         TEXT NOT NULL DEFAULT '',
	from_name       TEXT NOT NULL DEFAULT '',
	from_addr       TEXT NOT NULL DEFAULT '',
	to_addrs        TEXT NOT NULL DEFAULT '[]',
	cc_addrs        TEXT NOT NULL DEFAULT '[]',
	reply_to        TEXT NOT NULL DEFAULT '',
	in_reply_to     TEXT NOT NULL DEFAULT '',
	refs            TEXT NOT NULL DEFAULT '',
	sent_at         INTEGER NOT NULL DEFAULT 0,
	size            INTEGER NOT NULL DEFAULT 0,
	seen            INTEGER NOT NULL DEFAULT 0,
	flagged         INTEGER NOT NULL DEFAULT 0,
	answered        INTEGER NOT NULL DEFAULT 0,
	has_attachments INTEGER NOT NULL DEFAULT 0,
	snippet         TEXT NOT NULL DEFAULT '',
	body_text       TEXT,
	body_html       TEXT,
	body_fetched    INTEGER NOT NULL DEFAULT 0,
	UNIQUE(account_id, folder_id, uid)
);
CREATE INDEX IF NOT EXISTS idx_mail_messages_list ON mail_messages(folder_id, sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_mail_messages_account ON mail_messages(account_id);

CREATE TABLE IF NOT EXISTS mail_attachments (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id   INTEGER NOT NULL,
	part_id      TEXT NOT NULL DEFAULT '',
	filename     TEXT NOT NULL DEFAULT '',
	content_type TEXT NOT NULL DEFAULT '',
	size         INTEGER NOT NULL DEFAULT 0,
	content_id   TEXT NOT NULL DEFAULT '',
	inline       INTEGER NOT NULL DEFAULT 0,
	local_path   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_mail_attachments_msg ON mail_attachments(message_id);

CREATE TABLE IF NOT EXISTS mail_drafts (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id  INTEGER NOT NULL,
	to_addrs    TEXT NOT NULL DEFAULT '',
	cc_addrs    TEXT NOT NULL DEFAULT '',
	bcc_addrs   TEXT NOT NULL DEFAULT '',
	subject     TEXT NOT NULL DEFAULT '',
	body_text   TEXT NOT NULL DEFAULT '',
	body_html   TEXT NOT NULL DEFAULT '',
	in_reply_to TEXT NOT NULL DEFAULT '',
	refs        TEXT NOT NULL DEFAULT '',
	attachments TEXT NOT NULL DEFAULT '[]',
	updated_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_mail_drafts_account ON mail_drafts(account_id);

-- One translated body per (message, target language). Translation costs a model
-- call, so the result is kept: reopening the same mail or switching back and
-- forth must not translate twice.
CREATE TABLE IF NOT EXISTS mail_translations (
	message_id  INTEGER NOT NULL,
	target_lang TEXT NOT NULL,
	body        TEXT NOT NULL DEFAULT '',
	body_html   TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (message_id, target_lang)
);
`

// TextTranslationsDDL caches translations of arbitrary text (issue bodies,
// comments) by content hash, so the same paragraph is only paid for once.
const TextTranslationsDDL = `
CREATE TABLE IF NOT EXISTS text_translations (
	content_hash TEXT NOT NULL,
	target_lang  TEXT NOT NULL,
	body         TEXT NOT NULL DEFAULT '',
	model        TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (content_hash, target_lang)
);
`

const MailTaskTriggerDDL = `
CREATE TABLE IF NOT EXISTS mail_task_triggers (
	task_id    INTEGER NOT NULL,
	message_id INTEGER NOT NULL,
	fired_at   INTEGER NOT NULL,
	PRIMARY KEY (task_id, message_id)
);
`

const NotificationsDDL = `
CREATE TABLE IF NOT EXISTS notifications (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	event_id       TEXT NOT NULL UNIQUE,
	kind           TEXT NOT NULL,
	event_type     TEXT NOT NULL,
	title          TEXT NOT NULL,
	body           TEXT NOT NULL DEFAULT '',
	project_id     INTEGER NOT NULL DEFAULT 0,
	subject_id     TEXT NOT NULL DEFAULT '',
	execution_id   TEXT NOT NULL DEFAULT '',
	agent_id       TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notifications_event ON notifications(event_id);
CREATE INDEX IF NOT EXISTS idx_notifications_created ON notifications(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_filter ON notifications(project_id, kind, created_at);
`

const TodosDDL = `
CREATE TABLE IF NOT EXISTS todos (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id        INTEGER NOT NULL DEFAULT 0,
	title             TEXT NOT NULL,
	detail            TEXT NOT NULL DEFAULT '',
	status            TEXT NOT NULL DEFAULT 'open',
	due_date          TEXT NOT NULL DEFAULT '',
	created_at        TEXT NOT NULL,
	updated_at        TEXT NOT NULL,
	done_at           TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_todos_project_status
	ON todos(project_id, status, created_at DESC, id DESC);
`

const ProjectForgesDDL = `
CREATE TABLE IF NOT EXISTS project_forges (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	platform   TEXT NOT NULL,
	host       TEXT NOT NULL,
	scheme     TEXT NOT NULL DEFAULT '',
	owner      TEXT NOT NULL,
	repo       TEXT NOT NULL,
	source     TEXT NOT NULL DEFAULT 'auto',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_forges_path ON project_forges(project_id);
CREATE INDEX IF NOT EXISTS idx_project_forges_repo ON project_forges(platform, host, owner, repo);
`

const ProvidersDDL = `
CREATE TABLE IF NOT EXISTS providers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL COLLATE NOCASE,
	protocol TEXT NOT NULL DEFAULT 'anthropic',
	base_url TEXT NOT NULL DEFAULT '',
	api_key TEXT NOT NULL DEFAULT '',
	auth_mode TEXT NOT NULL DEFAULT 'auto',
	preset_id TEXT NOT NULL DEFAULT '',
	models TEXT NOT NULL DEFAULT '[]',
	default_model TEXT NOT NULL DEFAULT '',
	wire_api TEXT NOT NULL DEFAULT 'responses',
	deployment TEXT NOT NULL DEFAULT '',
	backend TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'custom',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_providers_name ON providers(name);
`

const SessionSharesDDL = `
CREATE TABLE IF NOT EXISTS session_shares (
	token TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	message_ids TEXT NOT NULL DEFAULT '[]',
	expires_at DATETIME,
	password_hash TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_session_shares_session ON session_shares(session_id);
`

const TerminalHistoryDDL = `
CREATE TABLE IF NOT EXISTS terminal_command_history (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	command      TEXT NOT NULL,
	project_id   INTEGER DEFAULT NULL,
	use_count    INTEGER NOT NULL DEFAULT 1,
	last_used_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_terminal_history_command
	ON terminal_command_history(COALESCE(project_id, 0), command);
CREATE INDEX IF NOT EXISTS idx_terminal_history_recent
	ON terminal_command_history(last_used_at DESC);
`

// HarnessesDDL creates the harnesses table: one row per AI harness instance
// (docs/plans/2026-12-21-harness-split-design.md).
//
// A harness is one runnable AI on this machine: which vendor it belongs to, its
// ACP spawn command, whether the last scan found its CLI, and the capability
// snapshot (model list, modes, thinking levels, ACP probe bits) the ACP
// handshake answered. These capability columns used to live on the agents row,
// one copy per agent; now two agents on the same harness share one snapshot.
//
// A vendor can have several rows: the scanner creates one default row per
// vendor whose CLI is on PATH (id = vendor id), and the user may add more
// (id = <vendor>-<hex>) with a different spawn command.
const HarnessesDDL = `
CREATE TABLE IF NOT EXISTS harnesses (
	id TEXT PRIMARY KEY,
	vendor TEXT NOT NULL,
	name TEXT NOT NULL,
	acp_command TEXT NOT NULL DEFAULT '',
	detected INTEGER NOT NULL DEFAULT 0,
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
	tool_budgets TEXT NOT NULL DEFAULT '{}',  -- per-turn tool budgets (see model.ToolBudgets)
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_harnesses_vendor ON harnesses(vendor);
`

const AgentDDL = `
CREATE TABLE IF NOT EXISTS agents (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	specialty TEXT NOT NULL DEFAULT '',
	harness_id TEXT NOT NULL DEFAULT '',
	thinking_effort TEXT NOT NULL DEFAULT '',
	preferred_mode TEXT NOT NULL DEFAULT '',
	preferred_model TEXT NOT NULL DEFAULT '',
	preferred_thinking_effort TEXT NOT NULL DEFAULT '',
	preferred_config_options TEXT NOT NULL DEFAULT '{}',  -- per-model agent-config-option DEFAULTS (issue #746)
	custom_system_prompt TEXT NOT NULL DEFAULT '',
	avatar TEXT NOT NULL DEFAULT '',
	avatar_style TEXT NOT NULL DEFAULT '',
	avatar_seed TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	auto_approve INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,
	project_id INTEGER DEFAULT NULL,  -- NULL = global; value = project-only (see model.Agent.ProjectID)
	provider_id INTEGER DEFAULT NULL,  -- NULL = use the CLI's own config; value = row in providers
	mcp_servers TEXT NOT NULL DEFAULT '{}',  -- per-agent MCP checklist: picked / unpicked names (see model.MCPServerPolicy)
	tool_policy TEXT NOT NULL DEFAULT '{"allow":[]}',  -- tool grant for the built-in backend (see model.ToolPolicy); empty = no tools
	skill_allow TEXT NOT NULL DEFAULT '[]',  -- per-agent skill checklist: names the user ticked (canonical)
	skill_unpicked TEXT NOT NULL DEFAULT '[]',  -- per-agent skill checklist: names the user unticked
	kb_collections TEXT NOT NULL DEFAULT '{"picked":[],"unpicked":[]}',  -- per-agent knowledge-base checklist (collection ids)
	skip_project_context INTEGER NOT NULL DEFAULT 0,  -- 1 = do not inject AGENTS.md/CLAUDE.md (built-in backend only)
	source_app TEXT NOT NULL DEFAULT '',  -- installed app id; empty = ordinary agent
	source_key TEXT NOT NULL DEFAULT '',  -- agent id inside that app's manifest
	tool_policy_custom INTEGER NOT NULL DEFAULT 0,  -- 1 = user changed the three tool grants; app sync must not overwrite them
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_agents_sort ON agents(sort_order);
`

// AgentHarnessIndexDDL is kept OUT of AgentDDL for the same reason as
// AgentSourceIndexDDL: an old data dir's agents table has no harness_id column
// yet, so creating the index in the CREATE TABLE batch would fail before the
// ALTER gets a chance to add it. InitDB runs it right after that ALTER.
const AgentHarnessIndexDDL = `
CREATE INDEX IF NOT EXISTS idx_agents_harness ON agents(harness_id);
`

// AgentSourceIndexDDL is kept OUT of AgentDDL: an old data dir already has an
// agents table without source_app/source_key, so running the index as part of
// the CREATE TABLE batch would fail before the ALTERs get a chance to add the
// columns. InitDB runs it after the column migrations.
const AgentSourceIndexDDL = `
CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_source ON agents(source_app, source_key) WHERE source_app <> '';
`

const BtwQuestionsDDL = `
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
CREATE INDEX IF NOT EXISTS idx_btw_questions_session ON btw_questions(session_id, anchor_message_id, id);
`

const SelfImproveSessionLedgerDDL = `
CREATE TABLE IF NOT EXISTS self_improve_sessions (
	session_id TEXT PRIMARY KEY,
	project_id INTEGER NOT NULL DEFAULT 0,
	-- proposed is how many items (memory + skill) this pass proposed for the
	-- session: the record of "it was improved, and it produced N".
	proposed INTEGER NOT NULL DEFAULT 0,
	-- last_message_id is the highest chat_history id fed to the model, so a
	-- session that later gets new messages can be picked up again.
	last_message_id INTEGER NOT NULL DEFAULT 0,
	-- ok = 0 means the pass failed and the session is retried next time.
	ok INTEGER NOT NULL DEFAULT 1,
	error TEXT NOT NULL DEFAULT '',
	improved_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_self_improve_sessions_at ON self_improve_sessions(improved_at);
`

const LiveNoteDiarizationDDL = `
CREATE TABLE IF NOT EXISTS live_notes_diarization (
	token        TEXT NOT NULL,
	channel      TEXT NOT NULL,
	result       TEXT NOT NULL,
	speakers     INTEGER NOT NULL DEFAULT 0,
	-- base_speaker is the label the channel had BEFORE the first split. Re-runs
	-- must derive names from it, otherwise "张三 2" would become "张三 2 2".
	base_speaker TEXT NOT NULL DEFAULT '',
	created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (token, channel)
);`

const ChatHistoryRoleCheckMigrationDDL = `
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

// LiveNotesDDL is the full schema for a fresh database (tables then indexes).
// Tests use it as their fixture; InitDB applies the two halves separately
// because the index references started_at, which an ALTER adds on an old DB.
const LiveNotesDDL = LiveNotesTablesDDL + LiveNotesIndexesDDL

// Table names used by the migration layer. Kept here rather than at each call
// site so a rename cannot drift between the DDL and the migrations that
// rewrite those tables.
const (
	TableChatHistory           = "chat_history"
	TableChatSessions          = "chat_sessions"
	TableChatMetadata          = "chat_metadata"
	TableChatQuickSend         = "chat_quick_send"
	TableRecentProjects        = "recent_projects"
	TableProjectForges         = "project_forges"
	TableSessionTags           = "session_tags"
	TableTerminalQuickCommands = "terminal_quick_commands"
	TableChatRecommendations   = "chat_recommendations"
	TableQueuedMessages        = "queued_messages"
	TableScheduledMessages     = "scheduled_messages"
	TableBtwQuestions          = "btw_questions"
)

var ChatHistoryRoleCheckMigrationCols = []string{
	"id", "project_id", "role", "content", "preview", "files", "session_id",
	"backend", "agent_id", "injected", "source", "streaming", "indexed", "external_message_id",
	"created_at", "completed_at",
}

// SecretsDDL creates the credential vault table. Values are stored encrypted
// (AES-256-GCM, key in {DataDir}/secret.key, mode 0600); the UI only ever reads
// name and description.
const SecretsDDL = `
CREATE TABLE IF NOT EXISTS secrets (
	name        TEXT PRIMARY KEY,
	description TEXT NOT NULL DEFAULT '',
	value       TEXT NOT NULL,
	created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

// SSHConnectionsDDL stores saved SSH targets for the terminal's SSH tabs
// (docs/plans/2026-12-21-ssh-terminal-anywhere-design.md §6).
//
// Installation-wide on purpose: there is no project_id. A saved connection is
// reusable from any project, like device/bridge records.
//
// Credentials are NOT stored here: secret_ref names an entry in the
// secretstore vault (AES-GCM), the same treatment as model-provider keys.
// host_key holds the TOFU fingerprint recorded on the first successful
// connect; an empty value means "never connected, trust on first use".
//
// "Via a bridge" is expressed by via_mapping_local_port: 0 = direct dial,
// non-zero = dial the port mapping listening on 127.0.0.1:<that port> (the
// retired via_service_id service reference was converted to this in the
// startup migration of internal/db).
const SSHConnectionsDDL = `
CREATE TABLE IF NOT EXISTS ssh_connections (
	id                     TEXT PRIMARY KEY,
	name                   TEXT NOT NULL,
	host                   TEXT NOT NULL,
	port                   INTEGER NOT NULL DEFAULT 22,
	username               TEXT NOT NULL,
	auth                   TEXT NOT NULL DEFAULT 'password',
	secret_ref             TEXT NOT NULL DEFAULT '',
	identity_file          TEXT NOT NULL DEFAULT '',
	host_key               TEXT NOT NULL DEFAULT '',
	via                    TEXT NOT NULL DEFAULT '',
	via_mapping_local_port INTEGER NOT NULL DEFAULT 0,
	last_connected_at      DATETIME,
	created_at             DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at             DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_ssh_connections_name ON ssh_connections(name);
`

// DeviceNetworkDDL stores stable bridge/device identities (the constant keeps
// its historic name; the old device_networks / device_services /
// device_connection_events tables were removed — existing databases convert
// and drop them in internal/db's startup migration).
//
// Installation-global: native rows are registered automatically by the server
// from the login session + the client's stable local_id, so local_id is the
// unique identity of a native client (partial unique index ignores the empty
// value carried by independent connectors). kind='connector' rows are the
// independent bridges paired with a pairing code and carrying a credential
// hash.
const DeviceNetworkDDL = `
CREATE TABLE IF NOT EXISTS connection_devices (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('native', 'connector')),
    platform TEXT NOT NULL DEFAULT '',
    capabilities TEXT NOT NULL DEFAULT '[]',
    credential_hash TEXT NOT NULL DEFAULT '',
    local_id TEXT NOT NULL DEFAULT '',
    name_customized INTEGER NOT NULL DEFAULT 0,
    generation INTEGER NOT NULL DEFAULT 1,
    revoked INTEGER NOT NULL DEFAULT 0,
    last_seen_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_connection_devices_local ON connection_devices(local_id) WHERE local_id != '';
CREATE INDEX IF NOT EXISTS idx_connection_devices_revoked_name ON connection_devices(revoked, name);
`

// DelegateDDL keeps group definitions independent of immutable session snapshots.
const DelegateDDL = `
CREATE TABLE IF NOT EXISTS delegate_groups (
    id TEXT PRIMARY KEY,
    project_id INTEGER NOT NULL,
    name TEXT NOT NULL,
    config_json TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE TABLE IF NOT EXISTS delegate_sessions (
    session_id TEXT PRIMARY KEY REFERENCES chat_sessions(id) ON DELETE CASCADE,
    group_id TEXT NOT NULL,
    group_name TEXT NOT NULL,
    snapshot_json TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS delegate_pauses (
    lead_session_id TEXT PRIMARY KEY REFERENCES delegate_sessions(session_id) ON DELETE CASCADE,
    resume_lead INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS delegate_members (
    session_id TEXT PRIMARY KEY REFERENCES chat_sessions(id) ON DELETE CASCADE,
    lead_session_id TEXT NOT NULL REFERENCES delegate_sessions(session_id) ON DELETE CASCADE,
    member_id TEXT NOT NULL,
    UNIQUE(lead_session_id, member_id)
);
CREATE TABLE IF NOT EXISTS delegate_batches (
    id TEXT PRIMARY KEY,
    lead_session_id TEXT NOT NULL REFERENCES delegate_sessions(session_id) ON DELETE CASCADE,
    state TEXT NOT NULL DEFAULT 'open',
    queue_id TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS delegate_tasks (
    id TEXT PRIMARY KEY,
    batch_id TEXT NOT NULL REFERENCES delegate_batches(id) ON DELETE CASCADE,
    lead_session_id TEXT NOT NULL REFERENCES delegate_sessions(session_id) ON DELETE CASCADE,
    member_id TEXT NOT NULL,
    member_name TEXT NOT NULL,
    kind TEXT NOT NULL,
    task TEXT NOT NULL,
    acceptance TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued',
    result TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    warning TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_delegate_tasks_lead ON delegate_tasks(lead_session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_delegate_tasks_batch ON delegate_tasks(batch_id, status);
`

// DelegatePurgeDDL needs both the session and delegation schemas.
const DelegatePurgeDDL = `
-- A pooled SQLite connection may lack the per-connection foreign_keys pragma.
-- Purge the reports on physical deletion even on such connections.
CREATE TRIGGER IF NOT EXISTS delegate_purge_lead AFTER DELETE ON chat_sessions
WHEN EXISTS (SELECT 1 FROM delegate_sessions WHERE session_id=OLD.id)
BEGIN
    DELETE FROM delegate_tasks WHERE lead_session_id=OLD.id;
    DELETE FROM delegate_batches WHERE lead_session_id=OLD.id;
    DELETE FROM delegate_pauses WHERE lead_session_id=OLD.id;
    DELETE FROM delegate_members WHERE lead_session_id=OLD.id;
    DELETE FROM delegate_sessions WHERE session_id=OLD.id;
END;
`

// WorkflowsDDL is the workflow definition. The graph (nodes + edges + canvas
// coordinates) is one JSON column: saving is a single-row update, a run
// snapshot is a copy, and adding a node field never needs a migration.
const WorkflowsDDL = `
CREATE TABLE IF NOT EXISTS workflows (
    id          TEXT PRIMARY KEY,
    project_id  INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    graph_json  TEXT NOT NULL,
    source_app  TEXT NOT NULL DEFAULT '',
    source_key  TEXT NOT NULL DEFAULT '',
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_workflows_project ON workflows(project_id, updated_at DESC);
`

// WorkflowRunsDDL is one execution of a workflow. snapshot_json freezes the
// graph at start; the progress columns are denormalized so the session list can
// show a row without counting nodes.
const WorkflowRunsDDL = `
CREATE TABLE IF NOT EXISTS workflow_runs (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL,
    workflow_name TEXT NOT NULL DEFAULT '',
    project_id    INTEGER NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL,
    state_json    TEXT NOT NULL DEFAULT '{}',
    input         TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL,
    wait_reason   TEXT NOT NULL DEFAULT '',
    -- unattended=1 表示这次运行是无人值守：审批自动通过、节点提问跳过、
    -- 流转不确认（修改意见由 AI 自己决定什么时候往下走）。定时触发的运行
    -- 建出来就是 1；手动运行默认 0，执行中可以临时打开，只管这一次运行。
    unattended    INTEGER NOT NULL DEFAULT 0,
    trigger       TEXT NOT NULL DEFAULT 'manual',
    trigger_ref   TEXT NOT NULL DEFAULT '',
    session_id    TEXT NOT NULL DEFAULT '',
    total_nodes   INTEGER NOT NULL DEFAULT 0,
    done_nodes    INTEGER NOT NULL DEFAULT 0,
    skipped_nodes INTEGER NOT NULL DEFAULT 0,
    current_node  TEXT NOT NULL DEFAULT '',
    round         INTEGER NOT NULL DEFAULT 0,
    error         TEXT NOT NULL DEFAULT '',
    started_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at   DATETIME NOT NULL DEFAULT '',
    updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_wf_runs_workflow ON workflow_runs(workflow_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_wf_runs_session ON workflow_runs(session_id);
CREATE INDEX IF NOT EXISTS idx_wf_runs_trigger ON workflow_runs(trigger_ref, status);
`

// WorkflowRunNodesDDL is one node execution inside a run. exec_seq fences a
// late write from an execution that has already been replaced (timeout, retry,
// restart+resume).
const WorkflowRunNodesDDL = `
CREATE TABLE IF NOT EXISTS workflow_run_nodes (
    id           TEXT PRIMARY KEY,
    run_id       TEXT NOT NULL,
    node_id      TEXT NOT NULL,
    node_name    TEXT NOT NULL DEFAULT '',
    node_type    TEXT NOT NULL DEFAULT 'agent',
    agent_id     TEXT NOT NULL DEFAULT '',
    model        TEXT NOT NULL DEFAULT '',
    iteration    INTEGER NOT NULL DEFAULT 0,
    attempt      INTEGER NOT NULL DEFAULT 0,
    exec_seq     INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL,
    session_id   TEXT NOT NULL DEFAULT '',
    message_id   INTEGER NOT NULL DEFAULT 0,
    input_prompt TEXT NOT NULL DEFAULT '',
    output       TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT '',
    started_at   DATETIME NOT NULL DEFAULT '',
    finished_at  DATETIME NOT NULL DEFAULT '',
    origin       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wf_run_nodes_run ON workflow_run_nodes(run_id, node_id, iteration);
CREATE INDEX IF NOT EXISTS idx_wf_run_nodes_session ON workflow_run_nodes(session_id);
`
