# SSH 隧道

ClawBench 的端口转发有**两种传输方式**：传统的 **SSH 通道**，以及新增的 **HTTP/2 流隧道**（h2）。两者承载**同一份** `ForwardedPort` 模型、同一套端口白名单与保留端口守卫，前端与端口列表无感知差异；差别只在底层线缆。本文件先讲 SSH（历史实现），再讲 h2 传输与其与 SSH 的语义边界。

SSH 隧道让移动端的 ClawBench App 通过加密隧道访问局域网内的开发服务（数据库管理界面、API 文档、内部工具等）。隧道使用 SSH direct-tcpip 通道转发端口，配合密码认证和自动 host key，用户只需输入密码即可建立隧道，不需要预配置 SSH 密钥。

> **状态说明**：SSH 服务器与 h2 隧道**都不发布任何 WebSocket 事件**（`internal/tunnel/` 与 `internal/handler/tunnel_*.go` 均不引用 `ws.Manager` / `StreamHub`）。前端通过 `GET /api/ssh/info/full` 端点轮询获取连接状态，而非订阅推送。h2 传输只是把同样的转发流量改走 20000 主端口上的 HTTP/2 流，不改变「状态靠轮询」这一模型。
>
> 唯一一条端口相关的事件是 `port_mapping_reclaimed`（空闲回收自动映射），它由注册表的回收钩子在 `cmd/server/main.go` 广播，不是这两个包发出的——见 [代理注册表](proxy.md) 的「一条映射的规则」。
>

## 流程图

### SSH 隧道端口映射流程

```mermaid
sequenceDiagram
    participant Android
    participant SSH服务器
    participant 目标服务

    Android->>SSH服务器: SSH 连接（密码认证）
    SSH服务器->>SSH服务器: 验证密码（暴力破解防护）
    Android->>SSH服务器: 开启 direct-tcpip 通道
    Note over Android,SSH服务器: 指定目标 host:port
    Note over SSH服务器: 目标端口不做白名单校验<br/>（allowed_ports 只管服务端自己监听的端口）
    SSH服务器->>目标服务: 建立 TCP 连接
    目标服务-->>SSH服务器: 响应数据
    SSH服务器-->>Android: 转发响应
```

### SSH 状态查询（非事件推送）

```mermaid
sequenceDiagram
    participant 轮询端
    participant handler
    participant SSH服务器

    loop 定时（Web UI 轮询；Android 仅取端口）
        轮询端->>handler: GET /api/ssh/info/full（需鉴权）
        handler->>SSH服务器: ConnectionStats()
        SSH服务器-->>handler: {Connected, ClientCount, ActiveChannels, LastConnectedAt}
        handler-->>轮询端: SSHConnectionStats JSON
    end
```

## 功能与设计要点

### 功能清单

- **SSH 端口映射（正向 / ssh -L）**：通过 direct-tcpip 通道将远程端口映射到本地，Android App 通过 `localhost:localPort` 访问局域网内的服务。移动端访问内网服务最通用的方式
- **反向端口映射（ssh -R）**：客户端请求服务器绑定一个 loopback 端口（`tcpip-forward` 全局请求），服务器每收到一个连接就用 `forwarded-tcpip` 通道回传给客户端，由客户端拨号自己机器上的目标。用途是让**服务器上的进程**访问客户端本地服务
- **密码认证**：使用 `clawbench` 用户名 + 服务端配置的密码，与 Web 认证共享密码。用户不需要额外记忆 SSH 密码
- **自动 host key**：启动时自动生成 ECDSA P-256 host key（`internal/ssh/server.go::loadOrGenerateHostKey`），首次连接无需确认指纹。降低移动端 SSH 连接的配置门槛
- **暴力破解防护**：IP 级别的指数退避封锁（`maxAuthFails=5` → `initialBlockDur=5*time.Minute` 翻倍至 `maxBlockDur=1*time.Hour`，`internal/ssh/server.go`）。SSH 面向公网，必须防暴力破解
- **端口白名单**：支持配置允许的端口范围（`port_forward.allowed_ports`）。**默认 `1024-65535`**（ISS-186 修复收紧）。它**只管服务端自己监听的端口**：反向映射（`-R` / h2 `bind`）的 `localPort`，以及服务端自己监听的桥接器/串口映射端口。正向与桥接器的**目标端口**只是被拨号，不受白名单限制（22 / 80 / 443 都可作目标）。
- **桥接器映射不走隧道**：`targetKind=bridge` 的反向映射由服务端自己绑定 `127.0.0.1:{localPort}` 并经设备命令通道直推桥接器（含串口映射），只共用同一份白名单 / 保留端口判定，不走 SSH `tcpip-forward` / h2 `bind`（见 [代理注册表](proxy.md)）。
- **反向映射的保留端口**：反向映射在服务器上真实 `net.Listen`，因此除白名单外还禁止绑定 ClawBench 自身 HTTP 端口与 SSH 端口（`ProxyRegistry.SetReservedPorts` + `Server.isReservedPort` 双重守卫）。这两个守卫在协议层执行，手写 `ssh -R` 同样受限

