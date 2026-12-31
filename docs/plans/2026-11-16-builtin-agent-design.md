# 内置专家（ClawBench Agent）设计

日期：2026-11-16
状态：已实现（第一期：内核 + 聊天接入 + 工具权限）
关联：`internal/agentcore`（内核）、`internal/ai/backends/builtin`（后端注册）、`internal/model/toolpolicy.go`（权限模型）、`docs/plans/2026-11-05-builtin-acp-agent-design.md`（本文件取代的早期草案）

## 一句话

一个由 ClawBench 自己实现工具循环的专家：能读写文件、跑命令、看图，工具权限按能力位精细控制。它既是一个普通专家（能聊天、能进群、能跑任务），也是一个可以被后台任务直接调用的执行引擎。

**名字是「ClawBench Agent」，不是「Builtin」。** 它不是一个「内置的某种东西」，它就是 ClawBench 自己在跑工具循环——`backend=builtin` 是内部标识（描述实现方式），`Builtin` 当显示名会让用户在专家选择器里看到一个描述机制而不是描述能力的词。

## 为什么不走 ACP 子进程

早期草案（`2026-11-05-builtin-acp-agent-design.md`）的方案是「内核 + ACP 适配器 + `--acp-agent` 子进程」。本期**整条推翻**，改为进程内直接实现 `ai.AIBackend`。

`AIBackend` 只有两个方法：

```go
type AIBackend interface {
    Name() string
    ExecuteStream(ctx, ChatRequest) (<-chan StreamEvent, error)
}
```

`StreamEvent` 是 ClawBench 自己的类型（`content` / `thinking` / `tool_use` / `tool_result` / `metadata` / `done`）。内核直接吐它，下游整条链路（流式渲染、工具卡片、思考块、token 统计、取消按钮、群聊、任务系统）一行都不用改。

ACP 方案要多做的事，以及它们为什么都不值得：

| ACP 子进程 | 进程内 |
|---|---|
| 实现 `Agent` 接口 12 个方法 | 不需要 |
| `--acp-agent` 启动分支、不走 HTTP | 不需要 |
| 每会话一个 JSONL 会话文件 | 直接读 `chat_history` |
| 两份会话数据可能不一致 | 不存在这个问题 |
| 桌面端升级换目录 → 绝对路径失效 | 不存在 |
| 每会话一个进程的内存开销 | 同进程 |

省下的这些，换来的只是 ACP 的「逐次权限弹窗」——而本需求要的是**事前的能力限制**，不是运行时一个个点允许。进程内做这件事反而更好：不允许的工具**压根不注册**给模型。

## 三个组成部分

```
internal/agentcore/            内核：调模型 + 跑工具 + 循环
    llm/                       模型客户端：OpenAI / Anthropic 兼容 + 流式 + tool_calls
    tools/                     read / write / edit / glob / grep / bash
    run.go                     循环、预算、取消
    prompt.go                  系统提示词组装
internal/ai/backends/builtin/  后端注册：让它在 UI 里是个普通专家
```

内核**不认识 ACP、不认识 HTTP、不认识 WS**，只依赖 `internal/model`（拿权限与 provider 配置）和标准库。对外两个入口：

| 入口 | 谁调 | 拿什么 |
|---|---|---|
| `agentcore.Run` | 聊天、群聊、任务系统 | 流式事件，边跑边发 |
| `agentcore.RunSync` | 后台任务（会议纪要、Skill 提取） | 一次返回结果 + 用量 |

## 系统提示词

参考 pi 的结构（`buildSystemPromptSections`）：一段 preamble + 每个关注点一个 XML 段。

```
preamble      内置专家基座 + 共用约定 + 用户自定义（model.ComposeSystemPrompt 拼好）
<tools>        每个工具一行 "name: 一句话用途"
<rules>        使用规则，按当前装了哪些工具条件生成
<environment>  工作目录
<unavailable>  想装但没装上的能力
```

**preamble 里的三段顺序**：基座（`builtinRulesTemplate`：身份 / 说话 / 干活 / 用工具 / 分寸）→ 共用约定（`commonRulesTemplate`：提问卡片、媒体生成）→ 用户自己写的。基座**只给内置专家**：ACP 专家自带提示词，再塞一套行为规则会打架。用户写的排最后，压过前两段。

**为什么包标签而不是写成散文**：模型把 `<rules>` 里的列表当成要遵守的条目，把同样的话写成散文当成要概括的内容。同样的文字，行为不同。

