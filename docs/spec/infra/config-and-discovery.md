# 配置与自动发现

ClawBench 支持零配置启动：安装 CLI 工具后直接运行 `./clawbench`，系统自动发现可用的智能体运行框架和模型并应用默认配置。首次访问时[欢迎面板](../features/setup-wizard.md)展示检测结果和安装入口。手动配置是可选增强；Agent 以数据库存储为主，YAML 用于手动定义的特殊 Agent。

## 流程图

### 启动时自动发现流程

```mermaid
flowchart TD
    A[服务启动 main.go] --> B[InitDB 迁移<br/>含 schema_migrations 台账]
    B --> C[model.RefreshAgents<br/>SkipDiscovery: true 同步]
    C --> C1[1. 探测 PATH 中的 CLI<br/>插入新 agent + 同步 acp_command]
    C1 --> C2[2. 加载 config/agents/*.yaml]
    C2 --> C3[3. 从 DB 重载内存<br/>填充运行时字段 + 组装 system prompt]
    C3 --> D[系统就绪<br/>立即接受请求]
    D --> E[model.StartModelDiscoveryAsync<br/>后台 goroutine]
    E --> E1[各后端发现模型并落库<br/>仅更新自动管理的 agent]
    E1 --> E2[加锁重载内存<br/>handler.WithConfigLock]
    E2 --> E3[广播 WS agents_updated]
    E3 --> F[前端 loadAgents:true 重拉]
```

`RefreshAgents`（`internal/model/refresh.go`）是**同步**入口：只做 CLI 探测、
YAML 加载与内存重载（约 0.1s，CLI 探测已并行），启动与
`POST /api/harnesses/rescan` 都调用它。模型探测会 fork 各家 CLI（antigravity
未登录时挂满超时，串行合计约 18s），因此被拆到
`StartModelDiscoveryAsync`（同一文件）在后台执行：探测 → 落库 → 加锁重载内存
→ 回调，由 `cmd/server/main.go` 在回调里广播 WS 事件 `agents_updated`。
启动必须先同步加载 agent，因为默认 agent 选择与
`scheduler.LoadTasksFromDB`（其会校验 `task.AgentID` 是否存在，未知 agent
会静默跳过 cron 注册）都依赖 `model.Agent` 已就绪。

这套双入口取代了原先的五步串行流程
（`SyncDiscoverAgentsDB` → `LoadYamlAgents` → `SyncDiscoverModels` →
`MergeDiscoveredDataDB` → `AsyncRefreshModelCache`）：
那套流程每一步都各自查库、各自重载内存，同一批发现探测在一次启动中跑两遍，
且"加载 agent 到内存并组装 prompt"有两份独立实现。历史遗留的
`AsyncRefreshModelCache` 当初因"同步与异步各探一遍且都不缓存"被移除；现在
`DiscoveryCache`（TTL 5 分钟）已去重，该反对理由不再成立。

### 模型来源与解析

```mermaid
flowchart TD
    A[BackendSpec 注册于 backends 包] --> B{ModelSource 类型}
    B -->|StaticSource| C[内置清单<br/>CLI 存在时可用]
    B -->|PluginSource| E[自定义探测<br/>配置文件/二进制/打包 JS]
    C --> F[DiscoveryCache<br/>TTL 5 分钟]
    E --> F
    F --> G[本地发现的模型清单]
    H[ACP 运行时<br/>NewSession/ConfigOptions] --> I[AgentCapabilityRegistry<br/>持久化到 acp_available_models]
    I --> J[ACP 模型列表]
    G --> K[ResolveModels<br/>唯一合并点]
    J --> K
    K --> L[最终列表<br/>/api/agents 与 WS model_list_update]
```

## 功能与设计要点

### 功能清单

- **零配置启动**：没有 `config.yaml` 也能运行，系统自动填充所有默认值（端口、密码、TTS 引擎等）。`config.yaml` 是可选的增强，不是必须的前置步骤
- **旧配置项名字只在启动时洗一次**：`internal/cfgmigrate` 管 `config.yaml` 的 `config_version`。文件没有这个键（或小于当前版本）时，启动流程把旧名字搬走、废弃键与早已不存在的整段删掉、旧值归一，整文件写回并打上版本号（写回失败只记 warn，不影响启动）。之后读配置的代码只认一种名字，没有兼容分支——新增改名要加版本号并在 `Clean` 里加规则。注意：这只覆盖 `config.yaml` 的配置项名字，数据库迁移仍走 `schema_migrations`，历史聊天内容与活着的旧客户端另有兼容逻辑
- **版本号不能忘（硬约束）**：`internal/cfgmigrate/config_keys_test.go` 的 `TestConfigKeysSnapshot` 钉住三件事——快照 `testdata/config_keys.txt` 的版本号 == 代码里的 `ConfigVersion`、快照的键集合 == 当前 `model.Config` 的全部 yaml 叶子路径、`docs/user-guide/configuration.md` 里 `config_version` 的值 == `ConfigVersion`。改了配置字段名或删了字段，这个测试必红；生成器 `TestConfigKeysSnapshot_Generator`（`GEN_CONFIG_SNAPSHOT=1`）还会拒绝在「有键消失但 `ConfigVersion` 没升」时改写快照，删/改字段绕不过去。操作顺序：加清洗规则 → `ConfigVersion` 加一 → 重生成快照 → 改文档默认值。只新增字段不需要升号，重生成快照即可
- **首次访问欢迎面板**：用户首次访问时显示 `WelcomeOverlay`（不是分步向导）。[WelcomeOverlay 详情](../features/setup-wizard.md)。Agent 创建通过自动发现或 `AgentInstallDialog` 完成，不存在 `/api/setup/*` 端点
- **Agent 自动发现**：启动时检测 PATH 中是否存在 AI CLI 工具，为新发现的工具自动在数据库中创建 Agent（含 ACP 命令检测，即检查后端规格中的 `AcpCommand` 字段）。用户安装新 CLI 后重启即自动识别
- **传输只有一条**：有 `acp_command` 的专家一律走 ACP stdio，`Transport` 是推导值（`Agent.DeriveTransport()`），库里那列已删除。没有 ACP 命令的专家根本跑不起来，所以不存在传输切换（PATCH `transport` 会被 400 拒绝）。唯一的例外是内置专家，它的值是 `in-process`（进程内实现，不走 CLI 也不走 ACP）。已移除后端（vecli）的清理迁移曾经存在，现已随代码一起删除；老库里如果还留着这类没有 ACP、也没有进程内实现的条目，它们跑不动，需要手动删除（删除时按删除接口同一套接管把会话交给存活专家）
- **Model 自动发现**：每个后端在自己的包内注册一个 `model.ModelSource`（`RegisterModelSource`），共两种形态：
  - `StaticSource` —— 内置清单，仅在该 CLI 存在时可用（kimi / mimo）
  - `PluginSource` —— 自定义探测，应对单一命令无法覆盖的布局（codebuddy 读 product JSON 与运行时缓存、codex 读缓存并扫描二进制字符串、claude 扫描二进制 + 读取 settings.json 覆盖、qoder / qodercn 读本地缓存）

  纯 ACP 后端（zcode / dsh / hermes / cursor / commandcode / doubao / omp）不注册 `ModelSource`：它们的模型清单只来自 ACP 的 `configOptions` / `session/new` 的 `models`（`ResolveModels` 的 ACP 独有分支），因此没有本地的「刷新模型」入口。

  发现结果由 `DiscoveryCache` 按后端缓存 5 分钟；显式刷新（`refresh-models` / `rescan`）会先失效缓存再重新探测。内置清单分散在各后端子包的 `catalog.go`（`internal/ai/backends/<id>/`），更新清单只动那个后端自己的目录
