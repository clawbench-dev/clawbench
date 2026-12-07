# ClawBench 应用 SDK

两个 SDK，分别给应用的两半用：

| SDK | 给谁用 | 包 |
|---|---|---|
| Go SDK | 带后台的应用（自己的 HTTP 服务） | `github.com/clawbench-dev/clawbench/sdk/go` |
| 前端 SDK | 应用页面（跑在平台的沙箱 iframe 里） | npm `@xulongzhe/clawbench-app-sdk` |

> 完整的应用开发教程（从建目录、写清单，到打包安装）见 [`docs/app-dev/`](../docs/app-dev/README.md)。这里只讲两个包本身。

两者都**不依赖 ClawBench 本体**：一个是纯 Go 包，一个是纯浏览器脚本 + 类型声明。
它们只描述"应用怎么和平台说话"，可以独立发版。

---

## Go SDK（应用后端）

### 安装

```bash
go get github.com/clawbench-dev/clawbench/sdk/go@latest
```

### 最小用法

```go
package main

import (
    "log"
    "net/http"

    app "github.com/clawbench-dev/clawbench/sdk/go"
)

func main() {
    port, err := app.Port()          // 平台分配的端口，不能写死
    if err != nil { log.Fatal(err) }
    workspace, err := app.Workspace() // 应用自己的私有目录
    if err != nil { log.Fatal(err) }
    _ = workspace

    http.HandleFunc("/api/summarize", func(w http.ResponseWriter, r *http.Request) {
        client, err := app.FromRequest(r) // 平台地址、令牌、项目都在这条请求的头里
        if err != nil { http.Error(w, err.Error(), 500); return }

        result, err := client.Ask(r.Context(), "用一句话总结这段文字")
        if err != nil { http.Error(w, err.Error(), 502); return }
        _, _ = w.Write([]byte(result.Text))
    })

    log.Fatal(http.ListenAndServe(":"+strconv.Itoa(port), nil))
}
```

### 能力

| 方法 | 清单里要声明 | 说明 |
|---|---|---|
| `Ask` / `AskStream` | `ai.ask` | 一次性问答，不建会话、不写历史；`AskStream` 边收边给 `onDelta` |
| `Notify` | `notify.write` | 往通知中心写一条 |
| `Self` | `app.self` | 问平台「我是谁、在哪个项目、有哪些能力」 |
| `ReadFile` | `file.read` | 读当前项目里的一个文件（最多 256KB） |
| `ListFiles` | `file.list` | 列当前项目里的一层目录 |
| `Share` | `share.link` | 给 workspace 里的文件生成只读链接 |
| `RunScript` | `script.run` | 在 workspace 里跑脚本（**不是沙箱**） |
| `UploadImage` | `file.upload` | 上传一张图片（2MB、图片白名单、按内容哈希去重） |
| `InjectChat` / `InjectChatWithFiles` | `chat.inject` | 把文字（可带图片）放进聊天输入框，不发送 |
| `CreateTask` | `task.write` | 只跑脚本的定时任务 |
| `Call` | — | 兜底：自己拼路径和请求体 |

失败返回 `*app.Error`，带 HTTP 状态码、文案和 `MsgKey`；403 表示清单里没声明这项
能力（`err.IsForbidden()`）。

### 约定

- `APP_PORT` / `APP_WORKSPACE` 由平台注入；拿不到就**直接失败**，不要猜默认值。
- 平台地址、令牌、项目来自每个请求的头，所以 `Client` 是"一次请求一个"，不要存全局。
- 令牌是**应用级**的，不是用户登录态：应用拿不到用户的任何凭证。
- `RunScript` 的工作目录是起点，不是沙箱：脚本以服务进程权限运行。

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

### 为什么不能自己 fetch

应用页面跑在不带 `allow-same-origin` 的沙箱 iframe 里，文档 origin 是 opaque
（`"null"`）。在浏览器看来，页面里任何请求都是跨站：预检被拒、响应没有 CORS 头，
结果统一是 `TypeError: Failed to fetch`。

所以 SDK 把请求交给**父页面**（平台界面），由它用平台自己的同源身份发出去。页面
拿不到 cookie，也不能指定任意路径：

