# 前端路由化改造方案分析 — 设计文档

日期：2026-12-23

## 背景

工作流下钻页（节点会话 → 全景图、画布 → 工作流列表）内滑返回失效，原因是这两个下钻层没有向 `useBackHandler` 注册返回处理。补登记之后引出这个问题：**现在的「导航栈」如果换成 vue-router，能不能一劳永逸？**

结论先说：

- **路由解决不了这次的问题本身**。这次失效的原因是「进入节点会话时没有在任何地方记下'上一个状态'」，换成路由也要显式写一句「进入节点就改地址」，漏写照样回不去。
- **路由能解决的是这类漏登记的重复劳动**：让「有上一层」这件事由路由统一管理，而不是每个组件自己记得注册。
- **路由解决不了弹层/抽屉**：BottomSheet、ModalDialog、PopupMenu、抽屉里的嵌套抽屉、文件会话内的滚动位置/来源追踪，这些仍然是自定义状态机，路由管不到。
- 因此文档是「如果决定做，要动哪些、代价多大、分几步」。

## 现状盘点

### 没有路由，用三件小工具拼出了导航

| 工具 | 文件 | 管什么 |
|---|---|---|
| 文件历史栈 | `web/src/composables/useFileNavStack.ts` | 文件预览之间的前进/后退、滚动/渲染模式还原（上限 20 条，浏览器语义） |
| 跳转来源 | `web/src/composables/useNavigationContext.ts` | 一条「从哪里跳来的」记录（chat/task/file/browse/history/live/share/app/selfimprove…），跨界面返回用；只有一层，不是栈 |
| 页面登记表 | `web/src/composables/useBackHandler.ts` | `registerBackHandler({ id, canGoBack, goBack, priority })`；弹层 `PRIORITY_OVERLAY=1000` 覆盖抽屉按创建序自注册、页面级 `PRIORITY_PAGE=100`；无处理时走「再滑一次退出」 |

统一裁决在 `useNavigationStateMachine.ts`：顶层弹层 → 行内编辑 → browse 搜索/多选 → 文件栈 → 跳转来源 → 关闭覆盖层 → 父目录 → 其他页面处理器。判定 `canHandleBack` 是同步纯谓词（Android 原生同一 tick 读 `window.__clawbenchBackHandled`），导航 `navigateBack` 是异步的。

### 已注册页面级返回（PRIORITY_PAGE）的界面

`settings`、`git-history`、`tasks`、`mail`、`live`、`forge`、`workflow`（本次补）、`workflow-node`（本次补，在 ChatPanelContent 内）。

### 已注册覆盖层返回（PRIORITY_OVERLAY，含自注册 17 处）

BottomSheet、ModalDialog、DialogOverlay、PopupMenu、Lightbox、BlockLandscape、UpgradePromptOverlay、WelcomeOverlay、AgentInstallDialog、SessionSearchDrawer、MessageClustersDrawer、AgentAvatarDrawer、CopyAgentDrawer、PasswordChangeDialog、ProviderFormDialog、UpgradeDialog、TaskCreateHintDialog、GitHistoryDrawer 等。

### 状态放在哪（路由化的关键：这些都要进 URL 才算真路由化）

- 页签：`activeTab` / `leftTab` / `activePane` / `leftCollapsed` / `chatCollapsed`（`App.vue`、`useWideScreenLayout.ts`）
- 当前会话：`useSessionIdentity` 的 `currentSessionId`，加 `currentSessionType`、当前项目（cookie `clawbench_project`/projectRoot）
- 各面板内部的下钻状态，全是组件内 `ref`：
  - 设置：`useSettingsNavigation.ts` 的 `navStack`（数组，最深 3 层：分类 → 详情抽屉）
  - Git 历史：`currentView`（commits/files/diff/manage）、选中 SHA、选中文件名
  - 任务：`currentView`（list/settings）、`selectedTaskId`、`execDetailOpen`、`formViewOpen`
  - 邮件：`view`（list/reader/compose）、当前 folderId、messageId
  - 会议：`view`（list/create/join/meeting/detail）、`detailToken`
  - 文件视图：`fileNav` 栈、当前文件路径
  - 工作流：`WorkflowTab.editing`（流程 id）、`ChatPanelContent.workflowNode`、运行会话
