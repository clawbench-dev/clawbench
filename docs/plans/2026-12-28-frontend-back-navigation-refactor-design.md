# 前端返回导航整理（不引入 router）— 设计文档

日期：2026-12-28

## 背景

`docs/plans/2026-12-23-frontend-routing-migration-analysis.md` 评估过「换成 vue-router」。结论是不值得：路由只管得到页面层级，返回逻辑的大头（弹层、抽屉、行内编辑、搜索/多选、文件栈、跳转来源）全在自定义状态机里，换完是两套并存，还要给每个深层页补冷启动处理。

用户拍板：**不引入 router，把现有这套整理干净**。目标是不改行为的前提下，把「同一个概念写了好几份」「用魔法数字排先后」「每个页面自己记得带 `props.active`」这三类问题消掉。

现状规模：返回导航相关 composable 17 个、约 2877 行，其中 `useNavigationCoordinator.ts` 803 行、`useNavigationContext.ts` 253 行、`useFileNavStack.ts` 182 行、`useEdgeSwipeBack.ts` 162 行、`useNavigationStateMachine.ts` 142 行、`useBackHandler.ts` 140 行。

## 读码后新增结论

以下都是读代码时发现的、方案必须处理的事实（不是设想）：

1. **`useNavigationCoordinator.ts` 混了三件事**：文件之间的前进后退（`goBackFile`）、跨界面跳转来源（`beginExternalJump` / `returnToOrigin`）、以及 8 个事件入口（`handleOpenFileOverlay`、`handleOpenDirectoryFromContext`、`handleSelectFile`、`handleBrowseSelectFile`、`handleTaskOpenFile`、`handleOverlayClose`、`handleOverlayOpenFile`、`handleAppHeaderRecentFileSelect`）。

2. **同一个「从哪里来」有 4 份写法**：
   - `useNavigationContext.ts:90` 的 `SURFACE_TAB`（12 条）
   - `useNavigationContext.ts:123` 的 `PANEL_TABS`（10 条）
   - `useNavigationCoordinator.ts:140` 的 `surfaceLabel()`（13 个 if 分支）
   - `useNavigationCoordinator.ts:722-765` 的推断链（8 个 `fromXxx` 分支）
   - 外加 `useNavigationCoordinator.ts:513` 那个手写的 11 个表面名白名单
   加一个可跳转界面要改 5 处。

3. **推断链里「显式来源会被当前页签顶掉」**：`fromTask = source === 'task' || panelIsActive('tasks')`。用户在任务页签开着时从历史页点开一个文件并显式传 `source: 'history'`，`fromTask` 先命中（链上 task 排在 history 前面），返回目标记成任务——显式说的来源被忽略。属于顺手要修掉的行为。

4. **`goBackFile` 与 `returnToOrigin` 各有一份几乎相同的「还原阅读位置」代码**：`useNavigationCoordinator.ts:310-326` 与 `:367-380`。

5. **抽屉的返回优先级用的是「创建序号」而不是「打开序号」**：
   - `BottomSheet.vue:164` `const instanceSeq = nextDrawerId()` 在 setup 里取 → **挂载**顺序；
   - `BottomSheet.vue:222` `priority = PRIORITY_OVERLAY + instanceSeq * 0.001` → 优先级 = 挂载顺序；
   - 但 `utils/drawerStack.ts:63` 的 z-index 用的是 `stack.indexOf(seq)` → **打开**顺序。
   两者不一致。App 根节点挂载的抽屉（如 inert-path picker）先挂载、后打开时，z-index 画在上面，返回键却先关掉下面那个——正是 `backOverlayScope.test.ts` 防的那类症状。属于要顺手修掉的行为。

6. **抽屉内下钻用「优先级 +0.5 / +1」硬抢，而 `BottomSheet` 已有 `back-event` 专门干这个**：`FileDiffsDrawer`、`MarketSheet` 已经在用 `back-event="back"`；而 `GitHistoryDrawer`、`SessionSearchDrawer`、`MessageClustersDrawer`、`ProviderFormDialog` 另写了一个更高优先级的 handler 干同一件事。

7. **有 3 个组件登记了「关掉我自己这个抽屉」的 handler，而 `BottomSheet` 自己已经登记过同样的事**：`CopyAgentDrawer`、`AgentAvatarDrawer`（`goBack` 都是 `emit('close')`）、`PasswordChangeDialog`（`handleClose` 里挡 `submitting`）。前两个是纯重复。第三个要小心——`BottomSheet.vue:186` 在 `closeGuard` 生效时**不登记**，返回会落到页面级 handler，语义不同，改之前要先写测试钉住。

