# 内置智能体：子智能体并行（二期）设计

日期：2026-12-20
状态：已实现（2026-12-20）
实现：`internal/agentcore`（`subagent.go` `ParallelSafe` + 提示词 + 名额按请求顺序预留、`budget.go` `TakeRound`、`run.go` 用量锁 / 并发名额池 / 并发批 panic 兜底 / 收尾提示）、`internal/ai/backends/builtin/translate.go`（思考块按父记多个）、`internal/model/toolpolicy.go`（`MaxParallelSubagents`）、`internal/mcpserver/tools_agent.go`、`internal/api/openapi.yaml`、设置页与文案；测试在 `internal/agentcore/subagent_parallel_test.go` 与 `internal/ai/backends/builtin/translate_subagent_test.go`
评审修订（2026-12-20 子智能体评审）：① `MaxSubagents` 名额与子序号改为批次调度方按模型写出的顺序预留（原来在各自 goroutine 里抢，谁被拒和缓存键都是随机的）；② 并发批里的工具 goroutine 加 panic 兜底（`executeToolSafely`），一个工具崩不拖垮整台服务；③ `[task, 只读工具]` 混批会让父的读可能看到子写到一半的文件，这条写进代价；④ 并发上限是「每回合」的，也写进代价；⑤ 测试按实际断言重写，补「名额按请求顺序」用例。
关联：`docs/plans/2026-11-21-builtin-subagent-design.md`（一期：同步 `task`、一层递归、共享预算、事件嵌套、历史过滤）、`internal/agentcore`、`internal/ai/backends/builtin`

## 一句话

一个回合里可以**同时**跑多个子智能体：模型在一次回复里发多个 `task` 调用就是要求并行，一次只发一个就是要求串行——**串行还是并行由模型自己决定**，我们只负责让同一批 `task` 真的同时跑、给同时跑的数量封顶、并把并发下的账和界面修对。

## 为什么现在只能串行

两处叠加，任何一处都足以让它串行：

1. `internal/agentcore/tools/parallel.go` 的注释写明「子智能体工作故意不声明 `ParallelSafe`」。内核的批次规则是：一轮里模型请求的多个工具调用，**只有整批全是只读工具时才并发，有一个不确定的就整批串行**（`run.go` 的 `executeTools` / `batchParallelSafe`）。所以模型一轮发两个 `task` 也会被排成串行。
2. 更常见的是模型一次回复只发一个 `task`：`subagent.go` 的用法说明里没有任何一句提示「互相独立的任务可以一次派多个」。

基础设施是现成的（只读工具的并发批次、`Event.ToolQueued` 的排队状态、事件按 `ParentToolCallID` 分组、前端按 `parent_tool_call_id` 归组），不需要新工具、不需要新事件类型。

## 方案

### 1. 谁来定串行还是并行：模型，用「一批里有几个 task」表达

- 一轮里多个 `task` 调用 → 这一批 `task` 并发执行，结果按模型请求的顺序放回父会话。
- 一轮一个 `task` → 串行。模型想「先看第一个报告再决定第二个做什么」自然会这么做。
- 同批里有非并发安全的工具（`edit` / `write` / `bash` / MCP 外部工具）→ **整批仍然串行**。这条不变量保留：并发只发生在「模型声明过的一批独立调用」之间。
- 同批里 `task` 与只读工具（`read` / `glob` / `grep`）也会一起并发，父的读可能读到子写到一半的文件——这条代价见 §4。

提示词补三条（`subagent.go` 的 `Guidelines`、`Spec().Description`、`<role>`）：

- 互相独立、不会动同一批文件的任务，可以在同一次回复里发多个 `task`，它们会同时跑；有先后依赖、或要改同一批文件时，一次发一个，等报告回来再发下一个。
- 并行时给每个子划清范围（不同目录 / 模块），并在它的 prompt 里写明别的子在动哪里、不要越界。
- 给子的一句：可能有别的子智能体同时在同一个仓库里工作，只改你的 prompt 里点名的范围。

顺手改掉一句和新规则打架的话：输出上限触发的收尾提示（`run.go` 的 `closingPrompt`）现在写「一次派一个子智能体」，改成「把调用拆少、每个 prompt 写短一点」——因为一批调用被输出上限截断时，内核是**整批一个都不跑**并要求模型一次只发一个（`rejectTruncatedCalls`）。这是并行最实际的代价：并行要写几条完整的 prompt，越容易撞上输出上限，撞上就白费一轮。

### 2. 并发上限：新增设置项「同时最多几个子智能体」

