# 端口映射收编「设备与服务」+ 桥接器统一设计

日期：2026-12-22
状态：方案已确认（用户逐条拍板，读码后新增 4 条结论见 §1.2），尚未实施
关联现状：`docs/spec/infra/proxy.md`、`docs/spec/infra/ssh-tunnel.md`、`docs/spec/features/connection-manager.md`、`docs/spec/database.md`
被否掉的旧方案：`docs/plans/2026-12-22-port-mapping-into-connections-design.md`（方向相反：它把端口映射挂到「设备与服务」下；本次是删掉「设备与服务」页签、把东西并进端口映射）

## 1. 目标

把「设备与服务」这个页签整个删掉，所有能力并进「端口映射」页签：

- 左栏只剩一个「端口映射」页签，里面上下两块：**桥接器管理** + **映射列表**。
- 删掉「网络」这一层（用户明确：多余）。
- 删掉「服务」这一层（用户明确：一条映射就是那个服务）。
- 串口变成一个真正的端口：服务端 `127.0.0.1` 上监听，AI 用任何 TCP 客户端直接跟串口说话。
- 「连接器」改叫「桥接器」（界面 + 命令行 + 可执行文件名 + 下载页全改）。
- **去掉审计**（「最近操作」区块与 `device_connection_events` 表一并删）——它是为「设备与服务」那套加的，随页签一起退场。
- 转发合成**一套接口**：服务端监听 → 有人连进来 → 交给对端（桥接器走设备通道直推；「本机」对端保持现状走隧道）。

### 1.1 用户拍板的决策表

| 问题 | 结论 |
|---|---|
| 合并后的页签结构 | 只留「端口映射」页签，页签内分「桥接器管理」+「映射列表」两块 |
| 「网络」 | 删掉，不需要 |
| 「服务」这一层 | 删掉。一条映射 = 一个目标 + 服务端一个监听端口 |
| 方向 | 两种：`服务器 → 本机`、`反向`（服务器开端口，回连对端） |
| 反向的对端 | `本机` 或 `某台桥接器`（本机保留，原有功能不动） |
| 桥接器能做的方向 | **只有桥接器 → 服务端**（桥接器只往外连，自己不开监听）。没有「服务端 → 桥接器」 |
| 串口 | 做成普通映射：协议选 `serial`，服务端监听 `127.0.0.1` 上一个端口 |
| 串口并发 | 只允许一条连接，第二条明确报「串口被占用」 |
| 串口监听地址 | 只 `127.0.0.1`（与反向映射一致） |
| 串口复用 | 断开后**保持打开一段时间**（默认 60 秒）再关，避免单片机被反复复位 |
| 串口终端标签 | 保留，改成去连映射出来的本地端口 |
| 作用域 | 映射**全局作用域**（简单点；服务跟着映射走，不再有独立的项目级服务表） |
| 作用域的界面呈现 | 固定全局，**界面上不展示**：映射行没有「全局」标签，表单里也没有作用域字段 |
| 页面内结构 | 端口映射页内 **两个独立 Tab**：`桥接器` / `映射`；**进来默认看到的是桥接器列表** |
| 客户端自动成为桥接器 | 本机及**所有连着服务端的客户端自动就是桥接器**——不用手动添加，也**删不掉**（无撤销）；只有独立部署的桥接器需要配对码，也只有它能撤销 |
| 桥接器卡片 | **可展开**；展开区给能力位、**扫描这台桥接器所在的局域网**（设备 → 各自端口）、它已有的映射、重连/撤销 |
| 扫描入口 | 桥接器所在网段的扫描在**桥接器展开区里**（每台桥接器自己扫）；映射 Tab 的扫描抽屉只留两段（服务器本机 / 本机所在网段） |
| 扫描候选 | 点一条候选直接**预填建映射**（反向 + 该桥接器 + ip + port）；已映射的候选置灰不可点 |
| 转发路径 | 隧道反向映射与经桥接器转发**合成一套接口**，复用现有反向映射 |
| 交接口径（读码后确认） | **桥接器映射**：服务端自己绑端口 + 往设备通道直推 `stream_open`。**「对端 = 本机」的反向映射：保持现状**，由客户端自己申请绑定（ssh `tcpip-forward` / h2 `bind`）并经隧道转。**h2 隧道保留「挂起 + 令牌 + 客户端认领」**（HTTP/2 服务端开不了流），只把对外接口统一成「开流」 |
| 自动桥接器的身份（读码后确认） | **用登录会话自动登记**，客户端自带一个稳定本机 ID（原生客户端不再需要配对码）；独立部署的桥接器仍走配对码 + Bearer 设备凭据 |
| `allowed_ports` 管谁（读码后确认） | **只管服务端自己监听的端口**（反向映射的本地端口、串口映射的本地端口）。正向映射的目标端口、桥接器映射的目标端口不再受这个白名单限制 |
| 端口不可用时怎么表现（读码后确认） | **接受连接后写一行固定格式的错误行再断开**（不是静默断、也不是不监听）。格式定为 **A**：`!CLAWBENCH! {"code":"serial_busy","message":"串口被占用"}\n`（见 §6.5） |
| 页签可见性（读码后确认） | **恒定显示**端口映射页签；只有隧道相关部分（传输方式行、隧道状态横幅、正向/本机反向映射）按可用性隐藏，桥接器列表与桥接器映射任何时候都能用 |
| 审计（「最近操作」） | **去掉**：删 `device_connection_events` 表、`/api/connections/events`、前端区块与 365 天清理；「谁让设备干了什么」靠服务端运行日志。
| SSH 终端「经桥接器」 | 改成选一条已有映射当出口，不再单独填 host/port |
| 改名 | 「连接器」→「桥接器」，界面 + 命令行 + 文件名全改 |

> 作用域这一条与更早一轮「映射和服务都支持全局/项目」的结论冲突，以本次为准：**全局**。

### 1.2 读码后新增的结论（2026-12-22）

对着现有代码核对后（详见 §6），又拍板了这些：

