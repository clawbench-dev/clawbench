# 工作流节点会话：一个节点一条会话

> 日期：2026-12-23
> 现状依据：`2026-12-09-workflow-design.md` 第 9.3 节 / `2026-12-16-workflow-revision-design.md` 第 3.2 节
> 状态：已实施（2026-12-23）

## 1. 要解决的问题

点开一个正在跑或跑完的工作流节点，看到的只是「当前这一轮」的对话，不是这个节点的完整对话。

**原因（读码确认）**：

- `internal/plugin/workflow/runner.go:121` 每次执行节点都新建一条隐藏的节点会话（`workflow_node`，标题「流程名 · 节点名 · 第 N 轮」）。
  会触发新建的三种情况：循环回边轮次 +1（`engine.go:455`）、回答提问后续跑（`AnswerQuestion` → 回 pending → 再 `launch`）、点「重跑」。
- 所有节点消息都写在**运行会话**里，靠 `speaker`（节点会话 id）归属（`runner.go:175`、`service.go:523`）。
- 前端节点视图只按**一个** session id 过滤（`ChatPanelContent.vue:843` 的 `filterMessagesForNode(renderedMessages, workflowNode.sessionId)`），
  而这个 id 来自 `nodeRounds()` 取的最新一轮；顶部「第 N 轮」下拉（`WorkflowRunPanel.vue:11`）按 `iteration` 分组、同轮再取 `execSeq` 最大一条，
  因此同轮内「答完提问续跑 / 重跑」产生的记录同样只有最后一条可见。

**目标**：点节点进去应该像普通单聊——从上往下看到这个节点的完整对话；循环第几轮、答过几次提问、重跑过几次，全在同一条对话里。

**取舍（已拍板）**：改成「**一个节点在一次运行里只用一条节点会话**」，只有**自动失败重试**才新开（起因：失败重试不想复用半截上下文）。
不是只改前端合并显示——那样模型仍不记得更早轮次，且要留着轮次下拉与「人工补充」那套绕路。

## 2. 决策表

| # | 决策 | 说明 |
|---|---|---|
| 1 | 节点会话按「(运行, 节点)」唯一 | 第一次执行该节点时创建，之后循环回边、回答提问、手动「重跑」一律复用 |
| 2 | 自动失败重试才新开 | `attempt > 0` 的执行记录新建一条节点会话，不复用半截上下文（沿用 `2026-12-09` 9.4 的理由） |
| 3 | speaker 仍是节点会话 id | `TurnSpec.SpeakerID` 不变；同一节点绝大多数情况下只有一个 speaker |
| 4 | 运行态不新增表 / 列 | 复用 `workflow_run_nodes.session_id` 落库；复用查库里最新一条 `attempt = 0` 的记录，重启后天然仍能找到 |
| 5 | 节点视图按「该节点全部会话 id」过滤 | 正常情况下就一个 id；自动重试多出来的 id 也一并显示，顺序按 iteration / execSeq |
| 6 | 删掉顶部轮次下拉与 `iteration` 传参 | `ChatWithNode` 不再收 `iteration`，直接打该节点会话 |
| 7 | 老数据不迁移 | 未发布、仅测试阶段：清掉旧运行记录与对应隐藏会话即可（见 3.3） |

## 3. 数据模型与老数据

### 3.1 表结构不变

- `workflow_run_nodes.session_id`：每一行都记该行所用节点会话 id；同一节点的大部分行写的是同一个值。
- `chat_sessions`：`workflow_node` 会话数量从「每次执行一条」变成「每节点每运行一条」；仍然隐藏、仍不存消息（消息都在运行会话）。
- `state_json`（`RunState`）：不改。

### 3.2 新增一处查询

`internal/plugin/workflow/store.go` 新增：

```go
// nodeSessionForRun 取某节点在本运行里可复用的节点会话（自动失败重试 attempt>0 的行不算）。
func nodeSessionForRun(runID, nodeID string) (string, error)
//   SELECT session_id FROM workflow_run_nodes
//    WHERE run_id=? AND node_id=? AND attempt=0 AND session_id != ''
//    ORDER BY iteration DESC, exec_seq DESC LIMIT 1
```

