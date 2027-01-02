# 浏览器「服务端模式」：WebView 的网络经服务端转发

日期：2027-01-02
状态：已实现（2027-01-02）；评审后修过一轮（见文末「评审修复」）
关联：`docs/spec/features/client-browser.md`、`docs/plans/2026-12-17-client-browser-design.md`、`internal/plugin/browser/`、`internal/deviceaccess/stream.go`、`internal/handler/connection_device_ws.go`、`desktop/src/main/deviceChannel.ts`、`desktop/src/main/browser.ts`、`web/src/components/browser/BrowserPanel.vue`、`web/src/composables/useBrowserLoopback.ts`

## 一句话

浏览器页签**仍然是客户端里的 `<webview>`**——渲染、快照、点击、查找、多标签、历史书签全都不动。变的只有一件：它的网络请求从哪台机器发出。客户端模式下从用户这台设备发；服务端模式下经现有 WebSocket 隧道送到服务端，由服务端发出。

不是「服务端跑一个无头 Chrome 把画面推回来」那套——那要重写执行层、做投屏、把页签外壳全改数据源，而且登录态要重新登一遍。这里只是给浏览器分区换一个代理出口。

## 决策表（已拍板）

| 维度 | 决策 |
|---|---|
| 转发通道 | **复用现有 WebSocket**（设备命令通道 `/api/connections/device/ws`）做隧道，不新开端口 |
| 流量范围 | **全部放行**（不用 PAC 脚本）；http/https 全部走服务端 |
| 代理方式 | 浏览器分区 session 上 `setProxy({ mode: 'fixed_servers', ... })` |
| 绕过规则 | `<-loopback>`（删掉 Chromium 内置的回环直连）+ ClawBench 服务器自身地址 |
| 平台 | **第一版只桌面端**；安卓回一句「服务端模式只有桌面客户端能做」，登记进 `desktopOnly` |
| 回环横幅 | 桌面端**整块删掉**（横幅 + 自动改写已有映射），`useBrowserLoopback.ts` 删除；安卓保留（`androidOnly`） |
| 端口映射 | 不动；浏览器不再依赖端口映射，也不再被它改写地址 |
| 两套登录态 | 还是同一个浏览器分区，Cookie 不迁移、不用重新登录（HTTPS 端到端，服务端看不到内容） |
| AI 自动切换 | 只在 `browser_navigate` 目标是回环/内网地址且当前是客户端模式时，自动切到服务端模式并说明；其他情况不动 |

## 为什么不做无头 Chrome

- 服务端没有桌面、不一定有浏览器，发布包不能塞几百 MB 的 Chromium（与「单二进制、不开 cgo」冲突）。
- 用户要的是「看着它动」，无头模式得额外做一套投屏 + 把页签外壳全改成从 CDP 事件推数据。
- 用户要的只是「请求从服务端发出去」（看服务器本机的服务、访问服务器内网），WebView 代理转发就够，改动小一个量级。

## 整体结构

```mermaid
sequenceDiagram
    participant W as 浏览器 <webview>（客户端）
    participant P as 本地代理 127.0.0.1:<port>（桌面主进程）
    participant D as 设备 WS 通道（/api/connections/device/ws）
    participant S as 服务端（internal/browserproxy）
    participant T as 目标 host:port

    W->>P: HTTP 请求 / CONNECT host:port（分区已设代理）
    P->>D: browser_tunnel_open {tunnel_id, host, port}
    D->>S: 帧转发
    S->>S: 校验（已登录客户端）+ 放行判断
    S->>T: net.Dial(host:port)
    S-->>D: browser_tunnel_ready {ok}
    P<->S: browser_tunnel_data {id, data}（双向，base64，带 credit 流控）
    S->>T: 字节
    T-->>W: 响应（原路返回）
```

## 详细设计

### 1. 服务端：隧道（`internal/browserproxy`，新包）

新包，不往 `internal/service` 堆（按 `archguard` 规矩）。职责只有「给已登录客户端开一条 TCP 出口」：

