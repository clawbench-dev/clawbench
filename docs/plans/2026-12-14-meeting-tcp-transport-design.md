# 会议传输支持 TCP + 画质/延迟优先

日期：2026-12-14
前置：[直播共享的融合方案](2026-10-30-live-share-hybrid-sfu-design.md)、[视频会议用户指南](../user-guide/meeting.md)

## 目标

1. **会议全面支持 TCP 传输**：信令本来就走 TCP，缺的是画面和声音。两种会议拓扑（点对点、LiveKit 中继）都要能在 UDP 不通时走 TCP，并在 TCP 优先但连不上时自动降级到 UDP。
2. **新增两个会议参数**：
   - 传输模式：**TCP 优先（默认）** / **UDP 优先**。
   - 画质与延迟：**延迟优先（默认）** / **画质优先**。
3. **实际使用的模式在界面上可见**：主播、观众都能看到当前实际走的通道（TCP/UDP、直连/中转）、是否发生降级，以及当前生效的画质策略；参会者列表显示每位成员的实际通道。

## 为什么需要服务器中转

浏览器的点对点连接（WebRTC）默认走 UDP，且浏览器之间无法互相监听 TCP 端口。要让画面和声音走 TCP，必须有一个中转服务器（标准协议叫 TURN）。

- 方案：ClawBench 内置一个纯 Go 的 TURN 中转服务（`github.com/pion/turn/v4`，不开 cgo，仍是单个二进制）。
- 只监听一个 **TCP** 端口；客户端连中转用 TCP，中转自己到对端用 UDP（标准做法），不需要额外开 UDP 端口。
- 点对点与 LiveKit 中继两条路共用这一个中转：
  - 点对点：发布端和观众都通过中转交换媒体（8 人上限不变）。
  - 中继：浏览器到 LiveKit 的媒体也经中转走 TCP，不改 LiveKit 部署，不用额外开 LiveKit 的 TCP 端口。
- 中转只接受带签名的临时账号（用户名 = 过期时间 + 会议 token），会议结束或过期即失效，不是开放代理。
- 代价：TCP 模式下媒体经过 ClawBench，带宽约等于人数 × 码率；TCP 有队头阻塞，弱网时不如 UDP 流畅，因此只作为优先/兜底路径，自动模式失败会退回 UDP。

## 端口配置

`config.yaml` 新增 `live` 一节：

```yaml
live:
  tcp_port: 20010      # 0 = 关闭 TCP 中转；不填默认「主端口 + 10」
  tcp_host: ""         # 监听地址；留空跟 host 一致
  public_host: ""      # 浏览器访问中转用的地址；NAT/反代后填，留空用页面自己的主机名
```

规则：

- 默认端口跟随实际主端口（含 `--port` 覆盖），避开默认 SSH 隧道端口（主端口 + 1）。
- 可填 1024–65535；写 `0` 表示关闭 TCP 中转（TCP 优先时直接走 UDP，不等待）。
- 改完重启生效，与主端口、监听地址同一套规则；设置页只显示当前端口和是否启动成功。
- 启动时端口被占用要明确报错，状态接口标记「TCP 中转不可用」，不静默失败。
- 中转地址由服务端下发给客户端，改了端口或对外地址后所有参会人自动使用新地址。

## 传输策略与降级

客户端每次连接按顺序尝试两种方式（每次 5 秒超时）：

| 传输模式 | 第一次尝试 | 第二次尝试（兜底） |
|---|---|---|
| TCP 优先（默认） | 只带 TCP 中转地址，强制走中转 | 直连 / UDP |
| UDP 优先 | 直连 / UDP | TCP 中转 |

- TCP 尝试的配置：`iceServers` 只放 `turn:<host>:<port>?transport=tcp`，并强制只使用中转候选。
- UDP 尝试的配置：不加中转地址，按默认方式直连（局域网直连或直连 LiveKit）。
- 第一次超时或连接失败 → 自动用第二次配置重新建立连接（点对点由观众重新发 offer，主播重建对应连接；中继重新连 LiveKit）。**不退出会议、不丢房间状态和共享状态**，画面最多短暂停顿。
- 服务端知道 TCP 中转没启动（端口关闭/绑定失败）时，不下发中转信息；客户端直接走 UDP，不等超时。
- 中转信息包含主机名时优先用配置的 `public_host`，否则用页面自己的 `location.hostname`。
- 降级只在客户端做；日志记录原因（`appLog`）。