8. **`App.vue` 还有两个手写清单**：`overlayClosersAboveDrawers`（`shareLinkOpen`）与 `overlayClosersBelowDrawers`（`viewSearch`、`tocDock`，`App.vue:4136-4148`），在 `hasTopmostOverlay` / `closeTopmostOverlay`（`:4150-4170`）里按数组顺序试。`backOverlayScope.test.ts` 用源码断言钉着这两个数组存在。

9. **页面级返回共 9 处 `useFeatureBackHandler`**：`MailPanel`、`TaskTab`、`GitHistoryContent`、`ForgePanelContent`、`ChatPanelContent`（节点会话）、`WorkflowTab`、`SettingsPage`、`MeetingPanel`（8 个页面级）+ `GitHistoryDrawer`（覆盖层级）。其中 `props.active` 这个可见条件是各组件自己拼进 `canGoBack` 的（`TaskTab.vue:72`、`SettingsPage.vue:170`、`WorkflowTab.vue:69`、`GitHistoryContent.vue:738`、`ForgePanelContent.vue:916`），`MailPanel`/`MeetingPanel` 自己先包了一个 `canGoBack` computed 再传（`:434`、`:242`）。**`useFeatureBackHandler` 本身不碰 `active`，漏写全靠自觉。**

10. **`useFeatureBackHandler` 住在 `useEdgeSwipeBack.ts`（手势模块）里**，9 个组件从手势模块 import 一个「返回登记」函数。名字和职责错位。10 个测试文件 mock 了 `@/composables/useEdgeSwipeBack`（另 `useEdgeSwipeBack.test.ts` 直接 import 它）。

11. **覆盖层优先级常量与数字散在 18 个组件里**：`PRIORITY_OVERLAY + 0.5`（4 处：`ProviderFormDialog`、`CopyAgentDrawer`、`PasswordChangeDialog`、`AgentAvatarDrawer`）、`+ 1`（6 处：`ModalDialog`、`PopupMenu`、`DialogOverlay`、`GitHistoryDrawer`、`SessionSearchDrawer`、`MessageClustersDrawer`）、`+ instanceSeq * 0.001`（1 处：`BottomSheet`）、裸 `PRIORITY_OVERLAY`（7 处）。`useBackHandler.ts:41-55` 有一大段注释专门解释这些数字怎么算。

12. **`PasswordChangeDialog` 的「提交中按返回不关抽屉」是靠数字压住抽屉壳 + 关不掉就重新打开实现的**：它登记在 `+ 0.5`（压过 `BottomSheet` 的 `+ seq*0.001`），`canGoBack` 在提交中返回 false，于是落到抽屉壳的 handler → `handleClose` → emit close → `onModalClose` 发现页签还在活动就立刻把 `innerOpen` 设回 true。**而且 `PasswordChangeDialog.test.ts:125-143` 直接断言了优先级数值关系**（`own.priority > shell.priority && own.priority < PRIORITY_OVERLAY + 1`），这条测试必须跟着改。

13. **知识库面板（`KnowledgePanel.vue`）窄屏下钻没登记返回**：`:221` 有 `.kb-back` 返回按钮调 `backToCollections()`（`useKnowledgeBase.clearSelection()`），窄屏（`!split`）下它是唯一的下钻路径（`:91`/`:163` 用 `v-show` 切 rail / main）。整个文件没有 `registerBackHandler` / `useFeatureBackHandler`，`App.vue` 也没有 `kb` 的处理 → 安卓返回 / 内滑直接落到「再滑一次退出应用」。它已经收了 `props.active`（`:680`），条件齐全。同一面板的搜索结果层（`searchActive`，`:745`）也是窄屏下的一个可退层（返回按钮在 `:171` 的 `clearSearch`）。

14. **创建专家向导（`CreateAgentWizard.vue`）三步没登记返回**：`:207` `step`（0/1/2）、`:95` 有「上一步」按钮调 `goBack()`（`:350`，只 `step--`）。它挂在 `SettingsCategory.vue:519` 的 `detailOverlay` 里、被同一只 `BottomSheet`（`SettingsCategory.vue:34`）包着。没登记 → 按返回走抽屉壳的关闭 → `emit('dismiss')` → `onBeforeUnmount`（`:485`）把进入第 3 步时刚建的那条专家删掉（`:226-235` 的注释就是这个意图）。用户只是想退一步。