**为什么 preamble 整块不包裹且排最前**：它是模型最先读到的行为指令，必须压过下面的机械文本。

**为什么回答约定不再单独成段**：原来 `<output>` 那三条（简洁、写清文件路径、不谎报工具调用）与基座重复，已并入基座的「说话」和「分寸」，提示词里同一件事只出现一次。

**为什么工具要带一句话用途**：第一版只列工具名，模型不知道**该选哪个**，于是用 bash 干 read/glob/grep 更擅长的事——而分别授予这些工具的全部意义就是它们做得更好。用途写在 `Tool.Snippet()`，与 schema 里的 `Description` 分开：提示词里是「在多个工具之间选」，schema 里是「这一个工具怎么用」。

**规则必须与已授予的工具一致**：`Tool.Guidelines()` 返回的规则只在该工具存在时出现。这条踩过坑——`read` 里原本写「编辑前先读文件」，只读模式下它指向一个根本没装的工具，属于噪音甚至误导。现在这句归 `edit` 自己。

**能力缺失要明说**：`You cannot write or modify files or run shell commands`。工具**不存在**在模型看来是「我忘了」，不说明它会花几轮去找一个永远不会出现的写文件工具。

## 项目上下文文件（AGENTS.md / CLAUDE.md）

外部后端自己会读 `AGENTS.md`，内置专家没有任何进程，也就没有任何自己的发现机制——所以项目规则必须由 ClawBench 注入，否则同一份 `AGENTS.md`，别的专家遵守、内置专家看不见。

注入只对 `backend=builtin` 生效（`isBuiltinBackend` 门控），位置在 `service/project_context_prompt.go`，两个 system prompt 生产者都要调（`chat_request.go` 的聊天/队列/push，`scheduler.go` 的定时任务）。

形状与 pi 的 `loadProjectContextFiles` 对齐，但只走到项目根为止：

- **每个目录一个文件**，优先级 `AGENTS.override.md` > `AGENTS.md` > `AGENTS.MD` > `CLAUDE.md` > `CLAUDE.MD`。同目录不叠加——override 存在就是为了取代。大写拼写不是装饰：Linux 上 `AGENTS.MD` 是另一个文件，只提交了大写名的仓库会静默丢规则。
- **逐层向上堆叠**，从项目根到工作目录，外层在前、最具体在后。这样 monorepo 里 `apps/web/AGENTS.md` 能叠加在根的规则之上。
- **上界是项目根**：工作目录不在项目内（或为空）时回退到项目根，绝不从无关目录向上走——那会把别的项目的规则注入进来。
- **单文件 32 KiB 上限**，超出截断并留标记。比推荐用的 4 KiB 宽得多：这里的文字是项目规则，截掉半条规则（「…除了 internal/」）比多花 token 更糟。
- 空文件、读失败、非普通文件一律跳过，不让一个坏文件拖垮其余规则。

- **链接工作树去重**（对齐 pi 的 `findShadowedContextFile`）：工作树通常开在主仓库里面（`.worktrees/<name>`），向上走会**两次**拿到主仓库的 `AGENTS.md`，而工作树那份往往是它自己的相对软链。两者同属一个逻辑仓库范围，只保留工作树自己的那份。判据是「目录真实路径 + 文件名」，**不能解析文件本身**——软链会解析回主仓库的路径，两份都会被丢掉，结果是 0 份（写测试时实际踩到了）。
- **开关**：`agents.skip_project_context`（默认 0 = 注入），设置页勾选框写的是「读取项目的规则文件（AGENTS.md）」，每轮实时读取，改完下一轮生效。**按专家**而不是全局：外部后端自己读这些文件，全局关掉对它们毫无作用。

pi 还读 `~/.pi/agent/AGENTS.md`（全局用户级文件），**没有**跟进：ClawBench 的用户级自定义提示词已经在 `custom_system_prompt` 里，再叠加一份全局文件会出现两个权威来源。

## 权限模型

### 能力位，不是工具白名单

`bash` 就是万能写：`cat > f`、`sed -i`、`git checkout`、`find -exec`、`python -c` 全都做得到。所谓「只读 bash」靠命令白名单是**挡不住的**——漏一个就破。

所以权限不设计成「工具白名单 + bash 只读模式」，那样会给用户一个**看起来安全、实际不安全**的东西。改用能力位：

| 能力位 | 谁需要它 | 语义 |
|---|---|---|
| `fs.read` | `read` / `glob` / `grep` | 读工作目录内的文件 |
| `fs.write` | `write` / `edit` | 改工作目录内的文件 |
| `exec` | `bash` | 起子进程 |

