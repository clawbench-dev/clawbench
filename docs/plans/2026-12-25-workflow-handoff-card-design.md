# 工作流：交接卡（handoff card）——节点之间的交接由 AI 写一张卡片完成

> 日期：2026-12-25
> 现状依据：`2026-12-09-workflow-design.md` 第 8/9 节、`2026-12-23-workflow-node-single-session-design.md`、`2026-12-24-workflow-node-session-and-unattended-design.md`、`2026-12-24-workflow-resume-prompt-design.md`
> 状态：**已实施**（2026-12-25；设计逐条拍板后代码、测试、文档均已落地，随后按一次 review 修复了并发/边界问题）
>
> review 后的实现细节与本文不同处：① 交接卡「提交」不落 `card_settlements` 先行、而是先交工作流引擎，引擎拒绝（运行已不在等交接 / 别人先提交）时 `POST /api/cards/answer` 回 409 且不写结算行；引擎接受后才由它结算被点的那张卡。② 终点节点（没有出边）照样写交接卡（产出用它），但不等用户点——开关只管「要往下一步走」的节点。③ 交互式下模型没写交接卡也停在「等你回答」（与 §4.1 同）。

本文推翻早先的流转模型，先把结论写在最前面：

- **推翻**「节点这一轮回复结束 = 这一步做完，最后那条回复就是产出」。改为：**AI 在回复末尾写一张交接卡（`cb-card` 卡片块，`handoff`）**，卡里写「交给下一步的内容」和「走哪几条线」；引擎读卡才算这一步做完。
- **推翻**「交互式每个节点跑完都停在流转确认点（通过 / 打回 / 终止）」。改为：**交接卡本身就是确认**——卡片长在 AI 的回复气泡里（内联），只有一个按钮「提交到下一步」。节点开着「交接前问我」才等你点；关着就自动提交往下走。
- **推翻**「条件提示词靠藏着的 `workflow-route` 调度块选路」。改为：走向写在**交接卡**的 `routes` 里（一个数组，**可以一次命中多条线**）。
- **推翻**「入口澄清靠藏着的 `clarify-done` 调度块结束」。改为：澄清聊清楚了就出同一张**交接卡**。
- **删除**单独的 `WorkflowConfirm` 确认卡（引擎另起一条消息塞进运行会话的那张）、`waiting_approval` 等待态、`/api/workflow-runs/{id}/confirm` 接口、「打回 / 终止」按钮与打回重置节点的逻辑。
- **推翻**「节点产出 = 最后一条助手消息的正文」。改为：节点产出 = **交接卡里的交接内容**（存进 `workflow_run_nodes.output`）；整段对话留在节点会话里。

## 1. 要解决的问题

用户的心智模型是「一个节点就是一条普通单聊，AI 最后给我一张卡片说『可以交给下一步了』」：

1. 一个节点里可能跟 AI 交互很多轮，中间有大量内容，**最后一句回复不是完整可交付的东西**。
2. 所以必须由 **AI 自己总结一份「给下一步的内容」**，装在固定的结构里交给下一个节点。
3. 这张卡片跟提问卡一样是**内联卡片**，不是弹窗、不是另起一条消息；它既能被人看见（可展示），又是给引擎的调度信号。
4. **节点要不要人点，只由一个开关决定**：开了要确认，这张卡就要用户点「提交到下一步」；没开，卡片自动算已提交、直接往下走。
5. **不同意就是不点它，接着聊**——没有「打回」「退回到上游某一步」「终止」这些额外按钮。

现在的实现与它有几处根本冲突：

| | 用户的心智模型 | 现在 |
|---|---|---|
| 这一步做完了没 | AI 交出交接卡才算 | 一轮回复结束就算 |
| 交给下一步的东西 | 交接卡里的交接内容 | 最后一条助手消息的整段正文 |
| 确认的形式 | 内联在回复气泡里的卡片，一个按钮 | 引擎另写一条消息塞进运行会话的独立确认卡，三个按钮 |
| 不同意的动作 | 不点，继续在会话里聊 | 点「打回」→ 退回上游某一步重做（12-23 的老模型） |
| 走向 | 写在交接卡里，可一次命中多条线 | 无条件的按成功/失败判；条件提示词靠 `cb-schedule` 的 `workflow-route` 隐藏块 |
| 入口澄清结束 | 同一张交接卡 | `cb-schedule` 的 `clarify-done` 隐藏块 |

