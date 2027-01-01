# 工作流：节点只有 待开始 / 执行中 / 已暂停 / 已完成（无失败、无重跑）

> 日期：2026-12-31
> 现状依据：`2026-12-23-workflow-node-single-session-design.md`、`2026-12-24-workflow-node-session-and-unattended-design.md`
> 状态：**待实施**

## 1. 要解决的问题

现在在节点视图的输入框点「终止」，这一轮 AI 停了，引擎把它记成「失败 · 已取消」，然后拿「失败」去判定出边——没有失败分支，整条运行跟着判失败。之后在输入框里发消息只是和这个专家闲聊，引擎那边一点没动，怎么发都救不回来。

同一个毛病还有一串：AI 没写出交接卡、交接卡写坏、交出的走向一条连线都没命中、专家不存在、进程崩了、超时——全都落成 `failed`，界面一个红字「失败」，调度拿它当决策因素（有失败分支就恢复流程、整体仍算成功；没有就整条失败）。

**根因**：把「用户主动叫停」「AI 没做完」「图或环境有问题」当成三件事，并且让「失败」成为流程走向的决策因素。

**目标（用户口径，定论）**：

- AI 节点没有「执行失败」这回事——它总会有产出。**没交接就是没交接，一律是「已暂停」，等用户处理**：用户点终止、没写卡、卡写坏、走向没命中连线、专家不存在、进程崩、超时，全部一样。
- **已暂停不是终态**：用户在那个节点的会话里随便聊（或点「继续」），它接着做、交出交接卡，流程就从这一步往下走，还是同一条运行。
- **「失败」不再是流程决策因素**：失败分支（`when: failure` / `always`）整块删掉。
- **没有「重跑」**：要重来就新建一次运行。已完成的节点会话锁住，要改只能重新运行。
- 并行分支互不牵连：一条暂停，另一条照跑；只有汇聚节点需要那条分支时才停在那里等。
- 暂停要在会话列表和运行总览里醒目可见（运行可能同时还在执行别的分支）。

## 2. 状态模型

### 2.1 节点状态（`workflow_run_nodes.status`）

| 值 | 界面文案 | 含义 |
|---|---|---|
| `pending` | 待开始 | 还没轮到 |
| `running` | **执行中** | 这一轮 AI 正在干活 |
| `paused` | **已暂停** | 这一步停住了，等你处理。**原因写在 `error` 列**（见 2.3）；恢复后接着跑 |
| `succeeded` | **已完成** | 交出交接卡并被提交，流程已往下走 |
| `skipped` | 已跳过 | 上游走了别的分支，这一支没走 |

- 枚举：`waiting_input` → `paused`；`failed` / `interrupted` 两个值直接删掉，不保留常量、**代码里不做任何兼容归一**。
- 前后端一起改。**旧数据由一次性的启动迁移清洗**（见 7 节），不写读路径兼容分支。
- `NodeStatus.IsSettled` 不含 `paused`（暂停的上游不算结束，下游不能被判跳过）。

### 2.2 运行状态（`workflow_runs.status`）

| 值 | 界面文案 |
|---|---|
| `pending` | 待开始 |
| `running` | 执行中（有节点在跑） |
| `paused` | **已暂停**（附原因，见下） |
| `succeeded` | 已完成 |
| `cancelled` | 已取消 |

`failed` / `interrupted` 直接删掉（不保留常量）。

**并行时运行仍是 `running`**：只要还有节点在执行，运行就是执行中；「暂停」是节点级状态。运行详情额外带 `pausedCount`（停在等你处理的节点数）。

- `run.status = paused` 只在「没有任何节点在执行、但有节点停住」时成立。
- `pausedCount > 0` 时，运行行 / 总览要显示「有 N 个节点已暂停，等你处理」。
- 运行级用 `wait_reason` 区分两种情况：
  - `manual`：用户点了「暂停」（整条运行）——状态条显示「运行已暂停」，给「继续」按钮；
  - `restart`：服务重启打断——「服务重启时这条运行被中断，可以继续往下跑」，同样给「继续」；
  - `node`：某个节点停住等你处理（没写卡 / 卡写坏 / 走向没命中 / 它在问你…）——状态条显示「已暂停 · 等你处理「X」」，引导去那个节点的会话，不给「继续」（要在那个节点里继续）。

**已暂停不是终态**：用户补上交接（在节点里聊到它交出卡并提交 / 点「启动交接」），运行继续跑到 `succeeded`。

### 2.3 暂停原因（`workflow_run_nodes.error`）

**没有「阻塞」这个状态了**：所有停住的情况都是 `paused`，只是原因不同。原因决定两件事：状态条写什么、点「继续」时引擎发哪句话。

