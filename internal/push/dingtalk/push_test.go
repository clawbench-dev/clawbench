package dingtalk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

func TestShortSessionID(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"standard UUID", "a1b2c3d4-e5f6-7890-abcd-ef1234567890", "a1b2c3d4"},
		{"short ID", "abcdef12", "abcdef12"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := common.ShortSessionID(tt.input)
			if got != tt.expected {
				t.Errorf("ShortSessionID(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestIsStarted_NoManager(t *testing.T) {
	if IsStarted() {
		t.Error("IsStarted() should be false when no manager is set")
	}
}

func TestPushSessionEvent_NotStarted(t *testing.T) {
	if PushSessionEvent("test-session", "completed", "Test", "Preview", "/path", "Bash", "") {
		t.Error("expected false when not started")
	}
}

func TestPushTaskEvent_NotStarted(t *testing.T) {
	if PushTaskEvent("test-task", "completed", "Test Task", "Preview", "/path") {
		t.Error("expected false when not started")
	}
}

// setupPushMode sets push_mode for testing and returns a restore function.
func setupPushMode(mode string) func() {
	orig := model.ConfigInstance.PushMode
	model.ConfigInstance.PushMode = mode
	return func() { model.ConfigInstance.PushMode = orig }
}

func TestPushSuppressed_WhenClientOnline(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()

	RegisterClientChecker(&mockClientChecker{hasConnected: true})

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	// When a client is connected (user is viewing UI), DingTalk push should be suppressed
	if PushSessionEvent("s1", "completed", "Test", "Preview", "/path", "Bash", "") {
		t.Error("expected push to be suppressed when client is online")
	}
	if PushTaskEvent("t1", "completed", "Test Task", "Preview", "/path") {
		t.Error("expected push to be suppressed when client is online")
	}
}

func TestPushNotSuppressed_WhenNoClientOnline(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()

	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	// When no client is connected, push should not be suppressed (will attempt send)
	PushSessionEvent("s1", "completed", "Test", "Preview", "/path", "Bash", "")
}

func TestPushNotSuppressed_NilClientChecker(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	clientChecker = nil // no checker registered

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	// When clientChecker is nil, push should not be suppressed (will attempt send)
	PushSessionEvent("s1", "completed", "Test", "Preview", "/path", "Bash", "")
}

func TestPushSuppressed_InNativeMode(t *testing.T) {
	defer setupPushMode("native")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	// In native mode, push should be suppressed (sendToAllSubscribers returns false early)
	if PushSessionEvent("s1", "completed", "Test", "Preview", "/path", "Bash", "") {
		t.Error("expected false in native mode")
	}
	if PushTaskEvent("t1", "completed", "Test", "Preview", "/path") {
		t.Error("expected false in native mode")
	}
}

func TestPushSuppressed_InDisabledMode(t *testing.T) {
	defer setupPushMode("disabled")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	if PushSessionEvent("s1", "completed", "Test", "Preview", "/path", "Bash", "") {
		t.Error("expected false in disabled mode")
	}
	if PushTaskEvent("t1", "completed", "Test", "Preview", "/path") {
		t.Error("expected false in disabled mode")
	}
}

// mockClientChecker implements ConnectedClientChecker for testing.
type mockClientChecker struct {
	hasConnected bool
}

func (m *mockClientChecker) HasConnectedClients() bool { return m.hasConnected }

// mockDB implements common.PushDB for testing.
type mockDB struct {
	subscribers   []common.SubscriberInfo
	lastSessionID string
}

func (m *mockDB) MergeConfigSubscribers(_ []string)                {}
func (m *mockDB) GetSubscribers() ([]common.SubscriberInfo, error) { return m.subscribers, nil }
func (m *mockDB) UpsertSubscriber(_, _, _, _ string) error         { return nil }
func (m *mockDB) DeleteSubscriber(_ string) error                  { return nil }
func (m *mockDB) GetLastSessionID(_ string) (string, error)        { return m.lastSessionID, nil }
func (m *mockDB) SetLastSessionID(_, sessionID string) error {
	m.lastSessionID = sessionID
	return nil
}

func TestPushSessionEvent_UnknownStatus(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	if PushSessionEvent("s1", "unknown_status", "Title", "Preview", "/path", "Bash", "") {
		t.Error("expected false for unknown status")
	}
}

func TestPushTaskEvent_UnknownStatus(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	if PushTaskEvent("t1", "unknown_status", "Task", "Preview", "/path") {
		t.Error("expected false for unknown status")
	}
}

func TestPushSessionEvent_Cancelled(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	PushSessionEvent("s1", "cancelled", "Title", "Preview", "/path", "", "")
}

func TestPushSessionEvent_PermissionPending(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	PushSessionEvent("s1", "permission_pending", "Title", "Preview", "/path", "Bash", "")
}

func TestPushTaskEvent_Failed(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	PushTaskEvent("t1", "failed", "Task", "Preview", "/path")
}

func TestPushTaskEvent_Cancelled(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	PushTaskEvent("t1", "cancelled", "Task", "Preview", "/path")
}

func TestPushTaskEvent_Started(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(nil)

	PushTaskEvent("t1", "running", "Task", "", "/path")
}

func TestSendToAllSubscribers_NoSubscribers(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	if sendToAllSubscribers("Title", "Markdown") {
		t.Error("expected false when no subscribers")
	}
}

func TestSendToAllSubscribers_NilManager(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	origMgr := GetManager()
	SetManager(nil)
	defer SetManager(origMgr)

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	if sendToAllSubscribers("Title", "Markdown") {
		t.Error("expected false with nil manager")
	}
}

func TestSendToAllSubscribers_NativeMode(t *testing.T) {
	defer setupPushMode("native")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	if sendToAllSubscribers("Title", "Markdown") {
		t.Error("expected false in native mode")
	}
}

func TestSendToAllSubscribers_DisabledMode(t *testing.T) {
	defer setupPushMode("disabled")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	if sendToAllSubscribers("Title", "Markdown") {
		t.Error("expected false in disabled mode")
	}
}

func TestTruncateForDingTalk_Empty(t *testing.T) {
	if got := truncateForDingTalk(""); got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestTruncateForDingTalk_Short(t *testing.T) {
	input := "Hello, world!"
	if got := truncateForDingTalk(input); got != input {
		t.Errorf("expected %q, got %q", input, got)
	}
}

func TestTruncateForDingTalk_ExactLimit(t *testing.T) {
	input := strings.Repeat("x", dingtalkPreviewMaxRunes)
	if got := truncateForDingTalk(input); got != input {
		t.Errorf("expected no truncation at exact limit")
	}
}

func TestTruncateForDingTalk_OverLimit(t *testing.T) {
	input := strings.Repeat("x", dingtalkPreviewMaxRunes+100)
	got := truncateForDingTalk(input)
	if !strings.HasSuffix(got, "…") {
		t.Error("expected ellipsis suffix")
	}
	// Should be exactly dingtalkPreviewMaxRunes + 1 (ellipsis)
	if len([]rune(got)) != dingtalkPreviewMaxRunes+1 {
		t.Errorf("expected %d runes, got %d", dingtalkPreviewMaxRunes+1, len([]rune(got)))
	}
}

func TestTruncateForDingTalk_CJK(t *testing.T) {
	// CJK characters are multi-byte in UTF-8 but single runes
	input := strings.Repeat("中", dingtalkPreviewMaxRunes+50)
	got := truncateForDingTalk(input)
	if !strings.HasSuffix(got, "…") {
		t.Error("expected ellipsis suffix for CJK")
	}
	if len([]rune(got)) != dingtalkPreviewMaxRunes+1 {
		t.Errorf("expected %d runes, got %d", dingtalkPreviewMaxRunes+1, len([]rune(got)))
	}
}

func TestFormatPermissionDetail(t *testing.T) {
	tests := []struct {
		name      string
		toolName  string
		toolInput string
		want      string
	}{
		{
			name:      "empty toolName and toolInput",
			toolName:  "",
			toolInput: "",
			want:      "",
		},
		{
			name:      "only toolName",
			toolName:  "Bash",
			toolInput: "",
			want:      "**操作**: Bash\n\n",
		},
		{
			name:      "toolName with command",
			toolName:  "Bash",
			toolInput: `{"command":"rm -rf /tmp/test"}`,
			want:      "**操作**: Bash\n\n**命令**: `rm -rf /tmp/test`\n\n",
		},
		{
			name:      "toolName with file_path",
			toolName:  "Read",
			toolInput: `{"file_path":"/home/user/main.go"}`,
			want:      "**操作**: Read\n\n**文件**: `/home/user/main.go`\n\n",
		},
		{
			name:      "toolName with path instead of file_path",
			toolName:  "Read",
			toolInput: `{"path":"/home/user/main.go"}`,
			want:      "**操作**: Read\n\n**文件**: `/home/user/main.go`\n\n",
		},
		{
			name:      "toolName with both command and file_path",
			toolName:  "Bash",
			toolInput: `{"command":"cat foo.txt","file_path":"/home/user/foo.txt"}`,
			want:      "**操作**: Bash\n\n**命令**: `cat foo.txt`\n\n**文件**: `/home/user/foo.txt`\n\n",
		},
		{
			name:      "invalid JSON toolInput",
			toolName:  "Bash",
			toolInput: "not-json",
			want:      "**操作**: Bash\n\n",
		},
		{
			name:      "toolInput with no command or file_path",
			toolName:  "Bash",
			toolInput: `{"timeout":30}`,
			want:      "**操作**: Bash\n\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatPermissionDetail(tt.toolName, tt.toolInput)
			if got != tt.want {
				t.Errorf("formatPermissionDetail(%q, %q) = %q, want %q", tt.toolName, tt.toolInput, got, tt.want)
			}
		})
	}
}

func TestGetPushMode_Default(t *testing.T) {
	orig := model.ConfigInstance.PushMode
	defer func() { model.ConfigInstance.PushMode = orig }()
	model.ConfigInstance.PushMode = ""

	if mode := GetPushMode(); mode != "native" {
		t.Errorf("expected native, got %q", mode)
	}
}

func TestGetPushMode_Dingtalk(t *testing.T) {
	orig := model.ConfigInstance.PushMode
	defer func() { model.ConfigInstance.PushMode = orig }()
	model.ConfigInstance.PushMode = "dingtalk"

	if mode := GetPushMode(); mode != "dingtalk" {
		t.Errorf("expected dingtalk, got %q", mode)
	}
}

// TestPushForgeEvent_NotStarted covers the gate: without a running manager the
// event is dropped rather than queued.
func TestPushForgeEvent_NotStarted(t *testing.T) {
	origMgr := GetManager()
	SetManager(nil)
	defer SetManager(origMgr)

	if PushForgeEvent("Title", "Body") {
		t.Error("expected false when the manager is not started")
	}
}

// TestPushForgeEvent_NilDB covers the second gate: a started manager with no DB
// adapter has nowhere to read subscribers from.
func TestPushForgeEvent_NilDB(t *testing.T) {
	origDB := db
	db = nil
	defer func() { db = origDB }()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	if PushForgeEvent("Title", "Body") {
		t.Error("expected false with a nil DB")
	}
}

// TestPushForgeEvent_EmptyContent covers the content guard: an empty title or
// body would render an unusable notification, so it is dropped before send.
func TestPushForgeEvent_EmptyContent(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u"}}}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	if PushForgeEvent("", "Body") {
		t.Error("expected false for an empty title")
	}
	if PushForgeEvent("Title", "") {
		t.Error("expected false for an empty body")
	}
}

// TestPushForgeEvent_NoSubscribers covers the delegation to
// sendToAllSubscribers when the gates pass but nobody is subscribed.
func TestPushForgeEvent_NoSubscribers(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	if PushForgeEvent("Title", "Body") {
		t.Error("expected false with no subscribers")
	}
}

// TestPushUsageMeterEvent_Gates covers the four early exits of the usage-meter
// transport: not started, nil DB, empty title, empty body. The function owns no
// wording (the service layer renders it), so these gates are the whole of its
// local logic.
func TestPushUsageMeterEvent_Gates(t *testing.T) {
	origMgr := GetManager()
	SetManager(nil)
	if PushUsageMeterEvent("Title", "Body") {
		t.Error("expected false when the manager is not started")
	}
	SetManager(origMgr)

	origDB := db
	defer func() { db = origDB }()

	db = nil
	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(origMgr)
	if PushUsageMeterEvent("Title", "Body") {
		t.Error("expected false with a nil DB")
	}

	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u"}}}
	if PushUsageMeterEvent("", "Body") {
		t.Error("expected false for an empty title")
	}
	if PushUsageMeterEvent("Title", "") {
		t.Error("expected false for an empty body")
	}
}

// TestPushUsageMeterEvent_NoSubscribers covers the delegation when the gates
// pass but nobody is subscribed.
func TestPushUsageMeterEvent_NoSubscribers(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	if PushUsageMeterEvent("Title", "Body") {
		t.Error("expected false with no subscribers")
	}
}

// PushMailEvent is the mail notification entry point: it must refuse to send
// without a started manager or without a title/body, and delegate to the same
// subscriber fan-out as the other events once those gates pass.
func TestPushMailEvent_Guards(t *testing.T) {
	SetManager(nil)
	if PushMailEvent("Title", "Body") {
		t.Error("expected false when not started")
	}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{}}

	if PushMailEvent("", "Body") {
		t.Error("expected false for an empty title")
	}
	if PushMailEvent("Title", "") {
		t.Error("expected false for an empty body")
	}
}