## 2. 决策表

| # | 决策 | 说明 |
|---|---|---|
| 1 | **交接卡是 `cb-card` 的内置卡片 `handoff`** | 跟提问卡 `ask` 同一套卡片体系（`internal/cardkit` 内置声明 + 前端内置卡片模块）；**不用 `cb-schedule`**（那不是给用户看的卡片） |
| 2 | 交接卡**内联**在 AI 的回复气泡里 | `presentation: inline`，不弹窗、不另起一条消息；模型写的，`Authored: model` |
| 3 | 卡片内容 = **交接内容**（Markdown）+ **走哪几条线** | `data: {handoff, routes?}`，`routes` 是数组，**可以一次命中多条线** |
| 4 | 卡片只有一个按钮：**提交到下一步** | 没有打回、没有终止；想停整条运行用状态条的「取消运行」 |
| 5 | 节点开关改名 **「交接前问我」**（`confirmBeforeHandoff`），**默认关** | 开：卡片等用户点「提交到下一步」才往下走；关：卡片照常显示，但自动算已提交（显示成「已提交」），引擎直接往下走 |
| 6 | **节点开着开关时的等待态就是「等你回答」** | 复用 `waiting_input` / `NodeWaitingInput`，**删除 `waiting_approval`** |
| 7 | **不同意 = 不点，接着在会话里聊** | 聊完 AI 再出一张新卡；**旧卡不动、仍可点**（点哪张都算提交，内容取那张卡里的） |
| 8 | **这一步的产出 = 交接卡里的交接内容** | 存进 `workflow_run_nodes.output`；`{{prev}}` / `{{step:节点id}}` 取的就是它，不再是最后一条回复全文。**下一步唯一能看到的只有卡里的 `handoff`**（看不到回复正文），所以引擎追加的说明把这点说死：要交的完整成品必须写进 `handoff`，不要只写摘要 / 大纲；要交接时正文尽量简短，想跟用户聊天 / 澄清时不用写卡 |
| 9 | **走向写在交接卡的 `routes` 里** | 命中哪几条边就走哪几条；无条件边（成功/失败/总是）照旧由引擎按结果判；默认边兜底 |
| 10 | **`workflow-route` 调度块删除** | 条件提示词的隐藏标签值改成「边 id 写进交接卡的 routes」；教模型的说明随交接卡一起给 |
| 11 | **`clarify-done` 调度块删除，入口澄清统一成交接卡** | 澄清聊清楚了就出交接卡，不再有单独的结束标记 |
| 12 | **无人值守：模型没写交接卡就自动催** | 引擎自动发一条系统消息告诉它怎么出这张卡，直到它写出来为止；设高上限（`maxHandoffNudges`，10 次），**到顶仍没有就判这一步失败** |
| 13 | **交互式：模型没写交接卡就不催** | 它没写说明还在聊，引擎什么都不做，等用户继续说 |
| 14 | **`WorkflowConfirm` 确认卡与它的接口删除** | 组件、`cards.go` 的确认卡落点、`POST /api/workflow-runs/{id}/confirm`、`ConfirmNode` / `applyReject` / `resumeAfterApproval`、打回重置节点的逻辑全删 |
| 15 | 节点「允许提问」开关（`allowQuestion`）与 `ask` 卡片**不变** | 交互式下开着提问的节点照样停下来等回答 |
| 16 | 交互式 / 无人值守两种执行模式**不变** | 定时触发默认无人值守；运行级开关只管这一次运行 |
| 17 | 老数据不迁移 | 未发布、测试阶段：清掉旧运行与旧卡片结算即可 |

## 3. 交接卡

### 3.1 卡片形状（`internal/cardkit`）

内置声明 `handoff`：

- `Tag: "handoff"`、`App: BuiltinApp`、`Title: "交接"`、`Icon: "handoff"`、`Presentation: "inline"`、`Authored: AuthoredModel`、`Answerable: true`。
- `Channel` 走**新的一条**（不是 `message`）：提交不是给模型发一条用户消息，而是**告诉引擎这一步可以往下走了**（见 4.3）。`ChannelMessage` 会让答案变成一条用户消息，那等于又把 AI 叫起来跑一轮，不是要的行为。
- payload（严格校验，未知键拒绝）：

