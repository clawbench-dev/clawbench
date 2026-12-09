# 工作流（Workflow）设计

日期：2026-12-09
状态：设计待评审（交互 demo 已出，代码未动）

交互 demo：`.clawbench/generated/workflow_canvas_demo.html`

## 背景与问题

ClawBench 现在只有一种多智能体协作：群聊。定时任务只能跑一段提示词，跑完就结束，没有「下一步」。

需要的东西：

- 一个跟群聊并列的功能入口，能在画布上编排流程
- 节点可以选不同的智能体，每步独立会话
- 支持分支、循环、并行这些「复杂编排」
- 跑完能看到每一步发生了什么、产出是什么

参考了四个同类项目（ekko-studio、wemux、autowonder、LoopForge），取舍见下节。

## 目标与非目标

**目标**

1. 画布上编排：加节点、连线、设条件、设循环上限
2. 每个节点独立会话，可单独指定智能体和模型
3. 服务端按图推进，结果确定，不靠模型自觉
4. 跑完能看到每个节点的执行详情（提示词、过程、产出、重试记录）
5. 分支、循环、并行都有明确的上限，不会失控
6. **能被现有的定时任务选择**：任务的执行内容可以是「一段提示词」，也可以是「一条工作流」

**非目标（明确不做）**

- 子流程嵌套（LoopForge 支持 6 层，我们第一版不做）
- 表达式引擎（条件只做声明式的几种，不写脚本求值）
- 多执行机、Docker 沙箱、检查点恢复
- 流程模板市场、跨项目共享

## 从四个参考项目吸收了什么

| 来源 | 吸收 | 不吸收 |
|---|---|---|
| ekko-studio | 画布交互、上游产出拼进下游提示词、运行记录细 | 节点只能选 agent、没有脚本节点、无跳过语义 |
| wemux | 一个任务一个负责人、执行留痕、交付物元数据 | 任务单/工作区/多机 |
| autowonder | 启动快照、改配置不影响在跑的、审批绑产物 | 多角色小队、回执对账、7 种岗位 |
| LoopForge | 脚本节点、声明式条件（route/字段）、skipped 状态、汇聚规则、打回预算、过期结果 | 子流程、产物契约、多机沙箱、角色指纹 |

## 决策汇总

| 维度 | 决策 | 理由 |
|---|---|---|
| 入口 | 左栏 dock 页签 `workflow` | 跟群聊并列；不塞进会话列表 |
| 编辑器 | Vue Flow 画布 | 拖拽/连线/缩放现成；ekko 同款 |
| 图的存储 | 一张表存整张图的 JSON | 画布整体保存，加字段不用改表；快照就是复制 |
| 执行 | 服务端调度循环 | 确定性；不让模型决定下一步 |
| 节点类型 | `agent` / `script` | 脚本节点让「跑测试/构建」变确定 |
| 人工确认 | 节点上的开关，不是独立节点类型 | 少一种类型；确认+打回+返工预算挂在节点上 |
| 条件 | `when` + `route` 标签 / `artifact` 字段 / `default` 边 | 声明式，够用，不写表达式引擎 |
| 汇聚 | `all_success` / `none_failed_min_one_success` | 覆盖「跳过」场景 |
| 循环 | 回边 + `maxLoops` | 硬上限，到顶失败 |
| 打回 | `rejectTo` + `maxReworks` | 用完转人工，不无限返工 |
| 重跑 | 旧结果标 `stale`，不参与下游输入 | 避免拿到过期产出 |
| 会话 | **一次运行 = 一个可见会话**（`workflow`），节点会话隐藏（`workflow_node`） | 跟群聊同一套结构：群时间线可见、成员隐藏；用户能在会话列表里看到进度 |
| 主视图 | **运行会话流**（群聊同款的一条对话），节点像成员一样轮流发言 | 执行的本质就是一串智能体回合，聊天流是它的自然呈现；步骤时间线只是摘要，降级为辅助视图 |
| 会话 | 一节点一会话，`session_type='workflow_node'` | 不同智能体无法共用会话；历史/取消/用量天然隔离 |
| 上下文 | `{{input}}` / `{{prev}}` / `{{step:节点id}}`，全部限长 | 跨智能体没有共享记忆，只能显式带 |
| 并发 | 同时最多 3 个节点 | 防止一次点运行开十个会话 |
| 触发 | 手动 + 定时任务（复用现有 `scheduled_tasks`） | 定时是核心诉求，且只是「创建运行」的另一个入口 |

