package db

// namedDataMigration 是一条按名字记账的数据转换迁移。
//
// run 返回 true 表示「本轮已完成」（包括「没有需要转换的行」和「扫描循环
// 正常跑完但留下了按设计无法转换的行」），false 表示硬失败，此时不记账、
// 下次启动重试（见 runOnce）。
type namedDataMigration struct {
	name string
	run  func() bool
}

// dataMigrations 是「升级会对库里的老数据做什么」的唯一总清单，**按执行先后
// 排列**。新增一条数据迁移：写好函数，再在下面加一行，顺序依赖写进注释——
// 不要再到 InitDB 里插一行 runOnce。
//
// ⚠️ 名字一旦发布不得再改：改了等于让所有已升级的库重跑一次全表扫描。
//
// 不在下面这张表里的迁移分两类，索引见本文件末尾的 shapeMigrations——它们
// 由 pragma_table_info / sqlite_master 探针驱动（自愈，不记账），仍住在
// schema_init.go 与各 migrate*.go 里。
var dataMigrations = []namedDataMigration{
	// 从 chat_history.content 里把内嵌的 metadata 抽进 chat_metadata。
	{migMetadataFromContent, MigrateMetadataFromContent},
	// 老消息里的 AskUserQuestion / PermissionApproval 假工具块改写成 ask / confirm
	// 卡片块。**必须排在 migToolCallsFromContent 之前**：那条会把 tool_use 的
	// input 抽进 chat_tool_calls 并把块瘦身，瘦身后的块在本迁移眼里已经没有
	// 载荷了。虽然本迁移两种形状都吃得下（块上没 input 时回查 chat_tool_calls），
	// 但先转换能让那两块从源头就不进工具明细表，也就不用再删一遍。
	{migInteractiveToolCards, MigrateInteractiveToolCards},
	// 从 chat_history.content 里把 tool_use 的 input/output 抽进 chat_tool_calls。
	{migToolCallsFromContent, MigrateToolCallsFromContent},
	// 从 chat_history.content 里把思考文本抽进 chat_thinking 并瘦身 content。
	{migThinkingFromContent, MigrateThinkingFromContent},
	// 把已落库的思考档位标成用户手选（issue #552）。
	{migEffortPickFlag, MigrateLegacyThinkingEffortPicks},
	// 修已写入的用量台账（累计成本、缺 total_tokens、空 model、缓存拆分…）。
	// 排在前面几条之后：它要顺手修复那些迁移时回填出来的行。
	{migUsageLedgerHeal, MigrateUsageLedger},
	// 补 AI 运行时长列。要跑在上一条之后，才会看到修好的 created_at。
	{migLedgerWallClock, MigrateLedgerWallClock},
	// 旧「移除群成员」（archived=1）改成 disabled=1。
	{migGroupMemberDisabled, MigrateGroupMemberDisabled},
	// 删只有空白的思考块及其 chat_thinking 行。
	{migBlankThinking, MigrateBlankThinkingBlocks},
	// 把已写入的任务执行钉到它产出的那条回复上（读的是 chat_history 最终形状）。
	{migTaskExecMessageID, MigrateTaskExecutionMessageIDs},
	// 回填 chat_history.preview。
	{migChatPreviews, MigrateChatMessagePreviews},
	// 删掉已下线的阅读摘要表。
	{migDropChatSummaries, dropChatSummariesTable},
	// 把 files 列里残留的旧形状（裸路径字符串数组）改写成 FileEntry 数组。
	// 读端已不再接受旧形状：不解码会让老消息的附件消失，上传清理还会把
	// 仍被引用的文件当成孤儿删掉。
	{migLegacyFilesColumn, MigrateLegacyFilesColumn},
	// 把会议旧的状态列(status/error/revise_status/revise_error/file_path)回填进
	// live_notes_artifacts。必须排在 dropRetiredColumns 之前——那一步会把这几列删掉。
	{migLiveNoteArtifactSt, MigrateLiveNotesArtifactStates},
	// 把任务的事件订阅从「裸写法」（opened）改成带种类的新写法
	// （issue.opened / pr.opened）；"pr.pipeline_done" 改回裸键。
	{migForgeEventKeys, MigrateForgeEventKeys},
	// 把 card_decisions 的旧动作行搬进 card_settlements（kind='action'），删旧表。
	// 排在最后：它只碰卡片的表，与其他迁移无依赖。
	{migCardSettlements, MigrateCardSettlements},
	// 把 agents 一行的「AI 事实」（厂商、ACP 命令、能力快照）搬到 harnesses 行，
	// 专家改用 harness_id 引用。**必须排在 dropRetiredColumns 之前**：那些列
	// 由本迁移搬走之后，dropRetiredColumns 才把 agents 上的旧列删掉。
	{migHarnessSplit, MigrateHarnessSplit},
	// 自我提升的项目级技能从数据目录搬进项目自己的 .clawbench/skills/
	// （要读 projects 表把 id 解析成路径，所以走库迁移而不是文件迁移）。
	{migProjectSkillsIntoProject, MigrateProjectSkillsIntoProject},
	// 定时触发（trigger=cron）的工作流运行会话从可见的 'workflow' 改成隐藏的
	// 'workflow_cron'：每次定时跑完不该在会话列表里多一行（它是从任务详情点进来
	// 的那条执行会话）。新运行建出来就是 workflow_cron，这条只修历史数据。
	{migWorkflowCronSessions, MigrateWorkflowCronSessions},
	// 工作流状态模型重做（节点只有 待开始 / 执行中 / 已暂停 / 已完成 / 已跳过，
	// 没有失败、没有重跑）：graph_json / snapshot_json 删退休节点键与边的 when，
	// 旧状态值（waiting_input / failed / interrupted）归一成 paused，state_json
	// 删 rerun / rerunWave / rerunNote / askCounts。**必须排在 dropRetiredColumns
	// 之前**：workflow_run_nodes 的 failure_kind / attempt / origin 三列由它后面的
	// dropRetiredColumns 删掉，这里只改状态值、不再读那三列。洗完之后严格解码才能
	// 打开老图（严格解码：图里残留任何已删除的旧键都会报错）。
	{migWorkflowGraphCleanup, MigrateWorkflowGraphCleanup},
	// 工作流暂停原因从中文句子改成原因代码（界面按当前语言翻译）。
	// 只归一几条固定文案，其余老句子原样留着（界面认不出就照旧显示原文）。
	{migWorkflowPauseReason, MigrateWorkflowPauseReasonCodes},
	// 清掉旧状态模型（有失败、有失败分支）残留的运行 / 节点错误文案：那些句子
	// 新模型里不会再产生，但一直挂在 error 列上，界面把它当「当前暂停原因」画成
	// 红色横幅。排在 migWorkflowPauseReason 之后（先归一再清残留）。
	{migWorkflowStaleRunError, MigrateWorkflowStaleRunErrors},
	// 删掉停在 pending 的手动运行（「待开始」状态已删，初始输入改在弹窗里填）。
	{migWorkflowPendingRuns, MigrateWorkflowPendingRuns},
	// 默认边整块删除：图里边上的 default 字段删掉（严格解码遇到残留键会报错）。
	{migWorkflowEdgeDefault, MigrateWorkflowEdgeDefault},
	// 工作流运行会话（主会话）只是壳：它自己名下不该有聊天记录。老版本写进去的
	// 系统行与初始输入那一行全删掉（输入另存 workflow_runs.input；节点对话在
	// 各自的节点会话里，一条不动）。只删主会话自己的行，幂等。
	{migWorkflowRunShellSessions, MigrateWorkflowRunShellSessions},
}

