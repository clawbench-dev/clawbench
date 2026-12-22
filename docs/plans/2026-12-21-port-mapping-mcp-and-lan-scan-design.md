# 端口映射：内置 MCP 工具 + 客户端局域网扫描

日期：2026-12-21
状态：已实现（2026-12-22 核对：7 个 proxy MCP 工具、2 条确认闸门、/api/proxy/lan-scan 端点、web 端 lan_scan_command 监听、桌面/安卓/鸿蒙原生扫描都在）

## 一、要解决的两件事

一个面板上的两件独立的事，各自成章：

1. **让 AI 管端口映射**：内置 MCP 加一组工具，读写设置里「端口映射」那张已有的表（`portregistry` + `forwarded_ports` 表）。不新造映射、不碰隧道数据面。
2. **客户端扫局域网**：现在的扫描按钮只问服务端「**那台机器自己**开了哪些端口」（`GET /api/proxy/detect`）。要加的是：从用户手上这台设备（桌面 / 安卓 / 鸿蒙）扫它所在网段里的**其他设备**。服务端同网的情形（整合包 / 服务端跑在自己电脑上）由服务端自己扫，一次 Go 实现就够。

两者的交界只有一点：扫到的设备点「添加」，预填的必须是**反向（reverse）**映射——正向映射的 `host` 是服务端去拨号，客户端内网的设备填进去永远不通（见 §6.3）。

## 二、MCP：端口映射工具

### 2.1 用户看到的样子

- 设置 → 内置工具里多一组「端口映射」，默认全开（工具开关存的是禁用名单，新工具对老数据目录开箱即用）。
- 每条工具一行：开关、只读/需确认标记、占用上下文字节数。
- 删除映射、扫描局域网由 `internal/confirm` 弹确认卡（删除卡片写明删的是哪一条；扫描卡片写明扫哪个网段）。
- 内置智能体不用额外授权，下一回合就能用；外部 CLI 走同一个内置 MCP 服务，同样拿到这组工具。

### 2.2 工具表

| 工具名 | 只读 | 做什么 | 落到哪个已有接口 |
|---|---|---|---|
| `list_port_mappings` | ✅ | 列出全部映射 + 隧道状态（传输方式、SSH 端口、是否连着） | `GET /api/proxy/ports`、`GET /api/ssh/info/full` |
| `add_port_mapping` | | 新增一条。`direction` **必填** | `POST /api/proxy/ports` |
| `update_port_mapping` | | 改 host / 名称 / 协议（`localPort` 为键） | `PUT /api/proxy/ports` |
| `delete_port_mapping` | 危险 | 删一条 | `DELETE /api/proxy/ports?port=` |
| `set_port_mapping_enabled` | | 启用 / 停用 | `PUT /api/proxy/ports/enabled` |
| `scan_server_ports` | ✅ | 扫服务端本机监听端口（端口 + 进程名 + 协议） | `GET /api/proxy/detect` |
| `scan_lan_devices` | 危险 | 扫一个网段的局域网设备 | `POST /api/proxy/lan-scan`（新增，见 §5） |

参数细节：

- `add_port_mapping` / `update_port_mapping`：`port`、`host`、`name`、`protocol`(http|https)、`direction`(forward|reverse)。新增时 `direction` 必填、**不给默认值**——给了默认，模型会一律按正向加，结果是用户内网的设备永远不通而它向模型报「添加成功」。
- 返回值里每条映射都带 `direction`，并在工具描述里写清两端语义：`forward` = **服务端**去拨 `host`，`reverse` = **客户端**去拨 `host`。
- **允许端口范围（`allowed_ports`）不进返回值**：`GET /api/config` 的 `port_forward` 段不暴露它，为一个只读说明去改那条响应的字段集不划算。越界添加时 `POST /api/proxy/ports` 直接返回「port N is not in the allowed range」，模型拿到的是可执行的结论。
- `scan_lan_devices`：`where`（`server`｜`client`，可省，默认 `server`）、`cidr`（可省，默认自动选中的那张网卡所在网段）。

### 2.3 确认闸门

`internal/confirm/rules.go` 加两条（唯一事实源，漏一条就静默执行）：

```go
{Method: http.MethodDelete, Path: "/api/proxy/ports", Title: "删除端口映射"},
{Method: http.MethodPost, Path: "/api/proxy/lan-scan", Title: "扫描局域网设备"},
```

