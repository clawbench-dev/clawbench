# 实施计划：工作流状态模型重做（待开始 / 执行中 / 已暂停 / 已完成，无失败、无重跑）

> 对应设计：`docs/plans/2026-12-31-workflow-blocked-state-design.md`
> 状态：**待实施**
> 原则：后端枚举与调度语义先立住（P1–P3），前端与文案跟着枚举改（P4–P6），文档与技能最后对齐（P7）。每阶段单独可编译、可测。

## 0. 总览

| 阶段 | 内容 | 主要文件 |
|---|---|---|
| P1 | 枚举改名 + 类型/解码层 | `types.go`、`graph.go`、`store.go` |
| P2 | 引擎调度：暂停不是失败、等待不停调度 | `engine.go`、`runner.go`、`cards.go` |
| P3 | 服务层：新接口、删重跑、暂停/继续合一 | `service.go`、`routes.go`、`openapi.yaml` |
| P4 | 前端：枚举与状态文案 | `api.ts`、i18n、CSS 选择器 |
| P5 | 前端：启动交接按钮、暂停可见、锁会话、删入口 | `WorkflowStageHeader.vue`、`WorkflowRunPanel.vue`、`RunStructure.vue`、`SessionRow.vue`、`workflowRow.ts`、`ChatPanelContent.vue`、`EdgeInspector.vue`、`NodeInspector.vue` |
| P6 | 测试改写与新增（后端 + 前端） | 各 `*_test.go`、`__tests__/` |
| P7 | 文档、技能、生成物、端到端验证 | `docs/spec/*`、`docs/user-guide/*`、`internal/skill/shipped/*`、`.clawbench/skills/*` |

---

## P1 枚举改名 + 类型/解码层

**目标**：节点与运行的状态枚举收敛为 `pending` / `running` / `paused` / `succeeded`（节点另有 `skipped`）；`waiting_input` → `paused`，`failed` / `interrupted` 直接删掉；删掉没有用的列与分类字段。**不留占位常量、代码层零兼容**——老数据由 P1 里新增的启动迁移一次洗净。

1. `internal/plugin/workflow/types.go`
   - `NodeWaitingInput = "waiting_input"` → `NodePaused = "paused"`；`RunWaitingInput` → `RunPaused`（运行本来就有 `RunPaused`，合并成一个）。
   - `NodeFailed` / `NodeInterrupted` / `RunFailed` / `RunInterrupted` 常量直接删掉（不保留占位）。
   - `NodeFailureKind` 类型 + `FailureKindBusiness` / `FailureKindProtocol` / `FailureKindHandoffParse` 整块删（原因只写 `error`）。
   - `NodeStatus.IsSettled` / `IsFinished` 确认不含 `paused`。
   - `NodeStatus.CanWriteBack` 确认含 `running` / `paused`。
   - `nodeKeys`：删掉 `maxRetries`、`retryDelaySec`（不再解码、保存不写）；`retiredNodeKeys` 整块删掉（`rejectUnknownKeys` 里放行它的那段也删）——迁移保证库里没有这些键。
   - `edgeKeys`：去掉 `"when"`（严格解码，老键残留会报错 = 迁移没跑）。
   - `MaxRetriesLimit` / `DefaultMaxRetries` / `DefaultRetryDelaySec` 删掉。
2. `internal/plugin/workflow/graph.go`
   - `validateEdgeShape` 的 `when` 校验整段删掉（字段没了）；`Edge.When` 字段与 `WhenSuccess` / `WhenFailure` / `WhenAlways` 常量删掉。
   - `edgeMatches` 只判 `Condition`（`When` 分支删掉）。
   - 删 `MaxRetriesLimit` / `DefaultMaxRetries` / `DefaultRetryDelaySec` 的校验分支。
   - 图检查补一条：有带条件提示词的出边但没有默认边的节点给提示（不阻断保存）。
