# MCP 服务（全局定义 + 按专家启用）

MCP（Model Context Protocol）让 AI 专家连上外部工具服务——搜索、数据库、内部系统。ClawBench 之前完全不管理它：用户只能去改每个 CLI 自己的配置文件（Claude 的 `.mcp.json`、Codex 的 `config.toml`…），格式各不相同，且每个专家各配一遍；唯一例外是 CodeBuddy 有一条 `--mcp-config` 的历史 workaround。

本模块把这件事收敛成一句话：**在 ClawBench 里配置一次，所有专家默认可用（含 ClawBench Agent 内置专家），也能按专家单独开关。**

## 流程图

### 定义与策略分离

```mermaid
flowchart LR
    A["设置 → MCP 服务<br/>全局服务列表"] --> B["config.yaml<br/>mcp.servers"]
    C["专家详情页<br/>MCP 服务一节"] --> D["agents.mcp_servers<br/>picked / unpicked 勾选清单"]
    B --> E["解析本轮该发哪些"]
    D --> E
    E --> F{"后端支持 MCP?"}
    F -->|否| G["一个都不发"]
    F -->|是| H{"能力位支持该传输?"}
    H -->|否| I["过滤掉这一条"]
    H -->|是| J["ACP session 的 mcpServers"]
```

定义（含 API key、命令、URL）只有一份，策略只记「这个专家能用其中哪几个」。这样改一个密钥只改一处，而不是逐个专家粘贴。

### 一轮对话前的注入与重连

```mermaid
sequenceDiagram
    participant U as 用户
    participant R as 回合编排
    participant C as ACP 连接
    participant A as 专家进程

    U->>R: 发送消息
    R->>C: 本轮该发的服务列表哈希
    alt 哈希与建连时一致
        C->>A: 直接 Prompt
    else 策略或列表变了
        C->>A: 断开 → 重建连接（带新列表）
        C->>A: ResumeSession
        C->>A: Prompt
    end
    Note over A: 变更不打断正在跑的回合，从下一条消息生效
```

哈希只覆盖「策略 + 定义」，**不含能力位**。能力位要等 Initialize 之后才知道，而 Initialize 发生在建连过程中——若把过滤后的结果拿去算哈希，建连瞬间算出的是「只有 stdio」，实际却发了完整列表，于是下一轮永远对不上、每个进程都要多断连一次。

## 功能与设计要点

### 功能清单

