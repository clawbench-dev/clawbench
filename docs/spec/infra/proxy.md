# 代理注册表（端口映射）

代理注册表（`ProxyRegistry`，进程内单例 `portregistry.ProxyService`）管理全部端口映射：注册、分配监听端口、健康检查、`allowed_ports` 白名单与保留端口判定，以及按映射类型驱动转发。

一条映射有两个维度决定谁在哪里监听、谁去拨目标：

| 维度 | 取值 | 含义 |
|---|---|---|
| `direction` | `forward`（`ssh -L`） | 客户端本地监听；服务端按客户端请求去拨目标（h2 `/api/tunnel/stream?host=&port=` 或 SSH `direct-tcpip`） |
| | `reverse`（`ssh -R`） | **服务端在 `127.0.0.1:{localPort}` 监听**；连进来后交给对端去拨其本机目标 |
| `targetKind` | `local`（默认） | 反向的对端是本机客户端：客户端经隧道自行申请绑定（SSH `tcpip-forward` / h2 控制流 `bind` + 客户端认领），服务端只负责配对转发 |
| | `bridge` | 反向的对端是某台已登记桥接器（`deviceId`）：**服务端自己绑端口**，接受连接后经设备命令通道直推 `stream_open`，字节双向搬运；正向时反过来——**桥接器自己绑端口**（服务端发 `listen` 命令），每收到一条连接就经设备通道回一条 `stream_open`，服务端去拨映射的目标 |

`protocol` 是**目标类型**，只有两个取值：`tcp`（普通 TCP 端点，默认；旧的 `http` / `https` / `ssh` 与任何未知值都按 `tcp` 存）与 `serial`（设备 UART）。`port` / `localPort` / `host` 的含义随方向翻转（见 [SSH 隧道](ssh-tunnel.md) 的方向语义表）；`serial` 目标没有 TCP host/port（`port` 固定 0）。映射作用域固定全局（无 `project_id`）。

**目标说的是 HTTP / HTTPS 还是 SSH 不写在映射上**，而是按需探测并缓存（`detectedProtocol`）：
- `POST /api/proxy/ports/detect-services` 探测所有启用且非 `serial` 的映射目标，返回 `{services: {"<localPort>": "http"|"https"|"ssh"|""}}`；按目标地址缓存，已探测过的不再拨号。
- 探测顺序（`internal/portregistry/detect.go`）：先读对端主动发来的问候（`SSH-` → ssh、`HTTP/` → http），再试 TLS 握手（成 → https），最后发一次 `HEAD / HTTP/1.0`（回 `HTTP/` → http）；都不像则是空串（按普通 TCP 显示）。正向映射的目标从服务端拨 `host:port`；反向映射的目标在对端，服务端从该映射自己的回环监听口 `127.0.0.1:<localPort>` 探测。
- 探测结果只驱动两件事：界面上的协议徽标 / 是否给「打开」按钮（ssh 不给），以及「打开」/「复制服务器侧地址」拼 `http://` 还是 `https://`；**不影响转发行为**——字节怎么搬与 `protocol` 无关。它也决定正向非 localhost 目标的 HTTP 反向代理连后端用 http 还是 https（探测到 https 后重同步）。
- 前端在打开映射面板时调一次 `detect-services`（`usePortForward.detectMappingServices`），不参与轮询；失败就按普通 TCP 显示。点刷新按钮时带 `{force: true}` 强制重探（目标从不可达变可达后能拿到徽标）；删除或修改映射会清掉旧目标地址的缓存条目。

## 一条映射的规则

