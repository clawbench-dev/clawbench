# 表单控件归一（第二批：输入框 / 开关 / 勾选 / 提示错误）

## 背景

第一批把表单原语收进了 `web/src/assets/form-controls.css`（`.form-group` / `.form-label` /
`.form-input` / `.form-select` / `.form-textarea` / `.form-hint` / `.form-error` /
`.form-checkbox`），两档高度：宽松 `--form-control-height` 32dp、紧凑
`--form-control-height-compact` 24dp；字段外壳组件 `components/common/FormField.vue`；
样例库「表单控件」段。

但第一批只收编了原先那 8 个导入方（`item-edit-form.css` 的 8 个使用者）和 `TaskFormPage.vue`。
全仓扫一遍，剩下的表单控件还是各写各的：

| 扫描项 | 数量 |
|---|---|
| 含原生 `<input>/<textarea>/<select>` 的 `.vue` | 约 90 个（其中只有 12 个导入过 `form-controls.css`） |
| 私有输入框类（`.xxx-input` / `.xxx-textarea` / `.xxx-select`） | 40+ 个类、30+ 个文件 |
| 私有提示 / 错误类（`.xxx-hint` / `.xxx-error`） | 16 个名字在模板里真被用（声明 190 条，多数是列表/空态，不是表单字段） |
| 共享开关 `.settings-item__switch*` 的标记 | 17 处手抄（14 个文件），每处都是 `label > input + track` 三行 |
| 手画开关副本（不走共享开关） | 4 份：`.wf-switch`（NodeInspector + EdgeInspector 两份逐字相同）、`.market-switch`（MarketSheet）、`.toggle-switch`/`.toggle-slider`（SessionDrawer）、`.toggle-switch` + `.toggle-thumb`（ProxyPortItem，`<button>` 版） |
| 原生勾选框 | 57 个，只有 8 个挂了共享类（`settings-item__choice` / `settings-item__switch-input`） |
| 原生 `<select>` | 40 个，只有 2 个挂 `form-select` |
| 死样式 | `.wf-textarea`（NodeInspector）、`.workflow-rename-input`（WorkflowList）——模板里 0 使用 |

## 决策

### 1. 输入框：按两档归一，一个不留第二份外观

模板里改成 `class="form-input <旧类名>"`（紧凑档加 `form-input--compact`），
组件自己的 scoped 块**只留布局**（`flex` / `min-width` / `width` / `margin` / 等宽字体），
高度 / padding / 边框 / 圆角 / 底色 / 字号 / 焦点环全部交给共享表。保留旧类名当布局钩子
（测试选择器、局部布局规则不用改），但不再声明任何外观。

**宽松档（32dp，`.form-input` / `.form-select` / `.form-textarea`）**

| 私有类 | 文件 | 用了几处 | 现状 | 归一后变化 |
|---|---|---|---|---|
| `.ms-input` | `settings/ModelSourceSheet.vue` | 7 | 32dp / md | 无 |
| `.st-input` | `session/SessionTagDialog.vue` | 1 | 32dp / md | 无 |
| `.field__input` | `settings/SecretsSetting.vue` | 3 | 32dp / md | 无（`--mono` 用 `form-input--mono`） |
| `.kb-input` | `kb/KnowledgePanel.vue` | 4 | 34dp / md | 34→32 |
| `.kb-textarea` | 同上 | 2 | 继承 `.kb-input` | 改 `.form-input.form-textarea` |
| `.kb-pick-input` | `kb/KBCollectionPickerDialog.vue` | 1 | 34dp / sm | 34→32、sm→md |
| `.mail-input` | `mail/MailAccountForm.vue` | 7 | 34dp / lg | 34→32、lg→md |
| `.provider-input` | `settings/ProviderFormDialog.vue` | 5 | 34dp / lg | 34→32、lg→md |
| `.ot-input` | `settings/OfficialTokenDialog.vue` | 4 | 34dp / lg | 34→32、lg→md |
| `.map-input` | `proxy/ProxyMapFormModal.vue` | 7 | padding 撑 / md | 固定 32dp |
| `.forge-input` | `forge/ForgePanelContent.vue` | 1 | padding 撑 / md | 固定 32dp |
| `.dlg-input` | `common/DialogOverlay.vue` | 2 | padding 撑 / md | 固定 32dp（自带的 `margin-bottom` 保留） |
| `.jump-path-input` | `file/JumpDirDialog.vue` | 1 | padding 撑 / md | 固定 32dp |
| `.ent-panel__input` | `settings/EnterpriseLoginSetting.vue` | 14 | padding 撑 / md | 固定 32dp |
| `.todo-field-input` | `todo/TodoPanel.vue` | 1 | padding 7px 10px | 固定 32dp |
| `.wf-input` | `workflow/NodeInspector.vue` + `EdgeInspector.vue`（两份） | 14 | padding 撑 / md | 固定 32dp，删重复声明 |

