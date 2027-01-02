# 工作流（Workflow）实现规格

日期：2026-12-09
状态：待评审（交互 demo 已出，代码未动）
交互 demo：`.clawbench/generated/workflow_canvas_demo.html`

本文是实现规格，不是提案。所有字段、状态、交互都按这里落地；有争议的地方写明了理由。

---

## 1. 背景与问题

ClawBench 现在只有一种多专家协作：群聊。定时任务只能跑一段提示词，跑完就结束，没有「下一步」。

要解决的问题：

- 需要一个跟群聊并列的功能入口，能编排多步骤流程
- 每一步可以用不同的专家，各自独立会话
- 要支持分支、循环、并行这些真实场景
- 执行过程要能看见，中途需要人确认或补充信息时要能介入
- 定时任务要能选一条流程来跑

## 2. 目标与非目标

**目标**

1. 画布编排：节点、连线、条件、循环上限、汇聚（全部到齐）
2. 节点可选专家和模型；一步一个会话
3. 服务端按图推进，结果确定
4. 运行以「一条会话流」呈现，节点像群成员一样发言
5. 分支、循环、并行都有硬上限
6. 定时任务可以选「跑一条工作流」

**非目标（第一版明确不做）**

- 子流程 / 嵌套流程
- 表达式引擎（条件只做声明式的几种）
- 多执行机、Docker 沙箱、检查点恢复
- 流程模板市场、跨项目共享
- 画布撤销/重做、框选多选、小地图
- 运行中直接改图

## 3. 术语

| 词 | 含义 |
|---|---|
| 流程 | 一张图：节点 + 边 + 画布坐标 |
| 节点 | 一个步骤。类型只有 `agent`（专家）和 `script`（脚本） |
| 边 | 从节点 A 到节点 B 的连线，带条件 |
| 运行 | 把一张图跑一次 |
| 轮次（iteration） | 同一节点因循环/打回被第几次执行，从 0 开始 |
| 尝试（attempt） | 同一轮内失败重试的次数，从 0 开始 |
| 跳过（skipped） | 节点不执行，但算「已结束」 |
| 过期（stale） | 被重置的旧执行记录，不再参与下游输入 |
| 节点会话 | 真正执行的那次对话，隐藏 |
| 运行会话 | 用户看到的那条流，可见 |

## 4. 参考项目取舍

筛选标准：**工作流是聊天的一种用法，不是企业 SOP 系统**。引擎只做四件事——排顺序、判分支、控上限、等人；其余放节点配置和提示词。凡是需要新增一套领域概念、一套外部协议、一套工作区管理的，一律不吸收。

| 来源 | 吸收 | 不吸收 |
|---|---|---|
| ekko-studio | 画布交互、上游产出拼进下游、边判定留痕（简化成一行消息）、回边合法性校验（简化成两条） | 边分三类、主线视图、自动布局、质量观察旁路 |
| wemux | 执行留痕、审核态与完成态分开（我们只用「需确认」开关） | 任务单、工作区隔离、多机 |
| autowonder | 启动快照、改配置不影响在跑的、检查单放提示词、评审节点用模板 | 回执对账、显式换轮、断点续跑、检查单协议、从文档生成图 |
| LoopForge | 脚本节点、声明式条件、skipped、打回预算、过期结果、写回带编号、补充上下文限长 | 子流程、产物契约、多机沙箱、同专家排队 |

最终落进方案的只有 8 条，见第 5 节。

## 5. 决策汇总

| 维度 | 决策 | 理由 |
|---|---|---|
| 入口 | 左栏 dock 页签 `workflow` | 跟群聊并列；不塞进会话列表 |
| 编辑器 | Vue Flow 画布 | 拖拽/连线/缩放现成 |
| 图的存储 | 一张表存整张图的 JSON | 画布整体保存；加字段不改表；快照即复制 |
| 执行 | 服务端调度循环 | 确定性；不让模型决定下一步 |
| 节点类型 | `agent` / `script` | 脚本节点让「跑测试/构建」确定 |
| 确认点 | 节点上的开关，不是节点类型 | 少一种类型；确认+打回+预算挂在节点上 |
| 条件 | `when` + `route` / `default` | 声明式，够用；字段条件不做 |
| 汇聚 | 全部到齐；有上游被跳过，下游也跳过 | 一种规则，配置面板不用解释 |
| 写回 | 每次执行带递增编号，旧结果不覆盖新状态 | 超时/重试后旧执行可能晚到 |
| 图校验 | 只拦「跑不动」的结构错误；配置缺失在运行前拦 | 不评价图好不好 |
| 并行写冲突 | 不检测 | 图是用户画的；要串行就画成串行 |
| 检查单 | 写进提示词模板，不做机制 | 复杂逻辑放提示词 |
| 循环 | 回边 + `maxLoops` | 硬上限 |
| 打回 | `rejectTo` + `maxReworks` | 用完转人工 |
| 重跑 | 旧结果标 `stale` | 避免下游拿到过期产出 |
| 运行会话 | `session_type='workflow'`，可见 | 会话列表能看到进度 |
| 节点会话 | `session_type='workflow_node'`，隐藏 | 不同专家不能共用会话 |
| 主视图 | 运行会话流（群聊同款） | 执行本质是一串回合；时间线是摘要 |
| 上下文 | `{{input}}` / `{{prev}}` / `{{step:id}}`，全部限长 | 跨专家没有共享记忆 |
| 并发 | 同时最多 3 个节点 | 防止一次开十个会话 |
| 触发 | 手动 + 定时任务 | 定时只是另一个创建运行的入口 |
| 运行输入 | 手动运行不填输入；入口节点先问清楚再开工 | 输入是聊出来的，不是填表；定时任务仍用任务里配的输入 |
| 进度 | 固定分母，分子只增不减 | 分叉/循环下百分比会骗人 |

### 5.1 从参考项目吸收的 8 条

只有这 8 条进了方案，其余全部舍弃（理由见第 4 节）。

| # | 吸收 | 落在哪 |
|---|---|---|
| 1 | 写回带递增编号，旧结果不覆盖新状态 | 7.2 `exec_seq`、9.3 |
| 2 | 保存时查回边：必须指向上游、两条回边的区间不能交叉 | 8.7 |
| 3 | 边判定写一行系统消息，只写走了的那条 | 11.2 |
| 4 | 「检查」按钮：结构问题 + 配置缺失，点一条定位 | 8.7、12.3 |
| 5 | 检查单写进节点提示词模板，不做机制 | 12.4 |
| 6 | 评审节点用模板成对生成 | 12.2 |
| 7 | 人工补充单独成块、限长 8000、不重复拼 | 11.3 |
| 8 | 重跑按钮旁一句说明，不弹窗 | 12.6、12.7 |

---

## 6. 总体结构

```
┌─────────────┐      HTTP       ┌──────────────────────────┐
│ web         │ ──────────────▶ │ internal/plugin/workflow │
│ 工作流页签   │                 │  routes / store / graph  │
└─────────────┘                 │  engine（调度循环）        │
                                └───────────┬──────────────┘
                                            │ 调现有执行入口
                                            ▼
                                ┌──────────────────────────┐
                                │ internal/service          │
                                │ 会话执行 / 取消 / 广播      │
                                └───────────┬──────────────┘
                                            ▼
                                ┌──────────────────────────┐
                                │ SQLite                    │
                                │ workflows / runs / nodes  │
                                │ chat_sessions / history   │
                                └──────────────────────────┘

定时任务 ──触发──▶ 创建 workflow_runs ──▶ 同一个调度循环
```

三条边界：

- 工作流插件**不自己执行 AI**，只调 `internal/service` 的会话入口
- 运行态只有一份，在 `workflow_runs` + `workflow_run_nodes` 里，不另存内存副本
- 会话消息只在 `chat_history` 里，工作流不复制一份

---

## 7. 数据模型

### 7.1 为什么图存 JSON

三个选择：

1. 节点、边各一张表：查询方便，但保存要跨表事务，加字段要改表
2. 整张图存一个 JSON 列：保存是单行更新，快照就是复制，字段随图演进
3. 图存文件：跟数据库备份脱节

