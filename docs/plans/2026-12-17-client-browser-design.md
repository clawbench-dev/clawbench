# 客户端内嵌浏览器 + AI 通过 MCP 操作它

日期：2026-12-17
状态：一期、二期已实现；执行层已从「页面里跑注入脚本」换成桌面端主进程走 CDP（见 docs/spec/features/client-browser.md 的「四期」）
关联：`desktop/src/main/window.ts`（`openSandboxWindow`）、`desktop/src/main/index.ts`（权限处理器）、`internal/mcpserver/`（内置 MCP 服务）、`internal/confirm/`、`internal/secretrequest/`（「WS 推卡 → HTTP 回答」通道先例）、`internal/ws/manager.go`、`web/src/plugins/`、`web/src/components/dock/HostAppFrame.vue`（应用页面同页渲染）、`docs/plugin-dev/`、`docs/spec/client/desktop-client.md`、`docs/spec/features/mcp.md`

## 一句话

桌面客户端里加一个「浏览器」页签，网页用 Electron 的 `<webview>` 标签直接放在页签里（跟别的插件一样是页签里的一块内容）；AI 通过内置 MCP 服务的 `browser_*` 工具驱动它，用户在页签里实时看着每一步。**浏览器只在客户端跑，服务端只做中转。**

## 先对齐叫法

| 说法 | 指什么 |
|---|---|
| `<webview>` 标签 | Electron 提供的页面元素，长得像 iframe，但里面是独立的一整个网页、独立存储分区。**打开主窗口的 `webviewTag` 开关后才能用** |
| 浏览器 | 就是这个 `<webview>`，用自己的存储分区，和 ClawBench 应用本身不共享 Cookie |
| 页签 | 左栏的「浏览器」页签（前端插件 `browser`），里面是工具条 + `<webview>` 元素 |
| MCP | Model Context Protocol，智能体调外部工具的标准协议。本项目自带一个叫 `clawbench` 的内置 MCP 服务（`clawbench --mcp-server`），内置智能体和走 ACP 的第三方 CLI 都能拿到它的工具 |
| 快照 | 把当前页面上「能点的、能填的」元素整理成一份带编号的清单（业界叫 accessibility snapshot / aria snapshot）。模型读文字就够，不必每次看图 |
| ref | 快照里每个元素的编号（如 `r7`），后面的点击/输入用它指代元素 |

## 现状（这次要接上的几样东西）

- 安卓端有 `BrowserActivity`：独立进程的 WebView，带地址栏，只允许 localhost。
- 桌面端只有 `openSandboxWindow`（`desktop/src/main/window.ts:754`）：一个没有工具条的裸窗口，分区按端口隔离，只服务于「端口映射 → 沙箱打开」。
- 桌面端**目前没开 `webviewTag`**，也一处都没用过 `<webview>` 标签（`window.ts` 的主窗口 `webPreferences` 里没有这一项）。
- 内置 MCP 服务已经有 42 个工具、工具级开关（`{数据目录}/mcp-tools.json`，默认全开）、危险动作确认通道（`internal/confirm`）、以及「MCP 子进程凭令牌回调主进程 HTTP」的网关（`internal/mcpserver/gateway.go`）。
- 服务端 WS 能定向发给某一个客户端（`ws.Manager.SendToClient`）。

## 为什么浏览器必须在客户端，不能在服务端

服务端常常是一台远程 Linux 机器：没有桌面、不一定装了浏览器；就算装了，用户也看不到。用户要的恰恰是「看着它动」。所以浏览器只可能跑在用户面前的客户端里，服务端只做三件事：认领、转发、把结果交回去。

## 整体结构

