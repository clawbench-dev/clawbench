# 内置专家：委派模型 + 子任务权限（三期）设计

日期：2027-01-01
状态：已实现（2027-01-01，分支 `feat/builtin-delegation-model`）
实现：`internal/model/delegation.go`、`internal/agentcore/{subagent.go,prompt.go,run.go}`、`internal/ai/backends/builtin/backend.go`、`internal/agentstore/store.go`、`internal/handler/agent.go`、`internal/dbschema/schema.go` + `internal/db/schema_init.go`、`web/src/components/settings/AgentDelegationModelsDrawer.vue` + `SettingsAgentDetail.vue`、openapi 与中英文案；测试在 `internal/agentcore/subagent_delegation_test.go`、`internal/ai/backends/builtin/delegation_test.go`、`internal/model/delegation_test.go`、`internal/agentstore/delegation_models_test.go`、`internal/handler/agent_delegation_models_test.go`、`web/src/components/settings/__tests__/AgentDelegationModelsDrawer.test.ts`
关联：`docs/plans/2026-11-21-builtin-subagent-design.md`（一期：同步 `task`）、`docs/plans/2026-12-20-builtin-subagent-parallel-design.md`（二期：并行）、`internal/agentcore`、`internal/ai/backends/builtin`

## 一句话

给内置专家配**一组委派模型**，每个模型配一段「什么情况下用它」的说明，主模型在 `task` 里按说明挑一个模型跑子任务；同时 `task` 多一个可选的权限参数，让主模型按任务性质派只读子任务。两样都是「只换子任务，主回合不变」。

## 名字

叫**委派模型**（delegation model）。不叫「辅助模型」：设置里已经有一个「通用辅助模型」（`helper_model`，管标题、翻译、会议纪要那些小活），两个不是一回事，不能撞名。界面里 `task` 已经显示成「子任务」，所以「委派模型」只用在模型这一处，不引入新概念。

委派模型**可以是更高端的模型，也可以是更低端的模型**——它就是一条「模型 + 使用条件」的配置，方向由用户决定（主模型是贵的推理模型，把检索整理派给便宜的；主模型是普通模型，把难题派给更强的）。文档和界面文案都不要暗示它等于「小模型」。

## 1. 委派模型

### 配置

存在专家（`agents` 表）上，每个专家单独配一份列表，可以配多条，**条数不限**：

```json
[
  {"model": "p12:gpt-4o-mini", "prompt": "大范围搜索、整理文件清单这类只读调研"},
  {"model": "p3:claude-opus-4-5", "prompt": "需要深入分析或写复杂代码的子任务"}
]
```

- 存成一列 JSON：`agents.delegation_models TEXT NOT NULL DEFAULT '[]'`（照 `mcp_servers` / `tool_policy` 的存法）。一条 = `{model, prompt}`。
- `model`：模型 id，**带提供商范围**（`p<id>:<模型名>`，沿用 `ProviderScopedModelID`），这样委派模型可以和主模型不在同一个提供商上。同一个模型只配一条（重复会被拒）。
- `prompt`：用户写的「什么条件下用这个模型」，**一条一个，各写各的**。主模型不用在条件里引用名字，条件就是选它的依据。
- 没有「名字」这个字段：模型 id 本身就是 `task` 的 `model` 参数要填的值（唯一、不用用户另起名）。
- 一条必须**模型和条件都填**才生效。只填了模型没写条件（或只写了条件没选模型）的条目不生效：不出现在系统提示词里，也不进 `task` 的 `model` 可选值；界面在该条上标「未写使用条件，暂不生效」。全都没生效 = 等于没配。
- 新增列只需 `ALTER TABLE ... ADD COLUMN`，照 `skip_project_context` 的写法在 `schema_init.go` 里补一次探测；**不升 `ConfigVersion`**，这不是 `config.yaml` 字段。

### 主模型怎么知道

有生效的委派模型时，在系统提示词里多一节 `<delegation>`（`internal/agentcore/prompt.go` 本来就是按节拼的，加一节不破坏结构）：

