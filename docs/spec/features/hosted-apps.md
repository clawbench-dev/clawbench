# 托管应用（用户自己写的小应用）

用户写一个小应用——前端页面，需要的话再加一个后端进程——扔进数据目录，它就以一个页签出现在左侧面板里，还能读文件、提问 AI、发通知、生成分享链接、注册定时任务。这个模块解决的是"平台内置的功能总有不够用的时候"：与其让每个人去编译一份自己的 ClawBench，不如让页面跑在平台里，能力由平台按清单逐项授权。

它和 **插件**（`internal/plugin/`，`docs/plugin-dev/`）不是同一件事：插件是随主程序编译、与主程序同生共死的内部模块，用来加一个官方页签；应用是**用户放进去的数据**，能装能删，有自己的进程（或干脆没有进程）。两者唯一的共同点是都挂在左侧面板上。

## 两种形态

应用清单里必填一个 `kind`，决定它走哪条路：

| | **带后台**（`hosted`） | **纯前端**（`frontend`） |
|---|---|---|
| 进程 | 应用自带，平台托管起停 | 没有 |
| 端口 | 平台分配，经平台转发访问 | 没有，页面由平台直接发 |
| 身份 | 应用后端持**作用域令牌**回调平台 | 平台**以真实用户身份**代发请求 |
| 自己的目录 | 有，可读写 | **没有** |
| 能做的能力 | 全部（见下表） | 除 `file.write`、`share.link`、`script.run` 之外的全部 |
| 主要风险 | 进程越权 | 页面偷读登录态、直连内部接口 |

**为什么不把纯前端当成"带后台但后台为空"来做**：身份、启动、安全三处走法完全不同，混在一起做，接第二种形态时第一种要返工。

## 一次打开带后台应用（从点击到拿到数据）

```mermaid
sequenceDiagram
    participant U as 用户
    participant UI as 左栏 / iframe
    participant P as 平台 (handler)
    participant A as 应用进程
    participant API as 平台业务接口

    U->>UI: 点左栏的应用条目
    UI->>P: GET /api/apps（登录态）
    UI->>P: POST /api/apps/{id}/start
    P->>A: 分配端口、起进程（注入 APP_PORT / APP_WORKSPACE）
    P->>A: 轮询 healthPath
    UI->>P: iframe 加载 /api/apps/{id}/
    P->>A: 转发请求（去掉 cookie，附上作用域令牌头）
    A->>API: 凭令牌回调平台接口
    API-->>A: 按令牌的项目与能力作答
    A-->>UI: 页面渲染
```

关键点：浏览器**从不直连应用端口**。转发一次换来三件事——应用不用自己处理登录、端口不暴露在网络上、将来换容器或换机器不用改前端。用户的 cookie 留在平台这一侧，这是把登录态与应用隔开的关键。

## 一次纯前端应用的调用

```mermaid
sequenceDiagram
    participant Page as 应用页面（沙箱 iframe）
    participant P as 平台
    participant API as 平台业务接口

    Page->>P: POST /api/apps/{id}/invoke {capability, payload}
    P->>P: 清单里有没有声明这项能力？
    alt 没声明
        P-->>Page: 403
    else 已声明
        P->>API: 以当前用户身份执行
        API-->>P: 结果
        P-->>Page: 结果原样返回（不附带任何凭证）
    end
```

页面在沙箱 iframe 里运行（**不授予 `allow-same-origin`**），拿不到登录态，也发不出带 cookie 的请求；它唯一的出口就是 `/invoke`（**2026-11-28 起页面不能自己发这个请求**：沙箱里 fetch 必然失败，改由父页面代发，见文末「后续补充」）。平台按清单里声明的能力白名单校验，**没写的一律拒绝**——新能力加进来时，老应用自动拿不到。

## 清单与安装

一个应用就是一个目录 `{data-dir}/apps/<id>/`，里面一份 `manifest.json`：