1. **h2 保留「挂起 + 令牌 + 认领」**。HTTP/2 服务端开不了流，不给它加预开流池；只把对外接口统一成「开流」这一层。
2. **「对端 = 本机」的反向映射保持现状**（客户端自己申请绑、走现有隧道）；只有桥接器映射改成「服务端自己绑 + 服务端直推」。
3. **自动桥接器的身份 = 登录会话 + 客户端自带的稳定本机 ID**。原生客户端打开即自动登记为桥接器、不用配对；独立桥接器仍走配对码。
4. **`allowed_ports` 只管服务端自己监听的端口**。这是行为变更：现有对正向目标端口的白名单校验要放开（见 §4）。
5. **端口不可用时的表现**：接受连接后写一行固定格式的错误行再断开 —— `!CLAWBENCH! {"code":"serial_busy","message":"串口被占用"}\n`（见 §6.5）。
6. **页签恒定显示**。隧道相关部分（传输方式行、隧道状态横幅、正向与「本机反向」映射）按可用性隐藏；桥接器列表与桥接器映射不依赖隧道。
7. **审计（「最近操作」）去掉**。随「设备与服务」一起删：`device_connection_events` 表、`/api/connections/events`、365 天清理任务、前端区块、所有写审计的调用点。追责靠服务端运行日志。

## 2. 目标形态

### 2.1 数据模型（表的变化）

| 表 | 处理 |
|---|---|
| `device_networks` | **删表**。`connection_devices.network_id`（必填 + 外键）一并删列 |
| `connection_devices` | 保留。去掉 `network_id`；其余不变（`id` / `name` / `kind` / `platform` / `capabilities` / `credential_hash` / `generation` / `revoked` / `last_seen_at`），另加 `local_id`（客户端自带、按安装实例稳定）。**`kind = native` 的条目（本机 + 所有连着服务端的客户端）由服务端按登录会话 + `local_id` 自动登记，不需要配对、不可撤销**；只有 `kind = connector`（独立桥接器）走配对码、可撤销 |
| `device_services` | **删表**。目标直接写在映射行里 |
| `device_connection_events` | **删表**（审计随「设备与服务」一起去掉）。`/api/connections/events`、`deviceaccess.MaybePruneConnectionEvents`（365 天清理）、前端「最近操作」区块一并删 |
| `forwarded_ports` | 扩列：`target_kind`（`local` / `bridge`；老行与正向行都是 `local`）、`device_id`（桥接器时必填）、`serial` 规格 JSON（协议为 serial 时用）。作用域固定全局，**不加列** |
| `ssh_connections.via_service_id` | 改成 `via_mapping_local_port`（或直接只留 `via` + 映射本地端口） |

迁移要点（`internal/cfgmigrate` 风格的一次性清洗 + `internal/db/schema_init.go` 的建表/迁移函数）：

1. 老 `device_services` 行 → 转成 `forwarded_ports` 行（`target_kind=bridge`、`device_id` 原值、`protocol` 取 `ssh` / `serial`、目标取 `spec`）。转换时按 `(device_id, spec_key)` 去重；每个服务给一个自动分配的本地端口（`allocateServerPort`）。
2. 老 `connection_devices` 行的 `network_id` 列丢弃（网络名不保留）。
3. `ssh_connections.via_service_id` 指向的旧服务 → 换成上面生成的那条映射的 `local_port`；找不到就清空并记日志（该连接会退化成直连，需在升级说明里写明）。
4. `forwarded_ports` 老行（手填 host/port 的）：`target_kind=local`，其余不变。
5. 原生客户端原来的配对记录（`connection_devices.kind = native`，带凭据哈希）→ 改成自动登记形态；已有的桌面/安卓/鸿蒙配对凭据要能在第一次带会话上报时被认领（或直接作废，让客户端自动重新登记，写进升级说明）。

### 2.2 一条映射长什么样

```
direction   : forward（服务器→本机） | reverse（服务器开端口，回连对端）
target_kind : local（对端是本机客户端） | bridge（对端是某台桥接器）
device_id   : target_kind=bridge 时必填
host / port : target_kind=local 时的目标；target_kind=bridge 时由目标记录决定
protocol    : http | https | ssh | serial
serial      : 协议为 serial 时的串口规格（端口路径 / 安卓 USB 三元组 + 波特率/数据位/校验/停止位/流控）
local_port  : 反向映射 = 服务端监听端口；正向映射 = 客户端监听端口（服务端不监听）。主键，全实例唯一
name / enabled / active
```

（作用域固定全局，不加字段。）

一条映射承担了原来「服务」的全部职责：它就是「这台桥接器允许拨这个目标」的登记（白名单语义不变——桥接器仍只拨服务端让它拨的、登记过的目标）。

### 2.3 转发：一套实现

```
桥接器映射（反向 · 对端 = 某台桥接器）——服务端自己绑、服务端直推：
  服务端 net.Listen("127.0.0.1", local_port)
          │  有人连进来（浏览器 / AI / curl / 终端标签）
          ▼
  经设备命令通道（/api/connections/device/ws）直接对 device_id 发 stream_open
          ▼
  桥接器拨映射里登记过的那个目标
          ▼
  字节双向搬（统一半关闭、统一额度背压）

反向 · 对端 = 本机（保持现状，不改）：
  客户端自己申请绑（ssh tcpip-forward / h2 控制流 bind）
  服务端监听 → 挂起/发令牌 → 客户端认领 → 隧道转给该客户端 → 客户端拨目标

正向映射（服务器 → 本机）（保持现状，不改）：
  客户端自己本地监听；连进来时客户端经隧道让服务端去拨目标（ssh direct-tcpip / h2 ?host=&port=）
```

- 代码复用：监听/占位/保留端口/`Active` 标记/转发沿用 `internal/tunnel` + `internal/handler/tunnel_control.go` + `internal/portregistry`。
- **交接口径统一成「开流」这一层抽象**，底下两条实现：
  - `bridge` → 设备通道 `stream_open`（服务端直推，`deviceaccess.Broker.OpenStream`）。
  - `local` → 现有隧道：SSH 由服务端开 `forwarded-tcpip`（`ssh/server.go:657` 已有）；**h2 保留挂起 + 令牌 + 客户端认领**（`internal/tunnel/claim.go`、`tunnel_control.go:275`）。是否直推不在本次范围。
- 顺带统一现在两套里不一致的地方：
  - 半关闭（隧道有，设备流没有）→ 设备流补半关闭
  - 并发上限（设备通道现在每台 4 条、全局 64；一个网页就 6 条连接 → 必须放宽，或让映射的流不占这个额度）
  - 额度背压（设备流有 `stream_credit`）

### 2.4 串口