```json
{"card":"handoff","data":{"handoff":"给下一步的交接内容（Markdown）","routes":["e1","e2"]}}
```

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `handoff` | string | 是 | 交给下一步的内容（Markdown）；就是下游 `{{prev}}` / `{{step:id}}` 拿到的东西 |
| `routes` | string[] | 否 | 命中的条件边 id（可以多个）；没有条件边时不写 |

- `routes` 里的值只允许**当前节点**带条件提示词的出边 id；未知值忽略并告警（不让一张卡把运行带飞）。
- 模型的提示词片段（`PromptScope: "always"`）由 `FormatExample` 从声明生成，写清「做完这一步后，在回复末尾写一张 handoff 卡片块，`handoff` 是交给下一步的内容，`routes` 是命中的出边 id（可多个）」。画布上有条件边时，引擎在节点提示词末尾再追加一段「每条条件边 → 它的 id」的对照说明（沿用现在 `injectRouteLabels` 的位置，但改成教写交接卡而不是教写调度块）。

### 3.2 前端渲染

- `web/src/utils/builtinCards.ts` 加 `HANDOFF_TAG` 的内置模块，挂一个 `HandoffCard.vue`（跟 `AskCard.vue` 同形：`mount(el, ctx)` 适配）。
- 卡片长得跟提问卡一致（橙色「等你处理」框、标题条、正文区），区别是：
  - 正文区按 **Markdown** 渲染 `handoff` 内容（复用 `renderMarkdownHtml`，`skipEnhancements: true`）；
  - 有一个（可选）走向摘要：命中哪些出边（用边上的显示名，取不到就用边 id）；
  - 一个按钮：**提交到下一步**。
- 状态（沿用现有卡片结算）：
  - 等你点 → 显示按钮；
  - 已提交 → 按钮换成「已提交」静态状态；
  - 自动提交（节点没开「交接前问我」）→ 一开始就显示「已提交」；
  - 被新卡取代 → **不动它，仍可点**（点了照样算提交，取这张卡里的交接内容与 `routes`）。
- 提交走现成的 `POST /api/cards/answer`（`CardHost` 的 `answer` → `useCardPending` / `answerCard`）。

### 3.3 卡片状态与多张卡

同一节点会话里可能有多张交接卡（聊了一轮又一轮）。规则：

- **每张交接卡都独立有效**：旧卡不动、仍可点；点哪一张都算提交，这一步的产出与 `routes` 取**被点的那张**卡里的内容。
- 一张卡一旦提交（用户点了，或节点没开开关自动提交），它就 `settled`、按钮变成「已提交」；这一步随之完成，同会话里其余的交接卡都不再被引擎采用（已经往下走了）。
- `/api/cards/answer` 先写者胜：同一张卡只能提交一次，第二张卡的提交会因运行已不在等这一步而被拒绝（409）。
- 节点没开「交接前问我」（或无人值守）时：**最新那张**交接卡自动算已提交，引擎直接往下走。

## 4. 流转

### 4.1 引擎什么时候认为这一步做完了

节点这一轮跑完（`RunTurn` 返回）之后，引擎在**落库的消息块**里找 `card` 类型、`name == "handoff"` 的块（跟现在找 `ask` 卡同一个位置，`postProcessBlocks` 之后的块）：

- **有交接卡**：
  - 节点开了「交接前问我」且这次运行是交互式 → 节点进 `waiting_input`、运行进 `waiting_input`，**等用户点「提交到下一步」**；
  - 否则（开关关着，或无人值守）→ **自动算已提交**：把卡标成 `settled`，直接按 4.2 往下走。
- **没有交接卡**：
  - 无人值守 → 引擎自动发一条系统消息催它出卡（第 8 节），在同一节点会话里再跑一轮；
  - 交互式 → 什么都不做：节点进 `waiting_input`，等用户继续说（它没出卡说明还没聊完）。

### 4.2 提交之后怎么走

「提交」这件事（用户点按钮，或引擎自动提交）之后，引擎做三件事：

1. **产出落库**：`workflow_run_nodes.output = handoff` 内容（Markdown）；节点状态 `succeeded`。
2. **判定出边**：
   - 无条件的边（`when` 为 success / failure / always，且 `condition.type != prompt`）照旧按这一步的结果判；
   - 带条件提示词的边：**走 `routes` 里列出的那些边**（按边 id 匹配，一个或多个，全部走通、并行往下）；
   - 一条都没命中且没有默认边 → 这一步判失败（与现在「没有命中任何出边」同口径）；
   - 默认边（`default: true`）兜底照旧。