选 2。代价是「哪些流程用了某个专家」这类查询要遍历 JSON，第一版不需要。

### 7.2 三张表

```sql
CREATE TABLE IF NOT EXISTS workflows (
    id          TEXT PRIMARY KEY,
    project_id  INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    graph_json  TEXT NOT NULL,              -- 节点 + 边 + 坐标
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workflows_project ON workflows(project_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS workflow_runs (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL,
    workflow_name TEXT NOT NULL,            -- 快照里的名字，流程改名后旧运行仍显示原名
    project_id    INTEGER NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL,            -- 启动时冻结的整张图
    state_json    TEXT NOT NULL DEFAULT '{}', -- 引擎账本：边计数、返工计数、边判定
    input         TEXT NOT NULL DEFAULT '',  -- {{input}}
    status        TEXT NOT NULL,             -- 见 10.1
    wait_reason   TEXT NOT NULL DEFAULT '',  -- 等待时给人看的一句话
    trigger       TEXT NOT NULL,             -- manual | cron
    trigger_ref   TEXT NOT NULL DEFAULT '',  -- 定时任务 id（cron 时）
    session_id    TEXT NOT NULL DEFAULT '',  -- 运行会话（可见）
    total_nodes   INTEGER NOT NULL DEFAULT 0,
    done_nodes    INTEGER NOT NULL DEFAULT 0,
    skipped_nodes INTEGER NOT NULL DEFAULT 0,
    current_node  TEXT NOT NULL DEFAULT '',  -- 当前/卡住的节点名
    round         INTEGER NOT NULL DEFAULT 0, -- 当前最大轮次
    error         TEXT NOT NULL DEFAULT '',
    started_at    TEXT NOT NULL,
    finished_at   TEXT NOT NULL DEFAULT '',
    updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_wf_runs_workflow ON workflow_runs(workflow_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_wf_runs_session ON workflow_runs(session_id);

CREATE TABLE IF NOT EXISTS workflow_run_nodes (
    id           TEXT PRIMARY KEY,
    run_id       TEXT NOT NULL,
    node_id      TEXT NOT NULL,
    node_name    TEXT NOT NULL,             -- 快照里的名字
    node_type    TEXT NOT NULL,             -- agent | script
    agent_id     TEXT NOT NULL DEFAULT '',
    model        TEXT NOT NULL DEFAULT '',
    iteration    INTEGER NOT NULL DEFAULT 0,
    attempt      INTEGER NOT NULL DEFAULT 0,
    exec_seq     INTEGER NOT NULL DEFAULT 0, -- 每次执行递增；写回前核对，防止旧结果覆盖新状态
    status       TEXT NOT NULL,             -- 见 10.1
    session_id   TEXT NOT NULL DEFAULT '',  -- 节点会话（隐藏）
    message_id   INTEGER NOT NULL DEFAULT 0,-- 写进运行会话的那条消息
    input_prompt TEXT NOT NULL DEFAULT '',  -- 替换后的提示词，用于追溯
    output       TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT '',
    started_at   TEXT NOT NULL DEFAULT '',
    finished_at  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wf_run_nodes_run ON workflow_run_nodes(run_id, node_id, iteration);
CREATE INDEX IF NOT EXISTS idx_wf_run_nodes_session ON workflow_run_nodes(session_id);
```

### 7.3 图 JSON

```json
{
  "version": 1,
  "nodes": [
    {
      "id": "n1",
      "type": "agent",
      "name": "方案设计",
      "x": 240, "y": 80,
      "agentId": "claude-code",
      "model": "claude-opus-4.5",
      "prompt": "针对子项给出实现方案。\n\n{{prev}}",
      "maxRetries": 1,
      "retryDelaySec": 2,
      "timeoutSec": 1800,
      "allowQuestion": false,
      "confirm": { "enabled": false, "rejectTo": "", "maxReworks": 2 }
    },
    {
      "id": "s1",
      "type": "script",
      "name": "跑测试",
      "x": 480, "y": 80,
      "scriptLanguage": "shell",
      "script": "go test ./internal/...",
      "timeoutSec": 900
    }
  ],
  "edges": [
    {
      "id": "e1",
      "from": "n1",
      "to": "n2",
      "when": "success",
      "condition": { "type": "route", "values": ["small"] },
      "default": false,
      "label": "小改",
      "maxLoops": 3
    }
  ]
}
```

字段含义：

| 字段 | 取值 | 说明 |
|---|---|---|
| `type` | `agent` / `script` | 决定执行方式 |
| `agentId` / `model` | 字符串 | agent 节点必填；模型必须在该专家可用列表里 |
| `prompt` | 文本 | agent 节点必填，支持变量 |
| `scriptLanguage` | `shell` / `python` | script 节点必填 |
| `script` | 文本 | script 节点必填 |
| `maxRetries` | 0–5，默认 0 | 同一轮内失败重试次数 |
| `retryDelaySec` | 0–60，默认 2 | 重试间隔 |
| `timeoutSec` | 60–7200，默认 1800 | 单次执行超时 |
| `allowQuestion` | 布尔，默认 false | 允许执行中向用户提问 |
| `confirm.enabled` | 布尔，默认 false | 跑完停下等确认 |
| `confirm.rejectTo` | 节点 id | 打回目标，必须是上游 agent 节点 |
| `confirm.maxReworks` | 0–5，默认 2 | 打回预算 |
| `when` | `success`（默认）/ `failure` / `always` | 先看源节点结果 |
| `condition.type` | `none` / `route` | 再看附加条件 |
| `condition.values` | 字符串数组 | route 标签集合 |
| `default` | 布尔 | 所有条件边都没命中时走这条 |
| `label` | 文本 | 边上显示的名字 |
| `maxLoops` | 1–20，默认 3 | 这条边最多走几次 |

### 7.4 与定时任务衔接

```sql
-- scheduled_tasks 加两列
target_kind  TEXT NOT NULL DEFAULT 'prompt'  -- prompt | workflow
workflow_id  TEXT NOT NULL DEFAULT ''

-- task_executions 加一列
workflow_run_id TEXT NOT NULL DEFAULT ''
```

落地：新库写进 `internal/db/schema_init.go` 的建表语句；旧库在同一文件补幂等 `ALTER TABLE`（重复列报错就跳过）。

规则：

- `target_kind='prompt'`：现有路径一行不改
- `target_kind='workflow'`：闸门通过后创建 `workflow_runs`（`trigger='cron'`），任务提示词作为 `{{input}}`；**触发是异步的**——scheduler 只负责建运行和执行记录，运行结束后由引擎回写 `task_executions` 并发通知
- 前置脚本闸门仍先跑：失败则不触发，记一条 skipped 执行
- **「上次没跑完就跳过」不能靠 `taskRunning`**：它只覆盖 `executeTask` 这一段，工作流建完运行就返回了。要查这个任务有没有未结束的运行（`trigger_ref=task_id` 且状态是 `pending` / `running` / `waiting_*`），有就跳过

**启动注册（关键）**：`Scheduler.Start()` 会用 `model.HasAgent(task.AgentID)` 跳过专家不可用的任务（`internal/service/scheduler.go:511`）。工作流任务不填 agent，会被永远跳过。注册前判断 `target_kind='workflow'`，直接注册。

**分支位置（关键）**：放在 `executeTask` 的 `TasksDisabled()` 之后、`model.GetAgent(task.AgentID)` **之前**。工作流任务跳过 agent / backend 检查，继续走前置脚本闸门；闸门通过后创建运行并返回。不能把分支放在闸门之后——`GetAgent` 在闸门之前（`:1254`），会先 `PauseTask`。

**归属**：`taskRunning` 是 `Scheduler` 私有字段，但这不代表引擎要塞进 service。service 只暴露一个窄钩子（例如 `service.SetWorkflowTaskRunner(fn)`），插件在启动时注册；`executeTask` 到点调用它，引擎仍在 `internal/plugin/workflow`。钩子为空时记一条失败执行「工作流模块未就绪」，不静默跳过。

