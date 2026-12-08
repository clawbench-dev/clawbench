package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestExtractTextContent_Text(t *testing.T) {
	content := `{"text":"hello world"}`
	got := extractTextContent(content, "text")
	if got != "hello world" {
		t.Errorf("expected %q, got %q", "hello world", got)
	}
}

func TestExtractTextContent_Empty(t *testing.T) {
	got := extractTextContent("", "text")
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestExtractTextContent_InvalidJSON(t *testing.T) {
	got := extractTextContent("not json", "text")
	if got != "" {
		t.Errorf("expected empty for invalid JSON, got %q", got)
	}
}

func TestExtractTextContent_Post(t *testing.T) {
	content := `{"zh_cn":{"title":"My Title","content":[[{"tag":"text","text":"Hello "},{"tag":"text","text":"World"}],[{"tag":"text","text":"Second row"}]]}}`
	got := extractTextContent(content, "post")
	expected := "My Title\nHello World\nSecond row"
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestExtractTextContent_PostNoTitle(t *testing.T) {
	content := `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"Just text"}]]}}`
	got := extractTextContent(content, "post")
	expected := "Just text"
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestExtractTextContent_PostNonTextElements(t *testing.T) {
	content := `{"zh_cn":{"title":"","content":[[{"tag":"a","text":"link"},{"tag":"text","text":"visible"}]]}}`
	got := extractTextContent(content, "post")
	expected := "visible"
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestExtractTextContent_PostInvalidJSON(t *testing.T) {
	got := extractTextContent("not json", "post")
	if got != "" {
		t.Errorf("expected empty for invalid JSON, got %q", got)
	}
}

func TestExtractTextContent_OtherType(t *testing.T) {
	got := extractTextContent("{}", "image")
	if got != "" {
		t.Errorf("expected empty for unhandled type, got %q", got)
	}
}

func TestPtrStr(t *testing.T) {
	s := "hello"
	if got := ptrStr(&s); got != "hello" {
		t.Errorf("expected %q, got %q", "hello", got)
	}
	if got := ptrStr(nil); got != "" {
		t.Errorf("expected empty for nil, got %q", got)
	}
}

func TestOnMessageReceive_NilEvent(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	event := &larkim.P2MessageReceiveV1{Event: nil}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for nil event data, got %v", err)
	}
}

func TestOnMessageReceive_NonP2P(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	chatType := "group"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				Content:     strPtr(`{"text":"hello"}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for non-p2p, got %v", err)
	}
}

func TestOnMessageReceive_AutoSubscribe(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	var upsertedUser, upsertedSource string
	db = &mockDBWithCallback{
		upsertFn: func(userID, _, _, source string) error {
			upsertedUser = userID
			upsertedSource = source
			return nil
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				Content:     strPtr(`{"text":"hello"}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	_ = mgr.onMessageReceive(context.TODO(), event)
	if upsertedUser != "ou_user1" {
		t.Errorf("expected upsert for ou_user1, got %q", upsertedUser)
	}
	if upsertedSource != "stream" {
		t.Errorf("expected source 'stream', got %q", upsertedSource)
	}
}

func TestOnMessageReceive_SessionCommand(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{
		sessions: []common.SessionInfo{
			{ID: "a1b2c3d4-e5f6-7890-abcd-ef1234567890", Title: "Test Session", ProjectPath: "/project"},
		},
		running: map[string]bool{
			"a1b2c3d4-e5f6-7890-abcd-ef1234567890": true,
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				Content:     strPtr(`{"text":"@a1b2c3d4 hello from feishu"}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	_ = mgr.onMessageReceive(context.TODO(), event)
	// Should not panic; actual send will fail (no server), but the flow completes
}

func TestOnMessageReceive_PostMessage(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	var upsertedUser string
	db = &mockDBWithCallback{
		upsertFn: func(userID, _, _, _ string) error {
			upsertedUser = userID
			return nil
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				Content:     strPtr(`{"zh_cn":{"title":"Hello","content":[[{"tag":"text","text":"world"}]]}}`),
				MessageType: strPtr("post"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user2")},
				SenderType: &senderType,
			},
		},
	}

	_ = mgr.onMessageReceive(context.TODO(), event)
	if upsertedUser != "ou_user2" {
		t.Errorf("expected auto-subscribe for ou_user2, got %q", upsertedUser)
	}
}

func strPtr(s string) *string { return &s }

// mockSessionMessenger implements common.SessionMessenger for testing.
type mockSessionMessenger struct {
	sessions []common.SessionInfo
	running  map[string]bool
	sendErr  error
	SendFn   func(sid, msg string, files []model.FileEntry) error

	// Capabilities for /show, /stop and /new.
	lastReply       string
	lastReplyOK     bool
	lastReplyErr    error
	wasRunning      bool
	cleared         int
	stopFn          func() (bool, int, error)
	projects        []common.ProjectRef
	projectsErr     error
	newSessionID    string
	newSessionTitle string
	createErr       error
	createFn        func(path string) (string, string, error)
}

func (m *mockSessionMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	// Filter by prefix like the real implementation: returning every session
	// for any prefix makes any multi-session fixture look ambiguous.
	lower := strings.ToLower(prefix)
	var out []common.SessionInfo
	for _, s := range m.sessions {
		if len(s.ID) >= len(lower) && strings.ToLower(s.ID[:len(lower)]) == lower {
			if runningOnly && !m.running[s.ID] {
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *mockSessionMessenger) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	if limit > len(m.sessions) {
		return m.sessions, nil
	}
	return m.sessions[:limit], nil
}

func (m *mockSessionMessenger) IsSessionRunning(sessionID string) bool {
	return m.running[sessionID]
}

func (m *mockSessionMessenger) SendMessageToSession(sid, msg string, files []model.FileEntry) error {
	if m.SendFn != nil {
		return m.SendFn(sid, msg, files)
	}
	return m.sendErr
}

func (m *mockSessionMessenger) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	for _, s := range m.sessions {
		if s.ID == sessionID {
			return s, nil
		}
	}
	return common.SessionInfo{}, fmt.Errorf("session %s not found", sessionID)
}

// ============================================================================
// handleSessionList tests
// ============================================================================

func TestHandleSessionList_NilMessenger(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = nil

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Should not panic
	mgr.commandRunner("ou_user1").List(context.Background())
}

func TestHandleSessionList_EmptySessions(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{sessions: []common.SessionInfo{}}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Should not panic — sends "暂无会话" message
	mgr.commandRunner("ou_user1").List(context.Background())
}

func TestHandleSessionList_WithSessions(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{
		sessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Test Session", ProjectPath: "/project"},
			{ID: "b2c3d4e5-2222-2222-2222-222222222222", Title: "", ProjectPath: "/other"},
		},
		running: map[string]bool{
			"a1b2c3d4-1111-1111-1111-111111111111": true,
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Should not panic — sends session list
	mgr.commandRunner("ou_user1").List(context.Background())
}

func TestHandleSessionList_ListError(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessengerListError{}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Should not panic — sends error message
	mgr.commandRunner("ou_user1").List(context.Background())
}

// mockSessionMessengerListError returns an error from ListRecentSessions.
type mockSessionMessengerListError struct{}

func (m *mockSessionMessengerListError) FindSessionsByPrefix(_ string, _ bool) ([]common.SessionInfo, error) {
	return nil, nil
}

func (m *mockSessionMessengerListError) ListRecentSessions(_ int) ([]common.SessionInfo, error) {
	return nil, fmt.Errorf("db error")
}
func (m *mockSessionMessengerListError) IsSessionRunning(_ string) bool { return false }
func (m *mockSessionMessengerListError) SendMessageToSession(_, _ string, _ []model.FileEntry) error {
	return nil
}

func (m *mockSessionMessengerListError) GetSessionInfo(string) (common.SessionInfo, error) {
	return common.SessionInfo{}, fmt.Errorf("not found")
}

// ============================================================================
// deliverToSession tests
// ============================================================================

func TestHandleSessionCommand_ResolveFails(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{sessions: []common.SessionInfo{}}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Should not panic — sends error message
	mgr.deliverToSession(context.Background(), "ou_user1",
		common.Route{Kind: common.RouteToSession, SessionID: "deadbeef", Message: "hello"})
}

func TestHandleSessionCommand_NotRunning(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{
		sessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Test", ProjectPath: "/proj"},
		},
		running: map[string]bool{},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Session not running → SendMessageToSession path
	mgr.deliverToSession(context.Background(), "ou_user1",
		common.Route{Kind: common.RouteToSession, SessionID: "a1b2c3d4", Message: "hello"})
}

func TestHandleSessionCommand_Running(t *testing.T) {
	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sessionMessenger = &mockSessionMessenger{
		sessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Test", ProjectPath: "/proj"},
		},
		running: map[string]bool{
			"a1b2c3d4-1111-1111-1111-111111111111": true,
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	// Session running → EnqueueMessage path
	mgr.deliverToSession(context.Background(), "ou_user1",
		common.Route{Kind: common.RouteToSession, SessionID: "a1b2c3d4", Message: "hello"})
}

// ============================================================================
// onMessageReceive edge cases
// ============================================================================

func TestOnMessageReceive_NilMessage(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: nil,
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for nil message, got %v", err)
	}
}

func TestOnMessageReceive_NilSender(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	chatType := "p2p"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				Content:     strPtr(`{"text":"hello"}`),
				MessageType: strPtr("text"),
			},
			Sender: nil,
		},
	}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for nil sender, got %v", err)
	}
}

func TestOnMessageReceive_EmptyOpenID(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				Content:     strPtr(`{"text":"hello"}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("")},
				SenderType: &senderType,
			},
		},
	}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for empty open_id, got %v", err)
	}
}

func TestOnMessageReceive_NilSenderId(t *testing.T) {
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				Content:     strPtr(`{"text":"hello"}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   nil,
				SenderType: &senderType,
			},
		},
	}
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Errorf("expected nil error for nil sender id, got %v", err)
	}
}

func TestOnMessageReceive_NoCommand_NoStickyTarget(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	// mockDB reports no recorded target, so a plain message cannot be routed.
	db = &mockDB{}

	origSM := sessionMessenger
	defer func() { sessionMessenger = origSM }()
	sent := false
	sessionMessenger = &mockSessionMessenger{
		sessions: []common.SessionInfo{
			{ID: "abc12345-1111-1111-1111-111111111111", Title: "Recent Session", ProjectPath: "/proj"},
		},
		SendFn: func(string, string, []model.FileEntry) error {
			sent = true
			return nil
		},
	}

	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	event := textEvent("just a message")
	_ = mgr.onMessageReceive(context.TODO(), event)

	if sent {
		t.Error("a message with no sticky target must not be sent to a session")
	}
}

// --- Sticky session routing ---

func textEvent(text string) *larkim.P2MessageReceiveV1 {
	chatType := "p2p"
	senderType := "user"
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				Content:     strPtr(`{"text":` + strconv.Quote(text) + `}`),
				MessageType: strPtr("text"),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}
}

// setCallRecorder records the session IDs the handler wrote as the sticky
// target. A media message's handler runs on a detached goroutine (see
// onMessageReceive), so its writes and the test's reads must be synchronized.
type setCallRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *setCallRecorder) record(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, sessionID)
}

// snapshot returns a copy of the recorded session IDs.
func (r *setCallRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// stickyTestEnv wires a mock DB with a recorded target and a capturing messenger.
func stickyTestEnv(t *testing.T, sticky string, sessions []common.SessionInfo) (*Manager, *setCallRecorder) {
	t.Helper()

	setCalls := new(setCallRecorder)
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
		setLastFn: func(_, sessionID string) error {
			setCalls.record(sessionID)
			return nil
		},
	}

	origSM := sessionMessenger
	t.Cleanup(func() { sessionMessenger = origSM })
	sessionMessenger = &mockSessionMessenger{sessions: sessions}

	return NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"}), setCalls
}

var stickySessions = []common.SessionInfo{
	{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: "/proj"},
	{ID: "deadbeef-2222-2222-2222-222222222222", Title: "Other", ProjectPath: "/proj"},
}

// A plain message with a recorded target must go to that session.
func TestOnMessageReceive_PlainTextGoesToStickySession(t *testing.T) {
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)

	var sentID, sentMsg string
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, _ []model.FileEntry) error {
		sentID, sentMsg = sid, msg
		return nil
	}

	_ = mgr.onMessageReceive(context.TODO(), textEvent("run the tests"))

	if sentID != "abc12345-1111-1111-1111-111111111111" {
		t.Errorf("sent to %q, want the sticky session", sentID)
	}
	if sentMsg != "run the tests" {
		t.Errorf("sent message = %q, want 'run the tests'", sentMsg)
	}
}

// An explicit "@{shortID}" overrides the sticky target and becomes the new one.
func TestOnMessageReceive_ExplicitTargetOverridesAndUpdatesSticky(t *testing.T) {
	mgr, setCalls := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)

	var sentID string
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, _ string, _ []model.FileEntry) error {
		sentID = sid
		return nil
	}

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/ls"))
	_ = mgr.onMessageReceive(context.TODO(), textEvent("@2 hi"))

	if sentID != "deadbeef-2222-2222-2222-222222222222" {
		t.Errorf("sent to %q, want the explicitly named session", sentID)
	}
	calls := setCalls.snapshot()
	if len(calls) != 1 || calls[0] != "deadbeef-2222-2222-2222-222222222222" {
		t.Errorf("sticky target updates = %v, want one write of the explicit session", calls)
	}
}

// A failed send must not move the sticky target.
func TestOnMessageReceive_FailedSendDoesNotUpdateSticky(t *testing.T) {
	mgr, setCalls := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)

	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		return fmt.Errorf("session gone")
	}

	_ = mgr.onMessageReceive(context.TODO(), textEvent("@deadbeef hi"))

	calls := setCalls.snapshot()
	if len(calls) != 0 {
		t.Errorf("sticky target must not move on a failed send, got %v", calls)
	}
}

// A file message downloads and sends an attachment-only message (empty text)
// to the sticky session.
func TestOnMessageReceive_FileGoesToStickySessionAsAttachment(t *testing.T) {
	mediaTestServer(t, "attachment-bytes")
	reply := replyCapture(t)

	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan struct {
		sid   string
		msg   string
		files []model.FileEntry
	}, 1)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, files []model.FileEntry) error {
		sentCh <- struct {
			sid   string
			msg   string
			files []model.FileEntry
		}{sid, msg, files}
		return nil
	}

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("file"),
				Content:     strPtr(`{"file_key":"file_abc","file_name":"报告.pdf"}`),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sentCh:
		if got.sid != "abc12345-1111-1111-1111-111111111111" {
			t.Errorf("sent to %q, want the sticky session", got.sid)
		}
		if got.msg != "" {
			t.Errorf("attachment message text = %q, want empty", got.msg)
		}
		if len(got.files) != 1 {
			t.Fatalf("files = %d, want 1", len(got.files))
		}
		if got.files[0].Path != ".clawbench/uploads/报告.pdf" {
			t.Errorf("file path = %q", got.files[0].Path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the attachment to be sent")
	}

	// sentCh fires at SendMessageToSession, before the handler's rememberSession
	// write to the global db; awaiting the terminal reply ensures the detached
	// goroutine is done before this test returns and cleanup restores db.
	waitForReplyText(t, reply)
}

// An image message is downloaded with the image resource type and sent as an
// attachment to the sticky session.
func TestOnMessageReceive_ImageGoesToStickySessionAsAttachment(t *testing.T) {
	mediaTestServer(t, "png-bytes")
	reply := replyCapture(t)

	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan []model.FileEntry, 1)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(_ string, _ string, files []model.FileEntry) error {
		sentCh <- files
		return nil
	}

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("image"),
				Content:     strPtr(`{"image_key":"img_xyz"}`),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case files := <-sentCh:
		if len(files) != 1 {
			t.Fatalf("files = %d, want 1", len(files))
		}
		if files[0].Path != ".clawbench/uploads/image.png" {
			t.Errorf("file path = %q, want .clawbench/uploads/image.png", files[0].Path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the image to be sent")
	}

	// Await the terminal reply so the detached handler has finished writing to
	// the global db before cleanup restores it (see the file-attachment test).
	waitForReplyText(t, reply)
}

// A file message with no sticky target must not be downloaded or sent.
func TestOnMessageReceive_FileWithNoStickyTarget(t *testing.T) {
	mediaTestServer(t, "x")
	reply := replyCapture(t)
	mgr, _ := stickyTestEnv(t, "", nil)
	// A cached token lets the no-target reply reach the stub without a refresh.
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := false
	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		sent = true
		return nil
	}

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("file"),
				Content:     strPtr(`{"file_key":"file_abc","file_name":"a.txt"}`),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	_ = mgr.onMessageReceive(context.TODO(), event)

	// RouteNoTarget replies with the /ls hint; awaiting it deterministically
	// waits out the detached handler (which also reads the global db) instead of
	// racing cleanup on a fixed sleep.
	got := waitForReplyText(t, reply)
	if !strings.Contains(got, "/ls") {
		t.Errorf("reply should point at /ls, got %s", got)
	}
	if sent {
		t.Error("a file with no target session must not be sent")
	}
}

// fileEvent builds a p2p file event carrying the given content JSON.
func fileEvent(content string) *larkim.P2MessageReceiveV1 {
	chatType := "p2p"
	senderType := "user"
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("file"),
				Content:     strPtr(content),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}
}

// replyCapture points feishuMessageURL at a stub that records the card content
// of the next SendPostMessage call, so tests can assert on what the user was
// actually told. feishuMessageURL is package state, so it is restored on cleanup.
//
// The handler runs on an httptest server goroutine while the test goroutine
// polls, so the captured value is guarded by a mutex.
func replyCapture(t *testing.T) *replyBox {
	t.Helper()
	box := new(replyBox)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		box.set(fmt.Sprint(body["content"]))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"code":0,"msg":"ok"}`)
	}))
	t.Cleanup(srv.Close)

	origURL := feishuMessageURL
	feishuMessageURL = srv.URL
	t.Cleanup(func() { feishuMessageURL = origURL })

	return box
}