- 映射建好、桥接器在线 → 服务端自己 `net.Listen("127.0.0.1", local_port)`。
- 有人连 → 经桥接器通道开流 → 桥接器打开串口（`go.bug.st/serial`，安卓用 `usb-serial-for-android`）→ 字节双向搬。
- **只允许一条连接**：第二条**接受后写一行固定格式的错误行再断开**（`serial_busy`，不排队、不共享）；设备离线/目标不存在同理（写 `device_offline` 等）。错误行格式见 §6.5。
- **断开后串口保持打开 60 秒**（可配置），窗口内再来连接复用同一个已打开的串口；超时才真正关。理由：真实串口一开会动 DTR 线，Arduino 这类单片机会复位。**实现前提**：串口是随一条设备流打开的（流一关桥接器就关串口），所以「保持」= 服务端把这**一条流留着不关**，并把接下来的客户端接到同一条流上（同一时刻只接一个）。
- 终端里的串口标签**保留**，改成去连这个本地端口（不再走直连流）。
- 这条映射没有网址可点，「打开」按钮换成「开终端」。
- 原始字节，没有行分帧/提示符：AI 连上去要自己知道对面协议，靠映射名字/备注或提示词交代。

### 2.5 界面

原型（可点，最新一版）：`.clawbench/generated/port-mapping-merged-flow-v2.html`

**左栏**：「端口映射」保留；「设备与服务」页签删除（`web/src/plugins/connections/` 与 `web/src/components/connections/ConnectionsPanelContent.vue` 一并删）。

**端口映射页内 = 两个独立 Tab**（`#pmTabs`：`桥接器` / `映射`，各带数量），**默认进来看桥接器列表**。
上方保留：传输方式行、隧道状态横幅（有启用映射时才出现）。**没有「最近操作」区块**（审计已去掉，见 §1.2-7）。

**Tab 1：桥接器（默认）**

- 列表里的条目有两种来源：
  - **自动（本机 + 所有连着服务端的客户端）**：默认就在列表里，**不需要手动添加，删不掉**（没有撤销按钮）。
  - **独立桥接器**：需要在那个网络里用配对码部署一台，可以撤销。
- 顶部动作（只对独立桥接器）：`添加桥接器（生成配对码）`、`桥接器下载页`。（原「把本机登记为桥接器」按钮取消——本机自动就是一个桥接器。）
- 桥接器列表里每张卡片**可展开**：
  - 卡片头（点它展开/收起）：在线/离线点、名字、来源（`自动 · 已连接客户端` / `独立桥接器`）、在线状态、设备 id、展开箭头。
  - 展开区：
    1. **能力位**（`tcp_probe` / `lan_scan` / `tcp_stream` / `serial` 等标签）。
    2. **扫描这台桥接器所在的局域网**：按钮 + 状态说明（设备离线 → 提示「扫描需要它在线」；没有 `lan_scan` 能力 → 提示不支持并禁用按钮）。点扫描 → 扫描中 → 结果。
    3. **扫描结果**：卡片里只放一行摘要（`扫到 N 台设备 · M 个端口（K 已映射）` + `查看结果` 按钮），**不在卡片里铺端口**；点「查看结果」进抽屉（见下「扫描结果的展示」）。
    4. **它已有的映射**：本地端口 + 名字（点了看到）。
    5. **重连 / 撤销**：自动条目只有「重连」；撤销只在独立桥接器上出现（客户端删不掉）。

**Tab 2：映射**

- 顶部动作：`添加映射`、`扫描服务器本机 / 本机网段`（打开扫描抽屉，**只有两段**：`服务器本机`、`本机所在网段`）、`清空全部`。
- 映射行（现有行不变）+ 多一列「经哪台桥接器」（离线时该行标红并写「离线」）；行尾显示协议、作用域**不显示**、状态（可用 / 未连通 / 对端离线 / 已停用）、串口行另有「独占 1 条 · 保持 60s」。
- 操作：打开（仅正向；串口是**开终端**）/ 复制服务器侧地址（反向，因为监听在服务器的 loopback 上）/ 重连 / 启停 / 编辑 / 测试（仅能探测的目标：正向与桥接 TCP；串口与「本机反向」不显示）/ 删除。
- 扫描抽屉候选：`服务器本机` → 预填「服务器 → 本机」；`本机所在网段` → 预填「反向 · 本机客户端」。已映射的不可点。

**扫描结果的展示（端口可能非常多，不能内联铺开）**

- **桥接器卡片里只放一行摘要**：`扫到 N 台设备 · M 个端口（K 已映射）` + `查看结果` 按钮。卡片内**不列端口**。
- 点「查看结果」→ 打开扫描结果抽屉（与「映射」Tab 的扫描抽屉是同一个）：
  - 顶部搜索框（搜 IP / 端口，服务器本机还搜进程名）+ `只看未映射` 勾选；
  - **按设备分组、每组默认折叠**（打开时只展开第一组）；组头写 `IP · N 个端口 · K 已映射`；
  - 展开后端口是**chip 网格**（一行多个小按钮：端口 + 协议；已映射的虚线灰掉），不是每端口一行；
  - 每台设备默认最多摆 24 个端口 chip，后面是「还有 N 个端口，显示全部 / 收起」；
  - 默认最多摆 12 台设备，后面是「显示其余 N 台 / 显示全部」；
  - 计数行常驻：总设备数 / 总端口数 / 当前匹配数 / 其中已映射数。
- 「映射」Tab 的抽屉同样两段（服务器本机 / 本机所在网段），同一套呈现。
- 桥接器卡片里的「已有映射」也截断：最多列 3 条 + 「等 N 条」。
- 后端要配合：扫描结果（尤其 `lan_scan`，一个 /24 最多 254 台）不要一次把全部端口推给前端——列表接口支持按设备取或上限截断（例如每设备最多返回 200 个端口并标 `truncated`，前端沿用现有 `lanScanTruncated` 的提示）。

**添加映射表单顺序**

1. 方向：`服务器 → 本机`、`反向`
2. 反向时选对端：`本机` 或 `某台桥接器`
3. 选了桥接器 → 选目标（该桥接器已有映射的目标 + 扫描候选 + `手动填写…`）；选了具体目标时端口/主机不再手填
4. 协议：`http` / `https` / `ssh` / `serial`
5. 选 `serial` → 字段整套换：串口路径（安卓是 USB 编号）+ 波特率/数据位/校验/停止位/流控 + **断开后保持打开（秒）**，并显示独占/复位提示
6. 服务端监听端口（仅反向显示；留空自动分配。填了就用填的端口，被占用 / 越界 / 保留端口直接报错）
7. 名字

