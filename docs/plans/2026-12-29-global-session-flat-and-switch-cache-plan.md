# 全局会话平铺与项目切换缓存：实施计划

- 日期：2026-12-29
- 设计文档：`docs/plans/2026-12-29-global-session-flat-and-switch-cache-design.md`
- 范围：`web/src/` + 删除后端旧接口 `/api/ai/sessions/by-project`（不新增/不改其他后端接口）
- 交付顺序：**第一阶段**（T1–T4，全局平铺视图 + 删除旧设计）可独立上线；**第二阶段**（T5–T8，项目快照缓存 + 异步刷新）在其上叠加。
- 验证原则：只跑受影响范围，不跑全量 vitest；纯前端完成后必须 `npm run build`；最终在独立实例（独立端口 + 临时数据目录）走查，不碰 20000 主服务。

---

## 分工总览

| 任务 | 范围 | 改什么 | 验证 |
|---|---|---|---|
| T1 | `composables/useCrossProjectSessions.ts` + 测试 | 重写为全局活跃会话平铺（含当前项目、去重、排序、项目标签字段） | `npx vitest run web/src/composables/__tests__/useCrossProjectSessions.test.ts` |
| T2 | 配置 / 设置 / i18n / 旧组件删除 | 新增 `sessionGlobalScope`，删除 `sessionOtherProjectMode`、`OtherProjectCards.vue`、`SessionListTabs.vue`、相关测试与文案 | 相关 vitest + `grep` 确认无残留 |
| T2b | 后端删除旧 `by-project` 接口 | 删除 `ServeProjectSessions`、路由、OpenAPI 条目、测试文件 | `go build ./...`、`go test ./internal/handler -run "ProjectSessions\|OpenAPI\|Route"`、`go test ./internal/api` |
| T3 | `SessionScopeSwitch.vue`、`GlobalSessionList.vue`、`SessionList.vue`、`SessionSidebar.vue`、`SessionDrawer.vue` | 底部滑块切换、全局平铺列表组件、列表分支、抽屉去页签 | `SessionListHeader.test.ts`、`SessionList.test.ts`、`SessionSidebar.test.ts`、`SessionDrawer.test.ts`、新 `GlobalSessionList.test.ts` |
| T4 | 全局列表键盘导航/滚动 | 独立 `useListNav`、`confirmHighlighted`、当前行滚动 | `GlobalSessionList.test.ts` |
| T5 | 新增 `composables/useProjectSwitchCache.ts` + 测试 | 内存 LRU 快照模块（版本号、大小限制、接口） | 新 `useProjectSwitchCache.test.ts` |
| T6 | `App.vue` 的 `hotSwitchProject` + `useSessionIdentity.ts` + `useChatSession.ts` + `SessionList.vue` | 捕获/恢复快照、命中跳过固定淡出、后台并行刷新、聊天首屏与身份对齐 | `useChatSession.test.ts`、`useSessionIdentity.test.ts`、新增切换相关单测 |
| T7 | `App.vue` / 缓存模块 / 认证与错误路径 | generation 守卫、登出清空、404/403 清理、失败回滚、面板迟到覆盖防护、日志 | 上述测试补充 + 独立实例走查 |
| T8 | 全量收口 | 类型检查、构建、独立实例真实走查（全局列表 + 跨项目秒切 + 异步刷新） | `npm run typecheck`、`npm run build`、受影响 vitest、Playwright 走查 |

---

## T1 · 数据层重写（`useCrossProjectSessions.ts`）

文件：`web/src/composables/useCrossProjectSessions.ts`、`web/src/composables/__tests__/useCrossProjectSessions.test.ts`

1. 类型调整：
   - `CrossProjectSession` 增加 `projectPath: string`、`projectName: string`、`projectDisplayPath: string`。
   - 删除 `CrossProjectGroup`（或仅内部临时使用，不再导出）。
