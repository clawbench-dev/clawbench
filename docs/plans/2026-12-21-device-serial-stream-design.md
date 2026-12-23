# 设备服务的数据面：双向字节流与「串口」目标类型

日期：2026-12-21
状态：已确认，实施中（见 `2026-12-21-device-serial-stream-implementation.md`）
前置工作树：`/tmp/clawbench-connection-mvp`（分支 `feat/connection-manager-mvp`）
前置文档：
- `docs/plans/2026-12-21-connection-manager-connector-design.md`（产品模型与界面）
- `docs/plans/2026-12-21-connection-manager-connector-implementation.md`（阶段划分）
- 该分支的 `docs/spec/features/connection-manager.md`（已落地的一期现状）

## 1. 要解决的问题

一期已经把「网络 → 设备 → 服务」的对象建起来了：稳定设备身份、按设备寻址的命令通道、指定设备的探测与扫描。
它只做到**探测**：设备通道上只有两种命令，`probe`（拨一次 TCP 看通不通）和 `scan`（扫本机网段）。

现在要的是两件它没有的东西：

| 缺口 | 现在的状态 | 要变成 |
| --- | --- | --- |
| 传字节 | 命令通道只走「一问一答」的 JSON，没有持续的双向流 | 设备通道上能开一条字节流，两端持续互传 |
| 串口 | 服务协议写死 `protocol = 'ssh'`，能力只允许 `tcp_probe` / `lan_scan` | 新增 `serial` 协议与 `serial` 能力，设备自己读串口 |

用户的场景是「手机或电脑插一条串口线，把那个串口当服务端的一个目标来用」，并且**两种插法都要支持**：
串口线插在手机上（安卓 OTG）和插在内网电脑上（连接器）。这两种在设备模型里是同一件事——
设备声明 `serial` 能力，服务是这台设备上的一个串口目标。

关于「映射归哪台设备」：分支已经用**设备身份 + 按设备寻址的命令通道**解决了这个问题
（`deviceaccess.Broker` 只把命令发给那台设备自己的连接，绝不广播给「任意在线客户端」）。
本设计不改旧的 `forwarded_ports` 表，也不给它加归属字段——旧映射保持原语义。

## 2. 现状（引用分支已落地的东西）

| 组件 | 位置 | 与本设计的关系 |
| --- | --- | --- |
| 设备 / 服务存储 | `internal/deviceaccess/store.go` | 要加 `serial` 协议与能力、服务目标描述 |
| 设备命令通道 | `internal/handler/connection_device_ws.go` | 要加流帧（现在只解析 `id` 的回复帧） |
| Broker | `internal/deviceaccess/broker.go` | 要加开流 / 关流 / 流量控制的接口 |
| 连接器 | `cmd/connector/main.go` | 要加流执行器；现在 `handleCommand` 是同步阻塞的，必须改成不阻塞读循环 |
| 安卓设备通道 | `android/app/src/main/java/com/clawbench/app/DeviceChannel.java` | 要加流执行器 + 串口读取 |
| 桌面设备通道 | `desktop/src/main/deviceChannel.ts` | 首版不声明 `serial` 能力（见 §7） |
| 鸿蒙设备通道 | `harmony/entry/src/main/ets/services/DeviceChannelService.ets` | 首版不声明 `serial` 能力（见 §7） |
| 终端 | `internal/terminal/session.go` | 现在直接抓着 `ptmx *os.File`，要抽后端（见 §5） |

一期已经定死的边界（`docs/spec/features/connection-manager.md`）：
- 设备在线 = 存在已认证的命令通道（`Broker.IsOnline`），不是心跳时间戳；
- 设备凭据只存 SHA-256，撤销后 `generation` 加一且立刻断通道；
- 服务按项目隔离，每次请求都重新校验；
- 能力集合是闭合列表（`store.go` 里 `c != "lan_scan" && c != "tcp_probe"` 直接拒）。

## 3. 数据面：设备通道上的字节流

### 3.1 为什么复用同一条 WebSocket

设备是从内网主动连出来的，服务端拨不回去，所以流只能长在这条已有的连接上。
不新开端口、不新开第二条连接——这也符合「公网只放行 20000」的既有部署方式。

### 3.2 帧格式

沿用现有通道的文本 JSON 帧，新增四种流帧。数据用 base64 放进 JSON：

| 方向 | 帧 | 字段 |
| --- | --- | --- |
| 服务端 → 设备 | `stream_open` | `stream_id`、`service_id`、`params`（协议相关的打开参数） |
| 设备 → 服务端 | `stream_opened` | `stream_id`、`ok`、`error`（失败时的分类） |
| 双向 | `stream_data` | `stream_id`、`data`（base64） |
| 双向 | `stream_credit` | `stream_id`、`bytes`（对端可再发的额度） |
| 双向 | `stream_close` | `stream_id`、`reason` |

