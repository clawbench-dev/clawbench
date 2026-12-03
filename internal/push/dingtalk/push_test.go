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

	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s1"})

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
	hasConnected   bool
	viewingSession string
}

func (m *mockClientChecker) HasConnectedClients() bool { return m.hasConnected }

func (m *mockClientChecker) HasConnectedClientsForSession(sessionID string) bool {
	return sessionID != "" && m.viewingSession == sessionID
}

// mockDB implements common.PushDB for testing.
type mockDB struct {
	subscribers   []common.SubscriberInfo
	lastSessionID string
}

func (m *mockDB) MergeConfigSubscribers(_ []string)                {}
func (m *mockDB) GetSubscribers() ([]common.SubscriberInfo, error) { return m.subscribers, nil }

// Session pushes resolve targets through the explicit @ marker only; this
// mock treats its subscriber list as the marked set for every session.
func (m *mockDB) GetSubscribersForSession(string) ([]common.SubscriberInfo, error) {
	return m.subscribers, nil
}
func (m *mockDB) UpsertSubscriber(_, _, _, _ string) error  { return nil }
func (m *mockDB) DeleteSubscriber(_ string) error           { return nil }
func (m *mockDB) GetLastSessionID(_ string) (string, error) { return m.lastSessionID, nil }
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
		{"forge", "acme/widgets 合并请求 #42 已合并", "**仓库**: acme/widgets", ""},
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

// --- sendTerminalToChats (users only): card-delivery accounting ---

func terminalTestSetup(t *testing.T, capture *sentCapture) *Manager {
	t.Helper()
	restore := setupPushMode("dingtalk")
	t.Cleanup(restore)
	origChecker := clientChecker
	t.Cleanup(func() { clientChecker = origChecker })
	RegisterClientChecker(&mockClientChecker{hasConnected: false})
	_, restoreSrv := stubRobotServer(t, capture)
	t.Cleanup(restoreSrv)
	mgr := stubManager()
	origMgr := GetManager()
	t.Cleanup(func() { SetManager(origMgr) })
	SetManager(mgr)
	return mgr
}

func TestSendTerminalToSubscribers_FullyCoveredIsNotResent(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)

	full := "卡片已完整展示的回复"
	recordCardDelivery("s1", "u1", full, runeLen(full))
	subs := []common.SubscriberInfo{{UserID: "u1"}}

	if !sendTerminalToChats("s1", nil, subs, "H", "### H\n\n"+full, common.TurnCompleted, "\nhint") {
		t.Error("a covered turn still counts as notified")
	}
	if got := markdownTexts(cap.snapshot()); len(got) != 0 {
		t.Errorf("covered reply must not be re-sent, got %d messages", len(got))
	}
	// The ledger entry is consumed: a repeat terminal (e.g. offline replay)
	// degrades to the normal full push instead of vanishing forever.
	if !sendTerminalToChats("s1", nil, subs, "H", "### H\n\n"+full, common.TurnCompleted, "\nhint") {
		t.Error("uncovered repeat push should reach the subscriber")
	}
	if got := markdownTexts(cap.snapshot()); len(got) != 1 {
		t.Fatalf("expected the full markdown fallback, got %d", len(got))
	}
}

func TestSendTerminalToSubscribers_PartialCardSendsContinuation(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)

	full := "前段进入卡片，后段没有送达。"
	headRunes := []rune(full)[:2]
	head := string(headRunes)
	remainder := string([]rune(full)[2:])
	recordCardDelivery("s1", "u1", full, len(headRunes))
	subs := []common.SubscriberInfo{{UserID: "u1"}}

	if !sendTerminalToChats("s1", nil, subs, "H", "### H\n\n"+full, common.TurnCompleted, "\nhint") {
		t.Fatal("expected the continuation to be sent")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected exactly one message, got %d", len(texts))
	}
	if !strings.Contains(texts[0], common.T("PushCardContinues")) {
		t.Errorf("continuation banner missing: %q", texts[0])
	}
	if !strings.Contains(texts[0], remainder) {
		t.Errorf("remainder missing: %q", texts[0])
	}
	if strings.Contains(texts[0], head) {
		t.Errorf("already-delivered head should not repeat: %q", texts[0])
	}
}

func TestSendTerminalToSubscribers_NoDeliverySendsFullMarkdown(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)

	subs := []common.SubscriberInfo{{UserID: "u9"}}
	markdown := "### H\n\n完整正文"

	if !sendTerminalToChats("s2", nil, subs, "H", markdown, common.TurnCompleted, "\nhint") {
		t.Fatal("expected the full push")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 || !strings.Contains(texts[0], "完整正文") {
		t.Errorf("subscribers without a card get the full body, got %v", texts)
	}
}

