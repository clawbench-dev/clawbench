package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/cardkit"
	"clawbench/internal/service"
)

const (
	errNoProjectSelected = "no project selected"
	errCardTaskNotFound  = "task not found"
)

// ServeAppCards 返回当前安装的卡片类型。
//
// 前端在渲染卡片块之前需要知道"这个标签由哪个应用画、预留多高"。这份清单
// 来自应用清单，随应用的安装/删除变化，所以是运行时数据而不是编译期常量。
func ServeAppCards(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireAppHost(w) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cardkit.All()})
}

// serveInvokeCardRead 读一张只带 id 的卡片背后的数据。
//
// 应用只能读"这张卡指向的记录"，而且必须是当前项目的记录：卡片内容是模型
// 写的，模型可以写任意 id；没有这道校验，一张卡就能把别的项目的任务读出来。
func serveCardRead(c *appCall, projectPath, cardName, cardID string) {
	w := c.Response
	if strings.TrimSpace(projectPath) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: errNoProjectSelected})
		return
	}

	card, id := strings.TrimSpace(cardName), strings.TrimSpace(cardID)
	if card == "" || id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "card and id are required"})
		return
	}

	switch strings.ToLower(card) {
	case "scheduled-task":
		num, err := strconv.ParseInt(id, 10, 64)
		if err != nil || num <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "id must be a positive integer"})
			return
		}
		task, err := service.GetTaskByID(num)
		if err != nil {
			slog.Warn("card.read: task lookup failed", "id", num, "err", err.Error())
			writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errCardTaskNotFound})
			return
		}
		// 不属于当前项目一律按"不存在"回答：区分 403/404 会告诉调用方
		// "这个 id 存在，只是不归你"，这本身就是信息泄露。
		if task.ProjectPath != projectPath {
			writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errCardTaskNotFound})
			return
		}
		writeJSON(w, http.StatusOK, task)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "unknown card source"})
	}
}
