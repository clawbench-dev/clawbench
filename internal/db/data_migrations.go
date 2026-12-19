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
// 不在这张表里的迁移：加列 / 建索引 / 删列等「形状」迁移由
// pragma_table_info / sqlite_master 探针驱动（自愈，见 InitDB 与
// retiredColumns），不记账。
var dataMigrations = []namedDataMigration{
	// 从 chat_history.content 里把内嵌的 metadata 抽进 chat_metadata。
	{migMetadataFromContent, MigrateMetadataFromContent},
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
	// 把任务的事件订阅从「裸写法」（opened）改成带种类的新写法
	// （issue.opened / pr.opened）；"pr.pipeline_done" 改回裸键。
	{migForgeEventKeys, MigrateForgeEventKeys},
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
func runDataMigrations() {
	for _, m := range dataMigrations {
		runOnce(m.name, m.run)
	}
}
