# 应用开发规约

这份文件是给**写应用的人和 AI** 看的：动手之前先读它，能省掉大部分返工。

比它更细的说明在 [`docs/`](docs/README.md)。两者冲突时以那份为准，并且本文要改过来。

---

## 一、这里说的"应用"是什么

**应用是数据，不是插件。**

- 插件（`internal/plugin/`）随主程序编译，和主程序同生共死；
- 应用是放进 `{数据目录}/apps/<id>/` 的一个目录，能装能删，主程序不用重编。

所以你能改的只有这个目录里的东西。改不了平台代码，也不需要。

一个应用最少只需要两个文件：`manifest.json` 和 `index.html`。

---

## 二、开工前先回答一个问题

> **这个应用要不要一个进程？**

| 不要（大多数情况） | 要 |
|---|---|
| 只放清单 + 网页 | 再多一个自己写的 HTTP 服务 |
| 数据存浏览器里（localStorage / IndexedDB） | 数据要放私有目录、跨设备可见 |
| 调外部服务走 `clawbench.outbound` | 要跑命令、要收外部推来的消息（webhook） |

**拿不准就不要。** 没有进程就没有启动等待、没有端口、没有进程挂了要处理。

需要的时候再加，加的方式是清单里多一行 `command`——**页面代码一个字都不用改**。

```json
"command": ["go", "run", "main.go"],
"healthPath": "/healthz"
```

平台会：分配一个端口（`APP_PORT`）、给你一个私有目录（`APP_WORKSPACE`）、等
`healthPath` 返回 2xx 才算启动成功。

**进程只管接口，不负责发页面。** 页面永远由平台从应用目录发出；你的后端提供
`/api/...` 这样的接口，页面通过 `clawbench.request(...)` 调它们。

---

## 三、五条规矩（违反会出事）

### 规矩 1：应用和平台的一切交互，只能经 SDK

```js
// 对
await clawbench.invoke('ai.ask', { prompt: '...' })
await clawbench.request('GET', 'api/todos')      // 相对这个应用自己的前缀
await clawbench.outbound('weather', { path: 'now' })

// 错——不要这样
await fetch('/api/chat')              // 绕过平台的校验
await fetch('https://api.xxx.com')    // 绕过出站白名单
```

**为什么**：平台改一个接口的字段名，经 SDK 调的应用不受影响（SDK 会跟着改）；
直接 `fetch` 的应用会**静默失效**——页面不报错，就是没数据，非常难查。

而且清单里没声明的能力，绕过 SDK 直接打接口就能用的话，那份白名单等于没有。

### 规矩 2：不要写会外泄的样式

```css
/* 错 */
body { background: #000; }        /* 主界面跟着变黑 */
* { font-family: 'Comic Sans'; }  /* 整个 ClawBench 变样 */
html, body { height: 100%; }      /* 改的是主界面的高度 */
:root { --bg: #000; }             /* 撞上平台的同名变量，整站配色跟着变 */

/* 对 */
.my-app {
  --my-bg: #000;                  /* 变量定义在自己的根元素上 */
  background: var(--my-bg);
}
```

应用和主界面在**同一个页面**里跑（没有 iframe 隔着），你的样式会漏出去。全部样式都
应当挂在你自己的那一层根元素下面，或者用 Vue 的 `<style scoped>`。**变量也不要写在
`:root`**——那等于定义在主界面的根上。

平台在注入样式时会自动加作用域（`body {}` 会变成只作用于应用容器），所以手滑写了也
不会把主界面改坏。**但别依赖这层兜底**：它是给手滑的人留的，不是让你放心写全局。

### 规矩 3：不要往 `window` 上挂东西

```js
// 错
window.myAppState = { ... }

// 对——用模块作用域
const state = { ... }
```

两个应用都挂同名变量，后装的会把先装的盖掉。这类 bug 极难查：单独打开没问题，
装在一起才出问题。

平台只提供一个入口：`window.clawbench`。**平台自己的那几个名字**（`window.clawbench`、
`__clawbenchHostApp`、`__clawbenchAppId`）已经各是各的一份，不会互相盖；但你自己
挂上去的名字仍然会跑到主界面的 window 上，几个应用照样会撞。

**页面现在切走不拆**（切到别的页签再切回来还是原来那一份），所以两个应用的页面会
同时活着。你的 `document.getElementById` / `querySelector` / `addEventListener`
都只作用在自己那一页上（平台给了一份替身），别指望用它查到主界面的元素。

### 规矩 4：外部地址只能写进清单，不能写在代码里

> **为什么地址不能写在代码里**：一旦地址由代码决定，就没有人能事先看清一个应用会
> 往哪里发数据。写在清单里，装之前就能读到；写在代码里，只能靠读代码。
>
> 清单里写几条都行（天气一条、GitHub 一条、某个模型服务一条），代码里用名字区分。