- **模型列表由服务端合并**：`ResolveModels`（`internal/model/modelcatalog.go`）是唯一的合并点。规则：
  - **具体 ACP 列表在存在时对成员资格有权威性** —— agent 最清楚自己能跑哪些模型；本地清单可能过时（端点被重定向、模型在服务端下线），ACP 未上报的本地模型会被剔除
  - **档位别名（tier alias）不参与成员资格判定**。claude 经 ACP 上报的是 `opus`/`sonnet`/`haiku` 这类**档位** ID，其显示名携带被重定向后的真实模型；本地发现的是 `claude-sonnet-4-6` 这类具体 ID，两者 ID 永不相等。若把别名列表也当作成员资格依据，会剔掉全部本地模型、只留若干条显示同名真实模型的别名条目（这正是历史上 Issue #404 的问题）。因此别名改为**对齐到对应的本地骨架条目**：保留具体 ID（agent 仍能识别），仅取其显示名。本地骨架无法代表的别名仍会追加，避免用户可选档位静默丢失；元档位 `default` 是回退标记而非模型，始终跳过
  - **本地清单提供顺序与名称**；同名 ID 时 ACP 的显示名优先
  - ACP 独有的具体模型按 ACP 顺序追加
  - 恰好一个模型是默认：会话当前模型 > 本地默认标记 > 列表首项

  前端不做任何合并，只渲染后端给出的 `resolvedModels`。本地清单不再单独下发——没有第二种传输要切，保留一份「未合并的原始列表」只会让客户端多一套合并规则。

- **ACP 未确认时不展示发现结果当猜测列表**：该 agent 有 `acp_command` 且 ACP 运行时**从未上报过**模型（`ai.HasConfirmedACPModels` 为假，数据源是 `AgentCapabilityRegistry`，经 `harnesses.acp_available_models` 持久化）时，`GET /api/agents` 与 `POST /api/harnesses/{id}/refresh-models` 的 `models` 返回**空数组**（发现结果照常落库）。
  - **理由**：ACP 协议没有「客户端默认模型」的概念——模型是 `category: "model"` 的会话配置项，agent 在 `session/new` 自带 `currentValue`，客户端只需显示、可选地改。在 agent 开口之前，本地发现的列表只是猜测；把它当可运行模型展示，会让前端推导出一个「默认模型」并在首条消息里作为 `modelId` 发回，触发一次 `session/set_config_option`，可能选中 agent 无法运行的模型（新装用户在首次 ACP 会话前必然踩到）。
  - **发送侧同步门控**：`service.BuildChatRequest` 的 `resolveAgentConfig` 在该状态下**跳过** `agent.DefaultModelID()` 兜底（`DefaultModelID` 含 `PreferredModel`，故一并覆盖），使 `ai.ChatRequest.Model` 保持空 —— `applyModelSelection` 对空值直接返回，不发任何模型 RPC，由 agent 用自己的默认。**显式选择一律尊重**（请求参数 / `chat_sessions.model` 持久值 / `preferredModel` 均不受影响）——那是用户意图，不是猜测。
  - **前端**：列表为空时模型 chip 显示占位（`chat.sessionInfo.default`），发送路径的 `modelId: currentModelId.value || undefined` 自然不发。`agent.models` 是唯一基线，切换会话时按当前 agent 重新解析（`reconcileModelSelection`），不存在第二种传输的基线要回落。
  - **不在范围**：定时任务（`scheduler.go` 直接构造 `ai.ChatRequest`，不走 `BuildChatRequest`）与设置页的 preferred-model 选择器保持现状。

  **三条下发通道同构**（`internal/ai/acp_events.go` 的 `EnrichModelList` 是唯一实现）：
  - `GET /api/agents` → `agents[].models`，以及 `acpStates[].modelListState.{models,resolvedModels}`
  - `GET /api/ai/chat` → `modelListState.{models,resolvedModels}`（新建会话从不与 ACP 通信，其模型列表只能来自这里，由 agent 级能力注册表解析；进程内专家不返回该字段）
  - WS `model_list_update` → 同一组字段
  - `POST /api/harnesses/{id}/refresh-models` → `{ models, acpState? }`（`models` 为与已缓存 ACP 列表合并后的结果；无 ACP 的 agent 直接返回发现结果。ACP agent 见下条「刷新策略」）

  四者形状必须一致：此前 `/api/ai/chat` 只返回原始 ACP 列表，任何只消费 `models` 的客户端都会丢掉全部本地模型。当 agent 没有本地列表可合并时，`resolvedModels` 为空但 `models` 仍返回——整条列表丢失比未合并且更糟。`refresh-models` 曾只返回原始发现结果，于是在 ACP 下点一次刷新就会把「agent 实际能跑的模型」替换成本地骨架（含运行时不支持的条目）。
