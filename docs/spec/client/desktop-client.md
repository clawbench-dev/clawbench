# 桌面端客户端

ClawBench 桌面端是基于 Electron 的跨平台客户端（Windows / macOS / Linux），让用户在 PC 上获得接近原生 App 的体验：独立的桌面窗口、原生右键菜单、系统级通知、SSH 端口映射、文件保存对话框，以及把外部链接交给默认浏览器打开的行为。它与 Web 前端共用同一套 Vue App，桌面端只负责提供 Web 环境之外的桌面能力，因此面向用户的功能几乎全部来自服务器端与 Web UI。

桌面端曾在 2026-09-02 被整体移除，理由是"Web 已够用"。恢复它的直接动因是 **Web Push 在桌面端不可靠**：浏览器要求 secure context，且会节流/冻结后台标签的事件循环，页面内的 `Notification` 在标签被冻结时根本不会触发。一个常驻的桌面壳才能保证"窗口最小化时仍能弹系统通知"，而这正是 AI 长任务场景的核心诉求。

## 流程图

### 窗口、链接与原生能力

```mermaid
flowchart TD
    A[启动 app] --> B[initStore + registerBridge]
    B --> C{平台是 Windows / Linux?}
    C -->|是| C1[无边框窗口<br/>AppHeader 自绘最小化/最大化/关闭]
    C -->|否| C2[原生帧<br/>macOS 保留左上角交通灯]
    C1 --> D{已配置 serverUrl?}
    C2 --> D
    D -->|是| E[loadURL 加载服务器]
    D -->|否| F[内置登录页选择服务器]
    E --> G[用户点击链接/右键]
    G --> H{目标 Origin 是否等于服务器}
    H -->|否| I[shell.openExternal 默认浏览器打开]
    H -->|是| J[窗口内正常导航]
    G --> K[原生上下文菜单]
    K --> L[剪切/复制/粘贴走系统 role<br/>复制链接/复制图片按语言翻译]
```

窗口形态在创建时由平台决定：Windows / Linux 无边框（控制簇由 Web UI 画在 header 右侧），macOS 保留原生帧（系统交通灯在左上角）。**只有 Windows / Linux 自绘**是因为两平台的控件位置惯例相反——macOS 的左上角交通灯有极强的肌肉记忆，把控制搬到右上角会与用户预期冲突；而 macOS 若只隐藏标题栏保留交通灯，header 右侧就会出现一个空簇或"按平台静默不同的 header"，不如保留原生帧来得更小更可预测。

**窗口位置与大小跨重启记忆**（`windowGeometry.ts` 是纯模块、无 electron import，故可单测）。三处取舍：①**最大化时存的是「还原后的矩形」**而不是当前全屏矩形——否则下次取消最大化会得到一张铺满屏幕的"普通窗口"；②保存的矩形必须与某个显示器的**工作区**有足够重叠才采用（阈值 64px，即一个还能抓住的拖拽手柄），否则窗口会恢复到已被拔掉的显示器上：不可见、也没有任何入口能把它拉回来；③最小尺寸 640×480 兜底，且非有限数（NaN / Infinity）一律判为不可用——`setBounds` 收到这类值会抛错。

外部链接判断以服务器 Origin 为边界，且用**白名单**而非黑名单：只有 `http`/`https`/`mailto`/`tel` 会被处理，其余（`file:`、`javascript:`、`data:`、自定义协议，以及无法解析的 URL）一律 `block`——绝不交给 OS 协议处理器或窗口。白名单内的 URL 再按 Origin 分流：等于服务器 Origin 的在窗口内导航，否则交给默认浏览器。这样 AI 生成的 localhost 端口 URL 与同服务器资源仍可在窗口内使用，而第三方链接不会劫持应用窗口。

### 最小化时的通知投递

```mermaid
sequenceDiagram
    participant 前端 as 渲染进程
    participant Preload
    participant 主进程
    participant OS as 系统通知
    前端->>Preload: nativeNotify(title, body, nav)
    Preload->>主进程: ipcRenderer.invoke
    主进程->>OS: new Notification
    Note over 前端,主进程: 窗口最小化/隐藏时依旧投递<br/>不依赖页面 JS 事件循环
    OS-->>主进程: 用户点击
    主进程->>主进程: restore()/show() + focus()
    主进程->>Preload: clawbench-open-session / -task / -forge
    Preload->>前端: window.dispatchEvent(CustomEvent)
```

通知必须走主进程而非页面内 `new Notification()`——浏览器与 WebView 会节流或冻结后台标签的事件循环，最小化时页面里的通知代码根本没有机会执行。因此桌面壳在前端侧被识别为**独立环境**（`isDesktopApp`，由 preload 注入）：Android 为省电写的"隐藏即断开 WS"策略**不能**套用到桌面壳，否则通知的事件源（WebSocket）在最小化瞬间就断了，通知逻辑再正确也无事可做。

## 功能与设计要点

### 功能清单

