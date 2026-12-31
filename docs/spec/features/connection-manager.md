# 连接管理（桥接器设备通道）

「桥接器」是能替服务端执行网络动作的一端：服务器所在的本机 + 每个连着服务端的原生客户端（桌面 / 安卓 / 鸿蒙）**自动登记**为桥接器，另有独立部署、用配对码登记的桥接器（`cmd/bridge`）。桥接器让服务端按稳定设备 ID 通过一条命令通道派发命令：TCP 探针（`probe`）、局域网扫描（`scan`），以及反向映射/串口映射的字节流（`stream_*`）。

> 旧的「网络 → 设备 → 服务」模型已整体退役：没有网络层、没有服务表、没有审计表与「最近操作」区块。一条端口映射**就是**目标登记（见 [代理注册表](../infra/proxy.md)）；`/api/connections/networks`、`/api/connections/services`、`/api/connections/events`、`/api/connections/stream` 均已删除。

## 数据模型（`connection_devices`）

安装实例全局，不属于任何项目：

| 列 | 说明 |
|---|---|
| `id` | 稳定设备 id（服务端随机生成，**不是** WS `client_id`） |
| `name` / `platform` | 显示名 / 平台标识。`name` 是纯显示标签：用户可在界面上改（`PUT /api/connections/devices`），改过之后 `name_customized=1`，设备重连时上报的名字不再覆盖它；没改过时用设备上报的默认名（原生客户端：桌面 `os.hostname()`、安卓系统设备名/厂商+机型、鸿蒙设备名/机型；独立桥接器：配对时 `--name`，未填用 `os.Hostname()`，每次重连也会上报当前主机名作为默认值） |
| `kind` | `native`（服务器本机 + 原生客户端，随登录会话自动登记，删掉后下次连上来会自动重新出现）/ `connector`（独立桥接器，配对码登记，删掉后凭据作废、要重新配对） |
| `capabilities` | 能力位闭合集合：`tcp_probe`（端口探测）/ `lan_scan`（局域网扫描）/ `port_scan`（扫描本机端口）/ `tcp_stream`（端口转发）/ `tcp_listen`（开放监听端口）/ `serial`（串口）；界面与报错里显示中文名。`port_scan` 只有能读本机套接字表的设备才声明：独立桥接器（配对时默认授予）与桌面客户端（自报）；安卓/鸿蒙客户端与 `kind=native` 不声明它的配对一律拿不到（系统限制）。`tcp_listen` 表示设备能按服务端命令在本机开监听（正向+桥接器映射）：独立桥接器与桌面端声明，安卓/鸿蒙不声明 |
| `credential_hash` | 独立桥接器一次性凭据的 SHA-256（明文只在颁发时返回一次；native 行为空串） |
| `local_id` | 原生客户端自带的稳定本机 ID（唯一部分索引 `WHERE local_id != ''`；独立桥接器为空串） |
| `name_customized` | 1 = 名字是用户在界面上改过的；设备重连上报的名字只作为默认值，不再覆盖（`ReportDeviceName` / `EnsureNativeDevice` 都检查这一列） |
| `generation` / `revoked` | 删除时 generation 加一、`revoked=1`，旧代次立即失效；`native` 重连时 `EnsureNativeDevice` 把 `revoked` 清回 0，同一行（同一个 id）重新出现 |
| `last_seen_at` | 最近联系时间（在线状态以活动命令通道为准，不是心跳时间） |

在线状态 = `deviceaccess.Broker` 上存在该设备的已认证命令通道（`IsOnline`）。设备删除/连接被取代后通道立即断开；设备上的流随之结束。设备流上限每设备 64 条、全局 512 条（`deviceaccess.stream.go`），带额度背压（`stream_credit`）。

## 认证与登记

- **原生客户端（自动桥接器）**：连接 `/api/connections/device/ws` 时带登录会话 Cookie + 查询参数 `local_id`（可选 `name` / `platform` / `capabilities`，逗号分隔）。服务端 `EnsureNativeDevice` 按 `(local_id, kind=native)` 登记或更新（用户删过的那一行在重连时 `revoked` 清回 0）；不需要配对码。
- **独立桥接器（配对）**：
  - `POST /api/connections/pairing-codes`（登录态，body 可空）签发 10 分钟、单次使用、只存内存的配对码（`{code, expires_at}`，形如 `ABCD-EFGH-IJKL-MNOP`）。请求走 HTTPS 且**当前监听器所用证书是自签名**时，额外返回 `fingerprint`（进程启动时 `handler.SetServingTLSCert` 记下的叶证书 SHA-256，与设置页同值；不读磁盘上可能已换但未重启生效的新证书）；「添加桥接器」把 `--fingerprint` 拼进一键复制的命令，桥接器自己按该指纹校验，不用人工比对。纯 HTTP 或 CA 证书不返回。
  - `POST /api/connections/pair`（公开，按 IP 限流 10 次/分钟突发 5）用码换稳定设备身份与一次性凭据（32 字节 hex，只存 SHA-256）；配对码消费即作废。请求可带 `name` / `platform` / `kind`（缺省 `connector`）/ `capabilities`。
  - 之后用 `Authorization: Bearer <凭据>` 连通道 / 调心跳；凭据由桥接器自己保存（`~/.clawbench-bridge/config.json`，0600，可用 `CLAWBENCH_BRIDGE_CONFIG` 改路径）。**凭据从不回传给网页渲染层**。