15. **两个多视图抽屉没接 `back-event`**：`OfficialTokenDialog.vue:195`（`view = 'pick' | 'form'`，`:15` 有返回按钮，`:252` `canGoBack`）、`ModelSourceSheet.vue:186`（`view = 'options' | 'login' | 'custom' | 'custom-form' | 'official'`，`:52`/`:135` 有返回按钮，`:286` `back()`）。两者都包在 `BottomSheet` 里、都没登记也没接 `back-event` → 按返回直接关掉整个抽屉，而不是退回上一视图。`ProviderFormDialog` 同构且已登记（决策 3a 要改它），这两个是照它漏的。

16. **浏览器面板（`BrowserPanel.vue`）四个自绘浮层只接了 Esc，没接统一返回**：`findOpen`（`:604`）、`tabSwitcherOpen`（`:613`，整屏切换器 `:402`）、`menuOpen`（`:619`）、`tabSearchOpen`（`:626`）。它们在 `:1272-1290` 的 `Escape` 分支里按固定顺序关自己，但安卓返回 / 内滑到不了（文件里 `registerBackHandler` 计数为 0）。同一个组件在安卓原生侧（`BrowserActivity.java:798-821`）是逐层处理这几个浮层的 → 两端行为分叉。它收了 `props.active`（`:588`）。

17. **画布「检查」浮层（`IssuePanel`）没接统一返回**：`WorkflowCanvas.vue:246` 的 `issuesOpen`，`IssuePanel.vue` 是 Teleport 到 body 的浮层（`:5` `v-show`、`:25` 有 backdrop）。画布的 `requestBack()`（`:927`）只管未保存守卫，不关它 → 开着检查列表按返回，会直接触发画布的离开确认。

18. **任务执行 → 会话的跳转没记返回来源**：`useTaskHistory.ts:413` 的 `openDetail` 只做 `switchSession(...)` + `openChatPanel()`，`App.vue:2687` 的 `jumpToTaskExecution` 也一样，都没调 `beginExternalJump`。窄屏下跳完 `activeTab` 变成 `chat`，任务面板的 handler `props.active && ...`（`TaskTab.vue:72`）不命中 → 按返回落到「再滑一次退出应用」。只读会话壳的「返回任务」按钮是 `v-if="taskId && !isWideScreen"`（`ChatReadOnlyFooter.vue:37`），**宽屏刻意不给**（任务页就在左栏）——所以宽屏下不需要记来源（左栏本来就是任务详情，按返回让任务面板退一级即可），**只有窄屏要记**。

## 决策

### 决策 1：surface 收成一张表

新增 `web/src/composables/navigationSurfaces.ts`，一个 `NAV_SURFACES` 表，一行一个可跳转界面：

```ts
interface NavigationSurfaceSpec {
  tab: string                 // 页签 id
  labelKey: string            // 返回文案 i18n 键（原来 surfaceLabel 的 if 分支）
  infer?: 'panel' | 'chatPane' // 未显式给 source 时怎么从当前界面推断；缺省 = 只认显式来源
  alias?: string[]            // 历史别名（tasks → task）
}
```

表上派生三个纯函数：

- `surfaceToTab(surface)` — 替代 `SURFACE_TAB` + `PANEL_TABS`
- `surfaceLabelKey(surface)` — 替代 `surfaceLabel()` 的 13 个分支
- `resolveSourceSurface(source, ctx)` — 替代 `:722-765` 的推断链与 `:513` 的白名单

`resolveSourceSurface` 的规则收紧成两条，顺序固定：

1. **显式传了 source 且是已知表面 → 就用它**（修掉结论 3）；
2. 没传 → `chatPane`（宽屏右栏 / 窄屏 chat 页签）优先，否则按当前左栏页签查表里带 `infer: 'panel'` 的那一行。

`infer` 的两种取值对应现状：`chat` 是 `chatPane`；`task`/`history`/`forge`/`browse`/`live`/`share` 是 `panel`；`selfimprove`/`app`/`terminal`/`proxy`/`notifications`/`settings` 不填 `infer`（只认显式来源，现状就是如此，见 `:739`、`:744` 的注释）。

