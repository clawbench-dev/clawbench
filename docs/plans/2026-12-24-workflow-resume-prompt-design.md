# 工作流续跑：接着原会话说，不重拼任务书

> 日期：2026-12-24
> 现状依据：`2026-12-09-workflow-design.md` 第 9.3 / 9.5 节、`2026-12-23-workflow-node-single-session-design.md`
> 参考：LoopForge `internal/engine/node_execute.go:1120-1143`（续跑时把提示词整段换成一句「从刚才中断处继续」+ 操作员补充，路由标签说明照旧追加）
> 状态：已实施（2026-12-24）

## 1. 要解决的问题

现在**每一次**启动节点都重拼一份完整任务书（`engine.go:237` 的 `buildNodePrompt` → `resolvePrompt` 变量替换 + `injectRouteLabels` 追加路由说明）。包括三种「同一条会话接着说」的情况：

- 节点提问 → 用户回答 → 续跑（`AnswerQuestion`）
- 服务重启把运行标成 interrupted → 用户点「继续」（`ResumeRun`）
- 点「重跑这一步」（`RetryNode`）——它复用原节点会话（`reusableNodeSession`），任务书已在上下文里

这些情况下模型的后端会话（`external_session_id`）还在，任务书已经在它的上下文里；再喂一遍整份任务书是重复的，而且会把「人工补充」这段挤到很后面。

**目标**：只有「真的新跑一次」才重拼完整任务书；「接着原会话说」只发一小段。

**顺带修掉的两个问题**：

1. `Run.Manual`（人工补充）是**内存字段，不落库**（`store.go:62-64` 注释自己写了「P3 接持久化时挪进 state_json」）。服务一重启，用户答过的话、打回意见全丢，续跑时提示词里就没有了。
2. 节点会话里看不到系统实际喂了什么。`workflow_run_nodes.input_prompt` 已经存了每轮的提示词，接口也带回了（`api.ts:119` 的 `inputPrompt`），但前端没读。

## 2. 决策表

| # | 决策 | 说明 |
|---|---|---|
| 1 | 回答提问续跑 → 短提示词 | 用户已拍板 |
| 2 | 服务重启后「继续」→ 短提示词 | 用户已拍板 |
| 3 | 手动「重跑这一步」→ 短提示词，开头说「重新执行这一步」 | 用户拍板：重跑也复用原节点会话，再拼完整任务书会让同一份任务书在上下文里出现两次 |
| 4 | 打回上游重做、循环回边、自动失败重试**不改** | 上游产出变了必须重算；自动重试本来就新开会话 |
| 5 | 续跑标记落 `state_json` | 新增 `RunState.Resume map[string]string`（节点 id → 原因） |
| 6 | 人工补充挪进 `state_json` | `Run.Manual` 删除，改 `RunState.Manual` |
| 7 | 续跑有安全边界 | 复用不到原节点会话、或它没有 `external_session_id` → 退回完整任务书 |
| 8 | 路由标签说明照旧追加 | 续跑时不追加的话，模型下一轮不再输出标签，分支就废了 |
| 9 | 节点会话视图加「查看提示词」 | 折叠入口，按轮次列出 `inputPrompt` + 复制 |
| 10 | 老数据不迁移 | `state_json` 是 JSON，缺字段按零值处理；老运行的 `Manual` 本来就没落库，无从迁移 |

## 3. 数据模型

### 3.1 `RunState` 新增两个字段（`store.go:92`）

```go
// Manual 是待拼进下一轮提示词的人工补充（打回意见 / 回答），按节点 id 存。
// 从 Run 的内存字段挪进来：不落库的话服务一重启就丢。
Manual map[string]string `json:"manual,omitempty"`
// Resume 标记某个节点的下一次启动是「接着原会话说」，值是原因：
//   "answer"  —— 用户回答了提问
//   "restart" —— 服务重启后点「继续」
//   "retry"   —— 手动「重跑这一步」
// 启动时消费掉（delete），之后照常走完整任务书。
Resume map[string]string `json:"resume,omitempty"`
```

`RunState.ensure()` 补两个 map 的初始化。`Run.Manual` 字段删除。

### 3.2 表结构不变

- `workflow_run_nodes.input_prompt`：续跑那几轮存的就是短提示词，正好反映实际发出去的东西。
- 不新增表、不新增列、不改 `ConfigVersion`。

## 4. 运行逻辑

### 4.1 短提示词长什么样

新增 `engine.buildResumePrompt(run, n, state) string`（`engine.go`，挨着 `buildNodePrompt`）：

