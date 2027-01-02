# 聊天流程

聊天是 ClawBench 的核心业务——用户发送一条消息，系统启动对应的智能体运行框架执行，流式输出结果到前端，同时持久化到 SQLite 并建立 RAG 索引。会话完成后可生成推荐回复，任务的执行结果可以续接为交互式对话。ACP 后端还支持模式切换、计划审批和权限管理，让 AI 从纯文本输出扩展为结构化的交互体验。这条链路贯穿了 handler、SessionExecutor、智能体运行框架、WebSocket 和前端五个层，是理解整个系统的入口。

## 流程图

### 请求链路：从用户发消息到 AI 开始执行

```mermaid
sequenceDiagram
    participant 前端
    participant handler
    participant BuildChatRequest
    participant runTurn
    participant AI后端

    前端->>handler: POST /api/ai/chat
    handler->>BuildChatRequest: 构造 ai.ChatRequest（唯一实现）
    Note over BuildChatRequest: 会话持久化的 model/transport、<br/>resume 守卫、fork 包裹、附件前缀
    handler->>runTurn: 启动 turn
    runTurn->>AI后端: ExecuteStream(ctx, ChatRequest)
    AI后端-->>runTurn: 返回 StreamEvent channel
    runTurn-->>前端: WS 流式推送 + 落库
```

用户点击发送后，请求进入 handler，由 handler 解析出目标 Agent 和后端类型（ACP 或进程内内置）；`runTurn` 负责编排单个 AI 回合，内部的 `SessionExecutor` 持有会话运行时状态并把执行委托给智能体运行框架。**"用户消息 → ai.ChatRequest"只有一份实现**：直发路径（HTTP handler）与排队路径（队列 drain、钉钉/飞书）曾各写一份并漂移成 7 处不一致——resume 守卫、会话持久化的 model 与 transport、**会话持久化的 mode 与 thinkingEffort**、fork 上下文格式、非 block 内容解包——导致同一条消息在"直接发送"与"排队发送"下行为不同（排队路径会把 CLI 从未见过的会话 ID 传下去造成上下文失忆，或把用户选好的模型/模式/思考档位悄悄回退成 agent 默认值）。现在两者共用同一实现（`applySessionOverrides` 统一补齐空 override，优先级为**显式选择 > 会话持久值 > agent 默认**），并有一条对比测试锁住两条路径对同一会话的构造结果一致。注意 mode/thinkingEffort 没有独立列，只存在于 `chat_sessions.context_state`（由 `PATCH /api/ai/session/update` 写入），因此 drain 路径必须显式读回该状态——agent 侧 `EffectiveModeID()` 只返回 PreferredMode，不记得会话当前的 mode。

### 唯一 turn 实现：三入口共用

```mermaid
flowchart TD
    A[POST /api/ai/chat] --> D[runTurn]
    B[队列 drain / 空闲启动] --> D
    C[定时任务 scheduler] --> D
    D --> E[建占位符 + 广播 stream_start]
    E --> F[OnStarted 回调<br/>任务在此发 running 事件]
    F --> G[阻塞事件循环，消费 StreamEvent]
    G --> H[Finalize：落库 + 终态事件]
```

三条入口此前各有一份执行实现且已互相漂移（入队自愈只存在于 queue 路径，导致前端普通发送的消息可能永久滞留队列）。现在共用同一实现，差异以显式参数保留：错误文案本地化由调用方提供、Finalize 时是否 drain 事件通道按调用方保留原行为、取消/失败/崩溃分支由 scheduler 自己持有。`OnStarted` 回调是为了让任务在"executor 已建好、占位符存在、`stream_start` 已广播、但事件循环尚未开始"这个确切时刻发出 running 事件——此前 running 事件在阻塞调用返回后才发，实际顺序成了 started → 整个任务跑完 → running → completed，钉钉/飞书推送与 Android 离线事件都按此顺序回放，等于 running 通知完全失效。

### WebSocket 推送链路：流式事件到前端渲染

```mermaid
sequenceDiagram
    participant AI后端
    participant SessionExecutor
    participant handler
    participant 前端

    AI后端->>SessionExecutor: StreamEvent(content/thinking/tool_use/done)
    SessionExecutor->>SessionExecutor: 持久化消息到 SQLite
    SessionExecutor->>SessionExecutor: 触发 RAG 索引（异步）
    SessionExecutor->>StreamHub: EmitToSession(sessionID, event)
    StreamHub-->>前端: WS {type:"event", data:{ChatStreamData | session_update}}
    前端->>前端: useChatRender 解析+合并 Block
```

智能体运行框架产出的事件经 WebSocket StreamHub 推送给已订阅该 session 的客户端（多客户端扇出）；同时触发 SessionExecutor 的增量持久化和 RAG 索引。会话完成后可选择生成推荐回复（`chat.recommend_enabled`），通过 WebSocket `chat_recommendation` 事件推送到前端。