## 数据模型

### 为什么图存 JSON

三个选择：

1. 节点、边各一张表 — 查询方便，但画布保存要跨表事务，加一个节点字段就要改表结构
2. 整张图存一个 JSON 列 — 保存是单行更新，快照就是复制一份，字段随图演进
3. 图存文件 — 跟数据库备份脱节，不可取

选 2。代价是「哪些流程用了某个智能体」这类查询要遍历 JSON，暂时用不上。

### 三张表

```sql
-- 流程定义
CREATE TABLE IF NOT EXISTS workflows (
    id          TEXT PRIMARY KEY,
    project_id  INTEGER NOT NULL DEFAULT 0,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    graph_json  TEXT NOT NULL,          -- 节点 + 边 + 画布坐标
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

-- 一次运行
CREATE TABLE IF NOT EXISTS workflow_runs (
    id            TEXT PRIMARY KEY,
    workflow_id   TEXT NOT NULL,
    snapshot_json TEXT NOT NULL,        -- 启动时冻结的整张图
    input         TEXT NOT NULL DEFAULT '',  -- {{input}}
    status        TEXT NOT NULL,        -- running|succeeded|failed|cancelled|waiting_approval
    trigger       TEXT NOT NULL,        -- manual | cron
    error         TEXT NOT NULL DEFAULT '',
    -- 会话列表要展示进度，列表查询不能为每行再数一遍节点
    session_id    TEXT NOT NULL DEFAULT '',  -- 对应 chat_sessions 的可见行
    total_nodes   INTEGER NOT NULL DEFAULT 0,
    done_nodes    INTEGER NOT NULL DEFAULT 0,
    current_node  TEXT NOT NULL DEFAULT '',  -- 正在跑/卡住的节点名
    started_at    TEXT NOT NULL,
    finished_at   TEXT NOT NULL DEFAULT ''
);

-- 每个节点的一次执行
CREATE TABLE IF NOT EXISTS workflow_run_nodes (
    id          TEXT PRIMARY KEY,
    run_id      TEXT NOT NULL,
    node_id     TEXT NOT NULL,
    iteration   INTEGER NOT NULL DEFAULT 0, -- 第几轮（回边导致重复执行）
    attempt     INTEGER NOT NULL DEFAULT 0, -- 第几次尝试（重试）
    status      TEXT NOT NULL,              -- pending|running|succeeded|failed|skipped|waiting_approval|stale
    session_id  TEXT NOT NULL DEFAULT '',
    output      TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_wf_run_nodes_run ON workflow_run_nodes(run_id, node_id);
```

