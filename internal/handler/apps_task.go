//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"clawbench/internal/apphost"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// 应用自己注册的定时任务。
//
// # 为什么要给
//
// 应用能跑脚本（`script.run`），但那只在有人点的时候跑。真正有用的形态是
// "每天早上抓一次数据"、"每小时清一次自己目录里的旧文件"——这需要没人看着也能跑。
//
// # 为什么要收两条硬约束
//
//  1. **只能跑自己的脚本，不能提交 AI 指令**。定时任务在没人看着的时候触发，
//     如果能调 AI，就是在替用户花钱而用户不知道什么时候花、花了多少。所以
//     应用建的任务里 `prompt` 必须是空的，写了直接拒。想做 AI 那一步，让用户
//     自己在任务界面里配——那时他看得见成本。
//  2. **只能看和管自己的任务**。任务表加了 `app_id`，应用的列表查询永远带上它，
//     别处建的任务在它眼里不存在。
//
// 这两条是**能力边界**，不是"建议"：前者在创建时校验，后者在每个入口按 app_id
// 过滤，两处都不依赖调用方自觉。
//
// 注意第三条不属于能力边界：任务脚本的工作目录是应用的 workspace，但那只是
// **起点不是沙箱**——脚本以服务进程权限运行，一句 `cd ../..` 就能离开。

// appTaskMaxScript 是一段任务脚本的长度上限。
//
// 与 `script.run` 的上限一致：同一件事在两处不该有两个限制。任务脚本还要存进
// 数据库，过长会让整行变大，所以更该设限而不是更松。
const appTaskMaxScript = appScriptMaxScript

// ServeAppTaskList 处理 POST /api/apps/_task/list：只列这个应用自己的任务。
func ServeAppTaskList(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w, r) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	appID, ok := resolveAppForTask(r, req.AppID)
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	if !requireAppCapability(w, appID, apphost.CapabilityTaskWrite) {
		return
	}
	serveAppTaskList(w, r, appID)
}

func serveAppTaskList(w http.ResponseWriter, r *http.Request, appID string) {
	tasks, err := service.ListTasksByAppID(appID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot list tasks"})
		return
	}
	if tasks == nil {
		tasks = []*model.ScheduledTask{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// ServeAppTaskCreate 处理 POST /api/apps/_task：注册一个只跑脚本的定时任务。
func ServeAppTaskCreate(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w, r) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	appID, ok := resolveAppForTask(r, req.AppID)
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	// 清单里没声明 task.write 就不许建任务——白名单，不是黑名单。
	if !requireAppCapability(w, appID, apphost.CapabilityTaskWrite) {
		return
	}
	serveAppTaskCreate(w, r, appID, req.Payload)
}

func serveAppTaskCreate(w http.ResponseWriter, r *http.Request, appID string, payload json.RawMessage) {
	var p struct {
		Name    string `json:"name"`
		Cron    string `json:"cron"`
		Script  string `json:"script"`
		Timeout int    `json:"timeout"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}

	p.Name = strings.TrimSpace(p.Name)
	p.Script = strings.TrimSpace(p.Script)
	if p.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if p.Cron == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cron is required"})
		return
	}
	if p.Script == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "script is required: app-created tasks may only run a script",
		})
		return
	}
	if len(p.Script) > appTaskMaxScript {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "script is too long"})
		return
	}

	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no project selected"})
		return
	}

	if service.GlobalScheduler == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduler is not running"})
		return
	}

	task := &model.ScheduledTask{
		ProjectPath: projectPath,
		Name:        p.Name,
		CronExpr:    p.Cron,
		Script:      p.Script,
		// Prompt 刻意留空：这是"只能跑脚本"的落点。AddTask 会照常建任务，
		// 触发时脚本退出码决定跳过还是继续；因为 prompt 为空，即使脚本放行
		// 也没有可跑的 AI 回合。
		Prompt:        "",
		AgentID:       "",
		ScriptTimeout: p.Timeout,
		AppID:         appID,
		RepeatMode:    "unlimited",
		Status:        "active",
	}

	if err := service.GlobalScheduler.AddTask(task); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

// ServeAppTaskDelete 处理 POST /api/apps/_task/delete：只删自己的任务。
func ServeAppTaskDelete(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w, r) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	appID, ok := resolveAppForTask(r, req.AppID)
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	if !requireAppCapability(w, appID, apphost.CapabilityTaskWrite) {
		return
	}
	serveAppTaskDelete(w, r, appID, req.Payload)
}

func serveAppTaskDelete(w http.ResponseWriter, r *http.Request, appID string, payload json.RawMessage) {
	var p struct {
		ID int64 `json:"id"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	if p.ID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}

	// 先确认这条任务确实是这个应用的。不确认的话，任何应用都能按 id 删掉用户的
	// 任务——id 是自增的，猜起来毫无难度。
	owner, err := service.TaskAppID(p.ID)
	if err != nil {
		// 读不到和"没有这条"是两件事：数据库没准备好时报 500，否则用户会
		// 以为任务被删掉了。
		if !store.DBReady() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database is not ready"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
		return
	}
	if owner != appID {
		// 别人的任务在它眼里就是不存在，不说"这是别人的"——那等于告诉它
		// 某个 id 上有任务。
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
		return
	}

	if service.GlobalScheduler == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduler is not running"})
		return
	}
	service.GlobalScheduler.RemoveTask(p.ID)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": p.ID})
}

// resolveAppForTask 确认"这次调用确实是这个应用本人"。
//
// 走的是和 `script.run` 同一套判断：平台能力接口既可能被浏览器直接调（有登录态、
// 路径里带 app id），也可能被应用后端调（只有令牌）。凭令牌进来的请求，令牌里
// 写着它是谁，所以不能再信任路径里的 id——两者不一致时以令牌为准，否则应用 A
// 能拿自己的令牌去操作应用 B 的任务。
func resolveAppForTask(r *http.Request, pathAppID string) (string, bool) {
	if id, _, ok := appTokenIdentity(r); ok {
		return id, true
	}
	return pathAppID, pathAppID != ""
}
