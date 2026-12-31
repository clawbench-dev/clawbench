# 流式传输体系

ClawBench 使用**单一 WebSocket**（`/api/ai/events/ws`）实现所有实时数据推送。聊天流（`content`/`thinking`/`tool_use`）和系统事件（`session_update`/`task_update`）共用此通道，由 `StreamHub` 做会话级扇出。后端还有几条独立的小 SSE/WS 通道用于文件监听、目录搜索和 TTS 流式音频——这些与聊天流无关。

> **历史说明**：早期版本曾用 SSE（`/api/ai/chat/stream`）做聊天流、`/api/events` 做系统事件，现已全部合并到统一 WebSocket。文档不再保留 SSE 聊天流相关描述。

## 流程图

### 主通道：WebSocket 统一推送

```mermaid
sequenceDiagram
    participant 前端
    participant ws.Manager
    participant StreamHub
    participant AI后端

    前端->>ws.Manager: WS /api/ai/events/ws + client_id
    ws.Manager->>前端: 回放缓冲事件 (≤10s 窗口, ≤50 条)
    loop ping/pong
        ws.Manager-->>前端: ping
        前端-->>ws.Manager: pong
    end
    前端->>ws.Manager: {type:"subscribe", session_id}
    ws.Manager->>StreamHub: Subscribe(clientID, sessionID)
    StreamHub-->>前端: ACP 缓存状态 (mode/effort/config/commands)
    AI后端-->>StreamHub: StreamEvent
    StreamHub-->>前端: {type:"event", event:"session_update"|"task_update"}
    StreamHub-->>前端: ChatStreamData (content/thinking/tool_use)
    Note over 前端: 断线 ≤10s
    ws.Manager->>ws.Manager: 缓冲事件 (≤50)
    前端->>ws.Manager: 重连 + 回放
    Note over 前端: 断线 >120s
    ws.Manager->>ws.Manager: 清理订阅
```

### 客户端侧消息类型

```mermaid
sequenceDiagram
    participant 前端
    participant ws.Manager

    前端->>ws.Manager: {type:"subscribe", session_id}
    前端->>ws.Manager: {type:"unsubscribe", session_id}
    前端->>ws.Manager: {type:"cancel", session_id}
    前端->>ws.Manager: {type:"ping"}
    前端->>ws.Manager: {type:"pong"}
    前端->>ws.Manager: {type:"metrics_preference", metrics_enabled, metrics_interval_ms}
```

### 投递分级：关键事件等待，高频增量丢弃

```mermaid
flowchart TD
    A[StreamHub.EmitToSession] --> B{有订阅者?}
    B -->|无| C[按类型分级计数 + 关键事件 WARN]
    B -->|有| D{通道满?}
    D -->|未满| E[写入通道]
    D -->|已满| F{事件是关键类型?}
    F -->|否| G[直接丢弃并计数]
    F -->|是| H{来源是 ACP 通知?}
    H -->|是| G2[仍丢弃——阻塞会撑爆 SDK 有界队列并杀连接]
    H -->|否| I[等待空位，默认 200ms]
    I --> J{等到空位?}
    J -->|是| E
    J -->|否| K[记 Error 并放弃]
```

关键事件（`done`/`cancelled`/`error`/`stream_start`/`content_reset`）与高频增量（`content`/`thinking`/`tool_use`）被区别对待：丢一条 thinking 用户无感，丢一条 `done` 会让 UI 永久停在 loading。但 ACP 来源必须例外——ACP 通知由 SDK 单条共享 goroutine 处理，其队列有界且溢出会直接关掉连接，因此在该来源上禁止阻塞，否则"丢一个增量"会升级成"连接死亡"。

### 前端缓冲回放：占位符未到时先攒着

```mermaid
sequenceDiagram
    participant 后端
    participant useChatStream
    participant UI

    后端->>useChatStream: content 事件
    Note over useChatStream: 尚无 streaming 占位符
    useChatStream->>useChatStream: 存入有界缓冲（200 条）
    后端->>useChatStream: stream_start
    useChatStream->>UI: 建立占位符
    useChatStream->>UI: 按到达顺序回放缓冲
    Note over useChatStream: 终态事件 / 会话切换 / 断连 → 清空缓冲
```

## 功能与设计要点

### 功能清单