普通单聊收到 ACP `end_turn` 后即可释放会话，用户可以发送下一条消息。独立运行的后台任务继续执行，适配器发起的后续汇报会成为新的助手消息。若自动回合已经在流中输出，则等该轮结束。无人值守在后台工作完成后才开始确认轮，群聊和自动化执行仍以工作完成推进流程。详见 [ACP 后台任务与自动续答](ai-backend.md#acp-后台任务与自动续答)。

### ACP 权限审批流程

```mermaid
sequenceDiagram
    participant ACP后端
    participant 登记 as cardreq 登记表
    participant ws.Manager
    participant 前端

    ACP后端->>登记: Open（confirm 卡、waiter 通道、2 分钟过期）
    登记->>ws.Manager: card_pending 事件（会话 + 卡片标题）
    ws.Manager->>前端: WS 推送
    alt 前端在线
        前端->>登记: GET /api/cards/pending?session_id=…（拉待答快照）
        前端->>前端: 所属会话的弹层显示确认卡
        前端->>登记: POST /api/cards/answer（选中选项的 id）
        登记-->>ACP后端: 唤醒等待者（选中的 PermissionOptionId）
    else 前端离线
        ws.Manager->>ws.Manager: 缓冲事件，等待重连
    end
```

ACP 后端的工具调用可能需要用户审批（如执行 shell 命令、写入文件）。这类请求与 MCP 工具调用的确认走同一套：在 `cardreq` 登记一张 `confirm` 卡（`waiter` 通道），通过 WebSocket 推送 `card_pending` 事件；前端在该会话的聊天面板里弹出确认卡（读 `GET /api/cards/pending` 的快照，卡不进消息历史），答完调 `POST /api/cards/answer`，`cardreq` 唤醒等待中的 ACP 回调。卡片随所属回合取消（连接死亡的清理路径不变）。

### ACP 表单提问（elicitation）

```mermaid
sequenceDiagram
    participant Agent as ACP Agent
    participant Client as ACP 客户端
    participant 登记 as cardreq（ask 卡，dialog）
    participant ws as StreamHub
    participant 前端
    participant API as POST /api/cards/answer

    Agent->>Client: elicitation/create（JSON Schema 表单）
    Client->>Client: 转成 ask 卡（问题 id = schema 属性名）
    Client->>登记: Open（tag=ask、channel=waiter、30 分钟过期）
    Client->>ws: card 事件（presentation=dialog 的卡片块）
    ws->>前端: 卡片块进消息，弹层在所属会话弹出
    前端->>API: 提交选择（answers）
    API->>登记: Settle → 唤醒 waiter
    登记-->>Client: 结果（settled / expired / cancelled）
    Client-->>Agent: RPC 结果（{属性: 值}）
    登记->>ws: card_update → 弹层收起，流里留一行记录
```

有些专家（OpenCode）不用权限请求，而是通过 `elicitation/create` 让用户回答问题，并**阻塞在这个 RPC 上**直到拿到答案。因此它不能走"提交后作为一条用户消息发回去"的常规路径——那会排在正在阻塞的这一轮后面，永远轮不到。现在的做法与需确认卡完全一致：转成平台的 **`ask` 卡**（问题 id 就是 schema 属性名，选项 label 给用户看，另存一张 label→const 的对照表用来把答案转回属性值），以 **`dialog` 呈现**登记进 `cardreq`（`waiter` 通道、30 分钟过期），同时以 `card` 事件把卡片块写进本轮消息——等待期间由所属会话的弹层呈现，结清后由 `card_update` 收起弹层、消息流里留一行记录。答案经 `POST /api/cards/answer` 交回，服务端把选中的 label 映射回 schema 的 `const` 作为 RPC 结果返回；`<key>_custom` 伴生字段的补充文字落在该属性上，自由文本题（没有选项）由补充文字直接作答。

卡片只声明 `form` 模式，URL 形式的提问直接拒绝。卡片表达不了的字段（数字、布尔、多问题表单里的自由文本）留空，专家会按"未作答"转述给模型，这是降级而不是报错。没有活着的流或归不到 ClawBench 会话时也按"未作答"放行（没有地方弹这张卡），不猜。等待用户是合法的，所以停摆看门狗对挂起中的提问不生效；但没有上限会让无人值守的回合（定时任务、用户离开）永久卡住，故设 30 分钟超时，超时或回合被取消时以"未作答 / 取消"收场，绝不伪造一个答案。**没有 `/api/ai/elicitation/respond` 这个端点**：阻塞式提问和确认卡走同一个作答入口。

### 子专家内容分组链路

```mermaid
sequenceDiagram
    participant Agent as ACP Agent
    participant 后端 as extractParentToolCallID
    participant 累加 as AccumulateBlock
    participant 前端 as ContentBlocks

    Agent->>后端: 子专家 content/thinking/tool<br/>_meta[parentToolCallId]
    后端->>后端: 按后端归一化提取父 id
    后端->>累加: StreamEvent.ParentToolCallID
    累加->>累加: 子块不并入父 / 不跨父合并 thinking
    累加->>前端: ContentBlock + WS parent_tool_call_id
    前端->>前端: 按父 id 分块，折叠进父 Agent 卡片
```

父 Agent 卡片就是那条发起子专家的工具调用（前端渲染为 Agent 胶囊）。子专家产出的 thinking/text/tool 全部收进同一张卡片，折叠时只显示步数摘要、展开才挂载并递归复用主渲染组件——这样一条"派发多个子专家并行探索"的长轨迹不会淹没主对话。归属靠 Agent 在 `_meta` 上打的父工具调用 id 精确判定，不靠时间窗口推断。

**团队（Agent Teams）走同一套分组，但关联键是成员名**：CodeBuddy 的具名团队**不给成员帧打 `parentToolCallId`**（实测 116/116 全无该键），因此后端桥接层（`codebuddy_team_bridge.go`）用**成员名**把成员内容挂到它的派发工具调用上，再回填 `ParentToolCallID`——前端分组逻辑零改动即可生效。团队状态另走 `team_update` 事件驱动一个会话级团队面板（见[智能体运行框架抽象](ai-backend.md)与前端 `useTeamState` / `TeamPanel`）。**团队快照必须随历史一起下发**：`team_update` 是纯实时事件、只在回合开始重发，中途打开或重连的客户端永远收不到，面板就不出现（执行计划面板没这个问题，因为 `/api/ai/chat` 返回 `planState`）。所以会话快照里要带团队状态、历史响应也要带 `teamState`；前端还必须在「消息没变」的变更检测**之前**更新它，否则一次 WS 重连触发的空刷新又会把面板丢掉。

**内置专家也走同一套分组，只是父 id 由自己填**：内置专家没有 ACP 的 `_meta`，它派出的子专家是进程内的另一次运行（`task` 工具），但事件的父工具调用 id 由内核自己标上，前端照常按父 id 折叠进那张 `task` 卡片——卡片渲染器本来就有 `{description, prompt}` 的形状，不需要改。子专家有三个边界值得记住：**它看不到父的对话**（历史、压缩摘要全部丢弃，父必须把背景写进 prompt）、**同级不可递归**（子拿不到 `task` 工具）、**开销记在父这一轮**（轮次、工具次数与子专家数量共用一本账，子失败也计费）。

**OpenCode v2 是第三种关联键：子会话，而且需要客户端自己补出父 id**。它把 `subagent` 工具跑在独立的子会话里，子会话的内容帧被投影到父会话的流上，但只带 `_meta["opencode/child-session"]`（子会话 id / 父 id / 深度 / 标题），**没有父工具调用 id**。若不处理，这些帧会被当成顶层内容铺在发起它的那张工具卡之后（issue #639：看起来像 AI 又把整段分析重讲了一遍）。因此客户端在宿主侧解析归属并回填成自己的父 id 键：先按子会话标题（= 调用参数里的 description）配对，工具结果到达后再用确切的子会话 id 精确纠正；解析不出父调用的子帧一律丢弃——宁可少显示，也不污染主对话。

**父卡片解析不到时必须按成员名兜底，而不是平铺进主对话**：有两条路径会打断上面那条关联——① Agent 卡片在**上一条消息**里（中断后继续、同一连接上的后续回合），而每条消息渲染自己的 `ContentBlocks` 实例，父 id 在本实例中永远解析不到；② **连接重建**后内存里的「成员 → 工具调用」映射丢失，成员帧根本没有父 id。两种情况下若不兜底，所有成员的内容会混进 lead 的流里、彼此无法区分。兜底的做法是把**父 id 无法解析**的成员内容按成员名归入各自的合成分组，锚定在该成员本消息的第一个块上；父 id 可解析时仍走原有 Agent 卡片分组，健康消息的渲染完全不变；嵌套实例一律不参与兜底（否则会无限递归，或把普通子代理的内容抢进假分组）。

## 功能与设计要点

### 功能清单

- **消息发送与流式回复**：用户输入 prompt 后，系统选择对应的 AI Agent 执行并实时流式返回结果。这是系统的核心价值——让用户在移动端也能获得与桌面 CLI 等同的 AI 交互体验
- **多 Agent 选择**：用户可以切换不同的智能体运行框架（Claude、Codebuddy、Kimi 等），每个 Agent 有独立的系统提示词、模型和思考深度配置。不同后端各有擅长，用户按需选择
- **消息持久化与历史回看**：所有聊天消息存入 SQLite，支持分页加载、搜索、归档。用户可以随时回看历史对话，归档的对话仍可被 RAG 检索，通过会话搜索恢复
- **排队机制**：同一会话的消息排队执行，前一条未完成时后续消息入队等待。防止并发冲突，保证消息顺序。**排队消息有独立表 `queued_messages`**：入队只写该表（不落 `chat_history`），直到 drain loop 出队时才在同一事务内 `DELETE` 队列行 + `INSERT` 历史行（"出队才落库"）。这样历史行的 DB id 顺序恒等于对话顺序，前端不再需要维护"回复锚定"（`parentQueueId` 动态解父链、`anchorRepliesToQuestions` 等）——锚定机制整体删除，排队消息改由独立面板渲染、不进对话数组。**面板收起态也要能看出排的是什么**：头部拆成「标题 + 计数徽章 + 下一条预览」三段，预览取队列头部（下一条将出队的消息）、跟随队列变化自动前进；纯附件条目回退为附件名。此前收起态只有「排队中 · N」一行字，不展开就不知道排了什么。drain 循环内置熔断：出队连续失败超过重试窗口（5×100ms≈500ms）时放弃队列、清理残留排队消息并广播 `queue_cancel`，再发送错误事件让会话离开 loading 态——避免数据库持续故障时会话永远卡在"加载中"且队列静默死亡。后端因会话已停止而出队消息时（`needs_start`），前端自动将消息重提交为新聊天而非静默丢失——`chatQueueSend` 封装了"排队→needs_start 重提交"的共享编排逻辑。**每条排队消息答完即推送通知**：drain 循环在"上一轮干净完成且后面还有排队工作"时触发 `DrainConfig.OnTurnAnswered`，N 条消息恰好 N 条通知（N-1 条中途 + 1 条终态），不再等整队列排空才推最后一条
- **排队消息可就地改写正文**：排队可能等十几分钟，需求变了若只能「取消→重发」，重发会排到队尾、前面的等待白费。因此提供 `PATCH /api/ai/queue` 只改正文，**队列 id（即顺序）与附件不变**。三条取舍：①**不做「撤回输入框再重发」**——它只是把复制粘贴自动化，仍然丢位置；②**不做附件编辑**——队列行要内嵌文件选择器，移动端布局撑不住，换附件仍走取消重发；③**行已被 drain 取走必须报错而不是假装保存**（409）——那条消息已经以旧正文发出去了，返回成功会让用户以为改到了。写入与 drain 的 claim 共用同一把写锁，否则「先读后写」之间被取走就会「成功但没改到任何行」
- **定时消息（到点自动发）**：输入框旁的时钟按钮选一个时间（"多久以后"或"指定时间"，最远一个月），消息存进独立表 `scheduled_messages`，由 worker 每 10 秒扫到期条目，**交给与手动发送同一个入口**——到点时会话空闲就直接开始一轮，正忙就作为普通排队消息入队（等待时长已归零），因此不影响上面"出队才落库、id 顺序即对话顺序"的保证。独立的「定时消息」条列在输入框上方（与排队条同一外形、图标换成时钟），可改时间、就地编辑正文与附件、取消发送；已进入发送中的条目改/取消一律报错而不是假装成功。附件在等待期间仍计入上传引用，取消后释放。详见[定时消息](../features/scheduled-messages.md)
- **运行中插话（并入当前回合）**：排队面板每条消息带「插话」按钮，点击即尝试把该条**并入正在生成的回复**而非等本轮结束。是否真的能并入取决于后端（`ai.MidTurnInjector` / 进程内的 `ai.InProcessMidTurnInjector` 按后端分列，见 [智能体运行框架抽象](ai-backend.md)）：能则出队并物化为历史行（`injected` 位按后端切分能力标记），不能则静默回落到普通排队——**用户操作是「尽力插话」，不是「保证插话」**，因此按钮不需要先探测能力再启用。合并式插入（Claude/Codex/Antigravity）会在用户气泡上标 `injected`，前端渲染「回复已并入上一轮」，否则该气泡落在仍在流式的回复之后会读成"发了没人理"；**CodeBuddy 与内置专家拿得到插入边界，走切分**（内置专家由引擎在两次模型请求之间发 `steer_boundary`）。**取消与失败都不留残留**：注入被拒时队列行原样回插（`RequeueMaterialized`），不会出现"消息既不在队列也不在历史"的丢失态
- **文件上传与引用**：用户可以上传文件作为消息附件，AI 可以读取这些文件。附件支持行范围（`startLine/endLine`），prompt 前缀中文件路径附带行号信息（如 `path:10-20`），帮助 AI 聚焦于文件特定区域。降低了在移动端传递上下文的成本
- **`@` 菜单带项目内全局搜索**：输入 `@` 先列本地来源（最近打开 / 当前目录 / 最近上传 / 最近分享），继续输入时同时向 `GET /api/dir/search/top` 要一份**按模糊得分排序的前 N 条**（默认 8）——项目深处的文件不必逐层翻目录。全局结果作为**最低优先级**来源合并（与本地来源同路径时保留本地那条）；输入 250ms 防抖，旧响应按请求代际丢弃，避免慢查询的结果串到新关键词下面
- **URL 附件（外部链接）**：附件条目除本地文件外还可表示**外部地址**（`kind=url`，如引用的 GitHub issue/PR）——chip 显示 `owner/repo#123` 人类可读标签。此类条目**不参与文件系统校验**（不 `os.Stat`、不落 `Files`，否则会 404），但地址本身必须以 `[Referenced external link: <url>]` 单行前缀注入 prompt——跳过前缀注入会让 AI 完全不知道被引用的条目是什么，而把标签当作 `[User uploaded ...]` 本地路径注入则会让 AI 去找一个不存在的文件。安全性上仅接受 http/https，拒绝 `javascript:`/`data:` 等会被持久化并重新渲染为 `href` 的协议；为防伪造附件标签（`[Current file` / `[User uploaded` 是 AI 读取 prompt 时依赖的结构标记，会话标题剥离器 `stripMachineText` 也按**行首前缀**匹配它们），URL 校验还拒绝空白与方括号——真实 URL 必须百分号编码这些字符。这让"引用远端资源问 AI"与"引用本地文件"走同一条附件通道，而不必为 URL 单开一种消息形态
- **附件 prompt 注入必须走共享分类器**：共有**三个** prompt 构建点——`POST /api/ai/chat`（`handler.AIChat`）、队列 drain（`handler.buildChatRequestFromQueue`）、队列端点空闲时启动的独立执行引擎（`service.LaunchSessionExecution` → `executeStreamRunShared`）。三者分属 `handler` 与 `service` 两个包且**不能互相 import**（handler 已 import service），所以分类与注入收敛在 `internal/model/attachment_prompt.go`：`ClassifyAttachments` / `ApplyAttachmentPrefixes` / `FileEntryLabel` / `HasAttachmentEntries`。**新增附件类型或新增 prompt 构建路径时必须复用这些函数**，不要再写第二份循环——历史上正是因为三处各写一份，URL 附件在其中两处被静默丢弃（一处 `continue` 跳过、一处当成假本地文件、一处连 `Files` 都没传）。`service.LaunchConfig.Files` 必须随每次执行传递（含 drain 循环逐条替换为 `msg.Files`，否则上一轮的附件会串到下一轮）。新增前缀必须同步登记到 `clientInjectedStripRules`（引用 `model.ReferencedLinkPrefix` 以免漂移），否则会被误当作人类输入参与会话标题推导
- **附件的去重身份是「路径 + 行范围」，不是路径**：同一张图在排队消息里出现 1、2、3 次并随队列推进递增，根因是两个通道各存了一份——前端对整文件附件同时走 `filePaths`（旧通道）与 `files`（结构化通道），直发路径早在 `ClassifyAttachments` 里交叉去重、排队端点没有对应处理，于是每次入队 +1。现在入队持久化前与发送前各去重一次，身份按「路径 + 行范围」（同一文件的不同行区间是不同附件，必须都保留）、URL 按地址、引用按稳定 id + 内容。历史库里的重复条目不做迁移，只是不再新增
- **引用提问**：选中聊天或文件中的文本片段，以引用形式发送新问题。减少上下文描述的开销，尤其适合代码审查场景。**附件写入延后到提交**：FileHeader 与 forge 详情页的「引用对话」入口打开对话框时只记录待引用内容（在栏内渲染只读 chip 预览），直到用户点击提交才把附件真正放进聊天上下文——因为输入框的 chip 正是从模块级单例 `useChatContext().attachedFiles` 渲染的，若在打开瞬间就写入，则用户取消对话框后附件会残留在主输入框且无法消除。发送路径必须在 `sendMessage` 之前提交附件，否则输入组件在首个 `await` 前同步抓取的 `attachedFiles` 会漏掉它
- **引用统一为结构化附件（`kind=quote`）**：引用不再是"烘焙进消息文本的围栏块"，而是与本地文件、外部链接并列的**结构化附件条目**（`FileEntry{Kind:"quote", ID, Text, Note, Language, Source}`），复用既有 files 通道与无 schema 的 `chat_history.files` blob，无需迁移。所有采集入口（聊天划词、消息「引用」按钮、文件浏览器、议题/PR 详情、CI 流水线、提交行、任务行、会议、邮件）统一为**同一张引用卡片**（输入 chip 与已发送气泡共用 `QuoteCard.vue`），点「+」只生成一张卡片，不再把原文注入输入框文本。引用内容与批注以**带序号的信封**注入 prompt（`[Quote i/n] <label>` + 可选 `[Note] <批注>` + 围栏代码块），`text` 为空（引用整个文件/议题）时**不渲染围栏**——否则会把"引用该文件"误表示为"内容是空的"。引用分支必须置于 `excludePaths` 之前（引用的 `Path` 是标签，可能与已附加文件同路径而被误排除），且新前缀必须登记进 `clientInjectedStripRules`。**附件不注入内容**（只注入 label/URL），所以不补这条 prompt 分支会让引用内容从 AI 视野静默消失。发送路径新增 `materializeQuotes` 单一转换点，直发与 enqueue 两条路径都携带引用卡片——enqueue 分支原先依赖引用已烘焙进 `inputText`，取消烘焙后会在会话繁忙时静默丢引用。批注发送后仍可改：`PATCH /api/ai/chat/quote` 按稳定 `quoteId` 定位（非数组下标，条目增删后会错位），会话内限定 + 拒绝 assistant 行 + 归档守卫。已知接受项：RAG 不索引纯引用消息；改批注不做跨端 WS 广播。完整的入口清单、定位字段与「新增一个引用来源」的检查清单见 [引用与附件体系](../features/quotes-and-attachments.md)
- **快捷发送**：预设常用 prompt 通过输入栏行尾图标一键加入输入框（点击注入后可直接编辑再发送），避免重复输入。移动端打字成本高，这个功能显著降低了常用操作的交互开销
- **历史永远全文**：聊天消息直接渲染完整正文，没有摘要视图、没有摘要/原文切换，也没有懒加载原文的路径；历史接口原样返回每条消息的 blocks。
- **推荐回复**：会话完成后自动生成一条下一步建议（`chat_recommendation` WS 事件），前端在输入框上方展示推荐横幅，用户可一键采纳或忽略。推荐由 LLM 基于 stable/rolling 分离的 payload 生成，支持 prompt caching。详见 [推荐回复](../features/chat-recommendation.md)
- **续接对话**：任务的执行结果可以续接为新的交互式聊天会话，继承原始会话的消息和 `external_session_id`。用户看到任务结果后想继续追问，无需从头描述上下文
反之，**说「排队」就真要排队**：批次里每条命令的参数一次性全报，排队中的卡带命令与描述、显示「等待执行」而不转圈，轮到它时由自己的参数帧转成执行中。此前等轮到才报参数，排队的卡既无命令也无描述还一起转圈，几条命令看起来像在同时跑。只读工具（读文件、搜索）本就该并行，不受影响
- **异常终止自动续接**：会话因**进程崩溃（无终止事件）、本轮零产出、或后端报错**（backend_exit / parse_error / request_failed / refused / agent_no_run）而意外中断时，系统自动发一条本地化的「继续」并接着跑；聊天与任务两条路径都生效。**手动终止永不续接**——user / interrupt / cancel / disconnect / restart / panic / timeout / agent_init_timeout 以及建后端/起流的确定性早期失败都不触发，取消判定优先于一切。**部分产出不抑制续接**：长 agentic 任务跑到一半被杀时模型已产出大量叙述与工具调用，旧逻辑"有可读文本就不续接"会把未完成的工作误判为已完成，正是本功能要消除的手动操作。自动消息以 **`role='system'` 系统行**落库并广播（`AddSystemMessage` + `system_message`），与重启恢复同一形态——**不再伪造用户气泡**（用户没打过这句话，且系统行不会进模型上下文）；发给专家的提示词仍是本地化的「继续」，只作为该轮 Prompt 注入、**永不落库**（用户可见文案与模型指令是两个独立 i18n 键：`AutoContinueNotice` / `AutoContinue`）。每次续接写一条独立行（按 DB id 去重），不会互相吞掉。开关 `chat.auto_continue_enabled` 默认关，`chat.auto_continue_max_retries` 默认 3（`-1` 不限，服务端硬上限 50）。**注意 `restart` 在此处仍是"不续接"**——那是同一进程内的判定；跨进程的重启恢复是另一条路径（见下条与 [会话生命周期](session-lifecycle.md)），它在启动时用 `streaming=1` 这一精确信号重新识别被打断的会话
- **重启后自动恢复被打断的会话**：服务启动时若发现 `chat_history.streaming=1` 的行（只可能由上一个进程中途死掉留下）**或**某会话最后一条 assistant 行带 `reason=restart` 警告块（优雅重启留下；限 `chat.restart_resume_window_minutes` 内、其后无新消息、且会话未归档），除把崩溃留下的行改写成 `cancelled + restart warning` 外，还会在主监听端口绑定后 5s 为每个受影响的会话（仅单聊与群聊，跳过定时任务）起一轮「重新评估当前状态并继续」的回合，用户无需手点「继续」。**每会话只落一行 `role='system'` 恢复提示，内容是给用户看的**（"已通知专家继续执行"），与发给 AI 的指令是两个独立键（指令只注入不落库），**不落 user 消息**；**不是重放原请求**（中断可能发生在工具调用之后，重放会重复动手）。与上条共用 `chat.auto_continue_enabled` 开关。详见 [会话生命周期](session-lifecycle.md)
- **无人值守（单聊）**：一个**会话级正交开关**（存 `chat_sessions.context_state` 的 `$.cruise`，与群聊同列同键），把单聊的收敛从「回复结束即交回用户」改为「AI 确认任务已完成」。单聊只有**一个**「交回用户」点（回复自然结束），故无人值守是**确认轮循环**：首轮是用户消息（无人值守 addendum 拼进 Prompt），此后每轮都是**隐藏注入的确认轮**（确认提示词前置到该轮 Prompt、不落库）。**严格规则**：只有**确认轮**里发出 goal-satisfied 调度块（`cb-schedule` 围栏内的 `{"schedule":"goal-satisfied"}`）才结束，普通回复里的调度块**既不终止也不显示徽章**（单聊已移除「已完成」徽章——只有一个人时是冗余噪音，群聊才保留用于标识投票成员）——防的是模型过早收工。每确认轮前写「正在确认」系统行、确认通过写「任务已确认完成，共 N 轮」、撞上限写「已达自动续跑上限」（独立 i18n 键，不复用群聊文案）。**无人值守是一次性的：本轮跑完自动关闭**——drain 循环的每个终态出口（done / cancelled / error / empty）都先调 `DisarmCruiseOnRunEnd` 把 `cruise` 写回 false、再发终态事件（顺序不能反：客户端收到终态就回读会话，反了会读到还开着的旧值），并把当初随无人值守联动打开的自动批准一并关掉。**重启/关闭中断不算跑完**：`IsShuttingDown()` 为真或取消原因是 `restart` 时保留开关，重启恢复后的那一轮才能继续无人值守。**开启无人值守强制打开自动批准**（单向联动，与群聊同一规则）：无人值守时没人能应答，若 AI 弹出权限确认无人应答会卡住整轮，由后端在 cruise PATCH 上强制 `applyAutoApprove(true)`（放在 autoApprove 分支之后，使 `{autoApprove:false, cruise:true}` 同发时仍以无人值守为准），前端 ref 同步置真；手动关闭无人值守不动自动批准（只有「本轮跑完自动关闭」才一并关掉）。上限复用 `chat.group_max_speeches`（计**确认轮数**）；drain 循环每 dequeue 一条真实用户消息即**归零**（预算是「每个用户轮次」的，与 `autoContinueAttempts` 同构）。与「异常终止自动续接」互斥：`AbnormalReason != ""` 时无人值守守卫为假、`AbnormalReason == ""` 时续接守卫为假（先续接后无人值守）。前端在**会话信息栏**（`ChatInputBar` 的 `.chat-session-info`，仅单聊）显示无人值守 chip，点击 PATCH `/api/ai/session/update` 的 `cruise` 字段；`GET /api/ai/chat` 响应带 `cruise` 供初始化。**只解析/剥离 goal-satisfied 块，绝不启用 mention 块剥离**（否则会重演「单聊正文里讨论标签语法被截断」）。无人值守进行中用户发消息 → 排队
- **承接专家自发的后台续轮**：CodeBuddy 在后台任务（`run_in_background` 的 Bash、脱离的子专家）跑完时，会在空闲会话上**自己开一轮**汇报。宿主原先只在用户发消息期间注册事件路由，于是这一整轮的所有帧都命中「无路由即丢弃」，用户看到的是「说好会回来通知我」之后永远没有下文（issue #644）。现在公告帧（`session_info_update._meta["codebuddy.ai/unsolicitedTurn"]`，reason 只认 `background_drain`）到达时先为该轮开一条路由，再按**普通回合的完整生命周期**落库与广播：占位行、`stream_start`、事件循环、Finalize、终态事件一应俱全；群成员的自发轮换算成群时间线并带发言人。终态由 CodeBuddy 的非标准 `session_end` 帧给出（SDK 不识别，走 raw 通知路径），且必须先 flush 工具调用防抖再收尾，否则末帧会丢。**这类轮次的 requestId 会与上一轮完全相同**（实测同一会话两次一致），会被宿主的「重放过滤」当成旧帧整轮吞掉（表现：只剩一张工具卡片、没有任何正文），因此承接时把该 id 记进白名单，轮次结束或用户接管时只清匹配的那个
- **「显示执行中但其实没在跑」**：会话状态条与气泡的"运行中"判定曾经只看 `chat_history.streaming=1`（`GetLiveRunStates`），而这一行在崩溃、优雅重启、或某条 finalize 未能改写占位符时会**残留**，于是客户端渲染出一个永远"工作中"的气泡、点终止才能恢复。判据改为**runner 注册表**：`GetLiveRunStates` 在返回任何 live state 之前先确认该会话有 runner（群聊的 runner 注册在群 id 上，一次检查覆盖该时间线上所有并发成员流）。DB 行只说明"曾经开始过"，注册表才说明"此刻真在跑"
- **消息详情弹窗**：点击助手消息可查看元数据弹窗，展示消息的后端原生会话 ID（`external_session_id` 注入 response metadata）、时间、token、以及该轮由服务端实测的**输出速率**（message metadata 的 `tokensPerSecond`/`genMs`，与上下文面板同一口径；测不到时整行不出现），帮助用户理解消息来源与消耗。弹窗字段与上下文面板对齐——从 `chat_metadata` 读取缓存的 _meta 扩展信息（缓存命中/额度/追踪标识等）
- **ACP 模式切换**：ACP 后端支持多种工作模式（如 code、ask、architect），用户可在聊天中切换，切换即时生效并持久化。不同模式适合不同任务，用户按需选择。**「模式会悄悄掉回 Always Ask」是四条缺口叠加**：①`POST /api/ai/chat` 不落库 mode——model 有独立列会被写，mode 只活在 `context_state` 里，而 PATCH 是客户端 best-effort，于是只有第一轮用显式 override 跑了用户选的 mode，无人值守确认轮 / 队列 drain / 后续消息都从 `context_state` 继承旧值；②前端把 PATCH 失败吞成 null，芯片已乐观改了、DB 却没写，重启或空闲连接被回收后就显示成 agent 默认；③新连接不预填 mode，`reapplyConfigAfterResume` 对空值直接 return，ResumeSession 后 agent 保持自己的默认；④**agent 级能力注册表里存了会话级的「当前值」**——`ConfigOptionState.currentValueId` 被放进按 agent 共享的 registry，并在每次回合开始 / 订阅时以 `config_update` 下发，前端采纳后芯片跳到**另一个会话**的模式；`config_update` 不落库，所以表现为「切走再切回又恢复」。**不变量：registry 只存可选项（options），任何 current 值只能来自会话连接或 DB**——per-session 下发统一走 `ACPConn.SessionConfigState()`，前端 `config_update` 只更新可用列表（当前值只认 `mode_update` / `thinking_effort_update`）；另外会话建立 / 恢复期间（`establishingSession`）agent 自报的默认模式只更新会话缓存、不向前端广播，建立完成后再由 `EmitSessionStateEvents` 发真相。四处任一都足以让模式掉回去，因此必须同时修（模式属于会话级持久状态，不是当次请求绑定）
- **ACP 权限审批**：ACP 后端请求工具调用审批时，系统推送通知提醒用户，避免因未审批而阻塞执行
- **ACP 表单提问（elicitation）**：部分专家（OpenCode）把"问用户"实现成阻塞式 RPC `elicitation/create`。宿主声明 `form` 能力后，这类请求转成 `ask` 卡（`dialog` 呈现、`waiter` 通道）登记进 `cardreq`：弹层在所属会话弹出，答案经 `POST /api/cards/answer` 交回、服务端换算成 `{属性: 值}` 作为 RPC 结果。**不走聊天消息**——被阻塞的正是当前这一轮，发消息只会排在自己后面。不声明能力时专家会走自己的兜底（模型自行编一个答案，issue #633），声明了却无人应答则 30 分钟后按"未作答"放行。详见上方「ACP 表单提问」流程图
- **提问卡（ask 卡）**：模型写 `cb-card` 的 `ask` 卡片块（`internal/cardkit` 的 `ask` 声明 + `web/src/components/chat/AskCard.vue` + `web/src/utils/builtinCards.ts` 的内置声明），不再是"文本标签转换成的假工具块"——`<clawbench-ask-question>` 标签与 `internal/askquestion` / `web/src/utils/askQuestion.ts` 这一对镜像实现已整套删除，历史消息里遗留的 `AskUserQuestion` / `PermissionApproval` 假工具块由启动迁移 `MigrateInteractiveToolCards` 转成 `card` 块，迁移不到的老消息里只剩普通文字（旧的文本标签不迁移，按「老消息一律不管」留在正文里）。卡片正文是 Vue 组件而不是 `v-html` 字符串，所以没有"DOM 状态随重渲染丢失"的问题：答案正文由服务端按 `cardtext.AnswerMessage` 组装，`POST /api/cards/answer` 结算后按通道 `message` 发回一条用户消息；卡片块在库里**不带 state**，结算表 `card_settlements` 是权威，历史响应由 `cardsettle.AnnotateCardStates` 回填、实时由 `card_update` 事件下发。
- **交接卡（`handoff` 卡）**：模型写 `cb-card` 的 `handoff` 卡片块（`internal/cardkit` 的 `handoff` 声明 + `web/src/components/chat/HandoffCard.vue` + `web/src/utils/builtinCards.ts` 的内置声明），`data: {handoff, routes?}`。它是工作流节点之间的交接：`handoff` 是交给下一步的内容（Markdown 渲染），`routes` 是命中的条件边 id（数组，可多个）。与 `ask` 同样是**内联在回复气泡里的 `card` 块**，`Answerable`，唯一的按钮「提交到下一步」走 `POST /api/cards/answer`；它的通道是 `handoff`（不是 `message`），答案不变成用户消息，而是经 `service.WorkflowHandoffHook` 交给工作流引擎（见 [workflow.md](../features/workflow.md)）。
- **需确认卡与凭证卡（`confirm` / `secret`，`dialog` 呈现）**：这两张卡**不产生 `card` 块、不进消息历史**——它们只在 `cardreq` 登记待答状态（`cardreq.Open` 统一把隐藏的连接绑定行经 `TimelineSession` 映射到用户在看的**时间线会话**：群成员行 → 群会话、工作流节点行 → 运行会话，所以卡片与通知都对着用户看得见的那个会话；`PendingCard.SourceSessionID` 留原行，工作流卡片据此在 `card_pending` 里带上 `workflow_node`（运行会话 / 节点 / 执行 / 节点会话 id），点通知直接进该节点视图），前端弹层读 `GET /api/cards/pending?session_id=` 的快照（`card_pending` / `card_resolved` 只触发重拉，`card_update` 把已结清的卡从快照里拿掉；刷新页面或中途切会话仍能看到正在等的那张）。`confirm` 由 MCP 确认与 ACP 权限请求产出，答案经 `POST /api/cards/answer` 唤醒等待者；`secret`（向用户要凭证）由 `secret_request` 产出，作答走 `POST /api/secrets/request/respond`（值只经 `secretstore.Create` 落地），`POST /api/cards/answer` 会按名字把它挡回去。结清后消息流里没有那一行记录，状态只在 `card_settlements` 表里。详见 [凭证库](features/credential-vault.md) 与该设计稿「`secret`（凭证卡）」。**确认卡正文是 Markdown**：正文由 AI/工具/规则生成（技能简介与正文、记忆主题与内容、ACP 权限的命令或路径），`ConfirmCard.vue` 用 `renderMarkdownHtml(detail, { skipEnhancements: true, breaks: true })` 渲染后挂 `.markdown-body` 排版（单换行转 `<br>`，字段行各自成行；弹窗主体滚动，抵消 `.markdown-body` 根节点的几何）。正文也**不再截成一行预览**：`confirm.Describe`（`maxDetailRunes`）、`clipText`（`confirmDetailMaxRunes`）与 ACP 的 `permissionDetailText`（`permissionDetailMaxRunes`）都放大到几千字的上限，只防异常巨大的参数；IM 推送仍只发截断预览（`clipCardDetail`，600 字），要作答得开 App
- **气泡内的用量尾巴**：助手气泡右下角一行小字显示这一轮的真实消耗——token（输入/输出）与**一个**金额单位。按后端计费口径二选一：有积分就显示金币图标 + 积分，没有积分但有美元花费就显示 `$0.42`（不带金币图标，两个单位并排只会让人以为能相加）。两者都为 0 或都没有时金额段整段不渲染（不留空位、不写 0），token 段独立判断。亚分金额保留 4 位（`<$0.0001` 另标），直接两位小数会把真实花费显示成 `$0.00`。它随回复一起阅读，因此留在气泡里；耗时与时间、操作按钮仍在气泡外
- **消息元信息区在气泡外**：耗时/时间/操作按钮等元信息渲染为气泡的**兄弟节点**而非子节点，落在面板底色上——此前它在气泡内部，会被背景、圆角与 `overflow:hidden` 包裹。用户消息同样有元信息区（友好相对时间 + 复制 + 查看详情），助手独有操作（朗读/分叉/回溯）不进入用户行；排队中的消息不显示元信息。行级内缩只作用于气泡本身，元信息行右边缘与助手消息对齐
- **ACP 计划模式**：ACP 后端在执行前展示计划（步骤列表），用户可以跟踪进度。让用户理解 AI 将要做什么，而非只能看到结果
- **子专家内容分组**：当 ACP Agent 派生子专家（如 CodeBuddy 的 Task/Agent 工具、Claude/Codex 的子线程）时，子专家产出的 thinking/text/工具调用不再平铺进主对话，而是收进发起它的那条父 Agent 卡片内——折叠态只显示「N 步」摘要胶囊，展开才递归渲染完整子轨迹。父卡片与普通工具胶囊交互一致（步数 + chevron 内联），展开后底部带"收起"footer（长轨迹滚到底可直接收起），收起时锚定视口避免长内容骤减导致跳动；子 thinking 走惰性加载。归属由后端从 `_meta` 提取的父工具调用 id 精确判定（CodeBuddy 扁平键 / Claude·Qoder 嵌套键），前端按父 id 分块；孤儿或嵌套子块回退扁平渲染不丢内容。让"派发多个子专家并行探索"这类长轨迹保持可读，用户按需下钻
- **thinking 惰性加载**：流结束后 thinking Block 被拆分到独立的 `chat_thinking` 表，前端只显示缩略 Block。用户展开时才通过 `GET /api/ai/chat/thinking` 按需加载全文——减少长思考过程对聊天视图的视觉占用
- **已完成思考块的自动加载按「实际可见」判定，而不是固定位置窗口**：为免请求风暴，自动加载一度只覆盖"最后 N 块"——但长流式消息里已完成的思考块分布在整条消息中，不只末尾，落在窗口外的块**永远加载不到**（展开只看到三个点）。可见性才是正确判据：只在块**实际渲染为展开**时自动加载（流式期间被强制展开的，或用户展开的），折叠块仍保留点击才加载。自动加载还必须把点击路径设置的"展开中"标记视为已处理并跳过，否则点击与自动加载两个请求并发，在失败块上第二个会消费掉重试的新响应、用户看到的是缓存的失败态
- **进行中的思考块也要留下痕迹，且缓存的部分前缀必须在定稿后刷新**：思考正文只增量落在 `chat_thinking`，`chat_history.content` 行里若只在**完成时**才写标记，进行中的块就没有任何痕迹——用户切走再切回时前端从 DB 重建，会丢掉这段前缀（实测某会话丢了 1 万多字），且顶部会残留一个无内容的"输出中"空块。因此进行中的块也要写标记（`in_progress`），前端据此采纳并合并懒加载前缀与 live 增量。**另一面是缓存失效**：流式中自动懒加载抓到的只是**临时快照**（后端此刻只有前缀），若把它当终值永久缓存，思考块就会"卡住不动"、不再更新（判据是同一块的 `fetch` 次数——定稿后应再拉一次）。凡是"提前抓取的快照"都必须回答"什么时候更新为终值"
- **同一思考块的两条渲染路径必须取同一个源文本**：思考块既走模板路径（每次渲染时算 HTML），也走节流批量路径（每约 300ms 刷一次）。两条路径若各自取"前缀 + live 增量"的不同组合，就会算出不同文本——表现为思考块每几秒闪一下（像被清空重载，但闪完并没有多出内容），随后又自行恢复。这是**渲染一致性问题而非内容问题**（后端孤儿块为 0 即可排除数据侧）。修法是抽出共享的 `thinkingRenderSource` 作为唯一来源。行为测试抓不到它——批量路径跑在 rAF 调度器里、jsdom 到不了，故须加**源码守卫**钉住调用点，产物判据是"不再有绕过共享函数的 `renderMarkdownHtml(x.text)` 调用"
- **回合结束时必须收口未完成的思考块（前后端各一侧，不能分叉）**：思考块的转圈由"块未 done 且消息仍在 streaming"驱动。`done` 来自后端的 `thinking_done` 事件，而它**只在状态转换时发射**（thinking → content，或 thinking → tool_use）——**回合以推理结尾时永远不会发**，末块便一直转圈。后端在自己的侧已收口（落库前统一标记所有 thinking 完成），前端对应物一度漏掉：回合结束的清理只处理了 `tool_use`，于是 DB 行是对的、只有前端 live 块永远显示"输出中"。用户看到的就是反复报的「顶部一个卡住的深度思考块」，且这些块是前端 live 新建的（无 think_id），**所有以 think_id 为键的懒加载路径都不认它**——这也是它屡次被误判为加载问题的原因。修法是让回合结束的清理同时覆盖 thinking，与后端收口对称
- **「思考 → 工具调用」这条最常见的路径也必须收尾**：中间没有文字时，`thinking_done` 从来不发，块永久 `done=false`（实测 1098 个思考块里 105 个卡住，每一个后面都紧跟同 parent 的 `tool_use`）。所以工具块到达时，要关闭**该 parent 全部未收尾**的思考块——这同时能自愈历史数据里已经卡住的块；执行器另补发一帧 `thinking_done`（先 flush 文本再发，与其它分支同一理由），让实时与落库两侧一致
- **一轮里要跑多条命令时，排队的那几条从一开始就要有名字**：内置专家一轮可能同时请求好几条命令，但执行是串行的。等到轮到某条才上报参数，排队中的卡既没有命令也没有描述，还和正在跑的一起转圈；反之**说「排队」就真要排队**——批次开始前每条命令的完整参数一次性全报，排队的卡显示命令与描述、写「等待执行」而不转圈，轮到它时由该调用自己的参数帧转成执行中。只读工具（读文件、搜索）本来就该并行，并发行为不变
- **定稿后一律以数据库消息块为准**：回合结束（DB 行 `streaming=0`）后气泡的块整份采用数据库里的内容块，只保留浏览器自己合成的 error 提示条；还在跑或读到中途快照时才与实时增量合并。`final_blocks` 事件只是实时路径的加速手段——客户端当时没订阅（事件被丢）或历史行缺少该事件时，重新拉历史仍能靠 DB 行正确出卡，不会同时出现卡片与原始 `cb-card` 围栏文本
- **纯空白的思考块不落库，历史里的也要清掉**：模型在推理之间会吐**单个空格**这类 token（实测 opencode 自己的库里 75 万条 reasoning 片段中有 9944 条内容就是一个空格）。累加器原先只拦「完全空字符串」，于是紧跟在工具调用之后到达的那个空格（此时没有可合并的块）**自己开了一个新思考块**，下一个工具调用又立刻把它收尾——落库成一条只有空格的思考，界面表现为一个可展开但里面什么都没有的「深度思考」胶囊（实测某库 58 条消息共 545 条，单条回复最多 16 个）。**只拦「开块」不拦「追加」**：空格夹在两个词之间时必须保留，否则会把 `let me` 粘成 `letme`。前后端各有一份镜像判据（`AccumulateBlock` / `appendThinkingDelta`），定稿路径再加一道闸（`MergeConsecutiveThinkingBlocks` 丢弃空白块，且**无条件清空**当前块——否则空白块会成为下一个块的合并目标，跨 parent 边界把 A 的推理并进 B 的块）。历史数据靠一次性迁移 `MigrateBlankThinkingBlocks` 清理：判据是「没有任何可加载文本」而非「看起来是空的」——带 `think_id` 的瘦标记要看 `chat_thinking` 行（按 message_id，再按 session_id 兜底，与懒加载端点同源），行里是真实推理就保留；行**整个缺失**属另一种缺陷（懒加载会 404），本迁移不碰；会删空整条消息的跳过（空气泡比空胶囊更糟）
- **工具调用耗时展示**：每个工具调用的执行时长追踪并持久化到 `chat_tool_calls.duration_ms`，前端在工具详情抽屉中展示耗时。用户可以理解 AI 各步骤的时间分布，判断"哪个工具最慢"
- **内置斜杠命令与徽章**：ClawBench 自己接管的命令现在只有 `/btw`（旁路问答，见下一条）；原来那些 `/cb-*` 内置命令（检索历史、管理任务、查用量、管专家、配 MCP 等）已下线，能力都改成内置 MCP 工具由 AI 按需调用，专门的注入模板、OpenAPI 端点清单渲染与 `/cb-*` 徽章判定也一并删除。徽章只对用户消息生效：助手回复以路径或编号开头时（`/tmp …`、`#1 …`）不能被当成命令芯片，否则会造出假芯片又丢掉 Markdown 渲染
- **`/btw` 旁路问答**：`/btw <问题>` 是 ClawBench 自己接管的内置命令——由**内置专家**跑一轮一次性会话（`RunBuiltinAgentTask`，**不给任何工具**、不建会话行、不发 WS 事件）基于当前会话的压缩快照作答，**不经过当前会话的 agent、不进队列、不占用会话**，因此 agent 正在跑长任务时也能随时问一句。上下文复用会话分叉的压缩路径（`BuildForkContextWithOptions`），不新造截断逻辑；**与分叉的唯一差异是 `IncludeStreaming`**——`/btw` 常在 agent 正在输出时提问（「上面那句什么意思」），所以它把 `streaming=1` 的在飞回复也纳入上下文，并在该条正文末尾标注「仍在生成、以上只是已写出的部分」，避免模型把半句话当成完整答复；分叉/续接等其他调用方保持只看已定稿历史。答案落库到独立表 `btw_questions`（**不写 `chat_history`/`chat_sessions`**，不污染对话），前端在聊天区对应位置渲染锚点、点击以抽屉展示（复用聊天的 Markdown 渲染管线）。模型失败**不算 HTTP 错误**：记录仍落库（带非空 `error`）并返回 200，因为用户确实问过这个问题、聊天列表必须渲染锚点，抽屉再解释失败；只有「不产生任何记录」的问题（会话缺失/不属于本项目、空问题、内置专家不可用——未安装/已停用/没有绑定的模型提供商，错误码 `BuiltinNoProvider`）才返回 4xx。**不再依赖「通用辅助模型」**：那条路让 `/btw` 在通用辅助模型没配时整条不可用，而用户自己的专家明明已经配好端点。与 `/cb-*` 命名空间有意区分：`/btw` 不在 `CLAWBENCH_COMMAND_RE` 的徽章判定内，输入栏也不把它当 ACP 斜杠命令转发（避免被 agent 自带的 `/btw` 遮蔽）
- **用户消息索引导航**：聊天消息列表支持 Ctrl+Up/Down 在用户消息间快速跳转，跳转时自动跨分页加载并高亮目标消息。用户消息索引按钮在输入栏左侧，点击后弹出索引面板，列出所有用户消息的预览和时间戳，方便在长对话中定位
- **浮动滚动按钮**：消息列表根据滚动方向显示上/下浮动按钮，自动隐藏，帮助快速导航长对话。按钮在用户停止滚动后短暂停留再消失，避免频繁闪烁
- **触摸拖拽防抖**：用户触摸消息列表时暂停自动滚动，防止用户阅读历史消息时被 AI 新输出推走。滚动跟随由统一状态机（`scrollState.ts`）判定，**判据是纯距离采样**：只有"用户离底部超过阈值"才算离开（`isUserAwayFromBottom`），且只在真实手势窗口内重采样（touch/wheel/mouse），内容驱动的滚动事件不再触碰闩锁。此前是方向驱动（任何 1px 上移即判"用户往上翻"），而流式期间浏览器的滚动锚定/`scrollTop` 钳制会自然产生 1px 漂移，于是在用户明明贴着底部时闩锁锁上、此后所有跟随都被拒（日志实证 1414 次闩锁中 271 次发生在已在底部时）。每个输入标志自带结束信号（touch→touchend/touchcancel，mouse→document 的 mouseup，wheel→衰减窗口），不再有"只设不释放"的标记；发送时的 force pin 在同一 tick 内执行或拒绝，不再排入永不到来的 `pendingFollow`。**流式期间的非 force 钉底必须在滚轮手势与滚动条拖拽期间一律拒绝**：WebKit 把一个滚轮 notch 做成跨多帧的动画滚动，动画途中写 `scrollTop = scrollHeight` 会**取消这个手势**——视口在手势还没走够"离开底部"阈值前就被拽回底部，闩锁因此永不成立，每个 notch 都回弹，整轮输出期间根本滚不动。两类手势各有结束信号（wheel 250ms 衰减、mouseup）。**内容增长触发的渲染刷新也必须走非 force**：它由内容而非用户动作触发，标成 force 就绕过了这道闸门，等于把「锁定滚动」原样保留下来。`mouseDownActive` 另需 blur / `visibilitychange(hidden)` 释放路径——卡住的标志会永久关闭非 force 钉底
- **滚动保持机制**：滚动位置只在"当前会话内往上翻旧内容"时保留——同会话中途加载旧消息用数组替换锚定（不跳屏），流式新内容到达时不打断阅读位置；项目切换永远滚到底部（Tab 切换靠 v-show 保留 DOM，浏览器原生保留 scrollTop，零代码）。发送消息后停止滚动则无条件拉回底部
- **会话间阅读进度记忆（`utils/chatScrollMemory.ts`）**：切走再切回来能落回原来的阅读位置——切会话会重建消息列表 DOM（`listKey` 含会话 id），浏览器原生 `scrollTop` 随之丢失。契约分三种情形：**停在底部离开的会话不记**（回来就该看最新内容，"我刚才在看直播"）；**往上翻着离开的会话要记**，回来按「像素 + 消息锚点 + 比例」三者恢复，历史尚未加载完时也能落对位置；**只有静止会话才恢复**——正在跑的会话回来仍落底部，因为它的输出才是重点，恢复在半中间会把新内容藏起来。记忆**持久化到 localStorage**（最多保留 100 个会话，超限按最近使用淘汰），因此页面重载 / WebView 重建后仍能恢复（issue #877：Android 切后台回来重载页面，原先内存里的记录会丢、读者被甩回最新消息）；存储不可用（配额满、隐私模式）时退回内存 Map。离开后会话又来了新消息（尾部消息 id 变了）则不恢复旧位置，直接落底部（issue #870）。项目切换不受影响，仍回底部
- **按项目恢复上次会话**：每个项目独立记住最近打开的会话（localStorage，key 含项目根路径），进入项目时自动恢复上次会话，失效（会话被删除/归档）时自动回退默认逻辑（新建或打开最近会话）。多项目并行工作时，切换项目不必手动找回上次看到哪
- **输入草稿与会话快照**：切换会话时，未发送的输入文本（按会话草稿缓存）、已选附件和引用提问会被快照保存（`useChatContext` 的 `snapshotAttachments`/`restoreAttachments`），切回时自动恢复；消息发送或附件清理后丢弃对应快照，避免发送后残留脏数据
- **"全部加载"提示**：加载完所有历史消息后短暂显示"全部加载"提示，让用户明确知道已无更多历史内容，避免反复上拉触发加载
- **输入栏功能按钮**：聊天输入栏集成多个功能按钮——消息索引、ACP 同步、会话搜索、创建会话（点 `+` 总是打开 Agent 选择器，由用户明确选择后端而非一键创建）、归档（带确认对话框）、自动朗读（输入栏的喇叭按钮，本轮临时状态）、上下文用量弹窗。按钮按使用频率排列，避免输入栏过于拥挤
- **推荐回复横幅**：AI 回复完成后在输入栏上方展示推荐横幅，可展开/折叠。横幅不遮挡输入区域，折叠后仅显示一行摘要
- **快捷发送菜单**：空输入时点击发送按钮弹出快捷菜单，选择预设 prompt 一键发送。与已有快捷发送功能互补，提供更轻量的入口
- **ACP 斜杠命令自动补全**：ACP 后端的斜杠命令在输入栏自动补全，用户输入 `/` 时弹出匹配的命令列表，减少记忆负担
- **上下文用量弹窗**：显示 token 使用详情（输入/输出/缓存）与**最近一轮的输出速率**，帮助用户了解当前会话的上下文消耗情况，决定是否需要压缩或新建会话。速率的分母是服务端实测的「模型真正在吐字的时长」——工具执行与等待不算，所以长任务里的数字仍反映模型本身快慢；后端没流式输出（一次吐完整段）或回复过短时**不显示该行**，绝不拿整轮耗时凑一个偏低或虚高的数。流式过程中 ACP usage 采用「最新完整快照」语义——CodeBuddy 一轮内推送多个 usage_update 通知、各带一部分扩展字段，带 token 计数的完整快照整体替换、纯 cost 裸通知永不覆盖，保证面板收到部分通知时不闪回最简视图、token 行始终内部自洽（累计型 counter 不被逐字段拼接），使下游用量统计 SUM 聚合有意义
- **ACP _meta 扩展元信息展示**：ACP Agent 通过 `_meta` 字段携带异构的 token/成本/追踪信息（CodeBuddy 的 OpenAI 风格 usage + cache split + credit、Claude/Codex 的 `_meta.quota` 分项、OpenCode 走标准 usage_update），后端按 agent 适配器解析并归一化，持久化到 `chat_metadata` 扩展列（缓存读/写 token、thought token、cache 分类、credit、request/trace ID、模型名、stop reason 等）。前端上下文面板、Token 明细与消息详情弹窗集中展示——缓存命中行与缓存读同值但标签区分，另展示缓存命中率（hit/(hit+miss)）。让用户理解每次 AI 回复的真实模型、用量分项与成本，而不只是一个大致的 token 数。这些逐条用量行同时是[数据统计面板](../features/usage-stats.md)的数据源——按项目对 `chat_metadata` 做维度聚合
- **消息回溯（Rewind）**：助手消息行内按钮（`POST /api/ai/session/rewind`）把会话历史**原址截断**到锚点 assistant 消息——事务删除其后全部 `chat_history` 及子表行（raw/tool_calls/thinking/summaries/recommendations），并清理对应 RAG 索引分块（RAG purge 在写锁释放后进行，避免自死锁）；**同一事务里删除锚点及之后消息中所有 card 块的结算行**（`card_settlements`），否则提问卡残留结算、永远显示已提交且再点返回 409；前端在 `rewound` 时按会话清掉 `cardLiveState` 的实时覆盖，卡片重新可点；`chat_metadata` 用量台账**刻意保留**——被回溯的轮次真实消耗过 token/成本，删掉会少计用量，而重发会生成新 message id 故不会双计；随后取消运行中的流、清空外部会话映射并回收 agent 连接，重启为全新 AI 会话——下次发送靠 fork-context 注入把保留的历史喂给新会话。被删除的最近一条用户消息文本仍回传给前端（`restoredText`），但**不再预填输入框**——回溯只做截断与重启，输入框保持原样，用户自己写下一句再发。锚点须为非流式 assistant 消息且有后续消息（无可回溯内容时返回错误、前端禁用最后一条按钮）。与「会话重置」不同：重置保留历史只回收卡死进程，Rewind 物理删除历史——解决"AI 从某处走偏，想删掉其后垃圾重来但保留此前上下文"的需求。**回溯后执行计划面板必须清空**：计划进度只缓存在 ACP 连接对象上，回溯销毁连接后已无从还原，若不显式清空，前端会一直显示上一轮的计划步骤
- **内置专家的上下文占用与压缩触发**：面板上的占用率和自动压缩的门槛用**同一个数**——优先取模型上一轮返回的真实 prompt token 数（各家协议口径在 `agentcore/llm` 里统一成「整个 prompt」），之后新增的消息按估算加上去；跨轮次的基准读上一轮落盘的 `context_state.usage.used`。以前两处各自按字符估算，工具输出多的会话估算只有真实值的一半左右，面板显示 45%、网关却已经拒了「prompt is too long」，压缩门槛永远到不了线。每轮模型返回后就往 `usage_update` 帧和盘上写一次占用（不再等轮末收尾帧——被打断或被拒的那轮收尾帧根本不会发，上一轮的真实值就丢了）。**被网关以「太长」拒绝时自动压缩重试一次**：报错措辞按各服务商的规则表识别（限流类不算），这一次按对话体积取固定比例折叠，不依赖可能已经不准的窗口数；重试后仍被拒就直接报错，不无限重试
- **Compact 按钮与手动 `/compact`**：ACP 专家在上下文使用率 ≥ 75% 时显示 Compact 按钮，一键发送 `/compact` 命令；**内置专家也能压**——用量面板的「压缩上下文」按钮对它同样显示，输入 `/` 的提示菜单里也给出 `/compact`。内置专家收到 `/compact`（`ai.ChatRequest.ForceCompact`）时绕过「占窗口 75%」的门槛，在本轮第一次模型调用前强制压一次；这一轮是**命令不是提问**，压完直接收尾、不再调模型（否则模型会把字面文本 `/compact` 当成任务开干）。压不动时（没有可折的旧轮、或窗口未知）也会发一条「当前对话还不需要压缩」的助手回复，不留空消息（空消息会触发「AI 返回无内容」告警与自动续接）。压缩提示走助手正文（不再挂系统行），并随所在界面的语言本地化
- **模式长按切换自动审批**：长按模式芯片切换自动审批，无需每次工具调用都手动确认。适合信任 AI 操作的进阶用户
- **会话重置**：AI 错误/警告横幅上的"重置会话"按钮（`POST /api/ai/session/reset`）解决 ACP 会话卡死——当一轮交互以"工具已批准但从未执行"的悬挂状态结束时，后续 prompt 会毫秒级空响应。重置**刻意保留外部会话 ID 映射**，只回收卡死的 agent 进程，下一次 prompt 通过 ResumeSession 重新附着同一 agent 会话，对话上下文与聊天历史完整保留；前端确认后自动重发最后一条用户消息
- **应用内完成通知**：会话/任务/仓库事件发生时，若聊天界面不在前台（用户在看其他 Tab 或当前会话不是目标会话），滑入一张**纯通知**卡片——头部区（agent 图标 + 主类别徽章 + 事件类型纯文字标题 + 关闭）+ 正文区（标题段 + 最多 4 行纯文本摘要）；跨项目时整卡换色并在底部显示加粗项目名 + 路径的区隔带（不再带单独的「外部」徽章——整卡换色已足够）。只有两个操作：点击整卡跳转（会话/任务执行详情/议题与合并页签）并顺带标记已读（会话 `POST /api/ai/chat/read`、任务 `PUT /api/tasks/{id}`、forge `POST /api/forge/read`，均 fire-and-forget），以及关闭按钮。5 秒自动关闭（鼠标悬停暂停倒计时）；定位层 `pointer-events: none` 不拦截页面点击，也不支持点空白处关闭。事件覆盖与系统通知完全对齐（会话 completed/cancelled/card_pending、任务 running/completed/failed/cancelled、forge 六种）。桌面端右下角滑入、移动端顶部滑下。多个事件排队依次展示，队列上限 3 条、同仓库 forge 事件合并为「N 条新变化」。取代了早期的可展开预览卡片与会话结束 Toast 气泡。详见[应用内完成通知](../features/completion-popup.md)
- **未读自动清除**：未读徽标只为"用户没在看"的会话保留。`GET /api/ai/chat` 与标记已读解耦后（否则后台自动刷新会清掉用户没看的未读），判定统一收敛到 `composables/sessionReadGate.ts` 一条规则：**聊天面板在屏幕上 ∧ App 在前台 ∧ 不是重连回放的事件**。收编六条推断型路径——完成、取消、前台恢复、WS 重连、回合边界、切项目/冷启动落点；此前它们各自只查其中一部分（多数只看前台，`switchSession` 那条只看用户意图），于是「停在文件管理器时切后台再回来」「宽屏折叠聊天列」都会清掉用户没看过的角标。**可见性由 App.vue 注册**（`registerChatPanelVisibility`，需要窄屏 `activeTab` 与折叠态，gate 本身保持叶子模块），**未注册时 fail-open**——gate 只可能收紧既有行为，未注册的宿主必须保留原来的 read 而不是静默丢掉。`switchSession` 刻意不走 gate：用户明确点开某会话是比"面板碰巧可见"更强的信号。**反向配套必须有**：gate 回答的是"事件发生那一刻面板可见吗"，答案为否时角标会留着；用户随后自己把面板露出来（切到 chat 页签 / 展开折叠列 / 在会话列表点当前行）都没有任何路径会补标，所以 App.vue 还监听「可见 ∧ 当前会话」的复合键补一次 read，否则角标会卡在用户正盯着的那条回复上。顺序同样是语义：`await` read 落定再刷列表，否则列表带着旧 unread 计数回来把刚清掉的角标重新点亮。**「落在一个会话上」这条路径单独收敛在 `utils/landedSessionRead.ts`**：切项目（`hotSwitchProject` 的 Phase 6 直接把身份解析成目标会话）与冷启动都**不经过 `switchSession`**，所以它们各自都不会发出 read——这是把「取消息」与「标已读」解耦后唯一漏掉的入口。它带两道门：有 pending 会话时不标（跨项目跳转由 Phase 7 带 `project_path` 自己标，这里再发一次只会 403），面板不可见时不标（落点可能是文件管理器或折叠的聊天列，那时角标说的是真话）。前台恢复走 `useAppForeground` 的 `onAppResume` 信号（Android 由 `onResume` 注入的 `window.__clawbenchAppResume` 驱动，其余平台由 Page Visibility API 驱动），它**不依赖状态跳变**——WebView 冻结时 `onPause` 的 JS 调用会丢，状态不跳变就永远不重同步。恢复同时触发一次权威 `loadHistory`（force=true），并在 5s 内跳过随之而来的轻量 WS 重连重同步（避免同一次恢复发两次并发请求）
- **错误码透传与展示**：智能体运行框架返回的错误携带结构化错误码（`error_code`/`http_status`/`error_source`），从 StreamEvent 透传到前端 warning/error 卡片——错误码后缀（`[code xxx]`/`[HTTP xxx]`）+ 来源 chip（agent/clawbench/network）标注错误出处。ACP 后端把上游错误归类为 refusal 时（如钉住过期模型），系统识别 `stopReason=refusal` 发出 ReasonRefused 警告事件而非误判为"无内容返回"，refused 加入可重置会话的原因集合。用户能一眼判断"是 Agent 的问题还是平台/网络的问题"，而不是面对一条笼统的失败提示。**错误码之外的 Agent 自述原因（`error_detail`）同样透出**：CodeBuddy 把所有未归类的内部失败都报成占位码 `-32603`（JSON-RPC Internal error，`classifyErrorAsRequestError` 的兜底分支），真实原因藏在 `PromptResponse._meta["codebuddy.ai/errorMessage"]` 的 JSON 串里（形如 `{"code":-32603,"message":"Internal error","data":{"details":"Bad substitution: o.gaps.join"}}`）。后端在 refusal 分支提取 `data.details`（缺失时回退 `message`，但跳过 "Internal error" 这类占位文本；非 JSON 的裸字符串直接采用），rune 截断后经 `StreamEvent.ErrorDetail` → `ContentBlock`/`SummaryWarning.ErrorDetail` → WS `error_detail` 一路透传，前端渲染为「AI 请求被拒绝: Bad substitution: o.gaps.join [code -32603]」。没有这一步，用户看到的只是一个不解释任何东西的 -32603
- **Mermaid SVG 灯箱导航**：Mermaid 渲染后的 SVG 图表加入图片灯箱导航序列，与 `<img>` 按文档顺序排列，支持 prev/next 切换浏览所有视觉媒体
- **媒体路径解析（含项目外绝对路径）**：渲染 Markdown 里的图片/音频/视频时，`resolveMediaSrc` 按 src 形态分流——远程 URL / `//` / `data:` / 已由本站端点服务的 URL 原样放行；**绝对路径**是真实文件路径（AI 写 `![](/tmp/chart.png)`），项目内保留稳定的项目相对 URL，项目外则改写为 `/api/fs/raw/?target=<绝对路径>`（缩略图走 `/api/fs/thumb?target=<绝对路径>`）。曾经**所有**以 `/` 开头的 src 都被当成"外部 URL"原样放行，于是浏览器把它当站点根路径请求而 404——外部图片根本不显示。图片与音视频共用这一个解析器，文件预览管线（`createFixLocalImagePaths`）同样处理。项目外图片**不注入 `data-attach-src`**：附加流程只认项目相对路径，挂上会给出一个解析不了的拖拽/附加入口

### 设计要点

- **排队消息持久化到独立表**：排队消息在入队时写入 `queued_messages`（不落 `chat_history`），由 drain loop 原子出队——写锁事务下 `DELETE` 队列行 + `INSERT` 历史行。相比"入队即写 `chat_history`（`queued=1` 标记）"的旧形态，独立表让历史行的 DB id 顺序恒等于对话顺序，前端不再需要回复锚定机制（`parentQueueId` 解父链、`anchorRepliesToQuestions` 等已整体删除，前端净减数百行）。取消/回溯是对队列行的真 `DELETE`；注入被拒时 `RequeueMaterialized` 在同一事务内原子回插。drain 循环与前端不会出现"消息已发但队列不知情"的分歧。**排队消息可就地改正文**（`PATCH /api/ai/queue`，`service.UpdateQueuedMessageContent`）：只写 `content`，`id`（即队列顺序）与附件不变，因此排队十几分钟的消息改完仍在原位；成功后广播 `queue_added`（客户端按 `queueId` upsert，多设备收敛）；行已被 drain 取走时返回 **409 `QueueAlreadyDrained`**，绝不能用 200 表示"已保存"——那条消息已经以旧正文发出。附件刻意不可编辑（改写 `files` 需要与入队路径相同的身份去重与路径校验，且 UI 不提供该入口），换附件仍走取消重发。**没有采用"撤回输入框再重发"**：那会把消息排到队尾，让用户重付等待成本
- **定时消息只存"等待中"，不占用队列**：排队表里只该有"马上要发"的条目，因为出队落库的瞬间会分配历史行 id，而 id 顺序必须等于对话顺序。一条等六小时的消息若留在队列里，出队时会拿到比期间所有对话都晚的 id。所以定时消息放在自己的表里等 `send_at`，到点才调用普通发送入口，必要时再以零等待的身份进队列。另外两条取舍：**停机超过六小时不补发**（用户选特定时刻的常见理由是谷时价格，在峰时把攒下的一批一齐放出等于白省），**过期、会话归档/删除都记失败**并在条目上标原因，而不是静默消失
- **Agent 解析必须在所有建后端入口收敛**：`ResolveAgentID(sessionID, requested)` 是唯一解析点，优先级为**显式指定 > 会话持久化的 agent_id > 默认 Agent**。排队/drain 回合不带显式 agent，必须回落到会话自身的 agent——否则传空 ID 会让 `NewBackendForAgentWithTransport` 整个跳过 ACP 分支，纯 ACP 后端（如 Antigravity，无 CLI factory）直接以"unsupported backend type"失败。此前各调用点各写一份，只修了 queue 路径，其余入口仍在传空 ID
- **归档保留 RAG 可搜索性**：归档的会话和消息标记 `archived=1` 而非物理删除，RAG 索引仍可检索到。会话检索里归档会话有「查看」与「恢复会话」两个按钮：**查看**直接进聊天面板的只读壳（`GET /api/ai/chat?include_archived=1`，不恢复、不占会话名额），**恢复**才把它变回普通会话——历史知识不应因用户整理而丢失。只读壳的细节见[会话生命周期](session-lifecycle.md)的归档条目
- **单 WS 通道统一推送**：聊天内容（`content/thinking/tool_use` 等 `ChatStreamData` 子事件）和系统事件（`session_update`/`task_update`/`card_pending`）共用 `/api/ai/events/ws`，由 `StreamHub`（`internal/ws/stream_hub.go`）做会话级扇出。同一 session 可被多客户端同时订阅；客户端通过 `subscribe` 消息加入，`unsubscribe` 退出
- **前端 Block 合并**：连续的 text/thinking 事件在 `AccumulateBlock` 中向后搜索同类型块进行合并，tool_use 作为自然边界——减少 DOM 更新频率，提升渲染性能。ACP 子代理完整重放产生的重复文本块通过前缀匹配去重，避免子代理回放时在 UI 中出现重复内容。父工具调用 id 是合并的硬边界：子 thinking 不并入父、连续 thinking 合并不跨父——否则子专家的思考会被缝进父的思考块，分组信息丢失。**向后扫描遇到外来 parent 的块要"跳过"而不是"放弃"**：并发子专家 A/B 的 delta 会交错到达，若 A 的下一个 delta 撞到 B 的块就另起一块，一段连续推理会被切成 N 段、每段之间夹着 B 的工具调用（全库实测 16 万次拆分，按 parent 归并后 thinking 块减少约 82%）。前后端是同源镜像（Go `accumulate.go` / TS `chatStreamUtils.ts`），必须同改
- **DB 快照与 live 增量合并必须保序**：流式期间重开/恢复会话时，`rebuildFromDb` 会把 DB 快照与 live 占位符交给 `mergeOrderedBlocks` 合并。**以 live 顺序为骨架**（live 块永不搬动），DB 独有块按 DB 序号锚点 `splice` 插入、无处可锚的追加末尾——不能"按类型分组塞进第一格"或"整体前插到头部"，那会让文本成堆、工具跑到会话上方，失去真实的"说话→调工具→说话"穿插顺序。此外还有一类"DB 是 live 超集"的形状（后台期间跑完，DB 含 live 没有的尾部）必须让 DB 胜出，否则权威内容被静默丢弃、回复截断；
- **子专家归属用精确键而非窗口推断**：Agent 在 `_meta` 上主动标记父工具调用 id，是协议层给的可信归属信号；若靠"某段内容出现在某工具调用之后"推断，长回合中并行子专家的内容会互相错配。因此后端只在标记存在时分组，缺失时回退扁平渲染——宁可少分组，不可错分组
- **提问卡按"可撤销的选择"设计**：结构化提问把 AI 的澄清意图变成可点选的选项，降低移动端打字成本；单选模式下允许再次点击取消选中，是因为误触后若只能改选其他项，会把错误的标签拼进发送内容——允许回到未作答态并同步禁用提交按钮，是"宁可让用户重新选，也不发出错误答案"的取舍。用户提交的选择以一条普通用户消息发回，不引入新的消息类型，复用既有的排队/持久化链路

- **入口是 `runTurn`，`SessionExecutor` 是它内部的执行体**：两者不是竞争关系，而是分层——`runTurn` 是各调用方（HTTP 直发 / 队列与推送 drain / 群聊成员回合 / 语音与自检回合）共用的**编排入口**（定时任务不在其中：调度器走两阶段 `runTurnStart` + settle/abandon，不进 `runTurn`），负责建占位符、广播 `stream_start`、触发 `OnStarted` 与 Finalize；`SessionExecutor` 由 `runTurn` 用 `NewSessionExecutor(ctx, RunConfig)` 构造，持有该回合的运行时状态（块累加、工具调用与 thinking 的批量落库、steer 分裂、增量持久化），由 `runTurn` 调用 `RunWithChannel` 驱动、`Finalize` 收尾。差异化行为仍通过 `RunConfig.Mode` 控制（ModeInteractive / ModeScheduled）。因此看到"共用 `SessionExecutor`"时不要把它当成入口——各调用方共用的是 `runTurn`，`SessionExecutor` 是每个回合一个实例的内部执行体
- **分叉上下文按优先级挑选，而非尾部窗口**：`buildForkContext` 从原始消息读取（`GetMessagesBySessionIDRaw`），在字符预算内**先选用户消息、再让助手消息填充剩余额度**：用户消息从最新往回逐条保留，放不下时截断而非丢弃（一条残缺的指令仍然约束模型，缺失的则不然），且每条按剩余份额均分上限，避免单条超长消息吃掉预算、把所有更早的指令挤出；助手条目随后填充剩余空间，放不下时直接跳过（它们的正文是工具载荷，截取片段很少有用）。实测用户消息平均约 51 字符而助手条目平均约 12 KB，因此"保留全部用户消息"几乎不占预算。角色比较必须大小写不敏感——Web 路径使用大写显示角色，直接比对小写常量会把该路径上所有条目都判成助手，正好把这条优先级反转
- **`/btw` 走独立表而不写对话历史**：旁路问答的答案存 `btw_questions`（按 `session_id` + `anchor_message_id` 定位，用于在聊天区放锚点），不写 `chat_history`/`chat_sessions`——它回答的是"顺便问一句"，不该成为会话的一部分、也不该被后续 agent 看到。回答由内置专家基于分叉压缩上下文一次性生成（无工具、跑完即弃），不占用会话运行态，因此**在 agent 忙时仍可用**，这正是它存在的理由。模型失败仍落库（带 `error`）并返回 200，是为了让用户真的问过的那个问题在列表里留下可见的锚点——把失败伪装成"没问过"会让用户以为消息丢了
- **取消耗时被度量**：从点击取消到终态事件到达的间隔由模块级时间戳记录（而非 composable 内的 ref）——终态可能由两条独立路径抵达（聊天流的 terminal 事件与 `session_update` 兜底），点击发生在前者而后者可能赢得竞态，共享时间戳保证无论哪条先到都只上报一次。会话执行的 Finalize 阶段同样分阶段计时，仅慢路径输出
- **触摸防抖避免阅读干扰**：用户在阅读历史消息时，自动滚动应暂停，等用户停止触摸后恢复。这是移动端场景的关键体验——AI 持续输出时用户常需要回看上方内容，自动滚动会打断阅读。防抖机制通过检测触摸事件暂停自动滚动，在触摸结束后延迟恢复，平衡了"实时追踪新输出"和"自由回看历史"两个需求
- **没人替它注册路由的轮次，必须由宿主补一条，而不是让 agent 重发**：后台续轮的内容帧与用户轮完全同构，差别只在「谁发起」。若把它当成异常帧丢掉，agent 已经认为汇报完成了，没有任何重试机制能补回这段输出——用户等到的就是静默。因此承接点选在**公告帧**（内容帧之前），而不是事后从工具卡片推断；承接之后一切按普通回合走，不为它另写一套持久化。反过来说，只认 `background_drain` 这一种 reason：未来的新 reason 需要自己的策略，静默套用会得到一个语义不明的回合
- **自动续接的判定与消息构造只有一份实现**：`internal/service/auto_continue.go` 同时持有分类器（`classifyTurnAbnormality`）与续接消息构造。它存在的原因与 `run_turn.go` 统一三条入口相同——这个决策要在两个**无法共用调用方**的地方做：交互式 drain 循环（`handler/chat.go` 与 `session_command.go` 最终都进 `RunDrainLoop`）和 scheduler 的 `executeTask`。三份"是否异常、是否该重试"的副本必然会像当年三份 turn 实现那样漂移，因此两个调用方只各自提供 turn runner。**取消原因排在最前且无条件优先**：用户按了停止、或"打断并重发"改写了回合方向，绝不能被自动续接覆盖，这是本功能最硬的约束。分类器把"干净结束"与"不可重试的失败"折叠成同一个返回值（空），因为对重试循环而言它们是同一个决策。循环守卫有四条——会话仍在运行、用户无排队消息、每用户轮次独立预算、hook panic 兜底
- **无人值守与自动续接是同构的两条钩子，共用 drain 循环而不各自成环**：`internal/service/cruise.go` 的 `NewCruiseRunner` 与 `auto_continue.go` 的 `NewAutoContinueRunner` 形状对称（都返回一个 `(attempt, prev) → (next, ok)` 钩子，都靠 `DrainConfig` 注入），存在理由也相同——单聊无人值守与群聊无人值守的差异只是「交回用户点」有几个，判定逻辑若各写一份必然漂移。二者在循环里**互斥且有序**（先续接后无人值守），因为一个管异常恢复、一个管正常续跑，`AbnormalReason` 恰好把两种情况分开，不需要额外优先级字段。**预算按用户轮次而非会话**：`cruiseRounds` 与 `autoContinueAttempts` 都在 dequeue 真实用户消息时归零——否则「用户中途追问一次」会把上一个任务的无人值守预算一并吃掉，长会话里无人值守越用越早失效
- **无人值守 addendum 拼进 Prompt 而非 SystemPrompt**：`BuildChatRequest` 在无人值守开启时把 addendum **前置**到 `ChatRequest.Prompt` 开头。理由是 CLI resume 时 `SystemPrompt` 未必重新发送（`ShouldInjectSystemPrompt` 在 resume + interval=0 时返回 false），而 `Prompt` 每次都发；`Prompt` 又是**瞬态字段**（持久化的是 `req.Message`），故拼进去不会污染用户气泡或历史。群聊成员提示词正因同一原因拼进 prompt。斜杠命令（`/` 开头）除外——ACP agent 靠前导 `/` 识别命令，前置任何文字都会让它把命令当普通消息路由给 LLM，命令静默失效；无人值守是会话级的，addendum 会在下一个普通轮次补上
- **用户身份（称谓 + 自述）注入有两个落点，但每回合只有一份**：`user.nickname` / `user.profile` 由 `service.AppendUserIdentitySection` 拼进**系统提示词**，单聊、群聊成员回合与定时任务（`scheduler.go` 绕过 `BuildChatRequest`）都走这里。但 resume 回合不重发系统提示词，所以 `service.EnsureUserIdentityInPrompt` 在这些回合把它改拼进 `Prompt`（同样跳过 `/` 开头的斜杠命令，理由同上）。两条路径互斥：`ShouldInjectSystemPrompt()` 为真时只进系统提示词，为假时才进 prompt，且函数幂等。**群聊成员回合会在 `BuildChatRequest` 之后由 `applyMemberResumeOverrides` 改写 `Resume`**，因此该函数末尾必须再调一次——否则成员被 resume 后系统提示词不重发、prompt 里也没有，身份就丢了。身份值按请求实时读 `model.UserNickname` / `model.UserProfile`，改完下一回合即生效