3. `internal/plugin/workflow/store.go`
   - `markRunningRunsInterrupted` 改名 `markRunningRunsPaused`：运行 → `paused`（写 `wait_reason = restart`）；节点只把 `running` 改成 `paused`（删掉现存的 `waiting_input` 分支）；账本 `NodeStatuses` 同步 `running → paused`。
   - `resumeRunNode` 的 `status IN (...)` 加 `paused`、去掉 `waiting_input`。
   - `resetRunningNodesPending` 只重置 `running` → `pending`（确认不碰 `paused`）。
   - 所有 `IN ('pending','running','waiting_input','interrupted','paused')` 状态集合改成新枚举（grep 4 处：`store.go:583`、`:1020`、`:1041` 与 `service.go` 里的 `setRunStatusIf` 调用）。
   - 删 `RunNode.FailureKind`、`writeBackNode` 的 `failureKind` 参数、`markRunningNodesFailed` 的 `failure_kind` 写入、`RunNode.Attempt`、`RunNode.Origin` + `nodeOriginRerun`；`RunState.AskCounts` 删。
   - **不做老值归一**（不写 `normalizeRunStatus` / `normalizeNodeStatus`）；老值由下面的启动迁移洗净。
4. `internal/plugin/workflow/hooks.go`：`NodeStatus(status).IsFinished() || NodeStatus(status) == NodeInterrupted` 改成 `paused` 判定。
5. **新增启动数据迁移**（代码层零兼容的配套，只跑一次）：`internal/db/workflow_graph_cleanup_migrate.go` 写 `MigrateWorkflowGraphCleanup() bool`，在 `internal/db/data_migrations.go` 的 `dataMigrations` 里登记 `{migWorkflowGraphCleanup, MigrateWorkflowGraphCleanup}`：
   - `workflows.graph_json` 与 `workflow_runs.snapshot_json`：逐节点删 `scriptLanguage` / `script` / `clarify` / `confirm` / `confirmBeforeNext` / `maxRetries` / `retryDelaySec`，逐边删 `when`；JSON 解析失败的行跳过并 `slog.Warn`，幂等（再跑一遍是空操作）。
   - `workflow_runs.status`、`workflow_run_nodes.status`：`waiting_input` / `failed` / `interrupted` → `paused`。
   - `state_json`：删 `rerun` / `rerunWave` / `rerunNote` / `askCounts` 键。
   - 补测试（`internal/db/workflow_graph_cleanup_migrate_test.go`）：造一份带老键的图与老状态行 → 跑迁移 → 键没了、状态变成 `paused`、再跑一次结果不变。
6. `internal/dbschema/schema.go`：`workflow_run_nodes` DDL 删 `failure_kind`、`attempt`、`origin` 三列；`internal/db/schema_init.go` 的 `retiredColumns` 加这三列（老库自动 drop）；删掉 `schema_init.go` 里当年给老库补 `failure_kind` 列的那段 `ALTER TABLE` 迁移。

**验证**：`go build ./internal/plugin/workflow/`；`go test ./internal/plugin/workflow/ -run 'TestGraphParse|TestNormalize'`。

---

## P2 引擎调度：暂停不是失败、等待不停调度

**目标**：任何没交接的结局 → `paused` + 原因；不再判出边、不再整条失败；暂停不阻塞调度。

1. `internal/plugin/workflow/runner.go`
   - `runAgentNode` 的非成功结局全部 → `nodeOutcome{Status: NodePaused, Error: <2.3 文案>, FailureKind: 原分类}`：`res.CancelReason`、超时、`!res.ReceivedTerminal` / `AbnormalReason`、专家不存在、会话建不起来、会话正忙、写不出卡、卡解析失败。
   - `retryAfterAskDisallowed` / `outcomeFromMessage` / `handoffParseFailedOutcome` / `handoffRepairMissingOutcome` / `nudgeHandoff` 的结局同步改 `NodePaused`。
   - 新增原因常量（集中一处，供 runner / service / 前端文案对照）：
     `reasonStoppedByUser = "已暂停（你点的）"`、`reasonTimeout = "超时"`、`reasonProcessExit = "进程异常退出"`、`reasonRestart = "服务重启打断"`、`reasonAsked = "等你回答"`、`reasonHandoffConfirm = "等你确认交接"`、`reasonNoHandoff = "还没写出交接卡"`、`reasonHandoffParse = "交接卡格式不对"`、`reasonNoEdge = "交出的走向没有命中任何连线"`、`reasonNoAgent = "专家不存在"`。
   - 续跑时按原因选提示词：`reasonStoppedByUser` / `reasonTimeout` / `reasonProcessExit` / `reasonRestart` → 续跑短提示词（现有 `buildResumePrompt`）；`reasonNoHandoff` / `reasonHandoffParse` / `reasonNoEdge` / `reasonAsked` / `reasonHandoffConfirm` → 催卡提示（`handoffNudgeText` / `handoffRepairNudgeText`）。
   - 删 `HandoffRepair` 相关分支与 `resumeReasonHandoffRepair`。