- 执行记录写 `workflow_run_id`，界面可跳转
- 失败通知复用任务现有开关

### 7.5 会话表

- 新增常量 `store.SessionTypeWorkflow = "workflow"`、`store.SessionTypeWorkflowNode = "workflow_node"`
- `chat_sessions` 需要能存 `workflow_run_id` 吗？不需要：`workflow_runs.session_id` 反查即可。节点会话通过 `workflow_run_nodes.session_id` 反查

**三处一起改**：`VisibleSessionTypeInClause`、`visibleSessionTypes` 切片、`SessionTypeFilterTypes` 的过滤器映射；`internal/store/session_queries_test.go` 里断言字面量 `"'chat', 'group'"` 的测试也要改。只改常量，browse 查询看不到工作流行。

**运行会话怎么建**：

- `CreateSessionWithLockedTitle(projectPath, "workflow", "流程名 · 第 N 次", "", "", "workflow", "workflow")`
- `backend='workflow'`（非 AI 后端的标识），`agent_id` / `model` 留空；列表和面板按 `session_type` 特判图标，不要按 backend 找专家
- 标题锁定，否则首条消息会把标题自动改掉

**节点会话怎么建**：

- backend / agent_id / model 用节点上选的那一套
- `session_type='workflow_node'`，标题 `流程名 · 节点名`（**2026-12-23 起**：一个节点在一次运行里一条会话，不再带「第 N 轮」，见 [`2026-12-23-workflow-node-single-session-design.md`](2026-12-23-workflow-node-single-session-design.md)）
- 建完后把 `agent_name` 更新成节点名（群成员行就是这么存的），运行面板用它显示发言人
- **它不存消息**：只做身份和连接（backend、外部会话 id、取消归属）。消息全部写运行会话——跟群成员行一样

**发言人**：`SpeakerID` 传**节点会话 id**，不是节点 id。运行面板按「节点会话 id → 节点名 + 专家」构造映射，传给消息组件；不要指望前端从节点 id 反查。

**启动恢复**：现有恢复只扫 `chat` / `group`（`internal/service/restart_resume.go:286`），`workflow` 和 `workflow_node` 天然被跳过。不需要新增排除代码，加一个测试钉住即可。

**白名单不是改一个常量就完事**，它同时驱动这些地方，逐处确认：

| 消费方 | 位置 | 期望行为 |
|---|---|---|
| 会话续接 | `internal/service/continue_conversation.go` | **排除** workflow，不能「继续这个对话」 |
| 项目活跃度 | `internal/service/project_registry.go` | 计入（运行确实是活动） |
| 会话搜索 | 会话搜索接口 | 可搜到 |
| 未读 | 无未读语义 | 不参与 |
| 输入框 | `web/src/components/chat/ChatPanelContent.vue` 只按 `agentsList` 渲染，没有按会话类型门控 | 新增门控：workflow 会话不显示输入框，改为「在卡片上回答」的提示 |

漏掉输入框这一条，用户会看到一个能打字但发不出去的框。

---

## 8. 图语义

### 8.1 节点

**agent 节点**：开一个节点会话，把替换后的提示词发给指定专家，等这一轮结束。

**script 节点**：在项目目录执行脚本。退出码 0 成功，非 0 失败。标准输出保留最后 8000 字符作为产出。不建会话。

**确认点**（节点开关）：

- 跑完先不结束，运行进入 `waiting_approval`
- 通过 → 节点算成功，继续
- 打回 → 见 8.5
- 终止 → 运行取消

**入口澄清**（agent 节点开关，一般只开在入口节点）：

- 点运行后这个节点先开口问你，可以连续追问（普通节点仍然只问一次）
- 你说「够了」的方式有两种：它自己判断（输出结束标记），或你不再回答、直接点「开始」
- 它最后一条回复的正文就是这一步的产出，后面的节点照常用 `{{prev}}` 取
- 定时触发时没人回答，这个开关自动失效：跑一轮就结束，产出就是它对任务输入的理解

### 8.2 边的判定

一条边按顺序判断，任一步不满足就是「没走」：

1. `when` 匹配源节点结果：`success` 看成功，`failure` 看失败，`always` 不看
2. `condition.type`：
   - `none`：通过
   - `route`：源节点本轮提交的标签在 `values` 里
3. `default` 边只在「同一源节点的所有非 default 边都没命中」时走

没有边命中且没有 default → **源节点失败**，错误写明「没有命中任何出边，可用标签：a, b」。

### 8.3 就绪、汇聚、跳过

一条边只有两种状态：走了 / 没走。

节点就绪条件：

1. 只看**已经结束的源节点**的入边；源还没跑的边不参与判断
2. **环里的边不参与「等所有上游到齐」**：判断方法是「这条边的目标能不能走回源」，能走回就是环里的边。只按「源是不是目标的子孙」判断会把环里的两条边都误判成回边，导致正向那条也被忽略，节点永远不就绪
3. 环里的边仍然能激活节点：它被走通时，目标重新进入
4. 这些已判定的入边里，至少一条走了
5. 只要有一个已结束的上游是 `skipped`，这个节点也 `skipped`（汇聚只有一种规则：全部到齐，且没有上游被跳过）

回边的源跑完并走了之后，会把已经结束的目标**重新激活**（状态回 pending，轮次 +1）。

不满足 2 或 3 → 节点标 `skipped`。

跳过向下传播：节点 skipped → 所有出边记为「没走」→ 继续判定下游。

**跳过不是终态**：后续轮次里如果有新的入边被走（比如循环后评审通过了），被跳过的节点要重新激活，写一条「重新进入」的系统消息，原来的跳过消息标灰。

判定表（入边全部已判定）：

| 走了的入边 | 有 skipped 上游 | 结果 |
|---|---|---|
| 0 条 | — | skipped |
| ≥1 条 | 否 | 就绪 |
| ≥1 条 | 是 | skipped |

### 8.4 循环

**回边**就是「目标能走回源」的边（和 8.3 第 2 条同一个判断），没有单独的边类型。`maxLoops` 是这条边在整个运行里最多被走几次。

- 每走一次计数 +1，记在 `state_json`
- 超过上限 → 运行失败，错误写「边 e3 超过循环上限 3 次」
- 回边目标节点重新执行时，`iteration` +1

不做「循环节点」这种类型。

### 8.5 打回

确认点打回时（必须填意见，可附文件）：

0. 先取消还在跑的后代节点会话（并行时可能有），等它们收尾，再重置。否则它们继续烧 token，结果回来又被 `exec_seq` 丢掉
1. 重置范围 = `rejectTo` 节点 + 它的**所有后代**（不是整条下游，旁支不动）
2. 只重置当前轮（`iteration` 等于本轮）产生的记录；更早的记录本来就是 stale
3. 这些记录标 `stale`，节点状态回 `pending`
4. `rejectTo` 节点的返工计数 +1（记在 `state_json`）
5. 返工次数超过 `maxReworks` → 运行转 `waiting_approval`，等人决定「继续 / 中止」
6. 选「继续」不清零返工计数，但允许人工放行一次；再打回就直接失败，不再自动重跑
7. 意见拼进被打回节点下一轮的提示词；附件作为该轮的附件

约束：`rejectTo` 必须是当前确认节点的**祖先**，且类型是 agent。

### 8.6 过期

- 重置下游时旧记录标 `stale`，不删除
- `{{step:id}}` 只取最新一条非 stale 的产出
- 运行会话里 stale 的消息灰显，标「已作废（第 N 轮）」
- **已写入项目目录的文件不回滚**，打回确认框里必须写明这一点

### 8.7 保存时与运行前的校验

分两层，别混。

**保存时：只拦「图跑不动」的结构错误**