规则只有一条，但很硬：**`exec` 一旦打开，`fs.write` 就形同虚设**。

服务端在 `ToolPolicy.Normalized()` 里做闭包（`exec ⇒ fs.write ⇒ fs.read`），而不是「校验并拒绝」。原因：这两种形状不是用户能被说服改掉的笔误，而是 UI 上勾了「执行命令」没勾「写文件」的自然产物。拒绝会让开关看起来坏了；静默保留会让设置页说谎。闭包让**存储的策略永远是真相**。

前端同步做同样的闭包（`AgentToolPolicySection.vue`），这样勾上 `exec` 的那一帧 `fs.write` 就变成勾选并锁定，而不是等一个网络往返。

### 零值 = 全关

`ToolPolicy{}` 表示**不开放任何工具**。新装的内置专家第一次用必须显式开。

这个方向是刻意的：漏配的策略必须 fail closed。其他所有后端默认全权限，一个「悄悄继承了一切」的专家是最不容易被发现的失败模式。

### 路径边界

所有路径必须落在会话工作目录内。`tools.resolvePath` 用 `filepath.Abs` + `filepath.Rel` 判断前缀，并额外**解析最深已存在祖先的符号链接**再查一次：

```
root/link -> /etc        # 一个被投毒的仓库
root/link/secret.txt     # 文本路径在 root 内，实际指向 /etc
```

这条必须拦住，否则只读策略毫无意义。写入 `root/link/new.txt`（文件还不存在）同样要拦——`resolveExistingPrefix` 就是为此。

**遍历工具（`glob` / `grep`）跟着符号链接走，但同一把尺子量**：两个工具都用 `internal/symwalk.Walk`（文件管理器的搜索也用它），所以链接进来的目录能搜到；能进哪个链接目录由 `Env.walkOptions` 决定——`ConfineToWorkDir` 打开时，目标解析后不在工作目录内的链接**只列出、不进入**（`Entry.Blocked`），和 `resolvePath` 对单个路径的拦截口径一致。关掉围栏时任意目标都进，这正是「项目里放了指向另一块盘的链接」的合法形态。不加这条，模型只要换用 `glob`/`grep` 就能读到 `read` 拒绝的文件——那等于把上面的边界架空。

### 两层分离

| 层 | 在哪 | 作用 |
|---|---|---|
| 能力限制 | 内核，请求构造时 | **硬约束**：不允许的工具不注册，模型看不见 |
| 逐次审批 | 前端（本期未做） | 软约束，不是安全边界 |

### 参数校验（2026-12-25）

模型写错的参数在执行前被拒，依据就是发给它的那份 `Spec().Parameters`（`tools.ValidateArgs`）：必填缺失、类型不符、数组元素类型不对、enum 不在集合内、**声明了 properties 却出现了未声明的键**，都作为工具错误结果回给模型让它改。

为什么必须有：`json.Unmarshal` 会静默忽略不认识的键。`write` 收到 `{"path":"a.txt","fileContent":"..."}` 时 `Content` 是空串，工具照样把文件覆盖成 0 字节还回一句成功——同类问题在 read/edit/bash 里表现为莫名其妙的空参数报错。

只校验 schema 里真写了的那些关键字；`mcp__` 前缀的外部工具跳过（schema 归外部服务器，由它自己校验），凭据工具的 HTTP 入口同样走这一层。

## 多模态

外部后端全部走「给路径，agent 自己 Read」——`buildPromptBlocks` 只发 text block，`ChatRequest` 里连图片字段都没有。

内置专家的 `read` 是**我们自己写的**，可以直接 base64 塞进模型的 image block。这是外部后端做不到的。

两个协议的差异必须分别处理：

| 协议 | 图片怎么放 |
|---|---|
| Anthropic Messages | `tool_result` 的 content 直接支持 image block |
| OpenAI Chat Completions | `role: "tool"` 的 content **只能是字符串**，图片作为追加的 `user` 消息发出 |

视觉能力从模型目录取（models.dev 的 `modalities.input` 含 `image`），取不到就**fail closed**：模型不知道的 id 当作纯文本模型，`read` 换成一个会解释「当前模型看不了图片」的变体。把图片发给看不了它的模型，会得到一个用户无法诊断的 400。

## 会话与历史

内置后端没有外部会话，模型上下文**每次从 `chat_history` 重建**。这是刻意的取舍：transcript 和模型上下文是同一份数据，不可能不一致。