func TestSendTerminalToSubscribers_ClientOnlineSuppresses(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s3"})

	recordCardDelivery("s3", "u1", "全文", 2)
	subs := []common.SubscriberInfo{{UserID: "u1"}}

	if sendTerminalToChats("s3", nil, subs, "H", "### H\n\n全文", common.TurnCompleted, "\nhint") {
		t.Error("an online client reads the UI; the terminal push must be suppressed")
	}
	if len(cap.snapshot()) != 0 {
		t.Error("nothing should be sent while the client is online")
	}
	// The ledger entry survives the suppressed call for the next terminal.
	if _, ok := takeCardDelivery("s3", "u1"); !ok {
		t.Error("suppression must not consume the delivery record")
	}
}

// push_when_client_online=true narrows the exception to the session explicitly
// @-addressed from DingTalk: a session nobody @-mentioned stays silent while a
// client is connected.
func TestSendTerminalToSubscribers_ClientOnlineSwitchOnSuppressesUnaddressed(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s-other"})

	origSwitch := model.ConfigInstance.PushWhenClientOnline
	model.ConfigInstance.PushWhenClientOnline = true
	defer func() { model.ConfigInstance.PushWhenClientOnline = origSwitch }()

	origDB := db
	defer func() { db = origDB }()
	db = nil // no DingTalk chat ever @-addressed this session

	subs := []common.SubscriberInfo{{UserID: "u1"}}
	if sendTerminalToChats("s-plain", nil, subs, "H", "### H\n\n正文", common.TurnCompleted, "\nhint") {
		t.Error("switch on: an un-@-addressed session must stay silent")
	}
	if len(cap.snapshot()) != 0 {
		t.Error("switch on: nothing should be sent for an un-@-addressed session")
	}
}

// push_when_client_online=true still delivers the session explicitly
// @-addressed from DingTalk while a client is connected.
func TestSendTerminalToSubscribers_ClientOnlineSwitchOnSendsAddressed(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s-other"})

	origSwitch := model.ConfigInstance.PushWhenClientOnline
	model.ConfigInstance.PushWhenClientOnline = true
	defer func() { model.ConfigInstance.PushWhenClientOnline = origSwitch }()

	origDB := db
	defer func() { db = origDB }()
	// mockDB treats its subscriber list as the explicit @ marker.
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}

	subs := []common.SubscriberInfo{{UserID: "u1"}}
	if !sendTerminalToChats("s-sync", nil, subs, "H", "### H\n\n正文", common.TurnCompleted, "\nhint") {
		t.Fatal("switch on: the @-addressed session must still push")
	}
	if len(cap.snapshot()) == 0 {
		t.Error("switch on: the subscriber must actually receive the message")
	}
}

// The ON position exempts only an explicit @. /bind and sticky targets address
// messages without counting as an @, so they must not keep the session awake.
func TestClientOnline_SwitchOnExemptsOnlyExplicitAt(t *testing.T) {
	origChecker := clientChecker
	t.Cleanup(func() { clientChecker = origChecker })
	origSwitch := model.ConfigInstance.PushWhenClientOnline
	t.Cleanup(func() { model.ConfigInstance.PushWhenClientOnline = origSwitch })
	origDB := db
	t.Cleanup(func() { db = origDB })

	RegisterClientChecker(&mockClientChecker{hasConnected: true})
	model.ConfigInstance.PushWhenClientOnline = true

	// A user chat syncing the session (explicit @) is exempt.
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}
	if clientOnline("s-sync") {
		t.Error("switch on: an @-addressed session must not be suppressed")
	}

	// No sync marker: the wide /bind and sticky relationships do not count.
	db = &mockDB{}
	if !clientOnline("s-bound-only") {
		t.Error("switch on: a session without an explicit @ must stay silent")
	}

	// A group whose explicit @ named the session is exempt too.
	gdb := newMockGroupDB()
	gdb.groups["cid-sync"] = "同步群"
	gdb.synced["cid-sync"] = "s-group-sync"
	db = gdb
	if clientOnline("s-group-sync") {
		t.Error("switch on: a group @-addressed session must not be suppressed")
	}
	if !clientOnline("s-group-other") {
		t.Error("switch on: a group with a different sync target must stay silent")
	}

	// Context-free pushes have no session to exempt.
	if !clientOnline("") {
		t.Error("switch on: a context-free push must stay silent while a client is connected")
	}

	// With no client connected the switch is irrelevant.
	RegisterClientChecker(&mockClientChecker{hasConnected: false})
	if clientOnline("s-bound-only") || clientOnline("") {
		t.Error("no connected client: nothing may be suppressed")
	}
}

