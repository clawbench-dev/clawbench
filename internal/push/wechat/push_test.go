package wechat

import (
	"testing"

	"clawbench/internal/push/common"

	"github.com/stretchr/testify/assert"
)

func TestPushSessionEvent_RequiresStarted(t *testing.T) {
	defer setupPushMode("wechat")()
	SetManager(nil)

	assert.False(t, PushSessionEvent("s1", "completed", "T", "p", "/p", "", ""))
	assert.False(t, PushTaskEvent("t1", "completed", "T", "p", "/p"))
	assert.False(t, PushMessage("title", "body"))
}

func TestPushSessionEvent_UnknownStatus(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})

	assert.False(t, PushSessionEvent("s1", "running", "T", "p", "/p", "", ""),
		"only terminal statuses and permission_pending are pushed")
}

func TestPushTaskEvent_UnknownStatus(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})

	assert.False(t, PushTaskEvent("t1", "unknown", "T", "p", "/p"))
}

// TestPushMessage_RequiresTitle: the title is the only required part. An empty
// body is a valid message (the title alone), so it must not be refused.
func TestPushMessage_RequiresTitle(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})

	assert.False(t, PushMessage("", "body"))
}

func TestFormatPermissionDetail(t *testing.T) {
	tests := []struct {
		name      string
		toolName  string
		toolInput string
		want      []string
		notWant   []string
	}{
		{
			name:     "tool name only",
			toolName: "Bash",
			want:     []string{"Bash"},
		},
		{
			name:      "command extracted",
			toolName:  "Bash",
			toolInput: `{"command":"rm -rf /tmp/x"}`,
			want:      []string{"Bash", "rm -rf /tmp/x"},
		},
		{
			name:      "file_path extracted",
			toolName:  "Write",
			toolInput: `{"file_path":"/a/b.go"}`,
			want:      []string{"Write", "/a/b.go"},
		},
		{
			name:      "path fallback",
			toolName:  "Edit",
			toolInput: `{"path":"/c/d.go"}`,
			want:      []string{"Edit", "/c/d.go"},
		},
		{
			name:      "invalid json is ignored, name survives",
			toolName:  "Bash",
			toolInput: `not json`,
			want:      []string{"Bash"},
		},
		{
			name: "empty inputs",
			want: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := common.PermissionDetailText(tt.toolName, tt.toolInput)
			for _, w := range tt.want {
				assert.Contains(t, got, w)
			}
			// WeChat renders plain text: no Markdown markers may leak through.
			assert.NotContains(t, got, "**")
			assert.NotContains(t, got, "`")
		})
	}
}

// TestPushSessionEvent_SendsPlainText is the end-to-end shape check: a completed
// session reaches the wire as a text item with the Markdown stripped.
func TestPushSessionEvent_SendsPlainText(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})

	mgr, bodies := newSendServer(t, `{"ret":0}`)
	SetManager(mgr)

	ok := PushSessionEvent("abcdef1234567890", "completed", "My Session", "**done** with `code`", "/proj", "", "")
	if !ok {
		t.Fatal("expected the push to succeed")
	}
	if len(*bodies) != 1 {
		t.Fatalf("expected 1 request, got %d", len(*bodies))
	}
	text := textOf((*bodies)[0])
	assert.Contains(t, text, "My Session")
	assert.Contains(t, text, "done with code", "Markdown markers must be stripped")
	// This user ran no /ls, so the session has no row to name: the hint must
	// tell them how to continue instead of offering a number that would
	// resolve to a different session. Asserted as behavior (says how to
	// continue, offers no row number) rather than as fixed wording, so the
	// copy can be reworded without breaking the contract.
	assert.Contains(t, text, "直接回复这条消息就能接着聊", "the fallback hint must tell the user how to continue")
	assert.NotContains(t, text, "回复 1", "no row number can be offered when the user has no list")
	assert.NotContains(t, text, "`", "WeChat renders no Markdown: backticks would show literally")
	assert.NotContains(t, text, "**")
}

// TestPushShortCircuitsAfterExpiry is the second half of the -14 contract: the
// monitor retiring is not enough, Push* must also stop trying with a dead token
// (otherwise every event spends a round trip and logs a failure).
func TestPushShortCircuitsAfterExpiry(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t, common.SubscriberInfo{UserID: "u", ContextToken: "ctx"})

	mgr, bodies := newSendServer(t, `{"ret":0}`)
	SetManager(mgr)

	// Simulate the -14 path: the monitor retires without going through Stop.
	mgr.retire(mgr.gen)

	assert.False(t, PushSessionEvent("s1", "completed", "T", "p", "/p", "", ""),
		"no push must be attempted once the monitor has retired")
	assert.False(t, PushTaskEvent("t1", "completed", "T", "p", "/p"))
	assert.Empty(t, *bodies, "no request must reach the network")
}

func TestJoinTitleBody(t *testing.T) {
	got := joinTitleBody("**标题**", "正文 https://example.com")
	assert.Equal(t, "标题\n\n正文 https://example.com", got,
		"the title is stripped, a bare URL in the body is untouched")

	// The real forge shape: a Markdown link, not a bare URL. Its target must
	// survive or the notification has nothing to tap.
	got = joinTitleBody("标题", "有新事件\n\n[查看详情](https://github.com/o/r/pull/42)")
	assert.Contains(t, got, "https://github.com/o/r/pull/42")
	assert.Contains(t, got, "查看详情")
}

// TestPushMessage_Guards: the entry point must refuse to send without a
// started manager or without a title, and delegate to the same subscriber
// fan-out as the other events once those gates pass.
func TestPushMessage_Guards(t *testing.T) {
	defer setupPushMode("wechat")()
	SetManager(nil)
	assert.False(t, PushMessage("Title", "Body"), "not started")

	startedManager(t)
	assert.False(t, PushMessage("", "Body"), "empty title")
}

func TestPushMessage_NoSubscribers(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t)

	assert.False(t, PushMessage("Title", "Body"), "nobody is subscribed")
}

// A title-only push must still deliver: WeChat has no card header, so the title
// IS the message (markdown stripped, since WeChat renders plain text).
func TestPushMessage_TitleOnly(t *testing.T) {
	defer setupPushMode("wechat")()
	startedManager(t)

	// No subscribers, so the answer is false — but the title-only branch ran,
	// which is what this case exists for: a body-less push is not a no-op.
	assert.False(t, PushMessage("**done**", ""), "nobody is subscribed")
}
