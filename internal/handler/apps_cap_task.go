package handler

import (
	"net/http"

	"clawbench/internal/apphost"
)

// appTaskMaxScript 是一个任务脚本的长度上限。
const appTaskMaxScript = 64 << 10

// ServeAppTaskCreate 处理 POST /api/apps/_task：注册一个只跑脚本的定时任务。
func ServeAppTaskCreate(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityTaskWrite)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}