## 画质 / 延迟优先

现有「设置 → 视频会议 → 画面质量」定义的是上限（分辨率、帧率、码率）；新增的单选决定**网络不够时牺牲什么**：

- **延迟优先（默认）**：保帧率，带宽不足时降分辨率；编码降级偏好 `maintain-framerate`。
- **画质优先**：保分辨率（共享屏幕文字更清楚），带宽不足时降帧率；编码降级偏好 `maintain-resolution`。

落地：

- 点对点：`applyEncodeBudget` 接收优先策略，写入 `RTCRtpSendParameters.degradationPreference`。
- LiveKit 中继：发布视频时传 `degradationPreference`。
- 参数在创建会议时快照进房间，随 `joined` 帧下发给观众（成员共享屏幕也按同一策略编码）；会中不改，下次开会生效（和「是否用中继」一致）。
- 观众端与主播端界面都显示当前生效的策略。

## 协议与数据

### 创建会议请求（`POST /api/live-share`）

新增字段（均可选，缺省为默认值）：

```json
{
  "transport": "tcp" | "udp",
  "priority": "latency" | "quality"
}
```

创建响应（`liveShareManageResponse`）回显：

```json
{
  "transport": "tcp",
  "priority": "latency",
  "turn": { "host": "…", "port": 20010, "username": "…", "credential": "…" }
}
```

`turn` 在中转未启用/未启动时省略。

### 观众 `joined` 帧

`ViewerMessage` 新增：

```json
{
  "transport": "tcp",
  "priority": "latency",
  "turn": { "host": "…", "port": 20010, "username": "…", "credential": "…" }
}
```

（`iceServers` 保留原样为空数组，客户端根据 `turn` 和尝试阶段自行构造配置。）

### 观众上报实际通道

观众连接建立后（以及每次切换通道后）通过信令发送：

```json
{ "type": "transport", "transport": "tcp" | "udp", "relayed": true, "fallback": false }
```

服务端校验后转发给主播：

```json
{ "type": "viewer-transport", "viewerId": "v1", "transport": "tcp", "relayed": true, "fallback": false }
```

主播端在参会者列表对应行显示该成员的实际通道。

## 界面

### 创建会议页

新增「传输与画面」一节（放在「中继服务」之后）：

- 传输模式（单选）：TCP 优先（默认） / UDP 优先。
- 画质与延迟（单选）：延迟优先（默认） / 画质优先。

同时在「设置 → 视频会议 → 新会议默认值」增加两个本机默认值（`meetingDefaultTransport`、`meetingDefaultPriority`），创建页按默认值预选。

### 会议中（主播端）

- 顶栏常驻一个状态标签，显示当前实际通道与画质策略：
  - 实际通道：`TCP 中转` / `UDP 直连` / `UDP 中转`（无连接时显示 `等待连接`）。
  - 画质策略：`延迟优先` / `画质优先`。
  - 发生降级时追加「已降级」，点开/悬停显示原因（如「TCP 连不上，已自动切换到 UDP」）。
  - 点对点有多个观众时，按成员汇总显示（如 `TCP 中转 ×2`、`UDP 直连 ×1`）。
- 参会者列表每行显示该成员实际通道（TCP/UDP、是否中转），并带降级标记。
- 连接切换时标签自动更新，不刷新页面；不弹窗打扰，只在切换时出现一行短暂提示（可自动消失）。

### 观众页

- 画面角落同样显示状态标签（实际通道 + 降级标记），点开显示详情（画质策略、降级原因）。

### 状态来源

- 点对点：读取连接统计里真正选中的候选对（本地候选的协议与类型），不是照抄设置项。
- 中继：以成功建立连接的那次尝试为准（TCP 尝试成功即 TCP 中转，UDP 尝试成功即 UDP 直连）。
- 降级标记 = 实际尝试序号晚于第一次，或实际通道与偏好不一致。

## 后端结构

