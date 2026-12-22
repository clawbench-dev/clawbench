# Android 集成

Android 集成让 ClawBench 在手机上像一个原生 App 一样运行——WebView 承载前端界面，原生层提供后台服务、端口映射（SSH 隧道或 h2 流隧道）、JS Bridge 和统一日志通道。App 进入后台时通过 BackgroundService 维持 WebSocket 连接和端口映射隧道活跃，必要时回退到 WorkManager 拉取错过的事件。

## 流程图

### Android App 架构

```mermaid
flowchart TD
    A[MainActivity WebView] --> B[前端 Vue App]
    B <--> C[JS Bridge<br/>AndroidNative AndroidBridge]
    C <--> D[原生层]
    D --> E[BackgroundService<br/>WS + 端口映射维持]
    D --> F[PendingEventsWorker<br/>WS 不可达时回退]
    D --> G[BootCompletedReceiver<br/>开机自启]
    D --> I[硬件返回键<br/>统一返回状态机]
    D --> J[AppLog 统一日志]
    E --> K[FloatingStatusController<br/>悬浮窗 + 会话面板]
    E --> L[LiveUpdateManager<br/>Android 16 实时更新]
```

### 后台策略

```mermaid
sequenceDiagram
    participant App as App 生命周期
    participant BG as BackgroundService
    participant WM as WorkManager
    participant Server
    App->>BG: onCreate 进入后台
    BG->>Server: WebSocket 维持 (ping 30s)
    Server-->>BG: WS 事件
    BG-->>App: pending notification
    Note over App: WS 断线时
    BG->>WM: 调度 PendingEventsWorker
    WM->>Server: GET /api/ai/events/pending?after=evt_xxx
    Server-->>WM: 漏发事件列表
    WM-->>App: 通知补发
```

### 悬浮窗与 Live Updates 共享 overview

```mermaid
sequenceDiagram
    participant Server
    participant BG as BackgroundService
    participant FC as FloatingStatusController
    participant LM as LiveUpdateManager
    Server-->>BG: WS 事件 / overview 快照
    BG->>FC: 喂 overview 数据
    BG->>LM: 喂同一份 overview 快照
    FC->>FC: computeStats 解析
    LM->>FC: computeStats 委托（复用解析器）
    LM->>LM: 节流合并事件突发
    LM-->>系统: notify 状态胶囊 + 展开卡片
```

悬浮窗胶囊和 Live Updates 状态栏胶囊由同一份 `/api/ai/sessions/overview` 数据驱动，统计数字永远一致；Live Updates 的刷新有合并窗口，事件突发只触发一次通知。

### APK 嵌入流程

```mermaid
flowchart LR
    A[build.sh --android] --> B[cd android && gradle assembleRelease]
    B --> C[APK 产物<br/>android/app/build/outputs/apk/release/clawbench-android.apk]
    C --> D[cp 到 internal/frontend/dist/assets/]
    D --> E[go:embed all:dist<br/>internal/frontend/embed.go]
    E --> F[单二进制部署<br/>运行时 GET /api/apk]
```

## 功能与设计要点

### 端点与日志通道（关键）

| 端点 | 方法 | 用途 |
|------|------|------|
| `/api/apk` | GET | APK 下载（恒定从 `go:embed` 读取，路径 `assets/clawbench-android.apk`；不读磁盘 `.clawbench-web/`；无需鉴权） |
| `/api/health` | GET | 服务端健康检查，返回 `{app, version, protocol}`（无需鉴权）；原生层用 `protocol` 做兼容性检测（缺失时退回版本比较） |
| `/api/client-log` | POST | 客户端统一日志（**需鉴权**，`AppLog` 随请求带会话 Cookie；200 条/请求上限；`js` 与 `android` 条目汇入同一 `client.log`，行内 `[js]`/`[android]` 标记区分） |
| `/api/ssh/info` | GET | SSH 端口发现（无需鉴权，仅返回 `{enabled, port}`）；完整隧道信息在需鉴权的 `/api/ssh/info/full` |
| `/api/ai/events/pending` | GET | 离线期间漏发事件 |

> Web 前端与 Android `AppLog` 均 POST 到 `/api/client-log`，服务端 `ServeClientLog` 统一写入 `{data-dir}/logs/client.log` 单文件，每条行内带 `[js]`/`[android]` 来源标记。
>
> 服务端日志落盘带 50MB 轮转——每次 append 前检查文件大小，超限即轮转为 `.1` 并重开新文件，`client.log` 不再无限增长。

### 功能清单