// The OFF position stays global: even the explicitly @-addressed session is
// silenced while a client is connected.
func TestClientOnline_SwitchOffSilencesEverySession(t *testing.T) {
	origChecker := clientChecker
	t.Cleanup(func() { clientChecker = origChecker })
	origSwitch := model.ConfigInstance.PushWhenClientOnline
	t.Cleanup(func() { model.ConfigInstance.PushWhenClientOnline = origSwitch })
	origDB := db
	t.Cleanup(func() { db = origDB })

	RegisterClientChecker(&mockClientChecker{hasConnected: true})
	model.ConfigInstance.PushWhenClientOnline = false
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}

	if !clientOnline("s-sync") {
		t.Error("switch off: an @-addressed session must still be silenced")
	}
	if !clientOnline("") {
		t.Error("switch off: context-free pushes must be silenced")
	}
}

// A stopped turn's message says so; a finished one does not carry the line.
func TestPushSessionEvent_CancelledStatesStop(t *testing.T) {
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	var cap sentCapture
	_, restoreSrv := stubRobotServer(t, &cap)
	t.Cleanup(restoreSrv)

	if !PushSessionEvent("s-cancel", "cancelled", "T", "写到一半的内容", "/p", "", "") {
		t.Fatal("a cancelled turn still notifies")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected one message, got %v", texts)
	}
	if !strings.Contains(texts[0], common.T("PushTurnInterrupted")) {
		t.Errorf("cancelled push must state the stop, got %q", texts[0])
	}
	if !strings.Contains(texts[0], "写到一半的内容") {
		t.Errorf("the partial answer must stay, got %q", texts[0])
	}
}

func TestPushSessionEvent_CompletedCarriesNoOutcomeLine(t *testing.T) {
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	var cap sentCapture
	_, restoreSrv := stubRobotServer(t, &cap)
	t.Cleanup(restoreSrv)

	PushSessionEvent("s-done", "completed", "T", "完整内容", "/p", "", "")
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected one message, got %v", texts)
	}
	if strings.Contains(texts[0], common.T("PushTurnInterrupted")) ||
		strings.Contains(texts[0], common.T("PushTurnFailed")) {
		t.Errorf("a normal completion must not claim an outcome, got %q", texts[0])
	}
}

// A card that could not hold the whole reply leaves the closing line to the
// continuation message — otherwise the turn ends with no stated outcome at all.
func TestSendTerminalToChats_ContinuationCarriesOutcomeLine(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)

	full := "前半进了卡片，后半留给消息。"
	remainder := string([]rune(full)[4:])
	recordCardDelivery("s-note", "u1", full, 4)
	subs := []common.SubscriberInfo{{UserID: "u1"}}

	if !sendTerminalToChats("s-note", nil, subs, "H", "### H\n\n"+full, common.TurnInterrupted, "\nhint") {
		t.Fatal("expected the continuation to be sent")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected exactly one message, got %v", texts)
	}
	if !strings.Contains(texts[0], common.T("PushTurnInterrupted")) {
		t.Errorf("continuation must state the stop, got %q", texts[0])
	}
	if !strings.Contains(texts[0], remainder) {
		t.Errorf("continuation must carry the remainder, got %q", texts[0])
	}
	if strings.Contains(texts[0], common.T("PushTurnFailed")) {
		t.Errorf("wrong outcome line: %q", texts[0])
	}
}

// Qoder's DingTalk channel has no "reply with @shortID" hint. Keeping it in
// the terminal Markdown leaves a second bubble containing nothing else once
// the AI card carried the whole answer.
func TestPushSessionEvent_NoReplyHintBubble(t *testing.T) {
	var cap sentCapture
	mgr := terminalTestSetup(t, &cap)
	mgr.started = true
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u-hint"}}}

	if !PushSessionEvent("s-hint", "completed", "T", "完整答案", "/p", "Bash", "") {
		t.Fatal("expected a terminal push")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected exactly one message, got %v", texts)
	}
	for _, key := range []string{"PushReplyHintSend", "PushReplyHintQueue"} {
		if strings.Contains(texts[0], common.T(key, map[string]any{"ID": "abcd1234"})) {
			t.Errorf("terminal push must not carry the %s hint: %q", key, texts[0])
		}
	}
	if !strings.Contains(texts[0], "完整答案") {
		t.Errorf("terminal push lost the answer: %q", texts[0])
	}
}