| 原因 | 文案 | 点「继续」发什么 |
|---|---|---|
| 用户点终止（单节点暂停） | 已暂停（你点的） | 续跑：请从刚才中断的位置继续执行 |
| 用户点暂停（整条运行） | 已暂停（你点的） | 同上 |
| 服务重启 | 服务重启打断 | 同上 |
| 节点超时 | 超时 | 同上 |
| 进程异常退出 | 进程异常退出 | 同上 |
| 模型提问（ask 卡） | 等你回答 | 催它直接出卡（或你打字回答） |
| 交接卡写好但「交接前问我」开着 | 等你确认交接 | 催它直接出卡 |
| 交互式下没写交接卡 | 还没写出交接卡 | 催卡 |
| 交接卡解析失败 | 交接卡格式不对：<原因> | 催卡（带原因） |
| 交出的走向一条连线都没命中 | 交出的走向没有命中任何连线 | 催卡（把可用边 id 再列一遍） |
| 专家不存在 | 专家不存在：<id>（改图或补专家） | 催卡（大概率仍失败，提示要改图） |

**没有别的分类字段了**：`failure_kind` 列与 `NodeFailureKind`（`business` / `protocol` / `handoff_parse`）**整个删掉**——原因只写 `error` 一列（上面这张表），前端要区分「卡写坏了」看 `error` 的前缀即可，不再另存一份分类。`attempt`（从没被加过，一直恒 0）、`origin`（只给已删的重跑用）两列同样删掉。

### 2.4 暂停的两种范围（单节点 / 整条运行）

共用同一个 `paused` 状态、同一条恢复路径：

| | 单节点暂停 | 整条运行暂停 |
|---|---|---|
| 怎么触发 | 节点会话里点「终止」 | 运行总览状态条上点「暂停」 |
| 影响范围 | 这一个节点的当前轮 | 所有 `running` 的节点 |
| 恢复 | 点该节点的「继续」，或直接发消息 | 点「继续」，引擎给每个 `paused` 节点各发一句「继续」 |

- 恢复动作：在**原来的节点会话**里发一句（续跑短提示词，`markResume(..., "restart")` + `buildResumePrompt`），上下文都在；或者按原因发催卡提示。
- **暂停只把 `running` 的节点改成 `paused`**，已经 `paused` 的节点原样留着（原因不能丢）——不能像现在那样把 `waiting_input` 一并重置成 `pending` 或 `interrupted`（现在 `executeRun` 暂停分支、`resetRunningNodesPending`、`markRunningRunsInterrupted` 会抹掉状态与原因）。
- 原来暂停把节点回 `pending`，分不清「从来没跑过」和「跑到一半被打断」；新增 `paused` 解决这一点。
- 运行级：有节点 `running` → `running`；都没在跑时，有 `paused` → `paused`。
- 运行本来就是暂停、没有节点在跑时再点暂停：只改运行状态与 `wait_reason`，节点状态不变。
- `resumeRunNode` 的条件状态集合要加上 `paused`。
- **运行级也合并**：`paused`（用户暂停）与 `interrupted`（服务重启打断）合并成 `paused` 一个运行状态值，`interrupted` 不再产生；来源用 `wait_reason` 区分（`manual` / `restart` / `node`）。`PauseRun` 写 `manual`，`markRunningRunsInterrupted` 写 `restart`。

### 2.5 「一条线都没命中」为什么会发生、算不算暂停

会。条件：这个节点有带条件提示词的出边、**没有默认边**，而模型交出的交接卡里 `routes` 是空的、或写了不属于本节点的边 id。此时 `evaluateEdges` 返回「「X」没有命中任何出边」。

- 它**属于暂停**：让模型再选一次，提示词里会再把可用边 id 与白话条件列一遍，它就会挑一条。所以它与「没写卡」「卡写坏」同一类（催卡即可恢复），不是死局。
- 顺带补一条图检查：**有带条件提示词的出边却没有默认边**的节点，在「检查」里给一条提示（「这个节点有条件边但没有默认边，模型没命中走向时流程会停下来等你」）——不阻断保存，只是提醒。

## 3. 用户看到的流程（走查）