- **桌面窗口**：主窗口默认 1280×800，连接配置的服务器地址；首次启动或服务器不可达时展示内置登录页供选择服务器，避免出现空白窗口
- **无边框窗口与自绘窗口控制（Windows / Linux）**：这两个平台去掉原生标题栏，改在 AppHeader 最右侧画最小化 / 最大化-还原 / 关闭三个按钮；**macOS 保留原生帧**，其左上角交通灯不动，Android / 浏览器不显示。平台判定只有一份（`desktop/src/main/windowChrome.ts`，纯模块、无 electron import、可单测），经同步 IPC 回答渲染层"是否自绘控制"——渲染层**不得按 UA 自行推断**（sandboxed preload 拿不到 UA，且第二份平台表会静默漂移）。未知平台一律回退原生帧：无边框却没有可用控制簇的窗口无法关闭或移动，是最坏结果。窗口是否最大化以**窗口本身为权威**，中间按钮只做 toggle 而非自行维护状态（`maximize`/`unmaximize` 事件回推给渲染层），避免两侧状态分歧。**进入主界面前的登录页、启动遮罩与断线重连 / 重启遮罩同样有这套最小化 / 最大化-还原 / 关闭三键**（此前只有关闭按钮），最大化图标跟随窗口真实状态
- **关闭按钮的三种行为**：点右上角关闭（或 Alt+F4 / 任务栏「关闭」/ 窗口 X）时不再直接退出，而是按持久化的 `closeAction` 走 `ask`（每次询问）/ `tray`（隐藏到托盘，程序继续在后台跑）/ `exit`（退出）。对话框带「记住我的选择」，勾选后写入 Electron store，设置 → 通知 →「桌面与系统 → 关闭主窗口时」可随时改回。**拦截必须挂在窗口自己的 `close` 事件上**：只有关闭按钮走 IPC，Alt+F4 与任务栏那条路径根本不经过 IPC，只接 IPC 会一半询问一半退出。**托盘图标的生命周期与胶囊功能解耦**（`trayWanted()` = 胶囊开关或 `closeAction==='tray'`）：选「最小化到托盘」却没有图标等于把应用藏起来且再也打不开，所以隐藏窗口前先确保图标存在，建不出来就弹提示并保持窗口打开；反过来关掉胶囊功能也不能无条件销毁图标。`app.quit()`（托盘退出、自升级、`window-all-closed`）经 `before-quit` 置位后一律放行，否则「退出」会被自己拦成对话框；**会议守卫挡下卸载时要清掉这个位**，不然用户选择「留在会议中」之后的下一次关闭会跳过询问直接退出。决策部分是纯模块 `closePolicy.ts`（可单测），胶水在 `closeFlow.ts`；**macOS 不参与**（保留原生帧，红灯本来就只关窗口不退出）
- **登录/启动加载屏**：窗口创建后先展示一个原生加载屏（对齐 Android 的 splash），覆盖在页面之上，等页面加载成功（`did-finish-load`）后再淡出——用户看到的不是一片空白或半成品页面。**页面加载成功必须取消连接超时**，否则一次成功的加载也会被上一轮的超时计时器误判；**复用同一个浮层页面时必须清除上一次的淡出类**，否则第二次连接时浮层整层透明、看起来像没显示。**登录页的装饰背景层必须排在所有交互浮层之前**：无边框窗口的 `<body>` 是 `-webkit-app-region: drag`，装饰层继承 drag，而 Chromium 取 DOM 顺序**最后**覆盖该点的元素——装饰层若排在 splash / 版本 gate 之后会吃掉整屏点击（按钮全部无响应，但 `elementsFromPoint` 仍报告命中的是按钮），详见 [design-guide 红线 3](design-guide.md)。**加载页必须每次显示都重读原生主题/语言**：其 `<head>` 脚本只执行一次，否则主题会冻结在首次加载值（实测同一时刻 web 页是 gruvbox-dark 而加载页仍是 github-dark）。**整合包必须先等服务端就绪再导航**：窗口在启动时就创建并显示加载环（`startupGate.ts`），但 `loadURL` 要等 `startEmbeddedServerIfPresent()` 结束；健康探针还要核对 `/api/health` 的 `pid`，确认应答的是本次要用的服务端（新拉起的子进程，或上次启动接管下来的后台进程），而不是端口上无关的 ClawBench 实例。答错的实例会让页面停在它即将失效的端口/会话上，WebSocket 永远重连不上——只有重新登录（导航到壳刚写入的新地址）才能恢复。**
- **自签名证书可「信任并继续」**：连接使用自签名证书的自建服务器时，Chromium 默认拒绝、桌面端此前直接弹回登录页只显示一行错误——用户无法连接。现改为在主进程 `app.on('certificate-error')` 弹出**原生对话框**（信任并继续 / 取消连接），确认后放行并**按 origin 记住该证书的指纹**（electron-store `trustedCertificates`，重启后仍有效；Android 侧按地址记在 prefs 里，见 [android-integration.md](android-integration.md)）：指纹一致直接放行，**证书换了（重装/轮换/中间人）会重新弹窗**，因此「记住」不会退化成「以后不校验这台机器」；设置 → 安全 →「已信任的证书」可一键清除。**同一次连接只弹一个框**：一次导航会同时触发主框架与页面刚打开的几个 socket 的 `certificate-error`，每个事件都被暂停等待答复，逐个弹窗会把同一个问题问两三遍——弹窗经 `SingleFlightPrompts`（纯模块、可单测）按 origin 合并，后来的请求共享第一个框的结论。localhost 隧道（证书必然不匹配）自动信任；**信任覆盖该 origin 的全部请求**——证书校验按 socket 进行，WebSocket 与每个新连接的 `fetch` 都会各自触发 `certificate-error`（`isMainFrame=false`），只放行主框架导航会出现「界面能打开、随后大部分接口失败」；第三方子资源失败仍不提示（交给 Chromium 默认拒绝，绝不弹阻塞对话框）。决策逻辑是纯模块 `certificatePolicy.ts`（可单测），electron 胶水在 `certificate.ts`
- **原生上下文菜单**：Electron 原生右键菜单覆盖可编辑输入框（剪切/复制/粘贴）、文本选择（复制）、链接（复制链接）、图片（复制图片）。剪切/复制/粘贴使用 Electron role 由操作系统自动本地化，仅复制链接/复制图片两个自定义项按当前应用语言提供文案
- **外部链接默认浏览器打开**：白名单协议（`http`/`https`/`mailto`/`tel`）中，指向服务器 Origin 之外的链接交给系统默认浏览器打开；同服务器 Origin 的链接在窗口内导航；白名单之外的协议一律阻止
- **JS Bridge**：通过 IPC（`native:*`）暴露原生能力——服务器列表与凭据管理、SSH 端口映射、文件下载（保存对话框 + 下载后定位）、分享、系统通知、主题、语言、日志捕获、屏幕常亮。与 Android WebView 共用同一套前端接口（`web/src/utils/clawbenchNative.ts`）
- **主进程 HTTP 调用必须自带 Cookie**：主进程没有 `document.cookie`，Cookie 在 Electron cookie jar 里。`/api/fs/raw/`（文件下载）是鉴权端点且要求项目 Cookie，因此 `fetchToFile` 经 `clientLog.getCookieHeaderForUrl(url)` 取 jar 里**全部**适用 Cookie（只匹配 session 名会缺 `clawbench_project` 而 403），并设 `rejectUnauthorized:false`（自签名证书，与 tunnel/clientLog/h2Transport 一致）。这条链是产品内下载进度条重构（把浏览器自动带 cookie 的 `<a download>` 换成主进程流式传输）时引入的缺口——服务端返回 401/403，进度条 3 秒兜底静默收尾，用户看到的是「选了目录什么都没发生」。分享（`native:share-file`）同走该函数
- **已读消除原生通知**：系统通知只设 `setAutoCancel` 时，仅在点击通知本身时消失；用户手动打开 App 读消息后，旧通知仍留在通知栏，再点会重复派发深链、重复加载会话。因此主进程按 subject 键控保留 Notification 句柄，`native:dismiss-notification` 供渲染层在收到 `read` 事件时撤销对应通知（Android 侧同型，见 [推送通知](../features/push-notifications.md)）
- **多服务器与凭据**：服务器列表里每个服务端各存各的密码（safeStorage 加密在各自 entry 内，keychain 不可用时降级为带标记的明文），因此在多个实例间切换都能自动登录；连接失败时回退登录页并展示失败原因（认证失败 / 网络不通 / 该服务端没存过密码三种区分）。**内嵌（本机）服务的启动 / 重启与在线探测走桌面原生桥**（`native:start-embedded-server` / `restart-embedded-server` / `probe-server-online`），切换对话框里内嵌服务单列一块、带「内嵌」标记和启动 / 重启按钮，每行名字前有在线圆点
- **多实例（复制目录多开）**：**安装目录自己带一份数据**——Windows / Linux 是 `<目录>/profile`，macOS 是 `<App>.profile`（挨着 `ClawBench.app`，因为签名 bundle 不能写入）。这一份同时挂作 Electron 的 `userData`（electron-store 的设置文件、壳日志）与 `sessionData`（Chromium profile：cookies、localStorage——主题、面板布局、单标签页锁全在里面），所以复制目录连同配置一起复制，改名/移动配置跟着走，删掉一份另一份不受影响。`app.setPath` 必须在 `requestSingleInstanceLock`（锁按 userData 键控）与 `initStore` 之前，故 `index.ts` 在模块作用域第一行调用 `instanceProfile`（`desktop/src/main/instance.ts` 的 `applyInstanceProfile`）。**升级交接必须带 `--instance-root <安装目录>`**（`currentInstanceArgs()`）：新进程跑在共享的 `~/.clawbench-desktop/app-<version>` 里，路径已不能说明它属于哪一份。**首次启动迁移旧数据**：旧版把数据放在 appData，目录名随打包标识与是否目录复制而不同（`@scope/名字`、`名字`、`名字-哈希`、productName）。**不再按身份猜**：扫描 appData（`@name` 作用域目录向下一层）里名字含 clawbench 且带 `clawbench.json` 的目录，**按 `clawbench.json` 修改时间从新到旧**依次尝试，再退到本目录旧位置与默认目录，拷进新的 `profile`（跳过 Chromium 单实例锁文件）。目标 `profile` 只有 electron-store 默认值（无 serverUrl / servers / deviceLocalId / 信任证书）时允许被覆盖——所以「先跑过一次空配置」的客户端也能在旧数据出现后被接管。**标记在 `profile` 外面（`<profile>.migrated`，内容是来源目录）**：迁成功过就永远不再迁（删掉 `profile` 就是全新）；一次没找到则只要 `profile` 仍是默认值就每次启动重试。写不进去（Program Files、只读介质）时退回共享 appData 目录并在日志说明。托盘提示与窗口标题对第二份以后带上目录名，否则两个图标/窗口无法区分。
- **SSH / h2 端口映射**：桌面端内置 ssh2 客户端（以及默认启用的 h2 流隧道，见 [SSH 隧道](../infra/ssh-tunnel.md)），读取服务器公开的 `/api/ssh/info` 获取 SSH 端口与用户名，用 safeStorage 加密存储的密码建立连接，把 localhost 端口映射到服务器端口。设置页提供 **SSH / HTTP/2 二选一**传输选择器（默认 HTTP/2），选择持久化到 Electron store 并在下次重连生效；桥暴露 `native:get-tunnel-transport`（偏好）、`native:get-active-tunnel-transport`（实际承载本次连接的线缆）与 `native:set-tunnel-transport`（只接受 `'ssh' | 'h2'`）
- **界面缩放**：外观设置里的「自动适配」按钮**点一次**按当前屏幕分辨率算出合适的缩放并写入「界面缩放」滑块（1080p 为基准，上限 200%；已由系统缩放过的屏幕不二次放大），之后倍率是普通存储值、不会随屏幕变动。**这条链路在所有宿主上完全相同**——缩放经根字号（`--ui-scale` / `--dp`）实现，桌面壳**不再**走 `webContents.setZoomFactor`：原生缩放会缩小 `innerWidth` 并压制页面里所有 ResizeObserver，dock 溢出计算得靠人工补测，且与浏览器/Android 产生两套坐标空间。`Ctrl+滚轮` / `Ctrl+=` / `Ctrl+-` / `Ctrl+0` 仍是 Electron 原生页面缩放（与外观缩放**互相独立、可叠加**，比例按站点记忆），光标在终端 / PDF / PPT 预览内时缩放的是该内容本身
- **系统通知**：AI 完成、任务执行、仓库事件通过原生系统通知展示；点击通知恢复窗口并导航到对应会话/任务/仓库详情。冷启动时通知先于页面加载到达，导航载荷暂存，等渲染进程显式握手后再派发
- **桌面悬浮状态胶囊**：Android 那颗桌面胶囊的桌面对应物，两者共用设置里的**同一个开关**（`floatingStatusWindow`，默认关）——一个只对 Android 生效的开关会让桌面这颗根本没有入口，而托盘上的「关闭」又会让它再也回不来。计数由**主进程自己**轮询 `/api/ai/sessions/overview` 算出（与手机端同一套口径，网页不必配合喂数），托盘图标的 tooltip 与胶囊共享同一份数字，所以胶囊隐藏时托盘仍然是最新的。三计数互斥规则与 Android 完全一致（等你处理 > 运行中 > 未读），一个和手机数字打架的桌面胶囊比没有更糟。**拖动由主进程驱动，不用 `-webkit-app-region: drag`**：拖拽区一旦交给 OS 就等于把整个胶囊变成标题栏——右键弹系统菜单、DOM 永远收不到 click，「点一下回到应用」这个唯一的高频动作就没了
- **屏幕共享发布端**：见下方「屏幕 + 声音共享（发布端）」。入口在左栏 Dock 的「视频会议」页签（跨平台同一入口，顶栏不再有共享按钮），会议进行中页签上挂主题色圆点
- **应用自升级**：见下方"自升级"与"分发"两节
- **会话缓存强刷**：`Ctrl+Shift+R`（macOS 为 `Cmd+Shift+R`）清空会话缓存与存储数据后硬刷新窗口；`F12` / `Ctrl+Shift+I`（macOS 为 `Cmd+Option+I`）开关开发者工具。这些键经 `before-input-event` 在窗口自己的事件路径上认领，其余按键（尤其 `F5`）原样交给页面——终端与文件管理器都在用 `F5`，而 OS 级 `globalShortcut` 会让页面再也收不到它。应用菜单被置为 null，因此开发者工具入口必须由这里提供
- **麦克风与屏幕捕获权限**：授予 `media`（麦克风/摄像头）与 `display-capture`（屏幕捕获）两个权限值——它们是**独立的**，只放行 `media` 会让 `getDisplayMedia` 以 `NotAllowedError` 失败。同时实现 `setPermissionCheckHandler`：Electron 要求 request/check 两个都实现，缺 check 会让 `enumerateDevices()` 返回空 label。其余权限请求默认拒绝
- **屏幕 + 声音共享（发布端）**：`getDisplayMedia` 在 Electron 里**不会自己弹选择框**，必须由主进程 `setDisplayMediaRequestHandler` 指定源。渲染层先 `native:list-capture-sources` 拿到屏幕/窗口列表并渲染选择器，再用 `native:set-pending-capture-source` 声明本次要抓哪个源；**该声明是一次性的**（handler 消费后立即清空），否则任何页面后续调用 `getDisplayMedia` 都能静默抓屏。**系统声音（loopback）仅 Windows 支持**，其他平台 `native:get-audio-capture-support` 返回 `systemAudio: false` 并给出原因，UI 不得提供该开关。共享期间 `native:set-publishing-active(true)` 关掉窗口的后台节流——最小化后 Chromium 会降频定时器，编码器随之停摆、所有观众画面冻结
- **安全上下文**：桌面壳加载的是局域网 `http://` 地址，Chromium 不视为安全上下文，`navigator.mediaDevices` 因此为 `undefined`——麦克风、屏幕捕获、WebCodecs 全部不可达。启动时在 `app.whenReady()` **之前**把**已保存的全部服务器 origin**（`serverUrl` + `servers` 列表，只取 `http://`）拼成逗号列表加 `unsafely-treat-insecure-origin-as-secure`——只作用于用户自己配置的服务器，不是全局关闭；该开关不支持通配符（实测 `http://*` 无效）。Chromium 只在启动时读一次，因此连接一个**不在列表里的新服务器**时会自动重启一次应用（`secureContext.ts` 的 `needsSecureContextRelaunch`，URL 先落盘，重启后即覆盖），避免"切完服务器会议就建不了、只能手动重启"
- **跨应用语音听写（Windows）**：在别的程序里也能用录音快捷键——主进程把 `stt.shortcut_key` 注册成系统级全局键，识别出的文字由 `input-helper.exe` 的 `kind:"text"` 注入打进当前聚焦窗口。**全局键只能做切换**（Electron 只报按下、按住约 25 次/秒重复触发、拿不到松开，实测），**只在本窗口没焦点时注册**（否则 OS 先吞掉按键，页内听写失效），**打字前复查焦点**（中途切回本窗口就不往自己窗口打字，文字退回胶囊）。提示条是不可聚焦的独立窗口，画在鼠标所在显示器上
- **截图工具（Snipaste 式）与窗口拾取（仅 Windows）**：全局快捷键（默认 F1）抓鼠标所在显示器的冻结画面，覆盖在该显示器上的无边框窗口里拖框、批注、复制/保存/贴图。**窗口只能从操作系统问**——拾取页是全屏的，自己看不见下面是什么；它经 `native:probe-window` 问 `input-helper.exe`（同一份 NDJSON 助手，新增 `probe-window` 请求，回复多一个 `result` 字段；事件请求的回复形状不变，靠请求序号 FIFO 对位）。窗口用 `EnumWindows` + `DwmGetWindowAttribute(DWMWA_EXTENDED_FRAME_BOUNDS)`（含 DWM 外框而不是会多出不可见缩放边框的 `GetWindowRect`），**只排除拾取页自己的句柄（`exclude_hwnd`），绝不按进程排除**（按 PID 排除会把应用主窗口也排除掉，指针明明在主窗口上却选中它背后的窗口），并跳过桌壳（`Progman`/`WorkerW`）、cloaked、最小化、`WS_EX_TRANSPARENT` 点击穿透（挡在最上面但用户看着它下面的内容）与零面积窗口；**候选按 z-order 取第一个命中**，被挡住的窗口不会被选中（只有露出来的部分才算它的）。坐标全走物理像素，拾取页按 `display`（初始化时主进程给的显示器物理矩形）换算成 CSS 像素并夹到页内。取色放大镜（`#pik`）是「贴着鼠标追」的小窗，尺寸压到 108px 网格（`PICK_SIZE`），否则会遮住正要采样的那片画面。**交互照 Snipaste：悬停即高亮、单击即选中**（不存在要先「进入拾取模式」的一步）——指针在没有拖拽的情况下按下松开就提交当前高亮的窗口，真正拖框仍是手动选区。**选区一旦确定就收尾**：悬停预览停止（遮罩的亮洞固定在当前选区），选区外按下不再新建选区，右键清空选区后恢复悬停选取。控件级拾取（UI Automation）已整体移除：没有「选控件」按钮、没有 Tab 层级切换、没有 `probe-elements`。**编号工具（`data-tool="number"`，快捷键 n）**：点一下就在指针处放一个圆形编号徽章（实心圆 + 白字数字），数字按 `nextNumber` 递增，`undo()` 调 `syncNextNumber()` 把它回退到剩余最大值 +1（Ctrl+Z 连编号一起退），数字用 `actualBoundingBoxAscent/Descent` 按墨水盒居中（`textBaseline: middle` 会让 7 这类数字偏上），可拖动、八个手柄可缩放、滚轮改变徽章大小，悬停不出抓取框（指针本身就是动作）；选中某个标注后按 Delete / Backspace 删除选中的那个（与撤销不同：撤销删最后一个，拖拽进行中忽略删除）。选中色块的高亮要把规则写成 `#bar button.swatch`：`#bar button` 的 `border: none` 会压掉裸 `.swatch` 的边框，当前颜色此前因此没有任何视觉提示。**高亮不是描边而是一块「亮的洞」**：同一套 `drawDim` 四块压暗罩，选区未定时把悬停目标（`hoverTarget`）当洞，所以是「这块亮、其余暗」，`#pickBox` 只留定位、不再画虚线边框。**指针下没有窗口（空桌面）时目标是整块屏幕**（`screenTarget()`），单击即选全屏——不存在「这里没有窗口」的失败态。**不支持该特性的环境（非 Windows / 无助手）必须照旧是手动拖框**——初始化回复里 `pick:false` 时拾取页不启动拾取，否则每次探针都失败，把原本能用的拖框一起卡死。`probe-window` IPC 只对拾取页发送方开放（`isOverlaySender`），主窗口问不到桌面窗口列表

