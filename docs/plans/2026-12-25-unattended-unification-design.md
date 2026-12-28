# 无人值守三端统一 + 工作流节点级「允许提问」

> 日期：2026-12-25
> 状态：已实施（2026-12-25）
> 依据：`docs/spec/features/workflow.md`、`docs/spec/features/group-chat.md`、`docs/spec/core/chat-flow.md`、`docs/spec/features/scheduled-tasks.md`、`docs/plans/2026-12-24-workflow-node-session-and-unattended-design.md`

## 1. 一句话

把「无人值守」从三套各自的实现收敛成同一个概念：**没人守着 → 所有需要人回应的停顿一律跳过，AI 自己推到结束**；**定时任务一律等于无人值守**；工作流节点上恢复节点级的「允许提问」开关，且它只在交互式运行下生效——无人值守是最高约束，一开就压过所有节点级开关。

## 2. 现状对照（读码结论）

| | 单聊 | 群聊 | 工作流 |
|---|---|---|---|
| 开关叫什么 | 无人值守（代码 `cruise`） | 无人值守（`cruise`） | 无人值守（`unattended`） |
| 存在哪 | `chat_sessions.context_state.cruise` | 同左（群行） | `workflow_runs.unattended` |
| 谁能开 | 用户点会话信息栏 chip | 用户点 chip / 群设置 | 用户点状态条开关；**定时触发默认开** |
| 生命周期 | 一次性：本轮跑完自动关（`DisarmCruiseOnRunEnd`） | 同左 | 一次性：只管这一次运行（新运行重新按默认） |
| 效果 | 回复结束不交回用户 → 隐藏注入「完成确认」轮，直到 `goal-satisfied`（严格规则） | 拦截全部「交回用户」动作 → 确认回合（host 一人拍板 / free 过半） | 跳过节点提问、跳过流转确认、审批自动通过，按图走到终点 |
| 提示词 | `BuildCruiseSingleAddendum` 拼进 Prompt（`BuildChatRequest`） | host / member / 确认轮提示词各带「不要向用户提问」 | 末尾追加 `unattendedNote`；写了 ask 卡就敦促最多 2 次 |
| 审批自动通过 | 开启时强制打开（单向联动） | 同左（fan-out 到成员行） | `run.Snapshot.AutoApprove \|\| run.Unattended` 写进节点会话 |
| 定时触发 | **不算无人值守**：`ModeScheduled` 只是不把 ask 卡当等待，提示词里没有「别问」 | **不支持**（`InspectInChatTargetSession` 只认 `session_type=chat`） | 默认 `Unattended = (Trigger == cron)` |

结论：**「无人值守」的语义（不问人、不等人、审批自动过、自己收敛、一次性）三端本质一致，不一致的是三件事**：
1. 定时触发只有工作流算无人值守；
2. 群聊根本没有定时入口；
3. 工作流的提问开关被整个删掉，交互式下所有节点一律能问。

## 3. 统一后的口径

### 3.1 「无人值守」的唯一定义

**无人值守 = 本次运行没人守着。它只做一件事：取消一切「停下来等人」的环节，并保证没人回应也不会卡住。**

三端一致的 5 条效果（每端按自己有的环节落地）：

| 效果 | 单聊 | 群聊 | 工作流 |
|---|---|---|---|
| 不问用户 | 提示词追加「别问」+ 确认轮里再次要求 | host / member 提示词已有 | 提示词追加「别问」；写了 ask 卡就敦促继续（最多 2 次） |
| 不交回话权 / 不等确认 | 不把话权交回用户（确认轮循环） | 全部交回点改走确认回合 | 跳过流转确认 |
| 审批自动通过 | ✓ | ✓ | ✓ |
| 自己收敛 | `goal-satisfied` 确认轮 | host 拍板 / free 过半确认 | 按图走到终点（没有确认轮，走到终点就是做完） |
| 一次性 | 本轮结束即关 | 同左 | 本次运行结束即关（下次运行按默认） |

「自己收敛」的机制**不强行统一**：单聊/群聊没有「图」，本来就需要确认轮来判定做完；工作流有图，走到终点就是做完。统一的是**语义**（不问人、不等人、审批自动过、一次性的），不是收敛算法。

### 3.2 触发规则统一