- 闸门只拦带 MCP 令牌的请求（`internal/confirm/middleware.go` 的 `ClassifyMCPToken`），网页上人自己点删除/扫描不受影响。
- 新增 / 修改 / 启停**不弹**：沿用项目口径（可逆不弹、删除弹）。
- 删除的 `Describe` 从 `?port=` 取那条映射的名字与目标，写成「端口映射「dev-server」8080 → 127.0.0.1:8080」；查不到退化成 `localPort`。扫描的 `Describe` 写网段与由谁执行（服务端 / 在线客户端）。

### 2.4 分组

`registry.go` 的 `Groups()` 现在写死五类。新开 `GroupProxy = "proxy"`，排在 `config` 之后、`browser` 之前。三处必须同改，否则工具落进「其他」兜底组：

- `internal/mcpserver/registry.go`：`Groups()` + `toolMetas` 七条
- `web/src/components/settings/McpToolsDialog.vue`：`GROUP_ORDER`
- `web/src/i18n/locales/*.ts`：分组文案（`settings.items.mcpToolsGroups.proxy`）

## 三、客户端局域网扫描

### 3.1 界面

- 扫描抽屉（`ProxyPanelContent.vue` 现有的 `BottomSheet`）顶部加两个分段：「服务器本机」/「局域网设备」。
- 局域网段里：网卡下拉（默认选通往服务器那张，见 3.4）+ 重扫按钮 + 结果列表。
- 结果按设备分组：一行 IP，下面挂它开着的端口（端口号 + 协议 + 「已映射」标记）。
- 点某一条 → 打开新增表单，`direction=reverse`、`host=<该设备 IP>`、`port=<该端口>` 预填；表单顶端一句说明：
  「这条映射让服务端（及 AI）能访问这台设备；从本机浏览器点开它不适用。」
- 网页端（没有原生宿主）：分段可见但「局域网设备」是置灰 + 一行说明「仅桌面 / 手机客户端可用」，不是点了才报错。

### 3.2 扫法（已定：只做 TCP 端口探测）

1. 算出本机网段：网卡地址 + 掩码 → `a.b.c.0/24`。
2. 对网段内每个地址并发试探固定端口清单（见 3.5），connect 超时 300ms、并发上限 256。
3. 连上的端口做一次 TLS 握手（500ms）判 http / https；已知非 HTTP 端口（22/3306/6379/5432/27017 等，照 `internal/portregistry/registry.go::classifyPort` 那张表）直接标 `other`，不握手。
4. 总时长封顶 15s：到点返回已扫到的部分，结果里带 `truncated: true`。
5. 大网段（掩码宽于 /24，例如 /16）：只扫该网段前 254 个地址，结果注明「只扫了前 254 台」。

结果形状（三端原生与 Go 共用同一份 JSON）：

```json
{
  "subnet": "192.168.1.0/24",
  "scanned": 254,
  "truncated": false,
  "elapsed_ms": 4200,
  "devices": [
    { "ip": "192.168.1.10",
      "ports": [ { "port": 22, "protocol": "other" }, { "port": 8080, "protocol": "http" } ] }
  ]
}
```

### 3.3 四端怎么分工

