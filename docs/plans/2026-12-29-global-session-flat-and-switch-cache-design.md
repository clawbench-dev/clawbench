# 全局会话平铺与项目切换缓存：设计

- 日期：2026-12-29
- 来源：GitHub issue #879 + 用户补充要求（切换项目要秒开、部分界面异步刷新、旧的跨项目会话展示直接丢弃）
- 范围：前端 `web/src/` + 删除后端旧接口 `GET /api/ai/sessions/by-project`；不新增/不改现有接口（复用 `GET /api/ai/sessions/overview` 和 `POST /api/project`）
- 原则：先出画面、后补数据；不改后端能解决的不改后端；旧形态直接删，不保留兼容分支

---

## 1. 目标

1. **宽屏会话列表表头增加「本项目 / 全局」切换**：全局视图把所有项目的**活跃会话**（运行中 / 待审批 / 有未读）按最近更新时间平铺展示，每行带项目名，点一下直接切到对应项目并打开该会话。
2. **切换项目秒开**：访问过的项目在内存里保留一份上次界面快照，切回去时立刻显示快照内容，同时在后台刷新最新数据；不再让用户对着空白等一串接口。
3. **丢弃旧的跨项目会话展示**：删除「其他项目卡片（常驻条 / 底部页签）」整套设计与对应设置项，由新的全局平铺视图取代。

---

## 2. 决策表

| # | 决策 | 理由 |
|---|---|---|
| D1 | 全局视图只列**活跃会话**（运行中 / 待审批 / 未读），包含当前项目；已读的历史会话本期不列 | 现有 `overview` 端点本来就只返回活跃会话，零后端改动；全量历史会话需要新接口 + 分页，另立需求 |
| D2 | **整体删除**旧跨项目设计：`OtherProjectCards.vue`、`SessionListTabs.vue`、`sessionOtherProjectMode` 配置项、设置页对应选项、相关 i18n 与测试 | 用户明确「旧的那套会话列表设计可以直接丢弃，不需要」；避免两套跨项目入口并存 |
| D3 | 切换控件放在宽屏侧栏**底部**，做成两段滑块「本项目 / 全局」（新增 `SessionScopeSwitch.vue`，固定在列表滚动区之外）；窄屏抽屉不显示 | 用户定稿：底部滑块比表头图标更直观；窄屏保持现状 |
| D4 | 切换状态记忆在 `localConfig.sessionGlobalScope`，取值 `'project' \| 'global'`，默认 `'project'`；底部滑块选中后写回，刷新页面和跨项目切换后保持 | 本机显示偏好，与现有 `localConfig` 机制一致，不跨设备 |
| D5 | 全局列表排序：`updatedAt` 降序；时间相同按「项目路径 + 会话 id」稳定排序 | 与 issue「按全局最近更新时间平铺」一致；稳定排序避免刷新时行位置跳动 |
| D6 | 全局行点击统一 `emit('select', session.id, session.backend, projectPath)`，由 `App.vue` 的 `handleSessionSelect` 分流：当前项目直接 `switchSession`，别的项目走 `hotSwitchProject(projectPath, sessionId)` | 复用现有链路（`App.vue:3248`），当前项目不白切一次 |
| D7 | 全局行使用独立类名 `.global-session-item` 和独立 `useListNav` 实例；Enter 只在有高亮行时确认 | 现有 `useListNav` 靠 `querySelectorAll('.session-item')` 映射索引，共用类名会串键盘导航 |
| D8 | 数据层 `useCrossProjectSessions.ts` 重写为「全局活跃会话」：返回拍平后的 `sessions`（**包含当前项目**），不再返回按项目分组、不再排除当前项目 | 全局视图需要真正的全量平铺；旧分组只服务已删除的卡片/页签 |
| D9 | 项目快照缓存只放**浏览器内存**，按项目路径存，最多保留 5 个项目（LRU，超出丢最久未用的）；不写 `localStorage` | 内存缓存天然随刷新/重启清空，不会展示隔夜的假数据；实现简单 |
| D10 | 快照内容只收「轻量界面骨架 + 当前会话首屏消息」；不缓存文件内容、终端输出、大段历史消息 | 控制内存占用与过期风险；首屏消息加条数与序列化大小上限（建议 ≤ 100 条且 ≤ 512KB） |
| D11 | 切换时序：缓存命中时**跳过 150ms 固定淡出等待**；`POST /api/project` 仍然必须等待完成（它负责切登录 cookie）；之后同步恢复快照、换 `projectKey` 立刻渲染，所有数据请求转后台并行刷新 | cookie 是服务端识别「当前项目」的唯一依据，没切完就发请求会打到旧项目；该接口本身很轻（校验路径 + 写默认项目 + 改 cookie），主要耗时在后续接口和整树重建 |
| D12 | 每次切换递增 `switchGeneration`；后台刷新回包、快照写回都校验自己是否仍是最新一次切换，过期直接丢弃 | 防止旧项目慢响应盖掉新项目界面/缓存 |
| D13 | 保留同步前置拦截：进行中的会议禁止切换、未保存文件编辑先确认；路径不存在/无权限的错误提示保持现状 | 这些是正确性约束，不能异步化 |
| D14 | `POST /api/project` 失败时不采用快照、不切换视图，按现有分支提示错误并回到原项目 | 避免停在半截状态或展示不属于当前项目的假界面 |
| D15 | 缓存失效规则：退出登录清空；项目目录不存在/无权限（404/403）清对应条目；刷新成功覆盖；快照带版本号，前端版本不一致直接丢弃 | 防止旧结构与脏数据长期残留 |
| D16 | 本期保留「换 `projectKey` 重建整棵界面树」的机制，只把等待数据变成用快照先画；拆细重建范围后置为后续可选优化 | 改动小、风险低，先拿到「不等数据」的收益 |
| D17 | 后端只删不加：删除仅供旧「其他项目卡片」展开使用的 `GET /api/ai/sessions/by-project`（handler、路由、OpenAPI、测试）；保留 `overview`（新全局视图 + Android/桌面悬浮窗共用）与 `POST /api/project`；`overview` 响应结构不变，不加服务端缓存 | 旧接口唯一调用方是 `OtherProjectCards.vue`，随旧设计一起删除；两个保留接口都够用且都很轻 |
| D18 | 窄屏（抽屉）不显示全局开关，固定显示本项目会话；删除页签后抽屉只剩本项目列表 | issue 要求窄屏保持现状 |
| D19 | 设置页删除整个「其他项目卡片」配置块（展示方式、卡片上限、活跃窗口三行）及对应 i18n 文案 | 配置项随旧设计一起删除，不留死设置 |
| D20 | 新增日志走 `appLog`；新增/修改功能必须带单测；纯前端改完必须 `npm run build` | 项目硬约束 |