- 纯前端应用只允许 `invoke`（平台的能力代发入口，按清单校验）；
- 带后台的应用可以用 `request` 访问自己前缀下的接口。

### API

```ts
invoke<T>(capability: string, payload?: unknown): Promise<T>
request<T>(method: string, path: string, body?: unknown): Promise<T>
upload(file: Blob, filename?: string): Promise<{ path: string }>
injectChat(text: string, files?: Array<string | { path: string }>): void
dragItem(event: DragEvent, item: ClawbenchDragItem): boolean
getClient(): ClawbenchClient
```

⚠️ **`dragItem` 在沙箱页面里不生效。** 页面跑在不带 `allow-same-origin` 的
iframe 里，对主界面来说是跨源文档，浏览器不会把拖拽事件投递给父页面（同源 iframe
能，沙箱 iframe 一个都收不到），因此"松手落在聊天区"永远不会发生。要真正实现这个
交互，用指针事件自己驱动：`pointerdown` + `setPointerCapture`，在
`pointermove` / `pointerup` 里把坐标用 `postMessage` 交给父页面
（`{ __clawbenchHostApp: 'itemDragStart' | 'itemDragMove' | 'itemDragEnd', item, x, y }`）。
完整实现见内置样例 `todo-app` 的 `index.html`（搜 `attachPointerDrag`）。

`dragItem` 用来把应用里的一条东西写成拖拽载荷：在页面自己的 `dragstart` 里调用，
`item` 是 `{ title, subtitle, text, images }`，落到聊天区是**一张**附件卡片（左侧
缩略图取 `images[0]`，右侧是标题和它的副标题），文字和图片不会拆成两条。`images`
只能用 `upload()` 返回的路径。它不需要清单声明能力——只往 `dataTransfer` 里写数据，
真正的校验在平台侧。

`path` 相对于应用前缀：`request('GET', 'api/self')` 实际请求
`/api/apps/<你的应用 id>/api/self`。

---

## 版本号与发布

**SDK 的版本号永远等于本体版本号。** 平台 v0.150.0 发布时，Go 模块是
`sdk/go/v0.150.0`，npm 包是 `@xulongzhe/clawbench-app-sdk@0.150.0`。这样「这个 SDK 配哪个
平台」不需要再查一张表。

版本号只有一处需要人工维护：`sdk/js/package.json` 的 `version`（Go 模块的版本
由标签本身决定）。发布流水线在打 tag 时会用**标签里的版本**覆盖它，所以仓库里
写的是上一个已发布版本，属于正常现象。

### 自动发布（正常路径）

推一个本体标签 `vX.Y.Z`，`.github/workflows/release.yml` 的 `publish-sdk` 任务会：

1. 跑两个 SDK 的测试；
2. 给同一个提交打上 `sdk/go/vX.Y.Z` 标签并推送（已存在则跳过）；
3. 把 `sdk/js/package.json` 的版本改成 `X.Y.Z`，发布 npm 包（已发布则跳过）。

**先打 Go 标签再发 npm**：Go 模块不依赖 npm，两边互不牵连——重跑时各自跳过
已完成的那一步，任何一边失败都不会拖住另一边。

两个 SDK 都不依赖二进制产物，所以这一步和桌面/Android 构建并行，互不阻塞。

包名是 `@xulongzhe/clawbench-app-sdk`（scoped 包默认私有，`publishConfig` 已设
`access: public`）。旧的未加 scope 的 `clawbench-app-sdk` 已标记废弃，指向新名字。

**版本号只认本体标签**：Go 子模块标签 `sdk/go/vX.Y.Z` 落在本体标签之后，取版本
的命令必须带 `--match 'v[0-9]*'` 才不会被它带偏。这条已落在 `build.sh`、两个
CI 工作流、`android/app/build.gradle` 与 `desktop/scripts/build-server.mjs` 里。

### 手动发布（补发或调试）

Go：

```bash
git tag sdk/go/v0.150.0
git push origin sdk/go/v0.150.0
```

之后 `go get github.com/clawbench-dev/clawbench/sdk/go@v0.150.0` 可用。

npm：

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
cp sdk/js/client.js internal/handler/appclient/client.js
```