2. `fetchOverview()`：
   - 保留 5s 超时与 `AbortController`。
   - 遍历 `data.projects`，**删除 `name === currentProject` 的跳过逻辑**；空会话的「最近活跃项目」分组直接跳过。
   - 对每个会话 `toSession` 后补项目字段：`projectPath = name`，`projectName = baseName(name)`，`projectDisplayPath = abbreviatePath(name, homeDir)`。
   - 去重键 `${projectPath}\0${id}`；`sessions` 按 `updatedAt` 降序，相同则按 `projectPath`、`id` 升序。
3. 状态与导出：
   - `sessions = ref<CrossProjectSession[]>([])`、`total`（= sessions.length）、`loading`、`loaded`。
   - 删除 `groups`；保留 `refresh`、`scheduleRefresh`、并发合并逻辑、模块顶层 watch 与 WS 订阅。
   - `resetCrossProjectSessionsForTest()` 清空 `sessions` 与所有内部状态。
4. 测试要点：
   - 返回结果包含当前项目会话。
   - 全局排序按 `updatedAt` 降序，相同时间稳定。
   - 同 id 不同项目两条都保留（去重键含项目路径）。
   - 只有 `lastActiveAt` 的空分组不产生行。
   - 超时/失败保留旧快照；并发刷新合并。
   - WS `session_update` 触发防抖刷新（现有测试保留并改断言字段）。

---

## T2 · 配置、设置与旧设计清理

文件：
- `web/src/composables/useSettingsConfig.ts`
- `web/src/components/settings/settingsFieldMap.ts`
- `web/src/components/settings/__tests__/settingsFieldMap.test.ts`
- `web/src/composables/__tests__/useSettingsConfig.test.ts`
- `web/src/i18n/locales/zh.ts`、`web/src/i18n/locales/en.ts`
- 删除：`web/src/components/session/OtherProjectCards.vue`、`SessionListTabs.vue`、`__tests__/OtherProjectCards.test.ts`、`__tests__/SessionListTabs.test.ts`、`__tests__/projectCardIdleShape.css.test.ts`

改动：
1. `localDefaults`：删除 `sessionOtherProjectMode: 'strip'`；新增 `sessionGlobalScope: 'project'`，注释说明是本机显示偏好、跨项目保持。
2. `settingsFieldMap.ts`：删除 `sessionOtherProjectMode` 这一行（连同 `recentProjectCardsSectionHeader` 若因此无其他项使用，也一并删）。
3. `zh.ts` / `en.ts`：
   - 删除 `session.tabProject`、`session.tabCross`、`session.crossEmpty`、`settings.items.sessionOtherProjectMode`、`...Desc`、`...Strip`、`...Tabs`。
   - 新增切换按钮提示：如 `session.globalScopeToGlobal: '查看全局活跃会话'`、`session.globalScopeToProject: '回到本项目会话'`（中英文各一份）。
4. `sessionRowStatus.ts` 头部注释中提及 `OtherProjectCards.vue` 的文字改掉。
5. 删除旧组件与旧测试；全仓 grep `sessionOtherProjectMode|OtherProjectCards|SessionListTabs|crossEmpty|tabCross|tabProject` 确认无生产引用。
6. `settingsFieldMap.test.ts` 删除旧选项断言（约 1614–1731 行相关块）；补一条「`sessionGlobalScope` 默认 `'project'`」的断言（如 `localDefaults` 有集中测试）。

---

## T2b · 删除后端旧 `by-project` 接口

文件：
- `internal/handler/chat_session.go`（删除 `ServeProjectSessions`，`:242` 起）
- `internal/handler/handler.go`（删除 `:520` 路由注册）
- `internal/handler/session_by_project_test.go`（整个删除）
- `internal/api/openapi.yaml`（删除 `/api/ai/sessions/by-project` 条目，`:4169` 起）