---

## 3. 读码现状核对

| 现状 | 位置 |
|---|---|
| 后端 `overview` 返回所有项目中「运行中 / 待审批 / 未读」的会话，按项目分组；**包含调用者当前项目** | `internal/handler/chat_session.go:117-159`（过滤在 :125），`internal/service/chat.go:1172-1179` 按 `updated_at DESC` 排序 |
| 仅「最近活跃但无活跃会话」的项目以 `lastActiveAt` 空分组形式附加 | `internal/handler/chat_session.go:185` |
| 前端把当前项目排除了，按项目分组并按组排序 | `web/src/composables/useCrossProjectSessions.ts:158-210`（排除在 :180） |
| 现有跨项目展示：卡片（strip / tabs 两种摆放）与底部页签 | `SessionList.vue:262-280`、`SessionListTabs.vue`、`OtherProjectCards.vue` |
| 摆放方式配置项，默认 `strip` | `web/src/composables/useSettingsConfig.ts:629`；设置页行在 `settingsFieldMap.ts:429` |
| 窄屏抽屉也挂了页签 | `SessionDrawer.vue:59` |
| 跨项目点击链路已存在 | `SessionList.vue:1103` `selectCrossSession` → `SessionSidebar.vue:96` → `App.vue:3248` `handleSessionSelect` → `App.vue:1107` `hotSwitchProject` |
| `hotSwitchProject` 固定淡出 150ms | `App.vue:1169-1171` |
| 切换后串行等待：`initSessionFromAPI`（会话 + 专家并行）、`restoreProjectWorkspace`（目录 + 文件） | `App.vue:1330-1340` |
| 切换时 `projectKey` 变化，整棵 `.app-container` 销毁重建 | `App.vue:1294` |
| 切换时清空大量模块状态 | `App.vue:1239-1270`；`stores/app.ts:346` `resetProjectState` |
| `useListNav` 用 `.session-item` 定位行 | `SessionList.vue:1428-1445` |
| `POST /api/project` 只做路径校验、写默认项目、改 cookie，返回限制配置 | `internal/handler/project.go:324-400` |
| 会话列表数据由 `SessionList.vue` 自己请求 `/api/ai/sessions` 存在组件内 `sessions` ref | `SessionList.vue:613`、`:1002-1030` |
| 当前会话身份、消息、模型/模式等由 `useSessionIdentity` + `useChatSession` 管理，切换后 `initSessionFromAPI` 恢复 | `useSessionIdentity.ts:937` |
| 旧「其他项目卡片」展开时单独拉某项目会话列表：`GET /api/ai/sessions/by-project?path=...`，唯一调用方是 `OtherProjectCards.vue:214` | `internal/handler/chat_session.go:242` `ServeProjectSessions`、`internal/handler/handler.go:520` 路由、`internal/api/openapi.yaml:4169`、`internal/handler/session_by_project_test.go` |
| `GET /api/ai/sessions/overview` 仍被 Android 悬浮窗（`BackgroundService.java:4243` 等）与桌面悬浮窗（`desktop/src/main/floatingPolicy.ts`）消费，新全局视图也复用它 | 不能删除，响应结构保持不变 |
| 每项目面板位置已单独持久化在 localStorage | `useProjectPanel.ts` |