### 方向语义

`ForwardedPort` 的 `port` / `localPort` / `host` 三个字段在两个方向上含义不同：

| 字段 | `forward`（ssh -L） | `reverse`（ssh -R） |
|---|---|---|
| `port` | 服务器侧目标端口 | 客户端本地待暴露端口 |
| `localPort` | 客户端监听端口（DB 主键） | 服务器侧绑定端口（DB 主键） |
| `host` | 服务器侧目标主机 | 客户端侧目标主机（默认 127.0.0.1） |

两个方向共享 `local_port` 主键空间，因此同号端口不会重复注册。

**`active` 的语义随方向不同**：正向由服务器每 5s 拨号目标端口得出；本机反向表示服务器侧 `127.0.0.1:{localPort}` 是否已被某个客户端会话绑定，由 `ProxyRegistry.SetReverseBound` 在 `tcpip-forward` 成功/释放时更新；桥接器映射的 `active` 由服务端自己的监听器驱动（`startBridgeLocked` / `stopBridgeLocked`）。健康检查循环对反向条目**完全跳过**——从服务器拨自己的监听端口没有意义。

**反向映射不启动 HTTP 反向代理**：正向的非 localhost 目标需要代理改写 Host 头；反向的目标在客户端，服务器侧没有该端口的 HTTP 流量。

### 端口被占用时的处理

反向映射的服务器端口**只在 registry 分配阶段**自动改选（`allocateServerPort` 先 bind-then-close 探测 OS，跳过保留端口与已注册端口），SSH server 拿到的是已确认可用的端口。

**绝不能在 SSH bind 阶段改绑**：`forwarded-tcpip` 回连通道由客户端按**请求的端口**匹配（JSch / ssh2 / x/crypto 三者一致），若服务器改绑却回复成功，三端都会拒绝该通道，映射静默失效。因此 bind 仍失败时只能 `Reply(false)`，由前端提示。

同理，**Android 必须请求显式端口**：JSch 的 `setPortForwardingR(int,String,int)` 返回 void，请求 0 时拿不到服务器实际分配的端口，会导致 UI 显示的端口与真实绑定不一致。

### 端点按受众拆分

`/api/ssh/info` 与 `/api/ssh/info/full` 是同一份数据按调用方切分，参照内部按受众拆分的多版本接口模式（如 `/api/ssh/info` 公开版与 `/api/ssh/info/full` 完整版）：

| 端点 | 鉴权 | 返回 | 调用方 |
|---|---|---|---|
| `GET /api/ssh/info` | 公开 | `{enabled, port}` | Android `BackgroundService.fetchSSHPort()`（原生 Java，无 Cookie，需在连接前发现端口） |
| `GET /api/ssh/info/full` | 需鉴权 | `host, port, username, fingerprint, command, connectionStats` | Web UI（`usePortForward` 轮询状态、`ProxyPanelContent` 展示命令与指纹） |

公开端点在鉴权前可达，因此只暴露 Android 真正需要的最小字段。`command` 会枚举全部转发端口及其内网目标主机（形如 `-L 5173:internal-db:5432`），等同于内网拓扑；`fingerprint` 可用于中间人识别——两者都只应由已认证的 Web UI 获取。

### 设计要点