有一处要改行为，写清楚：现在 `fromLive` / `fromShare` 用的是 `(!source && panelIsActive('live'))`（只在**没传 source** 时才推断），而 `fromTask` / `fromHistory` / `fromForge` 用的是 `source === 'xxx' || panelIsActive('xxx')`（传了也照样按页签推断）。表化之后统一成「显式 source 优先」——就是结论 3 要修的那条。

`useNavigationContext.ts` 不再导出 `surfaceToTab`（两个测试文件改 import 路径），`SURFACE_TAB` / `PANEL_TABS` / `surfaceLabel` 删除。

### 决策 2：拆开 `useNavigationCoordinator`

按职责分三块，对外 API 一个字不改（`App.vue:4216-4233` 解构的 16 个名字 + 另有 `invalidateDirectoryRequests`、`returnToOrigin`、`settleOriginForTab`、`isApplyingOriginReturn` 4 个，全部保留）：

| 模块 | 装什么 | 从哪来 |
|---|---|---|
| `useFileVisit.ts` | `captureCurrentFileState`、`openFileInViewer`、`handleCaptureFileScroll`、`goBackFile`、`restoreFileVisit`（新抽的公共还原函数） | `:165-328` |
| `useOriginJump.ts` | `beginExternalJump`、`returnToOrigin`、`parkMeetingReturn`、`settleOriginForTab` | `:206-261`、`:330-395` |
| `useNavigationCoordinator.ts`（留） | 状态机接线 + 8 个事件入口 + 汇总 re-export | `:409-773` |

`restoreFileVisit(location, path)` 把 `:310-326` 与 `:367-380` 合并成一份（含「记录到的 0 不算位置」「同视图模式才按像素还原」两条注释里的规则）。

预计 `useNavigationCoordinator.ts` 从 803 行降到 350 行左右，两个新文件各约 180 / 200 行。

### 决策 3：优先级数字换成「层级 + 登记序」

`useBackHandler.ts` 的 `priority: number` 改成 `tier: BackTier`：

```ts
export type BackTier = 'dialog' | 'drawer' | 'inFlow' | 'page'
```

层级从高到低：`dialog`（弹窗、菜单、灯箱）> `drawer`（抽屉自身）> `inFlow`（页内浮层：文件内搜索、宽屏 TOC 停靠）> `page`（页面下钻）。

「打开时登记」的那批（弹窗、菜单、灯箱、抽屉）同一层级内的先后就是**登记序倒序**：后打开的先响应。抽屉壳正好如此（`BottomSheet.vue:186` 在打开时登记、关闭时注销），所以 `instanceSeq * 0.001` 删除，优先级与 `drawerStack` 的 z-index 顺序重新对齐（修掉结论 5）。

`rank` 只在三处用：`inFlow` 的 `viewSearch`(2) / `tocDock`(1)（挂载时登记，登记序不等于优先级）；以及 `PasswordChangeDialog`（tier `'drawer'` + `rank: 1`）——它的 watch 在 setup 里跑，而 `BottomSheet` 是子组件、打开时才登记，同 tier 下靠登记序会输给抽屉壳（`PasswordChangeDialog.test.ts:119-124` 的注释记着这个顺序），所以要用 `rank` 显式压过。

`PRIORITY_OVERLAY` / `PRIORITY_PAGE` 常量删除。`useBackHandler.ts:41-55` 那段解释数字的注释整段删掉。

配套三件事：

- **抽屉内下钻改走 `back-event`**（决策 3a）：`GitHistoryDrawer`、`SessionSearchDrawer`、`MessageClustersDrawer`、`ProviderFormDialog` 删掉自己登记的 handler，改成 `<BottomSheet back-event="back" @back="onBack">`，在 `onBack` 里「还有上一级就退一级，否则 emit close」——和已经在用的 `MarketSheet` 一致。
- **删掉重复的「关我自己」登记**（决策 3b）：`CopyAgentDrawer`、`AgentAvatarDrawer` 删除登记，由 `BottomSheet` 自己的 handler 关（两者的 `goBack` 都是 `emit('close')`，与抽屉壳等价）；`PasswordChangeDialog` 保留登记但改成 `tier: 'drawer'` + `rank: 1`，在改之前先补一个测试钉住「提交中按返回抽屉仍在」——它现在的实现依赖 `+0.5` 压过抽屉壳、且关不掉靠 `onModalClose` 把 `innerOpen` 设回 true（结论 12）。
- **`App.vue` 的两个手写清单并入登记表**（决策 3c）：`shareLinkOpen` → `tier: 'dialog'`，`viewSearch` / `tocDock` → `tier: 'inFlow'` + `rank`；`hasTopmostOverlay` 变成「有没有 `tier >= inFlow` 的登记能返回」，`closeTopmostOverlay` 直接调统一派发。`backOverlayScope.test.ts` 的断言改成钉新不变量（「App.vue 里不再有手写清单」「BottomSheet 用 tier 登记」）。