- `ToolPolicy.MaxParallelSubagents`（`maxParallelSubagents`），`0` = 用默认 **4**（`DefaultParallelSubagents`）。
- 与 `MaxSubagents` 的区别：那个是**一回合总共能派几个**（累计、超了拒绝），这个是**同时跑几个**（并发、超了排队）。
- 超出的**排队**而不是拒绝：卡片复用现成的 `ToolQueued` 状态显示「等着」，有名额就开跑。拒绝仍然只由 `MaxSubagents` 触发。
- 默认 4 而不是不限：每个在跑的子智能体是独立一条模型流，限额一放开先撞上的是供应商 429（重试只在还没吐出任何内容之前生效，中途 429 那个子直接失败）。
- 这个上限是**每回合**的（一个 `runner` 一批），不是全局的，见 §4。

### 3. 并发下必须一起修的四条

1. **用量账**：子跑完直接把 token 加回父的账（`subagent.go`），两个子同时返回就丢一笔。给 `runner` 加 `usageMu` + `addUsage(u)`，写（`apply` 的每轮用量、`runChild` 的合计）和读（`finish` 的 `TotalUsage`）都走它。
2. **回合预算的查与加不是原子的**：`beginRound` 先 `roundsExhausted()` 再 `AddRound()`，两个子并发可能一起通过检查、一起加数，超出 `MaxRounds`。加 `TurnBudget.TakeRound(limit) (round, ok)`（照 `TakeToolCall` 的写法），把 `beginRound` 改成「决定能不能跑 + 占一个轮次号」一步完成。注入消息买的那一轮、收尾轮仍然按原语义越过上限取号（那是顶层运行器独有的路径，子不吸收注入）。
3. **界面翻译器只记一个思考块**：`internal/ai/backends/builtin/translate.go` 的 `reasoningOpen bool` + `reasoningParent string` 同一时刻只支持一个打开的思考块；两个子的思考交错时会被反复关掉又重开，两边的思考碎成渣。改成按父调用 id 记的集合（`map[string]bool`），每个块只被它自己父的转换关掉。累加器（`internal/ai/accumulate.go`）本来就按父过滤、前端的归组也按父 id，不用改。
4. **并发名额的排队发生在批次调度里**：`runBatchConcurrently` 把 `task` 调用与其它调用分开——其它调用照旧全部立刻开跑，`task` 走一个大小为 `ParallelSubagents()` 的名额池；超出的调用先发 `ToolQueued` 的 args 事件（卡片显示「等着」），拿到名额再发普通的 args 事件（清掉排队状态）。名额是**批次级**的限制：父一个回合同时只有一批工具在跑，且 `maxSubagentDepth = 1` 让子不能再派子，所以总并发就是这批并发。
5. **`MaxSubagents` 名额与子序号由调度方按请求顺序预留**（`reserveSubagentSlots` → `runner.subagentSlots`，`taskTool.Run` 用 `takeSubagentSlot` 取）：`TakeSubagent` 是先到先得，若让每个 `task` 在自己的 goroutine 里取号，谁被拒就取决于调度顺序——上限 2 的一批 3 个可能拒掉第 1 个、跑后两个；而子序号又拼进前缀缓存键（`<父 id>/sub-N`），同一个任务的缓存键会抖。预留发生在任何 task goroutine 启动之前，顺序与模型写出的顺序一致，也与串行批次的老行为一致。
6. **并发批的工具 goroutine 加 panic 兜底**（`executeToolSafely`）：`Run` 自己的 recover 只盖住驱动循环那条 goroutine，批次里的调用各跑在自己的 goroutine 上；`task` 现在是那条路径上代码量最大的一个，一个 panic 不兜就会把整个 ClawBench 进程带走。转成该调用的错误结果（`refuseTool` 发 args+end 收卡片）。

不动的两块，已核对：模型客户端（`internal/agentcore/llm`）建好后共享字段不再变，`http.Client` 可并发；凭证脱敏器 `secretredact.Registry` 自己带锁且有并发测试，摘要器闭包只用这两样。

### 4. 接受的代价

- **两个子同时改同一个文件**：机制不再挡住，靠提示词让模型划范围。失败表现是后写者胜、两份报告互相矛盾。与 Claude Code 的 Task 同一类取舍。
- **父的只读工具与子并发**：`[task, read]` 这种混批也一起并发，父的 `read` / `grep` 可能看到子正在写或改的文件（读到写到一半的内容或旧内容）。不接受这条就得把含 `task` 的批次整批串行，那「读一下 + 派两个子」这种最常见的用法就没法并行了。机制的边界仍是：含 `edit` / `write` / `bash` / MCP 工具的批次整批串行。
- **429**：并发抬高瞬时并发；主要缓解是默认上限 4。**这个上限是每回合的**（一个 `runner` 的一批），不是全局的：多个会话 / 群聊里多个智能体同时跑时，总在跑的子智能体是各自上限之和。
- **成本**：并行不减 token，只压时间，瞬时可能到 N 倍。每个子有自己独立的前缀缓存键（一期如此），且名额与序号按请求顺序预留后同一位置的子键稳定（`sub-1`、`sub-2`…），命中率不会变差。
- **界面**：N 张 `task` 卡片同时转、内容交错归到各自卡片下，数据层已支持；排队中的卡片显示 `ToolQueued`。