---

## 4. 全局平铺视图设计

### 4.1 数据层（重写 `useCrossProjectSessions.ts`）

- 模块级单例不变：侧栏和抽屉共用一份快照与一个请求。
- 模块顶层监听不变：`sessionListVersion` / `projectRoot` 变化触发 `refresh()`；WS `session_update` 走 400ms 防抖 `scheduleRefresh()`。
- `fetchOverview()` 新行为：
  1. 请求 `/api/ai/sessions/overview`（保留 5s 超时与失败保留旧快照）。
  2. 遍历所有项目分组，**不排除当前项目**；跳过没有会话的「最近活跃项目」空分组。
  3. 每个会话补上 `projectPath`、`projectName`（目录名）、`projectDisplayPath`（`abbreviatePath` 缩写路径）。
  4. 用 `projectPath + '\0' + id` 去重。
  5. 全部拍平后按 `updatedAt` 降序排序，时间相同按 `projectPath`、`id` 升序兜底。
- 对外暴露：`sessions`（平铺数组）、`total`、`loading`、`loaded`、`refresh`、`scheduleRefresh`。不再暴露 `groups`。
- 数据量很小（只含活跃会话），无需分页。

### 4.2 表头切换按钮

- 新增 `SessionScopeSwitch.vue`：两段滑块「本项目 / 全局」，滑块（thumb）随选中项平移；用 `role="tablist"` / `role="tab"` 与 `aria-selected`。
- 固定在 `SessionSidebar.vue` 底部、列表滚动区之外（与滚动内容分离，不随列表滚走）。
- 选中后写 `localConfig.sessionGlobalScope`，通过现有 `setLocalConfig` 持久化；刷新页面、切项目后保持。
- 只有宽屏侧栏渲染该滑块；`SessionDrawer.vue`（窄屏）不渲染，默认本项目视图。

### 4.3 全局列表组件（新增 `GlobalSessionList.vue`）

- props：`sessions`、`currentSessionId`、`runningSessionIds`、`isActive`。
- emits：`select(sessionId, backend, projectPath)`。
- 每行内容（从新到旧）：
  - 状态区：运行中（旋转指示 / 底部光带沿用现有会话行样式）、待审批、未读数量。
  - 标题（超长省略）。
  - 项目标签：文件夹图标 + 项目目录名；同名项目悬停显示完整路径；标签超长省略。
  - 时间：`formatRelativeTime(updatedAt)`。
  - 专家/模型信息：复用现有 `AgentIcon`、`sessionAgentName` 等工具；群聊显示群标识。
  - 当前会话高亮：`session.id === currentSessionId`。