- **创建与来源（`source`）**：每条映射带 `source`：`manual`（用户创建，常驻直到删除）或 `auto`（客户端替用户补建，空闲 30 分钟后由服务端回收）。自动创建的两条路径：聊天里点 localhost 链接（`usePortForward.ensurePortRegistered`）与内置浏览器打开本机地址时横幅点「建立映射」（`useLocalhostAnnotation` / `BrowserPanel`，安卓在 `BrowserActivity`）。**空闲 = 没有打开中的转发连接 且 距上次活动已满 30 分钟**（两半都要成立：长连接页签永远不算空闲，连接刚断也还要再等满一个窗口）。时钟从**注册**开始，并在每次重注册同一条映射、每个连接开、每个连接关时刷新。连接活动由两条数据面分别上报 `BeginForwardConnection`（SSH `handleDirectTCPIP`、h2 `TunnelStream`）；连接闭包按 `*portActivity` 记录而非按本地端口记录，改绑（`RebindPort`）后仍能正确减计数。来源单向升级：手动注册/编辑同一条会把 auto 升为 manual，auto 永不降级 manual。回收后广播 WS 事件 `port_mapping_reclaimed`（`data: {localPorts: number[]}`），客户端据此卸掉本地监听并刷新列表。重启从 DB 恢复的 auto 条目重新给一个完整空闲窗口（使用痕迹只在内存，否则一启动就全被回收）。反向映射不参与回收。`browser_navigate` 打开服务端本机地址那条路不自动建映射（地址原样交给客户端）。
- **校验**（`MappingInput` → `normalizeMappingInput`）：
  - `targetKind=bridge` 需要 `deviceId` 非空（两个方向都行）；`targetKind=local` 忽略 `deviceId`。
  - `protocol=serial` 必须是 `direction=reverse` + `targetKind=bridge`，且带合法串口规格（`port` 路径或安卓 `usb{vid,pid,serial}`，波特率 50–4000000、数据位 5–8、校验 none/even/odd、停止位 1/2、流控 none/rtscts/xonxoff）；缺省值 115200 8N1 none、保持 60 秒。带 `serial` 但协议不是 serial 直接拒绝。
  - 去重身份：`(direction, targetKind, deviceId, port, host)`，serial 再拼串口目标 `Key()`（不同桥接器上的同一 `host:port` 是两条不同目标）。重复提交返回已分配的 `localPort`（不改名称与协议）。
  - **桥接器设备能力位**（`checkBridgeDevice`，注册与修改都查）：`deviceId` 必须指向一台存在、未撤销的设备（否则 `ErrBridgeDeviceNotFound`），且声明对应能力位（否则 `ErrBridgeNeedsCapability`）：正向需 `tcp_listen`（桥接器自己开监听）、反向需 `tcp_stream`（桥接器拨目标）、串口需 `serial`。`startBridgeForwardLocked` / `startBridgeLocked` 启动监听器前再查一次，不满足则不启动、`active` 保持 false（覆盖从库里恢复的映射与设备重连后能力位变了的场景）。HTTP 侧映射成 400 `ConnectionDeviceLacksCapability` / 404 `ConnectionDeviceNotFound`。
- **监听端口分配**：正向偏用目标端口；反向由 `allocateServerPort` bind-then-close 探测 OS，跳过保留端口（服务端主 HTTP 端口与 SSH 端口），并必须落在 `allowed_ports` 内，否则拒绝创建。正向映射改目标端口时可能改分配 `localPort`；反向 `localPort` 固定不动。客户端本地端口被占时经 `POST /api/proxy/ports/rebind` 回写新端口。新增时请求体可用 `localPort` 指定监听端口（0=自动）：已注册、越出 `allowed_ports`（仅反向）、命中保留端口或无法绑定时直接报错，不会自动改分配。
- **`allowed_ports` 只管服务端自己监听的端口**：反向映射的 `localPort`（本机反向、桥接器反向、串口映射一致）。正向目标端口与桥接器目标端口只是被拨号，不受白名单限制。`SetAllowedPorts` 会把越界的反向映射直接移除；隧道侧 `tunnel.PortGuard.ReverseBindDenied` 与 SSH `reverseBindAllowed` 在绑定前再做一次白名单 + 保留端口检查。
- **`active`**：正向 = 服务端探测目标可连；正向+桥接器 = 设备确认自己已在监听（`startBridgeForwardLocked`）；本机反向 = 服务端监听端口是否已被隧道客户端绑定（`SetReverseBound`）；反向+桥接器 = 服务端自己的 loopback 监听器是否在跑（`startBridgeLocked` / `stopBridgeLocked`）。
- **`enabled`**：用户启停；停用即停转发（条目保留）。

