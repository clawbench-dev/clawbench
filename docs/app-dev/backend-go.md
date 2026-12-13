# 后端：给应用写一个自己的服务

带后台的应用就是一个普通的 HTTP 服务。平台负责启动它、分配端口、在前面套一层转发；
它自己只关心「监听哪个端口、提供哪些接口」。

**没有任何 SDK 需要安装。** 用标准库（Go）、`http` 模块（Node）、`http.server`（Python）
都行，本文用 Go 的标准库写。完整可跑的例子是
[`hosted-apps-dev/todo-app`](../../hosted-apps-dev/todo-app/main.go)，它同样只用标准库。

> 以前有一个 Go SDK（`sdk/go`）把下面这些收成了函数。它已删除：剩下的事情用标准库
> 写不到几十行，反而少一个要跟着平台版本走的依赖。见
> [`sdk/README.md`](../../sdk/README.md)。

- [1. 平台和你的服务之间的约定](#1-平台和你的服务之间的约定)
- [2. 最小服务](#2-最小服务)
- [3. 调平台能力](#3-调平台能力)
- [4. 服务端必须注意的六件事](#4-服务端必须注意的六件事)
- [5. 页面怎么调你的接口](#5-页面怎么调你的接口)
- [6. 开发、打包与日志](#6-开发打包与日志)

---

## 1. 平台和你的服务之间的约定

只有六个名字，全部照抄，别改：

| 名字 | 谁给的 | 内容 |
|---|---|---|
| `APP_PORT` | 环境变量 | 平台分配的端口。你**必须**监听它 |
| `APP_WORKSPACE` | 环境变量 | 你的私有目录，跨重启保留 |
| `X-ClawBench-App-ID` | 请求头 | 这次请求属于哪个应用 |
| `X-ClawBench-App-Token` | 请求头 | 应用级令牌。回调平台时带上 |
| `X-ClawBench-Project` | 请求头 | 这次请求所属的项目路径（可能为空） |
| `X-ClawBench-Platform` | 请求头 | 平台自己的地址。**不要自己拼** |

`APP_PORT` 由平台最后写入，你在清单的 `env` 里写了也会被覆盖——端口只能是平台分配的。

**清单里要声明的东西**：

```json
{
  "id": "summarizer",
  "name": "一句话总结",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "capabilities": ["ai.ask"]
}
```

- `command`：怎么启动。工作目录是应用目录（除非写了 `workingDir`）。
- `healthPath`：平台反复请求它，返回 2xx 才算启动成功。**没写就跳过检查**——但
  那不是"启动更快"，是"崩了也看不出来"。

---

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
	"os"
	"strconv"
)

func main() {
	// 平台分配的端口。没拿到就直接失败，不要猜一个默认值——
	// 监听错端口的表现是"平台一直健康检查失败"，比这里报错难查得多。
	raw := os.Getenv("APP_PORT")
	port, err := strconv.Atoi(raw)
	if err != nil || port <= 0 || port > 65535 {
		log.Fatalf("APP_PORT is not a valid port: %q (this app must be started by ClawBench)", raw)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/summarize", handleSummarize)

	log.Printf("listening on :%d", port)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+strconv.Itoa(port), mux))
}

func handleSummarize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	text, err := askAI(r, "用一句话总结这段文字：\n\n"+in.Text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
}
```

注意 `ListenAndServe("127.0.0.1:...")` 而不是 `":..."`：平台和你在同一台机器上，
监听回环就够了。监听 `0.0.0.0` 等于把带令牌的接口开到局域网上，别人伪造一个
请求头就能让你的应用替他办事（见第 4 节第 1 条）。

---

## 3. 调平台能力

一次能力调用就是**一次普通的 HTTP POST**，没有 SDK：

```go
const (
	headerToken    = "X-ClawBench-App-Token"
	headerProject  = "X-ClawBench-Project"
	headerPlatform = "X-ClawBench-Platform"
)

// askAI 调平台的 ai.ask。r 必须是平台转发进来的那条请求——
// 平台地址、令牌、项目全在它的头里。
func askAI(r *http.Request, prompt string) (string, error) {
	base := strings.TrimRight(r.Header.Get(headerPlatform), "/")
	token := r.Header.Get(headerToken)
	if base == "" || token == "" {
		return "", errors.New("this request did not come through ClawBench")
	}

	body, _ := json.Marshal(map[string]any{"prompt": prompt})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		base+"/api/apps/_ask", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerToken, token)
	if project := r.Header.Get(headerProject); project != "" {
		req.Header.Set(headerProject, project)
	}

	resp, err := (&http.Client{Timeout: 130 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 平台所有错误都是 {"error": "...", "msgKey": "..."} 的形状
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return "", fmt.Errorf("platform said %d: %s", resp.StatusCode, e.Error)
	}

	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}
```

**这三件事必须做，漏一件就是难查的故障：**

| 要做的事 | 不做会怎样 |
|---|---|
| 把 `X-ClawBench-App-Token` 和 `X-ClawBench-Project` 带上 | 应用能起来，但一调平台就 401 |
| 只打 `/api/apps/` 开头的路径 | 拿着应用令牌打了平台的其它接口（越权） |
| 4xx/5xx 当成失败，并带上平台给的 `error` 文案 | 把失败当成功，或者只剩一句 `HTTP 403` |

**客户端是「一次请求一个」**：不同请求的项目可能不同，别把地址和令牌存成全局变量。

### 接口一览

都在 `/api/apps/` 下，请求体就是清单里那项能力的参数：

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

返回 403 是**清单里没声明这项能力**，跟你代码写得对不对无关。注意是清单，不是代码。

---

## 4. 服务端必须注意的六件事

这几条和"页面怎么写"无关，是**你的进程会一直跑在同一台机器上**带来的。

### 1. 请求头是入参，不是可信来源

`X-ClawBench-Platform` 决定你的应用会往哪儿发请求、然后把响应内容回给别人。
任何能连到 `127.0.0.1:APP_PORT` 的本地进程都能伪造它——**不校验，你的应用就成了
别人手里的任意地址代理**（能读内网、读云元数据）。

所以拿到平台地址后先校验，只接受这台机器自己的地址：

```go
// 只接受回环、localhost、或本机网卡上真实存在的地址。
func platformBase(r *http.Request) (string, error) {
	raw := strings.TrimSpace(r.Header.Get(headerPlatform))
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%s %q is not an absolute http(s) URL", headerPlatform, raw)
	}
	if !isLocalHost(u.Hostname()) {
		return "", fmt.Errorf("%s is not on this machine", headerPlatform)
	}
	return strings.TrimRight(raw, "/"), nil
}
```

`isLocalHost` 判断 `localhost`、回环 IP、以及本机网卡地址，**不要解析域名**（解析
结果不由你控制）。完整实现见 todo-app 的 `main.go`。

### 2. `APP_WORKSPACE` 拿不到就失败，别猜默认值

目录由平台建好再告诉你。拿不到说明不是平台启动的，这时候写到一个默认位置，只会造出
一份"看起来正常、其实没人管"的数据。

### 3. 只监听回环

同第 1 条的理由：这个端口上跑的是带令牌的接口，不该出现在局域网里。

### 4. 自己的日志不要打到 stdout 之外

平台把你的 stdout/stderr 收进应用目录的 `app.log`，超过上限会**截断重写**（不是
按日期滚动）。所以别指望它当审计日志；要留长期记录就自己写进 `APP_WORKSPACE`。

### 5. 别把用户的凭证存进应用目录

令牌是**应用级**的，不是用户登录态——它能证明"哪个应用在调"，能做什么由清单决定。
反过来说，你的应用目录里任何东西都不要能反过来冒充用户。

### 6. 进程正常退出就等于"应用挂了"

平台会等 `healthPath`，然后一直盯着进程。进程退出后平台不会自动重起**除非**你在应用
中心里开了「失败后重启」。所以：

- 启动阶段的错误**大声报错并退出**（`log.Fatal`），别静默降级成一个半能用的服务；
- 长任务要么放进请求里做完，要么自己做持久化；进程被杀时内存里的东西就没了。

---

## 5. 页面怎么调你的接口

**页面由平台发，不是你的服务发。** 你的后端只提供接口：

| 谁 | 做什么 |
|---|---|
| 平台 | 从应用目录把 `index.html` 发出去（`/api/apps/<id>/ui/`） |
| 你的后端 | 提供 `/api/apps/<id>/api/...` 这类接口，被平台转发进来 |

所以**别自己发页面**：目录里放一份 `index.html` 只给平台读，不要用 `http.ServeFile` 发它。

转发进来的路径会把 `/api/apps/<id>` 前缀去掉再交给你——你的服务收到的是 `/api/summarize`。

页面里用前端 SDK 调你的接口：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  const result = await window.clawbench.request('POST', 'api/summarize', {
    text: '要总结的内容',
  })
</script>
```

`api/summarize` 是**相对这个应用前缀**的路径：实际请求 `/api/apps/summarizer/api/summarize`。
带不带前导斜杠都行，但别写成平台的接口路径——那是平台自己的，不是你的。

**`_` 开头的是平台保留路径**：`<id>/_upload`、`<id>/_invoke`、`<id>/_ask` 等等归平台，
别占用。

---

## 6. 开发、打包与日志

开发时直接用 `go run main.go`（需要服务器上装了 Go），但必须由平台启动——`APP_PORT`
是平台给的。

要分发给别人，编译成二进制再改清单：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o summarizer .
```

```json
"command": ["./summarizer"]
```

应用目录里放什么由你决定，平台只认 `manifest.json` 和 `command`。

**日志**：应用的输出写在应用目录的 `app.log`。启动失败时，应用中心会带上日志尾部，
不用自己翻。

## 下一步

- [页面（前端 SDK）](frontend.md)
- [打包与安装](package-and-install.md)
- [常见问题](faq.md)