说明：
- 该接口唯一调用方是已删除的 `OtherProjectCards.vue`，删除后无任何生产调用。
- **保留** `GET /api/ai/sessions/overview` 及其响应结构（新全局视图 + Android/桌面悬浮窗共用）；`appendRecentProjectCards` / `lastActiveAt` 也保留，Android 仍在消费。
- 删除路由后必须同步 OpenAPI，否则 `openapi_drift_test.go` 与路由守卫测试会红。

验证：

```bash
go build ./...
go test ./internal/handler/ -run "ProjectSessions|OpenAPI|Route"
go test ./internal/api/
grep -rn "by-project\|ServeProjectSessions" internal web/src --include=*.go --include=*.ts --include=*.vue --include=*.yaml
```

预期只剩历史文档提及（如 `docs/`），代码与 OpenAPI 无引用。

---

## T3 · 底部滑块、全局列表与宿主接线

文件：
- `web/src/components/session/SessionListHeader.vue` + `__tests__/SessionListHeader.test.ts`
- 新增 `web/src/components/session/GlobalSessionList.vue` + `__tests__/GlobalSessionList.test.ts`
- `web/src/components/session/SessionList.vue` + `__tests__/SessionList.test.ts`
- `web/src/components/session/SessionSidebar.vue` + `__tests__/SessionSidebar.test.ts`
- `web/src/components/session/SessionDrawer.vue` + `__tests__/SessionDrawer.test.ts`

改动：

### T3.1 新增 `SessionScopeSwitch.vue`
- props：`modelValue: 'project' | 'global'`；emits：`update:modelValue`。
- 模板：两段按钮「本项目 / 全局」，背后一个 `.scope-thumb` 滑块，`modelValue === 'global'` 时平移 100%；`role="tablist"`、按钮 `role="tab"`、`aria-selected`。
- 点击只 emit 变化值；相同值不重复 emit。
- 样式沿用主题变量与 `--dp` 尺寸，高度与旧底部页签接近，左右留边距，位于列表滚动区之外。
- 测试：默认本项目高亮；点击全局 emit `global`；切换后 thumb 带 `is-global` 类；`aria-selected` 同步。

### T3.2 新增 `GlobalSessionList.vue`
- props：`sessions: Array`、`currentSessionId: String`、`runningSessionIds: Set`、`isActive: Boolean`。
- emits：`['select']`，载荷 `(sessionId, backend, projectPath)`。
- 模板：
  - 滚动容器 `.global-session-list`。
  - 每行 `button.global-session-item`（**不要用 `.session-item`**），`data-session-id`、`data-project-path`。
  - 行内：状态（运行中/待审批/未读）、标题、项目标签（`Folder` 图标 + `projectName`，`title=projectPath`）、相对时间、专家图标与名称、群聊标识。
  - 空态：`loading && sessions.length === 0` 显示加载态；否则显示「暂无活跃会话」（新增 i18n key，如 `session.globalEmpty`）。
  - 当前会话行加 `.active`。
- 点击：`emit('select', session.id, session.backend, session.projectPath)`。
- 时间格式化、专家信息、运行状态样式尽量复用现有工具/类（`formatRelativeTime`、`AgentIcon`、`sessionRowStatus`），不要另造一套视觉。
- 样式：行高、左右内边距、分隔线对齐现有会话行；项目标签最大宽度省略；窄侧栏优先保标题。

### T3.3 `SessionList.vue`
- props 新增 `globalScope: { type: Boolean, default: false }`；删除 `activeTab` prop 与 `update:activeTab` emit。
- 模板：
  - `globalScope` 为真：渲染 `<GlobalSessionList :sessions="globalSessions" ... @select="selectCrossSession" />`；本项目列表容器用 `v-if="!globalScope"` 隐藏（不要只 `v-show`，避免两套键盘导航同时存在）。
  - 删除 `OtherProjectCards` 两处使用与 `.session-list-pane--cross` 分支。
