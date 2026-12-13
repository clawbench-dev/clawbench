# 分叉：先收口重复，再接后端 Fork

日期：2026-12-13
状态：阶段一、二已实现（2026-12-13）；跨进程恢复仍待真实后端实测
关联：`docs/spec/core/session-lifecycle.md`、`docs/dev/acp_fork_probe_results.md`、`internal/service/fork_context.go`、`internal/ai/acp_fork_probe.go`、`internal/ai/acp_fork.go`

## 一句话

分两步：**第一步**把「分叉后怎么把历史交给新会话」这件事从三处抄写收成一处，行为一个字都不变；**第二步**在这个唯一出口里加一个分支——后端支持 ACP `session/fork` 且分叉点在末尾时，直接让后端分叉，新会话续用后端那个会话，父会话的提示词前缀还在，服务商缓存照样命中。

## 现状

### 分叉有四种组合，历史处理不一样

`ForkSessionTo`（`internal/service/continue_conversation.go:328`）按「源 × 目标」分派：

| 源 | 目标 | 历史怎么过去 |
|---|---|---|
| 单聊 | 单聊 | 复制消息行进新会话；首轮再把复制出来的历史渲染成文本注入 |
| 单聊 | 群聊 | 不复制行；源时间线渲染成背景文本存 `context_state.fork_context` |
| 群聊 | 单聊 | 同上 |
| 群聊 | 群聊 | 同上 |

后三种必须走背景文本，不是优化：群时间线的 `chat_history.agent_id` 存的是**成员行 id**，复制到新会话里解析不到成员；成员行本身又没有任何历史行可复制。

### 单聊 → 单聊 今天实际做了两件事

1. **数据库里复制一份**（`forkChatWithCopiedMessages`，`continue_conversation.go:513`）——为了让界面能看到历史。
2. **AI 侧从零开一个新会话，首轮把历史当成一大段文字塞进第一句话**（`resolveForkInjection` → `BuildForkContext`，`chat_request.go:667`、`717`）。

第 2 步就是本文要换掉的部分。它每次都要按全价重新付一遍历史文本的输入费。

### 同一个「交历史」动作，有四个使用方

不止分叉：

- 分叉（`continue_conversation.go`）
- 侧问 `/btw`（`btw.go:121`）
- 会话换项目（`session_move.go:154`）
- 群聊给每位成员喂背景（`group_orchestrator.go` 读 `GetForkContext`）

它们共用 `fork_context.go` 的渲染与预算，但**预设参数各写各的**。这是阶段一要收口的东西。

### 已有但完全没用上的能力

`session/fork` 的**探针和能力位已经存在**：

- 能力位：`AgentCapability.ForkSession / ForkSessionConfirmed / ForkSessionProbed`（`internal/ai/agent_capability.go:86-106`），读取入口 `GetForkSession`（:940）与 `GetForkSessionProbed`（:962）。
- 探针：`internal/ai/acp_fork_probe.go`，在进程 Initialize 之后随会话建立自动跑（`acp_conn_lifecycle.go:1465-1471`）。**当前判据有假阳性**：只要不是 -32601 就算支持，于是「方法注册了、实现是 `raise NotImplementedError`」的后端会回 -32603，被误记成支持。
- 实测结果（2026-12-13 用真实会话复核）：opencode、mimo、omp、hermes 真支持；kimi 是空壳（-32603，代码里 `raise NotImplementedError`）；codebuddy 回 -32601；minimax 代码里找不到 ACP 服务端实现；qoder/qodercn/trae 代码里有实现但未登录、还没实测。详见 `docs/dev/acp_fork_probe_results.md`。

**探针判据已改（2026-12-13）**：改成「先建一个真实会话，再 fork 它」，成功或返回业务错误（说明它查了会话）才算支持，-32601 和 -32603 都不算；fork 成功后删除一次性会话；每次服务启动、每个智能体只测一次，避免留下孤儿会话。

**生产代码里没有任何一处调用 `session/fork`**（只有探针的裸通道调用，`acp_pool.go:1718`）。能力位也没有暴露到 `/api/agents`，前端完全不知道。

## 阶段一：把三处重复收成一处（行为不变）

### 重复清单

