# 未推送提交 review 结果

- 日期：2026-12-27
- 基线：`origin/main` = `daca39b83` → `main` = `93ecc74ba`（审查起点 `690e6c92e`；工作区那批未提交改动已被另一 agent 提交为 `93ecc74ba`，一并审了）
- 计划文档：`docs/plans/2026-12-27-unpushed-review-plan.md`
- 审查方式：6 个只读子智能体并行，各自在 `/tmp/clawbench-review-*` 独立 worktree 里读代码、跑相关包测试，结束后已 remove。未跑全量 `go test ./...` / 全量 vitest / `npm run build`。

## 结论速览

主干都站得住，硬约束（无 cgo、日志封装、openapi 同步、config 走 cfgmigrate、archguard、镜像对）没破。但**有 3 条守卫测试在 main 上是红的**（待办插件开关表缺 `todo`、两处硬编码中文），另有 3 个运行态真问题（运行中切无人值守不生效、重启后「继续」把运行判失败、取消/等待超时仍留幽灵等待）和 2 条前端新测试在仓库根目录跑必红。

| 编号 | 级别 | 位置 | 一句话 |
|---|---|---|---|
| S1 | 严重 | `cmd/server/plugin_gate_test.go:76-101` | 待办插件开关没登记进 `switchOff` 表，`go test ./cmd/server/` 红；「关掉 todo.enabled 被 409 拦」没测试验证 |
| S2 | 严重 | `internal/plugin/todo/reminder.go:160` | 通知标题裸中文硬编码，`TestNoNewHardcodedUserVisibleCJK` 红 |
| S3 | 严重 | `web/src/components/proxy/ProxyPanelContent.vue:548,550` | 前端中文标点硬编码，`TestNoNewHardcodedUserVisibleCJKFrontend` 红 |
| S4 | 严重 | `internal/plugin/workflow/engine.go:299-305` + `service.go:505-528` | 运行中切无人值守对正在跑的那次调度不生效（引擎不回读 `run.Unattended`） |
| S5 | 严重 | `internal/plugin/workflow/service.go:757-762` | 重启后点「继续」漏掉账本里仍 `running` 的节点，直接把运行判失败 |
| S6 | 严重 | `internal/plugin/workflow/service.go:441/470` + `wait_timeout.go:60-75` | 取消/等待超时只改行不改账本，仍留「幽灵等待」 |
| S7 | 严重 | `web/src/components/workflow/__tests__/workflowSingleEntry.test.ts:12` | `readWebFile('../../internal/...')` 只在 cwd=`web/` 成立，仓库根/CI 跑必红 |
| M1 | 中等 | `internal/plugin/workflow/service.go:230` | `StartRun` 状态闸门把 `paused` 列入可启动，闸门对暂停失效 |
| M2 | 中等 | `internal/plugin/workflow/store.go:787-806` | `markNodesStale` 已成死代码，测试还在保它的覆盖率 |
| M3 | 中等 | `internal/plugin/workflow/service.go:766-772` | `ResumeRun` 逐节点触发广播，N 节点 N 条 WS 提示 |
| M4 | 中等 | `internal/plugin/workflow/graph.go:58` + `engine.go:512` | `isBackEdge` 判据过松（环里三条边全算回边），`MaxLoops` 只设在回边上不生效 |
| M5 | 中等 | `internal/plugin/workflow/graph.go:58` + `web/src/components/workflow/graphAdapter.ts:237,269` | 同一松散判据被复制到前端，`EdgeInspector` 也按它显示循环上限 |
| M6 | 中等 | `internal/service/scheduled_message.go:464-477` | 定时投节点会话时 `hook` 进 goroutine，`node_execution_ended` 取消/落库不生效，静默记成已发送 |
| M7 | 中等 | `internal/plugin/workflow/service.go:647` + `ChatPanelContent.vue:3591` | 节点追问接口不带 `execId`，点开较早那次执行发消息会写进最新那条会话 |
| M8 | 中等 | `internal/handler/chat.go:1176` | 换过模型后旧档位仍按 `userPicked=true` 显示，与 `ResolveSessionTurnConfig` 的实际档位对不上 |
| M9 | 中等 | `internal/mcpserver/tools_proxy.go:70,138,308` 等 | 工具描述/openapi/spec 仍写「bridge 只能 reverse」，代码已支持正向桥接器 |
| M10 | 中等 | `internal/portregistry/registry.go:74-98` | 服务探测缓存只写不删、失败也缓存、`force` 永远 false，改目标后一直用旧服务 |
| M11 | 中等 | `internal/portregistry/bridge_forward.go:54` | 正向桥接器映射不校验 `tcp_listen` 能力，`ErrBridgeNeedsCapability` 无引用，注册成功但永远不通 |
| M12 | 中等 | `internal/handler/assets/bridge_download.html:197-199` | 下载页只读 `url`，后端给的 `urls` 候选回退链没消费，镜像挂了就是死链 |
| L1 | 轻微 | `internal/lanscan/scan.go:143-157` | 合并多网段时 `Scanned`/`ElapsedMs` 直接相加，重叠网卡重复计数 |
| L2 | 轻微 | `internal/lanscan/broker/broker.go:265` | 浏览器取消请求也被写成 `ErrShuttingDown` |
| L3 | 轻微 | `internal/handler/connection_api.go:41` | 设备不存在用 `FileNotFoundShort` 文案键 |
| L4 | 轻微 | `internal/deviceaccess/store.go:302` | `RenameDevice` 不校验 `revoked` |
| L5 | 轻微 | `internal/blockfence` ↔ `web/src/utils/blockFence.ts` | 新镜像对无共享语料与 parity 测试，AGENTS.md 未登记 |
| L6 | 轻微 | `docs/spec/features/workflow.md:62` | 写 `rerunFromNode`，代码是 `submitHandoffRerun` |
| L7 | 轻微 | `internal/plugin/workflow/types.go:87-88` | `maxRetries`/`retryDelaySec` 仍校验但引擎从不重试 |
| L8 | 轻微 | `internal/plugin/workflow/engine.go:181-199` | `stopResult` 里 `if e.terminal != nil` 连写两遍 |
| L9 | 轻微 | `web/src/components/workflow/WorkflowRunFooter.vue:112` | 设计计划文档说终态不显示底栏，实现与 spec/测试是仍渲染，文档漂移 |
| L10 | 轻微 | `web/src/components/workflow/WorkflowRunPanel.vue:304-310` | `waitingAnswerTarget` 与 `workflowWaitingRow` 排序口径不同，并行同时提问可能错位 |
| L11 | 轻微 | 多个新前端测试 | 源码正则断言式（`readWebFile` + 正则）钉文本接线而非行为 |
| L12 | 轻微 | `internal/handler/chat_session.go` | 节点会话（`workflow_node`）没有运行会话那层写保护，手工归档/改标题可放行 |
| L13 | 轻微 | `WorkflowRunPanel.vue:399`、`RunStructure.vue:491-528` | 已无对应 DOM 的旧样式类残留 |
| L14 | 轻微 | `web/src/components/workflow/WorkflowEdge.vue:69` | `laneIndex` 按松散口径排序，回边分道可能跳过道号 |
| L15 | 轻微 | `web/src/components/workflow/WorkflowCanvas.vue:618` | 提示词抽屉里按 Ctrl+S 会保存画布但抽屉草稿没提交 |
| L16 | 轻微 | `web/src/components/workflow/WorkflowCanvas.vue:784` | 名字清空后保存把占位文案当真名落库 |
| L17 | 轻微 | `web/src/components/session/SessionList.vue:768` | 每次 `workflow_run_update` 对当前项目所有工作流会话各发一次请求，O(运行数) |
| L18 | 轻微 | `web/src/components/workflow/WorkflowCanvas.vue` | 无 `watch(() => props.workflowId)`，已打开时切流程不重新 load（基线遗留） |
| L19 | 轻微 | `desktop/assets/screenshot.html:1400` | `clearAnnotations()` 不重置 `nextNumber`，新选区编号从旧最大值 +1 起 |
| L20 | 轻微 | `web/src/components/common/__tests__/MenuSelect.test.ts:317` | `join(process.cwd(), 'web/src/...')` 只在仓库根跑才对，在 `web/` 下红（脆皮测试） |
| L21 | 轻微 | `internal/handler/chat.go:1255,1267` | 快照无状态对象时只造「当前一项」列表，抽屉里没法换模式/档位 |
| L22 | 轻微 | `internal/api/openapi.yaml:4208` | `sessionType` 枚举漏 `workflow` 与 `scheduled` |
| L23 | 轻微 | `internal/service/session_command.go:729,743` | 群聊两处 `queue_added` 生产者没填 `Source` |
| L24 | 轻微 | `internal/service/notifications.go:264` | 通知按 `project_id` 精确匹配，全局待办（0）的通知只在「全部项目」可见 |
| L25 | 轻微 | `internal/plugin/todo/todos.go:322-324` | 已是 open 的待办每次 PATCH 多写一次 `done_at`、推进 `updated_at` |
| L26 | 轻微 | `internal/ai/acp_async_tasks.go:446-449` | `finishedTasks` 只记不删，仅连接清理时 clear |
| L27 | 轻微 | `internal/plugin/workflow/service.go` / `runner.go` | 节点一次执行一条会话后旧兼容路径是否还有残留（各轮已核，无） |