- **WebSocket 单通道**：所有实时推送走 `GET /api/ai/events/ws`，无独立聊天流 SSE
  - 聊天内容事件：`ChatStreamData` 携带 `event_type`（`content`/`thinking`/`tool_use` 等子事件），通过 `StreamHub.EmitToSession` 推送
  - 系统事件信封：`{type:"event", event:"session_update"|"task_update"}`
  - 端口映射回收事件：`port_mapping_reclaimed`（`data: {localPorts: number[]}`）——服务端空闲回收了自动创建的端口映射后广播，客户端据此卸掉本地监听并刷新列表。**回放窗口只有 10 秒**（`ws` 的断线缓冲窗口，最多 50 条）：断线更久收不到这条事件，靠客户端下一次 `GET /api/proxy/ports` 收敛（本机监听要等到下一次整表同步或重新打开页面时才卸掉）
  - 信号事件：`replay_done`（LoadSession 异步回放完成，空 payload）、`thinking_done`、`done`（均为空 payload）
  - 瞬时提示：`retry_notice`（后端 agent 正在自行重试上游失败，如 opencode 对 429 会重试 11 次、约 85 秒）。**不落块、不落库**：重试成功必须在对话里零痕迹（落成 warning 块会让"其实成功了"的回合看起来失败，分类也读块里的 reason），前端只在输入框上方显示一条提示，下一条 `content`/`thinking`/`tool_use` 或任何终态事件即撤掉。没有 payload 的 `retry_notice` 会被 `Emit` 丢弃，所以 `StreamEventToPayload` 必须给出 map
  - 遥测事件：`system_resources`（系统资源指标，由 `MetricsPusher` 按订阅需求推送）。**不进回放缓冲**——1Hz 遥测会在一分钟内冲爆 50 条缓冲并挤掉聊天/任务事件，因此走独立的非缓冲投递路径，且队列满时丢弃而非断连
  - 客户端消息：支持 `subscribe`/`unsubscribe`/`cancel`/`ping`/`pong`/`metrics_preference` 六种客户端消息。`metrics_preference` 声明是否订阅系统资源推送及速率（前台 1000ms / 后台 5000ms / 关闭），服务端仅在存在订阅者时采样，按最快请求速率推送；新连接会清空该偏好，客户端每次重连后重新声明。原 `permission_respond` 已删——权限确认与 MCP 工具确认都已是卡片，作答走 HTTP `POST /api/cards/answer`
