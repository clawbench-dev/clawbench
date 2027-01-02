# ClawBench 数据库

主库：`{DataDir}/ClawBench.db`（SQLite，WAL 模式，foreign_keys=ON）
RAG：同一数据库文件，独立连接池

> 项目身份统一为整数 `project_id`（`projects` 表），所有项目作用域表存 id 而非路径——改名/移动目录只需一条 UPDATE。`project_id=0` 是保留哨兵（全局标签、无法归属的分享），故不声明外键。
>
> 本文档按**全新安装**跑完 `db.InitDB()` 后的实际 schema 描述（`sqlite_master` + `pragma_table_info` 实测），共 **68 张表**（含迁移台账 `schema_migrations`、凭证库 `secrets`、分享访问记录 `share_views`）。RAG 的三张表与知识库的五张表由各自的连接池创建，单列于文末。
>
> 升级路径上的列由 `database.go` 的 `ALTER TABLE ... ADD COLUMN` 补齐（102 条），最终形状与本文件一致；但 `CREATE TABLE IF NOT EXISTS` 对已存在的表是空操作，**所以老库不会自动获得新列，只能靠 ALTER**。改 schema 时必须两条路一起改。

## 表定义

### chat_sessions（聊天会话）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | 会话 UUID |
| project_id | INTEGER | NOT NULL | — | 项目 id（逻辑关联 `projects.id`） |
| backend | TEXT | NOT NULL | — | 智能体运行框架名称 |
| title | TEXT | NOT NULL | — | 会话显示标题 |
| agent_id | TEXT | | `''` | 关联的 Agent |
| agent_source | TEXT | | `'default'` | Agent 来源 |
| model | TEXT | | `''` | LLM 模型 |
| external_session_id | TEXT | | `''` | 外部 CLI 会话 ID |
| session_type | TEXT | NOT NULL | `'chat'` | chat / task / scheduled / **group**（群会话）/ **group_member**（群成员连接绑定行，用户不可见）/ **workflow**（工作流运行会话，可见）/ **workflow_node**（节点会话，隐藏、只承载连接状态）。可见会话的白名单是 `store.VisibleSessionTypeInClause`（chat / group / workflow） |
| group_id | TEXT | | `''` | 所属群会话 id（仅 `group_member` 行非空）；索引 `idx_sessions_group(group_id, session_type)` |
| archived | INTEGER | NOT NULL | `0` | 归档标记（归档会话默认不在列表显示）。**群成员行不用它表示"离开"**——那是 `disabled`。删除也会置 1（见 `deleted_at`） |
| deleted_at | DATETIME | | NULL | **软删除时间戳**。非空＝用户已删除：列表/搜索都排除、不能恢复，`SessionCleanupWorker` 到期后物理清理。归档行保持 NULL（永久保留）。两者共用 `archived=1` 让所有"可见会话"查询天然排除已删除行 |
| disabled | INTEGER | NOT NULL | `0` | **群成员行专用**（`session_type='group_member'`）：禁用该成员。只影响调度（不安排该成员发言），成员行、上下文窗口与历史全部保留；启用是一次普通置位，`seen_cursor` 在禁用期间不推进，故启用后下一轮注入禁用期间的全部积压。与 `archived` 正交：旧的"移除成员"（`archived=1`）由一次性迁移 `MigrateGroupMemberDisabled` 转成 `disabled=1`。**注意与 `agents.disabled` 同名不同义**：那个是专家全局禁用（从所有新建入口消失），这个是单个群里的成员禁用，两者互不影响 |
| removed | INTEGER | NOT NULL | `0` | **群成员行专用**：成员已被移出群聊（删除）。行**保留**是因为 `chat_history.agent_id` 指向它——删行会让历史发言失去发言人名字与头像；所有花名册/调度查询都必须过滤 `removed=0`，只有发言人归属解析（`ListGroupMembersIncludingRemoved` / `GroupMemberSpeakersForGroups` / `ResolveSessionSpeakers`）包含它。与 `disabled` 正交且单向：重新添加同一专家会创建新实例 |
| last_read_at | DATETIME | | — | 最后阅读时间 |
| awaiting_user_at | DATETIME | | — | **群会话专用**：最后一轮已结束、发言权已交回用户且用户尚未读。**是标记不是水位线** —— 交回时置位、`UpdateLastRead` 清空；群未读因此是 0/1（"群在等我"），不按成员发言条数累加（见 `unreadCountSubquery`）。非群会话恒为 NULL |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |
| source_session_id | TEXT | | `NULL` | 派生来源。三种写入方共用：分叉/任务续接写源会话 ID，ACP 载入写标记串 `acp:{acpSessionId}`（非会话 ID，消费时须跳过该前缀）。部分索引 `idx_sessions_source_session ... WHERE source_session_id IS NOT NULL` |
| auto_approve | INTEGER | NOT NULL | `0` | 自动批准模式 |
| context_state | TEXT | | `''` | 会话级上下文状态 JSON（模式、思考档位等）。drain/续接路径靠它避免回落到默认值 |
| agent_name | TEXT | NOT NULL | `''` | **群成员行的显示名（权威快照）**：首个实例=专家本名，重复实例=名池名（池尽回退 `本名 序号`）。非成员行留空；成员行的 `title` 留空 |
| agent_avatar | TEXT | NOT NULL | `''` | **群成员行自身的头像 SVG 快照**（前端 DiceBear 按成员名从角色子集固定风格生成，带柔和底色）。仅同一专家的第 2+ 个实例写入（用于区分副本）；第 1 个/唯一实例留空，回退专家头像 |
| compacted | INTEGER | NOT NULL | `0` | 上下文刚被压缩：下一轮需重注入系统提示（`MarkSessionCompacted`） |
| title_source | TEXT | NOT NULL | `''` | 标题来源等级：`''`/`placeholder`(0) < `auto`(1) < `custom`(2)。自动改名按此等级决定能否覆盖（`titleSourceRank`） |
| pinned | INTEGER | NOT NULL | `0` | 置顶标记（排序第一优先） |
| sort_order | INTEGER | NOT NULL | `0` | 手工排序序号（置顶之后、创建时间之前） |

UNIQUE：`(backend, id)`

索引：`idx_sessions_group(group_id, session_type)`、`idx_sessions_order(session_type, project_id, archived, pinned DESC, sort_order ASC, created_at DESC, id DESC)`、`idx_sessions_project_backend(project_id, backend)`、`idx_sessions_source_session(source_session_id) WHERE source_session_id IS NOT NULL`、`idx_sessions_type(session_type, project_id, archived)`、`idx_sessions_deleted_at(deleted_at)`

> 列表默认排序为 `pinned DESC, sort_order ASC, created_at DESC, id DESC`（`idx_sessions_order` 就是为这个 ORDER BY 建的覆盖索引，缺它就要 filesort）。配置项 `chat.session_sort_recent` 开启后，时间列改为 `updated_at DESC`（最后活动优先，需要 filesort，属可选项）。

### chat_history（聊天消息）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 消息 ID |
| project_id | INTEGER | NOT NULL | — | 项目 id（逻辑关联 `projects.id`） |
| role | TEXT | NOT NULL, CHECK(role IN ('user','assistant','system')) | — | 消息角色（`system` 用于群成员增删的系统事件，**不是 AI 回复**，未读子查询只数 `assistant`） |
| content | TEXT | NOT NULL | — | 消息内容 |
| preview | TEXT | NOT NULL | `''` | 助手回复的一行预览（会话索引用，写入时从结论抽取并截断；用户/系统消息为空） |
| files | TEXT | | — | 附件 JSON |
| session_id | TEXT | | — | 逻辑关联 `chat_sessions.id`（**无 DB 外键**，见下） |
| backend | TEXT | NOT NULL | `'claude'` | 智能体运行框架名称 |
| agent_id | TEXT | | `''` | **群聊发言人成员行 id**（非 agent id；普通会话留空）。前端据此解析发言人头像/名字并判定主持人发言 |
| injected | INTEGER | NOT NULL | `0` | 1=该用户消息被**并入正在生成的回复**（运行中插话，合并式后端）而非另起一回合；前端据此在气泡上显示「回复已并入上一轮」 |
| streaming | INTEGER | NOT NULL | `0` | 1=正在流式输出 |
| indexed | INTEGER | NOT NULL | `0` | RAG 已索引标记 |
| external_message_id | TEXT | | `''` | 外部 ACP messageId，用于增量 ACP 同步去重 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| completed_at | DATETIME | | — | 流式结束时间 |

索引：`idx_history_indexing(streaming, indexed)`、`idx_history_sess_unread(session_id, role, streaming, project_id)`、`idx_history_session(project_id, backend, session_id, created_at)`、`idx_history_session_id(session_id, role, streaming, created_at)`、`idx_history_unread(project_id, role, streaming, created_at)`

> **`session_id` 上没有外键。** 历史库曾声明 `FOREIGN KEY (message_id) REFERENCES chat_history(id)`，重建表时被有意去掉（见 `database.go:1995` 的注释）；会话删除靠应用层按固定顺序显式 DELETE。

### chat_metadata（用量台账）

独立用量台账，**无外键**（刻意不与 `chat_history` 级联）。记录真实消耗的 token/费用，会话/消息被删除后仍然保留，避免统计遗漏。`project_id` / `backend` / `agent_id` 在写入时冗余，统计查询无需回连会话表；`agent` 显示名仍通过 `LEFT JOIN agents` 实时解析。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| message_id | INTEGER | PRIMARY KEY | — | 原 chat_history.id（仅作标识，无 FK） |
| mode | TEXT | | `''` | 模式：chat / plan / code |
| thinking_effort | TEXT | | `''` | 思考力度等级 |
| model | TEXT | | `''` | 使用的模型 |
| input_tokens | INTEGER | | `0` | 输入 token 数 |
| output_tokens | INTEGER | | `0` | 输出 token 数 |
| duration_ms | INTEGER | | `0` | 处理耗时（毫秒） |
| wall_ms | INTEGER | | `0` | 墙钟耗时（毫秒）——AI 每轮从开始到定稿的实际运行时长，是「用量统计」AI 工作时长指标的唯一数据源。取消的回合也写（`drainAndPersistCancelledMetadata` 补 `buildResult` 未写的值）；升级时 `MigrateLedgerWallClock` 回填历史行（先取消息 content 的 `metadata.wallMs`，再退化为 `completed_at − created_at`） |
| cost_usd | REAL | | `0` | **单轮增量**费用（美元）。求和即真实总额 |
| stop_reason | TEXT | | `''` | 停止原因 |
| is_error | INTEGER | | `0` | 是否出错 |
| error_message | TEXT | | `''` | 错误信息 |
| cached_read_tokens | INTEGER | | `0` | 缓存读取 token |
| cached_write_tokens | INTEGER | | `0` | 缓存写入 token |
| thought_tokens | INTEGER | | `0` | 思考 token |
| total_tokens | INTEGER | | `0` | 总 token |
| cache_creation_tokens | INTEGER | | `0` | 缓存创建 token |
| cache_hit_tokens | INTEGER | | `0` | 缓存命中 token |
| cache_miss_tokens | INTEGER | | `0` | 缓存未命中 token |
| credit | REAL | | `0` | 积分消耗 |
| usage_by_category | TEXT | | `''` | 上下文分类用量 JSON |
| session_id | TEXT | | `''` | 外部 ACP session id（CLI 代理为空） |
| request_id | TEXT | | `''` | 请求 ID |
| trace_id | TEXT | | `''` | 链路 ID |
| agent_message_id | TEXT | | `''` | 代理消息 ID |
| message_request_id | TEXT | | `''` | 请求级 ID |
| request_model_name | TEXT | | `''` | 请求模型名 |
| response_model_id | TEXT | | `''` | 响应模型 ID |
| finish_reason | TEXT | | `''` | 结束原因 |
| outcome | TEXT | | `''` | 结果 |
| agent_phase | TEXT | | `''` | 代理阶段 |
| project_id | INTEGER | | `0` | 冗余：项目 id（会话删除后统计仍可用） |
| backend | TEXT | | `''` | 冗余：智能体运行框架名称 |
| agent_id | TEXT | | `''` | 冗余：代理 ID（agent 维度兜底） |
| clawbench_session_id | TEXT | | `''` | 冗余：ClawBench 会话 ID |
| cost_session_total | REAL | | `0` | **原始累计值**：agent 自报的会话累计成本（ACP `usage_update.cost` 语义就是运行总计）。留它是为了下一轮（即使跨重启）能对它做差 |
| cost_cumulative | INTEGER | | `0` | 本行的 `cost_session_total` 是否为累计口径（1=是，用于差分的基准行识别） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 记录时间 |

索引：`idx_chat_metadata_created(created_at)`、`idx_chat_metadata_model(model)`、`idx_chat_metadata_project_created(project_id, created_at)`

### chat_tool_calls（工具调用）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| message_id | INTEGER | NOT NULL, FK → chat_history.id (CASCADE) | — | 所属消息 |
| session_id | TEXT | NOT NULL | — | 会话 id（逻辑关联，无 DB 外键） |
| tool_id | TEXT | NOT NULL | — | 工具调用 ID |
| name | TEXT | NOT NULL | — | 工具名称 |
| input | TEXT | NOT NULL | `'{}'` | 输入 JSON |
| output | TEXT | NOT NULL | `''` | 输出文本 |
| status | TEXT | NOT NULL | `''` | 调用状态 |
| done | INTEGER | NOT NULL | `0` | 完成标记 |
| summary | TEXT | NOT NULL | `''` | 工具结果摘要 |
| duration_ms | INTEGER | NOT NULL | `0` | 工具耗时（毫秒） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

UNIQUE：`(tool_id, message_id)`
索引：`idx_tool_calls_message(message_id)`、`idx_tool_calls_session(session_id, created_at DESC)`

### chat_thinking（思考过程）

正文与思考分表存放：`chat_history.content` 只留正文，思考正文按 `(think_id, seq)` 分片落这里。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| message_id | INTEGER | NOT NULL, FK → chat_history.id (CASCADE) | — | 所属消息 |
| session_id | TEXT | NOT NULL | — | 会话 id |
| think_id | TEXT | NOT NULL | — | 思考块标识（同一块的多片共享） |
| seq | INTEGER | NOT NULL | `0` | 块内分片序号 |
| text | TEXT | NOT NULL | `''` | 思考文本分片 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