| # | 重复 | 位置 | 后果 |
|---|---|---|---|
| 1 | 同一段开场/结尾文案，一处是常量、一处是字面量 | `continue_conversation.go:507-508` vs `chat_request.go:719-720` | 改一处另一处不跟着变 |
| 2 | 同一套 `ForkContextOptions` 抄了三遍 | `chat_request.go:718`、`continue_conversation.go:492`、`btw.go:130` | 前两处完全一样；第三处只差 header/footer/budget/IncludeStreaming |
| 3 | 复制消息行的循环写了两遍 | `ContinueFromExecution` 第 9 步（`continue_conversation.go:207-258`）vs `copySessionMessages`（:600-646） | 两边都是「查非流式行 → 逐条 INSERT → 回填 idMap」，逻辑等价 |
| 4 | 新建分叉会话行写了两遍 | `forkChatWithCopiedMessages:516-533` vs `forkChatWithBackground:554-563` | INSERT + `markSessionTitlePlaceholder` + `applyAgentAutoApproveDefault` + 日志 |
| 5 | 会话上限检查写了两遍 | `checkSessionLimit`（:575）vs `ContinueFromExecution` 第 7 步（:157-170） | 一个按 path 解析 id，一个已经有 id，查询体一样 |
| 6 | `ForkContextOptions` 的注释过时 | `fork_context.go:62-66` 写着「handler 路径用 header/footer，service 路径都不用」 | 实际两条路径都用（`BuildForkContext` 就带 header/footer） |

### 收口后的形状

**一个文案定义**（挪到渲染所在的文件，语义上更对）：

```go
// fork_context.go
const (
    forkBackgroundHeader = "[Below is the conversation history from before this session. Continue based on this context.]\n\n"
    forkBackgroundFooter = "[End of conversation history. Now answer the user's new question.]\n\n"
)
```

**一个预设构造函数**，差异用参数表达：

```go
// forkInjectionOptions 是「分叉/换项目」共用的预设。
func forkInjectionOptions(cutoff int64) ForkContextOptions {
    return ForkContextOptions{
        Header: forkBackgroundHeader, Footer: forkBackgroundFooter,
        CapitalizeRoles: true, PlainTextFallback: true,
        BudgetChars: model.ChatForkContextBudget, CutoffID: cutoff,
    }
}

// btwForkOptions 在共用预设上只改它真正不同的四项。
func btwForkOptions(group bool) ForkContextOptions { ... }
```

三个调用方各剩一行：

- `BuildForkContext` → `BuildForkContextWithOptions(sessionID, forkInjectionOptions(0))`
- `renderForkBackground` → `forkInjectionOptions(cutoff)`
- `BuildBtwContext` → `btwForkOptions(...)`

**一个复制函数**：`ContinueFromExecution` 第 9 步改成调用 `copySessionMessages(source, new, 0)` + `copySessionDetailTables`，删掉内联的那 50 行。

**一个建行函数**：

```go
func insertForkedSessionRow(req ForkRequest, projectID int64, backend, agentID, agentSource, modelName string) (string, error)
```

两个 `forkChatWith*` 调它，只保留各自「复制行 / 存背景」的差异。

**一个上限检查**：`checkSessionLimitByProjectID(projectID)`，`checkSessionLimit(path)` 变成它的薄包装。

### 不做的事

- 不合并「复制行」和「背景文本」两条路径。它们解决的是不同问题（界面可见 vs 群 id 不可解析），合并会把群聊的特殊性塞进单聊路径。
- 不动 `fork_context.go` 的预算/优先级算法。那套逻辑有大量注释和测试，阶段一只碰「预设从哪来」。
- 不改任何文案。`session_resume.go:118` 依赖这段前缀做 ACP 重放剥离，改字会连带改解析。

### 验证

- 现有测试全部通过即可证明行为不变：`fork_context_test.go`、`fork_session_test.go`、`group_fork_context_test.go`、`group_fork_inject_test.go`、`btw` 相关、`session_move` 相关。
- **新增一条对比测试**：同一段会话历史，分别用「分叉预设」「分叉预设 + cutoff」「btw 预设」渲染，断言前两者除 cutoff 外逐字节一致；btw 只允许在 header/footer/budget/IncludeStreaming 四处不同。这条测试是阶段一的验收物，也是阶段二改这个出口时的护栏。

### 风险