**紧凑档（24dp，`.form-input--compact` / `.form-select--compact`）**

| 私有类 | 文件 | 用了几处 | 现状 | 变化 |
|---|---|---|---|---|
| `.mcp-input` | `settings/MCPSetting.vue` | 7 | 24dp / md | 无；`.mcp-textarea` → `.form-textarea` |
| `.skills-input` | `settings/SkillsDirsSetting.vue` + `SkillsReposSetting.vue`（两份逐字相同） | 5 | 24dp / md | 无，删重复 |
| `.market-input` | `market/MarketSheet.vue` | 9 | 24dp / md | 无（`.market-input--select` 换 `.form-select--compact`） |
| `.forge-cred-input` | `settings/ForgeCredentialsRow.vue` | 2 | 24dp / md | 无 |
| `.models-custom-input` | `settings/ProviderModelsPicker.vue` | 1 | 24dp / md | 无 |
| `.relay-panel__input` | `settings/MeetingRelaySetting.vue` | 3 | 24dp / mono | 无，加 `form-input--mono` |
| `.summary-manual-input` | `settings/HelperModelPicker.vue` | 1 | 24dp / sm | 无 |
| `.kb-select` | `kb/KnowledgePanel.vue` | 7 | 24dp / xs | xs→sm |
| `.share-security-input` | `share/ShareSecurityFields.vue` | 2 | 24dp / xs | xs→sm |

### 2. 不归一，写清为什么（不再有人来「顺手统一」）

| 东西 | 在哪 | 为什么不动 |
|---|---|---|
| `.settings-item__text-input` / `__number-input` / `__textarea-input` | `settings/SettingsItem.vue` | 字号被 `settingsRowTypography.css.test.ts` 钉住「不得小于 lg(14)」；紧凑档是 sm(12)。且它是设置行内联编辑（`--bg-secondary` 底） |
| `.copy-agent-dialog__input` / `.password-dialog__input` | `settings/` | 同上字号守卫；password 还是 xl 字号 + 为眼睛按钮留的右内边距 |
| `.meeting-input`（38dp）、`.meeting-field-input`（30dp） | `assets/meeting-form.css` | 38dp 有守卫钉「≥36 且 `flex-shrink: 0`」（手机竖屏被压扁的坑）；`meetingFormParity` 钉它在 `meeting-form.css`；30dp 是会议创建页专用密度 |
| 无边框输入：`.chat-textarea` / `.qq-textarea` / `.mail-compose__input` / `.ti-textarea` / `.dt-filter-input` / `.welcome-search-input` | 聊天、引用条、邮件撰写、终端输入、表格筛选、欢迎页 | 边框与底色由外层容器画（输入岛 / 引用条 / 表格表头），它们本身只是裸 `input` |
| `SearchInput` / `FilterSelect` / `MenuSelect` / `DateTimeField` / `ModeSwitch` | 公共组件 | 已经各自是唯一实现 |
| `.todo-search-input` | `todo/TodoPanel.vue` | 胶囊搜索框，该换 `SearchInput`（本轮不做，见「后续」） |
| `.vp-select` | `settings/VoiceprintSetting.vue` | 药丸（12dp 圆角）+ `--bg-tertiary` 底，和旁边胶囊按钮成对 |
| `.server-url-input` | `LoginView.vue` | 登录页主输入框：1.5px 边框、`--radius-md`、xl 字号、左图标留白，刻意更大 |
| `.browser-find-input` | `browser/BrowserPanel.vue` | 26dp、`--bg-tertiary` 底、透明边框：嵌在浏览器工具栏里的查找框 |
| `.code-preview-search-input` | `assets/code-link-preview.css` | 24dp、`--radius-xs`：代码预览工具条里的搜索 |
| `.share-addr-input` | `common/ShareAddressList.vue` | 等宽只读地址显示框 |
| `.kb-drawer-tag-input` | `kb/KBDocumentDrawer.vue` | 28dp，不在两档里（28 是标签输入的小密度） |
| `.qd-note-input` / `.qme-textarea` / `.wf-start-input` / `.dlg-textarea` / `.prompt-textarea` | 引用详情、排队消息、工作流启动、确认框、任务提示词 | 圆角 / 字号 / 多行高度各自不同（`--radius-xs`、`--radius-md`、68dp、`resize: none`、撑满高度） |
| 11 个 `type="file"` 的 input | 各处 | 都是 `display: none` 的隐藏控件，没有外观 |
| 列表 / 空态类：`.kb-hint`（空态那几处）、`.dlg-hint`（确认框的 tinted 条）、`.share-dialog-*`、`.stats-error`、`.git-history-error`、`.todo-error` | 各处 | 不是「字段的说明 / 校验错误」，是列表空态、提示条、页面级错误——各有自己的形态 |