UNIQUE：`(think_id, message_id, seq)`
索引：`idx_thinking_message(message_id)`、`idx_thinking_session(session_id, created_at DESC)`

### tts_summaries（TTS 摘要）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| message_id | INTEGER | NOT NULL | — | 逻辑关联 `chat_history.id`（无 DB 外键） |
| tts_summary | TEXT | NOT NULL | — | 适合语音播报的摘要 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

UNIQUE：`(message_id)`

> 本表**不在** `createTables` 的 DDL 里，由 `database.go:1609/1647` 的迁移逻辑显式 `CREATE TABLE`（先建表判定、旧版 `cache_key` 列则重建）。

### scheduled_tasks（任务）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| project_id | INTEGER | NOT NULL | — | 项目 id（逻辑关联 `projects.id`） |
| name | TEXT | NOT NULL | — | 任务名称 |
| cron_expr | TEXT | NOT NULL | — | Cron 调度表达式 |
| agent_id | TEXT | NOT NULL | — | FK → agents.id（逻辑关联，无 DB 外键） |
| prompt | TEXT | NOT NULL | — | 提示词模板 |
| script | TEXT | NOT NULL | `''` | 前置脚本（静默成功即跳过 AI 且不发通知） |
| script_timeout | INTEGER | NOT NULL | `0` | 前置脚本超时（秒），0=用默认 |
| session_id | TEXT | | `''` | 关联会话 |
| status | TEXT | | `'active'` | 状态：active / paused / deleted |
| repeat_mode | TEXT | | `'unlimited'` | 重复模式：unlimited / fixed |
| max_runs | INTEGER | | `0` | 最大执行次数，0=不限 |
| last_run_at | DATETIME | | — | 上次执行时间 |
| next_run_at | DATETIME | | — | 下次调度时间 |
| run_count | INTEGER | | `0` | 累计执行次数 |
| last_read_at | DATETIME | | — | 最后阅读时间 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |
| trigger_mode | TEXT | NOT NULL | `'cron'` | 触发方式：cron / event / email / webhook（大小写敏感，`IsEventTriggered`/`IsEmailTriggered`/`IsWebhookTriggered` 只认小写） |
| event_types | TEXT | NOT NULL | `''` | 事件类型列表（逗号分隔），仅 event 模式使用 |
| mail_account_id | INTEGER | NOT NULL | `0` | 监听的邮箱账号（逻辑关联 `mail_accounts.id`），仅 email 模式使用 |
| mail_folder | TEXT | NOT NULL | `''` | 监听的文件夹 IMAP 路径，空=收件箱 |
| mail_from | TEXT | NOT NULL | `''` | 发件人门控（子串，不区分大小写） |
| mail_subject | TEXT | NOT NULL | `''` | 主题门控（子串） |
| mail_body | TEXT | NOT NULL | `''` | 正文门控（子串） |
| mail_has_attachment | INTEGER | NOT NULL | `0` | 是否要求带附件 |
| webhook_token | TEXT | NOT NULL | `''` | Webhook 触发令牌（`/api/webhook/tasks/{token}` 的凭证），仅 webhook 模式使用 |

索引：`idx_tasks_project(project_id, created_at DESC)`、`idx_tasks_webhook_token(webhook_token) WHERE webhook_token <> ''`（公开 webhook 接口按令牌查任务）

索引：`idx_tasks_project(project_id, created_at DESC)`

### mail_task_triggers（邮件触发的去重台账）

一封匹配的邮件对同一个任务只能触发一次。每次同步都会重新读取最新 100 封邮件头，重启也会再读一遍，所以去重不能靠内存——主键就是全部保证：插入成功即「我抢到了」，冲突即「别人已经触发过」。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| task_id | INTEGER | PRIMARY KEY（复合） | — | 任务 id |
| message_id | INTEGER | PRIMARY KEY（复合） | — | `mail_messages.id` |
| fired_at | INTEGER | NOT NULL | — | 触发时间（unix 秒） |

任务忙时（已有一次执行在跑）会释放这次认领，让下一轮同步重试。

### task_executions（任务执行记录）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| task_id | INTEGER | NOT NULL | — | 所属任务（逻辑关联 `scheduled_tasks.id`，无 DB 外键） |
| session_id | TEXT | NOT NULL | — | 执行会话 |
| trigger_type | TEXT | NOT NULL | `'auto'` | 触发方式：auto / manual |
| status | TEXT | NOT NULL | `'running'` | 状态：running / completed / failed |
| event_url | TEXT | NOT NULL | `''` | 触发事件链接（event 模式） |
| event_summary | TEXT | NOT NULL | `''` | 触发事件摘要 |
| script_exit_code | INTEGER | | — | 前置脚本退出码（NULL=未跑脚本） |
| script_stdout | TEXT | NOT NULL | `''` | 前置脚本 stdout |
| script_stderr | TEXT | NOT NULL | `''` | 前置脚本 stderr |
| script_duration_ms | INTEGER | NOT NULL | `0` | 前置脚本耗时 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| read_at | DATETIME | | — | 阅读时间 |
| script_outcome | TEXT | NOT NULL | `''` | 脚本结论：skipped / failed / … |
| summary | TEXT | | — | 执行摘要 |

索引：`idx_executions_session(session_id)`、`idx_executions_task(task_id, created_at DESC)`

### workflows（工作流定义）

图（节点 + 连线 + 画布坐标）存成一列 JSON：保存是单行更新，运行时快照是拷贝，给节点加字段不需要迁移。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | `wf_` 前缀 |
| project_id | INTEGER | NOT NULL | `0` | 所属项目（逻辑关联 `projects.id`，无 DB 外键） |
| name | TEXT | NOT NULL | — | 流程名 |
| description | TEXT | NOT NULL | `''` | 描述 |
| graph_json | TEXT | NOT NULL | — | `{version, nodes, edges}`；节点/边字段见 `internal/plugin/workflow/types.go` |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | |

索引：`idx_workflows_project(project_id, updated_at DESC)`

### workflow_runs（工作流运行）

一次运行一行。`snapshot_json` 在启动时冻结整张图（之后改流程不影响这次运行）；进度列是冗余，供会话列表直接展示、不必数节点。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | `wfr_` 前缀 |
| workflow_id | TEXT | NOT NULL | — | 所属流程（逻辑关联 `workflows.id`） |
| workflow_name | TEXT | NOT NULL | `''` | 流程名快照 |
| project_id | INTEGER | NOT NULL | `0` | 所属项目 |
| snapshot_json | TEXT | NOT NULL | — | 启动时冻结的图 |
| state_json | TEXT | NOT NULL | `'{}'` | 引擎账本：边计数、边判定、轮次、节点状态、已计数节点、等待/计时锚点，以及 `manual`（待拼进下一轮的人工补充，按节点 id）、`resume`（这个节点的下一次启动是「接回同一次执行」，值是 `answer`（回答了提问）/ `chat`（对交接内容接着聊）/ `restart`（服务重启后继续）） |
| input | TEXT | NOT NULL | `''` | 本次运行的初始输入（节点里 `{{input}}` 的来源）：手动运行在点「运行」时的弹窗里填（随 `POST /api/workflows/{id}/run` 的 `input` 带过去，可留空），定时任务用任务里写的提示词 |
| status | TEXT | NOT NULL | — | running / paused（已暂停，wait_reason 区分 manual / restart / node）/ succeeded / cancelled |
| wait_reason | TEXT | NOT NULL | `''` | 运行 `paused` 的来源（也是「重启后要不要自动续跑」的唯一信号）：`manual` 用户点了暂停 / `restart` 服务重启打断（启动后 `StartRestartResume` 会挑出来自动续跑，受 `chat.auto_continue_enabled` 开关管）/ `node` 某个节点停住等你处理 |
| unattended | INTEGER | NOT NULL | `0` | **运行级「无人值守」模式**：1 = 审批自动通过、节点提问跳过、流转不确认（AI 自主决定下一步）；0 = 交互式（开着「交接前问我」的节点写出交接卡后停在「等你回答」，等用户点「提交到下一步」；没开则自动提交）。定时触发的运行建出来就是 1，手动运行默认 0，执行中可改（只管这一次运行，不写回流程配置）；与流程级的 `graph_json.autoApprove` 是「或」的关系 |
| trigger | TEXT | NOT NULL | `'manual'` | manual / cron / event |
| trigger_ref | TEXT | NOT NULL | `''` | 触发来源：定时任务 id 等 |
| session_id | TEXT | NOT NULL | `''` | 运行会话（`chat_sessions.id`，会话列表里那一行） |
| total_nodes | INTEGER | NOT NULL | `0` | 进度分母（快照节点数） |
| done_nodes | INTEGER | NOT NULL | `0` | 进度分子（成功 + 跳过，只增不减） |
| skipped_nodes | INTEGER | NOT NULL | `0` | 其中跳过的节点数 |
| current_node | TEXT | NOT NULL | `''` | 当前执行/等待的节点名 |
| round | INTEGER | NOT NULL | `0` | 循环轮次 |
| error | TEXT | NOT NULL | `''` | 节点暂停时的原因，**存原因代码**（`timeout` / `no_handoff` / `handoff_parse:bad_attribute`…，常量在 `internal/plugin/workflow/runner.go` 的 `reason*`），界面按当前语言翻译（`web/src/utils/workflowPauseReason.ts`）；带细节的是「代码:细节」 |
| started_at | DATETIME | | CURRENT_TIMESTAMP | |
| finished_at | TEXT | NOT NULL | `''` | 终态时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | |

索引：`idx_wf_runs_workflow(workflow_id, started_at DESC)`、`idx_wf_runs_session(session_id)`、`idx_wf_runs_trigger(trigger_ref, status)`

### workflow_run_nodes（节点执行记录）

一次节点执行一行。`exec_seq` 是写回围栏：超时 / 重试 / 重启续跑替换掉的旧执行，结果晚到时条件 UPDATE 会拦住，不覆盖新结果。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | `wfn_` 前缀 |
| run_id | TEXT | NOT NULL | — | 所属运行（逻辑关联 `workflow_runs.id`） |
| node_id | TEXT | NOT NULL | — | 图里的节点 id |
| node_name | TEXT | NOT NULL | `''` | 节点名快照（改名后也能对上） |
| node_type | TEXT | NOT NULL | `'agent'` | 节点类型，现在只有 agent（脚本节点已删） |
| agent_id | TEXT | NOT NULL | `''` | 执行它的智能体 |
| model | TEXT | NOT NULL | `''` | 模型覆盖 |
| iteration | INTEGER | NOT NULL | `0` | 第几轮（回边激活 +1） |
| exec_seq | INTEGER | NOT NULL | `0` | 同一节点同一轮内的执行序号（写回围栏） |
| status | TEXT | NOT NULL | — | pending / running / paused / succeeded / skipped |
| session_id | TEXT | NOT NULL | `''` | 节点会话（隐藏的 `chat_sessions` 行）。**一次执行一条**：只有「回答提问后续跑」「不点交接卡、在会话里接着聊」「暂停 / 服务重启后继续」这三种同一次执行的延续沿用上一条，首次与循环回边新开一条并重拼完整任务书。这条会话**承载它自己那次执行的全部消息**（一条普通会话，有自己的 `chat_history` 行）；`message_id` 记的是这次执行那条助手消息的 id。运行会话只放跨节点的东西（系统行、运行级提问），总览读的是跨会话聚合；交接卡与提问卡是模型写在回复里的 `card` 块，随这条节点会话的消息落库 |
| message_id | INTEGER | NOT NULL | `0` | 这次执行在运行会话里写下的助手消息 id |
| input_prompt | TEXT | NOT NULL | `''` | 替换变量后的提示词 |
| output | TEXT | NOT NULL | `''` | 节点产出 = **交接卡里的交接内容**（下游 `{{prev}}` / `{{step:id}}` 取它） |
| error | TEXT | NOT NULL | `''` | 节点暂停时的原因，**存原因代码**（`timeout` / `no_handoff` / `handoff_parse:bad_attribute`…，常量在 `internal/plugin/workflow/runner.go` 的 `reason*`），界面按当前语言翻译（`web/src/utils/workflowPauseReason.ts`）；带细节的是「代码:细节」 |
| started_at | DATETIME | NOT NULL | `''` | |
| finished_at | DATETIME | NOT NULL | `''` | |

索引：`idx_wf_run_nodes_run(run_id, node_id, iteration)`、`idx_wf_run_nodes_session(session_id)`

### agents（专家）