## 转发实现

### 正向与「对端 = 本机」的反向（走隧道）

- 正向：客户端本地监听，每 accept 一条连接就开一条隧道流（`POST /api/tunnel/stream?host=&port=` 或 SSH `direct-tcpip`），服务端拨目标并中继。非 localhost 目标的转发会额外起 HTTP 反向代理重写 `Host` 头（仅正向 local 目标）。
- 本机反向：客户端经隧道申请绑定服务端端口（SSH `tcpip-forward` / h2 控制流 `bind` + 令牌认领）；服务端监听并由隧道转给该客户端去拨目标。h2 保留「挂起 + 单次 token + 客户端认领」。
- 两条隧道共用同一份白名单 / 保留端口 / `SetReverseBound` 面，详见 [SSH 隧道](ssh-tunnel.md)。

### 桥接器映射（服务端自己绑 + 直推设备通道）

- 服务端 `net.Listen("127.0.0.1", localPort)`（只绑回环，不暴露到局域网），监听器起来后 `active=true`。
- 每 accept 一条 TCP 连接：经 `deviceaccess.Broker.OpenStream` 向 `deviceId` 发 `stream_open`（目标 `host`/`port` 或串口参数来自映射本身），桥接器拨号回 `stream_ready` 后双向搬运字节；流受设备通道额度背压。设备流并发上限每设备 64、全局 512。

### 正向 + 桥接器（桥接器自己绑，`tcp_listen` 设备命令）

`direction=forward` + `targetKind=bridge` 是上面那种的镜像：**端口开在桥接器那侧，目标是服务端所在网络里的地址**。

- 服务端给该设备发 `listen {port}`（设备命令，需要能力位 `tcp_listen`：独立桥接器与桌面端声明，安卓/鸿蒙不声明），设备 `net.Listen("127.0.0.1", port)`，回 `ok`。
- 设备每 accept 一条连接就发 `stream_open {stream_id, port}`（**设备 → 服务端**；服务端从不接受设备指定的目标地址），服务端按 `(device, 监听端口)` 找映射、用 `broker.OpenInboundStream` 回 `stream_ready {ok}`，然后自己拨映射的 `host:port` 并双向搬运（`InboundBridgeStream.Run`）。
- 设备重新连上（服务端重启、断线重连）时 `deviceaccess.AddAttachHook` 触发 `handleDeviceAttach`，对所有 `forward+bridge` 映射重发一次 `listen`；设备断开时这些映射的 `active` 清成 `false`。删除/停用/改映射会发 `unlisten`。
- 服务端**不监听**这类映射的端口，所以健康检查不对它拨号；`allowed_ports` 也不管它（白名单只约束服务端自己监听的端口）。
- 端口不可用时不静默断：接受连接后写**一行固定格式的错误行**再立刻关闭：

  ```text
  !CLAWBENCH! {"code":"serial_busy","message":"串口被占用"}
  ```

  `code` 是闭合集合：`serial_busy`（串口被占用）/ `device_offline`（设备不在线）/ `target_missing`（映射不存在或目标缺失）/ `mapping_disabled`（映射已停用）/ `stream_overflow`（并发流过多）/ `internal`（内部错误）；`message` 是给人看的中文句子。前缀 `!CLAWBENCH! ` 定死，程序按前缀识别。

### 串口映射（`protocol=serial`）