- **刷新策略（`refresh-models`）**：
  - **ACP**（`agentUsesACP`：有 `acp_command`，即 `Agent.SupportsACP()`）：**直接问 agent 本身**——`ai.ProbeACPState` 建一个**临时** ACP 会话（连接不入池，避免污染 `GetCurrentModelIDByAgentID` 与正在跑的会话），从 `session/new` 响应取模型/模式/思考等级，再等 `available_commands_update` 稳定后取斜杠命令，写回 `AgentCapabilityRegistry`（用 merge 式 `Update*` 而非 `ForceUpdate`：后者整结构替换，会把命令清空），最后 `session/delete` 删除临时会话。
  - **`session/delete` 不查能力位**（`sendDeleteSession`）：CodeBuddy 实现了该方法却不广告 `sessionCapabilities`，按能力跳过会每次刷新泄漏一个孤儿会话。永久删除路径 `deleteACPSession` 仍保留能力位门控。
  - **探测失败不回落到本地发现**：本地清单只是猜测，回落会把不可运行的模型当成可运行。失败返回 500 `ModelDiscoveryFailed`（`detail.detail` 带原因）；无项目 Cookie 时 400 `NoProjectSelected`（`session/new` 要求绝对 cwd）。
  - **进程内专家**：重跑该后端的本地发现并落库（内置专家的模式/思考等级由本 build 固定，不走 ACP 握手）。
  - **命令等待窗口**：CodeBuddy 的插件/skill 命令要等 PluginManager 加载完（`codebuddyPluginLoadDelay` ≈ 4s）才推，窗口短了只会拿到内置命令；其他后端 1.5s / 400ms 静默。空结果表示「agent 没推」→ 保留已有列表，不清空 `/` 菜单。
  - 响应 `acpState`（仅 ACP 分支）含 `{ commands, modeState?, thinkingEffortState? }`，只带**可用列表**与 agent 自报的 current id，不带用户选择。前端 `applyRefreshedACPState` 把它推进 mode/思考/命令三处（仅当 agent 是当前会话的 agent，否则会改错会话的 chip）。
- **ACP 模型持久化**：ACP 上报的模型列表写入 `harnesses.acp_available_models`，因此重启后仍然可见。此前它只存在于内存，导致同一 agent 的模型列表在重启前后跳变（首个 ACP 会话前是本地清单，之后是 ACP 列表）
- **后台模型刷新**：模型探测在启动后台执行（`model.StartModelDiscoveryAsync`，`internal/model/refresh.go`）。完成后服务端广播 WS 事件 `agents_updated`，前端 `useAgents` 收到后强制重拉 `GET /api/agents`。手动刷新仍走 `POST /api/harnesses/rescan`（失效缓存、重跑完整发现）或单个智能体运行框架的 `POST /api/harnesses/{id}/refresh-models`（只重探那个智能体运行框架的模型）
- **用户配置优先**：用户手动定义的模型列表不会被自动发现覆盖（`models_auto_detected = 0` 且列表非空即受保护）；自动管理的 agent 保持其自动管理状态，该标记不是单向闩锁
- **用户自定义 ACP（issue #557）**：内置后端之外的工具，只要它能以 **stdio 方式说 ACP**，就能通过「设置 → 智能体运行框架 → 添加智能体运行框架」接入，无需为它写后端子包。创建只需两项：名称 + 启动命令（如 `trae acp`）。四个约束：
  - **它现在是一个智能体运行框架实例**（`vendor = custom-acp`，刻意不在 `BackendRegistry` 里）。这是承重的：`model.RefreshAgents` 的 `syncHarnessInfrastructure` 按 vendor 重写 `acp_command`（`UPDATE harnesses … WHERE vendor = ?`），自定义智能体运行框架一旦借用 `claude`、`codex` 这类内置 vendor，用户填的命令会在下一次重新扫描或启动时被内置适配器的命令**静默覆盖**。用注册表里不存在的 vendor，那条同步永远碰不到它。`POST /api/harnesses` 不接受客户端指定「厂商之外的 backend」：`vendor` 只能是注册表里的厂商或 `custom-acp`，后者必须带 `acp_command`。
  - **能力全部来自智能体运行框架那一行**。没有 spec 就没有 `ModelSource`、没有 `ThinkingEffortLevels`；传输固定 `acp-stdio`（`Agent.SupportsACP()` 就是 `AcpCommand != ""`），模型 / 模式 / 斜杠命令 / 思考档位都在首次 `session/new` 握手后由该智能体运行框架上报并落到 `harnesses` 行。此前 `models` 为空是**正常状态**（客户端显示「默认」占位，发送时不带 `modelId`），不是配置错误——自检里对应项是 `warn` 而非 `fail`。
  - **命令按空格拆分，不支持引号**（`strings.Fields`，与 `acp_conn_lifecycle.go` 的 spawn 同一实现）。因此带空格或引号的参数无法表达；上限 4096 字节（`service.MaxAcpCommandBytes`）。这条限制**不是安全边界**——同一用户本来就能用终端 API 执行任意命令；它只约束 DB 行与设置输入。
  - **`acp_command` 可编辑，但仅限无 spec 的智能体运行框架**：`PATCH /api/harnesses` 对 `FindSpecByBackend(vendor) != nil` 的实例直接返回 `400 AcpCommandManagedByDiscovery`（内置命令归自动发现所有，改了也会被同步回去）。改非空命令会**清空该实例的能力快照**（模型列表、模式、思考档位、`acp_*` 探测位与 `acp_initialized`）并关掉它上面专家的旧 ACP 连接——旧进程是用旧命令起的，不关就等于没改；**空串被拒**（`InvalidAcpCommand`）——自定义智能体运行框架没有别的后端实现兜底，清空命令会让它彻底无法运行，正确的退场方式是删除。前端用服务端下发的 `backendHasSpec` 判断该行是输入框还是只读，与 PATCH 守卫共用同一判据。命令写错**不必删了重建**：改完重跑自检即可（`/cb-agent` 的提示词也是这么要求的）。