- 粘贴旧版配对凭据的 native 记录不作为身份来源：原生客户端一律带 `local_id` 自动登记。

## 命令通道（`/api/connections/device/ws`）

- 认证：`Authorization: Bearer <设备凭据>`（独立桥接器）或 登录会话 Cookie + `local_id`（原生客户端）。失败 401；native 的 `local_id` 不合法 400。
- 以稳定设备 ID 为键保存当前活动连接（`Broker`）：**新连接取代旧连接**，旧连接待答命令直接失败；只向该设备自己的连接发命令，绝不广播给「任意在线客户端」。
- 命令：`probe`（3 秒 TCP connect，映射的 `host`/`port`）、`scan`（可选 `cidr`，由设备自己校验网段；空串 = 所有网卡逐个扫并合并）、`list_interfaces`（只读，设备自己枚举网卡，供界面先选网卡）、`listen_ports`（只读，设备自己读本机套接字表，列出监听中的 TCP 端口 + 进程名 + 协议分类，需 `port_scan`；服务端与独立桥接器共用 `internal/localports`，桌面端在 `desktop/src/main/localPorts.ts` 有一份等价实现）、`stream_open`（协议 `ssh` 对 TCP 端点拨号 / `serial` 打开串口，带 `params`）/ `stream_ready` / `stream_data` / `stream_close` / `stream_credit`。设备侧实现者：桥接器（TCP 与串口）、安卓（串口）、桌面与鸿蒙（TCP 流）。
- 设备不支持的协议/能力位未声明时拒绝，不会静默假装成功。

## 面向桥接器的 HTTP 接口

| 接口 | 说明 |
|---|---|
| `GET /api/connections/devices` | 列出全部桥接器（含 `local_id`、能力位、在线、撤销状态、`name_customized`） |
| `PUT /api/connections/devices` | `{device_id, name}`：改显示名（纯标签，不碰 id/凭据/映射/通道），并置 `name_customized=1` 让重连上报不再覆盖；name 空或超 100 字符 400、不存在 404。桥接器卡片标题旁的铅笔按钮调用 |
| `DELETE /api/connections/devices?device_id=` | 删除设备（`native` 与 `connector` 都可删）：`revoked=1`、`generation+1` 并立即断开通道；**指向它的端口映射一并注销**（响应里 `removed_mappings` 列出被删的监听端口），否则那条映射后面再没有设备、反向桥接映射的服务端监听还会一直报可用。不存在 404。`native` 下次重连自动回来（映射不会），`connector` 凭据作废 |
| `POST /api/connections/devices/reconnect` | `{device_id}`：断开该桥接器当前命令通道令其重拨（不删除、不作废凭据）；桥接器卡片上的刷新图标按钮调用。缺失 400、不存在/已撤销 404 |
| `POST /api/connections/devices/interfaces` | `{device_id}`：经设备通道 `list_interfaces` 让该设备上报自己的网卡（`{name, ip, cidr, default}`）；只读、不扫描。缺 `lan_scan` 400、不存在/已撤销 404、离线 409 |
| `POST /api/connections/devices/listen-ports` | `{device_id}`：经设备通道 `listen_ports` 让该设备列出自己本机监听中的 TCP 端口（`{port, protocol, processName}`）；只读、只读它自己的套接字表，不弹选网卡、不需要扫描闸门。缺 `port_scan` 400、不存在/已撤销 404、离线 409 |
| `POST /api/connections/scan` | `{device_id, cidr?}`：只派发给指定桥接器 `scan`（`cidr` 空串 = 该设备所有网卡所在网段，结果合并）；缺 `lan_scan` 400、不存在/已撤销 404、离线 409、已有扫描 409（`ScanGate` 全局/每设备各 1 轮）。结果只是候选、不落库，用户点选后建映射 |
| `POST /api/connections/test` | `{local_port}`：按映射目标测 TCP 连通性。桥接器 TCP 映射经设备 `probe`（响应 `via: "device"`）；本机正向映射由服务端自己拨（`via: "server"`）；本机反向映射 / 串口映射返回 400 |
| `POST /api/connections/pairing-codes` / `POST /api/connections/pair` | 见「认证与登记」 |
| `GET /api/connections/device/ws` | 命令通道（WebSocket） |
| `POST /api/connections/device/heartbeat` | 独立桥接器心跳（Bearer） |
| `GET /api/connections/bridge/release` / `download` | 公开的桥接器下载清单与固定文件下载（旧 `/api/connections/connector/*` 与 `/connector/` 已改名） |

## 独立桥接器（`cmd/bridge`，五平台可交叉编译）