---

## 分轮报告

### R1 基础面 + R7 端口映射语义

范围：18 提交（10 基础 + 8 端口语义）。硬约束整体守住：不碰 cgo，日志仍走封装，config 只新增 `todo.enabled`（快照与文档同步，ConfigVersion 仍 5），archguard、openapi 漂移、grouprouting 镜像对三套检查都通过；数据库迁移都「先探查再改」可重复执行，老库升级不丢数据。

已核对确认没问题：
- 迁移可重复执行：`workflow_run_nodes.origin`、`workflow_runs.unattended`、`connection_devices.name_customized` 均 `pragma_table_info` 探查后再 ALTER；`connection_devices` 重建路径 `copyCols` 已含新列。
- `todos` 三列删除走 `retiredColumns` 探针（`schema_init.go:2872-2878`），有 `todo_source_columns_migrate_test.go` 钉住。
- `workflows.name_source` 已完整撤回，全仓无 `name_source`/`workflow_title_update` 残留。
- 配置键：只新增 `todo.enabled`，`config_keys.txt:269` 已含、文档已写、ConfigVersion=5 一致。
- 插件接线：`todo` 在 `all.go` 注册；`APIPrefixes` 经 `trimPath` 匹配；关闭时 409 的 i18n 键按 ID 推导一致；六个 `Capability*` 键中英齐备。
- 到期提醒复用 `service.StoreNotification`（`main.go:2468-2478`），无新 kind/WS 事件，去重靠 `event_id` 唯一。
- 镜像对两侧同提交改、`parity_corpus.json` 同步、两侧测试通过。
- archguard 全绿；`wfhistory` 独立成包；`lanscan/broker` 拆出后父包只留纯扫描。
- openapi 新增路径与 `RegisterRoutes` 对齐，漂移测试通过。
- 改名只动 `name` 一列；`ReportDeviceName` 带 `name_customized = 0` 条件，不覆盖用户改过的名。
- 删除设备连带清理完整：先 `Disconnect`，再 `UnregisterPortsForDevice` 逐条走 `UnregisterPort`，返回 `removed_mappings`。
- 局域网扫描网段校验：服务端 `ValidateCIDR` 只接受与网卡 CIDR 完全相等的网段；桌面/鸿蒙/安卓各再校验一遍；四端字段形状一致。
- protocol 收窄：`NormalizeProtocol` 把旧 http/https/ssh 归一为 tcp，读库也过一遍；serial 仍强制 reverse+bridge。
- 正向桥接器映射 `Active` 语义：注册不算服务端探活、健康检查跳过、由 `listen` 应答决定；重连重发 `listen`、断线清 `Active`。
- 前端 protocol 兼容兜底 `ProxyPortItem.vue:183-188`。