- `internal/liveturn`（新包）：
  - 启动/关闭 TCP 中转监听；绑定失败返回状态与错误。
  - 签发会议级临时账号（HMAC，过期时间 + 会议 token）；认证时校验过期与会议仍存在。
  - 状态查询：是否启用、监听端口、主机、运行状态、错误。
  - 中继地址生成使用 `public_host`（能解析为 IP 时）或本机非回环 IPv4，保证对端能回连。
- `internal/model`：`Config.Live` 新配置段、默认值与校验；文档对照测试同步。
- `internal/liveshare`：房间新增 `transport` / `priority` 状态与 getter/setter（仅会议未开始时写入）；`Viewer` 记录上报的实际通道；协议结构新增字段与帧类型。
- `internal/plugin/live`：
  - 创建接口解析并保存两个参数，响应带 `turn` 信息。
  - `joinedViewerMessage` 带 `turn`、`transport`、`priority`。
  - 观众 `transport` 帧校验并转发给主播。
  - 新增 `GET /api/live-share/transport` 返回 TCP 中转状态（设置页显示端口与可用性）。
  - `internal/api/openapi.yaml` 同步。
- `cmd/server/main.go`：启动时按配置启动中转服务，退出时关闭。

## 前端结构

- `web/src/utils/liveTransport.ts`（新）：尝试顺序、TURN 地址构造、连接统计解析、状态文案辅助；纯函数便于测试。
- `web/src/utils/liveQualityPrefs.ts`：新增 `meetingDefaultTransport` / `meetingDefaultPriority` 读取与白名单归一。
- `web/src/composables/liveMediaPolicy.ts`：编码降级偏好按优先策略切换。
- `web/src/composables/useLiveShare.ts`：创建请求带两个参数；保存房间参数；按传输策略建立/重建点对点连接；读取实际通道；维护每个观众的上报通道与降级状态；暴露状态给界面。
- `web/src/share/liveViewer.ts`：按策略尝试连接与降级；读取并上报实际通道；成员共享屏幕按优先策略编码。
- `web/src/composables/useLiveRelay.ts`：连接 LiveKit 时按策略传入 RTC 配置并在失败时切换尝试；发布视频带降级偏好。
- `web/src/components/live/MeetingCreate.vue`：新增两组单选。
- `web/src/components/live/MeetingStage.vue` / `MeetingParticipants.vue`：状态标签与成员通道展示。
- `web/src/share/LiveShareView.vue`：观众端状态标签。
- `web/src/plugins/live/settings.ts`：新会议默认值两项。
- i18n：中英文文案。

## 测试与文档

- Go 单测：
  - `internal/liveturn`：签发/过期/会议失效校验、启动与关闭、状态、端口冲突。
  - `internal/liveshare`：房间参数写入与不可变、观众通道上报。
  - `internal/plugin/live`：创建参数解析与回显、`joined` 带中转与参数、`transport` 帧转发、`/api/live-share/transport` 状态。
  - `internal/model`：默认值、显式 0 关闭、配置文档对照。
- 前端单测：
  - `liveTransport`：尝试顺序、TURN URL 构造、统计解析（TCP/UDP、直连/中转）。
  - `liveMediaPolicy`：画质/延迟优先对应的降级偏好。
  - `liveViewer`：TCP 优先超时/失败自动降级 UDP；UDP 优先失败切换 TCP；上报实际通道。
  - `MeetingParticipants` / `MeetingCreate`：状态展示与参数请求。
- e2e：在可行范围内验证创建参数与状态标签；封 UDP 的真实网络场景需人工/环境验证并在交付说明中注明。
- 文档：
  - `docs/user-guide/meeting.md`：TCP 模式、参数说明、状态标签、降级行为。
  - `docs/user-guide/configuration.md`：`live` 配置段与端口放行说明。
  - `docs/spec/features/live-share.md`：传输、协议与参数补充。

## 明确不做

- 不重写媒体栈，仍用 WebRTC，只补中转。
- 不改变点对点 8 人上限；TCP 模式带宽压力在服务端，人多仍建议用中继。
- 不提供「仅 TCP」硬选项：TCP 连不上会降级 UDP，避免会议被传输方式堵死。
- 不提供第三个「均衡」画质选项：只有画质优先 / 延迟优先。