> 作用域不在表单里出现（固定全局）；编辑时方向与本地端口锁定。

### 2.6 MCP 工具

两套合成一套（端口映射 7 个 + 设备服务 8 个 → 一套）。删掉网络相关的；`register_device_service` / `update_device_service` / `delete_device_service` 的语义变成「建/改/删一条桥接器映射」；`test_device_service` 变成「测某条映射的目标」。`internal/mcpserver/registry.go` 与 `tools_connections.go` / `tools_proxy.go` 同步。

### 2.7 改名「桥接器」

- 界面文案：`web/src/i18n/locales/zh.ts` / `en.ts` 里的 `connections.*`、`settings.*` 的「连接器」。
- 命令行与文件名：`cmd/connector` → `cmd/bridge`；产物 `clawbench-connector-*` → `clawbench-bridge-*`；下载页 `/connector/` 与 `/api/connections/connector/*` 的路由与文案。
- 已有桥接器的配对命令、下载链接会变——属于破坏性改动，升级说明要写清楚（用户已确认接受）。
- 注意：MCP 服务器在界面上也叫「连接器」（`zh.ts` 的 `mcpSection`），它**不动**；这也是改名的主要理由。

## 3. 实施拆分（建议顺序）

1. **后端：映射扩列 + 迁移**（`forwarded_ports` 加 `target_kind` / `device_id` / `serial`；`device_services` → 映射的一次性转换；`device_networks` 删除 + `connection_devices.network_id` 删列）。配 `internal/db` 迁移测试。
2. **后端：按映射自己绑端口 + 接受连接 + 开流**（新包，不要往 `internal/service` 堆；建议 `internal/portregistry` 或新 `internal/bridgemap`）。含串口独占 + 60 秒保持（流留着 + 依次接客户端）。
3. **后端：转发接口收敛**（统一「开流」抽象：bridge = 服务端绑 + 设备通道直推 `stream_open`；local = 保持现状走隧道；h2 保留 `claim` 认领。已定，见 §6.3）。
4. **后端：删服务层**（`deviceaccess` 的 `Service` 存取、`/api/connections/services`、`/api/connections/test`、`/api/connections/stream` 改挂到映射上）。
5. **后端：SSH 终端 / 串口终端改挂映射**（`internal/sshconn` 的 `via_service_id` → 映射本地端口；`internal/terminal/egress.go`、`serial.go`）。
6. **后端：自动桥接器的自动登记**（设备通道新增「登录会话 + 客户端 `local_id`」认证路径；`connection_devices` 加 `local_id`、`native` 条目由服务端自动维护、撤销接口拒绝 `native`）。
7. **后端：白名单改口径**（`allowed_ports` 只管服务端监听端口；撤掉目标端口的校验并更新相关测试）。
8. **后端：删审计**（`device_connection_events` 表、`/api/connections/events`、`MaybePruneConnectionEvents`、所有 `recordConnectionEvent` / `RecordConnectionEvent` 调用点与 `internal/confirm/rules.go` 里的相关登记）。
9. **后端：MCP 工具合一**。
10. **前端：删 connections 页签，端口映射页做「桥接器 / 映射」两个 Tab + 桥接器可展开（含局域网扫描与候选建映射）+ 客户端条目自动生成且不可撤销 + 表单改造**；**不带「最近操作」区块**。
11. **前端原生映射同步**：`usePortForward` 同步逻辑要跳过 `target_kind=bridge` 的映射（服务端自己绑，客户端不该再向服务端申请绑）；三个原生客户端（桌面 / 安卓 / 鸿蒙）同改（含自动登记、不再必填配对）。
12. **改名**：`cmd/connector` → `cmd/bridge`、产物名、路由、下载页、文案。
13. **文档**：`docs/spec/infra/proxy.md`、`docs/spec/infra/ssh-tunnel.md`、`docs/spec/features/connection-manager.md`（改写或删除）、`docs/spec/database.md`、`docs/spec/features/mcp.md`、`internal/api/openapi.yaml`。

## 4. 风险与注意

- **改的是线上在用的隧道代码**（桌面/手机客户端的反向映射）。合成一套必然碰它，必须回归：`internal/tunnel` 全量、`internal/handler/tunnel_control_test.go`、`internal/portregistry`、`internal/ssh`。
- **删表不可逆**：`device_services` → 映射的转换要先在临时数据目录上跑一遍真实库的副本；转换失败要能停住不删原表。
- **`connection_devices.network_id` 是外键**：删列在 SQLite 上要重建表（`schema_init.go` 已有同类迁移模式可抄）。
- **端口冲突**：全局作用域 + `local_port` 是全实例唯一主键，新映射自动分配端口（沿用 `allocateServerPort` 的 bind-then-close 探测 + 跳过保留端口）。
- **并发上限**：设备通道每台 4 条 / 全局 64，一个网页就 6 条连接；不放开则普通映射会卡死。
- **半关闭**：现在设备流没有半关闭（一端关就整条断）；统一后要有，否则「写完关写端再读回复」的客户端读不到回复。
- **改名是破坏性**：已装的连接器、配对命令、下载链接都变。
- **删审计表要一并清干净引用**：`device_connection_events` 的删除要放在删调用点之后（否则编译不过），`internal/confirm/rules.go` 里若有按动作登记的确认项一并检查；`docs/spec/features/mcp.md` 提到审计的部分要改；`internal/db/schema_init.go` 的旧库迁移入口不要出现「表不存在就崩」。追责能力交给 `slog` 日志，写清日志里要看哪几个关键字（如 `connection stream` / `device ws`）。
- **接口面要多一个「按设备扫网段」的入口**：现在 `/api/connections/scan` 和 `/api/proxy/lan-scan` 是两套（前者指定设备、后者指定 where）；合并后前端桥接器展开区点一次就是「让这台设备扫它自己网段」，走 `connections/scan` 那条，结果要能回到该桥接器的展开区（且不自动落库）。
- **`docs/spec/features/connection-manager.md` 的定位要重写**：它现在描述的是一整套独立功能，合并后大部分内容要么删要么搬进 `docs/spec/infra/proxy.md`。
- **扫描结果数据量**：一个 /24 网段 × 每台几十个端口，一次扫描结果可能上千条。前端已按「摘要 + 抽屉 + 分组折叠 + chip 网格 + 分批显示」处理；后端也要给每台设备的端口数设上限并标 `truncated`，避免一次响应过大（现在 `GET /api/proxy/lan-scan-result` 与 `/api/connections/scan` 各有一套结果形状，合并时统一）。
- **白名单改成「只管服务端监听的端口」是行为变更**（§6.3 已定 4）：
  - `Registry.RegisterPort` / `UpdatePort` / `loadPortsFromDB` 里对**目标端口**的 `IsPortAllowed` 校验要撤掉（`registry.go:225`、`308`、`1273`），只在 `tunnel.PortGuard.ReverseBindDenied`（服务端绑端口）保留；串口映射由服务端自己监听的本地端口仍走守卫。
  - 现有测试钉着现状，要一并更新：`registry_test.go:985`（`IsPortAllowed(22)==false` 等）、`tunnel_control_test.go` / `ssh` 里正向 `direct-tcpip` 的白名单用例，以及 `/api/tunnel/stream?host=&port=`（正向数据面）的目标端口校验（`tunnel_stream.go` 的 `guard.ForwardAllowed`）。
  - 安全含义：正向映射以后可以把任意端口当目标（包括 22/80），目标端口不再有白名单这一层；要写进升级说明与设置项说明（`allowed_ports` 的说明改成「服务端监听端口白名单」）。