```
<开头一句>

人工补充：
<run.State.Manual[n.ID]>

<injectRouteLabels 追加的路由说明>
```

开头一句按 `Resume[n.ID]` 的值取：

| 值 | 开头 |
|---|---|
| `"answer"` | `继续这一步。用户已回答你的提问，回答如下：` |
| `"restart"` | `请从刚才中断的位置继续执行。` |
| `"retry"` | `重新执行这一步。上一次的结果不算数，按任务要求从头做完这一步。` |

没有人工补充时省掉那一段。路由说明用现有的 `injectRouteLabels(prompt, e.routeLabels(n.ID))`，与完整任务书同一份。

**注意**：人工补充**不是冗余**。用户的回答只写进运行会话（`emitNodeUser` → `chat_history` 的 `session_id = 运行会话`），节点会话不存消息、后端 CLI 的上下文里也没有这句话。`Manual` 是这句话进入模型上下文的唯一通道，必须保留。

### 4.2 `launch` 分叉（`engine.go:237`）

```go
var prompt string
if e.useResumePrompt(run, state, nodeID) {
    prompt = e.buildResumePrompt(run, n, state)
    delete(state.Resume, nodeID)   // 消费掉，下次照常走完整任务书
} else {
    prompt, perr = e.buildNodePrompt(run, n, state)
    if perr != nil { ... }
}
```

`useResumePrompt` 三个条件全满足才为真：

1. `state.Resume[nodeID] != ""`
2. `nodeSessionForRun(e.runID, nodeID)` 拿得到会话 id，且 `nodeSessionAlive(sid)` 为真
3. `store.GetExternalSessionID(sid) != ""`（后端会话还在，续得上）

任一不满足 → 走完整任务书，并顺手 `delete(state.Resume, nodeID)`（标记已无意义）。

`delete` 之后靠后续的 `persistProgress` 落库；进程在落库前崩掉的话标记会留着，下次启动再消费一次，无害。

### 4.3 谁置位

| 入口 | 位置 | 置位 |
|---|---|---|
| `AnswerQuestion` | `service.go:704` | `run.State.Resume[nodeID] = "answer"` |
| `ResumeRun` | `service.go:560`，重置 pending/interrupted/stale 那段循环里 | `run.State.Resume[id] = "restart"` |
| `RetryNode` | `service.go:638`，同一个重置循环里 | `run.State.Resume[id] = "retry"` |
| `resetForRework`（打回） | 不改 | — |
| 循环回边 | 不改 | — |
| 自动失败重试 | 不改 | — |

`RetryNode` 里要注意：它的重置循环把节点及其**全部后代**一起重置，后代是第一次跑（没有会话），`useResumePrompt` 的条件 2/3 不满足会自动退回完整任务书，不会误用短提示词。所以整段循环统一置 `"retry"` 即可。

`ResumeRun` 里「从暂停态回到等待态」那条早退分支（`service.go:572-596`）不置位——它不启动节点。

### 4.4 人工补充落库

- `appendManual(run, nodeID, text)` 改成写 `run.State.Manual`（`service.go:944`）。
- `buildPrompt` 里 `manual: run.Manual[n.ID]` 改 `run.State.Manual[n.ID]`（`engine.go:773`）。
- `AnswerQuestion` / `resetForRework` 调用点不变（签名不变）。
- `updateRun(..., runUpdate{State: &run.State})` 已经会序列化 `state_json`，调用点都在写状态，不用额外加写。

## 5. 界面：节点会话里看提示词

### 5.1 入口

`WorkflowRunPanel.vue` 的吸顶状态条，在 `nodeChat` 分支里（「← 返回全景 · 正在与「节点名」对话」那一行）加一颗「查看提示词」按钮，点开在状态条下方展开一块面板。

### 5.2 内容

按该节点在本运行里的执行记录（`run.nodes` 里 `nodeId` 匹配的行，按 `iteration` / `execSeq` 升序）逐条列出：

- 小标题：`第 N 轮 · 第 M 次`（`iteration + 1` / `execSeq + 1`），带状态
- 正文：`inputPrompt`，等宽字体、可滚动、保留换行
- 右上角一个复制按钮

`inputPrompt` 为空的行（脚本节点、老数据）显示「这一轮没有提示词」。

### 5.3 文案

`web/src/i18n/locales/zh.ts` / `en.ts` 的 `workflow.run` 块（`zh.ts:8392` 附近）新增：