- `id`（同时是目录名与路由片段，只有小写字母、数字、连字符）、`name`、`kind`、`description`
- 带后台独有：`command`、`workingDir`、`env`、`healthPath`、`restartOnFailure`
- 两种形态共用：`capabilities`（能力白名单）、`entry`（纯前端的入口页，默认 `index.html`）、`hidden`（不进左栏，必须同时声明 `card`）、`card`

校验是严格的：未知字段直接报错（手写清单拼错一个字段名，静默忽略会让人以为生效了）；`kind` 漏写、纯前端写了 `command` 或 `healthPath`、`hidden` 了却没声明 `card` 都按错处理；`APP_PORT` / `APP_WORKSPACE` 由平台注入，清单里写了也算错——照着假端口起服务，症状是"起来了但打不通"。

**安装就是把这一个目录放进 `{data-dir}/apps/`**，删除就是在管理面板里点删除（先停进程再删目录，反过来会留下占着端口、平台又再也找不到的孤儿）。管理面板做"看、启停、在左栏显示/收起、删除、看坏在哪"——但**没有安装按钮**：装应用就是"把一个目录放进去"，这件事没法用按钮表达。

## 能力清单

| 能力名 | 用途 | 纯前端可达 |
|---|---|---|
| `app.self` | 我是谁：当前用户、项目、已开功能 | 是 |
| `file.read` | 读项目里的文件 | 是（平台代读） |
| `file.list` | 列项目里的一层目录 | 是（平台代列） |
| `file.write` | 写自己私有目录里的文件 | 否（预留，尚未接线） |
| `file.upload` | 上传一张图片到项目的 `.clawbench/uploads/` | 是（走 `/_upload` 表单，不走 `/invoke`） |
| `ai.ask` | 问一句 AI，**不建会话、不写对话历史** | 是 |
| `notify.write` | 写一条通知：进通知中心，界面开着时右下角弹卡片，界面关着时走已配置的 IM 渠道 | 是 |
| `share.link` | 给自己私有目录里的文件生成免登录链接 | 否（没有目录） |
| `script.run` | 在自己私有目录里跑一小段命令 | 否（没有目录） |
| `chat.inject` | 把文字放进聊天输入框，不发送 | 是 |
| `task.write` | 给自己注册定时任务（只能跑脚本，不能提交 AI 指令） | 是（没有目录，会被拒） |
| `card.read` | 按 id 读一张卡片背后的数据 | 是（带后台用 `readPath`，不经这条） |

带后台的应用凭作用域令牌直接调平台接口（`/api/apps/_self`、`_read`、`_list`、`_ask`、`_notify`、`_share`、`_script`、`_upload`、`_chat/inject`、`_task`）；纯前端走 `/invoke` 代发，唯一例外是 `file.upload`——它走 `/api/apps/<id>/_upload` 的 multipart 表单。同一个动作两条路，结果按同一套错误码作答。

`/api/apps/_cards` 不在这份名单里：它是卡片模块向平台要卡片类型清单的只读入口（浏览器登录态、GET），不是能力位，也不吃作用域令牌——应用后端拿令牌打它只会 401。

**明确不开放**：终端（等于把机器交出去）、SSH 隧道（会暴露内网拓扑）、邮件（手里握着多个账号的凭据）、群聊编排（状态机复杂，容易牵连全局状态）。将来若要开，应当是能力位式的（比如只给只读的 `/api/ssh/info`），而不是整个路由前缀。

## 生命周期