- **自动桥接器的身份改动是破坏性的**（§6.3 已定 3）：
  - 设备通道 `/api/connections/device/ws` 现在只认 `Bearer` 设备凭据；要新增「登录会话 cookie + 客户端 `local_id`」这条认证路径，并写入 `connection_devices.local_id`。
  - 三个原生客户端（桌面 `deviceChannel.ts` / 安卓 `DeviceChannel.java` / 鸿蒙 `DeviceChannelService.ets`）要改：去掉必填配对流程，启动即上报 `local_id` 并连通道；已有配对数据要兼容或作废重登。
  - `native` 类型条目不可撤销 → 撤销接口要按 `kind` 拒绝；前端不再给它们撤销按钮。
- **`allowed_ports` 的界面文案**：设置页里这一项的说明要改成「服务端监听端口白名单」，否则会被理解成「目标端口白名单」。

## 5. 验收（怎么算做完）

1. 左栏只有「端口映射」一个页签；进来默认是「桥接器」Tab，另一个 Tab 是「映射」；本机和所有连着服务端的客户端自动出现在桥接器列表里、删不掉；桥接器卡片可展开并能在里面扫它所在网段的设备与端口。
2. 一条反向映射选「某台桥接器」→ 服务端监听 `127.0.0.1:localPort`，从本机 `curl` 能打到桥接器那一头的目标。
3. 一条串口映射 → `nc 127.0.0.1 <localPort>` 能跟串口互发字节；第二条连接报「串口被占用」；断开 60 秒内再连不重新开串口（设备不复位）。
4. 老的 `device_services` 数据迁移后变成映射行，端口能通。
5. 桌面/手机客户端的反向映射回归通过（合成一套后行为不变）。
6. 名字全变成「桥接器」，`clawbench-bridge-*` 产物与下载页一致。
7. 桥接器映射指向目标 22 / 80 能建成功（白名单只管服务端监听端口）；服务端监听的本地端口仍在白名单内，越界仍拒绝。
8. 桌面/安卓/鸿蒙客户端不填配对码、开着即出现在桥接器列表；列表里没有撤销按钮，直接调撤销接口返回拒绝。
9. h2 传输下的「对端 = 本机」反向映射行为与改动前一致（仍由客户端认领）。
10. 端口映射页没有「最近操作」区块；`/api/connections/events` 返回 404（路由已删），`device_connection_events` 表不存在于新库。

## 6. 与现有代码核对（2026-12-22 读码后）

把方案对着现有代码逐条核对。以下每一条都带代码位置；与代码冲突、需要改方案写法的在 6.2，需要用户拍板的已在 6.3 拍板（7 条），6.4 已无悬项。

### 6.1 已经对得上（按方案做即可）

| 方案点 | 代码现状 |
|---|---|
| 设备有常驻命令通道，可服务端直接推流 | `/api/connections/device/ws`（`internal/handler/connection_device_ws.go`），一帧 `stream_open` 就能让设备去拨目标；`deviceaccess.Broker.OpenStream`（`internal/deviceaccess/stream.go:284`） |
| 设备通道已经带着「目标地址端口」，不需要服务表 | `StreamCommand` 带 `Host/Port/Protocol/Params`（`stream.go:53`）；连接器只校验「host 非空 + 端口 1–65535」，不查服务表（`cmd/connector/stream.go` `handleOpen`） |
| 服务端监听要过的校验已有 | `tunnel.PortGuard.ReverseBindDenied`（`internal/tunnel/guard.go:65`）：白名单 + 保留端口（主端口、SSH 端口、`SetReservedPorts`）；`portregistry.Registry` 已有 `IsPortAllowed` / `IsPortReserved` |
| 反向映射的监听/挂起/转发现成 | `tunnel.ListenReverse`（`internal/tunnel/bind.go:170`）、`ClaimRegistry`（`claim.go`）、`RelayDuplex`（`relay.go`）；SSH 侧反绑在 `internal/ssh/server.go:641`（`tcpip-forward`） |
| 桥接器扫描/探针已有 | `POST /api/connections/scan`（`internal/handler/connection_scan.go`）、`POST /api/connections/test`（`connection_probe.go`），有并发闸门 `deviceaccess.ScanGate`（一次一轮） |
| 串口流已能跑 | `internal/terminal/serial.go:119` 经 `broker.OpenStream(Protocol: serial)`；连接器 `cmd/connector/serial.go` 用 `go.bug.st/serial` 打开，独占由 OS 保证 |
| 前端端口映射面板可整体替换 | `usePortForward.ts`（1711 行）是全量状态源；`ProxyPanelContent.vue` 只依赖它 |

### 6.2 要改方案写法的（代码事实纠正）