- **WebView 容器**：Android WebView 承载前端 Vue App，通过 `AndroidNative` JS Bridge 暴露原生能力。Web 和原生之间通过 Bridge 双向通信
- **启动 splash 兜底**：启动 splash 的正常关闭路径是 JS 侧初始化完成后调 `dismissSplash()`，但"JS 初始化失败"恰恰会让这一步永不发生——原生若只等回调，用户就永久停在启动页（issue #449）。因此原生侧在 `onPageFinished` 时同时布防一个 15 秒 fail-safe 定时器：无论 JS 是否活着，超时即撤掉 splash 露出 WebView（此时页面可能报错，但至少可交互、可看日志）。JS 侧初始化统一走 `guardStartupWithSplash()` 包裹——单出口 try/catch/finally，异常不向上抛（避免变成未处理的 rejection 再阻断后续初始化），先置就绪再关 splash
- **统一日志 AppLog**：所有 Android Java/Kotlin 代码**必须**使用 `AppLog.d/i/w/e()` 替代原始 `android.util.Log`（仅 `AppLog.java` 自身和测试代码允许裸 `android.util.Log`）。`AppLog` 同时写入 logcat 并 POST `/api/client-log`，服务端汇入统一 `client.log`（`[android]` 标记）；Web 前端同样使用 `/api/client-log`（`[js]` 标记）
- **BackgroundService（后台服务）**：管理端口映射和原生 WebSocket 事件通道，App 在后台时仍能接收通知。端口映射有两条传输：**h2 流隧道**（走主端口 20000）与 **SSH 隧道**（走 20001）。走哪条由**服务端**的 `port_forward.transport` 决定（`ssh` | `h2`，默认 `h2`），Android 在每次建连前读 `/api/ssh/info` 的 `transport` 跟随；本地 SharedPreferences 开关 `tunnel_transport_h2_enabled` 只在读不到服务端值时兜底。`shouldUseH2()` 是连接分派、端口操作与健康检查三处的**唯一判据**。设置页的传输方式是普通的服务端配置项（任何宿主可见），**无 `both` 自动回退**。本地监听端口被占用时自动改绑空闲端口并回写实际端口（见 [SSH 隧道](../infra/ssh-tunnel.md) 的「本地监听端口被占用」）
  - 关键 API：`setNativePushEnabled(boolean)`（总开关）、`getTrustAllSSLContext()`（给 PendingEventsWorker 共享 TLS）、`postEventNotificationFromWorker(ctx, eventType, data)`（跨进程触发通知）
  - **服务重建后须重新采纳 WebView**：BackgroundService 在无端口需转发时会被停止、下次添加端口时重建，而 `webViewRef` 唯一写入点是 `MainActivity.setupWebView()`（只在 Activity 创建时跑一次）。服务重建时 Activity 与 WebView 都还在，那条路径不会重跑，于是 `webViewRef` 恒为 null，`notifyPortForwardResult()` 里 `if (webView != null)` 静默跳过派发——前端收不到 `clawbench-port-forward-result`，状态灯停在探测阶段的红色（端口其实一直是通的），直到用户手动刷新（直接走 `loadPorts`，绕过这条死路）才变绿。修法是在 `onCreate` 里从存活的 Activity 重新采纳 WebView（Activity 通常比 Service 活得久）