- **不随主服务一起启动**：几十个应用全起一遍会让开机慢到不可接受。有人打开才起。
- **打开即起**：点左栏条目 / 切回那个页签，页签是当前页且应用没在跑就直接起，界面显示"正在启动…"；不再让用户点第二次"启动"。**一次打开只自动试一次**：失败停在原因 + 启动按钮上，不自动重试（起不来的应用会变成不停地起、不停地弹同一个错）。切走再切回来算新的一次打开。
- **等的时候给占位，不给转圈**：启动那几秒、以及页面在 iframe 里加载的那几秒（这一段常常更长，它要等应用自己的后端吐页面），都显示同一块骨架——**应用自己的图标**坐在骨架色块上（没配图标才退回默认字形），扫光由色块承载。应用页面是用户自己写的，形状猜不出来，所以不画仿真骨架（与 mermaid 占位同一套理由，见[设计指导手册](../client/design-guide.md)）。
- **没起来的原因是横幅，不是红字**：空状态（共享 `EmptyState`：图标 / 标题 / 横幅 / 启动按钮）里那条原因是共享组件 `components/common/WarningBanner.vue`——图标 + 标题 + 正文，橙色 10% 底、45% 描边、圆角，与会议页 HTTPS 提示同一套配方。理由是服务端拼回来的原因常常是带完整地址和进程日志的长句，一行红字既读不下去也和全站其它警告不像。**同一个组件还用在两处**：清单读不起来（坏应用）的整页提示，以及应用中心列表里每条坏应用的「坏在哪」。三处必须是同一种长相，否则同一句"装得不对"在左栏和应用中心是两种红字。
- **面板有自己的头部**：`HostAppFrame` 最上面是一条标准面板头部（类名用 `.list-header`，几何全由 `css/components.css` 的共享规则给：36dp 行高、左右内边距、面板底色、分隔线、宽屏下给窗口控制预留右边 52dp）。最左是**应用自己的图标**（16dp 图片；没配才用 14dp 的默认字形），接着是应用名（超长省略号截断，`title` 留全名）。**必须平台自己画这一条**：应用页面是用户写的，它自带什么顶栏平台既管不着也测不出来，不给头部的话同一块面板装不同应用就会忽有忽无。头部在加载中 / 起不来 / 清单坏了三种状态下都在——它回答的是"我在哪个应用里"，不随内容状态变化。页面加载占位挂在内层 `.host-app-body` 上（`inset: 0`），所以那几秒里头部不会被盖住。
- **没人用了就收回去**：running 且距最后一次活动超过时限（配置项 `app_idle_stop_minutes`，默认 30 分钟，`0` = 不回收）。"活动"是启动成功那一刻起算、之后每个转发进来的请求都刷新；**查询状态不算活动**——前端轮询是内部噪声，算进去的话只要面板开着应用就永远不会被回收。
- **启动中不算闲置**：一个启动要几秒的应用，那几秒里它确实还没服务任何人，但也没有闲置。
- **主服务退出时全部停掉**：进程在独立进程组里，停止时连子进程一起收，不留孤儿。
- **应用没在跑时转发返回 409**，转发层不顺手把它拉起来：一次普通请求里藏最多 30 秒的健康检查等待会让它直接超时。这条约束的对象是**转发层**，不是界面——界面自动启动走的是一次独立的 `POST /api/apps/{id}/start`。

## 设计要点

- **运行态只有一个归属**（`internal/apphost` 的 Supervisor）。前端不另存一份——本项目在会话运行态上已经踩过这个坑。
- **凭令牌来的请求只回答"哪个应用在调"，不回答"是谁在用"**。所以令牌必须绑定项目，没有项目上下文一律 403；调用方自己塞进来的项目 id 会被覆盖，不接受。
- **清单用 JSON 文件而不是数据库表**。第一版只需要"能被读到"，字段还在长，这个阶段每加一个字段就改表容量是浪费。
- **纯前端的安全边界靠"没有出口"**，不靠"沙箱很严"：它不能直连接口、没有目录、拿不到凭证，所以即使页面代码被用户自己改坏，也伤不到平台之外。
- **`script.run` 的工作目录是起点不是沙箱**：脚本以服务进程权限运行，可以 `cd` 出去。这一条要如实告诉使用者，而不是让他以为有隔离。

## 后续补充（2026-11-28）

上面几节写的是第一批的形态；之后又改了三处，以本节为准。

### 1. 页面请求改由父页面代发

