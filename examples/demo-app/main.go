// demo-app：带后台的样例应用。
//
// 它自己是个普通的 Go HTTP 服务，跟平台没有任何编译期关系：平台只负责起停它、
// 分一个端口给它（APP_PORT），并把它前面套一层转发。这就是"应用后端自由实现"
// 的全部含义。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	app "github.com/clawbench-dev/clawbench/sdk/go"
)

func main() {
	port, err := app.Port()
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// 页面由应用自己发。平台只做转发，不参与渲染——这正是"应用自带前端"
	// 的含义：界面长什么样是应用的事。
	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/api/self", handleSelf)
	mux.HandleFunc("/api/files/list", handleList)
	mux.HandleFunc("/api/files/write", handleWrite)
	mux.HandleFunc("/api/files/read", handleRead)
	// 这两条演示"应用后端自己拿令牌去调平台"——与纯前端那两条走的是完全
	// 不同的路：那边是平台代发，这边是应用主动发起。同一个能力、两种身份。
	mux.HandleFunc("/api/ask", handleAsk)
	mux.HandleFunc("/api/ask/stream", handleAskStream)
	mux.HandleFunc("/api/notify", handleNotify)
	mux.HandleFunc("/api/share", handleShare)
	mux.HandleFunc("/api/script", handleScript)
	mux.HandleFunc("/api/task", handleTask)
	mux.HandleFunc("/api/task/list", handleTaskList)

	addr := "127.0.0.1:" + strconv.Itoa(port)
	log.Printf("demo-app listening on %s", addr)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// handleSelf 返回"我是谁"。
//
// 它演示的是**应用自己**回答，而不是转发平台：应用后端可以自己决定怎么描述
// 自己的身份。平台相关的信息（谁在用、属于哪个项目）来自转发时注入的头。
func handleSelf(w http.ResponseWriter, r *http.Request) {
	ws, _ := app.Workspace()
	writeJSON(w, http.StatusOK, map[string]any{
		"app":       "demo-app",
		"pid":       os.Getpid(),
		"workspace": ws,
		// 平台转发时注入的头。用户自己的登录态不会传到这里——应用看不到
		// 任何它能拿去冒充用户的凭证。
		"calledAs":    app.AppID(r),
		"scopedToken": maskToken(r.Header.Get(app.HeaderToken)),
		"projectPath": app.Project(r),
		// 平台地址：应用要回调平台接口时自己拼不出这个值（它只知道自己监听在
		// 127.0.0.1 的某个端口上）。由平台注入，应用照读即可。
		"platform": r.Header.Get(app.HeaderPlatform),
		"time":     time.Now().Format(time.RFC3339),
	})
}

// maskToken 只露出前几位：日志与界面上都不该出现完整令牌。
func maskToken(t string) string {
	if t == "" {
		return ""
	}
	if len(t) <= 8 {
		return "***"
	}
	return t[:8] + "…"
}

// handleList 列出应用私有目录。
func handleList(w http.ResponseWriter, r *http.Request) {
	ws, err := workspace()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	entries, err := os.ReadDir(ws)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": ws, "entries": names})
}

// handleWrite 在私有目录里写一个文件。
func handleWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	path, err := safeJoin(req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := os.WriteFile(path, []byte(req.Content), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"written": path, "bytes": len(req.Content)})
}

// handleRead 读回私有目录里的一个文件。
func handleRead(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	path, err := safeJoin(name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "content": string(data)})
}

// workspace 返回私有目录，必要时建出来。
func workspace() (string, error) {
	ws, err := app.Workspace()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return "", err
	}
	return ws, nil
}

// safeJoin 把文件名限制在私有目录里。
//
// 这份校验在平台侧也有一份：应用是用户自己写的，但写错一个路径不该能读到
// 别人的东西。两道都要有——平台那道挡的是"应用被改坏"，这道挡的是"应用自己
// 犯糊涂"。
func safeJoin(name string) (string, error) {
	ws, err := workspace()
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", fmt.Errorf("name is required")
	}
	if strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("name must not contain a path separator")
	}
	if name == "." || name == ".." {
		return "", fmt.Errorf("invalid name")
	}
	return filepath.Join(ws, name), nil
}

var writeMu sync.Mutex

func writeJSON(w http.ResponseWriter, status int, v any) {
	writeMu.Lock()
	defer writeMu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}