低。唯一可能出问题的是第 3 项：`ContinueFromExecution` 内联复制的错误文案是 `"failed to copy message %d"`，`copySessionMessages` 是 `"failed to copy message %d"`——一致；若测试断言了具体错误串，跑一遍就知道。

## 阶段二：后端 Fork

### 什么时候才走后端 Fork（六个条件全满足）

1. **源是单聊、目标是单聊**（群相关组合没有可 fork 的后端会话）。
2. **目标 agent 与源 agent 相同**（用户没在分叉对话框里换 agent）。后端会话属于源 agent 的进程，换 agent 就没有可 fork 的对象。
3. **分叉点在末尾**。`session/fork` 没有「只到第 N 条」的参数，它只能从后端当前状态分叉。判定：`cutoff == 0` 且时间线没有流式行，或 `cutoff >= 该会话最大消息 id`。
4. **源会话没有正在跑的一轮**（`IsSessionRunning(sourceID)` 为假）。会话忙时对它发 fork 语义不清，也可能被后端拒绝。
5. **能力位确认支持**：`GetForkSessionProbed(agentID) && GetForkSession(agentID)`，且结果必须来自**本次进程**的探测（重启后要等新建一个会话再探一次）。刻意不用「仅宣告」的值：宣告与实现两个方向都会骗人（opencode 宣告且真支持；kimi 不宣告且是空壳；minimax 宣告但代码里没有服务端实现）。没测过的保持走老路，等探针落地。
6. **源会话有 `external_session_id`**（后端那边确实存在这个会话）。

任何一条不满足 → 走今天的「复制行 + 首轮注入文本」，行为不变。

### 分叉时的流程

```
ForkSessionTo
  ├─ 六个条件不满足 ──────────────→ forkChatWithCopiedMessages（今天的行为）
  └─ 全满足
       ├─ ai.ForkSessionFrom(ctx, agent, 源会话, cwd)      // 见下
       │     ├─ 失败 ───────────────→ 记日志，回落 forkChatWithCopiedMessages
       │     └─ 成功，拿到 forkedID
       └─ insertForkedSessionRow(..., external_session_id = forkedID)
             + copySessionMessages（界面仍要看到历史）
             + copySessionDetailTables
```

`ai.ForkSessionFrom` 的实现要点：

- 用 `ACPConnManager.GetOrCreateConn(ctx, agent, 源 clawbench 会话, cwd)` 拿到源会话的连接。进程可能已经被空闲回收，这里会拉起并 resume 源会话——**分叉会从「瞬间」变成「几秒」**，这是这个方案的主要体感代价。
- 在连接上新增 `ForkSession(ctx, cwd)`：构造 `acp.UnstableForkSessionRequest{Cwd, SessionId: 源 acpSID, McpServers}`，调 SDK 的 `UnstableForkSession`，返回 `resp.SessionId`。
- **不改连接自己的 `acpSID`**：连接仍然属于源会话，fork 出来的 id 只是返回值。
- 超时单独给（建议 60s 起，按有没有 MCP 服务器分档，复用 `newSessionTimeout` 的思路）；整体加一个上限（建议 20s）后回落老路，避免用户对着转圈等一分钟。
- `session/fork` 在协议里是 **UNSTABLE**，字段可能变；SDK 已 fork 进仓（`third_party/acp-go-sdk`），升级时只改 `schema/`。

### 新会话首轮怎么接上

不需要新机制：`external_session_id` 就是「这个 clawbench 会话对应后端哪个会话」。

- 新会话首轮 `BuildChatRequest` 读到 `resolvedExtID != ""`，`resolveForkInjection` 不会注入文本（它的条件是 `extID == ""`）。
- `GetOrCreateConn` 会从 DB 预填 `acpSID`（`acp_pool.go:520`），随后 `ensureAliveWithSession` 走 resume/load，把新进程接到 fork 出来的会话上。
- 后端分叉天然带着父会话的配置（模型、模式），新会话不要再用空值去 re-apply，否则会把父会话的设置冲掉。

### 三个硬问题

#### 1. 跨进程恢复——**必须先实测，这是方案成立的前提**

fork 是在源会话的进程里做的；新会话的首轮在**另一个进程**里 resume 这个 fork 出来的 id。这跟「崩溃后恢复」是同一类操作，但没有人验证过 fork 出来的 id 能不能跨进程恢复。