沙箱 iframe 的文档 origin 是 opaque（`"null"`），页面里任何 fetch 在浏览器看来都是跨站：预检被拒、响应没有 CORS 头，结果统一是 `TypeError: Failed to fetch`。所以**页面不再直接 POST `/invoke`**，而是加载平台提供的公开脚本 `/clawbench-app-client.js`：

```js
await window.clawbench.invoke(capability, payload)   // 纯前端：能力代发
await window.clawbench.request(method, path, body)   // 带后台：访问自己的接口
```

父页面（`HostAppFrame.vue`）用平台自己的同源身份发出去，再把结果送回。三条约束：

- 路径必须是相对路径，不能有 `..` / `//` / 反斜杠（含 `%2e` / `%2f` / `%5c` 这类百分号编码形式——URL 解析器会把它们还原成点段），否则能拼出别的应用甚至平台接口；
- **纯前端应用只允许 `invoke`**（能力白名单在平台侧校验），放开别的路径等于绕过清单；
- 请求体上限 1MB、超时 60 秒；只认自己 iframe 发来的消息（按来源窗口身份，不按 origin——origin 是 `"null"`）。

带后台应用的页面如果要用平台语音输入，还要额外引一行 `/clawbench-voice.js`（平台公开资源；父侧问、子侧答，见 `web/src/utils/voiceBridge.ts`）。**不能由应用自己托管**：沙箱 iframe 加载应用目录里的脚本时不带登录 cookie，会被鉴权挡成 401、再被 ORB 拦掉。不引就没有语音，其他能力照常。

### 2. 应用中心是一个插件（没有页签）

`web/src/plugins/appcenter/plugin.ts`：order 135、system 组、`dockTab: false`、有独立设置页。

- **没有左栏页签**：装应用、起停、卸载、看坏在哪都是一次配置的事，不值得常驻一个入口。入口是设置 → 功能编排里那一行的齿轮。
- **设置页**（`components/settings/AppCenterSetting.vue`）：已安装列表（状态、坏在哪、启停、卸载、右上角刷新）＋ 两条安装路径（上传 zip / 手动放目录，后者显示应用目录并可复制）。
- **在不在左栏显示是功能编排的事**：装进来的应用是那一页运行期追加的行，带「应用」标记，默认开着；关掉只收起入口，不卸载。这一页不再给一遍开关。
- 应用条目和编译期页签进**同一条溢出计算**，放不下会收进「更多」，不会把整条 Dock 撑出屏幕。

### 3. 自定义图标

清单加 `"icon": "icon.svg"`（相对应用目录）。支持 `svg / png / jpg / jpeg / webp / gif`，单文件 ≤ 64KB；平台读取后以 data URL 随应用列表下发（不单开图片端点，避免沙箱下 cookie 行为不确定）。读不到或格式不认只退回默认图标，**不影响应用可用**。左栏尺寸与 lucide 图标一致（窄栏 16dp、宽栏 20dp、溢出菜单 16dp）。

### 4. SDK

| SDK | 位置 | 包 |
|---|---|---|
| Go（应用后端） | `sdk/go` | `github.com/clawbench-dev/clawbench/sdk/go` |
| 前端（应用页面） | `sdk/js` | npm `@xulongzhe/clawbench-app-sdk` |

- Go SDK 只依赖标准库：读 `APP_PORT` / `APP_WORKSPACE`、从请求头取平台地址与令牌、封装平台能力端点——问 `_ask`（`Ask`；`AskStream` 是同一端点带 `stream:true`）/ 通知 `_notify` / 自身 `_self` / 读文件 `_read` / 列目录 `_list` / 分享 `_share` / 脚本 `_script` / 注入 `_chat/inject`（`InjectChatWithFiles` 带图）/ 上传 `_upload`（`UploadImage`）/ 任务 `_task`（只有 `CreateTask`）；失败是 `*Error`（状态码 + 文案 + MsgKey，403 = 清单没声明）。
- 前端 SDK 的 `client.js` 就是平台发出的那份脚本；`index.mjs` + `index.d.ts` 给打包器用。
- **依赖方向单向**：平台内嵌 SDK 的脚本，SDK 不引用平台代码。平台内嵌副本在 `internal/handler/appclient/client.js`，与 `sdk/js/client.js` 逐字节比对。
- 发布方式见 [`sdk/README.md`](../../../sdk/README.md)。