- 空状态：区分「加载中」与「暂无活跃会话」。
- 加载失败：保留上一次列表（composable 已有行为），不闪空。
- 滚动到当前行：沿用现有 `scrollIntoView` 思路，选择器改为 `.global-session-item`。

### 4.4 点击行为

- 行点击直接 emit 三个参数，不做组件内分流；`App.vue:3248` 已经判断：
  - `projectPath !== store.state.projectRoot` → `hotSwitchProject(projectPath, sessionId)`。
  - 否则按普通会话选择处理（同 id 当前会话为无操作）。
- 跨项目打开时 `sessionDrawer.close()` 已有逻辑保留。

### 4.5 键盘导航

- 全局列表使用独立的 `useListNav`：`getCount` = 全局行数，`scrollSelector: '.global-session-item'`，`scrollContainer` = 全局列表滚动容器。
- `isOpen` 条件：`isActive && globalScope`。
- 确认用 `confirmHighlighted()`（没有高亮行时按 Enter 不触发跨项目切换，避免误触）。
- 列表长度变化时 `reset()`；`currentSessionId` 变化时滚动到对应行。
- 本项目列表的 `useListNav` 条件补上 `!globalScope`，两套互斥启用。

### 4.6 旧设计清理清单

删除文件：
- `web/src/components/session/OtherProjectCards.vue`
- `web/src/components/session/SessionListTabs.vue`
- `web/src/components/session/__tests__/OtherProjectCards.test.ts`
- `web/src/components/session/__tests__/SessionListTabs.test.ts`
- `web/src/components/session/__tests__/projectCardIdleShape.css.test.ts`

修改文件：
- `SessionList.vue`：删除 `OtherProjectCards` / `SessionListTabs` 相关模板、`tabsMode`、`activeTab` prop/emit、`crossGroups` 使用、`.session-list-pane--cross` 样式、切页签的 watcher；新增 `globalScope` prop 与全局列表分支。
- `SessionSidebar.vue`：删除 `SessionListTabs` 与 `activeTab` 状态；传 `globalScope` 与切换事件给表头和列表。
- `SessionDrawer.vue`：删除 `SessionListTabs` 与 `activeTab`；列表保持本项目视图。
- `useSettingsConfig.ts`：删除 `sessionOtherProjectMode` 默认值；新增 `sessionGlobalScope: 'project'`。
- `settingsFieldMap.ts`：删除 `sessionOtherProjectMode` 行。
- `zh.ts` / `en.ts`：删除 `session.tabProject`、`session.tabCross`、`session.crossEmpty`、`settings.items.sessionOtherProjectMode*`；新增切换按钮的提示文案。
- `sessionRowStatus.ts` 注释里提到 `OtherProjectCards.vue` 的句子同步改掉。
- 相关测试：`SessionList.test.ts` 删旧跨项目用例并加全局视图用例；`settingsFieldMap.test.ts` 删旧选项断言；`SessionSidebar.test.ts` / `SessionDrawer.test.ts` 同步。

后端删除（唯一需要动后端的部分）：
- `internal/handler/chat_session.go`：删除 `ServeProjectSessions`（`:242` 起）及其注释。
- `internal/handler/handler.go`：删除 `register("/api/ai/sessions/by-project", ServeProjectSessions)`（`:520`）。
- `internal/handler/session_by_project_test.go`：整个删除（该接口已不存在）。
- `internal/api/openapi.yaml`：删除 `/api/ai/sessions/by-project` 路径条目（`:4169` 起）。
- 保留 `overview` 的 `appendRecentProjectCards` / `lastActiveAt` 行为：Android 悬浮窗仍在消费该响应，前端新视图忽略空分组即可，不因前端不用就删后端字段。

---

## 5. 项目切换缓存设计

### 5.1 现在为什么慢

按代码顺序，一次切换要经历：

1. 固定等 150ms 淡出。
2. 等 `POST /api/project`（轻，但也是一次往返）。
3. 清空十几处模块状态。
4. 换 `projectKey`，整棵界面树销毁重建（所有面板重新挂载）。
5. 串行等 `initSessionFromAPI`（会话 + 专家请求）、`restoreProjectWorkspace`（目录 + 文件请求）。
6. 同时再发会话列表、git、任务、配置、SSH、终端状态等请求。