### 3. `.form-checkbox` 与 `.settings-item__choice` 合并成一个

- **方框只有一份**：`.settings-item__choice`（`web/css/components.css`，16dp / `margin: 0` / `accent-color`）。
  `form-controls.css` 里 `.form-checkbox input[type=checkbox|radio]` 的尺寸 / `margin` / `accent-color` 删除。
- **`.form-checkbox` 只留「行」**（flex / gap / 字号 / 颜色 / 光标 / 禁用变灰），不再管方框。
- 新增 `components/common/CheckboxRow.vue`：`<label class="form-checkbox">` + `<input class="settings-item__choice">` + 文本插槽，
  支持 `type="checkbox" | "radio"`、`disabled`。两个编辑弹窗（`QuickSendEditModal` / `QuickCommandEditModal`）
  与样例库改用它；既有 19 处 `.settings-item__choice` 调用点（行布局各异的清单 / 单选项）保持直接写类。
- 守卫：`formControls.css.test.ts` 增加「`.form-checkbox` 不得再声明方框几何」；
  `settingsControls.css.test.ts` 的模板网照旧要求每个原生勾选框挂共享类。

### 4. 开关：抽 `SwitchControl.vue`，并收编 4 份手画开关

- 新增 `components/common/SwitchControl.vue`：就是那三行标记
  （`label.settings-item__switch > input.settings-item__switch-input + span.settings-item__switch-track`），
  props `modelValue` / `disabled` / `id` / `ariaLabel`，`emit('update:modelValue')`。
  **不管行布局**——调用方自己摆标签与位置（群设置是标签左、开关右；任务表单是开关左、标签右）。
- 17 处手抄标记改用它（11 个文件）。
- 4 份手画开关改挂 `.settings-item__switch`（标记换成 `SwitchControl`，旧类删）：
  `workflow/NodeInspector.vue`、`workflow/EdgeInspector.vue`（`.wf-switch*` 两份逐字相同）、
  `market/MarketSheet.vue`（`.market-switch*`）、`chat/SessionDrawer.vue`（`.toggle-switch` / `.toggle-slider`）、
  `proxy/ProxyPortItem.vue`（`<button class="toggle-switch">` + `.toggle-thumb` → `SwitchControl`，事件从 `@click` 换 `@change`）。
- 尺寸差异（38×20、36×20、30×17）统一到共享的 32×18——这是「能统一的统一」。

### 5. 提示 / 错误：只归一类，不抽组件

`.form-hint` / `.form-hint.warning` / `.form-error` 已经够用，不另做 `FieldHint` 组件
（那就只是一层 `<div>` 包裹）。把 16 个私有名字改成这两个类，删私有声明：

| 私有类 | 文件 | 换成 |
|---|---|---|
| `.mail-hint` / `.mail-error` | `mail/MailAccountForm.vue` | `.form-hint` / `.form-error` |
| `.provider-hint` / `.provider-error` | `settings/ProviderFormDialog.vue` | `.form-hint` / `.form-error` |
| `.ms-error` | `settings/ModelSourceSheet.vue` | `.form-error` |
| `.ot-error` | `settings/OfficialTokenDialog.vue` | `.form-error` |
| `.mcp-error` | `settings/MCPSetting.vue` | `.form-error` |
| `.ssh-hint` / `.ssh-error` | `terminal/SshConnectDialog.vue`、`terminal/SerialConnectDialog.vue` | `.form-hint` / `.form-error` |
| `.sshconn-form-hint` | `terminal/SshConnectionsPanel.vue` | `.form-hint` |
| `.ent-panel__hint` | `settings/EnterpriseLoginSetting.vue` | `.form-hint` |
| `.field__hint` | `settings/SecretsSetting.vue` | `.form-hint` |
| `.kb-form-error` | `kb/KnowledgePanel.vue` | `.form-error` |
| `.map-form-error` | `proxy/ProxyMapFormModal.vue` | `.form-error` |