2. `internal/plugin/workflow/cards.go`
   - `enterAskCard` + `enterHandoffWait` → 一个 `enterPaused(run, state, n, row, reason)`：写 `NodePaused`、`error = reason`、`enterWait`。
3. `internal/plugin/workflow/engine.go`
   - `finishNode`：`out.Status == NodeSucceeded` 才判出边；`takeEdges` 返回的 `GraphError`（没命中任何边）→ 回 `enterPaused(..., reasonNoEdge)`，不再改判失败（删 `markNoEdgeHit` 里改 `NodeFailed` 的部分）。
   - `tryEnd`：删 `failureBranchTaken` 与两处「失败且没有可走失败分支」；判据：全部节点 ∈ {succeeded, skipped} → `RunSucceeded`；有 `paused` → `RunPaused`（`wait_reason = node`）；其余 `unsettled` 返回 false。
   - `markSkippable` / `shouldSkip`：`paused` 的上游不算 settled（沿用 `IsSettled` 判断即可）。
   - `step` / `commit`：**节点进 `paused` 不再让调度停**——`commit` 里等待分支只 `persistProgress` 返回 false（继续下一拍）；`stepIdle` 里没有就绪、没有在跑、还有 `paused` 时才返回 `RunPaused`。
   - `drainRunning`：只在 aborted（暂停/取消）时调用。
   - `launch` / `decideLaunch`：删 `resumeReason` 的 `rerun` / `handoff_repair`；`fatalResume` 删；`RunState.Rerun` / `RerunWave` / `RerunNote` 字段与所有读写删。
   - 新增 `engine.pausedCount(state)`；运行详情投影（`routes.go` 的 run detail 与 `store.go` 的扫描）加 `pausedCount`。
   - `stopResult`：等待判定改 `NodePaused`。
4. `internal/plugin/workflow/service.go`（本阶段只改引擎接缝，接口留到 P3）
   - `executeRun` 暂停分支：`running` → `paused`（不再回 `pending`），已 `paused` 的不动；`res = runResult{status: RunPaused}`。
   - `executeRun` 取消分支：`abortedNodes` 不再标失败，统一落 `paused`（`failOpenNodesInState` → `closeOpenNodes`、`markRunningNodesFailed` → `markRunningNodesPaused`、`stateWithOpenNodesFailed` → `stateWithOpenNodesPaused`；`reasonCancelled` 常量删掉）。
   - `RunWaitingInput` → `RunPaused` 的所有引用。

**验证**：`go test ./internal/plugin/workflow/ -run 'TestEngine'`（先跑，P6 再统一改断言）。

---

## P3 服务层：新接口、删重跑、暂停/继续合一