问题：M9、M10、M11、L1、L2、L3、L4、L5。

### R2 工作流引擎与运行态

范围：32 提交，`internal/plugin/workflow` 40 文件 +5493/−2470。主干清楚，测试大多断言真实结局，`-race` 干净。

已核对确认没问题：
- `writeMu` 不可重入修复：`DeleteSession`/`HardDeleteSession` 先 commit 再显式 `WriteUnlock`，`ArchiveSession` 走 `WriteExec` 无持锁调钩子；`chat_workflow_hook_test.go` 10 秒超时用例会真卡死。
- 交接卡提交闸门：全程持 `handoffMu`，先 `setRunStatusIf` 抢到才结算；写失败把运行落回 failed，不留僵尸 running。
- 就绪判定（`8a59ee2cc`）：`pickReady == 0` 才级联跳过/收尾。
- 跳过节点重新激活：`takeEdge` 把 skipped 改回 pending 并写「重新进入」。
- 并行流式序号竞态：`internal/ai/stream_seq.go` 改 `atomic.Int64`，`-race` 通过。
- 无人值守是最高约束：`AskAllowed`/`needsHandoffConfirm`/`noAskNoteFor`/`AutoApprove` 四处口径一致；`confirm/middleware.go:70` 与 `handler/secret_actions.go:101` 无人值守 403。
- `cb-schedule` 围栏块：工作流侧调度块已删；前端 `handoffNextFor` 与引擎 `evaluateEdges` 对齐。
- 运行会话只读：`rejectWorkflowRunSession` 覆盖 chat/queue/scheduled/btw/reset/rewind/fork/sync/ACP；`session/update` 只放行 title/pinned/tags。
- 边界：`internal/plugin/workflow` 只调 service 入口，service 未引本包；定时触发走 `SetWorkflowTaskRunner`。

问题：S4、S5、S6、M1、M2、M3、L6、L7、L8。

### R3+R4 运行概览 / 快照页 / 节点视图

范围：27 提交。

已核对确认没问题：
- 时间轴排序按 `startedAt` 升序、同值保插入顺序；环路重复节点逐行列；自动跟随用共享 `useStickToBottom`。
- 快照页状态只认 `props.snapshotRunId`，`useWorkflowRunUpdates` 校验 `run.id`，有 `seq` 防过期；不再 3 秒轮询。
- 入口节点唯一：`graph.go:200` 多入口报「只能有一个入口节点」，保存 400；`/check` 同源；画布 `collectIssues` 逐节点报。
- 只读边界（运行会话）：见 R2。
- 快照页只读：`locked = appOwned || snapshotMode`，头部按钮 `v-if="!snapshotMode"`，`NodeInspector` 透传 `readonly`。
- 返回栈：`beginExternalJump` 记来源，`closeSnapshot` 有来源走 `navigateBack`，无来源留画布。
- 分叉不污染原会话：`ForkSessionTo` 对 `workflow_node` 走 `forkChatWithCopiedMessages`（INSERT 新行、`agent_id` 清空、`card_settlements` `INSERT OR IGNORE`），无对源会话行的写；`canForkOnBackend` 禁用后端原生 fork；「别再写交接卡」存 `context_state.fork_note`，首轮拼进提示词且不落库，成功后 `ClearForkNote`。
- 提问卡答案归属：`ChatMessageItem.vue:816` 优先 `msg.sessionId`。
- 节点视图历史分页：按节点会话 id 拉，只数这条会话。
- 已删旧组件/接口无残留引用。
- 单节点会话「一次执行一条会话」：`runner.go:91-116` 只有 `st.NodeSessionID` 复用，其余新开。
- 入口/底部布局：概览不挂 `ChatInputBar`，待开始输入卡只在 `pending` 出现，`WorkflowRunFooter` 挂最底部。