1. **「一条映射 = 一个目标 + 服务端一个监听端口」只对反向成立。**
   `model.ForwardedPort`（`internal/model/proxy.go:23`）：`forward` 时 `localPort` 是**客户端**监听端口，服务端从不监听，只是被客户端经隧道拨（ssh direct-tcpip / `POST /api/tunnel/stream?host=&port=`，`internal/handler/tunnel_stream.go`）；`reverse` 才是服务端 `net.Listen`（`tunnel.ListenReverse` / `ssh/server.go`）。§2.2 已按反向改写。
2. **「服务端直接往对端通道开流」在 h2 上做不到。**
   HTTP/2 服务端不能开流（`internal/handler/tunnel_control.go:396`，RFC 9113 §8.4），现在的 h2 反向就是「服务端挂起 + 令牌 + 客户端 `claim`」（`tunnel_control.go:275` → `claimStream`）。默认传输是 h2（`model.DefaultPortForwardTransport = "h2"`）。能做直推的只有：桥接器（设备 WS）与 SSH 隧道（`forwarded-tcpip`，`ssh/server.go:657`）。→ §6.3 已定 1（保留 h2 认领，接口统一）。
3. **「本机和所有连着服务端的客户端自动就是桥接器」目前没有身份来源。**
   - `connection_devices` 行只在配对时创建：`RegisterDeviceCredential(networkID, ...)`（`internal/deviceaccess/store.go:143`），配对码 `CreatePairing(networkID)` 必须有网络（`pairing.go:38`），现在「自动」与「配对」是互斥的。
   - 设备通道只接受 Bearer 设备凭据（`connection_device_ws.go:69`）；而桌面/安卓/鸿蒙现在是「配过对才有通道」：桌面 `deviceChannel.ts:212 pairDevice(code)` 把凭据存在主进程 store，安卓 `DeviceChannel.pair(...)`，鸿蒙同理。不配对就没有通道。
   - 隧道（ssh / h2）**不带设备身份**：SSH 隧道是共享密码登录（`internal/ssh/server.go:373` `Username == "clawbench"` + 密码）；h2 是登录 cookie + 连接地址（`tunnelBinding`，`tunnel_control.go:367`）。所以「服务端自己绑端口、往对端推」时，对 `peer=local` 认不出「哪一台客户端」，现有实现依赖客户端主动发 `tcpip-forward` / bind 请求才建绑定。
   - 安卓的设备通道**只实现串口流**（`DeviceChannel.java:400`：`protocol != serial` 回 `unsupported`），没有 TCP 流。
   → §6.3 已定 2、3（登录会话 + 客户端稳定本机 ID 自动登记；`peer=local` 保持现状）。
4. **`allowed_ports` 会挡掉常见目标端口（22 / 80 / 443）。**
   `Registry.RegisterPort` 校验的是**目标端口**（`internal/portregistry/registry.go:225`），`loadPortsFromDB` 也按此过滤（`registry.go:1273`，不在范围直接丢弃）；默认白名单 1024-65535（`registry.go:115`）；测试钉着 `IsPortAllowed(22)==false`（`registry_test.go:985`）。目前 `device_services` 登记目标**不查**白名单。合并后一条桥接器映射到局域网 22/80 会被直接拒、或重启后被丢弃。→ §6.3 已定 4：**白名单只管服务端自己监听的端口**；正向/桥接器的目标端口不再受限，所以上面这些校验点要改（见 §4）。
5. **协议字段会被强制改回 http/https。**
   读取、注册、更新三处都有 `if protocol != "https" { protocol = "http" }`（`registry.go:228`、`311`、`1281`）。加 `ssh` / `serial` 要一起改。
6. **重复判定不含「对端设备」。**
   `RegisterPort` 去重键是 `(direction, port, host)`（`registry.go:245`）。同一个 `host:port` 在不同桥接器上是两个不同目标，得把 `device_id` 加进键，否则第二台桥接器的同目标映射会直接返回第一条的 `localPort`。
7. **串口的「保持 60 秒」不是简单「不关串口」。**
   现在的模型是「一条流 = 一次串口打开」，设备在流关闭时关串口（`cmd/connector/serial.go` `handleSerialOpen` / `pumpSerial`；`stream.go` `CloseStream`）。要「保持」就得让服务端**留着那一条流**、接下来的客户端接进同一条流（同一时刻只接一个），60 秒没人用才关流。方案 §2.4 已改写。
8. **「明确报串口被占用 / 设备不在线」在裸 TCP 端口上做不到文字。**
   裸 TCP 只有「接受后立刻断开」这一种表达；有文字提示的只有终端界面（SSH 终端 / 串口标签走 WS/WS 流才能回错误码）。方案 §2.4 已改写。
9. **审计整张表去掉（不是改归属）**。
   `device_connection_events`（`internal/dbschema/schema.go:771`）、`RecordConnectionEvent` / `ListConnectionEventsFor`（`store.go:674`、`704`）、`audit_cleanup.go`、`/api/connections/events`（`handler.go:686`）、`internal/confirm/rules.go` 里若有引用审计的项、前端 `ConnectionsPanelContent.vue` 的「最近操作」区块与 `connections.audit*` 文案 —— 全部随页签删。写审计的调用点（`connection_probe.go`、`connection_scan.go`、`connection_api.go:144 revoke`、`connection_device_ws.go:143/153`、`connection_stream.go:111`、`ssh_connections_helpers.go:165`）直接去掉调用。**「谁让设备干了什么」改由服务端结构化日志承担**（已有 `slog`，动作点本来就在写日志）。
   - 老库里这张表的**迁移代码也要删/清**：`internal/db/schema_init.go:2247`（放宽 action CHECK）、`:3944`–`:4052`（`deviceConnectionEventsCheckDDL` 重建逻辑）、`internal/db/data_migrations.go:160`（`device_connection_events` 的数据迁移登记）。**老库是「删表」（`DROP TABLE IF EXISTS device_connection_events`），不是留着不管**——否则旧的 CHECK 约束/数据迁移会在启动时对新库再跑一遍。
   - `internal/dbschema/schema.go:771–784` 的建表/索引删掉；`internal/confirm/rules.go` 若按 `connections` 动作登记了确认项，检查是否有只服务审计的条目。
10. **扫描候选不落库就得再想清楚。**
    现在扫完是拿回结果直接展示（`ServeConnectionScan` 返回 `result`），点候选登记成 `device_services` 才留下记录。没有服务表后，关掉抽屉再打开「添加映射」表单，「该桥接器已有目标」只剩已有映射；要么扫描结果在前端会话内保留，要么后端给一个「最近一次扫描结果」的存活缓存。