示例 `examples/demo-app` 的后端和页面都已经用 SDK。目录带 `go.mod` + `vendor/`：SDK 打进 vendor，拷到数据目录后不需要联网也能编译；`replace` 只在仓库内开发时指向 `sdk/go`。

`sdk/README.md` 还写了发布方式：**SDK 版本永远等于本体版本**，推本体标签 `vX.Y.Z` 时流水线先打 `sdk/go/vX.Y.Z` 再发 npm `@xulongzhe/clawbench-app-sdk@X.Y.Z`，各有一步可单独重跑。因为 Go 子模块标签也以 `v` 开头，所有取版本号的地方都要限定只认本体标签（见 [版本号策略](../infra/versioning.md)），否则构建出来的版本号会变成 `sdk/go/...`。

开发教程（建目录、清单、两个 SDK、打包安装）见 [`docs/app-dev/`](../../app-dev/README.md)。

## 后续补充（2026-12-01）

### 1. `file.list`

页面要“选一个文件夹里的文件”，就得先看见目录里有什么。新增能力 `file.list`，只列**一层**：

- 入参 `{path, limit}`；`path` 相对项目根，空串表示根目录；`limit` 默认 500、最多 1000。
- 返回 `{path, parent, items, total, truncated}`，`items` 与文件管理器的 `DirEntry` 同形。
- 截断发生在**排序之后**（目录优先），否则会出现“刷新一次换一批”。
- 越界符号链接保留 `symlink/broken` 标记，但清空 `target` 绝对路径——页面看得见，但拿不到服务器目录结构。
- 只走 `/invoke`：带后台应用有自己的进程，能直接读；不新增 `_dir` 端点。

### 2. 宿主环境

iframe 不继承主站 CSS。父页面通过 `__clawbenchHostApp: 'context'` 把 `{theme, themeBase, themeValue, locale, uiScale}` 推给页面，并在主题/语言/缩放变化时重推；页面加载后也可以发 `contextRequest` 主动要一次（脚本可能晚于 load 执行）。SDK 暴露 `getContext()`（同步）与 `onContext(fn)`（注册即回调）。

**不塞进 `app.self`**：那是“应用身份”，而主题/语言/缩放是会变的宿主环境，两个来源会打架。

### 3. 流式 `ai.ask`

`/_ask` 与 `/invoke` 的 `ai.ask` 都接受 `stream: true`，返回 `text/event-stream`：

```
event: start   data: {"sessionCreated":false}
event: delta   data: {"text":"增量"}
event: done    data: {"text":"完整答案","truncated":false,"finishReason":"stop"}
event: error   data: {"error":"...","status":504}
```

- `start` 必须首帧，`done` / `error` 互斥且必须末帧。
- 流开始**之前**的拒绝（prompt 为空、能力没声明）仍是普通 JSON 状态码；没配模型、上游失败、超时只能放进 `error` 帧（此时 HTTP 200 已经发出去了）。
- 传输走 SSE over POST，不复用平台 WS：两个入口本来就是“一次请求 = 一次能力调用”，鉴权与取消（断开连接）都已就位。
- 父页面桥负责解析 SSE，只把 `delta` 文本转发给 iframe；`done` 带完整答案。页面不需要理解帧格式。
- 前端 SDK：`invokeStream(capability, payload, onDelta, {signal})`、`requestStream(method, path, body, onDelta, {signal})`。流式调用没有固定总超时，取消用 `AbortSignal`。
- Go SDK：`AskStream(ctx, prompt, onDelta)`，忽略 `Client.HTTP` 的总超时。带后台应用的页面走“页面 → 自己的后端 → 平台 `_ask`（令牌）→ SSE 回传”。
- `stream` 缺省 false，老应用/老 SDK 行为不变。