- **密码与 Web 认证共享**：SSH 密码就是 Web 认证密码，不需要单独管理。密码变更同时影响 Web 和 SSH——减少认证配置的复杂度
- **自动 host key 是安全权衡**：生产环境应该使用固定 host key 并验证指纹，但 ClawBench 的场景是个人开发工具，自动生成降低了配置门槛——用户首次连接时无法验证 host key 真实性，但对于个人使用场景可接受
- **指数退避封锁是 IP 级别**：同一 IP 连续失败 5 次后封锁，不是全局封锁——不会因为一个攻击者而影响合法用户
- **状态查询走 HTTP 而非事件**：SSH 服务器是常驻 goroutine，自身**不发布 WS 事件**。Web UI 通过 `GET /api/ssh/info/full`（需鉴权）定时轮询 `SSHConnectionStats{Connected, ClientCount, ActiveChannels, LastConnectedAt}`。这种轮询模型比事件推送更简单，且 SSH 状态变更频率低，轮询足够
- **重启必须先释放 SSH 端口，否则映射永久不可用**：`build.sh --restart` 只等主端口 20000 释放就拉起新进程，而旧进程的 SSH 监听若靠一个早期注册的 `defer` 关闭，会因 defer 是 LIFO 而排在所有慢 teardown（terminal / file watcher / IM）之后**最后**才跑——端口被多占数秒（随会话数增长无上界），新进程绑定差之毫秒即失败。因此 shutdown 第 0 步显式 `releaseSSHPortOnShutdown()` 关掉 SSH 监听（引用从 `handler.GetSSHServer()` 读，不用 main 局部变量——热重载换端口/开关后局部变量会指向已关闭的旧 server）。
- **绑定失败必须清引用，否则死引用永不重试**：启动路径若先 `SetSSHServer(ref)` 再 `ListenAndServe()`，绑定失败只记一条 ERROR 而 ref 仍非 nil，于是 `testPortForward` 拿到引用、拨号被拒、此后**永不重试**（配置未变，hot-reload 只打 "reconfigured" 就返回）。修法是失败即 `ClearSSHServer()`（compare-and-clear，防止异步失败回调把热重载刚装好的健康 server 下线），并由 `listenWithRetry()` 有界重试覆盖 SIGKILL 等不走 shutdown 的情形。重试判据用**任意绑定失败**而非 `errors.Is(err, syscall.EADDRINUSE)`——Go 在 Windows 的 `EADDRINUSE` 是发明值，永不等于真正的 `WSAEADDRINUSE`。

## 传输方式

端口转发支持两条线缆（SSH 通道 / h2 流隧道），**选择由服务端持有**：`port_forward.transport`（`ssh` | `h2`，默认 `h2`）。客户端不再各自持有偏好，而是通过 `/api/ssh/info` 的 `transport` 字段跟随服务端。PATCH 该字段是热更新：`hotReloadSSH` 会立刻启动或停止 SSH 监听器，不需要重启。

**服务端真正执行，而不只是"建议"**：

- `ssh`：`cmd/server/main.go` 在启动与热重载时 `ssh.NewServer` + `startSSHServer`，监听 `mainPort+1`；同时 `POST /api/tunnel/stream` 与 `/api/tunnel/control` 返回 **503**（`msgKey=TunnelTransportDisabled`）。
- `h2`：**完全不创建 SSH 监听器**，20001 不监听；转发全部走主 HTTP 端口的 `/api/tunnel/*`。
- SSH 端口始终被 `reserveSSHPorts` 保留（即使当前是 h2）：否则反向映射可能占用 20001，切回 `ssh` 时绑不上。

**取值**：`ssh` / `h2`。已废弃的 `both` 仍被接受（老客户端 PATCH 会发，返回 200），加载与 PATCH 都归一为 `h2`——`both` 的历史语义是"h2 可用、先探 h2"。缺省、非法值同样归一为 `h2`（`model.NormalizePortForwardTransport`）。

**升级行为（有意变更）**：默认 `h2` 意味着升级后 20001 不再监听。网页端唯一能用的端口映射方式就是手动 `ssh -L`（面板里的教程只在 `sshInfo.enabled` 为真时展示），因此**选 h2 时网页端不能转发端口**——这是服务端二选一带来的确定后果。需要保留手动 ssh 的部署把 transport 设成 `ssh`。

**客户端跟随**（每次建连前读 `/api/ssh/info`，本地偏好只在读不到时兜底）：

- **桌面**：`desktop/src/main/tunnel.ts` 的 `ensureTunnel` 先 `fetchSshInfo`，用返回的 `transport` 决定候选；`getTransportPreference()` 报服务端值，本地 store 的 `tunnelTransport` 退化为兜底（一次性迁移 `tunnelTransportMigratedToH2` 保留，但不再覆盖服务端）。
- **Android**：`BackgroundService.ensureConnection` 先 `fetchSshEndpoint`，`shouldUseH2()`（服务端值 > 本地 `tunnel_transport_h2_enabled`）是**三个消费点的唯一判据**：连接分派、`transportForPortOps()`、`isSelectedTransportConnected()`。三处各读各的偏好会让端口操作和健康检查跟实际连接走岔。
- **鸿蒙**：`TunnelService.prepare()` 先把 `/api/ssh/info` 拿到再分叉（h2 分支不再提前返回），把选中的线写回 `command.transport`；`TunnelPolicy.ensureConnected()` 用 `command.transport ?? 请求值` 写 `activeTransport`，否则策略层上报的线与实际不符。
- **web**：没有客户端隧道，面板直接读 `/api/config` 的 `port_forward.transport` 显示当前线路，传输方式是普通的服务端配置项（任何宿主可见可改）。

