package dingtalk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
)

// webhookStub records the text bodies the bot posts back to a session webhook.
func webhookStub(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var texts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		content, _ := payload["content"].(string)
		if content == "" {
			content = string(body)
		}
		mu.Lock()
		texts = append(texts, content)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), texts...)
	}
}

// resetInboundSeen empties the process-global msgId ledger. Tests that assert on
// it (or that feed a frame through the dedupe gate) need a known starting point:
// the ledger outlives one test, and with -count>1 even one test's own ids come
// back as "redeliveries".
func resetInboundSeen() {
	inboundSeen.mu.Lock()
	inboundSeen.ids = map[string]struct{}{}
	inboundSeen.order = nil
	inboundSeen.mu.Unlock()
}

func guardManager(t *testing.T) *Manager {
	t.Helper()
	origDB := db
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "staff123"}}}
	t.Cleanup(func() { db = origDB })
	// Registered after the restore, so it runs before it (cleanups are LIFO).
	t.Cleanup(func() {
		waitInboundWork(t)
		waitStreamFrames(t)
	})
	return NewManager(&model.DingTalkConfig{AppKey: "robot-k", AppSecret: "s"})
}

// msgSeq keeps every test's msgId distinct: inboundSeen is a package global, so
// a literal id that survives one -count run reads as a redelivery in the next.
var msgSeq atomic.Int64

func uniqueMsgID(prefix string) string {
	return prefix + "-" + strconv.FormatInt(msgSeq.Add(1), 10)
}

func frameData(msgID, text, webhook string) map[string]any {
	return map[string]any{
		"msgId":            msgID,
		"robotCode":        "robot-k",
		"conversationType": "1",
		"senderStaffId":    "staff123",
		"senderNick":       "TestUser",
		"conversationId":   "conv1",
		"msgtype":          "text",
		"sessionWebhook":   webhook,
		"text":             map[string]any{"content": text},
	}
}

// The frame must be acknowledged before the turn runs: DingTalk re-sends
// anything it gets no answer for, and a turn takes seconds. The msgId ledger is
// what turns the redelivery that still arrives into a no-op.
func TestOnChatBotFrame_AcksFirstAndDedupesMsgID(t *testing.T) {
	mgr := guardManager(t)
	resetInboundSeen()
	hook, texts := webhookStub(t)
	origSend := dingtalkRobotSendURL
	dingtalkRobotSendURL = hook.URL
	t.Cleanup(func() { dingtalkRobotSendURL = origSend })

	raw, _ := json.Marshal(frameData(uniqueMsgID("msg-dup"), "/help", hook.URL))
	df := &payload.DataFrame{Data: string(raw)}

	if _, err := mgr.onChatBotFrame(context.Background(), df); err != nil {
		t.Fatalf("frame ack: %v", err)
	}
	waitFor(t, func() bool { return len(texts()) >= 1 }, "help reply after the ack")

	// The same msgId arriving again (a redelivery) must not answer twice. The
	// ledger check is synchronous, so no worker can be in flight after this
	// call; draining inboundWork makes the count final without a sleep, which a
	// loaded machine can lose.
	before := len(texts())
	if _, err := mgr.onChatBotFrame(context.Background(), df); err != nil {
		t.Fatalf("duplicate frame: %v", err)
	}
	waitInboundWork(t)
	if got := len(texts()); got != before {
		t.Errorf("a redelivered msgId must be dropped, replies went %d → %d", before, got)
	}
}

func TestMarkInboundSeenEvictsOldest(t *testing.T) {
	resetInboundSeen()
	t.Cleanup(resetInboundSeen)
	for i := 0; i < inboundSeenCap+50; i++ {
		if !markInboundSeen("id-" + strconv.Itoa(i)) {
			t.Fatalf("id-%d rejected on first sight", i)
		}
	}
	if markInboundSeen("id-" + strconv.Itoa(inboundSeenCap+10)) {
		t.Error("a remembered id must be reported as a duplicate")
	}
	// The window holds the newest inboundSeenCap ids: the oldest ones rolled off.
	if !markInboundSeen("id-0") {
		t.Error("the oldest id should have been evicted")
	}
	if len(inboundSeen.ids) != inboundSeenCap {
		t.Errorf("ledger size = %d, want %d", len(inboundSeen.ids), inboundSeenCap)
	}
}