- 子命令：`pair` / `run` / `status` / `unpair` / `fingerprint`。
- `run` 主动连 `ws(s)://<server>/api/connections/device/ws`（不在目标网络开入站端口），只处理 `probe` / `scan` / `stream_*`（TCP 拨号与串口），不执行任意命令。收到 401 或证书指纹不符立即停止重连并提示重新配对。
- 自签名 HTTPS：`fingerprint --server https://…` 打印服务端叶证书 SHA-256（与设置页「证书指纹（SHA-256）」一致），用户核对后 `pair --fingerprint <hex>` 固定；之后 HTTP 与 WS 握手都按该指纹校验，不符报错并停止，不静默信任。
- 平台表（`internal/handler/connection_connector.go` 的 `connectorPlatforms`）是闭合集合：`linux-amd64` / `linux-arm64` / `windows-amd64` / `darwin-amd64` / `darwin-arm64`，对应磁盘上的产物名 `clawbench-bridge-<platform>[.exe]`；**下载给用户的文件名统一是 `clawbench-bridge`（Windows 为 `clawbench-bridge.exe`）**，与配对命令 `./clawbench-bridge` 对得上，下载完不用改名就能直接执行。
- 下载：`GET /bridge/` 是公开的独立 HTML 下载/配对说明页（模板 `internal/handler/assets/bridge_download.html`，暗色风格与官网落地页一致）；`GET /api/connections/bridge/release` 优先列本地实际存在的构建（查找 `{data-dir}/bridge/` 或服务端可执行文件同目录，带 `url` 与 SHA256）；本地缺失的平台在服务端版本能对上一个 Release tag 时回退缩到该 tag 的 GitHub Release 资产（`clawbench-dev/clawbench` 的 `clawbench-bridge-<platform>-<tag>[.exe]`，`source=github`，`url` 首选国内镜像前缀、海外直连，`urls` 为全部候选）；开发构建（无 tag）且本地没有则该平台不出现；`GET /api/connections/bridge/download?platform=<枚举之一>` 只发固定文件（表外平台或缺失文件 404，不拼路径）。`build.sh` 交叉编译五个平台（`CGO_ENABLED=0`）。`release.yml` 的 `build-bridges` job 同样交叉编译五个平台，但**桥接器独立发布**：只发布带版本号的原始资产 `clawbench-bridge-<platform>-<tag>[.exe]`，五个服务端 zip 与 Docker 镜像里**不放桥接器**（服务端包只有服务端二进制；下载页拿不到本地文件时回退到这些 Release 资产）。落地页页脚「桥接器」一行小字用 `data-asset`/`data-ext` 指向这些资产（不占下载卡片区）。

## 原生客户端接入

- **桌面**：主进程持有设备通道；启动后带登录会话 + 固定 `local_id` 连 `/api/connections/device/ws`（不再需要配对流程）。
- **安卓**：`DeviceChannel.java` 同样自动登记；声明 `serial`（USB 串口）等能力位，可复用 `LanScan` 扫本机网段。
- **鸿蒙**：`DeviceChannelService.ets`，同样按 `local_id` 自动登记。
- 网页端不能作为桥接器（浏览器发不出裸 TCP / 串口）。

## 前端（端口映射页签）

- 左栏**没有**「设备与服务」页签（`plugins/connections/` 与 `ConnectionsPanelContent.vue` 已删除）；全部收进「端口映射」页签。
- 端口映射页内四个 Tab：**映射**（默认，第一个）/ **服务端** / **客户端**（原生自动登记）/ **桥接器**（独立配对）。服务端卡片始终展开（不分折叠）；客户端与桥接器卡片也默认展开，点头部可收起并记住折叠名单，见 [代理注册表](../infra/proxy.md) 的前端一节。
- 没有「最近操作」审计区块（写审计的调用点、`/api/connections/events` 与 `device_connection_events` 表一并删除）；追责靠服务端 `slog` 运行日志。

## MCP 工具

- `device` 分组只剩三个：`list_devices`（只读）、`scan_device_network`（需确认）、`test_mapping`（按 `local_port` 测一条映射目标）。旧的 `list_networks` / `list_device_services` / `register_device_service` / `update_device_service` / `delete_device_service` / `test_device_service` 已删除；`proxy` 分组的映射工具参数增加 `target_kind` / `device_id` / `serial`。详见 [MCP 服务](../features/mcp.md)。

## 已知未做（不要当成已有）

1. 桥接器映射走服务端直推（设备通道），不做半关闭；流没有半关闭语义，一端结束即整条关闭。
2. 本地手动部署（`build.sh` 产物或源码运行）的下载页能否下载，取决于部署时是否把五个平台构建放到 `{data-dir}/bridge/` 或服务端同目录；下载页如实显示缺失。官方 Release 的服务端 zip 不带桥接器（只含服务端二进制），桥接器由 `release.yml` 的 `build-bridges` job 独立发布为带版本号的 `clawbench-bridge-<platform>-<tag>[.exe]` 原始资产，下载页在本地没有构建时回退到这些资产，落地页页脚也链接它们。
3. 安卓有离线编译 + JVM 单测；鸿蒙只有 Node 静态守卫，未在真机验证。
4. 没有跨设备的批量扫描；批量登记映射只在前端单次扫描结果里逐条预填。
