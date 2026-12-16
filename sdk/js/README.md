# @xulongzhe/clawbench-app-sdk

ClawBench 应用页面用的浏览器 SDK：让应用页面调用平台能力（页面与主界面同页运行）。

## 为什么需要它

应用页面与主界面**同页运行**，所以页面里的请求就是同源请求，SDK 直接发出去。

那为什么仍然要走 SDK、不直接 `fetch`：平台改一个接口的字段名，经 SDK 调的应用不受影响，
裸 `fetch` 会静默失效（没报错、就是没数据）；清单的能力白名单判在能力入口上，绕过它就
等于没有白名单。规矩的完整版本在包内的 `hosted-apps-dev/AGENTS.md`。

## 包里带着完整的开发文档

**开发一个应用需要的材料都在包里**，不用联网翻仓库：

- `hosted-apps-dev/docs/` — 从建目录、写清单、写后端、写卡片，到打包安装。从 `docs/README.md` 读起
- `hosted-apps-dev/AGENTS.md` — 写应用之前先读的规约（让 AI 写时一并交给它）
- `hosted-apps-dev/scaffold/` — 复制走就能跑的最小应用
- `hosted-apps-dev/todo-app/` — 带后端、页面、卡片、智能体、MCP 的完整样例

路径在 `node_modules/@xulongzhe/clawbench-app-sdk/` 下。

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
- `getContext` / `onContext`：拿宿主环境（`theme`、`themeBase`、`themeValue`、`locale`、`uiScale`）。`getContext` 同步返回缓存；`onContext` 注册即回调一次，返回取消订阅函数。`theme` 是解析后的主题 id（如 `gruvbox-dark`），`themeBase` 只是 `dark` / `light`。

页面和主界面在同一个文档里，主题**只能写在应用自己的根容器上**：

```js
window.clawbench.onContext((ctx) => {
  const root = document.querySelector('.app')
  if (!root) return
  root.dataset.theme = ctx.themeBase // 'dark' | 'light'
  root.style.colorScheme = ctx.themeBase
})
```

不要写 `document.documentElement.dataset.theme = ctx.themeBase`：`documentElement` 是主界面的根，
这样会把平台的主题 id 覆写成 `dark`，整套配色失效，而且卸载应用也不会恢复，只能重启。

失败会抛出 `Error`，带 `status`（HTTP 状态码）和 `body`。

## 类型

包内自带 `index.d.ts`，`window.clawbench` 也有全局声明。

## 链接

- 仓库：<https://github.com/clawbench-dev/clawbench>
- 应用开发文档：<https://github.com/clawbench-dev/clawbench/tree/main/hosted-apps-dev/docs>

## 许可证

MIT
