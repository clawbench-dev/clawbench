# 后端：用 Go SDK 写一个带后台的应用

带后台的应用就是一个普通的 HTTP 服务。平台负责启动它、分配端口、在前面套一层转发；它自己只关心「监听哪个端口、提供哪些接口」。

SDK 把三件事收好了：读端口和目录、从请求里认出平台、调平台能力。

## 1. 装包

```bash
go get github.com/clawbench-dev/clawbench/sdk/go@latest
```

**版本要跟平台一致。** 平台是 v0.150.0，就用 `@v0.150.0`。`@latest` 拿到的也是最近一次发布的版本；如果拉不到，说明当前平台版本还没有对应 SDK。

SDK 只依赖 Go 标准库，不需要 cgo。

> **还没发布对应版本时**：如果 `go get` 拉不到，说明当前平台版本还没有配套 SDK。
> 在 ClawBench 仓库里开发时，可以先指向本地：
>
> ```
> require github.com/clawbench-dev/clawbench/sdk/go v0.0.0
> replace github.com/clawbench-dev/clawbench/sdk/go => ../../sdk/go
> ```
>
> 正式发布后删掉 `replace` 即可。


## 2. 最小服务

目录结构：

```
summarizer/
  manifest.json
  main.go
  index.html
```

`main.go`：

```go
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	app "github.com/clawbench-dev/clawbench/sdk/go"
)

func main() {
	// 平台分配的端口。写死会在换端口时静默失效。
	port, err := app.Port()
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, "index.html")
	})
	mux.HandleFunc("/api/summarize", handleSummarize)

	log.Printf("listening on :%d", port)
	log.Fatal(http.ListenAndServe(":"+strconv.Itoa(port), mux))
}

func handleSummarize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	// 平台地址、令牌、项目都在这条请求的头里。不要存全局。
	client, err := app.FromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	result, err := client.Ask(r.Context(), "用一句话总结这段文字：\n\n"+in.Text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(result)
}
```

`manifest.json`：

```json
{
  "id": "summarizer",
  "name": "一句话总结",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "capabilities": ["ai.ask"]
}
```

## 3. 三个关键函数

| 函数 | 作用 |
|---|---|
| `app.Port()` | 平台分配的端口。没设置或非法时返回错误，不要猜默认值。 |
| `app.Workspace()` | 你的私有目录。只能往这里写自己的东西。 |
| `app.FromRequest(r)` | 从请求头里取出平台地址、作用域令牌、项目，返回一个客户端。 |

**客户端是「一次请求一个」**：不同请求的项目可能不同，不要把它存成全局变量。

## 4. 能调什么

**SDK 不再为每个能力提供封装方法**（2026-12-10 起）。每个能力接口都只是一次
普通 HTTP POST，用 `client.Call` 直接发就行——比记十几个方法名更省事，也不会
出现"SDK 有但接口改了"这种漂移。

```go
var info struct {
	ProjectPath  string   `json:"projectPath"`
	Capabilities []string `json:"capabilities"`
}
err := client.Call(ctx, http.MethodPost, "/api/apps/_self", nil, &info)
```

`Call` 替你做了三件事，这也是还想用 SDK 而不是自己拼 `http.Client` 的全部理由：

| 它做的事 | 不这么做会怎样 |
|---|---|
| 把平台地址、作用域令牌、项目拼到请求头 | 漏一个头 → 应用能起来但一调平台就 401/超时，很难查 |
| 只允许打 `/api/apps/` 开头的路径 | 拿着应用令牌打平台其它接口（越权） |
| 4xx/5xx 变成 `*app.Error`，带上平台给的文案 | 把失败当成功、或者只剩一句 `HTTP 403` |

能力接口一览（都在 `/api/apps/` 下，形状见 [清单里的能力表](manifest.md#能力)）：

| 能力 | 接口 | 请求体 |
|---|---|---|
| `app.self` | `_self` | 无 |
| `file.read` | `_read` | `{"path":"a.md"}` |
| `file.list` | `_list` | `{"path":"src"}` |
| `file.write` | `_write` | `{"path":"TODO.md","content":"..."}` |
| `ai.ask` | `_ask` | `{"prompt":"..."}`（`"stream":true` 走 SSE） |
| `notify.write` | `_notify` | `{"title":"...","body":"...","eventType":"..."}` |
| `share.link` | `_share` | `{"path":"out/a.pdf"}` |
| `script.run` | `_script` | `{"script":"ls","timeout":10}` |
| `chat.inject` | `_chat/inject` | `{"text":"...","files":[{"path":"..."}]}` |
| `task.write` | `_task` | `{"name":"...","cron":"0 9 * * *","script":"..."}` |
| `net.fetch` | `_fetch` | `{"payload":{"service":"weather","path":"now"}}` |

失败统一是 `*app.Error`：

```go
var appErr *app.Error
if errors.As(err, &appErr) && appErr.IsForbidden() {
	log.Println("清单里没声明这项能力")
}
```

## 5. 页面怎么调你的接口

**页面由平台发，不是你的服务发。** 你的后端只提供接口：

| 谁 | 做什么 |
|---|---|
| 平台 | 从应用目录把 `index.html` 发出去（`/api/apps/<id>/ui/`） |
| 你的后端 | 提供 `/api/apps/<id>/api/...` 这类接口，被平台转发进来 |

页面里用 SDK 调你的接口（**同页运行，不再有 iframe**）：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  const result = await window.clawbench.request('POST', 'api/summarize', {
    text: '要总结的内容',
  })
</script>
```

`api/summarize` 是**相对这个应用前缀**的路径：实际请求 `/api/apps/summarizer/api/summarize`，
平台转发到你的服务。带不带前导斜杠都行（`'/api/summarize'` 也对），但别写成平台的
接口路径——那是平台自己的，不是你的。

页面也可以直接调平台能力（`window.clawbench.invoke('ai.ask', ...)`）。要在后端做还是
页面做，看哪边方便；后端的好处是能重试、能记日志。

## 6. 开发与打包

开发时直接用 `go run main.go`（需要服务器上装了 Go）。

要分发给别人，编译成二进制再改清单：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o summarizer .
```

```json
"command": ["./summarizer"]
```

应用目录里放什么由你决定，平台只认 `manifest.json` 和 `command`。

## 7. 日志

应用的输出写在应用目录的 `app.log`。启动失败时，应用中心会带上日志尾部，不用自己翻。

## 下一步

- [页面（前端 SDK）](frontend.md)
- [打包与安装](package-and-install.md)
- [常见问题](faq.md)