- **专家自检（配置 / 深度两级）**：`POST /api/agents/{id}/self-test` 只读持久化状态、后端注册表与文件系统（唯一的副作用是 `exec.LookPath`），**不 spawn 进程、不计费**，返回逐项 `{key, status, detail}`；`POST /api/agents/{id}/self-test-deep` 真实跑一轮并回报 `{reply, transport, stopReason, durationMs}`（后两者取自**落库的回合元数据**，是事实而非配置）。两者分成**两个路由**而不是一个带 flag 的接口，客户端就无法用一个字段意外触发付费调用；深度自检自己会先跑静态自检，有 `fail` 即返回而不浪费一个回合的超时。**`backend_known` 判据不是「在注册表里」**——YAML 定义的 agent（E2E 的 acp-mock）与自定义 ACP 专家都没有注册表条目却完全可用，判据是「有 spec / 有 CLI 工厂 / 有存储的 `acp_command`」三者之一。自检入口只在**专家详情页**（按需对单个专家运行）——批量「测试全部」入口已移除：专家多时逐个跑一遍太耗时，而自检本来就只在排查时用。
- **专家生命周期管理（计数 / 禁用 / 删除守卫）**：`agents` 表新增 `disabled` 列，配合删除前的用量守卫。
  - **计数**：`GET /api/agents` 为每个 agent 附 `sessionCount` / `taskCount`（派生字段，不进 `model.Agent` 持久化模型）。会话数 = 1:1 聊天（`session_type='chat'`，含归档）+ 该 agent 的**活跃群成员关系**（`session_type='group_member'` 且 `archived=0`）——群聊的时间线行只记录主持人，普通成员若按 `group` 行统计会永远是 0，故必须按成员行统计。任务执行自动产生的 `scheduled` 会话**不计入**：删任务只归档其会话、用户又没有单条清理入口，计入会让计数永不清零。列表用 `GetAllAgentUsage` 三条 GROUP BY 查询一次性取回（而非 per-agent N+1，读池只有 2 连接）
  - **删除守卫（issue #606 起改为「接管」）**：`DELETE /api/agents` **不再**因存在会话/任务/群成员而拒绝——它把这些全部转交给**默认专家**，并在响应里回报 `sessions` / `tasks` / `groups` 数量。唯一的拒绝是**有会话正在运行**（409 `AgentHasRunningSessions`，包括它作为发言成员的群回合：群回合在 `groupActiveMembers` 里按成员行登记，而群行的 `agent_id` 是主持人，只看 `GetRunningSessionIDs` 会漏）。运行中检查在**任何破坏性动作之前**做，并在写事务内**再查一次**（两次检查之间可能刚好起了一轮）；ACP 连接则在**事务提交成功之后**才关闭——放在提交前的话，事务复检一旦拒绝，被保护的那一轮已经被杀了。
  - **接管改写了什么**（`internal/service/agent_takeover.go`）：`agent_id`/`backend` 换成默认专家的；`agent_source='default'`；`model` 清空；`external_session_id` **仅在后端不同时才清空**——后端与 ACP 命令都一致时原生会话仍然有效，直接沿用（同时置 `compacted=1`，让新 agent 的系统提示在下一轮重新播报一次，因为 resume 不会重发系统提示）；跨后端的行都清空并由下一轮重建；`context_state` 里的 `mode`/`thinkingEffort`/`usage` 移除（旧能力集与旧上下文窗口）；`agent_takeover_from` 写入**旧 agent 的显示名**。`chat_history` 一条不删，`agent_name`/`agent_avatar`（群成员实例名与头像）保留，成员行 id 不变 ⇒ 群时间线归属不变。
  - **下一轮如何续上**：同后端时走普通 resume（`--resume <旧 id>` / ACP `ResumeSession`），没有重建开销。跨后端时 `BuildChatRequest` 在 `external_session_id == '' && agent_takeover_from != ''` 时**强制 `resume=false`**，同时由 fork 路径把历史渲染成背景文本注入（`ChatForkContextBudget` 默认 10 万字符，用户消息优先、超限给省略提示）。强制重开是必需的：`deepseek`/`pi` 等 CLI 在「要 resume 但没给 id」时会退化成 `--continue`，等于让新 agent 接上那个 CLI 在**当前工作目录**里最近的会话（可能是完全无关的一段）。新 agent 回完第一轮后 `captureExternalSessionID` 落下它自己的 id，该分支自动失效，恢复普通 resume。
  - **群行与任务**：群行（`session_type='group'`）的 `agent_id`/`backend` 按成员行重算（主持人模式取主持人、自由模式取第一个成员，与 `groupIdentityFields` 同规则），否则群会继续指向已删除的 agent；`scheduled_tasks.agent_id` 一并转交（留悬挂会让任务每次执行都失败）。
  - **时间线提示**：转交后向每个受影响的 1:1 会话写一条 `role='system'` 行，群成员则在**群时间线**写一条（成员行没有自己的时间线）。归档会话跳过（`AddSystemMessage` 本就拒绝归档）。
  - **禁用开关**：`PATCH /api/agents` 支持 `disabled`（默认专家禁止禁用，`CannotDisableDefaultAgent`）。禁用后从所有**新建**入口隐藏（前端 `useAgents.selectableAgents` 统一过滤，`AgentSelectorDrawer` 改用它渲染，覆盖新建会话/任务/群成员/fork 四处），服务端在建会话、建任务、加群成员三处**兜底拒绝**（`AgentDisabled`）。**已存在的会话与任务不受影响**（继续发消息/执行不拦，否则禁用会打死在跑的任务且用户无法清理）。`DuplicateAgent` 刻意**不**复制 `disabled`——副本应是可用专家
  - **项目作用域（「仅当前项目」）**：`agents.project_id` 可空列（`NULL`=全局，值=`projects.id`）让一个专家只在**某一个项目**里可见。作用域**只约束新建入口与设置列表**，不追溯已有会话/任务——否则给专家加作用域会当场打死正在跑的会话。判定收敛在两个 helper：`visibleAgentsInProject`（列表过滤，`GET /api/agents` 与 `rescan` 共用，`ProjectIDByPath` 只读解析、未知项目只见全局专家）与 `agentVisibleInProject`（新建闸门，解析失败 fail-closed）。三个入口分别兜底拒绝：建会话/fork、建任务、建群/加成员（`AgentNotInProject`）。**默认专家必须可见**：配置的默认若被限到别的项目，`visibleDefaultAgent` 回退到列表首个可见且未禁用的专家，否则该项目的「不指定专家」路径会选中一个它看不见的专家；设置侧**护栏双向**——默认专家不能被限定项目（`CannotScopeDefaultAgent`，未选项目时开启作用域返回 `NoProjectSelected`），项目级专家也不能被设为默认（`default_agent` 校验拒绝）。删除项目时一并删除该项目下的项目级专家并重载内存表
  - **拖拽排序**：设置 → 专家列表可用拖拽手柄调整顺序，`PUT /api/agents/reorder` 以请求体里的**可见顺序**（`{ids:[...]}`）为准，第 i 个 id 的 `sort_order` 记为 i（单事务，崩溃不会留下半编号）。**顺序是全局的**——`model.SortAgentsByOrder`（`sort_order` 升序、`id` 升序稳定决胜）是 DB 加载路径与 reorder handler 的**同一规则**，因此内存顺序恒等于重载后的顺序。handler 在 `configMutex` 下同时改写各 agent 的 `SortOrder` 字段并重排内存列表，本进程立即生效；只改切片顺序而漏改字段会让下次 `GET`（按 `sortOrder` 排序）把拖拽结果弹回去。全为 0 时二级键 `id` 保证初始顺序不变（升级无回归）