- **正常跑**：节点出交接卡 → 点「提交到下一步」（或自动提交）→ 已完成 → 下一步开跑。
- **节点里点终止**：这一轮 AI 立刻停 → 节点变「已暂停」（**单节点暂停**）→ 点「继续」或直接发一句「刚才那个不用做了，改成…」→ 它接着干 → 出卡 → 提交 → 流程继续。
- **没写出交接卡 / 写坏了 / 走向没命中**：停在「已暂停」，原因写在状态条与结构视图那一行。交互式下**不自动催**，你聊就行。
- **忘了发卡**：节点会话**顶部状态条**上有「**启动交接**」按钮。点了引擎在这条会话里发一句催卡提示跑一轮；没写出来就把原因显示出来，可以再点。
- **并行**：一条暂停、另一条照跑照记录；汇聚节点停在那里等，补上交接后自动接着跑。
- **已完成之后**：这条节点会话的输入框锁住，发消息被拒（提示「这一步已经交接，要改请重新运行」）。没有「重跑」入口，也没有「重新生成交接卡」按钮。
- **要重来**：新建一次运行（新运行、新会话、新记录，老运行留作历史）。
- **取消运行 / 暂停**：仍在顶部状态条。暂停（整条运行）把正在执行的节点变「已暂停」（已暂停的节点不动），点「继续」给每个已暂停的节点发一句「继续」；取消运行是唯一的「整条不要了」。

## 4. 接口改动

| 动作 | 变更 |
|---|---|
| `POST /api/workflow-runs/{id}/nodes/{nodeId}/stop` | **新增**。节点视图的终止按钮改调它：**单节点暂停**——中断这条节点会话当前轮，引擎把这次收尾记成「已暂停 · 你点的」 |
| `POST /api/workflow-runs/{id}/nodes/{nodeId}/resume` | **新增**。单节点暂停后点「继续」：按原因发续跑 / 催卡那一句 |
| `POST /api/workflow-runs/{id}/nodes/{nodeId}/handoff` | **新增**。「启动交接」按钮：固定发催卡提示跑一轮，出卡就走边，没出卡留在已暂停并写原因 |
| `POST /api/workflow-runs/{id}/nodes/{nodeId}/chat` | 加校验：这一步已完成就 409（「这一步已经交接，要改请重新运行」） |
| `POST /api/workflow-runs/{id}/nodes/{nodeId}/handoff-retry` | **删** |
| `POST /api/workflow-runs/{id}/answer` | 保留（回答提问走这条） |

同步 `internal/api/openapi.yaml`（路径与操作计数有守卫，实测更新）。

运行详情（`GET /api/workflow-runs/{id}`）响应加 `pausedCount` 字段。

## 5. 后端改动（`internal/plugin/workflow/`）

### 5.1 `runner.go` —— 非成功结局统一成 `paused`，原因写 `error`

- `res.CancelReason`、超时、进程异常、专家不存在、会话建不起来、会话正忙、写不出卡、卡解析失败 → 一律 `NodeStatus: NodePaused`，`Error` 留 2.3 的原因；`failure_kind` 整块删掉（见 2.3）。
- 无人值守的 `nudgeHandoff` 到顶仍无卡 → 也留「已暂停」，由现有的定时运行等待超时（`wait_timeout.go`）兜底收尾。
- 原因常量集中一处：`reasonStoppedByUser`、`reasonTimeout`、`reasonProcessExit`、`reasonRestart`、`reasonAsked`、`reasonHandoffConfirm`、`reasonNoHandoff`、`reasonHandoffParse`、`reasonNoEdge`、`reasonNoAgent`。
- 续跑时按原因选提示词：被打断的那几种发续跑短提示词；没卡 / 卡坏 / 没命中走向发催卡提示（`handoffNudgeText` / `handoffRepairNudgeText`，与「启动交接」同一份）。

### 5.2 `engine.go` —— 只在已完成时判出边；等待不再停住调度

- `finishNode`：只在「已完成」时判出边。`evaluateEdges` 没命中任何边 → 回 `paused` + 写原因（删掉 `markNoEdgeHit` 里「改判失败」那条）。
- `tryEnd`：删掉 `failureBranchTaken` 与「有节点失败且没有失败分支」；判据：全部节点 ∈ {succeeded, skipped} → `RunSucceeded`；有 `paused` → `RunPaused`（`wait_reason = node`）；其余 `unsettled` 返回 false。
- `markSkippable` / `shouldSkip`：`paused` 的上游不算「已结束」，下游不能被判跳过。
- `step` / `commit`：**节点进暂停不再让调度停**。还有就绪节点就继续启动，有在跑的继续等它收尾；只有「无就绪、无在跑、还有 paused」时才返回 `RunPaused`。`drainRunning` 只留给暂停 / 取消。
- `launch` / `decideLaunch`：删掉 `rerun` 与 `handoff-repair` 两种 resume 原因和 `fatalResume`；`RunState.Rerun` / `RerunWave` / `rerunNote` 整块删。
- `takeEdge` 不变（回边循环保留，那是图结构不是用户操作）。
- 运行详情投影加 `pausedCount`（数 `state.NodeStatuses` 里 `paused` 的个数）。