### 多实例：每个安装目录自带一份数据

判定集中在 `instanceProfile.ts`（纯模块、无 electron import、可单测），`instance.ts` 是胶水（读 argv、调用 `app.setPath`、迁移旧数据）。优先级从高到低：

| 情况 | 数据位置 |
| --- | --- |
| 命令行带 `--instance-root <目录>` | 该目录的 `profile`（自升级交接，进程跑在共享版本目录里） |
| 命令行带旧版 `--instance <id>` | 旧规则的 appData 目录（仅兼容旧壳交接） |
| 未打包（开发运行 `electron .`） | 共享 appData 目录，不建 `profile` |
| 无 `--instance-root` 且可执行文件在 `~/.clawbench-desktop` 下 | 已记录主安装目录的 `profile`（没有记录时才用共享 appData 目录） |
| 其余打包运行 | `<安装目录>/profile`（macOS：`<App>.profile`） |

**从共享版本目录启动必须回到已记录安装目录的 `profile`**：直接运行 `~/.clawbench-desktop/app-<版本>/clawbench-desktop.exe`（没走自升级交接）时若退回共享 appData，那个目录只是便携化之前的旧副本，安装目录自己写的是 `<目录>/profile`——同一个安装会在两份数据之间来回切，localStorage 一会儿有一会儿空，表现为布局、主题每次启动都恢复默认（服务端日志里同一个 IP 出现两个交替的 `client_id`）。`primary-install.json` 记着主安装目录，就用它的 `profile`；什么都没记录才退回 appData。