### 4. 令牌路径的能力校验

`_ask` / `_notify` / `_chat/inject` 之前没有校验清单能力位，与“白名单”的承诺不符。现在**凭令牌调用**时必须声明对应能力（浏览器登录态请求保持原状）；`examples/demo-app` 的清单已补上 `ai.ask` / `notify.write`。

## 卡片：同页模块（2026-12-03）

聊天里的卡片由应用清单声明，由应用提供的一个 **JS 模块**渲染。模块和聊天跑在同一个页面里，不是 iframe：主题、字号、语言直接继承，卡片里的文字能被搜索、复制、朗读。**带后台和纯前端应用都可以声明卡片**：带后台用 `readPath` 走自己的后端，纯前端用 `dataSource` 走平台代读（目前平台只代读任务）。

**定时任务的卡片不走这套。** 它是平台内置的（前端 `TaskChatCard.vue` + 后端 `internal/service/chat.go` 的读取路径），跟任务功能一起编译，不依赖任何应用装没装。理由：`/cb-task` 是平台自己的命令，它的完成标记不能因为用户删了一个应用就失灵。`todo-app` 样例是这套声明机制唯一的活样本。

### 清单

两种形态都可以多一个 `card` 段。带后台示例（`todo-app` 就是这么写的）：

```json
"kind": "hosted",
"card": {
  "tag": "todo",
  "title": "待办",
  "fallback": "待办 #{{id}}",
  "attributes": [{ "name": "id", "required": true, "type": "number" }],
  "readPath": "/api/todos/{{id}}",
  "prompt": "创建待办后输出：<todo id=\"编号\" />",
  "promptScope": "command:cb-todo"
}
```

纯前端应用没有后端，两种写法：把字段全写进 `attributes`（常用），或者只带 id 用 `dataSource` 让平台代读：

```json
"kind": "frontend",
"card": {
  "tag": "my-card",
  "title": "我的卡片",
  "fallback": "已创建 {{title}}",
  "attributes": [{ "name": "title", "required": true, "type": "string" }],
  "prompt": "需要时输出：<my-card title=\"标题\" />",
  "promptScope": "always"
}
```

- `entry` 是相对应用目录的 `.js` 模块，默认 `card.js`。纯前端应用的页面和卡片都由 `/ui/` 提供；带后台应用只通过 `/ui/` 提供 `.js` 卡片模块，页面仍由应用自己的后端提供。
- `icon` 是卡片头部的小图标，目前支持 `"clock"`；不写或写不认识的值都用通用卡片图标。
- `attributes` 是白名单：多写、漏写、类型不对，标签都**不会**变成卡片，原文保留。
- `dataSource` 非空表示卡片只带 id，由平台按来源代读，必须同时声明 `card.read` 能力；只给纯前端应用用。
- `readPath` 是带后台应用按 id 取数的相对路径模板，必须含 `{{id}}`，由平台代理到应用自己的后端；不能和 `dataSource` 同时写。

### 模块契约

```js
export function mount(el, ctx) {
  // 画到 el 里
  return () => { /* 清理 */ }
}
```

`ctx`：

| 字段 | 用途 |
|---|---|
| `app` / `kind` | 声明这张卡的应用 id 和形态（`hosted` / `frontend`） |
| `data` | 标签解析出来的属性（如 `{id: 42}`） |
| `card` | `{action, title, brief, details}` |
| `theme` / `locale` / `uiScale` | 当前宿主环境；主题和字号也可以直接用主站的 CSS 变量 |
| `host.readCard()` | 按 id 取卡片背后的数据；带后台走 `readPath`，纯前端走 `dataSource`（服务端校验项目） |
| `host.request(method, path, body)` | 带后台应用：请求自己的后端（经平台代理） |
| `host.invoke(capability, payload)` | 纯前端应用：调平台能力 |
| `host.open({tab, id})` / `host.open({app})` | 请求宿主打开任务页 / 打开应用页 |
| `host.onVisible(fn)` | 卡片滚出/滚回屏幕时通知 |
| `host.act(verb, payload)` | 记录一次用户动作（目前是 `dismiss`） |
| `host.dataChanged()` | 告诉宿主「我刚改了自己的数据」，同一应用的其它视图重新取数 |
| `host.onDataChange(fn)` | 订阅「数据可能变了」（AI 一轮结束、应用页面或别的卡片改过数据） |
| `host.onTheme(fn)` | 主题变化时通知；注册时先回调一次 |