| 端 | 做什么 | 文件 |
|---|---|---|
| 桌面（Electron 主进程） | `os.networkInterfaces()` 列网卡 + TCP 探测一律在主进程（不能放渲染进程：渲染进程发不了裸 TCP） | 新增 `desktop/src/main/lanScan.ts`（纯函数 + 单测 `lanScan.test.ts`）；`bridge.ts` 加 `ipcMain.handle('native:list-lan-interfaces')` / `('native:scan-lan')`；`preload/index.ts` 暴露 `listLanInterfaces()` / `scanLanDevices(cidr)` |
| 安卓 | `NetworkInterface.getNetworkInterfaces()` + 线程池探测（Kotlin/Java 现有是 Java） | 新增 `android/app/src/main/java/com/clawbench/app/LanScan.java`（可单测的纯 Java 逻辑，不依赖 Android API 的部分用接口注入）；`MainActivity.java` 的 JS Bridge 加 `listLanInterfaces()` / `scanLanDevices(String cidr)` 两个方法；通知权限/`INTERNET` 已有，不新增权限 |
| 鸿蒙 | `@ohos.net.connection` 取网卡 + `@ohos.net.socket` 探测；**TLS 判定固定为 false**（没有「对已连上的 socket 继续做 TLS 握手」的原语），除已知非 HTTP 端口外一律记 http | 新增 `harmony/entry/src/main/ets/services/LanScanService.ets`；在 bootstrap 的 `nativeEvents` 白名单与 `clawbenchNative` 适配层注册两个方法；`harmony/tests/lan-scan.test.mjs` 用现有 node 测试夹具跑逻辑，**真机那遍要用户点一次**（不进发布流水线） |
| 服务端（Go） | 扫自己所在网段（同网情形） | 新增 `internal/lanscan/` 包（见 §5），`POST /api/proxy/lan-scan` 的 `where=server` 分支 |
| 前端 | 桥封装 + 能力位 + 面板 UI | `web/src/utils/clawbenchNative.ts` 加 `lanScan` 能力位与两个方法（Promise / Android 回调两套写法照 `reconnectTunnel` 的样板）；`web/src/composables/usePortForward.ts` 加 `lanInterfaces` / `lanSubnet` / `lanDevices` / `scanLan`；`ProxyPanelContent.vue` 分段 + 设备分组 + 预填 reverse 的添加 |

桌面与安卓的「探测」逻辑各自一份，靠共享语料钉住端口清单（3.5），不复制整套代码到 web。

### 3.4 网卡选择（已定：自动选一张，下拉能改）

- 默认网卡 = **私有地址（RFC1918）且名字不像虚拟网卡**的第一张；没有就退到「有私有地址的」（哪怕名字像虚拟网卡），再退到任意非回环 IPv4。
  （原计划的「UDP connect 到服务器取出口地址」在四端要各写一遍三种网络栈、且服务端自己那条根本没有意义，所以统一成同一套判据；选错了用户在网段下拉里改一次就行。）
- 下拉列出全部非回环网卡：`名称 — 192.168.1.5/24`。选中的网段就是扫描范围。
- 服务端扫描用同一套判据：出口地址 = 通往主端口监听地址的那张网卡的地址。

### 3.5 端口清单（已定：写死在代码里）

固定一批常见端口：

`22, 80, 443, 3000, 3001, 3306, 3389, 5000, 5001, 5173, 5432, 6379, 7000, 8000, 8001, 8080, 8081, 8443, 8888, 9000, 9090, 27017`

**同一份清单在四端各写一份，必须用共享语料钉住**（防止某一端加了端口另一侧不认）：

- 语料文件 `internal/lanscan/testdata/ports_corpus.json`（唯一事实源，一维数组）
- `internal/lanscan/ports_test.go` 断言 Go 常量 == 语料
- `desktop/src/main/lanScan.test.ts`、`android/.../LanScanTest.java`、`harmony/tests/lan-scan.test.mjs` 各读同一个语料文件断言自己的常量一致（web 端不持有清单，只透传）

## 四、AI 触发局域网扫描的链路

已定：**AI 可以扫，但必须弹确认框**。确认通过后，谁去扫取决于 `where`：

- `where=server`：`internal/handler/proxy_api.go` 新 handler `ServeProxyLanScan` 直接调 `internal/lanscan` 扫服务端所在网段，同步返回结果。
- `where=client`：服务端没有人能扫——得请一台在线客户端代扫。形状照 `internal/plugin/browser/broker.go` 已有的「推 WS 事件 → 客户端用鉴权过的 HTTP 交回结果」：

  1. `POST /api/proxy/lan-scan`（`where=client`）→ 新包 `internal/lanscan` 的 broker 挑一台客户端（优先浏览器认领者，否则最近活跃的非 `native-bg-` 前缀客户端），推 WS 事件 `lan_scan_command {id, cidr}`；
  2. 前端收到事件（`useGlobalEvents` 或 `usePortForward` 的监听处新加一条）→ 调 `scanLanDevices(cidr)` 原生桥 → `POST /api/proxy/lan-scan-result {id, ok, result|error}`；
  3. handler 等结果（超时 30s），把设备列表交回 MCP 工具；没有在线客户端 / 超时 / 客户端报错分别给出写清下一步的报错文案（照 `browser.go` 那几句的规矩：说清是「没人能扫」「扫到一半超时（结果可能不完整）」还是「客户端报的原始错误」）。