- 新帧类型 `browser_tunnel_open` / `browser_tunnel_ready` / `browser_tunnel_data` / `browser_tunnel_close` / `browser_tunnel_credit`，走**现有设备 WS 通道**（`internal/handler/connection_device_ws.go` 那个读循环里加分支），复用同一套鉴权（登录会话 Cookie + `local_id`，原生客户端）。
- **与现有 `stream_*` 帧分开**：现有 stream 的硬约束是「设备不能指定目标，目标由服务端存的映射表决定」（`deviceaccess/stream.go` 的注释写死「No raw host:port from a caller ever reaches the device」）。浏览器隧道是反过来——**客户端指定 host:port，服务端去拨**。所以不能用同一组帧名/同一套语义，要单独一组，并且在服务端明确「这条通道是给已登录用户自己当出口用的」。
- 流控照抄 `deviceaccess/stream.go` 的 credit 机制（初始 256KB），防止慢读端把内存撑爆。
- 单客户端并发隧道数设上限（浏览器一个页面常同时开十几条连接，参考 deviceaccess 的 64 条）；超限直接拒绝 `browser_tunnel_ready{ok:false}`。
- 目标放行：**全部放行**（含回环、内网）。这是「用户自己的出口」，不是对外公开的代理——只有带登录会话的原生客户端能开。
- 不写新表、不落库：隧道是运行期对象，进程内一张 map。
- 开关：跟着 `browser.enabled`（关掉浏览器功能就一起关）；不新加配置项。

### 2. 桌面主进程：本地代理 + 设代理

- `desktop/src/main/browserProxy.ts`：在 `127.0.0.1` 起一个本地 HTTP 代理（`node:http`，处理 `connect` 事件做 HTTPS 隧道、普通请求做 HTTP 转发），端口由系统分配。
- 每条客户端连接 → 经现有 `deviceChannel` 的 WS 发 `browser_tunnel_open`，等 `ready` 后双向 pump 字节。
- 只在**浏览器分区**设代理：`session.fromPartition('persist:clawbench-browser').setProxy({ mode: 'fixed_servers', proxyRules: 'http=127.0.0.1:<port>;https=127.0.0.1:<port>', proxyBypassRules: '<-loopback>,<ClawBench 服务器地址>' })`。**不碰主界面的 session**。
  - `<-loopback>` 是必须的：Chromium 内置「回环地址一律直连」，不加这一条 `127.0.0.1` 根本不走代理，服务端模式对回环地址等于白做。
  - ClawBench 服务器自身地址加进绕过规则：否则应用连服务端的请求也进隧道，自己代理自己，死循环。
- 切回客户端模式：`setProxy({ mode: 'direct' })`。
- 本地代理只绑 `127.0.0.1`；可选加一个随机 token（`proxyRules` 支持 `http://user:pass@host`）防止本机其它进程蹭这条出口。
- 代理切换后当前页面需要 `reload` 才走新出口（已建立的连接不会自动改道）。

### 3. 前端：模式开关

- 浏览器页签工具条（或「更多」菜单）里一个开关：「网络：客户端 / 服务端」。状态要显眼——用户得一眼看出现在请求是从哪台机器发的。
- 状态持久化（本机，跟标签清单同一处存）。
- 切换时：调桌面桥（新增一个可选成员，如 `browserSetProxyMode(mode)`）→ 主进程设代理 → 页签 reload 当前标签。
- **删除桌面端的回环地址逻辑**：`BrowserPanel.vue` 里的 `refineLoopbackNavigation` / `loopbackOffer` 状态与横幅模板 / `confirmLoopbackOffer` / `dismissLoopbackOffer`；`web/src/composables/useBrowserLoopback.ts` 整个文件；i18n 的 `browser.loopbackOffer*`；对应测试。桌面端在服务端模式下 `localhost` 原样导航（指向服务器），客户端模式下也原样导航（指向本机），不再自动改写、不再弹横幅。
- 安卓端保留回环横幅（`androidOnly`，理由：安卓没有服务端模式），`testdata/browser-parity.json` 里那条从 `both` 改成 `androidOnly`。
- 端口映射面板里「在浏览器里打开」的入口保留（反向调用，不构成耦合）。

