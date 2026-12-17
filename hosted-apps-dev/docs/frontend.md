# 页面：用前端 SDK 调平台

应用页面与主界面**同页运行**（不再有 iframe），所以页面里的请求就是同源请求，SDK 直接发出去。

但**仍然只应该经 SDK 调平台**，不要自己 `fetch('/api/...')`：

- 平台改一个接口的字段名，经 SDK 调的应用不受影响，裸 `fetch` 会静默失效（没报错、就是没数据）；
- 清单的能力白名单判在能力入口上，绕过它就等于没有白名单；
- 外部地址写在清单里、由平台按名字查，裸 `fetch` 外部地址绕过了那张表。

这条靠约定，平台不做机制拦截。

## 1. 装包

```bash
npm install @xulongzhe/clawbench-app-sdk
```

版本跟平台一致（平台 v0.150.0 → 包 `0.150.0`）。

> 如果装到的是 `0.0.0-stage`，说明正式版本还没发布。它是占位版本，代码可用；
> 正式版发布后升到与平台一致的版本即可。


## 2. 页面里怎么用

无论用不用打包器，**页面都必须先加载平台提供的客户端脚本**：

```html
<script src="/clawbench-app-client.js"></script>
```

### 方式一：直接写页面（不需要打包）

```html
<script src="/clawbench-app-client.js"></script>
<script>
  window.clawbench
    .invoke('ai.ask', { prompt: '用一句话介绍你自己' })
    .then((result) => console.log(result.text))
</script>
```

### 方式二：用打包器

```js
import { invoke } from '@xulongzhe/clawbench-app-sdk'

const result = await invoke('ai.ask', { prompt: '用一句话介绍你自己' })
```

打包器只负责把 `index.mjs` 打进去；`window.clawbench` 仍然来自上面那行 `<script>`。少了它，SDK 会直接告诉你「脚本没加载」。

## 3. 三个调用方式

### `invoke`：调平台能力

```js
await invoke('file.read', { path: 'README.md' })
await invoke('file.list', { path: 'src' })
await invoke('file.write', { path: 'TODO.md', content: '# 待办\n' })
await invoke('notify.write', { title: '完成', body: '导出好了' })
```

清单里没声明的能力会失败（403）。**带不带后台的页面都能用这个**——页面一律由平台发出，两种应用没有区别。

`file.list` 列项目里的一层目录，返回 `{ path, parent, items, total, truncated }`；`items` 的形状和文件管理器一致（`name`、`type: 'dir' | 'file' | 'image'`、`size`、`modified` 等）。默认最多 500 条，`truncated: true` 表示后面还有。

### `request`：调应用自己的接口

只有带后台的应用需要：

```js
const data = await request('POST', 'api/summarize', { text: '...' })
```

路径相对于应用前缀：`api/summarize` 实际请求 `/api/apps/<你的应用 id>/api/summarize`。

平台对路径有约束：不能以 `/` 开头、不能有 `..`、不能有 `//`，**百分号编码写成的点段 / 斜杠 / 反斜杠（`%2e`、`%2f`、`%5c`）也一样拒绝**——浏览器地址解析会把它们还原成 `..`，只挡字面写法的检查挡不住。这是为了防止页面借平台的身份去打别的接口。请求体有大小上限（转发 1MB，平台能力接口 4MB），超时 60 秒。

### `outbound`：调外部服务

地址写在清单里，代码里只出现**服务名**（清单怎么写见 [manifest](manifest.md) 的「外部服务」）：

```js
const r = await outbound('weather', { path: 'now', query: { city: 'beijing' } })
// r = { status, headers, body, truncated }
```

- 只有清单 `outbound` 里声明过的服务名能用，写别的名字会 403；
- 地址是清单里写的前缀，你只能在它后面追加片段，改不了主机；
- 响应体是**文本**，平台不解析——JSON 自己 `JSON.parse`；
- 超过 1MB 会截断，`truncated: true`；
- 清单里的服务声明了哪些请求头，`headers` 里才能带哪些。

需要清单同时声明 `net.fetch` 能力。

## 4. 流式调用

`ai.ask` 支持边生成边显示。`onDelta` 每收到一段文本调用一次，Promise 最后给完整结果：

```js
const result = await invokeStream('ai.ask', { prompt: '写一段介绍' }, (delta) => {
  output.textContent += delta
})
console.log(result.text, result.truncated)
```

带后台应用的页面可以从自己的后端流式读（后端带着令牌请求平台的 `_ask`，把
`text/event-stream` 原样转出来——不做逐帧解析，直接 `io.Copy` 给浏览器）：