一个专家只保留**人设与偏好**：它跑在哪个智能体运行框架（`harness_id`）由一列表达，模型列表 / ACP 命令 / 能力位都在那一行（见 `harnesses`）。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | Agent 标识符 |
| name | TEXT | NOT NULL | — | 显示名称 |
| specialty | TEXT | NOT NULL | `''` | 专长描述 |
| harness_id | TEXT | NOT NULL | `''` | 该专家跑的智能体运行框架（`harnesses.id`）。模型、ACP 命令、能力位都由这一行派生 |
| thinking_effort | TEXT | NOT NULL | `''` | 默认思考力度 |
| preferred_mode | TEXT | NOT NULL | `''` | 首选模式 |
| preferred_model | TEXT | NOT NULL | `''` | 首选模型 |
| preferred_thinking_effort | TEXT | NOT NULL | `''` | 首选思考力度 |
| preferred_config_options | TEXT | NOT NULL | `'{}'` | 每模型对「高级」选项的默认取值 JSON（issue #746） |
| custom_system_prompt | TEXT | NOT NULL | `''` | 用户自定义提示词 |
| avatar | TEXT | NOT NULL | `''` | 用户头像：DiceBear SVG 原文或上传图片的 `data:image/...` URI（空＝用内置图标）；写入前经 `internal/avatar.Validate` 校验 |
| avatar_style | TEXT | NOT NULL | `''` | 生成头像所用的 DiceBear 风格 id（上传图片/旧头像为空）；供选择器重新打开同一格 |
| avatar_seed | TEXT | NOT NULL | `''` | 生成头像所用的种子（上传图片/旧头像为空） |
| sort_order | INTEGER | NOT NULL | `0` | 排序顺序 |
| auto_approve | INTEGER | NOT NULL | `0` | 自动批准 |
| disabled | INTEGER | NOT NULL | `0` | 已禁用：从所有**新建**入口（新建会话/任务/群成员）隐藏，服务端兜底拒绝；已有会话/任务不受影响 |
| project_id | INTEGER | | `NULL` | 项目作用域：`NULL`=全局可见；值=仅在该 `projects.id` 项目可见（设置列表 + 所有新建入口）。只拦新建，不追溯已有会话/任务 |
| provider_id | INTEGER | | `NULL` | 绑定的模型提供商（`providers.id`）。凭据留在专家这一侧 |
| mcp_servers | TEXT | NOT NULL | `'{}'` | 每 agent 的 MCP 勾选清单（`model.MCPServerPolicy`，`{picked, unpicked}`）。**只存清单不存定义**——定义在 `config.yaml` 的 `mcp.servers`，密钥只存一处。两边都没写的服务按默认表勾上（旧的 `mode`/`names`/`builtinDisabled` 形状已删除，不再读取） |
| tool_policy | TEXT | NOT NULL | `'{"allow":[]}'` | 内置专家的工具授权（`model.ToolPolicy`）；空＝不给工具 |
| tool_policy_custom | INTEGER | NOT NULL | `0` | 1 = 用户改过三项工具授权，应用同步不得覆盖 |
| skill_allow | TEXT | NOT NULL | `'[]'` | 每 agent 显式勾上的技能名（canonical）；与 `skill_unpicked` 一起决定注入 |
| skill_unpicked | TEXT | NOT NULL | `'[]'` | 每 agent 显式取消的技能名；两边都没写的按来源默认表 |
| kb_collections | TEXT | NOT NULL | `'{"picked":[],"unpicked":[]}'` | 每 agent 的知识库勾选清单（`model.KBCollectionPolicy`，条目是知识库编号）。两边都没写按默认表**勾上**（所以新建的库自动对所有专家生效）。**它同时是权限**：经 MCP 工具访问知识库时按这份清单拦（见 `docs/spec/features/knowledge-base.md` 的「按专家绑定」）；浏览器请求不带身份，不受限制 |
| skip_project_context | INTEGER | NOT NULL | `0` | 1 = 不注入 AGENTS.md / CLAUDE.md（仅内置专家） |
| delegation_models | TEXT | NOT NULL | `'[]'` | 内置专家的委派模型清单（`model.DelegationModel`，元素 `{model, prompt, thinkingEffort}`）：`model` 为带提供商范围的模型 id，`prompt` 是「什么情况下用它」的条件，`thinkingEffort` 可选（auto/low/medium/high）；只有模型与条件都填的条目生效，主模型在 `task` 里按条件选模型，只作用于子任务 |
| source_app | TEXT | NOT NULL | `''` | 由哪个已安装应用物化而来；空＝普通专家 |
| source_key | TEXT | NOT NULL | `''` | 应用清单里的专家 id |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

索引：`idx_agents_harness(harness_id)`、`idx_agents_sort(sort_order)`、`idx_agents_source(source_app, source_key)`（部分唯一）

### harnesses（智能体运行框架）

一个 **智能体运行框架** 是这台机器上可运行的一套 AI：厂商、ACP 启动命令、上次扫描是否找到它的 CLI，以及 ACP 握手答出来的能力快照与工具预算。

两种来源：扫描按 PATH 探测，**一个厂商一行**（id 就是厂商 id）；手动添加的是自己写启动命令的那种（id 为 `custom-acp-<8hex>`，`vendor = custom-acp`）。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | 智能体运行框架标识（扫出来的＝厂商 id，手动添加的＝`custom-acp-<8hex>`） |
| vendor | TEXT | NOT NULL | — | 厂商（`BackendSpec.Backend`，如 `claude`、`custom-acp`） |
| name | TEXT | NOT NULL | — | 显示名 |
| acp_command | TEXT | NOT NULL | `''` | ACP 启动命令（能力来自厂商 spec，自建智能体运行框架由用户填） |
| detected | INTEGER | NOT NULL | `0` | 上次扫描是否在这台机器上找到该厂商的 CLI |
| models | TEXT | NOT NULL | `'[]'` | 模型列表 JSON（自动发现或 ACP 上报） |
| models_auto_detected | INTEGER | NOT NULL | `0` | 1 = 模型列表由自动发现管理 |
| thinking_effort_levels | TEXT | NOT NULL | `'[]'` | 可选思考力度等级 JSON |
| acp_available_modes | TEXT | NOT NULL | `'[]'` | ACP 可用模式 JSON |
| acp_thinking_efforts_by_model | TEXT | NOT NULL | `'{}'` | 每模型思考力度等级 JSON（issue #637） |
| acp_available_commands | TEXT | NOT NULL | `'[]'` | ACP 可用命令 JSON |
| acp_available_models | TEXT | NOT NULL | `'[]'` | ACP 上报的模型列表 JSON（重启后仍可见） |
| acp_initialized | INTEGER | NOT NULL | `0` | 1 = 已答过一次能力探针（`session/new` 成功），无论是否返回模型 |
| acp_config_options | TEXT | NOT NULL | `''` | ACP 配置选项 |
| acp_extra_config_options | TEXT | NOT NULL | `'{}'` | 每模型通用选项清单 JSON（issue #746） |
| acp_mcp_http | INTEGER | NOT NULL | `0` | 支持 ACP MCP over HTTP |
| acp_mcp_sse | INTEGER | NOT NULL | `0` | 支持 ACP MCP over SSE |
| acp_load_session | INTEGER | NOT NULL | `0` | 支持加载会话 |
| acp_list_sessions | INTEGER | NOT NULL | `0` | 支持列出会话 |
| acp_delete_session_probed | INTEGER | NOT NULL | `0` | `session/delete` 探针拿到过回答（issue #707） |
| acp_delete_session_confirmed | INTEGER | NOT NULL | `0` | `session/delete` 确实可用（即使未声明） |
| acp_fork_session_probed | INTEGER | NOT NULL | `0` | `session/fork` 探针拿到过回答 |
| acp_fork_session_confirmed | INTEGER | NOT NULL | `0` | `session/fork` 确实可用（即使未声明） |
| tool_budgets | TEXT | NOT NULL | `'{}'` | 每轮工具预算 JSON（`model.ToolBudgets`：maxRounds / maxToolCalls / maxSubagents / maxParallelSubagents / bashTimeoutSec；同一框架下所有专家共用） |
| base_prompt | TEXT | NOT NULL | `''` | 内置智能体基础提示词的覆盖（写死那段 `builtinRulesTemplate`）；`''` = 用内置默认。同一框架下所有内置专家共用，运行时重算系统提示词 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

索引：`idx_harnesses_vendor(vendor)`

`name` 在应用层保证唯一（设置列表与专家的「跑在哪个智能体运行框架」都只显示名字，重名就分不清）。改 `acp_command` 时该行的能力快照（`models`、`acp_*`、`acp_initialized`）会被清空：旧程序答出来的东西描述的是已经不在的命令。列表按 `id` 排序（没有 `sort_order` 列——框架列表不支持拖拽排序；曾在的 `sort_order` 列由 `dropRetiredColumns` 在老库上删除）。

**新建的框架自带一个默认专家**：扫描插入框架行（`syncOrInsertHarness`）或手动添加（`POST /api/harnesses`）时调用 `model.CreateDefaultAgentForHarness` 建一个 agent（名字取框架名，与现有专家重名或被用户昵称占用时加 ` 2`、` 3`… 后缀，`sort_order` 排在专家列表末尾）。内置厂商（`BackendSpec.Builtin`）不另建——它自己的 `builtin` 专家由 `ensureBuiltinAgents` 确保。只有「新建框架」这一刻才建：已存在的框架如果用户删掉了默认专家，不会被补回。

### projects（项目注册表）

项目目录到稳定整数 id 的唯一映射。所有项目作用域表存 `project_id` 而非路径，改名/移动目录只需对本表一条 UPDATE。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 项目身份（`0` 是保留哨兵＝全局标签/无法归属的分享，**不是本表的行**） |
| path | TEXT | UNIQUE NOT NULL | — | 规范化后的绝对项目目录（解析软链 + 清理） |
| forge_bind_opt_out | INTEGER | NOT NULL | `0` | 是否跳过 forge 绑定提示（由原 `project_meta` 并入） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 首次登记时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 最后更新时间 |

> 本表**不被他表声明外键**：哨兵 `project_id=0` 需要可表示，真实 FK 会要求一行合成的 id=0 项目行。`path` 规范化 + `UNIQUE(path)` 让同一目录的两种写法折叠为一行。

### recent_projects（最近项目）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| project_id | INTEGER | UNIQUE NOT NULL | — | 指向 `projects.id`（逻辑关联，无 DB 外键） |
| accessed_at | DATETIME | | CURRENT_TIMESTAMP | 最后访问时间 |
| is_default | INTEGER | NOT NULL | `0` | 是否为默认项目 |

### queued_messages（排队消息）

排队消息的**唯一存放处**：只有出队时才写进 `chat_history`，因此 `chat_history.id` 的顺序恒等于对话顺序。`queue_store.go` 的 claim 在同一事务里 DELETE 本表行 + INSERT 历史行。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 目标会话 |
| project_id | INTEGER | NOT NULL | — | 项目 id |
| backend | TEXT | NOT NULL | `''` | 入队时的后端 |
| queue_id | TEXT | NOT NULL | — | 队列条目标识（前端乐观 UI 与 drain 回执靠它对账） |
| content | TEXT | NOT NULL | — | 消息正文 |
| files | TEXT | | — | 附件 JSON |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 入队时间 |

索引：`idx_queued_session(session_id, id)`、`idx_queued_identity UNIQUE(session_id, queue_id)`

### scheduled_messages（定时消息）

「到点再发」的用户消息。与 `queued_messages` 是两回事：排队消息表示「会话正忙，空下来就发」，而本表的条目等自己的 `send_at`；到点后由后台 worker 交给普通发送入口（`EnqueueAndMaybeStart`），此时才可能进入 `queued_messages`。分开存的原因正是保住排队的核心保证——若一条消息在队列里等六小时才落 `chat_history`，它的 id 会晚于之后的对话，顺序保证就破了。

生命周期：`pending` → `sending`（worker 已认领，不返回给客户端）→ `sent` / `failed`；`pending` 也可 → `cancelled`。取消与投递的竞争用条件更新裁决（`WHERE status='pending'`），谁先改到行谁赢。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 目标会话（到点发进这里） |
| project_id | INTEGER | NOT NULL | — | 项目 id（会话移动时同步更新） |
| backend | TEXT | NOT NULL | `''` | 创建时的后端 |
| content | TEXT | NOT NULL | — | 消息正文 |
| files | TEXT | | — | 附件 JSON（`FileEntry` 数组，到点原样投递） |
| send_at | INTEGER | NOT NULL | — | 计划发送时间（Unix 秒） |
| status | TEXT | NOT NULL | `'pending'` | `pending` / `sending` / `sent` / `cancelled` / `failed` |
| error | TEXT | NOT NULL | `''` | 原因码：`cancelled_by_user` / `session_missing` / `session_archived` / `session_deleted` / `expired` / `deliver_failed` |
| created_at | INTEGER | NOT NULL | `0` | 创建时间（Unix 秒） |
| sent_at | INTEGER | NOT NULL | `0` | 投递成功时间（Unix 秒），未成功为 0 |

索引：`idx_scheduled_due(status, send_at)`、`idx_scheduled_session(session_id, status, send_at)`

投递规则：会话被归档/删除时取消（不投递到不存在的会话）；比计划时间晚超过 6 小时的条目直接取消（`expired`），避免服务长时间停机后把一批「谷时」消息在峰时补发。附件在 `pending` 期间计入上传清理的引用，取消后释放。

### chat_recommendations（推荐回复）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 会话 id |
| project_id | INTEGER | NOT NULL | `0` | 项目 id |
| message_id | INTEGER | NOT NULL | `0` | 建议所针对的助手消息 |
| recommendation | TEXT | NOT NULL | — | 推荐文本 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_chat_rec_session(session_id, id)`

### btw_questions（`/btw` 旁路问答）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 提问所在的会话 |
| project_id | INTEGER | NOT NULL | `0` | 项目 id |
| anchor_message_id | INTEGER | NOT NULL | `0` | 挂在哪条消息上（0=会话级） |
| question | TEXT | NOT NULL | — | 问题 |
| answer | TEXT | NOT NULL | `''` | 回答 |
| model | TEXT | NOT NULL | `''` | 使用的模型 |
| error | TEXT | NOT NULL | `''` | 失败原因 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_btw_questions_session(session_id, anchor_message_id, id)`

### self_improve_sessions（自我提升整理台账）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| session_id | TEXT | PRIMARY KEY | — | 被整理的会话 |
| project_id | INTEGER | NOT NULL | `0` | 项目 id |
| proposed | INTEGER | NOT NULL | `0` | 这一趟为这个会话提出几条（记忆 + 技能） |
| last_message_id | INTEGER | NOT NULL | `0` | 喂给模型的最高 chat_history id；之后有新消息还能再被挑中 |
| ok | INTEGER | NOT NULL | `1` | `0` 表示这一趟失败，下次重试 |
| error | TEXT | NOT NULL | `''` | 失败原因 |
| improved_at | DATETIME | | CURRENT_TIMESTAMP | 整理时间 |

索引：`idx_self_improve_sessions_at(improved_at)`

### session_tags（会话标签）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| name | TEXT | NOT NULL | — | 标签名 |
| scope | TEXT | NOT NULL | `'project'` | 作用域 |
| project_id | INTEGER | NOT NULL | `0` | 项目 id |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

UNIQUE：`(name, project_id)`
索引：`idx_session_tags_project(project_id, name)`

### session_tag_links（会话↔标签）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| session_id | TEXT | NOT NULL | — | 会话 id |
| tag_id | INTEGER | NOT NULL, FK → session_tags.id (CASCADE) | — | 标签 id |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

UNIQUE：`(session_id, tag_id)`
索引：`idx_session_tag_links_session(session_id)`、`idx_session_tag_links_tag(tag_id)`

