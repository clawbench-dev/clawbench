# 连接管理（网络 → 设备 → 服务）

给「AI 按用户要求操作任意已登记且获授权的设备」打底：把**网络**、**设备**（桌面 / 手机客户端或独立连接器）和**服务**（某台设备上的一个 TCP 目标，当前只有 SSH）建模成稳定的对象，再让服务端按稳定设备 ID 把命令派发给那台设备自己执行。

> 现状边界（写清楚，别把探测说成转发）：一期有**指定设备的 TCP 可达性测试**、**指定设备的局域网扫描**，以及**经指定设备到已登记服务的双向字节流**（`/api/connections/stream`，见下文「数据面」）。没有 SSH 终端、HTTP 代理或通用本地映射。`test_device_service` 只拨一次 TCP 看通不通，不保存 SSH 凭据、不执行远程命令。

## 数据模型（`deviceaccess` + `DeviceNetworkDDL`）

| 表 | 作用域 | 说明 |
|---|---|---|
| `device_networks` | 安装实例全局 | 一个网络出口（办公室、云上 VPC…），名字唯一由界面约束 |
| `connection_devices` | 安装实例全局 | 稳定设备 ID（服务端随机生成，**不是** WS `client_id`）、`kind`（`native` 客户端 / `connector` 连接器）、`capabilities`（闭合集合 `tcp_probe` / `lan_scan` / `tcp_stream` / `serial`）、`credential_hash`（SHA-256，只存哈希）、`generation`、`revoked`、`last_seen_at` |
| `device_services` | **按项目隔离**（`project_id`） | 设备上的一个服务：名字、`protocol`（`ssh` / `serial`）、`spec`（协议相关的目标描述 JSON）、`spec_key`（规范化后的目标标识，唯一键 `(project_id, device_id, spec_key)`）、`enabled`。`host`/`port` 两列只为旧行读兼容保留（ssh 才填）。`serial` 服务的 `spec` 是端口路径（或安卓的 `usb:{vid,pid}`）+ 波特率/数据位/校验/停止位/流控，默认 115200 8N1 无流控 |
| `device_connection_events` | 项目行 + 安装实例级行（`project_id=0`） | 连接管理审计：`probe` / `scan` / `pair` / `revoke` / `connect` / `disconnect` / `stream` 的动作、操作者（`user` / `mcp` / `device`）、设备、服务、是否成功、一句原因或计数、时间。**不记录任何连接内容**；设备删除后审计仍在（无外键） |

- 网络与设备是**安装实例全局**的；服务记录属于项目，跨项目读不到、改不了。
- 设备在线状态 = **存在已认证的命令通道**（`Broker.IsOnline`），不是心跳时间戳。`last_seen_at` 只记录最近一次联系（心跳或通道建立/刷新）。
- 设备撤销会把 `revoked` 置 1 并把 `generation` 加一，凭据立即失效，**并立刻断开当前活动通道**（`Broker.Disconnect`）。

## 认证与配对

- **设备凭据**：`RegisterDeviceCredential` 生成 32 字节随机值（hex 64 字符）一次性返回；库里只存 SHA-256。`AuthenticateDevice` 按凭据哈希查设备并拒绝已撤销的设备。
- **配对码**：`POST /api/connections/pairing-codes`（登录态）为一个网络签发 10 分钟、**单次使用**的码（形如 `ABCD-EFGH-IJKL-MNOP`，8 字节随机 = 64 位熵；公开的 `/api/connections/pair` 按 IP 限流）；`POST /api/connections/pair`（公开，无 Cookie）用码换设备身份与凭据，码消费即作废。码只存在内存里，重启即失效。
- 配对请求可带 `kind`：`connector`（缺省）或 `native`（桌面 / 安卓 / 鸿蒙把自己登记成设备）。未知值回落为 `connector`。
- 凭据由各客户端自己安全保存：桌面放主进程 `electron-store`（`deviceCredential`），安卓放私有 `SharedPreferences`（`clawbench_device`），鸿蒙放本机 `preferences`（`clawbench_device`）；连接器放 `~/.clawbench-connector/config.json`（0600，可用 `CLAWBENCH_CONNECTOR_CONFIG` 改路径）。**凭据从不回传给网页渲染层**。

