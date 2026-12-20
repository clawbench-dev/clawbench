# 给聊天加一张卡片

卡片是应用的一种用法：模型在回答里写一个 **`cb-card` 围栏块**，平台把它变成一条卡片，卡片长什么样由你写的一个 JS 模块决定。

卡片可以由纯前端应用声明，也可以由带后台应用声明。带后台的卡片通过 `readPath` 读自己的后端；纯前端的卡片通过 `dataSource` 走平台代读。

它和普通应用页面的区别只有一个：**卡片和聊天在同一个页面里跑**，不是 iframe。所以主题、字号、语言直接继承，卡片里的文字能被搜索、复制、朗读。

代价也要先说清楚：你的模块能读页面、能调接口。**只装你自己写的卡片。**

## 一、清单

在应用目录的 `manifest.json` 里加一个 `cards` 段。**它是一个列表，一个应用可以声明多张卡片**：

```json
{
  "id": "my-app",
  "name": "我的应用",
  "hidden": true,
  "cards": [
    {
      "tag": "my-card",
      "title": "我的卡片",
      "fallback": "已创建 {{title}}",
      "attributes": [{ "name": "title", "required": true, "type": "string" }],
      "entry": "card.js",
      "prompt": "当用户需要时，在回答里输出：\n```cb-card\n{\"card\":\"my-card\",\"data\":{\"title\":\"{{title}}\"}}\n```",
      "promptScope": "always"
    },
    {
      "tag": "my-digest",
      "title": "我的汇总",
      "fallback": "汇总",
      "entry": "digest.js",
      "prompt": "生成汇总时输出：\n```cb-card\n{\"card\":\"my-digest\",\"data\":{}}\n```",
      "promptScope": "always"
    }
  ]
}
```

模型在聊天里写的就是 `prompt` 里那段：一个语言为 `cb-card` 的围栏块，内容恰好是一个 JSON 对象。`prompt` 本身是普通 JSON 字符串，所以里面的换行要写成 `\n`。

- **每张卡片的 `tag` 必须唯一**（同一份清单内）。重名是安装期错误：卡片名是全局命名空间，
  重名会让其中一张永远不出现。
- 每张卡片可以有自己的 `entry`，也可以是同一个文件按 `tag` 分支渲染。
- 报错会指到第几张（`cards[1] (my-digest): ...`），多卡片时不用挨个试。

> 卡片清单只能用 `"cards": [...]` 声明。旧的单张写法 `"card": {...}` 已删除——
> 清单解析不认未知字段，带上它直接装不上。之前用旧写法装的应用会在下次启动时
> 由平台改写成 `cards` 数组（`internal/bootmigrate`），不用手动改。

- `tag`：卡片名。模型把它写进围栏块 JSON 的 `card` 字段（`{"card":"todo",...}`）。
- `attributes`：`data` 允许带的字段。多写、漏写、类型不对，这个块不会变成卡片。
  **`data` 是 JSON 值**：声明成 `number` 的字段就写数字（`{"id":3}`），不再像以前
  那样全靠字符串。类型只有 `string` 与 `number`（JSON 整数，不带小数、不能写成字符串）。
  `number` 不再默认要求正数——**编号和计数是同一种整数，差别只在范围**：要限制范围就给这条属性
  加 `min` / `max`（可选、含端点、只对 `number` 有效）：编号写 `"min": 1`，计数写 `"min": 0`。
  什么边界都不写就是任意整数。
- `fallback`：模块加载失败时显示的纯文本，`{{id}}` 会被 `data` 里的值替换。
- `entry`：模块文件，默认 `card.js`。
- `presentation`：这张卡片怎么出现在消息流里。`inline`（缺省，整张卡直接跟在消息里）或 `expand`（一行胶囊，点开在抽屉里看正文），见下面「换一种存在方式：胶囊」。
- `icon`：卡片头部图标，目前支持 `"clock"`；不写就用通用卡片图标。
- `prompt` / `promptScope`：提示词片段，以及它出现在哪里。**平台不再按命令自动注入**
  （`/cb-todo` 这类内置命令已经删了）；`command:<名字>` 现在只是应用自己的 MCP 用来
  匹配清单的标记，`always` 也没有自动注入。字段暂时保留，校验仍要求填写。
- `dataSource`：非空表示卡片只带 id，数据由平台按 id 取；必须同时声明 `card.read`。目前内置的读取只有任务（`"task"`）；其他数据请写进 `data`（即 `attributes` 声明的字段），或用应用已声明的能力自己取。只给纯前端应用用。
- `readPath`：带后台应用用。相对路径模板，例如 `"/api/todos/{{id}}"`；模块的 `readCard()` 会经平台代理请求应用自己的后端。不能和 `dataSource` 同时写。
- `idField`：`data` 里表示记录 id 的字段，默认 `id`。
- `demo`：应用详情页的预览样例。`attributes` 是样例卡片携带的数据（**也是 JSON 值**：`{ "id": 1 }` 里的 `1` 是数字，不是字符串），`data` 是 `readCard()` 在预览里返回的记录。**带 `readPath` / `dataSource` 的卡片建议写 `data`**，否则预览拿不到记录，只能显示模块自己的失败态。写了 `demo` 就必须包含所有 `required` 字段，且字段名不能多写（安装时会报错）。
- `hidden`：卡片专用应用写 `true`，不进左栏，但在应用管理面板里还能看到。

```json
"cards": [
  {
    "tag": "todo",
    "title": "待办",
    "fallback": "待办 #{{id}}",
    "attributes": [{ "name": "id", "required": true, "type": "number", "min": 1 }],
    "readPath": "/api/todos/{{id}}",
    "demo": {
      "attributes": { "id": 1 },
      "data": { "id": 1, "title": "整理本周发布清单", "done": false }
    },
    "prompt": "创建待办后输出：\n```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n```",
    "promptScope": "command:cb-todo"
  }
]
```

## 卡片块长什么样

模型写的是一个带语言的围栏代码块，内容恰好是一个 JSON 对象：

````markdown
```cb-card
{"card":"todo","data":{"id":3}}
```
````

| 字段 | 必填 | 是什么 |
|---|---|---|
| `card` | 是 | 清单里声明的 `tag`。不认识的卡片名不会变成卡片，围栏原文留在回答里 |
| `data` | 否（缺省 `{}`） | 卡片数据，按 `attributes` 逐项校验：必填、类型、没声明的键都拒绝 |

**围栏的几个死规矩**（写提示词、写文档时照着来）：

- 围栏必须**独占行首**：反引号前面最多 3 个空格（或一个列表项标记 `- ` / `1. `）。
- **引用块里的不算**（行首是 `>`）、**缩进 4 个空格以上的不算**（那是缩进代码块）、
  **另一种围栏里面的围栏也不算**。
- 语言名大小写不敏感（`cb-card` / `CB-Card` 都认），后面可以跟别的词（`cb-card x`）；
  反引号围栏的 info string 里不能再有反引号。
- 内容必须原样解析成一个 JSON 对象：前后多出文字、是数组、是标量——都不算卡片。
- 没关闭的围栏一直算到文末。
- 校验不过（卡片名没声明、`data` 多字段 / 少字段 / 类型不对 / 数字出界）：**不变成卡片**，围栏原样留在
  回答里给读者看——平台不会悄悄吞掉模型写的内容。卡在哪一项会在服务端日志里打一条
  `card block rejected`（带 `tag` 与 `reason`），排查先看它。

> 上一版用的是自造标签写法（`&lt;todo id="3" /&gt;`）。**它已经不再被识别**：写在回答里
> 就只是一段文字，平台不会把它变成卡片。老消息里的旧写法也一样，不做任何兼容。

## 换一种存在方式：胶囊

卡片缺省是 `inline`：整张卡直接跟在消息里。也可以让它缩成一行胶囊，写法是清单里加一句：

```json
"presentation": "expand"
```

| 呈现方式 | 消息流里看到什么 | 卡在哪 |
|---|---|---|
| `inline`（卡片缺省） | 整张卡直接跟在消息里 | 平台只给一个挂载点，**边框、底色、标题行、正文都由你的模块自己画** |
| `expand` | 一行胶囊：图标 + 名字 + 摘要 | 点开后在抽屉里看；抽屉头（名字 / 摘要）是平台画的 |

**整张卡以你的模块为准**：平台不套自己的标题条、也不套边框（套了就是同一张卡画两遍）。模块加载失败或没导出 `mount` 时，那里显示清单 `fallback` 的渲染结果。

**同一个模块换个 `presentation`，代码一个字都不用改**，只是它从消息流里挪进抽屉里。

工具的缺省正好相反：工具调用本来就是胶囊，要它内联才写 `inline`。见 [给 MCP 工具自定义渲染](tool-renderers.md)。

## 二、模块

`card.js` 导出一个 `mount`：

```js
export function mount(el, ctx) {
  el.textContent = '加载中…'

  const title = document.createElement('strong')
  title.textContent = ctx.data.title
  el.appendChild(title)

  return () => {
    el.textContent = ''
  }
}
```

返回的函数会在切换语言、组件卸载（`expand` 的卡片是抽屉关掉）时被调用。

## 三、宿主给什么

| 字段 | 说明 |
|---|---|
| `ctx.app` | 声明这张卡片的应用 id |
| `ctx.kind` | `hosted`（带后台）或 `frontend`（纯前端） |
| `ctx.data` | 卡片数据，就是模型写在 `data` 里的那个对象，比如 `{ id: 42 }`（JSON 值，数字就是数字） |
| `ctx.card` | `{ action, title, brief, details }` |
| `ctx.theme` | `light` 或 `dark` |
| `ctx.locale` | 当前语言 |
| `ctx.uiScale` | 界面缩放倍数 |
| `ctx.capabilities` | 和页面、后端同一套能力名：`readFile` / `listFiles` / `ask` / `notify` / `readRecord` / `self` / `outbound`。只对清单里声明过的生效，没声明的调用会直接报错 |
| `ctx.host.readCard()` | 按 id 取卡片数据；带后台走 `readPath`，纯前端走 `dataSource` |
| `ctx.host.request(method, path, body)` | 带后台应用：请求自己的后端（经平台代理） |
| `ctx.host.invoke(capability, payload)` | 纯前端应用：调平台能力 |
| `ctx.host.open({ tab, id })` / `ctx.host.open({ app })` | 打开任务页 / 打开这个应用自己的页面 |
| `ctx.host.act(verb, payload)` | 记录一次用户动作（目前是 `dismiss`） |
| `ctx.host.dataChanged()` | 告诉平台"我改了应用的数据"，让左栏应用页等其它视图重新取数 |
| `ctx.host.onDataChange(fn)` | 订阅"数据可能变了"（AI 完成一轮、左栏页面改过），在回调里重取 |
| `ctx.host.onVisible(fn)` | 滚出/滚回屏幕时通知 |
| `ctx.host.onTheme(fn)` | 主题变化时通知 |

**新代码用 `ctx.capabilities`。** 它是同一份能力表的卡片侧封装，名字和清单、
页面、后端一一对应；`ctx.host` 是更早期的底层桥，保留给已有模块。

```js
export async function mount(el, ctx) {
  // 需要清单里有 file.read
  const file = await ctx.capabilities.readFile('TODO.md')
  el.textContent = file.content.slice(0, 200)
}
```

主题和字号可以直接用主站的 CSS 变量（`var(--text-primary)`、`var(--border-color)` 等），不必自己再传一套。

## 四、失败怎么办

- 模块加载失败、没有导出 `mount`、挂载时抛错：宿主显示 `fallback` 文字。
- 取数失败：你自己决定显示什么；`readCard()` 抛出的错误带 `status`，404 通常表示记录已删除。
- 异步里抛的错宿主兜不住，自己 `try/catch`。

## 五、数据怎么来

- 卡片自带全部数据：把字段写进 `attributes`（也就是模型在 `data` 里写的那些字段），直接读 `ctx.data`，不需要 `dataSource`。这是最常用的方式。`ctx.data` 就是 `data` 那个 JSON 对象：声明成 `number` 的字段拿到的是数字。
- 纯前端卡片只带 id：声明 `dataSource`，用 `ctx.capabilities.readRecord()`（或 `ctx.host.readCard()`）取。目前内置的读取只有任务（`"task"`），平台按当前项目校验，拿不到别的项目的数据。
- 带后台卡片只带 id：声明 `readPath`，`readCard()` 会经平台代理请求你的后端。代理要求应用正在运行；应用没启动时返回 409。

## 六、详情页预览

应用中心 → 详情页会把每张卡片用 `demo` 渲染一遍，用户不用进聊天就能看到卡片长什么样。

- 预览用 `demo.attributes` 作为 `ctx.data`（原样使用，不再按 `type` 转换：`demo` 里就是 JSON 值），`demo.data` 作为 `readCard()` 的返回值。
- 预览里的卡片是**只读**的：模块能正常渲染，但按钮点不动，也不会请求应用后端。它是样例，不是第二份聊天。
- 没写 `demo` 时，平台会按属性名/类型猜一组样例（`id` → 1、`total` → 8、日期 → 2026-01-01），并提示"应用没有提供预览数据"。靠 `readPath` 取数的卡片最好还是写 `demo.data`，猜出来的属性没法变成一条真实记录。

## 七、带后台的卡片最小骨架

清单里写了 `command`（就是带后台），卡片只带 id，后端提供一条按 id 取数的接口：

```json
{
  "id": "todo-app",
  "name": "待办",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "cards": [
    {
      "tag": "todo",
      "title": "待办",
      "fallback": "待办 #{{id}}",
      "attributes": [{ "name": "id", "required": true, "type": "number" }],
      "readPath": "/api/todos/{{id}}",
      "prompt": "创建待办后输出：\n```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n```",
      "promptScope": "command:cb-todo"
    }
  ]
}
```

> `promptScope` 里的 `command:cb-todo` 只是给这个应用的 MCP 做匹配用，不是平台在
> 敲命令时注入（那条命令已经删了）。

`card.js` 里用 `readCard()` 取数据，用 `request()` 改数据，改完调 `dataChanged()`：

```js
export async function mount(el, ctx) {
  const todo = await ctx.host.readCard()
  el.textContent = todo.title

  const done = document.createElement('button')
  done.textContent = '完成'
  done.onclick = async () => {
    await ctx.host.request('POST', `/api/todos/${todo.id}/complete`)
    ctx.host.dataChanged()   // 左栏页面、其它卡片会重新取数
  }
  el.appendChild(done)
}
```

## 八、调试

把应用目录放进 `{数据目录}/apps/`，刷新页面。改了 `card.js` 后前端会用新的修改时间重新加载；清单改了会在应用清单刷新时生效。

卡片总是摊开的（没有收起状态），模块加载后直接显示内容。看不到卡片时先确认：

1. 模型有没有真的输出一个 `cb-card` 块（而且围栏独占行首、没被引用块或缩进代码块包住）；
2. 块里的 `card` 和清单里的 `tag` 是否一致；
3. `/api/apps/_renderers` 里有没有你的卡片（`binding` 是 `card:<tag>`，带 `presentation`）；
4. 浏览器控制台里模块有没有加载失败。