```mermaid
sequenceDiagram
    participant AI as 智能体（内置 / 第三方 CLI）
    participant MCP as clawbench --mcp-server
    participant S as 服务端（主进程）
    participant W as 渲染层（浏览器页签里的 <webview>）
    participant P as 浏览器页面

    AI->>MCP: browser_click {ref: "r7"}
    MCP->>S: POST /api/browser/exec（MCP 令牌）
    S->>S: 找到浏览器主人（谁开着页签）→ 排进串行队列
    S->>W: WS 事件 browser_command {id, name, args}
    W->>P: executeJavaScript（注入的助手脚本）点这个元素
    P-->>W: 结果
    W->>P: 再取一次快照
    W-->>S: POST /api/browser/result {id, ok, data}
    S-->>MCP: 200 {text, image?}
    MCP-->>AI: 工具结果（文字 + 可选截图）
```

结果不走 WS 回，而是 HTTP 回：跟现有的确认通道（`internal/confirm`）、缺凭证申请（`internal/secretrequest`）完全同一个形状——服务端推一条 WS 事件、客户端用一个鉴权过的 HTTP 接口回答。两处都踩过坑并解决了（超时、重复回答、离线直接拒），照抄即可。

**命令直接由渲染层执行**：`<webview>` 标签就在页面里，`executeJavaScript`、`capturePage`、`loadURL` 都是它的方法，渲染层拿到 `browser_command` 后自己跑完、自己把结果 POST 回去。主进程不参与动作执行，只负责两件事：开窗口时打开 `webviewTag` 开关，以及替 `<webview>` 装权限处理器与导航白名单。

## 用户看到的样子

- 左栏多一个「浏览器」页签（`order: 45`，在 git 历史 30 和定时任务 50 之间）。
- 页签里从上到下：**标签条**（恒显示，含「+」）→ **工具条**（后退 / 前进 / 刷新 / 地址栏（可输入，回车导航））→ 网页区（每个标签一个 `<webview>`）。标签条在最上面、地址栏跟着当前标签走，与普通浏览器一致。
- AI 状态**只在 AI 正在操作时出现**；平时不显示——常驻的「AI 待命」是个要用户自己解释的奇怪状态。
- 网页区在标签还是空白时显示一块空状态（`EmptyState`，跟其它页签同一套）；页面一加载就撤掉。加载失败时给一句话（`did-fail-load` → 文案），不是一片空白。
- AI 在操作时：工具条上的状态灯亮（转圈 + 「AI 正在操作」）。**没有「暂停 AI」按钮**：要中止就在对话里停（命令是一条一条来的，停了就不会有下一条）。
- 设置 → 功能编排里多一行「浏览器」；关掉即整个功能消失（服务端开关 `browser.enabled`：页签消失、`/api/browser/*` 返回 409）。
- 浏览器数据（Cookie / localStorage）持久保存在独立分区 `persist:clawbench-browser`；换一台机器就是另一个浏览器。

## AI 看到的样子

工具都放在内置 `clawbench` MCP 服务里，和别的工具一样受工具开关控制、默认开：

| 工具 | 参数 | 返回 |
|---|---|---|
| `browser_navigate` | `url` | 导航完成后的快照。回环地址（`127.0.0.1:3000` 这类）会被改写成客户端本地端口——见「服务端本机地址怎么打开」 |
| `browser_back` | — | 快照 |
| `browser_snapshot` | — | 快照（只读，不改页面） |
| `browser_screenshot` | — | 一张 JPEG 图片（MCP 的 ImageContent；只有支持看图的模型才真收到图，不支持的拿到一行说明） |
| `browser_click` | `ref` | 快照 |
| `browser_type` | `ref`、`text`、`submit?` | 快照（`submit: true` 表示填完回车） |
| `browser_press` | `key` | 快照（Enter / Escape / Tab / 方向键） |
| `browser_scroll` | `direction` 或 `ref` | 快照 |

两条取舍：

1. **动作类工具默认把最新快照一起带回来**。模型下一步几乎总是要看页面，让它再调一次 `browser_snapshot` 就是白多一个来回——平台 MCP 化那篇里「一个工具一次答完」的同一条理由。
2. **每个动作等到页面安静再返回**：`did-stop-loading` 之后再等一小段（300ms 左右）才取快照。**但还是要 `browser_wait`**（四期补上）：异步渲染的页面停稳时旧内容还在，光等加载不够——模型得能等「某段文字/某个元素出现」。