1. `internal/plugin/workflow/service.go`
   - 新增 `StopNode(runID, nodeID, execID) error`：**单节点暂停**——记「用户叫停」标记（`RunState.UserStop[nodeID] = true` 或内存 map + `state_json`）→ `service.CancelSession(nodeSession)` → 等这一轮收尾；引擎在 `runAgentNode` 的 `CancelReason` 分支看该标记回 `enterPaused(reasonStoppedByUser)`。
   - 新增 `ResumeNode(runID, nodeID, execID) error`：**单节点继续**——按该节点 `error` 的原因选续跑 / 催卡那一句（见 P2 第 1 条），在原会话上跑。
   - 新增 `StartHandoff(runID, nodeID, execID) error`：固定发催卡提示跑一轮（复用 `ChatWithNode` 的会话定位 + `TryClaimSessionRun`）；出卡 → 走 `submitHandoff` 同等路径；没出卡 → 留 `paused` 写原因。
   - `ChatWithNode`：节点最新执行 `status == succeeded` → 返回 409「这一步已经交接，要改请重新运行」。
   - 删 `RetryHandoff`、`submitHandoffRerun`、`waitingNodeID` 的 rerun 分支、`rerunNote`、`RunState.Rerun` / `RerunWave` 及其就绪判定（`rerunReady` 等）。
   - `PauseRun`：写 `wait_reason = manual`；运行 `paused` 时取消节点会话（保持）。
   - `ResumeRun`：`paused` 源状态路径保留；把「回 pending」循环里 `interrupted` 去掉、加 `paused` 判定；`setRunStatusIf` 的源状态集合去掉 `interrupted`。
   - `startRun` 的可启动源状态集合去掉 `interrupted`。
   - `markRunningRunsInterrupted` 调用点（`PrepareStartup`）保持不变，只是结果状态是 `paused` + `restart`。
2. `internal/plugin/workflow/routes.go`
   - `handleRunAction` 加 `nodes/{nodeId}/stop`、`nodes/{nodeId}/resume`、`nodes/{nodeId}/handoff`；删 `nodes/{nodeId}/handoff-retry`。
   - run detail 投影加 `pausedCount`。
3. `internal/api/openapi.yaml`
   - 加三条新路径、删 `handoff-retry`；改状态枚举说明。
   - 跑 `go test ./internal/handler/ -run 'TestOpenAPI'` 核对计数守卫。
4. `internal/mcpserver/tools_workflow.go`：`When` schema 改「成功就走（唯一值）」；删 `MaxRetries` / `RetryDelaySec` 字段；删「从节点重跑」相关描述。
（已并入 P1 第 6 条）

**验证**：`go build ./...`、`go vet ./internal/plugin/workflow/`、`go test ./internal/handler/ -run TestOpenAPI`。

---

## P4 前端：枚举与状态文案

1. `web/src/components/workflow/api.ts`
   - `RunStatus` / `NodeStatus` 类型：`waiting_input` → `paused`，去掉 `failed` / `interrupted`。
   - `runStatusKey`：`paused → paused`；老值 `waiting_input` / `failed` / `interrupted` 兜底也映射到 `paused`。
   - `runStatusTone`：`paused → waiting`。
   - `isActiveRun`：`paused` 算活跃。
   - 加 `stopNode(runId, nodeId, execId)`、`resumeNode(runId, nodeId, execId)`、`startHandoff(runId, nodeId, execId)`；删 `retryHandoff`。
   - `WorkflowRun` 类型加 `pausedCount?: number`。
2. `web/src/i18n/locales/zh.ts` + `en.ts`
   - `workflow.status`：`waitingInput` / `failed` / `interrupted` 合并成 `paused: '已暂停'`。
   - `workflow.run`：`waitingInput*` 系列 → 「已暂停 · 等你处理「{node}」」；`stageWaitingHint` → 「这一步暂停了，在下面输入框里回复它，或点「启动交接」」；`pausedHint` / `interruptedHint` 按 `wait_reason` 分别给；`stageBadgeWaiting` → 「已暂停」；`stageBadgeFailed` 删；新增 `startHandoff` / `startHandoffRunning` / `startHandoffFailed` / `lockedAfterHandoff`（「这一步已经交接，要改请重新运行」）/ `pausedCount`（「{n} 个已暂停」）/ `pausedNeedsYou`（「{n} 个节点已暂停，等你处理：{node}」）/ `goHandle`（「去处理」）。
   - 删 `retryHandoff*`、`linkRerun`、`whenFailure`、`whenAlways`、`edge.when` 相关。
3. `web/src/components/workflow/runTimeline.ts`：`interrupted` 判定改 `paused`；`linkRerun` 分支删。
4. `web/src/components/workflow/WorkflowRunFooter.vue`：`showPause` / `showResume` 的 `waiting_input` / `interrupted` 改 `paused`。
5. CSS 选择器：`WorkflowStageHeader.vue`、`RunStructure.vue`、`WorkflowNode.vue`、`SessionRow.vue` 的 `data-status='waiting_input'` / `.is-waiting` → `paused` / `.is-paused`（别两套并存）。

