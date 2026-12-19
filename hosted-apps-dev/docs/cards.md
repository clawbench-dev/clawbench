# 给聊天加一张卡片

卡片是应用的一种用法：模型在回答里写一个标签，平台把它变成一条卡片，卡片长什么样由你写的一个 JS 模块决定。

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
      "prompt": "当用户需要时，在回答里输出：<my-card title=\"标题\" />",
      "promptScope": "always"
    },
    {
      "tag": "my-digest",
      "title": "我的汇总",
      "fallback": "汇总",
      "entry": "digest.js",
      "prompt": "生成汇总时输出：<my-digest />",
      "promptScope": "always"
    }
  ]
}
```

- **每张卡片的 `tag` 必须唯一**（同一份清单内）。重名是安装期错误：模型侧标签是全局命名空间，
  重名会让其中一张永远不出现。
- 每张卡片可以有自己的 `entry`，也可以是同一个文件按 `tag` 分支渲染。
- 报错会指到第几张（`cards[1] (my-digest): ...`），多卡片时不用挨个试。

> 卡片清单只能用 `"cards": [...]` 声明。旧的单张写法 `"card": {...}` 已删除——
> 清单解析不认未知字段，带上它直接装不上。之前用旧写法装的应用会在下次启动时
> 由平台改写成 `cards` 数组（`internal/bootmigrate`），不用手动改。

- `tag`：模型要写的标签名。
- `attributes`：标签允许带的属性。多写、漏写、类型不对，标签不会变成卡片。
- `fallback`：模块加载失败时显示的纯文本，`{{id}}` 会被属性值替换。
- `entry`：模块文件，默认 `card.js`。
- `icon`：卡片头部图标，目前支持 `"clock"`；不写就用通用卡片图标。
- `prompt` / `promptScope`：提示词片段，以及它出现在哪里。**平台不再按命令自动注入**
  （`/cb-todo` 这类内置命令已经删了）；`command:<名字>` 现在只是应用自己的 MCP 用来
  匹配清单的标记，`always` 也没有自动注入。字段暂时保留，校验仍要求填写。
- `dataSource`：非空表示卡片只带 id，数据由平台按 id 取；必须同时声明 `card.read`。目前内置的读取只有任务（`"task"`）；其他数据请写进 `attributes`，或用应用已声明的能力自己取。只给纯前端应用用。
- `readPath`：带后台应用用。相对路径模板，例如 `"/api/todos/{{id}}"`；模块的 `readCard()` 会经平台代理请求应用自己的后端。不能和 `dataSource` 同时写。
- `idField`：`details` 里表示记录 id 的字段，默认 `id`。
- `demo`：应用详情页的预览样例。`attributes` 是样例标签携带的属性，`data` 是 `readCard()` 在预览里返回的记录。**带 `readPath` / `dataSource` 的卡片建议写 `data`**，否则预览拿不到记录，只能显示模块自己的失败态。写了 `demo` 就必须包含所有 `required` 属性，且属性名不能多写（安装时会报错）。
- `hidden`：卡片专用应用写 `true`，不进左栏，但在应用管理面板里还能看到。

```json
"cards": [
  {
    "tag": "todo",
    "title": "待办",
    "fallback": "待办 #{{id}}",
    "attributes": [{ "name": "id", "required": true, "type": "number" }],
    "readPath": "/api/todos/{{id}}",
    "demo": {
      "attributes": { "id": "1" },
      "data": { "id": 1, "title": "整理本周发布清单", "done": false }
    },
    "prompt": "创建待办后输出：<todo id=\"编号\" />",
    "promptScope": "command:cb-todo"
  }
]
```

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

返回的函数会在卡片折叠、切换语言、组件卸载时被调用。

## 三、宿主给什么

| 字段 | 说明 |
|---|---|
| `ctx.app` | 声明这张卡片的应用 id |
| `ctx.kind` | `hosted`（带后台）或 `frontend`（纯前端） |
| `ctx.data` | 标签属性，比如 `{ id: 42 }` |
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

- 卡片自带全部数据：把字段写进 `attributes`，直接读 `ctx.data`，不需要 `dataSource`。这是最常用的方式。
- 纯前端卡片只带 id：声明 `dataSource`，用 `ctx.capabilities.readRecord()`（或 `ctx.host.readCard()`）取。目前内置的读取只有任务（`"task"`），平台按当前项目校验，拿不到别的项目的数据。
- 带后台卡片只带 id：声明 `readPath`，`readCard()` 会经平台代理请求你的后端。代理要求应用正在运行；应用没启动时返回 409。

## 六、详情页预览

应用中心 → 详情页会把每张卡片用 `demo` 渲染一遍，用户不用进聊天就能看到卡片长什么样。

- 预览用 `demo.attributes` 作为 `ctx.data`，`demo.data` 作为 `readCard()` 的返回值。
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
      "prompt": "创建待办后输出：<todo id=\"编号\" />",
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

卡片默认展开，模块加载后直接显示内容；用户仍可手动收起。看不到卡片时先确认：

1. 模型有没有真的输出标签；
2. 清单里的 `tag` 和标签名是否一致；
3. `/api/apps/_cards` 里有没有你的卡片；
4. 浏览器控制台里模块有没有加载失败。
