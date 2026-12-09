package mcpserver

import (
	"encoding/json"
	"net/http"

	"clawbench/internal/model"
)

// maxToolsBody 是 PUT /api/mcp/tools 请求体上限。33 个工具名撑死几 KB。
const maxToolsBody = 256 << 10

// ServeTools 处理 GET / PUT /api/mcp/tools：工具级开关的读写。
//
// 路由走普通登录态（浏览器调用）。它**只控制「暴不暴露」**：把 delete_task
// 勾上也不会放宽执行时的确认——危险动作仍由 internal/confirm 强制弹窗。
//
// 配置变化后需要重连（新会话）才生效：MCP 子进程在启动时读一次开关，
// SDK 也会在会话内缓存工具列表，这里不做热更新。
func ServeTools(w http.ResponseWriter, r *http.Request) {
	dataDir := model.DataDir
	if dataDir == "" {
		writeJSONError(w, http.StatusInternalServerError, "数据目录未初始化")
		return
	}

	switch r.Method {
	case http.MethodGet:
		enabled, err := LoadEnabled(dataDir)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ToolsPayload(enabled))

	case http.MethodPut:
		var req struct {
			Enabled []string `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxToolsBody)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "请求体不合法: "+err.Error())
			return
		}
		// nil 与空数组是两回事：{"enabled":[]} 表示「一个都不开」，
		// 缺字段则说明调用方写错了，不能当成清空。
		if req.Enabled == nil {
			writeJSONError(w, http.StatusBadRequest, "缺少 enabled 字段")
			return
		}
		if err := SaveEnabled(dataDir, req.Enabled); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		enabled, err := LoadEnabled(dataDir)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ToolsPayload(enabled))

	default:
		w.Header().Set("Allow", "GET, PUT")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg, "code": status})
}
