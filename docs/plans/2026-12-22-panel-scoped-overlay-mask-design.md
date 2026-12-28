# 弹窗遮罩按页面（面板）限定 — 设计文档

日期：2026-12-22

## 背景

目前项目里的弹窗和抽屉共用两套外壳：

- `ModalDialog.vue`：居中卡片，整屏遮罩。
- `BottomSheet.vue`：窄屏底部抽屉 / 宽屏居中卡片，遮罩盖住顶栏以下、底栏以上的整块区域。

两套外壳都用 `Teleport to="body"`，再配 `position: fixed; inset: 0`。结果是：

- 在左侧设置、文件管理、终端等面板里打开的弹窗，会把右侧聊天区一起盖住；
- 在聊天区里打开的弹窗，也会把左侧面板一起盖住；
- 已有的 `TabPanel` 作用域只负责「切页签时自动关闭/隐藏」，并没有缩小遮罩范围。

## 目标

让「属于某个页面/面板」的弹窗只在该页面/面板范围内显示遮罩和卡片，不影响其他栏；真正跨页面或系统级的弹窗保持整屏遮罩。

遮罩范围按三个层次划分：

1. **左栏当前页签面板**：文件管理、文件预览、设置、终端、浏览器、知识库、会议、任务、Git、代理、Forge、自我提升、分享中心等。
2. **右栏聊天区**：聊天面板 + 会话侧边栏（含会话列表/搜索/ACP 抽屉）。
3. **整屏（全局）**：首次引导、升级、断线重连、多标签页阻塞、项目切换、服务器切换、图片灯箱、表格/代码块横屏、全屏查看会议画面、全局确认等。

## 方案

### 1. 面板提供「遮罩挂载点」

新增 `web/src/composables/overlayScope.ts`：

- `OVERLAY_SCOPE_KEY` / `provideOverlayScope(target)` / `useOverlayScope()`。
- 作用域只带一个 `target: Ref<HTMLElement | null>`，指向一个可承载遮罩的元素。
- 新增 `OverlayScopeProvider.vue`（只渲染 `<slot />`，不产生额外 DOM），用于把外部 DOM 元素（如 `.col-right`）作为作用域目标提供给子树。

接入方式：

- `TabPanel.vue` 的根节点就是该页签面板的遮罩挂载点：
  - 根节点加 `data-overlay-scope`；
  - 默认 `provideOverlayScope(panelEl)`；
  - 新增 `overlayScope` prop（默认 `true`）。聊天页签传 `:overlay-scope="false"`，让聊天内部组件继承外层右栏作用域。
- `App.vue` 的 `.col-right` 加 `data-overlay-scope`，并在外面包一层 `OverlayScopeProvider`，让整个右栏（聊天 + 会话侧边栏）成为一个作用域。
- 根级但属于聊天的三个抽屉（`SessionDrawer`、`SessionSearchDrawer`、`AcpSessionDrawer`）也包在同一个右栏 `OverlayScopeProvider` 里，这样它们内部再弹出的对话框（如会话移动、标签、分享）也能继承右栏作用域。
- `FileDetailsDrawer` 从 `App.vue` 根部移到 `view` 的 `TabPanel` 内，自动继承文件预览作用域。
- `TabPanel` 已有的 `TAB_PANEL_SCOPE`（控制切页签自动关闭）保持不变。

### 2. 共用外壳按作用域挂载

`ModalDialog.vue` / `BottomSheet.vue`：

- 新增可选 prop `scopeTarget?: HTMLElement | null`：
  - 不传（`undefined`）：使用最近 `useOverlayScope()` 的目标；
  - 传 `null`：强制全局；
  - 传元素：使用指定元素。
- `Teleport` 的 `to` 从固定 `body` 改为计算值：有可用目标（仍在 DOM 中）就挂到目标元素内，否则回退 `body`。
- 作用域模式下加修饰类：
  - `.modal-overlay--scoped`：`position: absolute; inset: 0;`
  - `.bs-overlay--scoped`：`position: absolute; top/right/bottom/left: 0;`
  - 宽屏 `BottomSheet` 的 `.bs-overlay.bs-overlay-wide-auto` 也要被作用域规则覆盖（用更高优先级的选择器，避免 CSS 引入顺序影响）。
- 因为挂载点在面板内部，面板自身的 `position: relative` + `overflow: hidden` + `isolation: isolate` 会自动完成「裁剪 + 层叠隔离」，不需要额外测量或监听 resize。

`DialogOverlay.vue`（全局确认/输入/提示）：

- `useDialog` 的 state 增加 `scopeTarget`。
- `useDialog()` 在组件 setup 里调用时，捕获最近的 `useOverlayScope()`：
  - 有作用域：打开时把目标元素写入 state；
  - 无作用域（如 `AppHeader`、`App.vue` 根部）：明确传 `null`，保持全局；
  - 在 setup 外调用（组合式函数/工具函数/事件处理）：回退到「最近一次交互所在的作用域」。
- `DialogOverlay.vue` 同样按 `state.scopeTarget` 选择挂载点并加 `.dlg-overlay--scoped`。

`AgentInstallDialog.vue`（自绘外壳）：

- 和共用外壳一致：注入最近作用域，挂到目标元素内，加 `.install-overlay--scoped`。
- 首次引导（全局）里仍是整屏；设置页里打开时只遮设置面板。

### 3. 根级共享弹窗的「最近交互作用域」

有几个组件挂在 `App.vue` 根部、但会从多个页面触发：

- `DialogOverlay`（`useDialog`）
- `UploadConflictDialog`（`useUploadConflict`）
- `InertPathPicker`（`useInertPathPicker`）
- `CommitDetailPopover`（`useCommitDetailPopover`）
- `SessionPickerDialog`（`useConversationTarget`）
- `TranslateSheet`（`useQuoteQuestion`）