- 形态固定：`direction=reverse` + `targetKind=bridge` + 合法 `serial` 规格，服务端在 `127.0.0.1:{localPort}` 监听，连进来经桥接器打开串口并搬运原始字节。
- **独占一条连接**：同一时刻只服务一个客户端；第二条连接接受后立即回错误行 `serial_busy` 再关闭（不排队、不共享）。
- **断开后保持打开 `keepSecs`（默认 60 秒）**：服务端保留那条设备流不关，窗口内新客户端接入同一流（复用已打开的串口，避免动 DTR 让单片机复位）；期间设备来的字节进有界环形缓冲（64KB，超出丢最旧），新客户端连上时先补发；超时无人用才真正关流。
- 终端里的串口标签经 `POST /api/terminal/serial/connect`（body `{local_port}`）连 `127.0.0.1:<local_port>`，像普通 TCP 客户端一样读写原始字节（无 shell/回显/光标控制）。
- 测试映射：`POST /api/connections/test` 对串口映射返回 400（没有 TCP 目标）。

## 健康检查与端口探测

- **健康检查**：注册表启动 5 秒循环检查转发端口；正向探测目标可用性，本机反向跳过拨号（由 `SetReverseBound` 驱动），桥接器映射由自身监听器驱动。
- **端口自动检测**：`GET /api/proxy/detect` 并行探测常用端口（有界并发 + 收紧超时，单请求内并行 + 信号量封顶全局并发），返回监听端口及协议/进程信息，供 UI 扫描抽屉展示；探测失败必须展示错误而非静默空结果。
- **本机监听端口**：服务端自己这台机器走 `GET /api/proxy/detect`；桥接器（独立桥接器或桌面客户端）自己这台机器走 `POST /api/connections/devices/listen-ports`（设备通道 `listen_ports`，需能力位 `port_scan`）。两边的检测与端口分类共用 `internal/localports`（服务端与桥接器同一份 Go 代码；桌面端在 `desktop/src/main/localPorts.ts` 有一份等价的 Node 实现）。安卓与鸿蒙客户端受系统限制读不到本机套接字表，不声明 `port_scan`。**局域网扫描**见下。

## 路由一览

| 路由 | 说明 |
|---|---|
| `GET/POST/PUT/DELETE /api/proxy/ports` | 列表 / 新增 / 更新 / 删除（DELETE `?port=<localPort>`）；请求体含 `direction` / `targetKind` / `deviceId` / `serial` / `localPort`（可选）；列表每项带 `detectedProtocol` |
| `POST /api/proxy/ports/detect-services` | 探测映射目标说的是 http/https/ssh（按需 + 缓存） |
| `PUT /api/proxy/ports/enabled` | 启停（`{localPort, enabled}`） |
| `POST /api/proxy/ports/rebind` | 改绑本地监听端口（`{localPort, newLocalPort}`） |
| `GET /api/proxy/detect` | 服务端本机监听端口检测 |
| `POST /api/proxy/lan-scan` | 扫描某台机器所在网段（`{where: server\|client, cidr}`） |
| `POST /api/proxy/lan-scan-result` | 客户端交回代扫结果 |
| `GET /api/proxy/lan-interfaces` | 本机可扫描的网卡 |
| `GET/POST/DELETE /api/connections/*` | 桥接器列表/配对码/配对/扫描/本机端口/测试/设备通道/下载，见 [连接管理](../features/connection-manager.md) |

## 局域网设备扫描

端口映射面板里扫描入口跟着卡片走：**服务端卡片**（服务端自己这台机器）有两个按钮——扫描本机端口（`GET /api/proxy/detect`）与扫描本机网段（`/api/proxy/lan-scan`，`{where:'server', cidr}`）；**桥接器卡片**展开区有两个按钮——扫描本机端口（`POST /api/connections/devices/listen-ports`，`{device_id}`，设备通道 `listen_ports`，只需在线且声明 `port_scan`，不弹选网卡）与扫描局域网（`POST /api/connections/scan`，`{device_id, cidr?}`，请**那台桥接器**扫）。两个取网段的扫描按钮不直接扫：先弹网卡选择（`ProxyInterfacePickerModal`）——服务端列 `GET /api/proxy/lan-interfaces`，桥接器经 `POST /api/connections/devices/interfaces` 让设备上报 `list_interfaces`；列表里每张网卡一行（默认选中标 `default` 的那张），末尾一行「这台设备的所有网卡（逐个扫、结果合并）」（传空 `cidr`）；**不提供手填网段**，网卡列表就是说能得到的东西。选定后才发扫描请求；抽屉里的「重新扫描」沿用上次选的网段、不再弹（没有上次则先弹）。扫描抽屉本身不再有来源分段，由打开它的按钮决定模式。