// replyBox is a mutex-guarded string written by the stub server goroutine and
// read by the test goroutine.
type replyBox struct {
	mu  sync.Mutex
	val string
}

func (b *replyBox) set(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.val = s
}

func (b *replyBox) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.val
}

// A file whose sticky session has since been archived/deleted must tell the
// user to re-pick rather than downloading into nowhere.
func TestOnMessageReceive_FileWithUnavailableStickySession(t *testing.T) {
	mediaTestServer(t, "x")
	reply := replyCapture(t)

	mgr, _ := stickyTestEnv(t, "deadbeef00000000", stickySessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := false
	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		sent = true
		return nil
	}

	_ = mgr.onMessageReceive(context.TODO(), fileEvent(`{"file_key":"file_abc","file_name":"a.txt"}`))

	got := waitForReplyText(t, reply)
	if sent {
		t.Error("a file whose sticky session is gone must not be sent anywhere")
	}
	if !strings.Contains(got, common.T("PushPickSessionGone")) {
		t.Errorf("reply should say the session is gone and carry a fresh list, got %s", got)
	}
}

// A media message arriving with no session messenger wired up must tell the
// user rather than failing silently.
func TestOnMessageReceive_FileWithNoMessenger(t *testing.T) {
	mediaTestServer(t, "x")
	reply := replyCapture(t)

	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	sessionMessenger = nil

	if err := mgr.onMessageReceive(context.TODO(), fileEvent(`{"file_key":"file_abc","file_name":"a.txt"}`)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := waitForReplyText(t, reply)
	if !strings.Contains(got, "会话服务不可用") {
		t.Errorf("reply should say the session service is unavailable, got %s", got)
	}
}

// A download failure must be reported to the user and must not send an
// attachment to the session.
func TestOnMessageReceive_FileDownloadFailure(t *testing.T) {
	// Point the resource endpoint at a failing server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":1,"msg":"denied"}`))
	}))
	t.Cleanup(srv.Close)
	origBase := feishuOpenBaseURL
	feishuOpenBaseURL = srv.URL
	t.Cleanup(func() { feishuOpenBaseURL = origBase })

	reply := replyCapture(t)
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: t.TempDir()},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := false
	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		sent = true
		return nil
	}

	_ = mgr.onMessageReceive(context.TODO(), fileEvent(`{"file_key":"file_abc","file_name":"a.txt"}`))

	got := waitForReplyText(t, reply)
	if sent {
		t.Error("a failed download must not send an attachment")
	}
	if !strings.Contains(got, "下载失败") {
		t.Errorf("reply should report the download failure, got %s", got)
	}
}