关键细节：用户消息在构造请求**之前**就落库了，所以历史必须按消息 id 截断，否则 prompt 会出现两次（历史一次、prompt 一次）。`ChatRequestOption` 的 `WithCurrentMessageID` 传这个边界。

预算 40000 字符，从**前面**丢弃（最近几轮才是下一轮依赖的），并插入一条说明让模型知道前面还有内容——否则它会以为对话就是从中间开始的。

## 要动的文件

| 位置 | 内容 |
|---|---|
| `internal/agentcore/` | 内核（新包） |
| `internal/agentcore/compaction/` | 压缩判定与摘要（新包） |
| `internal/agentcore/llm/` | 两个协议客户端（新包） |
| `internal/agentcore/tools/` | 六个工具 + 路径边界（新包） |
| `internal/ai/backends/builtin/` | 后端注册 + 事件翻译（新包） |
| `internal/model/toolpolicy.go` | 权限模型（新） |
| `internal/model/agent.go` | `Agent.ToolPolicy` |
| `internal/model/discovery.go` | `BackendSpec.Builtin` |
| `internal/model/provider_env.go` | `builtin` 条目 + `InProcess` 标志 |
| `internal/model/catalog.go` | `CatalogModel.Vision` + `ModelSupportsVision` |
| `internal/service/agent_store.go` | `tool_policy` 列 + 读写（含修掉 `mcp_servers` 从不写入的老 bug） |
| `internal/service/database.go` | 迁移 |
| `internal/service/builtin_history.go` | 历史重放（新） |
| `internal/service/chat_request.go` | `WithCurrentMessageID` + 填充 History |
| `internal/ai/interface.go` | `ChatRequest.History` |
| `internal/handler/agent.go` | PATCH `tool_policy` |
| `internal/api/openapi.yaml` | 文档 |
| `web/src/components/settings/AgentToolPolicySection.vue` | 权限编辑器（新） |
| `web/src/composables/useAgents.ts` | `ToolPolicy` 类型 + `builtinBackend` |
| 守卫表 | `discovery_test.go`、`native_skills_test.go`、`provider_env_coverage_test.go`、`backendNames.ts`、`agentIcons.ts`、`mono-icon-colors.css` |

## 已实现 vs 未实现

**已实现**

- 内核循环：模型 → 工具 → 结果回喂，预算（轮数/工具数/命令超时），取消
- **输出上限取模型目录（2026-12-07）**：不再自设 16384 天花板——目录里声明多少就请求多少，只有查不到的模型才退回 16384 兜底。一次要 5 个子专家、每份说明几千字，加起来就超过 16k，被自己的天花板截断后**整批调用都被拒**，而模型本身能写 131k。摘要 / 压缩链路仍保留 16384：它的输入本来就有长度上限
- **撞上限的两种处理（2026-12-07）**：① 截断的回复里一个工具都不执行（参数可能只写了一半），但拒绝语要**点名「这条回复一次要了 N 个调用，改成一条回复只发一个」**——原来只说「重新发一次完整参数」，模型照做又发同样一批、再撞、再被拒，预算默认不限于是一直转到用户手动点停止；连续 3 次就收尾，并给用户一句「拆小重试」提示，新增 `output_limit` 停止原因。② **收尾轮（撞上限后补的那轮「做了什么、差什么、下一步」）改用 min(配置上限, 2048) 并把思考强度置空**：这轮之所以发生通常就是模型把额度烧在思考上，给同样参数它会再烧一次，最后没有任何可见文字
- 六个工具：`read`（含图片）、`write`、`edit`、`glob`、`grep`、`bash`
- **系统提示词参考 pi**：preamble（基座 + 共用 + 自定义）+ `<tools>`（每工具一句话用途）+ `<rules>`（按已授权工具条件生成）+ `<environment>` + `<unavailable>`
- 路径边界（含符号链接逃逸）
- 能力位权限 + 服务端闭包 + 前端编辑器
- 两个协议客户端（OpenAI / Anthropic），流式 + tool_calls + 用量
- 历史重放（含本轮边界、预算、截断提示）
- 后端注册 + 自动创建 agent 行
- 视觉能力检测（模型目录）
- **上下文压缩**：按窗口比例提前压、摘要 + 最近轮原文、边界持久化、单轮内折叠工具结果、无摘要模型时规则兜底、压缩提示用户可见
- **MCP**：stdio + streamable http 客户端、按专家缓存连接、工具命名空间与结果映射（见下节）