- 已知的反例类型：`BackendSpec.ACPResumeIsProcessLocal` 标记的后端（如 openclaw 的桥），resume 只认当前进程创建的 id，跨进程必须走 load。这类后端即使 fork 成功，新会话也接不上。
- 建议的 gate 追加一条：`spec.ACPResumeIsProcessLocal` 为真时，只有 `spec.ACPLoadSession` 也为真才允许后端 fork；否则直接走老路。
- **落地前必须用真实后端跑一遍**：建会话 → 聊几轮（埋一个只有对话里才有的暗号）→ fork → 杀掉父进程 → 在新进程里续 fork 出来的会话 → 问暗号。答得出来才算通。opencode、mimo、omp、hermes 各跑一次（kimi 已确认是空壳，不用跑）。
- 如果实测发现某些后端 fork 出来的 id 只能在本进程用，就把它们从 gate 里排掉（用能力位表达，不写 `if backend == "xxx"`）。

#### 2. MCP 注入多出第五条路径

`AGENTS.md` 写死：MCP 注入有**四条**建会话路径（new / load / resume / SyncLoadSession），漏一条表现为「进程重启后工具消失」。`session/fork` 是**第五条**。

- fork 请求要带 `McpServers`，且必须和另外四条用同一个来源（`c.mcpServersForSession()`），不能另拼一份。
- 验收：fork 出来的会话里，让模型调用一个只有 MCP 才提供的工具。

#### 3. 失败降级——不能变成「悄悄失忆」

最坏的情况不是 fork 失败（失败会回落老路，没事），而是 **fork 成功了、首轮却 resume 不上**：此时 `external_session_id` 有值，文本注入被跳过，后端又新建了一个空会话——用户看到一条「会话已重置」的警告，历史全丢。

处理办法（二选一，推荐 A）：

- **A. 带一份「只在被迫新建时用」的备用文本**：分叉成功后，新会话首轮构建请求时，除了 extID 之外，再渲染一份背景文本挂在 `ChatRequest.ForkContext` 上，并加一个 `ForkContextOnFreshSession bool`。ACP 侧正常 resume 时**丢弃**它；只有走到 `shouldStartFreshSession`（`acp_backend.go:76`）那条被迫新建的分支时才拼进 prompt。渲染是本地 CPU，不花 token。
- B. 加一个 service → ai 的回调，在被迫新建时按需渲染。省一点 CPU，但多一个全局钩子，不如 A 干净。

无论哪种，都要在被迫新建时清掉这个标记，避免下一轮再塞一遍。

### 明确不做

| 不做 | 原因 |
|---|---|
| 带回溯点的分叉走后端 fork | `session/fork` 没有 cutoff 参数，后端只能从当前状态分叉；硬做会让用户以为分到了第 50 条，实际拿到全部 |
| 换 agent 的分叉走后端 fork | 后端会话属于源 agent 的进程，换 agent 没有可 fork 的对象 |
| 群聊相关组合走后端 fork | 群时间线在 ClawBench 这边，后端没有对应会话 |
| 给后端 fork 加「兼容重试」（去掉 mcpServers 再试一次之类） | 非标输入快速失败、回落老路即可，不做强行兼容 |
| 为 CodeBuddy 单独回退到 CLI `--fork-session` | 实测它的 ACP 适配器对 `session/fork` 回 -32601（2026-12-13，2.189.0），但 CLI 有 `--fork-session`、包里也有内部 `forkSession` 实现，只是没挂到 ACP 请求表。CLI 传输已退役，为一家的 fork 重开一条 CLI 路径不划算；等它的适配器开放，探针会自动把能力位翻成 true |
| 在界面上标「本次分叉用了后端 fork」 | 用户不关心实现；日志里记一条就够 |

### 改动清单