**为什么不再「猜主安装」**：旧实现把数据全放 `appData`，每次启动靠记录的主安装目录判断这是主安装还是副本，两个方向都会猜错——两份分别下载的安装抢同一份默认配置；记录的主目录临时不在（改名、重装到别的目录）时另一个目录被当成「移动过来的主安装」夺走默认配置，原目录随后只剩空白配置（用户的布局丢失）。数据放在安装目录里之后没有东西要猜。

**迁移**：第一次以新布局启动时，按旧规则算出该目录原来用哪份 appData 目录（主安装 → 默认；副本且主目录还在 → 默认-哈希；主目录不在 → 默认），把里面内容拷进新 `profile`（跳过 `SingletonLock` / `SingletonSocket` / `SingletonCookie` / `*.lock`）；新 `profile` 已有 `clawbench.json` 时不覆盖。目标目录写不进去时退回共享 appData 并在日志说明。

**两份客户端仍共用两个全局目录**：`~/.clawbench`（服务端数据，一个目录只跑一个服务端，后启动的副本接管同一个）和 `~/.clawbench-desktop`（升级下载的版本文件与 `current` 指针）。所以「复制目录」多开的是**客户端**，不是第二个本机服务端；要两台服务端，副本应当连另一台机器。

### 自升级：侧装 + 指针

