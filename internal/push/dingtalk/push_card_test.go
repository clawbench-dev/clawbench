package dingtalk

import (
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

func TestPushSessionEvent_CardPendingWithSubscriber(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	// The subscriber list makes sendToAllSubscribers build the markdown body
	// for the card_pending branch (the send itself fails offline).
	PushSessionEvent("s1", "card_pending", "Title", "Preview", "/path", "Bash", "needs approval")
}
