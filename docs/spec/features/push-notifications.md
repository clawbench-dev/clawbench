# 推送通知

推送通知让用户在手机息屏时也能收到 AI 执行完成、任务更新、权限审批等提醒。系统使用 WebSocket 作为实时通道，在线时通过 WebSocket 接收实时事件，离线时缓冲事件等待重连回放。Android 后台服务管理 SSH 端口映射的生命周期，确保推送通道始终可用。企业推送（钉钉/飞书）适用于无法直接访问 Web 界面但 IM 始终在线的场景。

## 流程图

### 推送策略

```mermaid
flowchart TD
    A[系统事件] --> B{WS 是否连接?}
    B -->|是| C[WS 推送]
    B -->|否| D[缓冲事件，等待重连回放]

    C --> H[前端实时更新]
```

### WebSocket 事件生命周期

```mermaid
sequenceDiagram
    participant Android
    participant 前端
    participant ws.Manager

    Android->>Android: 启动 App
    Note over Android: App 进入后台
    Android->>Android: 保持 WS 连接
    Note over ws.Manager: 检测 WS 断开
    ws.Manager->>ws.Manager: 缓冲事件，等待重连
```

## 功能与设计要点

### 功能清单

- **WebSocket 实时事件**：在线时通过 WebSocket 接收实时事件（session_update、task_update、forge_event 等），延迟更低、信息更丰富
- **通知音效开关**：`notificationSound` 本地设置（默认开启）控制 `playNotificationSound()` 是否播放——关闭后 Web Audio API 不再初始化，防止打断蓝牙耳机的音乐播放
- **应用内通知开关**：`inAppNotification` 本地设置（默认开启）控制应用内完成通知是否弹出。关闭后 `App.vue` 的 `handleCompletionEvent` 在入队前早返回，只拦新事件——已在屏幕上的卡片保留至自动关闭。该开关只管卡片，提示音与系统/IM 推送各有独立开关，互不影响
- **应用内完成通知**：会话/任务/仓库事件到达时，若用户未在查看该会话，滑入一张纯通知卡片——头部区（agent 图标 + 主类别徽章 + 事件类型标题[纯文字 14px 语义色] + 关闭）+ 正文区（标题段 + 最多 4 行纯文本摘要）；跨项目时整卡换色并在底部显示加粗项目名 + 路径的区隔带（不再带单独的「外部」徽章），只有"点击整卡跳转（顺带标记已读）"与"关闭"两个操作，5 秒自动关闭（鼠标悬停时暂停倒计时）。事件覆盖与系统通知**完全对齐**（会话 3 种状态 + 任务 4 种状态 + forge 六种），唯一不对齐的是焦点条件（系统通知要求失焦，卡片只要求"用户没在看该会话"）。桌面端右下角滑入、移动端顶部滑下；定位层 `pointer-events: none` 不拦截页面点击，也不再支持点空白处关闭。队列上限 3 条，同仓库的 forge 事件合并为「N 条新变化」。详见 `docs/spec/features/completion-popup.md`
- **桌面端通知开关**：`desktopNotification` 本地设置（默认开启，旧键 `browserNotification` 自动迁移）控制 `showBrowserNotification()` 是否投递系统通知。命名用「桌面端」而非「浏览器」：Electron 宿主下走主进程原生通知，根本不是浏览器通知，而那也是本开关最有价值的场景。**与 `push_mode` 完全解耦**——`push_mode` 选的是手机/IM 通道（原生推送 / 钉钉 / 飞书 / 关闭），而本开关只管「这台桌面要不要弹系统通知」。二者解耦的原因：把系统通知挂在 `push_mode === 'native'` 上时，任何选了钉钉/飞书的用户会连带失去桌面端提醒，而那个开关对他们不可达。开关在 `showBrowserNotification()` 内部统一判定，因此会话、任务、forge 三类生产者自动遵守
- **设置页小节划分**：推送通知页按使用场景分四节——「应用内通知」（完成卡片 + 提示音，均本地即时生效）、「桌面端通知」（系统通知开关，本地即时生效，**浏览器与 App 模式都渲染**）、「桌面与系统」（悬浮状态窗 + 灵动岛，app-only，浏览器模式下整卡隐藏；**悬浮状态窗两端都实现**——手机画桌面气泡、桌面壳画置顶胶囊 + 托盘图标，因此它是 `appOnly` 而非 `androidOnly`；灵动岛只有 Android 有，是 `androidOnly`）、「移动端通知」（推送模式面板，服务端设置，改完点保存）
- **桌面壳系统通知**：Electron 宿主下 `showBrowserNotification()` 优先走 `native.nativeNotify(title, body, nav)`（`useNotification.ts`），由主进程 `desktop/src/main/notification.ts` 弹原生 OS 通知。这条路径**不依赖页面 JS 存活**，因此窗口最小化/隐藏时仍能弹出——这正是桌面壳相对浏览器标签页的核心价值（浏览器会节流/冻结后台标签的事件循环，页面内 `new Notification()` 不会触发）。点击通知经 `clawbench-open-session` / `clawbench-open-task` / `clawbench-open-forge` 派发到渲染进程（forge 通知只带 `projectPath`，没有 sessionId/taskId，因此需要独立的判别位与通道，否则点击会被静默丢弃）；主进程收到点击时先 `restore()`/`show()` 再 `focus()`——对最小化窗口 `focus()` 是 no-op。**三个容易漏的缺口**：①**任务通知也必须带 `nav`**——它原先只给 `onClick`，而 Electron 主进程从不执行 `onClick`（它收到的是 `nav` 载荷），点击只把窗口提到前面、然后什么都不发生；带 `{ taskId }` 才能落到该任务详情。②**无窗口时导航不能直接丢弃**——macOS 关掉最后一个窗口不退出进程（`window-all-closed` 在 darwin 上不 quit），通知却能活下来；`sendNavToRenderer` 若第一行 `if (!w) return`，连 `pendingNavigation` 的暂存都在它后面，正确顺序是先暂存再 `createMainWindow()`，渲染器挂载后经 `getPendingNavigation()` 取回。③**会话深链要定位到消息而非会话底部**——预览是跳过无文本消息往前找的，"最新一条 assistant"不一定是通知描述的那条；后端在返回预览时一并返回 `chat_history.id`，经 `nav.messageId` 交给前端复用引用跳转的滚动与高亮。冷启动时通知先于页面加载到达，导航载荷暂存在 `pendingNavigation`，由前端显式 `rendererReady()` 握手后取走再跳转——不能以 `isLoading()` 判断就绪，页面 `did-finish-load` 远早于 App 注册监听器。**前提是 WS 连接不能断**：桌面壳被前端识别为独立环境（`isDesktopApp`），不套用 Android"隐藏即断开 WS"的省电分支，否则最小化瞬间事件源就没了
  - **窗口可见时抑制**：主进程在弹通知前先查窗口状态——**只要窗口可见且未最小化就直接跳过**。用户开着 ClawBench，系统通知只会重复应用内完成卡片已经展示的内容。判定**刻意不看焦点**：窗口开在副屏或被别的应用盖住时，用户仍是"开着这个应用"，弹通知反而打扰他正在做的事；按焦点判定还会让行为变得难以预期（随手点一下别的窗口就开始收到通知）。判定必须在主进程做：渲染层的 `document.hasFocus()` 在一个最小化或隐藏的窗口里仍可能为真，只有主进程拿得到真实的窗口状态。最小化/隐藏/窗口已销毁一律**不抑制**（那正是通知有价值的时刻）