**验证**：`npx vue-tsc --noEmit`（有类型错误说明漏改）。

---

## P5 前端：功能改动

1. `WorkflowStageHeader.vue`（节点会话顶部状态条）
   - 加「启动交接」按钮（`data-action="workflow-start-handoff"`）：仅当当前查看的执行 `status === 'paused'` 且运行非 `running` 时显示；点击调 `startHandoff`，期间禁用；原因显示在按钮旁（`viewedExec.error`）。
   - 状态徽章 / `tone` / `hint` 改 `paused`；`hint` 直接显示 `viewedExec.error`（为什么暂停，琥珀色），不再只写固定「等你回答」。
2. `WorkflowRunPanel.vue`（运行总览）
   - 状态条：`run.status === 'paused'` 或 `pausedCount > 0` 时显示琥珀说明条，**带原因**：「已暂停 · 等你处理「起草」：还没写出交接卡」；多个节点逐个列「起草：没写出交接卡；评审：超时」；节点名可点 → `open-node`；`wait_reason = manual` 写「你暂停了这次运行」、`restart` 写「服务重启打断了这次运行」。
   - 状态文字「执行中」旁加暂停数字点。
   - **watch 改成同时看 `pausedCount`**（`WorkflowRunPanel.vue:270` 附近）：`run.status` 没变但 `pausedCount` 变了也要 bump `sessionListVersion`，否则会话列表看不到「1 个已暂停」。
   - 删 `onRetryHandoff` 及 `retry-handoff` 事件绑定。
   - `waitingHint` 按 `paused` + `wait_reason` 重写。
3. `RunStructure.vue`
   - 行状态文案用 `runStatusKey`；`failed` 图标分支删；`isWaiting` 改 `paused`；加「去处理」按钮（`data-action="workflow-go-handle"`，跳该节点会话）；行内 `error` 就是原因，**默认不折叠**（除非过长）——别让「为什么暂停」藏进折叠里。
   - 删「重新生成交接卡」按钮与 `retryHandoff` 事件；删 rerun 链路渲染。
4. `SessionRow.vue` + `web/src/utils/workflowRow.ts`
   - **节点摘要补 `error`**：`model.WorkflowRunNodeBrief` 加 `error` 字段，`GetWorkflowRunBriefsForSessions`（`internal/service/chat.go`）的 SQL 把 `error` 一起查出来，前端 `activeWorkflowNodes` 直接用。
   - `workflowRowRunState`：`waiting` 改为「`run.pausedCount > 0` 或存在 `paused` 节点」；`running` 仍是 `run.status === 'running'`。
   - `activeWorkflowNodes`：过滤 `running | paused`，`paused` 排前面。
   - 子行文案：「已暂停 · 还没写出交接卡」（状态词 + 节点 `error`），别只写「已暂停」。
   - 行状态文字：有暂停时显示「执行中 · N 个已暂停（原因）」——多个取第一个 + 「等 N 个」。
   - 光带：`paused` 优先于扫光（现有 `rowBlocked` 已如此，确认新枚举值接上）。
5. `ChatPanelContent.vue`
   - 节点视图的终止按钮 `handleComposerCancel` 改调 `stopNode(runId, nodeId, execId)`（现在是 `/api/ai/chat/cancel?session_id=节点会话`），这是**单节点暂停**。
   - 「已暂停」的节点在状态条 / 输入栏旁给「继续」按钮（`resumeNode`）；输入框仍可发消息（直接聊）。
   - 节点最新执行 `status === 'succeeded'` 时禁用输入框并显示 `lockedAfterHandoff` 提示。
   - 删除所有 `waiting_input` 判定，改 `paused`。
6. `EdgeInspector.vue`：删「什么时候走」下拉（`when`）。
7. `NodeInspector.vue`：删「失败重试 / 重试间隔」两个输入框及其字段。
8. `graphAdapter.ts` / `templates.ts`：`when` 固定 `'success'`，模板里的 `when` 清理。