// writePlatformErr 保留平台给的状态码；不是平台错误（网络不通、地址非法）时
// 按 502 处理。这样界面上看到的原因和平台那边一致。
func writePlatformErr(w http.ResponseWriter, err error) {
	var appErr *app.Error
	if errors.As(err, &appErr) && appErr.Status >= 400 && appErr.Status < 600 {
		writeErr(w, appErr.Status, err)
		return
	}
	writeErr(w, http.StatusBadGateway, err)
}

// handleAsk 让应用后端替用户问一句，并把平台的回答交回去。
func handleAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	result, err := client.Ask(r.Context(), req.Prompt)
	if err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleAskStream 演示带后台应用的页面怎么拿到流式回答：
// 页面 → 应用后端 → 平台 _ask（令牌）→ SSE 原样回传给页面。
//
// 应用后端不需要理解模型，只把平台的 delta 帧转成页面桥认的格式。
func handleAskStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	result, err := client.AskStream(r.Context(), req.Prompt, func(delta string) {
		payload, _ := json.Marshal(map[string]string{"text": delta})
		_, _ = fmt.Fprintf(w, "event: delta\ndata: %s\n\n", payload)
		flusher.Flush()
	})
	if err != nil {
		payload, _ := json.Marshal(map[string]string{"error": err.Error()})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
		flusher.Flush()
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"text":         result.Text,
		"truncated":    result.Truncated,
		"finishReason": result.FinishReason,
	})
	_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", payload)
	flusher.Flush()
}

// handleNotify 让应用后端往通知中心写一条。
func handleNotify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := client.Notify(r.Context(), app.Notification{
		Title:     req.Title,
		Body:      req.Body,
		EventType: "demo",
	}); err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleIndex 发界面。界面自己也在调用同源接口，所以不需要知道平台地址——
// 它只知道"我在 /api/apps/demo-app/ 下面"。
func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(indexHTML))
}

