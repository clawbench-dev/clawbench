// todo-app：一个完整的托管应用样例。
//
// 它同时演示四件事：
//   - 带后台：自己是一个 HTTP 服务，平台分配 APP_PORT、托管起停；
//   - 左栏入口：manifest 里 hidden=false，点左栏就打开这个页面；
//   - 聊天卡片：manifest.cards 声明卡片，模型在回复里写一个 cb-card 围栏
//     JSON 块，card.js 在聊天里渲染；
//   - 互动：页面和卡片都能改同一条待办，卡片还能打开应用页。
//
// 后端只用标准库，不依赖 SDK：把目录拷到 {data-dir}/apps/todo-app 后，
// 平台用 "go run main.go" 就能起来。真实应用可以换成任意语言/框架。
package main

import (
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML embed.FS

const (
	appID = "todo-app"
	//nolint:gosec // G101: the value is the name of a request header, not a credential
	headerToken    = "X-ClawBench-App-Token"
	headerProject  = "X-ClawBench-Project"
	headerPlatform = "X-ClawBench-Platform"

	// keyPayload is the one field name every capability call carries: the
	// platform unwraps {"payload": ...} before the handler sees it.
	keyPayload = "payload"
	// keyPath is the project-relative path used by file.read / file.share and
	// echoed back in their responses.
	keyPath = "path"
)

type Todo struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
	// Image 是这条待办配的图，平台上传返回的项目内相对路径
	// （`.clawbench/uploads/<哈希>.png`）。空串表示没有图。
	//
	// 存路径而不是图片本身：图在项目的上传目录里，聊天区按同一路径生成缩略图，
	// 拖进聊天时也只用这个路径——三处指向同一个文件，不需要第二份拷贝。
	Image     string    `json:"image,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type store struct {
	mu     sync.Mutex
	path   string
	NextID int64  `json:"nextId"`
	Todos  []Todo `json:"todos"`
}

var stores = struct {
	sync.Mutex
	m map[string]*store
}{m: map[string]*store{}}

func main() {
	port := strings.TrimSpace(os.Getenv("APP_PORT"))
	if port == "" {
		log.Fatal("APP_PORT is not set: this app must be started by ClawBench")
	}

	mux := newMux()

	addr := "127.0.0.1:" + port
	//nolint:gosec // G706: addr is the loopback literal above plus APP_PORT, and this writes the app's own log file, never an HTTP response
	log.Printf("todo-app listening on %s", addr)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// newMux registers every route. Split from main so the routing table can be
// exercised without binding a port.
func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /{$}", serveIndex)
	mux.HandleFunc("GET /api/self", handleSelf)
	mux.HandleFunc("GET /api/todos", handleList)
	mux.HandleFunc("POST /api/todos", handleCreate)
	mux.HandleFunc("GET /api/todos/{id}", handleGet)
	mux.HandleFunc("POST /api/todos/{id}/toggle", handleToggle)
	mux.HandleFunc("POST /api/todos/{id}/image", handleSetImage)
	mux.HandleFunc("GET /api/todos/{id}/image", handleGetImage)
	mux.HandleFunc("DELETE /api/todos/{id}", handleDelete)
	mux.HandleFunc("POST /api/notify", handleNotify)
	mux.HandleFunc("POST /api/chat/inject", handleInject)
	mux.HandleFunc("POST /api/summary", handleSummary)
	mux.HandleFunc("POST /api/import", handleImport)
	mux.HandleFunc("POST /api/share", handleShare)
	mux.HandleFunc("POST /api/remind", handleRemind)
	mux.HandleFunc("POST /api/backup", handleBackup)
	return mux
}

func serveIndex(w http.ResponseWriter, r *http.Request) {
	data, err := indexHTML.ReadFile("index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func handleSelf(w http.ResponseWriter, r *http.Request) {
	ws, _ := os.LookupEnv("APP_WORKSPACE")
	writeJSON(w, http.StatusOK, map[string]any{
		"app":         appID,
		"workspace":   ws,
		"projectPath": strings.TrimSpace(r.Header.Get(headerProject)),
		"platform":    strings.TrimSpace(r.Header.Get(headerPlatform)),
	})
}

func handleList(w http.ResponseWriter, r *http.Request) {
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	todos := append([]Todo(nil), s.Todos...)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"todos": todos})
}

func handleCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("title is required"))
		return
	}
	if len([]rune(title)) > 200 {
		title = string([]rune(title)[:200])
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	s.NextID++
	now := time.Now().UTC()
	todo := Todo{ID: s.NextID, Title: title, CreatedAt: now, UpdatedAt: now}
	s.Todos = append([]Todo{todo}, s.Todos...)
	err = s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, todo)
}

func handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	todo, ok := findLocked(s, id)
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo not found"))
		return
	}
	writeJSON(w, http.StatusOK, todo)
}

func handleToggle(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	todo, ok := findLocked(s, id)
	if ok {
		todo.Done = !todo.Done
		todo.UpdatedAt = time.Now().UTC()
		for i := range s.Todos {
			if s.Todos[i].ID == id {
				s.Todos[i] = todo
				break
			}
		}
		err = s.saveLocked()
	}
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo not found"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, todo)
}

// todoImageRE 是平台上传给的那种路径：`.clawbench/uploads/<64 位哈希>.<图片扩展名>`。
//
// 只接受这一种形态是刻意的：页面拿到的图来自 `clawbench.upload()`，路径一律长这样；
// 放宽成"任意相对路径"就等于让页面能通过待办字段把项目里的文件挂出来。
var todoImageRE = regexp.MustCompile(`^\.clawbench/uploads/[0-9a-f]{64}\.(?:png|jpg|jpeg|gif|webp)$`)

// handleSetImage 给待办挂一张图（传空串去掉图）。
//
// 页面先 `window.clawbench.upload(file)` 拿到路径（需要清单里的 file.upload），再把
// 路径交给这里存起来。图片本体不动，仍在上传目录里。
func handleSetImage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var body struct {
		Image string `json:"image"`
	}
	if decodeErr := decode(r, &body); decodeErr != nil {
		writeErr(w, http.StatusBadRequest, decodeErr)
		return
	}
	image := strings.TrimSpace(body.Image)
	if image != "" && !todoImageRE.MatchString(image) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("image must be an uploaded picture path"))
		return
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	todo, ok := findLocked(s, id)
	if ok {
		todo.Image = image
		todo.UpdatedAt = time.Now().UTC()
		for i := range s.Todos {
			if s.Todos[i].ID == id {
				s.Todos[i] = todo
				break
			}
		}
		err = s.saveLocked()
	}
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo not found"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, todo)
}

// handleGetImage 把待办的图作为 data URL 返回。
//
// 为什么这里仍然返回 base64：页面要拿这张图去做拖拽载荷，而载荷里只能放平台
// 分配的路径；直接给地址的话页面还得再取一次字节。同页运行之后 <img src="平台地址">
// 本身是能用的，上面那种取法只是这个样例的选择，不是限制。
//
// 历史：页面跑在沙箱 iframe 里（不带同源），它对平台的
// 子资源请求带不上登录态，`<img src="/api/fs/raw...">` 一律 401。走页面已有的桥
// （`clawbench.request`）把字节取成 base64，再塞进 `<img src>`，是唯一稳的路子。
func handleGetImage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	todo, ok := findLocked(s, id)
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo not found"))
		return
	}
	if todo.Image == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo has no image"))
		return
	}
	// 图在**项目**的 .clawbench/uploads/ 下，不在应用自己的 workspace 里：
	// 它是页面用 clawbench.upload() 传到平台、由平台按内容哈希落盘到项目中的。
	// 拿 APP_WORKSPACE 当根去找会永远 404（缩略图空白，且没有任何报错）。
	root := strings.TrimSpace(r.Header.Get(headerProject))
	if root == "" {
		// 没有项目上下文时退回应用自己的目录：早期数据就在那里。
		root = strings.TrimSpace(os.Getenv("APP_WORKSPACE"))
	}
	if root == "" {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("no project context and APP_WORKSPACE is not set"))
		return
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(todo.Image)))
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("image file is gone"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dataURL": "data:" + imageMime(todo.Image) + ";base64," + base64.StdEncoding.EncodeToString(data),
		keyPath:   todo.Image,
	})
}

// imageMime 按扩展名给出 data URL 用的 MIME。扩展名已被 todoImageRE 收敛过，
// 所以不需要通用的类型探测。
func imageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/png"
	}
}

func handleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	out := s.Todos[:0]
	found := false
	for _, t := range s.Todos {
		if t.ID == id {
			found = true
			continue
		}
		out = append(out, t)
	}
	s.Todos = out
	if found {
		err = s.saveLocked()
	}
	s.mu.Unlock()
	if !found {
		writeErr(w, http.StatusNotFound, fmt.Errorf("todo not found"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleNotify 演示带后台应用凭令牌回调平台：页面 → 本后端 → _notify。
func handleNotify(w http.ResponseWriter, r *http.Request) {
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	pending := 0
	for _, t := range s.Todos {
		if !t.Done {
			pending++
		}
	}
	s.mu.Unlock()
	_, err = callPlatform(r, "/api/apps/_notify", map[string]any{
		"title": "待办提醒",
		"body":  fmt.Sprintf("还有 %d 条待办没有完成", pending),
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleInject 演示把一段文字放进聊天输入框，不发送。
func handleInject(w http.ResponseWriter, r *http.Request) {
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	titles := pendingTitles(s)
	text := "我的待办：\n" + strings.Join(prefixEach(titles, "- "), "\n")
	if len(titles) == 0 {
		text = "我的待办：暂时都完成了。"
	}
	_, err = callPlatform(r, "/api/apps/_chat/inject", map[string]any{
		keyPayload: map[string]any{"text": text},
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text, "sent": false})
}

// pendingTitles lists the unfinished todos; the file's newest first order is
// what the page shows, so the injected text reads the same way.
func pendingTitles(s *store) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.Todos))
	for _, t := range s.Todos {
		if !t.Done {
			out = append(out, t.Title)
		}
	}
	return out
}

func prefixEach(items []string, prefix string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, prefix+it)
	}
	return out
}

// handleSummary 演示 ai.ask：把未完成的待办交给平台模型总结。
func handleSummary(w http.ResponseWriter, r *http.Request) {
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	titles := pendingTitles(s)
	text := "现在没有未完成的待办。"
	if len(titles) > 0 {
		prompt := "请用中文简洁总结下面的待办，并指出今天最该先做的三件事：\n" + strings.Join(prefixEach(titles, "- "), "\n")
		// 平台按 {"payload": ...} 解包，少这一层就是 400（MissingPrompt）。
		raw, err := callPlatform(r, "/api/apps/_ask", map[string]any{
			keyPayload: map[string]string{"prompt": prompt},
		})
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if t := strings.TrimSpace(out.Text); t != "" {
			text = t
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}

// handleImport 演示 file.read：读项目里的一个 Markdown 文件，把列表项变成待办。
func handleImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	path := strings.TrimSpace(body.Path)
	if path == "" {
		path = "TODO.md"
	}
	raw, err := callPlatform(r, "/api/apps/_read", map[string]any{
		keyPayload: map[string]string{keyPath: path},
	})
	if err != nil {
		// "文件不存在"是最常见的一种，而且完全可解释：说清是哪个文件、路径要
		// 相对于项目根、文件必须真实存在。原样转发平台错误的话，界面上只有
		// `platform returned 404: {"error":"文件未找到: TODO.md"}`。
		if platformErrorStatus(err) == http.StatusNotFound {
			writeErr(w, http.StatusNotFound, fmt.Errorf(
				"项目里没有 %s。这里要填相对项目根目录的路径，且文件必须真实存在。", path,
			))
			return
		}
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var file struct {
		Content string `json:"content"`
	}
	if err = json.Unmarshal(raw, &file); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	items := parseTodoLines(file.Content)
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	imported := 0
	s.mu.Lock()
	seen := make(map[string]bool, len(s.Todos))
	for _, t := range s.Todos {
		seen[strings.ToLower(t.Title)] = true
	}
	for _, t := range items {
		key := strings.ToLower(t.Title)
		if seen[key] {
			continue
		}
		seen[key] = true
		s.NextID++
		now := time.Now().UTC()
		s.Todos = append([]Todo{{ID: s.NextID, Title: t.Title, Done: t.Done, CreatedAt: now, UpdatedAt: now}}, s.Todos...)
		imported++
	}
	if imported > 0 {
		err = s.saveLocked()
	}
	s.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, keyPath: path})
}

// handleShare 演示 share.link：把待办导出成 Markdown，再让平台生成免登录链接。
func handleShare(w http.ResponseWriter, r *http.Request) {
	s, err := storeFor(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	content := renderExport(s.Todos)
	s.mu.Unlock()

	ws := strings.TrimSpace(os.Getenv("APP_WORKSPACE"))
	if ws == "" {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("APP_WORKSPACE is not set"))
		return
	}
	key := projectKey(r)
	name := "todos.md"
	if key != "" {
		name = "todos-" + key + ".md"
	}
	rel := filepath.ToSlash(filepath.Join("export", name))
	abs := filepath.Join(ws, filepath.FromSlash(rel))
	if err = os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err = os.WriteFile(abs, []byte(content), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	raw, err := callPlatform(r, "/api/apps/_share", map[string]any{
		keyPayload: map[string]string{keyPath: rel},
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	// 平台给的是相对路径（`/share/<token>`），**原样返回**，不在这里拼域名。
	//
	// 为什么不拼：这个链接是给"人"用的——复制到手机、发给同事。要拼就得知道用户
	// 是从哪个地址打开的，而应用手上只有平台报的回环地址（那是给应用自己回调用的，
	// 见 platformBase 的说明）。拼出来会是 `https://127.0.0.1:20000/...`，别人打不开。
	// 页面跑在浏览器里，`location.origin` 就是用户此刻用的那个地址，由它补最准确。
	writeJSON(w, http.StatusOK, map[string]any{"url": strings.TrimSpace(out.URL), keyPath: rel})
}