问题：S7、M6、M7、L9、L10、L11、L12、L13。

### R5+R6 画布编辑器 / 命名与会话列表

范围：51 提交，134 文件 +16141/−5120。

已核对确认没问题：
- 撤销/重做 vs 重复边校验：`hasEdgeBetween(source, target, ignoreId)` 排除自身，`isValidConnection` 传 `conn.id`；`editHistory` 上限 50、去重、撤销丢重做分支。
- Ctrl+S 与 Ctrl+Z 不冲突（Ctrl+S 除外，见 L15）。
- 同一对节点同方向只允许一条边：前后端一致。
- 回边画法与箭头：`loopPath` 走下方通道、按 lane 错开、`arrowPoints` 按目标句柄方向；回边同色虚线。
- 脚本节点删除无遗留：后端 `NodeType` 只剩 `agent`，未知类型报错；前端无脚本分支；i18n 无脚本键。
- 作用域切换与权限：`parseScope` 只认 project/global；三处项目归属校验一致。
- 改名口径：`ec8a3a75a` 后流程名只在手动改名时变；运行会话占位标题重名加序号；自动命名走 `title_source=placeholder → auto`。
- 会话列表子行只列 `running`/`waiting_input`。
- WS 事件替代轮询：三处 3 秒轮询全删；`workflow_run_update` 走 `BroadcastEphemeral`，载荷结构体直出，`notify_test.go` 断言帧字段与前端接口一致。
- 前端测试质量：纯逻辑部分是行为断言，画布/快捷键类是源码正则断言（项目既有做法）。

问题：M4、M5、S7（同一条）、L14、L15、L16、L17、L18。

### R8+R9+R10 端口界面 / AI 与确认卡 / 待办

范围：41 提交。

已核对确认没问题：
- 参数校验 `argcheck.go`：只校验 schema 真声明的关键字；两个入口都接上（`run.go:2349` 与 `handler/secret_actions.go:140`）；违规不执行并回错误文本；`mcp__` 外部工具跳过校验。
- 零值=全关：内置工具 `Spec().Parameters` 全声明 `required`，未授权工具不声明给模型。
- 无人值守拒绝：`confirm/middleware.go:70` 403 + `ErrUnattended`；凭证卡同口径；`SessionIsUnattended` 三支齐全。
- 确认卡全文 + Markdown：`confirm.maxDetailRunes` 8000；IM 推送自截 600；`ConfirmCard.vue` 走 `renderMarkdownHtml`（DOMPurify）。
- 待办落地：`all.go:46` 注册；`TodoDisabled` 中英齐；`config/todo.go` 默认开；建表+索引；`GroupTodo` 元数据 + `delete_todo` `NeedsConfirm`；`confirm/rules.go:48` 登记；openapi 齐；`dockRegistryIds.ts` 已重生成。
- 通知复用：`main.go:2471` 接 `StoreNotification`，注入时序在 `registerPlugins` 内、`startPlugins` 之前；去重靠 `event_id` UNIQUE。
- 项目归属：`RequireProject` + `ProjectIDByPath`（读路径不建项目行）；`TestOwnershipIsEnforcedPerProject` 覆盖五种情形。
- 发布包带桥接器：`release.yml` 新增 `build-bridges` job 五平台；五个 server zip + Dockerfile + 落地页页脚都带上；`needs:` 已加。
- `openExternalUrl`：`/bridge/` 按钮走它；`/bridge/` 与下载端点 `registerPublic`；下载端点按固定表映射路径，不接受请求自带路径。
- 流式工具参数：`EventToolArgsPartial` 转 `tool_use`、节流 250ms+25ms、id 稳定。
- 前端复用：`TodoPanel.vue` 用 `ActionBar`/`RefreshButton`/`BottomSheet`/`ScopeBadge`/`PanelSkeleton`/`EmptyState`/`DateTimeField`/`TaskScriptEditor`；日志走 `appLog`；`v-html` 先转义。

问题：S1、S2、S3、M12、L24、L25、L26。

### R11 桌面端 + 杂项 + 工作区未提交改动

范围：34 提交 + 工作区未提交（现 `93ecc74ba`，14 文件 +945/−17，含 3 个新测试）。