3. **推进**：激活下游，回到调度循环。

> **一次命中多条线**：`routes` 是数组，多个条件边同时命中就同时走通（与现在 `evaluateEdges` 返回多条边一致）。无条件的分叉（准备节点同时接三路评审）不受影响，照旧全部往下走。

### 4.3 提交的入口

- 前端：卡片按钮 → `POST /api/cards/answer`（`cardId` = 这张交接卡的 id，`answers` = `[{id: "submit", selected: ["submit"]}]`）。
- 后端：`ServeCardAnswer` 结算后按 `channel` 分发；`handoff` 走新通道（例如 `cardkit.ChannelHandoff = "handoff"`）→ 调用工作流钩子 `service.WorkflowHandoffHook(sessionID, cardID, data)`（与 `WorkflowCardAnswerHook` 同一形状的窄钩子，由 `internal/plugin/workflow/hooks.go` 注册）。
- 工作流侧 `SubmitHandoff(sessionID, cardID, handoff, routes)`：
  - 查这条节点会话所属的运行与节点（`findWaitingNodeForSession` 同款查询）；
  - 校验：运行确实在等这一步的交接（`waiting_input` 且节点状态 `waiting_input`）；卡 id 是这一轮最新的交接卡；
  - 写 `output`、节点 `succeeded`、按 4.2 判出边、`StartRun`。

## 5. 交互模式与「交接前问我」

- 节点字段 `confirmBeforeHandoff`（`*bool`，缺省 `false` = 关），节点面板「基础」页的开关（现「跑完要确认」改名「交接前问我」）。
- 只有「交互式运行 + 节点开关开着」才等用户点；其余情形（开关关 / 无人值守）自动提交。
- 无人值守是最高约束，与「允许提问」同口径。

## 6. 下游拿到什么

- `{{prev}}`、`{{step:节点id}}` 取 `workflow_run_nodes.output`，即**交接卡里的交接内容**；不再是最后一条助手回复的全文。
- 结构视图里那一步的「产出」显示同一个内容（它本来就读 `output`）。
- 整段对话仍在节点会话的 `chat_history` 里，点进节点会话照样能看全部。

## 7. 提问与入口澄清

- `ask` 卡片与「允许提问」开关不变：交互式下开着提问的节点照样停下来等回答（`waiting_input`）。
- 入口澄清节点（现在靠 `clarify-done` 调度块）：**统一成交接卡**——聊清楚了就出交接卡，走 4.1 的同一条路；`clarify-done` 常量、解析、剥离全删。

## 8. 无人值守催卡

模型这一轮没写交接卡时（无人值守）：

1. 引擎在同一节点会话里发一条系统消息，告诉它「还没交出交接卡：请在回复末尾写一张 handoff 卡片块，`handoff` 是交给下一步的内容，`routes` 是命中的出边 id」，然后让它再跑一轮；
2. 仍没写就再催，最多 `maxHandoffNudges = 10` 次（高上限，避免无限烧 token）；
3. **到顶仍没有 → 判这一步失败**（节点与运行按失败收尾，写一条系统说明说清「没写出交接卡」）。

交互式下**不催**（用户可能还没聊完）。

## 9. 删掉的东西

