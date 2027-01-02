package todo

import (
	"errors"
	"fmt"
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
// Query: project（项目路径，缺省 = 全部项目）、status（open/done/all）、q（搜索词）、
// scope（project/global）、createdBy（manual/ai_auto/ai_assisted）、
// sort（created_desc 默认 / due_asc）。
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
	items, err := listTodos(projectID, todoListQuery{
		Status:    q.Get("status"),
		Q:         q.Get("q"),
		Scope:     q.Get("scope"),
		CreatedBy: q.Get("createdBy"),
		Sort:      q.Get("sort"),
	})
	if err != nil {
		writeTodoErr(w, r, err)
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
		Title     string `json:"title"`
		Detail    string `json:"detail"`
		DueDate   string `json:"dueDate"`
		Scope     string `json:"scope"`
		CreatedBy string `json:"createdBy"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	// scope 缺省 = 项目级（照工作流 / 知识库的新建口径）；global 落 project_id = 0。
	targetProjectID := projectID
	if strings.TrimSpace(req.Scope) != "" {
		pid, scopeErr := scopeProjectID(req.Scope, projectID)
		if scopeErr != nil {
			writeTodoErr(w, r, scopeErr)
			return
		}
		targetProjectID = pid
	}
	createdBy, createdByErr := resolveCreateBy(r, req.CreatedBy)
	if createdByErr != nil {
		writeTodoErr(w, r, createdByErr)
		return
	}
	t, err := createTodo(todoCreate{
		ProjectID: targetProjectID,
		Title:     req.Title,
		Detail:    req.Detail,
		DueDate:   req.DueDate,
		CreatedBy: createdBy,
	})
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonOK: true, jsonTodo: t})
}

// resolveCreateBy 决定这次新建的创建类型。规则只放服务端一处：
//   - 浏览器（人工操作）新建：一律 manual，请求体里传什么都忽略；
//   - AI（带合法 MCP 令牌）新建：必须显式传 created_by，且只能是
//     ai_auto（AI 主动记下）或 ai_assisted（用户要求 AI 建）；漏传或传
//     manual 都拒绝，免得模型把自己的记录标成「用户手动」。
func resolveCreateBy(r *http.Request, raw string) (string, error) {
	if !middleware.IsMCPTokenRequest(r) {
		return createdByManual, nil
	}
	cb := strings.ToLower(strings.TrimSpace(raw))
	if cb != createdByAIAuto && cb != createdByAIAssisted {
		return "", fmt.Errorf("%w: createdBy is required for AI-created todos and must be ai_auto or ai_assisted", errTodoInvalid)
	}
	return cb, nil
}

// ServeTodoByID 处理 /api/todos/{id}：GET 单条 / PATCH 改 / DELETE 删。
func ServeTodoByID(w http.ResponseWriter, r *http.Request) {
	// 待办按项目分开：单条读写一律校验归属，拿不到项目或不是本项目的待办
	// 一律拒绝（照 tasks/workflow 的写法）。
	// 读路径不建项目行（跟通知中心同口径）：从没登记过的项目不可能有待办。
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	// 子动作先判方法，再查项目：非 POST 的 /api/todos/clear-done 应直接 405，
	// 不该因为项目没登记而回一个 404。
	idStr := strings.TrimPrefix(r.URL.Path, "/api/todos/")
	if idStr == clearDonePath && r.Method != http.MethodPost {
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	projectID, known, err := store.ProjectIDByPath(projectPath)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if !known {
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TodoNotFound"))
		return
	}
	if idStr == clearDonePath {
		serveClearDone(w, r, projectID)
		return
	}
	id, ok := parseTodoID(w, r, idStr)
	if !ok {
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
		serveTodoPatch(w, r, id, projectID)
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

// parseTodoID 解析 /api/todos/{id} 里的 id；不合法时写好 400 并返回 false。
func parseTodoID(w http.ResponseWriter, r *http.Request, idStr string) (int64, bool) {
	if idStr == "" || strings.Contains(idStr, "/") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TodoIdInvalid")
		return 0, false
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TodoIdInvalid")
		return 0, false
	}
	return id, true
}

// clearDonePath 是 /api/todos/ 下的「清空已完成」子路径（POST）。
const clearDonePath = "clear-done"

// serveClearDone 处理 POST /api/todos/clear-done：清空当前项目的已完成待办。
// 全局待办（project_id = 0）不动：它们属于所有项目。
func serveClearDone(w http.ResponseWriter, r *http.Request, projectID int64) {
	removed, err := clearDoneTodos(projectID)
	if err != nil {
		writeTodoErr(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonOK: true, jsonRemoved: removed})
}

// loadOwnedTodo 读一条待办并校验它属于请求的项目；不存在写 404、不属于本项目
// 写 403，返回 false 表示已写过响应。
func loadOwnedTodo(w http.ResponseWriter, r *http.Request, id, projectID int64) (*Todo, bool) {
	t, err := getTodo(id)
	if err != nil {
		writeTodoErr(w, r, err)
		return nil, false
	}
	// 全局待办（project_id = 0）哪个项目都能看、能改（跟工作流的全局流程同口径）。
	if t.ProjectID != projectID && t.ProjectID != 0 {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return nil, false
	}
	return t, true
}

func serveTodoPatch(w http.ResponseWriter, r *http.Request, id, projectID int64) {
	// 用指针区分「没传」和「传了空串」（dueDate 传空串 = 清掉截止日期）。
	var req struct {
		Title   *string `json:"title"`
		Detail  *string `json:"detail"`
		Status  *string `json:"status"`
		DueDate *string `json:"dueDate"`
		Scope   *string `json:"scope"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	t, err := updateTodo(id, projectID, todoPatch{
		Title: req.Title, Detail: req.Detail, Status: req.Status, DueDate: req.DueDate,
		Scope: req.Scope,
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