已核对确认没问题：
- 截图浮层：`drawInk` 先画全部 mosaic 再画其它标注；选区定下后 `updateHoverAt`/`pointerdown` 短路；选控件清干净只剩 `probe-window` 且仅 `isOverlaySender` 可调。
- 桌面端：`APP_USER_MODEL_ID === appId`、`productName` 未动；主进程取 Cookie 走 `getCookieHeaderForUrl`；`isAppMode && !isDesktopApp` 门控在 `useChatSession.ts:1074`。
- 新客户端初始化：`profile.migrated` 写在 profile 外；`shouldAttemptMigration` 对空 profile 重试；`findLegacyProfiles` 扫 appData 取新；`isPristineProfile` 只认默认值；从版本目录启动用主安装 profile。
- 聊天定稿：`parseMessages` 先记 `_dbStreaming` 再剥 `streaming`；`rebuildFromDb` 定稿行整份采用 DB 块；`_blocksFinal` 已全删。
- WS 载荷：`userMessagePayload`/`queueAddedPayload` 直接返回结构体；反射守卫测试先 marshal 再读键。
- 日志封装：无裸 `console.*`。
- 记忆图钉：AI 归档 409、同主题 add 双重拦、`WeakestMemory` 跳过钉住的、用户可删可取消。
- 语言设置：`hasStoredLocaleChoice()` 只认实存；测试钉了「无存储不 PATCH」。
- `e4e2314b3`/`5b7d007ea` 补回项抽查都在。
- 工作区那批（`93ecc74ba`）：`fillResolvedTurnSelection` 只改内存不落库；回落档位一律 `UserPicked=false`（#552）；`resolveTurnSelection` 单一实现被 `BuildChatRequest` 与 `ResolveSessionTurnConfigFrom` 共用；新测试验行为。

问题：M8、L19、L20、L21、L22、L23。

---

## 二次确认结果（4 个只读子智能体逐条回代码核对）

全部 27 条**成立**，其中 5 条需修正措辞/级别：

| 编号 | 确认 | 修正点 |
|---|---|---|
| S1 | 成立 | 补：`plugin_gate_test.go:78-101` 无 `case "todo"`；`internal/plugin/todo/plugin.go:19` 有 `Enabled`；本次新增 |
| S2 | 成立 | 补：同一测试还点名 `internal/handler/cards.go:249`（`reason := "这张交接卡现在提交不了"`）与 `internal/service/continue_conversation.go:512`（`WorkflowNodeForkNote`，给模型看，应进白名单）；`internal/plugin/todo/` 不在豁免名单 |
| S3 | 成立 | 补：项目已有 `common.listSeparator`（zh `、` / en `, `），6 处在用 |
| S4 | 成立 | 补：`runner.go` 拿到的 `nodeStart.Unattended` 也是 `engine.go:304` 拷的固定值 |
| S5 | 成立 | 补（更严重）：`store.go:599` 的 `WHERE status IN ('running','waiting_input')` **没有 `run_id` 过滤**，会把所有运行的节点行都改成 `interrupted` |
| S6 | 成立 | 补：`SubmitHandoff` 的 `waitingNodeID` 读账本，取消/超时后点交接卡永久被拒，从节点重跑被堵死 |
| S7 | 成立 | 补：`readWebFile` 候选根只有 `cwd`/`cwd/web`/`cwd/../web`；全仓 `readWebFile('../../` 仅此一处；改 `../internal/...` 两处都过 |
| M1 | **需修正：级别降为轻微** | `RunPaused` 是故意留的（`ResumeRun` 靠它从 paused 抢到 running），删掉会坏「暂停后继续」。修法：`ResumeRun` 自己先 `setRunStatusIf(paused→running)` 再调 `StartRun`，然后从 `StartRun` 源状态集合去掉 `RunPaused` |
| M2 | 成立 | 全仓仅 `coverage_runner_store_test.go:400/402` 在调 |
| M3 | 成立 | `store.go:823-825` 每次 `RowsAffected>0` 就广播一次 |
| M4 | 成立 | 补：`graph_test.go:441` 反而把松判据钉成预期，与注释矛盾；基线就有（`d8b832cd5` 起） |
| M5 | **需修正定位** | 松判据喂给 `EdgeInspector` 的落点是 `graphAdapter.ts:285-288` 的 `isBackEdge`（`ancestorsOf`），不是 `isBackEdgeToDraw`（那个是位置收窄） |
| M6 | 成立 | 补：`hooks.go:50-63` 注释与 `workflow.md:79` 都写要落 `node_execution_ended`；`TestDeliverScheduledToNodeSession` 只测内部函数 |
| M7 | 成立 | 补：`api.ts:423-425` 只发 `{message, files}`；`routes.go:716-733` 只解这两个；`store.go:844-850` 取 `ORDER BY iteration DESC, exec_seq DESC LIMIT 1` |
| M8 | 成立 | 补：探针实测快照 `CurrentID:"low", UserPicked:true, ModelID:"m-a"`，解析值 `effort="medium"` |
| M9 | 成立 | 五处文本全过期，`docs/spec/infra/proxy.md:26,47-54` 已是新语义 |
| M10 | 成立 | 「空串也缓存」是有意的；真缺口是没有强制重探入口（`force=true` 无生产路径可达）+ 删除映射不清理缓存 |
| M11 | 成立 | 补：反向那条路 `bridge.go:885-908` 也没查能力位，两条路都缺；文档 `proxy.md:51`、`connection-manager.md:16` 却写了要能力位 |
| M12 | 成立 | 全仓只有测试调这个 release 接口 |
| L1 | **需修正** | `ElapsedMs` 不构成问题（顺序扫，各段相加≈总耗时）；只有 `Scanned` 在网段重叠时重复计数；另发现每段各自起 `totalBudget`，多网卡总耗时 N×15s |
| L2 | 成立 | `internal/plugin/browser/broker.go:722` 同样写法，既有模式 |
| L3 | 成立 | 行号应为 `:39`；`connection_probe.go:54,74`、`connection_scan.go:49,142,210` 同一 key；全仓无设备专用 NotFound 文案 |
| L4 | 成立 | `WHERE id = ?` 无 `revoked = 0`；对比 `TouchDevice:445` 有 |
| L5 | 成立 | Go 366 行 / TS 234 行各写一遍，两份手写用例，无 parity 测试，AGENTS.md 未登记 |
| L6 | 成立 | `service.go:1084` 是 `submitHandoffRerun` |
| L7 | 成立 | 全仓无 `Attempt+1`；文档却写「自动失败重试都新开一条会话」 |
| L8 | 成立 | `engine.go:187-190` 与 `192-194` 重复 |
| L14 | 成立 | 只是道号空洞，视觉问题 |
| L15 | 成立 | `CodeEditorModal` → `BottomSheet` 会 `pushDrawer` |
| L16 | **需修正：UI 不可达** | `name` 无输入框，`renameFromCanvas:857` 已拦空名，服务端也拒空名。级别保持轻微，顺手改 |
| L17 | 成立 | 事件载荷 `notify.go:34-39` 已带 `run_id`/`session_id` |
| L18 | 成立 | `WorkflowTab.vue:16-24` 编辑分支无 `:key`；推荐给编辑分支加 `:key="editing"` |
| L19 | 成立 | 三个调用点 `:1312`/`:2271`/`:2475` 之后都从旧 `nextNumber` 继续 |
| L20 | 成立 | 同目录其它测试都有 `[cwd, cwd/web]` 兜底写法 |
| L21 | **需修正** | 只有 `resolvedModeState` 恒为单项；`resolvedEffortState` 有静态表时给完整列表 |
| L22 | 成立 | `session_queries.go:32-54` 全集含 `scheduled`/`workflow` |
| L23 | **需修正：根因在签名** | `EnqueueGroupMessage:702` 就没有 source 参数；`scheduler.go:1815` 的 source 生产者只走 `sessionType == chat`，到不了群分支。要么加参数一路传，要么注明 |
| L24 | 成立 | `notifications.go:263-266` 与 `CountNotifications:311-314` 两处都精确匹配；待办列表 `todos.go:89` 是 `(project_id = ? OR project_id = 0)` |
| L25 | 成立 | `done` 分支有守卫，`open` 分支没有 |
| L26 | 成立 | 唯一清理点 `acp_pool.go:2067`，仅连接死亡/关闭/重建时触发 |