```mermaid
flowchart TD
    A[启动/手动检查] --> B[GET /api/desktop/latest]
    B --> C{tag 为空?}
    C -->|是 dev 构建| D[隐藏下载入口，不报错]
    C -->|否| E{语义化版本比较，有更新?}
    E -->|否| F[结束]
    E -->|是| G[按候选 URL 列表依次降级下载 zip]
    G --> H[SHA256 校验 → 解压 → 剥顶层目录 / 拒绝路径穿越 / 恢复可执行位]
    H --> I[侧装到 app-version/]
    I --> J[翻转 current 指针]
    J --> K[显式 spawn 新二进制重启]
```

冷启动时的指针解析（与上图是两条独立路径）：

```mermaid
flowchart TD
    A[冷启动] --> B[读 current 指针]
    B --> C{目标存在且非自身?}
    C -->|是| C2{目标比当前版本新?}
    C2 -->|是| D[spawn 目标版本并退出当前进程]
    C2 -->|否| E[清掉坏指针，继续用当前版本]
    C -->|否| E
```

运行中的进程无法覆盖自身（Windows 上尤其如此），因此**采用"侧装 + 指针"而非原地替换**：新版本解压到独立目录 `~/.clawbench-desktop/app-<version>/`，再改写 `~/.clawbench-desktop/current` 指针；**应用自己**在启动最前面（任何窗口创建之前）解析该指针决定运行哪个版本。指针缺失、目标目录不存在、指向自身，或**指向的版本比当前正在运行的更旧**，都清掉指针、继续用当前版本启动——失败可回滚、旧版本保留，且被删坏或写坏的升级永远不会让应用打不开。