// An oversized file must be reported with the size-specific message and must
// not reach the session.
func TestOnMessageReceive_FileTooLarge(t *testing.T) {
	orig := model.UploadMaxSizeMB
	model.UploadMaxSizeMB = 1
	t.Cleanup(func() { model.UploadMaxSizeMB = orig })

	mediaTestServer(t, strings.Repeat("a", 2*1024*1024))
	reply := replyCapture(t)
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: t.TempDir()},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := false
	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		sent = true
		return nil
	}

	_ = mgr.onMessageReceive(context.TODO(), fileEvent(`{"file_key":"file_abc","file_name":"big.bin"}`))

	got := waitForReplyText(t, reply)
	if sent {
		t.Error("an oversized attachment must not be sent")
	}
	if !strings.Contains(got, "大小上限") {
		t.Errorf("reply should mention the size limit, got %s", got)
	}
}

// A send failure after a successful download must be reported and must not
// move the sticky target.
func TestOnMessageReceive_FileSendFailure(t *testing.T) {
	mediaTestServer(t, "bytes")
	reply := replyCapture(t)
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: t.TempDir()},
	}
	mgr, setCalls := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sessionMessenger.(*mockSessionMessenger).SendFn = func(string, string, []model.FileEntry) error {
		return fmt.Errorf("session busy")
	}

	_ = mgr.onMessageReceive(context.TODO(), fileEvent(`{"file_key":"file_abc","file_name":"a.txt"}`))

	got := waitForReplyText(t, reply)
	if !strings.Contains(got, "发送文件失败") {
		t.Errorf("reply should report the send failure, got %s", got)
	}
	calls := setCalls.snapshot()
	if len(calls) != 0 {
		t.Errorf("a failed send must not update the sticky target, got %v", calls)
	}
}