// dataMigrationNames 是上表的名字集合，供测试遍历。
var dataMigrationNames = func() []string {
	names := make([]string, 0, len(dataMigrations))
	for _, m := range dataMigrations {
		names = append(names, m.name)
	}
	return names
}()

// runDataMigrations 按 dataMigrations 的顺序跑完所有具名数据迁移。
//
// 返回**没跑完的那几条的名字**（空 = 全部完成）。调用方必须据此拒绝启动：
// 半迁移的库既不能继续删列（会丢数据），也跑不起来（列已改、数据没搬）。
func runDataMigrations() []string {
	var failed []string
	for _, m := range dataMigrations {
		if !runOnce(m.name, m.run) {
			failed = append(failed, m.name)
		}
	}
	return failed
}

// shapeMigrations 是「按结构探针驱动」的那批迁移的索引——它们**不记账**：
// 探针本身就是判据（列/索引在不在），半途中断下次启动会接着做完。列在这里
// 是为了让「升级会对数据库做什么」在本文件里一处看全；真正的调用点在
// InitDB（schema_init.go）里按固定顺序发生，顺序即契约。
//
// 新增一条形状迁移：写好函数、在 InitDB 里调用、并在下面补一行说明。
var shapeMigrations = []struct {
	fn     string // function name (in internal/db)
	probe  string // what tells the migration it has already run
	reason string // what it turns into what
}{
	{
		fn:     "migrateProjectsToIDs",
		probe:  "the project_path columns (SQLite needs its indexes dropped before a DROP COLUMN)",
		reason: "projects move from path-keyed to integer-id-keyed: create rows, rewrite values in place, rebuild constrained tables",
	},
	{
		fn:     "migrateSessionSharesToIDOnly",
		probe:  "session_shares.payload column",
		reason: "session shares stop freezing a JSON snapshot and store only the message id list (old rows discarded)",
	},
	{
		fn:     "MigrateNotificationSubjects",
		probe:  "notifications.subject_id column plus the five per-kind columns",
		reason: "the five per-kind identity columns are folded into the single subject_id column and dropped",
	},
	{
		fn:     "migrateChatMetadataLedger",
		probe:  "chat_metadata's foreign key definition (table rebuilt without it)",
		reason: "the usage ledger outlives chat_history and gains its attribution columns",
	},
	{
		fn:     "migrateLegacyAgentPrompts",
		probe:  "agents.system_prompt column",
		reason: "drop the old composed prompt column (the prompt is composed at read time)",
	},
	{
		fn:     "migrateLegacyAgentCapabilityColumns",
		probe:  "the six dead ACP state columns on agents",
		reason: "drop ACP state columns that are no longer read or written",
	},
	{
		fn:     "migrateQueuedMessagesToOwnTable",
		probe:  "chat_history.queue_id / queued columns",
		reason: "queued messages move out of chat_history into queued_messages",
	},
	{
		fn:     "migrateQuickProjectScope",
		probe:  "terminal_quick_commands / chat_quick_send project_id columns",
		reason: "quick commands and quick send gain a project scope column",
	},
	{
		fn:     "migrateChatThinkingSeq",
		probe:  "chat_thinking.seq column",
		reason: "incremental thinking persistence: rebuild the table with a seq column (old rows become seq=0)",
	},
	{
		fn:     "dropRetiredColumns",
		probe:  "a pragma_table_info check per column in retiredColumns",
		reason: "drop columns the DDL no longer declares (last step: earlier migrations may still touch them)",
	},
	{
		fn:     "migrateConnectionManagerSchema",
		probe:  "connection_devices.network_id / local_id columns, ssh_connections.via_service_id column, device_services rows and the retired table list",
		reason: "fold device_services into forwarded_ports bridge mappings, rewrite ssh_connections.via_service_id to via_mapping_local_port, drop network_id and the device_networks / device_services / device_connection_events tables",
	},
}