- **断线缓冲与重放**：WebSocket 客户端断开 ≤10s 重连时，`ws.Manager` 自动回放缓冲事件；`disconnectedBufferWindow = 10s`、`maxBufferedEvents = 50`。后端重放时给缓冲事件打 `Replayed` 标记（`replayed: true`），前端据此进入 `isReplayingEvents` 状态——补发的历史终态事件（如断线期间已完成的 `session_update`/`task_update`）不再被当作 live 事件处理，避免刷新后误弹历史完成通知/完成弹窗
- **订阅超时清理**：客户端超过 120s 无活动即清理订阅，避免僵尸连接
- **断开客户端的订阅名额要尽快回收**：名额限的是 registry 里的 clientID 个数，而断开只把连接置空、保留回放缓冲，条目要等 120s 才删——已关闭的客户端因此在两三分钟内继续占名额，正常客户端被「subscription rejected, limit reached」拒掉（全量 e2e 每轮实测 240+ 次）。所以名额满且是新 clientID 时，先回收「断开超过 10s（回放缓冲已失效）」里最久的一条；在线客户端与 10s 内刚断开的都不动，回收不到才拒绝
- **投递可观测**：`EmitToSession` 对无订阅者的会话不再静默丢弃——按原因（`no_subscribers` / `no_manager`）原子计数并通过 `GET /api/ws/delivery-stats` 暴露；日志按事件类型分级（关键事件 WARN、高频增量 DEBUG）且**每个 (原因, 类型) 只记一次**，量级交给计数、事实交给日志。此前"UI 卡在缺少终态事件"与"后端根本没发"在日志上完全无法区分
- **关键事件可靠投递**：通道满时按事件类型分流（见上图）——关键事件等待空位（默认 200ms，超时记 Error），高频增量保持非阻塞丢弃。ACP 来源是明确的例外
- **前端缓冲回放**：内容类事件在 `streaming` 占位符尚未建立时不再被丢弃，改为有界缓冲（200 条），`stream_start` 到达后按到达顺序回放。此前 `stream_start` 延迟或丢失会让用户看到空回复，尽管后端已产出内容。缓冲满时丢弃最旧一条（新事件才是用户即将看到的，且无界缓冲会在 `stream_start` 永不出现时泄漏）；终态事件到达、会话切换与断连都清空缓冲——否则一个迟到的 `stream_start`（重连回放、后端重试）会把上一轮的陈旧内容回放进新建的占位符，产生永远收不到终态事件的僵尸气泡
- **重连时 ACP 状态重发**：`StreamHub` 在客户端重新订阅时，重新推送该会话缓存的 ACP 状态（mode/effort/config/commands），使断线后状态保持一致
- **前端重连状态同步**：WS 重连是唯一的前端完整状态同步触发点——App 从后台恢复或前台切换时不再单独重载历史，统一由重连分支负责 `reset → connect → 检查会话状态`。重连后前端主动检查当前会话是否仍在运行（通过 `loadSessionsOnce` 刷新状态）：若会话在断线期间完成，清理卡住的流式状态并重新加载历史；空闲时也重载当前会话历史以补齐断线期间遗漏的消息。重连采用自包含的前景分支，不依赖后台分支中可能被 Android `pauseTimers()` 冻结的 `setTimeout`——消除旧方案中 reset 定时器被冻结导致重连状态不一致的竞态。`session_update` 事件到达时若流式状态不一致（如 `completed` 但 `loading` 仍为 true），强制清理并重载历史——防止因 WS 事件丢失导致界面卡死
- **前端流式静默看门狗**：服务端在**无订阅者**时会静默丢弃 `content`/`done`（连续多日每天数十次），socket 明明连着、UI 却永久停在 loading。因此前端维护一个静默看门狗：只要「`loading` 为真且连接开着」却长时间（默认 120s）无任何**模型进展**（`content`/`thinking`/`tool_use`），就判定订阅已丢，执行 `resubscribe + runReload` 从权威 DB 恢复。**它的进度信号必须与后端 ACP 看门狗相反**：后端 `isStalled` 必须**排除** housekeeping 心跳（否则永不触发），而前端看门狗把连接活性也算进展会打瞎它自己——两处白名单不可互相照抄。**恢复预算（上限 3 次）由 `loading` 的边沿驱动，不由 `stopStreaming` 驱动**：`syncSessionState` 在 history 报告 run 已结束时直接置 `loading=false` 而不经 `stopStreaming`，而这条路径恰是「终态事件被丢弃、只能靠重载 history 才发现结束」的核心场景——预算若只挂在 `stopStreaming` 上就会泄漏进下一轮，耗尽过的回合结束后新回合立刻触发却拿到 0 次预算，真正的订阅丢失永不自愈。该 `loading` watcher 必须 `flush:'sync'`：默认 `pre` 会把同一 tick 内的 `false→true` 合并回 `true`，与上次观察值相同则整个回调被跳过、两个边沿都丢。**回合中途的排队重连（`reuseExistingStreaming`）只重置 stall 窗口、绝不补充预算**——否则用户能在卡住的回合里反复发消息、无限刷新预算绕过上限
- **subscribeOnly 模式**：前端在回放等待中的会话使用 `subscribeOnly` 模式连接 WS 流——仅接收事件，不触发流式 assistant 消息创建。适用于 LoadSession 异步回放尚未完成的场景
- **HTTP cancel 兜底**：`StreamHub` 还提供 `POST /api/ai/cancel` HTTP 端点作为 cancel 备选通道——WS 不可达时仍能取消（来自 `handler.go`，由 `SessionExecutor` 监听）

### 旁注：独立小通道（与聊天无关）

> 主通道之外，还有几条独立的小 SSE/WS 通道用于专门场景，与聊天流无关联。

| 端点 | 通道 | 用途 | 代码位置 |
|------|------|------|----------|
| `GET /api/file/watch/ws` | WebSocket | 文件系统 fsnotify 变更流 | `internal/handler/file_watch.go` |
| `GET /api/dir/search` | SSE | 目录 fuzzy 搜索进度 | `internal/handler/dir_search.go` |
| `GET /api/tts/audio/ws` | WebSocket | TTS 流式音频分片 | `internal/handler/tts_audio_ws.go` |
| `GET /api/stt/transcribe/ws` | WebSocket | STT 流式语音识别 | `internal/handler/stt.go` |

> 文件监听走 WebSocket 而非 SSE 是刻意的：明文 HTTP 部署下浏览器对每个源限制 6 条 HTTP/1.1 连接，常驻 `EventSource` 会永久占用其中一条并拖慢并发 REST；WebSocket 升级成 101 后即移出连接池。查询参数 `dir`/`file` 设置初始监听目标（升级前校验，穿越返回 403），此后客户端用 `{"type":"watch"}` 消息重新指定目标——不再有独立的 update 端点。服务端每 30s 发 `{"type":"ping"}`，客户端回 `pong`。

