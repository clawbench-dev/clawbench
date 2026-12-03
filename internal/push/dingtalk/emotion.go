package dingtalk

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

var (
	// dingtalkEmotionReplyURL stamps a text-emoji reaction onto an inbound
	// message (the 👌收到 chip Qoder-style receipts use instead of a separate
	// acknowledgement card).
	dingtalkEmotionReplyURL = "https://api.dingtalk.com/v1.0/robot/emotion/reply"
)

// emotionInFlight caps concurrent reaction calls; DingTalk processes them
// synchronously and a busy bot should drop receipts rather than queue them.
const emotionInFlight = 8

var emotionMu sync.Mutex
var emotionPending int

// addReceivedEmotion posts the "received" text reaction on the user's inbound
// message. Best-effort: false means the caller must fall back to a markdown
// receipt so the user still sees that the message landed.
func (m *Manager) addReceivedEmotion(ctx context.Context, data *chatbot.BotCallbackDataModel) bool {
	if data == nil || data.MsgId == "" || data.ConversationId == "" {
		return false
	}
	// A zero-value manager (tests, partially configured channels) cannot mint
	// a token; fall back to the markdown receipt instead of erroring.
	if m == nil || m.cfg == nil || m.cfg.AppKey == "" || m.httpClient == nil {
		return false
	}
	emotionMu.Lock()
	if emotionPending >= emotionInFlight {
		emotionMu.Unlock()
		return false
	}
	emotionPending++
	emotionMu.Unlock()
	defer func() {
		emotionMu.Lock()
		emotionPending--
		emotionMu.Unlock()
	}()

	label := common.T("PushAckEmotion")
	robotCode := data.RobotCode
	if robotCode == "" {
		robotCode = m.cfg.AppKey
	}
	payload := map[string]any{
		"robotCode":          robotCode,
		"openMsgId":          data.MsgId,
		"openConversationId": data.ConversationId,
		"emotionType":        2,
		"emotionName":        label,
		"textEmotion": map[string]any{
			"emotionId":    "2659900",
			"emotionName":  label,
			"text":         label,
			"backgroundId": "im_bg_1",
		},
	}
	if _, _, err := m.doAuthedJSON(ctx, http.MethodPost, dingtalkEmotionReplyURL, payload); err != nil {
		slog.Debug("dingtalk: received-emotion failed", "error", err, "msg_id", data.MsgId)
		return false
	}
	return true
}