11. **`ssh_connections.via_service_id` 改列要迁数据。**
    `internal/dbschema/schema.go:723` 的 `via_service_id`、`internal/sshconn/sshconn.go:68` 与 `internal/plugin/terminal/ssh_connections_helpers.go:127 validateVia`（现在还要求该服务属于该设备且 `enabled`）。迁移项目作用域 → 全局会丢「属于哪个项目」这一维度，需在升级说明里写。
12. **网络删表要重建 `connection_devices`。**
    `network_id` 是 `NOT NULL REFERENCES device_networks(id)`（`schema.go:742`），SQLite 不能改外键，只能建新表拷贝再改名（`internal/db/schema_init.go:4086` 的 `migrateDeviceServicesToSpec` 就是同一模式）。同时 `RegisterDeviceCredential(networkID, ...)` / `CreatePairing(networkID)` 的签名要去掉 network，`/api/connections/networks` 与 `list_networks` 工具删除；现有 handler 测试大量插入 `device_networks` 行，都要改。
13. **`forwarded_ports` 现有列不够。**
    建表在 `internal/db/schema_init.go:960`（没有 `enabled` / `direction`，靠后续 `ALTER` 补：`2173`、`2183`）。要加 `target_kind` / `device_id` / 串口规格（可用 JSON 列 `serial_spec`）。方向字段 `direction` 含义不变（`forward`/`reverse`）；`target_kind` 只是反向的对端。作用域固定全局 → 不加列。
14. **前端同步逻辑要跳过桥接器映射。**
    `web/src/composables/usePortForward.ts` 会把每条映射同步到原生层去绑本地/反向端口（`addNativeForward` → `native.addForwardedPort` / `addReverseForwardedPort`，line ~561；`syncToNative` 遍历全部映射）。桥接器映射由服务端自己监听，原生客户端不该再请求绑定，否则会与「服务端自己绑」打架。
15. **传输方式开关不该再挡住整个页签。**
    `web/src/plugins/proxy/plugin.ts` 的 `available()` 在两种隧道都不可用时隐藏页签；桥接器映射不依赖隧道（走设备 WS），所以「隧道全关也能用桥接器映射」时页签应当仍在（见 §6.3 6：恒定显示）。
16. **改名波及面。**
    `cmd/connector`、`build.sh:228` 产物 `clawbench-connector-<os>-<arch>`（仓库根目录现已有 5 个旧产物）、`internal/handler/connection_connector.go:34` 的 `connectorPlatforms` 固定文件表、公开路由 `/connector/` 与 `/api/connections/connector/{release,download}`、连接器配置路径 `~/.clawbench-connector/config.json` 与环境变量 `CLAWBENCH_CONNECTOR_CONFIG`（`cmd/connector/main.go:49`）。`.github/workflows` 里没有连接器字样（由 `build.sh` 产出）。改名后旧产物文件要清掉，否则两个名字并存。

### 6.3 已拍板（2026-12-22）

1. ✅ **h2 的「服务端直推」** → **保留 h2 认领**（挂起 + 令牌 + 客户端认领），只把对外接口统一成「开流」；不给 h2 加预开流池，不动三端客户端。
2. ✅ **`peer=local` 的反向映射** → **保持现状**：客户端自己申请绑定（ssh `tcpip-forward` / h2 `bind`），两者都能用。只有桥接器映射改成服务端自己绑 + 服务端直推。
3. ✅ **自动桥接器的身份** → **用登录会话自动登记 + 客户端自带一个稳定本机 ID**（`connection_devices` 加 `local_id`）。原生客户端打开即成为桥接器、无需配对；独立桥接器仍走配对码 + Bearer 设备凭据。
4. ✅ **白名单 `allowed_ports` 管谁** → **只管服务端自己监听的端口**（反向映射与串口映射的本地端口）。桥接器映射与正向映射的目标端口不再受限。
5. ✅ **端口不可用时怎么表现** → **接受连接后写一行固定格式的错误行再断开**；格式选定 **A（固定前缀 + 一行 JSON）**：`!CLAWBENCH! {"code":"serial_busy","message":"串口被占用"}\n`。
6. ✅ **页签可见性** → **恒定显示**端口映射页签；隧道相关部分（传输方式行、隧道状态横幅、正向与「本机反向」映射）按可用性隐藏，桥接器列表与桥接器映射不依赖隧道。
7. ✅ **审计（「最近操作」）** → **去掉**：删 `device_connection_events` 表、`/api/connections/events`、365 天清理任务、前端「最近操作」区块与所有写审计的调用点。原来悬着的「审计归属哪个项目」随之作废。追责靠服务端 `slog` 日志。

### 6.4 仍待确认

（无。悬着的 3 条：错误行格式、审计去留、页签可见性，均已定。）

### 6.5 错误行格式（已定 A）

```text
服务端监听 → 接受连接 → 写一行 → 立刻关闭
```

- 出现的场景：串口被占用（`serial_busy`）、桥接器离线（`device_offline`）、目标不存在 / 已停用等一切「这条映射暂时不能转」的情况。
- 只是本机这一侧写的提示行，**不是设备 / 串口发来的数据**；错误码是闭合集合。
- **选定格式 A**：`!CLAWBENCH! ` + 一行 JSON + `\n`，例：

```text
!CLAWBENCH! {"code":"serial_busy","message":"串口被占用"}
```

- 约束：单行、UTF-8、以 `\n` 结尾，写完立刻关；`code` 是闭合枚举（`serial_busy` / `device_offline` / `target_missing` / `mapping_disabled` / `stream_overflow` / `internal`），`message` 是给人看的一句中文；前缀 `!CLAWBENCH! ` 定死，程序按前缀识别、不靠猜。

## 7. 实施契约（2026-12-22，多智能体并行对齐）

> 本节的类型/字段/路由名是各并行工作流的共同契约。改契约要同步本节。

### 7.1 model（已落地）