- **PendingEventsWorker**：WS 不可达时由 WorkManager 周期调度，通过 HTTP `GET /api/ai/events/pending?after=...` 拉取漏发事件，作为离线通知回退
- **原生通知的已读门控（NativeNotificationPolicy）**：原生通知通道没有"已读"概念，也不消费服务端的 `replayed` 标记，因此已读消息会被反复弹通知（issue #495）。三条通知路径（live WS / WS replay / HTTP pending）原先各自内联判断且互相漂移，现收敛为一个纯策略类 `NativeNotificationPolicy`：读取服务端的 `suppress_notification` 标记、HTTP pending 路径补空游标守卫（对齐 Web 端）、`card_pending` 在客户端也**永不被抑制**（漏弹审批会静默卡住会话，重弹只多一次点击）。**游标推进与是否通知解耦**：被抑制的事件仍必须推进游标，否则会被永久重复拉取；且 `advancesCursor` 谓词必须与服务端 `IsNotifiableEvent` 逐条对齐（服务端只持久化 completed/failed/cancelled，客户端的 running 会让游标指向不存在的行 → 离线期间的完成事件永远无法恢复）
- **BootCompletedReceiver**：设备开机后恢复 BackgroundService + 调度 PendingEventsWorker
- **OemUtils**：厂商 ROM 适配（自启动白名单 / 后台保活 / 电池优化白名单）
- **SharedCacheUtils**：跨进程共享缓存
- **ClawBenchApp**：Application 类，初始化全局状态
- **BrowserActivity**：运行在独立进程中的浏览器 WebView，提供 URL 栏浏览能力，与承载 ClawBench 主界面的 `MainActivity` 分离
- **端口映射**：原生层建立隧道连接并维持端口映射，前端通过 `usePortForward` composable 控制。传输有 h2 流隧道与 SSH 隧道两种，由服务端 `port_forward.transport` 决定（客户端读 `/api/ssh/info` 跟随，本地开关仅兜底）
- **硬件返回键代理**：Android `onBackPressed` 通过 `evaluateJavascript` 派发 `clawbench-back-press` 事件并**同步**读回 `window.__clawbenchBackHandled`——JS 层判定「是否消费此按」须在同一 tick 内完成（`useAndroidBackPress` 桥接），导航本身异步执行。状态机裁决见[统一返回与跨界面导航](unified-back-navigation.md)。无人消费时按双击退出协议放行：第一按提示"再按一次退出"（`__clawbenchBackHandled=true` 防退出），2 秒窗口内第二按放行原生退出。全屏视频、登录页与 WebView 断连场景在原生侧直接处理，不走 JS 委托
- **原生文本选区菜单（issue #544）**：在系统文本选择菜单里插入 ClawBench 动作，把「选中一段话 → 引用/讨论/搜索文件」变成原生菜单里的直接入口（而不是只能靠页面内的浮动工具条）。WebView 没有 `setCustomSelectionActionModeCallback`（那是 `TextView` 的 API），唯一钩子是覆写 `View.startActionMode`——因此 `ClawBenchWebView`（继承 `WebView`）**包一层系统 callback 保留复制/全选**，在最前插入 ClawBench 动作。纯逻辑抽在 `SelectionMenuPolicy`（id / order / 标签 / JS action 字符串，无 Android 依赖可单测）。**两个 order 都用 0**：Robolectric 探针实测 order 1 会与系统 assist 组打平并输给系统（负数非法，`Menu.add` 会把 category 编进高位抛异常）。选中后经 `window.__clawbenchSelectionAction` 桥回传（`MainActivity.dispatchSelectionAction`），前端 `useQuoteQuestion` 的 `handleNativeSelectionAction` 处理；**安卓上仅对 DOM 选区隐藏页面内浮条**（终端/CodeMirror/OpenAPI 走 `showBar` 不受影响）。**双击与长按汇流到同一套菜单**：`useDoubleClickCopy` 在安卓上把双击交给原生（`showSelectionMenu`，坐标按**视口比例**传——`onGetContentRect` 用的是发起 View 的坐标系，传 CSS px 会被当物理 px 致菜单错位），因此两套菜单是同一个 `SelectionActionListener`；**程序化弹出必须用 `super.startActionMode`**（覆写版会把项重复插入并把 COPY 路由给 JS 桥）。**点外部关闭需自己实现**：Floating ActionMode 的 `setOutsideTouchable` 是 `@hide`，故 `dispatchTouchEvent` 在 ACTION_DOWN 关闭且**不消费事件**（`FLAG_NOT_FOCUSABLE` 隐含 `FLAG_NOT_TOUCH_MODAL`，外部触摸仍能到达 WebView），`onBackPressed` 同样关闭。**「搜索文件」复用虚线路径的搜索抽屉**（`InertPathPicker`），选中文字按「像路径的 token 优先、剥包裹符号与句末标点、多候选取最长」提取，且**不触碰引用状态**。**「翻译」（`ID_TRANSLATE` / JS 字面量 `translate`）**：菜单一收起就没地方显示译文，所以前端只是在 `nativeTranslateText` 里放上选区文字，由 `TranslateSheet.vue` 这个底部面板渲染译文（桌面端工具条点「翻译」也是这同一个面板），关闭面板即清空。文案「讨论」与 i18n 键 / Java↔JS 线协议字面量 `comment` **刻意解耦**（键与线协议是稳定内部标识，不随文案改）。proguard 需 keep（自定义 View 由 XML 按名反射实例化，R8 会删掉致 release 布局 inflate 失败）
- **前台/恢复信号桥**：`onPause` 调 `window.__setAppForeground(false)`、`onResume` 调 `window.__clawbenchAppResume()`（均为 `evaluateJavascript` 注入的全局函数，非 `@JavascriptInterface` 方法；前端 `useAppForeground` **无条件**安装它们）。两者语义不同且都必须有：`__setAppForeground` 只报告前台**状态**，在状态未跳变时是 no-op；`__clawbenchAppResume` 是**无条件**的恢复信号，驱动当前会话重同步。之所以不能只靠状态跳变——WebView 在暂停期间被冻结，`onPause` 的 JS 调用可能整个丢失，此时状态仍是 `true`、跳变永不发生，重同步会被静默跳过（「恢复不刷新、切走再切回才好」的根因）。这两个全局**必须由前端创建**：宿主只负责调用（且调用侧也带 `typeof === 'function'` 守卫），若前端也只在"已存在时才安装"，双方互等即形成死锁、桥永远不生效
- **自动登录**：Android 通过 `AndroidNative.getPassword()` Bridge 获取密码自动登录，配合 `setSSHPassword(savedPwd)` 设置 SSH 密码
- **自签名证书按地址记住，只确认一次**：连接自建 HTTPS 服务器时证书校验失败会弹原生「信任并继续」。这条确认现在**持久化**（`CertificateTrust`，prefs `trusted_cert_origins`，按 origin 记：scheme+host+port，`wss`/`ws` 折到对应 http origin），因此冷启动、重连、失败重试都不会再问同一个地址；只有没见过的地址才弹。此前它只存在 `sslCertTrustedByUser` 一个内存布尔里，每次连接都被清零，等于每次都要重新确认。WebView 的 `onReceivedSslError` 同时查内存标志与这份记录（WebView 不共享 OkHttp 的信任，重启后标志为 false，只能靠记录放行）。从服务器列表删除某台服务器时一并删掉它的记录——地址背后可能已经换了机器，重新添加时应再确认一次
- **桌面悬浮状态窗**：`FloatingStatusView`（原生 `FrameLayout` 胶囊 + `TYPE_APPLICATION_OVERLAY`）在 App 进入后台时于系统桌面实时展示会话状态。数据源复用 `BackgroundService` 的原生 WebSocket 通道（`session_update` / `chat_stream` 事件），无需额外连接。胶囊展示实时统计（执行中/等你处理/未读计数）；**无任务且无未读时隐藏悬浮窗**——空闲状态没有任何值得展示的信息，常驻只会造成干扰。执行中状态用旋转加载指示器而非呼吸绿点。**点击胶囊展开为分组会话列表面板**（`FloatingStatusPanelView`，280dp 宽），面板标题栏复用胶囊统计内容，正文从 `GET /api/ai/sessions/overview` 拉取按项目分组的会话列表——每行显示状态点（黄色等你处理 > 绿色运行中 > 蓝色未读的固定优先级）、省略标题和红色未读徽章，点击行通过深链（session id + project path）跳转到对应会话。项目分组头显示项目名+路径。面板高度跟随内容自适应并限幅屏幕。`FloatingStatusController` 负责事件→UI 状态映射、自动显隐状态机（前台隐藏、后台有任务/未读出现、内容清空即隐藏）、展开/收起切换、拖动贴边与位置持久化。未读按会话 id 集合跟踪（overview 全量重建 + 事件增量增删：completed 记为未读——实时广播的 `has_new_messages` 恒为 false，不能作为依据；`read`/running 移除），使「是否空闲」的判定精确到最后一个未读被读掉的那一刻。overview 响应带**版本门控**：请求发出时记录状态版本，响应回来若版本已变（期间有事件改动过集合）则整份丢弃并强制重新拉取——陈旧快照既不能清掉刚启动的会话（会中途隐藏），也不能重新加回刚被读掉的会话（会让已消失的未读复活）。计划任务不在 overview 内，单独用 `runningTasks` 跟踪，避免被 overview 清空导致任务中途隐藏。需 Manifest 声明 `SYSTEM_ALERT_WINDOW` 权限，Settings 提供开关和权限申请流程
- **Live Updates 实时状态（灵动岛）**：`LiveUpdateManager` 把会话状态作为 Android 16 的实时更新通知（Live Updates）——状态栏显示单行状态胶囊（iOS 灵动岛的 Android 对应物），锁屏和通知抽屉展示默认展开、不可折叠的卡片。状态栏胶囊只显示一组互斥摘要（等你处理 > 未读完成会话 > 运行中，按紧急度取最高者，全空时移除通知保持状态栏干净）；展开卡片始终显示三组完整计数（执行中/等你处理/未读），标签走 string 资源支持 i18n。数据源与悬浮窗共享同一份 `/api/ai/sessions/overview` 快照（WS 连接和事件时由 service 喂给两个消费者），`computeStats` 委托给 `FloatingStatusController` 复用三个纯 overview 解析器，保证胶囊与悬浮窗数字永远一致。事件驱动刷新有合并窗口（`THROTTLE_MS`）避免 session_update 突发触发多次 notify。Live Updates 是独立于悬浮窗的开关（Settings 提供"灵动岛/实时状态"开关，默认开），Bridge 通过 `setLiveUpdateEnabled` / `isLiveUpdateEnabled` 控制并持久化；开启时会维持原生 WS 保活。需要系统「实时更新」通知权限，Bridge 提供 `canPostPromoted` 检测和 `openLiveUpdateSettings` 跳转授权，系统不支持时回退为普通常驻通知
- **全量国际化**：Android 原生 UI 全面 i18n——`strings.xml` 英文默认 + `values-zh` 中文镜像（108 key 对齐），`MainActivity` 21 处硬编码中文（登录/连接错误、SSL 对话框、文件选择器、splash）抽到 `R.string`，`BackgroundService` 16 处通知文字同样抽离。语言跟随三层保障：App 内 `setLanguage` bridge 持久化到 prefs > cookie 读取 > 系统 locale；悬浮窗 locale 即时刷新（`onConfigurationChanged` → `controller.onLocaleChanged()`）
- **APK 单二进制部署**：`build.sh --android` → Gradle assembleRelease → APK 复制到 `internal/frontend/dist/assets/clawbench-android.apk`（`build.sh`）→ Go `//go:embed all:dist` 打包进二进制（`internal/frontend/embed.go`）→ 运行时 `GET /api/apk` 端点读取