### 4. AI 怎么用（待用户拍板）

模式是客户端浏览器页签的状态（代理设在客户端 session 上），服务端不能直接改，只能经 WS 下发一条命令。**已拍板**：

- `browser_clients` 的输出里给每台设备加一列「模式：客户端 / 服务端」。
- 新增 MCP 工具 `browser_set_mode {mode: client|server}`，AI 可显式切换（用户自己也可以在页签开关上切）。
- **自动切换的规则（拍板）**：`browser_navigate` 的目标是**回环地址或内网地址**、而那台设备当前是客户端模式时，服务端在发 `navigate` 之前先给它下发一次「切服务端模式」的命令，等它回执成功再导航，并在工具返回文本里写明「已切换到服务端模式（该地址从服务器发出）」。其他情况一律不动用户的模式（公网地址不切，用户手动操作不切）。
  - 「回环 / 内网地址」的判定收口到**服务端一处**（新增纯函数，如 `internal/browserproxy.IsServerSideAddress(url)`）：主机名是 `localhost` / `*.localhost`、IP 落在 `127.0.0.0/8` / `::1` / 私网段（`10/8`、`172.16/12`、`192.168/16`、`169.254/16`、`fc00::/7`、`fe80::/10`）、或不带点的主机名（内网机器名）。**不做 DNS 解析**——判定只看字面，避免一次导航要等解析、也避免把公网域名错判成内网。
  - 切换会让当前页 reload 一次（代理切换后已建立的连接不会改道）——这是这一步的已知代价，返回文本里要告诉模型页面已刷新、之前的快照作废。
  - 安卓端没有服务端模式：这条自动切换对它不适用（工具直接回「只有桌面客户端能做」那类文案，与 `browser_cookies` 等一致）。

## 实施拆分

1. **服务端隧道**：`internal/browserproxy`（新包）+ `connection_device_ws.go` 的帧分支 + 测试（限流、并发上限、关闭、credit）。
2. **桌面本地代理**：`desktop/src/main/browserProxy.ts` + `deviceChannel` 发隧道帧 + `setProxy`（含 `<-loopback>` 与自身地址绕过）+ 单测（代理规则、绕过规则、切回 direct）。
3. **前端模式开关**：工具条开关 + 持久化 + reload；桌面端删回环横幅与 `useBrowserLoopback.ts`、i18n、测试。
4. **安卓**：`browser-parity.json` 改 `androidOnly`；`browser_*` 在服务端模式下回「只有桌面客户端能做」。
5. **AI 侧**：`browser_clients` 加模式列 + `browser_set_mode` + `browser_navigate` 自动切服务端（判定收口到 `browserproxy.IsServerSideAddress`，有单测覆盖各地址类别）。
6. **文档**：`docs/spec/features/client-browser.md`（新增一节「服务端模式」+ 删除回环横幅相关描述）、`docs/spec/README.md` 工具计数、`internal/api/openapi.yaml`（如新增接口）、README 计数。

## 风险

- **带宽**：全部流量过服务端，看视频/大文件下载会明显吃服务器带宽（已接受）。
- **服务端成为出口**：服务器能到的地方浏览器都能到，包括服务器内网（已接受，只限已登录用户）。
- **本机服务打不开**：服务端模式下 `localhost` 永远指服务器；用户自己电脑上的开发服务要切回客户端模式看。界面上的模式开关要让人一眼看出是哪边。
- **打破 stream 帧的约束**：现有 `stream_*` 不允许设备指定目标，浏览器隧道必须单独一组帧并单独校验，不能复用/放松原有约束。
- **代理切换生效时机**：设代理后需要 reload 当前页；已建立的连接不会自动改道。
- **长连接**：WebSocket / SSE 经隧道要保活；credit 流控要够用。