可见变化：字号统一到 `.form-hint` 的 xs(10) / `.form-error` 的 sm(12)；`map-form-error` 的淡红底去掉。

### 6. 补齐共享类（模板网要求）

- 12 个未挂类的原生勾选框 → `.settings-item__choice`（`DataTable` ×2、`SessionDrawer` ×2、
  `MeetingCreate` ×3 checkbox + 4 radio、`MarketSheet` ×1、`MailAccountForm` ×1、`SessionShareDialog` ×1、
  `MeetingRegenerateSheet` ×1、`NodeInspector` ×2、`EdgeInspector` ×1、`QuickSendEditModal` ×1、`QuickCommandEditModal` ×3）。
  - `SessionShareDialog` 原来用 `appearance: none` 手画的 15dp 勾选框 → 换成共享类（删手画规则，守卫改断言「用共享类」）。
  - `MeetingCreate` 的 `.meeting-check` / `.meeting-radio` 行内 input 加 `.settings-item__choice`（行的布局不动）。
- 6 个未挂类的原生 `<select>` → `.form-select`（`ProviderFormDialog` ×2、`MarketSheet` ×1、
  `ScheduleSendPopover` ×1、`AgentConfigOptionsDrawer` ×1、`ProviderModelsPicker` ×1；`ProviderPresetPicker` 只有注释不算）。
- 删除死样式：`.wf-textarea`（NodeInspector）、`.workflow-rename-input`（WorkflowList）。

## 实施拆分（并行，按目录）

| # | 范围 | 内容 |
|---|---|---|
| A | `settings/` | `ModelSourceSheet` `SecretsSetting` `ProviderFormDialog` `OfficialTokenDialog` `MCPSetting` `SkillsDirsSetting` `SkillsReposSetting` `ForgeCredentialsRow` `ProviderModelsPicker` `MeetingRelaySetting` `HelperModelPicker` `EnterpriseLoginSetting` + `SwitchControl`（`SettingsItem` / `SettingsGroupPanel` / `WallpaperSetting` / `AppDetailSetting` / `ToolsScreenshotSetting`） |
| B | `kb/` `market/` `proxy/` `forge/` `file/` `session/` `share/` `todo/` `common/` | `KnowledgePanel` `KBCollectionPickerDialog` `MarketSheet` `ProxyMapFormModal` `ForgePanelContent` `JumpDirDialog` `DialogOverlay` `SessionTagDialog` `ShareSecurityFields` `TodoPanel` + `DataTable` 勾选框 |
| C | `mail/` `terminal/` `live/` `workflow/` `chat/` `media/` | `MailAccountForm` `SshConnectDialog` `SerialConnectDialog` `SshConnectionsPanel` `MeetingCreate` `MeetingRegenerateSheet` `NodeInspector` `EdgeInspector` `WorkflowList`（死样式）`SessionDrawer` `QuickSendEditModal` `QuickCommandEditModal` `PdfTranslationPanel` |
| D | 公共件 + 样例库 + 文档 | `SwitchControl.vue`、`CheckboxRow.vue`、`form-controls.css`、`formControls.css.test.ts`、`gallery/sections/FormsSection.vue`、`liveSamples.ts`、`design-guide.md` |

主控收口：跑全部受影响测试 + 全仓守卫（`formControls`、`settingsControls`、`settingsRowTypography`、
`designTokens`、`fontDrivenScaling`、`harnessPages`、`galleryCoverage`、`shareStylesheetParity`）、
`npm run typecheck`、`eslint`、`stylelint`、`npm run build`、浏览器截图核对样例库「表单控件」段与几个代表性界面。

## 风险与约束

- 并发：工作区里有其他代理的未提交改动（`internal/**`、`chat/` 会话只读横幅等）。**只做定向 edit**，
  不动别人的文件，不整文件重写。
