// todo-app：一个完整的托管应用样例。
//
// 它同时演示四件事：
//   - 带后台：自己是一个 HTTP 服务，平台分配 APP_PORT、托管起停；
//   - 左栏入口：manifest 里 hidden=false，点左栏就打开这个页面；
//   - 聊天卡片：manifest.card 声明 <todo id="..." />，card.js 在聊天里渲染；
//   - 互动：页面和卡片都能改同一条待办，卡片还能打开应用页。
//
// 后端只用标准库，不依赖 SDK：把目录拷到 {data-dir}/apps/todo-app 后，
// 平台用 "go run main.go" 就能起来。真实应用可以换成任意语言/框架。
package main

import (
	"crypto/sha1"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML embed.FS

const (
	appID          = "todo-app"
	headerToken    = "X-ClawBench-App-Token"
	headerProject  = "X-ClawBench-Project"
	headerPlatform = "X-ClawBench-Platform"
)

type Todo struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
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
	mux.HandleFunc("DELETE /api/todos/{id}", handleDelete)
	mux.HandleFunc("POST /api/notify", handleNotify)
	mux.HandleFunc("POST /api/chat/inject", handleInject)

	addr := "127.0.0.1:" + port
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
	err = callPlatform(r, "/api/apps/_notify", map[string]any{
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
	err = callPlatform(r, "/api/apps/_chat/inject", map[string]any{
		"payload": map[string]any{"text": text},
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

func storeFor(r *http.Request) (*store, error) {
	ws := strings.TrimSpace(os.Getenv("APP_WORKSPACE"))
	if ws == "" {
		return nil, fmt.Errorf("APP_WORKSPACE is not set")
	}
	project := strings.TrimSpace(r.Header.Get(headerProject))
	name := "todos.json"
	if project != "" {
		sum := sha1.Sum([]byte(project))
		name = "todos-" + hex.EncodeToString(sum[:6]) + ".json"
	}
	path := filepath.Join(ws, name)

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

func callPlatform(r *http.Request, path string, body any) error {
	base := strings.TrimSpace(r.Header.Get(headerPlatform))
	token := strings.TrimSpace(r.Header.Get(headerToken))
	if base == "" || token == "" {
		return fmt.Errorf("platform headers are missing")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+path, strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerToken, token)
	if project := strings.TrimSpace(r.Header.Get(headerProject)); project != "" {
		req.Header.Set(headerProject, project)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("platform returned %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