快照长这样：

```
url: https://example.com/login
title: 登录 - Example
text: （可见正文的前 2000 字）
elements:
  r1  link     "首页"
  r2  textbox  账号  (空)
  r3  textbox  密码  (空, type=password)
  r4  button   "登录"
```

只收「能交互的」元素（链接、按钮、输入框、下拉、可编辑区），每项带名字、当前值、是否勾选、是否禁用；数量封顶 200 个，正文封顶 2000 字。模型拿 `r2` 指代那个输入框。

## 怎么点、怎么填

渲染层直接调 `<webview>` 的方法跑一段注入脚本，**不挂 CDP debugger、不抢用户焦点**：

- **不用 `sendInputEvent`**：它要求那个 webContents 拿到焦点，AI 一操作就把用户正在打字的输入框焦点抢走。改成在页面里派发事件（click / input / change / keydown），不动焦点。
- **填输入框用原生 setter + input/change 事件**：React/Vue 的受控输入框只认这个，直接改 `.value` 会被框架改回去。
- **截图用 `<webview>` 的 `capturePage()`**：宽图先缩到 1280px，JPEG 质量 60，超过 1MB 再降质量。若渲染层拿不到可编码的图像对象，退路是 `webview.getWebContentsId()` 把 id 交给主进程，由主进程 `webContents.fromId(id).capturePage()` 截完回传。
- **快照给元素打标记**：注入脚本给命中的元素写 `data-clawbench-ref="r7"`，后面的点击/输入按这个属性找元素；每次快照前清掉旧的。
- **不做任意 JS 执行**（见「明确不做」）。

## 两个必须知道的代价

### 一、打开 `<webview>` 开关的连带风险

`<webview>` 标签要主窗口打开 `webviewTag` 开关才能用（`desktop/src/main/window.ts` 的 `webPreferences`）。开关一开，**页面里任何脚本都能造一个 `<webview>`**，指向任意网址、读它的页面内容、往里注入脚本。

这不是假设：托管应用页面（用户自己写的小应用）现在是**和主界面同页执行**的（`web/src/components/dock/HostAppFrame.vue` 直接把应用的样式与脚本挂进主界面文档），所以一个装进来的应用只要写几行代码就能拿到 `<webview>`。

主进程拦不住：`will-attach-webview` 事件不告诉你这个标签是谁创建的——应用脚本和我们的页签在同一个页面里，分不出来。

能做的只有**把它变窄，而不是堵住**：

- 在 `will-attach-webview` 里强制改掉每个 `<webview>` 的 `webPreferences`（`nodeIntegration: false`、`contextIsolation: true`、`sandbox: true`、**删掉任何 preload**）。这样最坏情况是「应用能打开一个网页读它的内容」，不是「应用能执行任意本机代码」。
- 导航白名单与权限拒绝按**分区**装（`session.fromPartition('persist:clawbench-browser')`），不只按我们的那一个标签装——否则应用自己造的 `<webview>` 会用默认分区绕过去。
- 桌面端「外部链接只交系统浏览器打开、其余协议一律拦」的那条规则（`window.ts` 的 `setWindowOpenHandler`）**不覆盖 `<webview>` 内部的导航**，得在分区上单独装一套。

要如实说清：这一条是**取舍**，不是没有代价。换来的好处是浏览器页签真的像别的插件一样——切页签、滚动、裁切、缩放全自动，不用自己报坐标，也不用处理「对话框被浏览器盖住」。

（另外两条路为什么没走：`WebContentsView` 原生子视图永远画在页面之上，对话框/抽屉/右键菜单盖到那块区域都会被它挡住，要维护一份「当前有没有浮层打开」的全局登记，且坐标要自己报；iframe 嵌不了第三方站点（对方的 X-Frame-Options / CSP 会挡），也拿不到跨域页面的内容。）