### 端点可用性（实测）

fresh-start，每行独立端口 + data-dir。探测目标端口无监听者，故「`502` = 到达数据面但 dial 失败」与「`503` = 门控拒绝」是区分依据。

| `transport` | `/api/tunnel/stream` | `/api/tunnel/control` | SSH（mainPort+1） |
|---|---|---|---|
| `ssh` | **503** `TunnelTransportDisabled` | **503** `TunnelTransportDisabled` | 监听 |
| `h2` | 502（数据面可达，目标不可达） | 200 | **不监听** |

注册表（`service.ProxyService`）仍然恒创建：它是两种线共用的白名单 / 保留端口面，`shouldCreateProxyRegistry` 恒 `true`。因此 503 只有两个来源：`transport: ssh` 的传输门控，或进程异常（手动置 nil，仅测试可达）。

h2 内部仍有一条候选链（与 ssh/h2 的选择无关）：选定 h2 后，首次连接按 **h2-over-TLS → h2c** 顺序探测，并记住上次成功的 kind 供重连复用——明文部署下首次会白付一次 TLS 失败（握手即被拒，很快）。这是 `H2TransportKind` 的偏好，不是自动回退到 SSH。

- **h2-over-TLS**：实例开了 TLS 时，`ServeTLS` 自动协商 ALPN `h2`——即「只要开了 TLS，20000 今天就在跑 h2」，多路复用层无需新端口。
- **h2c**：明文部署走 prior-knowledge（不做 Upgrade 协商）。

服务器侧协议开关见 `cmd/server/server_protocols.go` 的 `serverProtocols`：`SetHTTP1(true)` **必须保留**（5 个 `coder/websocket` 端点依赖 `http.Hijacker`，h2 无 hijack），TLS 下加 `SetHTTP2(true)`、明文下加 `SetUnencryptedHTTP2(true)`。

> **浏览器端零改动**：`fetch()` 的 Fetch 规范里 `RequestDuplex` 只有 `"half"`，无法全双工；且流式请求体仅 Chromium 支持。因此 h2 隧道只面向 Electron / Android / 鸿蒙原生客户端，Web 前端不参与，网页端只能用服务端开着的 SSH 端口手动 `ssh -L`。

### 链路探测：没有端口时如何回答「这条线通不通」

隧道**只在绑定转发端口时才建立**。于是「一个端口都没有」的安装里，原生隧道服务按设计停着，健康检查只能回答「未连接」——这既不是故障，也没回答用户真正的问题（换 Wi-Fi、刚配好传输方式时最想问的那句）。状态行因此按「有没有启用的转发端口」分派一个动作按钮：

- **有端口** → 「重新检测」，走常规健康检查（刷新隧道与每条端口的存活）。
- **没有端口**（且是原生宿主）→ **「测试链路」**：临时建一条指向**服务器自身隧道端口**的映射（服务器端口 > 0 用它，否则用主端口），本地监听就绪即判成功，随即删掉。这是**纯客户端的临时映射**，不写服务器端口表、不进端口列表，用完即走；失败同样只回一句结论，不留残留。
- 传输方式还是草稿时按钮变成**「保存并测试」**：先落盘再测，否则测的是旧线路，会给出与选择器矛盾的结论。

**探测必须自己收拾干净**：成功与失败都在 `finally` 里移除临时映射（移除失败也无妨——服务在没有映射时会自行停止），并重新读一次实际承载的线路，好让结论里的括注是这条线的名字而不是上一次的。宿主没有端口原语（旧版桥、web 模式）时返回 `unsupported`，调用方**回落到普通健康检查**，不给出一个自己没量过的结论。

### 服务端 `transport` 字段：真正的开关

`port_forward.transport` 是服务端二选一的开关，默认 `h2`。它同时决定两件事：SSH 监听器是否创建（`shouldListenSSH`），以及 h2 端点是否服务（`h2TransportEnabled`）。两者都读**运行时** `ConfigInstance`，所以 PATCH 后立即生效。

