package dingtalk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/push/common"

	"clawbench/internal/model"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

func TestMarkInboundSeen_DedupesSameID(t *testing.T) {
	resetInboundSeenForTest()
	if !markInboundSeen("msg-1") {
		t.Fatal("first sighting must be accepted")
	}
	if markInboundSeen("msg-1") {
		t.Fatal("a redelivered frame must be rejected")
	}
	if !markInboundSeen("msg-2") {
		t.Fatal("a different id must be accepted")
	}
}

// A frame with no id cannot be deduped on, so dropping it would lose a real
// message to solve a problem only identified frames can cause.
func TestMarkInboundSeen_EmptyIDAlwaysAccepted(t *testing.T) {
	resetInboundSeenForTest()
	for i := 0; i < 3; i++ {
		if !markInboundSeen("") {
			t.Fatal("an unnamed frame must always be accepted")
		}
	}
}

func TestMarkInboundSeen_EvictsOldest(t *testing.T) {
	resetInboundSeenForTest()
	for i := 0; i < inboundSeenCap+5; i++ {
		markInboundSeen(fmt.Sprintf("msg-%d", i))
	}
	// The oldest fell out of the window, so it is new again; a recent one is not.
	if !markInboundSeen("msg-0") {
		t.Fatal("an id evicted from the window must be accepted again")
	}
	if markInboundSeen(fmt.Sprintf("msg-%d", inboundSeenCap+4)) {
		t.Fatal("a recent id must still be deduped")
	}
}

// One failed attempt must not swallow the message: releasing the id lets the
// duplicate that is already in flight be processed.
func TestUnmarkInboundSeen_AllowsRetry(t *testing.T) {
	resetInboundSeenForTest()
	markInboundSeen("msg-1")
	unmarkInboundSeen("msg-1")
	if !markInboundSeen("msg-1") {
		t.Fatal("after release the frame must be accepted again")
	}
	if len(inboundSeen.order) != 1 {
		t.Fatalf("order = %v, want the id exactly once", inboundSeen.order)
	}
}

// The redelivery DingTalk actually sends must not reach the session twice.
func TestOnChatBotMessage_RedeliveredFrameIsIgnored(t *testing.T) {
	resetInboundSeenForTest()
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sent := 0
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: "s1", Title: "S", ProjectPath: "/p"}},
		SendMessageFn: func(string, string, []model.FileEntry) error {
			sent++
			return nil
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		MsgId:            "msg-dup-1",
		Text:             chatbot.BotCallbackDataTextModel{Content: "/status"},
	}

	mgr := &Manager{}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	first := sent
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if sent != first {
		t.Fatalf("the redelivered frame was acted on again (%d -> %d sends)", first, sent)
	}
}

// An unsupported frame is released, so a user who resends it is not answered
// with silence the second time.
func TestOnChatBotMessage_UnsupportedFrameReleasesID(t *testing.T) {
	resetInboundSeenForTest()
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		MsgId:            "msg-unsupported",
		Msgtype:          "audio",
	}

	mgr := &Manager{}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unsupported frame: %v", err)
	}
	if strings.TrimSpace(data.Text.Content) == "" {
		// The frame carried no text and no media, so it took the release path.
		if !markInboundSeen(data.MsgId) {
			t.Fatal("an unsupported frame must be released so a resend is answered")
		}
	}
}