### file_shares（文件分享）

不透明 token → 绝对路径的能力型凭证：公开端点凭 token 读，删行即刻吊销。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | PRIMARY KEY | — | 32 hex（128 bit）随机 token |
| path | TEXT | NOT NULL | — | 分享的文件绝对路径 |
| name | TEXT | NOT NULL | — | 展示文件名 |
| root | TEXT | NOT NULL | `''` | 创建时解析的**目录边界**（安全边界，是冻结的 PATH 而非 id） |
| project_id | INTEGER | NOT NULL | `0` | 从哪个项目分享出去（管理列表按此过滤；老行无法归属时为 0） |
| expires_at | DATETIME | | — | 过期时间；NULL = 永不过期（老库由 ALTER 补列） |
| password_hash | TEXT | NOT NULL | `''` | 可选访问密码的 bcrypt 哈希；空串 = 不需要密码 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_file_shares_path(path)`、`idx_file_shares_project(project_id)`

### session_shares（会话分享）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | PRIMARY KEY | — | 分享 token（即凭证） |
| session_id | TEXT | NOT NULL | — | 被分享的会话 |
| message_ids | TEXT | NOT NULL | `'[]'` | **选中消息 id 的 JSON 数组**（已解析、去重、按时间排序；空数组非法——绝不存 `[]` 表示"全部"）。正文不落库，每次公开访问时实时装配 |
| expires_at | DATETIME | | — | 过期时间；NULL = 永不过期（老库由 ALTER 补列） |
| password_hash | TEXT | NOT NULL | `''` | 可选访问密码的 bcrypt 哈希；空串 = 不需要密码 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间（也是装配结果的 `createdAt`，供 ETag 字节稳定） |

索引：`idx_session_shares_session(session_id)`，**UNIQUE**——一个会话至多一条分享（再次分享是旋转），并防止并发创建留下两个 token 其中一个永远撤不掉。

标题、后端、消息数**不在表里**：管理列表从 `chat_sessions` JOIN 实时取，消息数由 `len(message_ids)` 算出，因此改名会同步反映。

### share_views（分享链接访问记录）

分享链接（文件 / 会话 / 会议）的公开访问台账，一行 = 一次访问。按链接记，不存正文；同一访客短时间内的重复访问就地刷新 `viewed_at`，超出保留期的行由写入时的清理语句删掉。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 插入顺序 |
| token | TEXT | NOT NULL | — | 分享 token（链接本身是凭证，故不设外键） |
| kind | TEXT | NOT NULL | — | `file` / `session` / `meeting` |
| ip | TEXT | NOT NULL | `''` | 访问者 IP（取不到时为空串） |
| user_agent | TEXT | NOT NULL | `''` | 访问者的 User-Agent |
| viewed_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 最近一次访问时间 |

索引：`idx_share_views_token(token, kind, viewed_at)`。

### live_notes_segments（直播共享 AI 听记的分段转写）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 插入顺序（也是增量游标；说话顺序看 `started_at`） |
| token | TEXT | NOT NULL | — | 分享 token（房间唯一标识；房间在内存里，故无外键） |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目，用于鉴权（房间已销毁时） |
| channel | TEXT | NOT NULL | — | `system` / `mic` / `viewer:<id>`——**信道即说话人** |
| speaker | TEXT | NOT NULL | `''` | 发布端写入的展示标签（已本地化，也用于喂给纪要模型） |
| started_at | INTEGER | NOT NULL | 0 | 该段音频起点（Unix 毫秒，发布端单一时钟，跨信道可比） |
| duration_ms | INTEGER | NOT NULL | 0 | 段长 |
| text | TEXT | NOT NULL | — | 转写文本（静音段不落库） |

索引：`idx_live_note_segments_token(token, started_at)`。**永久保留**：随会议记录一起删除（删除记录或删除项目时）。

### live_notes（会议记录 + 纪要内容）

**一条 = 一场会议**，身份是 token。发布端连上信令时创建，断开时收尾；与「有没有录到东西」无关——没开听记、全程静音的会议同样有一行。**永久保留**，删除记录（或删除项目）是唯一的删除路径。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | PRIMARY KEY | — | 会议 token（房间在内存里，故无外键） |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目 |
| title | TEXT | NOT NULL | `''` | 会议标题 |
| minutes | TEXT | NOT NULL | `''` | 生成的 Markdown 纪要（**内容**；任务状态在 `live_notes_artifacts`） |
| revised | TEXT | NOT NULL | `''` | 校对版转写（结合项目上下文修正听写错误与专有名词） |
| started_at | INTEGER | NOT NULL | 0 | 会议开始（Unix 毫秒，**服务端时钟**） |
| ended_at | INTEGER | NOT NULL | 0 | 会议结束；0 表示还在进行 |
| dir_name | TEXT | NOT NULL | `''` | 会议目录**名**（不是路径）；空表示还没有产物 |
| hidden | INTEGER | NOT NULL | 0 | 1 = 升级清理时判定为「上一版遗留、无法归属」的记录，列表与单条查询都不再返回；行与转写片段保留，不物理删除 |
| diarize_enabled | INTEGER | NOT NULL | 0 | 1 = 会后把每条音轨按说话人拆开并回填 `live_notes_segments.speaker`；创建会议时写入，详情页可切换 |
| share_enabled | INTEGER | NOT NULL | 0 | 1 = 用户显式允许「会议结束后链接仍然可看」（默认关：链接开会就发，不关就永久公开） |
| share_expires_at | DATETIME | | — | 会议链接的过期时间；NULL = 不过期 |
| share_expiry_explicit | INTEGER | NOT NULL | 0 | 1 = 过期时间由用户逐条指定，后续发布不拿全局默认值覆盖它 |
| share_password_hash | TEXT | NOT NULL | `''` | 会议链接的可选访问密码（bcrypt）；空串 = 不需要密码 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | |

索引：`idx_live_notes_updated(updated_at)`、`idx_live_notes_project_started(project_id, started_at)`。

### live_notes_diarization（会议分人结果）

每条音轨一行，保存模型原始分段结果。重跑分人时直接复用，不必重新跑模型；`base_speaker` 是拆分前的信道标签，避免重跑把「张三 2」再叠成「张三 2 2」。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | NOT NULL | — | 会议 token |
| channel | TEXT | NOT NULL | — | 音轨（`system` / `mic` / `viewer:<id>` / `mix`） |
| result | TEXT | NOT NULL | — | 模型结果 JSON（每段 start/end/speaker） |
| speakers | INTEGER | NOT NULL | 0 | 识别出的说话人数 |
| base_speaker | TEXT | NOT NULL | `''` | 拆分前的信道标签 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

主键：`PRIMARY KEY(token, channel)`。随会议记录一起删除。

### voiceprint_samples（本机声纹样本）

只保存声纹向量，不保存原始录音。`is_self = 1` 表示用户本人录入的样本，`slot` 是朗读段落编号（1–3）。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 服务端顺序 |
| name | TEXT | NOT NULL | `''` | 展示名（当前只用于本人样本） |
| is_self | INTEGER | NOT NULL | 0 | 1 = 本人样本 |
| slot | INTEGER | NOT NULL | 0 | 朗读段落编号 |
| vector | BLOB | NOT NULL | — | 192 维 float32 小端向量 |
| duration_ms | INTEGER | NOT NULL | 0 | 录音时长 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

唯一索引：`idx_voiceprint_self_slot(is_self, slot)`。

### voiceprint_settings（声纹设置）

单行表（`id = 1`），只保存灵敏度；是否启用分人由会议自己的开关决定，没有全局开关。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY CHECK (id = 1) | — | 固定 1 |
| sensitivity | TEXT | NOT NULL | `'standard'` | `strict` / `standard` / `loose`，只影响本人匹配阈值 |

### live_notes_files（会议期间打开的文件区间）

发布端按「打开 / 关闭」两帧上报，同一 `(token, owner, path, opened_at)` 唯一，重复上报不会产生重复行。会议结束与项目删除都会清理。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 服务端顺序 |
| token | TEXT | NOT NULL | — | 会议 token |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目 |
| owner | TEXT | NOT NULL | `'host'` | 打开者：`host` 或 viewer id |
| owner_name | TEXT | NOT NULL | `''` | 打开者称谓（归档时渲染用） |
| path | TEXT | NOT NULL | — | 文件路径（可为项目外绝对路径） |
| opened_at | INTEGER | NOT NULL | — | 打开时刻（Unix 毫秒，服务端时钟） |
| closed_at | INTEGER | NOT NULL | 0 | 关闭时刻；0 表示会中一直开着 |
| source | TEXT | NOT NULL | `''` | 来源（工具 / 用户点开等） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

UNIQUE：`UNIQUE(token, owner, path, opened_at)`。

### live_notes_screen（会议期间屏幕共享人区间）

记录「谁在哪段时间共享着屏幕」，用于归档时在转写里插入画面归属。会议结束与项目删除都会清理。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 服务端顺序 |
| token | TEXT | NOT NULL | — | 会议 token |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目 |
| sharer | TEXT | NOT NULL | — | 共享者 id |
| sharer_name | TEXT | NOT NULL | `''` | 共享者称谓 |
| started_at | INTEGER | NOT NULL | — | 开始共享（Unix 毫秒） |
| ended_at | INTEGER | NOT NULL | 0 | 结束共享；0 表示仍在共享 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

### live_notes_shots（会议关键画面）

会中由发布端（或手动入口）截取的关键画面，按 `client_shot_id` 幂等写入；`at_ms` 是相对会议时间轴的位置，用于在纪要/转写里定位。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 服务端顺序 |
| token | TEXT | NOT NULL | — | 会议 token |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目 |
| client_shot_id | TEXT | NOT NULL | — | 客户端画面 id（幂等键），`UNIQUE(token, client_shot_id)` |
| at_ms | INTEGER | NOT NULL | — | 画面时刻（相对会议起点的毫秒） |
| reason | TEXT | NOT NULL | — | 触发原因（自动线索 / 手动） |
| ref | TEXT | NOT NULL | `''` | 关联的转写行或线索标识 |
| file_name | TEXT | NOT NULL | — | 会议目录内的文件名 |
| width | INTEGER | NOT NULL | 0 | 像素宽 |
| height | INTEGER | NOT NULL | 0 | 像素高 |
| bytes | INTEGER | NOT NULL | 0 | 文件字节数 |
| hash | TEXT | NOT NULL | `''` | 内容哈希（去重用） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

索引：`idx_live_note_shots_token(token, at_ms)`。

### live_sfu_config（会议媒体转发配置，单行）

整个安装一份：一个转发地址 + 一对凭据，所有选择媒体转发的会议共用。`id` 恒为 1（`CHECK (id = 1)`）就是「单行」的保证——没有第二行可言。密钥只写不读：接口只回 `hasSecret`，从不回显。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY, CHECK (id = 1) | — | 固定 1，单行表 |
| url | TEXT | NOT NULL | `''` | 浏览器连接地址（ws:// 或 wss://） |
| api_key | TEXT | NOT NULL | `''` | LiveKit API Key |
| api_secret | TEXT | NOT NULL | `''` | LiveKit API Secret（只写不读） |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | |

### live_notes_chat（会议聊天，永久）

发布端是唯一写入点（观众的消息经它中转，它自己的消息也走同一条路径）。`client_msg_id` 是幂等键：重试不会产生重复行。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | 服务端顺序（读取与排序依据；客户端时钟可能偏） |
| token | TEXT | NOT NULL | — | 会议 token |
| project_id | INTEGER | NOT NULL | 0 | 发布端项目 |
| client_msg_id | TEXT | NOT NULL | — | 客户端消息 id（聊天帧自带），`UNIQUE(token, client_msg_id)` |
| speaker | TEXT | NOT NULL | `''` | 服务端认定的称谓（发布端用 viewerId → 称谓覆盖自报值） |
| viewer_id | TEXT | NOT NULL | `''` | 观众 id；发布端自己发的为空 |
| text | TEXT | NOT NULL | — | 单条 ≤ 2000 字 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | |

索引：`idx_live_note_chat_token(token, id)`。永久保留；会议结束时另存一份 `chat.md` 到会议目录。

### live_notes_artifacts（会议产物的生成状态）

每个会议 × 产物一行，两条轴：内容轴（`content_at` 只在内容**变化**时推进，驱动「基于旧版」）与任务轴（`job_status`/`job_at`，驱动「生成中」与 10 分钟中断判定）。`pending_asr_at` 仅 transcript 使用：识别完成、VTT 尚未写成功，重试只渲染不重识别。删除会议与项目删除都会清理。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | NOT NULL | — | 会议 token |
| kind | TEXT | NOT NULL | — | transcript / revised / minutes |
| job_status | TEXT | NOT NULL | `'idle'` | idle / queued / running / failed |
| error_code | TEXT | NOT NULL | `''` | interrupted / no_source / model / stt / audio / io / timeout / unknown |
| error | TEXT | NOT NULL | `''` | 原始错误详情 |
| detail | TEXT | NOT NULL | `''` | 进度短句（3/8、12/90、汇总中） |
| content_at | INTEGER | NOT NULL | 0 | 内容最后一次变化（Unix 毫秒） |
| job_at | INTEGER | NOT NULL | 0 | 心跳 / 状态变化（Unix 毫秒） |
| started_at | INTEGER | NOT NULL | 0 | 本次尝试开始（Unix 毫秒） |
| pending_asr_at | INTEGER | NOT NULL | 0 | 识别完成、待渲染（仅 transcript） |

主键：`PRIMARY KEY(token, kind)`。

### live_notes_audio（合并声道文件的绝对原点）

合并后的 `audio/<channel>.webm` 从 0ms 开始，但 0ms 对应的绝对时间只有合并那一刻知道（开头的静音片不会产生 `live_notes_segments` 行）。重新识别用它把新分段放回时间线。删除会议与项目删除都会清理。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| token | TEXT | NOT NULL | — | 会议 token |
| channel | TEXT | NOT NULL | — | 原声道（`viewer:2`），不是文件名 slug |
| file | TEXT | NOT NULL | — | `audio/` 下的文件名 |
| base_at | INTEGER | NOT NULL | 0 | 文件 0ms 对应的绝对时间（Unix 毫秒） |
| duration_ms | INTEGER | NOT NULL | 0 | 文件时长 |

主键：`PRIMARY KEY(token, channel)`。

### project_forges（项目↔代码托管绑定）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| project_id | INTEGER | NOT NULL | — | 项目 id |
| platform | TEXT | NOT NULL | — | github / gitlab |
| host | TEXT | NOT NULL | — | 实例 host（含自建） |
| scheme | TEXT | NOT NULL | `''` | http / https（与 host 分开存） |
| owner | TEXT | NOT NULL | — | 仓库 owner |
| repo | TEXT | NOT NULL | — | 仓库名 |
| source | TEXT | NOT NULL | `'auto'` | auto（从 remote 推导）/ manual（用户绑定） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

UNIQUE：`idx_project_forges_path(project_id)`、索引 `idx_project_forges_repo(platform, host, owner, repo)`

### forge_items（forge 条目快照）

轮询时用于与上一轮比较从而推导事件。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| platform | TEXT | NOT NULL, PK | — | github / gitlab |
| host | TEXT | NOT NULL, PK | — | 实例 host |
| owner | TEXT | NOT NULL, PK | — | |
| repo | TEXT | NOT NULL, PK | — | |
| item_type | TEXT | NOT NULL, PK | — | issue / pr |
| number | INTEGER | NOT NULL, PK | — | 条目编号 |
| state | TEXT | NOT NULL | — | open / closed / merged |
| merged | INTEGER | NOT NULL | `0` | 是否已合并 |
| last_comment_id | INTEGER | NOT NULL | `0` | 已见的最大评论 id |
| last_comment_updated_at | DATETIME | | — | 已见的最新评论更新时间 |
| comments_baselined | INTEGER | NOT NULL | `0` | 评论基线是否已建立（首次同步不派发历史评论） |
| item_updated_at | DATETIME | | — | 条目自身更新时间 |
| seen_at | DATETIME | | CURRENT_TIMESTAMP | 最近一次见到的时间 |

主键：`(platform, host, owner, repo, item_type, number)`
索引：`idx_forge_items_repo(platform, host, owner, repo)`

### forge_events（forge 事件）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| platform | TEXT | NOT NULL | — | |
| host | TEXT | NOT NULL | — | |
| owner | TEXT | NOT NULL | — | |
| repo | TEXT | NOT NULL | — | |
| item_type | TEXT | NOT NULL | — | |
| number | INTEGER | NOT NULL | — | 条目编号 |
| item_key | TEXT | NOT NULL | `''` | 条目复合键（`platform:host:owner:repo:type:number` 形式） |
| event_type | TEXT | NOT NULL | — | 事件类型（opened / commented / merged / …） |
| dedupe_key | TEXT | NOT NULL | — | 去重键（UNIQUE） |
| payload | TEXT | NOT NULL | `''` | 事件载荷 JSON |
| read_at | DATETIME | | — | 阅读时间（NULL=未读） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_forge_events_dedupe UNIQUE(dedupe_key)`、`idx_forge_events_item(platform, host, owner, repo, item_key, read_at)`、`idx_forge_events_repo(platform, host, owner, repo, id)`、`idx_forge_events_unread(read_at)`