- **事件缓冲与回放**：WebSocket 断线期间的事件缓冲在服务端，重连后自动回放。确保不丢失关键通知
- **订阅中途的客户端要补齐整个问题气泡**：浏览器若没订阅到目标会话，用户消息与 `stream_start` 都会被丢弃（`reason=no_subscribers`）；等它重新订阅上来，只补发助手侧 `stream_start` 是不够的——页面会「只有助手回复、没有用户提问」，直到整页刷新重载历史才恢复。补发必须先按 `streaming` 行的 `queue_id` 反查用户行并补发 `user_message`，再补发 `stream_start`：顺序不可颠倒，因为 `stream_start` 靠 `queue_id` 找问题气泡，问题不在数组里时回复会排到自己问题之上或干脆没有用户气泡。配套两处：写前日志不能因"无订阅者"就提前返回（`StreamHub.Emit` 是 `pending_events` 唯一的落库点，事件既未投递也未持久化就是永久丢失）；存储闸门也不能问"是否存在断开的客户端"——浏览器可能连着 WS 却没有该会话的订阅，此时它确实错过了事件，闸门必须按会话判定（`AllConnectedClientsSubscribe(sessionID)` 为真才跳过）
- **任务完成推送预览**：WebSocket 通知包含任务完成的响应摘要预览文本和 `Done:` 前缀，用户不用打开 App 就能判断任务是否成功
- **权限审批推送**：ACP 后端请求工具调用审批时，WebSocket 通知包含工具名称（如 `execute_command`、`write_file`），用户可以及时审批，避免因未审批而阻塞 AI 执行
- **仓库事件系统通知**：`forge_event`（议题/合并请求/流水线的 opened/closed/merged/reopened/commented/pipeline_done）在页面失焦时弹系统通知，标题形如 `owner/repo · 合并请求 #42 · 已合并`，正文为条目标题，点击切到「议题与合并」页签。与钉钉/飞书推送互不影响：IM 推送受 `forge.notify.*` 服务端开关门控，系统通知受本地 `desktopNotification` 门控
- **新邮件系统通知**：`mail_event`（收件箱里新到且未读的邮件）在页面失焦时弹系统通知，标题 / 正文由服务端在收信时渲染（标题「收到新邮件」或「收到 N 封新邮件」，正文为每封一个 `- 主题` 的 Markdown 列表 + 最新那封的发件人与摘要），点击经 `clawbench-open-mail` 带邮件 id 直达阅读器。与通知中心 `kind=mail` 那一行同源，受服务端 `mail.notify` 门控；所有平台（浏览器 / Electron / Android / HarmonyOS）都按同一事件处理
- **跨项目仓库事件点击切项目**：forge 面板与未读角标都是**项目作用域**的，而 `forge_event` 广播到所有客户端。因此事件携带 `event.project_path`（`ForgeRepoRef.ProjectPath`，非身份字段——`Key()` 忽略它，同一仓库被两个项目绑定仍是一个轮询/防抖单元）；点击时若目标项目不是当前项目，先 `hotSwitchProject` 再切页签，否则会落到当前项目的面板、而那一行并不存在。切换失败则回退到当前项目的面板（不静默失败）
- **排队消息逐条完成都推送**：一条直发 + N 条排队时，drain 循环在「上一轮干净完成且后面还有排队工作」时逐条推送，N 条消息恰好 N 条通知（N-1 条中途 + 1 条终态），不再等整队列排空才收到最后一条。**中途推送绝不能复用带 `terminalPushDone` 守卫的终态路径**——该守卫是「每次 run 只允许推一次」，中途调用会吃掉名额、令最后一条的推送被静默吞掉（正好与目标相反），因此中途走独立的无守卫通知函数，最后一条仍走带守卫的原路径。同理，中途**不得广播终态 `session_update`**：前端把 `completed` 当运行结束并拆流，广播它会掐断后面仍在排队的轮次。门控「干净完成」——被打断或失败的轮次不是"答完了"，不通知
- **提示音按窗口合并**：一次 forge 轮询会循环派发整批事件（`forge_syncer.go` 每仓库 drain 一批），逐条播放会让 ~350ms 的提示音重叠成噪音。`playNotificationSound()` 内置 800ms 合并窗口，窗口内的重复调用直接返回（通知本身仍逐条显示，且已按条目去重）。窗口外的新通知照常发声

### 桌面端系统通知的触发条件

```mermaid
flowchart TD
    A[WS 事件] --> B{replayed 回放?}
    B -->|是| Z[不通知：补历史，非实时完成]
    B -->|否| C{页面可见且聚焦?}
    C -->|是| Z
    C -->|否| D{desktopNotification 本地开关?}
    D -->|关| Z
    D -->|开| E{事件类型}
    E -->|session_update completed/cancelled/permission_pending| F[会话标题 + 摘要/工具名]
    E -->|task_update running/completed/failed/cancelled| G[任务名 + 摘要]
    E -->|forge_event| H[owner/repo · 类型 #号 · 原因 + 条目标题]
    F --> I[提示音 800ms 合并窗口 + 系统通知]
    G --> I
    H --> I
```

### 设计要点

- **推送是 WS 的后备而非替代**：推送通知有延迟、有字数限制、无法交互——在线时始终优先使用 WebSocket
- **系统通知与 IM 推送是两个独立通道**：`desktopNotification`（本地）管桌面端的系统通知；`push_mode`（服务端）管手机原生推送与钉钉/飞书。二者不互为门控，一个用户可能两者都开。`forge_event` 的 WS 广播与未读角标**不受任何通知开关影响**——角标回答「有没有新变化」，开关回答「要不要打扰」
- **回放事件永不通知**：`fetchPendingEvents()` 拉取的和 WS 重连缓冲回放的（`replayed: true`）都是补历史，用户并未亲眼看到事件发生，因此抑制通知与未读自动清除。**聊天流自己的终态也一样**：回放的 `done` / `stream_finalize` 仍要收尾（那是本客户端唯一能拿到的终态帧），但不播提示音、不自动朗读、不弹「AI 已回复」气泡、不清未读。只在页面隐藏时排队（#728）挡不住它——移动端是回到前台才重连，回放帧到达时页面已经可见，于是「打开客户端那一刻响一声」；`useChatStream` 把 `isReplayingEvents` 作为 `onStreamEnd(reason, { replayed })` 交给宿主判断
- **断线缓冲窗口有限（10s）**：WebSocket 断线后只缓冲 10s 内的事件，超过的事件进入离线持久化
- **终态推送去重守卫**：服务端用 `terminalPushDone` 标记（`sync.Map`，按 sessionID）保证同一会话只发送一次终态推送——防止 done/cancel 并发竞态导致"完成"与"取消"双重矛盾通知。终态事件统一由 `markDoneAndSendFinal` 触发，新会话开始时重置标记

## 离线事件持久化