const indexHTML = `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>Demo App</title>
<style>
  :root { color-scheme: light dark; }
  body { font: 13px/1.6 ui-sans-serif, system-ui, sans-serif; margin:0; padding:12px;
         background:Canvas; color:CanvasText; }
  h1 { font-size:14px; margin:0 0 4px; }
  .sub { opacity:.65; margin-bottom:12px; }
  .row { display:flex; gap:8px; margin-bottom:10px; flex-wrap:wrap; }
  button { font:inherit; padding:4px 10px; border-radius:6px; cursor:pointer;
           border:1px solid color-mix(in oklab, CanvasText 25%, transparent);
           background:transparent; color:inherit; }
  button:hover { background: color-mix(in oklab, CanvasText 8%, transparent); }
  input[type=text] { font:inherit; padding:4px 8px; border-radius:6px; min-width:220px;
           border:1px solid color-mix(in oklab, CanvasText 25%, transparent);
           background:transparent; color:inherit; }
  pre { margin:0; padding:10px; border-radius:8px; overflow:auto; white-space:pre-wrap;
        word-break:break-word; background: color-mix(in oklab, CanvasText 6%, transparent);
        font-family:ui-monospace, Menlo, monospace; font-size:12px; }
  .meta { font-size:11px; opacity:.6; margin-bottom:6px; }
</style></head><body>
  <h1>Demo App</h1>
  <div class="sub">带后台：有进程、有端口、有私有目录。下面每次调用都<b>先到它自己的后端</b>，
    需要平台的能力时再由后端拿令牌去调平台。</div>

  <div class="row">
    <button data-p="/api/self">我是谁</button>
    <button data-p="/api/files/list">列我的目录</button>
  </div>
  <div class="row">
    <input type="text" id="name" value="note.txt" aria-label="文件名">
    <button data-p="/api/files/write">写这个文件</button>
    <input type="text" id="readName" value="note.txt" aria-label="要读的文件名">
    <button data-p="/api/files/read">读回来</button>
  </div>
  <div class="row">
    <input type="text" id="shareName" value="note.txt" aria-label="要生成链接的文件名">
    <button data-p="/api/share" data-body="shareName">生成免登录链接（只限我的目录）</button>
  </div>
  <div class="row">
    <input type="text" id="script" value="pwd && ls -1" aria-label="要跑的脚本">
    <button data-p="/api/script" data-body="script">跑一小段命令（在我的目录里）</button>
  </div>
  <div class="row">
    <input type="text" id="prompt" value="用一句话说明这个应用在做什么" aria-label="问题">
    <button data-p="/api/ask">问一句（后端调平台）</button>
    <button id="streamAsk">流式问一句（后端转发 SSE）</button>
    <button data-p="/api/notify">写一条通知（后端调平台）</button>
  </div>

  <div class="meta" id="meta">未调用</div>
  <pre id="out">点上面任意一个按钮。</pre>

<script src="/clawbench-app-client.js"></script>
<script>
  const out = document.getElementById('out')
  const meta = document.getElementById('meta')

  document.querySelectorAll('button[data-p]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const path = btn.dataset.p
      let body
      if (path === '/api/files/write') {
        body = { name: document.getElementById('name').value, content: 'hello from demo-app' }
      } else if (path === '/api/files/read') {
        const n = encodeURIComponent(document.getElementById('readName').value)
        return run(path + '?name=' + n, null, 'GET')
      } else if (path === '/api/ask') {
        body = { prompt: document.getElementById('prompt').value }
      } else if (path === '/api/notify') {
        body = { title: '来自 demo-app', body: '这条通知由应用后端写进来。' }
      } else if (path === '/api/share') {
        body = { path: document.getElementById('shareName').value }
      } else if (path === '/api/script') {
        body = { script: document.getElementById('script').value }
      }
      return run(path, body, 'POST')
    })
  })

  document.getElementById('streamAsk').addEventListener('click', async () => {
    out.textContent = ''
    meta.textContent = '流式中…'
    try {
      const result = await window.clawbench.requestStream(
        'POST',
        'api/ask/stream',
        { prompt: document.getElementById('prompt').value },
        (delta) => { out.textContent += delta },
      )
      meta.textContent = '流式完成' + (result.truncated ? '（被截断）' : '')
    } catch (err) {
      meta.textContent = '流式失败'
      out.textContent = String(err && err.message ? err.message : err)
    }
  })

  async function run(path, body, method) {
    const started = performance.now()
    meta.textContent = '调用中…'
    out.textContent = ''
    try {
      // 页面在沙箱里是 opaque origin，自己 fetch 一定是跨站、一定被拦
      // （"Failed to fetch"）。所以走父页面代发：它和平台同源，带登录态
      // 请求，再把这边的结果送回来。路径相对于本应用的前缀。
      const data = await window.clawbench.request(
        method || 'POST',
        String(path).replace(/^\/+/, ''),
        body,
      )
      meta.textContent = (method || 'POST') + ' ' + path +
        '  ·  ok  ·  ' + Math.round(performance.now() - started) + 'ms'
      out.textContent = typeof data === 'string' ? data : JSON.stringify(data, null, 2)
    } catch (err) {
      meta.textContent = '请求失败'
      out.textContent = String(err && err.message ? err.message : err)
    }
  }
</script></body></html>`

// handleShare 给 workspace 里的一个文件生成免登录只读链接。
//
// 这条演示的是"应用能把自己的产出递给外人"：链接由平台签发，路径被钉死在应用
// 自己的 workspace 里——传给它的任何 ../ 都会被拒。
func handleShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	link, err := client.Share(r.Context(), req.Path)
	if err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, link)
}

// handleScript 演示"应用要算点东西"时怎么借平台的脚本能力。
//
// 工作目录由平台钉死在本应用自己的 workspace，超时也比任务脚本短——它不是给应用
// 一个 shell，只是让它在自己那一格里跑一小段命令。
func handleScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Script string `json:"script"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	result, err := client.RunScript(r.Context(), req.Script, 0)
	if err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleTask 让应用后端注册一个只跑脚本的定时任务。
//
// SDK 里对应 CreateTask：只能跑脚本（提交 AI 指令会被平台拒），任务归属记在
// 这个应用名下。样例把这两个约束如实转述出来，使用者照着改就知道边界在哪。
func handleTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	var req struct {
		Name   string `json:"name"`
		Cron   string `json:"cron"`
		Script string `json:"script"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	task, err := client.CreateTask(r.Context(), app.TaskSpec{
		Name:   req.Name,
		Cron:   req.Cron,
		Script: req.Script,
	})
	if err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

// handleTaskList 列出这个应用自己注册的任务。
func handleTaskList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("POST only"))
		return
	}
	client, err := app.FromRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	tasks, err := client.ListTasks(r.Context())
	if err != nil {
		writePlatformErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}