```json
"outbound": {
  "weather": { "url": "https://api.example.com/v1/", "methods": ["GET"] }
}
```

```js
await clawbench.outbound('weather', { path: 'now', query: { city: 'beijing' } })
```

代码里只能出现**服务名**，不能出现完整地址。这样做的原因不是限制你，是**地址一旦
由代码决定，谁都不知道一个应用会往哪里发数据**。

同一个应用可以声明多条，随便几条。

### 规矩 5：凭证写在代码里就是公开的

页面里的 JS，任何人打开浏览器就能看到。所以：

| 凭证是谁的 | 能不能放页面 |
|---|---|
| 每个用户自己的 key（用户自己填） | 可以 |
| 你的一份 key，给所有用这个应用的人 | **不可以**，会被别人拿去刷 |

后一种情况必须放到自己的后端里。

---

## 四、能力：清单里没写的一律不能用

清单里的 `capabilities` 是**白名单**，不是黑名单——平台以后加了新能力，老应用自动拿不到。

| 能力 | 用途 | 不要进程 |
|---|---|---|
| `app.self` | 我是谁：当前用户、项目 | 可以 |
| `file.read` / `file.list` | 读、列项目里的文件 | 可以 |
| `file.write` | 写项目里的文件（父目录必须已存在） | 可以 |
| `file.upload` | 传一张图，拿到路径 | 可以（走 `/_upload`） |
| `ai.ask` | 问 AI 一句话（不建会话、不写历史） | 可以 |
| `notify.write` | 写一条通知 | 可以 |
| `chat.inject` | 把文字放进聊天输入框（不发送） | 可以 |
| `card.read` | 读一张卡片背后的数据 | 可以 |
| `net.fetch` | 按清单声明的地址访问外部服务 | 可以 |
| `task.write` | 注册定时任务（只能跑脚本） | 可以（没有私有目录会被拒） |
| `share.link` | 给自己的文件生成免登录链接 | **要**（没有私有目录） |
| `script.run` | 在自己的目录里跑一小段命令 | **要** |

**只声明用得到的。** 多声明不会让它更好用，只会让审查的人多看一眼。

---

## 五、写一个应用的步骤

### 1. 复制脚手架

```bash
cd hosted-apps-dev
cp -r scaffold ~/.clawbench/apps/my-app
```

（`~/.clawbench` 是默认数据目录，不确定就看「设置 → 配置手册」。）

### 2. 改清单 `manifest.json`

- `id` 必须和目录名**完全一样**，只能小写字母、数字、连字符；
- 填 `name` 和 `description`——它们在左栏和应用中心里显示；
- `capabilities` 只写要用到的。

**清单校验是严格的**：写错一个字段名会直接报错，不会被静默忽略。这是有意的——
拼错了却不报错，你会以为生效了。

### 3. 写页面

入口是 `index.html`。必须引一行：

```html
<script src="/clawbench-app-client.js"></script>
```

这是平台下发的客户端脚本，所有 `clawbench.*` 调用都要在它之后。

### 4. 要在清单里加的那几个字段

| 字段 | 什么时候用 |
|---|---|
| `icon` | 想在左栏显示自己的图标（`svg/png/jpg/webp/gif`，≤64KB） |
| `outbound` | 要调外部服务（见规矩 4） |
| `cards` | 要在聊天里显示卡片（见第七节） |
| `toolRenderers` | 要给自己 MCP 工具的聊天渲染换个样子（见第七节） |
| `hidden` | 不进左栏（卡片专用应用用） |
| `command` / `workingDir` / `env` / `healthPath` | 要一个自己的进程 |

### 5. 装上

放进 `{数据目录}/apps/` 之后，在「设置 → 功能编排 → 应用中心」里点刷新。

出问题看应用中心里那条应用的「坏在哪」——原因会写在那里，不是一句红字。

---

## 六、调平台能力的写法

```js
// 问 AI
const { text } = await clawbench.invoke('ai.ask', { prompt: '...' })

// 流式问 AI（逐字显示）
await clawbench.invokeStream('ai.ask', { prompt: '...' }, (delta) => {
  out.textContent += delta
})

// 读项目里的文件
const { content, truncated } = await clawbench.invoke('file.read', { path: 'README.md' })

// 发通知
await clawbench.invoke('notify.write', { title: '好了', body: '处理完了' })

// 放进聊天输入框（不发送）
await clawbench.invoke('chat.inject', { text: '待办 #12' })
```

**路径怎么写**：`request` 的路径是**相对这个应用自己的**，别写成一整条平台地址。

```js
await clawbench.request('GET', 'api/todos')       // ✓ 拼成 /api/apps/<id>/api/todos
await clawbench.request('GET', '/api/todos')      // ✓ 也对，前导斜杠会被吃掉
await clawbench.request('GET', '/api/chat')       // ✗ 那是平台自己的接口，不是你的
```