### 5.3 `cards.go`

`enterAskCard` 与 `enterHandoffWait` 合成一个 `enterPaused(run, state, n, row, reason)`：写 `NodePaused`、`error = reason`、`enterWait`。

### 5.4 `service.go`

- 新增 `StopNode(runID, nodeID, execID)`：**单节点暂停**——先记「这一步是用户叫停的」标记，再取消那条节点会话，等收尾；引擎据标记回「已暂停 · 你点的」。
- 新增 `ResumeNode(runID, nodeID, execID)`：**单节点继续**——按该节点 `error` 的原因选续跑或催卡那一句，跑在原会话上。
- 新增 `StartHandoff(runID, nodeID, execID)`：固定发催卡提示跑一轮；出卡走边，没出卡留已暂停并写原因。
- `ChatWithNode` 加「已完成就拒绝」。
- 删 `RetryHandoff`；`SubmitHandoff` 删 rerun 分支（`submitHandoffRerun`、`waitingNodeID` 等随之清理）。
- `ResumeRun` 只保留暂停 / 中断后的恢复。
- 暂停 / 重启：`running` 节点 → `paused`（不再回 `pending`，重启也不再标 `interrupted`），已 `paused` 的节点不动；`resetRunningNodesPending` 只重置 `running`；`markRunningRunsInterrupted` 的节点更新只改 `running`；运行标 `paused` 并写 `wait_reason`（手动 `manual` / 重启 `restart`）。
- 继续：`paused` 节点回 `running` 并 `markResume(..., "restart")`；`resumeRunNode` 的可续状态集合加 `paused`；`ResumeRun` 的「回 pending」循环要把 `paused` 算进来；`interrupted` 相关的源状态集合全部换成 `paused`。
- `PauseRun` 写 `wait_reason = manual`；`markRunningRunsInterrupted` 写 `restart`。

### 5.5 `types.go` / `graph.go`

- 边的 `when` 字段整个删掉（`Edge.When` 与 `WhenSuccess` / `WhenFailure` / `WhenAlways` 常量删掉；`edgeMatches` 只判 `Condition`；`graph.go` 的 `when` 校验删掉）；`edgeKeys` 去掉 `"when"`。
- `maxRetries` / `retryDelaySec` 从 `nodeKeys` 删掉（不再解码、保存不写）；`retiredNodeKeys` 整块删掉——库里已由启动迁移洗净（见 7 节）。二者目前只有校验、没有实现。
- `NodeWaitingInput` → `NodePaused`（值 `paused`）；`RunWaitingInput` → `RunPaused`（值 `paused`）。
- `NodeFailed` / `NodeInterrupted` / `RunFailed` / `RunInterrupted` 常量直接删掉（不保留占位）。
- `store.go` 的 `markRunningRunsInterrupted` 改写：运行与节点都标 `paused`（运行写 `wait_reason = restart`），只改 `running` 的节点；相关 `IN ('pending','running','waiting_input','interrupted','paused')` 状态集合同步改成新枚举。
- 图检查补一条：有带条件提示词的出边但没有默认边的节点，`check` 给提示（不阻断保存）。

### 5.6 `routes.go`

加 `nodes/{nodeId}/stop`、`nodes/{nodeId}/resume`、`nodes/{nodeId}/handoff` 三条；删 `nodes/{nodeId}/handoff-retry`。

## 6. 前端改动（`web/src/`）

### 6.1 节点视图

- `WorkflowStageHeader.vue`（节点会话顶部状态条）：加「**启动交接**」按钮。只在当前查看的这次执行是 `paused`、且没在跑时显示；点了禁用防连点；原因显示在按钮旁。
- `WorkflowStageHeader.vue` 的状态条下面那行 `hint`：进节点后必须写清**为什么暂停**——直接显示该次执行的 `error`（琥珀色），不再只写一句固定的「等你回答」。
- `ChatPanelContent.vue`：节点视图的终止按钮改调 `/nodes/{nodeId}/stop`（单节点暂停）；「已暂停」的节点给「继续」按钮（调 `/nodes/{nodeId}/resume`），输入框仍可发消息；已完成的节点输入框禁用并显示提示。

### 6.2 暂停可见

