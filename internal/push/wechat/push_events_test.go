package wechat

import (
	"strings"
	"testing"

	"clawbench/internal/push/common"
)

// pushedTexts returns the plain-text bodies the fake iLink endpoint received.
func pushedTexts(bodies []map[string]any) []string {
	out := make([]string, 0, len(bodies))
	for _, b := range bodies {
		out = append(out, textOf(b))
	}
	return out
}

// Every session terminal state has its own wording: a cancelled run must not be
// reported as completed, and a waiting card must announce itself.
func TestPushSessionEvent_CoversEveryStatus(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"completed", "PushSessionCompleted"},
		{"cancelled", "PushSessionCancelled"},
		{"card_pending", "PushActionRequired"},
	}

	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			defer setupPushMode("wechat")()
			startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})
			mgr, bodies := newSendServer(t, `{"ret":0}`)
			SetManager(mgr)

			if !PushSessionEvent("abcdef12", tc.status, "会话", "预览", "/p", "", "") {
				t.Fatalf("%s must be delivered", tc.status)
			}
			texts := pushedTexts(*bodies)
			if len(texts) != 1 {
				t.Fatalf("want one message, got %d", len(texts))
			}
			if !strings.Contains(texts[0], common.T(tc.want)) {
				t.Fatalf("body %q must carry %s", texts[0], tc.want)
			}
		})
	}
}

// 待确认卡的提示带卡片标题与详情，并让用户回应用里确认——IM 里答不了这张卡，
// 所以正文里没有回复命令。
func TestPushSessionEvent_CardPendingPromptCarriesTitleAndDetail(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})
	mgr, bodies := newSendServer(t, `{"ret":0}`)
	SetManager(mgr)

	if !PushSessionEvent("abcdef1234567890", "card_pending", "会话", "", "/p", "删除任务", "任务「每日备份」") {
		t.Fatal("card pending prompt must be delivered")
	}

	texts := pushedTexts(*bodies)
	if len(texts) != 1 {
		t.Fatalf("want one message, got %d", len(texts))
	}
	for _, want := range []string{"删除任务", "任务「每日备份」", common.T("PushOpenAppHint")} {
		if !strings.Contains(texts[0], want) {
			t.Fatalf("body %q must carry %q", texts[0], want)
		}
	}
}

func TestPushTaskEvent_CoversEveryStatus(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"running", "PushTaskStarted"},
		{"completed", "PushTaskCompleted"},
		{"failed", "PushTaskFailed"},
		{"cancelled", "PushTaskCancelled"},
	}

	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			defer setupPushMode("wechat")()
			startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})
			mgr, bodies := newSendServer(t, `{"ret":0}`)
			SetManager(mgr)

			if !PushTaskEvent("1", tc.status, "任务", "预览", "/p") {
				t.Fatalf("%s must be delivered", tc.status)
			}
			texts := pushedTexts(*bodies)
			if len(texts) != 1 || !strings.Contains(texts[0], common.T(tc.want)) {
				t.Fatalf("body %v must carry %s", texts, tc.want)
			}
		})
	}
}

// The wording is owned by the service layer; this layer only strips Markdown
// and delivers. A complete message must actually reach the wire.
func TestPushMessage_DeliversCompleteEvents(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})
	mgr, bodies := newSendServer(t, `{"ret":0}`)
	SetManager(mgr)

	if !PushMessage("**标题**", "正文") {
		t.Fatal("a complete message must be delivered")
	}
	if !PushMessage("额度提醒", "已用 80%") {
		t.Fatal("a second complete message must be delivered")
	}

	texts := pushedTexts(*bodies)
	if len(texts) != 2 {
		t.Fatalf("want two messages, got %d", len(texts))
	}
	if !strings.Contains(texts[0], "标题") || strings.Contains(texts[0], "**") {
		t.Fatalf("markdown must be stripped from the title, got %q", texts[0])
	}
}

func TestJoinTitleBody_WithoutTitle(t *testing.T) {
	if got := joinTitleBody("", "**正文**"); got != stripMarkdownForWeChat("**正文**") {
		t.Fatalf("empty title must not leave a blank header, got %q", got)
	}
}