设备关机或网络断开期间，WS 连接丢失，10s 缓冲窗口内的事件也会丢失。为了确保离线期间的关键通知不丢失，系统将终端状态事件持久化到 `pending_events` 表。

### 持久化策略

- **只持久化终端状态事件**：`session_update`（completed/cancelled/permission_pending）、`task_update`（completed/failed/cancelled）
- **全局事件日志**：不按 client_id 分区，所有客户端共享同一个事件日志
- **条件存储**：按**会话**判定——只有当「所有已连接客户端都订阅了该事件所属会话」时才跳过写入（`AllConnectedClientsSubscribe(sessionID)`），避免所有客户端都在看这个会话时的写放大。**不能用「是否存在断开的客户端」判定**：浏览器可能连着 WS、却没有该会话的订阅（重连换连接后重订阅尚未落地），此时事件实时投递被丢，若也不落库就永久丢失——客户端会只显示助手回复、没有用户提问，直到整页刷新重载历史。非会话级事件（如 `task_update`）保持无条件存储
- **Write-ahead**：先存储后广播，确保事件日志无间隙
- **客户端游标**：每个客户端维护 `last_seen_event_id` 游标（前端为会话级内存态，重启后置空；Android 端持久化到设备），收到终态事件时同步推进，重连时用 `after` 参数拉取游标之后的事件。前端只同步 Android 设备游标、不反向读取——避免后台推送重复投递用户在前台已看到的事件
- **已读门控（suppress_notification）**：原生通知通道本身没有"已读"概念，也不理解服务端的重放标记，因此已读消息会被反复弹通知（issue #495）。服务端在 `GetPendingEvents` 按事件**主题**查已读状态，命中则给事件打 `suppress_notification`（字段缺省即通知，老客户端不受影响）。已读判据复用未读角标的语义：会话侧 `last_read_at` 非空且无更晚的 finalized 回复，任务侧查 `task_executions.read_at`；**`permission_pending` 豁免**——它是待处理的审批请求，不是已读回复。事件仍照常返回：客户端必须继续推进游标，否则下次拉取会永远重复返回它（游标推进与是否通知**彻底解耦**）。查询失败非致命，退回「通知」——绝不静默吞掉真完成
- **已读后主动消除原生通知**：`suppress_notification` 只管"新事件要不要弹"，管不到"已经挂在通知栏上的旧通知"——Android/Electron 的事件通知原先只设 `setAutoCancel(true)`，仅在**点击通知本身**时消失。用户手动打开 App 读消息后，旧通知仍留在通知栏，再点会重复派发深链，导致会话/任务重复打开、重复加载（issue #529）。因此已读动作会**广播 WS-only 的 `read` 事件**：`MarkExecutionRead` / `MarkTaskExecutionsRead` 发 `task_update{status:"read"}`（对称于会话侧的 `UpdateLastRead` → `EmitSessionEventWSOnly`），客户端收到后撤销对应通知（Android 走 `EventNotificationIds` 统一 ID 公式 + `cancelEventNotification`；Electron 按 subject 键控保留句柄 + `native:dismiss-notification`）。`read` **刻意不进 `IsNotifiableEvent`**——否则"标记已读"本身会产生一条新通知，形成弹-读-再弹的循环
- **游标推进必须与服务端持久化谓词逐条对齐**：客户端原先的 `advancesCursor` 谓词含 `task_update running`，而服务端 `IsNotifiableEvent` 只存 `completed/failed/cancelled`。游标指向服务端从未持久化的行时，`GetPendingEvents` 返回空列表（不回退全集），离线期间落地的完成事件将**永远无法恢复**。谓词不一致是隐蔽的——两端各自看都对，只有把二者逐条比对才会暴露
- **TTL**：
  - 终端状态事件（completed/cancelled/failed）：24 小时
  - 权限审批事件（permission_pending）：7 天（防止离线期间权限请求被清理导致 agent 死锁）
- **容量上限**：最大 1000 条，超出丢弃最旧的

### 拉取流程

```mermaid
sequenceDiagram
    participant Android/前端
    participant Server

    Android/前端->>Server: WS 重连
    Note over Android/前端: WS 回放缓冲事件
    Android/前端->>Server: GET /api/ai/events/pending?after=evt_xxx
    Server-->>Android/前端: 返回游标之后的未过期事件
    Android/前端->>Android/前端: 逐条处理：去重 + 显示通知 + 播放声音
    Android/前端->>Android/前端: 更新本地 last_seen_event_id
```

### 去重

- **前端**：`processedEventIds` Set（cap 100），WS 回放和 pending fetch 共享同一去重集合
- **Android**：`processedEventIds` LinkedHashSet（cap 100），防止 WS 回放 + pending fetch 产生重复通知

## 统一分发（`internal/push`）

所有 IM 通知都经 `internal/push` 的三个入口选当前渠道：`push.Message`、`push.SessionEvent`、`push.TaskEvent`。`push_mode` 只让一个后端在跑，所以调用方不再各写一遍「试钉钉、再试飞书、再试微信」——这张渠道表只在一处维护。

- 渠道包只负责传输、标题排版和「有客户端连着就不推」的抑制；服务层负责渲染文案。
- 推送成功后删掉对应的 pending event，避免离线 Android 重连时再弹一次（`pushMessageToIM`）。
- `Message(title, body)`：标题+正文由调用方渲染（forge / 用量 / 邮件 / 应用）。正文**不带标题**，标题由渠道自己放：钉钉进卡片正文、飞书进卡片头、微信作首行。
- `SessionEvent` / `TaskEvent`：会话与任务的通知文案随状态变化（回复提示、审批详情、失败原因），由各渠道渲染。

## 钉钉企业推送

当配置 `push_mode: "dingtalk"` 时，系统通过钉钉企业机器人将事件推送到用户钉钉单聊。适用于企业内网部署场景——用户可能无法直接访问 ClawBench Web 界面，但钉钉始终在线。钉钉、飞书与微信推送共享 `internal/push/common/` 包的接口（`PushDB`、`SessionMessenger`、`SubscriberInfo`）和会话命令解析逻辑（`ParseSessionCommand`、`ResolveShortSessionID`），保证三个平台的交互行为一致。

### 架构