- 脚本：
  - `useCrossProjectSessions()` 改为取 `sessions`（原 `groups` 删除）。
  - 删除 `tabsMode`、`activeTab` 相关 watcher、`OtherProjectCards` 引入。
  - `selectCrossSession(session, projectPath)` 调整参数形态（现在由 GlobalSessionList 直接 emit 三参数，可让模板用 `@select="(id, backend, path) => emit('select', id, backend, path)"` 或统一函数）。
  - 本项目 `useListNav` 的 `isOpen` 增加 `!props.globalScope`。
- 测试：
  - 全局模式渲染全局行、隐藏本项目行、不渲染旧卡片/页签。
  - 点全局行 emit 三参数。
  - 本项目模式行为不变。
  - 删除原 2584 行附近的 `sessionOtherProjectMode` 相关用例，替换为全局模式用例。

### T3.4 `SessionSidebar.vue`
- 删除 `SessionListTabs` 引入与模板、`activeTab` 状态、`v-model:active-tab`。
- 读 `localConfig.sessionGlobalScope` 计算 `globalScope`（`=== 'global'`）。
- 在侧栏底部（`SessionList` 之后、滚动区之外）渲染 `<SessionScopeSwitch :model-value="globalScope ? 'global' : 'project'" @update:model-value="setScope" />`，`setScope` 调 `setLocalConfig('sessionGlobalScope', ...)`。
- 给 `SessionList` 传 `:global-scope`。
- `handleSelect` 已透传三参数，保持不变。
- 测试：滑块点击写配置；全局模式下列表收到 prop；不再渲染页签；刷新/重建后读取已存配置。

### T3.5 `SessionDrawer.vue`
- 删除 `SessionListTabs` 引入、模板与 `activeTab`。
- `SessionList` 不传 `globalScope`（默认 false），抽屉固定本项目视图。

---

## T4 · 全局列表键盘导航与滚动

文件：`web/src/components/session/GlobalSessionList.vue`、`SessionList.vue`

1. 在 `GlobalSessionList.vue` 内建独立 `useListNav`：
   - `getCount: () => props.sessions.length`
   - `onConfirm: (i) => { const s = props.sessions[i]; if (s) emit('select', s.id, s.backend, s.projectPath) }`
   - `scrollSelector: '.global-session-item'`
   - `scrollContainer: () => listRef.value`
2. 全局键盘入口沿用侧栏现有 document 级按键处理方式（与 `SessionList` 的 `useListNav` 同款接线，但只在 `props.isActive && !projectListVisible` 时生效）：
   - 上下键移动高亮；Enter 用 `confirmHighlighted()`（无高亮不动作）。
   - 高亮样式 `.global-session-item.nav-active`，与现有列表高亮一致。
3. `watch(() => props.sessions.length, () => listNav.reset())`；`watch(() => props.currentSessionId, ...)` 滚动当前行到可视区。
4. 确保本项目列表的 `useListNav` 在 `globalScope` 为真时 `isOpen` 返回 false，避免两套同时响应按键。
5. 测试：
   - 全局模式下 ArrowDown/Enter 选中正确行并 emit 三参数。
   - 无高亮时 Enter 不 emit。
   - 本项目模式按键不影响全局列表（互斥）。

---

## T5 · 项目快照缓存模块

新增：`web/src/composables/useProjectSwitchCache.ts`、`web/src/composables/__tests__/useProjectSwitchCache.test.ts`

1. 常量：`SNAPSHOT_VERSION = 1`、`MAX_PROJECTS = 5`、`MAX_MESSAGES = 100`、`MAX_MESSAGE_BYTES = 512 * 1024`。
2. 类型 `ProjectSnapshot` 按设计文档 5.2 定义（字段全部可选，便于增量 patch）。
3. 内部 `Map<string, ProjectSnapshot>` + LRU：`peek`/`restore` 命中时移到末尾；`set` 超 5 个删最前。
4. 导出：
   - `captureProjectSnapshot(path, source)` 或在调用方组装后 `putProjectSnapshot(path, snapshot)`（实现时择一，避免模块反向依赖各 composable；推荐调用方组装、模块只负责存取与裁剪）。
   - `putProjectSnapshot(path, snapshot)`：写入前做版本/大小裁剪（消息超限截断最近 100 条，序列化超 512KB 丢弃消息部分）。
   - `getProjectSnapshot(path)`：版本不匹配删除并返回 null。
   - `patchProjectSnapshot(path, patch)`：仅当条目存在时合并。
   - `invalidateProjectSnapshot(path)`、`clearProjectSnapshots()`、`resetProjectSwitchCacheForTest()`。
   - `getSnapshotStatsForTest()`（可选，便于断言 LRU）。