### JS Bridge 关键方法（`AndroidNative`）

通过 `@JavascriptInterface` 暴露：

| 方法 | 用途 |
|------|------|
| `dismissSplash()` | 关闭启动 splash |
| `connectToServer(url)` | 切换连接地址 |
| `showServerDialog()` | 显示服务器选择对话框 |
| `startLogCapture()` / `stopLogCapture()` | 启停日志捕获 |
| `getAppVersion()` | 返回 App 版本号 |
| `setNativePushEnabled(boolean)` | 控制后台策略总开关 |
| `getPassword()` / `setSSHPassword(pwd)` | 自动登录 & SSH 密码 |
| `log(level, tag, msg)` | 三参数统一日志（level=d/i/w/e） |
| `isNativeApp()` | 检测是否在原生环境（与 `window.top` 双保险） |
| `getPendingNavigation()` | 获取挂起导航（启动恢复） |
| `downloadBlob(name, base64)` | 保存 Blob 到本地（API 29+ 走 MediaStore 的 Downloads 集合，直接 open 公共目录会 EACCES） |
| `writeClipboardImage(base64Png)` | 把一张 PNG 放进系统剪贴板：「复制为截图」的安卓出口。写的是 FileProvider 的 `content://` URI（系统给粘贴方临时读权限），返回 `false` 时前端降级落盘，不假报成功 |
| `readClipboardImage()` | 把剪贴板上的图片读成 base64 PNG（没有图片返回 `""`）。WebView 的 `paste` 事件对 `content://` 图片只能交出 0 字节的 File，聊天输入框靠它拿到真实字节再上传 |
| `getServerList()` / `saveServer()` / `removeServer()` | 持久化多服务器列表与凭据 |
| `getTunnelTransportH2Enabled()` | 读取本地 h2 兜底偏好（`tunnel_transport_h2_enabled`，缺省 true=HTTP/2）；服务端 `transport` 读不到时才用它 |
| `setTunnelTransportH2Enabled(enabled)` | 写入本地 h2 开关偏好（仅写偏好，下次重连生效） |
| `getTunnelTransport()` | 返回当前传输偏好：开关开启为 `h2`，否则 `ssh`（展示回退值） |
| `getActiveTunnelTransport()` | 返回**当前生效**的传输：有 live h2 会话时为 `h2`，否则为空串（前端据此回退到 `getTunnelTransport()`） |
| `setKeepScreenOn(boolean)` | 配合 Web Wake Lock 控制原生屏幕常亮 |
| `isBrowserPageOpen()` | 原生浏览器页面（`BrowserActivity`）此刻活着吗——安卓端「这台设备开着浏览器页签」的认领判据（`useBrowserPanel` 的 `installAndroidBrowserChannel` 按它认领 / 释放）。页开 / 关时原生推 `browser_page_state` 事件（`{ detail: { open: boolean } }`）让前端立即对齐 |
| `getTheme()` / `setTheme(themeId)` | 读取/设置完整主题 ID（如 `nord`、`github-dark`），持久化到 SharedPreferences；`applyThemeColors()` 将各主题映射到原生状态栏、导航栏和 splash 覆盖层颜色 |