- **原因要一路带出来**：节点记录本来就带 `error`（2.3 的原因），运行详情已有；**会话列表的节点摘要要补上 `error`**（`model.WorkflowRunNodeBrief` 加 `error` 字段，`GetWorkflowRunBriefsForSessions` 的 SQL 把 `error` 一起查出来）。三处都直接显示这个字段，不在前端各拼一份文案。
- **会话列表行**（`SessionRow.vue` + `utils/workflowRow.ts`）：
  - 状态文字「执行中 · 1 个已暂停（还没写出交接卡）」——带原因，多个时取第一个 + 「等 N 个」；
  - 行底光带：只要有节点暂停就画琥珀呼吸条（优先级高于扫光）；
  - `workflowRowRunState` / `activeWorkflowNodes` 现在只看 `run.status`，改成同时看 `run.pausedCount`；
  - 节点子行：暂停节点照样列出，文案「已暂停 · 还没写出交接卡」（`status` 词 + 节点 `error` 的原因），排在执行中的前面；点它直接进那个节点会话。
- **运行总览顶部状态条**（`WorkflowRunPanel.vue`）：琥珀色说明条**要写清原因**——「已暂停 · 等你处理「起草」：还没写出交接卡」；多个节点逐个列「起草：没写出交接卡；评审：超时」；节点名可点跳节点会话；状态文字「执行中」旁加琥珀点 / 数字；`wait_reason = manual` 写「你暂停了这次运行」、`restart` 写「服务重启打断了这次运行」、`node` 写上面那种带节点名 + 原因的。
- **结构视图**（`RunStructure.vue`）：暂停那一行用现有 `.wf-waiting-surface` 琥珀呼吸动效，状态文字「已暂停」，右侧加「**去处理**」按钮（跳节点会话）；行内 `error` 就是原因，**不折叠**（除非过长）——别让「为什么暂停」藏进折叠里。
- **坑**：会话列表靠 `store.state.sessionListVersion++` 重拉，现在只在 `run.status` 变化时 bump（`WorkflowRunPanel.vue:270` 附近）。改完后运行一直是 `running`、只有节点状态在变，watcher 不触发，列表上的「1 个已暂停」不会出现。要改成同时 watch `pausedCount`（或节点状态签名）。

### 6.3 删掉的入口

- `EdgeInspector.vue`：删「什么时候走」下拉（`when` 三种选项）。
- `RunStructure.vue`：删「重新生成交接卡」按钮及事件链；删「从「X」重新往下跑」的 rerun 时间线链路。
- `NodeInspector.vue`：删「失败重试 / 重试间隔」两个输入框。
- `api.ts`：加 `stopNode` / `resumeNode` / `startHandoff`，删 `retryHandoff`；`runStatusKey` 把 `paused` 映射到 `paused`，老值 `waiting_input` / `failed` / `interrupted` 兜底也映射到 `paused`；`runStatusTone` 里 `paused` 用 `waiting` 档（琥珀，不是 `bad` 红）。
- i18n（`zh.ts` / `en.ts`）：`waitingInput` / `failed` / `interrupted` 合并成 `paused: '已暂停'`；`waitingInput*` / `stageWaitingHint` 按「已暂停 · 等你处理」重写；删 `retryHandoff`、`linkRerun`、`whenFailure`、`whenAlways` 等不再用的键。

### 6.4 CSS 选择器

`WorkflowStageHeader.vue`、`RunStructure.vue`、`WorkflowNode.vue`、`SessionRow.vue` 里 `data-status='waiting_input'` 与 `.is-waiting` 的选择器 / 类名跟着枚举改名（`paused` / `.is-paused`）。

## 7. 数据兼容：只做一次启动迁移，代码里零兼容

**原则（用户口径，定论）：代码层不做向后兼容，老数据在升级时一次清洗干净。**

1. **新增一条启动数据迁移**（`internal/db/`，按现有 `dataMigrations` 登记表的做法：写 `MigrateWorkflowGraphCleanup()`，在 `internal/db/data_migrations.go` 的 `dataMigrations` 里加一行 `{migWorkflowGraphCleanup, MigrateWorkflowGraphCleanup}`，并补测试）：一次把老数据洗干净，幂等、探针驱动（洗完之后再跑一遍是空操作）：
   - `workflows.graph_json` 与 `workflow_runs.snapshot_json` 里每个节点对象**删掉退休键**：`scriptLanguage`、`script`、`clarify`、`confirm`、`confirmBeforeNext`、`maxRetries`、`retryDelaySec`；每条边对象**删掉 `when`**（新模型里没有这个字段了）。JSON 解析后逐项删除再写回，不认识的键原样留着不报错。
   - `workflow_runs.status` / `workflow_run_nodes.status` 里的旧值归一：`waiting_input` / `failed` / `interrupted` → `paused`；`workflow_run_nodes.failure_kind` / `attempt` / `origin` 三列的值清空（列本身由现有 `retiredColumns` 机制 drop，见 `internal/db/schema_init.go` 的 `retiredColumns`）。
   - `state_json` 里的 `rerun` / `rerunWave` / `rerunNote` / `askCounts` 键删掉。