## 命令通道（`/api/connections/device/ws`）

- Bearer 凭据认证（`DeviceBearer` 安全方案），WebSocket 文本帧。
- `deviceaccess.Broker` 以稳定设备 ID 为键保存当前活动连接（`liveSession`）；新连接取代旧连接，旧连接上待答的命令直接失败，旧连接**无法回包**。撤销设备或连接断开时 `liveSession.Done()` 被关闭，处理协程随之关掉 socket。
- 命令只发给**那台设备自己的连接**，绝不广播给「任意在线客户端」。旧 `/api/proxy/lan-scan` 的「挑一台在线客户端代扫」语义没有被复用。
- 命令类型只有两种：`probe`（`service_id` + 已登记服务的 `host`/`port`）与 `scan`（可选 `cidr`，由设备自己用本机网卡校验）。

## 指定设备的操作

- `POST /api/connections/test`：需要 `device_id` + `service_id`，在**当前项目**校验服务属于该设备且已启用。探测**始终由该设备执行**（经它的通道派发 `probe`，响应里 `via: "device"`）；设备离线返回 **409**。**没有服务端自己拨号的后退**——那会把一个只要求登录、不弹确认的端点变成服务端的内网端口扫描器。`error` 来自设备（例如「目标端口不可达」）。
- `POST /api/connections/scan`：只向**指定设备**派发 `scan`；设备不在线返回 409，设备不具备 `lan_scan` 能力返回 400。扫描进行中再次请求返回 409（`deviceaccess.ScanGate`：全局最多 1 轮、每设备最多 1 轮），不叠加第二轮 256 并发探测。设备端（连接器用 `lanscan.ValidateCIDR`，安卓用 `LanScan`，桌面用 `resolveScanCidr`）只扫本机网卡所在网段，越界网段被拒。结果只是候选，**不自动落库**，由用户点选后才登记为服务。
- 列表/测试/扫描/流都不构成授权：每次请求都重新检查项目范围、设备存在、已登记服务与能力位（`/api/connections/test` 要 `tcp_probe`，`/api/connections/stream` 要 `tcp_stream`，`/api/connections/scan` 要 `lan_scan`；设备不具备所需能力返回 400 `ConnectionDeviceLacksCapability`）。配对时 `tcp_stream` 发给连接器，以及**在配对请求里显式声明了它**的原生客户端（桌面/鸿蒙，已实现 TCP 流帧）；`serial` 发给连接器，以及声明了它的原生客户端（安卓，能读 USB 串口）；未声明能力的原生客户端只有 `tcp_probe` + `lan_scan`。

## 数据面：经指定设备的双向字节流

- 入口：`GET /api/connections/stream?device_id=…&service_id=…`（登录态 WebSocket）。服务须属于该设备、在当前项目内且已启用；设备离线 409。**不接受 host:port**——端点只取自服务登记的目标。
- 握手：服务端经该设备的命令通道派 `stream_open`（带 `service_id` 与登记端点），设备自己拨号并回 `stream_ready`（ok/error）；之后双方以二进制帧互换字节。
- 设备侧（`internal/deviceaccess/stream.go`）：流绑在打开时的活动会话上——会话被取代、撤销或断开时，其上的流一并结束；每设备并发流上限 4（`maxStreamsPerDevice`）、全局上限 64（`maxStreamsTotal`）；**额度制背压**：每流初始 256KB 发送/接收额度，发满就停（`stream_credit` 恢复），越额度直接关流（overflow）。服务端确认会话没人支持流（没装 stream sender）返回 `ErrUnsupportedCommand`。
- 连接器侧（`cmd/connector/stream.go`）：收到 `stream_open` 才拨号（只拨服务端给的登记端点），`stream_ready` 后双向泵数据；`stream_close` 或对端断开即关 socket。
- **串口协议**（`protocol = serial`）：同一个 `stream_open` 帧，`protocol` 为 `serial`、`params` 带串口参数（端口路径或安卓的 `usb:{vid,pid}` + 波特率/数据位/校验/停止位/流控）。连接器用 `go.bug.st/serial` 打开端口（独占），安卓用 `usb-serial-for-android` 按 USB 三元组定位芯片；打不开时回传闭合的 `serial_*` 错误码（`serial_busy` / `serial_not_found` / `serial_no_permission` / `serial_params_invalid` / `serial_io_error`），服务端原样透出。串口服务登记时要求设备声明 `serial` 能力位（`tcp_stream`/`tcp_probe` 仍在请求时检查）。
- **消费端**：串口流挂在 Web 终端的一种标签上（`/api/terminal/serial/connect` → `sessionId` → `/api/terminal/ws?session=<id>&kind=serial`，`kind=serial` 与 `kind=ssh` 同样拒绝回落本地 shell）。串口是原始字节，没有 shell/回显/光标控制；`resize` 是空操作。
- 已知边界：没有半关闭（一端关就整条断）；**流帧实现者**：Go 连接器（TCP 与串口）、安卓（串口）、桌面与鸿蒙（TCP 流，`tcp_stream`）。串口只有连接器与安卓声明（设计 §7）。