- **手动**：开关由用户点（单聊/群聊：会话信息栏 chip；工作流：顶部状态条开关）。默认关 = 交互式。
- **定时**：**三端一律无人值守**。定时触发的运行/回合不写会话上的 `cruise` 开关（那是用户手动点的持久态），而是挂一个**只属于本次执行**的无人值守标记，执行结束即失效——与「一次性」同口径。
- **最高约束**：无人值守一开，所有节点级 / 会话级开关（工作流的「允许提问」等）一律被压掉，没有例外。

### 3.3 审批自动通过统一

无人值守期间一律自动通过审批，且**只在无人值守期间**生效：

- 单聊/群聊：维持现状（开启无人值守时强制打开自动批准，一次性关闭时一并恢复）。
- 工作流：维持现状（`AutoApprove || Unattended`）。
- 定时任务：**补齐两处**——in-chat 定时执行期间临时自动通过、结束恢复原值（现在刻意不动用户会话的审批设置）；独立 `⏰` 会话的任务仍只在 ACP 后端打开，改为对**所有后端**都在执行期间打开（内置专家的权限模型见 `docs/plans/2026-11-16-builtin-agent-design.md`，能力位不支持的照旧）。

## 4. 工作流节点级「允许提问」

### 4.1 语义

- 节点上恢复 `allowQuestion` 开关（布尔，**缺省 = 开**），放在节点面板「基础」页的提示词下面，说明文字放 label 下方 `.map-info-banner` 提示块（不写进 label）。
- **交互式运行**：开关开的节点，模型提问就停在「等你回答」，可连续多轮（跟现在一样）；开关关的节点**不许提问**——提示词追加「本节点不向用户提问，信息不足按最合理假设继续」，模型仍写出 ask 卡时引擎发「别问了，自己定」敦促继续（最多 2 次，与无人值守同款）。节点做完照旧停在流转确认点（确认点是交互式固定行为，不受这个开关影响）。
- **无人值守运行**：开关**完全不看**，一律不许提问。
- 老图里的 `allowQuestion` 键：重新生效（见第 6 节）。

### 4.2 实现要点

- `internal/plugin/workflow/types.go`：`Node` 加 `AllowQuestion *bool`（`json:"allowQuestion,omitempty"`）；从 `retiredNodeKeys` 移出、加入 `nodeKeys`；helper `nodeAllowsQuestion(n Node) bool { return n.AllowQuestion == nil || *n.AllowQuestion }`。
- `internal/plugin/workflow/engine.go`：
  - `nodeStart` 加 `AskAllowed bool`；`Interactive` 仍表示**运行级**交互（决定 `service.ModeInteractive` 与「是不是交互式运行」），**不要**拿节点开关去改 `Interactive`/Mode——那会连带改掉执行器的取消原因、i18n 错误本地化等语义。`AskAllowed = !run.Unattended && nodeAllowsQuestion(n)`。
  - 提示词：`appendUnattendedNote` 之外加节点级分支（`appendNoAskNote`），文本复用共享常量（见第 5 节），两种来源分别写清「本次运行是无人值守模式」/「这个步骤不向用户提问」。
  - `nodePromptFor` 的续跑短提示词（`buildResumePrompt`）也要带同一句。
- `internal/plugin/workflow/runner.go`：这一轮 `res.Asked`（或 `messageHasAskCard`）且 `!st.AskAllowed` → 不走 `waiting_input`，走敦促（复用 `retryAfterAskUnattended` 的逻辑，改名 `retryAfterAskDisallowed` 之类），到顶按这一轮正文当产出。
- `internal/plugin/workflow/engine.go` 的 `nodeAsked`：只有在 `AskAllowed` 时才算等待（执行器已经不会把 `Asked` 置真，这里加一道保险）。
- 前端：`web/src/components/workflow/api.ts` 加字段；`graphAdapter.ts` 默认 `true`；`NodeInspector.vue` 开关；`web/src/i18n` 中英文案；`NodeInspector.test.ts` / `graphAdapter.test.ts` 里「不含 allowQuestion」的断言改成「默认开 + 能关」。
- 工具与文档：`internal/mcpserver/tools_workflow.go` 的节点 schema 与描述；`internal/skill/shipped/workflow-authoring/SKILL.md` 用 `go run ./internal/cmd/genshippedskills` 重新生成；`docs/spec/features/workflow.md`、`docs/user-guide/workflow.md`、`docs/spec/README.md`、`.index.md`。