指针只负责把用户**往前推**（它由应用内升级写入）。「指向更旧的版本就不接管」是必须的：手动装的新版 exe 一启动就会被旧指针拽回 `app-<旧版本>`，表现是「装了新版但关于页还是老版本号」，而且会一直静默丢掉新版本里的修复（比如 v0.144 才有的桌面剪贴板通道，缺了它终端 Shift+Insert 就报「无法读取剪贴板」）。读指针的职责必须在应用内：原先承担这件事的 npm 启动器已随 npm 渠道一起移除，若沿用"只有启动器读指针"的设计，双击 Release 解压出的旧 exe 冷启动时会静默退回旧版。

重启**必须显式 spawn 新二进制**：`app.relaunch()` 重启的是当前进程，即旧版本。版本比较用语义化而非 `current !== latest` 字符串不等——后者会把降级也报成"有更新"。安装全程需显式确认，不静默重启打断用户。

**升级元数据请求不再关闭 TLS 校验**：连自签名服务器时，早期为了跑通升级直接 `rejectUnauthorized: false`，等于在升级链路上给任何中间人开了门。现在按用户已接受的证书指纹固定——与「信任并继续」共用同一份记录，同时认 sha256/base64 与冒号 hex 两种拼写；没有指纹时才回落正常校验。全量包按 Release 的 `SHA256SUMS` 校验，下载候选强制 https（回环地址除外）。指纹不匹配、TLS 失败、网络失败分类落日志，不再完全静默——升级失败最难查的正是「什么都没发生」。

### 整合包的升级：只装整包

整合包（客户端自带 `server/`，Windows / macOS / Linux 都有）的升级单位是**整个整合包**：瘦包会把 `server/` 弄丢，只有整包能同时更新客户端和自带服务端。服务端在 `/api/upgrade/check` 里用 `fused_downloads` 下发该版本整合包的地址（字段名是跨版本契约，与 Release 资产命名同一处生成，客户端不自己拼），网页端的「检查更新」在 `managed` 时改为调用桌面桥 `installFusedUpdate`（成员名与 IPC 通道名是跨版本契约，实现文件已改名 `integratedUpdate.ts`，桥接名保持不变——老壳只暴露这个名字），由壳下载整包、侧装、翻转指针，再询问是否重启。

**macOS 的 `server/` 与 `ClawBench.app` 并排，不放进 bundle**：macOS 的代码签名覆盖整个 `.app` 树，先放进去再为瘦包删掉会让两个包的签名都失效。整合包的 zip 里 `server/` 和 `ClawBench.app` 同在 `mac-arm64/`（或 `mac/`）这一层，安装器剥掉这层后两者在安装目录里并排；`localServerPolicy.ts` 从 `Contents/MacOS/` 往上三层找它。因此 macOS 用户解压/移动时要让两者待在一起——只把 `ClawBench.app` 拖走，整合包会退化成瘦客户端（仍可连别的服务器，不会崩）。

侧装目录按**发布 tag** 命名，而交接发生时正在运行的壳还是上一版（`app.getVersion()` 落后于目录名）——启动交接因此保留指针（见 `handOffToPointedVersion` 的同文件分支），否则下一次冷启动会退回原安装目录，静默回滚整次升级。这个能力随服务端发布：已经装在旧版整合包里的用户需要手动装一次新版，之后才能用应用内升级。

### 自带服务端常驻后台

整合包的服务端**不再随桌面壳退出**：壳用 `detached` 方式启动它，日志写到数据目录的 `desktop-server.log`，壳退出或崩溃都不影响它——手机、浏览器和其他设备可以继续连。

- **下次启动先接管**：壳读 `{data-dir}/server.pid`，确认该 PID 是 ClawBench 进程且 `/api/health` 回的 `pid` 与之一致，就直接复用这个服务端（重新种一次会话 cookie），而不是再起一个。数据目录有独占锁，重复启动只会等待 30 秒后失败，所以接管是唯一可行的路径。
- **与独立版共用 `~/.clawbench`**：桌面端因此能直接看到独立版的会话和项目。一个目录只允许一个服务端：正在跑的独立版会被接管，**不会被杀掉**（health 里 `managed=false`）；只有 `managed=true` 的旧整合包服务端在版本不一致时才停旧起新。旧版整合包的 `<userData>/server` 在首次启动时迁入 `~/.clawbench`；目标已有独立版数据时不迁移，保留独立版。若旧服务端仍活着但不在候选端口上，桌面端直接报错让用户先停掉它，而不是杀进程或再起一个。独立版设过密码时自动登录会失败，此时**不把启动判为失败**：服务端已经可用，交给它自己的登录页要密码即可。
- **版本不一致才换新，而且只换自己启动的**：接管前比较健康响应里的版本与**本包内服务端二进制的 `--version`**（按 `major.minor.patch`，忽略 `v` 前缀和 git 后缀）。不能拿 `app.getVersion()` 代替：那是壳的版本，而被接管的是端口上已有的服务端进程（可能来自另一个安装目录），按壳版本比较会在每次启动都误杀刚起来的服务端。只有 health 里 `managed=true`（桌面壳启动的）在版本不一致时才停旧起新；`managed=false` 的独立版一律接管，绝不替用户杀掉。
- **停止是显式动作**：关闭对话框多一个「退出并停止本机服务」，托盘菜单有「停止本机服务」，登录页「本机服务」那一行也有停止按钮。普通「退出程序」只关壳，服务端继续跑。
- **端口保留只看本机行**：`reservedPortsForEmbedded` 只保留回环地址或本机网卡地址上的已保存服务器端口，远端服务器（另一台机器的 20000）不占号。以前按端口号无条件保留，用户一保存远端服务器（ClawBench 默认端口就是 20000），内置服务端就被挤到 20001——换了 origin，主题、底座布局和「欢迎面板不再提示」全部读不到，表现为切一次服务器再切回来「恢复原装」。本地地址由 `localServer.ts` 的 `localInterfaceAddresses()` 从网卡读取后传入。
- **localStorage 在 `clawbench.json` 里按 origin 留镜像**：主题、壁纸、字体、界面缩放、面板布局、欢迎面板「不再提示」这些每设备偏好全在 Chromium 的 localStorage（`sessionData`），和壳的设置文件是两套存储、还按 origin 分。它丢过两次：换 scheme（生成自签证书后 `http://` → `https://`，新 origin 从空开始）和 Chromium profile 本身没了（数据目录切换、拷 profile、leveldb 损坏）——表现都是布局整包回默认，而壳设置文件完好。现在 `store.ts` 的 `localStorageMirror`（`origin -> {key: value}`，只收 `clawbench*` 键）是唯一一份备份：preload 在 `document start` 经 `native:take-local-storage-mirror` 取回并只补缺失的键（已有的值优先）；主进程每 5 秒、`before-quit` 和每次导航前用 `syncLocalStorageMirror` 把页面真实的 localStorage 快照回去（preload 在隔离世界里，钩不到页面的写入）；换 origin 时（`native:connect-to-server` / `native:switch-server-url` 导航前）`carryAcrossOrigin` 把旧 origin 的条目拷进新 origin 的槽（不覆盖新地址已有的键）。纯决策在 `desktop/src/main/localStorageMirror.ts`，接线守卫 `localStorageMirrorWiring.test.ts`。
- **监听地址仍是 `0.0.0.0`**：局域网内其他设备仍可访问，凭据还是服务端自动生成的那串。