模块可以返回清理函数；宿主在折叠、切换语言、卸载组件时调用它。

### 一条消息的生命周期

1. 提示词从清单取（`/cb-todo` 的卡片说明就是 `todo-app` 提供的）。
2. 模型输出 `<todo id="42" />`。
3. **回合结束时**（不是流式）`internal/cardkit` 解析标签，`ai.ConvertCardBlocks` 把文本拆成“文字 + 卡片块”。卡片块只存 `{type:"card", name, input, text}`，原文标签删掉。
4. 前端 `CardHost` 默认展开并加载 `card.js`，把模块挂到聊天里；折叠时只保留标题条。
5. 模块通过 `host.readCard()` 取数、`host.open()` 请求跳转。
6. 应用没装/被删/模块加载失败：显示块里存的 `text`，不白屏、不露原始标签。

### 信任与失败

模块是用户自己写、自己装的代码，按“可信插件”对待：它和平台同页运行，能读页面、能调接口。模型给的数据仍然是不可信的，模块必须当数据用、不能当代码执行。

代价是一张坏卡可能拖慢整个页面（死循环、大量 DOM）。宿主对加载和挂载做了 try/catch，失败降级成文字；异步里抛出的错无法完全兜住，这是同页方案必须接受的。

### 用户动作与回执

卡片右上角只有“收起”，没有“关闭/忽略”：卡片是回复的一部分，关掉会让内容直接消失。`POST /api/cards/act` 仍保留 `dismiss` 给旧客户端，但新界面不再发它；模块可以主动记 `complete` / `reopen`，让模型知道用户完成了什么。

下一次模型请求会带上一段回执，告诉模型用户做了什么：

```
[Card status updates from the user's actions]
- todo "买牛奶": completed
Use these receipts instead of the earlier card when describing progress.
```

回执发出后标记已投递，不会重复。斜杠命令不注入（命令必须保持在开头），决定留到下一轮。

### 版本与刷新

`/api/apps/_cards` 返回的 `version` 是模块文件的修改时间。前端把它拼到模块 URL 上，改了 `card.js` 不会继续跑旧代码。应用清单刷新时前端会丢弃卡片清单缓存并重新加载。

### 管理入口

卡片专用应用在清单里写 `hidden: true`：不出现在左栏，但在「设置 → 功能编排 → 应用中心」里仍然可见、可删除。

应用**只在这一个页面里管理**：安装（上传 zip / 手动放目录）、起停、卸载、看坏在哪。左栏没有应用中心的页签——那是一次配置的事，不值得常驻一个入口。

**在不在左栏显示**不在这里，在功能编排：装进来的应用是那一页运行期追加的行（带「应用」标记，默认开着），关掉只是收起入口，不卸载。

### 性能

卡片默认折叠：一条历史消息里几十张卡，在用户点开之前**一个模块都不会加载**。这是这套方案能用的前提。

### 旧消息

新消息在落库时已经转成卡片块，旧消息里保留原始标签。**不做读取时转换**：标签留在正文里，由前端按各自的方式渲染。定时任务的标签现在由内置组件渲染（而不是卡片块），所以老对话里的 `<scheduled-task>` 反而回到了完整的内置卡片。

### 明确不在范围内

提问卡（有已答状态、去重、三条回传通道）和权限确认卡（安全决策必须由宿主画）不迁入这套体系。