## 5. 三端各自要改的点

### 5.1 共享一处「不许提问」的提示词常量

`internal/service` 里新增一个共享常量（例如 `UnattendedNoAskNote`：「当前是无人值守模式，没有人能回答你的问题。请不要向用户提问（不要写 ask 卡片块），信息不足就按最合理的假设继续，并在产出里说明你选了什么、为什么。」），以及共享的敦促语（`UnattendedNudge`，把 `internal/plugin/workflow/runner.go` 的 `unattendedNudge` 挪到这里）。三端引用同一份，避免再漂。

### 5.2 单聊

- 定时任务（独立 `⏰` 会话与 in-chat）：`BuildChatRequest` 加一个 `WithUnattendedPrompt()` option，把 `UnattendedNoAskNote` 前置到 Prompt（跟 cruise addendum 同一位置、同样瞬态不落库）；`ModeScheduled` 已不把 ask 卡当等待，保持不变；模型仍写出 ask 卡时，用共享敦促语在**同一个重试循环**里催继续，最多 2 次。
- 审批：定时执行期间临时自动通过（in-chat 也是），结束恢复原值——见 3.3。
- 手动无人值守：行为不变，只是把 addendum 里那句「不要向用户提问」换成共享常量。

### 5.3 群聊

- **放开定时任务绑定群聊会话**：`InspectInChatTargetSession`（`internal/service/scheduler.go`）现在要求 `session_type=chat`，改成允许 `group`。到点时消息进群队列，**以「本回合无人值守」跑一回合**：orchestrator 的 `cruiseOn()` 改成「会话开关 OR 本回合标记」，回合结束标记失效（不写 `cruise`、不改用户的会话设置）；群回合的确认轮、交回拦截、自动批准照无人值守走。
- 群聊提示词里「不要向用户提问」的两处（`group_prompt.go`）换成共享常量。
- 群聊定时任务不改用户的自动批准设置（与 in-chat 单聊同一口径：执行期间临时打开、结束恢复）。

### 5.4 工作流

- 定时触发默认无人值守不变；`unattendedNote` 换成共享常量（保留「本次运行是无人值守模式」的前缀）。
- 节点级「允许提问」见第 4 节。

## 6. 数据与兼容

- 工作流节点新增 `allowQuestion`（可选布尔，缺省 `true`）；不改表结构。
- **老图里的 `allowQuestion` 会重新生效**：当初删字段时是「解码忽略」，现在同一个键名重新有含义——曾经存过 `false` 的老图会变成「不许提问」。测试阶段可直接清掉 `workflows.graph_json` 与 `workflow_runs.snapshot_json` 里的这个键（或整个清掉老运行），不写迁移。若不想清，就接受「老的 false 生效」。
- 定时任务绑定群聊：`scheduled_tasks.target_session_id` 不变，只是校验放宽。
- 不需要 `ConfigVersion` 变更（没有 `config.yaml` 字段改名）。

## 7. 界面

- 工作流节点面板「基础」页：提示词下方加「允许提问」开关，说明写在开关下方的提示块里（文案要点：开着 = 这个节点可以停下来问用户；关着 = 闷头做完；无人值守运行时一律不问）。
- 定时任务表单：目标会话选择器放开群聊会话（文案不变）。
- 其余界面不动（单聊/群聊的 chip、工作流状态条开关都保留）。

## 8. 实施拆分

1. `internal/service`：共享常量 `UnattendedNoAskNote` / `UnattendedNudge`；单聊 `BuildChatRequest` 加 `WithUnattendedPrompt()`；定时执行临时自动批准（in-chat 与独立会话）并恢复。
2. `internal/service/scheduler*.go`：单聊定时（独立 + in-chat）注入无人值守提示词；ask 卡敦促（最多 2 次）；群聊绑定放开 + 本回合无人值守标记。
3. `internal/service/group_orchestrator.go` / `group_prompt.go`：`cruiseOn()` 支持本回合标记；提示词换共享常量。
4. `internal/plugin/workflow`：`AllowQuestion` 字段与解码键表；`AskAllowed` 与引擎/执行器分支；提示词与续跑短提示词；`unattendedNote` 换共享常量；补单测（开关关的节点提问被敦促、无人值守下开着也不问、默认开）。
5. `internal/mcpserver/tools_workflow.go` + `genshippedskills` + 文档（`docs/spec` 四份、`docs/user-guide/workflow.md`、`.index.md`、README）。
6. 前端：`api.ts` / `graphAdapter.ts` / `NodeInspector.vue` / i18n / 两个测试；定时任务目标选择放开群聊（若前端有过滤）。
7. 验证：`go test ./internal/plugin/workflow/ ./internal/service/ ./internal/mcpserver/`（定向 `-run`）、前端定向 vitest、`npm run build`。