**为什么不让服务端自己去扫客户端那边的网段**：服务端和客户端常常不在同一张网（手机在内网、服务端在公网），服务端扫不到也看不到客户端的网卡。这也是为什么要走客户端代扫这条路。

**多台客户端在线只挑一台**（一台在线的通常就是用户正看着的那台），确认卡片上写明「由在线客户端执行」。要让用户指定哪台/哪个网段，等一期跑通后再加。

## 五、服务端同网扫描（已定：一期一起做）

新包 `internal/lanscan`（不往 `internal/service` 加东西）：

- `ports.go`：端口清单常量 + 分类表（非 HTTP 端口那张表从 `internal/portregistry/registry.go::classifyPort` 抽出来共用，不复制一份）
- `interfaces.go`：列网卡（`net.Interfaces()` + 出口地址匹配），返回 `[{name, ip, cidr}]` 与默认选中的那张
- `scan.go`：TCP 探测 + TLS 探测 + 并发闸门（`sem` 限流，照 `internal/portregistry/registry.go` 的 `detectSem` 写法）、总时长封顶
- `broker.go`：`where=client` 的等待通道（推事件 / 收结果 / 超时 / 关闭时收场），形状与 `internal/plugin/browser/broker.go` 一致
- 测试：`scan_test.go`（用本地 `httptest` 或 `net.Listen` 起真端口，别打外网）、`interfaces_test.go`、`broker_test.go`、`ports_test.go`

HTTP 与 openapi：

- `POST /api/proxy/lan-scan`（`{where, cidr}` → 结果或 409 原因）— 同步 `internal/api/openapi.yaml`
- `POST /api/proxy/lan-scan-result`（客户端交回结果，登录态，形状同 `/api/browser/result`）— 同步 openapi
- `GET /api/proxy/lan-interfaces`（列网卡，供下拉；服务端扫描用）— 同步 openapi

## 六、三条硬规矩（违反的后果）

1. **AI 只能改映射，改不了隧道线与白名单。** 放宽 `allowed_ports` 等于放开整台服务端的端口，一次对话不该有这权力。设置页那三个字段只由 `list_port_mappings` 带出来给人和模型看。
2. **删除映射、扫描局域网必须弹确认，且只拦 MCP 令牌请求。** 漏登记一条：模型一句「我帮你清一下」就能静默抹掉十条映射，日志里看不出是它干的。反过来若把闸门错拦到网页请求上，人自己点删除也要多确认一次。
3. **扫到的设备只能预填反向映射。** 正向映射的 `host` 由服务端拨号：把客户端内网的设备填进正向，注册成功、检查永远 `active:false`、永远不通，而模型报「添加成功」。

## 七、安全边界与明确不做

**边界**

- 扫描只允许**本机某张网卡所在网段**，不接受手填任意网段（客户端执行前自己验；服务端验 `cidr` 必须等于某张网卡网段）。
- 扫描只在用户点了（或经确认的 AI 调用）时发生，不后台自动扫、不存库、不上报；只有用户点了某一条，那一条才进服务端映射表。
- 安卓不新增权限；桌面只在主进程做网络探测；鸿蒙按现有能力表报能力，缺能力就置灰。

**明确不做**

- 端口映射设置项（允许端口范围 / 传输方式 / SSH 端口）的工具 → 走设置页，已有「修改配置」确认弹窗兜着。
- `rebind`（本地端口被占时客户端改绑的回报接口）→ 那是客户端自己的事，AI 掺进去只会让注册表键、UI、真实监听端口三者不一致。
- 清空全部工具 → 没有服务端批量接口，前端是循环删 N 次；AI 也这么做就要弹 N 次确认框。让它一条条删，每条用户都能挑。
- AI 自动建映射 / 后台轮询发现 → 所有写入都是显式工具调用。
- 对任意网段/公网扫描、ICMP ping 扫全段、设备厂商指纹（OUI 库）、主机名反解 → 二期或不做。
- 扫描结果落库、历史记录、导出。

## 八、要动的代码与测试

**MCP 侧**