`tier` 的实现口径：`registerBackHandler` 收 `tier`，内部按 `TIER_ORDER` 排（dialog 4 / drawer 3 / inFlow 2 / page 1），同 tier 再按 `rank`（缺省 0）降序、最后按**登记序倒序**（后登记的先响应）。`canNavigateBack(minTier)` / `handleBackNavigation(minTier)` 的参数从 `number` 改成 `BackTier`。

### 决策 4：`usePanelBack` 统一带可见条件

新增 `usePanelBack(id, { active, canGoBack, goBack })`，放在 `useBackHandler.ts` 里（`useFeatureBackHandler` 从 `useEdgeSwipeBack.ts` 搬过来并删掉；当前 9 个组件 import 它，其中 `GitHistoryDrawer` 按决策 3a 变成 `back-event`，所以真正改成 `usePanelBack` 的是 8 个；10 个测试 mock 同步改 import）。

`active` 由钩子自己拼进判定：内部 `canGoBack: () => active() && canGoBack()`。调用方再也拿不到「忘了带 `props.active`」的写法。

8 处改完的样子：

```ts
usePanelBack('settings', {
  active: () => props.active,
  canGoBack: () => navStack.value.length > 0,
  goBack: handleBack,
})
```

`MailPanel` / `MeetingPanel` 自己那个 `canGoBack` computed 里的 `props.active` 一并去掉。`GitHistoryDrawer` 不在这批里（它按决策 3a 变成 `back-event`）。

### 决策 5：补齐漏登记的返回，并给任务执行跳转补来源

第 13–17 条那 5 处按「本来该怎么登记」补齐，不另造机制：

| 位置 | 归属层 | 判定 / 动作 |
|---|---|---|
| `KnowledgePanel.vue` | `usePanelBack`（页面级） | `active && !split`；`canGoBack`：`searchActive \|\| selectedId != null`；`goBack`：有搜索结果先 `clearSearch()`，否则 `backToCollections()`（与 `:171` 的关闭按钮、`:221` 的返回按钮同一个动作） |
| `CreateAgentWizard.vue` | `back-event`（抽屉内下钻，决策 3a） | 在 `SettingsCategory.vue` 的 `detailOverlay` 给向导分支加 `backEvent: 'back'`，`detailOn.back`：`step > 0` → `goBack()`，否则 `emit('cancel')`；`BottomSheet` 加 `:back-event` 与 `@back` |
| `OfficialTokenDialog.vue` | `back-event` | `view === 'form' && canGoBack` → `view = 'pick'`，否则 `emit('close')` |
| `ModelSourceSheet.vue` | `back-event` | `view !== 'options'` → `back()`（`:286` 已有），否则 `emit('close')` |
| `BrowserPanel.vue` | `registerBackHandler`，tier `'inFlow'` | 一个 handler 统管四个浮层，`canGoBack`：`active && (findOpen \|\| tabSwitcherOpen \|\| menuOpen \|\| tabSearchOpen)`；`goBack` 按 `:1272-1290` 的 Esc 顺序关最上面那个（与 Esc 共用同一个分派函数，两处不再各写一遍顺序） |
| `WorkflowCanvas.vue` 的 `IssuePanel` | `registerBackHandler`，tier `'inFlow'` | `panelActive && issuesOpen` → `issuesOpen = false`；`inFlow` 高于 `page`，所以检查列表开着时返回先关它、不会触发画布的离开确认 |

第 18 条（任务执行 → 会话）按用户拍板「补记来源，返回回到任务详情」：