处理方式：

- 在 `overlayScope.ts` 中维护「最近一次交互所在作用域」：
  - 捕获阶段监听 `pointerdown` / `focusin`；
  - 目标在 `[data-overlay-scope]` 内 → 记住该作用域；
  - 目标不在作用域内、且位于顶栏或全局浮层（`data-overlay-global` / `.header` / 全局弹窗壳）→ 清空为全局；
  - 引用浮条（`.quote-question-bar`）本身也当全局浮层：它挂在 `<body>`、层级 2400，从它点出的
    选择框 / 翻译窗必须同样挂到 `<body>`，否则会被限定进当前面板的层叠上下文、反而压在浮条下面；
  - 目标在面板内打开的下拉菜单等（挂在 body 的 `PopupMenu` 等）→ 保持上一次作用域。
- 这些根级共享弹窗在打开时记录目标元素到各自的状态里，再把 `:scope-target` 传给外壳。
- `InertPathPicker` / `CommitDetailPopover` 优先从触发元素（路径 chip / 提交号锚点）向上找 `[data-overlay-scope]`，更准确。
- `useDialog` 在 setup 中调用时以组件树上的作用域为准，不依赖交互跟踪。

### 4. 明确保持全局的弹窗

不改动、始终 `Teleport to="body"` 并整屏遮罩：

- `WelcomeOverlay`（首次引导）
- `UpgradePromptOverlay`（新版本提示）
- `UpgradeDialog`（升级进度/确认；设计规范明确刻意保留为全局）
- `ConnectionOverlay`（断线重连）
- `SingleTabBlocked`（多标签页阻塞）
- `ProjectDialog` 在 `App.vue` 根部（顶栏切项目）；在设置页里的 `pick` 模式会自然跟随设置面板
- `ServerSwitchDialog`
- `ShortcutTipsDialog`
- `Lightbox`
- `BlockLandscape`
- `MeetingStage` 的全屏共享画面层

## 边界情况

- **窄屏**：同一时刻只有一个页签，左栏面板/右栏都占满内容区，局部遮罩近似整屏（只留顶栏和底栏），主要收益在宽屏分栏。
- **嵌套弹窗**：组件树里的 provide/inject 不受 Teleport 影响，抽屉里再开的弹窗/确认框仍继承同一作用域；靠现有 `drawerStack` 的打开顺序控制层级。
- **弹窗内的下拉菜单/气泡**：仍 `Teleport to="body"`，不受面板裁剪影响，层级沿用现有变量。
- **作用域目标失效**：目标元素已不在 DOM 时回退 `body`（避免弹窗直接消失）。
- **独立分享页**：`ShareRoot` / `SessionShareView` 没有左右分栏，保持原有全局行为。
- **切页签**：`TabPanel` 内弹窗继续由 `TAB_PANEL_SCOPE` 自动关闭；根级瞬态浮层继续由 `dismissRootTransientOverlays` 关闭。
- **宽弹窗**：卡片宽度继续走 `narrow/wide` 两档，只是以所在面板宽度为上限自适应。

## 主要改动文件

- 新增：`web/src/composables/overlayScope.ts`
- 新增：`web/src/components/common/OverlayScopeProvider.vue`
- 修改：`web/src/components/common/TabPanel.vue`
- 修改：`web/src/components/common/ModalDialog.vue`
- 修改：`web/src/components/common/BottomSheet.vue`
- 修改：`web/src/assets/modal-card.css`
- 修改：`web/src/components/common/DialogOverlay.vue`
- 修改：`web/src/composables/useDialog.ts`
- 修改：`web/src/components/AgentInstallDialog.vue`
- 修改：`web/src/App.vue`（右栏作用域、根级聊天抽屉作用域、移动 `FileDetailsDrawer`、安装交互跟踪）
- 修改：`web/src/composables/useUploadConflict.ts` + `UploadConflictDialog.vue`
- 修改：`web/src/composables/useInertPathPicker.ts` + `components/file/InertPathPicker.vue` + `utils/inertPathClick.ts`
- 修改：`web/src/composables/useCommitDetailPopover.ts` + `components/git/CommitDetailPopover.vue`
- 修改：`web/src/composables/useConversationTarget.ts` + `components/common/SessionPickerDialog.vue`
- 修改：`web/src/composables/useQuoteQuestion.ts` + `components/common/TranslateSheet.vue`
- 修改：`web/src/composables/useUpgrade.ts`（升级相关确认显式保持全局）
- 新增：`web/src/components/common/__tests__/OverlayScope.test.ts`、`web/src/components/__tests__/overlayScopeWiring.test.ts`

## 测试计划

新增单元测试（Vitest）：

1. `TabPanel` 内的 `ModalDialog` / `BottomSheet` 挂到面板元素内并带作用域修饰类；面板外仍是全局（挂在 body）。
2. `OverlayScopeProvider` 提供的目标生效；显式 `scopeTarget` 覆盖注入作用域；`scopeTarget = null` 强制全局。
3. 在 `TabPanel` 内通过 `useDialog()` 打开确认框时，`DialogOverlay` 挂到面板内并带作用域类；全局组件调用仍是全局。
4. 根级共享弹窗（至少 `UploadConflictDialog` / `InertPathPicker` 等状态层）记录并传递作用域目标（可做组件级断言）。
5. 交互作用域跟踪：在作用域内 `pointerdown` 记住面板；点顶栏清空；点作用域外的 `PopupMenu` 保持之前的作用域。

运行相关测试文件 + 前端构建；不跑全量 vitest。