**写盘与克隆必须关掉 Electron 的 asar 拦截**：Electron 的 fs shim 把**任何末段以 `.asar` 结尾的路径**当作归档，解析到归档内部而不是磁盘上。而安装器的整个工作就是生产与复制这个名字的文件（解压含 `resources/app.asar` 的包、再克隆整个壳），不关拦截则升级在任何平台都走不完——实测 Electron 44.4.3 下 `writeFileSync`/`openSync`/`copyFileSync` 直接抛 `Invalid package`，`existsSync` 对合法归档返回 false，`statSync` 抛错。故同步写盘与克隆都包在 `process.noAsar = true` 的临时作用域里（**结束后恢复原值**而非置 false——调用方可能本来就用 `--no-asar` 启动），且**只覆盖同步调用**：跨 `await` 持有时，运行中的应用会读不了自己的归档。目录级操作（`rmSync`/`renameSync`）不受影响，清理与最终换指针无需包。

### 分发以 GitHub Release 为唯一渠道

`/api/desktop/latest` **不查 npm**，直接返回服务端自身版本 + Release 资产地址；只为校验清单直连 GitHub 取一次 `SHA256SUMS`（失败不阻塞）。桌面端与服务端同版本发布，服务端即权威。

**兼容性判据是协议号，不是版本号**。桌面端与 Android 一样，用 `desktop/src/shared/protocol.ts` 的 `CLIENT_PROTOCOL` 对比服务端返回的 `protocol`：相等即放行（版本号差多少都不管），不等才抬版本遮罩；任一侧缺失则退回 `shouldGate` 的版本比较，行为与之前一致。桌面壳每次发布都重新编译（见 [versioning.md](../infra/versioning.md) 的「客户端构建与协议号」）。响应里的 `clientVersion` 是下载地址**实际指向的构建版本**，现在恒等于本次发布的版本；安装目录按它命名——命名口径与壳实际报的版本不一致时，启动交接会删掉指针并静默回退升级。


改为 Release 优先的直接原因是体积：Electron 44 的运行时让桌面端 tarball 达到 ~120MiB，超过 npm 的 100MiB 文档上限，而裁剪 locale/LICENSES 只能省约 4.7MiB（实测），瘦身不可行。原先 npm registry 是**唯一**渠道，一旦超限不发 npm，自升级与官网下载入口会双双静默失效。

桌面端**全量包因此不再发布到 npm**（`npm/desktop-main/` 已移除）；服务端的 `publish-npm` 只发 CLI `@xulongzhe/clawbench`，与桌面端无关。桌面端没有第二个 npm 渠道。

每个平台返回**候选 URL 列表**：国内镜像优先、直连 github.com 始终兜底，客户端与前端都按序取首个可用项——一个镜像失效不致命。`tag` 为空表示当前是 dev/未打标签构建（无对应 Release），此时 `downloads` 为空、前端隐藏下载入口——这是正常状态，不是错误。

每个资产还带一个 SHA256：发布时生成 `SHA256SUMS`，服务端从 GitHub **直连**取到后随 `checksums` 一起下发；客户端按下载 URL 的文件名查表，不匹配就换下一个候选。清单拿不到（旧服务端、dev 构建、GitHub 不可达）时跳过校验并记日志，不阻塞升级。

### 设计要点