**只做 TCP 连接探测**：从网卡算出网段（`a.b.c.0/24`），对每个地址并发试一批常见端口（`internal/lanscan/ports.go` 固定清单，四端共享语料 `internal/lanscan/testdata/ports_corpus.json`），连上即认为那台设备开着这个服务；不在已知非 HTTP 表里的端口再做一次 TLS 握手分 http / https。总时长封顶 15 秒，到点返回部分结果并标 `truncated`；宽于 /24 的网段只打前 254 台。

**谁去扫**（`POST /api/proxy/lan-scan` 的 `where`）：

| `where` | 谁执行 | 路径 |
|---|---|---|
| `server`（默认） | 服务端自己（`lanscan.Scan`） | 同步返回 |
| `client` | 一台在线客户端 | 推 WS 事件 `lan_scan_command` → 客户端扫 → `POST /api/proxy/lan-scan-result` 交回；等待上限 30 秒 |

桥接器扫描（`POST /api/connections/scan`）只派发给指定的那台设备（不替代可选在线客户端），设备需声明 `lan_scan` 能力；同一时刻全局与每设备各只允许一轮（`deviceaccess.ScanGate`），并发请求 409。设备自行校验网段属于其网卡（`lanscan.ValidateCIDR` 等）。

**只允许本机某张网卡的网段**：不接受手填任意网段（界面也不给填，只从设备自己上报的网卡列表里选）。`cidr` 为空串表示「这台设备的所有网卡」（返回结果里 `subnets` 列出实际扫过的网段，`subnet` 保留第一个）；结果里同一 IP 的端口合并去重，`scanned` 相加，`truncated` 取或。扫描结果只留在界面上（不落库、不缓存）；用户点候选只预填建映射表单（反向；服务器本机预填 local，桥接器候选预填该桥接器 + ip + port），已映射的候选置灰不可点。

**四端各一份实现 + 一份共享语料**：

| 端 | 实现 | 测试 |
|---|---|---|
| 服务端 | `internal/lanscan/`；本机监听端口在 `internal/localports/`（服务端与独立桥接器共用） | `go test ./internal/lanscan/... ./internal/localports/` |
| 桌面 | `desktop/src/main/lanScan.ts`；本机端口在 `desktop/src/main/localPorts.ts` | `desktop/src/main/lanScan.test.ts`、`localPorts.test.ts` |
| 安卓 | `LanScan.java` | `LanScanTest.java` |
| 鸿蒙 | `models/LanScanPolicy.ts` + `services/LanScanService.ets` | `harmony/tests/lan-scan.test.mjs` |

已知端差异：鸿蒙端没有「对已连上的 socket 继续做 TLS 握手」的原语，除已知非 HTTP 端口外一律记 http（其余三端分 https）。AI 侧的 `scan_lan_devices` 工具走 `POST /api/proxy/lan-scan`（每次要用户确认）；`scan_device_network` 走 `POST /api/connections/scan`。两张确认卡都写明扫哪个网段、由谁扫，并带危险提示（会向网段内地址发起 TCP 端口探测，可能触发安全策略告警）。

## 前端（端口映射面板）