5. 测试：
   - 存取往返、深拷贝隔离（修改返回值不影响缓存）。
   - 超过 5 个项目淘汰最久未用；命中后顺序更新。
   - 版本不匹配返回 null 并删除。
   - 消息条数/字节上限裁剪。
   - `clear` / `invalidate` 行为。

---

## T6 · 接入 `hotSwitchProject` 与首屏恢复

文件：`web/src/App.vue`、`web/src/composables/useSessionIdentity.ts`、`web/src/composables/useChatSession.ts`、`web/src/components/session/SessionList.vue`

### T6.1 捕获离开项目
在 `App.vue` `hotSwitchProject` 的前置拦截之后、清空状态之前（约 `:1140` 附近）：
- 组装离开项目快照并 `putProjectSnapshot(previousProjectPath, ...)`：
  - `store.state` 的基础字段与计数、git 字段、`tasks`、`hostApps`（`useHostApps` 暴露的当前列表）。
  - 当前会话身份（`sessionIdentity` 的 currentSessionId/Title/Backend/SessionType/Archived/Task/AgentId/ModelId/ModelName/autoApprove/cruise）。
  - 当前会话首屏消息与分页/滚动位置：从聊天 composable 暴露一个只读 `getChatSnapshot()`（消息数组深拷贝、`hasMore`、最旧游标、滚动位置）。
  - 当前项目会话列表首屏：`SessionList` 的数据目前是组件内 `sessions` ref；在 `useChatSession` 或新建轻量模块级 store 里暴露「当前项目列表快照」（推荐：在 `SessionList.vue` 通过 `defineExpose` 暴露 `getSnapshot()` / `hydrateSnapshot(rows)`，由 `App.vue` 通过 `sessionSidebarRef` 取；抽屉侧不参与项目切换落地视图。若 `defineExpose` 链路复杂，可改为把列表快照放进 T5 模块，由 `SessionList` 在加载/变更时主动写入，读取时按项目路径取）。
  - 面板位置：`loadProjectPanel(previousProjectPath)` 或当前 `leftTab`/`activeTab`/`currentFile` 元信息。
- 注意捕获必须在 `reset*` 与 `leaveInputDraft` 之前完成。

### T6.2 缓存命中时跳过固定淡出
- 在 `hotSwitchProject` 开始时 `const snapshot = getProjectSnapshot(newProjectPath)`。
- Phase 1：`switchingProject = true; await nextTick(); if (!snapshot) await sleep(150)`。
- 保留现有错误提示与 `store.setProject` 失败返回。

### T6.3 恢复快照
- `store.setProject` 成功后：
  - `const token = ++switchGeneration`。
  - 现有 `reset*` 全部执行；**不要**清空 T5 缓存模块。
  - 若 `snapshot` 存在：
    - 写回 `store.state` 计数/git/任务等；`rootPaths/homeDir/limits` 以 `setProject` 返回为准（覆盖快照里的旧值）。
    - 恢复当前会话身份字段；恢复首屏消息、分页状态、滚动位置；设置标记 `hydratedFromSnapshot`（可用模块级标志或 `store` 临时字段，供 `ChatPanelContent` 首次 `loadHistory` 识别）。
    - 恢复当前项目会话列表：让 `SessionList` 在挂载时优先用快照行渲染，而不是先空白等 `/api/ai/sessions`。
    - 恢复面板：`leftTab` / `activeTab` 用快照面板（宽屏分支保留现有 `resolvePanelTab` 校验）。
  - 换 `projectKey`，`switchingProject = false` 立刻淡入。