- 节点 id 唯一、边 id 唯一
- 边的 from/to 必须存在
- 至少一个入口节点（没有入边）
- 所有节点从入口可达
- `confirm.rejectTo` 必须是祖先 agent 节点；`maxReworks` 0–5
- 同一源节点的 `route` 标签不能重复（一个标签只能挂在一条出边上）
- 同一源节点最多一条 `default` 边
- `maxLoops` 1–20
- **回边必须指向上游**：目标节点必须是源节点的祖先（也就是「从目标能走回源」），否则拒绝（提示「这条线不是回边，是成环」）
- **两条回边覆盖的节点不能部分重叠**：完全相同、或一条包含另一条可以；交叉不行。交叉的两个循环会互相重置，永远退不出去
- 规模上限：节点 ≤ 50，边 ≤ 100
- 图 JSON 的未知字段直接拒绝（拼错的字段名不要静默忽略）

**运行前：配置缺失**

- agent 节点：专家还在、模型还在该专家的可用列表里、`prompt` 非空
- script 节点：语言是 shell/python、脚本非空
- 定时任务绑定的流程还在、同项目

配置缺失不拦保存（用户可能只是临时删了专家），但点运行/定时触发时拦。

**「检查」按钮**：把两层合成一张清单，随时可点；每条带节点/边 id，点一下定位。有配置缺失也能保存，只是不能运行。

---

## 9. 执行引擎

### 9.1 状态机

**运行状态**

| 状态 | 含义 | 可转到 |
|---|---|---|
| `pending` | 已创建未开始 | running / cancelled |
| `running` | 调度中 | waiting_input / waiting_approval / succeeded / failed / cancelled / interrupted |
| `waiting_input` | 等用户回答 | running / failed（超时）/ cancelled |
| `waiting_approval` | 等用户确认 | running / failed（超时）/ cancelled |
| `succeeded` | 全部结束 | — |
| `failed` | 失败 | — |
| `cancelled` | 用户取消 | — |
| `interrupted` | 进程重启 | running（继续）/ cancelled |

**节点状态**

| 状态 | 含义 |
|---|---|
| `pending` | 未开始 |
| `running` | 执行中 |
| `waiting_input` | 停在提问上 |
| `waiting_approval` | 跑完等确认 |
| `succeeded` | 成功 |
| `failed` | 失败 |
| `skipped` | 不执行，算结束 |
| `stale` | 被重置的旧记录 |
| `interrupted` | 进程重启时正在跑 |

### 9.2 调度循环

```
启动：
  校验输入 → 存快照 → 建运行会话 → 所有节点 pending → 入口节点就绪

循环：
  1. ready = 所有就绪节点
  2. 取前 (3 - running 数) 个，标 running，异步执行
  3. 等任意一个结束（成功/失败/等待）
  4. 写节点结果（先核对 exec_seq）→ 判定出边 → 更新下游（可能级联 skipped）
  5. 若节点进入等待 → 运行转 waiting_*，暂停调度
  6. 没有 running 且没有 ready → 结束
      全部 succeeded/skipped → succeeded
      有 failed 且无失败分支可走 → failed
```

一次运行只有一个调度者。节点之间不互相调度。

### 9.3 单节点执行

**agent 节点**

不要另写一套「把节点输出镜像到运行会话」的层——群聊已经有现成的。按这个顺序：

1. 解析变量，得到 `input_prompt`（存库）
2. 建节点会话（`workflow_node`），标题 `流程名 · 节点名`，`agent_name` 写节点名。它只做身份和连接，不存消息。**2026-12-23 起同一节点同一运行只建一次、后续轮次复用**（见 [`2026-12-23-workflow-node-single-session-design.md`](2026-12-23-workflow-node-single-session-design.md)）
3. 起一个带超时的 ctx，登记到会话运行态：

```go
ctx, cancel := context.WithTimeout(runCtx, nodeTimeout)
service.RegisterExternalExecution(ctx, cancel, nodeSessionID)
defer service.SetSessionRunning(nodeSessionID, false, true)
```

不登记的话，取消是空操作（`session_runtime.go:776`：没有 runner 就没有可中断的执行）。

4. 调 `service.RunTurn`，参数：
   - `Ctx` = 上面的 ctx
   - `SessionID` = 节点会话
   - `TimelineSessionID` = 运行会话
   - `SpeakerID` = **节点会话 id**
   - `AgentID` / `BackendName` / `ChatReq` 用节点选的专家和模型，`BuildChatRequest` 组装
   - **必须修正 resume**：节点会话的 chat_history 是空的，`BuildChatRequest` 里的 `SessionHasAssistant` 会判 false，第二轮（回答提问）会开新会话、丢上下文。群成员行就是靠 `applyMemberResumeOverrides` 按 `external_session_id` 强制 resume。把它和 `resolveIsACP` 导出成一个公共函数，节点回合在 `BuildChatRequest` 之后调用
   - `Mode`：`allowQuestion ? ModeInteractive : ModeScheduled`
   - `SuppressRecommendation: true`（否则每个节点跑完都弹一次推荐）
   - `DrainOnFinalize: true`（收尾时把晚到的工具事件排干）
5. `RunTurn` 会把流式占位消息建在**运行会话**、把流式事件广播到运行会话、用 `SpeakerID` 做归属。返回的 `MsgID` 就是 `workflow_run_nodes.message_id`
6. **每个节点结束要自己发 `stream_finalize`**（按该节点的消息 id），前端才会收起这个气泡；`done` 只在整条运行结束时发一次。群聊就是这么做的（`group_orchestrator.go:2468`）。漏了前者气泡一直转，发错后者第一个节点跑完整条运行就被当成结束
7. 在运行会话补一条「步骤开始」系统消息（写库 + 广播，见 11.2）
8. 回合结束：
   - 停在提问上 → `waiting_input`（入口澄清节点可以多轮；普通节点只允许一次）
   - 正常结束 → `succeeded`，产出写入
   - 报错 → `failed`

**怎么知道停在提问上**：执行器在把提问标签转成卡片时置一个 `Asked` 标记（`RunResult` / `TurnResult` 各加一个布尔），工作流据此转 `waiting_input`。不要靠解析消息猜——提问卡片在 DB 里的 `done` 语义不等于「用户还没回答」。

**为什么 Mode 要分**：提问卡片只在 `ModeInteractive` 下才会被转换（`internal/service/session_executor.go` 的 `postProcessBlocks`）。`ModeScheduled` 下提问标签会被忽略，所以不允许提问的节点用 Scheduled，允许的用 Interactive。

**script 节点**

直接复用 `service.RunTaskScript(ctx, script, projectDir, timeout)`：

- 它已经处理 Unix `-c` / Windows `cmd /C`、进程组杀、输出截断
- 退出码 0 → `succeeded`，stdout 尾部作为产出
- 非 0 / 超时 → `failed`
- 运行会话写一条「脚本」消息：命令、退出码、输出摘要

**写回校验（两种节点共用）**

每次执行分配一个递增的 `exec_seq`。写回必须是一条条件更新，不是「先读再写」：

```sql
UPDATE workflow_run_nodes
SET status=?, output=?, error=?
WHERE id=? AND exec_seq=? AND status IN ('running','waiting_input','waiting_approval')
```

受影响行数为 0 就丢弃，不写库、不广播。原因：节点超时被取消、重试又开了一轮、或者进程重启后人工点继续，旧执行可能晚一步回来。没有这道校验，旧结果会把新状态覆盖成「成功」。

### 9.4 失败与重试

1. `attempt < maxRetries` → 等 `retryDelaySec` 秒，新开节点会话重试（不复用半截上下文），`attempt +1`，`exec_seq` 换新（这是 2026-12-23 之后唯一会新开节点会话的情况，见 [`2026-12-23-workflow-node-single-session-design.md`](2026-12-23-workflow-node-single-session-design.md)）
2. 重试用完 → 看有没有 `when=failure` 的出边
3. 有 → 走失败分支
4. 没有 → 运行失败

### 9.5 人在环里

三种等待：