// PushAppNotification is the hosted-app entry point. Unlike mail/usage it only
// requires a title: the app contract allows an empty body, and dropping the
// push over that would make "page closed" silently swallow the reminder.
func TestPushAppNotification_Guards(t *testing.T) {
	SetManager(nil)
	if PushAppNotification("Title", "Body") {
		t.Error("expected false when not started")
	}

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u"}}}

	if PushAppNotification("", "Body") {
		t.Error("expected false for an empty title")
	}
}

func TestPushMailEvent_NoSubscribers(t *testing.T) {
	defer setupPushMode("dingtalk")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{}}

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	if PushMailEvent("Title", "Body") {
		t.Error("expected false with no subscribers")
	}
}

// TestPushEvents_CardBodyCarriesTitle pins the heading DingTalk needs.
// msgParam.title is only the conversation-list preview; the card renders
// msgParam.text alone, so a body that does not repeat the title (the mail list,
// the usage sentence) would never show "收到 N 封新邮件" / "用量超出计划".
func TestPushEvents_CardBodyCarriesTitle(t *testing.T) {
	defer setupPushMode("dingtalk")()

	cases := []struct {
		name  string
		push  func(title, body string) bool
		title string
		body  string
		// wantText overrides the default "### title\n\nbody" card body. Used by
		// the app-notification case where an empty body must leave no trailing
		// blank section.
		wantText string
	}{
		{"mail", PushMailEvent, "收到 2 封新邮件", "- 周报\n- 报价单", ""},
		{"usage", PushUsageMeterEvent, "用量超出计划", "本周期已用 80%，应花 60%", ""},
		{"app", PushAppNotification, "部署完成", "v1.2.3 已上线", ""},
		{"app-without-body", PushAppNotification, "导出完成", "", "### 导出完成"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var received struct {
				MsgParam string `json:"msgParam"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&received)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			origSendURL, origTokenURL := dingtalkRobotSendURL, dingtalkTokenURL
			dingtalkRobotSendURL, dingtalkTokenURL = srv.URL, srv.URL
			defer func() {
				dingtalkRobotSendURL, dingtalkTokenURL = origSendURL, origTokenURL
			}()

			origDB := db
			defer func() { db = origDB }()
			db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u"}}}

			origChecker := clientChecker
			defer func() { clientChecker = origChecker }()
			RegisterClientChecker(&mockClientChecker{hasConnected: false})

			mgr := NewManager(&model.DingTalkConfig{AppKey: "k"})
			mgr.started = true
			mgr.cachedToken = "test-access-token"
			mgr.cachedExp = time.Now().Add(time.Hour)
			origMgr := GetManager()
			SetManager(mgr)
			defer SetManager(origMgr)
			defer resetTokenCache(mgr)

			if !tc.push(tc.title, tc.body) {
				t.Fatal("expected the push to reach the subscriber")
			}

			var param struct{ Title, Text string }
			if err := json.Unmarshal([]byte(received.MsgParam), &param); err != nil {
				t.Fatalf("msgParam is not JSON: %v", err)
			}
			if param.Title != tc.title {
				t.Errorf("title = %q, want %q", param.Title, tc.title)
			}
			want := tc.wantText
			if want == "" {
				want = "### " + tc.title + "\n\n" + tc.body
			}
			if param.Text != want {
				t.Errorf("text = %q, want %q", param.Text, want)
			}
		})
	}
}
