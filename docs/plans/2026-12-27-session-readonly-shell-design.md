# 会话只读壳：定时任务执行详情与归档会话查看

> 日期：2026-12-27
> 状态：**已实施**（2026-12-28）
> 相关规格：`docs/spec/features/scheduled-tasks.md`、`docs/spec/core/session-lifecycle.md`、`docs/spec/core/chat-flow.md`

## 1. 一句话

把「任务详情里的执行详情（`TaskExecDetail.vue`，1026 行）」删掉，点一条执行 = 切到那条会话；再给聊天面板加一个**只读壳**（顶部提示条 + 隐藏输入栏与会话菜单），让**归档会话**也能从会话检索里直接「查看」，不必先恢复。两件事共用同一个只读壳。

## 2. 现在的问题

### 2.1 定时任务执行详情是「内联版聊天面板」

`web/src/components/task/TaskExecDetail.vue` 自己干了一遍聊天面板的活：

- 取 `task_executions` 里那条 assistant 回复的 `content`，拼一个合成消息交给 `ChatMessageItem` 渲染；
- 复制了聊天面板的点击委托（代码块/表格头按钮、localhost 链接、表格行展开、已校验文件路径 → 代码链接预览、commit 注释、worktree 切换、文件打开）；
- 复制了工具详情抽屉（`useToolDetailDrawer`）、元数据弹窗、表格行弹窗、`useTaskExecStream` 实时流；
- 还挂着 `TaskScriptResultCard`、事件上下文卡（`eventUrl` / `eventSummary`）、取消按钮、继续对话按钮。

而一次执行**本来就是一条会话**（`session_type = 'scheduled'` 或 `'chat'` 或 `'workflow'`），消息就在 `chat_history` 里。聊天面板已经能渲染一切，这里又做了一遍。

### 2.2 归档会话只能先恢复才能看

三处故意的过滤导致归档会话在聊天面板里「看不见」：

| 位置 | 现在的行为 |
|---|---|
| `internal/store/session_reads.go:56` `GetSessionFullInfo` | 带 `AND s.archived = 0`；`GET /api/ai/chat?session_id=…` 先调它，归档会话直接 404 `SessionNotFound` |
| `web/src/composables/useChatSession.ts:830` | 收到 404 会清空当前会话并**自动切到另一条会话**（当成「会话被删了」） |
| `web/src/components/session/SessionSearchDrawer.vue:279` | 归档会话的底部按钮是「恢复会话」，不是「打开」；chunk 的「定位到该条消息」也特意对归档会话隐藏 |

另外一批读会话的查询都带 `archived = 0`，只读打开时会静默返回空（不报错，但拿不到东西）：`GetSessionBackend`、`GetSessionProjectPath`、`GetSessionAgentID`、`GetSessionAutoApprove`、`LookupSessionProjectPathActive`（`requireSessionOwnership` 用它，所以任何带所有权校验的接口都会对归档会话 404）；`ServeToolCallDetail` / `ServeThinkingDetail` 用 `GetSessionBackend == ""` 当「已归档」判据；`/api/group/members` 走 `requireSessionOwnership`，群聊归档后成员名单拿不到。

## 3. 方案

### 3.1 统一概念：**不在列表里的会话，走只读壳**

两种会话都属于这一类：

1. **定时任务独立执行的会话**（`session_type = 'scheduled'`）：本来就不在会话列表里，只从任务详情进入。
2. **归档会话**（`archived = 1`，任意可见类型）：在会话列表里看不到，只在会话检索里能搜到。

两者都用聊天面板渲染，只是面板外面套一层**只读壳**：

```
┌ 只读壳提示条 ───────────────────────────────────────────────┐
│ ⏰ 定时任务「每日备份」 · 第 3 次执行          [返回任务]     │   ← 定时任务执行
│ 已归档                                        [恢复会话]     │   ← 归档会话
└─────────────────────────────────────────────────────────────┘
   聊天消息区（ChatMessageList，readOnly / hideSessionActions）
```