| 东西 | 位置 |
|---|---|
| `WorkflowConfirm` 确认卡（`confirmToolName`、`writeConfirmCard`、`writeConfirmResult`、`findConfirmMessage`、`confirmCardInput`） | `internal/plugin/workflow/cards.go`、`stream.go`、`routetags.go` |
| `ConfirmNode`、`applyReject`、`resumeAfterApproval`、`validateRejectTarget`、`loadApprovalRun`、`validateConfirmAction`、`resetForRework`、`descendants` | `internal/plugin/workflow/service.go` |
| `POST /api/workflow-runs/{id}/confirm`（`routes.go` + `openapi.yaml`） | `internal/plugin/workflow/routes.go` |
| `RunWaitingApproval` / `NodeWaitingApproval` / `waiting_approval` | `types.go`、`store.go`、`engine.go`、`service.go`、`wait_timeout.go` |
| `needsFlowConfirm`（旧判定） | `engine.go` → 换成「要不要等用户提交交接卡」 |
| `workflow-route` 调度块（`SchedWorkflowRoute`、`parseRoutes`、`routeInstruction`、`stripRouteTags`、`routeExample`） | `internal/plugin/workflow/routetags.go`、`internal/blockfence/blockfence.go`、`web/src/utils/blockFence.ts` |
| `clarify-done` 调度块（`SchedClarifyDone`、`clarify.go`、`hasClarifyDone`、`stripClarifyDone`） | 同上 |
| 前端 `WorkflowConfirmCard.vue`、`confirmCard.ts`、`api.ts` 的 `confirmNode`、`ContentBlocks.vue` 的挂载、`ChatPanelContent.vue` 的 `onWorkflowConfirmSubmitted` | `web/src/components/` |
| 节点字段 `confirmBeforeNext` | 改名 `confirmBeforeHandoff`；旧键进 `retiredNodeKeys` 忽略 |

## 10. 数据模型

不改列，改语义：

- `workflow_run_nodes.output`：**交接内容**（不再是整段回复）。
- `workflow_runs.status` / `workflow_run_nodes.status`：去掉 `waiting_approval` 取值（老数据清掉）。
- `workflow_runs.state_json`：去掉 `routes`（路由值随交接卡一起落库，不需要在确认点期间暂存）。
- `card_settlements`：`handoff` 卡也是 `kind='answer'` 的一行（`tag='handoff'`、`state='settled'`），`/api/cards/answer` 先写者胜天然保证只能提交一次。
- 节点会话的 `chat_history`：交接卡作为 `card` 块随 AI 那条回复落库（`ConvertCardBlocks` 已会做）。

老数据清理（未发布，不做迁移）：

```sql
DELETE FROM workflow_run_nodes;
DELETE FROM workflow_runs;
DELETE FROM card_settlements WHERE tag IN ('handoff');
```

## 11. 界面

- **节点面板「基础」页**：开关文案「跑完要确认」→「交接前问我」，说明改成「开着：交互式运行下这一步做完、要往下一步走之前，先停下来让你点「提交到下一步」；关着：卡片自动算已提交，直接往下走。切到无人值守时一律不问。」
- **回复气泡里的交接卡**（`HandoffCard.vue`）：标题条「交接」+ 正文（交接内容，Markdown）+ 走向摘要 + 按钮「提交到下一步」/ 状态「已提交」（旧卡不动、仍可点，不标作废）。
- **状态条**：等待交接就是「等你回答」（不再有「待你确认」）。
- **运行总览时间轴**：链路上的「打回」标记不再产生（打回没了）；通过 / 失败 / 循环回边照旧。

## 12. 实施拆分

1. **cardkit**：加内置 `handoff` 声明（payload 校验 `validateHandoffPayload`、示例、提示词片段）；加 `ChannelHandoff`。
2. **blockfence / 前端镜像**：删 `SchedWorkflowRoute` / `SchedClarifyDone`（Go 与 TS 两处）。
3. **handler/cards.go**：`ServeCardAnswer` 的 channel 分发加 `handoff` 分支 → 调 `service.WorkflowHandoffHook`。
4. **service 钩子**：加 `WorkflowHandoffHook`（`scheduler.go` 里与 `WorkflowCardAnswerHook` 并列）。
5. **workflow 插件**：
   - `types.go`：`confirmBeforeNext` → `confirmBeforeHandoff`，`nodeConfirmsNext` → `nodeConfirmsHandoff`；删 `RunWaitingApproval` / `NodeWaitingApproval`。
   - `engine.go`：删 `needsFlowConfirm`；`finishNode` 改为「看这一轮有没有交接卡 → 等提交 / 自动提交 / 交互式待命 / 无人值守催卡」；`cleanNodeOutput` 不再解析 `workflow-route` / `clarify-done`。
   - `routetags.go` → 改成 `handoff.go`：交接卡的解析（从消息块里取 `handoff` / `routes`）、条件边对照说明的注入、自动提交（取最新那张）。
   - `cards.go`：删确认卡，写交接卡的等待/自动提交逻辑。
   - `service.go`：删 `ConfirmNode` / `applyReject` / `resumeAfterApproval` / `resetForRework`；加 `SubmitHandoff`。
   - `runner.go`：`nodeOutcome` 加交接内容与 routes；不再返回 `Asked` 之外的确认信息。
   - `routes.go`：删 `confirm` 分支；`openapi.yaml` 删 `/api/workflow-runs/{id}/confirm`。
   - `hooks.go`：注册 `WorkflowHandoffHook` → `SubmitHandoff`。