其中第 1、5 步是纯等待；第 4 步重建后各面板还要自己重新取数。缓存方案先消掉第 1、5 步的等待和第 6 步的空白，第 4 步重建范围后续再谈。

### 5.2 快照结构

新增模块级单例 `web/src/composables/useProjectSwitchCache.ts`：

```
ProjectSnapshot {
  version: 1
  projectPath: string
  savedAt: number
  // 项目基础信息（POST /api/project 也会返回，但缓存用于先画）
  projectName, rootPaths, homeDir, limits...
  // 侧栏/头部计数
  sessionCount, chatUnreadCount, taskUnreadCount, todoOpenCount,
  taskRunning, terminalSessionCount, portForwardEnabledCount
  // git
  gitBranch, gitHead, gitDirty, gitWorkingTreeChangeCount
  // 会话列表（当前项目的首屏列表数据 + totalCount）
  sessionListRows, sessionListTotal
  // 当前会话身份
  currentSessionId, currentSessionTitle, currentBackend, currentSessionType,
  currentSessionArchived, currentSessionTask, currentAgentId,
  currentModelId, currentModelName, autoApprove, cruise
  // 当前会话首屏消息与分页状态
  chatMessages（≤100 条、序列化 ≤512KB）
  chatHasMore, chatOldestCursor, chatScrollTop
  // 左栏面板
  panelTab, currentDir, currentFile 元信息（不含文件内容）
  // 任务列表（小体量时缓存）
  tasks（≤100 条）
  // 托管应用清单（用于面板恢复识别）
  hostApps
}
```

- 存储：`Map<string, ProjectSnapshot>`，读写时把命中项移到末尾实现 LRU；超过 5 个删最前面的。
- 快照只存纯数据副本（深拷贝或不可变引用），不存响应式对象引用，避免把旧项目的响应式状态带进新项目。
- 提供接口：`captureCurrentProject()`、`peek(path)`、`restore(path)`、`update(path, patch)`、`invalidate(path)`、`clearAll()`、`resetForTest()`。
- 版本号不匹配、`JSON` 大小超限的快照直接丢弃。

### 5.3 缓存什么、不缓存什么

| 立刻要有（快照） | 后台刷新（不缓存或只缓存骨架） |
|---|---|
| 项目名、限制配置、当前面板位置 | 会话列表最新状态、未读数、运行状态 |
| 当前会话身份 + 首屏消息 | 会话历史后续页 |
| 侧栏计数、git 分支/改动数 | 任务完整内容（超限时）、待办、用量、终端状态、SSH 信息 |
| 任务/托管应用（小体量时） | 文件列表与当前文件内容 |
| 当前会话滚动位置 | 配置热更新 |

不缓存：文件正文、终端输出、图片/附件二进制、任何凭证类数据。

### 5.4 切换新时序（`hotSwitchProject`）

前置拦截保持不变（同步）：
1. 进行中的会议 → 提示并拒绝。
2. 未保存编辑确认 `confirmLeave()` → 取消则终止。
3. 记录离开项目的导航快照、捕获离开项目的界面快照（`captureCurrentProject()`，在清空状态之前做）。
4. `beginPanelSwitch()` 抑制面板持久化。

切换：
5. `switchingProject = true`；**缓存命中时不再固定等 150ms**，只等一个 `nextTick`；未命中保持原 150ms 淡出。
6. `await store.setProject(newProjectPath)`（cookie 闸门，必须等）。失败按现有分支提示、恢复淡出、返回。
7. `switchGeneration++`，记下本次 token。
8. 按现有顺序清空模块状态（`resetIdentity` 等），快照缓存模块**不参与清空**。
9. 若目标有快照：在换 `projectKey` 之前把快照写回各状态（项目基础信息、侧栏计数、git、会话列表首屏、当前会话身份、首屏消息、面板、任务/托管应用），并置「本次来自快照」标记。
10. 设 `leftTab` / `activeTab` 到目标项目记住的面板（优先快照里的面板，其次现有 `loadProjectPanel` 逻辑）。
11. `projectKey = newProjectPath`，`switchingProject = false` 立刻淡入——用户看到的是快照内容，不是空白。