- **输入栏**：不渲染（没有可发送的目标）。
- **会话菜单**：归档 / 删除 / 分叉 / 回滚 / 分享 / 模型 / 模式 / 思考强度 / 自动批准 / 定时消息 / 群设置 全部不渲染。
- **消息气泡动作**：`readOnly=true`（引用 / 分叉 / 回退 / 朗读隐藏，复制 / 查看详情保留——用现成的 `allowLocalActions`）。
- **顶部条按钮**：
  - 定时任务执行：「返回任务」→ 切到任务页签并打开该任务详情；若执行绑定了任务（`task_executions.task_id`），还显示任务名。
  - 归档会话：「恢复会话」→ `POST /api/ai/session/resume {session_id}`，成功后刷新会话列表并切回普通模式（顶部条消失、输入栏出现）。
- **只读壳下消息渲染照旧**：工具详情、思考内容、代码块、表格、mermaid、图片都走 `ChatPanelContent` 现有链路。**卡片按纯文本渲染**（`CardHost` 的 `readOnly` 分支只画存储的 fallback 文本，不挂卡片模块）——只读会话没有可作答的通道，挂上模块等于给一个点不动的按钮；归档会话因此看不到交接卡的「下一步」跳转与 ask 卡已记录的答案，这是已知取舍。工具详情抽屉同样带 `readOnly`（正文点击不触发动作、卡片模块退纯文本）。

### 3.2 后端：让聊天面板能读归档会话

#### 3.2.1 `GET /api/ai/chat` 支持 `include_archived=1`

- `internal/handler/chat.go` GET 分支：请求带 `include_archived=1` 时用 `service.GetSessionFullInfoAny(sessionID)` 取代 `GetSessionFullInfo`（`store.SessionFullInfo(id, true)` 已存在）。
- 响应新增 `"archived": true|false`（从 `chat_sessions.archived` 读一次即可，不新增查询：`GetSessionFullInfoAny` 顺手把 `Archived bool` 带上）。
- **仍然要求项目归属**：`cachedSessionInfo.ProjectPath == projectPath` 校验不变。
- **不写 cookie**：只读查看不把 `chat_session_id` cookie 改成归档会话（否则下一次恢复回落的请求会落到一条列表里看不到的会话上）。现有逻辑只在 `IsWorkflowNodeSession` 时跳过，这里再加一条「归档会话不写」。
- **不标已读**：`GET` 本来就不标已读，行为不变。
- 分页（`before_id`）走同一个查询串，前端把 `include_archived=1` 带上即可。
- 工作流运行会话（`session_type = 'workflow'`）归档后：`IsWorkflowRunSessionWithHistory` 只按 `session_type` 判，不看归档，所以聚合历史仍能读；`WorkflowRunPanel` 的 `getRunBySession` 只查 `workflow_runs`，不过滤归档，能拿到。

#### 3.2.2 工具详情 / 思考详情不再把「已归档」当「不存在」

- `internal/handler/chat_history.go:88` 与 `chat_thinking.go:53`：现在 `service.GetSessionBackend(record.SessionID) == ""` 就 404。改成用 `GetSessionProjectPathIncludeArchived`（已存在）做项目归属校验，不再用 `GetSessionBackend` 判存在。
- 结果：归档会话里的工具详情、思考内容在只读壳里也能展开。

#### 3.2.3 只读壳需要的会话信息：新接口 `GET /api/ai/session/readonly`

聊天面板只读壳要显示「是不是定时任务执行、属于哪个任务」；这不在 `GET /api/ai/chat` 的响应里。新增一个轻接口（走 `requireSessionOwnership` 的放宽版，允许归档）：

```
GET /api/ai/session/readonly?session_id=…
→ 200 {
    sessionId, sessionType, archived,
    taskId?, taskName?,            // session_type='scheduled' 或 session 出现在 task_executions 里时
    executionId?,                  // task_executions.id
    workflowRunId?, workflowId?    // session_type='workflow' 时（工作流运行会话归档后返回任务页签用不上，可不填）
  }
```

实现：`SELECT archived, COALESCE(session_type,'') FROM chat_sessions WHERE id = ? AND deleted_at IS NULL` + 按 `session_id` 查 `task_executions JOIN scheduled_tasks` 一条。项目归属用 `GetSessionProjectPathAny`（不过滤归档）比对。

> 或者更省：把 `archived` 与 `taskId / taskName` 直接塞进 `GET /api/ai/chat` 的响应（`chat.go` 已经有 sessionID 了，加一次 `task_executions` 查询即可）。**推荐**：少一个接口、少一次往返；只读壳在 `ChatPanelContent` 里本来就在等 `loadHistory` 的响应。