```
<delegation>
You may run a sub-task on a different model: pass model: "<id>" on a task call. Omit it to use your own model.
- "<id1>": <condition 1>
- "<id2>": <condition 2>
</delegation>
```

- `<id>` 就是上面配的模型 id（带提供商范围的那串），模型原样填进 `task` 的 `model` 参数。
- 这段文字是**给主模型看的规则**，用不用、用哪个由模型自己判断，不是代码里的 if。条件要写成明确指令（「需要快速检索大量文件时用」），而不是描述。
- 一条都没生效时，`<delegation>` 整节不出现，`task` 的参数表里也没有 `model` 选项——没配的东西压根不给模型看见，和权限的「不允许的工具不声明」同一条原则。

### `task` 的参数

```json
{
  "description": "查找支付相关代码",
  "prompt": "在 /repo 里搜索所有与支付相关的文件……",
  "model": "p12:gpt-4o-mini",
  "mode": "read"
}
```

- `model`：可选，**枚举 = 当前生效的委派模型 id 列表**（动态生成；`tools/argcheck.go` 的 `enum` 校验已经支持）。不传 = 用主模型自己。没生效的模型不在枚举里，模型发不出去。
- `mode`：可选，`"read"` / `"write"`，见 §2。不传 = 与父相同。

### 子智能体怎么换模型

现在 `childSpec`（`internal/agentcore/subagent.go:219`）是把父的 `Spec` 整个复制一份。改成：`model` 命中某个委派模型时，把下面几项**一起**换成那个模型的那套：

| 字段 | 为什么必须换 |
|---|---|
| `Client` | 模型地址（协议、端点、密钥、模型名） |
| `ContextWindow` | 不换的话压缩门限还按主模型的窗口算，会误判 |
| `MaxOutputTokens` | 同上，按端点自己的输出上限给 |
| `ThinkingEffort` | 清空为 `""`（自动）：主模型的高档位那个模型未必支持，传了会被端点拒 |
| `Summarize` | 压缩摘要也用那个模型的客户端，不然子压缩会拿主模型的地址去算 |

**难点**：`agentcore` 这层只拿到一个造好的 `llm.Client`，不知道提供商是什么。所以在 `internal/ai/backends/builtin/backend.go` 的 `buildSpec` 里就把每条生效委派模型的客户端和它的窗口/输出上限/摘要器解析好，塞进 `Spec` 的新字段（例如 `Delegations []DelegationModel{ID, Client, ContextWindow, MaxOutputTokens, Summarize}`）；`agentcore` 只负责「换成它」，不碰任何提供商逻辑。`buildClient` / `ModelTokenWindowForProvider` / `OutputTokenBudgetForProvider` 都是现成的，复用即可。

**配坏了不能拖垮整轮**：某条委派模型解析失败（提供商被删、模型名不在了、协议不支持）时，**只有这一条当作没配**——不进 `Spec.Delegations`、不出现在 `<delegation>` 与枚举里；其它条照常可用；全坏了就是没配。不报错、不静默改走别的模型。

### 委派模型的用量不记账

用委派模型跑的子任务，它的 token 用量**不并进父回合的账**，也不记到主模型名下——就当没发生。

实现上就是 `runChild` 里那一步 `t.r.addUsage(usage)`（`internal/agentcore/subagent.go:300`）对委派模型子跳过：既不累加 token，也不让它的 `ResponseModelID` 覆盖父的（`addUsage` 里是「最后一次报的模型胜出」，不调用就都不会发生）。于是这一轮的 `chat_metadata`（token、模型名）只反映主模型自己的花销。用量统计页里查不到委派模型的消耗，这是有意的取舍。

## 2. 子任务权限

`task` 的 `mode` 参数决定这次子任务的权限：

- 不传：与父相同（现状，一行不改）。
- `"read"`：子 `Policy = 父当前 Policy.ForMode(model.ModeRead)` → 只有 `fs.read`。
- `"write"`：`ForMode(model.ModeWrite)` → `fs.read + fs.write`，不能跑命令。
- **只窄不宽**：`ForMode` 本身就是与父授权取交集（`internal/model/toolpolicy.go:246`），传了 `"write"` 也不会给一个只有只读授权的父专家加出写权限。
- 父本身就是只读时，`"write"` / `"read"` 都是同结果（仍是只读）。