- **邮件总开关 `mail.enabled`（默认开）**：关闭后后台同步不再连 IMAP、邮件触发的任务随之停止（账号与已收邮件保留）、前端隐藏邮件页签并拒绝程序化跳转。与 `forge.enabled` 同一取向——关掉的是出站流量与凭据，必须服务端一致，不能做成每台设备的显示偏好
- **Shell 环境继承是一个开关，默认关**（`shell_env.inherit`）：专家进程是否继承用户 shell 启动文件（`.bashrc` / `.zshrc`）里的变量。捕获这些变量必须真的执行启动文件，再把它交给每个子进程，属于扩大暴露面，故默认关闭——关闭时行为与之前完全一致（直接用 `os.Environ`）。三处 spawn 统一走 `agentProcessEnv()`；值在 spawn 时读取，改完下一个进程生效、不需要重启。入口在设置 → 智能体运行框架 → 底部「智能体运行框架的环境变量」卡片
- **运行时连通性与升级**：前端 `useConnectivityTest` 检查服务连通性；`useUpgrade` 调用 `/api/upgrade/check`、`/api/upgrade/start` 和 `/api/upgrade/status` 完成版本检查、启动升级和进度查询，三个端点均要求认证；`useSystemResources` 经 WS 的 `system_resources` 推送获取 CPU、内存、磁盘、网络和负载指标（用 `metrics_preference` 声明速率，服务端按需采样），用于设置页资源监控（详见[系统资源监控](../features/system-resources.md)）
- **供应商注册表**：内置 27 个 LLM 供应商规格（含 minimax / minimax-cn）。供应商规格 `ProviderSpec` 只描述 Chat/Models 端点与 API 格式，不含模型清单；Agent 的模型列表由后端通过 `RegisterModelSource()` 动态发现，或由用户手动定义。运行时可通过 `POST /api/harnesses/rescan` 重新扫描 PATH
- **API 密钥加密存储**：LLM 供应商的 API 密钥使用 AES-256-GCM 加密后存储，加密密钥由登录密码经 HKDF-SHA256 派生。`agent_api_keys` 表和 `crypto.go` 已移除，API Key 加密功能保留用于自定义 Agent 的密钥管理
- **绿色便携部署**：所有运行时数据在 `.clawbench/` 目录下，删除即干净卸载，拷贝二进制目录即可多实例部署。不需要系统级安装
- **TLS 证书自动发现 + 一键生成**：HTTPS 的开关不再是配置项——`ResolveTLSCerts` 扫描证书目录（`tls.cert_dir`，默认 `<DataDir>/config/tls`），按优先级匹配 Let's Encrypt 风格（`fullchain.pem` + `privkey.pem`）→ 通用（`cert.pem` + `key.pem`）→ 合并文件（`combined.pem`），找到有效证书对即启用 HTTPS，否则回退 HTTP。旧配置 `tls.enabled`/`tls.cert_file`/`tls.key_file` 仍可读取并自动迁移到 `cert_dir`
  - **为什么还要生成证书**：HTTPS 是「成员共享屏幕 / 观众开麦」的前置条件（`getDisplayMedia` 与 `navigator.mediaDevices` 只在安全上下文存在），而需要它的人恰恰不常开终端。`--gen-cert` 先出现，随后同一生成器经 `internal/handler/tls_settings.go` 暴露给设置面板（`GET /api/config/tls` 读状态、`POST /api/config/tls/self-signed` 生成）——两处共用一套逻辑，不是两份实现
  - **证书必须把 IP 写进 SAN**（浏览器不认 CN），所以生成时默认覆盖**本机全部网卡地址 + localhost**，并允许追加当前不在网卡上的固定 IP / 域名。换网络后 IP 变了要重新生成——这是自签名方案固有的代价，面板把「当前覆盖了哪些地址」直接列出来，用户才解释得了「为什么浏览器还报错」
  - **生成不等于生效**：监听器在启动时创建，写入后必须重启。面板给的是「立即重启」按钮而不是一句提示——否则用户会对着一个没变化的页面怀疑证书没写成
  - **覆盖 CA 证书要二次确认**：现有证书不是自签名时，`force` 缺省为假，前端必须显式点「仍要覆盖」——自签名证书替换掉一份 CA 证书是不可逆的
  - **https 下用 http 打开也不会「连不上」**：HTTPS 监听器只讲 TLS，明文请求会在握手阶段被直接断开，用户看到的是一个空白错误页而不是一个跳转。所以监听器外面包了一层**嗅探分流**（`cmd/server/https_redirect.go`）：看连接开头的字节像 TLS 握手就原样交给 TLS 服务，像明文 HTTP 就回一个 301 到同端口的 https（保留路径与查询串），并带 `Cache-Control: no-store`——否则浏览器会把这个跳转缓存下来，用户关掉 HTTPS 之后仍然被送去 https。HTTP 模式下这一层完全不经过。嗅探只决定「交给谁」，TLS 握手、HTTP/2 协商与 WebSocket 升级仍由原有代码处理
  - **关闭顺序与端口释放**：先 `Shutdown` 再关分流层——反过来的话 TLS 服务返回「use of closed network connection」而不是正常的关闭错误，主进程会把它当成启动失败 `os.Exit(1)`，每次正常退出都误报一次。而 `Shutdown` 看不到还在嗅探中的连接（一个字节都没发的客户端），分流层自己的 Close 必须同时关掉它们，否则端口一直被占着、进程卡在退出步骤里
  - **删除证书就是回到 HTTP**：`DELETE /api/config/tls/delete` 清掉目录里三组已知文件名（`fullchain`+`privkey`、`cert`+`key`、`combined`），下次启动自然回退 HTTP。删除后复用同一条重启提示，但不再给 https 地址——给了也连不上
