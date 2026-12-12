# 给智能体做一个开场页

会话里一条消息都没有时，聊天区中间那块叫**空状态**。默认长这样：智能体的头像、专长、后端和模型，加一句「说点什么」。

应用可以给自己带来的智能体换掉这块内容：一段 JS 模块，平台在空状态区域挂载它。可以放自己的说明、最近的数据、常用问题——凡是页面能画的都能画。

和聊天卡片是同一套机制：**模块和主界面在同一个页面里跑**，不是 iframe。主题、字号、语言直接继承。代价也一样：你的模块能读页面、能调接口，**只装你自己写的欢迎页**。

## 一、清单

在 `agents[]` 里给你那个智能体加一行 `welcome`：

```json
"agents": [
  {
    "id": "butler",
    "name": "待办管家",
    "description": "帮你记、查、完成待办",
    "prompt": "……",
    "welcome": "welcome.js"
  }
]
```

- 路径相对应用目录，必须落在目录内。
- **文件必须存在**，否则安装失败。平台不会因为文件丢了就悄悄退回默认卡——那样你会以为自己的页面生效了。
- 不写 `welcome` 的智能体继续用默认卡。
- 一个应用有多个智能体时，每个智能体各写各的；可以指向同一个文件，模块用 `ctx.agent.key` 区分。

## 二、模块

文件就是一个普通的 ES 模块，导出 `mount`：

```js
export function mount(root, ctx) {
  root.textContent = ''

  const h = document.createElement('h2')
  h.textContent = `你好，我是 ${ctx.agent.name}`
  root.appendChild(h)

  const btn = document.createElement('button')
  btn.textContent = '今天最该做什么？'
  btn.onclick = () => ctx.host.injectChat('今天最该做什么？')
  root.appendChild(btn)

  // 返回卸载函数：发第一条消息、切会话、切智能体时调用
  return function unmount() {
    root.textContent = ''
  }
}
```

`root` 是平台给的容器，只往它里面放节点。

## 三、宿主给什么

`ctx` 里：

| 字段 | 说明 |
|---|---|
| `app` | 应用 id |
| `kind` | `hosted`（有后端）或 `frontend`（只有页面） |
| `agent` | `{ id, key, name, description }`。`key` 是清单里的 `id`，`id` 是平台 id（`app.<应用>.<key>`） |
| `theme` | `dark` 或 `light` |
| `locale` | 当前语言，如 `zh-CN` |
| `uiScale` | 界面缩放倍数 |
| `capabilities` | 应用声明的平台能力，和卡片同一套（`readFile`、`ask`、`notify`、`outbound` 等）。**`injectChat` 不在这里**，见下 |
| `host.request(method, path, body?)` | 请求你自己的后端（只有 `hosted` 能用） |
| `host.invoke(capability, payload?)` | 调平台能力（只有 `frontend` 能用） |
| `host.injectChat(text, files?)` | **把文字（和可选附件路径）填进聊天输入框**。不会自动发送，用户可以改。**无条件可用，不需要在 `capabilities` 里声明** |
| `host.open({ app })` | 切到左栏的应用页面 |
| `host.onTheme(fn)` | 主题变化回调 |
| `host.onDataChange(fn)` | 应用的数据可能变了（AI 一轮结束、左栏页面改过东西），重新取数 |
| `host.dataChanged()` | 反过来告诉平台「我刚改了应用的数据」 |
| `host.isVisible()` / `host.onVisible(fn)` | 当前是否可见。空状态挂载时一定可见 |

没有 `readCard` / `act`：欢迎页背后没有一条卡片记录。调 `capabilities.readRecord()` 会得到一句 `a welcome page has no card record`，不会返回假数据。

`injectChat` 是宿主直接给的动作，和卡片的 `host.request` 一样不经过 `capabilities` 白名单；`capabilities` 里只放卡片能用的那七项。`chat.inject` 是**应用页面 / 后端**用的能力，跟欢迎页无关——样例清单里声明它是因为待办应用自己的页面在用。

## 四、布局与尺寸

平台给你的是一个**居中的内容区**：宽度最多 560dp，高度就是聊天区剩下的空间。

- 内容矮时自动居中，内容高时整块可以滚动——你不需要自己处理居中。
- 不要给根节点写固定宽度或 `height: 100vh`，会和外层打架。
- 用平台的 CSS 变量（`--text-primary`、`--text-secondary`、`--border-color`、`--bg-secondary`、`--accent-color`）跟着主题走；自己写死颜色在暗色下会瞎。
- 样式选择器限定在自己的根类名里，别写 `body` / `*` / 裸 `button`——同页渲染，会改到整个 ClawBench。

## 五、失败怎么办

| 情况 | 平台的做法 |
|---|---|
| 文件 404、import 失败 | 退回默认卡 |
| 模块没有 `mount` | 退回默认卡 |
| `mount` 抛错 | 清掉残留节点，退回默认卡 |
| 8 秒还没挂上 | 退回默认卡（文件仍会在后台加载完成并缓存，下次进入不再等 8 秒） |
| 挂上之后你自己异步失败 | 你自己画错误态，平台不管 |

所以模块里的异步请求（比如读后端列表）失败时，别把整块清空：标题和快捷问题通常还能用。

**不要自动聚焦**任何输入框：会抢走聊天输入框的焦点，用户会以为聊天框坏了。

## 六、多智能体

一个应用可以声明多个智能体，每个智能体有自己的欢迎页：

```json
"agents": [
  { "id": "butler",   "name": "待办管家", "welcome": "welcome-butler.js", "prompt": "……" },
  { "id": "reviewer", "name": "复盘助手", "welcome": "welcome-review.js", "prompt": "……" },
  { "id": "plain",    "name": "普通专家", "prompt": "……" }
]
```

- `butler` 和 `reviewer` 各画各的；`plain` 用默认卡。
- 两个智能体也可以共用一个文件，在 `mount` 里按 `ctx.agent.key` 分支。
- 平台按「应用 id + 智能体 key」精确匹配，不会把 A 的页面显示给 B。

## 七、调试

- 装好应用后新建一个该智能体的会话就能看到；发第一条消息后它会被卸载。
- 页面报错会冒到主界面的控制台（同页运行）。设置里打开「调试日志捕获」也能在 `client.log` 里看到。
- 改完 `welcome.js` 后重装应用（版本号变了地址就变），否则浏览器可能还在用旧模块。
- 完整例子：[`hosted-apps-dev/todo-app/welcome.js`](../../hosted-apps-dev/todo-app/welcome.js)。