### 二、切走页签时 `<webview>` 的显隐

`TabPanel` 用 `v-show` 隐藏（`display: none`），`<webview>` 跟着父元素一起不可见，不需要额外处理。但 `v-if="everOpened"` 意味着**第一次打开页签才挂载**——在那之前 `<webview>` 不存在，认领也要等挂载后才发。

`<webview>` 的 `loadURL` 是异步的；AI 的导航动作要等 `did-stop-loading` 再取快照，工具本身返回时页面一定已经停稳。

## 谁算「浏览器主人」

- 浏览器只有一份（一个桌面窗口一个）。页签打开时前端调 `POST /api/browser/claim {client_id}` 认领，关页签时 `release`。
- 后来者认领即接管，前任收到 `browser_owner_changed` 事件，界面提示「已被另一台设备接管」——本地 `<webview>` 保留，但 AI 不再往它发命令。（**这条已被五期推翻**：多客户端之后不再有接管，见 [`docs/plans/2026-12-21-browser-multi-client-design.md`](2026-12-21-browser-multi-client-design.md)。）
- 没有主人（没开页签、或客户端离线）→ 工具立刻返回明确错误：「没有客户端打开浏览器页签，请让用户在桌面客户端打开它」。**不排队等**（和确认通道「人不在线就直接拒绝」一致）。
- 命令串行：同一时刻只放一条命令在飞，后来的排队，避免两个会话同时点同一个页面。
- 不按「发消息的那台设备」找人：第三方 CLI 的工具调用不带会话 id，而且用户可能用手机发消息、浏览器开在桌面上。按「谁开着页签」找，只有这一个答案。

## 安全边界

- 分区独立（`persist:clawbench-browser`），拿不到 ClawBench 自己的会话 Cookie；`<webview>` 无 preload、无 node、`contextIsolation` 与 `sandbox` 全开（**并在主进程的 `will-attach-webview` 里强制改回来**，不信任标签自己声明的属性）。
- 该分区的权限一律拒绝（摄像头、麦克风、定位、通知、剪贴板）。现有权限白名单只挂在 `session.defaultSession` 上（`desktop/src/main/index.ts:204`），新分区必须自己装一套拒绝处理器。
- 只允许 http / https 导航；`file:`、`javascript:`、自定义协议一律拦；`window.open` 被拒，改成在当前视图里导航。**这套规则装在分区上**，否则应用自己造的 `<webview>` 会绕过去。
- 证书错误沿用应用级那条（`certificate.ts` 的 `app.on('certificate-error')`）：自签可信任并继续，localhost 自动信任——本机开发服务器照常能用。
- 下载默认拦（提示「请用系统浏览器打开」），一期不做下载管理。
- 要如实说清：**AI 在这个浏览器里能做的事，等于用户自己坐在这儿能做的事**（包括已经登录的站点）。护栏是：全程可见、在对话里能随时停、工具能在设置里关掉、危险动作确认卡照常弹。不声称「AI 只读」。
- **还有一条挡不住**：开了 `<webview>` 开关后，用户写的应用脚本也能造 `<webview>`。见「两个必须知道的代价」。

## 接口（服务端）

新包 `internal/plugin/browser`（插件 ID `browser`，配置段 `browser`，`browser.enabled` 默认开）：

| 方法与路径 | 谁调 | 作用 |
|---|---|---|
| `POST /api/browser/claim` | 前端 | 认领 / 接管浏览器（`client_id`） |
| `POST /api/browser/release` | 前端 | 放弃认领 |
| `POST /api/browser/exec` | MCP 子进程 | 执行一个动作，阻塞到有结果或超时 |
| `POST /api/browser/result` | 前端 | 交回结果（`id`、`ok`、`text`、`image_base64`、`error`） |
| `GET /api/browser/state` | 前端 / 测试 | 谁在认领 |

