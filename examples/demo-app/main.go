// demo-app：带后台的样例应用。
//
// 它自己是个普通的 Go HTTP 服务，跟平台没有任何编译期关系：平台只负责起停它、
// 分一个端口给它（APP_PORT），并把它前面套一层转发。这就是"应用后端自由实现"
// 的全部含义。
package main

import (
	_ "embed"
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

//go:embed index.html
var indexHTML string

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