后台刷新（全部并行、不阻塞落地）：
12. 会话列表：`loadSessionsOnce()` + 列表组件重新拉 `/api/ai/sessions`（有快照时列表先显示缓存行，回包后替换）。
13. 身份与配置：`initSessionFromAPI(pendingSessionId)`；有快照时不再 `await` 它，回包后只更新差异字段；无快照时保持现有等待行为。
14. 工作区：`restoreProjectWorkspace()` 不阻塞落地；回包后仅在用户没有手动切面板的前提下应用（见 5.6）。
15. git、任务、配置、SSH、终端状态、托管应用、待办/用量等照旧并行刷新。
16. 每次回包先校验 `token === switchGeneration`，过期丢弃；成功且仍是当前项目时 `update(path, ...)` 写回快照。
17. 待打开的跨项目会话（Phase 7）：快照里有该会话则先显示其缓存消息，再走标记已读 + 刷新；没有则保持现有等待逻辑（`armPendingOpenSession` 防闪烁不能删）。

### 5.5 快照从哪来

- 离开项目时捕获（第 3 步）。
- 后台刷新成功后增量更新（第 16 步）。
- 会话列表/聊天内容在正常使用中发生变化时，可在关键节点（切换会话、流式结束、加载历史完成）更新快照，避免只能靠离开瞬间捕获。首版至少保证「离开时捕获 + 刷新后更新」，后续再补增量点。
- 捕获时做体量控制：消息超 100 条只留最近 100 条，序列化超 512KB 丢弃消息部分（保留其余骨架）。

### 5.6 竞态、失败与失效

- **旧响应盖新项目**：所有切换后的异步回调（会话列表、身份、工作区、git、任务等）统一用 generation 守卫；不匹配直接忽略，不写状态也不写缓存。
- **连续快速切换**：后一次切换开始时递增 generation；前一次还在跑的刷新自然失效。`POST /api/project` 本身仍按现有重入守卫（`store.state.projectRoot === resolvedProjectPath`）落地面板。
- **面板被迟到的工作区恢复覆盖**：快照恢复后立刻释放/接管面板；后台 `restoreProjectWorkspace` 回来时，若用户已经手动切换过面板（记录面板变更序号或比较当前面板）则只恢复文件状态，不改面板。
- **切换失败**：`setProject` 失败走现有分支（目录不存在删最近项目、无权限提示、其他错误提示），不采用快照；`switchingProject` 复位。
- **登出/换账号**：监听认证状态变为未登录时 `clearAll()`；项目删除、404/403 时 `invalidate(path)`。
- **快照过期**：后台刷新始终会跑；刷新失败保留快照并在日志里记录，不清空界面。
- **写入操作**：因为第 6 步已等 cookie 切换完成，落地后的输入/发送都已是新项目，不需要额外只读锁；淡出遮罩期间（第 5–10 步）保持现有交互屏蔽。

### 5.7 与现有机制的边界

- `armPendingOpenSession` / `openPendingSessionWhenReady` 保留：跨项目点会话仍先登记目标会话，避免先闪本项目最近会话。
- `leaveInputDraft` / `restoreAttachments` / `navigationByProject` 保留：输入草稿和返回栈按项目隔离。
- `beginPanelSwitch` / `endPanelSwitch` 保留：防止切换期间把旧项目面板写到新项目 key。
- 实时会议拦截、未保存编辑确认、`fileEditor.confirmLeave` 全部不动。
- 单标签页约束、WS 连接管理、Android 悬浮窗消费 overview 均不受影响。

---

## 6. 界面草图（文字版）

宽屏侧栏：

```
[列表图标] 会话            [配额条]   [＋新建] [搜索] [刷新] [收起侧栏]

列表滚动区……

[ 本项目 | 全局 ]   ← 底部滑块，选中后记忆
```

全局列表行：

```
[状态点/旋转] 会话标题（省略）                    [项目图标 项目名]   3 分钟前
              专家头像 专家名 · 模型 · 群聊标识
```

- 当前会话行高亮与现有会话行一致。
- 项目标签放标题右侧或第二行，窄侧栏下优先保标题，标签可省略，悬停看完整路径。

