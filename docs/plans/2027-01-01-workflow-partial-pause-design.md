# 工作流：「部分暂停」与「已暂停」区分开，并把能做的事对齐

> 日期：2027-01-01
> 状态：**待实施**（等用户点头）
> 原型：`docs/plans/2027-01-01-workflow-partial-pause-demo.html`
> 前置：`2026-12-31-workflow-blocked-state-design.md`（节点只有 待开始/执行中/已暂停/已完成/已跳过）

## 1. 现在哪里别扭

运行状态只有 `pending / running / paused / succeeded / cancelled`。于是两种完全不同的「停着」被挤在同一个词上：

| 现状 | 整条暂停（用户点「暂停」） | 部分暂停（跑着某一步停住了） |
|---|---|---|
| 运行状态 | `paused`，`wait_reason=manual` | `running`（`pausedCount > 0`） |
| 界面状态词 | 「已暂停」 | 「运行中」 |
| 界面提示 | 需要处理：X：已暂停（你点的） | 需要处理：X：超时 / 还没写出交接卡… |
| 会话列表 | 已暂停 · 节点名（原因） | 执行中 · 1 个已暂停（原因） |
| 命令组 | 继续 / 取消运行 | 暂停 / 取消运行 |

两个问题：

1. **用户看不懂**：「运行中」三个字配着「需要处理：评审：超时」，同时又有一格在呼吸；会话列表又写「执行中 · 1 个已暂停」。同一件事三处口径，用户不知道这条运行到底是停着等我、还是我在等它。
2. **能做的事不一样，但现在的差异是「碰巧」不是「设计」**。部分暂停时，等着的那个节点**什么都做不了**：

| 动作 | 整条暂停 | 部分暂停（今天） | 原因 |
|---|---|---|---|
| 回答它的提问 | ✓ | **✗** | `AnswerQuestion` 只认 `IsResumable()`（paused / cancelled）；前端 `workflowWaitingRow` 又要求 `status === 'paused'`，答案落到节点会话里当普通聊天发，引擎一点没动 |
| 提交交接卡 | ✓ | **✗** | `SubmitHandoff` 遇到 `RunRunning` 直接 409「运行还在跑，等它跑完再提交」，卡片却还是可点的 |
| 现在交接 | ✓ | **✗**（按钮直接隐藏） | `canStartHandoff` 要求 `run.status !== 'running'` |
| 单节点继续 | ✓ | **✗** | `ResumeNode` 同样「运行还在跑」 |
| 全部暂停 | — | ✓ | `PauseRun` 会把在跑的也停掉 → 变成整条暂停 |
| 取消运行 | ✓ | ✓ | — |

**根因**：`engine` 是账本的唯一写入者（`run.State` 是它手里那份内存指针，`drive` 协程里改、`persistProgress` 落库）。部分暂停时调度协程**还活着**，所以所有「改账本再续跑」的入口（answer / 交接卡 / 现在交接 / 单节点继续）一律被「运行还在跑」挡住——挡住是对的（直接改库会被引擎覆盖），但**没有给它们一条能进到引擎里的路**。

## 2. 一句话规则

**整条停着 = 「已暂停」（我停的，继续就是把所有没完成的都拉起来）；跑着有一步停住 = 「部分暂停 · 等你处理」（在跑的照跑，停住的那一步现在也能处理）。**

两者不再是同一个词，也不是同一套动作。

## 3. 状态模型

### 3.1 不新增数据库枚举

`workflow_runs.status` 仍只有 `pending / running / paused / succeeded / cancelled`：部分暂停时运行**确实在跑**（有节点在跑、并发额度还在消耗），改枚举会让「是不是在跑」这件事变得要查两次。

新增一个**派生的展示状态**（服务端算一次，前后端共用一份，不在前端各判一次）：

```
run.phase ∈ pending | running | waiting | paused | cancelled | succeeded
```

- `waiting` = `status == running && pausedCount > 0`（**部分暂停 · 等你处理**）
- 其余 = `status` 原值
- 顺手把 `waitReason` 真正下发给前端（今天 `runSummary` 里没有这个字段，`api.ts` 声明了、`WorkflowStageHeader` 判了 `waitReason === 'restart'`，永远不成立——已暂停分不清「你点的」还是「服务重启打断」）

后端在 `runSummary` 加 `phase` 与 `waitReason` 两个字段；`internal/plugin/workflow/types.go` 的 `RunStatus` 加一个纯函数 `Phase(pausedCount int) string`，`routes.go` 的 `toRunSummary` 与 `chat.go` 的 `WorkflowRunBrief` 都调它。