- 全局表必须被每个使用者自己 `import '@/assets/form-controls.css'`（守卫会检查）。
- 组件 scoped 块不得再声明 `.form-*` 原语（守卫会检查）；旧类名当布局钩子可以留，但只能写布局属性。
- 守卫测试里断言旧类名的地方跟着改（改选择器，不删断言）。
- 视觉会变的点（写进交付说明）：34→32dp 与 lg→md 的输入框、`.form-hint` 字号、4 份手画开关尺寸、
  `map-form-error` 的淡红底、`SessionShareDialog` 勾选框从 15dp 手画变 16dp 原生。
- 样例库新增两个组件要进 `LIVE_COMMON_COMPONENTS`（否则 `galleryCoverage.test.ts` 红）。

## 后续（本轮不做）

- `.todo-search-input` → `SearchInput`；`.vp-select` / `.kb-drawer-tag-input` 是否另立第三档。
- 外壳组件抽取（`CollapsibleSection` / `PanelHeader` / `StatsCard`）。

## 验收

1. 第一、二张表的每个私有类在模板里都带上了 `form-input`（或 `form-select` / `form-textarea`），
   且 scoped 块里不再声明外观（只有布局属性）。
2. 第三张表里「不归一」的类原样保留，文档里写明原因。
3. `.form-checkbox` 不再声明方框几何；`SwitchControl` / `CheckboxRow` 进样例库与 `LIVE_COMMON_COMPONENTS`。
4. 4 份手画开关与 16 个私有 hint/error 类消失（grep 只剩文档提及）。
5. 全部相关测试 + 守卫绿；`typecheck` / `eslint` / `stylelint` / `build` 通过；截图核对。
6. 实施完回头核对本文件与实际改动一致。

---

## 实施结果（核对）

全部按上表做完，实测与文档的差异：

| 项 | 结果 |
|---|---|
| 第一档（宽松 32dp）16 个私有类 | 全部挂上 `form-input` / `form-select`，scoped 块只留布局。**`wf-input` 共 7 处**（NodeInspector 4 + EdgeInspector 3；早先扫描里的 14 是把 `wf-input-card` 那族也算进去的误计） |
| 第二档（紧凑 24dp）9 个私有类 | 全部挂上 `form-input--compact` / `form-select--compact`。`kb-select` 的 6 个真实 `<select>` 全带 `form-select--compact`，另 1 处是标签筛选的 `<input>`，走 `form-input form-input--compact`（它原本误用了下拉的类） |
| `.form-checkbox` | 方框几何已删，只留行（flex/gap/字号/颜色/光标/禁用变灰）。新守卫断言「不得再出现 `.form-checkbox input[…]` 规则」+「`.settings-item__choice` 是唯一的 16dp 方框」 |
| `CheckboxRow.vue` | 落地 2 个文件（`QuickSendEditModal`、`QuickCommandEditModal`，共 4 行）；既有 19 处 `.settings-item__choice` 直接写类的不动（行布局各异，有的是清单项、有的是表格筛选行） |
| `SwitchControl.vue` | 落地 **18 个文件 / 30 处**（比计划多：`EnterpriseLoginSetting` 4 处、`DockFeatureRow` 1、`DockPluginSetting` 1、`TaskFormPage` 1、`GroupSettingsSheet` 3、`ProxyPortItem` 1）。`class` / `title` 留在 `<label>`（`.plugin-switch` / `.ent-panel__switch` / `.toggle-switch` 这类行钩子与悬停提示），其余属性透传给 `<input>` |
| 4 份手画开关 | `.wf-switch*`（NodeInspector + EdgeInspector 两份）、`.market-switch*`、`.toggle-switch`/`.toggle-slider`（SessionDrawer）、`.toggle-switch`+`.toggle-thumb`（ProxyPortItem）全部换成 `SwitchControl`，旧类规则删净（只剩 `.wf-switch-row` / `.wf-switch-label` 这两个行布局类） |
| 16 个私有 hint / error | 模板全部改成 `form-hint` / `form-error`（私有类名当布局钩子留着），**残留声明只剩布局**：`ProviderFormDialog` 的 `.provider-hint`（`overflow-wrap`）、`.provider-error`（`align-items/gap/overflow-wrap`）、`ModelSourceSheet` 的 `.ms-error`（`margin`）、`OfficialTokenDialog` 的 `.ot-error`（`margin: 0`）、`MCPSetting` 的 `.mcp-error`（`gap`）；`MailSetting` / `ProviderSetting` 各有一处 `.mail-hint` / `.provider-hint` 是页面说明段（非字段），未动 |
| 原生勾选框 | 12 个未挂类的全补上 `.settings-item__choice`（`QuickSendEditModal` 走 `CheckboxRow`、`SessionShareDialog` 换成共享类并删掉手画 15dp 框、`MeetingCreate` 3 checkbox + 4 radio、`MeetingRegenerateSheet`、`MarketSheet`、`MailAccountForm`、`DataTable` ×2） |
| 原生 `<select>` | `ProviderFormDialog` 2、`MarketSheet` 1、`ScheduleSendPopover` 1、`AgentConfigOptionsDrawer` 1 全挂 `form-select`。`VoiceprintSetting` 的 `.vp-select` 按「不归一」保留 |
| 死样式 | `.wf-textarea`、`.workflow-rename-input` 已删 |
| 样例库 | 新增 `SwitchControl` / `CheckboxRow` 两张卡（替换原来的 `.settings-item__switch` 手写卡与 `.form-checkbox` 手写卡），`liveSamples.ts` 加两个名字 |
| 设计指南 | 「表单控件」一节重写：四个组件对照表、方框只有一份、**刻意不归一**表格（6 组 + 原因）、守卫清单；开头对照表 / 检查清单 / 守卫索引同步 |