- **全局服务列表**：设置里新增「MCP 服务」分类，一条服务 = 名称 + 传输方式（stdio / http / sse）+ 对应字段（stdio 用命令/参数/环境变量，http 与 sse 用地址/请求头）。配置一次，所有专家默认可用。它解决的是「同一个搜索服务要在五个专家里配五遍、密钥散落五处」的问题。
- **真实握手测试**：每条服务带一个「测试」按钮，实际完成 MCP 握手并列出工具。**能保存不代表能用**——命令能启动但说错协议、URL 返回 200 却是一张 HTML、服务接了 socket 却永不回复，这些都要连上去才暴露；只测「端口通不通」会把大多数坏配置判成成功。**探针必须能自己收场**：launcher（`uvx` / `npx` / `pipx`）会把真正的服务作为**子进程**启动，子进程继承探针的 stdout/stderr 管道；只杀 launcher 时子进程仍在、管道不关，`cmd.Wait` 会永久阻塞——实测 `uvx mcp-server-time` 握手与 `tools/list` 都成功，探针却永不返回、界面 15 秒后超时。因此 stdio 探针让服务独立成进程组、收场时整组 SIGKILL，并给 `cmd.Wait` 加 `WaitDelay` 兜底（残留的孙进程最多拖延固定时长，探针结论早已确定，`exec.ErrWaitDelay` 不算失败）
- **按专家勾选清单**：专家详情页的 MCP 服务是一张勾选列表，没有「全部启用 / 全部禁用 / 只选这几个」三种模式。每个专家只记两份名单（`picked` 显式勾上、`unpicked` 显式取消）；两边都没写的服务按默认表：ClawBench 内置服务、应用自带的服务、用户自己配的全局服务默认勾上。所以新加一个全局服务自动给所有专家，不用逐个去勾；不想要的在对应专家取消。旧的三种模式（`mode` / `names` / `builtinDisabled`）已连同读取时的换算一并删除，库里残留的旧形状行按空清单处理。
- **内置服务（`clawbench`）默认给每个专家都挂上**：它不是用户配置的服务，而是本进程自带的那条虚拟服务。默认勾上，用户想关就在专家详情页的 MCP 列表里取消（记进 `unpicked`）。**应用自带的专家与普通专家同一套规则**（不再一律不挂）：应用清单里的 `mcp[]` 只是初始勾选，应用升级时按清单覆盖用户的改动；用户可以在它的清单里取消内置服务或勾上别的服务。
- **不支持的组合被明确挡住**：`dsh` / `deepseek` / `pi` 三个后端实测「接受字段、然后完全忽略」——工具永远不出现；`openclaw` 则相反，它的 `acp` 是到 Gateway 的桥，**直接拒绝** per-session `mcpServers`（`session/new` 失败，每轮都会报错），MCP 必须配在 Gateway 或 agent 上。**拒绝还是载荷相关的**：`{name,command}` 被接受、`{name,command,args:[],env:[]}` 被拒，而后者正是我们实际发出的形状——所以不能靠「精简一下再发」绕过，只能整条拦掉。它们在执行层被拦掉（不只是界面置灰），因为默认勾选表把服务都算「开着」，只靠 UI 提示的话每个用户都会先撞上一次静默无效。同理 `codex` / `commandcode` 不支持 sse，发过去会让整个 `session/new` 失败，因此按能力位过滤而不是「发过去试试」。**能力位反方向也有例外**：`antigravity`（`agy acp`）支持 HTTP 却不广告，靠 `BackendSpec.ACPMCPHTTPUnadvertised` 补上（有效值 = 广告 || 该位）。它是**补充而非覆盖**，只给点名的后端置位——反过来把 http 发给真不支持的后端同样会让 `session/new` 整体失败，所以不能退化成「一律放行」。
- **对话内配置**：内置 MCP 服务把配置拆成互不相通的窄工具——`list/update_mcp_servers` 与 `get/update_agent_mcp_policy` 管 MCP 本身；`get/update_user_profile` 管身份与偏好；`get/update_agent`、`set_default_agent`、`refresh_agent_models` 管专家（含技能清单 `skill_allow` / `skill_unpicked` 与工具授权；工具预算 `tool_budgets` 写所属智能体运行框架）；`update_skill_dirs`、`update_skill_repos`、`refresh_skills` 管技能来源，`skill_write` 写托管技能的内容（新建或局部修改——主进程 `POST /api/skills/write` 跑的就是内置专家自带的那个 `tools.SkillWriteTool`，规则只有一份：只改托管技能、`old_string` 逐字且唯一匹配、写后仍是合法技能、新建受 `allow_create_skill` 控制；需确认。它没有内置专家那条「先用 `skill_read` 读一遍」的记号检查——MCP 这条路上没有 `skill_read` 工具）；`list/update_mcp_tools` 管内置工具开关；`memory_list` / `memory_write` 读写自我提升记忆（与夜间整理同一套存储规则：同主题替换、每作用域上限、敏感内容丢弃、必须带来源；作用域固定为当前项目，模型不能挑 global；写入与删除都要用户确认（弹确认卡），写错的在「自我提升 → 记忆」里删除，删的是 AI 删的、带原因）；`secret_list` / `secret_http` / `secret_run` / `secret_request` 把用户存的凭证交给第三方 CLI 使用（见[凭证管理](credential-vault.md)，值只在主进程出现、CLI 自己的命令行里拿到空值；其中 `secret_request` 会在**所属会话**里弹一张 `secret` 卡片，登记在 `cardreq` 里、会话归属与需确认卡同一套规则，归不到会话就 409 并让模型改口建议用户去设置里手填）。**刻意没有 `list_skills`**：它把每个已发现技能的 name/description/**绝对路径**原样发给每一个专家，等于让「专家 → 技能」白名单失效——专家看得到全部技能，就能按路径读到没给它勾的那些。技能的自动清单与读取改由内置专家的 `skill_list` / `skill_read` 提供（遵守白名单），人看的列表仍是设置页的技能页与 `GET /api/skills`。`tools_skills_test.go` 的 `TestListSkillsToolIsGone` 用反向断言钉住它不许回来。每个写工具只发自己那一段（其余字段原样保留），**需确认**的写入（删除、发邮件、改配置…清单在 `internal/confirm/rules.go`）由主进程中间件拦下，在**所属会话**里弹一张 `confirm` 确认卡（`internal/confirm/broker.go` → `cardreq`）；用户点「允许」才放行，拒绝 / 2 分钟超时 / 取消都返回 409（拒绝是 403）。**无人值守直接拒绝**：这次调用所属的会话正在无人值守地跑（定时任务执行中、工作流无人值守运行、或单聊/群聊的无人值守开关开着——`service.SessionIsUnattended`，经 `confirm.SetSessionUnattendedLookup` 注入），需确认的动作**不弹卡、不等待**，立刻返回 403（`confirm.ErrUnattended`），模型拿到后按「无人值守」的提示词自己往下走；`secret_request` 的凭证卡同理（403 + `secretrequest.ErrUnattended`），因为没人能填。会话归属按 请求头 `X-ClawBench-Session-ID`（内置专家走工具参数、外部 CLI 走内置服务启动参数 `--session-id`）> 该专家唯一在跑的会话 > 主进程唯一在跑的会话，归不到就拒绝（不猜）。**内置工具参数里有两个隐藏键**（`clawbench_session_id` / `clawbench_agent_id`，内置专家每次调用都注入，供应用服务端做审计归属）：内置工具的参数 schema 是 SDK 按结构体生成的，默认 `additionalProperties: false`，所以内置 MCP 服务端加了一层接收中间件先摘掉这两个键再校验（否则每一次工具调用都在校验阶段被拒，全部内置工具对内置专家失效），值放进 context 供工具取用（`memory_write` 用它记来源）。没有 `get_config` / `update_config` 这类通用工具：`PATCH /api/config` 同时能改密码、TLS、端口与各类密钥，通用入口等于把这些钥匙一起交给模型。
- **端口映射一组七个工具**（`internal/mcpserver/tools_proxy.go`，分组 `proxy`）：`list_port_mappings`（只读，带出隧道状态）、`add_port_mapping`、`update_port_mapping`、`delete_port_mapping`（需确认）、`set_port_mapping_enabled`、`scan_server_ports`（只读）、`scan_lan_devices`（需确认）。三条硬规矩：**`direction` 必填且不给默认值**（`forward` 是服务端拨 host、`reverse` 是客户端/桥接器拨 host；给默认会让模型把客户端内网的设备一律加成正向——注册成功、永远不通，却报「添加成功」）；**只改映射，改不了 `allowed_ports` / `transport`**（白名单只管服务端自己监听的端口，放宽它等于放开整台服务端，设置项走设置页的「修改配置」确认框）；**删除与扫局域网必弹确认**（`internal/confirm/rules.go` 登记 `DELETE /api/proxy/ports` 与 `POST /api/proxy/lan-scan`；新增 / 修改 / 启停可逆不弹）。新增 / 修改参数含 `target_kind`（`local` 默认 / `bridge`；`bridge` 必须同时给 `device_id`，方向不限）与 `serial`（协议 `serial` 时必填，串口映射固定 `reverse` + `bridge`：`{port|usb{vid,pid,serial}, baud, dataBits, parity, stopBits, flow, keepSecs}`）；`list_port_mappings` 每条带 `target_kind` / `device_id` / `serial`。**没有「清空全部」工具**：没有服务端批量端点，前端是循环删 N 次，AI 照做就要弹 N 次确认框。详见[代理注册表](../infra/proxy.md)。
- **桥接器一组三个工具**（`internal/mcpserver/tools_connections.go`，分组 `device`）：`list_devices`（只读：桥接器列表，含 `local_id`、能力位、在线状态；被用户删掉的设备不在列表里，原生客户端重连后会回来）、`scan_device_network`（需确认：`{device_id, cidr?}` 让指定桥接器扫它自己的网段，不改派其他客户端；结果只是候选）、`test_mapping`（`{local_port}` 测一条映射的目标：桥接器映射由该设备探针 `via=device`，本机正向由服务端拨 `via=server`，本机反向/串口不合格返回错误）。旧的网络 / 设备服务工具（`list_networks`、`list_device_services`、`register_device_service`、`update_device_service`、`delete_device_service`、`test_device_service`）已删除——「服务」这层没了，一条映射就是目标登记。硬规矩：**每个工具都必须显式带 `device_id` / `local_port`**，服务端每次都重新校验设备存在、未撤销与能力位——列表结果不构成授权；**扫描只派发给指定设备**（不在线 409、无 `lan_scan` 能力 400）。详见[连接管理](connection-manager.md)。
- **待办一组四个工具**（`internal/mcpserver/tools_todo.go`，分组 `todo`）：`list_todos`（只读：当前项目，`all=true` 看全部项目，可按状态 / 作用域 `scope` / 创建类型 `created_by` 筛、用 `query` 搜标题/说明、用 `sort` 选排序）、`add_todo`（必传 `created_by`：`ai_auto` 自己判断该记、`ai_assisted` 用户要求建，传 `manual` 或漏传被拒）、`update_todo`（标记完成用 `status=done`）、`delete_todo`（需确认）。规则留在服务端 `/api/todos` 一处（标题必填 ≤ 200 字、说明 ≤ 4000 字可写 Markdown、`due_date` 只到日）；内容多、要分步、以后才处理的用它记，别塞进记忆。
- **工作流一组七个工具**（`internal/mcpserver/tools_workflow.go`，分组 `workflow`）：`list_workflows`（只读）、`get_workflow`（只读，返回整张图）、`check_workflow`（只读，返回 `runnable` 与逐条问题）、`create_workflow`、`update_workflow`（`graph` 整张替换）、`delete_workflow`（需确认）、`start_workflow`（需确认：`{id, input?, name?}` 走现有 `POST /api/workflows/{id}/run` 立即建运行并开始跑，`name` 给了再 `PATCH /api/ai/session/update` 改运行会话标题）。底层走插件 HTTP 接口 `/api/workflows`，图 JSON 字段与 `internal/plugin/workflow/types.go` 一一对应；建完先检查再交付，配合出厂技能 `workflow-authoring` 约束模型少犯字段错。详见[工作流](workflow.md)。
- **会话一组一个工具**（`internal/mcpserver/tools_session.go`，分组 `session`）：`start_chat`（需确认：`{name, message, agent_id?}` 先 `POST /api/ai/sessions` 带名字建会话——服务端把标题锁成自定义，首条消息不会覆盖它——再 `POST /api/ai/chat?session_id=` 发首条消息并开始这一轮）。
- **工具分组按「功能区」划分，一组只装同一件事**（`internal/mcpserver/registry.go` 的 `Groups()`）：`history` 对话记录 · `session` 会话（启动新单聊） · `kb` 知识库（读写同组，危险与否由 `NeedsConfirm` 那一列标）· `usage` 用量与花费 · `task` 定时任务（含事件任务要先查的 `get_forge_binding`）· `workflow` 工作流 · `agent` 专家（含 `list_model_providers`，它只给 `update_agent` 的 `provider_id` 查 id）· `skill` 技能（目录、仓库、同步与写入） · `memory` 自我提升记忆 · `mcp` MCP 服务与内置工具开关 · `profile` 身份与偏好 · `secret` 凭证 · `device` 设备与连接 · `proxy` 端口映射 · `browser` 浏览器自动化。改分组要同步三处，漏一处那组工具会静默落进前端的「其他」：后端 `Groups()`、前端 `McpToolsDialog.vue` 的 `GROUP_ORDER`、两份 i18n 的 `settings.items.mcpToolGroup`；`registry_test.go` 的 `TestCatalogGroupMembership` 钉住每个组装哪些工具，`McpToolsDialog.test.ts` 钉住两边组名与顺序一致、且每个组名都有文案。
- **专家身份随启动命令下发**（`--agent-id`）：内置服务的启动命令里带这个参数（`internal/mcpserver/builtin.go` 的 `builtinServerArgs`），子进程回调主进程时带 `X-ClawBench-Agent-ID` 头，主进程用 `middleware.MCPAgentID` 取它——**只在令牌校验通过时才算数**（单独认这个头等于让浏览器冒充任意专家）。身份走启动命令而不是工具参数：命令是平台生成的、模型改不了；工具参数模型自己能填（`clawbench_agent_id` 那种只能用来记来源）。它换来了按专家判权限的能力（见[知识库](knowledge-base.md)的「按专家绑定」）。
- **第三方服务的 `{{AGENT_ID}}` 占位符**：它们的定义是全局共享的一条（不是每个专家一条），要在参数或环境变量里写 `{{AGENT_ID}}` 才会被替换成真实 id（解析期替换，配置里永远存原文）。**不写 = 不带身份 = 不做专家级限制**（只按项目归属校验）——否则用户现有的服务配完就全挂。设置页 MCP 列表那一行有提示。
- **生效时机可预期**：改完不需要重启，也不打断正在跑的回合——连接在每轮开始前重新读取策略，变了就带新列表重连。界面文案统一说「下一条消息生效」。

### 设计要点

- **定义与策略必须分离**：定义里有密钥，策略只是「允许哪些」。合并存（每个专家各存一份完整定义）会让改一个 key 变成改 N 处，且密钥在库里散落 N 份；只存策略则一处更新、全局同步。这也是业界一致做法（Claude 的 `enabledMcpjsonServers`、CodeBuddy 的 `AgentScopedMcp`）。
- **内置专家与 ACP 专家用同一张勾选清单**：内置专家是进程内实现，不走 ACP 的 `mcpServers` 注入，而是自己实现 MCP 客户端（stdio + streamable http）把外部服务的工具接进工具循环——但用户看到的仍是同一张按专家勾选的清单，默认表也一样（内置服务 `clawbench`、用户配的全局服务默认勾上）。
- **策略的零值必须是「全部勾上」而不是「全部取消」**：一行旧数据（该列还不存在时写入的）、一次反序列化失败，若落到「全取消」，表现是「所有专家的 MCP 突然全没了」，与「功能坏了」无法区分。宁可默认放行——全局列表为空时放行本来也无副作用。
- **不支持的专家在执行层拦，而不是只在界面标灰**：默认清单里服务是勾上的，纯 UI 层的提示会被默认值绕过。反过来，界面仍要标灰——否则用户会以为勾上了就生效。
- **变更检测的哈希要刻意排除能力位**：见上方流程图后的说明。代价是「给不支持 sse 的专家加一条 sse 服务」会触发一次无谓重连，这远比「每个进程都多断一次」便宜。
- **建会话的超时按「是否挂了 MCP」分两档**：stdio 服务的启动是同步的，一个「接上但永不回应」的服务会吃掉 agent 自己的 MCP 超时（实测 30–80 秒，正常情况 0.1–3 秒）。因此 `newSessionTimeout` 在列表非空时给 120 秒、为空时给 30 秒——不是按条数递增（条数无法预测哪个服务会卡住），也比统一调大或统一调小都更合适。
- **hermes 的首轮不可用只提示、不自动重试**：它异步挂载 MCP，首轮可能拿不到工具。自动重试会增加延迟与不确定性；让用户再发一次，行为可预期。
- **CodeBuddy 的 `--mcp-config` 保留为兼容路径**：仅在全局列表为空时才走它。直接删掉会让现有 `~/.codebuddy/.mcp.json` 用户静默失去工具；而一旦用户在 ClawBench 里配了服务，就走统一注入，避免两套来源互相覆盖。
- **内置专家（builtin）的 MCP 工具按需加载**：每个工具的完整 schema 都随每次模型调用发送，93 个内置工具加外部服务就能占掉上万 token。所以所有 MCP 工具默认只把名字和一句话用途列在系统提示的 `<tools>` 段（行尾标 `(call tool_search to load its parameters)`），完整声明要模型先调内置工具 `tool_search` 加载，**从下一轮起**才进 `llm.Request.Tools`。加载过的工具按会话记住（`agentcore.DeferredStore`，key 是会话 id；会话归档/删除时清掉），一个会话搜一次即可。模型直接调未加载的延迟工具会被拒并提示先 `tool_search`。**内置 `clawbench` 服务不计入「最多 100 个 MCP 工具」的名额**：它本来就逐个可开关，若和外部服务一起按名字排序截尾，`update_todo` 这类靠后的内置工具会对模型静默消失；名额只限制外部服务器（按轮转分配）。机制细节见 [`docs/plans/2026-11-16-builtin-agent-design.md`](../../plans/2026-11-16-builtin-agent-design.md) 的「按需加载（tool_search）」一节。
