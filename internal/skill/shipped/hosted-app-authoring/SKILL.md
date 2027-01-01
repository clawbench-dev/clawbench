---
name: hosted-app-authoring
description: 开发 ClawBench 托管应用（数据目录 apps/<id>/ 里的应用）：清单字段、五条规矩、能力白名单、页面 SDK、带后台的服务约定、卡片与打包安装、常见坑。
---

# 开发托管应用

## 适用
- 用户要「写一个应用 / 插件 / 小工具放进 ClawBench」「给应用加页面 / 后端 / 卡片 / 专家 / MCP」。
- 要改 `{数据目录}/apps/<id>/` 下的 `manifest.json`、`index.html`、`main.go` 等。

不适用：改平台本身（那是 `internal/plugin/`，随主程序编译）；应用自带的技能（那是 `apps/<id>/skills/<名>/SKILL.md`，另一套）。

**应用是数据，不是插件**：一个目录，能装能删，主程序不用重编。最少两个文件：`manifest.json` 和 `index.html`。目录名必须和清单里的 `id` **完全一样**（小写字母、数字、连字符）。

## 开工前先定一件事：要不要一个进程？

| 只有页面（`frontend`，大多数情况） | 带后台（`hosted`） |
|---|---|
| 只放清单 + 网页 | 再多一个自己写的 HTTP 服务 |
| 数据存 `localStorage` / `IndexedDB` | 数据要放私有目录、跨设备可见 |
| 调外部服务走 `clawbench.outbound` | 要跑命令、收 webhook |

**拿不准就不要。** 要的时候清单里加 `command` / `healthPath`（`workingDir` / `env` 可选）就行，**页面代码一个字都不用改**。

## 五条规矩（违反会出事）

1. **和平台的一切交互只能经 SDK**（`window.clawbench` / `clawbench.*`）：不要裸 `fetch('/api/...')`，不要 `fetch('https://...')`。平台改接口字段名时，经 SDK 调的不受影响；绕过能力入口 = 白名单形同虚设。
2. **不写会外泄的样式**：应用和主界面**同页运行**（没有 iframe）。样式挂在应用自己的根元素下（或用 `<style scoped>`），不碰 `body` / `html` / `:root` / `*`；CSS 变量定义在自己的根元素上，不写 `:root`。平台注入时会加作用域兜底，但别依赖。
3. **不往 `window` 上挂东西**：用模块作用域。多个应用会同时活着（切走不拆页），同名全局变量互相覆盖。平台只给 `window.clawbench` 一个入口；`document` / `window` 是每应用一份的替身，查不到主界面的元素。
4. **外部地址只能写进清单 `outbound`**，代码里只出现服务名：`clawbench.outbound('weather', { path: 'now', query: {...} })`。清单里 `url` 必须是前缀且以 `/` 结尾，`methods` / `headers` 按需声明；声明了 outbound 必须同时声明 `net.fetch` 能力。
5. **凭证写在代码里就是公开的**：用户自己的 key 可以放页面；「我一份 key 给大家用」必须放自己的后端。

## 清单 `manifest.json`

必填 `id`、`name`；常用 `description`、`version`、`author`、`icon`（svg/png/jpg/webp/gif，≤64KB）、`capabilities`、`outbound`、`cards`、`toolRenderers`、`mcp`、`agents`、`workflows`、`hidden`（必须同时声明 `cards`）、`entry`（默认 `index.html`）。带后台再写 `command`、`healthPath`、`workingDir`、`env`、`restartOnFailure`。

**校验是严格的**：未知字段直接报错；`kind` 与 `command` 不一致算错；没后端却写了 `command` / `healthPath` 算错；`APP_PORT` / `APP_WORKSPACE` 不能写在 `env` 里。

## 能力（白名单：没写的一律 403）

`app.self`、`file.read`、`file.list`、`file.write`、`file.upload`、`ai.ask`、`notify.write`、`share.link`、`script.run`、`chat.inject`、`task.write`、`card.read`、`net.fetch`。

- 只声明用得到的。
- `share.link`、`script.run` 只有**带后台**应用能调（要私有目录）。
- 明确不开放：终端、SSH、邮件、群聊编排。

## 页面怎么写：两种方式，任选其一

两种方式调的是**同一份能力**（`window.clawbench.*`），API 完全一样；差别只在写页面时有没有用 npm 打包器。**一般情况（没有 ClawBench 源码、只写几个静态文件）用方式 A，什么包都不用装。**

### 方式 A：不装 SDK，直接用平台下发的脚本（推荐，多数情况）

```html
<script src="/clawbench-app-client.js"></script>
<script>
  const { text } = await window.clawbench.invoke('ai.ask', { prompt: '...' })
</script>
```

- 平台把这份脚本从 `/clawbench-app-client.js` 发给页面，`window.clawbench` 就有了，**不用 npm install**。
- 适用：直接改脚手架 / 手写静态页面、没有 Node 或打包工具、不需要 TypeScript。
- 必须放在任何 `clawbench.*` 调用**之前**；没有它 `window.clawbench` 就是 undefined。