6. **前端**：删 `WorkflowConfirmCard.vue` / `confirmCard.ts` / `confirmNode`；加 `HandoffCard.vue` 与 `builtinCards.ts` 注册；`NodeInspector.vue` 开关改名；i18n 中英文。
7. **MCP 工具**（`internal/mcpserver/tools_workflow.go`）：节点字段 `confirmBeforeNext` → `confirmBeforeHandoff`；描述里讲清交接卡与走向。
8. **测试**：`cards_test.go` / `coverage_*_test.go` / `engine_test.go` 按新语义重写；前端 `HandoffCard.test.ts`、`NodeInspector.test.ts`、`graphAdapter.test.ts`；e2e `workflow.spec.ts` 确认段改成交接卡。
9. **文档**：`docs/spec/features/workflow.md`、`docs/spec/README.md`、`docs/spec/.index.md`、`docs/spec/database.md`、`docs/user-guide/workflow.md`、`docs/user-guide/tasks.md`、`internal/skill/shipped/workflow-authoring/SKILL.md`，再 `go run ./internal/cmd/genshippedskills` 重生成手册副本。

## 13. 风险

- **模型不出卡**：交互式下这会让节点一直停在等你回答（用户得说一句「给我交接卡」）；无人值守催 10 次仍不出就判这一步失败。提示词片段由 `FormatExample` 生成，形状不会漂。
- **多张卡**：聊了几轮会有多张交接卡，旧卡仍可点——点哪张取哪张的内容；先提交的那张生效，`/api/cards/answer` 的 409 兜底同一张卡重复提交。
- **一次命中多条线**：`routes` 数组，全部走通；写错边 id 忽略并告警（不会走错线）。
- **`routes` 泄露给模型以外的人**：边 id 是隐藏值，跟现在的 `workflow-route` 一样只在提示词与卡片 data 里，界面不展示边 id（走向摘要用边显示名）。
- **老数据**：`waiting_approval`、旧 `WorkflowConfirm` 卡、`workflow-route` 块都不再识别；未发布阶段清库即可。

## 14. 验收

- 节点跑完、AI 写了交接卡、节点开关关着 → 卡片显示「已提交」，运行自动往下走，下一步的 `{{prev}}` 是卡里的交接内容（不是整段回复）。
- 节点开关开着 → 卡片显示按钮，运行停在「等你回答」；点「提交到下一步」→ 往下走；不点、在会话里继续聊 → AI 再出一张新卡，旧卡不动、仍可点（点哪张取哪张的内容）。
- 一条节点同时命中两条条件边 → 两条都走通（下游并行）。
- 入口澄清节点聊清楚后出交接卡，不再有 `clarify-done`。
- 无人值守下模型第一轮没写交接卡 → 系统消息催它，写出来才往下走；催到上限仍没有就判这一步失败。
- 交互式下模型没写交接卡 → 节点停在等你回答，不催。
- 全仓 grep `WorkflowConfirm` / `waiting_approval` / `workflow-route` / `clarify-done` / `confirmBeforeNext` 只剩「不再识别」的断言与历史 `docs/plans`。

## 15. 已拍板 / 仍待确认

**已拍板**（用户原话结论）：

- 交接块「一个块同时写内容和走向」（一个块里 `handoff` + `routes`，可多个）。
- 节点开关「交接前问我」**默认关**。
- 「打回」改为「节点回到等你回答，在会话里接着聊」。
- 交接卡是**内联的 `cb-card` 卡片**（不是 `cb-schedule`），只有一个「提交到下一步」按钮；开关关着时显示成已提交。
- 入口澄清统一成交接卡。
- 无人值守没写卡要自动催、设高上限；交互式不催。
- **仍要能一次命中多条线**（`routes` 是数组）。
- 旧交接卡不动、仍可点（点哪张取哪张的内容）。
- 无人值守催卡到上限仍不写 → 判这一步失败。

**仍待确认**：无（实施时若遇代码层面的新岔路再提）。
