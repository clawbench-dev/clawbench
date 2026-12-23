//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"clawbench/internal/apphost"
	"clawbench/internal/livenotes"
)

// 应用 → 平台的一次性问答。
//
// # 为什么需要它
//
// 项目里所有调用 AI 的路径都要先有一个会话：`/api/ai/chat`、`/api/ai/queue`、
// 旁路提问都要求 `session_id`，也就是要在项目下拉一行 `chat_sessions`。对一个
// "帮我总结这段，别记进我的对话历史"的应用来说，这个前提是错的——它只想要一次
// 答案，不想要一条会话记录。
//
// 所以这里不写 `chat_history`、不建会话、不碰运行态。代价是没有流式、没有工具、
// 没有多轮：要这些就走会话那条路。
//
// # 与 /btw 的区别
//
// btw 的语义是"就当前这场会话再问一句"：它读会话上下文、结果挂在那场会话下面、
// 要写 btw_questions 表。这里恰恰相反——不带上下文、不落任何表。两者只是都调
// 同一个通用辅助模型，不是同一件事，所以没有复用 AnswerBtwQuestion。

const (
	// appAskMaxPrompt 是单次提问的字符上限。设限的理由不是省钱，而是让"我传了
	// 一整个目录进来"这种事在边界上就失败，而不是在后台悄悄截断。
	appAskMaxPrompt = 200_000
	// appAskTimeout 是一次问答的整体超时。应用在界面上等结果，超过这个时间
	// 用户已经以为坏了，继续等没有意义。
	appAskTimeout = 120 * time.Second
)

// ServeAppAsk 处理 POST /api/apps/_ask：一句话进，一段话出。
//
// 身份、能力声明与项目由 newBackendCall 统一确认；执行见 execAIAsk。
func ServeAppAsk(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	tokenID, _, hasToken := appTokenIdentity(r)
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	if hasToken && req.AppID == "" {
		req.AppID = tokenID
	}

	var body struct {
		Prompt string `json:"prompt"`
		Stream bool   `json:"stream"`
	}
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &body); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityAIAsk)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// writeAskError 把一次问答的失败翻成对调用方有意义的状态码。
//
// 两条路（平台直连的 /_ask 和纯前端代发的 /invoke）共用它：以前只有前者映射
// 了"没配模型"，后者一律 500，同一件事在界面上一会儿说"没配模型"、一会儿说
// "服务器错误"——用户无从判断该改配置还是重试。
func writeAskError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, livenotes.ErrSummaryModelNotConfigured):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SummaryModelNotConfigured")
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{
			"error": "the model did not answer in time",
		})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
}