// waitForReplyText blocks until the async media handler has sent its reply.
func waitForReplyText(t *testing.T, box *replyBox) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := box.get(); s != "" {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for a reply")
	return ""
}

// --- parsePost ---

// TestParsePost covers Feishu's "post" (rich text) payload, which is how a
// message mixing text and images arrives. Before this parser the text was sent
// but every embedded image was silently dropped.
func TestParsePost(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		wantText string
		wantBody string
		wantKeys []string
		wantOK   bool
	}{
		{
			name:     "title text and image",
			content:  `{"zh_cn":{"title":"My Title","content":[[{"tag":"text","text":"look"}],[{"tag":"img","image_key":"img_1"}]]}}`,
			wantText: "My Title\nlook",
			wantBody: "look",
			wantKeys: []string{"img_1"},
			wantOK:   true,
		},
		{
			name:     "no title",
			content:  `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"@deadbeef hi"}]]}}`,
			wantText: "@deadbeef hi",
			wantBody: "@deadbeef hi",
			wantOK:   true,
		},
		{
			// A title would prefix the body, and SessionCmdRe is ^-anchored, so
			// routing must use the body-only variant for an @id to match.
			name:     "titled body still exposes the raw body for routing",
			content:  `{"zh_cn":{"title":"Title","content":[[{"tag":"text","text":"@deadbeef hi"}]]}}`,
			wantText: "Title\n@deadbeef hi",
			wantBody: "@deadbeef hi",
			wantOK:   true,
		},
		{
			name:     "multiple images across rows",
			content:  `{"zh_cn":{"content":[[{"tag":"img","image_key":"a"}],[{"tag":"img","image_key":"b"}]]}}`,
			wantKeys: []string{"a", "b"},
			wantOK:   true,
		},
		{
			name:     "duplicate image keys deduped",
			content:  `{"zh_cn":{"content":[[{"tag":"img","image_key":"a"},{"tag":"img","image_key":"a"}]]}}`,
			wantKeys: []string{"a"},
			wantOK:   true,
		},
		{
			// Other tags (a/at/emotion/hr/code_block) contribute no text and no
			// image, and must not break the walk.
			name:     "non-text non-image tags are ignored",
			content:  `{"zh_cn":{"content":[[{"tag":"at","user_id":"u1"},{"tag":"text","text":"hi"},{"tag":"emotion","emoji_type":"SMILE"}]]}}`,
			wantText: "hi",
			wantBody: "hi",
			wantOK:   true,
		},
		{
			name:     "image without a key is skipped",
			content:  `{"zh_cn":{"content":[[{"tag":"img"}]]}}`,
			wantText: "",
			wantBody: "",
			wantOK:   true,
		},
		{
			name:    "malformed JSON",
			content: `{"zh_cn":`,
			wantOK:  false,
		},
		{
			name:    "empty content",
			content: "",
			wantOK:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, body, keys, ok := parsePost(tt.content)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if text != tt.wantText {
				t.Errorf("text = %q, want %q", text, tt.wantText)
			}
			if body != tt.wantBody {
				t.Errorf("bodyText = %q, want %q", body, tt.wantBody)
			}
			if len(keys) != len(tt.wantKeys) {
				t.Fatalf("imageKeys = %v, want %v", keys, tt.wantKeys)
			}
			for i := range keys {
				if keys[i] != tt.wantKeys[i] {
					t.Errorf("imageKeys[%d] = %q, want %q", i, keys[i], tt.wantKeys[i])
				}
			}
		})
	}
}

