# ClawBench 应用 SDK

两个 SDK，分别给应用的两半用：

| SDK | 给谁用 | 包 |
|---|---|---|
| Go SDK | 带后台的应用（自己的 HTTP 服务） | `github.com/clawbench-dev/clawbench/sdk/go` |
| 前端 SDK | 应用页面（与主界面同页运行） | npm `@xulongzhe/clawbench-app-sdk` |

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

        var out struct {
            Text string `json:"text"`
        }
        err = client.Call(r.Context(), http.MethodPost, "/api/apps/_ask",
            map[string]any{"prompt": "用一句话总结这段文字"}, &out)
        if err != nil { http.Error(w, err.Error(), 502); return }
        _, _ = w.Write([]byte(out.Text))
    })

    log.Fatal(http.ListenAndServe(":"+strconv.Itoa(port), nil))
}
```

### 能做什么

**SDK 不封装能力**（2026-12-10 起）。每个能力接口都只是一次普通 HTTP POST，用
`Call` 直接发就行——比记十几个方法名更省事，也不会出现"SDK 有但接口改了"这种漂移。

```go
var out struct {
	Text string `json:"text"`
}
err := client.Call(ctx, http.MethodPost, "/api/apps/_ask",
	map[string]any{"prompt": "用一句话总结这段文字"}, &out)
```

`Call` 替你做了三件事：把平台地址 / 作用域令牌 / 项目拼到请求头；只允许打
`/api/apps/` 开头的路径（拿着应用令牌打平台其它接口是越权）；把 4xx/5xx 变成
`*app.Error`。能力接口一览见 [`docs/app-dev/backend-go.md`](../docs/app-dev/backend-go.md)。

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
./scripts/sync-app-sdk.sh      # 不要用 cp：会抹掉副本的生成标记
```