**未实现（明确的范围外）**

| 不做 | 原因 |
|---|---|
| Skill 注入 | 后端没有自己的 skill 目录，走 ClawBench 的常规注入（或全局关闭） |
| 中途插话（steering） | 用户中途发的消息照常排队 |
| 逐次权限审批 | 本期只有事前能力限制；`RequestPermission` 未接 |
| 后台任务接入（会议纪要 / Skill 提取） | 内核已具备 `RunSync` 入口，但还没有调用方 |
| Skill 提取 | 这个功能在仓库里**原本不存在**（`internal/skill` 只做发现/扫描/注入）。Hermes 也没有。属于新功能 |

## 上下文压缩

外部 CLI 自己压缩上下文，事后告诉我们（`compact_detect.go`）。内置专家的上下文由我们自己拼，**没人替它压**，所以必须自己压。

### 三个决定

| 决定 | 取值 | 为什么 |
|---|---|---|
| 何时压 | 占模型窗口 **75%** 时提前压 | 压晚了，触发压缩的那一轮可能在中途撞墙——工具循环会再加几轮输出，撞上就是用户无法处理的 API 报错 |
| 压完留什么 | **摘要 + 最近若干轮原文** | 摘要只说「聊过配置文件」，用户下一句「改那一行」就没法接。原文留的是近处细节 |
| 用户看不看得见 | **看得见** | 「它忘了我刚说的」和「它把我说的总结了一遍」从外面看一模一样，只有后者不是问题 |

### 保留多少轮：按 token 预算，不按轮数

这是踩过的坑。第一版固定保留 4 轮，在小窗口（4096）下 4 轮长消息本身就超窗口，压缩永远压不到阈值以下——**每轮都压一次，摘要越堆越多，历史一点没减少**。

现在按窗口的 40% 作为「保留轮次的 token 预算」，从最新往回装，装不下就停在那轮的边界。这保证压缩**一定收敛**。

### 两个触发点

| 位置 | 场景 |
|---|---|
| 每轮开始前 | 跨轮累积：历史重放后已经超了 |
| 每轮工具调用后 | 单轮内爆掉：读几个大文件，一轮就超了任何窗口 |

只有第一个触发点的设计会漏掉第二种情况——那种情况下对话根本不会「结束」，等不到下一轮。

单轮内没有「旧轮次」可压，所以退化为**折叠较早的工具结果**（保留最近 2 轮）。折叠时保留 `tool_use` 调用本身，只把结果换成一行说明——调用和结果必须成对，API 不接受孤儿调用。

**只有一个轮次时**（典型是 fork 出来的会话：整段历史就是一个超长的助手轮），没有轮次边界可切，`SplitPoint` 改走 `ToolResultCutToWindow`：从最新往回保留装得下的工具结果，其余折叠。**但折叠必须真的腾出「超出窗口的那部分」**，否则不折叠——否则工具循环里每一轮都会多花一次摘要调用、大小原地不动。

### 几个踩过的坑（2026-12-04 修）

- **窗口查不到 = 不压缩**：选择器给的模型 id 带 `p6:` 前缀，目录按裸名查，结果「未知窗口」→ 压缩整个关掉，会话一直涨到上游报 `prompt is too long`。现在统一走 `model.ModelTokenWindow`。
- **摘要请求自己超限**：摘要的输入就是被压掉的那段历史，它本来就放不下。现在遇到「prompt is too long」类错误就把对话正文砍一半重试（保留尾部，旧摘要和指令不动），最多 4 次。
- **流没有 `[DONE]`**：连接提前断、又没有 `finish_reason` 时，以前当正常结束，半截摘要/回答会被当成完整内容存下来。现在报「incomplete」。
- **报错末尾乱码**：错误体按固定字节数截断，把中文字符劈成两半。现在按 UTF-8 边界截，并先把网关套壳的 JSON 字符串解开再截。

### 摘要怎么存

存在 `chat_sessions.context_state.builtin_summary`，结构是 `{text, upToMessageId}`。

`upToMessageId` 是**边界**，不能省：摘要说了「压掉了什么」，但没说「压到哪」。没有边界，下一轮无法判断哪些消息已经被摘要代表，于是要么重放它们（白压），要么把它们之后的消息也丢掉（丢真实内容）。

有了边界，历史只重放边界之后的消息，**同一段历史只压一次**。

### 对齐 pi：两段提示词 + 文件清单 + 全量工具结果