- `useChatSession.ts`：
  - 新增 `getChatSnapshot()`（只读导出）与 `hydrateChatSnapshot(snapshot)`。
  - `loadHistory` 首次挂载路径：若已由快照恢复，先用缓存消息渲染，后台再按现有逻辑刷新（`skipIfUnchanged` 或差异合并），避免清空重画导致闪烁；若回包 sessionId 与快照不一致，以回包为准整组替换。
- `useSessionIdentity.ts`：
  - `initSessionFromAPI` 在快照命中路径下不再阻塞落地：`App.vue` 改为不 `await`（或等待其 promise 仅在无快照时），回包后更新字段；如返回的 sessionId 与快照不同，按现有逻辑修正身份并通知聊天区重载。
- `SessionList.vue`：
  - 挂载时若当前项目存在列表快照则先填 `sessions`，`loadSessions()` 回包后替换并更新快照。

### T6.4 后台刷新
- 把当前 Phase 6 的等待拆成不阻塞落地：
  - 无快照：保持现状（等 `initSessionFromAPI`、`restoreProjectWorkspace` 后再落地）。
  - 有快照：`initSessionFromAPI`、`restoreProjectWorkspace`、`loadSessionsOnce`、`loadGitBranch`、`loadTasks`、`loadConfig`、`loadSSHInfo`、`loadTerminalStatus`、`loadHostApps`、待办/用量等全部并行发起，不阻塞 `switchingProject = false`。
- 每个回包回调进入统一守卫：`if (token !== switchGeneration) return`。
- 成功回包后 `patchProjectSnapshot(resolvedProjectPath, ...)` 更新对应字段；失败只记日志（`appLog`），保留快照。
- Phase 7 跨项目打开会话：
  - 快照里有该会话消息：先渲染缓存，再 `markSessionRead` + 刷新列表；保持 `armPendingOpenSession` 不重复触发闪烁。
  - 快照没有：保持现有 `openPendingSessionWhenReady` 等待逻辑。
- 面板恢复：`applyProjectPanel` 在快照命中时使用快照面板立刻生效；后台 `restoreProjectWorkspace` 完成后，若 `currentPanelTab` 已被用户手动改变（记录面板变更序号或比较快照面板与当前面板），只更新 `currentFile`/目录，不改面板。

### T6.5 测试
- 新增/扩展（可放 `web/src/composables/__tests__/useChatSession.test.ts`、`useSessionIdentity.test.ts` 或新建 `hotSwitchProject.cache.test.ts` 抽取可测纯函数）：
  - 快照命中：恢复后立即有会话列表/身份/消息，且 `initSessionFromAPI` 被调用但不阻塞。
  - 快照未命中：行为与现状一致。
  - 回包 sessionId 不一致时以回包替换。
  - 首屏消息超限裁剪不崩溃。
- 如 `hotSwitchProject` 难以直接单测，把「组装/恢复快照」抽成 `composables/useProjectSwitchState.ts` 的纯函数并单测；`App.vue` 只做编排。

---

## T7 · 竞态、失效与异常

文件：`web/src/App.vue`、`web/src/composables/useProjectSwitchCache.ts`、`web/src/composables/useChatSession.ts`、`web/src/stores/app.ts`

1. `let switchGeneration = 0`（模块级，App.vue 内）；每次 `setProject` 成功递增；所有后台回调校验。
2. 连续切换：前一次后台回调被丢弃；面板重入守卫保留（`store.state.projectRoot === resolvedProjectPath`）。
3. 登出清理：在认证状态变为未登录/切换账号处调用 `clearProjectSnapshots()`（`App.vue` 的 `isAuthenticated` watch 或登出处理）。
4. 项目错误清理：
   - `NotADirectory` 分支：`invalidateProjectSnapshot(newProjectPath)`。
   - `AccessDenied` 分支：同样清理。
   - 任何刷新返回 404/403 的项目：清理对应快照（可在 `loadSessionsOnce`/overview 失败处按需处理，至少覆盖切换失败路径）。