- **平台判定只能有一份，且无边框必须配套拖拽区**：无边框窗口默认不可拖动，拖拽要靠 header 的 `-webkit-app-region: drag` 提供——而拖拽豁免（`no-drag`）只能给**控件**，绝不能给会吃掉剩余空间的填空容器（一个 `flex:1` 的容器列进豁免清单会让整条 header 拖不动）。平台判定同样如此：渲染层若自己再写一份"是不是桌面壳/什么系统"的推断，就与主进程的表静默漂移，且 sandboxed preload 拿不到 UA。因此平台相关决策全部落在主进程的纯模块里，渲染层只消费 IPC 结果
- **桌面端是壳而非重实现**：桌面端只提供 Web 环境之外的桌面能力（窗口、菜单、通知、隧道、保存对话框），业务逻辑全部复用服务器 + Web 前端。同一套 Vue App 在浏览器、PWA、Android、桌面端共享，桌面端不维护自己的功能副本
- **桌面壳不是"手机 App 模式"**：桌面端与 Android 都通过原生桥被前端识别为"原生环境"，但两者的省电策略截然相反——Android 窗口退到后台会被系统挂起，因此隐藏时主动断开 WebSocket；桌面窗口只是最小化、进程仍在运行，断开 WS 等于自断通知来源。因此前端必须区分 `isDesktopApp`，门控写成 `isAppMode && !isDesktopApp`。这个区分要从 preload 一路贯通到消费点（preload → `useAppMode` → 各分支），任何一层漏掉都会让最小化后的推送静默失效
- **桌面端靠宿主轴判为桌面，不靠旧的 `isPC`**：平台判定已拆成三条正交轴（HOST / INPUT / VIEWPORT，见 [前端架构](frontend-architecture.md)），旧的混合 `isPC` 已删除。Electron 的 preload 上报 `isNativeApp()=true`，因此宿主轴显式判为 `isElectron`，与 Android WebView（`isAndroidApp`）区分开——否则整个桌面端会走移动分支（文件快捷预览弹 BottomSheet 而非桌面浮卡、点选语义、终端 PC 工具栏、输入框滑动提示）。Electron 是有物理键盘鼠标的桌面窗口，宿主与输入两轴都要按桌面处理；Android/iOS/iPadOS 仍按移动端处理
- **菜单文案本地化交给操作系统**：剪切/复制/粘贴等标准操作使用 Electron role，由 OS 按系统语言自动提供文案；仅复制链接/复制图片这类无 role 默认值的自定义项才由应用按语言翻译，避免在非中文系统上显示硬编码中文
- **通知点击的渲染进程就绪要握手，不能靠加载状态猜**：页面 `did-finish-load` 远早于 App 注册监听器（初始化要先 await 项目加载与会话引导），若以 `webContents.isLoading()` 判断可接收，这个窗口内的点击会被发进无监听器的页面而永久丢失。改为渲染进程显式 `rendererReady()` 握手，未就绪则暂存待取
- **端口映射是 desired 状态，不是快照**：本地 listener 的存在与否必须由一份"期望映射"集合推导，重连后据此重建全部 listener。曾经 `disconnectTunnel()` 直接清空映射表且不重建，于是点刷新（触发重连）后端口必然不可达——而绿点来自服务端对目标端口的探测，与本地 listener 无关，映射已死仍显绿。同时 `ensureTunnel` 需要单飞守卫：并发调用会互相拆台，先到者挂在被废弃的连接上永不 settle
- **端口映射还必须有保活与自动重连，否则断一次就永久失效**：Android 端早有 JSch 保活（30s 间隔 / 3 次容忍）与 15s 轮询重连（5/10/30/60/120s 退避），桌面壳此前两者皆无——SSH 一旦断开只清状态，没有任何恢复路径，只有用户手点刷新才试一次。服务器日志显示该桌面端的连接恰好每次 ~12.5s 断开，同期其他客户端能活过 30s，说明不是服务端必然掐断而是这条链路没有保活。桌面端补齐同样的 keepalive + 监控重连（重连成功后由 ready 分支自动重建全部转发），`disconnectTunnel()` 与"最后一个转发被移除"才停掉监控
- **转发管道两端都必须挂 error 处理器**：`socket.pipe(stream).pipe(socket)` 不转发错误，任一端出错（SSH 通道在传输中被拆掉最常见）都会变成主进程未捕获异常，Electron 默认弹模态错误框把应用卡住。除了管道两端互相 destroy，主进程还注册 `uncaughtException` / `unhandledRejection` 兜底（模块作用域注册，覆盖启动期异常）——桌面壳是长生命周期窗口，不该因单条连接出错而整体崩掉
- **应用级快捷键必须走 `before-input-event` 而非 `globalShortcut`**：`globalShortcut` 是 OS 级捕获，按键不会到达渲染进程——把 `F5` 挂上去会让终端再也收不到它（TUI 靠 `ESC[15~` 翻页），文件管理器的刷新也失效。改为在窗口自己的事件路径上只认领需要的组合键（强制刷新 `Ctrl+Shift+R`、开发者工具 `F12` / `Ctrl+Shift+I`），其余一律放行。应用菜单被置为 null 后 Electron 自带的开发者工具快捷键也一并没了，因此这两个入口必须由这里提供
- **跨应用语音听写（Windows）走 `globalShortcut` 是有意的例外，代价必须一起承担**：语音输入要在别的应用里也能用，非 OS 级不可，所以它和截图快捷键一样占一个全局键。三条从实测与边界推出来的约束（细节见 [stt](../features/stt.md)）：① **全局键只能做切换**——Electron 的 `globalShortcut` 只报按下、按住会以约 25 次/秒重复触发（X11 + xdotool 实测），拿不到松开事件，「按住说话」在跨应用这条路不可能实现；状态归页面所有（页面才知道这一轮在不在录），主进程只转发 toggle；② **只在本窗口没焦点时注册**，否则 OS 会先吞掉按键，页内听写（光标定位、上方状态条）全部失效；焦点刚切回的那一次按键由主进程转成 `inApp` 交给页面，否则这一下按键什么都不做；③ **打字前复查一次焦点**——用户中途 alt-tab 回 ClawBench 时不往自己的窗口打字（会打进他根本没瞄准的字段），文字退回胶囊。文字用 `kind:"text"` 逐字键入而非粘贴：粘贴会覆盖用户可能正拿着的剪贴板，富文本格式无法往返，且慢的目标程序会在我们恢复剪贴板之后才去读它。提示条是独立不可聚焦窗口（`focusable: false` + `setIgnoreMouseEvents`），画在**鼠标所在显示器**的工作区底部——可聚焦的提示条一出现就抢走键盘，文字就打在提示条里了
- **Windows 通知需要显式应用身份**：`APP_USER_MODEL_ID` 必须与 `electron-builder.yml` 的 `appId` 一致——该 yml 不随包分发、运行时读不到，漂移会让 Windows toast 静默消失
- **升级走独立通道**：桌面端自升级、服务端自升级、Android APK 检测是三个独立通道，互不影响