#### 3.2.4 归档会话的「恢复」复用现有接口

`POST /api/ai/session/resume` 已有（校验归属 + 会话数上限 + `archived=1` 守卫）。只读壳的「恢复会话」直接调它，成功后 `loadSessionsOnce()` + 重新加载当前会话（`switchSession(sameId)`），顶部条随 `archived=false` 消失。

#### 3.2.5 所有权校验：只对「读」放宽

- 现有 `requireSessionOwnership` → `checkSessionOwnership` → `LookupSessionProjectPathActive`（带 `archived=0`）**保持不动**：写操作（发消息、改标题、归档、删除、分叉、回滚、分享、定时消息、群成员增删）对归档会话仍然 404/409，这本来就是「归档 = 只读」的语义。
- 新增 `LookupSessionProjectPathAny`（不过滤归档，也不过滤软删除？——**过滤 `deleted_at IS NOT NULL`**，删除的会话连看都不能看），只给只读接口用：`GET /api/ai/chat?include_archived=1`、工具详情、思考详情、`GET /api/ai/session/settings`（已归档也能看设置，现有代码已这么做）、新增的只读壳信息。

#### 3.2.6 归档会话的群成员名单

群聊归档后 `/api/group/members` 走 `requireSessionOwnership` 会 404，消息里的发言人名字/头像就解析不出来。处理：`serveGroupMembersList`（只读 GET）改用宽松版归属校验（允许归档）；增删成员（POST/PATCH/DELETE）仍用严格版。

#### 3.2.7 `UpdateLastRead` 不动

归档会话打开时不标已读（`POST /api/ai/chat/read` 走 `GetSessionProjectPath` 带 `archived=0`，会 403）。只读壳打开归档会话时不发这个请求。

### 3.3 前端：聊天面板只读壳

#### 3.3.1 会话身份加两个字段

`web/src/composables/useSessionIdentity.ts`：

- `currentSessionArchived = ref(false)`
- `currentSessionReadOnly = computed(() => currentSessionArchived.value || currentSessionType.value === 'scheduled')`（`scheduled` 只有从任务详情进，见 3.3.5）

在 `syncSessionState`（`useChatSession.ts:389-391`）与 `initSessionFromAPI`（`useSessionIdentity.ts:943-945`）、`createSession`（`useSessionIdentity.ts:1105-1107`）里写入；`clearSessionIdentity` / `resetIdentity` 清零。

#### 3.3.2 `switchSession` 支持只读打开

- `switchSession(sessionId, projectPath?, opts?: { includeArchived?: boolean })`：`loadHistory` 的 URL 带上 `include_archived=1`（首次与分页 `before_id` 都要带）。
- 只读（归档或 scheduled）时**不调** `markSessionRead`（归档会话本来就 403；scheduled 会话不在列表里，标了也没用，而且 `POST /api/ai/chat/read` 对 scheduled 是否放行未定，跳过最稳）。
- 只读时不订阅流（归档会话不可能在跑；scheduled 只有正在跑的那一次会从任务页取消，不走聊天面板）。

> 简化：`include_archived` 只对「当前会话是归档的」这一条路径生效。为避免状态扩散，可把 `opts.includeArchived` 存进 `currentSessionArchived` 之前先用 `sessionReadOnly` 标记；`loadHistory` 读这个标记决定带不带参数。

#### 3.3.3 只读壳组件 `ChatReadOnlyBanner.vue`

位置：`ChatPanelContent.vue` 消息列表上方（`WorkflowRunPanel` 之前）。

Props：`mode: 'scheduled' | 'archived'`、`taskName?`、`executionId?`、`busy?`。

Emits：`back-to-task(taskId, executionId?)`、`resume`。

- `archived`：左侧「已归档」徽标 + 右侧「恢复会话」主按钮（`POST /api/ai/session/resume` → `loadSessionsOnce()` → 重新 `switchSession(sessionId)`）。
- `scheduled`：左侧「⏰ 定时任务「任务名」」+「实际执行时间」；右侧「返回任务」→ `switchTab('tasks')` + `navigateToTaskSettings(taskId)` + `openExecDetail(executionId)`（如果还要保留任务详情页里的执行行）。
- 样式：一条浅色条，高度与 `.wf-run-statusbar` 同档；不加圆角卡片，避免与消息区割裂。