### 3.2 展示口径

| phase | 状态词 | 状态点 | 命令组 | 提示横幅 |
|---|---|---|---|---|
| `running` | 运行中 | 橙色常亮 | 暂停 / 取消运行 | 空 |
| `waiting` | **部分暂停 · 等你处理** | 橙色呼吸 | **全部暂停** / 取消运行 | 需要处理：X：原因。点阶段条那一格进去处理 |
| `paused` | **已暂停** | 橙色呼吸 | 继续 / 取消运行 | 本次运行已手动暂停，点「继续」可继续运行（或「服务重启时被中断」） |
| `cancelled` | 已取消 | 灰 | 继续 | 本次运行已取消，点「继续」可以接着跑 |
| `pending` | 待开始 | 灰 | 取消运行 | 待开始提示 |
| `succeeded` | 已完成 | 绿 | 无 | 空 |

- 会话列表行：`waiting` 写「**部分暂停 · 等你处理**（1 个节点：原因）」并挂节点子行（现有行为，只换词）；`paused` 写「已暂停 · 节点名（原因）」（现有）。
- 阶段条：`waiting` 时高亮正在跑的那一格（不变），停住的那一格保持橙色呼吸。
- 节点视图：`waiting` 时该步有「现在交接」（见 4 节）。
- 概览的进度明细不变（成功 · 跳过 · 已暂停 · 待执行）。
- 文案：「暂停」这颗按钮在 `waiting` 下写「**全部暂停**」（它会把在跑的分支也停掉，说「暂停」会让人以为只停那一步）。

## 4. 能力对齐：部分暂停时，停住的那一步也能处理

### 4.1 目标

`waiting` 下这四个动作和 `paused` 完全一致，不再 409：

- 回答节点提问（提问卡答案 / 输入框里回答）
- 提交交接卡「提交到下一步」
- 现在交接（催它出卡）
- 单节点继续

「整条继续」仍然只在 `paused` / `cancelled` 给：`waiting` 时运行还在跑，没有「整条继续」这回事——要么处理那一步，要么「全部暂停」。

### 4.2 做法：给引擎加一条命令通道（唯一写者的原则不变）

现在引擎是账本的唯一写者，所以外部想改账本只能等它停下来（`engineRegistryHas` 就是那道闸）。**改成让外部把动作送进引擎，由引擎协程自己改账本**：

```go
// engine.go
type runCommand struct {
    kind   cmdKind        // cmdAnswer | cmdSubmitHandoff | cmdStartHandoff | cmdResumeNode
    nodeID string
    // 各自的参数（answer 文本 / 交接卡 content + routes + cardID / execID）
    reply  chan cmdResult // 引擎处理完回一个结果（成功或拒绝原因）
}

// engine 增加 cmds chan runCommand
// drive 的 collectOne / stepIdle 的 select 加一条 case cmd := <-e.cmds:
```

- `runHandle` 里带上 `cmds chan runCommand`；`service.go` 的四个入口先看 `engineRegistryHas`：
  - **没有调度协程**（`paused` / `cancelled` / 重启后）→ 走现有逻辑（今天那套，不动）。
  - **有调度协程**（`waiting`）→ 组一条命令发给引擎，等回复；引擎在 `step` 的 select 里收到后调现有的处理函数（`answerInEngine` / `submitHandoffInEngine` …），改完账本 `persistProgress` 再继续调度。
- 引擎侧的处理就是今天这几个函数里的「改账本」部分，逻辑不重写：
  - **answer**：`appendManual` + `markResume(nodeID, "answer"/"chat")` + `NodeStatuses[nodeID] = pending`；下一拍 `pickReady` 自然会把它挑起来（入边已判定、源已 settled），`decideLaunch` 看到 `state.Resume` 就接回原节点会话发短提示词。
  - **提交交接卡**：`settleSubmittedCard` → `NodeStatuses[nodeID] = succeeded` → `takeEdges` → `persistProgress`（`submitHandoffPaused` 里那一段，直接复用，只是不再自己 `StartRun`，因为循环还在转）。
  - **现在交接**：阻塞地跑一轮 `RunTurn`（在引擎协程里等没问题，别的分支在跑的是另外的协程、结局塞进 `jobs` channel，不会丢；但要注意 `collectOne` 在等命令回复期间不能阻塞其它 job 的收取 → 命令执行放在单独的 goroutine 里，完成后把结果塞回 `jobs` 或 `cmdsReply`）。这一条要仔细：**推荐做法是命令只做「登记」，真正跑轮的事后置**——引擎把 `NodeStatuses[nodeID]` 置成 `running` 并把它丢进 `e.running` 那套执行机制（走 `launch`），这样它和别的分支完全同一套；`StartHandoff` 那轮的提示词就是催卡提示，等于一次「带着 resumeReason=nudge 的 launch」。
  - **单节点继续**：同 answer，只是 `resumeReason` 按暂停原因选（`markResumeForPauseReason`）。