**为什么是 base64 文本而不是二进制帧**：三种客户端（Go 连接器、OkHttp、鸿蒙的 WebSocket）现有的读循环都是
「非文本帧直接跳过」，改二进制要三端各改读循环；串口的实际速率是 115200 bps（约 11 KB/s），
base64 多出的 33% 完全无关紧要。若将来要跑大流量的 TCP 透传，再评估换成二进制帧。

**流帧与命令帧不能撞**：现有命令是「带 `id` 的问句 + 带 `id` 的答句」。
流帧一律带 `stream_id` 且不带 `id`，两边按这个字段分流，互不影响。

### 3.3 背压

WebSocket 本身没有流量控制，一端猛发会把另一端的内存吃光。做法是额度制：
- 开流时双方各有初始额度（默认 256 KB）；
- 每发 `n` 字节，自己的额度减 `n`；额度为 0 就停读源、不再发；
- 对方消费掉缓冲后回一条 `stream_credit`，额度恢复；
- 缓冲超过上限仍然没额度，就关闭该流并报 `stream_overflow`。

这是流控里最常用的做法（**额度制**，credit-based flow control）。

### 3.4 并发上限与生命周期

- 每台设备同时最多 4 条流，服务端全局最多 64 条；超限直接拒绝（`stream_limit`），不排队。
- 设备断线、设备被撤销、服务被禁用、服务端退出：所有属于它的流立即关闭，两端的等待立刻返回，不留悬挂的 goroutine。
- 一条流只属于一个 `service_id`，并且开流时重新校验：项目范围、设备存在且未撤销、服务已启用、设备能力位包含该协议。
  **列表结果不构成授权**（与一期的 `test` 同一口径）。

### 3.5 连接器必须改的地方

现在的 `runOnce` 是同步循环：读一条命令 → 阻塞执行 → 写回一条回复。
一条流会持续占用这个循环，把其它命令（探测、扫描、第二条流）全堵死。

要改成：读循环只负责分发；每条流一个 goroutine 读源，写回统一走一把写锁（现在只有一处 `conn.Write`，要集中到 writer）。
安卓的 `DeviceChannel` 是同一形状（`replyForCommand` 同步返回），同样要改。

## 4. 串口作为新的服务协议

### 4.1 服务记录要能描述一个串口

现在 `device_services` 只有 `host` / `port`，并且 DDL 里写死 `CHECK (protocol = 'ssh')`。
串口既没有 host 也没有 port，它有的是「哪个串口 + 什么参数」。

改法：把协议相关的目标描述收进一个 `spec` JSON 列，唯一性用一个规范化后的 `spec_key` 列来钉：

```sql
CREATE TABLE IF NOT EXISTS device_services (
    id TEXT PRIMARY KEY,
    project_id INTEGER NOT NULL,
    device_id TEXT NOT NULL REFERENCES connection_devices(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN ('ssh', 'serial')),
    spec TEXT NOT NULL,              -- 协议相关的目标描述，见下表
    spec_key TEXT NOT NULL,          -- 规范化后用于去重，如 tcp:192.168.1.10:22 / serial:/dev/ttyUSB0
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, device_id, spec_key)
);
```

这套表**还没合进主线**（分支未提交），所以直接改 DDL 即可，不需要写迁移。

两种协议各自的 `spec`：

| 协议 | `spec` | `spec_key` |
| --- | --- | --- |
| `ssh` | `{"host":"192.168.1.10","port":22}` | `tcp:192.168.1.10:22` |
| `serial` | 见下 | `serial:<端口标识>` |

串口的 `spec`：

```json
{
  "port": "/dev/ttyUSB0",
  "usb": { "vid": 6790, "pid": 29987, "serial": "" },
  "baud": 115200,
  "data_bits": 8,
  "parity": "none",
  "stop_bits": 1,
  "flow": "none"
}
```

- `port`：Linux 是设备路径，Windows 是 `COM3`；安卓没有路径，靠 `usb` 里的厂商/产品编号找设备（同一台机器插多个同型号芯片时用 `serial` 区分）。
- `usb` 三个字段是**设备端**用来定位硬件的提示，服务端只做形状校验，不解释它们。
- 波特率、数据位、校验位、停止位、流控这些叫**串口参数**，必须在开流前定死——
  TCP 只搬字节，不管这些；参数错了的现象是「连上了但全是乱码」。
- 参数默认 115200 8N1、无流控（最常见的串口控制台配置）。**这些参数在界面上可改**（已确认）：
  服务表单里能填波特率、数据位、校验位、停止位、流控；改完要关掉重开该标签，因为参数在开流前就定死了。