- **只补窄屏**：宽屏下任务详情一直在左栏、返回本来就由任务面板退一级，记了来源反而会让 `returnToOrigin` 的 `switchTab('tasks')` 变成空操作、白白吃掉一次返回。
- 记来源的位置在 `switchTab('tasks')` **之后**、`switchSession` **之前**，并显式 `{ tab: 'tasks' }` pin 住（同 `recordNotificationOrigin` 的写法，`App.vue:1992`）——放在 `switchTab('tasks')` 之前会把 `activeTab`（还没切）记成来源，放在之后才不会被 `settleOriginForTab` 提前结算掉。
- `useTaskHistory.ts` 在组件里、拿不到 coordinator 的 layout，照 `useTaskTab.registerSwitchTab` 的模式加一个窄钩子（由 `App.vue` 注册），不在 `useTaskHistory` 里另起一份 `useNavigationContext().start()`——那会绕过 `parkMeetingReturn` / `fileNav.closeOverlay` 等同一份 `beginExternalJump` 里的处理。

## 实施拆分

| # | 内容 | 文件 | 先跑 |
|---|---|---|---|
| 1 | 新增 `navigationSurfaces.ts`（表 + 三个纯函数），`useNavigationContext` 删表，coordinator 的推断链与 `surfaceLabel` 改用它 | 新增 1、改 3 | `useNavigationContext.test.ts`、`useNavigationCoordinator.test.ts` |
| 2 | 抽 `useFileVisit.ts` / `useOriginJump.ts`，合并 `restoreFileVisit`，coordinator 只留接线与事件入口 | 新增 2、改 1 | `useNavigationCoordinator.test.ts`（1074 行，行为回归护栏） |
| 3 | `priority` → `tier`，删常量与数字注释；`BottomSheet` 按登记序；`App.vue` 两个数组并入 | 改 `useBackHandler.ts`、`BottomSheet.vue`、`App.vue` + 18 个覆盖层组件 | `useBackHandler.test.ts`、`backOverlayScope.test.ts`、`drawerStack.test.ts` |
| 4 | 抽屉内下钻改 `back-event`（4 个组件）；删 2 处重复登记；`PasswordChangeDialog` 补测试后再改 | 改 6 个组件 | 各组件对应测试 |
| 5 | `usePanelBack` + 搬走 `useFeatureBackHandler`；8 个页面组件（`ChatPanelContent` 的可见条件是 `keyboardActive`）与 10 个测试 mock 改 import | 改 `useBackHandler.ts`、`useEdgeSwipeBack.ts` + 8 个组件 + 10 个测试 | `useEdgeSwipeBack.test.ts`、`navigationBackFlow.test.ts` |
| 6 | 补齐 5 处漏登记（决策 5）：知识库页面级、创建向导 + 两个令牌/来源抽屉改 `back-event`、浏览器四个浮层与画布检查浮层进 `inFlow`；任务执行跳转窄屏补记来源 | 改 `KnowledgePanel.vue`、`SettingsCategory.vue`、`CreateAgentWizard.vue`、`OfficialTokenDialog.vue`、`ModelSourceSheet.vue`、`BrowserPanel.vue`、`WorkflowCanvas.vue`、`useTaskHistory.ts`、`App.vue` | `KnowledgePanel.test.ts`、`CreateAgentWizard.test.ts`、`BrowserPanel.test.ts`、`browserParity.test.ts`、`useTaskHistory.test.ts`、`workflowNodeBackNavigation.test.ts` |

1 与 2 互不阻塞（都在 coordinator 里，但改的是不同段），建议先做 1 再做 2；3 独立；4 依赖 3；5 独立于 3/4，但 5 里的 10 个测试 mock 与 4 改的组件有重叠，**5 放最后**。**6 依赖 3（`inFlow` 层）与 5（`usePanelBack`）**，排在最后。

## 行为变化（都是要的，逐条补测试）

1. 显式 `source` 不再被当前页签顶掉（结论 3）。
2. 抽屉的返回顺序按打开顺序，不再按挂载顺序（结论 5）。
3. 抽屉内下钻（历史抽屉退一级、搜索抽屉退结果、市场抽屉退详情）改由抽屉自己的 `back-event` 承接——表现不变，但不再依赖优先级数字。**注意**：`back-event` 是「抽屉内部的层级变化」而不是关闭，所以它直接 emit、不走 `BottomSheet` 的 250ms 退场动画（走的话下钻时抽屉会滑下去再滑上来）。
4. `CopyAgentDrawer` / `AgentAvatarDrawer` 按返回键改走 `BottomSheet` 自己的关闭流程（有 250ms 退场动画，原来是无动画直接 emit）。这是唯一一处肉眼可察觉的差别。
5. 知识库窄屏下钻（集合详情 → 集合列表、搜索结果 → 列表）按返回可退，不再直接退出应用（结论 13）。
6. 创建专家向导按返回退一步，不再直接关抽屉并删掉刚建的专家（结论 14）。
7. 官方令牌 / 模型来源抽屉按返回退一个视图，不再直接关抽屉（结论 15）。
8. 浏览器面板四个浮层与画布检查浮层按安卓返回 / 内滑可关，与 Esc 顺序一致（结论 16、17）。
9. 窄屏下从任务执行进会话后，按返回回到任务详情（结论 18）；宽屏维持现状。