- **配置连通性测试**：`POST /api/config/test` 端点对设置表单中的各服务做即时连通性验证。支持 7 个类别：文本摘要、语音摘要、RAG、钉钉、飞书、端口映射、TTS。测试使用表单当前值（可能未保存），无需先保存配置即可验证连接性——降低配置试错成本
- **多实例 Cookie 隔离**：`ScopedCookieName()`（`internal/model/config.go`）为非默认端口实例的 Cookie 名添加前缀——端口 20300 的 `clawbench_session` 变为 `cb20300_clawbench_session`。默认端口 20000 保持原名称（向后兼容）。前端 `scopedCookieKey()`（`web/src/i18n/index.ts`）镜像相同逻辑。不同端口实例可安全共存于同一浏览器
- **项目 id 化注册表**：每个项目在 `projects` 表里有一个稳定的整数 id（`path` 唯一、按 `NormalizeProjectPath` 规范化存储，绝对路径 + 解析软链 + 清理），所有项目作用域表（`chat_history`、`chat_sessions`、`scheduled_tasks`、`queued_messages`、`session_tags`、`project_forges`、`file_shares`、`chat_metadata`、RAG chunks 等）存 `project_id` 而非项目路径。重命名或移动项目目录因此只是对 `projects` 表的一条 UPDATE，而不是重写约 15 张表；**修改路径**（`service.RenameProjectData`，`PATCH /api/projects/detail?id=`）就是把这个能力接到用户面：只改注册表、不移动磁盘目录，要求目标存在且为目录、未被其他项目占用、项目没有运行中会话，并在改名的是当前项目时重写 `clawbench_project` cookie（否则下一次请求仍按旧路径解析）。`project_id = 0` 是保留哨兵（全局会话标签、无法归属的文件分享），因此其他表**不声明外键**（真实 FK 需要一行 id=0 的合成项目行）。原 `project_meta` 表并入 `projects`（其 `next_session_number` 是死列，已删）
- **项目注册表的管理面**：`projects` 表既是身份来源，也是「设置 → 项目」列出的项目清单。`service.ListAllProjects`（列表）对每行只做一次 `os.Stat` 判目录是否存在，不遍历目录、不读 git——因此即便注册了很多项目也保持轻量；`service.GetProjectDetail`（详情）在此之上补 `DetectRepoLayout` 得出的仓库类型（主仓库 / 工作树 / 子目录 / 普通目录）。**删除项目**（`service.DeleteProjectData`）在同一事务里清理约 15 张项目作用域表及其子表，刻意保留全局哨兵（`project_id=0`）的数据；拒绝删除当前项目与有运行中会话的项目。两个顺序陷阱：运行中会话守卫必须在取写锁**之后**判（否则窗口期起 run 会让删除清掉活 runner），而 `rag.DeleteProjectData` 必须在事务提交**之后**调（RAG 自有连接池与 service 共用同一把非可重入写锁，持锁调用会自死锁）；删除成功后调 `store.ForgetProjectPath` 逐出 path→id 缓存，否则重新注册同一目录会解析到悬空 id
- **Schema 迁移双机制**：加列 / 建索引类迁移采用列检测模式（`internal/service/database.go`）——每条迁移通过 `pragma_table_info('table')` 或 `sqlite_master` 查询是否已存在，不存在才执行 `ALTER TABLE` / `CREATE INDEX`。此方式天然幂等，无需台账。`InitDB()` 先用 `CREATE TABLE IF NOT EXISTS` 创建最新表结构，再依次运行增量迁移（如 `summary` 列、`custom_system_prompt` 列、`avatar` 列、ACP 相关列含 `acp_available_models`、`indexed` 列用于 RAG 索引进度跟踪等）。**项目路径→id 转换（`migrateProjectsToIDs`）也是列探针迁移**：只要任一项目作用域表仍带 `project_path` 列即触发，全新安装建表即带 `project_id` 故整体跳过；它必须跑在 `createTables` 之前，因为后者的 `CREATE INDEX` 已改名 `project_id`，在老库上会因列不存在而中止整个 Exec。**数据转换类**迁移（`MigrateMetadataFromContent`、`MigrateToolCallsFromContent`、`MigrateThinkingFromContent`、`MigrateTaskExecutionMessageIDs`）无法用列探针判断是否完成，改由 `schema_migrations` 台账按名记账（详见下节）
- **覆盖率门禁**：两层强制执行，每次 PR/push 到 main 分支触发（`scripts/check-go-coverage.sh`、`scripts/check-frontend-coverage.sh`、`scripts/check-android-coverage.sh`）：
  - **Tier 1 项目门禁**：当前包覆盖率 `>= 基线% - 1.5%`（`TIER1_TOLERANCE = 1.5`）
  - **Tier 2 Diff 覆盖率**：变更行覆盖率 `>= 80%`（`DIFF_THRESHOLD = 80.0`）
  - 基线从 CI artifact 下载；`--update` 标志自动更新基线文件。豁免文件列表排除无法单元测试的文件。本地 pre-push 检查集成（`scripts/pre-push-checks.sh`）