| 场景 | 触发 | 运行状态 | 用户看到 | 继续方式 |
|---|---|---|---|---|
| 入口澄清 | 入口节点开了「先聊清楚」 | `waiting_input` | 它先开口问，你直接在输入框里回 | 继续聊，或它说够了自动往下走 |
| 执行中提问 | 节点 `allowQuestion=true` | `waiting_input` | 运行会话里一张提问卡片 | 在卡片上回答 |
| 跑完确认 | 节点 `confirm.enabled=true` | `waiting_approval` | 运行会话里一张确认卡片 | 通过 / 打回 / 终止 |

#### 9.5.1 入口澄清

**为什么不做运行输入框**：工作流跑起来就是一条会话，输入应该是聊出来的。点「运行」直接开始，入口节点带着自己的提示词开口问，你像群聊一样回它——不再有「先填一段文字再跑」的表单。

**节点怎么标**：agent 节点上一个 `clarify` 开关（默认模板的第一步打开）。它同时意味着：

- 这个节点可以**连续提问**（普通节点仍是最多一次，防死循环）
- 它的第一次执行不带用户输入，提示词就是它的开场白
- 它结束后，产出（最后一条回复的正文）就是本次运行的「材料」

**聊到什么时候算够**：

1. 模型在回复里输出结束标记 `<clawbench-clarify-done/>`，引擎去掉标记、把这个节点标成功，继续走下一条边；
2. 你想提前收工就直接说「可以开始了」——提示词要求它听到这句就输出标记，不再追问；
3. 兜底：最多 5 轮（含开场），到顶自动结束，避免无限追问。

**答案走哪**：运行会话在 `waiting_input` 时把输入框放出来（其余时间禁用并提示「等它停下来再说话」）。发送走的还是现有的「回答」通道：消息写进运行会话（作为你的消息），并作为这个节点下一轮的输入。节点会话只存连接不存消息，所以多轮上下文靠两件事：外部 CLI 自己的会话，以及引擎在提示词里累加的「人工补充」块（见 11.3）。

**定时任务**：没人回答，`clarify` 开关自动失效——节点按普通节点跑一轮就结束，任务里配的输入就是它的材料。任务表单那个输入框保留，它只在定时任务里有意义。

**输出就是材料**：不另存「澄清文档」。这个节点的产出会作为 `{{prev}}` 传给下游；同时写进 `run.Input`，让 `{{input}}` 也能取到，二者一致。

**默认不允许提问。** 定时跑没人看着，一问就卡死。没开 `allowQuestion` 的节点，提示词里明确要求「信息不足按最合理假设继续，并在产出里说明假设」。

**怎么判断停在提问上**：执行器返回 `Asked=true`（见 9.3）。是 → `waiting_input`，不写产出、不推进；不是 → 正常结束。

**前提**：只有 `allowQuestion=true`（或 `clarify=true`）的节点会用交互模式执行，提问才会被识别。没开的节点跑在定时模式，提问标签会被直接忽略——提示词里也不能让它问。

**回答**：入口澄清直接在输入框里打字（见 9.5.1）；普通节点的提问在卡片上选/填。答案只写运行会话（作为你的消息）。续跑时新起一轮，提示词里带上「原问题 + 你的回答 + 继续完成这一步」——不要指望节点会话里有上一轮：节点会话只存身份和连接，消息都在运行会话。外部 CLI 能靠自己的会话记住，内置智能体没有外部会话，不带就会丢上下文。

**只有一份卡片**：提问卡片就在运行会话那条消息里，节点会话不存消息，所以不存在「两份卡片」的问题。

**普通节点最多问一次**：回答后必须完成，不允许连续追问。否则内置智能体没有外部会话，多轮问答要在提示词里累加，成本和复杂度都不值。唯一例外是入口澄清节点（9.5.1）：它就是为了多轮而生，上限 5 轮。
>>>>>>> a4eff7d95 (feat(workflow): 运行先聊清楚——入口澄清，去掉运行输入框)
**打回**：弹框必填意见，可附文件。意见写进运行会话（作为用户消息）和被打回节点的下一轮提示词。

**确认卡片存什么**：它是一条消息里的 `tool_use` 块，`Name="WorkflowConfirm"`：

- `Input`：`{runId, nodeId, title, preview, rejectTo, kind}`
  - `rejectTo` 是打回目标节点的**名字**（没有目标时为空），卡片上写「将打回到「X」」
  - `kind`：`"confirm"` 是首次确认；`"budget"` 是返工次数用完后的第二张卡（标题「返工次数已用完，放行还是中止？」），此时「通过」= 人工放行一次、不消耗预算，「打回」= 运行直接失败
- `Output`：空 = 待处理；处理完写 `{"action":"approve|reject|abort","comment":"…"}`
- 落库必须用对象信封 `{"blocks":[…]}`：裸数组会被前端当正文渲染，刷新后卡片消失（已踩过）
- 处理时先做状态机校验（只有 `waiting_approval` 能处理），再改写这条消息的块（`UpdateMessageContent`）；刷新后按 `Output` 渲染成「已通过 / 已打回」，按钮不再可点
- `Output` 在工具块里是 **JSON 字符串**，前端解析时先 `JSON.parse`（对象也认），否则卡片永远停在「等你确认」（已踩过）
- 只处理一次：重复点击要么被状态机拒绝，要么看到已处理

**超时**：

- 手动触发：默认无限等
- 定时触发：默认 30 分钟，超时按失败处理，错误写「等待用户超时」

定时必须超时的原因：这次运行没结束，这个任务的后续触发都会被跳过；人不在，流程等于永久停摆。

**通知**：进入 `waiting_input` / `waiting_approval` 时发一条通知（复用通知中心 + 已绑定 IM），点通知打开运行会话。

### 9.6 取消、重启、继续

- 取消：先停调度，再按节点会话逐个 `CancelSession`；节点回合必须已登记运行态（9.3 第 3 步），否则取消是空操作
- 进程重启：启动时把 `running` 的运行标 `interrupted`，**不自动续跑**
- 启动恢复只扫 `chat` / `group`（`internal/service/restart_resume.go:286`），`workflow` / `workflow_node` 天然被跳过；不需要新增排除代码，加一个测试钉住
- 继续：只重跑 `pending` / `interrupted` / `stale` 的节点，已成功的复用产出；`state_json` 里的边计数和返工计数保留

### 9.7 上限

| 项 | 默认 | 位置 |
|---|---|---|
| 同时运行节点 | 3 | 设置页 |
| 单节点超时 | 30 分钟 | 节点 |
| 单边循环 | 3（最大 20） | 边 |
| 单次运行总时长 | 2 小时 | 设置页 |
| 打回次数 | 2（最大 5） | 节点 |
| 入口澄清轮次 | 5 | 固定（防死循环） |
| 定时运行等待超时 | 30 分钟 | 设置页 |
| 图规模 | 50 节点 / 100 边 | 保存时校验 |

运行总时长只统计「非等待」时间：进入 `waiting_*` 时暂停计时，恢复时继续；定时运行的等待另有 30 分钟上限（见 9.5）。

---

## 10. 进度

### 10.1 口径

- **分母固定** = 快照里的节点数
- **分子** = 已经结束的节点数：成功 + 跳过 + 失败，按节点去重，**只增不减**
- 分支判定后，没走的节点立刻标 skipped，分子一次补上
- 循环重跑不增加分子；节点被重置也不扣分子
- 所以运行中可能已经 5/5，靠状态文案和「第 N 轮」说明还在动

### 10.2 列表行

```
[徽章] 需求评审流程   [● 运行中]          3 分钟前
       [头像堆叠] 第 2 轮 │ [头像 评审 ◯]
```