### 4.2 能力位

`connection_devices.capabilities` 的闭合列表加一个 `serial`。
设备没有这个能力位，就不能登记串口服务（`register_device_service` 直接拒），也开不了串口流（`capability_missing`）。
这与一期的 `lan_scan` 同一套写法：能力位决定「这台设备能不能做这件事」，不是界面上的开关。

### 4.3 设备端怎么读串口

- **Go 连接器**（跑在插串口的那台电脑上）：用 `go.bug.st/serial`（纯 Go，不开 cgo，符合硬约束 1）。
  Windows / Linux / macOS 都能编，正好覆盖「串口线插在电脑上」这一种。
- **安卓**（串口线插手机上）：`usb-serial-for-android`（Java 库，支持 CH340 / CP210x / FTDI / PL2303 这些常见芯片）。
  要补 `android.hardware.usb.host` 声明（`required="false"`，否则没有 OTG 的手机装不上），
  插上时由系统弹一次授权框；用户拒绝后要能说清是「没授权」而不是「连不上」。

### 4.4 独占与错误分类

串口是**独占**的：同一时刻只能有一个程序打开它。两条流同时要同一个串口，第二条要明确报 `serial_busy`，
不能表现成「连上了但没反应」。操作系统层面：Linux 用独占打开标志，Windows 用共享模式为 0。

错误分类（设备端回传，服务端原样透出到界面，不合并成一个「失败」）：

| 错误码 | 含义 |
| --- | --- |
| `serial_busy` | 串口已被其它程序占用 |
| `serial_not_found` | 找不到这个串口（拔了、路径写错、VID/PID 对不上） |
| `serial_no_permission` | 没有权限（安卓是没授权；Linux 是当前用户不在 dialout 组） |
| `serial_params_invalid` | 串口参数不合法或这台设备不支持该波特率 |
| `serial_io_error` | 打开后读写出错（设备被拔掉等） |

## 5. 消费端：这个字节流给谁用

开出来的流本身用户看不见，要有一个消费它的东西。两种候选，**已确认选 A**：

**A. 现有 Web 终端多一种标签类型（已确认，首版做这个）**
把 `internal/terminal/session.go` 里的 `Session` 从「直接抓 `ptmx *os.File`」抽出一个后端接口：

```go
type backend interface {
    Read([]byte) (int, error)
    Write([]byte) (int, error)
    Resize(cols, rows uint16) error   // 串口后端是空操作
    Close() error
    Wait() error
}
```

- `localBackend`：现在的 PTY，行为不变；
- `deviceBackend`：数据来自设备通道上的一条流。

这样环形缓冲、断线回放、多标签上限、主题、软键盘、前端 xterm 渲染**一行都不用重写**。
这一条正是旧方案 `2026-12-21-intranet-ssh-device-design.md` §3.2 已经画好的路，只是当时还没人实现。

差异要说清：串口不是终端，没有 shell、没有回显、没有光标控制，收到什么就显示什么（**原始字节模式**）。
串口设备吐二进制协议时，xterm 里会是一屏乱码——这是对的。要看二进制得另找工具（终端里 `xxd` 之类也能看，
只是要经过终端转义序列那一层，不如专用工具干净）。

**B. 服务端开一个回环端口（已确认本期不做）**
在 `127.0.0.1:<端口>` 上监听，谁连上来就把字节接到那条串口流上，给 `socat`、`picocom` 这类工具直接用。
好处是最通用，代价是多一个监听端口（只在回环上）。**用户已明确选 A，这条留作以后按需再加。**

## 6. 安全边界

- 流只能开到**已登记且启用**的服务上；每次开流都重新校验项目范围、设备在线、能力位。
  不接受模型或界面提交任意「设备 + 任意地址」。
- 设备端只按 `service_id` 查自己那份已登记目标，不信任来包里的原始参数；
  串口路径也一样——服务端下发的是 `service_id`，设备自己从本地记录里取 `spec`。
- 设备端只接受自己声明的能力对应的协议：没 `serial` 能力的设备收到串口开流请求，直接 `unsupported`。
- 凭据仍在服务端与设备本地，流帧里不出现凭据。
- 每次开流/关流记一条审计（谁发起、哪台设备、哪个服务、起止时间、字节数），**不记内容**。
- 资源上限（每设备 4 条流、全局 64 条、额度 256 KB）由服务端强制执行，不靠设备自律。

## 7. 桌面端与鸿蒙端为什么不声明 `serial`（首版）

- **桌面（Electron）**：读串口要装原生模块（`serialport`），每平台每 Electron 版本都要重编，
  是发布流水线上实打实的成本。