`nodeRowWithSession(runID, nodeID, iteration)` 的 `iteration` 参数删除，改用现有 `latestNodeWithSession`。

### 3.3 老数据清理（不做迁移）

`2026-12-16` 之前的测试库里的旧运行：同一节点的行指向多个 speaker id，前端新规则只认该节点的会话集合也会把它们并到同一视图——但历史测试数据本来没有保留价值，直接清掉：

```sql
-- 只删工作流运行与它们的隐藏节点会话；流程定义（workflows）保留
DELETE FROM workflow_run_nodes;
DELETE FROM workflow_runs;
DELETE FROM chat_sessions WHERE session_type = 'workflow_node';
```

运行会话（`session_type = 'workflow'`）里的旧消息条可留可删，建议连旧运行会话一起删（按上面 run 记录的 session_id）。

## 4. 运行逻辑

### 4.1 执行节点（`runner.go` `runAgentNode`）

1. `sid, _ := nodeSessionForRun(st.RunID, st.Node.ID)`；若 `sid != ""` 且会话仍在（`service.GetSessionType(sid) != ""`）→ **复用**，跳过创建。
2. 否则（首次执行，或上次的会话已被清理）→ 仍按今天的方式创建：`CreateSessionWithLockedTitle(..., "workflow", store.SessionTypeWorkflowNode)`，
   标题改为 `流程名 · 节点名`（不再带「第 N 轮」）；新会话才做 `SetMemberAgentName` 与 `AutoApprove` 设置。
3. 照旧 `setRunNodeSession(st.RunNodeID, st.ExecSeq, nodeSess, 0)` —— 把同一个 id 记到这一行上。
4. `ApplyNodeResumeOverrides` 保留：节点会话仍不存消息，`BuildChatRequest` 的 `SessionHasAssistant` 仍是 false，靠 `external_session_id` 强制 resume。
5. 其余（`TryClaimSessionRun`、`RunTurn`、`emitNodeFinalize`、`recordNodeMessage`）不变。

自动失败重试（目前只有 `maxRetries` / `retryDelaySec` 配置，引擎里尚未实现）落地时：`attempt > 0` 的那次执行直接跳过复用，新建会话；
因为 `nodeSessionForRun` 只认 `attempt = 0`，后续轮次仍回到第一条会话。

### 4.2 回答提问 / 确认打回 / 重跑 / 暂停继续

- `AnswerQuestion`：`emitNodeUser` 用 `latestNodeWithSession` 拿到的就是这个节点会话 id（今天也已经是），`appendManual` 保留（回答要带进下一轮提示词）。
- `ConfirmNode` 打回：`resetForRework` 取消的是同一个节点会话，下次执行照旧 `nodeSessionForRun` 复用它（上下文延续，被打回的节点本来就要带意见重做）。
- `RetryNode`：同上，不新建会话（今天重跑也没新建，是 `launch` 里建的）。
- `PauseRun` / `ResumeRun`：取消/恢复都作用在同一会话上，`CancelSession` 是幂等的，恢复后 `TryClaimSessionRun` 重新登记 runner 即可。

### 4.3 接口

- `POST /api/workflow-runs/{id}/nodes/{nodeId}/chat`：请求体只留 `{message}`，去掉 `iteration`。
- `routes.go` 的 `in.Iteration` 删除；`ChatWithNode(runID, nodeID, message)` 签名去掉 `iteration`。
- `internal/api/openapi.yaml` 该路径补上请求体描述（`message` 必填），去掉对轮次的描述（如已写）。

## 5. 界面

- **点节点**（`ChatPanelContent.vue` `openWorkflowNode`）：不再取「最新轮次」；
  `workflowNode = { nodeId, name, sessionIds }`，`sessionIds` = 该节点在本运行所有记录上的去重 session id（`nodeSessions(run, nodeId)`，按 iteration/execSeq 升序）。