### forge_pipeline_runs（CI 运行台账）

每行表示「该 run 已处理、绝不再派发」，同时充当基线（首次同步不派发历史 run）与去重。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| platform | TEXT | NOT NULL, PK | — | |
| host | TEXT | NOT NULL, PK | — | |
| owner | TEXT | NOT NULL, PK | — | |
| repo | TEXT | NOT NULL, PK | — | |
| run_id | INTEGER | NOT NULL, PK | — | CI run id |
| seen_at | DATETIME | | CURRENT_TIMESTAMP | 记录时间 |

主键：`(platform, host, owner, repo, run_id)`
索引：`idx_forge_pipeline_runs_seen(platform, host, owner, repo, seen_at)`

### forge_sync_state（forge 同步水位）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| platform | TEXT | NOT NULL, PK | — | |
| host | TEXT | NOT NULL, PK | — | |
| owner | TEXT | NOT NULL, PK | — | |
| repo | TEXT | NOT NULL, PK | — | |
| issue_watermark | DATETIME | | — | issue 同步水位 |
| pr_watermark | DATETIME | | — | PR 同步水位 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

主键：`(platform, host, owner, repo)`

### notifications（通知中心）

**单表即唯一数据源**：只追加的事件日志，**无已读状态、无角标**。`created_at` 是 TEXT 但存亚秒精度，供 `(created_at, id)` 复合游标分页。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| event_id | TEXT | NOT NULL UNIQUE | — | 事件 UUID（幂等写入） |
| kind | TEXT | NOT NULL | — | 分类：session / task / forge / usage / meeting / mail |
| event_type | TEXT | NOT NULL | — | 细类型 |
| title | TEXT | NOT NULL | — | 标题 |
| body | TEXT | NOT NULL | `''` | 正文 |
| project_id | INTEGER | NOT NULL | `0` | 项目 id |
| subject_id | TEXT | NOT NULL | `''` | **所有类型共用的主体标识**，由 kind 解释：会话 id / 任务 id / 会议分享 token / 仓库条目键 / 邮件 id（十进制文本）；usage 为空 |
| execution_id | TEXT | NOT NULL | `''` | 任务执行记录 id（不是主体标识） |
| agent_id | TEXT | NOT NULL | `''` | 产生该事件的 agent |
| created_at | TEXT | NOT NULL | — | 创建时间（亚秒精度） |

索引：`idx_notifications_created(created_at DESC, id DESC)`、`idx_notifications_event UNIQUE(event_id)`、`idx_notifications_filter(project_id, kind, created_at)`

> 早期版本按类型分列（`session_id` / `task_id` / `forge_item_key` / `meeting_token` / `mail_message_id`）。启动迁移会把这些值写进 `subject_id` 并删除旧列；新库直接只有 `subject_id`。

### todos（待办）

待办模块的表，按作用域分（`project_id`：`0` = 全局，所有项目可见；其它 = 只属于该项目）。`due_date` 是 `YYYY-MM-DD` 日期（服务器本地时区解释），空串 = 没设截止日期。到期提醒靠后台 worker 写 `notifications`（`kind=app`、`event_type=todo_due`），不另存提醒状态。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| project_id | INTEGER | NOT NULL | `0` | 项目 id（0 = 全局哨兵） |
| title | TEXT | NOT NULL | — | 标题（≤ 200 字） |
| detail | TEXT | NOT NULL | `''` | 说明（Markdown，≤ 4000 字） |
| status | TEXT | NOT NULL | `'open'` | `open` / `done` |
| due_date | TEXT | NOT NULL | `''` | 截止日期 `YYYY-MM-DD`，空 = 没设 |
| created_by | TEXT | NOT NULL | `'manual'` | 创建类型：`manual`（用户手动）/ `ai_auto`（AI 主动）/ `ai_assisted`（AI 协助）；创建时定下，不可改 |
| created_at | TEXT | NOT NULL | — | 创建时间（RFC3339） |
| updated_at | TEXT | NOT NULL | — | 更新时间 |
| done_at | TEXT | NOT NULL | `''` | 完成时间（未完成时为空） |

索引：`idx_todos_project_status(project_id, status, created_at DESC, id DESC)`

### pending_events（待推送事件）

