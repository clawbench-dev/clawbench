package todo

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ServeTodos 处理 /api/todos：GET 列表 / POST 新建。
func ServeTodos(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveList(w, r)
	case http.MethodPost:
		serveCreate(w, r)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// serveList 处理 GET /api/todos。
//
// Query: project（项目路径，缺省 = 全部项目）、status（open/done/all）、q（搜索词）。
// 响应里带 openCount（当前项目的未完成数；project 缺省时是全部项目合计）。
func serveList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var projectID int64
	if projectPath := strings.TrimSpace(q.Get("project")); projectPath != "" {
		id, ok, err := store.ProjectIDByPath(projectPath)
		if err != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		if !ok {
			// 未知项目没有待办：返回空列表而不是报错（跟通知中心同口径）。
			httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonItems: []Todo{}, jsonOpenCount: 0})
			return
		}
		projectID = id
	}
	items, err := listTodos(projectID, q.Get("status"), q.Get("q"))
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	open, err := countOpen(projectID)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonItems: items, jsonOpenCount: open})
}

func serveCreate(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	var req struct {
		Title   string `json:"title"`
		Detail  string `json:"detail"`
		DueDate string `json:"dueDate"`
		// 来源消息 id：只有带 MCP 身份的请求（add_todo 的 message_id）才认。
		SourceMessageID int64 `json:"sourceMessageId"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	// 来源会话 / 专家只认 MCP 身份头（令牌校验通过时才算数，见
	// middleware.MCPSessionID）：内置专家的 clawbench_session_id 与外部 CLI 的
	// --session-id 都由网关转成这个头。浏览器请求（没有令牌）填不了来源，
	// 也就不存在伪造。
	srcSession, _ := middleware.MCPSessionID(r)
	srcAgent, _ := middleware.MCPAgentID(r)
	srcMsg := int64(0)
	if srcSession != "" {
		srcMsg = req.SourceMessageID
	}
	t, err := createTodo(todoCreate{
		ProjectID:       projectID,
		Title:           req.Title,
		Detail:          req.Detail,
		DueDate:         req.DueDate,
		SourceSessionID: srcSession,
		SourceMessageID: srcMsg,
		SourceAgentID:   srcAgent,
	})
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonOK: true, jsonTodo: t})
}

// ServeTodoByID 处理 /api/todos/{id}：GET 单条 / PATCH 改 / DELETE 删。
func ServeTodoByID(w http.ResponseWriter, r *http.Request) {
	// 待办按项目分开：单条读写一律校验归属，拿不到项目或不是本项目的待办
	// 一律拒绝（照 tasks/workflow 的写法）。
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	// 读路径不建项目行（跟通知中心同口径）：从没登记过的项目不可能有待办。
	projectID, known, err := store.ProjectIDByPath(projectPath)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if !known {
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TodoNotFound"))
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/todos/")
	if idStr == "" || strings.Contains(idStr, "/") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TodoIdInvalid")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TodoIdInvalid")
		return
	}
	t, ok := loadOwnedTodo(w, r, id, projectID)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		httpx.WriteJSON(w, http.StatusOK, t)
	case http.MethodPatch:
		serveTodoPatch(w, r, id)
	case http.MethodDelete:
		if err := deleteTodo(id); err != nil {
			writeTodoErr(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonOK: true})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// loadOwnedTodo 读一条待办并校验它属于请求的项目；不存在写 404、不属于本项目
// 写 403，返回 false 表示已写过响应。
func loadOwnedTodo(w http.ResponseWriter, r *http.Request, id, projectID int64) (*Todo, bool) {
	t, err := getTodo(id)
	if err != nil {
		writeTodoErr(w, r, err)
		return nil, false
	}
	if t.ProjectID != projectID {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return nil, false
	}
	return t, true
}

func serveTodoPatch(w http.ResponseWriter, r *http.Request, id int64) {
	// 用指针区分「没传」和「传了空串」（dueDate 传空串 = 清掉截止日期）。
	var req struct {
		Title   *string `json:"title"`
		Detail  *string `json:"detail"`
		Status  *string `json:"status"`
		DueDate *string `json:"dueDate"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	t, err := updateTodo(id, todoPatch{
		Title: req.Title, Detail: req.Detail, Status: req.Status, DueDate: req.DueDate,
	})
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonOK: true, jsonTodo: t})
}

func writeTodoErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errTodoNotFound):
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TodoNotFound"))
	case errors.Is(err, errTodoInvalid):
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"error": err.Error(), "code": http.StatusBadRequest,
		})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}