- 2027-01-02 重设计（方案与原型见 `docs/plans/2027-01-02-workflow-session-row-redesign-{design.md,demo.html}`）：左侧身份徽章（`Network`，与状态同色）、标题右侧状态胶囊（图标 + 短名：运行中 / 部分暂停 / 已暂停 / 已完成 / 已取消 / 待执行）、元信息行里的节点小胶囊（只列 `running` / `paused` 的节点，暂停节点排前面并直接带暂停原因，点一个进该节点那次执行的会话页）、行底边状态带（与普通会话共用：running 扫光 / 等你处理琥珀呼吸条）。有节点胶囊时元信息行不再写轮次（轮次在状态胶囊悬停提示里）；没有节点胶囊时整条暂停的运行把暂停来源（用户手动暂停 / 服务重启中断）直接写在元信息行。状态色档 `data-tone`：running / waiting（部分暂停与已暂停）/ succeeded / cancelled。
- **正在执行的节点挂在运行行下面**（2026-12-26 起；2027-01-02 改为元信息行里的节点小胶囊，不再单独占一行）：只列 `running` / `waiting_input`（含交接卡等你确认）的节点，已结束与未开始的不列，并行跑几个就并排几个；子行不另画底边光带，光带只挂在整块运行行的最底部，与普通会话行一致；点一个直接进那个节点那一次执行的会话页。**运行状态（状态、轮次、正在执行的节点）由会话列表接口直接带在行上**（`session.workflowRun`，`internal/handler/chat_session.go` 的 `attachWorkflowRuns`，本项目列表与全局列表共用）——**本项目列表与全局列表读同一份数据、用同一个 `SessionRow` 渲染**，不再由列表逐条去查 `/api/workflow-runs`（全局列表也查不到别的项目的运行：那些接口按调用方项目鉴权）。状态变化由后端经 WebSocket 广播 `workflow_run_update`（临时提示，不落库、不重放），`App.vue` 收到后防抖 300ms bump `sessionListVersion` 让两条列表重拉；WS 重连后同样补拉一次（2026-12-26 起不再每 3 秒轮询）

状态文案：

| 运行状态 | 文案 | 颜色 |
|---|---|---|
| running | 运行中 | 橙 |
| waiting_input | 等你回答 | 橙（闪） |
| waiting_approval | 待你确认 | 橙 |
| succeeded | 已完成 | 绿 |
| failed | 失败 | 红 |
| cancelled | 已取消 | 灰 |
| interrupted | 已中断 | 橙 |

### 10.3 详情分解

结构视图顶部显示：`成功 3 · 跳过 1 · 失败 0 · 待执行 1`。

---

## 11. 会话与消息

### 11.1 两种会话

| 类型 | `session_type` | 列表可见 | 作用 |
|---|---|---|---|
| 运行会话 | `workflow` | 是 | 用户看到的流；汇聚节点发言和交互卡片 |
| 节点会话 | `workflow_node` | 否 | 真正执行；持有 backend 和外部会话 id，不存消息 |

### 11.2 运行会话里写什么

每条消息都进 `chat_history`，靠现有排序保证顺序。消息类型：

| 类型 | 角色 | 内容 |
|---|---|---|
| 运行开始 | system | `运行开始 · 输入「…」` |
| 用户输入 | user | 原始输入 |
| 步骤开始 | system | `第 N 步 · 节点名 · 专家`（带分隔线样式） |
| 节点发言 | assistant | 节点产出，带 `speaker`（节点会话 id / 节点名 / 专家头像） |
| 工具调用 | assistant | 工具名 + 目标 + 结果摘要，前端折叠 |
| 提问卡片 | assistant | 复用现有提问卡片结构，带 `node_id` |
| 确认卡片 | assistant | 带通过/打回/终止按钮，带 `node_id` |
| 用户回答 | user | 回答内容 |
| 边判定 | system | `「节点名」走「需修改」`——只写走了的那条，不写没走的，避免刷屏 |
| 循环结束 | system | `「节点名」循环到 3 轮上限，停止` |
| 跳过 | system | `第 N 步 · 节点名 已跳过（分支未选中）` |
| 过期 | system | `第 N 步 · 节点名 的旧产出已作废（第 M 轮）` |
| 运行结束 | system | `运行完成 · X 个节点执行 · Y 步跳过` 或失败原因 |

**关键约定**：节点会话是身份和连接的载体（backend、外部会话 id、取消归属），**不存消息**；所有消息都在运行会话——群成员行就是这个模式。因此：

- 节点续跑（回答提问、重试）不能靠节点会话的历史，提示词要自带需要的上下文
- 内置专家没有外部会话，跨轮只能靠提示词；外部 CLI 能靠自己的会话记住

**系统消息要写库 + 广播**：`AddSystemMessage` 只落库，不发 WS。每条系统消息都要配一次 `ws.EmitToSession(运行会话, system_message)`（执行器里就是两步，`session_executor.go:735-745`），否则用户要刷新才看得到。

**终态只有一次**：每个节点结束发 `stream_finalize`（按该节点的消息 id）；整条运行结束时引擎才发一次 `done`，前端据此收起 loading。

### 11.3 变量

| 变量 | 含义 | 上限 |
|---|---|---|
| `{{input}}` | 运行输入 | 8000 字符 |
| `{{prev}}` | 所有「走了」的入边源节点最新产出，按节点 id 分段（节点可重名，名字只用于展示） | 每个 4000 |
| `{{step:节点id}}` | 指定节点最新非 stale 产出 | 4000 |

规则：

- 引用了不存在的节点 → 直接失败，说明原因，不静默替换
- 超长 → 截断并标注「已截断，原文 N 字符」
- 不做「传全部历史」

**人工补充**：打回意见、补充说明拼进下一轮提示词时，单独一段：

```
人工补充：
<内容>
```

上限 8000 字符，超长截断并标注；同一段内容只拼一次（前端已经把补充拼进意见时，服务端不再重复拼）。

### 11.4 会话列表查询

- 列表仍按 `chat_sessions` 查；`session_type='workflow'` 的行 LEFT JOIN `workflow_runs` 取进度
- 只对这一类行 join，普通行不受影响
- 每完成一个节点更新 `chat_sessions.updated_at`，让行浮到前面

---

## 12. 界面与交互

### 12.1 信息架构

```
左栏 dock
└─ 工作流（页签）
   ├─ 流程库
   │   └─ 画布（编辑器）
   │        ├─ 右侧节点/边配置
   │        └─ 运行 → 跳到「会话」页签里这条运行
                        ├─ 运行会话（主视图，普通会话面板里）
                        ├─ 结构视图（辅助）
                        └─ 节点会话（从消息进入）
   └─ （运行本身出现在「会话」页签的列表里）
```

### 12.2 流程库

- 卡片列表，每张：名称、项目、节点数、用到的专家、最近一次运行状态和时间
- 卡片点击 → 画布
- 右上「新建流程」→ 选模板并进画布：
  - **空白**：一个入口节点
  - **执行 + 评审**：成对生成两个节点，评审节点换一个专家，提示词预置「只挑问题，不要重写」
  - **并行评审**：一个准备节点 + 三路评审 + 一个汇总
- 模板只是预填节点和提示词，机制上仍是普通节点
- 卡片右键/更多：重命名、复制、删除（删除要确认，提示「已运行的记录会保留」）
- 空态：一句话 + 新建按钮
- 加载态：骨架屏（复用 `PanelSkeleton`）

### 12.3 画布

布局：左栏节点面板（agent / script）、中间画布、右侧配置面板。

操作：

| 操作 | 行为 |
|---|---|
| 点左栏「专家步骤」 | 在视口中央加一个 agent 节点并选中 |
| 点左栏「脚本步骤」 | 同上，类型 script |
| 拖动节点 | 移动位置，边实时跟随 |
| 从节点右侧圆点拖到另一节点 | 建一条边，默认 `when=success`、无条件、label「总是」 |
| 点节点 | 选中，右侧显示节点配置 |
| 点边 | 选中，右侧显示边配置 |
| Delete / Backspace | 删除选中节点或边（节点删除时连同其边，需确认） |
| 滚轮 | 缩放 |
| 拖空白 | 框选（第一版不做，仅平移） |
| 右上「适应窗口」 | 缩放到全部可见 |

校验与运行：

- 保存时跑 8.7 的结构校验；错误在对应节点上标红点，右侧面板顶部列错误
- 顶部「检查」按钮：列出结构问题和配置缺失，点一条定位到节点/边；不阻断保存
- 运行前再跑一次「配置缺失」检查，有缺失时「运行」禁用，hover 提示「先修复 N 个问题」
- 未保存就离开 → 弹「保存 / 放弃 / 取消」
- 运行中画布只读（不能拖动、不能改配置），顶部显示「运行中，查看会话」

