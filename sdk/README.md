# ClawBench 应用 SDK

**应用页面**（与主界面同页运行）用 npm 包 `@xulongzhe/clawbench-app-sdk`。

> **Go SDK 已删除**（2026-12-16）。应用后端不再需要 SDK：它就是一个普通 HTTP 服务，
> 用标准库发请求即可，写法见 [`hosted-apps-dev/docs/backend-go.md`](../hosted-apps-dev/docs/backend-go.md)。
>
> 删掉的理由：它最后只剩「读端口和目录、从请求头认出平台、发一次 HTTP」，而
> `hosted-apps-dev/todo-app` 用标准库手写就够用；没有人拿它写过应用，所以它从没
> 被真实使用验证过——文档里教的调用方式和代码对不上也没人发现。它守护的东西
> （四个请求头名、两个环境变量名）一份文档就能说清。
>
> 已发布的 `sdk/go/*` 标签一并删除，`go get` 会直接失败。以前引用过它的代码把
> `import` 去掉、照文档用 `net/http` 改写即可。

> 完整的应用开发教程（从建目录、写清单，到打包安装）见 [`hosted-apps-dev/docs/`](../hosted-apps-dev/docs/README.md)，随 npm 包一起发。这里只讲包本身。

SDK **不依赖 ClawBench 本体**：它是纯浏览器脚本 + 类型声明，只描述"应用怎么和平台说话"，可以独立发版。

---

## 前端 SDK（应用页面）

### 安装

```bash
npm install @xulongzhe/clawbench-app-sdk
```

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

### 为什么仍然要走 SDK

应用页面与主界面**同页运行**（不再有 iframe），所以页面里的请求就是同源请求，
SDK 直接发出去。既然技术上能自己 `fetch`，为什么还要走 SDK：

- **平台改一个接口的字段名**，经 SDK 调的应用不受影响，裸 `fetch` 会静默失效——
  没报错、就是没数据，最难查的一类问题；
- **清单的能力白名单**判在能力入口上，绕过 `/invoke` 就等于没有白名单；
- **外部地址写在清单里**、由平台按名字查，裸 `fetch` 外部地址绕过了那张表。

这条靠约定，平台不做机制拦截。规矩的完整版本见
[`hosted-apps-dev/AGENTS.md`](../hosted-apps-dev/AGENTS.md)。

### API

```ts
invoke<T>(capability: string, payload?: unknown): Promise<T>
request<T>(method: string, path: string, body?: unknown): Promise<T>
upload(file: Blob, filename?: string): Promise<{ path: string }>
injectChat(text: string, files?: Array<string | { path: string }>): void
openFile(path: string): void
dragItem(event: DragEvent, item: ClawbenchDragItem): boolean
getClient(): ClawbenchClient
```

同页运行之后拖拽就是**普通 HTML5 拖拽**：主界面能直接读那个事件的 `dataTransfer`，
不再需要指针事件或 postMessage 坐标回传。

`dragItem` 用来把应用里的一条东西写成拖拽载荷：在页面自己的 `dragstart` 里调用，
`item` 是 `{ title, subtitle, text, images }`，落到聊天区是**一张**附件卡片（左侧
缩略图取 `images[0]`，右侧是标题和它的副标题），文字和图片不会拆成两条。`images`
只能用 `upload()` 返回的路径。它不需要清单声明能力——只往 `dataTransfer` 里写数据，
真正的校验在平台侧。

`path` 相对于应用前缀：`request('GET', 'api/self')` 实际请求
`/api/apps/<你的应用 id>/api/self`。

---

## 版本号与发布

**SDK 的版本号永远等于本体版本号。** 平台 v0.150.0 发布时，npm 包是
`@xulongzhe/clawbench-app-sdk@0.150.0`。这样「这个 SDK 配哪个平台」不需要再查一张表。

版本号只有一处需要人工维护：`sdk/js/package.json` 的 `version`。发布流水线在打 tag
时会用**标签里的版本**覆盖它，所以仓库里写的是上一个已发布版本，属于正常现象。

### 自动发布（正常路径）

推一个本体标签 `vX.Y.Z`，`.github/workflows/release.yml` 的 `publish-sdk` 任务会把
`sdk/js/package.json` 的版本改成 `X.Y.Z`、跑测试、发布 npm 包（已发布则跳过）。

它不依赖二进制产物，所以这一步和桌面/Android 构建并行，互不阻塞。

包名是 `@xulongzhe/clawbench-app-sdk`（scoped 包默认私有，`publishConfig` 已设
`access: public`）。旧的未加 scope 的 `clawbench-app-sdk` 已标记废弃，指向新名字。

**版本号只认本体标签**：取版本的命令必须带 `--match 'v[0-9]*'`，否则会被别的 `v`
开头的标签带偏。（Go 子模块标签 `sdk/go/vX.Y.Z` 已随 Go SDK 一起删除，这条限定
现在只是保险。）这条已落在 `build.sh`、两个 CI 工作流、`android/app/build.gradle`
与 `desktop/scripts/build-server.mjs` 里。

### 手动发布（补发或调试）

```bash
cd sdk/js
npm version 0.150.0 --no-git-tag-version
npm test
npm publish --access public
```

包名在 `sdk/js/package.json` 里；如果要换 scope（例如 `@your-scope/app-sdk`），
改这一处即可。

### 平台内置的那份脚本

平台把 `sdk/js/client.js` 原样发给应用页面（`/clawbench-app-client.js`）。为了
`go:embed`，仓库里存了一份副本 `internal/handler/appclient/client.js`；两处必须
逐字节相同，`internal/handler/appclient/client_test.go` 会盯着。改完 SDK 记得：

```bash
./scripts/sync-app-sdk.sh      # 不要用 cp：会抹掉副本的生成标记
```