**为什么不保留 `both` 作为可选项**：`both` 意味着两条线都开着，而这正是"服务端无法真正只开一条线"的旧状态；保留它就等于保留"20001 永远暴露"。它现在只作为**旧值**被接受并归一，不出现在 UI 与文档的取值里。

**为什么默认 `h2`**：三个原生客户端此前默认就是 h2（h2 走主端口，不需要额外放行 20001）。默认 `ssh` 会让只暴露 20000 的部署在升级后直接失去端口映射；默认 `h2` 的代价仅是网页端手动 ssh 教程消失，而部署方可以一条 PATCH 改回 `ssh`。

## h2 流隧道

### 核心映射

**一条 HTTP/2 连接上，每个被转发的 TCP 连接 = 一个 HTTP 流。**

- 客户端发 `POST /api/tunnel/stream?host=<h>&port=<p>`；
- **请求体承载 client→server 字节、响应体承载 server→client 字节**，双向同时流式；
- 无 `Content-Length`（duplex 请求体；OkHttp `isDuplex()=true`，Node `Duplex` body）。

因此客户端只需放行 **20000 单端口**即可完成端口转发，不再需要单独放行 SSH 端口——这是 h2 传输相对 SSH 的主要收益。

### 两个端点

| 端点 | 角色 | 形态 |
|---|---|---|
| `POST /api/tunnel/stream` | **数据面**：`-L` 正向转发，或 `-R` 凭 token 认领 | duplex 字节流，每个被转发连接一条流 |
| `POST /api/tunnel/control` | **控制面**：`-R` 的 bind / unbind / 事件下发 | 一条长寿命 duplex 流，NDJSON |

两者都是**普通 POST 端点**，已在 `internal/api/openapi.yaml` 正式建模（`operationId: tunnelStream` / `tunnelControl`，含参数与状态码）。但请求体/响应体是**全双工字节流**，OpenAPI 3.0 无法表达，载荷形态只写在 operation 的 `description` 里。

### `-L`（正向）流程

1. 客户端本地监听 `localPort`。
2. 每个 accepted TCP 连接 → `POST /api/tunnel/stream?host=<h>&port=<p>`（duplex body）。
3. 服务端：先解析参数（目标端口**不做白名单**，`allowed_ports` 只管服务端自己监听的端口），**再** `net.Dial(host:p)`；成功则写 `200` + `Flush()`，然后两条泵对拷。**拨号失败必须在写任何响应头之前返回 `502`**（写了 200 后状态码无法更改）。
4. 目标端口不要求已注册、不查 `IsNonLocalhostTarget`、不启用 HTTP 反向代理（对齐 `internal/ssh/server.go` 的 `handleDirectTCPIP`）。
5. 关闭语义：客户端读到 EOF 即结束请求体（`END_STREAM`，半关闭），服务端对目标做 `CloseWrite`，对端仍可回写；任一方向出错即 `RST_STREAM`（只影响本流）。

### `-R`（反向）流程：为何需要控制流

h2 有一条硬限制：**服务端无法发起流**。Server Push 的推流在客户端是 `half-closed(local)`（`writable=false`，写即 `ERR_STREAM_WRITE_AFTER_END`，RFC 9113 §8.4），扩展 CONNECT 也只能客户端发起。因此「服务端 accept 到外部连接后建立一条通往客户端的流」在 h2 上**做不到**。

变通方案是**「控制流通知 + 客户端凭单次 token 认领」**：

1. 客户端建一条长寿命控制流 `POST /api/tunnel/control`，发 NDJSON `{"type":"bind","port":<serverPort>}`（`port=0` = 由 OS 分配）。
2. 服务端用与 SSH `reverseBindAllowed` **等价**的守卫 → `net.Listen("127.0.0.1", port)` → `SetReverseBound(实际端口, true)` 驱动 `Active` → 回 `{"type":"bound","port":<实际端口>}`。
3. 服务端 accept 到外部连接 → **挂起该 TCP 连接**（带认领超时，未认领则关闭）→ 控制流下发 `{"type":"incoming","port":<监听口>,"token":"<不可猜的单次凭证>"}`。
4. 客户端查本地 reverse 映射得到目标 `host:port`，发 `POST /api/tunnel/stream?claim=<token>`；服务端凭 token 取出挂起的连接交给这条流双向中继。**此时 `host`/`port` 被忽略。**
5. `{"type":"unbind","port":...}` 或控制流断开 → 释放 listener + `SetReverseBound(port, false)` + 关闭所有挂起连接。