## 连接器（`cmd/connector`，五平台可交叉编译）

- 子命令：`pair` / `run` / `status` / `unpair` / `fingerprint`。
- `run` 主动连 `ws(s)://<server>/api/connections/device/ws`（不在目标网络开入站端口），只处理 `probe`、`scan` 与 `stream_*`（数据面），不执行任意命令。收到 401 或证书指纹不符立即停止重连并提示重新配对。
- 自签名 HTTPS：`fingerprint --server https://…` 打印服务端叶证书 SHA-256（冒号大写，与设置页「证书指纹（SHA-256）」一致），用户核对后用 `pair --fingerprint` 固定；之后 HTTP 与 WS 握手都按该指纹校验，不符返回 `errFingerprintMismatch`。不给指纹时按系统根证书正常校验（自签名会被拒绝，不静默信任）。`GET /api/config/tls` 的 `fingerprint` 字段就是给这一步核对用的。
- 平台表（`internal/handler/connection_connector.go` 的 `connectorPlatforms`）是闭合集合：`linux-amd64` / `linux-arm64` / `windows-amd64` / `darwin-amd64` / `darwin-arm64`，每个平台对应固定文件名（`clawbench-connector-<platform>[.exe]`）。
- 下载：`GET /connector/` 是公开的纯 HTML 页面，`GET /api/connections/connector/release` 只列出**实际存在**的构建及 SHA256（查找固定位置：`{data-dir}/connector/` 或服务端可执行文件同目录），缺失时页面如实说明；`GET /api/connections/connector/download?platform=<枚举之一>` 只发固定文件，不拼路径（表外平台名、磁盘没有的文件、带 `..` 的路径一律 404）。`build.sh` 在 linux/amd64 宿主上交叉编译五个平台（`GOOS/GOARCH` + `CGO_ENABLED=0`），产物在仓库根目录。

## 原生客户端接入

- **桌面**：`desktop/src/main/deviceChannel.ts`（主进程持有凭据并维持 WS 通道），IPC 只暴露 `native:device-pair` / `device-status` / `device-unpair` / `device-reconnect`。凭据记录所属服务端，切换服务端只连匹配的那个（`onServerChanged`）。
- **安卓**：`DeviceChannel.java`，桥方法 `devicePair` / `deviceStatus` / `deviceUnpair` / `deviceReconnect`（`MainActivity.WebAppInterface`）；复用 `LanScan.scanJson` 扫描本机网段。
- **鸿蒙**：`services/DeviceChannelService.ets` + `pages/Index.ets` 桥（方法已加入 `harmony-bootstrap.js` 的方法清单），只连当前激活的服务端。
- 网页端不能作为设备（浏览器发不出裸 TCP），界面上的「把本机登记为设备」区在网页端显示为不可用说明。

## 审计