| 键 | 中文 | 英文 |
|---|---|---|
| `showPrompt` | 查看提示词 | Show prompt |
| `hidePrompt` | 收起提示词 | Hide prompt |
| `promptEmpty` | 这一轮没有提示词 | No prompt for this run |
| `promptCopy` | 复制 | Copy |
| `promptCopied` | 已复制 | Copied |
| `promptRound` | 第 {round} 轮 · 第 {seq} 次 | Round {round} · attempt {seq} |

## 6. 实施拆分

1. `internal/plugin/workflow/store.go`：`RunState` 加 `Manual` / `Resume`；`ensure()` 初始化；`Run.Manual` 删除。
2. `internal/plugin/workflow/service.go`：`appendManual` 改写 `run.State.Manual`；`AnswerQuestion` 置 `Resume[nodeID] = "answer"`；`ResumeRun` 重置循环里置 `"restart"`；`RetryNode` 重置循环里置 `"retry"`。
3. `internal/plugin/workflow/engine.go`：`buildPrompt` 读 `run.State.Manual`；新增 `buildResumePrompt` + `useResumePrompt`；`launch` 分叉。
4. `web/src/components/workflow/WorkflowRunPanel.vue`：状态条加「查看提示词」按钮 + 展开面板（新组件 `NodePromptPanel.vue` 或内联，看行数）。
5. `web/src/i18n/locales/zh.ts` / `en.ts`：第 5.3 节的文案键。
6. 测试：
   - Go：`AnswerQuestion` 后 `launch` 用短提示词且含答案；`ResumeRun` 后短提示词；`RetryNode` 后短提示词（重跑节点本人）而后代仍是完整任务书；打回 / 回边仍用完整任务书；无 `external_session_id` 时退回完整任务书；`Manual` 经 `state_json` 往返不丢；`Resume` 消费后清空。
   - 前端：提示词面板渲染（多轮列出、空提示词、复制）。
7. 文档：`docs/spec/features/workflow.md` 补两条（续跑短提示词、节点会话看提示词）；`docs/user-guide/workflow.md` 同步。

## 7. 风险

- **后端续不上**：`external_session_id` 还在但 CLI 侧会话已失效（比如 CLI 自己清理了）。短提示词会让模型手里没有任务书。缓解：第 4.2 节的条件 3 只查 id 非空，查不到「CLI 侧还在不在」；真续不上时后端会报错，节点失败，用户可点「重跑」（重跑走完整任务书）。这是可接受的失败模式，但要写进验收。
- **`Resume` 标记残留**：`delete` 后靠 `persistProgress` 落库，中间崩溃会多消费一次。无害。
- **老运行**：`state_json` 里没有 `Manual` / `Resume`，反序列化后是 nil map，`ensure()` 会补。老运行本来就没有人工补充可丢。
- **提示词面板的 `inputPrompt` 可能很长**：面板要限高、可滚动，不能把消息区挤没。

## 8. 验收

- 节点提问 → 回答 → 续跑：`workflow_run_nodes.input_prompt` 里这一轮存的是短提示词（含答案 + 路由说明），不是整份任务书。
- 服务重启后点「继续」：同上，短提示词开头是「请从刚才中断的位置继续执行」。
- 点「重跑这一步」：重跑的那个节点是短提示词（开头「重新执行这一步」），它下游被重置的节点是完整任务书。
- 打回上游重做、循环回边：仍是完整任务书。
- 重启服务后，之前答过的话还在（`state_json` 的 `manual` 里），续跑提示词里能看到。
- 节点会话视图点「查看提示词」：按轮次列出每轮实际发出的提示词，能复制。
- `go test ./internal/plugin/workflow/...`、相关 vitest、`npm run build` 通过。

## 9. 已拍板 / 仍待确认

- 已拍板：回答提问续跑、服务重启后继续、手动「重跑这一步」→ 短提示词；打回重做与循环回边不改；人工补充落库；节点会话加提示词查看。
- 仍待确认：无。
- 已落地：`store.go` `RunState.Manual` / `RunState.Resume` + `ensure()`、删 `Run.Manual`；`service.go` `appendManual` 改写 `State.Manual`、新增 `markResume`、`AnswerQuestion` / `ResumeRun` / `RetryNode` 置位；`engine.go` `resumeOpening` / `buildResumePrompt` / `useResumePrompt` / `nodePromptFor`、`launch` 分叉、`buildPrompt` 读 `State.Manual`；`WorkflowRunPanel.vue` 状态条「查看提示词」按钮 + 按轮次列表面板（含复制）；`zh.ts` / `en.ts` 六个文案键；单测 `resume_prompt_test.go`（8 例）与 `WorkflowRunPanel.test.ts`（2 例）；文档 `docs/spec/features/workflow.md`、`docs/user-guide/workflow.md`。