// TestParseInbound_PostCollectsImages pins the reported defect for Feishu: a
// post with an image must yield both the text and the image reference.
func TestParseInbound_PostCollectsImages(t *testing.T) {
	content := `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"@deadbeef 看看"}],[{"tag":"img","image_key":"img_1"}]]}}`

	text, body, media := parseInbound("post", content)

	if text != "@deadbeef 看看" {
		t.Errorf("text = %q", text)
	}
	if body != "@deadbeef 看看" {
		t.Errorf("bodyText = %q", body)
	}
	if len(media) != 1 {
		t.Fatalf("media = %d, want the embedded image", len(media))
	}
	if media[0].key != "img_1" {
		t.Errorf("media key = %q, want img_1", media[0].key)
	}
	if media[0].resType != "image" {
		t.Errorf("media resType = %q, want image", media[0].resType)
	}
}

// postEvent builds a p2p "post" (rich text) message event.
func postEvent(content string) *larkim.P2MessageReceiveV1 {
	chatType := "p2p"
	senderType := "user"
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("post"),
				Content:     strPtr(content),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}
}

// The reported bug for Feishu: "@session-id" plus an image in one rich-text
// message. Before the fix the text was delivered but the image was dropped.
func TestOnMessageReceive_PostWithImageDownloadsAndSends(t *testing.T) {
	mediaTestServer(t, "image-bytes")
	reply := replyCapture(t)
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan struct {
		sid   string
		msg   string
		files []model.FileEntry
	}, 2)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, files []model.FileEntry) error {
		sentCh <- struct {
			sid   string
			msg   string
			files []model.FileEntry
		}{sid, msg, files}
		return nil
	}

	event := postEvent(`{"zh_cn":{"title":"","content":[[{"tag":"text","text":"看看这张图"}],[{"tag":"img","image_key":"img_1"}]]}}`)

	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sentCh:
		if got.msg != "看看这张图" {
			t.Errorf("message = %q, want the post text", got.msg)
		}
		if len(got.files) != 1 {
			t.Fatalf("files = %d, want the embedded image", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out: the post was never delivered")
	}

	// The media handler runs on a detached goroutine and sends its reply only
	// after rememberSession, so awaiting it guarantees the handler has finished
	// touching the global db before this test returns and cleanup restores it.
	waitForReplyText(t, reply)
}

