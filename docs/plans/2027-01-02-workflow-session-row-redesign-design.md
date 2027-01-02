# 会话列表：工作流运行行样式重设计

> 日期：2027-01-02
> 状态：**待实施**（等用户点头）
> 原型：`docs/plans/2027-01-02-workflow-session-row-redesign-demo.html`
> 截图：`.clawbench/generated/img_workflow_session_row_light.png` / `img_workflow_session_row_dark.png`
> 相关技能：`workflow-run-live-status`（节点子行口径与实时刷新）、`frontend-ui-change`

## 1. 现在哪里别扭

工作流运行行（`web/src/components/session/SessionRow.vue`）今天是这样：

```
Flow run                          3 分钟前
🕸 [头像堆叠] ● 运行中 · 第 2 轮
   [头像] 评审 ⏸ 已暂停
   [头像] 起草 ◯ 运行中
```

问题三条：

1. **和普通会话太像**：标题 + 时间 + 元信息行，只多了一个 `Network` 图标 + 头像堆叠，扫一眼分不出来这是「一条工作流运行」还是「一个普通会话」。
2. **不紧凑**：每个正在跑 / 等你处理的节点占一整行（约 20dp），并行两个就多 40dp；有子行时行高是普通会话的两倍。
3. **状态信息散在四处**：行底光带、`session-item-workflow-meta` 文字、节点子行的状态字、暂停原因只进悬停。暂停原因看不到，得点进去。

## 2. 一句话规则

**工作流行 = 左侧身份徽章 + 标题右侧状态胶囊 + 元信息行节点小胶囊 + 底边状态带；普通会话一行都不动。**

四个通道一起表达状态，不只靠颜色：

| 通道 | 是什么 | 承载什么 |
|---|---|---|
| 身份徽章 | 18dp 圆角方块 + 流程图形（`Network`），底色/图标色跟状态走 | 「这是一条工作流」（普通行没有） |
| 状态胶囊 | 标题右侧，18dp 药丸：小图标 + 状态词，淡底 + 同色字 | 状态词 + 形状（● / ⏸ / ✓ / − / ○） |
| 底边带 | 与普通会话完全共用一套（扫光 / 琥珀呼吸） | 在推进 / 等你处理 |
| 节点小胶囊 | 元信息行里，20dp 药丸：专家头像 + 节点名 + 状态指示 | 哪些节点在跑 / 停住 + 暂停原因 |

## 3. 逐状态

| 状态 | 状态胶囊 | 颜色 | 底边带 | 元信息行节点胶囊 | 标题 |
|---|---|---|---|---|---|
| 运行中 `running` | ● 运行中 | 主题强调色 | 扫光（彗星） | 正在跑的节点（转动的环） | 正常 |
| 部分暂停 `waiting` | ⏸ 部分暂停 | 橙 | 琥珀呼吸条 | 暂停节点（⏸ + 原因）在前，运行中在后 | 正常 |
| 已暂停 `paused` | ⏸ 已暂停 | 橙 | 琥珀呼吸条 | 暂停节点（⏸ + 原因）；没有节点则写暂停来源 | 正常 |
| 已完成 `succeeded` | **不显示**（跟普通单聊行一致，无胶囊、无色档、标题不压暗） | — | 无 | 不显示 | 正常 |
| 已取消 `cancelled` | − 已取消 | 灰（`--text-muted`） | 无 | 不显示 | 压一档 |
| 待执行（运行未开跑） | ○ 待执行 | 强调色（淡） | 无 | 不显示 | 正常 |

无节点胶囊时：整条暂停的运行把暂停来源直接写在元信息行（`.wf-source`：用户手动暂停 / 服务重启中断）；有节点胶囊时元信息行不写轮次（轮次在状态胶囊的悬停提示里），没有胶囊时轮次照旧显示。
| 取不到运行状态 | 不渲染胶囊 | — | 无 | 不显示 | 正常（只剩徽章） |

节点小胶囊里：

- 运行中：`头像 + 节点名 + .li-spinner`（沿用全局加载环，`--li-size: 11dp`）
- 已暂停：`头像 + 节点名 + Pause 图标 + 原因短标签`（`pauseReasonText(node.error, t).text`，**直接写出来，不藏进悬停**）
- 暂停节点永远排前面，并行几个就并排几个；装进可收缩的槽（`.wf-chips`），超宽由省略号截断，时间永远留在行尾。