- 跨界面的一次性请求：`openWorkflowRequest`、`newWorkflowRequest`、`openPendingSessionWhenReady`、plugin deeplinks、通知点击跳转
- 服务端深链页（独立于主 SPA）：`/share/{token}`（`internal/plugin/share/file_share.go`），已有自己的 `pushState`/`popstate`（`ShareView.vue`、`DirShareView.vue`）
- 客户端外壳：Android `MainActivity.onBackPressed` 派发 `clawbench-back-press` 并同步读标志；桌面 Electron 主进程管窗口；鸿蒙 ArkWeb

### 为什么当初没上路由

`docs/spec/client/frontend-architecture.md` 写明：移动端优先的 Tab 式布局不需要 URL 路由，省去配置复杂度，代价是无法用 URL 深链到特定页面。外部深链目前靠自定义事件（plugin deeplinks）、服务端 `?project=`、`/share/{token}` 等旁路解决。

## 路由能解决什么、不能解决什么

| 问题 | 现在 | 换成路由 |
|---|---|---|
| 新增下钻层忘了登记 → 返回失效 | 会发生（这次就是） | 仍要显式写「进入时 push」，但**有浏览器/系统后退兜底**，且新增一层通常伴随新增路由记录，漏的概率低 |
| 刷新页面回到初始界面、状态丢失 | 会 | 可以修好（状态在 URL），但要先把状态搬进 URL |
| 从外部链接直达某个下钻页 | 只能走旁路（一次性 event / request ref） | 天然支持 |
| 弹层、抽屉、嵌套抽屉的层级 | 自注册优先级 | **不变**，路由管不到，仍是自定义状态机。ModalDialog/BottomSheet 在全仓 17+ 处自注册 |
| 文件内滚动/阅读位置还原、来源追踪、目录游历事务 | `useFileNavStack` / `useNavigationContext` / `useDirectoryReturn` | **不变**，路由只能记路径，滚动位置与阅读锚仍是自定义 |
| 宽屏两栏（左栏页签 + 右栏聊天）各自独立的返回层级 | `props.active` + `PRIORITY` 判定 | 路由模型是单一线性历史，**双栏并存是改造成本最高的一块**：要么两条独立 history 栈（vue-router 不支持），要么退化成单栏历史 |
| Android 物理/预测返回、内滑手势 | 自定义判定并同步写标志 | 要重写成「调 router.back()」，同时保留双重返回退出保护；原生侧契约（同步读标志）可能要改 |
| 服务端 `/share/{token}` 独立页 | 已有自己的 history 逻辑 | 与主 SPA 的路由无关，不动 |

## 如果要做的改法（分步）

### 第 0 步：范围收敛（必做）

不追求「全站路由化」。建议只把**左栏页签内的下钻层级**路由化（工作流画布、节点会话、Git 历史、任务详情、邮件、会议、设置 navStack），这两类收益最大、状态最少。右栏聊天会话切换、文件预览栈、弹层不进路由。

### 第 1 步：定义路由表

新增 `web/src/router/index.ts`（`createRouter` + `createWebHistory`），路由大致：

```
/app                                 主界面（保留当前页签 + 会话，作为默认）
/app/:projectId?                     —
/p/:project/workflow                 工作流列表
/p/:project/workflow/:id             画布
/p/:project/chat/:sessionId          运行会话 / 普通会话（只读一层）
/p/:project/chat/:sessionId/node/:nodeId   节点会话视图
/p/:project/git                      提交列表
/p/:project/git/:sha                 提交详情
/p/:project/tasks /:taskId          任务
/p/:project/mail / :folderId / :messageId
/p/:project/settings/:category?
/p/:project/live / :token
```

原则：**URL 只编码「用户能说出名字的位置」**（哪个项目、哪个页签、哪个实体），不编码瞬时状态（滚动、折叠、输入框草稿、弹层开关）。

### 第 2 步：状态搬家

- `currentProject` / `currentSessionId`：从 `App.vue` 的 ref 改成路由参数驱动；`switchSession()` 内部改为 `router.push`（保留现有函数签名，行为不变，减少调用方改动）。
- 各面板组件内 `ref`（`editing`、`currentView`、`view`、`navStack`…）：改为 `computed` 读写路由参数。`useSettingsNavigation` 的 `navStack` 天然是 URL 路径段，最容易搬。
- 一次性请求（`openWorkflowRequest` 等）：改成 `router.push({ path, query /* 或 state */ })` 后由目标组件 `onMounted` 消费；现有 request ref 可保留作为兜底。
- 宽屏双栏：`leftTab` 保留本地状态不路由；左栏内部下钻走路由。**右栏聊天不参与路由**（它是并存的第二栏，没有独立历史）。