- **消息过滤**（`visibleMessages` → `filterMessagesForNode(messages, sessionIds)`）：`agentId` 在集合里就保留；确认卡放行逻辑不变。
- **去掉轮次下拉**（`WorkflowRunPanel.vue`）：顶部只留「← 返回全景 · 正在与「节点名」对话」；`nodeChat` prop 的 `rounds` / `iteration` 删除。
- **发送**（`sendWorkflowAnswer`）：「是否正在看等待回答的那个节点」改按 `nodeId` 比较；`chatWithNode(run.id, nodeId, raw)` 不传 iteration。
- **`nodeChat.ts`**：`nodeRounds()` 换成 `nodeSessions()`（返回该节点全部 session id，按 iteration/execSeq 升序）；`filterMessagesForNode` 改收数组。
- **`speakers.ts`**：不变（映射仍按 session id）。

## 6. 实施拆分

1. `internal/plugin/workflow/store.go`：加 `nodeSessionForRun`；删 `nodeRowWithSession`（`service.go:483` 改用 `latestNodeWithSession`）。
2. `internal/plugin/workflow/runner.go`：复用判断 + 标题去掉轮次 + 只在新会话上做 `SetMemberAgentName` / `AutoApprove`。
3. `internal/plugin/workflow/service.go`：`ChatWithNode` 去掉 `iteration`；`AnswerQuestion` 不变（已用 `latestNodeWithSession`）。
4. `internal/plugin/workflow/routes.go` + `internal/api/openapi.yaml`：请求体去掉 `iteration`。
5. `web/src/components/workflow/nodeChat.ts`、`WorkflowRunPanel.vue`、`api.ts`、`ChatPanelContent.vue`：按第 5 节改。
6. 测试：Go（同节点多轮复用同一会话、会话被删后重建、自动重试不污染复用、`ChatWithNode` 不带轮次）；前端（`nodeChat.test.ts`、`WorkflowRunPanel.test.ts` 去掉 rounds / 轮次下拉用例）。
7. 文档：本文 + `docs/spec/features/workflow.md` + `docs/user-guide/workflow.md`。
8. 清理测试库旧数据（第 3.3 节 SQL）。

## 7. 风险

- **上下文变长**：循环多轮共享一条会话，CLI / ACP 的上下文累积、token 上升；提示词里的 `{{round}}` 仍能告诉模型当前第几轮。内置智能体有压缩机制。
- **失败重试的例外**：目前引擎尚未实现自动失败重试；实现时必须记得 `attempt > 0` 不参与复用，否则复用规则会被它绕过。
- **会话被清理**：节点会话是隐藏会话，正常不会出现在列表让人删；仍加「会话不存在则重建」兜底。
- **老的隐藏会话残留**：未清理时前端会按新规则合并显示（无害），但旧 speaker 与节点映射仍在；按第 3.3 节清掉即可。

## 8. 验收

- 同一节点因循环跑 2 轮后再点开：一条对话流，两轮的提问、回答、产出都在里面，按时间顺序排列，没有轮次下拉。
- 节点提问 → 回答 → 续跑 → 再问答：点节点看到的是一条连续对话。
- 节点跑完后点「重跑」：仍是同一条对话，不出现新的一段凭空历史。
- 节点视图底部的追问发给该节点会话，回复落到同一对话里。
- `go test ./internal/plugin/workflow/...`、相关 vitest、`npm run build` 通过。

## 9. 已拍板 / 仍待确认

- 已拍板：一个节点一条会话；只有自动失败重试才新开；老数据全清，不做迁移。
- 已落地：`store.go` 新增 `nodeSessionForRun`（删除 `nodeRowWithSession`）；`runner.go` 复用判定
  `reusableNodeSession` + 标题去掉轮次；`service.go` `ChatWithNode` 去 `iteration`；`routes.go` 请求体去 `iteration`；
  `openapi.yaml` 补 `message` 请求体；前端 `nodeChat.ts` `nodeSessions` + `filterMessagesForNode(ids[])`、
  `WorkflowRunPanel.vue` 去轮次下拉、`ChatPanelContent.vue` / `api.ts` 去 `iteration`；单测
  `TestNodeSessionForRun_ReusesOneSessionPerNode`、`TestReusableNodeSession_AttemptAndMissingSession`、
  `nodeChat.test.ts`、`WorkflowRunPanel.test.ts`。
- 仍待确认：无。
- 需人工执行：第 3.3 节的老测试数据清理 SQL（未自动执行）。