```js
await requestStream('POST', 'api/ask/stream', { prompt }, (delta) => {
  output.textContent += delta
})
```

流式调用**没有固定总超时**（服务端有自己的预算），要取消就传 `AbortSignal`：

```js
const controller = new AbortController()
const promise = invokeStream('ai.ask', { prompt }, onDelta, { signal: controller.signal })
controller.abort() // 同时中止服务端的模型请求
```

流开始前被拒绝（prompt 为空、能力没声明）会走普通 HTTP 错误；没配模型、上游失败、超时都会用带 `status` 的错误收尾。

## 5. 宿主环境（主题 / 语言 / 缩放）

页面和主界面同一个文档，所以平台的 CSS 变量**能直接用**。平台也会把当前环境推给页面：

```js
// 同步拿最近一次的值；还没收到时是 null
const ctx = window.clawbench.getContext()

// 订阅变化；注册时如果已经有值会立刻回调一次
const off = window.clawbench.onContext((ctx) => {
  // 只改应用自己的根容器。document.documentElement 是主界面的根，改它等于
  // 改整个 ClawBench 的主题。
  const root = document.querySelector('.app')
  if (!root) return
  root.dataset.theme = ctx.themeBase // 'dark' | 'light'
  root.style.colorScheme = ctx.themeBase
  console.log(ctx.theme, ctx.themeValue, ctx.locale, ctx.uiScale)
})
```

- `theme`：解析后的主题 id（如 `gruvbox-dark`）；`themeBase`：`dark` / `light`；`themeValue`：用户原始设置，可能是 `auto`。
- 平台只在值变化时推，不会重复轰炸。
- 页面仍然应该用 `@media (prefers-color-scheme: dark)` 做首屏兜底：脚本加载前的那一瞬间还没有 `ctx`。

## 5.5 数据变了就刷新（不用轮询）

AI 改数据是"平台看不见"的：它可能直接打你应用的接口，也可能用命令行改文件。
所以平台给的信号是粗粒度的——**一轮对话结束，或者同一应用的其它视图改过数据**，
就通知你"可能变了"，你重新取一次自己的数据即可。

```js
const off = window.clawbench.onDataChange(() => {
  void load() // 只重取数据，别整页重绘，别清掉用户正在输入的内容
})
```

自己改了后端之后，也告诉平台一声，让同一应用的其它视图（左栏页面、聊天卡片）
跟着刷新：

```js
await window.clawbench.request('POST', 'api/todos', { title })
window.clawbench.dataChanged()
```

两条约定：

- **重取要便宜、可重复**：它会在每轮对话后跑一次，所以别在回调里做全量渲染或弹提示。
- **不要用轮询替代它**：轮询在闲置时也一直在打接口，而这条信号只在真有动作时来。

## 6. 错误处理

失败会抛 `Error`，带两个额外字段：

```js
try {
  await invoke('file.read', { path: 'README.md' })
} catch (err) {
  console.log(err.status) // 403：清单里没声明这项能力
  console.log(err.body)   // 平台返回的响应体
}
```

`share.link`、`script.run` 两项页面调不到（会被 403），别拿
它们当示例——它们需要私有目录，只有带后台的应用能用。

## 7. 类型

包里自带 `index.d.ts`，`window.clawbench` 也有全局声明。用 TypeScript 不需要额外配置。

## 8. 样式

平台**不管**应用页面长什么样，也不会把自己的颜色、间距注入进来。这是有意的：应用可以有自己的品牌。

- 用你自己的 CSS。
- 深色模式：用上面的 `onContext` 跟随平台；首屏兜底用 `@media (prefers-color-scheme: dark)`。
- 平台的 CSS 变量可以用（同页之后它们就在你的作用域里），但**别依赖它做布局**：主题一换就可能变。
- **别写会外泄的全局样式**（`body`、`html`、`:root`、`*`）。你和主界面在同一个页面里，一条
  `body { display: none }` 会让整个 ClawBench 白屏。样式都挂在你自己的根元素下面，或者用
  `<style scoped>`。
- **平台会兜底，但别依赖它**：注入样式时平台会自动加作用域（`body {}` 会变成只作用于
  应用容器，`:root` 的变量也落在容器上）。这一层是给手滑的人留的，不是让你放心写全局——
  兜底改变不了"你在改别人的页面"这个事实。

## 9. 语音输入（可选）

页面里的输入框要接平台语音，引一行平台公开的脚本（它不在 SDK 里）：

```html
<script src="/clawbench-voice.js"></script>
```