### 改写过的测试断言（不删断言）

| 文件 | 原断言 → 新断言 |
|---|---|
| `settings/__tests__/MCPSetting.test.ts` | `.mcp-input` 规则有 `height: calc(24 * var(--dp))` → 模板挂 `form-input--compact` + `.mcp-input` 不得写 `height`；另加一条读盘校验共享表 `--form-control-height-compact` = 24dp |
| `session/__tests__/SessionTagDialog.test.ts:423` | `.st-input` 自己声明 border/background/padding → 模板有 `class="form-input st-input"` + 共享表有表面 + `.st-input` 不再重声明 |
| `session/__tests__/sessionShareDialogTheme.css.test.ts` | `.session-share-dialog-check` 有 `appearance: none` 与 `:checked` 的 accent → 模板挂 `settings-item__choice` + `.session-share-dialog-check` 规则不得写 `appearance/width/height/accent-color/margin` |
| `proxy/__tests__/ProxyPortItem.test.ts` | 点 `.toggle-switch` 触发 `@click` → 驱动 `.toggle-switch input` 的 `setValue`（共享开关是真 `<input>`，jsdom 不把 label 点击转给 checkbox） |

### 与计划的偏差

- **`EnterpriseLoginSetting` 的 4 个开关、`DockFeatureRow` / `DockPluginSetting` 的 2 个开关**不在原计划清单里，实施时一并换了 `SwitchControl`（同一种手抄标记）。
- **`SessionShareDialog` 的勾选框**从 15dp 手画 `appearance: none` 换成共享 16dp 原生方框——外观有 1dp 变化。
- `ScheduleSendPopover` / `AgentConfigOptionsDrawer` 的下拉框不在原清单，实施时补上。
- `ChatMessageItem` / `MenuSelect` / `SshConnectDialog` 里命中的 `<select>` 是注释里的说明文字，不是真实控件。

### 验证

- `npx vitest run` 覆盖：settings / common / assets / gallery 四个目录 198 文件 3347 用例全绿；kb / market / proxy / file / session / share / todo / mail / terminal / live / media 156 文件 3130 用例全绿；workflow / chat 147 文件 2312 用例通过（2 个失败与本次无关，见下）。
- 全仓守卫：`formControls.css.test.ts`（15）、`settingsControls.css.test.ts`（40）、`formControls.test.ts`（7）、`galleryCoverage`（5）、`designTokens`、`fontDrivenScaling`、`harnessPages`、`settingsRowTypography` 全绿。
- `npm run typecheck`、`eslint`、`stylelint`、`npm run build` 通过；`go test ./internal/service/ -run TestNoNewHardcodedUserVisibleCJK` 通过。
- 浏览器（`/gallery.html#forms`）：两档输入框实测 32px / 24px；`SwitchControl` 32×18、track 圆角 14px；`CheckboxRow` 的方框 16×16、accent 跟随主题。截图 `img_forms_v2_top.png` / `img_forms_v2_checkbox.png`。
- **与本次无关的两个失败**：`workflowStartInput.test.ts`（读的是 `ChatPanelContent.vue`，另一代理把它改成了 `isReadOnlySession`）、`ChatMessageList.test.ts` 的 `handleTableBlockClick`（超时，单跑通过，属并发资源竞争）。