// handleRemind 演示 task.write：注册一个每天 9 点跑脚本的提醒任务。
//
// 应用只能建"只跑脚本"的任务；脚本退出 0 后，平台会按任务完成发通知。
func handleRemind(w http.ResponseWriter, r *http.Request) {
	const name = "待办每日提醒"
	raw, err := callPlatform(r, "/api/apps/_task/list", map[string]any{keyPayload: map[string]any{}})
	if err == nil {
		var list struct {
			Tasks []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"tasks"`
		}
		if json.Unmarshal(raw, &list) == nil {
			for _, t := range list.Tasks {
				if t.Name == name {
					writeJSON(w, http.StatusOK, map[string]any{"created": false, "taskId": t.ID})
					return
				}
			}
		}
	}
	raw, err = callPlatform(r, "/api/apps/_task", map[string]any{
		keyPayload: map[string]any{
			"name":   name,
			"cron":   "0 9 * * *",
			"script": `echo "待办提醒：记得查看今天的待办"`,
		},
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var out struct {
		Task struct {
			ID int64 `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": true, "taskId": out.Task.ID})
}

// handleBackup 演示 script.run：在应用的私有目录里跑一小段命令。
//
// 写一个时间戳文件，再把时间回给页面。这个应用自己有进程、本来就能写文件；
// 这条演示的是"经平台执行"的通道（纯前端应用没有目录，只有带后台的应用能用）。
func handleBackup(w http.ResponseWriter, r *http.Request) {
	const script = `ts=$(date -u +%Y-%m-%dT%H:%M:%SZ); printf '%s\n' "$ts" > last-backup.txt; printf '%s' "$ts"`
	raw, err := callPlatform(r, "/api/apps/_script", map[string]any{
		"script":    script,
		"timeoutMs": 5000,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var out struct {
		Outcome  string `json:"outcome"`
		ExitCode int    `json:"exitCode"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if out.ExitCode != 0 {
		msg := strings.TrimSpace(out.Stderr)
		if msg == "" {
			msg = "脚本退出码 " + strconv.Itoa(out.ExitCode)
		}
		writeErr(w, http.StatusBadGateway, errors.New(msg))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"time":  strings.TrimSpace(out.Stdout),
		keyPath: "last-backup.txt",
	})
}

func parseTodoLines(content string) []Todo {
	out := make([]Todo, 0)
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		done := false
		switch {
		case strings.HasPrefix(line, "- [ ]"), strings.HasPrefix(line, "* [ ]"):
			line = line[5:]
		case strings.HasPrefix(line, "- [x]"), strings.HasPrefix(line, "* [x]"),
			strings.HasPrefix(line, "- [X]"), strings.HasPrefix(line, "* [X]"):
			done = true
			line = line[5:]
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "):
			line = line[2:]
		default:
			continue
		}
		title := strings.TrimSpace(line)
		if title != "" {
			out = append(out, Todo{Title: title, Done: done})
		}
	}
	return out
}

func renderExport(todos []Todo) string {
	var b strings.Builder
	b.WriteString("# 待办\n\n")
	for _, t := range todos {
		mark := "[ ]"
		if t.Done {
			mark = "[x]"
		}
		fmt.Fprintf(&b, "- %s %s\n", mark, t.Title)
	}
	return b.String()
}

// projectKey is a short, stable suffix for this project's files. It is not a
// secret and not a check: sha256 is used because this file gets copied into
// other sample apps, and a weak hash there teaches the wrong habit.
func projectKey(r *http.Request) string {
	project := strings.TrimSpace(r.Header.Get(headerProject))
	if project == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(project))
	return hex.EncodeToString(sum[:6])
}

// errNoProject 表示请求没有项目归属。待办按项目分开存（todos-<项目哈希>.json），
// 没有项目就没有可以安全写入的地方：退回一个公共文件会让不同项目的待办混在
// 一起，而且界面按项目读，写进去的条目谁也看不见——看起来就像"没存上"。
var errNoProject = errors.New("todo data is per project: X-ClawBench-Project is required")

func storeFor(r *http.Request) (*store, error) {
	ws := strings.TrimSpace(os.Getenv("APP_WORKSPACE"))
	if ws == "" {
		return nil, fmt.Errorf("APP_WORKSPACE is not set")
	}
	key := projectKey(r)
	if key == "" {
		return nil, errNoProject
	}
	path := filepath.Join(ws, "todos-"+key+".json")

	stores.Lock()
	defer stores.Unlock()
	if s := stores.m[path]; s != nil {
		return s, nil
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return nil, err
	}
	s := &store{path: path}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, s)
	}
	stores.m[path] = s
	return s, nil
}

func findLocked(s *store, id int64) (Todo, bool) {
	for _, t := range s.Todos {
		if t.ID == id {
			return t, true
		}
	}
	return Todo{}, false
}

func (s *store) saveLocked() error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func pathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("id must be a positive integer")
	}
	return id, nil
}

func decode(r *http.Request, v any) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body) }()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

// platformBase 取平台地址，并且只接受这台机器自己的地址。
//
// X-ClawBench-Platform 是**入参**，不是可信来源：任何能连到应用端口
// （127.0.0.1:APP_PORT）的本地进程都能伪造它，而 callPlatform 会照着它发请求、
// 再把响应体回显给调用方 —— 不校验就等于把应用变成任意 URL 的代理（gosec G704）。
//
// 允许回环和本机网卡地址，是因为平台与应用永远在同一台机器上：应用由平台用
// APP_PORT 起在本机，用户从 localhost 还是局域网 IP 打开页面，只该影响浏览器，
// 不该让应用把请求发到别的机器上去。
func platformBase(r *http.Request) (string, error) {
	raw := strings.TrimSpace(r.Header.Get(headerPlatform))
	if raw == "" {
		return "", fmt.Errorf("%s is missing", headerPlatform)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%s %q is not an absolute http(s) URL", headerPlatform, raw)
	}
	if !isLocalHost(u.Hostname()) {
		return "", fmt.Errorf("%s %q is not on this machine: the app only calls the platform that started it",
			headerPlatform, raw)
	}
	return strings.TrimRight(raw, "/"), nil
}

// isLocalHost reports whether host is this machine: the literal "localhost", a
// loopback IP, or an address one of this machine's interfaces actually has.
//
// Deliberately does NOT resolve DNS names. The platform now reports its own
// LOOPBACK address (see internal/handler/apps.go), so the app never has to
// decide whether "box.example.com" means this machine — a question it cannot
// answer when the name resolves to a router's public IP behind NAT. Keeping the
// rule to literals makes the check deterministic (no network, no resolver
// behavior) and keeps "only call the platform that started you" strict.
func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// platformCertError reports whether err is the TLS layer refusing the platform's
// certificate (unknown authority, or a name that does not match).
//
// Only that class of error earns the retry below. A timeout, a refused
// connection or a 4xx must surface as itself — retrying those with a relaxed
// client would hide the real cause behind a second, identical failure.
func platformCertError(err error) bool {
	if err == nil {
		return false
	}
	var verifyErr *tls.CertificateVerificationError
	if errors.As(err, &verifyErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "certificate")
}

// platformError 是平台回了一个非 2xx 时的错误。
//
// 带出状态码与原始响应体，调用方才能分辨"文件不存在(404)"这种可解释的情况，
// 而不是把 `platform returned 404: {"error":"..."}` 原样甩给用户——那既没说清是
// 哪个文件，也没说该怎么办。
type platformError struct {
	Status int
	Body   string
}

func (e *platformError) Error() string {
	return fmt.Sprintf("platform returned %d: %s", e.Status, e.Body)
}

// platformErrorStatus 返回平台错误的状态码；不是平台错误时返回 0。
func platformErrorStatus(err error) int {
	var pe *platformError
	if errors.As(err, &pe) {
		return pe.Status
	}
	return 0
}

func callPlatform(r *http.Request, path string, body any) ([]byte, error) {
	base, err := platformBase(r)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(r.Header.Get(headerToken))
	if token == "" {
		return nil, fmt.Errorf("%s is missing", headerToken)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	// 先按正常校验发一次。校验失败时再放宽一次，原因见下面的注释。
	send := func(insecure bool) ([]byte, error) {
		req, reqErr := http.NewRequestWithContext(r.Context(), http.MethodPost, base+path, strings.NewReader(string(raw)))
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerToken, token)
		if project := strings.TrimSpace(r.Header.Get(headerProject)); project != "" {
			req.Header.Set(headerProject, project)
		}
		client := &http.Client{Timeout: 15 * time.Second}
		if insecure {
			client.Transport = &http.Transport{
				// 只用于这次回放：地址已被 platformBase 限定在本机，令牌又是
				// 这个应用专属的，所以传输层加密在这里挡不住任何真实的攻击者。
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			}
		}
		resp, respErr := client.Do(req)
		if respErr != nil {
			return nil, respErr
		}
		defer func() { _ = resp.Body.Close() }()
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &platformError{Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
		}
		return data, nil
	}

	data, err := send(false)
	if err == nil || !platformCertError(err) {
		return data, err
	}
	// 证书校验没过。最常见的一种：平台开着 HTTPS，证书签给一个域名，而用户是
	// 通过 `https://127.0.0.1:20000` 这种 IP 端口转发的地址在用界面 —— 平台把
	// 这个地址原样告诉应用，应用于是去连一个证书里没有的名字。
	//
	// 这里放宽校验是本机回调里唯一可行的走法：地址已被 platformBase 限定为本机，
	// 请求带着本应用专属的令牌，而证书校验在这个场景里挡不住任何人（真有本机
	// 中间人能劫持回环连接，证书早就不是第一道防线了）。域名访问时第一次就能
	// 通过，根本不会走到这一步。
	return send(true)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	// 缺项目归属是调用方的问题，不是服务端故障：回 400 才能让调用方看懂
	// "我这条请求少了项目"，而不是以为应用崩了。
	if errors.Is(err, errNoProject) {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