// With the switch OFF the online gate is global: one connected workbench tab
// silences DingTalk for every session, not just the one being viewed. That is
// what the OFF position promises; switching it ON is how the user gets pushes
// to the phone while the UI is open.
func TestPushSessionEvent_SuppressedGloballyWhenClientOnline(t *testing.T) {
	var cap sentCapture
	mgr := terminalTestSetup(t, &cap)
	mgr.started = true
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s1"})

	if PushSessionEvent("s1", "completed", "T", "正在看的会话", "/p", "", "") {
		t.Error("the session being viewed in the UI must be suppressed")
	}
	if PushSessionEvent("s2", "completed", "T", "另一个会话", "/p", "", "") {
		t.Error("a different session must also be suppressed while any client is connected")
	}
	if texts := markdownTexts(cap.snapshot()); len(texts) != 0 {
		t.Fatalf("no session's reply should reach DingTalk while the switch is off, got %v", texts)
	}
}

// Qoder CN's DingTalk reply card opens with the answer itself — no "ClawBench |
// <session>" heading and no "项目: <path>" line. Those were the visible
// difference in the user's screenshot; msgParam.title keeps the preview title.
func TestPushSessionEvent_ReplyBodyIsQoderStyle(t *testing.T) {
	var cap sentCapture
	mgr := terminalTestSetup(t, &cap)
	mgr.started = true
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}

	answer := "核心结论：钉钉不能自动建组织。"
	if !PushSessionEvent("s-style", "completed", "会话标题", answer, "/work/project", "", "") {
		t.Fatal("expected a terminal push")
	}
	texts := markdownTexts(cap.snapshot())
	if len(texts) != 1 {
		t.Fatalf("expected exactly one message, got %v", texts)
	}
	if strings.HasPrefix(texts[0], "### ") || strings.Contains(texts[0], common.T("PushLabelProject")) {
		t.Errorf("reply body must not carry a title or project line, got %q", texts[0])
	}
	if !strings.HasPrefix(texts[0], answer) {
		t.Errorf("reply body must open with the answer, got %q", texts[0])
	}
}

func TestSendTerminalToChats_SuppressedGloballyWhenClientOnline(t *testing.T) {
	var cap sentCapture
	terminalTestSetup(t, &cap)
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s1"})

	// The suppressed session keeps its card ledger for the next terminal;
	// with the global gate every other session stays silent too.
	full := "卡片承载的正文"
	recordCardDelivery("s1", "u1", full, runeLen(full))
	subs := []common.SubscriberInfo{{UserID: "u1"}}

	if sendTerminalToChats("s1", nil, subs, "H", "### H\n\n"+full, common.TurnCompleted, "") {
		t.Error("the viewed session's terminal push must be suppressed")
	}
	if sendTerminalToChats("s2", nil, subs, "H", "### H\n\n另一会话正文", common.TurnCompleted, "") {
		t.Error("another session's terminal push must also be suppressed")
	}
	if _, ok := takeCardDelivery("s1", "u1"); !ok {
		t.Error("suppression must not consume the delivery ledger")
	}
	if texts := markdownTexts(cap.snapshot()); len(texts) != 0 {
		t.Fatalf("no session's body should be delivered while the switch is off, got %v", texts)
	}
}

// widePushMockDB implements the wide reverse lookup while keeping the
// sync-only method distinguishable, so a test can prove which one is used.
type widePushMockDB struct {
	*mockDB
	pushSubs []common.SubscriberInfo
	syncSubs []common.SubscriberInfo
}

func (m *widePushMockDB) GetPushSubscribersForSession(string) ([]common.SubscriberInfo, error) {
	return m.pushSubs, nil
}

func (m *widePushMockDB) GetPushGroupsForSession(string) ([]common.GroupTargetInfo, error) {
	return nil, nil
}

func (m *widePushMockDB) GetSubscribersForSession(string) ([]common.SubscriberInfo, error) {
	return m.syncSubs, nil
}

// Push targets use the wide lookup (sync ∪ bound ∪ last) and always include
// the single-chat turn origin, so a person who asked from DingTalk receives
// the answer even when their binding moved to another session.
func TestSessionPushSubscribers_UsesWideLookupAndOrigin(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	defer turnOrigins.Delete("s-wide")

	db = &widePushMockDB{
		mockDB:   &mockDB{},
		pushSubs: []common.SubscriberInfo{{UserID: "u-push"}},
		syncSubs: []common.SubscriberInfo{{UserID: "u-sync"}},
	}
	setTurnOrigin("s-wide", chatScope{staffID: "u-origin", nick: "发起人"})

	subs, err := sessionPushSubscribers("s-wide")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range subs {
		got[s.UserID] = true
	}
	if !got["u-push"] {
		t.Error("the wide lookup result must be used")
	}
	if got["u-sync"] {
		t.Error("the sync-only lookup must not be used when the wide one exists")
	}
	if !got["u-origin"] {
		t.Error("the single-chat turn origin must always be a target")
	}
}