- WS 事件 `browser_command`（定向发给主人）。现有 `SendToClient` 是**可重放**语义，命令被重放等于再点一次，因此要在 `ws.Manager` 加一个「定向、不缓冲」的发送方法。
- 新路由按规矩同步 `internal/api/openapi.yaml`（`openapi_drift_test.go` 双向校验路径与鉴权）。
- 配置：只新增 `browser.enabled` 一个字段——按规矩**不升 `config_version`**，重生成 `testdata/config_keys.txt` 快照，并同步 `docs/user-guide/configuration.md`。

## 客户端（桌面壳）

主进程侧只改三处，新增一个模块 `desktop/src/main/browserPolicy.ts`（纯函数、可单测）：

- `window.ts` 的主窗口 `webPreferences` 打开 `webviewTag: true`（**唯一必须改的开关**）。
- 主窗口挂 `will-attach-webview`：强制改写每个 `<webview>` 的 `webPreferences`（关 node、开 contextIsolation 与 sandbox、删掉 preload）。这一条是「开了开关之后最坏情况」的兜底，不信任标签属性。
- 用 `session.fromPartition('persist:clawbench-browser')` 给这个分区装：权限全拒、`setPermissionCheckHandler`、导航白名单、`setWindowOpenHandler` 拒绝并就地导航、下载拦截。**这些规则按分区装，不是按标签装**。
- 纯函数模块放策略：导航白名单（只 http/https）、截图缩放与降质、快照解析与 ref 生成、动作到注入脚本的拼装。

渲染层 `web/src/components/browser/BrowserPanel.vue`：

- 工具条（后退 / 前进 / 刷新 / 地址栏 / AI 状态灯 / 暂停 / 菜单）+ 一个 `<webview>` 元素（`partition="persist:clawbench-browser"`、无 preload、**不写 `allowpopups`**）。
- 标签上的 `webpreferences` 只当兜底：真正生效的是主进程 `will-attach-webview` 里的强制改写（两处都写，防的是「标签属性被改掉」这一种情况）。
- 监听 `<webview>` 的 `did-navigate` / `page-title-updated` / `did-start-loading` / `did-stop-loading` 更新地址栏与加载状态。
- 收到 WS `browser_command` 后用 `<webview>.executeJavaScript()` 跑注入脚本、`capturePage()` 截图，把结果 POST `/api/browser/result`。
- 认证：渲染层本来就带会话 Cookie，`/api/browser/*` 走普通登录态即可；**MCP 子进程调 `/api/browser/exec` 时带 MCP 令牌**（和 `internal/confirm` 同一套 `middleware.ClassifyMCPToken`）。

前端 `web/src/plugins/browser/`（页签声明 + 文案 + 设置项）、`web/src/composables/useBrowserPanel.ts`（认领、命令执行、结果回传）。

**注意**：桌面桥是跨版本契约（`web/src/utils/clawbenchNative.ts`、`desktop/src/preload/index.ts` 都在 `scripts/lib/client-guard.mjs` 的 `CONTRACT_PATHS` 里）。这一版**不需要新增桥成员**——`<webview>` 的 API 全在渲染层，主进程只改配置。若要新增，只加可选成员，不删不改；**不要在 `desktop/src/preload/` 下新建文件**（目录级路径是「全或无」，新增文件就得升协议号）。

## 分期

**一期（最小闭环）**：`webviewTag` 开关 + 分区规则 + 页签工具条与 `<webview>` + 上面 8 个工具 + 认领 / 执行 / 结果中转 + 配置开关 + 文档。目标场景：本机或内网网页，AI 打开、读、点、填、截图。

**二期（已实现）**：把「端口映射 → 沙箱打开」接到这个页签（裸窗口退役）、操作可视化（点之前闪一下目标框）、多标签、控制台错误回传（`page_errors`）、**服务端本机地址自动走端口映射**（见下）。**上传 / 下载没做**（下载在分区上被拦了，上传要另开一条能力，属于未做的部分）。

### 服务端本机地址怎么打开（已实现）