## 9. 风险

- **拿节点开关去改 `Interactive`** 会连带改执行器语义（取消原因、错误本地化、drain 行为）；必须用独立的 `AskAllowed`。
- 定时任务的「无人值守」是**临时标记**，不能写进会话的 `cruise`（否则改掉用户设置、且一次性关闭逻辑会把它当用户开关处理）。
- 放开群聊定时任务后，`runTaskInChat` 的串行/排队、归档恢复、删除解绑等路径都要按群聊过一遍（群回合有 orchestrator，不是单 agent 回合）。
- 老图 `allowQuestion:false` 重新生效，可能让之前能问的节点突然不许问（第 6 节）。
- 内置专家的权限审批不走 ACP `autoApprove` 那条线（能力位模型），「自动通过」对它的效果以 `agentcore` 为准，不要假设等同于 ACP。

## 10. 验收

- 工作流交互式运行：开着的节点提问 → 停在等你回答，可多轮；关掉的节点提问 → 不出「等你回答」，被敦促后继续做完；默认是开。
- 工作流无人值守运行（手动打开或定时触发）：开着「允许提问」的节点也不问，全部直接往下走。
- 定时触发的单聊（独立 `⏰` 与 in-chat）：提示词里有「别问」那句；模型写了 ask 卡会被敦促继续；执行期间审批自动通过，结束后恢复原值。
- 定时任务绑定群聊会话：到点跑一个无人值守群回合，结束时交回/确认轮行为与手动开无人值守一致；会话的 `cruise` 开关没被写脏。
- 单聊/群聊手动无人值守行为与改动前一致（chip、一次性关闭、自动批准联动）。
- 文档：`docs/spec` 与 `docs/user-guide` 里「定时=无人值守」「节点级允许提问」两处口径同步（群聊定时按拍板不做）；`grep -r "没有节点级开关" docs/ internal/skill/shipped/` 清零。
- `go test ./internal/plugin/workflow/ ./internal/service/ ./internal/mcpserver/` 定向通过；前端定向 vitest + `npm run build` 通过。

## 11. 已拍板 / 待确认

已拍板：

- 统一「无人值守」语义：不问人、不等人确认、审批自动通过、自己收敛、一次性；最高约束，压过所有节点级开关。
- 定时触发 = 无人值守（三端一致）；定时触发的无人值守是本次执行临时标记，不写会话开关。
- 工作流节点恢复「允许提问」开关（默认开），只在交互式运行下生效；流转确认仍是交互式的固定行为，不受节点开关影响。
- 单聊/群聊/工作流的「自己收敛」机制保持各自现有实现（确认轮 vs 走到终点），不强行统一算法。

已拍板（2026-12-25 用户确认）：

1. **群聊定时任务不做**：不放开 `InspectInChatTargetSession` 的 `session_type=chat` 校验，定时任务仍不能绑定群聊会话；群聊这端的「定时 = 无人值守」暂不落地（单聊与工作流已落地）。
2. **in-chat 定时任务执行期间临时打开自动批准、结束恢复**（与「一次性」同口径，不改用户会话设置）。
3. **老图里残留的 `allowQuestion: false` 接受它重新生效**（不清数据、不写迁移）。

状态：**已实施**（见下方「实施记录」）。

## 12. 补充（2026-12-25，用户拍板）

**无人值守时，需确认的 MCP 动作一律直接拒绝。**

