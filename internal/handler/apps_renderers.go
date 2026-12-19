package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/apphost"
	"clawbench/internal/cardkit"
	"clawbench/internal/service"
)

const (
	errNoProjectSelected = "no project selected"
	errCardTaskNotFound  = "task not found"
)

// rendererCardEntry 是统一清单里的一条卡片渲染：cardkit.Spec 的全部字段
// （字段名一个不改，前端现有索引逻辑吃的就是这些）加上 binding。
//
// 嵌入是匿名的，encoding/json 会把 Spec 的字段平铺到同一层。
type rendererCardEntry struct {
	Binding string `json:"binding"`
	cardkit.Spec
}

// rendererToolEntry 是统一清单里的一条工具渲染。
type rendererToolEntry struct {
	Binding      string `json:"binding"`
	App          string `json:"app"`
	Presentation string `json:"presentation"`
	Entry        string `json:"entry"`
	Version      string `json:"version,omitempty"`
}

// ServeAppRenderers 返回卡片与工具渲染的统一清单。
//
// 它是卡片与工具渲染清单的**唯一入口**：卡片来自 cardkit.All()（已装应用
// 与平台内置表，内置那条的 app 是 "builtin"），工具来自已装应用的
// toolRenderers[]。前端按 binding（card:<tag> / tool:<server>/<tool>）索引，
// 据此选模块与呈现方式。随应用的安装/删除变化，所以是运行时数据而不是
// 编译期常量。
func ServeAppRenderers(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireAppHost(w) {
		return
	}
	cards := cardkit.All()
	renderers := make([]any, 0, len(cards))
	for _, s := range cards {
		renderers = append(renderers, rendererCardEntry{Binding: apphost.CardBinding(s.Tag), Spec: s})
	}
	for _, tr := range appHost.Registry.ToolRenderers() {
		renderers = append(renderers, rendererToolEntry{
			Binding:      apphost.ToolBinding(tr.Server, tr.Tool),
			App:          tr.App,
			Presentation: tr.Presentation,
			Entry:        tr.Entry,
			Version:      tr.Version,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"renderers": renderers})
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