浏览器跑在用户的桌面客户端里，`127.0.0.1` 指的是**那台电脑**。AI 说「打开服务端 3000 端口的页面」时，如果直接开 `http://127.0.0.1:3000`，客户端会去连它自己，页面上是一句「拒绝连接」。

补法是复用已有的端口映射：`browser_navigate` 的地址若是回环地址（`127.0.0.1` / `localhost` / `::1`，且带端口），服务端先登记一条 forward 映射，再把地址换写成 `http://localhost:<客户端本地端口>` 发下去。这跟用户在端口映射面板上点「沙箱打开」是同一条路，只是由 AI 的调用触发。

三条边界：

- **两端在同一台机器时不改写**：按 WS 订阅时记下的远端地址（`ws.Manager.ClientRemoteAddr`，`EventsHandler` 在 `Subscribe` 之后记一次）判断主人是不是连在本机上；同机时 127.0.0.1 本来就是那台机器，建映射是多此一举，还会把地址改坏。
- **没写端口的不猜**：`http://localhost/` 通常是服务端自己那个网页服务，不是用户要的某个端口映射。
- **端口映射不出来时说清原因**：409 + 「端口 N 没法映射到客户端…请换一个端口，或让用户在端口映射里放开它」。注册表没起来（启动失败或测试里没装）时把地址原样交出，让客户端把真实的失败报回来。
- **没有在线客户端时不建映射**（`Broker.HasLiveOwner`）：没人开着页签时建的那条会留在注册表里，而用户从来没要过它。

**改写只是第一步**：客户端本地那个监听端口不是服务端能开的，得由前端调原生桥来建（`usePortForward().ensureLocalListener`，浏览器面板在 navigate 之前调它）。注册表里有记录 ≠ 这台机器上有人在听；少了这一步，地址改成 `localhost:<端口>` 之后浏览器打开仍是「拒绝连接」，与没改写一样。

代码在 `internal/plugin/browser/loopback.go`（纯逻辑 + `prepareNavigate`），接线在 `routes.go` 的 `serveExec`（只对 `navigate` 生效），客户端那半步在 `web/src/composables/useBrowserPanel.ts` 的 `ensureLocalPortFor`。

**三期（安卓已实现，鸿蒙未做）**：安卓端复用同一套协议与同一份页签界面——网页由原生盖在页签的网页区上（安卓的 WebView 里放不了另一个 WebView），执行脚本走 `evaluateJavascript`、截图把视图画到 Bitmap；见 `android/app/src/main/java/com/clawbench/app/EmbeddedBrowser.java` 与 `web/src/utils/androidBrowserBridge.ts`。与桌面端的差别：安卓没有独立存储分区（共用 Cookie/存储）。鸿蒙同理未做。

## 明确不做

- 服务端 / 无头浏览器：要往服务端塞一个 Chromium，跟「一个二进制、不开 cgo」冲突，而且用户看不见。
- 任意 JS 执行：**一期不做，现已补上 `browser_evaluate`**（在**页面里**跑模型给的脚本，只交 JSON 能表示的值、封顶 8000 字、不附快照；靠工具开关控制，**不过确认闸**——`/api/browser/exec` 是所有动作共用的路径，按路径拦会把点按钮也变成确认题）。**仍不做**的是 Playwright 的 `browser_run_code_unsafe`（在工具进程里跑任意代码）：我们这边没有 `page` 对象，抄要另造一套等价 API，且等于把客户端进程（渲染层的 `ClawBenchNative` 桥 / 主进程的 Node）交给模型。细节见 [`docs/spec/features/client-browser.md`](../spec/features/client-browser.md)。
- 共享 ClawBench 应用本身的 Cookie / 登录态。
- 手机端一期不做（屏幕小、看不到并排，WebView 的驱动能力另算）。
- 不为「应用能不能造 `<webview>`」做隔离层：应用同页执行是既成事实，隔离它需要把应用页面搬回沙箱，那是另一件事。

## 测试