**claim token 安全要求**（`internal/tunnel/claim.go`）：`crypto/rand` 生成（不可猜）、**单次使用**（认领后立即失效）、**绑定到创建它的那条已认证连接**（另一客户端的 token 无法认领），且挂起连接带超时。

**守卫与 SSH 等价，`port=0` 是唯一刻意的差异**：`bind` 端口必须不在 `allowed_ports` 之外、不是 ClawBench 自身 HTTP / SSH 端口、且未被注册表标记 reserved（`internal/handler/tunnel_control.go` 的 `tunnelGuard`：`MainPort = model.ServerPort`、`SSHPort = model.ServerPort+1`，另查 `ProxyService.IsPortReserved`）。SSH 的 `isReservedPort` 把 `port<=0` 判为保留；h2 的 `ReverseBindDenied` 特意让 `port==0` 走「OS 分配」分支，其余 `port<=0` 拒绝，且 **OS 分配到的端口会事后再次校验**白名单与 reserved。

**端口白名单只约束 `-R` 的 `bind` 端口**（服务端自己监听的口），`-L` 的目标端口不校验——`ForwardAllowed` 恒为 true，`ReverseBindAllowed` 落到同一份 `allowed_ports`。

### 时序图

`-L`（摘要自设计文档 §5.1）：

```mermaid
sequenceDiagram
    autonumber
    participant U as 浏览器 / 本机进程
    participant C as 客户端 (Electron/Android)
    participant S as 服务端 (20000 /api/tunnel/stream)
    participant T as 目标服务 (host:port)

    Note over C: 本地监听 localPort
    U->>C: TCP connect localhost:localPort
    C->>S: POST /api/tunnel/stream?host=h&port=p<br/>(duplex body, 无 Content-Length)
    Note over S: 解析目标（目标端口不做白名单；<br/>不查 IsNonLocalhostTarget，不启 HTTP 反代）
    alt 端口不允许
        S-->>C: 403（写响应头之前）
    else 允许
        S->>T: net.Dial(h:p)
        alt 拨号失败
            S-->>C: 502（必须在写响应头之前）
        else 拨号成功
            S-->>C: 200 + Flush()
            U->>C: 数据
            C->>S: 请求体字节 (DATA)
            S->>T: write(payload)
            T-->>S: 数据
            S-->>C: 响应体字节 (DATA) + Flush
            C-->>U: write(payload)
        end
    end
    Note over U,T: 本地 socket 读到 EOF
    C->>S: 结束请求体 = END_STREAM（半关闭）
    S->>T: shutdown write
    alt client 先半关闭（常规）
        Note over S: 无期限等 target → client 结束
    else target 先结束而 client 未结束
        Note over S: 有界宽限 relayDrainGrace（默认 5s）内继续收 client 字节，到期强制结束
    end
    S-->>C: END_STREAM（handler 返回时发出；Flush 不会结束响应体）
```

`-R`（摘要自设计文档 §5.2）：

```mermaid
sequenceDiagram
    autonumber
    participant C as 客户端 (Electron/Android)
    participant S as 服务端 (20000 /api/tunnel/control)
    participant R as ProxyRegistry
    participant E as 外部访问者

    C->>S: POST /api/tunnel/control (duplex, 长寿命)
    C->>S: NDJSON {"type":"bind","port":serverPort}  %% 0 = OS 分配
    Note over S: reverseBindAllowed 等价守卫<br/>（port<=0 / ==mainPort / ==sshPort / IsPortReserved → 拒绝）
    alt 守卫拒绝
        S-->>C: {"type":"bind_err","code":2/3}
    else 通过
        S->>S: net.Listen("127.0.0.1", port)
        S->>R: SetReverseBound(实际端口, true)
        S-->>C: {"type":"bound","port":实际端口}
        E->>S: TCP connect 127.0.0.1:实际端口
        S->>S: 挂起该 TCP 连接（带认领超时）
        S-->>C: {"type":"incoming","port":实际端口,"token":"<crypto/rand 单次>"}
        C->>S: POST /api/tunnel/stream?claim=<token> (duplex)
        Note over S: 校验 token：单次 + 绑定本控制流所属已认证连接
        alt token 无效 / 过期 / 已用
            S-->>C: 403
            S->>E: 关闭挂起连接
        else 认领成功
            S-->>C: 200 + Flush()
            E->>S: 数据
            S-->>C: 响应体字节 (DATA)
            C->>C: write 到 targetHost:targetPort
            C->>S: 请求体字节 (DATA)
            S->>E: write
        end
    end
    Note over C,S: 用户删除映射 / 控制流断开
    C->>S: {"type":"unbind","port":实际端口}
    S->>S: listener.Close() + 关闭所有挂起连接
    S->>R: SetReverseBound(实际端口, false)
```