**验证**：`npx vue-tsc --noEmit`、`npm run build`。

---

## P5.5 清理清单（照设计文档第 8 节逐项删）

**必须删干净，不留占位常量、不留 `// 以后可能用` 的分支**：

- 后端：`NodeFailed` / `RunFailed` / `NodeInterrupted` / `RunInterrupted` 常量；`retiredNodeKeys`；`edgeKeys` 的 `"when"`；`Edge.When` 与 `WhenSuccess` / `WhenFailure` / `WhenAlways`；`NodeFailureKind` + 三个 `FailureKind*`；`RunNode.FailureKind` / `.Attempt` / `.Origin`；`RunState.AskCounts` / `.Rerun` / `.RerunWave` / `rerunNote`；`RetryHandoff` / `handoffRepairMissingOutcome` / `nodeStart.HandoffRepair` / `resumeReasonHandoffRepair` / `fatalResume`；`failureBranchTaken`；`submitHandoffRerun`；`WhenFailure` / `WhenAlways` / `edgeMatches` 的 `When` 分支 / `validateEdgeShape` 的 `when` 校验；`MaxRetriesLimit` / `DefaultMaxRetries` / `DefaultRetryDelaySec`；`reasonCancelled`；`markRunningRunsInterrupted` 改名为 `markRunningRunsPaused`；`failOpenNodesInState` / `markRunningNodesFailed` / `stateWithOpenNodesFailed` 改名收尾落 `paused`。
- 前端：`EdgeInspector` 的「什么时候走」下拉 + `whenFailure` / `whenAlways` / `edge.when` 键；`NodeInspector` 的「失败重试 / 重试间隔」；「重新生成交接卡」按钮与 `retryHandoff` / `onRetryHandoff` / `retry-handoff` 事件 + 三条 i18n 键；rerun 时间线（`TimelineLinkKind` 的 `'rerun'`、`linkRerun`、`origin` 字段）；`'reject'` 链路类型与 `linkReject`；`stale` 状态类型 / 分支 / 文案 / CSS；`waiting_input` / `failed` / `interrupted` 的类型、分支、文案、CSS 选择器；`failureKind` 字段与 `handoff_parse` 判定；`attempt` 显示与字段。
- 文档：`docs/spec/features/workflow.md`「从节点重跑」整条、「失败分支」、`when` 三值、`waiting_input`、`attempt` / `origin` / `failure_kind` 列说明；`docs/spec/database.md` 三列与状态枚举；`docs/user-guide/workflow.md`「失败重试」与「跑完之后回某一步改」两段；`internal/skill/shipped/workflow-authoring/SKILL.md` 的 `when` / `maxRetries` / 重跑段落（改完 `genshippedskills` 重生成）；`docs/spec/features/scheduled-tasks.md` 的状态名。

**收尾 grep（必须 0 命中；迁移文件里的字面量除外）**：
`grep -rn "waiting_input\|failure_kind\|FailureKind\|NodeFailed\|RunFailed\|NodeInterrupted\|RunInterrupted\|maxRetries\|retryDelaySec\|RetryHandoff\|handoff-retry\|retryHandoff\|RerunWave\|rerunNote\|nodeOriginRerun\|linkRerun\|linkReject\|whenFailure\|whenAlways\|failureBranchTaken\|HandoffRepair\|AskCounts\|reasonCancelled\|\.Attempt\b" internal/plugin/workflow internal/handler internal/mcpserver web/src docs/spec docs/user-guide | grep -v _test | grep -v __tests__`

---

## P6 测试

