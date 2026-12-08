# 页面：用前端 SDK 调平台

应用页面跑在平台的沙箱 iframe 里。它**不能自己发请求**——在浏览器看来那是跨站，会报 `Failed to fetch`。所有请求都要交给平台界面代发，SDK 做的就是这件事。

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

## 3. 两个调用方式

### `invoke`：调平台能力

```js
await invoke('file.read', { path: 'README.md' })
await invoke('file.list', { path: 'src' })
await invoke('notify.write', { title: '完成', body: '导出好了' })
```

清单里没声明的能力会失败（403）。**纯前端应用只能用这个**。

`file.list` 列项目里的一层目录，返回 `{ path, parent, items, total, truncated }`；`items` 的形状和文件管理器一致（`name`、`type: 'dir' | 'file' | 'image'`、`size`、`modified` 等）。默认最多 500 条，`truncated: true` 表示后面还有。

### `request`：调应用自己的接口

只有带后台的应用需要：

```js
const data = await request('POST', 'api/summarize', { text: '...' })
```

路径相对于应用前缀：`api/summarize` 实际请求 `/api/apps/<你的应用 id>/api/summarize`。

平台对路径有约束：不能以 `/` 开头、不能有 `..`、不能有 `//`，**百分号编码写成的点段 / 斜杠 / 反斜杠（`%2e`、`%2f`、`%5c`）也一样拒绝**——浏览器地址解析会把它们还原成 `..`，只挡字面写法的检查挡不住。这是为了防止页面借平台的身份去打别的接口。请求体有大小上限（转发 1MB，平台能力接口 4MB），超时 60 秒。

## 4. 流式调用

`ai.ask` 支持边生成边显示。`onDelta` 每收到一段文本调用一次，Promise 最后给完整结果：

```js
const result = await invokeStream('ai.ask', { prompt: '写一段介绍' }, (delta) => {
  output.textContent += delta
})
console.log(result.text, result.truncated)
```

带后台应用的页面可以从自己的后端流式读（后端用 Go SDK 的 `AskStream` 把平台 SSE 转出来）：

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

iframe 不继承平台的 CSS，但平台会把当前环境推给页面：

```js
// 同步拿最近一次的值；还没收到时是 null
const ctx = window.clawbench.getContext()

// 订阅变化；注册时如果已经有值会立刻回调一次
const off = window.clawbench.onContext((ctx) => {
  document.documentElement.style.colorScheme = ctx.themeBase // 'dark' | 'light'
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

`share.link`、`script.run`、`file.write` 三项页面调不到（代发会直接 403），别拿
它们当示例——它们需要私有目录，只有带后台的应用能用。

## 7. 类型

包里自带 `index.d.ts`，`window.clawbench` 也有全局声明。用 TypeScript 不需要额外配置。

## 8. 样式

平台**不管**应用页面长什么样，也不会把自己的颜色、间距注入进来。这是有意的：应用可以有自己的品牌。

- 用你自己的 CSS。
- 深色模式：用上面的 `onContext` 跟随平台；首屏兜底用 `@media (prefers-color-scheme: dark)`。
- 不要指望引用平台的 CSS 变量——它们在沙箱里不可用。

## 9. 语音输入（可选）

页面里的输入框要接平台语音，引一行平台公开的脚本（它不在 SDK 里）：

```html
<script src="/clawbench-voice.js"></script>
```

它自动接管页面里所有 `input` / `textarea`；要排除某个框，加 `data-voice-ignore`。不引就没有语音，其他能力照常。

**不要自己存一份、也不要写成 `type="module"`**：
- 沙箱 iframe 加载自己目录里的脚本时**不带登录 cookie**，会被 `/api/apps/` 的鉴权挡成 401、再被浏览器拦掉；
- 模块脚本按跨站请求处理，没有 CORS 头也会加载失败。

平台这份脚本是公开资源，普通 `<script>` 直接引即可；它也没有 import/export。

## 10. 页面地址

| 应用类型 | 页面地址 |
|---|---|
| 只有页面 | `/api/apps/<id>/ui/`（平台读你的目录发出来） |
| 带后台 | `/api/apps/<id>/`（转发到你的服务） |

两种都由平台转发，浏览器不会直连应用端口。

## 下一步

- [打包与安装](package-and-install.md)
- [常见问题](faq.md)