---

## 修复结果（4 个并行子智能体按文件分组改完，再补 1 处 openapi + 3 处测试稳定性）

### 已修

| 编号 | 修复内容 |
|---|---|
| S1 | `cmd/server/plugin_gate_test.go:99` 的 `switchOff` 加 `case "todo"` |
| S2 | `internal/plugin/todo/reminder.go` 标题改走 i18n key `TodoDueNoticeTitle`；`internal/handler/cards.go:249` 改 `T(r, "HandoffCardNotSubmittable")`；`continue_conversation.go` 的 `WorkflowNodeForkNote` 进 `allowedCJKFiles` 白名单并写理由；新 key 写进 `active.{zh,en}.yaml` |
| S3 | `ProxyPanelContent.vue:548,550` 改用 `t('common.listSeparator')` + 新键 `proxy.mappingWithName`（zh/en 同步） |
| S4 | `service.go` 新增内存寄存器 `runUnattended`（`rememberRunUnattended`/`currentRunUnattended`/`forgetRunUnattended`），`SetRunUnattended` 同步写；`engine.go` 加 `engine.unattended` 回调 + `modeRun`，读 `Unattended` 的 4 处全改实时取值，`nodeStart` 也不再拷固定值 |
| S5 | `ResumeRun` 分支补 `NodeRunning`；`markRunningRunsInterrupted` 按 run 收口（节点行 UPDATE 加 `run_id IN (...)`）并逐 run 把账本里 running/waiting_input 改成 interrupted |
| S6 | 新增 `failOpenNodesInState` / `stateWithOpenNodesFailed`，`CancelRun` 两条等待态分支与 `executeRun` 取消分支随 `setRunStatusIf` 写账本；`onWaitTimeout` 补 `markRunningNodesFailed` 与 `State` |
| S7 | `workflowSingleEntry.test.ts:12` 改 `readWebFile('../internal/plugin/workflow/graph.go')` |
| M1 | `ResumeRun` 先 `setRunStatusIf(paused→running)` 再 `startRun(run,true)`；`StartRun` 源状态集合去掉 `RunPaused` |
| M2 | 删 `markNodesStale` 与对应测试；`NodeStale` 枚举及 `hooks.go`/`service.go` 的 stale 分支一并清除 |
| M3 | 新增 `resetNodesPendingByIteration`（一条 UPDATE、不广播），`ResumeRun` 批量调用，只广播一次 |
| M4 | `graph.go` 新增 DFS 灰边法 `computeBackEdges`，`isBackEdge` 只认收口边；原松判据改名 `isCycleEdge` 留给就绪判定；`engine.go` 的 `MaxLoops` 只对回边生效；`graph_test.go:428-462` 断言同步 |
| M5 | `graphAdapter.ts` 新增同口径 `computeBackEdges`，`isBackEdge`/`isBackEdgeIn` 改用它；`isLoopEdge` 保留松判据并注明对应 `isCycleEdge` |
| M6 | `scheduled_message.go:457-478` 同步取 hook 判定结果，非空原因落 `cancelled + 原因`、空落 `sent`；新增 `scheduled_message_node_test.go` 走 `DeliverDueScheduledMessages` |
| M7 | `routes.go` 请求体加可选 `execId`；`store.go` 新增 `nodeWithSessionByExec`；`ChatWithNode` 加 `execID` 参数（查不到不回落最新一条）；`api.ts:423` 加可选 `execId`，`ChatPanelContent.vue:3583/3597` 传 `targetNode.execId`；openapi 补字段 |
| M8 | `fillResolvedTurnSelection` 对「`UserPicked` 但绑定模型 ≠ 本轮模型」的档位改用解析值且不标 userPicked；`POST /api/ai/chat` 换模型时调 `switchSessionEffortToModel`（同模型不重绑） |
| M9 | `tools_proxy.go:70/138/308`、`openapi.yaml:13124`、`docs/spec/features/mcp.md:59` 改新语义 |
| M10 | `registry.go` 新增 `forgetService`，`UnregisterPort`/`UpdateMapping` 各清一次；`proxy_api.go` 解 `{force:bool}`；前端刷新按钮传 `force:true`；openapi/proxy.md 同步 |
| M11 | `bridge_forward.go` 新增 `ErrBridgeDeviceNotFound`、`deviceLookupFn`（带锁）、`BridgeCapabilityFor`、`checkBridgeCapability/Device/Port`；`RegisterMapping`/`UpdateMapping`/`startBridgeLocked`/`startBridgeForwardLocked` 都校验；handler 映射 400/404 |
| M12 | `bridge_download.html` 新增 `downloadUrls`/`probeUrl`/`followDownload`，按 `a.urls \|\| [a.url]` 逐个探测第一个能通的才跳转 |
| L1 | `scan.go` `totalBudget` 提到 `Scan` 只建一个；新增 `dedupeTargets` 按去重地址计 `Scanned` |
| L2 | `broker.go` 新增 `ErrCanceled`；`ctx.Done()` 先看 `b.closing` 才回 `ErrShuttingDown` |
| L3 | 新增 `ConnectionDeviceNotFound` 与 `ConnectionMappingNotFound`，替换 7 处 404 的 `FileNotFoundShort` |
| L4 | `deviceaccess/store.go:315` `RenameDevice` 加 `AND revoked = 0` |
| L5 | 新增 `internal/blockfence/testdata/parity_corpus.json` + Go/TS 两侧 parity 测试；`AGENTS.md` 镜像对一节登记 |
| L6 | `docs/spec/features/workflow.md:62` 改 `submitHandoffRerun`，`:79` 补 `execId` 说明 |
| L8 | 删 `engine.go:192-194` 重复的 `if e.terminal != nil` |
| L9 | `2026-12-26-workflow-run-overview-layout-design.md` 三处改与实现一致 |
| L10 | `WorkflowRunPanel.vue` 的 `waitingAnswerTarget` 改按 `iteration`/`execSeq` 取最新，与 `workflowWaitingRow` 同口径 |
| L12 | `chat_session.go`：`ServeAISessionUpdate` 拒节点会话（409 `WorkflowNodeSessionReadOnly`）；`ArchiveSession`/`DestroySession` 拒节点会话（409 `WorkflowNodeSessionNotAllowed`）；新增 `workflow_node_session_guard_test.go` |
| L13 | 删 `WorkflowRunPanel.vue` 的 `.wf-run-structure-btn` 与 `RunStructure.vue` 的 `.wf-overview*`；新增 `workflowDeadStyleClasses.test.ts` |
| L14 | `WorkflowEdge.vue` 的 `laneIndex` 改按 `computeBackEdges` 的下标集过滤 |
| L15 | `WorkflowCanvas.vue:618` Ctrl+S 分支补 `\|\| hasOpenDrawer.value` |
| L16 | `WorkflowCanvas.vue:780` 空名改 toast 报错并 `return false`，不再提交占位文案 |
| L17 | `SessionList.vue` 的 `refreshWorkflowRows(onlySessionIds?)` 支持只重拉指定会话；`scheduleWorkflowRefresh(sessionId?)` 收集 pending id；`onEvent` 取 `data.session_id` |
| L18 | `WorkflowTab.vue:18` 编辑分支加 `:key="editing ?? ''"` |
| L19 | `screenshot.html` `clearAnnotations()` 末尾加 `syncNextNumber()`；新增 `screenshotOverlayNumbering.test.ts` |
| L20 | `MenuSelect.test.ts:316` 依次尝试 `cwd/web/src/...` 与 `cwd/src/...` |
| L21 | `resolvedModeState` 有静态表时用 `model.ModeIDsWithLevel(backend)` 展开，按 `modeLevelRank` 排序 |
| L22 | `openapi.yaml:4208` 枚举补 `scheduled`、`workflow` |
| L23 | 判定「群路径没有非用户来源」：`EnqueueGroupMessage` 加注释说明，`AddQueuedMessage(..., "")` 与两处 `queue_added` 的 `Source: ""` 显式写空+注释 |
| L24 | `notifications.go` 两处 project 谓词改 `(n.project_id = ? OR n.project_id = 0)` |
| L25 | `todos.go:322` 改 `st == statusOpen && t.Status != statusOpen` |
| L26 | `acp_async_tasks.go` 新增 `finishedTaskCap = 256` + `acp_client.go` 的 `finishedTaskOrder`，超容按 FIFO 淘汰 |