### 图 JSON 结构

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
      "timeoutSec": 1800,
      "confirm": { "enabled": false, "rejectTo": "", "maxReworks": 2 },
      "joinRule": "all_success"
    },
    {
      "id": "s1",
      "type": "script",
      "name": "跑测试",
      "x": 480, "y": 80,
      "scriptLanguage": "shell",
      "script": "go test ./internal/... ",
      "timeoutSec": 900,
      "joinRule": "all_success"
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

字段说明：

- `when`：`success`（默认）/ `failure` / `always`。先看这一步成功还是失败。
- `condition.type`：
  - `none`：无条件
  - `route`：智能体在回复里报一个标签（比如 `route: small`），命中 `values` 才走
  - `artifact`：读这一步产出的 JSON，按 `pointer` 取字段，等于 `equals` 才走
- `default`：所有条件边都没命中时走这条；没有 default 且没命中 → 节点失败，错误里列出「有哪些标签可用」
- `maxLoops`：这条边最多走几次，默认 3，最大 20

### 与定时任务的衔接

工作流不自己实现一套 cron，而是**复用现有的定时任务**。改动很小：

```sql
-- scheduled_tasks 加两列
target_kind TEXT NOT NULL DEFAULT 'prompt'   -- prompt | workflow
workflow_id TEXT NOT NULL DEFAULT ''         -- target_kind=workflow 时必填

-- task_executions 加一列，把一次任务执行链到一次工作流运行
workflow_run_id TEXT NOT NULL DEFAULT ''
```

落地方式：新库把三列直接写进 `internal/db/schema_init.go` 的建表语句；旧库在同一文件里补一段幂等 `ALTER TABLE`（重复执行报 duplicate column 就跳过，照现有写法）。

规则：

- `target_kind='prompt'` 时行为完全不变（现有路径一行不改）
- `target_kind='workflow'` 时，触发后**不建会话**，而是创建一个 `workflow_runs`（`trigger='cron'`），把任务里的提示词当作 `{{input}}`
- 任务上已有的「前置脚本闸门」仍然先跑：脚本失败就不触发工作流，记一条 skipped 执行
- 同一个任务上一次还没跑完时，本次触发**跳过**（沿用现有 `taskRunning` 的 `LoadOrStore` 行为，不排队）
- 任务执行记录里存 `workflow_run_id`，界面上点一下跳到工作流运行详情
- 失败通知复用任务现有的通知开关，不另做一套

不新增「工作流专用输入框」：任务里那段提示词就是输入，少一个字段少一处不一致。

## 图语义

### 节点类型

**agent**：开一个会话，把提示词发给指定智能体，等它结束。

**script**：在项目目录里跑一段 shell 或 python。判定看退出码：0 成功，非 0 失败。标准输出截断后作为产出（默认保留最后 8000 字符）。脚本节点不产生会话，但在运行详情里能看到命令、退出码、输出。

**确认点**不是节点类型，是节点上的开关：

- `confirm.enabled`：这一步跑完停下等人点「通过 / 打回」
- `confirm.rejectTo`：打回给哪个上游节点（只能选 agent 节点）
- `confirm.maxReworks`：打回几次后不再自动重跑，转人工

### 就绪与汇聚

一条边只有两种结果：**走了** 或 **没走**。判断依据是源节点结果 + 边条件。

节点什么时候可以跑：

1. 所有进来的边都有结果了
2. 如果一条都没走 → 节点标 `skipped`
3. 如果走了，但汇聚规则是 `all_success`，且有一条上游是 `skipped` → 节点标 `skipped`
4. 其余情况 → 可以跑

`none_failed_min_one_success` 的含义：只要有一条上游成功走到，就继续，不管别的分支是不是被跳过。

`skipped` 会往下传播：一个节点被跳过，它的出边全部记为「没走」。

### 循环

回边就是普通的边，只是指向了上游节点。每走一次计数 +1，超过 `maxLoops` 直接判定本次运行失败，错误写清「哪条边超过了几次」。

不做「循环节点」这种特殊类型，避免两套语义。

### 打回

确认点被打回时：

1. `rejectTo` 指向的节点及其所有下游节点重置为 `pending`
2. 这些节点已有的执行记录标 `stale`（见下节）
3. `rejectTo` 节点的返工计数 +1
4. 超过 `maxReworks` → 整个运行进入 `waiting_approval`，等人决定「继续 / 中止」

### 过期结果

重置下游时，旧记录不删除，标 `stale`：

- `{{step:节点id}}` 只取最新一条非 stale 的产出
- 运行详情里 stale 的记录灰显，标注「已作废（第 N 轮）」
- **已经写进项目目录的文件不会回滚**，界面上要明确提示这一点，不能让人以为重跑等于撤销

## 执行

### 调度循环

```
启动：存快照，所有节点 pending，入口节点（没有入边）就绪
循环：
  1. 找出所有就绪节点
  2. 取前 N 个（N=3）标 running，各自开跑
  3. 等任意一个结束
  4. 写结果，算出边「走/不走」，更新下游状态（可能级联 skipped）
  5. 没有 running 且没有就绪 → 结束（全部成功=succeeded，否则 failed）
```

一次运行只有一个调度者（服务端），节点内部不互相调度。

### 两个入口，同一条路

- **手动**：界面上点运行，输入框内容作为 `{{input}}`
- **定时**：任务触发，任务的提示词作为 `{{input}}`

两个入口都只做一件事——创建一个 `workflow_runs` 行，然后交给同一个调度循环。定时入口不复制任何执行逻辑。

### 失败与重试

节点失败后：

1. `attempt < maxRetries` → 等 2 秒重试同一节点（同一会话还是新会话？**新会话**，避免半截上下文污染）
2. 重试用完 → 看有没有 `when=failure` 的出边
3. 有 → 走失败分支
4. 没有 → 整个运行失败

### 人在环里：三种等待

执行过程中需要人参与，只有三种情况，分开处理，不要混成一种：

| 场景 | 什么时候 | 运行状态 | 用户看到 | 怎么继续 |
|---|---|---|---|---|
| 启动前缺输入 | 点运行 / 定时触发 | 不启动 | 表单报错 | 补全再启动 |
| 执行中提问 | 节点开了「允许提问」 | `waiting_input` | 会话行显示「等你回答」 | 在节点会话里回答，同一会话继续 |
| 跑完确认 | 节点开了「确认点」 | `waiting_approval` | 会话行显示「待你确认」 | 通过 / 打回 / 终止 |

**默认不允许执行中提问。** 理由很实际：定时跑的时候没人看着，模型一问就卡死，而且会一直占着这个任务，后面的定时触发全被跳过。

开了「允许提问」的节点，提示词里要允许它提问；没开的节点，提示词里明确写「信息不足就按最合理的假设继续，并在产出里说明假设了什么」。

**执行器怎么知道它在等人：**

节点会话的回合结束不等于节点完成。要判断这个回合是不是停在提问上（提问卡片还没被回答）。是 → 运行转 `waiting_input`，不写产出、不往下走；不是 → 正常完成。

**等待超时：**

- 手动触发的运行：默认无限等
- 定时触发的运行：默认等 30 分钟，超时按失败处理（错误写「等待用户超时」）

定时必须超时的原因：任务在跑的时候，`taskRunning` 标记一直占着，后续每次触发都会被跳过。人不在，这条流程就等于永久停摆。

**通知：**

进入 `waiting_input` 或 `waiting_approval` 时发一条通知（复用现有通知中心 + 已绑定的 IM），否则用户根本不知道有东西在等他。

**打回时补充信息：**

打回必须填意见（不能空），意见会拼进被打回节点的重跑提示词。可以附带文件，文件作为下一次执行的附件。

**界面上怎么找到它：**

- 会话列表：那一行变成橙色，文案是「等你回答」或「待你确认」，排到最前面
- 点进去：提问 → 直接打开那个节点会话，问题卡片就在里面；确认 → 打开运行详情，顶部有一条确认栏

### 取消与重启

- 取消运行：把所有 running 的会话按现有取消路径停掉，运行标 `cancelled`
- 进程重启：启动时把状态还是 `running` 的运行标 `interrupted`，**不自动续跑**（避免重复副作用），界面上给「从当前状态继续」和「中止」两个选择
- 「继续」只重跑 `pending` 和 `interrupted` 的节点，已成功的复用产出

### 上限

| 项 | 默认 | 可改 |
|---|---|---|
| 同时运行的节点 | 3 | 设置页 |
| 单节点超时 | 30 分钟 | 节点上 |
| 单边循环次数 | 3 | 边上，最大 20 |
| 单次运行总时长 | 2 小时 | 设置页 |
| 打回次数 | 2 | 节点上，最大 5 |
| 定时运行的等待超时 | 30 分钟 | 设置页（手动运行不超时） |

## 会话与上下文

### 两种会话：运行本身是可见的，节点会话是隐藏的

跟群聊完全同构：

| 类型 | `session_type` | 是否出现在会话列表 | 作用 |
|---|---|---|---|
| 一次运行 | `workflow` | **是** | 列表里的一行，显示进度；点进去是运行详情 |
| 一个节点的执行 | `workflow_node` | 否 | 真正的对话，带 `workflow_run_id` 和 `node_id` |

落地要点：

- 创建运行时同时建两条记录：`workflow_runs` 一行 + `chat_sessions` 一行（`session_type='workflow'`，`id` 写回 `workflow_runs.session_id`）
- 可见会话白名单 `store.VisibleSessionTypeInClause`（`internal/store/session_queries.go`）要加上 `'workflow'`；节点类型 `'workflow_node'` 不加，天然被排除
- 节点会话标题：`流程名 · 节点名 · 第 N 轮`，只从运行详情里进
- 每完成一个节点，更新 `chat_sessions.updated_at` 和运行进度字段，让这一行浮到列表前面

### 列表行显示什么

```
[图标]  需求评审  [工作流]                     3 分钟前
        ● 运行中 · 3/5 步 · 风险评审
        ▰▰▰▰▰▰▱▱▱▱
```

- 图标：工作流专用图标，跟普通会话、群聊区分开
- 标题：流程名
- 状态：运行中（橙）/ 待你确认（橙）/ 已完成（绿）/ 失败（红）
- 进度：`已完成节点数 / 总节点数`，下面一条细进度条
- 第三段：当前正在跑的节点名；失败时是失败的那个节点名

### 分叉流水线的进度怎么算

分叉之后，「总共几步」本身是不确定的——没走的分支永远不会跑。所以不能拿一个百分比当唯一答案。

口径：

- **分母固定** = 图上的节点数。不动态收缩，否则进度条会跳来跳去。
- **分子** = 已经结束的节点数：成功 + 跳过 + 失败，按节点去重，**只增不减**。
- 分支判定后，没走的节点立刻标「跳过」，分子一次性补上，进度往前走，不会卡在 4/5。
- 循环重跑同一节点不增加分子；节点被重置也不扣分子（扣了会倒退，看起来像出错）。
- 因此**运行中可能已经 5/5**，这时靠状态文案和「第 N 轮」说明它还在动。

列表行：

- 运行中：`运行中 · 4/5 步 · 第 2 轮`，进度条用**不确定动画**（来回扫），不填固定比例
- 完成：满格
- 失败：停在失败位置，红色

详情页给准确分解：`成功 3 · 跳过 1 · 失败 0 · 待执行 1`。

为什么不显示百分比：

- 分叉后 100% 可能还有节点在跑（循环），百分比会骗人
- 动态分母会让进度倒退，用户以为出 bug

### 展示层：节点产出写入运行会话

运行会话（`session_type='workflow'`）不是只有进度，它是真正的消息流：

- 每个节点完成时，把产出作为一条消息写入运行会话，发言人标成该节点绑定的智能体，消息带 `node_id` 和步骤序号
- 系统行：步骤开始 / 结束 / 跳过 / 等待 / 恢复，写进同一条流
- 提问和确认是流里的交互卡片：提问复用现有提问卡片结构，确认是一张带按钮的卡片
- 节点会话（`workflow_node`）保留**原始执行上下文**（给执行用），展示以运行会话为准；需要看原始过程时从节点消息的「打开会话」进入

这正是群聊已经有的结构：群时间线可见并汇聚成员发言，成员会话隐藏并持有各自的执行。

### 一节点一会话

- 新建 `session_type='workflow_node'` 的会话，带 `workflow_run_id` 和 `node_id`
- 不同智能体之间不共享会话；上下文只靠变量显式传递

### 变量

| 变量 | 含义 | 上限 |
|---|---|---|
| `{{input}}` | 这次运行的用户输入 | 8000 字符 |
| `{{prev}}` | 所有「走了」的入边源节点的最新产出，按节点名分段 | 每个 4000 字符 |
| `{{step:节点id}}` | 指定节点的最新非 stale 产出 | 4000 字符 |

规则：

- 找不到变量（比如引用了不存在的节点）→ **直接失败并说明原因**，不做静默替换
- 产出超长 → 截断并标注「已截断，原文 N 字符」
- 不做「传全部历史」这种选项

## 界面

四个界面 + 一个辅助视图，交互 demo 已覆盖：

0. **会话列表**：工作流运行作为一行，显示状态和进度（见「会话与上下文」）
1. **流程库**：卡片列表，显示名称、项目、节点数、最近一次运行
2. **画布**：Vue Flow；左栏节点面板、中间画布、右侧配置面板。运行时节点按状态变色——这是「结构视图」
3. **运行会话（主视图）**：一条对话流。节点像群成员一样轮流发言，每段发言前面有「第 N 步 · 节点名 · 智能体」的分隔线；系统行记录跳过/等待；提问卡片和确认卡片直接长在流里，回答或通过后接着往下跑
4. **结构视图（辅助）**：旧的步骤时间线，按节点汇总状态和产出，从会话流右上角进入

为什么主视图是会话流而不是时间线：执行的本质就是一串智能体回合，聊天流是它的自然呈现；时间线是把对话折叠成摘要，用户再想看细节要进第二层、第三层，隔靴搔痒。改成会话流之后，看进度、看产出、回答问题、确认放行都在同一个界面里完成。

任务表单（现有页面）加一个单选：

- 执行内容：**一段提示词** / **一条工作流**
- 选「工作流」时，下面出现工作流下拉（只列同项目的），提示词输入框改成「传给工作流的输入」

任务执行记录里，工作流类型的执行显示「查看运行 →」，点进去就是运行详情。

画布上要能做的：

- 加节点（agent / script）、删节点
- 拖拽移动、拖拽连线
- 点节点改配置；点边改条件
- 缩放、适应窗口
- 运行态：节点边框按状态变色，走过的边高亮

## 接口

全部挂在 `/api/workflows` 前缀下（插件门控自动生效）：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/workflows` | 列表 |
| POST | `/api/workflows` | 新建 |
| GET | `/api/workflows/{id}` | 详情（含图） |
| PUT | `/api/workflows/{id}` | 保存（整张图） |
| DELETE | `/api/workflows/{id}` | 删除 |
| POST | `/api/workflows/{id}/run` | 手动运行 |
| GET | `/api/workflow-runs` | 运行列表（按流程过滤） |
| GET | `/api/workflow-runs/{id}` | 运行详情（含节点记录） |
| POST | `/api/workflow-runs/{id}/cancel` | 取消 |
| POST | `/api/workflow-runs/{id}/nodes/{nodeId}/retry` | 重跑单个节点 |
| POST | `/api/workflow-runs/{id}/confirm` | 确认点的通过/打回 |

改接口必须同步 `internal/api/openapi.yaml`。

## 文件布局

```
internal/plugin/workflow/
  plugin.go      // ID/Section/APIPrefixes/Enabled
  routes.go      // HTTP
  store.go       // 三张表读写
  graph.go       // 图校验、条件求值、就绪判定（纯函数，好测）
  engine.go      // 调度循环
  runner.go      // 调 service 执行一个节点（会话 / 脚本）
  graph_test.go
  engine_test.go
internal/dbschema/schema.go   // 工作流三张表
internal/db/schema_init.go    // 任务表加三列（建表 + 幂等 ALTER）
internal/plugin/all/all.go    // 注册一行

web/src/plugins/workflow/
  plugin.ts      // dock 页签声明
  i18n.ts
web/src/components/workflow/
  WorkflowTab.vue
  WorkflowCanvas.vue
  NodeInspector.vue
  RunDetail.vue
  ExecDetail.vue
```

依赖方向：`internal/plugin/workflow` 可以引 `internal/service`（tasks 插件就是这么做的），但 `service` 不许引 workflow。

## 分期

**P1 直线 + 定时入口**
画布 + 图存储 + agent 节点 + 顺序执行 + 运行详情 + 执行详情；定时任务可以选择跑工作流。
验收：画三个节点，手动点运行能跑通；再建一个每分钟触发的任务，能自动跑同一条流程。

**P2 分支 + 脚本节点**
`when` + `route` / `artifact` / `default` 边、`skipped` 状态、两种汇聚规则、脚本节点。
验收：评审失败走「修改」分支；脚本节点跑测试失败时走另一条边。

**P3 循环 + 打回 + 过期**
回边上限、确认点、`rejectTo`、`maxReworks`、`stale`。
验收：评审打回两次后转人工；重跑后下游拿不到旧产出。

**P4 并行**
并发上限 3、多入边汇聚、运行态同时显示多个 running。
验收：三个评审同时跑，总耗时接近最慢的一个。

## 风险与对策

| 风险 | 对策 |
|---|---|
| 上下文越跑越大 | 变量全部限长；不做「传全部历史」 |
| 一次运行开太多会话 | 并发上限 3，超出排队 |
| 循环烧钱 | 边上限 + 打回预算 + 运行总时长 |
| 工作流会话污染会话列表/项目统计 | 新 session_type；白名单已排除，但要全量检查按类型统计的查询 |
| 脚本节点权限过大 | 只在项目目录执行；界面明确提示；超时；输出截断 |
| 改图影响正在跑的运行 | 启动时快照，运行只用快照 |
| 进程重启导致半截运行 | 标 interrupted，不自动续跑 |
| 外部 CLI 全权限 | 节点上提示「此步拥有完整文件与命令权限」 |
| 打回后文件已被改，无法撤销 | 界面明确提示「重跑不会回滚已写入的文件」 |
| 定时任务绑定的流程被删除 | 触发时校验，记一条失败执行并提示「流程已删除」，不静默跳过 |
| 任务与流程不属于同一个项目 | 保存任务时校验，跨项目直接拒绝 |
| 定时触发与手动运行撞在一起 | 同一流程允许多个运行并行，但每个运行有自己的快照和会话；是否限制「同一流程同时只跑一个」放到设置里，默认不限制 |
| 会话列表要多查一次进度 | 进度存在 `workflow_runs` 的冗余字段里，列表只对 `session_type='workflow'` 的行做一次 LEFT JOIN，不为每行数节点 |
| 同一流程跑多次，列表里多行同名 | 标题后面带「第 N 次」，或按流程合并（第一版先不合并，避免隐藏运行记录） |
| 无人值守时模型提问导致卡死 | 默认禁止执行中提问；定时运行等待超时；进入等待必须发通知 |

## 测试

**Go（重点在纯函数）**

- 图校验：重复 id、悬空边、没有入口、自环
- 条件求值：when / route / artifact / default 的组合
- 就绪判定：两种汇聚规则 × 上游 skipped/failed 的组合
- 循环上限：超过 `maxLoops` 必须失败且错误可读
- 打回预算：用尽后进入 `waiting_approval`
- stale：旧产出不参与变量替换
- 快照：运行中改图不影响本次运行

**前端**

- 画布：加/删节点、连线、改条件、缩放
- 运行态：节点颜色、边高亮
- 执行详情：变量替换后的提示词、重试记录

**E2E**

- 一条直线跑通（三个节点，三个会话）
- 分支：失败走另一条边
- 循环：打回两次后转人工

## 待定

1. 流程是否允许跨项目（默认否，绑一个项目）
2. 运行记录保留多久（先跟随现有任务记录策略）
3. 脚本节点是否允许读环境变量（第一版只给最小集合）