### 半关闭：服务端 relay 与 SSH **不是逐条等价**（客户端监听器层已对齐，如实记录）

设计文档 §4.2.1 有完整差异表。**关键事实：h2 上响应 EOF 与请求体寿命是绑定的（stdlib 硬限制），所以 target 先半关闭时，客户端后续写入只在有界宽限期内被接收；而 SSH 是无限接收。这是 stdlib h2 无法在流内半关闭响应的直接后果，不是实现取舍可以消除的。** 这是**服务端 relay** 层的差异；**客户端本地监听器**层曾是另一个独立缺陷，已修复，见本节末。

**SSH 的行为**：`relayBidir` 用 `wg.Wait()` 等两个方向都结束。target 先 `CloseWrite()`（发 FIN）但继续读时，`channel → backend` 的 copy 继续运行，因此下游客户端在 target FIN 之后写入的字节**仍会到达 target**（无限等待）。

**h2 的硬约束（实测，Go stdlib）**：

1. **服务端无法在流内半关闭响应。** `END_STREAM` 只在 handler 返回时发出。**`Flush()` 不会结束响应体**——实测 `Flush()` 后 500ms 响应体仍开放，直到 handler 返回才收 EOF。因此「先 Flush 让客户端收到 FIN，再继续等另一个方向」在本实现下**做不到**。
2. **handler 返回即摧毁请求体。** 同一步的 `closeStream` 会结束流，实测此时客户端再写得到 `io: read/write on closed pipe`。

即 h2 上**响应 EOF 与请求体寿命绑定**：要么 handler 不返回（响应不结束、客户端干等），要么返回（请求体立刻死亡）。这与 SSH 的两条独立单向通道不同。

**采用的策略（`internal/tunnel/relay.go` 的 `RelayDuplex`）**：

- 两条 pump 并发。
- **client → target 先结束**（客户端半关闭）：对 target `HalfCloseWrite`，然后**无期限**等 target → client 收完。与 `relayBidir` 的 `wg.Wait()` 完全一致。
- **target → client 先结束**（target 半关闭或完全关闭）：响应侧已逐块 Flush；随后给 client → target 一个**有界宽限期**（`relayDrainGrace`，默认 **5s**，可经 `tunnel.SetRelayDrainGraceForTest` 覆盖以便测试）。宽限期内客户端后续字节照常送达 target；宽限期用尽则 handler 返回（= 发 `END_STREAM`）。
- 宽限期用尽即强制结束，保证短连接后端 / `-R` 访客挂断等场景**有界结束**，不会永久挂起。

**差异表（引用设计文档 §4.2.1 原文）**：

| 场景 | SSH | h2（本实现） |
|---|---|---|
| client 先半关闭，target 继续回写 | 等到 target 结束 | **等价**（同样无期限等待） |
| target 先半关闭，client 继续写 | **无限**接收，直到 client 结束 | 只在 **5s 宽限期内**接收；超出则丢弃（客户端写会失败） |
| target 完全关闭且 client body 不结束 | **永久挂起**（`wg.Wait()` 无超时） | **宽限期后结束** |

因此「语义与 SSH 逐条对齐」对**安全守卫**成立，对**半关闭**只是**有界近似**：SSH 是无限等待，h2 是 5s 有限等待。

**代价（实测）**：当 target 先结束而客户端**保持请求体打开**（close-delimited 响应，如 `Connection: close` 或对端已挂断但本地 socket 未关）时，响应 EOF 被推迟一个宽限期。实测 handler 级：grace=200ms → EOF 250ms；grace=1s → 1.05s；grace=5s → 5.05s。即**每一条这种流付一次宽限期**。

**被否决的替代方案**：无界等待（照抄 SSH）会重新引入短连接后端的死锁——handler 永不返回、响应永不终止；立即返回则丢弃 target FIN 后的客户端写入（实测 SSH 收到 17 字节、h2 收到 0 字节）。彻底等价需换传输形态（h2 CONNECT / WebSocket / 自研帧），已列为已知限制。