5. 失败回滚：`store.setProject` 失败不恢复快照，保持原项目；`switchingProject` 复位；`releasePanelSwitch()` 仍由 finally 兜底。
6. 日志：缓存命中/未命中、恢复耗时、刷新失败用 `appLog.i/w/e`，不裸 `console.*`。
7. 测试：
   - 旧 generation 回包不写状态/缓存。
   - 登出清空。
   - 切换失败不污染原项目快照与状态。

---

## T8 · 收口与验证

### 8.1 自动检查

```bash
cd /home/loadmin/clawbench
npx vitest run \
  web/src/composables/__tests__/useCrossProjectSessions.test.ts \
  web/src/composables/__tests__/useProjectSwitchCache.test.ts \
  web/src/composables/__tests__/useSettingsConfig.test.ts \
  web/src/components/session/__tests__/GlobalSessionList.test.ts \
  web/src/components/session/__tests__/SessionListHeader.test.ts \
  web/src/components/session/__tests__/SessionList.test.ts \
  web/src/components/session/__tests__/SessionSidebar.test.ts \
  web/src/components/session/__tests__/SessionDrawer.test.ts \
  web/src/components/settings/__tests__/settingsFieldMap.test.ts \
  web/src/composables/__tests__/useChatSession.test.ts \
  web/src/composables/__tests__/useSessionIdentity.test.ts
npm run typecheck
npm run build
```

- 跑前确认没有并发 `vitest`/`npm run build` 在跑（AGENTS 约束）。
- 检查全仓残留：

```bash
grep -rn "sessionOtherProjectMode\|OtherProjectCards\|SessionListTabs\|crossEmpty\|tabCross\|tabProject" web/src
grep -rn "by-project\|ServeProjectSessions" internal web/src --include=*.go --include=*.ts --include=*.vue --include=*.yaml
```

预期无生产引用；如文档/注释提及历史可保留说明性文字但不要留代码引用。

- 后端删除验证：

```bash
go build ./...
go test ./internal/handler/ -run "ProjectSessions|OpenAPI|Route"
go test ./internal/api/
```

### 8.2 独立实例走查

- 起独立实例：`./clawbench --port 20030 --data-dir /tmp/global-session-verify`（或 `go build -o /tmp/clawbench-verify ./cmd/server` 后启动），绝不使用 20000。
- 准备至少两个真实项目，每个项目有：
  - 一个运行中/未读/待审批会话（可用真实模型发起一轮后不读，或用现有数据制造未读）。
  - 若干普通历史会话。
- 用 Playwright MCP 无头浏览器走查：
  1. 宽屏打开会话列表，底部看到「本项目 / 全局」滑块；切全局 → 看到跨项目活跃会话平铺、按时间降序、带项目标签、无旧卡片/页签；滑块选中态清晰。
  2. 点别的项目的行 → 一次点击切到该项目并打开目标会话；点当前项目行 → 不触发项目切换。
  3. 刷新页面 → 全局/本项目记忆保持。
  4. 切回刚访问过的项目 → 界面立即出现上次内容（录屏或计时确认不等接口），随后后台刷新完成无闪烁、无旧项目标题/会话残留。
  5. 快速连续切两个项目 → 最终界面与数据属于最后一个项目。
  6. 制造未保存编辑/进行中会议 → 拦截行为与之前一致。
  7. 窄屏/抽屉 → 无全局按钮、无页签，固定本项目列表。
  8. 设置页 → 无「其他项目会话的展示方式」选项。
  9. 刷新页面后底部滑块仍停在之前选中的一侧。
- 截图逐项肉眼确认（表头按钮不挤压配额条/标题，全局行项目标签不溢出）。

### 8.3 交付说明

- 只提交本次相关文件；工作区里无关的既有修改原样保留。
- 说明改动文件、验证结果、独立实例走查结论。