2. **代码里不做任何兼容**：
   - `retiredNodeKeys` 整块删掉（不再需要「解码忽略老键」）——迁移保证库里没有这些键了。
   - `edgeKeys` 去掉 `"when"`（严格解码：老键残留会报错，说明迁移没跑）。
   - 不写 `normalizeRunStatus` / `normalizeNodeStatus` 读路径归一；不写 `if status == "waiting_input"` 这类兜底。
   - 严格解码照旧：库里有多余键直接报错（这样迁移漏了能立刻发现，而不是静默吞掉）。
3. **DDL**：`workflow_run_nodes` 删 `failure_kind`、`attempt`、`origin` 三列（`internal/dbschema/schema.go`）；老库里残留的列由现有 `retiredColumns` 机制 drop（在那张表里加三行）。
4. `internal/db/schema_init.go` 里当年给老库补 `failure_kind` 列的那段 `ALTER TABLE` 迁移（约 1550 行）删掉。

## 8. 清理清单（能删就删，不留「保留但不再产生」的残骸）

这次不是「加个新状态」，是把旧模型整块换掉。以下一律**删除**，不要留常量占位、不要留分支、不要留注释说「以后可能用」：

**后端 `internal/plugin/workflow/`**

| 删什么 | 位置 |
|---|---|
| `NodeFailed` / `NodeInterrupted` / `RunFailed` / `RunInterrupted` 常量 | `types.go` |
| `NodeFailureKind` 类型 + `FailureKindBusiness` / `FailureKindProtocol` / `FailureKindHandoffParse` | `types.go` |
| `RunNode.FailureKind`、`writeBackNode` 的 `failureKind` 参数、`markRunningNodesFailed` 里的 `failure_kind` 写入 | `store.go` |
| `RunNode.Attempt`（从没被 +1，恒 0）、`nodeStart.Attempt`、`startNodeRow` 里的 `attempt`、前端 `row.attempt` 显示 | `store.go`、`engine.go`、`RunStructure.vue`、`api.ts`、`nodeChat.ts` |
| `RunNode.Origin` + `nodeOriginRerun` + `submitHandoffRerun` 里写 origin 的那行 | `store.go`、`service.go` |
| `RunState.Rerun` / `RerunWave` / `rerunNote` / `resumeReason` 的 `rerun` / `handoff_repair` | `store.go`、`engine.go`、`service.go` |
| `SubmitHandoff` 的 rerun 分支：`submitHandoffRerun`、`waitingNodeID` 的 rerun 用法、`rerunNote`、`rerunReady` / `RerunWave` 相关就绪判定 | `service.go`、`engine.go` |
| `RetryHandoff` + 路由 `handoff-retry` + `handoffRepairMissingOutcome` + `nodeStart.HandoffRepair` + `resumeReasonHandoffRepair` + `fatalResume` | `service.go`、`routes.go`、`runner.go`、`engine.go` |
| `failureBranchTaken`、`tryEnd` 里两处「失败且没有可走失败分支」、`markNoEdgeHit` 里把节点改判失败的那段 | `engine.go` |
| `RunState.AskCounts`（只写不读，只有测试在读） | `store.go`、`cards.go`、`clarify_test.go` |
| `reasonCancelled` 常量、`failOpenNodesInState` / `markRunningNodesFailed` / `stateWithOpenNodesFailed` → 收尾一律落 `paused`（改名 `closeOpenNodes` / `markRunningNodesPaused`） | `store.go`、`service.go`、`wait_timeout.go` |
| `NodeStatus` 的 `stale`（后端已无定义，前端还有分支） | 前端一并删 |
| `edgeMatches` 的 `When` 分支、`WhenFailure` / `WhenAlways` 常量、`validateEdgeShape` 的 `when` 校验 | `graph.go`、`types.go` |
| `MaxRetriesLimit` / `DefaultMaxRetries` / `DefaultRetryDelaySec` | `types.go`、`graph.go` |
| `markRunningRunsInterrupted` 的名字与注释（改成 `markRunningRunsPaused`） | `store.go`、`service.go` |
| `NodeWaitingInput` / `RunWaitingInput` | `types.go` 及全部引用 |
| `retiredNodeKeys` 整块（含 `rejectUnknownKeys` 里放行它的那一段） | `types.go` |
| `edgeKeys` 里的 `"when"` | `types.go` |
| `internal/db/schema_init.go` 给老库补 `failure_kind` 列的 `ALTER TABLE` 迁移 | `internal/db/schema_init.go` |