运行态：

- 节点边框：运行中橙、成功绿、失败红、跳过灰虚线
- 边：走过的蓝色加粗，没走的保持灰
- 点节点 → 跳到运行会话里该节点第一条消息

### 12.4 节点配置面板

按类型显示：

**通用**：名称、类型（只读）、超时、重试次数、重试间隔

**agent**：智能体下拉（按当前项目可用过滤）、模型下拉（跟随智能体）、提示词（多行）、允许提问开关、入口澄清开关

「入口澄清」的说明写清三件事：运行开始时它先问你、可以连续追问（最多 5 轮）、定时任务会跳过。默认模板的第一步打开它。
>>>>>>> a4eff7d95 (feat(workflow): 运行先聊清楚——入口澄清，去掉运行输入框)
**script**：语言（shell/python）、脚本内容（多行等宽）

**确认点**：开关 → 展开「打回目标」（只列祖先 agent 节点）、「最多返工次数」

**提示词编辑**：

- 下方一排变量按钮：`{{input}}`、`{{prev}}`、`{{step:节点id}}`（只列前序节点），点击插入光标处
- 引用了不存在节点时，保存报错
- 新建 agent 节点时预填一段「完成前自查」模板，可删：

```
完成前自查：
1. 产出是否覆盖了上一步要求的全部内容
2. 有没有未说明的假设
3. 下游要用的信息是否齐全
```

**删除节点**：确认框，提示会同时删除相关连线。

### 12.5 边配置面板

- 从 → 到（只读）
- 什么时候走：成功 / 失败 / 总是
- 附加条件：无 / 标签匹配（多选或逗号输入）
- 设为默认边（开关；同源只能一条）
- 显示名字
- 循环上限（仅当目标在上游时显示）
- 删除连线

### 12.6 运行会话（主视图）

**在普通会话面板里打开**，跟群聊一致：会话列表点那一行，右侧面板显示这条流，不是跳到工作流页签。这样「它就是一个会话」才成立。

`ChatPanelContent` 增加一个 workflow 分支：

- 顶部显示状态条（进度、等待状态、结构视图入口）
- 消息区复用现有渲染，节点发言靠 `speaker` 归属：按节点会话 id 解析（见 7.5），不要用节点 id
- 确认卡片按 9.5 的块结构渲染
- **入口澄清时显示输入框**：等它问完，你直接打字回（发送走「回答」通道，不是普通聊天发送）；其余时间输入框禁用，底部提示「流程正在跑，等它停下来再说话」
- 普通提问/确认仍然走卡片，不用输入框


**状态条**（吸顶）：

```
● 运行中 · 4/5 步 · 第 2 轮 · 1 步跳过    [结构视图]
```

- 等待时：`● 等你回答 · 第 3 步 风险评审` / `● 待你确认 · 第 5 步 汇总意见`
- 失败时：`● 失败 · 第 3 步 风险评审`，右侧「重跑这一步」
- 右上「结构视图」→ 时间线

**消息区**：

- 用户消息右对齐
- 节点发言左对齐，头像用该节点绑定的专家
- 步骤分隔线：「第 N 步 · 节点名 · 专家」，跳过时灰显
- 工具调用折叠成一行，点击展开
- 提问卡片：选项 + 提交；提交后卡片变成「已回答：…」，后面继续出消息
- 确认卡片：通过 / 打回 / 终止；打回弹框填意见 + 附件
- 自动滚到底；用户往上翻时不强制滚动，出现「有新消息 ↓」按钮

**消息操作**：复制产出、打开节点会话、重跑该节点（仅成功/失败节点）。重跑按钮旁一行小字：「会重新执行这一步；已写入的文件不回滚」。

### 12.7 结构视图（辅助）

- 顶部：状态 + 进度分解（成功/跳过/失败/待执行）
- 时间线：每个节点一行，显示状态、专家、耗时、产出摘要
- 操作：重跑节点（旁注「会重新执行这一步；已写入的文件不回滚」）、打开节点会话、取消运行
- 从运行会话右上角进入，返回回到运行会话

### 12.8 会话列表行

- 见 10.2
- 点击 → 在右侧会话面板打开这条运行（工作流模式）
- 等待中的行排在最前（按 `updated_at` 自然靠前，同时状态色更醒目）
- 同一条流程多次运行 → 标题后加「第 N 次」

### 12.9 任务表单（定时）

- 「执行内容」单选：一段提示词 / 一条工作流
- 选工作流：出现工作流下拉（只列同项目）、提示词框改为「传给工作流的输入」
- 保存校验：工作流必须存在且同项目
- 任务列表里，工作流类型的任务显示「工作流」标签
- 执行记录里显示「查看运行 →」，跳运行会话

### 12.10 空态与错误态

| 场景 | 表现 |
|---|---|
| 流程库为空 | 插画 + 「新建流程」 |
| 画布没有入口节点 | 保存时拒绝，提示「至少需要一个入口节点」 |
| 运行中节点会话创建失败 | 节点失败，错误写进流里，运行按失败策略处理 |
| 专家被删除 | 运行时节点失败，错误「专家不存在」，提示换一个 |
| 流程被删除但任务还绑着 | 触发时失败，执行记录写「流程已删除」 |
| 运行会话加载失败 | 显示重试按钮，不静默空白 |

### 12.11 关键交互流程

**建一条流程并跑起来**

1. 工作流页签 → 新建流程 → 进画布
2. 拖两个 agent 节点，连线，配专家和提示词
3. 保存（校验通过）
4. 点运行 → 直接创建运行（不再弹输入框）
5. 跳到运行会话，入口节点先开口问你要什么；你直接在输入框里回，来回几轮
6. 它说够了 → 自动往下走，直到结束

**入口澄清**

1. 入口节点开了「先聊清楚」
2. 点运行 → 它先开口问，状态条变「等你回答」，输入框可用
3. 你回答 → 它继续追问；想提前收工就说「可以开始了」
4. 它输出结束标记 → 状态条回「运行中」，后面的节点接着跑

**中途提问**

1. 节点开了允许提问
2. 模型提问 → 运行会话出现卡片，状态条变「等你回答」
3. 用户选/填 → 提交
4. 卡片变已回答，节点继续，流里继续出消息

**跑完确认**

1. 节点勾了确认点
2. 跑完 → 出现确认卡片，状态条变「待你确认」
3. 通过 → 继续；打回 → 填意见 → 回到上游重跑；终止 → 运行取消

**定时跑**

1. 任务表单选工作流，选一条，填输入
2. 到点触发 → 会话列表出现一条新的工作流运行
3. 跑完/失败按任务通知开关发通知

---

## 13. 接口

全部挂 `/api/workflows` 前缀（插件门控自动生效）。

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/workflows` | 列表（按项目过滤） |
| POST | `/api/workflows` | 新建 |
| GET | `/api/workflows/{id}` | 详情（含图） |
| GET | `/api/workflows/{id}/check` | 检查清单（结构 + 配置缺失） |
| PUT | `/api/workflows/{id}` | 保存（整张图，跑 8.7 结构校验） |
| DELETE | `/api/workflows/{id}` | 删除 |
| POST | `/api/workflows/{id}/run` | 手动运行 |
| GET | `/api/workflow-runs` | 运行列表（按流程/状态过滤） |
| GET | `/api/workflow-runs/{id}` | 运行详情（含节点记录、进度分解） |
| POST | `/api/workflow-runs/{id}/cancel` | 取消 |
| POST | `/api/workflow-runs/{id}/resume` | 中断后继续 |
| POST | `/api/workflow-runs/{id}/nodes/{nodeId}/retry` | 重跑节点 |
| POST | `/api/workflow-runs/{id}/answer` | 回答提问 |
| POST | `/api/workflow-runs/{id}/confirm` | 通过 / 打回 / 终止 |

请求/响应要点：

- `POST /run`：`{ "input": "..." }` → `{ "runId": "...", "sessionId": "..." }`
- `POST /answer`：`{ "nodeId": "...", "answer": "..." }`
- `POST /confirm`：`{ "nodeId": "...", "action": "approve|reject|abort", "comment": "...", "attachments": [] }`
- 错误统一 `{ "error": "...", "code": "..." }`；校验错误带 `details: [{nodeId, edgeId, message}]`
- 所有写接口必须校验：项目归属、流程存在、运行状态允许该操作

改接口必须同步 `internal/api/openapi.yaml`。

---

## 14. 文件布局

```
internal/plugin/workflow/
  plugin.go        // ID/Section/APIPrefixes/Enabled
  routes.go        // HTTP
  service.go       // 插件自己的全局入口 GlobalEngine（不是 internal/service）
  store.go         // 三张表读写
  graph.go         // 图校验、条件求值、就绪判定（纯函数）
  engine.go        // 调度循环、状态机
  runner.go        // 单节点执行（会话 / 脚本）
  stream.go        // 往运行会话写消息
  graph_test.go
  engine_test.go
  store_test.go