---

## 7. 实施拆分

1. **数据层**：重写 `useCrossProjectSessions.ts` 为全局活跃会话平铺（含当前项目、去重、排序、项目标签字段），补单测。
2. **配置与旧设计清理**：新增 `localConfig.sessionGlobalScope`，删除 `sessionOtherProjectMode`、设置页整个「其他项目卡片」配置块、旧组件与相关 i18n/测试；同步清理 `SessionDrawer` 页签；**删除后端 `by-project` 旧接口（handler / 路由 / OpenAPI / 测试）**。
3. **底部滑块与全局列表**：新增 `SessionScopeSwitch.vue` 放侧栏底部并接线 `localConfig`；新增 `GlobalSessionList.vue`；`SessionList` 按 `globalScope` 分支渲染；窄屏不受影响。
4. **键盘导航与可访问性**：全局列表独立 `useListNav`，Enter 只确认高亮行，当前行滚动定位。
5. **快照缓存模块**：新增 `useProjectSwitchCache.ts`（LRU 5、版本号、大小限制、接口），补单测。
6. **接入切换流程**：`hotSwitchProject` 捕获/恢复快照、缓存命中跳过固定淡出、身份/会话列表/聊天首屏/面板恢复；后台刷新全部并行 + generation 守卫。
7. **失效与异常**：登出清空、项目 404/403 清理、失败回滚、面板迟到覆盖防护、日志。
8. **收尾验证**：受影响 vitest、`npm run typecheck`、`npm run build`；独立实例（独立端口 + 临时数据目录）用真实模型与 Playwright 走查全局列表、跨项目点击、二次切回秒开、后台刷新无闪烁、旧功能不回归。

---

## 8. 风险

| 风险 | 影响 | 缓解 |
|---|---|---|
| 快照内容过期，展示旧标题/旧未读 | 用户短暂看到旧数据 | 后台立刻刷新并替换；运行/未读状态以回包为准；刷新失败保留并记日志 |
| 恢复快照后 `initSessionFromAPI` 又覆盖身份，导致消息与身份错位 | 聊天区串会话或闪屏 | 快照里的身份与消息成对恢复；回包按 sessionId 对齐，不一致时整组替换而不是只改身份；保留 `armPendingOpenSession` |
| 旧项目慢请求回包污染新项目 | 串项目数据 | 所有回调校验 generation，过期丢弃 |
| 后台工作区恢复覆盖用户刚点的面板 | 界面跳走 | 记录面板手动变更序号，迟到恢复只补文件不改面板 |
| 缓存占内存 | 长时间使用内存上涨 | 最多 5 个项目、消息 ≤100 条 / 512KB、不缓存文件正文与终端输出 |
| 删除旧组件留下引用/测试红 | 构建或守卫测试失败 | 按 4.6 清单全仓 grep 清理，跑相关测试与 typecheck |
| 键盘导航串行/误触跨项目切换 | 按 Enter 意外切项目 | 独立类名与独立 nav，Enter 仅确认高亮行 |
| 首屏「秒开」受 `POST /api/project` 往返影响 | 慢网络下仍有一次等待 | 该接口很轻；实测若仍慢，后续再做「先画缓存、cookie 切换后补请求」的乐观渲染（本期不做） |

---

## 9. 验收条目

- [ ] 宽屏侧栏底部出现「本项目 / 全局」滑块；窄屏抽屉没有该滑块。
- [ ] 切到全局后，主列表显示所有项目（含当前项目）的活跃会话，按 `updatedAt` 降序，每行有项目名标签。
- [ ] 点击别的项目的行，一次点击切到该项目并打开目标会话；点击当前项目的行直接打开，不触发项目切换。
- [ ] 全局/本项目选择刷新页面后仍保留（本机记忆）；滑块有平移动画，选中态清晰。
- [ ] 全局视图下不再出现旧的「其他项目卡片」与底部页签；设置页不再有「其他项目卡片」整块配置；`/api/ai/sessions/by-project` 已删除（请求返回 404），OpenAPI 与路由守卫测试通过。
- [ ] 全局列表运行中/未读状态随 WS 实时更新；加载失败保留上次列表。
- [ ] 键盘上下键在全局列表内独立导航，Enter 只在有高亮行时生效，不会串到本项目列表。
- [ ] 访问过的项目切回时：缓存命中立即显示上次内容，不等会话/工作区接口；随后后台刷新完成，无闪烁、无旧项目残留。
- [ ] 快速连续切换两个项目，界面与数据始终属于最后一次目标项目。
- [ ] 未保存文件确认、进行中会议拦截、目录不存在/无权限提示均保持原行为。
- [ ] 退出登录后缓存清空；项目被删除后再点不出现幽灵缓存。
- [ ] 受影响 vitest 全绿、`npm run typecheck` 通过、`npm run build` 通过；独立实例人工走查通过。