### 方式 B：装 npm 包 `@xulongzhe/clawbench-app-sdk`（用打包器 / 写 TS 时）

```bash
npm install @xulongzhe/clawbench-app-sdk
```

```js
import { invoke } from '@xulongzhe/clawbench-app-sdk'
const { text } = await invoke('ai.ask', { prompt: '...' })
```

- **页面仍要先加载 `<script src="/clawbench-app-client.js">`**（SDK 不自动注入，它只是转发到 `window.clawbench`）。
- 版本号**必须等于平台版本**（平台 v0.150.0 → 装 `@0.150.0`；在「设置 → 关于」看平台版本）。
- 适用：用 Vite / webpack 等打包器、要 TypeScript 类型（包带 `index.d.ts`）、或者想**在本地带着整套开发文档**：包装完 `node_modules/@xulongzhe/clawbench-app-sdk/hosted-apps-dev/` 里就是 `scaffold/`、`docs/`、`AGENTS.md`、`todo-app/`、`expert-app/`（不用联网翻仓库）。

**两种方式都能用的接口**：`invoke(能力, 参数)`、`invokeStream('ai.ask', ..., onDelta)`（流式）、`request(方法, 'api/xxx', body)`（调自己后端的接口，路径相对应用前缀 `/api/apps/<id>/`）、`requestStream(...)`、`outbound(服务名, ...)`、`getContext()` / `onContext(cb)`（主题/语言/缩放）、`onDataChange(cb)` + `dataChanged()`（数据变了就刷新，**不要轮询**）、`list(path)`、`writeFile(path, content)`、`upload(file)`、`injectChat(text, files)`、`dragItem(event, item)`、`openFile(path)`。

错误会抛 `Error`，带 `err.status` / `err.body`，`err.message` 可直接给用户看。

**后端不用任何 SDK**（方式 A/B 都不影响后端）：就是标准库 HTTP + 下面那六个名字。

## 带后台的服务约定

只有六个名字，照抄别改：环境变量 `APP_PORT`（**必须**监听它，拿不到直接失败）、`APP_WORKSPACE`（私有目录）；请求头 `X-ClawBench-App-ID`、`X-ClawBench-App-Token`、`X-ClawBench-Project`、`X-ClawBench-Platform`（**不要自己拼地址**）。

- 用标准库写普通 HTTP 服务，**没有 SDK**。
- 只监听 `127.0.0.1:<APP_PORT>`；`X-ClawBench-Platform` 是入参不是可信来源，只接受本机地址（否则成了任意地址代理）。
- 调平台能力 = POST `平台地址 + /api/apps/_ask`（`_read` / `_list` / `_write` / `_notify` / `_share` / `_script` / `_chat/inject` / `_task` / `_fetch` / `_self`），带上令牌与项目请求头；4xx/5xx 当失败并带上平台给的 `error` 文案。
- 只打 `/api/apps/` 开头的路径；`_` 开头的是平台保留路径。
- **页面由平台发**，你的服务只提供 `/api/...` 接口；转发进来时 `/api/apps/<id>` 前缀已被去掉。
- 日志写 stdout/stderr（平台收进应用目录的 `app.log`，超上限会截断重写）；长期记录自己写进 `APP_WORKSPACE`。

## 卡片 / 工具渲染 / 欢迎页

- 聊天卡片：清单 `cards: [{ tag, title, fallback, attributes, entry, prompt, promptScope }]`（**列表**，`tag` 全局唯一），模块导出 `mount(el, ctx)` 返回清理函数；卡片**整张由模块自己画**、总是展开；`ctx.capabilities.*` 调平台、`ctx.host.*`（`readCard` / `open` / `onTheme`）只有卡片模块有。
- 工具渲染：`toolRenderers: [{ server, tools, entry, presentation: 'expand' | 'inline' }]`，`server` 只能是自己 `mcp[]` 里的名字；工具缺省 `expand`，卡片缺省 `inline`。
- 专家开场页：`agents[].welcome` 指向一个 JS 模块，文件必须存在。
- 卡片模块与聊天同页运行，**五条规矩同样适用**；模块顶层别做重活、别存状态（换主题/数据会重挂）。

## 步骤
1. 建目录：`{数据目录}/apps/<id>/`（数据目录默认 `~/.clawbench`，启动参数 `--data-dir` 可换；**当前实例的应用目录**在「设置 → 功能编排 → 应用中心 → 安装应用 → 手动放目录」里直接显示、可一键复制）。可照 `hosted-apps-dev/scaffold`（复制走）或 `hosted-apps-dev/todo-app`（完整例子）写。
2. 改 `manifest.json`：`id` = 目录名，填 `name` / `description`，`capabilities` 只写用得到的。
3. 写 `index.html`（+ 静态资源，方式 A 直接引 `/clawbench-app-client.js`；方式 B 再加打包步骤）；要后端再加 `main.go` 和清单里的 `command` / `healthPath`。
4. 部署到当前实例：见下面「部署到当前实例」。
5. 出问题看下面「调试」。

## 部署到当前实例