| 文件 | 改什么 |
|---|---|
| `internal/ai/acp_pool.go` | 新增 `(*ACPConn).ForkSession(ctx, cwd) (string, error)`（typed 调用 + MCP + 超时）；新增 `ForkSessionFrom(...)` 供 service 调用 |
| `internal/service/continue_conversation.go` | `ForkSessionTo` 加六个 gate 与分支；新增 `forkAtEnd`；`insertForkedSessionRow` 带 `external_session_id` |
| `internal/service/chat_request.go` | 后端 fork 的会话首轮设置 `ForkContext` + `ForkContextOnFreshSession`（降级用） |
| `internal/ai/interface.go` | `ChatRequest` 加 `ForkContextOnFreshSession bool` |
| `internal/ai/acp_conn_state.go` | `buildPromptBlocks` 按该标记决定是否拼 ForkContext |
| `internal/handler/agent.go` | `acpState` 加 `forkSession` / `forkSessionProbed` |
| `internal/api/openapi.yaml` | 分叉接口描述补「后端原生分叉」分支；agent 能力字段补两项 |
| `internal/service/fork_context.go` | 阶段一的收口 |
| `internal/handler/chat_session.go` | 不变（`writeForkInjectionNotice` 以 `fork_context` 是否为空为准，后端 fork 不写背景，自然不会误报） |

### 测试

- **gate 表驱动**：六个条件各造一个不满足的会话，断言全部回落老路；全满足时断言调用了 `ForkSessionFrom`（用接口替换）。
- **分叉点判定**：末尾、最后一条消息、中间、流式行在末尾四种情况。
- **失败回落**：`ForkSessionFrom` 返回错误 → 仍生成可用的分叉会话，且带背景文本。
- **降级注入**：模拟首轮 resume 失败 → prompt 里出现背景文本；resume 成功 → prompt 里没有。
- **MCP**：断言 fork 请求里的 `mcpServers` 与 `session/new` 用的是同一个函数产出。
- **能力位**：未测过 / 测过为假 / 测过为真三种情况下 `acpState.forkSession` 的取值。
- 阶段一那条「三套预设渲染一致」的对比测试继续保留。

### 验收

1. 在不支持 fork 的后端（codebuddy）上分叉：行为与今天逐字节一致，历史仍在。
2. 在支持 fork 的后端（opencode / mimo / omp / hermes）上从末尾分叉：新会话首轮**不出现**「Below is the conversation history…」那段文本；日志里能看到 fork 成功。
3. 同一个后端，从中间某条消息分叉：仍然出现那段文本（走老路）。
4. fork 后杀掉源进程，新会话仍能接着聊（跨进程恢复实测通过）。
5. fork 出来的会话里 MCP 工具可用。

## 接口与前端

- `GET /api/agents` 的 `acpState` 增加 `forkSession` 与 `forkSessionProbed`。前端暂时可以不用；它的价值是排查「为什么这次没走后端 fork」。
- 前端**不需要新增入口**：现在只有「在某条消息上点分叉」，而最后一条消息就是「从当前处分叉」。等以后真的需要「不选消息、直接分叉当前会话」时再加。
- 分叉按钮已有 busy 反馈（`startBusy('fork')`），后端 fork 变慢时用户能看到转圈，不需要新交互。

## 落地顺序

1. **阶段一（1 个 PR）**：收口三处重复 + 对比测试。不改变任何行为。
2. **探针判据（已完成，2026-12-13）**：用真实会话 fork，-32601/-32603 不算支持；每智能体只测一次，成功后删除一次性会话。
3. **探针补测（独立动作）**：把 `docs/dev/acp_fork_probe_results.md` 里仍未测的后端补上（需先登录）；重点补 claude、codex、cursor 这三个主力，以及代码里已有实现的 qoder、qodercn、trae。
4. **跨进程恢复实测**：opencode / mimo / omp / hermes 各跑一次「fork → 杀进程 → 新进程续聊 → 问暗号」。结果决定 gate 是否要再收紧。
5. **阶段二（1 个 PR）**：gate + 调用 + 降级 + 能力位暴露 + 测试。
6. **文档同步**：`docs/spec/core/session-lifecycle.md` 的分叉段、`docs/spec/core/chat-flow.md` 的 fork 注入段、`docs/dev/acp_fork_probe_results.md` 补一句「已接入」。

## 实现记录（2026-12-13）

**阶段一**

- 开场/结尾文案、三套渲染参数、复制消息循环、建分叉会话行、会话上限检查、过时注释，六处全部收口。
- 新增 `TestForkInjectionOptions_SharedPreset`（预设值钉死）与 `TestForkContextEntryPoints_RenderTheSameHistory`（分叉与侧问去掉信封后逐字节一致）。

**阶段二**