- 被审计的动作：`probe`（`/api/connections/test`）、`scan`（`/api/connections/scan`）、`pair`（`/api/connections/pair`）、`revoke`（`DELETE /api/connections/devices`）、`connect` / `disconnect`（设备命令通道建立/关闭，即设备上线/下线）、`stream`（`/api/connections/stream` 通过设备打开到已登记服务的数据流）。动作是闭合集合，未知值直接拒绝而不是入库。
- 每条记录含：动作、操作者（带 `X-ClawBench-MCP-Token` 的记为 `mcp`，浏览器点击记为 `user`，设备自助配对与通道上下线记为 `device`）、设备 ID、服务 ID（若有）、结果（`ok`）、一句详情（探测来源 `via=device`、扫描的 `subnet=…; devices=N`、配对的 `kind=…`、上下线的 `kind=…; generation=N` 等）与时间。**不记录任何凭据或连接内容**（测试钉住响应里不含一次性凭据）。
- 读取：`GET /api/connections/events?limit=N[&device_id=…]`（当前项目行 + `project_id=0` 的安装实例级行，按时间倒序，`limit` 上限 200）。带 `device_id` 时只返回那台设备自己的记录（面板按设备看历史用）；空值等于不过滤。
- 保留期：`deviceaccess.PruneConnectionEvents(retentionDays)` 删除超过窗口（默认 `ConnectionEventRetentionDays = 365` 天）的行；比较用 SQLite 自己的 `datetime()`，避免 `YYYY-MM-DDTHH:MM:SSZ`（RFC3339 文本）与 `YYYY-MM-DD HH:MM:SS` 混比时 `'T'` 排在 `' '` 之后一整天。服务器 60 秒的 housekeeping 循环每轮调 `deviceaccess.MaybePruneConnectionEvents()`（内部节流：6 小时最多一次）。
- 写审计是尽力而为：写失败只记日志，不让被审计的动作失败。
- 前端「设备与服务」页底部有「最近操作」区，展示最近 20 条，可按设备下拉筛选（URL 带 `device_id`），并在测试/扫描/撤销后自动刷新。

## 前端

- 左栏新增「设备与服务」页签（`web/src/plugins/connections/` + `web/src/components/connections/ConnectionsPanelContent.vue`），固定按 **网络 → 设备 → 服务** 展开：建网络、加设备、每台设备上列服务、测试/删除服务、扫描设备所在网络、撤销设备、本机配对区。
- 同一页还有三个区块：
  - **添加连接器**：选网络 → 点「生成配对码」→ 页面给出一次性配对码（含到期时间）与可直接复制的 `clawbench-connector pair --server … --code …` 命令，并链接到服务端托管的 `/connector/` 下载页。浏览器自己不会被当成连接器配对。
  - **把本机登记为设备**（仅桌面 / 安卓 / 鸿蒙原生宿主可见）。
  - **最近操作**（审计）。
- 扫描候选有两种落库方式，**都要用户显式动作**：点候选项只预填该设备的服务表单（草稿按设备隔离）；或勾选多个候选项后点「登记所选的 N 个服务」一次提交（每个候选一个 `POST /api/connections/services`，遇到错误停下并显示服务端给的原因，已成功的那几条清除勾选）。新的扫描结果会清空上一次的勾选。
- 旧的「端口映射」页签与七个 `proxy` MCP 工具语义不变（仍操作服务端全局映射表）。

## MCP 工具（`proxy` 分组，共 8 个新工具）

`list_networks`、`list_devices`、`list_device_services`、`register_device_service`、`update_device_service`、`delete_device_service`、`scan_device_network`、`test_device_service`。所有新工具都要求显式 `device_id` / `service_id`；`scan_device_network`、`register_device_service`、`delete_device_service` 与撤销设备需要用户确认（`internal/confirm/rules.go`），只读与测试不弹。

## 已知未做（不要当成已有）

1. 双向字节流已实现（`/api/connections/stream`，经指定设备到已登记服务），但没有 SSH 终端、HTTP 代理或通用本地映射；流没有半关闭语义。
2. 连接器五个平台的构建都能由 `build.sh` 交叉编译出来，但「已发布」取决于部署时把文件放进 `{data-dir}/connector/`（未放则下载页如实显示缺失）；没有图形化的首次证书信任引导；鸿蒙对自签名服务端尚未做参数化指纹 pin（只有系统默认校验）。
3. 安卓有离线编译 + JVM 单测；鸿蒙只有 Node 静态守卫，未在真机验证；两者都未做真实配对端到端（服务端 + 真实连接器的端到端已验证）。
4. 审计覆盖探测/扫描/配对/撤销/设备上线/下线，可按设备筛选，并有 365 天保留期清理；但**没有跨设备的批量扫描**（批量登记只在单台设备的扫描结果里生效）。