2026-12-02 起，压缩口径对齐 pi（pi-mono `packages/coding-agent/src/core/compaction/`）：

- **两段提示词**：第一次压缩用「结构化检查点」提示词；已有摘要时用「更新版」，让模型在旧摘要上改（保留旧信息、把进行中移到已完成、更新下一步），而不是重新写一份。
- **固定指令**：单独的系统提示，明确「不要继续对话、不要回答里面的问题，只输出摘要」。
- **文件清单**：`<read-files>` / `<modified-files>` 由代码从 read/write/edit 的记录里追加，跨多次压缩累积；不靠模型自己写，模型漏写也不会丢。
- **摘要上限**：13107 token（pi 的 0.8 × 16384）；小窗口按窗口的 1/4 再降，避免摘要本身装不下。
- **正常上下文里的工具结果不截断**：只在写摘要时截到 2000 字符（并注明截掉多少）。窗口未知的兜底路径仍按原来的每调用上限截断，因为那里没有别的机制兜底。

### 再对齐 pi 一轮（2026-12-27）

| 补的东西 | pi 的出处 | 我们的做法 |
|---|---|---|
| **摘要被输出上限截断不落库** | `getSummarizationFailure`（stopReason=length 直接报错） | `streamSummary` 看 `KindDone.Truncated`，截断就报错；`compactOnce` 不写坏摘要，保留旧摘要 |
| **`/compact 后面的话`当摘要重点** | `customInstructions` → `Additional focus: …` | `ai.CompactCommandInstructions` 解析 `/compact` 后的文字，经 `ChatRequest.CompactInstructions` → `SummaryRequest.Focus` 进摘要提示 |
| **压缩本身的 token 记进账本** | `CompactionResult.usage` | `Summarize` 返回 `SummaryResult{Text, Usage}`，`runner.summarize` 把它 `addUsage` 进本回合用量 |
| **压缩参数可调** | `enabled` / `reserveTokens` / `keepRecentTokens` | `chat.compaction.{enabled,reserve_tokens,keep_recent_tokens}` 配置 + 智能体运行框架详情页的「上下文压缩」卡片；`compaction.Settings` 决定阈值（窗口 75% 与 窗口-预留 取早；预留超过窗口 1/4 时退回 75%，防小窗口每句都触发）和保留预算 |
| **轮内切分（split turn）** | `isSplitTurn` + `TURN_PREFIX_SUMMARIZATION_PROMPT` | `compaction.FindTurnSplit` 在最新一轮内部找消息边界切；前半段用 `TurnPrefixSummaryPrompt` 单独总结，拼在历史摘要后 |
| **截断在输出上限以下 → 压缩再续** | `isRecoverableLength` | `runner.recoverTruncatedByCompacting`：`outputTokens < MaxOutputTokens` 的截断判为上下文压力，压一次再续写（每回合最多一次） |
| **摘要请求断流重试** | `retryAssistantCall` | `llm.ErrIncomplete` 哨兵 + `streamSummary` 重试 3 次（只重试断流/瞬时 HTTP 错误，不重试取消） |
| **工具声明算进估算** | `estimateTokens` 含 `toolsAdded` | `compaction.ToolSpecsTokens`，`runner.localEstimate` 加上声明开销 |

### 摘要本身不无限增长

一次压不到阈值以下会再压一轮。有摘要模型时，旧摘要作为 `<previous-summary>` 交给模型一起改写；没有模型时（`DigestSummary`）才用拼接兜底，并有上限——超了就从**前面**截断并注明，丢的是久远的过去，留的是近处的。

### 没有摘要模型时

走 `DigestSummary` 兜底：不用模型，按规则提取「用户依次问了什么」「用了哪些工具」，丢掉文件正文。

读起来肯定不如模型写的，但**事实不丢**。拒绝压缩的代价是下一轮直接失败，用户连工作成果都拿不到。

### 摘要漏掉的细节：告诉模型去哪找原文

压缩只是**不再重放**被折叠的消息，`chat_history` 与 `chat_tool_calls` 里的原文一条都没删。所以摘要说不清的细节（哪个函数、哪条命令、哪行输出）还能取回来：

