package dingtalk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

// emotionStub serves the reaction API, recording the last payload and
// answering with the given status.
func emotionStub(t *testing.T, status int) func() map[string]any {
	t.Helper()
	var mu sync.Mutex
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		last = payload
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	orig := dingtalkEmotionReplyURL
	dingtalkEmotionReplyURL = srv.URL
	t.Cleanup(func() {
		dingtalkEmotionReplyURL = orig
		srv.Close()
	})
	return func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func emotionData() *chatbot.BotCallbackDataModel {
	return &chatbot.BotCallbackDataModel{
		MsgId:          "msg-1",
		ConversationId: "conv-1",
		RobotCode:      "robot-1",
	}
}

func TestAddReceivedEmotion_Payload(t *testing.T) {
	last := emotionStub(t, http.StatusOK)
	mgr := stubManager()

	if !mgr.addReceivedEmotion(context.Background(), emotionData()) {
		t.Fatal("expected reaction to succeed against the stub")
	}

	payload := last()
	if payload == nil {
		t.Fatal("no emotion payload was posted")
	}
	if payload["robotCode"] != "robot-1" || payload["openMsgId"] != "msg-1" || payload["openConversationId"] != "conv-1" {
		t.Errorf("routing fields wrong: %v", payload)
	}
	if payload["emotionType"] != float64(2) {
		t.Errorf("emotionType = %v, want 2", payload["emotionType"])
	}
	text, _ := payload["textEmotion"].(map[string]any)
	if text == nil || text["emotionId"] != "2659900" || text["backgroundId"] != "im_bg_1" {
		t.Errorf("textEmotion wrong: %v", payload["textEmotion"])
	}
	if text != nil && text["text"] != common.T("PushAckEmotion") {
		t.Errorf("reaction text = %v, want %q", text["text"], common.T("PushAckEmotion"))
	}
}

func TestAddReceivedEmotion_HTTPFailureIsFalse(t *testing.T) {
	emotionStub(t, http.StatusInternalServerError)
	mgr := stubManager()

	if mgr.addReceivedEmotion(context.Background(), emotionData()) {
		t.Error("expected false when the API rejects the reaction")
	}
}

func TestAddReceivedEmotion_Guards(t *testing.T) {
	called := emotionStub(t, http.StatusOK)

	// Missing message identity can never be reacted to.
	mgr := stubManager()
	if mgr.addReceivedEmotion(context.Background(), &chatbot.BotCallbackDataModel{ConversationId: "c"}) {
		t.Error("empty MsgId must return false")
	}
	if mgr.addReceivedEmotion(context.Background(), nil) {
		t.Error("nil data must return false")
	}
	// A zero-value manager (no credentials, no HTTP client) must degrade to
	// the markdown receipt instead of panicking or reaching the network.
	zero := &Manager{}
	if zero.addReceivedEmotion(context.Background(), emotionData()) {
		t.Error("unconfigured manager must return false")
	}
	if called() != nil {
		t.Error("guarded calls must not hit the API")
	}
}

// webhookCounter records how often ChatbotReplier was invoked.
func webhookCounter(t *testing.T) (*httptest.Server, func() int, func() []byte) {
	t.Helper()
	var mu sync.Mutex
	var hits int
	var lastBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits++
		lastBody = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() int {
			mu.Lock()
			defer mu.Unlock()
			return hits
		}, func() []byte {
			mu.Lock()
			defer mu.Unlock()
			return lastBody
		}
}

func TestReplyAck_ReactionSuppressesMarkdown(t *testing.T) {
	emotionStub(t, http.StatusOK)
	webhook, hits, _ := webhookCounter(t)
	mgr := stubManager()

	data := emotionData()
	data.SessionWebhook = webhook.URL
	mgr.replyAck(context.Background(), data, "s1", "标题", "")

	if hits() != 0 {
		t.Error("a successful reaction must not also send a markdown receipt")
	}
}

func TestReplyAck_FallsBackToMarkdown(t *testing.T) {
	emotionStub(t, http.StatusInternalServerError)
	webhook, hits, last := webhookCounter(t)
	mgr := stubManager()

	data := emotionData()
	data.SessionWebhook = webhook.URL
	mgr.replyAck(context.Background(), data, "s1", "标题", "")

	if hits() == 0 {
		t.Fatal("a failed reaction must fall back to the markdown receipt")
	}
	if body := string(last()); !strings.Contains(body, common.T("PushAckProcessing")) {
		t.Errorf("fallback receipt missing processing line: %s", body)
	}
}

func TestReplyAck_WarningsAlwaysUseMarkdown(t *testing.T) {
	emotionStub(t, http.StatusOK)
	webhook, hits, last := webhookCounter(t)
	mgr := stubManager()

	data := emotionData()
	data.SessionWebhook = webhook.URL
	mgr.replyAck(context.Background(), data, "s1", "标题", "附件下载失败：a.png")

	if hits() == 0 {
		t.Fatal("warnings must stay visible in a real message")
	}
	if body := string(last()); !strings.Contains(body, "a.png") {
		t.Errorf("warning text missing: %s", body)
	}
}