## 风险与约束

- **10 个测试文件 mock 了 `@/composables/useEdgeSwipeBack`**，5 里的搬家会让它们全部指向不存在的导出——必须同一批改完，不能只改一半。
- **`backOverlayScope.test.ts` 是源码断言测试**（读 `App.vue` 文本、剥注释、按括号匹配取数组字面量）。3c 删掉那两个数组后它必然红，要改成钉新不变量，不能直接删断言。
- `useNavigationCoordinator.test.ts` 1074 行、`useEdgeSwipeBack.test.ts` 381 行、`useNavigationContext.test.ts` 311 行是这次的主要护栏，**每一步改完先跑它们**，红了说明行为变了。
- `PasswordChangeDialog` 的「提交中按返回」语义现在依赖优先级数字压住 `BottomSheet` 自己的 handler，改之前必须先写一个测试把现状钉住，否则改完分不清是修好了还是改坏了。`PasswordChangeDialog.test.ts:125-143` 直接断言了优先级数值关系，必须一起改。
- **多份组件测试 mock 了 `PRIORITY_OVERLAY`**（`AgentInstallDialog.test.ts`、`TaskCreateHintDialog.test.ts`、`PopupMenu.test.ts`、`GitHistoryDrawer.component.test.ts`、`Lightbox.test.ts`、`SessionSearchDrawer.test.ts`、`WelcomeOverlay.test.ts`、`AgentAvatarDrawer.test.ts`、`AgentAvatarDrawer.integration.test.ts`、`UpgradeDialog.test.ts`、`BottomSheet.test.ts`、`backOverlayScope.test.ts`）：常量删除后这些 mock 里的 `PRIORITY_OVERLAY: 1000` 也要换成 `tier`。
- 只动前端：服务端、安卓、桌面端、`/share` 页、鸿蒙一律不碰，没有新依赖。
- 页签是 `v-show` 常驻挂载，`active` 的语义不能动；`usePanelBack` 只是把「谁来判断 active」挪进钩子。
- **知识库与浏览器两处有既有守卫测试要同步**：`browserParity.test.ts` 钉着两端菜单项必须全登记（新增 `inFlow` 登记不改菜单，但改 `BrowserPanel.vue` 要重跑它）；`KnowledgePanel.test.ts` 里已有 `backToCollections` 相关断言（`grep -c back` = 3），加登记后要补「返回键走同一条路」的断言而不是改掉旧断言。
- **`CreateAgentWizard` 的 `back-event` 要改的是 `SettingsCategory.vue` 的共用抽屉壳**：`detailOverlay` 是 `project:` / `appcenter:` / `agents:create` 三个分支共用的，只能给向导分支加 `backEvent`，不能给壳本身写死——否则项目详情、应用详情按返回会发出没人监听的事件。
- 任务执行跳转的窄屏来源记录要在 `switchTab('tasks')` 之后、`switchSession` 之前（见决策 5），顺序错了会被 `settleOriginForTab` 提前结算。

## 验收