#### 3.3.4 只读时隐藏的东西（`ChatPanelContent.vue`）

新增 computed `isReadOnlySession = currentSessionReadOnly`：

| 区域 | 只读时 |
|---|---|
| `ChatInputBar` | `v-if` 加上 `!isReadOnlySession` |
| `ScheduledMessageBar` / `QueuedMessageBar` / `PlanPanel` / `TeamPanel` / `GroupMemberPanel` | 不渲染 |
| `ChatMessageList` | `:hideSessionActions="true"`、`:readOnly="true"`、`:allowLocalActions="true"`（复制 / 查看详情保留） |
| `ChatMessageRail` | 保留（浏览定位有用） |
| `CardDialogOverlay` | 不渲染（只读没有要答的卡） |
| 快捷拖入 / 附件拖放 | 只读时忽略（`onChatColDragEnter` 加 `isReadOnlySession` 守卫） |

`ChatMessageItem` 现成的 `readOnly` + `allowLocalActions` 已覆盖引用 / 分叉 / 回退 / 朗读的隐藏。

#### 3.3.5 定时任务执行 → 跳会话

`web/src/composables/useTaskHistory.ts:386 openDetail(exec)` 改为：

1. 未读标记照旧（`markExecRead`）。
2. 若 `exec.sessionId` 为空（脚本阶段 `skipped` / `cancelled` 的执行）：**保留一个小兜底**——不跳会话，用现有的行内展开或弹一张只读卡片显示 `exec.script` 与状态。因为这类执行本来就没有会话。
3. 否则 `await identity.switchSession(exec.sessionId, undefined, { includeArchived: true })` 再 `switchTab('chat')`（用 `identity.openChatPanel()`）。

> 注意：独立执行的会话是 `scheduled`，被 `VisibleSessionTypeInClause` 排除在会话列表之外，所以切过去后列表里没有它这一行——这就是只读壳要显示「⏰ 定时任务… / 返回任务」的原因；刷新页面后 `initSessionFromAPI` 从 localStorage 的 `recentSession` 恢复，会话列表里没有该行但 `GET /api/ai/chat?session_id=` 仍能返回（不加 `include_archived`，scheduled 会话是 active 的），只要 `recentSession` 里记的是它——`switchSession` 会记。**需要确认**：`initSessionFromAPI` 拿 `limit=1&session_id=` 对 scheduled 会话返回正常（现在没过滤 session_type，应当可以）。

`TaskTab.vue` 删掉 `<TaskExecDetail>` 分支、`TaskBreadcrumb` 的 `execDetailOpen` 段保留（任务详情 → 执行详情 这一级导航取消后，breadcrumb 只到任务）。

`useTaskTab.ts` 删掉 `selectedExecId / selectedExecData / execDetailOpen / openExecDetail / closeExecDetail / refreshExecDetail`；`goBack` 相应简化。

`App.vue` 三处深链（`pendingTaskNav`、`handleOpenTask`、`processPendingTaskNav`）改为「打开任务详情 + 若有 executionId 则跳会话」。

#### 3.3.6 会话检索：归档会话加「查看」按钮

`SessionSearchDrawer.vue` 底部按钮：

- 非归档：`打开会话`（不变）。
- 归档：新增 **`查看`**（主按钮，`emit('open', selectedSession)` 走与普通会话相同的 `handleOpenFromSearch`，但 App 端知道它是归档的）与 **`恢复会话`**（次按钮）并排；`删除` 保留。

`App.vue handleOpenFromSearch`：若 `session.archived`，走 `sessionIdentity.switchSession(session.session_id, undefined, { includeArchived: true })`；否则照旧。归档会话的 `chunk jump` 现在也可以放开了（`v-if` 去掉 `!selectedSession?.archived`），因为历史接口已支持归档。

`handleResumeFromSearch` 保留（恢复后照旧打开）。

#### 3.3.7 可删除的旧代码