### 设计要点

- **Agent 存储以 DB 为主**：Agent 配置存储在数据库（`agents` 表），YAML 用于手动定义的特殊 Agent（如 E2E 测试使用的 acp-mock）。DB 优先；自动发现只更新智能体运行框架的基础设施字段（`acp_command`），用户自定义的 `name`、`command` 不被覆盖。**新建框架自带一个默认专家**：`syncOrInsertHarness` 插入框架行后调用 `CreateDefaultAgentForHarness`（名字取框架名，去重；`sort_order` 末尾），手动添加（`POST /api/harnesses`）走同一实现；内置厂商与切换后端/ YAML 顺带建的框架不另建。已存在的框架不补建
- **「谁拥有 `acp_command`」由 vendor 是否有 spec 决定**：自动发现按 vendor 重写该列（`harnesses.acp_command`），所以只有 **vendor 在 `BackendRegistry` 里有条目**的智能体运行框架才被它接管。用户自定义 ACP 的 vendor 是 `custom-acp`（注册表里刻意不存在），YAML 定义的 agent 同样没有 spec——这两类的命令由用户/文件持有，可编辑、永不被同步覆盖。这一条同时解释了为什么自定义智能体运行框架不能借用内置 vendor id（会被静默改回），以及为什么 `PATCH /api/harnesses` 的守卫用 `FindSpecByBackend(vendor) != nil` 而不是「vendor 是不是 `custom-acp`」（YAML agent 也要可编辑）。前端把服务端算好的 `backendHasSpec` 直接用于渲染只读/可编辑，两侧不会给出不同答案
- **可见性规则只拦「新建」，不追溯历史**：项目作用域与禁用开关共用这一取向——两者都只影响**接下来要创建**的入口与设置列表，对已存在的会话/任务一律放行。这不是遗漏而是刻意取舍：若可见性变化追溯性地作废在跑的会话/任务，用户改一个开关就会打断正在执行的工作，且被隐藏的会话反而更难清理。代价是「全局时建的会话在专家被限到别的项目后仍在本项目跑」，这是可接受的（用户能继续使用，也能主动清理）
- **作用域判定在服务端兜底、前端只做过滤**：前端 `selectableAgents` 过滤是体验优化，真正的门在服务端三个新建入口（老客户端或竞态不能把项目级专家塞进别的项目）。前端过滤用的是同一份可见性数据，因此两侧不会给出不同的候选集
- **发现与重载的两条入口**：`RefreshAgents` 是同步路径，按固定顺序执行探测 CLI → 加载 YAML →（可选）发现模型 → 重载内存，顺序本身承载语义（例如必须先探测才能给新装的后端发现模型）。启动时传 `SkipDiscovery: true` 只跑同步那一半（约 0.1s），`StartModelDiscoveryAsync` 随后在后台补上模型探测、落库与加锁重载。`service.LoadAgentsIntoMemory` 委托给 `model.LoadAgentsIntoMemoryFromDB`，因此"加载并组装 prompt"只有一份实现
- **默认项目持久化**：`recent_projects.is_default` 标记服务端默认项目（表按 `project_id` 记录，见「项目 id 化注册表」）。读取时依次回退到显式默认项目、最近访问项目、用户主目录和首个可用根路径，确保首次启动和旧数据均可用
- **ACP 能力持久化**：智能体运行框架的 ACP 相关属性（`acp_command`、可用模式、思考深度、命令、模型等）持久化在 `harnesses` 表中，重启后无需重新发现——这些信息在首次连接时从 ACP Initialize 握手中提取并缓存。`transport` 不再是持久字段，由 `acp_command` / `BuiltinBackend` 推导（`Agent.DeriveTransport()`）
- **供应商模型注册**：模型列表通过各后端的 `RegisterModelSource()` 在 `init()` 注册，`model.DiscoverModels` 只走这张注册表（没有静态声明的已知模型字段）。运行时可通过 `POST /api/harnesses/rescan` 重新触发 PATH 扫描；模型数据不依赖 `<dataDir>/provider_models.json` 或生成脚本
- **API 密钥与密码联动**：加密密钥由登录密码派生。`agent_api_keys` 表和 `crypto.go` 已移除，密码修改不再触发 API Key 加密轮换
- **发现结果缓存**：`DiscoveryCache` 按后端缓存探测结果（含失败结果）5 分钟。探测要读配置文件或数 MB 的二进制，缓存让启动路径与手动刷新共用同一次工作。显式刷新会先失效缓存
- **ACP 运行时模型验证**：设置 preferred_model 时，验证范围包含本地发现的模型和 ACP 运行时返回的模型（`GetModelListState`），ACP-only 模型（如 Kimi kimi-k3）不再因本地模型列表中不存在而报 `InvalidModelForAgent`
- **部分后端无模型列表来源**：Qoder 等后端没有可执行的列模型命令，其发现函数只能返回内置默认清单或读取本地缓存，也可由用户手动提供模型。ACP 后端优先使用 ACP 提供的模型列表（覆盖本地发现结果）——ACP 模型列表更准确
- **发现失败的原因随返回值传递**：`ModelSource.Discover` 返回 `(models, detail)`，detail 说明探测了哪些位置。此前 codebuddy 用进程级全局变量记录失败原因，并发刷新会互相串台；现在原因随调用返回，不会误归因
- **默认值只用 presence 判定，不用零值比较**：新增的 `chat.auto_continue_max_retries` 中 `-1`（不限）与 `0`（不重试）**都有意义**，因此"未设置时回退到默认值"不能写成 `if v <= 0 { v = default }`——那会把用户显式选择的 0 冲成 3。凡是有多个合法特殊值的数值配置项都必须区分"字段缺省"与"显式零值"
- **Codex 的多级发现**：Codex 无列模型命令且发布的是 stripped Rust 二进制，因此按可信度依次尝试——先读 CLI 缓存的完整模型目录（`~/.codex/models_cache.json`，含账号可用清单），再扫描二进制字符串，最后落到 `internal/ai/backends/codex/catalog.go` 中的内置清单。原先的 state SQLite 分支是死代码（定位到文件后无条件 `return nil`），已删除