- 命令超时（引擎 5s 内没回）：返回 409「运行状态已变化，请刷新重试」，不静默吞。
- 与 `pause` / `cancel` 的竞争：命令在引擎协程里处理，`ctx.Done()` 在 select 里优先处理——取消/暂停赢了这条命令就回「运行已暂停/取消」，不半途改账本。

### 4.3 前端跟着改的判定

| 位置 | 现在 | 改成 |
|---|---|---|
| `WorkflowRunPanel.waitingAnswerTarget` | `run.status !== 'paused'` → null | `phase === 'waiting' || phase === 'paused'` |
| `ChatPanelContent.workflowWaitingRow` | 同上 | 同上 |
| `ChatPanelContent.sendWorkflowAnswer` | `run.status === 'paused'` 才走 answer | `waiting` / `paused` 都走 answer |
| `WorkflowStageHeader.canStartHandoff` | `run.status !== 'running'` | `viewedStatus === 'paused' && (phase === 'waiting' \|\| paused \|\| cancelled)` |
| `WorkflowStageHeader.showResume` | paused / cancelled | 不变（`waiting` 不给整条继续） |
| `WorkflowStageHeader.showPause` | `status === 'running'` | `running` / `waiting`（`waiting` 下按钮文案「全部暂停」） |
| `WorkflowStageHeader.statusLabel` | `workflow.status.<status>` | `workflow.phase.<phase>`（`waiting` → 「部分暂停 · 等你处理」） |
| `workflowRow.ts` `workflowRowRunState` | `pausedCount>0` → waiting | 不变（行为已对，只换文案） |
| `workflowRow.ts` `workflowRowStatusText` | 「执行中 · N 个已暂停」 | 「部分暂停 · 等你处理（N 个节点：原因）」 |
| `RunStructure` / 阶段条 | 不动 | 不动 |

## 5. 界面原型

见 `docs/plans/2027-01-01-workflow-partial-pause-demo.html`：三种状态的概览页 + 节点页对照（部分暂停 / 已暂停 / 已取消），以及「每个动作在哪三种状态下可不可用」的对照表。

## 6. 实施阶段

| 阶段 | 内容 | 文件 |
|---|---|---|
| P1 | `phase` + `waitReason` 派生与下发；`RunStatus.Phase()` 纯函数 + 测试 | `types.go`、`routes.go`、`service/chat.go`、`model/chat.go` |
| P2 | 引擎命令通道：`runCommand`、`drive`/`collectOne` 的 select、四种命令的引擎侧实现、`runHandle` 带上 channel | `engine.go`、`service.go`、`runner.go` |
| P3 | 四个入口在 `engineRegistryHas` 时走命令、否则走现有路径；超时与竞争处理 | `service.go` |
| P4 | 前端：`phase` 字段、状态词与「全部暂停」按钮、四个动作的判定放宽 | `api.ts`、`WorkflowStageHeader.vue`、`WorkflowRunPanel.vue`、`ChatPanelContent.vue`、`workflowRow.ts`、i18n |
| P5 | 测试：后端 `phase` 各分支、命令通道四种命令 + 并发（pause/cancel 竞争、超时）、前端状态词与动作可见性 | 各 `*_test.go` / `__tests__` |
| P6 | 文档：`docs/spec/features/workflow.md`、`docs/user-guide/workflow.md`、`openapi.yaml`（`runSummary` 加 `phase` / `waitReason`） | — |

## 7. 不做的事

- **不改 `workflow_runs.status` 枚举**（不加 `partial_paused`）。
- **不给 `waiting` 加「整条继续」**：它在跑，没有可「继续」的东西。
- 不改并发的语义（一条暂停、另一条照跑）。
- 不改 `cancelled` 的行为（上一轮刚定：停着能继续、不催你）。

## 8. 待用户拍板

1. 「部分暂停 · 等你处理」这个叫法行不行？（备选：「等待处理」「等你处理」）
2. `waiting` 下的「暂停」按钮改名「全部暂停」，行不行？
3. 单节点继续在 `waiting` 下是否也给入口（今天接口级、界面无按钮）？