**前端 `web/src/`**

| 删什么 | 位置 |
|---|---|
| `EdgeInspector` 的「什么时候走」下拉、`whenFailure` / `whenAlways` / `edge.when` 键 | `EdgeInspector.vue`、`zh.ts`、`en.ts`、`graphAdapter.ts` |
| `NodeInspector` 的「失败重试 / 重试间隔」两个输入框、`maxRetries` / `retryDelaySec` 字段 | `NodeInspector.vue`、`api.ts`、`graphAdapter.ts`、i18n |
| 「重新生成交接卡」按钮、`retryHandoff` / `onRetryHandoff` / `retry-handoff` 事件、`api.ts` 的 `retryHandoff`、三条 i18n 键 | `RunStructure.vue`、`WorkflowRunPanel.vue`、`api.ts`、i18n |
| rerun 时间线：`TimelineLinkKind` 的 `'rerun'`、`linkRerun` 键、`RunStructure` 的 `link.kind === 'rerun'` 分支、`api.ts` 的 `origin` 字段 | `runTimeline.ts`、`RunStructure.vue`、`api.ts` |
| `'reject'` 链路类型与 `linkReject` 键（打回已删） | `runTimeline.ts`、`RunStructure.vue`、i18n |
| `stale` 状态类型 / `runStatusKey` 分支 / 文案 / CSS | `api.ts`、`RunStructure.vue`、i18n |
| `waiting_input` / `failed` / `interrupted` 的类型、`runStatusKey` 分支、文案、CSS 选择器 | `api.ts`、各组件、i18n |
| `failureKind` 字段与 `row.failureKind === 'handoff_parse'` 判定（改用 `error` 前缀或直接按 `paused` 折叠） | `RunStructure.vue`、`api.ts` |
| `attempt` 显示与字段 | `RunStructure.vue`、`api.ts`、`nodeChat.ts` |

**文档与生成物**：`docs/spec/features/workflow.md` 的「从节点重跑」整条、「失败分支」、`when` 三值、`waiting_input`、`attempt` / `origin` / `failure_kind` 列说明；`docs/spec/database.md` 的三列与状态枚举；`internal/skill/shipped/workflow-authoring/SKILL.md` 的 `when` / `maxRetries` / 重跑段落（改完 `genshippedskills` 重生成）；`docs/user-guide/workflow.md` 的「失败重试」与「跑完之后回某一步改」两段；`docs/spec/features/scheduled-tasks.md` 的状态名。

**收尾检查**（必须 0 命中——迁移文件里清洗用的字面量除外）：`grep -rn "waiting_input\|failure_kind\|FailureKind\|NodeFailed\|RunFailed\|NodeInterrupted\|RunInterrupted\|maxRetries\|retryDelaySec\|RetryHandoff\|handoff-retry\|retryHandoff\|RerunWave\|rerunNote\|nodeOriginRerun\|linkRerun\|linkReject\|whenFailure\|whenAlways\|failureBranchTaken\|HandoffRepair\|AskCounts\|reasonCancelled\|\.Attempt\b" internal/plugin/workflow internal/handler internal/mcpserver web/src docs/spec docs/user-guide | grep -v _test | grep -v __tests__`

## 9. 文档与生成物

- `docs/spec/features/workflow.md`：状态表、边判定、失败分支、重跑相关章节重写。
- `docs/user-guide/workflow.md`：终止 / 启动交接 / 已完成锁会话 / 暂停的口径。
- `docs/spec/database.md`：`workflow_runs.status` / `workflow_run_nodes.status` 的取值清单改成新枚举，`wait_reason` 补 `manual` / `restart` / `node`。
- `docs/spec/features/scheduled-tasks.md` 里引用工作流状态与 `waiting_input` 的段落。
- `internal/skill/shipped/workflow-authoring/SKILL.md`：删 `when` 三值说明、删 `maxRetries`、删「从节点重跑」，然后 `go run ./internal/cmd/genshippedskills` 重生成。
- 自管技能（`.clawbench/skills/`）：`workflow-prompt-session-model`、`workflow-run-live-status`、`frontend-ui-change` 等凡写到 `waiting_input` / 失败分支 / 重跑的段落同步改。
- `internal/mcpserver/tools_workflow.go` 的 schema 注释同步。
- 全仓 grep 一次 `waiting_input` / 失败重试 / `whenFailure`，别漏。

## 10. 测试