- Go：broker（认领 / 接管 / 无主人 / 超时 / 串行队列 / 客户端断开）、插件注册与门控、MCP 工具文件的参数与错误文本、配置默认值与键快照。
- 桌面：`browserPolicy.ts`（导航白名单、截图参数、快照解析与 ref 生成、`will-attach-webview` 的改写结果）纯函数单测；`windowOpen.test.ts` 同风格的接线守卫，钉住主窗口开了 `webviewTag`、且 `will-attach-webview` 会剥 preload。
- 前端：页签清单守卫（`order` 唯一、`id` 等于目录名）、面板组件测试、认领状态机测试。
- 端到端：一期不做自动化 E2E（要真起 Electron），交付说明里给一份手动验证清单。

## 风险与取舍

- **开了 `<webview>` 开关就等于把「造一个浏览器」的能力交给页面里任何脚本**（包括用户写的应用）。兜底是强制改写 `webPreferences` + 按分区装规则，不是堵住。这是本轮明确接受的取舍。
- 链条长（AI → MCP 进程 → 服务端 → WS → 渲染层 → 页面），每一步都有超时。动作超时定 30 秒、导航 60 秒；超时给模型的措辞要写明「可能已经执行了」，避免它重试造成重复点击。
- 模型看不看得到图取决于它的视觉能力：快照的文字是主路径，截图是补充。

## 四期（已实现）：执行层换到 CDP

**为什么换**：注入脚本对页面来说是个黑盒——点击是脚本伪造的（`isTrusted` 为假）、
看不出页面在忙什么（没有网络视图）、页面弹窗时整页停住而我们连「弹了」都不知道。
Electron 的 `webContents.debugger` 就是 Chrome DevTools 用的那套协议（CDP）：
真实输入事件、网络/控制台事件、弹窗控制。

**换成什么**：桌面端把动作交给**主进程**执行（`desktop/src/main/browserDriver.ts`），
渲染层只保留两件事——取快照（在页面里读 DOM，脚本的长处）与把结果交回服务端。
安卓端仍在页面里跑注入脚本（安卓的 WebView 拿不到这些），两条路按桥在不在选：
`ClawBenchNative.browserAction` 有就走主进程，没有就走老路。

**协议面**：新增 `browser_hover`（悬停）/ `browser_select`（下拉框）/ `browser_find`
（按文字找元素）/ `browser_wait`（等文字出现、消失、元素出现、或等一段时间）/
`browser_dialog`（回答 alert/confirm/prompt）。工具总数 51 → 56。

**四件被实测推翻的事**（都是真机跑出来的，不要按直觉改回去）：

1. **`Page.enable` 必须在 attach 时发**。不发就收不到任何 `Page.*` 事件——弹窗
   弹着、我们这边什么都不知道，动作挂到 30 秒超时。
2. **弹窗是模态的：`Input.dispatchMouseEvent` 的 `mouseReleased` 会一直等到弹窗被
   回答才返回**。所以一次会弹窗的点击必须**和弹窗事件赛跑**（`Promise.race`），
   不然要挂到超时。做法是弹窗一出现就把动作提前结束，把「页面弹了 X」交回给
   模型。
3. **绝不替模型按「确认」**。`confirm("确定删除吗")` 自动答 accept 就是替用户做
   了决定。弹窗只由显式的 `browser_dialog` 回答。
4. **主进程只连 `<webview>`**（`wc.getType() === 'webview'`）。渲染层传的是一个
   webContents 编号，不校验就等于让渲染层能用 CDP 驱动应用自己的页面。

**遮挡检查**：点击前用 `document.elementFromPoint` 问「这个位置上到底是谁」，
被别的东西盖住就**拒绝点击并说出是被谁挡的**（`<div#cover>`）——注入脚本那会儿
一律返回「成功」，AI 以为点到了。

**桌面桥**：`browserAction` / `browserAttach` / `browserDetach` / `browserDialog`
四个**可选**成员（老壳没有，前端按 undefined 走回老路），不改协议号。
