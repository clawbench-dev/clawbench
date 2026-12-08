package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/apphost"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// 应用 → 平台的一次写入通知。
//
// # 为什么需要它
//
// 通知中心此前只有"读"和"清空"：写入走的是服务内部的 StoreNotification，
// 没有任何 HTTP 入口。所以一个应用想让用户"留个提醒"，唯一的办法是自己再
// 建一套——那就会变成通知中心里看不到、筛选不到、过期不清理的第二套日志。
//
// # 它的边界
//
// 只能写：不能删、不能改、不能读。读走既有的 GET /api/notifications，两者
// 共用同一张表和同一套筛选，用户看到的就是一份日志。
//
// 每次调用带一个 appEventID 作为去重键：同一个事件重发（网络重试、按钮点
// 两次）不会在通知中心留下两条。这与 StoreNotification 的 INSERT OR IGNORE
// 是同一套语义。

const (
	// appNotifyMaxTitle / appNotifyMaxBody 挡住"把一整个文件塞进通知"这种
	// 用法：通知中心是一行行扫的列表，超长的行会让整个列表不可用。
	appNotifyMaxTitle = 200
	appNotifyMaxBody  = 4000
)

// ServeAppNotify 处理 POST /api/apps/_notify。
//
// 身份、能力声明与项目由 newBackendCall 统一确认（浏览器登录态请求不查能力，
// 它可能是平台自己或用户在调），然后交给能力执行器。
func ServeAppNotify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityNotify)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// appNotifyRequest 是通知能力的请求体。
type appNotifyRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// EventID 是去重键，由应用自己生成并保证同一个事件稳定复用。
	// 留空则每次都是一条新记录——允许，但调用方要知道重发会产生多条。
	EventID string `json:"eventId"`
	// EventType 是细分类型（如 "deploy_ok"），界面据此显示图标或颜色。
	EventType string `json:"eventType"`
}

// storeAppNotification 校验并写入一条应用通知。
func storeAppNotification(c *appCall, req appNotifyRequest) error {
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingTitle")
		return nil
	}
	if len(req.Title) > appNotifyMaxTitle || len(req.Body) > appNotifyMaxBody {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return nil
	}
	if req.EventID == "" {
		req.EventID = newAppEventID()
	}

	stored := service.StoreNotification(service.NotificationRecord{
		EventID:   req.EventID,
		Kind:      service.NotificationKindApp,
		EventType: req.EventType,
		Title:     req.Title,
		Body:      req.Body,
		ProjectID: projectIDOfPath(c.ProjectPath),
	})

	// 重复的 eventId 是幂等成功，但不是"又存了一条"：应用据此能区分"第一次"
	// 与"重发"，而用户那边也不会收到第二条同样的提醒。
	writeJSON(c.Response, http.StatusOK, map[string]any{
		"stored":    stored,
		"duplicate": !stored,
		"eventId":   req.EventID,
	})
	return nil
}

// projectIDOfPath 把一个项目路径换成项目整数 id；空路径或查不到时是 0
// （全局哨兵）。
func projectIDOfPath(projectPath string) int64 {
	if strings.TrimSpace(projectPath) == "" {
		return 0
	}
	id, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		return 0
	}
	return id
}

// newAppEventID 是一次写入的去重键。
//
// 用随机值而不是时间戳：两秒内点两次按钮，时间戳可能相同，随机值不会。
// 应用若需要"同一件事只留一条"，应当自己生成稳定的 id 传上来。
func newAppEventID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		// 随机源不可用时不阻塞写入：宁可多一条日志，也不要丢掉用户要留的提醒。
		return "app-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return "app-" + hex.EncodeToString(buf)
}