**客户端本地监听器层（Electron `desktop/src/main/tunnel.ts`，独立缺陷，已修复）**：上面的差异只描述**服务端 relay**。客户端把本地 TCP socket 接到隧道流的那层最初用 `net.createServer(cb)` 的默认 `allowHalfOpen: false`——**本地 socket 一发 FIN，Node 就销毁整条 socket**，target 随后到达的响应字节无处可去。隔离实测（纯 TCP 代理）：`allowHalfOpen:false` 收到 `""`，`allowHalfOpen:true` 收到 `TRAILER:request-body`。**该缺陷与传输无关，SSH 路径同样失败**，是 pre-existing 的本地 wiring 问题，不是 h2 回归；Android 侧实现本就正确。

修复：监听器改用 `net.createServer({ allowHalfOpen: true }, cb)`，并把裸 `pipe()` 链换成显式的半关闭感知 splice（`spliceDuplex`）——`pipe()` 只传播 `'end'`、不传播 `'close'`，开启 `allowHalfOpen` 后必须由我们负责在**两个方向都结束后**回收 socket（任一方向 `'close'`/`'error'` 即销毁对端），否则就是该选项的经典 fd 泄漏。修复后 SSH 与 h2 的本地半关闭都正确，fd 计数归零；`-R` 的对端 dial 同样处理。**结论：服务端 relay 半关闭仍是有界近似，客户端本地监听器半关闭已与 SSH 一致。**

### 端口守卫与注册表门控

- **注册表恒创建**：`ProxyRegistry`（`service.ProxyService`）是**两种传输共用**的白名单 / 保留端口 / `SetReverseBound` 面。`cmd/server/proxy_registry_gate.go` 的 `shouldCreateProxyRegistry` 现为 `return true`——原先的 `Enabled || transport != "ssh"` 比较已删除：注册表是两种线共用的面，只要进程在跑就必须存在，与当前选哪条线无关。**不再存在「不创建注册表」的配置**；否则隧道请求会拿到 nil 注册表和 503。创建注册表对 SSH 无副作用：只起一个 5s 健康检查 goroutine 并从 DB 恢复端口行；恢复出的桥接器映射会各自起自己的 `127.0.0.1` 监听器（监听是注册表的职责，只有 SSH 端口监听属于 SSH server）。
- **保留端口**：`reservedPortsFor` 恒保护主 HTTP 端口；SSH 端口仅在 SSH 启用时加入（`sshPort == 0` 表示「无 SSH 端口需保护」，**不**展开为 `mainPort+1`——h2 守卫的 `SSHPort` 字段已硬拒 `mainPort+1`）。

### h2 设计要点

- **单端口是 h2 传输的核心收益**：SSH 要额外放行 `mainPort+1`，h2 复用 20000，用户只需一条防火墙规则
- **h2 不取代 SSH**：SSH 保留为可选项，也用于 h2 被中间设备阻断的场景。**线路由服务端 `port_forward.transport` 统一决定**，三个原生客户端（Electron / Android / 鸿蒙）每次建连前读 `/api/ssh/info` 的 `transport` 并跟随，本地存的偏好退化为「读不到服务端时的兜底」；**均无失败自动回退**（服务端选 h2 而 h2 不可用就报错，不会偷偷改走 SSH）。
- **`-R` 的认领机制是 h2 协议限制的必然结果**，不是设计偏好：服务端不能发起流，只能让客户端主动认领
- **半关闭差异必须告知使用者**：依赖「target 先 FIN 后仍能持续写入」的协议在 h2 下会在 5s 后丢字节；这类场景应改用 SSH 传输

### 本地监听端口被占用：自动改绑空闲端口

服务端的**反向映射**端口在分配阶段自动改选（见「端口被占用时的处理」）；**客户端本地监听端口**是另一回事——它在客户端 `net.Listen` 时可能已被别的进程占用。两个原生客户端（Electron `listenForward`、Android h2 / SSH 两传输层）都做**候选扫描**：从请求端口起试到 +50，最后再试 `0`（由 OS 分配）。只有真正的「端口已占用」错误（Node `EADDRINUSE` / Android `BindException` / `"cannot be bound"`）才触发改绑，其它错误照常上报。

改绑后**实际端口必须回写到服务端注册表与 UI**（新增 `POST /api/proxy/ports/rebind`：404 源不存在 / 409 新端口被占 / 400 参数非法；被拒时释放刚绑的孤儿监听器）。不变量是「注册表键 == UI URL == 真实监听端口」三者一致——否则 UI 显示的端口与实际不通。

**区分两类失败，避免误导排查**：本地端口冲突弹「端口被占用」提示，隧道不可达才弹「请检查服务是否运行」——此前两者共用同一句文案，用户会往错误方向查。