| 文件 | 行数 | 处理 |
|---|---|---|
| `web/src/components/task/TaskExecDetail.vue` | 1026 | **删** |
| `web/src/composables/useTaskExecStream.ts` | 264 | **删**（只有 TaskExecDetail 用） |
| `web/src/components/task/__tests__/TaskExecDetail.*.test.ts`（7 个文件） | 1265 | 删；其中仍然有价值的行为断言（取消、跳过、骨架、合并、事件上下文）改为针对新只读壳或后端测试 |
| `web/src/composables/__tests__/useTaskExecStream.test.ts` | 498 | 删 |
| `web/src/components/task/__tests__/TaskCodeLinkPreview.integration.test.ts` 的 `TaskExecDetail` 段 | — | 删该段，保留 `TaskOverviewTab` 段 |
| `web/src/__tests__/panelPageSurface.test.ts` / `panelSectionGlyph.test.ts` / `panelWindowControlsCoverage.test.ts` / `footerScroll.test.ts` / `projectSwitchPanelGuard.test.ts` 里的 `TaskExecDetail` 条目 | — | 删对应条目（这些是源文件清单守卫） |
| `TaskTab.createHint.test.ts` / `TaskTab.missing.test.ts` 里的 `TaskExecDetail` mock | — | 删 mock 与相关断言 |
| `web/src/utils/taskExecUtils.ts` | 78 | **留**（`cancelExecution` 还被 `useTaskHistory` 用） |
| `web/src/components/task/TaskScriptResultCard.vue` | 163 | **留**（给脚本阶段兜底用，或挪到只读壳） |
| `useTaskTab.test.ts` 里针对 `openExecDetail / selectedExecData / refreshExecDetail` 的用例 | — | 删 |

合计可删约 **1800 行组件/组合式代码 + 约 1800 行测试**。`useToolDetailDrawer.ts`、`useTableRowExpand.ts`、`useLocalhostAnnotation.ts` 的注释里提到 `TaskExecDetail` 的地方顺手改掉。

### 3.4 不做的

- 不改 `VisibleSessionTypeInClause`：`scheduled` 会话**不进会话列表**（保持现状）。
- 不给归档会话开任何写操作（发消息、改名、归档、删除、分叉、回滚、分享、定时消息）。
- 不做「归档会话的只读快照/分享页」复用（`SessionShareView` 是公开分享 SPA，依赖 `shareMode` 全局状态，不混用）。
- 不动 `UpdateLastRead` 与未读计数。

## 4. 边界与风险

| 风险 | 处理 |
|---|---|
| 归档会话在只读壳里点工具详情 / 思考内容 → 现在 404 | 3.2.2 改两个 handler |
| 归档群聊成员名单 404 → 发言人名字空白 | 3.2.6 改只读 GET |
| 归档会话打开后 `GET /api/ai/chat` 写 cookie，之后「恢复/新建」回落到一条列表里没有的会话 | 3.2.1 归档会话不写 cookie |
| 只读壳里 `loadMore` 历史分页不带 `include_archived` → 翻页 404 | `loadHistory` 与 `loadMoreHistory` 都带（读同一个标记） |
| `scheduled` 会话在任务被删后消失（`RemoveTask` 会归档会话） | 归档后走「已归档」只读壳，顶部条是「恢复会话」而不是「返回任务」 |
| 脚本阶段 `skipped` / `cancelled` 执行没有会话 | `openDetail` 留兜底（不跳会话，行内展开脚本结果） |
| 深链（通知点击）带着 `executionId` 但现在不打开执行详情 | `handleOpenTask` 改为打开任务详情 + 有 `sessionId` 就跳会话；拿不到 `sessionId` 就只开任务详情 |
| 工作流运行会话归档后 `WorkflowRunPanel` 轮询仍在跑 | 只读壳下 `WorkflowRunPanel` 的 `enabled` 仍为 `isWorkflowSession`，但归档后 run 已终态，轮询无副作用；可选：只读时把 `active` 传 false 停轮询 |

## 5. 测试清单

后端：

- `internal/handler/chat_test.go`：`GET /api/ai/chat?session_id=<archived>&include_archived=1` 返回 200 + `archived:true`；不带参数仍 404；`archived` 会话不写 `chat_session_id` cookie；跨项目仍 403。
- `internal/handler/chat_history_test.go` / `chat_thinking_test.go`：归档会话的工具详情 / 思考详情 200；跨项目 403；已删除（`deleted_at` 非空）404。
- `internal/handler/group_test.go`：归档群聊 `GET /api/group/members` 200；增删成员仍 404/409。
- `internal/handler/session_settings_test.go`：归档会话 `GET /api/ai/session/settings` 已有用例（确认仍过）。
- 若把 `taskId / taskName` 塞进 `GET /api/ai/chat` 响应：补 `scheduled` 会话带 `taskId/taskName`、普通会话不带。

