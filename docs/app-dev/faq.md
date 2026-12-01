# 常见问题

## 页面里所有请求都报 `Failed to fetch`

页面没有加载平台提供的客户端脚本，或者加载失败了。检查：

```html
<script src="/clawbench-app-client.js"></script>
```

它必须在调用 `window.clawbench` 之前加载。这不是网络问题：沙箱页面自己发请求一定会被浏览器拦掉。

## 返回 403

清单里没声明这项能力。在 `manifest.json` 的 `capabilities` 里加上，然后刷新应用中心。

纯前端应用还有一条：它**只能**调 `invoke`，不能调自己的接口（它没有后端）。

## `go get` 找不到包

- 版本号写错：SDK 版本要跟平台版本一致，比如 `@v0.150.0`。
- 当前平台版本还没有对应 SDK：等下一次发布，或升级平台。
- 网络问题：国内可以加镜像

  ```bash
  GOPROXY=https://mirrors.aliyun.com/goproxy/ go get github.com/clawbench-dev/clawbench/sdk/go@v0.150.0
  ```

## 启动时报 `APP_PORT is not set`

这个应用不是由平台启动的。带后台的应用必须由 ClawBench 启动——平台负责分配端口。手动 `go run` 调试时可以自己设：

```bash
APP_PORT=30001 APP_WORKSPACE=/tmp/ws go run main.go
```

## 启动时报 `X-ClawBench-Platform is missing`

请求没有经过平台转发。直接访问应用端口时会出现这个——请从 `/api/apps/<id>/` 访问，不要直连应用端口。

## 带后台的应用点开是 409

应用没在运行。点「启动」。平台不会把 30 秒的启动时间藏进一次请求里。

## 页面是空白的

- 纯前端应用：入口文件默认是 `index.html`，检查文件名和大小写。
- 带后台应用：检查你的服务有没有正确处理 `/`。
- 看浏览器控制台（桌面端 F12）。

## `go run .` 报 `go.mod file not found`

示例目录是单文件，没有 `go.mod`。用 `go run main.go`。你自己的项目如果有 `go.mod`，`go run .` 没问题。

## 图标不显示

- 路径是相对应用目录的，比如 `"icon": "icon.svg"`。
- 支持 `svg / png / jpg / jpeg / webp / gif`。
- 不超过 64KB。
- 读不到只会退回默认图标，不会让应用坏掉——所以先确认文件名。

## 语音输入没有麦克风按钮

页面里要额外引一行平台公开的脚本：

```html
<script src="/clawbench-voice.js"></script>
```

不要写 `type="module"`（沙箱里模块脚本按跨站请求处理，会加载失败），也不要把脚本放进应用目录（沙箱加载它时不带 cookie，会被鉴权挡掉）。只有页面聚焦在输入框里时才会出现麦克风按钮；手机上还需要系统允许麦克风权限。

## `script.run` 安全吗

**不是沙箱。** 脚本以 ClawBench 服务进程的权限运行，可以 `cd` 到目录外面。不要把不可信输入直接拼进脚本。

## 应用能读用户的登录态吗

不能。应用拿到的是**应用级令牌**，只说明「哪个应用在调」，不含用户凭证。转发时用户的 cookie 会被剥掉。

## 纯前端应用为什么不能写文件 / 分享

它没有自己的目录。`file.write` 和 `share.link` 都需要一个私有目录作为边界，所以只有带后台的应用能用。

## 应用能在左栏隐藏吗

能。应用中心里点「从左栏收起」，或者在「设置 → 应用中心」里取消勾选。这个选择只影响当前设备，应用本身还装着。
