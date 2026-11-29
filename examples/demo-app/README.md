# demo-app（带后台）

一个**普通 Go 服务**，跟平台没有任何编译期关系。平台只做三件事：起停它、分一个
端口给它、在它前面套一层转发。

## 怎么装

把整个目录放到数据目录下的 `apps/` 里：

```bash
cp -r examples/demo-app ~/.clawbench/apps/demo-app
```

（本地实验时用 `--data-dir /tmp/xxx`，别往正式数据目录里塞东西。）

## 清单说明了什么

```json
{
  "id": "demo-app",              ← 同时是目录名，必须一致
  "name": "Demo App",
  "kind": "hosted",              ← 有后台
  "icon": "icon.svg",            ← 可选：左栏按钮的图标
  "command": ["go", "run", "main.go"], ← 平台怎么起它
  "healthPath": "/healthz",      ← 返回 2xx 才算启动成功
  "capabilities": ["app.self", "file.read", "file.write"]
}
```

几个要点：

- **APP_PORT 不要自己写**。平台分配端口后通过环境变量注入，写死会撞车。
- **APP_WORKSPACE** 是平台给的私有目录，应用只能往这里写自己的东西。
- 启动方式随便：`go run main.go`、编译好的二进制、`node server.js`、`python app.py`
  都行——平台不关心你用的是什么。
  这里特意写成 `go run main.go` 而不是 `go run .`：这个目录**没有 go.mod**，是
  一个单文件示例；拷到数据目录后它不在任何模块里，`go run .` 会报 "go.mod file
  not found"。单文件形式不需要模块。你自己的应用如果有 go.mod，用 `go run .` 没问题。

## 接口

| 路径 | 作用 |
|---|---|
| `GET /healthz` | 健康检查，平台靠它判断启动成功 |
| `GET /api/self` | 我是谁：进程号、私有目录、平台注入的头 |
| `GET /api/files/list` | 列私有目录 |
| `POST /api/files/write` | 写一个文件（`{"name","content"}`） |
| `GET /api/files/read?name=` | 读回来 |

## 通过平台访问

浏览器**不直连**应用端口，一律走平台：

```
GET  /api/apps/demo-app/api/self
```

平台转发时会做两件事：

1. **不带**用户的 session cookie —— 应用看不到任何能冒充用户的凭证。
2. 注入作用域令牌 `X-ClawBench-App-Token`，应用拿它去回调平台接口。

## 页面里怎么发请求

页面同样跑在沙箱里（没有同源权限），**自己 fetch 一定会失败**。它加载平台
提供的 `/clawbench-app-client.js`，把请求交给父页面代发：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  // 路径相对于本应用的前缀：这里实际请求 /api/apps/demo-app/api/self
  const data = await window.clawbench.request('GET', 'api/self')
</script>
```

带后台的应用可以请求自己前缀下的任意路径（也就是它自己的接口）；平台那几条
能力接口仍然按清单校验。

## 用 SDK 写自己的应用

这个示例刻意保留了裸协议（直接拼 HTTP 请求），方便你看清"平台没有魔法"。
真实应用建议用 SDK，省掉拼头、拼路径、拼请求体这些事：

```bash
go get github.com/clawbench-dev/clawbench/sdk/go@latest
```

```go
client, err := app.FromRequest(r)
result, err := client.Ask(r.Context(), "总结一下")
```

页面侧用 npm 包 `@xulongzhe/clawbench-app-sdk`，说明见 [`sdk/README.md`](../../sdk/README.md)。

## 自定义图标

清单里 `"icon": "icon.svg"`，支持 svg / png / jpg / webp / gif，上限 64KB。
读不到或格式不认只退回默认图标，不影响应用可用。

这就是"登录态与应用隔离"的实现方式：应用永远拿不到你的身份，只拿到一张写清
能做什么的纸。