**后端改写**（按新语义，逐条核对断言）：
- `engine_test.go`：「a 失败 ⇒ 运行失败」→「a 没交接 ⇒ 运行 `paused`」；「失败分支跑完算成功」→ 删（失败分支已不存在）；`TestEngine_SkippedNodeReactivatesWhenEdgeTaken` 保留但改用新枚举。
- `scheduler_test.go`：并行失败用例改成「一条暂停、另一条照跑完」。
- `coverage_routes_engine_test.go` / `coverage_service_test.go`：`tryEnd` / `failureBranchTaken` / `RetryHandoff` / `submitHandoffRerun` 相关删除或改写。
- `handoff_parse_test.go`：`RetryHandoff` 用例删；`FailureKindHandoffParse` 断言改 `NodePaused`。
- `resume_prompt_test.go`：`rerun` / `handoff_repair` 两种 resume 原因相关删。
- `cards_test.go`：`enterAskCard` / `enterHandoffWait` → `enterPaused`。
- `revision_test.go` / `review_fixes_test.go` / `coverage_runner_store_test.go`：`waiting_input` / `interrupted` / `failed` 字面值全改。

**后端新增**：
- `TestEngine_NoHandoffPausesRun`：一个节点没写交接卡 → 运行 `paused`，不 `failed`。
- `TestEngine_ParallelOnePausedOtherKeepsRunning`：一条暂停、另一条跑完并记录；汇聚节点等；补上交接后汇聚节点继续。
- `TestEngine_StopNodePausesWithReason`：用户叫停 → 节点 `paused`、error 是「已暂停（你点的）」。
- `TestService_ResumeNode`：单节点暂停后继续 → 在原会话发「继续」并跑完交接。
- `TestService_ResumeNode_ByReason`：按原因选提示词（被打断 → 续跑句；没卡 / 卡坏 / 没命中走向 → 催卡句）。
- `TestService_StartHandoff`：无卡留原因、有卡走边。
- `TestService_ChatWithNode_RejectsCompleted`：已交接 → 409。
- `TestEngine_PausedCount`：并行一条暂停一条在跑 → 运行 `running` 且 `pausedCount=1`。
- `TestPause_TwoScopes`：单节点暂停只停那个节点，别的分支照跑；整条暂停停所有 `running` 节点。
- `TestPause_KeepsPausedNodes`：执行中 + 已暂停时点整条暂停 → 执行中变 `paused`、已暂停原因不变；继续只恢复 `paused`。
- `TestRestart_MarksPausedNotInterrupted`：重启后节点 `paused`、运行 `paused` + `wait_reason=restart`、原有 `paused` 节点原因不动。
- `TestEvaluateEdges_IgnoresWhen`；`TestGraphParse_LegacyWhenAndRetryFieldsDecoded`（老 `when: failure` / `maxRetries` 能读）。
- `TestRunDetail_PausedCountField`；图检查「有条件边无默认边」提示用例。

**前端**：
- `EdgeInspector.test.ts`：删 when 选项断言。
- `RunStructure.test.ts`：删 retryHandoff / rerun 相关；加「已暂停行有去处理按钮」。
- 新增 `WorkflowStageHeader` 启动交接按钮测试（显示条件、点击、失败原因）。
- 新增 `SessionRow` / `workflowRow` 测试：`pausedCount` → 行文案「执行中 · 1 个已暂停（原因）」、子行过滤与排序、子行带 `error` 原因。
- 新增原因显示测试：总览状态条写清「等你处理「X」：还没写出交接卡」；节点视图 `hint` 显示 `error`。
- 后端：`TestGetWorkflowRunBriefs_IncludesNodeError`（会话列表节点摘要带 `error`）。
- `ChatPanelContent` 测试：已完成后输入禁用、已暂停节点有「继续」按钮。

**跑法**：`go test ./internal/plugin/workflow/`（单包，不跑全量）；`npx vitest run web/src/components/workflow web/src/utils/__tests__/workflowRow.test.ts`；`go test ./internal/handler/ -run TestOpenAPI`。跑前 `ps` 看有没有别的 vitest / go test 在跑。

---

## P7 文档、技能、生成物