internal/dbschema/schema.go    // 工作流三张表
internal/db/schema_init.go     // 任务表三列（建表 + 幂等 ALTER）
internal/plugin/all/all.go     // 注册一行
internal/service/scheduler.go       // 工作流任务触发钩子（函数变量 + setter，不含引擎逻辑）
internal/store/session_queries.go // 新增 session_type 常量与白名单

web/src/plugins/workflow/
  plugin.ts        // dock 页签声明（order/titleKey/descriptionKey/group/closable/icon/panel）
  settings.ts      // 设置页条目
  i18n.ts          // 页签与面板文案
web/src/components/workflow/
  WorkflowTab.vue        // 列表 + 详情切换
  WorkflowList.vue
  WorkflowCanvas.vue
  NodeInspector.vue
  EdgeInspector.vue
  WorkflowRunPanel.vue   // 运行会话面板，由 ChatPanelContent 在 workflow 会话下挂载
  RunStructure.vue       // 结构视图
  AskCard.vue            // 流里的提问卡片
  ConfirmCard.vue        // 流里的确认卡片
```

依赖方向：`internal/plugin/workflow` 可以引 `internal/service`（tasks 插件先例），`service` 不许引 workflow。

---

## 15. 分期与验收

**P1 直线 + 定时入口**
画布 + 图存储 + agent 节点 + 顺序执行 + 运行会话 + 结构视图 + 写回校验 + 边判定消息 + 检查按钮 + 检查单/评审模板；任务可选工作流。节点回合按 9.3 的调用方式（登记运行态、每节点 `stream_finalize`、整条运行只发一次 `done`）。
验收：画三节点，手动跑通；建每分钟任务，自动跑同一条流程。

**P2 分支 + 脚本**
`when` / `route` / `default`、`skipped`、script 节点。
验收：评审失败走「修改」分支；脚本失败走另一条边。

**P3 循环 + 打回 + 过期**
回边上限、回边校验（指向上游、区间不交叉）、确认点、`rejectTo`、`maxReworks`、`stale`、人工补充限长。
验收：打回两次后转人工；重跑后下游拿不到旧产出。

**P4 并行**
并发上限 3、多入边全部到齐、多个 running 同时显示。
验收：三个评审同时跑，总耗时接近最慢的一个。

**P5 提问**
`allowQuestion`、`waiting_input`、回答后继续、定时超时。
验收：节点提问，回答后同一会话继续。

---

## 16. 测试计划

**Go 纯函数**

- 图校验：重复 id、悬空边、无入口、不可达节点、route 重复、多个 default、rejectTo 非祖先、回边不指向上游、两条回边部分重叠
- 条件求值：when × condition × default 的组合表
- 就绪判定：上游 skipped/failed 的判定表
- 写回：`exec_seq` 不匹配的晚到结果被丢弃
- 边判定消息：只写走了的那条，没走的不写
- 循环：超上限失败，错误含边 id
- 打回：预算用尽转 waiting_approval
- 过期：stale 不参与 `{{step:id}}`
- 快照：运行中改图不影响本次运行
- 进度：跳过计入、循环不重复计、重置不回退

**Go 集成**

- 创建运行 → 直线跑完（用假执行器）
- 取消运行 → 节点会话被取消（验证运行态已登记，取消真的到达）
- 定时触发 → 创建运行并链到 task_executions
- 定时注册：`agent_id` 为空的工作流任务能被注册
- 同一任务有未结束的运行 → 再触发被跳过（不靠 taskRunning）
- 每个节点结束发 `stream_finalize`；整条运行只发一次 `done`
- 确认卡片重复点击只处理一次；刷新后状态是已处理
- 启动恢复跳过 `workflow` / `workflow_node`
- 白名单三处一致（clause、slice、filter 映射）

**前端**

- 画布：加/删节点、连线、改条件、校验错误定位
- 运行会话：消息顺序、卡片交互、自动滚动
- 会话列表行：各状态文案与进度

**E2E**

- 直线跑通（三节点三会话）
- 分支：失败走另一条边
- 打回：两次后转人工
- 提问：回答后继续
- 入口澄清：开跑先问、回答后追问、说「可以开始了」就往下走、5 轮封顶自动结束、定时触发跳过澄清
- 普通单聊/群聊：消息列表不被工作流面板吞掉（面板常驻、插槽照常渲染）

---

## 17. 风险与对策

| 风险 | 对策 |
|---|---|
| 上下文膨胀 | 变量限长；不传全部历史 |
| 一次开太多会话 | 并发上限 3 |
| 循环烧钱 | 边上限 + 打回预算 + 运行总时长 |
| 工作流会话污染统计 | 新 session_type；白名单控制；全量检查按类型统计的查询 |
| 脚本权限过大 | 工作目录设为项目目录，但脚本**等同当前用户权限**（能 cd、能读数据目录），不是沙箱；界面必须明示，首次启用要确认 |
| 改图影响在跑的运行 | 启动快照 |
| 进程重启半截运行 | 标 interrupted，不自动续跑 |
| 旧执行晚到覆盖新状态 | 条件更新 `WHERE exec_seq=? AND status IN (...)` |
| 工作流任务异步，`taskRunning` 不覆盖整段运行 | 跳过判断查「该任务有没有未结束的运行」 |
| 节点气泡不收尾 / 运行提前结束 | 每节点发 `stream_finalize`，`done` 只在整条运行结束时发 |
| 确认卡片被重复处理 | 状态机只允许 `waiting_approval`，更新消息块用条件更新 |
| 并行节点写同一目录互相覆盖 | 不做检测；图是用户画的，要串行就画成串行 |
| 外部 CLI 全权限 | 节点上提示 |
| 打回后文件已改 | 界面明确提示不回滚 |
| 定时绑定流程被删 | 触发失败并记录，不静默 |
| 任务与流程跨项目 | 保存时拒绝 |
| 定时与手动撞车 | 每次运行独立快照；同任务触发跳过 |
| 列表查进度变慢 | 进度冗余在 run 行，只对 workflow 行 join |
| 无人值守提问卡死 | 默认禁止；定时等待超时；进等待必发通知 |

---

## 18. 明确不做

- 子流程嵌套
- 表达式引擎
- 多机/沙箱/检查点
- 模板市场
- 画布撤销/重做、框选、小地图
- 运行中改图
- 流程级变量（只有 `{{input}}`）
- 节点级并发（一个节点内部并行调用模型）
- 字段条件（artifact）、第二种汇聚规则
- 同专家 / 同项目排队
- 并行写冲突检测与提示
- 节点级工作目录、自动 worktree
- 断点续跑（只有「中断后人工继续」，没有自动恢复半截执行）
- 外部动作回执对账
- 边分类（交接/返工/升级）、主线视图、自动布局

---

## 19. 待定

1. 运行记录保留多久（先跟随任务记录策略）
2. 脚本节点允许的环境变量范围（第一版只给最小集合）
3. 同一流程是否限制同时只跑一个（默认不限制）