// A titled post whose body names a session must still resolve that session: the
// title would otherwise prefix the body and defeat the ^-anchored @id match.
func TestOnMessageReceive_PostTitledBodyRoutesExplicitTarget(t *testing.T) {
	const named = "deadbeef-2222-2222-2222-222222222222"
	mediaTestServer(t, "image-bytes")
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
		{ID: named, Title: "Named Session", ProjectPath: project},
	}
	// Sticky points elsewhere, so only a correctly parsed @id reaches `named`.
	mgr, setCalls := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan struct {
		sid   string
		msg   string
		files []model.FileEntry
	}, 2)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, files []model.FileEntry) error {
		sentCh <- struct {
			sid   string
			msg   string
			files []model.FileEntry
		}{sid, msg, files}
		return nil
	}

	if err := mgr.onMessageReceive(context.TODO(), textEvent("/ls")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	event := postEvent(`{"zh_cn":{"title":"My Title","content":[[{"tag":"text","text":"@2 看这个"}]]}}`)

	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sentCh:
		if got.sid != named {
			t.Errorf("sent to %q, want the explicitly named session", got.sid)
		}
		// The delivered message keeps the title; only routing drops it.
		if !strings.Contains(got.msg, "看这个") {
			t.Errorf("message = %q, want the body text", got.msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the post to be delivered")
	}

	calls := setCalls.snapshot()
	if len(calls) != 1 || calls[0] != named {
		t.Errorf("sticky target updates = %v, want one write of the named session", calls)
	}
}

// An unsupported type (no text, nothing downloadable) must produce a hint
// rather than an empty send.
func TestOnMessageReceive_UnsupportedTypeRepliesInsteadOfEmptySend(t *testing.T) {
	box := replyCapture(t)
	mgr, _ := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan string, 1)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, files []model.FileEntry) error {
		sentCh <- msg
		return nil
	}

	chatType := "p2p"
	senderType := "user"
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatType:    &chatType,
				ChatId:      strPtr("chat1"),
				MessageId:   strPtr("om_msg_1"),
				MessageType: strPtr("audio"),
				Content:     strPtr(`{}`),
			},
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_user1")},
				SenderType: &senderType,
			},
		},
	}

	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case msg := <-sentCh:
		t.Fatalf("nothing must be sent to the session, got msg=%q", msg)
	case <-time.After(300 * time.Millisecond):
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && box.get() == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(box.get(), "暂不支持") {
		t.Errorf("reply should explain the unsupported type, got %q", box.get())
	}
}

// ---- capabilities added for /show /stop /new ----

func (m *mockSessionMessenger) LastAssistantReply(string) (string, bool, error) {
	if m.lastReplyErr != nil {
		return "", false, m.lastReplyErr
	}
	return m.lastReply, m.lastReplyOK, nil
}

func (m *mockSessionMessenger) StopAndClearSession(string) (bool, int, error) {
	if m.stopFn != nil {
		return m.stopFn()
	}
	return m.wasRunning, m.cleared, nil
}

func (m *mockSessionMessenger) ListProjects() ([]common.ProjectRef, error) {
	if m.projectsErr != nil {
		return nil, m.projectsErr
	}
	return m.projects, nil
}

func (m *mockSessionMessenger) CreateSessionInProject(path string) (string, string, error) {
	if m.createFn != nil {
		return m.createFn(path)
	}
	return m.newSessionID, m.newSessionTitle, m.createErr
}

func (m *mockSessionMessengerListError) LastAssistantReply(string) (string, bool, error) {
	return "", false, nil
}

func (m *mockSessionMessengerListError) StopAndClearSession(string) (bool, int, error) {
	return false, 0, nil
}

func (m *mockSessionMessengerListError) ListProjects() ([]common.ProjectRef, error) {
	return nil, nil
}

func (m *mockSessionMessengerListError) CreateSessionInProject(string) (string, string, error) {
	return "", "", nil
}

func (m *mockResolveThenFail) LastAssistantReply(string) (string, bool, error) {
	return "", false, nil
}

func (m *mockResolveThenFail) StopAndClearSession(string) (bool, int, error) {
	return false, 0, nil
}

func (m *mockResolveThenFail) ListProjects() ([]common.ProjectRef, error) {
	return nil, nil
}

func (m *mockResolveThenFail) CreateSessionInProject(string) (string, string, error) {
	return "", "", nil
}

// ============================================================================
// /show /stop /new tests
// ============================================================================

// commandStickySession is the sticky target every /show /stop /new test starts
// from, so the bare-command cases resolve to a known session.
const commandStickySession = "abc12345-1111-1111-1111-111111111111"

// feishuCommandEnv installs a sticky-target mock DB and a caller-provided
// messenger, then returns the manager plus a reply capture box.
func feishuCommandEnv(t *testing.T, m *mockSessionMessenger) (*Manager, *replyBox) {
	t.Helper()
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return commandStickySession, nil },
	}

	origSM := sessionMessenger
	t.Cleanup(func() { sessionMessenger = origSM })
	sessionMessenger = m

	box := replyCapture(t)
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	return mgr, box
}

