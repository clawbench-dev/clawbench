---
name: workflow-authoring
description: 用内置 MCP 工具新建/修改工作流（流程）时的做法：字段约束、路由块与回边规则、先 check 再交付、常见 400 定位。
---

# 建/改工作流（流程）

## 适用
- 用户要「建一个工作流 / 流程 / 样例流程」，或让 AI 代建、代改一张节点图。
- 用 `create_workflow` / `update_workflow` / `check_workflow` / `get_workflow` 这几个内置 MCP 工具时。
不适用：只跑一次流程、只改流程名（用 `update_workflow` 只传 name 即可）。

## 步骤
1. **先查专家 id**：`list_agents`。agent 节点的 `agentId` 必须是真实存在的 id（常见 `builtin`、`codebuddy`），不能凭印象写。
2. **设计图**：节点 id 用 `n1`、`n2`…，边 id 用 `e1`、`e2`…；坐标全部不填，工具会按层次自动排版（只要有一个节点带了坐标就整体不排）。
3. **`create_workflow`**：传 `name`、可选 `description`、`graph{nodes, edges}`。
4. **`check_workflow`**：建完立刻调一次。`runnable=false` 时按 `issues` 里的 `node_id` 逐条修——最常见是「还没有选择专家」「提示词是空的」。
5. **改图用 `update_workflow`**：`graph` 是**整张替换**不是增量。先 `get_workflow` 读原图，在返回的图上改完整体传回；只传一个节点会把其它节点删掉。
6. 交付时告诉用户流程 id、节点数、怎么跑（在流程列表里点运行）。

## 字段约束（写错就 400）
- **不要传 `version`**：工具入参的 schema 里没有这个字段，写了直接报 `unexpected additional properties ["version"]`，工具自己会补。
- 节点：`id`（唯一）、`type`（`agent`）、`name`。**节点只有专家一种**（原来的 script 节点整个删了，传 `type: "script"` 会被拒绝）。
  - 节点字段：`agentId` 必填、`prompt` 必填。可选 `model`、`thinkingEffort`、`modeId`、`allowQuestion`（布尔，缺省 `true`，只在交互式运行下生效）、`confirmBeforeHandoff`（布尔，缺省 `false`：交互式下这个节点写出交接卡后先停下来等用户点「提交到下一步」）、`maxRetries`(0–5)、`retryDelaySec`(0–60)、`timeoutSec`(60–7200)。`allowQuestion` 开着：交互式运行下这个节点提问就停下来等你回答；关着：它不许提问（提示词要求按最合理假设继续）。**无人值守是最高约束**，一开就压过这个开关（节点开不开都不问）。旧的 `confirm{enabled}` 与上一版的 `confirmBeforeNext` 都已废弃（旧键解码时忽略）；缺省关，只有打开的节点才会在交互式下停下来等用户点交接卡。
- 边：`id`（唯一）、`from`、`to`、`when`（`success` 默认 / `failure` / `always`）、`condition{type,prompt}`、`default`、`label`、`maxLoops`(1–20)。
- 提示词变量：`{{input}}` `{{prev}}` `{{step:节点id}}` `{{now}}` `{{round}}` `{{trigger}}` `{{project.path}}`。

## 交接卡与分支
- **节点之间的交接靠 AI 写的交接卡**：`cb-card` 的内置卡片 `handoff`，内联在回复里，`data: {handoff, routes?}`——`handoff` 是交给下一步的内容（下游 `{{prev}}` / `{{step:id}}` 取的就是它），`routes` 是命中的条件边 id（**数组，可一次命中多条线**）。**下一步只能看到卡里的 `handoff`、看不到回复正文**：要交的完整成品（原文、数据、清单）必须写进 `handoff`，别把成品写在正文、卡里只写梗概；要交接时正文尽量简短，想跟用户聊天 / 澄清时不用写卡。写流程提示词时也别让节点「把结果写在回复里」——要写「把完整结果写进交接卡的 handoff」。
- 交接卡的提示词片段（含示例）由引擎自动注入，**提示词里不用写块语法**；只需要用白话把任务写清楚。
- 出边用 `condition: {type: "prompt", prompt: "一句白话条件"}` 表示「上一步输出符合这句条件才走」；专家按这句判断，把命中的边 id 写进交接卡的 `routes`。
- 同一节点最多一条 `default: true` 的兜底边。
- 有带条件提示词的出边时最好配一条 default 边，否则没命中任何出边会「没有命中任何出边」而失败。

## 回边（循环）
- 指向上游的边（目标能走回源）就是回边，`maxLoops` 是循环上限，默认 3。
- 两条回边覆盖的节点不能**部分重叠**（完全包含或完全分开可以），否则 400。
- 同一对节点之间同方向只能有一条边。

## 结构硬规则
- 入口节点 = 没有入边的节点，至少一个。
- 所有节点必须从入口可达。
- 节点数 ≤ 50，边数 ≤ 100。

## 坑
- **报错只给一句话时**，别硬猜：先 `check_workflow` 看逐条问题清单（`details` 现在也会拼进错误文本里）。
- **执行模式是运行级的，不是图里的配置**：手动运行默认**交互式**（开着 `confirmBeforeHandoff` 的节点写出交接卡后停在「等你回答」，等用户点「提交到下一步」；不点就在会话里接着聊、AI 再出一张新卡），定时触发默认**无人值守**（审批自动通过、提问跳过、交接卡自动提交；AI 没写交接卡时引擎会自动催它写，催到上限仍不写就判这一步失败）。无人值守时提示词里会要求模型按最合理假设继续；设计给定时任务跑的流程别依赖「停下等人」。
- 别在提示词里让节点「等用户确认再继续」——交互式的等待是引擎在交接卡出现后自己停的，不需要提示词配合。
- 建错了又没有 update 工具可用时，只能 `delete_workflow` 重建（删除要用户确认）。
- 第一次建漏了 `agentId` 时保存能过、`check_workflow` 才报错——所以第 4 步不能省。
- 出厂技能是二进制内嵌的，改它要重新编译；「自我提升」改的托管技能在数据目录，不会随版本发布。

## 验证
- `check_workflow` 返回 `runnable: true` 且 `issues: []`。
- 汇报里给出流程 id 和「节点 → 作用」的清单。