---

## 10. 已拍板 / 仍待确认

**已拍板（无人值守下按此执行，有异议再改）**

- 全局视图只列活跃会话，包含当前项目（D1）。
- 旧跨项目卡片/页签整套删除，不保留兼容开关（D2、D19）。
- 切换状态本机记忆，默认本项目（D4）。
- 缓存只放内存、最多 5 个项目、不落本地存储（D9、D10）。
- 缓存命中跳过固定淡出，但 `POST /api/project` 仍等待完成（D11）。
- 本期保留整树重建，拆细重建后置（D16）。
- 后端只删除旧 `by-project` 接口，不新增/不改现有接口（D17）。

**仍待确认（不阻塞本期）**

- 后续是否需要「全部历史会话（含已读）」的全局列表——需要后端新接口 + 分页。
- 实测切换延迟后是否需要做「cookie 切换前先画缓存」的乐观渲染。
- 是否需要把整棵界面树的重建范围拆细。

---

## 11. 追加需求（2026-12-29 晚）：底部排序菜单 + 当前项目标签加显

原型：`docs/plans/2026-12-29-session-sort-and-project-tag-demo.html`

### 11.1 底部 footer：作用域切换 + 排序

- 底部改成一整条 **footer**（底色比列表区深一层 `--bg-tertiary` + 上方 1px 分隔线），与上面的列表区明确区分，不再是一条跟列表同底色的 tab 栏。
- footer 左边是「本项目 / 全局」两段胶囊滑块（`SessionScopeSwitch.vue` 改为胶囊样式），右边是排序按钮：**有底有边的小按钮**（`--bg-secondary` 底 + 1px 边框 + 圆角），和左侧滑块视觉上分成两类控件。
- 排序按钮 280px 显示图标 + 当前排序名（+ 小箭头），220px 窄侧栏只留图标；点开在按钮上方弹出小菜单（复用 `PopupMenu.vue`），列出排序方式单选：
  - 最近活动（`updated_at` 降序）
  - 创建时间（`created_at` 降序）
  - 手动排序（用户拖拽的 `sort_order`）
- 菜单底部加一条独立的开关项「空会话沉底」：没发过消息的会话（`updated_at` 为空）无论哪种排序都压在最后；发第一句话后自动回到正常位置。
- 选中的排序方式写入 `localConfig`（本机记忆，同 `sessionGlobalScope`），本项目与全局视图共用；后端 `chat.session_sort_recent` 开关由这个菜单接管（默认「最近活动」），设置页那一项保留读值即可，或后续删除。
- 排序在服务端做（`internal/service/chat.go` 的 `sessionOrderColumn` / 分页游标一起改），前端只传 `sort` 参数，两套列表走同一套查询。

### 11.2 全局视图里当前项目的标签加显

- 现状：所有项目标签都是同一套淡底淡边（`utils/projectTag.ts`），当前项目的行与其他项目看起来一样。
- 改法：全局视图里**当前项目**的行，项目标签换成同色淡底 + 项目色实线边框 + 半粗字，**只靠边框和字重区分，不加「当前」字样**；别的项目保持淡色标签。字重靠 `projectTagStyle` 的 inline `font-weight: 600`，安卓 WebView 的加粗补偿（`[data-webview-mode]` 下加 `-webkit-text-stroke`）与聊天加粗同一机制，见 `web/css/markdown-common.css`。
- 颜色仍由项目路径哈希决定（`projectTagStyle`），当前项目的强调只多一层（实线边框），不改哈希配色。