### 第 3 步：返回入口改接路由

- `useNavigationStateMachine` 的「其他页面处理器」`canHandleOther` / `handleOther` 改调 `router.back()`；`useFeatureBackHandler` 逐步删除（settings/git-history/tasks/mail/live/forge/workflow）。
- `useBackHandler` 保留给覆盖层（PRIORITY_OVERLAY）与文件栈；状态机保留前 6 步，第 7 步换成路由后退。
- Android `onBackPressed` 的同步判定：从「调用各注册 handler 的 `canGoBack`」改为「查路由是否还有上一级」（`router.options.history.state.back !== null` 同步可读），标志语义不变。
- 文件预览（`view` 页签）当前在 `fileNav` 栈里，可继续留在路由外，也可以**作为路由的一层**：`/p/:project/files/*path`。建议先留外，减少风险。

### 第 4 步：服务端支持

`ServeIndex`（`internal/handler/static.go`）目前对未知静态路径返回 404，路由化后任意前端路径刷新都要回退 `index.html`。需要给 `/p/**`（按实际前缀）加 SPA fallback，且要排在 API 路由之后，并保持现有 `/share/{token}`、`/login`、静态资源的行为不变。`openapi_drift_test.go` 与 `handler_routes_test.go` 要同步。

同时 verify：`index.html` 的 `<base>`、相对资源路径；安卓 WebView 的 `shouldOverrideUrlLoading` 是否会把新路径交给外部浏览器；桌面端 `will-navigate` 白名单。

### 第 5 步：`/share/{token}` 独立页

不动。它不挂在主 SPA 下，`ShareView.vue` 自己的 `pushState` 继续用。若日后要统一，再单列。

## 代价与风险

- **改动面**：`App.vue`（约 6600 行）、`ChatPanelContent.vue`（约 4300 行）、`WorkflowTab`/`WorkflowCanvas`、`GitHistoryContent`、`TaskTab`、`MailPanel`、`MeetingPanel`、`SettingsPage` + `useSettingsNavigation`、`useSessionIdentity`、`useNavigationCoordinator`、`useNavigationStateMachine`、`useWideScreenLayout`；服务端 `static.go` 与路由测试。
- **测试**：现有大量 `vi.mock('@/composables/useEdgeSwipeBack')` 与源码断言式测试（workflowSaveShortcut、MailPanel.backNavigation、TaskTab.*、SettingsPage.* 等约 20 处）假定「注册式返回」，要改成路由断言。另有多份 e2e（`e2e/specs/**`）按 tab 点选，路由化后 URL 变化不影响点击但刷新语义变化。
- **宽屏双栏语义**：vue-router 只有一条历史栈。左栏下钻与右栏会话切换都会写历史，后退时会出现「退到了左栏上一步但右栏还是当前会话」的割裂感。可选处理：右栏会话切换用 `router.replace`（不写历史），左栏下钻用 `push`。这是必须提前拍板的设计决定。
- **刷新页面状态一致**：路由化后刷新要能恢复；弹层、折叠、草稿不恢复（保持现状），这一点要在文档里明确。
- **时间**：按 0–4 步全做，属于跨多模块的大改，不能与其它改造并行在同一批文件上做。

## 建议

1. **短期**：不引入路由。本次已补两处返回登记；在 `docs/spec/client/unified-back-navigation.md` 加一条「新增下钻层必须在挂载时用 `useFeatureBackHandler` 注册，且判定里要带 `props.active`」的规则，并在评审清单里点出。这样这次的问题不会重演。
2. **长期**：若决定路由化，按第 0 步只做「左栏页签内下钻」这一半，先做设置（`useSettingsNavigation` 最容易搬）验证收益，再推 Git/任务/邮件/会议/工作流。不要一次全做。
3. 本次改动不依赖路由决策，两边互不阻塞。

## 验证方向（若开工）

- `npx vue-tsc`、`npm run build`、相关 vitest；
- 新增 e2e：直达 `/p/:project/chat/:sessionId/node/:nodeId` 刷新后停在节点视图；内滑/安卓返回逐层退回；服务端未知路径回退 `index.html` 返回 200；
- 现有 `./scripts/pre-push-checks.sh` 与 `go test ./internal/handler/...` 过路由测试。