1. `docs/spec/features/workflow.md`：重写状态表、边判定（删 `when` 三值）、删「从节点重跑」整条、「失败分支」相关表述、暂停/继续口径、会话列表行（`paused` 子行）。
2. `docs/spec/database.md`：`workflow_runs.status` / `workflow_run_nodes.status` 取值清单改新枚举；`wait_reason` 补 `manual` / `restart` / `node`；`state_json` 里的 `resume` 原因去掉 `rerun`；`origin` 列说明改（`rerun` 不再产生）。
3. `docs/spec/features/scheduled-tasks.md`：引用了工作流等待态 / 状态名的段落。
4. `docs/user-guide/workflow.md`：终止 / 启动交接 / 已完成锁会话 / 暂停口径 / 删「失败重试」那行 / 删「跑完之后回某一步改」那一节。
5. `internal/skill/shipped/workflow-authoring/SKILL.md`：删 `when` 三值、删 `maxRetries` / `retryDelaySec`、删「从节点重跑」一段；然后 `go run ./internal/cmd/genshippedskills` 重生成（别手改生成物）。
6. 自管技能（用 `skill_write` 改，不直接编辑 SKILL.md）：
   - `workflow-prompt-session-model`：状态名、`waiting_input` → `paused`、删 rerun / handoff-repair / 失败分支相关段、补「暂停不是终态」「单节点暂停 / 整条运行暂停」「启动交接」「已完成锁会话」。
   - `workflow-run-live-status`：节点子行过滤与状态口径。
   - `frontend-ui-change`：若提到 `waiting_input`。
   - `workflow-authoring-via-mcp`：若提到 `when` / `maxRetries`。
   - 其余 grep 到 `waiting_input` / 失败分支 / 重跑的 skill 一并核对。
7. 全仓 grep 收尾：`grep -rn "waiting_input\|whenFailure\|when: failure\|when: always\|maxRetries\|retryDelaySec\|handoff-retry\|retryHandoff\|linkRerun" docs internal web/src e2e | grep -v _test | grep -v __tests__`，确认剩下的都是有意的兼容层。
8. `e2e/specs/workflow.spec.ts`：涉及 `waiting_input` / 重跑 / 失败分支的用例同步改。

**验证**：`go test ./internal/` 里文档守卫相关的包（`internal/api`、`internal/mcpserver`、`internal/archguard`）、`go build ./...`。

---

## 风险与注意

- **架构守卫**：`internal/service` 不许新增文件；本次改动都在 `internal/plugin/workflow/`，不碰白名单。
- **文档计数守卫**：OpenAPI 路径/操作数、shipped 技能与手册副本都有测试钉住，改完必须重生成与跑测试。
- **并发 agent**：工作区可能有人同时改 `service.go` / `engine.go`；动手前 `git status` 看有没有别人的未提交改动，只提交自己的文件。
- **不要擅自重启服务**：改完只编译，生效的 `./build.sh --restart` 先问用户。
- **老数据**：**代码层零兼容**——不写读路径归一、不留 `retiredNodeKeys`。老数据全靠 P1 那条启动迁移 `MigrateWorkflowGraphCleanup` 一次洗净（图里的退休键与 `when`、旧状态值、`state_json` 的老账本键）；迁移是幂等的、探针驱动，洗完后严格解码不会再报错。
- **`sessionListVersion` 坑**：运行一直是 `running`、只有节点状态变，必须 watch `pausedCount`，否则列表看不到暂停。
- **`when` / `maxRetries` 代码里直接删**：不再靠 `edgeKeys` / `retiredNodeKeys` 放行——**必须先写并跑通那条启动迁移**，否则老图残留键会被严格解码拒绝、`GET /api/workflows` 整个 500（工作流在界面上「全消失」）。迁移的测试要覆盖「带老键的图 → 洗完之后能正常解码」。
- **「没命中任何连线」不是死局**：它和没写卡同一类，继续时发催卡提示（把可用边 id 再列一遍），模型就会挑一条。

## 收尾顺序

1. P1–P3 后端完成后 `go build ./...` + workflow 包测试全绿。
2. P4–P5 前端完成后 `npx vue-tsc` + 组件测试 + `npm run build`。
3. P6 测试全绿后 P7 文档与技能。
4. 起独立实例（独立端口 + 独立数据目录）走一遍：终止 → 聊 → 交接 → 继续；并行一条暂停另一条照跑；启动交接按钮；已完成锁会话；会话列表与总览的暂停提示；暂停 / 继续 / 重启恢复。
5. 问用户要不要 `./build.sh --restart`。