## 要动的文件

| 位置 | 改什么 |
|---|---|
| `internal/agentcore/subagent.go` | `taskTool` 声明 `ParallelSafe() true`（重写 `parallel.go` 的注释）；提示词三条；`<role>` 加一句；用量合计走 `addUsage`；`reserveSubagentSlots` / `takeSubagentSlot`（名额按请求顺序预留） |
| `internal/agentcore/tools/parallel.go` | 注释改成「子智能体也并发安全，安全由批次规则 + 并发上限承担」 |
| `internal/agentcore/budget.go` | `TakeRound(limit)` |
| `internal/agentcore/run.go` | `beginRound` 返回 `(round, ok)` 并原子占用轮次；`runner.usageMu` + `addUsage` + `usageTotal`；`runBatchConcurrently` 的 task 名额池、排队播报与 `reserveSubagentSlots` 调用；`runner.subagentSlots`；`executeToolSafely`（并发批 panic 兜底）；`announceQueuedCall` 单条版；收尾提示改说法 |
| `internal/ai/backends/builtin/translate.go` | 打开的思考块改为 `map[string]bool`，按父关闭 |
| `internal/ai/interface.go` | `ToolCall.Queued` 的说明：现在也会是「等并发名额」 |
| `internal/model/toolpolicy.go` | `MaxParallelSubagents` + `DefaultParallelSubagents` + `ParallelSubagents()` + 归一化 + Equal + 校验 |
| `internal/mcpserver/tools_agent.go` | `ToolPolicyView` / `ToolPolicyPatch` / 合并表加 `maxParallelSubagents` |
| `internal/api/openapi.yaml` | agent 的 `tool_policy` 说明补字段与默认值 |
| `web/src/components/settings/AgentToolPolicySection.vue`、`web/src/composables/useAgents.ts`、`web/src/utils/agentCapabilities.ts`、`web/src/i18n/locales/{zh,en}.ts` | 设置输入框 + 类型 + 文案；默认值 `DEFAULT_PARALLEL_SUBAGENTS` 只在前端一处，占位符与说明都用它 |
| `docs/plans/2026-11-21-builtin-subagent-design.md` | 「一期不做 → 并行」一行指向本文 |

## 测试

- **并发真的发生**（`TestExecuteTools_SubagentBatchRunsConcurrently`）：两个 `task` 一批，两边都进到各自的模型调用才放行。用的是 `gateClient` 外部闸门（先等到两次到达再各放一个），不是断言耗时：串行批会把第一个卡在闸门上，第二个永远到不了，靠 5 秒超时失败。同一用例还断言整批没有 `ToolQueued` 事件（上限够时不该有排队的卡片）。
- **并发上限**（`TestExecuteTools_SubagentConcurrencyCapQueuesTheRest`）：上限 1 的两个 `task`，第二个的 `ToolQueued` 事件先到（带 `{description, prompt}` 参数），`noArrival`（50ms 负向检查，只可能漏报不会误报）确认它没起跑，第一个放行后第二个才开跑。
- **名额按请求顺序**（`TestExecuteTools_SubagentFanOutFollowsRequestOrder`）：`MaxSubagents = 2` 的一批 3 个 `task`，前两个拿到 `sub-1` / `sub-2`、第三个被拒且没到模型。变异验证过：去掉预留、让各自在 goroutine 里抢号，20 次跑 20 次失败（顺序错乱）；还原后 20 次全过。
- **用量不丢**（`TestSubagent_ParallelUsageIsSummed`）：三个子各报一笔用量，父的合计是之和；`-race` 下同时是锁的守卫。
- **`TakeRound`**（`TestTurnBudget_TakeRoundIsAtomic`）：40 个并发取号只有 `limit` 个成功且序号不重；同一个账本 `limit = 0` 连取 10 次都成功。
- **翻译器**（`TestTranslate_NewParentKeepsBothBlocksOpen`）：两个子交错思考时各自只开一次、只关一次；原来钉「换父就关旧块」的 `TestTranslate_NewParentClosesTheOldOne` 已按新语义改写。
- **提示词**（`TestTaskTool_PromptTeachesParallelAndSerialChoice`）：`Guidelines` 有并行与「有依赖就串行」两句、工具描述提到同一条回复、`<role>` 有并发提示。
- **降级不变**：同批 `task` + `edit` 仍走串行（`TestTaskTool_IsParallelSafe` 断 `batchParallelSafe` 返回 false；`TestExecuteTools_SequentialWhenAnyToolMutates` 覆盖 `/edit` 与 `/read` 混批）。
- **`go test -race ./internal/agentcore/ ./internal/ai/backends/builtin/ ./internal/model/ ./internal/mcpserver/`** 全绿。