提示词（`taskTool.Guidelines()` 和 `Spec().Description`）补：查代码、调研这类不需要改文件的子任务，传 `mode: "read"`；要改文件但不跑命令传 `mode: "write"`；要跑命令或不确定就不传。

**副作用要写清楚**：`read` 会把「跑命令」也去掉，不只是不能写文件——查东西时不能用 `bash` 里的 `grep`，只能用内置的 `grep` 工具。提示词里说一句，模型才不会以为能 shell 出去。

## 3. 不变的

- 递归深度仍是 1（委派模型的子也不能再派子）。
- 父子共用一本预算账（轮数、工具次数、子任务数）。
- 权限永远只能跟父一样或更窄，`task` 不是新的能力位。
- 委派模型不支持看图时，`buildTools` 按子自己的 `Client.SupportsVision()` 决定读图工具，天然降级（`filterVisionlessRead`），不用额外写。

## 4. 接受的代价 / 风险

- **用量不记账**：委派模型的 token 不并入父回合、也不记到主模型名下（见 §1「委派模型的用量不记账」），用量统计里看不到它的消耗。
- **成本**：每次用委派模型都是一次真实模型调用，只是不在统计里体现。预算账（轮数、工具次数、子任务数父子共用）照样兜底。
- **软约束**：主模型可能不用委派模型，或者该用的时候没用——条件是你写的提示词，措辞质量决定触发率。条数不限，配得越多提示词越长、主模型越容易挑花眼，建议只配真有区别的几条。
- **卡片不显示用了哪个模型**：`task` 卡片现有渲染（`web/src/chatRenderers/agent/index.ts` 的 `renderAgentCall`）只显示 description 和 prompt。`mode` / `model` 两个参数先不进卡片展示，能展开看到工具入参就够；要加展示另说。

## 要动的文件

| 位置 | 内容 |
|---|---|
| `internal/dbschema/schema.go`、`internal/db/schema_init.go` | `agents` 表加 `delegation_models TEXT NOT NULL DEFAULT '[]'` + 老库 `ALTER` 探测（照 `skip_project_context`） |
| `internal/model/agent.go` | `Agent` 加 `DelegationModels []DelegationModel`（json 字段 `delegationModels`，元素 `{model, prompt}`）+ 归一化/校验（去空、同模型去重） |
| `internal/agentstore/store.go` | 读/写/拷贝/`AgentPatch` 加 `DelegationModels` |
| `internal/handler/agent.go` | PATCH 校验：每条 `model` 非空时必须能解析（带提供商范围的 id 走和 `preferred_model` 一样的校验口径）；`prompt` 限长；同一模型重复被拒 |
| `internal/ai/backends/builtin/backend.go` | `buildSpec` 为每条生效委派模型解析客户端/窗口/输出上限/摘要器，塞进 `Spec.Delegations`；某条解析失败只跳过该条 |
| `internal/agentcore/run.go` | `Spec` 加 `Delegations []DelegationModel` 字段 |
| `internal/agentcore/prompt.go` | `buildSystemPrompt` 有生效委派模型时加 `<delegation>` 节（列出每条 id 与条件） |
| `internal/agentcore/subagent.go` | `taskTool.Spec()` 的 `model`（枚举 = 生效委派模型 id）/ `mode` 两个可选参数；`Guidelines()` 补权限与委派模型说明；`childSpec` 按 `model` 换模型、按 `mode` 收窄权限；委派模型子的用量不调 `addUsage` |
| `internal/api/openapi.yaml` | agent PATCH 字段表加 `delegation_models` 与说明 |
| `web/src/composables/useAgents.ts` | `Agent` 类型加 `delegationModels` |
| `web/src/components/settings/SettingsAgentDetail.vue` | 「智能体运行框架」区加一行「委派模型」，点开抽屉增删条目（选模型 + 写条件）；未写条件的条目标「未写使用条件，暂不生效」 |
| `web/src/i18n/locales/{zh,en}.ts` | 文案（「委派模型」「使用条件」「未写使用条件，暂不生效」等） |