### Java 端关键模块

| 类 | 角色 |
|----|------|
| `MainActivity` | WebView 容器 + `@JavascriptInterface` 全部 Bridge 方法注册 + 原生选区菜单装配与动作派发 |
| `ClawBenchWebView` | 继承 `WebView`，覆写 `startActionMode` 包一层系统 callback，在最前插入 ClawBench 动作；另提供 `showSelectionMenu` 供双击程序化弹出 |
| `SelectionMenuPolicy` | 原生选区菜单的纯决策逻辑（item id / order / 标签 / JS action 字符串），无 Android 运行时依赖可单测 |
| `BrowserActivity` | 独立进程浏览器 WebView + URL 栏 |
| `BackgroundService` | 后台保活 + 端口映射（h2 流隧道或 SSH 隧道，由本地开关选择，默认 HTTP/2）+ WS 心跳 + 调度 PendingEventsWorker |
| `PendingEventsWorker` | WorkManager fallback，HTTP 拉 `/api/ai/events/pending` |
| `BootCompletedReceiver` | 开机自启恢复 |
| `AppLog` | `d/i/w/e()` 统一日志（logcat + `/api/client-log`，服务端汇入 `client.log` 标 `[android]`） |
| `OemUtils` | 厂商 ROM 适配 |
| `SharedCacheUtils` | 跨进程缓存 |
| `ClawBenchApp` | Application 初始化 |
| `FloatingStatusView` | 桌面悬浮胶囊 View（状态映射 + 旋转加载指示器 + 拖动贴边 + 收缩正圆动画） |
| `FloatingStatusContentView` | 胶囊/面板标题栏共享的统计内容行（logo + 执行中/等你处理/未读计数，计数为 0 时整组隐藏） |
| `FloatingStatusPanelView` | 点击胶囊展开的分组会话列表面板：解析 overview JSON、状态点优先级、未读徽章、点击行回调 |
| `FloatingStatusController` | 悬浮窗状态机：事件映射、自动显隐、展开/收起、位置持久化、overview 拉取调度、locale 变更即时刷新 |
| `LiveUpdateManager` | Android 16 实时更新通知：状态栏状态胶囊 + 默认展开卡片、三组计数、事件节流合并、无内容自动移除 |