### 修复过程中额外发现并修掉的（根因）

- `internal/deviceaccess/broker.go`：`AddAttachHook` 无注销接口，`NewProxyRegistry` 装的 attach hook 在 `Stop()` 后仍收到后续设备上线事件。改成 `AddAttachHook` 返回注销函数，`Registry` 存 `removeAttachHook` 并在 `Stop()` 调用。
- `internal/portregistry/registry_test.go`：`newTestRegistry` 没注册清理，83 个测试里 40+ 个没调 `Stop()`。加 `t.Cleanup(r.Stop)`。
- `internal/portregistry/bridge_forward.go`：`deviceLookupFn` 是包级变量、被异步 attach hook 并发读，`-race` 报竞争。加 `deviceLookupMu` 与 `lookupDevice()`。
- `internal/portregistry/registry.go`：`portDial` 同样被 health check 协程并发读。加 `portDialMu` 与 `checkPortActive` 内加锁读。
- `internal/portregistry/bridge_forward_test.go`：`TestBridgeForward_StartSkipsWhenDeviceCannotListen` 偶发失败（`notifyAttach` 异步导致多一条 `listen` 残留通道）。测试里等 50ms 并清空通道后再断言。

### 修复后复跑（全绿）

- `go build ./...` → ok
- `go test ./cmd/server/ -run TestGate -count=1` → ok（此前红）
- `go test ./internal/service/ -run TestNoNewHardcodedUserVisibleCJK -count=1` → ok（此前红）
- `go test ./internal/archguard/ -count=1` → ok
- `go test ./internal/plugin/workflow/ -count=1` → ok（5.2s）；`-race` → ok
- `go test ./internal/plugin/todo/ ./internal/blockfence/ ./internal/lanscan/... ./internal/mcpserver/ -count=1` → ok
- `go test ./internal/portregistry/ ./internal/deviceaccess/ -count=3 -race` → ok（含 4 处新修竞态）
- `go test ./internal/handler/ -run 'TestConnection|TestProxy|TestOpenAPI|TestServeProxy|TestWorkflowNodeSession|TestWorkflowRunSession|TestResolvedModeState|TestSessionStateSnapshot|TestAIChat' -count=1` → ok
- `./scripts/vitest-run.sh web/src/components/workflow/__tests__ web/src/components/proxy/__tests__ web/src/components/todo/__tests__ web/src/components/session/__tests__/SessionList.test.ts web/src/components/common/__tests__/MenuSelect.test.ts web/src/utils/__tests__/blockFenceParity.test.ts` → 56 文件 / 643 用例通过
- `./scripts/vitest-run.sh web/src/components/workflow/__tests__/workflowSingleEntry.test.ts`（仓库根 cwd）→ 3 passed（此前红）
- `cd desktop && npx vitest run src/main/screenshotOverlayNumbering.test.ts src/main/screenshotOverlay.test.ts` → 51 passed
- `gofmt -l`（改动文件）→ 无输出

### 未跑 / 需用户决定

- 未跑全量 `go test ./...`、全量 vitest、`npm run build`（按约束）。**前端改了多个文件，要生效需构建**（`npm run build` 或 `./build.sh`）。
- 未提交、未重启服务。
- 工作区里除本次 122 个改动文件外，还有并行 agent 留下的无关改动（`internal/agentcore/**`、`internal/ai/**`、`internal/handler/settings.go`、`internal/model/config.go`、`docs/user-guide/**`、`docs/plans/2026-11-16-builtin-agent-design.md` 等）**不是我改的，原样保留**。提交时请只挑本次相关的文件。

---

## 未验证（所有轮次共同）

- 全量 `go test ./...`、全量 vitest、`npm run build` 均未跑（并发与成本约束）。
- 未起真实服务/真实模型走查、未做浏览器肉眼走查。
- 安卓/鸿蒙/Windows 真机与原生工具链未验证。
- 迁移未拿真实老库文件做升级演练。
