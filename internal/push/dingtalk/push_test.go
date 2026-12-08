package dingtalk

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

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

	if sendToAllSubscribers("Title", func(string) string { return "Markdown" }) {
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

	if sendToAllSubscribers("Title", func(string) string { return "Markdown" }) {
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

	if sendToAllSubscribers("Title", func(string) string { return "Markdown" }) {
		t.Error("expected false in native mode")
	}
}

func TestSendToAllSubscribers_DisabledMode(t *testing.T) {
	defer setupPushMode("disabled")()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "user1"}}}

	if sendToAllSubscribers("Title", func(string) string { return "Markdown" }) {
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
			want:      "**操作**：Bash\n\n",
		},
		{
			name:      "toolName with command",
			toolName:  "Bash",
			toolInput: `{"command":"rm -rf /tmp/test"}`,
			want:      "**操作**：Bash\n\n**命令**：`rm -rf /tmp/test`\n\n",
		},
		{
			name:      "toolName with file_path",
			toolName:  "Read",
			toolInput: `{"file_path":"/home/user/main.go"}`,
			want:      "**操作**：Read\n\n**文件**：`/home/user/main.go`\n\n",
		},
		{
			name:      "toolName with path instead of file_path",
			toolName:  "Read",
			toolInput: `{"path":"/home/user/main.go"}`,
			want:      "**操作**：Read\n\n**文件**：`/home/user/main.go`\n\n",
		},
		{
			name:      "toolName with both command and file_path",
			toolName:  "Bash",
			toolInput: `{"command":"cat foo.txt","file_path":"/home/user/foo.txt"}`,
			want:      "**操作**：Bash\n\n**命令**：`cat foo.txt`\n\n**文件**：`/home/user/foo.txt`\n\n",
		},
		{
			name:      "invalid JSON toolInput",
			toolName:  "Bash",
			toolInput: "not-json",
			want:      "**操作**：Bash\n\n",
		},
		{
			name:      "toolInput with no command or file_path",
			toolName:  "Bash",
			toolInput: `{"timeout":30}`,
			want:      "**操作**：Bash\n\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := common.PermissionDetailMarkdown(tt.toolName, tt.toolInput)
			if got != tt.want {
				t.Errorf("common.PermissionDetailMarkdown(%q, %q) = %q, want %q", tt.toolName, tt.toolInput, got, tt.want)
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

// TestPushMessage_Gates covers the whole of PushMessage's local logic: no
// running manager, no DB adapter, empty title. An empty body is deliberately
// allowed (the title alone is the message), so it is not a gate here.
func TestPushMessage_Gates(t *testing.T) {
	origMgr := GetManager()
	SetManager(nil)
	if PushMessage("Title", "Body") {
		t.Error("expected false when not started")
	}
	SetManager(origMgr)

	origDB := db
	defer func() { db = origDB }()

	db = nil
	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr.started = true
	SetManager(mgr)
	defer SetManager(origMgr)
	if PushMessage("Title", "Body") {
		t.Error("expected false with a nil DB")
	}

	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u"}}}
	if PushMessage("", "Body") {
		t.Error("expected false for an empty title")
	}
}

// TestPushMessage_NoSubscribers covers the delegation to sendToAllSubscribers
// when the gates pass but nobody is subscribed.
func TestPushMessage_NoSubscribers(t *testing.T) {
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

	if PushMessage("Title", "Body") {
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
		title string
		body  string
		// wantText overrides the default "### title\n\nbody" card body. Used by
		// the empty-body case, which must leave no trailing blank section.
		wantText string
	}{
		{"mail", "收到 2 封新邮件", "- 周报\n- 报价单", ""},
		{"usage", "用量超出计划", "本周期已用 80%，应花 60%", ""},
		{"app", "部署完成", "v1.2.3 已上线", ""},
		{"app-without-body", "导出完成", "", "### 导出完成"},
		{"forge", "acme/widgets 合并请求 #42 已合并", "**仓库**：acme/widgets", ""},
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
			mgr.tokens.Seed("test-access-token", time.Hour)
			origMgr := GetManager()
			SetManager(mgr)
			defer SetManager(origMgr)
			defer resetTokenCache(mgr)

			if !PushMessage(tc.title, tc.body) {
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

// A user who has seen the list must be told the row THAT user holds: "reply 2"
// is only useful if 2 is the session this notification is about.
func TestPushSessionEvent_NamesTheRowTheUserSees(t *testing.T) {
	defer setupPushMode("dingtalk")()
	common.ForgetListsForTest()
	defer common.ForgetListsForTest()
	common.RememberListForTest("u1", []common.SessionInfo{
		{ID: "other", Title: "Other", ProjectPath: "/p"},
		{ID: "target", Title: "Target", ProjectPath: "/p"},
	})

	origChecker := clientChecker
	defer func() { clientChecker = origChecker }()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}

	var received string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = string(body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"0"}`))
	}))
	defer srv.Close()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AgentID: 1})
	mgr.started = true
	mgr.tokens.Seed("tok", time.Hour)
	origSend := dingtalkRobotSendURL
	dingtalkRobotSendURL = srv.URL
	defer func() { dingtalkRobotSendURL = origSend }()
	SetManager(mgr)
	defer SetManager(nil)

	if !PushSessionEvent("target", "completed", "Target", "done", "/p", "", "") {
		t.Fatal("expected the push to succeed")
	}
	if !strings.Contains(received, "回复") || !strings.Contains(received, "2") {
		t.Fatalf("hint should name the row this user holds (2), got %q", received)
	}
}