- `internal/ai/acp_fork.go`：`ForkSessionFrom` + `(*ACPConn).ForkSession`，带 `mcpServers`；`GetOrCreateConn` 若没能恢复源会话（新开了空会话），直接报错交给服务层回落，避免 fork 一个空会话。
- `internal/service/continue_conversation.go`：`canForkOnBackend` 六个门控 + `forkChatOnBackend`。agent 侧任何失败返回 `errBackendForkUnavailable`，自动回落复制路径；agent 侧成功后的本地写失败则报错，不重复建会话。
- 降级：`context_state.fork_backend` 标记 + `ChatRequest.ForkContextOnFreshSession`。首轮 resume 成功不注入文本，被迫新建才注入；成功一轮后清除标记。
- `internal/handler/agent.go`：`acpState` 增加 `forkSession` / `forkSessionProbed`。
- `internal/api/openapi.yaml`：分叉接口描述补后端原生分支。
- 测试：ai 层 4 条（真实父会话 + MCP、空响应、无父会话、降级注入 3 个子用例）、service 层 6 条（成功、失败回落、只在末尾、源空闲、能力确认、同 agent）、handler 能力位断言。

**仍未做**

- 前端没有任何变化：现在只有「在某条消息上点分叉」，最后一条消息就是「从当前处分叉」。

**真实后端验证（2026-12-13，临时实例，独立数据目录）**

| 后端 | 后端分叉 | 新进程续上 | 模型回答 | 缓存（命中/输入） |
|---|:---:|:---:|---|---|
| opencode 2.2.7 | ✓ | ✓ `is_new=false` | ✓「紫罗兰」 | **10240 / 10472** |
| hermes | ✓ | ✓ `is_new=false`（8.0s） | ✓「青柠」 | 5632 / 17894 |
| omp | ✓ | ✓ `is_new=false` | ✗ 401 invalid api key（环境问题） | 未取得 |
| mimo | ✓ | ✓ `is_new=false`（2.5s） | ✗ `agent_no_run`（模型被 pin 到 `mimo/mimo-auto`，进程随后崩溃） | 未取得 |

结论：**四个后端的 fork + 跨进程续接都成立**；opencode / hermes 还拿到了真实的缓存命中。omp / mimo 的模型调用失败是它们自己的 provider 配置问题，与分叉无关。

**顺带修的一个前置问题**：mimo 收到它不支持的 `session/delete` 会**进程被杀**（空 stderr），而原有的删除探针在每个新进程都会发一次。现在删除探针只在「后端宣告支持删除」或 `BackendSpec.ACPDeleteSession=true`（CodeBuddy）时才跑；mimo 不再被它打死。mimo 现在仍会在模型调用时崩，但那是 `mimo/mimo-auto` 这个越权 pin 的模型问题，另案处理。

**opencode 细节**

- 建会话 → 聊一轮（暗号「紫罗兰」）→ 从末尾分叉：`session forked on backend`，新会话
  `external_session_id=ses_d91068ae...`，`context_state.fork_backend=true`。
- 在新会话里问暗号：新进程 `ResumeSession` 成功（`is_new=false`），回答「紫罗兰」，
  没有走「会话已重置」分支；`fork_backend` 标记在成功后清除。
- **缓存命中**：这一轮输入 10472 token，其中 **10240 来自缓存**，只有 232 需要重新计费；
  对照源会话第一轮是 4480 缓存 / 5975 未命中。父会话的提示词前缀确实被复用。
- fork 调用本身耗时约 69ms（两轮短会话）；20s 上限足够，长会话待观察。

## 未决问题

1. **fork 返回的 configOptions / modes 要不要采纳？** 目前倾向不采纳：新会话继承父会话的配置，采纳反而可能把用户的当前选择冲掉。但如果某个后端 fork 后配置被重置，就需要采纳——实测时看一眼。
2. **父进程在 fork 之后立刻被空闲回收，fork 出来的会话是否已落盘？** opencode / hermes / omp / mimo 都已验证新进程能 resume（`is_new=false`）；opencode 缓存 10240/10472，hermes 5632/17894。
3. **长会话 fork 的耗时**。短会话实测约 69ms（opencode）；长会话可能要复制整份转录，20s 上限够不够待实测。
4. **要不要把「本次分叉用了后端 fork」写进系统提示行**。倾向不写，避免噪音；如果用户反馈「不知道省没省」，再加。