**改写（按新语义）**：`engine_test.go` 里「a 失败 ⇒ 运行失败」「失败分支跑完算成功」、`scheduler_test.go` 并行失败用例、`coverage_*_test.go` 里 `tryEnd` / `failureBranchTaken` 相关、`handoff_parse_test.go` 的 `RetryHandoff` 用例。

**新增**：

- 暂停（没写卡）→ 会话里聊一轮 → 交出卡 → 提交 → 下一步开跑（同一运行）。
- 并行：一条暂停、另一条跑完并记录，汇聚节点停着等；补上交接后汇聚节点接着跑。
- 点终止 → 节点 `paused`、原因「已暂停（你点的）」、其它分支不受影响。
- 单节点暂停后点继续 → 在原会话里发一句「继续」接着跑，最终能交接完成。
- 点继续时按原因选提示词：被打断 → 续跑那句；没写卡 / 卡坏 / 走向没命中 → 催卡那句。
- 启动交接：无卡 → 留原因；有卡 → 走边。
- 已完成后 `ChatWithNode` 返回 409。
- `evaluateEdges` 不再看 `when`；老 `when: failure` 的图能正常读。
- `pausedCount` 投影正确（并行一条暂停一条在跑时，运行是 `running` 且 `pausedCount=1`）。
- 整条运行暂停：一条分支执行中、一条暂停时点暂停 → 执行中的节点变 `paused`、已暂停节点原样不动；点继续 → 只恢复 `paused` 节点。
- 服务重启后，原本 `running` 的节点变 `paused`、原本 `paused` 的节点原因不丢；运行标 `paused` + `wait_reason = restart`。
- 图检查：有条件边但没有默认边的节点给提示。

**前端**：`EdgeInspector.test.ts` 删 when 选项断言；`RunStructure.test.ts` 删重跑相关；新增状态条「启动交接」按钮测试、已完成输入框禁用测试、会话行「N 个已暂停」与子行文案测试。

## 11. 验证

- 后端：`go test ./internal/plugin/workflow/ ./internal/mcpserver/ ./internal/archguard/`、`go vet`、`go build ./...`。
- 前端：`npx vue-tsc`、工作流组件 Vitest、`npm run build`。
- 生效需 `./build.sh --restart`——**到那一步先问用户**，不擅自重启。
- 端到端（独立实例）：终止 → 聊 → 交接 → 继续；并行一条暂停另一条照跑；启动交接按钮；已完成锁会话；会话列表与总览的暂停提示。

## 12. 决策表

| # | 决策 | 说明 |
|---|---|---|
| 1 | 节点只有已完成 / 已暂停两种结局，没有失败 | 任何没交接的原因一律暂停，等人处理 |
| 2 | 失败不再是决策因素 | 删 `when: failure/always`、删 `failureBranchTaken` |
| 3 | 已暂停不是终态 | 聊到交出交接卡，同一运行接着往下走 |
| 4 | 并行互不牵连 | 一条暂停，另一条照跑；汇聚节点自然等 |
| 5 | 运行并行时仍是执行中 | 运行加 `pausedCount`；仅无在跑且有暂停时 `status = paused` |
| 6 | 状态条加「启动交接」 | 催卡一轮；原因就地显示，可再点 |
| 7 | 已完成锁会话 | 要改只能重新运行 |
| 8 | 删「重跑」与「重新生成交接卡」 | 重跑语义诡异不可预测；重新生成卡被启动交接覆盖 |
| 9 | 删 `maxRetries` / `retryDelaySec` | 未实现，新模型下无意义 |
| 10 | 枚举改名 `waiting_input` → `paused` | 前后端一起改；旧数据由 7 节那次启动迁移清洗 |
| 11 | 暂停与中断合一 | 节点与运行都只有 `paused`，用 `wait_reason`（`manual` / `restart` / `node`）区分文案 |
| 12 | 暂停有两种范围，共用 `paused` | 单节点暂停（节点里点终止）与整条运行暂停（状态条点暂停）同一个状态、同一条恢复路径 |
| 13 | 「一条线都没命中」也算暂停 | 让模型再选一次就能恢复；图检查另给一条提示（有条件边无默认边） |
| 14 | 能删的代码整块删，不留占位常量 | 不留「保留但不再产生」；`failure_kind` / `attempt` / `origin` 列一并删（见 8 节清理清单） |
| 15 | 代码层零兼容，老数据靠一次启动迁移洗 | 新增 `MigrateWorkflowGraphCleanup` 清洗 `graph_json` / `snapshot_json` 的退休键与旧状态值；`retiredNodeKeys` 删、`edgeKeys` 去 `when`、不写读路径归一 |
