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
  "kind": "hosted",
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

每个方法和清单里的一项能力对应；没声明就调用会得到 403。返回值形状与页面
SDK 一致，写页面和写后端时可以对照着看。

```go
// 我是谁：当前项目、有哪些能力
info, err := client.Self(ctx)

// 读项目里的一个文件（最多 256KB），listFiles 列一层目录
file, err := client.ReadFile(ctx, "TODO.md")
list, err := client.ListFiles(ctx, "src")

// 问 AI，不建会话、不写历史；AskStream 每段文本回调一次
result, err := client.Ask(ctx, "用一句话总结这段文字")
res, err := client.AskStream(ctx, "写一段介绍", func(delta string) {
	fmt.Print(delta)
})

// 往通知中心写一条；同一个 EventID 重发不会留两条
err = client.Notify(ctx, app.Notification{Title: "导出完成", Body: "report.pdf 已经生成"})

// 给自己的文件生成免登录链接
link, err := client.Share(ctx, "out/report.pdf")

// 在自己的目录里跑脚本（注意：不是沙箱）
script, err := client.RunScript(ctx, "ls -la", 10*time.Second)

// 把文字放进聊天输入框，不发送；带图先 UploadImage 拿路径
up, err := client.UploadImage(ctx, "shot.png", imageBytes)
err = client.InjectChatWithFiles(ctx, "这张图有问题", []string{up.Path})

// 定时任务（只能跑脚本）
task, err := client.CreateTask(ctx, app.TaskSpec{
	Name: "每天清理临时文件", Cron: "0 9 * * *", Script: "rm -f tmp/*",
})
```

这些能力都要先在清单里声明，否则会返回 403。哪些能力对后端开放、哪些只有页面
能用，见 [清单里的能力表](manifest.md#能力)。

**不要手拼 HTTP。** 平台地址、令牌、项目都来自平台注入的头，SDK 已经替你处理好
"缺头就报错"和"平台地址换了怎么办"。自己拼的话，一旦漏掉某个头，症状是"应用
能起来但一调平台就超时"，很难查。

`AskStream` 忽略 `Client.HTTP` 的总超时（流式回答不该被一个固定时长截断），
取消用 `ctx`。如果要把增量转给页面，把每个 delta 写成 `event: delta` 的 SSE
帧即可，页面用 `requestStream` 读（见 [前端 SDK](frontend.md)）。示例见
[`examples/demo-app`](../../examples/demo-app) 的 `/api/ask/stream`。

失败返回 `*app.Error`，带状态码和平台给的文案：

```go
var appErr *app.Error
if errors.As(err, &appErr) && appErr.IsForbidden() {
	log.Println("清单里没声明这项能力")
}
```

## 5. 页面怎么调你的接口

页面由你的服务提供（上面是 `index.html`），但它跑在平台的沙箱里，**不能直接 fetch**。用平台脚本：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  const result = await window.clawbench.request('POST', 'api/summarize', {
    text: '要总结的内容',
  })
</script>
```

`api/summarize` 是相对路径：实际请求 `/api/apps/summarizer/api/summarize`，平台转发到你的服务。

页面也可以直接调平台能力（`window.clawbench.invoke('ai.ask', ...)`），但把 AI 调用放在后端更合适：密钥、日志、重试都在你手里。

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