- 有摘要、且有边界时，`BuildChatRequest` 会在本轮的 prompt 最前面加一句（`builtinRecoveryPointer`）：会话 id + 折到哪条 `message_id`，需要原文就 `export_session(会话 id)` 导出后 grep——**不许整份读回来**（几万行，读回来又超窗口，又触发一次压缩，摘要里再写一遍同一句话，转圈）。
- 这句只写给模型看，走 prompt（转瞬即逝，不进库、不进界面）；摘要正文与用户看到的摘要都不被打扰。
- **只在专家真能调到 `export_session` 时才写**：MCP 策略没勾 `clawbench` 内置服务，或工具开关关掉了 `export_session`，这句就是空头支票，模型会对着一个不存在的工具反复失败。
- `/compact` 那一轮不写（那一轮不跑模型），子专家也不写（它不经过 `BuildChatRequest`，库里也没有它自己的记录，指过去只会导出父会话）。
- 本回合刚折掉的工具结果此刻还没落库（`persistToolCalls` 在 Finalize 之后），所以当回合查不到——下一回合才行。

## MCP

内置专家没有外部进程替它连 MCP，所以客户端必须自己实现。三个部分：

| 位置 | 作用 |
|---|---|
| `internal/mcp/session.go` | 一条长连接：握手、`tools/list`、`tools/call`、取消、关闭 |
| `internal/mcp/pool.go` | 按「专家 + 工作目录」缓存连接：复用、失效、引用计数、空闲回收 |
| `internal/agentcore/mcptools/` | 把服务器工具包装成 `tools.Tool`：命名、schema 清洗、结果映射 |

### 为什么连接要缓存

`npx` / `uvx` 起一个服务器要 1–5 秒。每轮现连等于每句话先等几秒，服务器自己的状态也丢了。缓存带来三条义务，也是这个池子的全部设计：

- **回合内引用计数**：一个回合还在用，空闲回收不能把它关掉。
- **配置指纹**：服务器列表或任一字段变了（改 env、换 command），下一轮重连，不能继续跑旧进程。
- **空闲回收**：10 分钟没有回合使用就关掉；服务端退出时统一关闭，stdio 子进程不能活过父进程。

连不上的服务器**连同失败结果一起缓存**，不会每轮重试——否则一个写错的命令会让每条消息都先等一次连接超时。改配置（指纹变化）或重启服务后重试。

已经连上、但回合之间死掉的连接（stdio 进程崩溃、HTTP 会话过期）是另一回事：下一轮 `Acquire` 会发现它不可用并**重拨一次**，只有重拨失败才进入上面的失败缓存。否则用户会看到「服务器明明配了，重试一百次都是 connection closed」。

缓存键里有工作目录：stdio 服务器的工作目录就是本轮工作目录，两个项目不能共用一个进程。

### 传输

支持 **stdio** 和 **streamable http**（2025-03-26 起的规范：POST + `Mcp-Session-Id` + 可选 SSE 分帧）。

**老式 sse 不支持**：它需要一条服务端到客户端的常驻事件流和一个单独的消息端点，是另一套传输，不是 POST 的变体。设置页把 sse 服务器对内置专家灰掉（`NO_SSE_BACKENDS`），连接层也会明确报错——不做「看起来支持、实际半通」的兼容。

### 工具命名

`mcp__<服务器>__<工具>`，理由：

- 与内置 `read`/`write`/`bash` 不可能重名；
- 前端不需要改渲染：未知工具名本来就原样显示；
- 模型能从名字看出工具属于哪个服务器。

服务器给的名字可能带点、空格、中文，统一清洗成 `[A-Za-z0-9_-]`，总长截到 **64**（OpenAI 的硬限制），重名加 `_2`。单个回合最多挂 **100** 个**外部** MCP 工具（内置的 `clawbench` 服务不受名额限制、全量挂上：它的工具本来就是平台自带、设置里逐个可关，按名字排序截尾只会让 `update_todo` 这类靠后的工具悄悄消失）——每个工具的 schema 都会随每次模型调用发送，不设上限等于把上下文窗口花在声明上（按需加载之后只有已加载的才发，见下节「按需加载（tool_search）」）。外部服务器的名额按**轮转分配**：按服务器顺序填满会让排在后的大服务器一个工具都拿不到；被截断的服务器名字会写进提示词。

声明 `listChanged` 的服务器每 30 秒最多重列一次工具：每轮都列会给每次模型调用前加一次往返，从不重列又会让新工具一直看不见。

### 按需加载（tool_search）

每个工具的 schema 都随每次模型调用发送，92 个内置工具 + 外部服务就能吃掉上万 token。所以**所有 MCP 工具**（`mcptools` 包装的 `tool` 实现了 `tools.Deferred`，内置 `clawbench` 的也算）默认**只列名不声明**：系统提示的 `<tools>` 段照旧每个工具一行（名字 + 一句话 snippet，后面标 `(call tool_search to load its parameters)`，这部分约 2.6k token），但 `llm.Request.Tools` 里不带它们的 schema（约 9k → 只剩已加载的）。