- **Stream API 长连接**：`Manager`（`internal/push/dingtalk/manager.go`）通过钉钉 Stream SDK（`open-dingtalk/dingtalk-stream-sdk-go`）建立长轮询连接，注册 ChatBot 回调处理单聊消息
- **Markdown 单聊消息**：`SendMarkdownMessage()`（`internal/push/dingtalk/sender.go`）调用 `/v1.0/robot/oToMessages/batchSend` API，以 `sampleMarkdown` 格式发送单条消息。**终态推送/任务推送/通用消息改走 `sendLongMarkdown()`（`format.go`）**，不再 4000 rune 硬截断丢内容（`truncateForDingTalk` 已退役，仅 `/new` 清单等单条场景保留 rune 预算常量）
- **标题必须同时写进正文**：钉钉的 `msgParam.title` 只用于会话列表预览，卡片本身只渲染 `msgParam.text`。所以正文顶部要自带 `### <标题>`：会话/任务由各自的正文构造器写，其余（forge / 用量 / 邮件 / 应用）由 `PushMessage()` 统一补。服务层传下来的正文**不得**自己再带标题——飞书的卡片头和微信的首行都会再放一次，重复就成了两个标题
- **文案本地化**：推送后端跑在各自 goroutine（IM 回调 / 终态钩子）里，没有 HTTP 请求上下文，故与 `AutoContinue` 一样走 `common.T()` → `i18n.LocalizerForLocale(model.Language)`——语言取前端持久化到服务端的值，默认中文。**此前所有文案硬编码中文**，英文界面用户收到的机器人消息也是中文。缺键回退到键本身（可见而非空白）
- **DB Outbox 可靠投递**：`PushSessionEvent()` / `PushTaskEvent()`（`internal/push/dingtalk/push.go`）遍历 DB 订阅者列表逐个发送。**会话推送的目标是 `sync_session_id`（显式 `@短ID`）∪ `bound_session_id`（`/bind`）∪ `last_session_id`（粘性），加上本回合的单聊发起人**（`GetDingTalkPushSubscribersForSession`）；`/bind` 与粘性目标只寻址、不开启桌面输入镜像，但它们是该回合的发起方，必须收到回复与卡片。没有广播兜底；**WS 在线抑制默认是全局的**：`push_when_client_online` 关闭（默认）时，只要任一网页/桌面客户端连着，所有会话的推送都静默；开启后只放行被显式 `@短ID` 的那个会话，其余会话仍静默。`PushTaskEvent` 等无会话上下文的推送没有可放行的会话，因此在钉钉下两种状态都静默（飞书/微信无 @ 会话概念，开启即完全不静默）。订阅者数据由 `internal/service/dingtalk_subscribers.go` 管理
- **交互式命令**：用户在钉钉单聊中发 `@{短ID} 消息内容` 即可向对应会话发送消息。`handleSessionCommand()`（`internal/push/dingtalk/session_command.go`）解析短 ID、匹配运行中会话、入队消息。`handleSessionList()` 列出最近会话按项目分组。消息正文**保留多行**——解析正则使用 `(?s)` 内联标志使 `.` 匹配换行，否则 `@会话ID` 后的多行消息会被截断为第一行；钉钉与飞书共用 `ParseSessionCommand`，一处修复两边生效
- **粘性会话（无 ID 默认发送）**：不带 `@{短ID}` 的文本、以及文件/图片消息，一律发往该用户**最近一次成功发送过的会话**（`last_session_id`，见下）。首次使用（无记录）回复「发送 /ls 查看会话列表」。`/ls` 是显式列出会话列表的命令，取代了旧的隐式行为（任何无 `@` 前缀的消息都回列表）。用户显式 `@{短ID}` 发送成功后会把粘性目标切换到该会话；**发送失败不切换**，否则用户的下一条无前缀消息会静默进入一个刚拒绝过它的会话
- **收发文件与图片**：用户向机器人发送文件（`msgtype=file`）或图片（`msgtype=picture`）时，机器人下载并以**纯附件消息**（`content=""`、`files=[entry]`）发往目标会话。下载为两步：先用 `downloadCode` 换临时下载链接（`POST /v1.0/robot/messageFiles/download`），再 GET 该链接。落盘到该会话项目的 `.clawbench/uploads/`，与网页上传同目录；大小上限复用 `upload.max_size_mb`（超限回复提示并丢弃，不留半截文件）。回调**立即 ack**，下载在 goroutine 中异步执行——钉钉会重投未及时 ack 的帧，同步下载会造成重复消息
- **富文本（文字 + 图片同发）**：用户在同一条消息里既写文字又贴图时，钉钉投递为 `msgtype=richText`，其内容在 `content.richText` 数组里（`{"text":"..."}` 与 `{"downloadCode":"...","type":"picture"}` 混合），而 **`data.Text.Content` 为空**。因此不能拿 `data.Text.Content` 去路由：那样既丢掉 `@{短ID}` 目标、也丢掉图片，还会把**空消息**发进会话（历史缺陷）。`parseInbound`（`internal/push/dingtalk/stream.go`）统一解析各类型：文本片段按片段边界换行拼接（片段是被格式和图片切开的游程，换行处就是图片所在位置），并校验每个片段的 `type`——只接受空 / `text` / `picture`，出现音频视频等无法建模的片段时**整条消息判为不支持**并回复提示，而不是把半条消息当成完整内容投递。待下载图片以 `downloadCode` 为准并去重，`validDownloadCode` 拒绝超长或含控制字符的码。`extractMedia` 的单附件语义保持不变
- **未知类型不再发空消息**：`audio`/`video`/`unknownMsgType` 等既无文本也无可下载内容时，回复「暂不支持该消息类型」，而不是向会话发送空字符串
- **表情回执**：消息成功入队后调 `POST /v1.0/robot/emotion/reply` 在用户原消息上贴 `👌收到` 文本表情（`emotion.go`，对齐 Qoder CN 单框体验，不再另发「已收到」气泡）；表情失败或附件有告警（下载失败/截断）时降级为 Markdown 回执「已收到，正在处理…」。回执标题为 `### <display_name> | <会话标题或短 ID>`，与终态推送、问题卡片一致（`sessionDisplayLabel()`，`internal/push/dingtalk/identity.go`）
- **问题卡片走 Stream 回调**：Agent 产生 `AskUserQuestion` 时，若配置了 `card_template_id`，`PushAskQuestion()`（`internal/push/dingtalk/ask.go`）通过 `POST /v1.0/card/instances/createAndDeliver` 在用户 `IM_ROBOT` 空间创建交互卡片，`callbackType: "STREAM"`，模板变量含 `title`、`form`（`SELECT`/`MULTI_SELECT` 下拉选项）、`form_status`、`lastMessage`。用户提交后由 `RegisterCardCallbackRouter` 的 Stream 回调解析答案，按桌面端同样的 `- 选项` 项目符号格式写回会话，并回复「你的回答 / 已将你的回答提交给 ClawBench。」。未配置模板或卡片投递失败时降级为带序号选项的 Markdown 文本，用户下一条普通文本即为答案（命令与 `@短ID` 不吞）。同一问题卡的回调去重 10 分钟，问题本身 30 分钟过期
- **终态推送抑制一次**：问题卡发出时登记 pending，紧随其后的该会话 `completed` 推送被抑制一次——用户看到的是问题卡而不是「回合结束」，避免误导
- **长消息分段 + 表格降级**：`sendLongMarkdown()`（`internal/push/dingtalk/format.go`）先 `degradeTables`（窄表 ≤3 列 ≤10 行转「字段：值」列表，宽表/长表转 ``` 代码块——钉钉手机端不保证渲染表格），再 `splitMarkdown` 按段落/标题切块、每段 ≤3200 rune、**代码围栏永不切断**（超限块按行拆分并闭合/重开围栏保证每段独立渲染）。逐段顺序发送（段首标 `（i/n）`，段间 300ms 防 `send.too.fast`）；超过 6 段则截断并附提示，完整文本打包 `<标题>.md` 的 zip 经 `sampleFile` 回传（zip 是官方确定支持的文件类型，`.md` 直接发送未确认）。`/show` 的 webhook 回同样分段（`replyLongMarkdown`，无法带附件）。纯函数部分有单测钉住（围栏平衡、CJK rune、段序）
- **AI 卡片 token 流式 + 单框终态**：IM 发起的回合默认启用——`ai_card_template_id` 留空时回落钉钉官方公共**回复** AI 卡片（`675cde2f-…-schema`，Qoder CN 同款：普通气泡 + 左下角 `statusLine` 状态行，无彩虹边框/「内容由AI生成」脚注；变量同为 `content`；需 `Card.Streaming.Write` 权限），IM 发起的回合在 `emitStreamEvent`（执行器 coalescer 出口）把合并后的 content 增量喂给 `push.ImStreamDelta`，`stream_card.go` 懒创建卡片并按 ≥250ms 节流 `PUT /v1.0/card/streaming`（`isFull=true` 全量覆盖，与 Qoder 的 `updateIntervalMs` 同值），回合 `Finalize` 给每张卡发 `isFinalize` 帧并 `PUT /v1.0/card/instances` 写终态（`statusLine=处理已结束。`、`flowStatus=3`、`blockList` 5500-rune 分段）。**回答变长时换下一张卡而不是截断**：每卡预算 4000 rune（Qoder `splitDeliveryText` 同值，按换行切、低于 60% 预算不切），所以既没有「以上仅前 3000 字」这类预览注记，也不会中途改走 Markdown 气泡。投递台账记录的是**连续闭合卡片覆盖到的 rune 数**，终态推送只补没覆盖到的剩余部分。任一卡创建失败即停止本轮后续流式（已落地的卡仍会被关掉），不影响主链路。`content_reset` 清空缓冲；群成员发言（`MemberName` 非空）与非钉钉模式全程无操作
- **卡片投递台账**：卡片终帧按会话+用户记录 `（全文, 已承载 rune 数）`（TTL 10 分钟，取后即删）。`completed`/`cancelled` 终态推送在 `sendTerminalToSubscribers()` 据此收敛：卡片已承载全部内容的不再发文本；只承载了前段的以「接续」消息补发剩余部分；无台账用户照旧收全量分段消息。离线回放重复终态不会二次消费台账
- **审批卡片**：配置 `approval_card_template_id` 后，`PermissionApproval` 的 tool_use 事件触发 `PushPermissionRequest()`（`approval.go`）向**该会话关联的订阅者**（不回退广播）投放带按钮的审批卡（最多 4 个按钮按 ACP options 渲染，模板按钮私有参数 `option_index` 为 0 基序号）。Stream 回调校验点击者=卡片收件人后经 `sessionMessenger` 的可选 `RespondPermission` 桥落回引擎（`cmd/server` 适配到 `service.RespondPermission`，复用其 `perm_` 前缀剥离与群成员连接探测），卡片就地更新为已批准/已拒绝，回调重试按已处理态回放。Web 端先处理时，`PermissionApproval` 的 tool_result 触发 `PushPermissionResolved` 把卡片改为「已在其他端处理」。2 分钟窗口内该会话的 `permission_pending` 文本推送由卡片接管（两条通知路径存在竞态，极端时序下可能都到）。审批卡片不广播、按收件人鉴权，但仍应与准入白名单（评估报告第 5 项）一起上线
- **文件回传**：`send_created_files: true` 时，回合中 `Write` 工具产出的文件经 `media/upload` 发回钉钉单聊——png/jpg/jpeg/gif/webp 用 `sampleImageMsg` 内联显示，其余用 `sampleFile`（客户端自带「下载 / 添加到云文档」）；预算最多 10 个、图片 ≤10MB、文件 ≤16MB、单轮合计 ≤32MB，未发出的附件会补一条提示消息
- **热重载**：`hotReloadDingTalk()`（`cmd/server/main.go`）检测凭证变更后原地重配置或重启 Manager，无需重启服务

### 初始化桥接

为避免 `push/dingtalk` 与 `service` 包的循环依赖，`cmd/server/main.go` 定义 `dingtalkDBAdapter` 和 `dingtalkSessionMessenger` 桥接结构，将 `DingtalkDB` / `SessionMessenger` 接口适配到 `service` 包函数。启动时注册适配器、创建 Manager、启动 Stream 连接

## 飞书企业推送

当配置 `push_mode: "feishu"` 时，系统通过飞书企业自建应用将事件推送到用户飞书单聊。与钉钉推送功能对齐，适用于企业内网部署场景——用户可能无法直接访问 ClawBench Web 界面，但飞书始终在线。

### 架构

- **Lark SDK WebSocket 长连接**：`Manager`（`internal/push/feishu/manager.go`）通过飞书 Lark SDK（`larksuite/oapi-sdk-go/v3/ws`）建立 WebSocket 长连接，注册事件回调处理单聊消息。连接生命周期含 OnReady/OnError/OnDisconnected/OnReconnected 四个钩子
- **交互式卡片（Interactive Card）**：`SendPostMessage()`（`internal/push/feishu/sender.go`）调用 `/open-apis/im/v1/messages` API，使用 `msg_type="interactive"` 发送交互式卡片消息，支持 Markdown 渲染（飞书 Post 消息不支持 Markdown 渲染，需用交互式卡片）。4000 字符截断（`truncateForFeishu`）
- **文案本地化**：与钉钉同走 `common.T()`（`internal/push/common/text.go`）。钉钉与飞书少数文案仅强调/语序不同（如订阅提示、会话列表首行），故按平台分列键（`PushSubscribedNoAvailableDingtalk` / `...Feishu`），以保留各自既有输出
- **DB Outbox 可靠投递**：`PushSessionEvent()` / `PushTaskEvent()`（`internal/push/feishu/push.go`）遍历 DB 订阅者列表逐个发送。**当 WS 客户端在线时抑制推送**——避免重复通知。订阅者数据由 `internal/service/feishu_subscribers.go` 管理，存储在 `feishu_subscribers` 表（`user_id`、`chat_id`、`user_name`、`source`）
- **交互式命令**：用户在飞书单聊中发 `@{短ID} 消息内容` 即可向对应会话发送消息。`handleSessionCommand()`（`internal/push/feishu/stream.go`）解析短 ID、匹配运行中会话、入队消息。`handleSessionList()` 列出最近会话按项目分组
- **粘性会话与收发文件**：与钉钉行为对齐——不带 `@{短ID}` 的文本和文件/图片消息发往该用户最近成功发送过的会话；`/ls` 显式列出会话；无记录时回复选择提示。文件（`message_type=file`，`file_key`）与图片（`message_type=image`，`image_key`）通过 `GET /open-apis/im/v1/messages/{message_id}/resources/{file_key}?type=file|image` 下载（`type` 按消息类型取 `file` 或 `image`），以纯附件消息发往目标会话。落盘目录与大小上限同钉钉；回调同样立即 ack、下载异步
- **富文本（文字 + 图片同发）**：飞书对应 `msgtype=post`，内容在 `{"zh_cn":{"title":...,"content":[[{"tag":"text",...},{"tag":"img","image_key":...}]]}}`。`extractTextContent` 只取文本，因此内嵌 `<img>` 会被静默丢弃（历史缺陷）。`parsePost`（`internal/push/feishu/stream.go`）同时收集 `tag=="img"` 的 `image_key` 与正文；`extractTextContent` 的输出保持原样（它前置 title，且有测试固化），路由改用**不含 title 的正文**
- **热重载**：`hotReloadFeishu()`（`cmd/server/main.go`）检测凭证变更后原地重配置或重启 Manager，无需重启服务。`Reconfigure()` 返回 `NeedsRestart` 标志区分可原地更新与需重启的变更

### 两端共用的分发与路由语义

两个后端的分发结构一致：**先解析 → 再路由 → 再下载 → 一次发送**。

- **用解析出的文本路由，而非原始字段**：钉钉 richText 与飞书 post 的文本都不在「裸文本字段」里，直接拿原始字段会丢目标、丢附件、并发出空消息。这是「`@会话id` + 图片同发」失效的根因
- **路由变体与投递变体分离**：飞书 post 的 title 会前置到正文，而 `SessionCmdRe` 是 `^` 锚定且**没有** `(?m)`（实测 `"My Title\n@deadbeef hi"` 匹配失败、`"@deadbeef hi"` 成功）。因此路由用去 title 的正文，**投递仍用含 title 的完整文本**（用户写的标题不该被吞）
- **媒体路径同样尊重 `@{短ID}`**：此前媒体只认粘性会话。现在与文本路径一致，并在发送成功后 `rememberSession` 移动粘性目标（与文本路径的「失败不切换」一致）
- **附件数量上限**：`common.AttachmentMaxFiles()` 读 `model.UploadMaxFiles`（默认 20），与 `AttachmentMaxBytes()` 同源复用 web 上传设置。一条富文本可内嵌任意张图，每张都是一次 API 调用加一个落盘文件，故需要独立的条数上限；超限截断并在回复里说明
- **部分失败不吞**：多附件下载时成功的照发、失败的在回复里点名；全部失败则只回错误提示，**不发送空消息**
- **单附件路径行为不变**：`file`/`picture`/`image` 仍走原有单附件逻辑，避免影响既有行为与测试

### 初始化桥接

与钉钉采用相同模式：`cmd/server/main.go` 定义 `feishuDBAdapter` 和 `feishuSessionMessenger` 桥接结构，将 `FeishuDB` / `SessionMessenger` 接口适配到 `service` 包函数。启动时注册适配器、创建 Manager、启动 WebSocket 连接

### 钉钉与飞书的差异

| 维度 | 钉钉 | 飞书 |
|------|------|------|
| 连接方式 | Stream SDK 长轮询 | Lark SDK WebSocket |
| 消息格式 | `sampleMarkdown` 单聊消息 | `interactive` 交互式卡片（支持 Markdown 渲染） |
| 截断限制 | 4000 字符 | 4000 runes（~12000 bytes CJK） |
| SDK 依赖 | `open-dingtalk/dingtalk-stream-sdk-go` | `larksuite/oapi-sdk-go/v3/ws` |
| 文件下载 | `downloadCode` → `POST /v1.0/robot/messageFiles/download` → 临时 URL → GET | `file_key`/`image_key` → `GET /open-apis/im/v1/messages/{id}/resources/{key}?type=file\|image` |
| 图片消息类型 | `picture`（仅 `downloadCode`，无文件名） | `image`（`image_key`，无文件名） |

### 消息路由与粘性会话

**路由优先级**（`ClassifyIncoming`）：

| 输入 | 行为 |
|------|------|
| `@{短ID} 文本` | 发往该会话；成功后把粘性目标切到它。**优先级最高**，也是把命令字样发给 AI 的逃逸口（`@abc12345 /new` 发的是文本） |
| `/bind [短ID\|序号]` | 不带参数列出最近 10 个会话并编号；带参数把当前钉钉用户**绑定**到该会话（写入 `dingtalk_subscribers.bound_session_id`）。绑定优先于粘性目标 |
| `/unbind` | 解除绑定，回退到粘性目标行为 |
| `/ls` | 回复最近会话列表（按项目分组） |
| `/show [短ID]` | 回发目标会话**最后一条已完成**的回复（完整最终答案，超长按平台上限截断）。流式中的回合被排除，此时回复会注明「以下为上一条」 |
| `/stop [短ID]` | 停止目标会话正在执行的回合并清空其排队消息；回复区分「运行中」与「本来就没在运行」 |
| `/new` | 列出全部已注册项目（1..N） |
| `/new <序号>` / `/new <完整路径>` | 用默认智能体在该项目建空会话，建完把粘性目标切过去 |
| `/status [短ID]` | 回当前（或指定）会话与它是否在处理。**不需要目标会话**，没有默认会话时直说「还没有关联会话」 |
| `/pending` | 列出等待本人回答或审批的请求；没有则回「当前没有等待你回答或审批的请求。」 |
| `/model` | 列出当前会话 Agent 的可用模型并标出在用的那个（钉钉专属：优先运行中 Agent 上报的 `AvailableModels`，回落 Agent 记录） |
| `/model <序号\|模型名>` | 切换该会话的模型。Agent 忙或未启动时延到下一条 prompt 生效，仍算成功；只有硬拒绝才报错 |
| `/workspace [序号\|路径]` | `/new` 的同义命令（ClawBench 没有独立「工作区」实体，项目即工作区），回复里保留用户写的命令词（`Route.Typed`） |
| `/help` | 回一份命令说明（命令词、参数形状、`@短ID` 的用法、粘性会话规则）。**不需要目标会话**，因此是唯一在「还没选过会话」时也能用的命令 |
| 其它文本 | 发往绑定会话；未绑定时发往粘性会话 |
| 引用消息（长按某条消息再回复） | 引用正文注入消息（`[引用消息，仅作上下文]` + `[用户消息]`），被引用的附件并入本条下载；**永不执行命令**，也不作为待答问题的答案（钉钉专属，见 dingtalk-interactive.md） |

**命令分渠道落地**：`/ls` `/show` `/stop` `/new` `/bind` `/unbind` `/help` 三个 backend 都实现；`/status` `/pending` `/model` 目前只有钉钉有处理器。共享路由表 (`ClassifyIncoming`) 长出命令后，飞书与微信的 `handleIncomingText` 必须有 `default` 分支兜住，否则那条消息会命中空 switch、用户什么都收不到——现在回 `PushCommandUnsupportedHere` 并报出命令名。
| 文件 / 图片 | 下载后作为纯附件消息发往绑定会话；未绑定时发往粘性会话 |
| 绑定与粘性目标都为空 | 回复「发送 /ls 查看会话列表，用 @会话ID 选择」 |

**命令词**只在消息**以它开头**时生效（`please /stop it` 按普通文本处理），且**大小写敏感**；未知斜杠命令原样发给会话，因此用户仍可对 AI 使用别的斜杠命令。

**`/help` 不是「兜底命令」**：它只在**整个消息恰好是 `/help`** 时生效，带任何参数（`/help foo`）都按普通文本发给粘性会话——与 `/ls` 同一规则。它必须单独成一条：给它的回复是固定文案，若把用户真正想说的内容吞掉（`/help 帮我改这个函数`）就再也送不到 AI 了。

**命令与附件互斥**：命令不路由到会话（`Route.Message` 为空），所以带附件的消息里出现命令时三个 backend 都回「命令不能和附件一起发送」并要求分两步发，而不是把空文本 + 附件投进会话（那会静默丢掉命令词）。判据是 `RouteKind.IsCommand()`，且**必须先于 `/ls` 分支**：`/ls` 也是命令，先答列表会把附件静默丢弃。

**命令参数**（`/show` `/stop` 的短 ID）与 `@{短ID}` 走同一形状校验：8 位以上十六进制（`sessionPrefixRe`），否则直接回「ID 格式无效」——这两个命令能读正文、能停回合，单字符参数不得命中任意会话。

**`/new` 的序号必须稳定**：`ListProjectsForPush` 按路径排序（**不是** `ListAllProjects` 的「最近活跃优先」）。后者会被「创建会话」本身刷新，导致同一条 `/new 2` 在使用后指向另一个项目。

**`/new` 的列表按渠道上限截断**：`RenderProjectList(refs, maxRunes)` 在超出单条消息上限时**整条丢弃尾部项目**（不切断行——半截路径带悬空反引号不可用），并追加「仅显示前 N 个（共 M 个），其余用完整路径」的提示。列表仍可操作：`/new <完整路径>` 不依赖列表。上限由各 backend 传入（钉钉/飞书 4000、微信 2000）；微信在**剥离 Markdown 之前**套预算，剥离只会更短，故最终必在限内。

**`/new` 建完要广播**：`CreatePushSession` 成功后调 `BroadcastSessionTitleUpdate`。这是唯一没有「发起方 Web 客户端」的建会话入口——UI 走 HTTP，列表靠自己的响应刷新；IM 建出来的会话若不广播，已打开的网页要等到第一轮结束的 `session_update` 才看到那一行。复用标题事件是因为它的载荷（会话 id + 标题 + 项目路径）正好是列表需要的信息，且语义本就是「客户端没主动发起的变更」。

**粘性目标**存在 `dingtalk_subscribers.last_session_id` / `feishu_subscribers.last_session_id`（`pragma_table_info` 守卫的增量迁移）。空值是正常状态——首次使用、或数据库来自该列存在之前——此时必须回退到提示，而不是替用户猜一个会话。

**绑定会话**（仅钉钉）存在 `dingtalk_subscribers.bound_session_id`，由 `/bind` 写入、`/unbind` 清除。解析顺序：显式 `@{短ID}` > 绑定会话 > 粘性目标。会话的终态推送与问题卡片发给「同步、绑定或粘性指向它」的订阅者（`GetDingTalkPushSubscribersForSession`），单聊回合还会补上本回合发起人；没有广播兜底。桌面输入镜像仍只认 `sync_session_id`（`GetDingTalkSubscribersForSession`），因为镜像必须是显式开启的。

钉钉交互元素的完整可行性对照与交互链路见 [`dingtalk-interactive.md`](dingtalk-interactive.md)。

**附件落盘**（`internal/push/common/attachment.go`）：写入会话所属项目的 `.clawbench/uploads/`，与网页上传端点同目录，因此 AI 提示、文件管理器和附件抽屉都把它们当普通上传处理。

- 文件名经 `SanitizeFilename` 清洗：剥离目录分量（远端可传 `../../etc/passwd`）、替换 Windows/Shell 敏感字符、保留扩展名、超长截断。文件名**绝不能**引入路径分隔符，否则 `filepath.Join` 会逃出上传目录
- 重名按序号递增（与网页上传一致），不覆盖
- 大小上限复用 `upload.max_size_mb`；超限在下载过程中即拒绝并删除半截文件
- 提示注入复用 `model.ApplyAttachmentPrefixes`（`internal/model/attachment_prompt.go`），与网页上传同一条路径。`content=""` 的纯附件消息是合法的——会话标题由 `titleFromFileEntries` 兜底

**回调必须立即 ack**：钉钉与飞书都会重投未及时确认的事件，而下载需要两次网络往返。因此媒体下载在 goroutine 中执行，处理函数立刻返回；下载完成后再通过会话 webhook（钉钉）或消息 API（飞书）回复结果。

**push 发送必须自带 queueID（回复顺序）**：IM 发送没有网页端那样的前端 `queueId`，`sendMessageToSessionFromPush` 因此自己生成一个（`newPushQueueID`）并同时传给执行与 `user_message` 事件。这个 id 是**唯一能把回复锚定到它回答的那个问题**的键：`run_turn` 把它写进 streaming 助手行的 `queue_id` 并经 `stream_start.queue_id` 下发，前端据此把回复重锚到同 `queueId` 的问题气泡上。

缺了它前端会退化为「锚到最新一条用户消息」，而 `stream_start` 由**异步**执行 goroutine 发出、`user_message` 在 `LaunchSessionExecution` 返回后才发，因此 `stream_start` 常常先到——此时「最新用户消息」还是**上一个**问题，回复就排到了自己问题的上方（刷新后 DB 重建才恢复）。

### 订阅时的实时运行状态补发

客户端在 AI 运行中途订阅某会话时，必须补齐渲染该回合所需的**两侧**状态：`OnSubscribe` 先补发 **问题气泡**（`user_message`，由 streaming 行的 `queue_id` 反查用户行），再补发 `stream_start`（含同一 `queue_id`）。实现见 `StreamHub.EmitLiveRunStateToClient`。

**顺序不能颠倒**：`stream_start` 是回复的锚点，它靠 `queue_id` 找到问题气泡；问题气泡不在数组里时，回复会渲染在自己问题之上（或干脆没有用户气泡），只有整页刷新重载历史才能恢复。这也解释了「只有助手消息、没有用户消息」这一症状——晚订阅的客户端拿到了助手侧（`stream_start` + 内容流），却从未拿到问题侧。

### 事件丢弃与写前日志的边界

`EmitToSession` 在会话无订阅者时**不能直接 return**：`StreamHub.Emit` 是写前日志（`pending_events`）唯一的落库点，提前返回会让事件既未投递也未持久化，重连重放也无法补偿。因此无订阅者时仍要把事件交给写前日志，由 `StoreNotifiableEvent` 按上述**会话级**条件决定是否真正落库（投递丢弃计数照常记录）。

## 微信推送（个人微信 iLink Bot）

当配置 `push_mode: "wechat"` 时，系统通过个人微信的 iLink Bot 协议把事件推到用户的微信单聊。与钉钉/飞书的根本差别是**凭据来自扫码而非手填**：微信没有 app_key/app_secret，只有一次授权产生的 bot token，所以「配置」这件事本身就是一个登录流程。

### 架构

- **长轮询**：`Manager`（`internal/push/wechat/manager.go`）用 `github.com/openilink/openilink-sdk-go` 的 `Client.Monitor` 长轮询 `ilink/bot/getupdates`。游标（`get_updates_buf`）落盘到 `<DataDir>/wechat/sync_buf.<bot_id>`（0600，`tmp` + `rename` 原子写）——不落盘的话每次服务重启都可能把历史入站消息当新消息重放，重复跑一遍 AI 回合。**按 bot 分文件**是必需的：游标只对产生它的账号有意义，共用一个文件时「登出 A → 扫入 B」会让 B 从 A 的游标开始，要么服务端拒收且 SDK 永远重试同一个坏值（`OnBufUpdate` 只在成功时触发，坏值永不替换）导致 bot 永久失聪，要么被接受而跳过 B 的待处理消息。bot id 来自网络，写文件名前按白名单字符过滤，避免 `../` 逃出状态目录。登出时 `ClearSyncBuf` 删除该 bot 的游标
- **纯文本消息**：微信没有 Markdown，也没有卡片头。`push.go` 自己把 Markdown 拍平成纯文本（`text.go` 的 `stripMarkdownForWeChat`），**不复用 `summarize.StripMarkdown`**：那个是 TTS 契约，会删掉裸 URL 与整段代码块（`strip_markdown.go:86,162` / `:43,133`），用在微信上会把 forge 通知里的详情链接和代码答案的正文删掉。截断 2000 runes，在剥离**之后**做
- **`context_token` 必须持久化**：微信拒绝不带 `context_token` 的出站消息，而该 token 只在**用户给 bot 发消息时**由平台下发。SDK 自带一个进程内 `sync.Map` 缓存，重启即空 —— 只靠它会让每次重启后的推送静默失效，直到每个用户恰好再发一条消息。因此 `wechat_subscribers.context_token` 是这一通道的核心字段，出站一律 `Client.SendText(ctx, to, text, token)` 显式传 token，**不用 `Client.Push`**（后者读内存缓存）
- **仅 1:1**：门是 `MessageType == MsgTypeUser && GroupID == ""`。这不是保守取舍而是硬约束：出站消息结构体只有 `ToUserID`，没有群寻址字段，群推送用这个 SDK 实现不了
- **扫码登录**：`LoginService`（`login.go`）把 SDK 的阻塞式 `LoginWithQR`（内部超时 8 分钟、最多刷新 3 次二维码）放进后台 goroutine，HTTP 层只读快照。`POST /api/push/wechat/login` 立即返回 `202` + 会话快照（进行中重复调用返回同一会话，避免页面刷新把 goroutine 丢成孤儿），前端按 `login_id` 每 1.2s 轮询 `GET`。**登录 goroutine 必须与请求 ctx 解绑**（`context.WithoutCancel`）：`net/http` 在 handler 返回时立刻取消 `r.Context()`，直接派生会让第一次 `FetchQRCode` 在 202 写出后几微秒内被中断，会话直接进入 `cancelled`、二维码永远出不来。二维码由前端用 `qrcode` npm 包把 `qr_url` 渲染成图（`qr_seq` 变化即重绘）。`DELETE` 取消；组件卸载时也会 `DELETE`，否则服务端会白跑最长 8 分钟
- **凭据只写不读**：`bot_token` 落 `config.yaml` 的 `wechat.*`，但 `GET /api/config` 只回报 `has_token`/`bot_id`/`user_id`（与 forge token 同一约定）。连接状态另走 `GET /api/push/wechat/status`，因为它会不经过 config 写入而变化
- **`-14` 会话过期**：SDK 的 `Monitor` 在 `OnSessionExpired` 之后会 `sleep(1h)` 再重试 —— 静默睡一小时等于「看不见的死 bot」。因此回调里**取消 Manager 自己的 ctx**，让睡眠立刻返回、循环退出；`Status().State` 置 `expired`，`started` 清空让 `Push*` 短路（不拿死 token 反复试）。`expired` **必须经 `GET /api/push/wechat/status` 的 `state` 字段暴露**（由 main.go 注入的 `WeChatStatusProvider` 读取 Manager），否则 token 仍在、`has_token` 为真，面板会一直显示绿色「已连接」而通知永远不来。热重载把「凭据未变但 `IsStarted()` 为假」也当作需要重建，否则 `-14` 之后没有任何路径能让 monitor 复活。`Stop()` 是退出登录/切模式的路径，会清掉 `expired` 标记（主动停 ≠ 坏了）
- **generation 守卫**：每次 `Start` 递增 `gen`，monitor goroutine 只在 `m.gen == gen` 时才改状态，否则旧 token 的 monitor 退出会把刚重启的 Manager 标死
- **出站响应校验**：SDK 的发送路径只看 HTTP 状态码，`200 + {"ret":-1}` 会被当成成功 —— 而「成功」会让调用方删掉 pending event，通知就无声消失了。`doer.go` 的 `apiErrorDoer` 把包体里的 `ret`/`errcode` 翻成 Go error；`getupdates` 刻意排除在外（`GetUpdates` 自己解析 `ret`，需要看到 -14）
- **`SubscriberInfo.ContextToken`**：读搭在已有的 `GetSubscribers()` 上（零额外查询）；**写**是微信专属，放在 wechat 自己的 `DB` 超集接口里，不污染 `common.PushDB`（否则钉钉/飞书各要一个 no-op 实现加四个测试 mock）
- **无静态订阅者名单**：`WeChatConfig` 没有 `Users` 字段，`MergeConfigSubscribers` 是 no-op。推送必须带 `context_token`，而它只能由入站消息产生，静态名单会是死字段
- **无 `Enabled` 字段**：钉钉/飞书的 `Enabled` 由 `ApplyDefaults` 从 `PushMode` 派生，无法表达「已退出登录」。微信的启动门是 `PushMode == "wechat" && BotToken != ""`，且**刻意不参与 `PushMode` 的派生链** —— 否则一个残留的 token 会静默复活已登出的通道
- **语音**：优先用 `VoiceItem.Text`（平台语音转文字）；为空则回「暂不支持该消息类型」。原始 `.silk` 对任何 AI 后端都不可用，解码需要注入 SILK 解码器（破坏零依赖）却换来一份用不上的载荷

### 初始化桥接

与钉钉/飞书相同模式：`cmd/server/main.go` 定义 `wechatDBAdapter`（`common.PushDB` + `SetContextToken`）、`wechatSessionMessenger` 和 `wechatLoginAdapter`（把 `wechat.LoginSnapshot` 适配成 `handler.WeChatLoginView`，保持 `internal/handler` 不 import 任何 `internal/push/*`）。DB adapter 与登录服务**无条件注册**（用户随时可以扫码），Manager 只在 `PushMode == "wechat" && BotToken != ""` 时创建。

### 钉钉、飞书与微信的差异

| 维度 | 钉钉 | 飞书 | 微信 |
|------|------|------|------|
| 连接方式 | Stream SDK 长轮询 | Lark SDK WebSocket | iLink 长轮询（`getupdates`） |
| 凭据来源 | 手填 app_key/app_secret | 手填 app_id/app_secret | **扫码登录**（bot token） |
| 消息格式 | `sampleMarkdown` 单聊 | `interactive` 交互式卡片 | 纯文本（Markdown 剥离） |
| 截断限制 | 4000 字符 | 4000 runes | 2000 runes（剥离后计） |
| 主动推送前提 | 任意 | 任意 | **必须已有 `context_token`**（用户先发过消息） |
| SDK 依赖 | `open-dingtalk/dingtalk-stream-sdk-go` | `larksuite/oapi-sdk-go/v3/ws` | `openilink/openilink-sdk-go`（零外部依赖） |
| 会话命令 | `/ls` `/show` `/stop` `/new` `/help` | 同左 | 同左（正文剥离 Markdown，`/show` 受 2000 字上限约束） |
| 群聊 | 支持 | 支持 | **不支持**（出站无群寻址字段） |
| 会话过期 | 重连 | 重连 | `-14` → 立即停止并提示重新扫码 |