func TestOnMessageReceive_ShowLastReply(t *testing.T) {
	m := &mockSessionMessenger{
		sessions:    stickySessions,
		lastReply:   "the full answer",
		lastReplyOK: true,
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if !strings.Contains(box.get(), "the full answer") {
		t.Errorf("expected the last reply in the response, got %q", box.get())
	}
}

func TestOnMessageReceive_ShowEmptyReply(t *testing.T) {
	m := &mockSessionMessenger{sessions: stickySessions, lastReplyOK: false}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if !strings.Contains(box.get(), "还没有已完成的回复") {
		t.Errorf("expected the empty-reply hint, got %q", box.get())
	}
}

func TestOnMessageReceive_ShowExplicitTarget(t *testing.T) {
	m := &mockSessionMessenger{
		sessions:    stickySessions,
		lastReply:   "other answer",
		lastReplyOK: true,
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/ls"))
	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show 2"))
	if !strings.Contains(box.get(), "other answer") {
		t.Errorf("expected the targeted session's reply, got %q", box.get())
	}
}

func TestOnMessageReceive_StopRunningSession(t *testing.T) {
	m := &mockSessionMessenger{sessions: stickySessions, wasRunning: true, cleared: 3}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/stop"))
	out := box.get()
	if !strings.Contains(out, "已停止") {
		t.Errorf("expected stop confirmation, got %q", out)
	}
	if !strings.Contains(out, "3") {
		t.Errorf("expected the cleared count, got %q", out)
	}
}

func TestOnMessageReceive_StopIdleSession(t *testing.T) {
	m := &mockSessionMessenger{sessions: stickySessions, wasRunning: false, cleared: 0}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/stop"))
	if !strings.Contains(box.get(), "未在运行") {
		t.Errorf("expected the idle wording, got %q", box.get())
	}
}

func TestOnMessageReceive_NewListsProjects(t *testing.T) {
	m := &mockSessionMessenger{
		sessions: stickySessions,
		projects: []common.ProjectRef{
			{Index: 1, Path: "/proj/alpha", Exists: true},
			{Index: 2, Path: "/proj/beta", Exists: true},
		},
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new"))
	out := box.get()
	if !strings.Contains(out, "/proj/alpha") || !strings.Contains(out, "/proj/beta") {
		t.Errorf("expected both projects, got %q", out)
	}
}

func TestOnMessageReceive_NewCreatesSessionAndMovesSticky(t *testing.T) {
	var createdIn string
	m := &mockSessionMessenger{
		sessions: stickySessions,
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createFn: func(path string) (string, string, error) {
			createdIn = path
			return "f1e2d3c4-0000-0000-0000-000000000000", "新会话 1", nil
		},
	}
	mgr, setCalls := stickyTestEnv(t, "abc12345-1111-1111-1111-111111111111", stickySessions)
	sessionMessenger = m
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	box := replyCapture(t)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new 1"))
	if createdIn != "/proj/alpha" {
		t.Errorf("created in %q, want /proj/alpha", createdIn)
	}
	calls := setCalls.snapshot()
	if len(calls) != 1 || calls[0] != "f1e2d3c4-0000-0000-0000-000000000000" {
		t.Errorf("sticky writes = %v, want one write of the new session", calls)
	}
	if strings.Contains(box.get(), "f1e2d3c4") {
		t.Errorf("the reply must not show a session id, got %q", box.get())
	}
	if !strings.Contains(box.get(), "直接发消息") {
		t.Errorf("expected the reply to tell the user to just type, got %q", box.get())
	}
	// The reply must name the PROJECT, not the session title.
	if !strings.Contains(box.get(), "/proj/alpha") {
		t.Errorf("expected the project path in the reply, got %q", box.get())
	}
}

func TestOnMessageReceive_NewOutOfRange(t *testing.T) {
	var called bool
	m := &mockSessionMessenger{
		sessions: stickySessions,
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createFn: func(string) (string, string, error) { called = true; return "", "", nil },
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new 9"))
	if called {
		t.Error("must not create a session for an out-of-range index")
	}
	if !strings.Contains(box.get(), "超出范围") {
		t.Errorf("expected out-of-range error, got %q", box.get())
	}
}

func TestOnMessageReceive_NewMissingDirWarns(t *testing.T) {
	m := &mockSessionMessenger{
		sessions: stickySessions,
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/gone", Exists: false}},
		createFn: func(string) (string, string, error) {
			return "f1e2d3c4-0000-0000-0000-000000000000", "新会话 1", nil
		},
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new 1"))
	if !strings.Contains(box.get(), "目录已不存在") {
		t.Errorf("expected a missing-directory warning, got %q", box.get())
	}
}

func TestOnMessageReceive_ShowNoMessenger(t *testing.T) {
	mgr, box := feishuCommandEnv(t, &mockSessionMessenger{sessions: stickySessions})
	// A sticky target is required to reach the handler; without one the command
	// degrades to the no-target hint before the messenger is consulted.
	origSM := sessionMessenger
	sessionMessenger = nil
	t.Cleanup(func() { sessionMessenger = origSM })

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if !strings.Contains(box.get(), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %q", box.get())
	}
}

func TestOnMessageReceive_ShowResolveFails(t *testing.T) {
	mgr, box := feishuCommandEnv(t, &mockSessionMessenger{sessions: stickySessions})
	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if !strings.Contains(box.get(), "尚未选择会话") {
		t.Errorf("expected the no-target hint, got %q", box.get())
	}
}

func TestOnMessageReceive_ShowReplyReadFails(t *testing.T) {
	m := &mockSessionMessenger{sessions: stickySessions, lastReplyErr: fmt.Errorf("boom")}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if !strings.Contains(box.get(), "会话不可用") {
		t.Errorf("expected the session-unavailable reply, got %q", box.get())
	}
}

func TestOnMessageReceive_StopNoMessenger(t *testing.T) {
	mgr, box := feishuCommandEnv(t, &mockSessionMessenger{sessions: stickySessions})
	origSM := sessionMessenger
	sessionMessenger = nil
	t.Cleanup(func() { sessionMessenger = origSM })

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/stop"))
	if !strings.Contains(box.get(), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %q", box.get())
	}
}

func TestOnMessageReceive_StopResolveFails(t *testing.T) {
	mgr, box := feishuCommandEnv(t, &mockSessionMessenger{sessions: stickySessions})
	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/stop"))
	if !strings.Contains(box.get(), "尚未选择会话") {
		t.Errorf("expected the no-target hint, got %q", box.get())
	}
}

func TestOnMessageReceive_StopFails(t *testing.T) {
	m := &mockSessionMessenger{
		sessions: stickySessions,
		stopFn:   func() (bool, int, error) { return false, 0, fmt.Errorf("boom") },
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/stop"))
	if !strings.Contains(box.get(), "boom") {
		t.Errorf("expected the underlying error, got %q", box.get())
	}
}

func TestOnMessageReceive_NewNoMessenger(t *testing.T) {
	mgr, box := feishuCommandEnv(t, &mockSessionMessenger{sessions: stickySessions})
	origSM := sessionMessenger
	sessionMessenger = nil
	t.Cleanup(func() { sessionMessenger = origSM })

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new"))
	if !strings.Contains(box.get(), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %q", box.get())
	}
}

func TestOnMessageReceive_NewListProjectsFails(t *testing.T) {
	m := &mockSessionMessenger{sessions: stickySessions, projectsErr: fmt.Errorf("boom")}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new"))
	// Must be the /new-specific copy, not the subscribe copy ("已订阅…").
	if !strings.Contains(box.get(), "获取项目列表失败") {
		t.Errorf("expected the project-list-failure reply, got %q", box.get())
	}
}

func TestOnMessageReceive_NewProjectNotFound(t *testing.T) {
	m := &mockSessionMessenger{
		sessions: stickySessions,
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new /nope"))
	if !strings.Contains(box.get(), "未找到该项目") {
		t.Errorf("expected the project-not-found error, got %q", box.get())
	}
}

func TestOnMessageReceive_NewCreateFails(t *testing.T) {
	m := &mockSessionMessenger{
		sessions:  stickySessions,
		projects:  []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createErr: fmt.Errorf("boom"),
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/new 1"))
	if !strings.Contains(box.get(), "boom") {
		t.Errorf("expected the create error, got %q", box.get())
	}
}

// ============================================================================
// Commands must not be swallowed by the attachment path
// ============================================================================

// postCommandEnv wires a post-message media environment whose reply is captured,
// so a test can assert both what reached a session and what the bot answered.
func postCommandEnv(t *testing.T, sticky string) (*Manager, *replyBox, chan string) {
	t.Helper()
	mediaTestServer(t, "image-bytes")
	reply := replyCapture(t)
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "abc12345-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, _ := stickyTestEnv(t, sticky, sessions)
	mgr.cachedToken = "test-tenant-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := make(chan string, 2)
	sessionMessenger.(*mockSessionMessenger).SendFn = func(sid, msg string, _ []model.FileEntry) error {
		sent <- msg
		return nil
	}
	return mgr, reply, sent
}

// A slash command sent together with an image used to fall through the media
// path: it is not RouteToSession, so ResolveTarget resolved the sticky session
// and SendMessageToSession received Route.Message — which is empty for a
// command. The command word vanished and the session got a bare attachment.
func TestOnMessageReceive_CommandWithAttachmentIsRefused(t *testing.T) {
	for _, text := range []string{"/new", "/stop", "/show", "/new 1"} {
		t.Run(text, func(t *testing.T) {
			mgr, reply, sent := postCommandEnv(t, "abc12345-1111-1111-1111-111111111111")

			event := postEvent(`{"zh_cn":{"title":"","content":[[{"tag":"text","text":"` + text +
				`"}],[{"tag":"img","image_key":"img_1"}]]}}`)

			if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			select {
			case got := <-sent:
				t.Fatalf("command %q must not be delivered to a session (msg=%q)", text, got)
			case <-time.After(300 * time.Millisecond):
			}

			body := waitForReplyText(t, reply)
			command := strings.Fields(text)[0]
			if !strings.Contains(body, command) {
				t.Errorf("reply should name %q, got %q", command, body)
			}
			if !strings.Contains(body, "不能和附件一起发送") {
				t.Errorf("reply should explain the refusal, got %q", body)
			}
		})
	}
}

// Ordinary text plus an image must still be delivered.
func TestOnMessageReceive_TextWithAttachmentStillDelivered(t *testing.T) {
	mgr, reply, sent := postCommandEnv(t, "abc12345-1111-1111-1111-111111111111")

	event := postEvent(`{"zh_cn":{"title":"","content":[[{"tag":"text","text":"看看这张图"}],[{"tag":"img","image_key":"img_1"}]]}}`)
	if err := mgr.onMessageReceive(context.TODO(), event); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if got != "看看这张图" {
			t.Errorf("message = %q, want the post text", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("text + image must still be delivered")
	}
	waitForReplyText(t, reply)
}

// A /show issued while a turn is still generating must SAY that the text below
// belongs to the previous turn. The streaming row is deliberately excluded, so
// without the note the user reads an old answer as the reply to the question
// they just asked.
func TestOnMessageReceive_ShowWhileRunningSaysPreviousTurn(t *testing.T) {
	m := &mockSessionMessenger{
		sessions:    stickySessions,
		lastReply:   "the previous answer",
		lastReplyOK: true,
		running:     map[string]bool{commandStickySession: true},
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	out := box.get()
	if !strings.Contains(out, "上一条") {
		t.Errorf("expected the previous-turn note, got %q", out)
	}
	if !strings.Contains(out, "the previous answer") {
		t.Errorf("expected the previous answer to still be shown, got %q", out)
	}
}

// The note must NOT appear when the session is idle.
func TestOnMessageReceive_ShowWhileIdleHasNoNote(t *testing.T) {
	m := &mockSessionMessenger{
		sessions:    stickySessions,
		lastReply:   "the answer",
		lastReplyOK: true,
	}
	mgr, box := feishuCommandEnv(t, m)

	_ = mgr.onMessageReceive(context.TODO(), textEvent("/show"))
	if strings.Contains(box.get(), "上一条") {
		t.Errorf("idle session must not carry the running note, got %q", box.get())
	}
}
