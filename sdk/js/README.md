# @xulongzhe/clawbench-app-sdk

ClawBench 应用页面用的浏览器 SDK：让跑在沙箱 iframe 里的页面能调用平台能力。

## 为什么需要它

应用页面跑在不带同源权限的沙箱里，文档来源是「不透明」的（浏览器把它当成一个陌生站点）。页面里**自己发任何请求都会被拦**，报 `TypeError: Failed to fetch`——这不是网络问题，是沙箱的必然结果。

这个 SDK 把请求交给父页面（ClawBench 界面），由它用平台自己的身份发出去，再把结果送回来。

## 用法

页面里先加载平台提供的客户端脚本，再用 SDK：

```html
<script src="/clawbench-app-client.js"></script>
<script type="module">
  import { invoke } from '@xulongzhe/clawbench-app-sdk'

  const files = await invoke('file.read', { path: 'README.md' })
</script>
```

没有打包器时直接用全局：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  window.clawbench.invoke('file.read', { path: 'README.md' }).then(console.log)
</script>
```

> 脚本地址由平台提供。自己写页面时也可以直接把 `client.js` 引进来，或从 CDN 加载本包里的 `client.js`。

## API

```ts
invoke<T>(capability: string, payload?: unknown): Promise<T>
list(path?: string): Promise<ClawbenchDirListing>
invokeStream(capability: string, payload: unknown, onDelta: (text: string) => void, options?: { signal?: AbortSignal }): Promise<ClawbenchStreamResult>
request<T>(method: string, path: string, body?: unknown): Promise<T>
requestStream(method: string, path: string, body: unknown, onDelta: (text: string) => void, options?: { signal?: AbortSignal }): Promise<ClawbenchStreamResult>
upload<T>(file: Blob, filename?: string): Promise<T>
injectChat(text: string, files?: Array<string | { path: string }>): void
getContext(): ClawbenchContext | null
onContext(fn: (ctx: ClawbenchContext) => void): () => void
getClient(): ClawbenchClient
```

- `invoke`：调平台代发的能力。应用清单里没声明会失败。
- `list`：列项目里的一层目录（需要 `file.list` 能力）。返回 `{ path, parent, items, total, truncated }`，默认最多 500 条。
- `invokeStream`：流式调平台能力（目前只有 `ai.ask`）。`onDelta` 每段文本回调一次，Promise 给完整结果；用 `signal` 取消会同时中止服务端请求。
- `request`：调应用自己的接口。`path` 相对于应用前缀，例如 `request('GET', 'api/self')` 实际请求 `/api/apps/<你的应用 id>/api/self`。纯前端应用只允许 `invoke`。
- `requestStream`：流式调应用自己的接口（带后台的应用才需要）。
- `upload`：把一张图片传给平台（需要 `file.upload` 能力）。按内容哈希命名、落到项目的 `.clawbench/uploads/`，返回 `{ path, name, size, deduped }`；只接受 PNG / JPEG / GIF / WebP，单张上限 2MB。
- `injectChat`：把文字和/或图片放进聊天输入框，**不发送**。`files` 是 `upload` 返回的路径。
- `getContext` / `onContext`：拿宿主环境（`theme`、`themeBase`、`themeValue`、`locale`、`uiScale`）。`getContext` 同步返回缓存；`onContext` 注册即回调一次，返回取消订阅函数。

失败会抛出 `Error`，带 `status`（HTTP 状态码，父页面没拿到响应时为 0）和 `body`。

## 类型

包内自带 `index.d.ts`，`window.clawbench` 也有全局声明。

## 链接

- 仓库：<https://github.com/clawbench-dev/clawbench>
- 应用开发文档（含 Go SDK）：<https://github.com/clawbench-dev/clawbench/tree/main/sdk>

## 许可证

MIT