## 测试

- **内核**：`model` 命中某条委派模型时子 `Client` / `ContextWindow` / `MaxOutputTokens` / `Summarize` 都换成该条的那套；不传时与现状一致；**委派模型子的 token 不进父的用量账，父的 `ResponseModelID` 也不被它覆盖**（同一用例里对比用主模型的子：仍照常并入）；多条委派模型时选哪条就换哪条；`mode: "read"` 时子的 `Policy` 只有 `fs.read`；`mode: "write"` 时不含 `exec`；只读父 + `mode: "write"` 仍只读（只窄不宽）；没生效的委派模型不在 `task` 的 `model` 枚举里；某条委派模型解析失败只跳过该条、其它条照常。
- **提示词**：有生效委派模型时系统提示词有 `<delegation>` 节且列出每条 id 与条件；一条都没生效时没有这一节。
- **接口**：PATCH 保存/清空 `delegation_models`；非法模型 id 被拒；同一模型重复被拒；空 prompt 的条目不生效。
- **前端**：专家详情页「委派模型」抽屉的增删与保存（照现有 `SettingsAgentDetail.test.ts`）。
- **验证命令**：`go test ./internal/agentcore/ ./internal/ai/backends/builtin/ ./internal/model/ ./internal/handler/ -run <相关>`、`npx vitest run web/src/components/settings/__tests__/SettingsAgentDetail.test.ts`。

## 分期

本文 = 三期：委派模型（每个专家单独配一组，每条 = 模型 + 使用条件，`task` 的 `model` 参数按条件选一个）+ `task` 的 `mode` 权限参数。异步 spawn、子专家类型预设仍未做。

## 端到端走查发现并修掉的两个问题（2027-01-01）

独立实例（端口 23457，数据目录 `/tmp/cb-delegation-e2e/data`，真实模型）走查时发现：

1. **只读子任务仍拿到凭证工具**：`ExtraTools`（`secret_run` / `secret_http` 等凭证工具）是按**父**的能力位装配的，`childSpec` 复制给子时没有按收窄后的策略过滤。实测 `mode: "read"` 的子任务调用了 3 次 `secret_run`（等于跑了 shell），只读形同虚设。
   修法：`tools.CapabilityGated` 可选接口（`RequiredCapability() string`），`secret_http` / `secret_run` 声明需要 `exec`；`runner.buildTools` 装配 `ExtraTools` 时按**本次 run 的策略**过滤。回归测试 `TestDelegation_ExtraToolsRespectNarrowedPolicy`。
2. **重启后委派模型丢了**：`internal/model/refresh.go` 的 `loadAgentsFromDBRows` / `scanAgentRow`（启动载入内存走的那条）没有读 `delegation_models` 列，只在 `agentstore.LoadAgentsFromDB` 里加了。表现：保存后当次生效，重启后设置页显示「未配置」。
   修法：那条 SELECT 与扫描补上该列并解码；测试夹具表补列；回归测试 `TestLoadAgentsIntoMemoryFromDB_ReadsDelegationModels`。

## 追加（2027-01-01）：委派模型带思考深度 + 按钮风格

- 委派模型每条新增 `thinkingEffort`（`auto` / `low` / `medium` / `high`，空串或 `auto` = 自动），
  模型层 `DelegationModel.ThinkingEffort` 归一化与校验（未知值 400）；builtin 解析时带进
  `agentcore.DelegationModel`，`childSpec` 换模型时把子任务的思考档位设成它（不再是清空为自动）。
- 抽屉里的行内按钮（「移除」「添加」）改用最新的内联动作按钮 `.link-btn`
  （design-guide §按钮 第 4 类：下划线文字 + 可选图标、无边框无底色），共享类落在
  `web/css/components.css`；抽屉页脚仍是 `.fbtn--lg`（决定一件事的按钮）。
- 思考深度用共享分段控件 `.seg` / `.seg-btn`（auto / low / medium / high）。