## 4. 落点（改动清单）

只动 `web/src/components/session/SessionRow.vue` 一个文件 + 它的测试：

1. **模板**
   - 标题行最左加身份徽章 `<span class="wf-badge">`（`Network` 图标，跟状态走色），只在 `isWorkflow` 时渲染。
   - 标题右侧加状态胶囊 `<span class="wf-pill">`，图标按状态选（`Pause` / `Check` / `Minus` / 小圆点）。原有 `.session-item-workflow-meta`（状态文字 + 圆点）**整块删掉**，口径搬进胶囊。
   - 元信息行保留 `.session-item-group`（头像堆叠）+ 轮次（**有节点胶囊时轮次让位**——窄栏 279px 实测放不下「时间 + 头像堆叠 + 轮次 + 节点胶囊」，轮次放进状态胶囊的悬停提示；没有节点胶囊时轮次照旧在元信息行）；**删掉** `.session-wf-nodes` 节点子行整块，改成 `.wf-chips` 里的一排 `.wf-node-chip` 按钮（点击行为不变：`requestOpenWorkflowNode` + `emit('select')`）。
   - `session-item-time` 留在元信息行最右。
2. **状态判断**（`web/src/utils/workflowRow.ts`）
   - 新增 `workflowRowPhase(run)`：返回 `running | waiting | paused | succeeded | cancelled | pending`（用现成的 `runPhase` / `workflowRowRunState` 归并）。
   - 新增 `workflowRowPill(run, t)` → `{ icon, text }`（图标 key + 文案，文案复用 `workflowRowStatusText`，**不新造文案**）。
   - `activeWorkflowNodes()` 照旧（只列 running / paused，paused 在前）。
3. **样式**
   - 新增 `.wf-badge` / `.wf-pill` / `.wf-pill-dot` / `.wf-pill-icon` / `.wf-chips` / `.wf-node-chip*` 几段，全部用 `--dp` + 主题变量（`color-mix(in srgb, var(--wf-tone) N%, transparent)`）。
   - `.wf[data-tone=…]` 四档：`running` = `--accent-color`、`waiting`/`paused` = `--color-orange`、`succeeded` = `--color-success`、`cancelled` = `--text-muted`。
   - 底边带规则一个字都不动（`session-running-line` / `is-blocked` / `session-comet-hold`），`sessionStatusSlot.css.test.ts` 的守卫继续有效。
4. **删干净**（不留兼容壳）：`.session-wf-nodes`、`.session-wf-child*`、`.session-item-workflow-meta`、`.session-wf-dot`、`.session-wf-meta-sep` 整段样式与模板；`workflowRowStatusText` 函数本身（已无调用点）；不再被引用的 i18n 键 `workflow.run.pausedCount / pausedNeedsYou / pausedReasonInline / pausedNodeInline / pausedCountInline`（中英各删一遍）。
5. **新增**：`workflowRowPhase()`（`workflowRow.ts`）、`workflow.status.waitingShort`（状态胶囊短名，中英各一份）。

## 5. 为什么这么定

- **紧凑**：行高回到普通会话那一档；节点从「一行一个」变成「并排小胶囊」，并行 2 个也只占元信息行。
- **区分**：身份徽章 + 状态胶囊是普通行没有的两块，扫一眼就能分出来。
- **原因可见**：暂停原因直接写在节点胶囊里（用户既有口径：暂停原因要在列表直接写出来，别点进去才知道）。
- **不只靠颜色**：36 套主题里有 3 套 `--accent-color` 与 `--color-orange` 完全相同（ayu-light / gruvbox-light / gruvbox-dark）——深色截图里「运行中」和「已暂停」同色就是这个原因。形状（徽章 + 胶囊里的图标 + 底边带）是主通道，颜色是第三通道。
- **共用一套底边带**：与普通会话的「在跑 / 等你审批」完全一致，不新造第二套动效。

## 6. 不做

- 不改后端、不改会话列表接口字段（现有 `session.workflowRun` 够用）。
- 不改 `GlobalSessionList`（共用 `SessionRow`，自动跟着变）。
- 不改工作流运行页（概览 / 节点视图）的任何头部与底栏。