- **鸿蒙**：串口能力受限，且现在只有静态守卫测试，没有真机验证手段。

而「串口线插在电脑上」这个场景，在同一台电脑上跑 Go 连接器就解决了——连接器本来就跑在那台机器上。
所以首版的串口能力位由**连接器 + 安卓**声明，桌面和鸿蒙不声明；
界面上的表现是「这台设备不支持串口服务」，而不是假装能用。

如果以后确实需要桌面原生读串口，再单独评估，不在本期。

## 8. 分期

**P0 — 先把字节流打通（不含串口）**
- Broker 加开流/关流/额度；设备通道加流帧；连接器与安卓的读循环改成不阻塞；
- 消费端接一个（终端 `deviceBackend` 或回环端口，看 §9 的选择）；
- 用一台已登记的 `ssh` 服务验证：能在服务端看到一个真实 TCP 服务的字节流。
- 验收：两条流同时跑不互相堵；断开设备后两端的等待立刻返回；额度耗尽时不会无限涨内存。

**P1 — 串口协议（服务端 + 连接器）**
- `device_services` 改 `spec` / `spec_key`（含 `serial` 协议与校验）；
- 能力位加 `serial`；
- 连接器加串口执行器（`go.bug.st/serial`），独占与错误分类按 §4.4；
- 验收：在跑连接器的电脑上插一条 USB 转串口线，登记为服务，开流后能收发字节。

**P2 — 安卓串口**
- `usb-serial-for-android` 依赖、`android.hardware.usb.host` 声明、授权流程；
- `DeviceChannel` 加串口执行器，能力位声明 `serial`；
- 验收：真机插 USB 转串口线，配对后能开流收发。

**P3 — 界面**
- 服务表单支持选协议：`ssh` 填地址端口；`serial` 选串口（安卓是选 USB 设备）并填参数；
- 终端标签区分本机 / 设备服务；
- 中英文案进 `web/src/i18n/locales/`，后端错误进 `internal/i18n/locales/active.*.yaml`。

## 9. 已确认与仍待确认

已确认（2026-12-21）：

- **首版消费端是 Web 终端**（§5 A）：抽终端后端接口，串口挂成一种终端标签。服务端回环端口（§5 B）**不做**。
- **串口参数在界面上可改**：表单里能填波特率、数据位、校验位、停止位、流控；改了要关掉重开（参数在开流前定死）。

已确认（2026-12-21，开工前把剩下 3 项定下来）：

1. **审计本期做 —— 但复用已有的 `device_connection_events`，不新开表。**
   一期已经有一张审计表（`device_connection_events`，动作是闭合集合，含 `stream`），
   开流/关流就记在它上面：动作仍叫 `stream`，`detail` 写 `serial open` / `serial close` 这类，
   不记内容。所以「本期做不做审计表」的答案是「不新开表，复用现成那张」。
2. **`device_services` 改 `spec` JSON + `spec_key`。**
   分支已经合进 main 了（`44b716837`），但**改表仍然划算**：现在只有 `ssh` 一种协议，
   把协议相关的目标描述收进 `spec` JSON、唯一性用 `spec_key` 钉，比给串口另开一张表干净。
   `host` / `port` 两列**删除**（它们只是 `spec` 的一个特例），读取路径统一解析 `spec`。
   老库的迁移：读旧行时把 `host`/`port` 填进 `spec` 的 `tcp:` 形态（一次性，在 `schema_init` 里做）。
3. **终端后端抽象与 SSH 终端共用 —— 已经共用了。**
   `internal/terminal` 的 `backend` 接口（`Read`/`Write`/`Resize`/`Terminate`/`ForceTerminate`/`Wait`/`Close`/`ptyFile`）
   是 P1 抽的，SSH 的 `sshBackend` 已经实现它。串口再加一个 `deviceSerialBackend`，不另起接口。

另外两条按文档倾向直接定：

4. **额度制背压（§3.3）本期就做**，数字照文档：初始额度 256 KB；每发 `n` 字节扣 `n`，
   额度 0 就停；对端回 `stream_credit` 恢复；缓冲超限关流报 `stream_overflow`。
5. **流上限按文档数字**：每设备 4 条、全局 64 条（现在代码是每设备 16 条、无全局上限，
   这是数据面首版临时定的数；改成文档的数）。

## 10. 不做

- 不做任意命令执行（设备端永远只做「读串口」与「拨已登记目标」两件事）；
- 不做串口的批量/多路复用（一个串口一条流，独占）；
- 不改旧 `forwarded_ports` 与其 MCP 工具语义；
- 不做桌面/鸿蒙的原生串口（§7）；
- 不做二进制帧（§3.2，等真有大流量需求再说）。