- 新 `internal/mcpserver/tools_proxy.go`（照 `tools_task.go`：经 `gw` 调 HTTP，`mcpserver` 不能 import `handler`）+ `tools_proxy_test.go`（假主进程照 `tools_config_test.go` 的写法）
- `internal/mcpserver/registry.go`：`GroupProxy` + `Groups()` + `toolMetas` 七条
- `internal/confirm/rules.go` 两条规则；`internal/confirm/detail.go` 两段 `Describe`（端口映射名称、扫描网段）；`rules_test.go` / `detail_test.go`
- 前端：`McpToolsDialog.vue` 的 `GROUP_ORDER` + i18n 文案 + `McpToolsDialog.test.ts` 的分组断言

**扫描侧**

- 后端：`internal/lanscan/`（ports / interfaces / scan / broker + 测试 + `testdata/ports_corpus.json`）；`internal/handler/proxy_api.go` 三个 handler；`internal/handler/handler.go` 三条 `register(...)`；`internal/api/openapi.yaml`
- 前端：`web/src/utils/clawbenchNative.ts`（能力位 + 两个方法）+ 测试；`web/src/composables/usePortForward.ts`（`lanInterfaces` / `lanSubnet` / `lanDevices` / `lanScanning` / `scanLan` / `handleLanScanCommand`）+ 测试；`web/src/components/proxy/ProxyPanelContent.vue`（分段、下拉、设备分组、预填 reverse）+ 组件测试
- 桌面：`desktop/src/main/lanScan.ts` + 测试；`bridge.ts`、`preload/index.ts`、`desktop/src/main/bridge.test.ts`
- 安卓：`LanScan.java` + `LanScanTest.java`；`MainActivity.java` 桥方法；`BrowserParityTest` 不受影响（不是浏览器特性）
- 鸿蒙：`LanScanService.ets`；`clawbenchNative` 适配与 `nativeEvents` 白名单；`harmony/tests/lan-scan.test.mjs`
- 文档：`docs/spec/infra/ssh-tunnel.md` 的扫描章节、`docs/spec/client/desktop-client.md` 与安卓集成文档各补一段能力说明

**测试清单（按风险点）**

1. 确认闸门：DELETE `/api/proxy/ports` 与 POST `/api/proxy/lan-scan` 带 MCP 令牌必弹；带无效令牌直接 401；不带令牌（网页）放行；新增/修改/启停不弹。
2. 方向语义：反向映射填内网 host 能落库并显示；工具描述与返回值里 `direction` 必填/必现。
3. 网段收敛：非本机网卡网段的 `cidr` 被拒；`/31`、`/32`、`/16` 的地址数计算正确（不出现 0 或 65536 个地址）。
4. 并发与超时：探测并发不超上限；到点返回部分结果且带 `truncated`；不泄漏 socket/fd。
5. 客户端代扫链路：无在线客户端 / 超时 / 客户端报错三种文案各自成立；重复交回结果不执行两次；服务退出时等待中的调用立刻收场。
6. 能力位：网页端局域网段置灰且写清原因；安卓/桌面/鸿蒙各报 `true`。
7. 共享语料：Go / 桌面 / 安卓 / 鸿蒙四处端口常量与 `ports_corpus.json` 一致（任一侧改了另一侧即红）。
8. 去重：已映射的设备+端口在结果里标出；点两次不会建两条。

**分期**

- 一期：全部上述范围（MCP 七工具 + 两条确认规则 + 新分组；服务端同网扫描；桌面/安卓/鸿蒙客户端扫描；前端分段与预填 reverse）。
- 二期（待定，最多两项）：主机名 / 厂商识别；设备「记住」列表（把扫到的设备存下来下次直接选）。

## 九、决定记录（用户已确认）

| 问题 | 决定 |
|---|---|
| 局域网怎么扫 | 只做 TCP 端口探测（不 ping / 不 mDNS） |
| 服务端同网扫描 | 一期一起做 |
| 鸿蒙端 | 一期一起做（真机验收需要用户点一次） |
| AI 写操作的确认范围 | 只有删除弹确认卡 |
| AI 能不能扫局域网 | 能，但每次都要弹确认框 |
| 多网卡时扫哪个网段 | 自动选通往服务器的那张，下拉能改 |
| 常见端口清单怎么维护 | 写死在代码里，四端用共享语料钉住 |