它自动接管页面里所有 `input` / `textarea`；要排除某个框，加 `data-voice-ignore`。不引就没有语音，其他能力照常。

平台这份脚本是公开资源，引一行就行；它没有 import/export，所以用普通 `<script>`，
不要写成 `type="module"`。

## 10. 页面地址

**所有应用的页面都是 `/api/apps/<id>/ui/`**，由平台从应用目录发出来——有没有后端都一样。

带后台的应用，它的进程只提供接口（`/api/apps/<id>/api/...`），不负责发页面。

两种都由平台转发，浏览器不会直连应用端口。

## 11. 页面会被反复挂载

**切走再切回来不会重新加载**：平台把页面留在原地（面板只是被藏起来），你输入到一半的内容、滚动位置、内存里的状态都还在。切到别的应用再切回来也一样。

页面只在这些时候重新加载：应用被停掉了（后台闲置回收、手动停止）、页面挂载失败后点了重试、平台升级后刷新界面。

所以：

- 要跨"应用重启"留存的数据仍然要存到后端（带后台）或 `localStorage` / `IndexedDB`，别只放在页面变量里；
- 初始化逻辑要能重复执行。平台会把脚本包进函数作用域，所以顶层的 `const` 不会冲突；但你自己往 `window` 上挂的东西会累积，**别往 `window` 上挂**（见 AGENTS.md 规矩 3）；
- 你的 `document.getElementById` / `document.querySelector` 只会在**你自己的页面里**找，别的应用和主界面的元素不会被找到；`document.addEventListener` 也只接你自己页面里的事件。所以用常见的 id（`#list`、`#title`）不会撞到别人，但**别指望查到主界面的元素**。

**为什么现在能留在后台**：平台给每个应用页面一份自己的 `window` / `document` 替身，所以几个应用的页面同时活着也不会互相覆盖。这一层只挡"应用之间互相撞"，不挡应用读主界面——隔离的前提仍然是"应用都是自己人写"（见 `docs/spec/features/hosted-apps.md` 的「渲染方式」一节）。

## 12. 页面能做的其他事

这几件事不在 `invoke` / `request` 的常规调用里，但页面常要用到。

### 列目录 `list(path)`

```js
const dir = await list('src')   // 需要清单声明 file.list
// { path, parent, items, total, truncated }
```

等价于 `invoke('file.list', { path })`，只是少写一层。

### 写文件 `writeFile(path, content)`

```js
await writeFile('TODO.md', '# 待办\n')   // 需要清单声明 file.write
```

等价于 `invoke('file.write', { path, content })`。路径相对项目根，父目录必须已经存在；
不能越出项目，也不能穿过符号链接。写入是原子的（同目录临时文件再改名）。

### 上传图片 `upload(file)`

```js
const { path } = await upload(fileInput.files[0])   // 需要 file.upload
```

返回平台分配的路径（`.clawbench/uploads/<哈希>.png`）。单张 2MB，只收 PNG / JPEG /
GIF / WebP（按内容判断，不看扩展名）。**这个路径只用在 `injectChat` 的 files 里**。

### 放进聊天框 `injectChat(text, files)`

```js
await injectChat('这段字放进输入框', [uploadedPath])   // 需要 chat.inject
```

只放进去、**不发送**——发送是用户按回车。

### 拖进聊天区 `dragItem(event, item)`

```js
row.addEventListener('dragstart', (e) => {
  dragItem(e, { title: '一条待办', subtitle: '待办 · 未完成', text: '待办 #12', images: [uploadedPath] })
})
```

元素要写 `draggable="true"`。文字和图片是**同一条附件**，落到聊天区是一张卡片，不是
"一张图 + 一段字"两条。`images` 只能用 `upload()` 返回的路径。不需要清单声明能力。

### 用平台查看器打开文件 `openFile(path)`

```js
openFile('docs/方案.docx')            // 相对项目根
openFile('/Users/me/Downloads/a.pdf') // 项目外的绝对路径也可以
```

和用户在文件管理器里双击一个文件完全一致：平台查看器认的格式都能看——文本、
Markdown、图片、PDF、Office（docx / xlsx / pptx）、drawio、excalidraw、音视频。
**不用自己实现预览**，也不用先 `file.read`。路径是目录时会跳到文件管理器。

应用拿不到文件内容，这是「让用户看」而不是「给应用读」——要内容用
`invoke('file.read', { path })`。查看器里点返回会回到你的应用页签。
不需要清单声明能力。

## 下一步

- [打包与安装](package-and-install.md)
- [常见问题](faq.md)