### 设计要点

- **启动 splash 必须原生兜底，不能只等 JS**：splash 的关闭权在 JS 手上，而它要遮住的恰恰是"JS 起不来"这种情形——只依赖回调等于让故障本身成为永久遮挡。原生侧独立布防超时是最小代价的解法：正常路径下 JS 先关、定时器取消；异常路径下超时接管。JS 侧则用单出口的 guard 包裹初始化，保证任何异常都走同一条"就绪 + 关 splash"路径，而不是抛出去变成第二轮故障
- **后台服务是端口映射的前提**：没有 BackgroundService，Android 杀进程后端口映射断开，已映射的端口全部不可达。后台服务保持隧道心跳，维持映射活跃。传输由服务端 `port_forward.transport` 决定（默认 HTTP/2，走主端口 20000 的流隧道；选 SSH 后走 20001），客户端每次建连前从 `/api/ssh/info` 读取并跟随
- **停止端口映射必须同时清内存与持久化**：`stopBackgroundService()`（服务器报告零端口时由前端调用）曾只清 Activity 的缓存 map，服务自己的 map 与持久化的 `forwarded_ports` 都留着，而 `onDestroy` 只在内存 map 已空时才清 prefs——它恰恰不空。于是残留端口每次冷启动都被 `restoreBackgroundServiceIfNeeded()` 恢复，凭空造出一个连不上的服务，且常驻「即将停止」的前台通知。恢复路径还必须保证失败可重试：`restoreAndReconnect()` 失败后连接监控要能接管，否则首次失败就永久显示端口数（比不显示更糟的谎）
- **Activity 销毁必须真的销毁 WebView**：`MainActivity.onDestroy()` 曾只把 `webView` 字段丢掉、没有 `destroy()`，而 `BackgroundService` 是 `stopWithTask="false"`（进程刻意活得比 Activity 长），于是旧文档连同它手里的 Web Lock 一起活到进程结束。前端单标签页守卫靠「页面消失即释放锁」这个契约工作，旧文档不消失 → 下次启动的新文档发现锁被一个看不见的页面占着 → 永远停在拦截页（issue #666，表现为「关掉 App 再打开进不了会话，彻底杀进程才行」）。修法是 `destroyWebView()`：先 `about:blank` 让页面跑卸载钩子（守卫在 `pagehide` 里 `release()`）、再从父容器 `removeView`、最后 `destroy()`，同时清掉 `BackgroundService` 的 WeakReference 与 `webViewConnected`。**清空字段不等于释放**——WebView 持有 GC 不会回收的原生资源，只有 `destroy()` 会丢掉文档。反向的「给原生壳开豁免」是错解：豁免只是把「卡在拦截页」换成「新旧两页用同一个 `client_id` 互顶」，正是守卫要消灭的那场风暴
- **主线程绝不进 synchronized 业务方法（ANR 根因）**：`ensureConnection()` / `disconnectInternal()` / `addPortForward()` 等共享同一把 service 对象锁，而 `ensureConnection()` 在**临界区内**做网络 I/O（`fetchSSHPort` 5s+5s、`Session.connect` 15s）——单轮持锁上限约 25s。`onDestroy()` 曾在主线程直接调 `disconnectInternal()`，只要此刻有连接尝试在飞，主线程就 Blocked 超过 Android 的 5s 输入超时，系统抛 `Input dispatching timed out`（trace 特征：`ActivityThread.handleStopService → onDestroy → waiting to lock BackgroundService`）。三条不变量：①`onDestroy()` 只做**不取 service 对象锁**的清理（停 monitor、放 Wifi/Wake lock——后者走各自的 Binder 调用，不是「无锁」），隧道断开交给独立的 daemon 线程 `SSH-Teardown`；**不排在 `networkExecutor` 后面**，因为那里可能压着整队各 15s 的重连尝试，拆晚会把旧会话与本地 listener 留到重启后的新实例撞端口（JSch 报占用→映射被静默改绑到邻居端口）；②`forceReconnectAsync()` 必须做**在途去重**，后来的调用合并到同一次尝试并共享结果（否则前端轮询间隔短于 15s 的连接耗时，任务无界堆积、锁几乎恒被占用），且标志的释放在 `finally` 里——第三方库抛 `Error` 时不能把服务永久锁在「重连中」；③服务销毁后的**异步收尾必须全部 shutdown-aware**：`updateNotification()` / `startConnectionMonitor()` 要判 `isShuttingDown`（否则成功晚于 `stopForeground(true)` 的连接会重建常驻通知、并在死服务上重新拉起 monitor），`ensureConnection()` 抛 `ServiceShuttingDownException`（**专用类型**，不能是裸 `Exception`），`addPortForward` / `addReversePortForward` / `restoreAndReconnect` / 屏幕点亮恢复按「中止、零副作用」处理——当成普通失败会删掉已写进 prefs 的映射、把「服务正在关闭」写进静态 `lastError` 供下次启动展示；h2 传输是**进程级** `TunnelStreams` 单例，收尾时若有后继实例则跳过 `close()`，否则会拆掉新实例的会话。三者互相成就：只修①锁仍被队列长期占用；只修②一次慢连接仍能卡住 `onDestroy()`；只修①②则把「主线程卡死」换成「死服务上的三条生命周期泄漏」。配套前端：`startTunnelPoll` 改自调度 timeout + **分级退避**（5s→15s→30s→60s，非指数：5→15 是 3×，其后 2×），一轮结束才排下一轮（`setInterval` 会在上一轮 await 未决时继续起新轮），且用 **generation 计数**区分「我这条链还活着」与「别人停掉我又起了新链」——否则迟到的轮次会 `clearTimeout` 掉新链的定时器并把共享失败计数推高，恢复被推迟到 60s。退避只对「隧道 down」生效，`degraded`（隧道通、目标服务未起）保持基础节奏，`round` 抛异常也不计入失败
- **悬浮窗与 Live Updates 共享事件通道与解析器**：悬浮窗不建立新连接，直接消费 BackgroundService 原生 WS 的 `session_update` / `chat_stream` 事件；Live Update 同样复用同一份 overview 快照，并委托给同一个 `computeStats` 解析器——省电、与 App 内状态天然一致，且两处展示永不出现数字打架。胶囊本身保持轻量（只做展示 + 展开面板），交互集中在展开后的会话面板上：按项目分组浏览各会话状态、一眼看到未读、点击行直达目标会话。overview 拉取有最小间隔节流（2s），避免展开时高频刷新
- **空闲时隐藏而非常驻**：悬浮窗无任务、无未读时直接隐藏——空闲状态没有任何值得展示的信息，常驻一个空胶囊只会干扰桌面且让人误以为有内容。Live Updates 同样在无会话时移除状态栏通知，保持系统通知栏干净（两者在「无内容即不显示」上口径一致）
- **Live Updates 是独立开关但共享数据**：Live Updates 不依赖悬浮窗开关——任一消费者存活就拉取 overview，各自的开关控制各自的通知生命周期。设置里独立开关（默认开），Bridge 提供权限检测与跳转，系统不支持实时更新时自动回退为普通常驻通知
- **WS 优先 + Worker 回退**：常驻 WS 链路是主路径（实时通知），PendingEventsWorker 是 WS 不可达时的兜底（轮询拉取）。两条路径相互独立，BackgroundService 监控 WS 健康度触发 Worker
- **AppLog 双写 + Anti-Recursion**：`AppLog` 写入 logcat，同时 POST 到 `/api/client-log` 实现集中持久化。`AppLog.java` 自身是允许调用裸 `android.util.Log` 的唯一生产代码位置，以避免日志封装递归；通过 `OemUtils` 和 `SharedCacheUtils` 共享多进程状态
- **单二进制包含 APK**：`//go:embed all:dist` 把 APK 嵌入 Go 二进制，无需外部 APK 文件即可部署。`internal/frontend/embed.go::GetFS()` 优先读磁盘 `.clawbench-web/`（热替换），否则从 embed 读取。**APK 例外**：`ServeAPK` 恒定读取 `EmbeddedFS()`（纯 embed，不查 CWD），以免 CWD 下的该目录遮蔽内嵌 APK 导致 `/api/apk` 404，同时保证下载的 APK 与运行中二进制版本一致
- **登录前原生兼容性拦截**：健康检查通过后、加载 WebView 之前，原生层用 `VersionCompare.shouldShowMismatch` 比较**客户端协议号**（Gradle 从 `internal/version/client_protocol.txt` 写进 `BuildConfig.CLIENT_PROTOCOL`）与 `/api/health` 的 `protocol`；协议号不等才弹阻塞式原生提示，相等则无论版本号差多少都直接放行。任一侧缺 `protocol`（老 APK / 老服务端）退回比较版本号，行为与之前一致，**任一方向不一致**（APK 落后或超前服务器）即弹出阻塞式原生提示（「下载 APK」/「强制跳过」，不记忆跳过）。提示用 `WebStyleDialog` 渲染的 web 风格卡片——与 `web/src/components/common/DialogOverlay.vue` 同一套样式（14dp 圆角卡片 + elevation 阴影、accent 图标 chip、右对齐按钮组），颜色经 `ThemePalette` 按**主题 ID** 解析（与 `applyThemeColors` 同一张表），因此卡片底色与身后的 splash 底色必然一致。文案提示的是**不兼容风险**，并按方向分流：APK 落后时说明旧版功能可能异常、建议更新；APK 超前时说明下载将安装服务器版本（属降级），由 `isClientNewer` 选择 `version_mismatch_older` / `version_mismatch_newer`。下载走 DownloadManager 并退回原生登录页，完成后自动拉起安装器。版本不可解析（`dev`/短哈希/缺字段）一律 fail-open，不阻塞登录。桌面端（Electron）有对应的主进程遮罩，见 [versioning.md](../infra/versioning.md)
- **原生主题色只有一个来源（`ThemePalette`）**：状态栏 / 导航栏 / splash 背景（`applyThemeColors`）与版本不匹配弹窗都从 `ThemePalette` 按主题 ID 取色，该表逐字段转录自 `web/css/variables.css`（36 个主题，含 `--bg-tertiary` / `--text-hint` 等 web 独有 token）。**不可改用 `FloatingThemeColors`**：它读的是 WebView 经 bridge 推送的调色板，而登录页调用的是 1 参重载 `setTheme(theme)`（`MainActivity.WebAppInterface#setTheme(String)`），会把四个颜色槽写成空串 → 退回 github-dark；而该弹窗出现在 WebView 加载**之前**，于是深色卡片压在浅色 splash 上。5 参重载只在 Vue 挂载后才由 `App.vue` 调用，永远晚于这个弹窗
- **web 风格弹窗的 window 必须非 floating**：`Theme.ClawBench.WebDialog` 必须显式声明 `windowIsFloating=false`。父主题（`Base.V7.Theme.AppCompat.Dialog`）默认 `true`，而 `PhoneWindow` 在 floating 时会把窗口强制为 `WRAP_CONTENT` 并丢弃 `FLAG_LAYOUT_IN_SCREEN` / `FLAG_LAYOUT_INSET_DECOR`，`#73000000` 遮罩就只覆盖卡片大小的一条带而非整屏，卡片失去"压在暗色背景上"的层次。`WebStyleDialog` 另在 `show()` 前显式 `setLayout(MATCH_PARENT, MATCH_PARENT)` 作为第二道防线（实测 show 之后调用同样生效，两处都不依赖对方）；卡片仍由布局的 `layout_gravity="center"` 居中
- **APK 安装必须用 content URI**：下载完成后经 `DownloadManager.getUriForDownloadedFile` 取 URI 交给安装器，并带 `FLAG_GRANT_READ_URI_PERMISSION`。**不可用 File API 定位 APK**：`targetSdk 34` 下受 scoped storage 限制，`COLUMN_LOCAL_URI` 返回的是合成路径（`content://downloads/...`），且 app 对公共 Downloads 目录没有文件系统读权限，两条路 `File.exists()` 都为 false——旧实现因此在 Android 10+ 上静默失败（下载成功但安装器永不弹出）。下载失败、轮询超时、无可用 URI、安装器启动失败都会 toast 提示，不再静默只写日志
- **带进度条的文件下载必须写 MediaStore，不能直接 open 公共 Downloads**：文件管理器/预览页的下载走 `streamDownloadWithProgress`（OkHttp 流式 + `clawbench-download-progress` 事件）。它曾用 `FileOutputStream` 打开 `Download/ClawBench/<name>`，在 `targetSdk 29+` 上必定抛 `FileNotFoundException: ... EACCES (Permission denied)`——scoped storage 下公共目录对 app 的 File API 一律只读，与是否持有存储权限无关，表现为「点下载永远失败」，而同一文件走 DownloadManager（系统进程写盘）却正常。现在先 `insert` 一条 `MediaStore.Downloads` **pending** 行（`RELATIVE_PATH=Download/ClawBench`），流式写入后再清 `IS_PENDING`：失败/取消时删掉该行，避免留下 0 字节的 pending 幽灵；APK 直接用这条 content URI 交给安装器。**API < 29 退回 DownloadManager**：`WRITE_EXTERNAL_STORAGE` 声明了 `maxSdkVersion=28` 且从未运行时申请，旧设备同样无法直写
- **日志处理器统一、单一端点**：Web 的 `appLog.ts` 与 Android 的 `AppLog.java` 都 POST `/api/client-log`，由服务端 `ServeClientLog` 处理，汇入单一 `client.log`，行内 `[js]`/`[android]` 源标记区分来源
- **屏幕常亮双通道**：`useWakeLock` 优先申请标准 Web Wake Lock，并同时调用 Android `setKeepScreenOn`。页面隐藏时浏览器可能释放锁，重新可见且业务仍需要常亮时自动申请；显式释放会同时关闭两条通道
- **服务器列表由客户端持有**：Android Bridge 保存多个实例地址和密码，使当前服务器不可达时仍可切换到其他实例，完整流程见[多服务器管理](multi-server.md)
