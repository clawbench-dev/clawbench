package feishu

import (
	"context"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// 飞书真实的图文消息：正文直接放在顶层（没有 zh_cn 外壳）。这条内容是从线上
// 日志里原样抄下来的，曾经被当成「不支持的 post」拒掉。
const realLocalizedPost = `{"title":"","content":[[{"tag":"img","image_key":"img_v3_02186_5fe6b345-743d-4544-83ee-8b5c517ae10g","width":1080,"height":2376}],[{"tag":"text","text":"为什么他回复的消息是对的，但是会显示一个错误的标题？","style":[]}]]}`

func TestParsePost_LocalizedShapeReadsTextAndImage(t *testing.T) {
	text, body, keys, ok := parsePost(realLocalizedPost)
	if !ok {
		t.Fatal("a top-level post must parse; this is the shape Feishu actually sent")
	}
	if !strings.Contains(text, "错误的标题") {
		t.Errorf("text = %q, want the composed body", text)
	}
	if body != text {
		t.Errorf("body = %q, want the same text when there is no title", body)
	}
	if len(keys) != 1 || keys[0] != "img_v3_02186_5fe6b345-743d-4544-83ee-8b5c517ae10g" {
		t.Errorf("image keys = %v, want the embedded image", keys)
	}
}

// 带标题的顶层结构：标题只进 text，不进路由用的 body。
func TestParsePost_LocalizedShapeWithTitle(t *testing.T) {
	text, body, _, ok := parsePost(`{"title":"My Title","content":[[{"tag":"text","text":"@2 看这个"}]]}`)
	if !ok {
		t.Fatal("titled top-level post must parse")
	}
	if text != "My Title\n@2 看这个" {
		t.Errorf("text = %q", text)
	}
	if body != "@2 看这个" {
		t.Errorf("body = %q, want the title-less body so @2 can anchor", body)
	}
}

// 只有标题、没有正文时也不能当作空消息丢掉。
func TestParsePost_EmptyBodyIsNotOk(t *testing.T) {
	if _, _, _, ok := parsePost(`{"title":"x","content":[]}`); ok {
		t.Error("a post with no rows has nothing to read")
	}
	if _, _, _, ok := parsePost(`not json`); ok {
		t.Error("malformed content must not parse")
	}
}

// 端到端：同一条真实消息必须把图和文字当一轮发给会话，而不是回「暂不支持」。
func TestOnMessageReceive_LocalizedPostIsDelivered(t *testing.T) {
	reply := replyCapture(t)
	mediaTestServer(t, "image-bytes")
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky", ProjectPath: project},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.tokens.Seed("test-tenant-token", 2*time.Hour)

	sent := make(chan struct {
		msg   string
		files []model.FileEntry
	}, 1)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(_, msg string, files []model.FileEntry) error {
		sent <- struct {
			msg   string
			files []model.FileEntry
		}{msg, files}
		return nil
	}

	if err := mgr.onMessageReceive(context.TODO(), postEvent(realLocalizedPost)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if !strings.Contains(got.msg, "错误的标题") {
			t.Errorf("message = %q, want the composed text", got.msg)
		}
		if len(got.files) != 1 {
			t.Errorf("files = %d, want the embedded image", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the post was not delivered; reply=%q", waitForReplyText(t, reply))
	}
}

// 回复序号选中会话时，卡片标题不能是「错误」。
func TestOnMessageReceive_PickReplyTitle(t *testing.T) {
	box := replyCapture(t)
	mgr, setCalls := stickyTestEnv(t, "deadbeef-2222-2222-2222-222222222222", stickySessions)
	mgr.tokens.Seed("test-tenant-token", 2*time.Hour)

	if err := mgr.onMessageReceive(context.TODO(), textEvent("/ls")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := mgr.onMessageReceive(context.TODO(), textEvent("1")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := waitForReplyText(t, box)
	if strings.Contains(got, `"content":"错误"`) {
		t.Errorf("pick reply is titled as an error: %s", got)
	}
	if !strings.Contains(got, "已选择") {
		t.Errorf("pick reply = %s, want the selection notice", got)
	}
	if calls := setCalls.snapshot(); len(calls) != 1 || calls[0] != "abc12345-1111-1111-1111-111111111111" {
		t.Errorf("sticky target updates = %v, want one write of row 1", calls)
	}
}