// A frame naming another robot is not ours to answer.
func TestInbound_ForeignRobotCodeIgnored(t *testing.T) {
	mgr := guardManager(t)
	hook, texts := webhookStub(t)

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		ConversationId:   "conv1",
		Msgtype:          "text",
		RobotCode:        "someone-elses-bot",
		SessionWebhook:   hook.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}
	if _, err := mgr.inbound(context.Background(), data, &inboundTextModel{Content: "hello"}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if got := texts(); len(got) != 0 {
		t.Errorf("a frame for another robot must be dropped silently, got %v", got)
	}
}

// Qoder answers an unread slash word instead of opening an agent turn for it.
func TestInbound_UnknownCommandRefused(t *testing.T) {
	mgr := guardManager(t)
	hook, texts := webhookStub(t)

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		ConversationId:   "conv1",
		Msgtype:          "text",
		SessionWebhook:   hook.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/frobnicate me"},
	}
	mgr.handleIncomingText(context.Background(), data,
		chatScope{staffID: "staff123"}, "/frobnicate me", nil)

	got := texts()
	if len(got) != 1 {
		t.Fatalf("an unknown command must answer once, got %d replies %v", len(got), got)
	}
	want := common.T("PushUnknownCommand", map[string]any{common.TemplateCommand: "/frobnicate"})
	if !strings.Contains(got[0], want) {
		t.Errorf("reply must be the shared unknown-command text %q, got %q", want, got[0])
	}
}

// A blank text message is Qoder's empty_content path: accepted, dropped, and no
// fake "unsupported message type" error sent back.
func TestInbound_EmptyTextIsSilent(t *testing.T) {
	mgr := guardManager(t)
	hook, texts := webhookStub(t)

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		ConversationId:   "conv1",
		Msgtype:          "text",
		SessionWebhook:   hook.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "   "},
	}
	if _, err := mgr.inbound(context.Background(), data, &inboundTextModel{Content: "   "}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if got := texts(); len(got) != 0 {
		t.Errorf("a blank message must not be told its type is unsupported, got %v", got)
	}
}

// An audio/video/unknown fragment inside a richText message makes the whole
// message unsupported rather than a half-delivered one.
func TestParseRichText_UnknownFragmentRejectsMessage(t *testing.T) {
	text, codes, ok := parseRichText(map[string]any{
		"richText": []any{
			map[string]any{"text": "看这个"},
			map[string]any{"type": "video", "downloadCode": "vid-1"},
		},
	})
	if ok || text != "" || len(codes) != 0 {
		t.Errorf("unknown fragment type = (%q, %v, %v), want rejected", text, codes, ok)
	}

	text, codes, ok = parseRichText(map[string]any{
		"richText": []any{
			map[string]any{"text": "看这个"},
			map[string]any{"type": "picture", "downloadCode": "pic-1"},
		},
	})
	if !ok || text != "看这个" || len(codes) != 1 {
		t.Errorf("picture fragment = (%q, %v, %v), want accepted", text, codes, ok)
	}
}

// A command that takes no argument must answer with its usage line, not run and
// not go quiet: Qoder's rule (channel.mjs:72563). Forwarding it to a session
// instead would spend a real agent turn on a typo.
func TestInbound_CommandUsageRefused(t *testing.T) {
	mgr := guardManager(t)
	hook, texts := webhookStub(t)

	for _, text := range []string{"/ls 2", "/help me", "/unbind now", "/pending xyz"} {
		data := &chatbot.BotCallbackDataModel{
			ConversationType: "1",
			SenderStaffId:    "staff123",
			ConversationId:   "conv1",
			Msgtype:          "text",
			SessionWebhook:   hook.URL,
			Text:             chatbot.BotCallbackDataTextModel{Content: text},
		}
		mgr.handleIncomingText(context.Background(), data, chatScope{staffID: "staff123"}, text, nil)
	}

	got := texts()
	if len(got) != 4 {
		t.Fatalf("each misuse must answer once, got %d replies %v", len(got), got)
	}
	for i, text := range []string{"/ls", "/help", "/unbind", "/pending"} {
		want := common.T("PushCommandUsage", map[string]any{common.TemplateCommand: text})
		if !strings.Contains(got[i], want) {
			t.Errorf("reply %d must be the usage line %q, got %q", i, want, got[i])
		}
	}
}