**错误处理**：失败时抛出的 `err.message` 是平台整理过的，可以直接给用户看。
不要自己拼一句「操作失败」——用户需要知道是哪一步、哪个文件。

---

## 七、卡片（只有需要时才看）

卡片是嵌在聊天回复里的一块界面。它和应用是同一套规则：同样的清单声明、同样的权限。

要点：

- 卡片模块是一个 `.js` 文件，导出 `mount(el, ctx)`，返回清理函数；
- 它和聊天**同页运行**，所以**第三节那几条规矩同样适用**（样式别外泄、别挂 window）；
- 卡片是**总是展开**的（内容才是重点，连收起状态都没有）：渲染时就挂载模块，没有折叠按钮。
  所以别在模块顶层做重活，也别把状态记在模块顶层（换语言 / 换主题 / 数据变了都会重挂）；
- 卡片模块的 `mount(el, ctx)` 收到一个 `ctx`，里面有两套东西：
  - `ctx.capabilities.*` —— 调平台能力（和页面里的 `clawbench.*` 是一回事，只是换了包装）；
  - `ctx.host.*` —— **页面里没有这一套**（只有聊天里的模块才有）：`readCard()` 按 id 取数据、`open()` 请求跳转、
    `onTheme()` 订阅主题。页面里用的是 `window.clawbench`；
- **你自带的 MCP 工具也用同一套模块画正文**：清单里写一段 `toolRenderers`
  （`server` / `tools` / `entry` / `presentation`），**`server` 只能是你自己 `mcp[]`
  里的名字**；
- 同一种内容有两种呈现方式，写在清单里：`expand` 是一行胶囊、点开在抽屉里看正文，
  `inline` 直接跟在消息里。**工具的缺省是 `expand`，卡片的缺省是 `inline`**。
  **工具调用**由平台画外壳（图标、名字、摘要、状态、耗时），模块只画正文；
  **卡片**是另一回事——**整张卡由模块自己画**（边框、标题行、正文），平台只给挂载点。
  `inline` 总是摊开、没有收起状态；
- 渲染模块用的是同一套 `capabilities` / `host`，**没有新能力可声明**。

细节见 [`docs/cards.md`](docs/cards.md)，工具渲染见 [`docs/tool-renderers.md`](docs/tool-renderers.md)。

---

## 八、最容易踩的六个坑

**1. 换了图片/脚本，页面还是旧的。**
平台的页面是按文件发的，浏览器会缓存。开发时在设置里打开「调试日志捕获」，或者换个
文件名。

**2. `clawbench` 未定义。**
要么没引 `/clawbench-app-client.js`，要么引了但在它之前就调用了。脚本标签要放在你的
`app.js` 前面。

**3. 能力调了返回 403。**
清单里没声明。注意是**清单**，不是代码——代码里写了 `invoke('notify.write')` 但清单里
没有 `notify.write`，一样会被拒。

**4. 保存了数据，刷新就没了。**
你可能写在了内存里。没有进程的应用只能用 `localStorage` / `IndexedDB`；要跨设备可见
就必须有后端和自己的目录。

**5. 页面上写的东西在左栏看不到。**
检查 `hidden` 是不是写了 `true`，以及它有没有同时声明 `cards`（`hidden` 而不声明
`cards` 的应用是不可达的，这会被判成清单错误）。

**6. 切走再切回，页面像刚打开一样。**
这个毛病已经修了（2026-12-17）：平台现在把页面留在原地，切回来还是原来那一份。
但**应用被停掉之后重新打开**仍然是全新的一份（后台闲置回收、手动停止），所以
要跨"重启"留存的数据还是得存到后端或 `localStorage`，别只放在页面变量里。

---

## 九、用 AI 写应用时，这样交代

把下面这段连着需求一起给它：

> 你在写一个 ClawBench 应用。规矩：
> 1. 只能经 `window.clawbench` 调平台，不要直接 `fetch`；
> 2. 样式只能作用于自己的一层根元素，不要碰 body/html/:root；
> 3. 不要往 window 上挂全局变量；
> 4. 外部地址只能写在清单的 `outbound` 里，代码里只出现服务名；
> 5. 清单里没声明的能力调了会被拒；
> 6. 目录里必须有 `manifest.json` 和 `index.html`，`id` 等于目录名。

---

## 十、这份文档怎么维护

- 平台能力表变了 → 改第四节，并同步出厂技能 `internal/skill/shipped/hosted-app-authoring/SKILL.md` 的「能力」一节（两边都有测试钉住）；
- 清单字段变了 → 改第五节那张表，同步该技能的「清单」一节；
- 页面接口 / 后端约定变了 → 同步该技能对应章节；
- 出现新的坑 → 加进第八节，不要只加在 FAQ 里。

**本文里的每一条规矩，都应当在平台侧有对应的实现。** 如果某条规矩只在本文出现，
说明它还没被真正落实，要小心。
