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
await invoke('notify.write', { title: '完成', body: '导出好了' })
```

清单里没声明的能力会失败（403）。**纯前端应用只能用这个**。

### `request`：调应用自己的接口

只有带后台的应用需要：

```js
const data = await request('POST', 'api/summarize', { text: '...' })
```

路径相对于应用前缀：`api/summarize` 实际请求 `/api/apps/<你的应用 id>/api/summarize`。

平台对路径有约束：不能以 `/` 开头、不能有 `..`、不能有 `//`，**百分号编码写成的点段 / 斜杠 / 反斜杠（`%2e`、`%2f`、`%5c`）也一样拒绝**——浏览器地址解析会把它们还原成 `..`，只挡字面写法的检查挡不住。这是为了防止页面借平台的身份去打别的接口。请求体有大小上限（转发 1MB，平台能力接口 4MB），超时 60 秒。

## 4. 错误处理

失败会抛 `Error`，带两个额外字段：

```js
try {
  await invoke('share.link', { path: 'a.txt' })
} catch (err) {
  console.log(err.status) // 403
  console.log(err.body)   // 平台返回的响应体
}
```

## 5. 类型

包里自带 `index.d.ts`，`window.clawbench` 也有全局声明。用 TypeScript 不需要额外配置。

## 6. 样式

平台**不管**应用页面长什么样，也不会把自己的颜色、间距注入进来。这是有意的：应用可以有自己的品牌。

- 用你自己的 CSS。
- 深色模式自己处理：`@media (prefers-color-scheme: dark)`。
- 不要指望引用平台的 CSS 变量——它们在沙箱里不可用。

## 7. 语音输入（可选）

页面里的输入框要接平台语音，需要额外引一行脚本（它不在 SDK 里，是一个独立的小文件）：

```html
<script type="module" src="./clawbench-voice.js"></script>
```

它自动接管页面里所有 `input` / `textarea`；要排除某个框，加 `data-voice-ignore`。不引就没有语音，其他能力照常。

这个文件的用法见示例 [`examples/demo-app-lite`](../../examples/demo-app-lite)。

## 8. 页面地址

| 应用类型 | 页面地址 |
|---|---|
| 只有页面 | `/api/apps/<id>/ui/`（平台读你的目录发出来） |
| 带后台 | `/api/apps/<id>/`（转发到你的服务） |

两种都由平台转发，浏览器不会直连应用端口。

## 下一步

- [打包与安装](package-and-install.md)
- [常见问题](faq.md)