## 验证

- Go：`go test ./internal/browserproxy/ ./internal/handler/ ./internal/plugin/browser/ ./internal/api/ ./internal/archguard/`
- 桌面：`vitest`（代理规则 / 绕过规则 / 隧道帧）+ `tsc`
- 前端：`vitest` + `npx vue-tsc` + `npm run build`
- 端到端：独立实例 + 桌面客户端，在服务端模式下打开 `http://127.0.0.1:<服务端端口>` 能看到服务端的服务；切回客户端模式打开本机端口能看到本机服务；`browser_*` 工具在两种模式下都能操作；确认主界面登录不受影响（主界面 session 没被代理）。

## 评审修复（2027-01-02）

审查发现的问题与修法：

| 问题 | 修法 |
|---|---|
| `Frame.OK` 带 `omitempty`，拒绝帧的 `ok:false` 被吞掉 → 桌面端把被拒的隧道当成功 | 去掉 `omitempty`；桌面端按 `ok !== true` 判拒绝；加测试钉住序列化 |
| 设备断线按 `deviceID` 清隧道，重连时旧连接会关掉新连接的隧道 | 每条设备连接生成 `connKey`，隧道记 `owner`，断开调 `CloseOwner(connKey)` |
| `Deliver` 溢出只 `finish` 不摘表 / 拨号中隧道被关后永久留表 | 溢出与 `dial` 里都 `remove`；补溢出用例 |
| 隧道权限按 `device.Kind` 判（配对时自报，可伪造） | 改成看**认证方式**（`viaLogin`：登录会话 + `local_id`）；并检查 `browser.enabled` |
| 普通 HTTP 转发把上游原始响应字节写进 `ServerResponse`（响应被包两层） | 改用 `Duplex` 隧道流 + Node 自己的 `http.request`（`createConnection` 接隧道），逐跳头剥离；加真实端到端测试 |
| `pumpToServer` 用 `setTimeout` 轮询 credit（乱序、不退出） | 改成 `TunnelStream._write`：额度不够挂起等 `onCredit`，销毁时以错误结束挂起的写 |
| 持久化的「服务端模式」重启后没应用到主进程 | `restoreNetworkMode()` 在面板挂载时按 localStorage 回放一次 |
| `deviceChannel` close 回调无条件清 sender（旧 socket 会误杀新连接） | 清理放进 `if (socket === ws)` 里 |
| `browser_navigate` 自动切模式递归传调用方 `clientID`（两次解析间可能换目标） | 传 `target.ClientID` |
| 切换失败的错误用 `%w` 包了哨兵，`writeExecError` 会把上下文换成笼统文案 | 用 `%v` 保留「切模式失败」这句上下文 |
| `browser.enabled` 关掉后隧道仍可开 | 隧道分支检查 `model.ConfigInstance.Browser.Enabled` |
| IPC 非法 mode 静默当成 client（把用户切回直连） | 非法值返回 false |
| 死代码 / 死导出 / 死 mock | 删 `CloseDevice`（改用 `CloseOwner`）、`currentNetworkMode`、测试里的 `usePortForward` mock |

未改（保留现状，理由见下）：
- **本地代理无鉴权**：只绑 `127.0.0.1`，同机其它进程理论上能蹭这条出口。第一版不做随机 token——要加的话在 `proxyRules` 里带 `http://user:pass@127.0.0.1:<port>`（设计稿 §2 提过）。
- **`bypassRulesFor` 只绕 hostname**：服务端那台机器的所有端口都绕过代理，用户在浏览器里看服务端其它端口时走直连——这是「不要自己代理自己」的代价，确认过口径。
- **接收方向没做 recvCredit**：服务端→目标用 32 块队列 + 溢出杀隧道（与 `deviceaccess/stream.deliver` 同一做法），够用。
- **`applyNetworkMode` 只 reload 当前标签**：同分区其它标签的连接不会改道（按设计稿口径）。