前端：

- `ChatPanelContent` 新测试：`currentSessionArchived=true` 时不渲染 `ChatInputBar`、`ChatMessageList` 收到 `readOnly` + `hideSessionActions`、只读壳显示「已归档」与「恢复会话」；`sessionType='scheduled'` 时显示「返回任务」。
- `SessionSearchDrawer.test.ts`：归档会话详情页有「查看」与「恢复会话」两个按钮；「查看」发 `open`、「恢复会话」发 `resume`；chunk jump 在归档会话上出现。
- `useChatSession.test.ts`：只读打开不调 `markSessionRead`；`loadHistory` URL 带 `include_archived=1`。
- `useTaskHistory.test.ts`：`openDetail` 跳会话（mock `switchSession`）；无 `sessionId` 时走兜底。
- 删掉 `TaskExecDetail.*` / `useTaskExecStream` 测试；更新 `useTaskTab.test.ts`。

手工走查（独立实例，端口 20000 之外）：

1. 跑一条定时任务 → 任务详情点执行 → 进会话只读壳，消息/工具详情/代码块可展开，无输入栏，顶部「返回任务」可回去。
2. 归档一个普通会话 → 会话检索里搜到 → 点「查看」→ 只读壳 + 「恢复会话」→ 恢复后输入栏回来。
3. 归档一个群聊 → 检索 → 查看 → 发言人名字/头像正常。
4. 归档一个工作流运行会话 → 检索 → 查看 → 运行面板/节点会话正常。

## 6. 实施顺序

1. 后端读放宽（3.2.1 / 3.2.2 / 3.2.6）+ 测试。
2. `GET /api/ai/chat` 响应加 `archived` 与 `taskId / taskName`（3.2.3）+ 测试。
3. 前端身份字段与 `switchSession(includeArchived)`（3.3.1 / 3.3.2）。
4. `ChatReadOnlyBanner.vue` + `ChatPanelContent` 只读隐藏（3.3.3 / 3.3.4）+ 测试。
5. 任务执行跳会话 + 删 `TaskExecDetail` / `useTaskExecStream` 及其测试（3.3.5 / 3.3.7）。
6. 会话检索「查看」按钮 + chunk jump 放开（3.3.6）+ 测试。
7. 文档：`docs/spec/features/scheduled-tasks.md`（执行详情跳会话）、`docs/spec/core/session-lifecycle.md`（归档只读查看）、`docs/spec/core/chat-flow.md`、`internal/api/openapi.yaml`（`GET /api/ai/chat` 新参数与响应字段）。

## 7. 追加（2026-12-28）：顶栏是同一元素的三态 + 只读消息区底色

原型：`docs/plans/2026-12-28-readonly-header-bg-demo.html`（三态切换 + 浅/深主题）。

- **顶栏是同一个元素的三态**（`.chat-title-bar`，不再在面板里另加一条独立的 `ChatReadOnlyBanner` 浮条）：
  - `normal`：智能体头像 + 名、会话标题 + 改名铅笔。
  - `scheduled`：`⏰ 任务名 · 执行时间`（主题强调色淡底 + 左缘 3px 色条）。
  - `archived`：`已归档 · 只读提示`（中性灰淡底 + 左缘 3px 灰条）。
  - 右侧「展开会话侧栏」按钮三态都在、位置不变（靠 `margin-left: auto`）。
- **两种只读的区分方式（2026-12-28 多轮反馈后的定稿）**：
  - `scheduled`（定时任务执行）：靠**消息区纯色淡底**，`--accent-color` 8% 混 `--bg-primary`（`ChatMessageList.vue` 的 `[data-readonly-mode="scheduled"] .chat-messages`）；气泡不铺纹理。
  - `archived`（归档会话）：靠**气泡上的 45° 灰色斜纹**（`ChatMessageItem.vue`，助手气泡 / 系统行 / 用户气泡，色相 `--text-muted`，用户气泡先混 20% 白提亮再铺）；消息区背景不铺。
- 底部命令栏 `ChatReadOnlyFooter` 不变（继续对话 / 返回任务 / 恢复会话 / 删除）。