IM 机器人推送的暂存队列（**不是**通知中心的数据源，两者刻意不复用门控）。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| event_id | TEXT | NOT NULL UNIQUE | — | 事件 UUID |
| event_type | TEXT | NOT NULL | — | 事件类型 |
| payload | TEXT | NOT NULL | — | 事件载荷 JSON |
| expires_at | DATETIME | NOT NULL | — | 过期时间 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_pending_created(created_at)`、`idx_pending_event_id UNIQUE(event_id)`、`idx_pending_expires(expires_at)`

### card_settlements（卡片结算）

用户对一张卡片的交互结果，两类共表（按 `kind` 区分）：

- `kind='answer'`：可作答卡片（提问 `ask` / 交接 `handoff` / 需确认 `confirm`）的结构化答案，**先写者胜**（`INSERT OR IGNORE`）；`state` 记 `settled` / `expired` / `cancelled`，`answers` 是答案批次 JSON。
- `kind='action'`：内容卡片的动作（`verb` = `dismiss` / `complete` / `reopen`），同一张卡只保留最新一条；`data` 是动作附加数据。

`notified_at` 为空表示还没随下一轮请求告诉模型。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 所属会话 |
| card_id | TEXT | NOT NULL | — | 卡片块 id |
| tag | TEXT | NOT NULL | `''` | 卡片类型（如 `ask`、`handoff`、`confirm`、`scheduled-task`） |
| kind | TEXT | NOT NULL | — | `answer` / `action` |
| state | TEXT | NOT NULL | `'settled'` | `settled` / `expired` / `cancelled` |
| verb | TEXT | NOT NULL | `''` | action 行动词（`dismiss` / `complete` / `reopen`）；answer 行为 `answer` |
| answers | TEXT | NOT NULL | `''` | 答案批次 JSON（`[{id, selected, custom}]`） |
| title | TEXT | NOT NULL | `''` | 卡片标题，回执里用 |
| data | TEXT | NOT NULL | `''` | 动作附加数据 JSON |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| notified_at | DATETIME | | — | 已随请求投递的时间；空=待投递 |

索引：`idx_card_settlement_card UNIQUE(session_id, card_id)`、`idx_card_settlement_pending(session_id, notified_at)`

### dingtalk_subscribers（钉钉订阅者）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| user_id | TEXT | NOT NULL UNIQUE | — | 钉钉用户 ID |
| conversation_id | TEXT | NOT NULL | `''` | 会话 ID |
| user_name | TEXT | NOT NULL | `''` | 用户名 |
| source | TEXT | NOT NULL | `'stream'` | 订阅来源 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| last_session_id | TEXT | NOT NULL | `''` | 最近一次对话绑定的 ClawBench 会话 |

索引：`idx_dingtalk_user UNIQUE(user_id)`

### feishu_subscribers（飞书订阅者）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| user_id | TEXT | NOT NULL UNIQUE | — | 飞书用户 ID |
| chat_id | TEXT | NOT NULL | `''` | 会话 ID |
| user_name | TEXT | NOT NULL | `''` | 用户名 |
| source | TEXT | NOT NULL | `'stream'` | 订阅来源 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| last_session_id | TEXT | NOT NULL | `''` | 最近一次对话绑定的 ClawBench 会话 |

索引：`idx_feishu_user UNIQUE(user_id)`

### wechat_subscribers（个人微信订阅者）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| user_id | TEXT | NOT NULL UNIQUE | — | 微信用户 ID（`from_user_id`） |
| conversation_id | TEXT | NOT NULL | `''` | 会话 ID |
| user_name | TEXT | NOT NULL | `''` | 用户名 |
| source | TEXT | NOT NULL | `'stream'` | 订阅来源；微信只有 `stream`（主动推送必须带 `context_token`，静态名单是死字段） |
| context_token | TEXT | NOT NULL | `''` | 用户最近一条入站消息带回的回复令牌；主动推送必填 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| last_session_id | TEXT | NOT NULL | `''` | 最近一次对话绑定的 ClawBench 会话 |

索引：`idx_wechat_user UNIQUE(user_id)`

`context_token` 落库而不是只留在内存里：iLink SDK 的令牌缓存是进程内 `sync.Map`，重启即空，只靠它会让每次重启后的推送静默失效，直到每个用户恰好再发一条消息。

### group_pending_bcc（群密送待投递）

群聊密送（BCC）的待投递队列：主持人在发言里发出的 `private` 提及，按目标名字暂存于此，在**该目标下一次发言时**注入一次。行在成功投递后 **DELETE**；失败/取消的回合保留待下次重试（与成员注入游标"失败不推进"同语义）。人类用户用保留名 `User` 寻址。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| group_id | TEXT | NOT NULL | — | 群会话 id |
| target_name | TEXT | NOT NULL | — | 目标成员显示名（去空白）；人类用 `User` |
| content | TEXT | NOT NULL | — | 密送内容 |
| sender_role | TEXT | NOT NULL | `''` | 发送者角色（host / member / user） |
| sender_name | TEXT | NOT NULL | `''` | 发送者显示名 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

索引：`idx_group_pending_bcc(group_id, target_name, id)`

### message_clusters_cache（消息聚类结果缓存）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| representative | TEXT | NOT NULL | — | 代表消息 |
| variants | TEXT | NOT NULL | — | 变体 JSON 数组 |
| total_count | INTEGER | NOT NULL | — | 簇内消息总数 |
| representative_count | INTEGER | NOT NULL | — | 代表消息出现次数 |
| sort_order | INTEGER | NOT NULL | `0` | 排序 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

### message_clusters_meta（聚类状态）

单行表（`CHECK(id = 1)`），跟踪计算进度。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY CHECK(id = 1) | — | 恒为 1 |
| mode | TEXT | NOT NULL | `''` | 聚类模式 |
| progress | TEXT | NOT NULL | `'idle'` | idle / running / done / error |
| phase | TEXT | NOT NULL | `''` | 当前阶段 |
| msg_count | INTEGER | NOT NULL | `0` | 参与消息数 |
| cluster_count | INTEGER | NOT NULL | `0` | 聚类结果数 |
| elapsed_ms | INTEGER | NOT NULL | `0` | 耗时 |
| error_msg | TEXT | NOT NULL | `''` | 错误信息 |
| updated_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 更新时间 |

### forwarded_ports（端口映射）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| local_port | INTEGER | PRIMARY KEY | — | 本地/监听端口（全实例唯一键） |
| port | INTEGER | NOT NULL | — | 目标端口；`serial` 目标没有 TCP 端口，固定 0 |
| host | TEXT | NOT NULL | `''` | 目标主机（空 = 127.0.0.1）；serial 目标为空串 |
| name | TEXT | NOT NULL | `''` | 映射显示名 |
| protocol | TEXT | NOT NULL | `'http'` | 目标类型：`tcp`（普通 TCP 端点；旧的 http/https/ssh 与未知值都归一成 tcp）/ `serial` |
| direction | TEXT | NOT NULL | `'forward'` | `forward`（服务端拨号，ssh -L）/ `reverse`（服务端监听、对端拨号，ssh -R） |
| source | TEXT | NOT NULL | `'manual'` | manual（用户创建，常驻）/ auto（自动补建，空闲 30 分钟回收）。老行一律 manual |
| target_kind | TEXT | NOT NULL | `'local'` | 反向映射对端：`local`（本机客户端）/ `bridge`（某台桥接器，服务端监听并经设备通道直推） |
| device_id | TEXT | NOT NULL | `''` | `target_kind=bridge` 时的桥接器稳定设备 id（逻辑关联 `connection_devices.id`） |
| serial_spec | TEXT | NOT NULL | `''` | `protocol=serial` 时的串口规格 JSON（`port` / `usb{vid,pid,serial}` / `baud` / `dataBits` / `parity` / `stopBits` / `flow` / `keepSecs`） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| enabled | INTEGER | NOT NULL | `1` | 是否启用 |

> 映射作用域固定全局（无 `project_id`）。老库迁移：`device_services` 行一次性转成 `target_kind=bridge` 的反向映射，`host`/`port` 合并进原表。

### terminal_quick_commands（终端快捷命令）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| label | TEXT | NOT NULL | — | 显示标签 |
| command | TEXT | NOT NULL | — | Shell 命令 |
| hidden | INTEGER | NOT NULL | `0` | 是否隐藏 |
| auto_execute | INTEGER | NOT NULL | `0` | 连接时自动执行 |
| sort_order | INTEGER | NOT NULL | `0` | 排序顺序 |
| project_id | INTEGER | | `NULL` | 项目作用域（NULL=全局） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

部分唯一索引：`idx_quick_commands_auto_execute UNIQUE(COALESCE(project_id, 0), auto_execute) WHERE auto_execute = 1` —— 每个作用域至多一条自动执行命令。

### terminal_command_history（终端命令历史）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| command | TEXT | NOT NULL | — | 命令行 |
| project_id | INTEGER | | `NULL` | 项目作用域（NULL=全局，来自 shell history 文件导入） |
| use_count | INTEGER | NOT NULL | `1` | 执行次数 |
| last_used_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 最后使用时间（列表排序依据） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |

部分唯一索引：`idx_terminal_history_command UNIQUE(COALESCE(project_id, 0), command)` —— 同一作用域内同一命令只有一行，重复执行只累加 `use_count`，不做流水账。另有 `idx_terminal_history_recent(last_used_at DESC)` 支撑列表查询。行数上限 2000 条 / 90 天，超限按 `last_used_at` 淘汰。

### terminal_key_config（终端按键配置）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| type | TEXT | NOT NULL | — | 按键类型 |
| key_id | TEXT | NOT NULL | — | 按键标识符 |
| sort_order | INTEGER | NOT NULL | `0` | 排序顺序 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

UNIQUE：`(type, key_id)`

### chat_quick_send（聊天快捷发送）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| label | TEXT | NOT NULL | — | 显示标签 |
| command | TEXT | NOT NULL | — | 快捷命令 |
| sort_order | INTEGER | NOT NULL | `0` | 排序顺序 |
| project_id | INTEGER | | `NULL` | 项目作用域（NULL=全局） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

### providers（模型提供商）

用户配置的端点 + 凭据，专家通过 `agents.provider_id` 引用。定义集中在一行（与 `mcp.servers` 同一取舍：轮换密钥只改一处），专家只存引用。`api_key` 只写不读回（接口只返回 `hasKey`）。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| name | TEXT | NOT NULL, UNIQUE（NOCASE） | — | 显示名，唯一 |
| protocol | TEXT | NOT NULL | `anthropic` | `anthropic` / `openai` / `gemini` |
| base_url | TEXT | NOT NULL | `''` | 端点；空表示只注入密钥 |
| api_key | TEXT | NOT NULL | `''` | 凭据，永不回显 |
| auth_mode | TEXT | NOT NULL | `auto` | `auto` / `x-api-key` / `bearer` |
| context_windows | TEXT | NOT NULL | `'{}'` | 用户为每个模型自己填的上下文窗口（JSON 对象 `id → tokens`，设置页模型选择器里的输入框）；查窗口时优先级最高：本列 > 端点上报（`model_windows`）> models.dev 该提供商条目 > models.dev 全目录该模型 id 众数（默认值，并列取较小）> 未知（＝不自动压缩） |
| vision_overrides | TEXT | NOT NULL | `'{}'` | 用户为每个模型指定的看图能力（JSON 对象 `id → true/false`，设置页模型行的「视觉」开关）；优先于 models.dev 目录的判定（`ModelSupportsVisionForProvider`）。目录认不出的模型、或内网下载不到目录时只能靠它 |
| model_windows | TEXT | NOT NULL | `'{}'` | 端点自己在模型列表里上报的上下文窗口（JSON 对象 `id → tokens`，如 OpenRouter `context_length` / Gemini `inputTokenLimit` / vLLM `max_model_len`）；探测 `/api/providers/{id}/models` 时写入。查窗口时优先级：`context_windows` > 本列 > models.dev 目录按该提供商查得 > 全目录该模型 id 众数（默认值）> 未知（不自动压缩，也不再跨提供商取最小值） |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

### usage_monitors（用量监控源）

用量监控的监控源配置（`internal/providerusage`）：一个监控源要么对应内置提供商适配器（`provider` = claude / codex / codebuddy / opencode-go / kimi / glm / minimax），要么是一条自定义命令（`provider` = command）。快照只缓存在内存，不落库。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| name | TEXT | NOT NULL, UNIQUE（NOCASE） | — | 显示名，唯一 |
| provider | TEXT | NOT NULL | `command` | 内置适配器 id 或 `command` |
| command | TEXT | NOT NULL | `''` | 自定义命令；服务端定时执行并读取标准输出 JSON |
| secret | TEXT | NOT NULL | `''` | 可选密钥，通过 `CLAWBENCH_USAGE_KEY` 环境变量传给命令；接口只返回 `hasSecret` |
| interval_seconds | INTEGER | NOT NULL | `60` | 刷新间隔（5–86400 秒） |
| timeout_seconds | INTEGER | NOT NULL | `10` | 单次执行超时（1–120 秒） |
| enabled | INTEGER | NOT NULL | `1` | 是否参与定时刷新与切换条 |
| notify_threshold | INTEGER | NOT NULL | `80` | 窗口已用百分比达到该值时提醒一次（0 = 不提醒） |
| notify_exhausted | INTEGER | NOT NULL | `1` | 窗口用尽时是否再提醒一次 |
| notify_state | TEXT | NOT NULL | `'{}'` | 已提醒状态（JSON：`窗口|重置时间 → warning/exhausted`），周期重置后自动重新武装 |
| is_default | INTEGER | NOT NULL | `0` | 是否默认展示；同一时间最多一个为 1，页面 / 顶部浮层 / 手机端打开时优先显示它，未设置时回落到第一个已启用监控源 |
| created_at | DATETIME | | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | | CURRENT_TIMESTAMP | 更新时间 |

### mail_accounts（邮箱账号）

邮件客户端是**全局**的（没有 `project_id`）：邮箱属于人，不属于某个仓库，同一个收件箱在每个项目下都要能看到。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| name | TEXT | NOT NULL | `''` | 显示名 |
| email | TEXT | NOT NULL | `''` | 邮箱地址（也是发信 From） |
| username | TEXT | NOT NULL | `''` | IMAP/SMTP 登录名（多数服务商等于邮箱地址） |
| password | TEXT | NOT NULL | `''` | 密码或授权码；**明文存储**，与 `providers.api_key` 同一取舍，接口只回 `hasPassword` |
| imap_host / imap_port / imap_security | TEXT/INTEGER/TEXT | NOT NULL | `''`/993/`tls` | 收信服务器；security = tls / starttls / none |
| smtp_host / smtp_port / smtp_security | TEXT/INTEGER/TEXT | NOT NULL | `''`/465/`tls` | 发信服务器 |
| insecure_tls | INTEGER | NOT NULL | `0` | 跳过证书校验（自签名自建服务器） |
| enabled | INTEGER | NOT NULL | `1` | 后台轮询是否包含该账号 |
| sort_order | INTEGER | NOT NULL | `0` | 账号切换器顺序 |
| last_sync_at / last_error | INTEGER/TEXT | NOT NULL | `0`/`''` | 上次同步结果，用于面板展示 |
| created_at | INTEGER | NOT NULL | `0` | 创建时间（unix 秒） |

### mail_folders（邮箱文件夹缓存）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| account_id | INTEGER | NOT NULL | — | 所属账号 |
| path | TEXT | NOT NULL | — | IMAP 原始路径（非 ASCII 为 modified UTF-7），所有命令都用它 |
| name | TEXT | NOT NULL | `''` | 解码后的显示名 |
| delimiter | TEXT | NOT NULL | `'/'` | 层级分隔符 |
| special_use | TEXT | NOT NULL | `''` | inbox / sent / drafts / trash / junk / archive |
| uid_validity | INTEGER | NOT NULL | `0` | 变了即清空该文件夹缓存重来 |
| uid_next / last_seen_uid | INTEGER | NOT NULL | `0` | 同步水位 |
| unread / total | INTEGER | NOT NULL | `0` | 服务端 STATUS 的未读/总数（`total` 用于判断「还能不能往前翻」） |
| sort_order | INTEGER | NOT NULL | `0` | 文件夹条顺序 |

索引：`UNIQUE(account_id, path)`、`idx_mail_folders_account(account_id)`

### mail_messages（邮件头缓存）

正文不在同步流程里：`body_text`/`body_html` 打开某封时才拉取并写入，`body_fetched` 标记是否已解析。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| account_id / folder_id | INTEGER | NOT NULL | — | 归属 |
| uid | INTEGER | NOT NULL | — | IMAP UID |
| message_id | TEXT | NOT NULL | `''` | RFC Message-ID（回复线程用） |
| subject / from_name / from_addr | TEXT | NOT NULL | `''` | 头部字段 |
| to_addrs / cc_addrs | TEXT | NOT NULL | `'[]'` | JSON 数组 `[{name,addr}]` |
| reply_to / in_reply_to / refs | TEXT | NOT NULL | `''` | 回复地址与线程头 |
| sent_at / size | INTEGER | NOT NULL | `0` | 时间（unix 秒）/ 字节数 |
| seen / flagged / answered | INTEGER | NOT NULL | `0` | 标志位本地副本 |
| has_attachments | INTEGER | NOT NULL | `0` | 由 BODYSTRUCTURE 判定 |
| snippet | TEXT | NOT NULL | `''` | 列表摘要（同步预取或首次打开时生成） |
| body_text / body_html | TEXT | 可空 | NULL | 正文，NULL = 未抓取 |
| body_fetched | INTEGER | NOT NULL | `0` | 是否已解析过正文 |

索引：`UNIQUE(account_id, folder_id, uid)`、`idx_mail_messages_list(folder_id, sent_at DESC, id DESC)`、`idx_mail_messages_account(account_id)`

### mail_attachments（邮件附件）

附件在打开邮件时解析并落盘到 `{DataDir}/mail/attachments/<邮件行id>/`；同步预取只写元数据，`local_path` 留空，下载时再补。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| message_id | INTEGER | NOT NULL | — | 所属邮件 |
| part_id | TEXT | NOT NULL | `''` | MIME part 标识（重新解析时按它匹配） |
| filename / content_type | TEXT | NOT NULL | `''` | 文件名（已清洗）/ 类型 |
| size | INTEGER | NOT NULL | `0` | 字节数 |
| content_id | TEXT | NOT NULL | `''` | 内嵌图片的 cid |
| inline | INTEGER | NOT NULL | `0` | 内嵌图（正文引用）还是附件 |
| local_path | TEXT | NOT NULL | `''` | 落盘路径；空 = 尚未物化 |

索引：`idx_mail_attachments_msg(message_id)`

### mail_drafts（本地草稿）

草稿只存在本地，不同步到服务器的 Drafts 文件夹——那需要另一套 APPEND/EXPUNGE 状态机，而这个功能唯一的承诺是「别丢我打的字」。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| account_id | INTEGER | NOT NULL | — | 所属账号 |
| to_addrs / cc_addrs / bcc_addrs | TEXT | NOT NULL | `''` | 逗号分隔的地址串（原样回填输入框） |
| subject / body_text / body_html | TEXT | NOT NULL | `''` | 内容 |
| in_reply_to / refs | TEXT | NOT NULL | `''` | 线程头 |
| attachments | TEXT | NOT NULL | `'[]'` | JSON 数组 `[{filename,path,size}]`，指向已上传的文件 |
| updated_at | INTEGER | NOT NULL | `0` | 最后保存时间 |

索引：`idx_mail_drafts_account(account_id)`

### mail_translations（邮件译文缓存）

一封邮件对每种目标语言只存一份译文。翻译要花一次模型调用，所以结果留在这里：重开同一封邮件、原文与译文来回切都不再请求。`body_html` 是当时之后补的列（更早只存纯文本译文），老库启动时自动补。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| message_id | INTEGER | PRIMARY KEY（与 target_lang 联合） | — | 本地邮件行 id |
| target_lang | TEXT | PRIMARY KEY（与 message_id 联合） | — | 目标语言代码 |
| body | TEXT | NOT NULL | `''` | 纯文本译文 |
| body_html | TEXT | NOT NULL | `''` | 保留原排版的 HTML 译文；为空表示只有纯文本版本 |
| model | TEXT | NOT NULL | `''` | 生成它的模型 |
| created_at | INTEGER | NOT NULL | `0` | 生成时间 |

### text_translations（任意文本译文缓存）

议题正文、评论、文件预览等「任意文本」的译文，按**内容哈希 + 目标语言**缓存——同一段话不论出现在哪个条目、被谁翻译都只付一次费；内容一变哈希就变，自然失效。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| content_hash | TEXT | PRIMARY KEY（与 target_lang 联合） | — | 原文内容哈希 |
| target_lang | TEXT | PRIMARY KEY（与 content_hash 联合） | — | 目标语言代码 |
| body | TEXT | NOT NULL | `''` | 译文 |
| model | TEXT | NOT NULL | `''` | 生成它的模型 |
| created_at | INTEGER | NOT NULL | `0` | 生成时间 |

### market_installs（市场安装来源台账）

记录从 MCP / 技能 / 应用市场装进来的条目来自哪个源、哪个条目、哪个版本（或内容哈希），供「检查更新」判断有没有新版本。它只是**来源台账**：真正的状态是 MCP 配置、技能目录、应用目录本身；删了这行只表示「不知道来源」，不影响已装的东西。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| kind | TEXT | PRIMARY KEY（与 local_key 联合） | — | `mcp` / `skills` / `apps` |
| local_key | TEXT | PRIMARY KEY（与 kind 联合） | — | 本机上的键（MCP 服务名 / 技能名 / 应用 id） |
| source_id | TEXT | NOT NULL | — | 来自哪个市场源 |
| item_id | TEXT | NOT NULL | — | 源里的条目 id |
| version | TEXT | NOT NULL | `''` | 安装时的版本（MCP / 应用） |
| hash | TEXT | NOT NULL | `''` | 内容标记（技能记录仓库 HEAD） |
| installed_at | INTEGER | NOT NULL | — | 安装时间（Unix 秒） |
| checked_at | INTEGER | NOT NULL | `0` | 上次检查更新的时间 |

### secrets（凭证库）

用户存的 API key、数据库密码这类凭证。`value` 只存密文（AES-256-GCM，主密钥是数据目录下的 `secret.key`，权限 0600，数据目录启动时收紧为 0700）——接口与界面都只回元数据、从不回显值；执行层注入时才解密。密文由 `internal/secretstore` 加解密，不是数据库层的加密。详见[凭证管理](features/credential-vault.md)。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| name | TEXT | PRIMARY KEY | — | 凭证名，同时是环境变量名（大写字母数字下划线） |
| description | TEXT | NOT NULL | `''` | 用途，一句话，给 AI 看 |
| value | TEXT | NOT NULL | — | 密文（AES-256-GCM） |
| created_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 最后修改时间 |

### schema_migrations（数据转换迁移台账）

按名字记账，保证数据转换类迁移只跑一次。**名字一旦发布不得再改**——改了等于让所有已升级的库重跑一次全表扫描。

每条具名迁移的名字、函数与先后顺序唯一登记在 `internal/db/data_migrations.go` 的 `dataMigrations`；启动时的全部向后兼容转换（旧目录布局搬移、主密钥文件格式、config.yaml 清洗、数据库迁移）由 `internal/bootmigrate` 这一个入口按固定顺序触发。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| name | TEXT | PRIMARY KEY | — | 迁移名（含日期，便于阅读） |
| applied_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 应用时间 |

### ssh_connections（已保存的 SSH 连接）

Web 终端 SSH 标签的连接记录。**安装实例全局**（没有 `project_id`）：一处保存，切项目也都在，与设备/网络记录同一口径。凭据本体**不在这张表**——`secret_ref` 指向 `secrets` 表里的一条（AES-256-GCM 密文，名 `SSH_CONN_<ID>`），接口只写不回显；删连接时一并删凭据。`host_key` 是首次连上记下的主机指纹（TOFU，`ssh.SHA256` 形式），之后不一致就拒绝并要用户确认；空串 = 从未连过。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | 随机 16 字节 hex |
| name | TEXT | NOT NULL | — | 显示名，不要求唯一 |
| host | TEXT | NOT NULL | — | 目标主机名或 IP |
| port | INTEGER | NOT NULL | `22` | 目标端口 |
| username | TEXT | NOT NULL | — | 登录用户名 |
| auth | TEXT | NOT NULL | `'password'` | `password` / `key`（决定凭据怎么解释） |
| secret_ref | TEXT | NOT NULL | `''` | `secrets.name`，空 = 没存凭据 |
| identity_file | TEXT | NOT NULL | `''` | 服务端上的私钥文件路径（导入 `~/.ssh/config` 时带进来） |
| host_key | TEXT | NOT NULL | `''` | TOFU 指纹（`SHA256:…`），空 = 从未连过 |
| via | TEXT | NOT NULL | `''` | 旧版经设备出口（已废弃，保留空列） |
| via_mapping_local_port | INTEGER | NOT NULL | `0` | 经哪条映射出口：0 = 直连；非 0 = 连 `127.0.0.1:<该端口>` 的桥接器映射 |
| last_connected_at | DATETIME | | — | 最近一次连上的时间 |
| created_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 最后修改时间 |

索引 `idx_ssh_connections_name (name)`。详见[终端](features/terminal.md)与 `docs/plans/2026-12-21-ssh-terminal-anywhere-design.md`。

### connection_devices（桥接器设备）

稳定桥接器身份（服务器本机 / 桌面 / 手机客户端自动登记为 `kind=native`，独立部署的桥接器经配对码登记为 `kind=connector`）。`id` 由服务端随机生成，**不是** WebSocket `client_id`；`local_id` 是原生客户端自带的稳定本机 ID，唯一部分索引 `idx_connection_devices_local`（`WHERE local_id != ''`），独立桥接器为空串、身份靠 `credential_hash`。`credential_hash` 只存一次性颁发凭据的 SHA-256，明文只在颁发时返回一次。在线状态由进程内 `deviceaccess.Broker` 的活动命令通道决定，`last_seen_at` 只记录最近联系。

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | TEXT | PRIMARY KEY | — | 稳定设备 id |
| name | TEXT | NOT NULL | — | 显示名 |
| kind | TEXT | NOT NULL，CHECK (kind IN ('native','connector')) | — | `native` 自动登记，删掉后重连自动回来；`connector` 独立桥接器，删掉即撤销凭据 |
| platform | TEXT | NOT NULL | `''` | 平台标识（如 `linux-amd64`） |
| capabilities | TEXT | NOT NULL | `'[]'` | 能力位 JSON 数组（闭合集合 `tcp_probe` / `lan_scan` / `tcp_stream` / `serial`） |
| credential_hash | TEXT | NOT NULL | `''` | 凭据 SHA-256（不返回给界面/日志；native 行为空串） |
| local_id | TEXT | NOT NULL | `''` | 原生客户端稳定本机 ID（唯一部分索引忽略空串） |
| name_customized | INTEGER | NOT NULL | `0` | 1 = 用户在界面上改过名字；重连上报的名字不再覆盖 |
| generation | INTEGER | NOT NULL | `1` | 删除时加一，旧代次立即失效 |
| revoked | INTEGER | NOT NULL | `0` | 1 = 已删除（`native` 重连时清回 0） |
| last_seen_at | DATETIME | | NULL | 最近联系时间 |
| created_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 创建时间 |
| updated_at | DATETIME | NOT NULL | CURRENT_TIMESTAMP | 最后修改时间 |

> 已随「端口映射收编」移除的表：`device_networks`、`device_services`、`device_connection_events`。老库启动时由 `schema_init.migrateConnectionManagerSchema` 把 `device_services` 行转换成 `forwarded_ports` 的桥接器反向映射、把 `ssh_connections.via_service_id` 迁成 `via_mapping_local_port`、重建 `connection_devices` 去掉 `network_id`，再 `DROP TABLE` 这三张表。

## 外键级联汇总

**数据库外键只有三条**（`PRAGMA foreign_keys=ON` 生效）：

| 子表列 | 父表 | ON DELETE | 类型 |
|---|---|---|---|
| chat_tool_calls.message_id | chat_history.id | CASCADE | 数据库外键 |
| chat_thinking.message_id | chat_history.id | CASCADE | 数据库外键 |
| session_tag_links.tag_id | session_tags.id | CASCADE | 数据库外键 |
| ~~agent_api_keys.agent_id~~ | ~~agents.id~~ | ~~CASCADE~~ | **已删除**（见下） |

其余全部是逻辑关联，靠应用层按固定顺序显式删除：

| 子表列 | 父表 | 说明 |
|---|---|---|
| chat_metadata.message_id | chat_history.id | 独立用量台账（刻意不级联，会话删除后保留） |
| chat_history.session_id | chat_sessions.id | 无 DB 外键；删除顺序 tool_calls → tts_summaries → history → sessions |
| chat_tool_calls.session_id | chat_sessions.id | 逻辑关联 |
| tts_summaries.message_id | chat_history.id | 逻辑关联 |
| task_executions.task_id | scheduled_tasks.id | 逻辑关联 |
| chat_sessions.agent_id | agents.id | 逻辑关联（无外键） |
| scheduled_tasks.agent_id | agents.id | 逻辑关联（无外键） |
| rag_chunks.session_id / message_id | chat_sessions.id / chat_history.id | 应用层（独立连接池） |
| recent_projects.project_id | projects.id | 逻辑关联（无外键） |
| chat_sessions.group_id（成员行） | chat_sessions.id（群行） | 删除群时应用层级联硬删成员行 |
| group_pending_bcc.group_id | chat_sessions.id | 逻辑关联（无外键） |
| session_tag_links.session_id | chat_sessions.id | 逻辑关联（无外键；只有 tag_id 有 FK） |
| forwarded_ports.device_id | connection_devices.id | 逻辑关联（`target_kind=bridge` 的映射指向桥接器） |
| ssh_connections.via_mapping_local_port | forwarded_ports.local_port | 逻辑关联（0 = 直连） |
| 各项目作用域表.project_id | projects.id | 逻辑关联（无外键；`project_id=0` 哨兵需可表示，故不声明 FK） |

> **关于 `agent_api_keys`**：该表曾在旧版本存在（加密存储 agent 的 API Key），随 BYOK 改为运行时路由后被移除。`AgentDDL` 里的 `CREATE TABLE` 已删除，但**没有对应的 DROP 迁移**——老库里仍会残留这张表（列与数据都在），只是代码既不读也不写。全新安装不会有它。见到它属于历史遗留，可直接 `DROP TABLE agent_api_keys`。

## RAG 表（`internal/rag`，独立连接池）

同一数据库文件，由 `internal/rag/store_sqlite.go` 创建。

### rag_chunks（RAG 分块）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| session_id | TEXT | NOT NULL | — | 逻辑关联 `chat_sessions.id` |
| message_id | INTEGER | NOT NULL | — | 逻辑关联 `chat_history.id` |
| chunk_text | TEXT | NOT NULL | — | 原始分块文本 |
| chunk_text_segmented | TEXT | NOT NULL | — | CJK 分词文本（FTS 索引源） |
| chunk_index | INTEGER | NOT NULL | `0` | 分块序号 |
| token_count | INTEGER | NOT NULL | — | Token 数量 |
| embedding | BLOB | | — | 嵌入向量（旧版 float64 BLOB；新写入走 `rag_vec`） |
| has_embedding | INTEGER | NOT NULL | `0` | 嵌入是否已生成 |
| embedding_dim | INTEGER | NOT NULL | `0` | 嵌入维度 |
| needs_resegment | INTEGER | NOT NULL | `0` | 待重新分词（分词器升级后置位） |
| project_id | INTEGER | NOT NULL | `0` | 项目 id（0＝无法归属） |
| backend | TEXT | NOT NULL | — | Harness |
| role | TEXT | NOT NULL | — | 消息角色 |
| agent_id | TEXT | NOT NULL | `''` | 群聊发言人成员行 id |
| created_at | DATETIME | NOT NULL | — | 创建时间 |

### rag_chunks_fts（FTS5 虚表）

```sql
CREATE VIRTUAL TABLE rag_chunks_fts USING fts5(
    chunk_text_segmented,
    content='rag_chunks',
    content_rowid='id',
    tokenize='unicode61'
)
```

外部内容模式（`content=`）：只索引 `chunk_text_segmented`，正文仍在 `rag_chunks`。

### rag_vec（sqlite-vec 虚表）

```sql
CREATE VIRTUAL TABLE rag_vec USING vec0(
    embedding float[<dim>] distance_metric=cosine,
    project_id INTEGER,
    backend TEXT,
    role TEXT,
    session_id TEXT,
    ...
)
```

维度在首次向量写入时才确定（`ensureVecTable()`），因此**惰性创建**：全新库没有这张表，直到第一条 embedding 落库。`sqlite-vec` 不可用时整张表缺席，检索回退到 BLOB 路径。

## 知识库表（`internal/kb`，独立连接池）

同一数据库文件，由 `internal/kb/store.go` 创建。与会话 RAG 完全分开：聊天搜索永远不会返回这些行。

### kb_collections（知识库）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| name | TEXT | NOT NULL | — | 名称 |
| description | TEXT | NOT NULL | `''` | 说明 |
| scope | TEXT | NOT NULL, CHECK(scope IN ('global','project')) | — | 归属级别 |
| project_id | INTEGER | NOT NULL | `0` | 项目级归属；全局库为 0 |
| created_at | DATETIME | NOT NULL | — | |
| updated_at | DATETIME | NOT NULL | — | |

### kb_documents（知识库文件）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| collection_id | INTEGER | NOT NULL | — | 所属知识库 |
| title | TEXT | NOT NULL | — | 展示名（原文件名） |
| source_path | TEXT | NOT NULL | `''` | 原路径，仅展示 |
| stored_path | TEXT | NOT NULL | `''` | 数据目录内的副本路径 |
| ext | TEXT | NOT NULL | `''` | 小写扩展名（含点） |
| size_bytes | INTEGER | NOT NULL | `0` | 副本大小 |
| content_hash | TEXT | NOT NULL | `''` | SHA-256，用于库内去重 |
| status | TEXT | NOT NULL | `'pending'` | pending / extracting / ready / failed |
| error | TEXT | NOT NULL | `''` | 失败原因 |
| warning | TEXT | NOT NULL | `''` | 截断等非致命提示 |
| chunk_count | INTEGER | NOT NULL | `0` | 片段数 |
| fts_ready | INTEGER | NOT NULL | `0` | 关键词索引就绪 |
| vector_ready | INTEGER | NOT NULL | `0` | 全部片段已嵌入 |
| created_at / updated_at | DATETIME | NOT NULL | — | |

唯一索引 `(collection_id, content_hash)`：同一知识库内不允许同内容文件重复添加。

### kb_chunks（知识库片段）

| 列名 | 类型 | 约束 | 默认值 | 说明 |
|---|---|---|---|---|
| id | INTEGER | PRIMARY KEY AUTOINCREMENT | — | |
| document_id | INTEGER | NOT NULL | — | 所属文件 |
| collection_id | INTEGER | NOT NULL | — | 冗余，用于检索过滤 |
| project_id | INTEGER | NOT NULL | `0` | 冗余，0＝全局 |
| chunk_index | INTEGER | NOT NULL | `0` | 文件内序号 |
| chunk_text | TEXT | NOT NULL | — | 原文片段 |
| chunk_text_segmented | TEXT | NOT NULL | — | 分词文本（FTS 索引源） |
| location | TEXT | NOT NULL | `''` | 语言中立定位标签（p.12 / slide 3 / sheet … / L1-L80 / ¶1-¶6） |
| token_count | INTEGER | NOT NULL | `0` | 估算 token 数 |
| embedding | BLOB | | — | float64 向量（检索走 `kb_vec`） |
| has_embedding | INTEGER | NOT NULL | `0` | 是否已嵌入 |
| embedding_dim | INTEGER | NOT NULL | `0` | 向量维度 |
| created_at | DATETIME | NOT NULL | — | |

唯一索引 `(document_id, chunk_index)`，使重试批次幂等。

### kb_chunks_fts（FTS5 虚表）

```sql
CREATE VIRTUAL TABLE kb_chunks_fts USING fts5(
    chunk_text_segmented,
    content='kb_chunks',
    content_rowid='id',
    tokenize='unicode61'
)
```

外部内容模式。删除必须使用 FTS5 的 `'delete'` 命令并带上旧值（`INSERT INTO kb_chunks_fts(kb_chunks_fts, rowid, chunk_text_segmented) SELECT 'delete', ...`），直接 `DELETE` 或先改内容表再更新会损坏索引。

### kb_vec（sqlite-vec 虚表）

```sql
CREATE VIRTUAL TABLE kb_vec USING vec0(
    embedding float[<dim>] distance_metric=cosine,
    collection_id INTEGER,
    project_id INTEGER
)
```

同样惰性创建。检索时 `collection_id IN (...)` 的过滤下推到 KNN 扫描内部，避免先取全局 top-k 再过滤导致漏召回。嵌入维度变化（换模型）时整表重建并把所有片段标记为未嵌入。

## ER 关系图

```mermaid
erDiagram
    chat_sessions {
        TEXT id PK
        INTEGER project_id
        TEXT backend
        TEXT title
        TEXT agent_id
        TEXT agent_source
        TEXT model
        TEXT external_session_id
        TEXT session_type
        TEXT group_id
        INTEGER archived
        DATETIME deleted_at
        DATETIME last_read_at
        DATETIME awaiting_user_at
        DATETIME created_at
        DATETIME updated_at
        TEXT source_session_id
        INTEGER auto_approve
        TEXT context_state
        TEXT agent_name
        TEXT agent_avatar
        INTEGER compacted
        TEXT title_source
        INTEGER pinned
        INTEGER sort_order
    }

    chat_history {
        INTEGER id PK
        INTEGER project_id
        TEXT role
        TEXT content
        TEXT files
        TEXT session_id
        TEXT backend
        TEXT agent_id
        INTEGER injected
        INTEGER streaming
        INTEGER indexed
        TEXT external_message_id
        DATETIME created_at
        DATETIME completed_at
    }

    chat_metadata {
        INTEGER message_id PK
        TEXT mode
        TEXT thinking_effort
        TEXT model
        INTEGER input_tokens
        INTEGER output_tokens
        INTEGER duration_ms
        INTEGER wall_ms
        REAL cost_usd
        TEXT stop_reason
        INTEGER is_error
        TEXT error_message
        INTEGER project_id
        TEXT backend
        TEXT agent_id
        TEXT clawbench_session_id
        REAL cost_session_total
        INTEGER cost_cumulative
        DATETIME created_at
    }

    chat_tool_calls {
        INTEGER id PK
        INTEGER message_id FK
        TEXT session_id
        TEXT tool_id
        TEXT name
        TEXT input
        TEXT output
        TEXT status
        INTEGER done
        TEXT summary
        INTEGER duration_ms
        DATETIME created_at
    }

    chat_thinking {
        INTEGER id PK
        INTEGER message_id FK
        TEXT session_id
        TEXT think_id
        INTEGER seq
        TEXT text
        DATETIME created_at
    }

    tts_summaries {
        INTEGER id PK
        INTEGER message_id
        TEXT tts_summary
        DATETIME created_at
    }

    scheduled_tasks {
        INTEGER id PK
        INTEGER project_id
        TEXT name
        TEXT cron_expr
        TEXT agent_id
        TEXT prompt
        TEXT script
        INTEGER script_timeout
        TEXT session_id
        TEXT status
        TEXT repeat_mode
        INTEGER max_runs
        DATETIME last_run_at
        DATETIME next_run_at
        INTEGER run_count
        DATETIME last_read_at
        DATETIME created_at
        DATETIME updated_at
        TEXT trigger_mode
        TEXT event_types
    }

    task_executions {
        INTEGER id PK
        INTEGER task_id
        TEXT session_id
        TEXT trigger_type
        TEXT status
        TEXT event_url
        TEXT event_summary
        INTEGER script_exit_code
        TEXT script_stdout
        TEXT script_stderr
        INTEGER script_duration_ms
        DATETIME created_at
        DATETIME read_at
        TEXT script_outcome
        TEXT summary
    }

    agents {
        TEXT id PK
        TEXT name
        TEXT specialty
        TEXT backend
        TEXT command
        TEXT thinking_effort
        TEXT thinking_effort_levels
        TEXT preferred_mode
        TEXT preferred_model
        TEXT preferred_thinking_effort
        TEXT custom_system_prompt
        TEXT avatar
        TEXT avatar_style
        TEXT avatar_seed
        TEXT models
        INTEGER models_auto_detected
        INTEGER sort_order
        TEXT acp_command
        TEXT acp_available_modes
        TEXT acp_available_commands
        TEXT acp_available_models
        TEXT acp_config_options
        INTEGER acp_mcp_http
        INTEGER acp_mcp_sse
        INTEGER auto_approve
        INTEGER disabled
        INTEGER project_id
        TEXT mcp_servers
        TEXT skill_unpicked
        BOOLEAN acp_load_session
        BOOLEAN acp_list_sessions
        DATETIME created_at
        DATETIME updated_at
    }

    projects {
        INTEGER id PK
        TEXT path
        INTEGER forge_bind_opt_out
        DATETIME created_at
        DATETIME updated_at
    }

    recent_projects {
        INTEGER id PK
        INTEGER project_id
        DATETIME accessed_at
        INTEGER is_default
    }

    queued_messages {
        INTEGER id PK
        TEXT session_id
        INTEGER project_id
        TEXT backend
        TEXT queue_id
        TEXT content
        TEXT files
        DATETIME created_at
    }

    chat_recommendations {
        INTEGER id PK
        TEXT session_id
        INTEGER project_id
        INTEGER message_id
        TEXT recommendation
        DATETIME created_at
    }

    btw_questions {
        INTEGER id PK
        TEXT session_id
        INTEGER project_id
        INTEGER anchor_message_id
        TEXT question
        TEXT answer
        TEXT model
        TEXT error
        DATETIME created_at
    }

    self_improve_sessions {
        TEXT session_id PK
        INTEGER project_id
        INTEGER proposed
        INTEGER last_message_id
        INTEGER ok
        TEXT error
        DATETIME improved_at
    }

    session_tags {
        INTEGER id PK
        TEXT name
        TEXT scope
        INTEGER project_id
        DATETIME created_at
    }

    session_tag_links {
        TEXT session_id
        INTEGER tag_id FK
        DATETIME created_at
    }

    file_shares {
        TEXT token PK
        TEXT path
        TEXT name
        TEXT root
        INTEGER project_id
        DATETIME expires_at
        TEXT password_hash
        DATETIME created_at
    }

    session_shares {
        TEXT token PK
        TEXT session_id
        TEXT message_ids
        DATETIME expires_at
        TEXT password_hash
        DATETIME created_at
    }

    share_views {
        INTEGER id PK
        TEXT token
        TEXT kind
        TEXT ip
        TEXT user_agent
        DATETIME viewed_at
    }

    project_forges {
        INTEGER id PK
        INTEGER project_id
        TEXT platform
        TEXT host
        TEXT scheme
        TEXT owner
        TEXT repo
        TEXT source
        DATETIME created_at
        DATETIME updated_at
    }

    forge_items {
        TEXT platform PK
        TEXT host PK
        TEXT owner PK
        TEXT repo PK
        TEXT item_type PK
        INTEGER number PK
        TEXT state
        INTEGER merged
        INTEGER last_comment_id
        DATETIME last_comment_updated_at
        INTEGER comments_baselined
        DATETIME item_updated_at
        DATETIME seen_at
    }

    forge_events {
        INTEGER id PK
        TEXT platform
        TEXT host
        TEXT owner
        TEXT repo
        TEXT item_type
        INTEGER number
        TEXT item_key
        TEXT event_type
        TEXT dedupe_key
        TEXT payload
        DATETIME read_at
        DATETIME created_at
    }

    forge_pipeline_runs {
        TEXT platform PK
        TEXT host PK
        TEXT owner PK
        TEXT repo PK
        INTEGER run_id PK
        DATETIME seen_at
    }

    forge_sync_state {
        TEXT platform PK
        TEXT host PK
        TEXT owner PK
        TEXT repo PK
        DATETIME issue_watermark
        DATETIME pr_watermark
        DATETIME updated_at
    }

    notifications {
        INTEGER id PK
        TEXT event_id
        TEXT kind
        TEXT event_type
        TEXT title
        TEXT body
        INTEGER project_id
        TEXT session_id
        TEXT task_id
        TEXT execution_id
        TEXT forge_item_key
        TEXT agent_id
        TEXT created_at
    }

    pending_events {
        INTEGER id PK
        TEXT event_id
        TEXT event_type
        TEXT payload
        DATETIME expires_at
        DATETIME created_at
    }

    dingtalk_subscribers {
        INTEGER id PK
        TEXT user_id
        TEXT conversation_id
        TEXT user_name
        TEXT source
        DATETIME created_at
        TEXT last_session_id
    }

    feishu_subscribers {
        INTEGER id PK
        TEXT user_id
        TEXT chat_id
        TEXT user_name
        TEXT source
        DATETIME created_at
        TEXT last_session_id
    }

    wechat_subscribers {
        INTEGER id PK
        TEXT user_id
        TEXT conversation_id
        TEXT user_name
        TEXT source
        TEXT context_token
        DATETIME created_at
        TEXT last_session_id
    }

    group_pending_bcc {
        INTEGER id PK
        TEXT group_id
        TEXT target_name
        TEXT content
        TEXT sender_role
        TEXT sender_name
        DATETIME created_at
    }

    message_clusters_cache {
        INTEGER id PK
        TEXT representative
        TEXT variants
        INTEGER total_count
        INTEGER representative_count
        INTEGER sort_order
        DATETIME created_at
    }

    message_clusters_meta {
        INTEGER id PK
        TEXT mode
        TEXT progress
        TEXT phase
        INTEGER msg_count
        INTEGER cluster_count
        INTEGER elapsed_ms
        TEXT error_msg
        DATETIME updated_at
    }

    forwarded_ports {
        INTEGER local_port PK
        INTEGER port
        TEXT host
        TEXT name
        TEXT protocol
        TEXT direction
        TEXT source
        TEXT target_kind
        TEXT device_id
        TEXT serial_spec
        DATETIME created_at
        INTEGER enabled
    }

    terminal_quick_commands {
        INTEGER id PK
        TEXT label
        TEXT command
        INTEGER hidden
        INTEGER auto_execute
        INTEGER sort_order
        INTEGER project_id
        DATETIME created_at
        DATETIME updated_at
    }

    terminal_command_history {
        INTEGER id PK
        TEXT command
        INTEGER project_id
        INTEGER use_count
        DATETIME last_used_at
        DATETIME created_at
    }

    terminal_key_config {
        INTEGER id PK
        TEXT type
        TEXT key_id
        INTEGER sort_order
        DATETIME created_at
        DATETIME updated_at
    }

    chat_quick_send {
        INTEGER id PK
        TEXT label
        TEXT command
        INTEGER sort_order
        INTEGER project_id
        DATETIME created_at
        DATETIME updated_at
    }

    schema_migrations {
        TEXT name PK
        DATETIME applied_at
    }

    rag_chunks {
        INTEGER id PK
        TEXT session_id
        INTEGER message_id
        TEXT chunk_text
        TEXT chunk_text_segmented
        INTEGER chunk_index
        INTEGER token_count
        BLOB embedding
        INTEGER has_embedding
        INTEGER embedding_dim
        INTEGER needs_resegment
        INTEGER project_id
        TEXT backend
        TEXT role
        TEXT agent_id
        DATETIME created_at
    }

    chat_sessions ||--o{ chat_history : "session_id logical"
    chat_sessions ||--o{ chat_sessions : "group_id 群→成员行 logical"
    chat_sessions ||--o{ group_pending_bcc : "group_id logical"
    chat_sessions ||--o{ queued_messages : "session_id logical"
    chat_sessions ||--o{ chat_recommendations : "session_id logical"
    chat_sessions ||--o{ btw_questions : "session_id logical"
    chat_sessions ||--o{ session_shares : "session_id logical"
    chat_sessions ||--o{ session_tag_links : "session_id logical"
    chat_sessions ||--o{ file_shares : "project_id logical"
    chat_history ||--o| chat_metadata : "message_id 1:1 无外键（独立台账）"
    chat_history ||--o{ chat_tool_calls : "message_id CASCADE 1:N"
    chat_history ||--o{ chat_thinking : "message_id CASCADE 1:N"
    chat_history ||--o| tts_summaries : "message_id logical"
    scheduled_tasks ||--o{ task_executions : "task_id logical"
    session_tags ||--o{ session_tag_links : "tag_id CASCADE"
    agents ||--o{ chat_sessions : "agent_id logical"
    agents ||--o{ scheduled_tasks : "agent_id logical"
    projects ||--o{ chat_sessions : "project_id logical"
    projects ||--o{ recent_projects : "project_id logical"
    projects ||--o{ project_forges : "project_id logical"
    rag_chunks }o--|| chat_history : "message_id app-level"
```