- 需确认清单在 `internal/confirm/rules.go`（删除、发邮件、改配置、写记忆、`secret_run`、扫局域网…），由 `confirm.Guard` 在 MCP 请求上拦下并弹确认卡等用户点。无人值守时没人能点，所以：**不弹卡、不等待，立刻返回 403**（`confirm.ErrUnattended`），模型拿到后按无人值守的提示词自己往下走。
- 判定：`service.SessionIsUnattended(sessionID)`（`internal/service/cruise.go`）——先经 `ResolveTimelineSessionID` 把隐藏的成员行 / 节点行映射到用户在看的会话，再看三种来源：`cruise` 开关（单聊 / 群聊）、`workflow_runs.unattended`（工作流运行）、`GlobalScheduler.runningExecutions` 里是否有该会话的 AI 阶段执行（定时任务）。注入点：`confirm.SetSessionUnattendedLookup(service.SessionIsUnattended)`（`cmd/server/main.go`）。
- 同口径扩到 `secret_request` 的凭证输入卡（`internal/handler/secret_actions.go` + `secretrequest.ErrUnattended`，403），因为那张卡同样要人填。
- 测试：`internal/confirm/middleware_test.go` 的 `TestGuardUnattendedRefusesWithoutAsking` / `TestGuardUnattendedIsPerSession`；`internal/service/cruise_test.go` 的 `TestSessionIsUnattended`。
- 文档：`docs/spec/features/mcp.md`、`docs/spec/features/credential-vault.md`、`docs/user-guide/tasks.md`。

## 13. 实施记录

- 共享常量：`internal/service/cruise.go` 的 `UnattendedNoAskNote` / `UnattendedNudge`；工作流的 `unattendedNote` / `nodeNoAskNote` 由前者拼出来，`runner.go` 的敦促语改用 `service.UnattendedNudge`。
- 工作流：`types.go` 加 `Node.AllowQuestion *bool` 与 `nodeAllowsQuestion`（缺省开），`allowQuestion` 从 `retiredNodeKeys` 移进 `nodeKeys`；`engine.go` 加 `noAskNoteFor` / `appendNoAskNote`（无人值守优先，其次节点开关），`nodeStart.AskAllowed`（与 `Interactive` 分开），`nodeAsked` 看节点开关；`runner.go` 的 `retryAfterAskUnattended` 改名 `retryAfterAskDisallowed`、`maxAskNudges = 2`，`res.Asked && st.AskAllowed` 才算等待。
- 单聊：`chat_request.go` 加 `WithUnattendedPrompt()`（瞬态前置 `UnattendedNoAskNote`）；`scheduler.go` 独立 `⏰` 会话的 `promptForAI` 前置该说明；`session_command.go` 的队列路径在 `ExecutionID > 0`（in-chat 任务）时加同一 option；`task_restart_resume.go` 续跑请求加 option（自动续接重试不加——同一会话上一轮已带过）；`scheduler_task_turns.go` 在 ask 卡片时敦促继续（最多 `maxUnattendedAskNudges = 2` 次，不占自动续接预算），`messageHasAskCard` 挪到 `service`；`scheduler.go` 定时执行期间 `ApplySessionAutoApprove(true)`、`defer` 恢复原值（含 in-chat，替换原先「仅非 in-chat 且 ACP 后端」那段）。in-chat 不敦促（走普通会话回合，卡片留着可后答）。
- 群聊：未动（按第 1 条拍板不做定时）。
- 前端：`api.ts` 加字段；`graphAdapter.ts` 缺省 `true`；`templates.ts` 澄清节点开、其余关；`NodeInspector.vue` 基础页开关 + `.wf-info-banner` 说明块；i18n 中英 `allowQuestion` / `allowQuestionHint`；`NodeInspector.test.ts` / `graphAdapter.test.ts` 断言改写。
- 文档：`docs/spec/features/workflow.md`、`docs/spec/features/scheduled-tasks.md`、`docs/spec/README.md`、`docs/spec/.index.md`、`docs/user-guide/workflow.md`、`docs/user-guide/tasks.md`、`internal/skill/shipped/workflow-authoring/SKILL.md`、`internal/mcpserver/tools_workflow.go`。
- 测试：`resume_prompt_test.go` 的 `TestAppendNoAskNote` / `TestNodeAllowsQuestion` / `TestGraphParse_AllowQuestionDecoded`；`cards_test.go` 的 `TestNodeAsked_AllowQuestionSwitch` / `TestEngine_AllowQuestionOffNodeDoesNotWait`。