**两条路，都不需要重启 ClawBench，也不用有源码：**

1. **手动放目录（自己写时推荐，反复改方便）**：把整个应用目录放进 `{数据目录}/apps/<id>/`，再到「设置 → 功能编排 → 应用中心」点右上角**刷新**（打开应用中心时列表本来就会重新扫盘）。目录名必须 = 清单的 `id`。
2. **上传压缩包**（手机 / 远程时用）：把应用目录压成 `.zip`（≤50MB；外面多套一层目录会被自动抹平，不用先解压），在应用中心「安装应用 → 上传压缩包」。装同名应用 = 升级（先停旧进程再换目录）。

- 装好左栏就出现该应用；没有的话去「功能编排」看是不是被收起了。
- 更新：手动放目录的——**只改 `manifest.json` 点刷新即可**；**改了页面**刷新浏览器即可（页面资源有缓存，必要时强刷）；**带后台改了代码**要在应用中心「停止 → 启动」（或重新装一遍，覆盖时会自动停旧进程）。
- 删除：应用中心点「删除」（连目录一起删，包括应用自己写过的文件）。

## 调试

- **应用详情页**（应用中心里点开某条应用）：概览、运行状态（端口 / 进程号 / 健康检查）、配置、**日志**（`app.log` 尾部 200 行）。清单写坏了会在应用中心里直接显示「坏在哪」的原文原因（不是一句红字）。
- **带后台的日志**：进程 stdout/stderr 写进 `{应用目录}/app.log`（上限 4MB，超了截断重写）；也可 `GET /api/apps/<id>/log` 取尾部。启动失败原因 + 日志尾部会一起显示。
- **页面报错**：浏览器控制台（桌面端 F12）；「设置 → 关于 → 调试日志捕获」打开后，前端/App 日志会回传到 `{数据目录}/logs/client.log`。
- **平台侧请求记录**：`{数据目录}/logs/clawbench-日期.log`。
- **本地手工起后端调接口**：`APP_PORT=30001 APP_WORKSPACE=/tmp/ws go run main.go`（但只有平台启动时才带 `X-ClawBench-*` 请求头，调平台能力必须由平台转发进来）。
- **排查顺序**：左栏没应用 → 「功能编排」开关 / 目录名≠id / 应用中心标红；安装被拒 → 应用中心给的原文原因；点开提示「还没有启动」→ 这是带后台的，点启动；启动失败 → 详情页日志 + `app.log`；按钮全报 `Failed to fetch` → 页面没引 `/clawbench-app-client.js`；某项能力 403 → 清单 `capabilities` 没声明。
- 带后台应用没人用 30 分钟会被自动停掉（`app_idle_stop_minutes`，0 = 永不回收）；停了再打开会重新启动，页面是全新一份。

## 坑
- 页面改了还是旧的：浏览器缓存，换文件名或开「调试日志捕获」。
- `clawbench` 未定义：没引 `/clawbench-app-client.js`，或引了但在它之前就调了。
- 403：清单的 `capabilities` 没声明（是清单，不是代码）。
- 刷新数据没了：没后端就只能 `localStorage` / `IndexedDB`。
- 左栏看不到：`hidden: true` 且没声明 `cards` 是不可达应用（清单错误）。
- 应用被停掉重开后页面是全新一份（只有切页签不拆），要留存就存后端或 localStorage。
- 同一应用声明多个 `outbound` 时目标地址不能重复。
- 应用自带技能放 `apps/<id>/skills/<名>/SKILL.md`，不用清单声明；带 `agents` 时只在 `agents[].skills` 里点名的才给那个专家。

## 改平台时同步这里

这份技能是仓库 `hosted-apps-dev/` 文档的精简版。**改了下面这些要同步改它**（和 `hosted-apps-dev/` 对应文档）：
- 能力表（`internal/apphost/capabilities.go`）——本文件「能力」一节列出的名单要和它一致；
- 清单字段（`internal/apphost/manifest.go`）——「清单」「卡片 / 工具渲染 / 欢迎页」两节；
- 页面接口（`sdk/js/client.js`）——「页面（前端 SDK）」一节；
- 后端约定（`internal/handler/apps*.go`）——「带后台的服务约定」一节。

能力名单有守卫测试钉住（`internal/apphost/capabilities_docs_test.go`），漏改会红。

## 完整文档在哪
- 仓库里：`hosted-apps-dev/AGENTS.md`（规约）、`hosted-apps-dev/docs/`（清单、后端、页面、卡片、工具渲染、欢迎页、打包、FAQ）、`hosted-apps-dev/scaffold/`、`hosted-apps-dev/todo-app/`、`hosted-apps-dev/expert-app/`。
- npm 包 `@xulongzhe/clawbench-app-sdk` 里也带一份 `hosted-apps-dev/`。
- 要精确字段/示例时，先 `skill_read` 之后再按路径去读这些文件。

## 验证
- 清单能过平台校验：安装时不报错，应用中心没有标红。
- 页面能打开、调一次能力成功（不是 403）、刷新后数据还在（若需要持久化）。