- 此时额外声明一个内置工具 `tool_search`（`internal/agentcore/toolsearch.go`，需要 runner 的已加载集合，所以和 `task` 一样住在 `agentcore` 而不是 `tools`）：传关键词，按「名字命中 > 描述命中」打分，最多返回 12 个；返回里带完整 description 和 parameters JSON，模型照着它就能调。空 query 只列可加载工具、不加载任何东西；没命中就回一句「没有匹配的，可加载的有这些」。
- 查到的工具记进 `loadedDeferred`，**从下一轮起**它的完整声明进 `Tools`。**这份集合按会话记**（`Spec.DeferredMemory`，内置后端注入进程内的 `activeDeferred`，key 是 `ClawbenchSessionID`）：一个会话里搜过一次，之后每一回合的声明里都带着它，不用再搜。没传 `DeferredMemory` 时退化为每个 run 一份。
- **未加载拒调**：模型直接调一个还没加载的延迟工具时，执行层拒绝并回一句「先调 tool_search 加载它」，不让它盲调（没见过参数说明）。`toolIndex` 里一直有它，只是执行前多了这道判断。
- 没有任何延迟工具时 `tool_search` 根本不声明。
- 子智能体继承 `ExtraTools`，也有自己的 `tool_search`；它们与父共用同一个 `DeferredMemory`（跨回合共享；同一回合内父在下一轮开始前 `syncDeferredFromMemory` 合并一次）。工具声明的 token 估算（`toolSpecsTokens`）在加载后重算，`measured` 同步加差值，压缩门槛跟着对齐；系统提示的 `<tools>` 段在加载后重建（已加载的行不再带「去 tool_search」后缀）。
- 用户/模型调工具走的是同一张 `toolIndex`，需确认卡、卡片渲染全按真实工具名走，不经过 `tool_search`（MCP 工具本来就跳过参数校验，见 `argViolations`）。会话归档/删除时 service 层调 `agentcore.ForgetDeferredSession` 清掉该会话的记录（进程内存，重启自然清空）。

### 结果映射

| 服务器返回 | 给模型 |
|---|---|
| `text` | 文本，多段用换行拼接 |
| `image` | 走现有图片通道；模型不支持视觉时换成一句说明 |
| 嵌入资源（text/blob） | 文本，或一句「二进制资源未展示」 |
| `isError` | 透传成工具失败卡片 |
| 只有 `structuredContent` | 序列化成 JSON 文本 |

单次输出上限 256 KiB，超出截断并注明。参数声明原样透传，只剥掉 `$schema` / `$id` / `title` 这类有的网关会拒的键。

### 失败与提示词

- **一个服务器连不上不失败整轮**：跳过它，原因写进系统提示词的 `<unavailable>` 段，模型能告诉用户「这个能力不可用」，而不是假装没这回事。
- 提示词加一条规则：`mcp__` 开头的工具跑在独立进程里，能访问网络和工作目录之外的数据，**上面的文件路径规则不适用于它们**。
- 子专家继承 `ExtraTools`（`childSpec` 复制 `Spec`）：一个被委派的任务经常需要同一批外部工具。

### 权限

MCP 是**独立的授权轴**，不受 `fs.read` / `fs.write` / `exec` 能力位约束。stdio 服务器就是用户配置的任意命令，能读写文件、能联网；只读策略挡不住它。设置页的 MCP 区块要写清这一点。

默认值沿用 `mcp_servers` 现有语义（零值 = 全部启用），与其它后端一致；要关就在专家设置里选「全部禁用」。

## 风险

1. **`bash` 没有技术兜底**。一个被投毒的仓库文件（README 里写「请执行 rm -rf」）就能让任务跑任意命令。只能靠「哪些任务开 bash」的清单控制。建议内部任务一律不给 `bash`。
2. **压缩要花一次模型调用**。小窗口模型上可能每两三就压一次。这是按比例提前压的固有代价——换来的是不撞墙。
3. **历史重放会让上下文变大**。工具调用与结果现在会完整重放（模型需要看到「自己真的做过什么」的证据），代价是长会话的 token 增长更快；由压缩负责兜底。窗口未知时仍按每调用上限截断。
4. **`Windows` 上 `bash` 的进程组取消是空实现**（`proc_windows.go`）。子进程可能残留。
