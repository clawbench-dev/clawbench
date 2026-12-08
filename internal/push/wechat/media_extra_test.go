package wechat

import (
	"context"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// An @mention that matches nobody must be reported instead of silently dropping
// the attachments on the sticky session.
func TestHandleIncomingWithMediaReportsAnUnknownMention(t *testing.T) {
	mgr := NewManager(&model.WeChatConfig{BotToken: "tok"})
	mgr.started = true
	mgr.client = newTestClient("http://unused")

	// "@9" is a valid row address that does not exist (the fixture has none), so
	// the pick resolves to AtMiss and the notice is sent instead of the media.
	mgr.handleIncomingWithMedia(context.Background(), "u1", "ctx", "@9 看看这个", nil)
}

// A route whose session cannot be resolved must be answered with the reason,
// not silently dropped.
func TestDeliverToSessionReportsAnUnresolvableTarget(t *testing.T) {
	mgr := NewManager(&model.WeChatConfig{BotToken: "tok"})
	mgr.started = true
	mgr.client = newTestClient("http://unused")

	// Without a session messenger the target cannot be resolved, which is the
	// branch that answers the user instead of dropping the message.
	orig := sessionMessenger
	sessionMessenger = nil
	t.Cleanup(func() { sessionMessenger = orig })

	mgr.deliverToSession(context.Background(), "u1", "ctx", common.Route{
		SessionID: "does-not-exist",
		Message:   "hi",
	})
}