### 设计要点

- **WS 单通道统一推送**：聊天流和系统事件共用 `/api/ai/events/ws`，由 `StreamHub` 做会话级扇出（多客户端订阅同一 session）；避免双通道带来的状态同步问题
- **流式入库批量合并**：高频流事件（tool-call、context-state、thinking）不逐事件写库，而是合并进 500ms flush 周期的批量写——tool-call 只在 flush 时重扫最新块状态、context-state 原子合并、thinking 以固定 ID 覆盖写全文；content 行无变化时跳过整行 UPDATE，Finalize 前补一次 flush 防止流末尾排队数据丢失。落库吞吐与写放大被大幅压缩
- **Finalize 的 thinking 重写必须是单事务**：收尾时把整轮 thinking 块从暂存状态改写为最终行，语义是"先全删、再按最新块集合插入"——合并相邻块会淘汰部分 think_id，被淘汰的行必须清掉，所以不能只做增量 upsert。逐条 upsert 的写法会让每个块自带一个事务，长回合实测近万块产生数千次独立提交，收尾耗时几乎全部耗在这里；更要紧的是删与插之间没有事务边界，崩溃落在"删完、未插完"的窗口会让该消息的 thinking 行整体消失，而正文里只剩瘦标记，前端按需加载得到 404、思考内容永久丢失。单事务后删插原子，失败整体回滚到 500ms flush 已落盘的那一份
- **WS 侧另做 50ms 合流（与入库 flush 是两个独立窗口）**：`SessionExecutor.forwardEvent` 把连续的 `content`/`thinking` delta 交给 `streamCoalescer` 合并后再推送。合并条件是 **type 且 `parent_tool_call_id` 都相同**——后者是正确性要求而非优化：前端用 `findBlockByTypeBackward(blocks, type, parent)` 定位块，跨 parent 合并会把子专家的文本算到父块上。非 delta 事件是**顺序屏障**，先 flush 缓冲再发出，保证工具卡片不会越过它之前的正文。窗口 50ms（`wsCoalesceInterval`，与 `ai/acp_debounce.go` 的 tool 去抖一致）**刻意远小于** 500ms 的入库窗口：入库窗口管的是写放大（行陈旧无害，前端从 WS 渲染），这个窗口管的是帧数与 token 上屏延迟，且必须低于前端自身 300ms 的渲染节流才不会多渲染一帧。单帧上限 32KB（`maxCoalescedBytes`），防止长突发合并成 MB 级帧。`RunWithChannel` 退出时经 `defer` 强制 flush 一次——终端 `done` 由 handler/scheduler 在本函数返回**之后**发出，漏掉这次 flush 会让残留 delta 落在 `done` 之后，而前端此时已退出流式态、会直接丢弃。实测 33KB 回复从 3062 帧降到约 1/9
- **断线缓冲只是减震**：缓冲窗口（10s / 50 条）有限，**不是持久化方案**。重连超时（>120s）后客户端通过 REST API 重新加载会话完整状态
- **权限确认走 `POST /api/cards/answer`**：权限确认已是一张 `confirm` 卡（`dialog` 呈现 + `cardreq` 的 `waiter` 通道），前端在所属会话的弹层里作答后由 HTTP 端点结算并唤醒等待中的回调——WS 客户端消息里那条 `permission_respond` 已删
- **HTTP cancel 兜底**：WS 不可达时（弱网），HTTP cancel 端点仍可工作——`SessionExecutor` 同时监听 WS cancel 消息和 HTTP cancel 调用
- **WS 写入失败立即断连**：`writeMessage` 统一所有 WS 写入路径（广播 + ping），写入失败（对端消失、缓冲满、超时）立即 `CloseNow`，触发客户端 `onclose` 立即重连。之前 ping 写入失败时 goroutine 静默退出，导致半死连接只能靠客户端心跳缓慢检测
- **可靠投递以事件语义分级，而非一刀切**：把"不丢"施加到所有事件上会让通道满时把生产者（智能体运行框架）拖住；施加到所有来源上更会让 ACP 通知阻塞进而杀死连接。因此判据有两层——事件是否承载状态机终态（决定是否值得等），以及发送方是否承受得起等待（决定是否允许等）。缺任一层都会引入更严重的故障