- 左栏只有「端口映射」页签（「设备与服务」页签已删除）；页签恒定显示，隧道相关部分（传输方式标签、正向与「本机反向」映射）按隧道可用性隐藏，桥接器列表与桥接器映射不依赖隧道。当前传输方式（SSH / HTTP/2）是标题栏里跟在「端口映射」标题后的一枚小胶囊标签（`.proxy-transport-tag`，不再是正文里单独一行）。**页面上没有隧道状态横幅**：失败原因（认证失败 / 服务器不可达 / 主机密钥变更 / 端口无响应）写在每条映射卡片的状态圆点下方那一行 `.port-alert` 里（停用的、桥接器映射、以及对端离线或已可用的那条不写）。
- 页内四个独立 Tab：**映射**（默认，第一个）/ **服务端** / **客户端**（原生自动登记）/ **桥接器**（独立配对），映射、客户端、桥接器带数量；没有「最近操作」审计区块（审计已去掉）。
- **服务端 Tab**：只有一张常驻卡片「Clawbench 服务端」（卡头最左是 `Server` 图标；永远在线、不能删除、没有重连按钮；**不折叠，内容始终展开**）。内容：固定能力（扫描本机端口 / 局域网扫描）、两种扫描各一份结果摘要 +「查看结果」（打开扫描抽屉对应模式）、已有映射只列正向映射（最多 3 条 +「等 N 条」，没有时整行隐藏）。**两个扫描按钮在卡片底部一行、靠右**（与客户端 / 桥接器卡片同一布局；**纯图标按钮**，和映射卡片操作行同一种独立图标样式 `.icon-btn.icon-btn--lg`：无边框无底色、28dp 方形，放大镜 / 雷达图标，文字只在 `title` / `aria-label` 里）：扫描本机端口 → `GET /api/proxy/detect` 直接扫；扫描本机网段 → 先弹选网卡 `ProxyInterfacePickerModal`，列出 `GET /api/proxy/lan-interfaces`，选定后再 `POST /api/proxy/lan-scan` `{where:'server', cidr}`。服务端 Tab 没有页面底栏；卡片里没有说明文字块。
- **客户端 Tab**：只列原生客户端（`kind != connector`，且过滤掉 `revoked`；自动登记；无页脚动作；空状态一句话）；**桥接器 Tab**：只列独立桥接器（`kind = connector`；底部动作 桥接器下载页 `/bridge/` + 添加桥接器生成配对码）。两张卡片的共同内容：卡头最左的类型图标——桌面客户端 `Monitor`、移动客户端 `Smartphone`（按 `platform` 判断：`android*` / `harmonyos*` / `ios*` 算移动端）、独立桥接器 `Router`；在线时图标着色、离线时变灰。**卡片不折叠**（卡头是普通一行，不是按钮、没有箭头）：能力位（中文显示，原始标识在 `title` 里）、两种扫描各一份结果摘要 + 「查看结果」抽屉（本机端口进 `bridgePorts` 模式：单个分组 = 桥接器名，每行端口 + 进程名）、已有映射（最多列 3 条 + 「等 N 条」；**没有映射时整行隐藏**）、**卡片底部一行操作，全部靠右，全部是纯图标按钮**（`.icon-btn.icon-btn--lg`，与映射卡片操作行同一种独立图标样式：无边框无底色、28dp 方形，文字只在 `title` / `aria-label` 里）：扫描本机端口（放大镜图标；离线/无 `port_scan` 时禁用，**禁用原因不放可见文字**，只在鼠标悬停时用 `v-tip` 提示——按钮外裹一层 `span` 作锚点、禁用按钮 `pointer-events: none`，可用时提示按钮名）、扫描局域网（雷达图标；离线/无 `lan_scan` 时禁用，悬停提示原因）、重连（`POST /api/connections/devices/reconnect`，刷新图标按钮，`title` 写说明；**仅在线时显示**，离线时设备会自己重拨）、删除（垃圾桶图标，`DELETE /api/connections/devices`，二次确认；客户端与桥接器都有——删掉的客户端下次连上来会重新出现，桥接器凭据作废要重新配对；**两者口径一致：名下还有映射时确认框列出条数与名字，确认后设备与这些映射一并删掉**，映射不会随客户端重新出现）。卡片里没有说明文字块，也没有「离线 / 不支持」这类可见提示行。
- **映射 Tab**：添加映射、清空全部（扫描入口已收进服务端卡片与桥接器卡片）；映射卡片上下四段：头部图标 + 状态圆点 + 名字 + 启停开关（顺序与服务端 / 桥接器卡片一致，状态只画圆点、文字放 `title`）；核心区左右两块「从哪里访问 → 连到哪里」（正向：这台设备的 `127.0.0.1:{localPort}` → Clawbench 服务端上的 `{host}:{port}`；反向：Clawbench 服务端的 `127.0.0.1:{localPort}` → 这台设备或某台桥接器上的目标，桥接器就写在目标那台设备的名字里并带在/离线状态点，离线时该行标红；设备列表加载成功后**列表里找不到的设备按离线算**，只有列表还没拿到时才回落到映射自己的 `active`），中间箭头表示数据流向（反向用紫色），协议标签（TCP / HTTP / HTTPS / SSH / 串口）就挂在箭头下面；串口规格 + 「独占 1 条 · 保持 Ns」小标签另排一行（仅串口映射）；底部操作 打开（仅正向；串口是开终端）/ 复制服务器侧地址（反向）/ 重连 / 编辑 / 测试（仅正向与桥接 TCP）/ 删除。作用域不展示。
- **扫描结果抽屉**：顶部搜索（IP/端口，服务器本机还搜进程名）+「只看未映射」；按设备分组默认折叠；端口是 chip 网格，已映射置灰；每设备默认 24 个 chip、默认 12 台设备，超出给「显示全部 / 其余」；计数行常驻；结果 `truncated` 显示提示。
- **添加映射表单顺序**：名字（最前） → 方向（选项文案「让外部网络访问服务端」/「让服务端访问外部网络」，旁边有「看例子」按钮打开两个方向的示意图弹窗 `ProxyDirectionExamplesModal`） → 桥接设备（一个 `MenuSelect`：第一项是这台设备（标「本机」标签），后面是全部客户端/桥接器，行内左侧状态圆点绿=在线红=离线、名字后带「客户端」/「桥接器」标签；选这台设备 = `targetKind=local`，选设备 = `targetKind=bridge` + `deviceId`） → 选了设备时选目标 → 目标类型 tcp/serial（两个方向都显示，不再有协议提示）→ 目标主机（单独一行，说明在下方提示块）→ 目标端口（单独一行，说明在下方提示块）→（serial）串口路径/USB、波特率/数据位/校验/停止位/流控/保持秒数（显示独占与复位提示）→ 监听端口（反向是服务端监听；正向+设备是设备监听；可选，留空自动分配）→ 编辑时方向与本地端口锁定提示。说明文字一律放在字段下方的 `.map-info-banner` 提示块里，不写在 label 内。

## 其它

- **CORS 代理**：`/api/openapi-proxy` 为 Swagger UI "Try it out" 转发 API 请求，绕过浏览器 CORS；仅转发 HTTP/HTTPS、过滤 hop-by-hop 头；生产可设 `AllowLocalProxy=false` 阻止私有 IP（防 SSRF），DNS 重绑定在 TCP dial 阶段二次校验。
- **支持自签名证书**：HTTPS 目标跳过证书校验（开发环境常见自签名证书）。
- **传输方式**是服务端配置项（`port_forward.transport`，默认 `h2`）：`ssh` 时监听 SSH 端口并让 h2 端点 503；`h2` 时不监听 SSH 端口、转发走主端口。客户端从 `/api/ssh/info` 的 `transport` 跟随。详见 [SSH 隧道](ssh-tunnel.md)。
- **面板刷新**按「打开」而非「挂载」触发（`v-show` 保活）；隧道不健康时的轮询（5/15/30/60s 退避）会重读列表，但**只有首次加载（列表还是空的时候）才显示骨架屏**，已渲染的列表原地换数据，不再闪一下。