## 迁移台账（schema_migrations）

加列 / 建索引类迁移的守卫（列是否存在）天然只会为真一次，因此它们继续用列探针，
不进台账——探针比台账更能反映真实 schema（例如用户手工 `DROP` 过列）。台账只服务
**数据转换类**迁移：这类迁移的守卫是「LIKE 扫描 `chat_history.content` + `NOT EXISTS`」，
而某些行按设计永远无法转换（例如一个 `tool_use` 块的 `input` 本就已经是 slim/null），
守卫因此**永远不会变成假**，于是每次启动都重扫一遍 `chat_history`。实测：2026-09-29
连续 10 次重启，`tool_use` 每次都被报告为 443 行待转换，即每次都重扫了全表。

实现（`internal/service/database.go`）：

- `schema_migrations(name TEXT PRIMARY KEY, applied_at DATETIME)` —— 按名字记录已完成的迁移。
  名字里带日期只为可读；**一旦发布不得再改**，改了等于让所有已升级的库重跑一次全表扫描。
- `ensureSchemaMigrationsTable()` —— 幂等建表，必须在任何 `runOnce` 之前调用。
- `isMigrationApplied(name)` —— 查台账；**读失败按「未应用」处理**，宁可重跑一次（迁移幂等、
  无副作用），也不要因一次读错误永久跳过迁移。
- `markMigrationApplied(name)` —— `INSERT OR IGNORE`，并发/重复调用安全。
- `runOnce(name, fn)` —— 未记账时才执行 `fn`。`fn` 返回 `true` 表示「本轮已完成」，涵盖
  「没有需要转换的行」与「扫描正常跑完、按设计留下了无法转换的行」两种情况，随后记账；
  返回 `false` 表示硬失败（查询/事务错误），**不记账**，下次启动重试并打 warn 日志。

被台账门控的迁移：

| 迁移 | 转换内容 |
|---|---|
| `MigrateMetadataFromContent` | `chat_history.content` 中的 metadata → `chat_metadata` 表 |
| `MigrateToolCallsFromContent` | `tool_use` 的 input/output → `chat_tool_calls`，content 改写为 slim 格式 |
| `MigrateThinkingFromContent` | thinking 文本 → `chat_thinking`，content 改写为 slim 格式（只留 `think_id`） |
| `MigrateLegacyThinkingEffortPicks` | 旧会话补「用户显式选过思考深度」标记，避免升级后回落到专家默认 |
| `MigrateUsageLedger` | 用量台账按实测缺陷逐项修数（累计成本改单轮增量、累计输入改增量、补 total/model、归一缓存拆分、群成员归属、恢复 created_at） |
| `MigrateLedgerWallClock` | 用已有时间字段回填 `wall_ms = 0` 的行（AI 工作时长） |
| `MigrateGroupMemberDisabled` | 群成员行 `archived = 1` 归一到禁用标记，避免旧成员被复活 |

顺序上有一处硬约束：建索引类迁移 `migrateChatThinkingSeq()`（给 `chat_thinking` 加
`seq` 列）必须先于 `MigrateThinkingFromContent`，后者的插入要匹配前者建立的约束。该约束由
`runOnce` 的调用顺序承载，与台账无关。`ResetSchemaMigrationsForTest()` 清空台账，供测试
重走迁移路径。