1. `grep -rn "PRIORITY_OVERLAY\|PRIORITY_PAGE\|instanceSeq \* 0.001" web/src` 无命中（测试除外）。
2. `SURFACE_TAB` / `PANEL_TABS` / `surfaceLabel(` 无命中；`NAV_SURFACES` 是唯一的表面清单。
3. `useNavigationCoordinator.ts` ≤ 400 行；`useBackHandler.ts` 里没有解释数字优先级的注释。
4. 8 处页面级登记全部走 `usePanelBack`，`grep "props.active &&" web/src/components` 在返回判定里无命中。
5. 定向 vitest 全绿：`useBackHandler`、`useEdgeSwipeBack`、`useNavigationContext`、`useNavigationCoordinator`、`navigationBackFlow`、`backOverlayScope`、`drawerStack`、`useAndroidBackPress`，以及 4 个改动的组件测试；`npm run typecheck`、`npm run build` 通过。
6. 独立实例（独立端口 + 临时数据目录）里手工走一遍返回链：工作流画布 → 节点会话 → 内滑逐层退回；设置里下钻三级再逐级返回；抽屉套抽屉（会话抽屉里开专家选择器）返回先关上层；任务/邮件/会议/Git 各自的下钻页返回。与改动前表现一致。
7. 决策 5 那 5 处逐条验证：知识库窄屏进集合再按返回回到列表、再按返回退出；创建专家向导到第 2 步按返回回到第 1 步（不删专家）；官方令牌 / 模型来源抽屉多视图逐层退；浏览器开标签切换器、菜单、页内查找、标签搜索分别按返回关掉；画布开检查列表按返回先关列表；窄屏从任务执行进会话按返回回到任务详情。
8. `grep -rn "registerBackHandler\|usePanelBack" web/src/components/kb web/src/components/browser` 各有命中；`CreateAgentWizard.vue` / `OfficialTokenDialog.vue` / `ModelSourceSheet.vue` 各自接上了 `back-event`。

## 已拍板 / 仍待确认

**已拍板**：不引入 vue-router；四块全做（表面表、拆 coordinator、层级化优先级、`usePanelBack`）；不改行为的前提下整理；5 处漏登记作为第 6 步并入实施清单；任务执行跳转按「补记来源、返回回到任务详情」处理（仅窄屏）。

**仍待确认**：无。

**已解决（原待确认）**：
- `CopyAgentDrawer` / `AgentAvatarDrawer` 的退场动画：接受（走抽屉壳的 250ms 退场，与其它抽屉一致）。
- 抽屉内下钻改 `back-event` 的断言方式：已改成断言 `@back` 的处理结果（`GitHistoryDrawer.component.test.ts` 用 `sheet.vm.$emit('back')`）。

## review 后修掉的

三个只读子智能体审完后修了以下几条，都已并入上面的提交（`765528155`、`c43af0598`）：

1. **`resolveSourceSurface` 的推断顺序**：把 `chatPaneActive` 排在最前，宽屏焦点在右栏、左栏停在会议/分享页签时，没显式传 source 的跳转会把返回目标从会议/分享改成聊天（旧链是先看 live/share 再看 chat）。改成按 `inferRank` 取最匹配的一个（live 1 < share 2 < chat 3 < task 4 < history 5 < forge 6）。
2. **画布检查浮层的登记从不注销**：`registerBackHandler` 的返回值被丢掉、`onBeforeUnmount` 没注销。画布按流程/快照带 `:key` 重挂，每次卸载都在全局 handlers 里留一个幽灵处理器（`inFlow` 层，压过 `WorkflowTab` 的 `page` 层），按返回会被它吞掉而它改的是一个死掉的 ref。已接住返回值并在卸载时注销。
3. **`BottomSheet` 的 `back-event` 走退场动画**：下钻退一级时抽屉会滑下去再滑上来。改成直接 emit，只有真正关闭才走 250ms 退场；顺手给 `defineEmits` 补上 `'back'`。
4. **`appOverlays` 的 `viewSearch` 没有页签可见性门控**：`viewSearchActive` 切页签不清零，开着文件内搜索切走再按返回会去关一个看不见的搜索框。补 `panelIsActive('view')`；三条登记也换成稳定 id（`app-overlay-share-link` 等，原来的 `tier+rank` 拼法同层同 rank 会撞名）。
5. **测试空转**：`useBackHandler` 的层级与 rank 两条用例按升序登记，跟「同层后登记优先」给同一个答案，删掉 tier 比较也照样绿（改成降序登记，变异验证已确认会红）；`backOverlayScope` 的 `toContain('unregisterAppOverlayHandlers()')` 被函数声明本身满足、tier 断言的 `[\s\S]*?` 会跨到下一条（改成在 `onUnmounted` 体内查找、按条目切分数组）；表面表的推断分支原来零覆盖（补 `navigationSurfaces.test.ts`，17 个用例）。
6. **死代码与多余导出**：删掉没人引用的 `_surfaceNames()`，收掉 `useFileVisit` / `useOriginJump` 里多余的导出与空转的 i18n 选项。

**review 提到但没动**：`App.vue:5392` 与 `:5886` 还有两处手写推断链（旧代码，不在本次范围）。