- `model.ForwardedPort` 新增：`TargetKind string json:"targetKind,omitempty"`（`local` | `bridge`，空=local）、`DeviceID string json:"deviceId,omitempty"`、`Serial *SerialSpec json:"serial,omitempty"`；方法 `IsBridge()`。
- `model.NormalizeProtocol(p)` → http/https/ssh/serial（未知→http）；`model.NormalizeTargetKind(v)`（未知→local）。
- `internal/model/serial.go`：`SerialSpec{Port, USB *USBSpec, Baud, DataBits json:"dataBits", Parity, StopBits json:"stopBits", Flow, KeepSecs json:"keepSecs"}`；`Normalize()`、`Validate()`、`OpenParams()`（`stream_open.params` 的蛇形键）、`EffectiveKeepSecs()`、`TargetLabel()`、`Key()`；常量 `ProtoHTTP/ProtoHTTPS/ProtoSSH/ProtoSerial`、`TargetKindLocal/TargetKindBridge`。

### 7.2 DB（dbschema + db 迁移）

- `forwarded_ports` 加列：`target_kind TEXT NOT NULL DEFAULT 'local'`、`device_id TEXT NOT NULL DEFAULT ''`、`serial_spec TEXT NOT NULL DEFAULT ''`。
- `connection_devices`：删 `network_id`；加 `local_id TEXT NOT NULL DEFAULT ''`；索引 `idx_connection_devices_local ON connection_devices(local_id) WHERE local_id != ''`（UNIQUE）。
- 删表：`device_networks`、`device_services`、`device_connection_events`（先把 device_services 数据迁进 forwarded_ports）。
- `ssh_connections`：`via_service_id` → `via_mapping_local_port INTEGER NOT NULL DEFAULT 0`（迁移时按旧 service → 新 local_port 回填）。
- 迁移幂等、fresh DB 无老表不报错。

### 7.3 deviceaccess

- `Device` 字段：`ID, LocalID (json local_id), Name, Kind, Platform, Capabilities, Online, Revoked, Generation, LastSeenAt`（无 `NetworkID`）。
- `RegisterDeviceCredential(localID, name, kind, platform string, capabilities []string) (Device, string, error)`
- `RegisterDevice(localID, name, kind, platform string, capabilities []string) (Device, error)`
- `EnsureNativeDevice(localID, name, platform string, capabilities []string) (Device, error)` — 登录会话自动登记/更新 native 设备。
- `CreatePairing() (string, time.Time, error)`；`ConsumePairing(code string) error`。
- 删除：Network 全部、Service 全部、审计全部（ConnectionEvent / RecordConnectionEvent / ListConnectionEvents* / Prune* / audit_cleanup.go）、`servicespec.go`（类型已移入 model）。
- `RevokeDevice` 拒绝 `kind=native`（返回导出错误 `ErrNativeNotRevocable`）。
- 保留：`Broker` 全部 API、`OpenStream`/`StreamCommand`/`StreamFrame`/`DeliverStreamToDevice`/`GrantStreamCredit`/`CloseStream`/`AuthenticateDevice`/`GetDevice`/`ListDevices`/`TouchDevice`/`HasCapability`；常量 `ProtoSSH`/`ProtoSerial`。
- 上限：`maxStreamsPerDevice = 64`、`maxStreamsTotal = 512`。

### 7.4 portregistry

```go
type MappingInput struct {
    Port       int
    Host       string
    Name       string
    Protocol   string
    Direction  string
    TargetKind string
    DeviceID   string
    Serial     *model.SerialSpec
    LocalPort  int // 可选：指定监听端口（0=自动分配；被占用/越界/保留则报错）
}
func (r *Registry) RegisterMapping(in MappingInput) (int, error)
func (r *Registry) UpdateMapping(localPort int, in MappingInput) error
```
- 原 `RegisterPort(...)` / `UpdatePort(...)` 保留为薄封装（`targetKind=local`）。
- 规则：`protocol` 用 `model.NormalizeProtocol`；`targetKind=bridge` 时 `direction` 必须 `reverse` 且 `deviceId` 非空；`protocol=serial` 时必填 `Serial` 并校验；`serial` 映射同样是 reverse+bridge。
- `allowed_ports` 只管服务端自己监听的端口（反向映射的 `localPort`；正向不再校验目标端口）。
- 去重键含 `direction, targetKind, deviceID, port, host`（serial 还含 Serial.Key()）。
- 持久化/恢复新列（`target_kind` / `device_id` / `serial_spec` JSON）。

### 7.5 HTTP API（handler）

- `/api/proxy/ports`：GET 列表含新字段；POST/PUT body 增加 `targetKind`、`deviceId`、`serial`。
- `/api/connections/devices`：GET 列表；DELETE `?device_id=`（仅 connector 可撤销；native → 400）。
- `/api/connections/pairing-codes` POST：body `{}`（无 network_id）→ `{code, expires_at}`。
- `/api/connections/pair`：独立桥接器配对换凭据（不变流程）。
- `/api/connections/scan`：POST `{device_id, cidr}`（不变）。
- `/api/connections/test`：POST `{local_port}`；按映射目标探测（bridge → 经该设备 probe；local forward → 服务端拨；local reverse → 400）。
- `/api/connections/devices/reconnect`：POST `{device_id}`；断开该桥接器当前命令通道令其重拨（不撤销、不作废凭据）。
- `/api/connections/device/ws`：`Authorization: Bearer <cred>`（独立桥接器）或 登录会话 cookie + query `local_id`（+可选 `name`/`platform`/`capabilities`，原生客户端自动登记）。
- 删除：`/api/connections/networks`、`/api/connections/services`、`/api/connections/events`、`/api/connections/stream`。
- 改名：`/connector/` → `/bridge/`；`/api/connections/connector/release|download` → `/api/connections/bridge/release|download`。
- 端口不可用错误行：`!CLAWBENCH! {"code":"<code>","message":"<中文>"}\n`；`code` 闭合枚举：`serial_busy` / `device_offline` / `target_missing` / `mapping_disabled` / `stream_overflow` / `internal`。

### 7.6 终端

- ssh_connections：`via + via_service_id` → `via_mapping_local_port`（0=直连；非 0 = 通过该映射监听端口连）。JSON 字段名 `via_mapping_local_port`。
- 串口终端：`POST /api/terminal/serial/connect` body `{local_port}`（不再 device_id/service_id）；后端连 `127.0.0.1:local_port` 普通 TCP。

### 7.7 改名

- `cmd/connector` → `cmd/bridge`；产物 `clawbench-bridge-<os>-<arch>`；默认配置 `~/.clawbench-bridge/config.json`；环境变量 `CLAWBENCH_BRIDGE_CONFIG`；CLI 文案用 `clawbench-bridge`。
