package dingtalk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

func TestOnChatBotMessage_SingleChat_AutoSubscribe(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	upsertCalled := false
	db = &mockDBWithCallback{
		upsertFn: func(userID, conversationID, userName, source string) error {
			upsertCalled = true
			if userID != "staff123" {
				t.Errorf("expected userID staff123, got %s", userID)
			}
			if conversationID != "conv1" {
				t.Errorf("expected conversationID conv1, got %s", conversationID)
			}
			if userName != "TestUser" {
				t.Errorf("expected userName TestUser, got %s", userName)
			}
			if source != "stream" {
				t.Errorf("expected source stream, got %s", source)
			}
			return nil
		},
	}

	// Set up a fake webhook server for the reply
	replyReceived := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyReceived = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderId:         "sender_encrypted",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	result, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty byte slice result, got %q", string(result))
	}
	if !upsertCalled {
		t.Error("expected UpsertSubscriber to be called")
	}
	if !replyReceived {
		t.Error("expected reply to be sent via webhook")
	}
}

func TestOnChatBotMessage_GroupChat_Ignored(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	upsertCalled := false
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error {
			upsertCalled = true
			return nil
		},
	}

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "2", // group chat
		SenderId:         "sender_encrypted",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	result, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result for group chat, got %q", string(result))
	}
	if upsertCalled {
		t.Error("UpsertSubscriber should not be called for group chat")
	}
}

func TestOnChatBotMessage_EmptySenderStaffId_Fallback(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	var capturedUserID string
	db = &mockDBWithCallback{
		upsertFn: func(userID, _, _, _ string) error {
			capturedUserID = userID
			return nil
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderId:         "fallback_sender_id",
		SenderStaffId:    "", // empty — should fallback to SenderId
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capturedUserID != "fallback_sender_id" {
		t.Errorf("expected fallback to SenderId 'fallback_sender_id', got %q", capturedUserID)
	}
}

func TestOnChatBotMessage_NilDB(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	db = nil

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderId:         "sender1",
		SenderStaffId:    "staff1",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	// Should not panic when db is nil
	result, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result, got %q", string(result))
	}
}

func TestOnChatBotMessage_UpsertError(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error {
			return errTestFailure
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderId:         "sender1",
		SenderStaffId:    "staff1",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	// Should not panic when upsert fails
	result, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result, got %q", string(result))
	}
}

func TestOnChatBotMessage_ReplyFailure(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderId:         "sender1",
		SenderStaffId:    "staff1",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   "http://127.0.0.1:1/nonexistent", // will fail to connect
		Text:             chatbot.BotCallbackDataTextModel{Content: "hello"},
	}

	// Should not panic when reply fails
	result, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected empty result, got %q", string(result))
	}
}

// mockDBWithCallback is a mock DingtalkDB with optional callback functions.
type mockDBWithCallback struct {
	mergeFn         func(users []string)
	getFn           func() ([]common.SubscriberInfo, error)
	upsertFn        func(userID, conversationID, userName, source string) error
	deleteFn        func(userID string) error
	getLastFn       func(userID string) (string, error)
	setLastFn       func(userID, sessionID string) error
	getBoundFn      func(userID string) (string, error)
	setBoundFn      func(userID, sessionID string) error
	clearBound      func(userID string) error
	setSyncFn       func(userID, sessionID string) error
	getForSessionFn func(string) ([]common.SubscriberInfo, error)
}

func (m *mockDBWithCallback) MergeConfigSubscribers(users []string) {
	if m.mergeFn != nil {
		m.mergeFn(users)
	}
}

func (m *mockDBWithCallback) GetSubscribers() ([]common.SubscriberInfo, error) {
	if m.getFn != nil {
		return m.getFn()
	}
	return nil, nil
}

// Session pushes use the explicit @ marker only; tests opt into it explicitly.
func (m *mockDBWithCallback) GetSubscribersForSession(sessionID string) ([]common.SubscriberInfo, error) {
	if m.getForSessionFn != nil {
		return m.getForSessionFn(sessionID)
	}
	return nil, nil
}

func (m *mockDBWithCallback) UpsertSubscriber(userID, conversationID, userName, source string) error {
	if m.upsertFn != nil {
		return m.upsertFn(userID, conversationID, userName, source)
	}
	return nil
}

func (m *mockDBWithCallback) DeleteSubscriber(userID string) error {
	if m.deleteFn != nil {
		return m.deleteFn(userID)
	}
	return nil
}

func (m *mockDBWithCallback) GetLastSessionID(userID string) (string, error) {
	if m.getLastFn != nil {
		return m.getLastFn(userID)
	}
	return "", nil
}

func (m *mockDBWithCallback) SetLastSessionID(userID, sessionID string) error {
	if m.setLastFn != nil {
		return m.setLastFn(userID, sessionID)
	}
	return nil
}

func (m *mockDBWithCallback) GetBoundSessionID(userID string) (string, error) {
	if m.getBoundFn != nil {
		return m.getBoundFn(userID)
	}
	return "", nil
}

func (m *mockDBWithCallback) SetBoundSessionID(userID, sessionID string) error {
	if m.setBoundFn != nil {
		return m.setBoundFn(userID, sessionID)
	}
	return nil
}

func (m *mockDBWithCallback) ClearBoundSessionID(userID string) error {
	if m.clearBound != nil {
		return m.clearBound(userID)
	}
	return nil
}

func (m *mockDBWithCallback) SetSyncSessionID(userID, sessionID string) error {
	if m.setSyncFn != nil {
		return m.setSyncFn(userID, sessionID)
	}
	return nil
}

var errTestFailure = fmt.Errorf("test failure")

func TestOnChatBotMessage_SessionCommand_NotFound(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions:     []common.SessionInfo{},
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "@deadbeef hello"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(replyBody) == 0 {
		t.Error("expected error reply")
	}
}

func TestOnChatBotMessage_SessionCommand_AutoSubscribe(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()

	var upsertedID, upsertedSource string
	db = &mockDBWithCallback{
		upsertFn: func(userID, _, _, source string) error {
			upsertedID = userID
			upsertedSource = source
			return nil
		},
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions:     []common.SessionInfo{},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "@deadbeef hello"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// User should be auto-subscribed even though session command failed
	if upsertedID != "staff123" {
		t.Errorf("expected auto-subscribe with staff123, got %q", upsertedID)
	}
	if upsertedSource != "stream" {
		t.Errorf("expected source 'stream', got %q", upsertedSource)
	}
}

func TestOnChatBotMessage_SessionCommand_EndedSession(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	var sentID, sentMsg string
	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Ended Session"},
		},
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			sentID = sid
			sentMsg = msg
			return nil
		},
	}

	replyReceived := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyReceived = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "@a1b2c3d4 继续修改"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !replyReceived {
		t.Error("expected reply to be sent")
	}
	if sentID != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("expected send to ended session, got %q", sentID)
	}
	if sentMsg != "继续修改" {
		t.Errorf("expected message '继续修改', got %q", sentMsg)
	}
}

func TestOnChatBotMessage_SessionList(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Running Session"},
		},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Running Session"},
			{ID: "b2c3d4e5-2222-2222-2222-222222222222", Title: "Old Session"},
		},
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/ls"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(replyBody) == 0 {
		t.Error("expected reply with session list")
	}
	body := string(replyBody)
	if !strings.Contains(body, "@a1b2c3d4") {
		t.Error("expected session list to contain @a1b2c3d4")
	}
	if !strings.Contains(body, "Running Session") {
		t.Error("expected session list to contain 'Running Session'")
	}
	if !strings.Contains(body, "🟢") {
		t.Error("expected running session to be marked with running indicator")
	}
}

func TestOnChatBotMessage_SessionCommand_SendToNotRunningSession_Fails(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Ended Session"},
		},
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			return fmt.Errorf("session gone")
		},
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "@a1b2c3d4 test"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	body := string(replyBody)
	if !strings.Contains(body, "发送消息失败") {
		t.Errorf("expected send failure reply, got %q", body)
	}
}

func TestOnChatBotMessage_SessionList_NilMessenger(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = nil

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/ls"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	body := string(replyBody)
	if !strings.Contains(body, "暂无可用会话") {
		t.Errorf("expected '暂无可用会话' reply when messenger is nil, got %q", body)
	}
}

func TestOnChatBotMessage_SessionList_ListError(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		listErr: fmt.Errorf("db error"),
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/ls"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	body := string(replyBody)
	if !strings.Contains(body, "获取会话列表失败") {
		t.Errorf("expected list error reply, got %q", body)
	}
}

func TestOnChatBotMessage_SessionList_EmptySessions(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions:     []common.SessionInfo{},
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/ls"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	body := string(replyBody)
	if !strings.Contains(body, "暂无会话") {
		t.Errorf("expected empty sessions reply, got %q", body)
	}
}

func TestOnChatBotMessage_SessionList_NoProjectAndNoTitle(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "", ProjectPath: ""},
			{ID: "b2c3d4e5-2222-2222-2222-222222222222", Title: "Has Title", ProjectPath: "/home/project"},
		},
	}

	var replyBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "/ls"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	body := string(replyBody)
	if !strings.Contains(body, "（无项目）") {
		t.Error("expected '（无项目）' for session with empty project path")
	}
	if !strings.Contains(body, "（无标题）") {
		t.Error("expected '（无标题）' for session with empty title")
	}
	if !strings.Contains(body, "Has Title") {
		t.Error("expected 'Has Title' in output")
	}
}

func TestOnChatBotMessage_SessionCommand_SendToNotRunningSession_Success(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
	}

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	var sentID, sentMsg string
	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Idle Session"},
		},
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			sentID = sid
			sentMsg = msg
			return nil
		},
	}

	replyReceived := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replyReceived = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   server.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: "@a1b2c3d4 hello"},
	}

	_, err := mgr.onChatBotMessage(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !replyReceived {
		t.Error("expected reply to be sent")
	}
	if sentID != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("expected send to idle session, got %q", sentID)
	}
	if sentMsg != "hello" {
		t.Errorf("expected message 'hello', got %q", sentMsg)
	}
}

// --- Sticky session routing ---

// stickyRecorder records SetLastSessionID calls.
//
// It is mutex-guarded and read via snapshot/waitFor because a message carrying
// media updates the sticky target from a goroutine (onChatBotMessage dispatches
// handleIncomingWithMedia asynchronously so the DingTalk ack is not blocked by
// the download). Asserting on the raw slice right after the synchronous call
// therefore raced the goroutine — the sticky write happens AFTER the attachment
// send, so it had not landed yet, and the slice header was read concurrently
// with the append. The failure was load-dependent, so it surfaced only on CI.
type stickyRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *stickyRecorder) add(sessionID string) {
	r.mu.Lock()
	r.calls = append(r.calls, sessionID)
	r.mu.Unlock()
}

func (r *stickyRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// waitFor blocks until the recorder holds at least want entries or the timeout
// elapses, returning the snapshot either way. Use it on any path that may
// update the sticky target from a goroutine.
func (r *stickyRecorder) waitFor(want int, timeout time.Duration) []string {
	deadline := time.Now().Add(timeout)
	for {
		got := r.snapshot()
		if len(got) >= want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// bodyCapture is the reply sink the stub webhooks write to. The handler runs on
// the httptest server's goroutine, so every access is locked — a bare *[]byte
// made `go test -race` fail even when the assertions themselves were correct.
type bodyCapture struct {
	mu  sync.Mutex
	buf []byte
}

func (c *bodyCapture) set(p []byte) {
	c.mu.Lock()
	c.buf = append(c.buf[:0], p...)
	c.mu.Unlock()
}

func (c *bodyCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buf)
}

func (c *bodyCapture) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.buf)
}

// stickyTestEnv wires a mock DB + messenger + reply-capturing webhook for the
// sticky-session tests. It returns the manager, the captured reply body, and
// the recorded last-session-id writes.
func stickyTestEnv(t *testing.T, sticky string, sessions []common.SessionInfo) (*Manager, *bodyCapture, *stickyRecorder) {
	t.Helper()

	rec := &stickyRecorder{}
	origDB := db
	t.Cleanup(func() { db = origDB })
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
		setLastFn: func(_, sessionID string) error {
			rec.add(sessionID)
			return nil
		},
	}

	origMessenger := sessionMessenger
	t.Cleanup(func() { sessionMessenger = origMessenger })
	sessionMessenger = &mockSessionMessenger{allSessions: sessions}

	reply := &bodyCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	// Registered last so it runs FIRST (cleanups are LIFO): the async inbound
	// handler must finish before the restore above swaps db/sessionMessenger out
	// from under it.
	t.Cleanup(func() { waitInboundWork(t) })

	return &Manager{}, reply, rec
}

func stickyData(webhook, text string) *chatbot.BotCallbackDataModel {
	return &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   webhook,
		Text:             chatbot.BotCallbackDataTextModel{Content: text},
	}
}

var stickySessions = []common.SessionInfo{
	{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: "/p"},
	{ID: "deadbeef-2222-2222-2222-222222222222", Title: "Other", ProjectPath: "/p"},
}

// A plain message with a recorded target must go to that session, not reply
// with the session list (the pre-change behavior).
func TestOnChatBotMessage_PlainTextGoesToStickySession(t *testing.T) {
	mgr, reply, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", stickySessions)

	var sentID, sentMsg string
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(sid, msg string, _ []model.FileEntry) error {
		sentID, sentMsg = sid, msg
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "run the tests")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sentID != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("sent to %q, want the sticky session", sentID)
	}
	if sentMsg != "run the tests" {
		t.Errorf("sent message = %q, want 'run the tests'", sentMsg)
	}
}

// A first-time sender (no recorded target) must be told how to pick, and the
// message must not be sent anywhere.
func TestOnChatBotMessage_NoStickyTargetAsksForSession(t *testing.T) {
	mgr, reply, _ := stickyTestEnv(t, "", stickySessions)

	sent := false
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(string, string, []model.FileEntry) error {
		sent = true
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "hello")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sent {
		t.Error("a message with no target session must not be sent")
	}
	if !strings.Contains(reply.String(), "/ls") {
		t.Errorf("reply should point at /ls, got %s", reply.String())
	}
}

// An explicit "@{shortID}" must override the sticky target and become the new
// sticky target after a successful send.
func TestOnChatBotMessage_ExplicitTargetOverridesAndUpdatesSticky(t *testing.T) {
	mgr, _, setCalls := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", stickySessions)

	var sentID string
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(sid, _ string, _ []model.FileEntry) error {
		sentID = sid
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "@deadbeef hi")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sentID != "deadbeef-2222-2222-2222-222222222222" {
		t.Errorf("sent to %q, want the explicitly named session", sentID)
	}
	if got := setCalls.snapshot(); len(got) != 1 || got[0] != "deadbeef-2222-2222-2222-222222222222" {
		t.Errorf("sticky target updates = %v, want one write of the explicit session", got)
	}
}

// A failed send must not move the sticky target, or the user's next unprefixed
// message would silently go to a session that just rejected one.
func TestOnChatBotMessage_FailedSendDoesNotUpdateSticky(t *testing.T) {
	mgr, _, setCalls := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", stickySessions)

	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(string, string, []model.FileEntry) error {
		return fmt.Errorf("session gone")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "@deadbeef hi")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := setCalls.snapshot(); len(got) != 0 {
		t.Errorf("sticky target must not move on a failed send, got %v", got)
	}
}

// A file message downloads and sends an attachment-only message (empty text)
// to the sticky session.
func TestOnChatBotMessage_FileGoesToStickySessionAsAttachment(t *testing.T) {
	body := "attachment-bytes"
	srv, _ := mediaTestServer(t, body, http.StatusOK)

	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, _, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sentCh := make(chan struct {
		sid   string
		msg   string
		files []model.FileEntry
	}, 1)
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(sid, msg string, files []model.FileEntry) error {
		sentCh <- struct {
			sid   string
			msg   string
			files []model.FileEntry
		}{sid, msg, files}
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "报告.pdf"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The download runs in a goroutine so the ack is not delayed.
	select {
	case got := <-sentCh:
		if got.sid != "a1b2c3d4-1111-1111-1111-111111111111" {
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
}

// A file message with no sticky target must not download anything.
func TestOnChatBotMessage_FileWithNoStickyTargetAsksForSession(t *testing.T) {
	srv, gotCode := mediaTestServer(t, "x", http.StatusOK)
	mgr, reply, _ := stickyTestEnv(t, "", nil)
	mgr.httpClient = srv.Client()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "a.txt"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Give the (should-be-absent) goroutine a chance to run.
	time.Sleep(100 * time.Millisecond)
	if gotCode.get() != "" {
		t.Errorf("must not download without a target session, got code %q", gotCode.get())
	}
	if !strings.Contains(reply.String(), "/ls") {
		t.Errorf("reply should point at /ls, got %s", reply.String())
	}
}

// A file whose sticky session has since been archived/deleted must tell the
// user to re-pick rather than downloading into nowhere.
func TestOnChatBotMessage_FileWithUnavailableStickySession(t *testing.T) {
	srv, gotCode := mediaTestServer(t, "x", http.StatusOK)
	mgr, reply, _ := stickyTestEnv(t, "deadbeef00000000", stickySessions)
	mgr.httpClient = srv.Client()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "a.txt"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	waitForReply(t, reply)
	if gotCode.get() != "" {
		t.Errorf("must not download when the sticky session is gone, got code %q", gotCode.get())
	}
	if !strings.Contains(reply.String(), "/ls") {
		t.Errorf("reply should point at /ls, got %s", reply.String())
	}
}

// A media message arriving with no session messenger wired up must produce a
// visible reply instead of failing silently.
func TestOnChatBotMessage_FileWithNoMessenger(t *testing.T) {
	mgr, reply, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", stickySessions)
	sessionMessenger = nil

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "a.txt"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "会话服务不可用") {
		t.Errorf("reply should say the session service is unavailable, got %s", reply.String())
	}
}

// A download failure must be reported to the user and must not send an
// attachment to the session.
func TestOnChatBotMessage_FileDownloadFailureReplies(t *testing.T) {
	// A 403 from the blob endpoint makes DownloadAttachment fail.
	srv, _ := mediaTestServer(t, "denied", http.StatusForbidden)
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
	}
	mgr, reply, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := make(chan []model.FileEntry, 1)
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(_, _ string, files []model.FileEntry) error {
		sent <- files
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "a.txt"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "下载失败") {
		t.Errorf("reply should report the download failure, got %s", reply.String())
	}
	select {
	case files := <-sent:
		t.Errorf("a failed download must not send an attachment, got %d files", len(files))
	case <-time.After(200 * time.Millisecond):
	}
}

// An oversized file must produce the size-specific message rather than the
// generic download-failure text.
func TestOnChatBotMessage_FileTooLargeRepliesWithSizeLimit(t *testing.T) {
	orig := model.UploadMaxSizeMB
	model.UploadMaxSizeMB = 1
	t.Cleanup(func() { model.UploadMaxSizeMB = orig })

	srv, _ := mediaTestServer(t, strings.Repeat("a", 2*1024*1024), http.StatusOK)
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: t.TempDir()},
	}
	mgr, reply, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "big.bin"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "大小上限") {
		t.Errorf("reply should mention the size limit, got %s", reply.String())
	}
}

// A send failure after a successful download must be reported, and the sticky
// target must not move.
func TestOnChatBotMessage_FileSendFailureReplies(t *testing.T) {
	srv, _ := mediaTestServer(t, "bytes", http.StatusOK)
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: t.TempDir()},
	}
	mgr, reply, setCalls := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(_, _ string, _ []model.FileEntry) error {
		return fmt.Errorf("session busy")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "file"
	data.Content = map[string]any{"downloadCode": "code-1", "fileName": "a.txt"}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "发送文件失败") {
		t.Errorf("reply should report the send failure, got %s", reply.String())
	}
	if got := setCalls.snapshot(); len(got) != 0 {
		t.Errorf("a failed send must not update the sticky target, got %v", got)
	}
}

// waitForReply blocks until the async media handler has written its reply.
func waitForReply(t *testing.T, reply *bodyCapture) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if reply.Len() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for a reply")
}

// TestParseInbound_RichTextReadsTextFromContent pins the exact defect: a
// richText message carries its text in content, NOT in data.Text.Content.
// Routing on data.Text.Content is what produced the empty send.
func TestParseInbound_RichTextReadsTextFromContent(t *testing.T) {
	data := &chatbot.BotCallbackDataModel{
		Msgtype: "richText",
		Text:    chatbot.BotCallbackDataTextModel{Content: ""}, // empty for richText
		Content: map[string]any{"richText": []any{
			map[string]any{"text": "@deadbeef 看看这个"},
			map[string]any{"downloadCode": "code-1", "type": "picture"},
		}},
	}

	text, media := parseInbound(data.Msgtype, data)

	if text != "@deadbeef 看看这个" {
		t.Errorf("text = %q, want the richText body", text)
	}
	if len(media) != 1 {
		t.Fatalf("media = %d, want 1", len(media))
	}
	if media[0].code != "code-1" {
		t.Errorf("media code = %q, want code-1", media[0].code)
	}
	// A richText picture element carries no name, so it gets the picture default.
	if media[0].filename != "image.png" {
		t.Errorf("media filename = %q, want image.png", media[0].filename)
	}
}

// sentMessage is what a session received, captured by the mock messenger.
type sentMessage struct {
	sid   string
	msg   string
	files []model.FileEntry
}

// richTextEnv builds a manager wired for a richText end-to-end test: a working
// media server, two sessions sharing a real temp project dir, and a channel
// capturing what reaches the session. The sticky target is the first session,
// so only a correctly parsed "@{shortID}" reaches the second.
func richTextEnv(t *testing.T) (*Manager, *bodyCapture, chan sentMessage, *stickyRecorder) {
	t.Helper()

	srv, _ := mediaTestServer(t, "image-bytes", http.StatusOK)
	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Sticky Session", ProjectPath: project},
		{ID: "deadbeef-2222-2222-2222-222222222222", Title: "Named Session", ProjectPath: project},
	}
	mgr, reply, setCalls := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := make(chan sentMessage, 4)
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(sid, msg string, files []model.FileEntry) error {
		sent <- sentMessage{sid, msg, files}
		return nil
	}
	return mgr, reply, sent, setCalls
}

// The reported bug: "@session-id" together with an image. DingTalk delivers it
// as richText; before the fix both the target and the image were dropped and an
// EMPTY message was posted to the sticky session.
func TestOnChatBotMessage_RichTextRoutesExplicitTargetWithImage(t *testing.T) {
	const named = "deadbeef-2222-2222-2222-222222222222"
	// Sticky points elsewhere, so only a correctly parsed @id reaches `named`.
	mgr, _, sent, setCalls := richTextEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Text = chatbot.BotCallbackDataTextModel{Content: ""} // empty for richText
	data.Content = map[string]any{"richText": []any{
		map[string]any{"text": "@deadbeef 看看这张图"},
		map[string]any{"downloadCode": "code-1", "type": "picture"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if got.sid != named {
			t.Errorf("sent to %q, want the explicitly named session", got.sid)
		}
		if got.msg != "看看这张图" {
			t.Errorf("message = %q, want the text after the @id", got.msg)
		}
		if len(got.files) != 1 {
			t.Fatalf("files = %d, want the attached image", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out: the richText message was never delivered")
	}

	// The sticky write happens on the media goroutine AFTER the attachment send
	// (which we already awaited above), so wait for it rather than reading the
	// recorder concurrently with the goroutine's append.
	if got := setCalls.waitFor(1, 5*time.Second); len(got) != 1 || got[0] != named {
		t.Errorf("sticky target updates = %v, want one write of the named session", got)
	}
}

// A richText message with text but no image must send its text, not an empty
// message (the pre-fix behavior for every richText message).
func TestOnChatBotMessage_RichTextTextOnlyStillSends(t *testing.T) {
	mgr, _, sent, _ := richTextEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Content = map[string]any{"richText": []any{
		map[string]any{"text": "just some formatted text"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if got.msg != "just some formatted text" {
			t.Errorf("message = %q, want the richText body", got.msg)
		}
		if len(got.files) != 0 {
			t.Errorf("files = %d, want none", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the text to be sent")
	}
}

// An unsupported type (no text, no media) must produce a hint, never an empty
// send to the session.
func TestOnChatBotMessage_UnsupportedTypeRepliesInsteadOfEmptySend(t *testing.T) {
	mgr, reply, sent, _ := richTextEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "audio" // no text, nothing downloadable

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		t.Fatalf("nothing must be sent to the session, got msg=%q", got.msg)
	case <-time.After(300 * time.Millisecond):
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "暂不支持") {
		t.Errorf("reply should explain the unsupported type, got %s", reply.String())
	}
}

// A richText message with images but no text still delivers the images.
func TestOnChatBotMessage_RichTextMediaOnlySendsAttachments(t *testing.T) {
	mgr, _, sent, _ := richTextEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Content = map[string]any{"richText": []any{
		map[string]any{"downloadCode": "code-1", "type": "picture"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if got.msg != "" {
			t.Errorf("message = %q, want empty for a media-only richText", got.msg)
		}
		if len(got.files) != 1 {
			t.Fatalf("files = %d, want 1", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the attachment")
	}
}

// The attachment count cap must truncate rather than download everything, and
// the reply must say so.
func TestOnChatBotMessage_RichTextCappedAtMaxFiles(t *testing.T) {
	orig := model.UploadMaxFiles
	model.UploadMaxFiles = 2
	t.Cleanup(func() { model.UploadMaxFiles = orig })

	mgr, reply, sent, _ := richTextEnv(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Content = map[string]any{"richText": []any{
		map[string]any{"downloadCode": "code-1"},
		map[string]any{"downloadCode": "code-2"},
		map[string]any{"downloadCode": "code-3"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sent:
		if len(got.files) != 2 {
			t.Errorf("files = %d, want the 2 allowed by the cap", len(got.files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the attachments")
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "上限") {
		t.Errorf("reply should mention the attachment cap, got %s", reply.String())
	}
}

// A partial download failure must not discard the whole message: the files that
// did download are sent, and the reply names how many failed.
func TestOnChatBotMessage_RichTextPartialDownloadSendsRest(t *testing.T) {
	// The download API succeeds only for the first code; the rest 500.
	var calls int
	mux := http.NewServeMux()
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"downloadUrl":"http://` + r.Host + `/blob"}`))
	})
	mux.HandleFunc("/blob", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok-bytes"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	origURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL + "/download"
	t.Cleanup(func() { dingtalkMessageFileURL = origURL })

	project := t.TempDir()
	sessions := []common.SessionInfo{
		{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "S", ProjectPath: project},
	}
	mgr, reply, _ := stickyTestEnv(t, "a1b2c3d4-1111-1111-1111-111111111111", sessions)
	mgr.httpClient = srv.Client()
	mgr.cfg = &model.DingTalkConfig{AppKey: "test-app-key"}
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)

	sent := make(chan []model.FileEntry, 1)
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(_, _ string, files []model.FileEntry) error {
		sent <- files
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Content = map[string]any{"richText": []any{
		map[string]any{"downloadCode": "good"},
		map[string]any{"downloadCode": "bad"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case files := <-sent:
		if len(files) != 1 {
			t.Errorf("files = %d, want only the one that downloaded", len(files))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a partial failure must still deliver the successful attachment")
	}

	waitForReply(t, reply)
	if !strings.Contains(reply.String(), "下载失败") {
		t.Errorf("reply should name the failure, got %s", reply.String())
	}
}

// ============================================================================
// /show /stop /new tests
// ============================================================================

// pushCommandEnv installs a mock DB + messenger and returns a manager plus a
// server capturing the reply body. The sticky target is "a1b2c3d4-1111".
func pushCommandEnv(t *testing.T, m *mockSessionMessenger) (*Manager, *[]byte) {
	t.Helper()
	origDB, origMsg := db, sessionMessenger
	t.Cleanup(func() { db, sessionMessenger = origDB, origMsg })

	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "a1b2c3d4-1111", nil },
	}
	if m.allSessions == nil {
		m.allSessions = []common.SessionInfo{{ID: "a1b2c3d4-1111", Title: "Sticky"}}
	}
	sessionMessenger = m

	body := new([]byte)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLAWBENCH_TEST_WEBHOOK", server.URL)
	return &Manager{}, body
}

func pushCommandData(t *testing.T, text string) *chatbot.BotCallbackDataModel {
	t.Helper()
	return &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff123",
		SenderNick:       "TestUser",
		ConversationId:   "conv1",
		SessionWebhook:   os.Getenv("CLAWBENCH_TEST_WEBHOOK"),
		Text:             chatbot.BotCallbackDataTextModel{Content: text},
	}
}

func TestOnChatBotMessage_ShowLastReply(t *testing.T) {
	m := &mockSessionMessenger{lastReply: "the full answer", lastReplyOK: true}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "the full answer") {
		t.Errorf("expected the last reply in the response, got %s", *body)
	}
}

func TestOnChatBotMessage_ShowEmptyReply(t *testing.T) {
	m := &mockSessionMessenger{lastReplyOK: false}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "还没有已完成的回复") {
		t.Errorf("expected the empty-reply hint, got %s", *body)
	}
}

func TestOnChatBotMessage_ShowExplicitTarget(t *testing.T) {
	m := &mockSessionMessenger{
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111", Title: "Sticky"},
			{ID: "b2c3d4e5-2222", Title: "Other"},
		},
		lastReply: "other answer", lastReplyOK: true,
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show b2c3d4e5")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "other answer") {
		t.Errorf("expected the other session's reply, got %s", *body)
	}
}

func TestOnChatBotMessage_StopRunningSession(t *testing.T) {
	m := &mockSessionMessenger{wasRunning: true, cleared: 2}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/stop")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := string(*body)
	if !strings.Contains(out, "已停止") {
		t.Errorf("expected stop confirmation, got %s", out)
	}
	if !strings.Contains(out, "2") {
		t.Errorf("expected cleared count in the reply, got %s", out)
	}
}

func TestOnChatBotMessage_StopIdleSession(t *testing.T) {
	m := &mockSessionMessenger{wasRunning: false, cleared: 0}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/stop")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// An idle stop must not claim it stopped a running turn.
	if !strings.Contains(string(*body), "未在运行") {
		t.Errorf("expected the idle wording, got %s", *body)
	}
}

func TestOnChatBotMessage_NewListsProjects(t *testing.T) {
	m := &mockSessionMessenger{
		projects: []common.ProjectRef{
			{Index: 1, Path: "/proj/alpha", Exists: true},
			{Index: 2, Path: "/proj/beta", Exists: true},
		},
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := string(*body)
	if !strings.Contains(out, "/proj/alpha") || !strings.Contains(out, "/proj/beta") {
		t.Errorf("expected both projects in the list, got %s", out)
	}
	if !strings.Contains(out, "1.") || !strings.Contains(out, "2.") {
		t.Errorf("expected 1-based indices, got %s", out)
	}
}

func TestOnChatBotMessage_NewCreatesSessionAndMovesSticky(t *testing.T) {
	var createdIn string
	var stickySet string
	m := &mockSessionMessenger{
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createFn: func(path string) (string, string, error) {
			createdIn = path
			return "f1e2d3c4-0000-0000-0000-000000000000", "新会话 1", nil
		},
	}
	mgr, body := pushCommandEnv(t, m)

	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "a1b2c3d4-1111", nil },
		setLastFn: func(_, sid string) error { stickySet = sid; return nil },
	}
	t.Cleanup(func() { db = origDB })

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new 1")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if createdIn != "/proj/alpha" {
		t.Errorf("created in %q, want /proj/alpha", createdIn)
	}
	if stickySet != "f1e2d3c4-0000-0000-0000-000000000000" {
		t.Errorf("sticky target = %q, want the new session", stickySet)
	}
	if !strings.Contains(string(*body), "@f1e2d3c4") {
		t.Errorf("expected the new short id in the reply, got %s", *body)
	}
	// The reply must name the PROJECT the session landed in, not the session's
	// own title — otherwise the user cannot tell which project was chosen (and
	// cannot notice a shifted /new index).
	if !strings.Contains(string(*body), "/proj/alpha") {
		t.Errorf("expected the project path in the reply, got %s", *body)
	}
}

func TestOnChatBotMessage_NewOutOfRange(t *testing.T) {
	var called bool
	m := &mockSessionMessenger{
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createFn: func(string) (string, string, error) { called = true; return "", "", nil },
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new 9")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called {
		t.Error("must not create a session for an out-of-range index")
	}
	if !strings.Contains(string(*body), "超出范围") {
		t.Errorf("expected out-of-range error, got %s", *body)
	}
}

func TestOnChatBotMessage_NewMissingDirWarns(t *testing.T) {
	m := &mockSessionMessenger{
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/gone", Exists: false}},
		createFn: func(string) (string, string, error) {
			return "f1e2d3c4-0000-0000-0000-000000000000", "新会话 1", nil
		},
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new 1")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "目录已不存在") {
		t.Errorf("expected a missing-directory warning, got %s", *body)
	}
}

func TestOnChatBotMessage_ShowNoMessenger(t *testing.T) {
	origDB, origMsg := db, sessionMessenger
	t.Cleanup(func() { db, sessionMessenger = origDB, origMsg })
	// A sticky target is required to reach the handler at all: without one the
	// command degrades to the no-target hint before the messenger is consulted.
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "a1b2c3d4-1111", nil },
	}
	sessionMessenger = nil

	body := new([]byte)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1", SenderStaffId: "s1", ConversationId: "c1",
		SessionWebhook: server.URL,
		Text:           chatbot.BotCallbackDataTextModel{Content: "/show"},
	}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %s", *body)
	}
}

func TestOnChatBotMessage_ShowResolveFails(t *testing.T) {
	m := &mockSessionMessenger{}
	mgr, body := pushCommandEnv(t, m)

	// No arg and no sticky target → the resolver errors out.
	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "尚未选择会话") {
		t.Errorf("expected the no-target hint, got %s", *body)
	}
}

func TestOnChatBotMessage_ShowReplyReadFails(t *testing.T) {
	m := &mockSessionMessenger{lastReplyErr: errTestFailure}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "会话不可用") {
		t.Errorf("expected the session-unavailable reply, got %s", *body)
	}
}

func TestOnChatBotMessage_StopNoMessenger(t *testing.T) {
	origDB, origMsg := db, sessionMessenger
	t.Cleanup(func() { db, sessionMessenger = origDB, origMsg })
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "a1b2c3d4-1111", nil },
	}
	sessionMessenger = nil

	body := new([]byte)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1", SenderStaffId: "s1", ConversationId: "c1",
		SessionWebhook: server.URL,
		Text:           chatbot.BotCallbackDataTextModel{Content: "/stop"},
	}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %s", *body)
	}
}

func TestOnChatBotMessage_StopResolveFails(t *testing.T) {
	m := &mockSessionMessenger{}
	mgr, body := pushCommandEnv(t, m)

	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/stop")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "尚未选择会话") {
		t.Errorf("expected the no-target hint, got %s", *body)
	}
}

func TestOnChatBotMessage_StopFails(t *testing.T) {
	m := &mockSessionMessenger{
		stopFn: func(string) (bool, int, error) { return false, 0, errTestFailure },
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/stop")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "test failure") {
		t.Errorf("expected the underlying error, got %s", *body)
	}
}

func TestOnChatBotMessage_NewNoMessenger(t *testing.T) {
	origDB, origMsg := db, sessionMessenger
	t.Cleanup(func() { db, sessionMessenger = origDB, origMsg })
	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = nil

	body := new([]byte)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	mgr := &Manager{}
	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1", SenderStaffId: "s1", ConversationId: "c1",
		SessionWebhook: server.URL,
		Text:           chatbot.BotCallbackDataTextModel{Content: "/new"},
	}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "会话服务不可用") {
		t.Errorf("expected the service-unavailable reply, got %s", *body)
	}
}

func TestOnChatBotMessage_NewListProjectsFails(t *testing.T) {
	m := &mockSessionMessenger{projectsErr: errTestFailure}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Must be the /new-specific copy, not the subscribe copy ("已订阅…").
	if !strings.Contains(string(*body), "获取项目列表失败") {
		t.Errorf("expected the project-list-failure reply, got %s", *body)
	}
}

func TestOnChatBotMessage_NewProjectNotFound(t *testing.T) {
	m := &mockSessionMessenger{
		projects: []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new /nope")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "未找到该项目") {
		t.Errorf("expected the project-not-found error, got %s", *body)
	}
}

func TestOnChatBotMessage_NewCreateFails(t *testing.T) {
	m := &mockSessionMessenger{
		projects:  []common.ProjectRef{{Index: 1, Path: "/proj/alpha", Exists: true}},
		createErr: errTestFailure,
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/new 1")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(*body), "test failure") {
		t.Errorf("expected the create error, got %s", *body)
	}
}

// ============================================================================
// Commands must not be swallowed by the attachment path
// ============================================================================

// commandWithMediaReply runs one richText message carrying `text` plus an image
// and returns (what reached a session, the raw reply body). The reply webhook is
// a dedicated server because richTextEnv's captured buffer belongs to a
// different one.
func commandWithMediaReply(t *testing.T, text string) (sent *sentMessage, reply string) {
	t.Helper()
	mgr, _, sentCh, _ := richTextEnv(t)

	var mu sync.Mutex
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = b
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	data := stickyData(server.URL, "")
	data.Msgtype = "richText"
	data.Text = chatbot.BotCallbackDataTextModel{Content: ""} // empty for richText
	data.Content = map[string]any{"richText": []any{
		map[string]any{"text": text},
		map[string]any{"downloadCode": "code-1", "type": "picture"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sentCh:
		sent = &got
	case <-time.After(300 * time.Millisecond):
	}

	mu.Lock()
	defer mu.Unlock()
	return sent, string(body)
}

// A slash command sent together with an image used to fall through the media
// path: it is not RouteToSession, so ResolveTarget resolved the sticky session
// and SendMessageToSession received Route.Message — which is empty for a
// command. The command word vanished and the session got a bare attachment.
func TestOnChatBotMessage_CommandWithAttachmentIsRefused(t *testing.T) {
	for _, text := range []string{"/new", "/stop", "/show", "/new 1"} {
		t.Run(text, func(t *testing.T) {
			sent, reply := commandWithMediaReply(t, text)

			if sent != nil {
				t.Fatalf("command %q must not be delivered to session %q (msg=%q, files=%d)",
					text, sent.sid, sent.msg, len(sent.files))
			}
			command := strings.Fields(text)[0]
			if !strings.Contains(reply, command) {
				t.Errorf("reply should name %q, got %s", command, reply)
			}
			if !strings.Contains(reply, "不能和附件一起发送") {
				t.Errorf("reply should explain the refusal, got %s", reply)
			}
		})
	}
}

// A first-time user (no sticky target) sending "/new" with an image must get the
// command refusal, not the bare "no target session" resolver error.
func TestOnChatBotMessage_CommandWithAttachmentNoSticky(t *testing.T) {
	mgr, _, sentCh, _ := richTextEnv(t)
	origDB := db
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	var mu sync.Mutex
	var body []byte
	replyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = b
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(replyServer.Close)

	data := stickyData(replyServer.URL, "")
	data.Msgtype = "richText"
	data.Text = chatbot.BotCallbackDataTextModel{Content: ""}
	data.Content = map[string]any{"richText": []any{
		map[string]any{"text": "/new"},
		map[string]any{"downloadCode": "code-1", "type": "picture"},
	}}

	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	select {
	case got := <-sentCh:
		t.Fatalf("nothing may be delivered, got session %q", got.sid)
	case <-time.After(300 * time.Millisecond):
	}
	mu.Lock()
	out := string(body)
	mu.Unlock()
	if strings.Contains(out, "no target session") {
		t.Errorf("raw resolver error leaked: %s", out)
	}
	if !strings.Contains(out, "不能和附件一起发送") {
		t.Errorf("expected the command refusal, got %s", out)
	}
}

// The guard must not over-reach: ordinary text plus an image is still delivered.
func TestOnChatBotMessage_TextWithAttachmentStillDelivered(t *testing.T) {
	sent, reply := commandWithMediaReply(t, "看看这张图")
	if sent == nil {
		t.Fatalf("text + image must still be delivered (reply=%s)", reply)
	}
	if sent.msg != "看看这张图" {
		t.Errorf("msg = %q, want the text", sent.msg)
	}
	if len(sent.files) != 1 {
		t.Errorf("files = %d, want 1", len(sent.files))
	}
}

// A /show issued while a turn is still generating must SAY that the text below
// belongs to the previous turn. The streaming row is deliberately excluded, so
// without the note the user reads an old answer as the reply to the question
// they just asked.
func TestOnChatBotMessage_ShowWhileRunningSaysPreviousTurn(t *testing.T) {
	m := &mockSessionMessenger{
		lastReply: "the previous answer", lastReplyOK: true,
		// The sticky session has a live runner.
		runningSessions: []common.SessionInfo{{ID: "a1b2c3d4-1111"}},
	}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := string(*body)
	if !strings.Contains(out, "上一条") {
		t.Errorf("expected the previous-turn note, got %s", out)
	}
	if !strings.Contains(out, "the previous answer") {
		t.Errorf("expected the previous answer to still be shown, got %s", out)
	}
}

// The note must NOT appear when the session is idle — it would be wrong and
// would train users to ignore it.
func TestOnChatBotMessage_ShowWhileIdleHasNoNote(t *testing.T) {
	m := &mockSessionMessenger{lastReply: "the answer", lastReplyOK: true}
	mgr, body := pushCommandEnv(t, m)

	if _, err := mgr.onChatBotMessage(context.Background(), pushCommandData(t, "/show")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(string(*body), "上一条") {
		t.Errorf("idle session must not carry the running note, got %s", *body)
	}
}

// "/ls" is a command too. Answering it while discarding the attachment loses the
// user's file with no warning, so the command/attachment refusal must be checked
// BEFORE the list branch.
func TestHandleIncomingWithMedia_ListSessionsWithAttachmentIsRefused(t *testing.T) {
	mgr, reply, _ := stickyTestEnv(t, "", stickySessions)

	var sentTo string
	sessionMessenger.(*mockSessionMessenger).SendMessageFn = func(sid, _ string, _ []model.FileEntry) error {
		sentTo = sid
		return nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply.set(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mgr.handleIncomingWithMedia(context.Background(), stickyData(server.URL, "/ls"), dmScope("staff123"), "/ls",
		[]mediaRef{{code: "code1", filename: "a.png"}}, nil)

	if sentTo != "" {
		t.Errorf("a refused command must not reach a session, got %q", sentTo)
	}
	got := reply.String()
	if !strings.Contains(got, common.CommandWithAttachmentText(common.SessionListCommand)) {
		t.Errorf("expected the command/attachment refusal, got %s", got)
	}
	if strings.Contains(got, common.T("PushSessionListIntro")) {
		t.Errorf("the list must not be answered when the attachment is refused, got %s", got)
	}
}

func TestDefaultSessionID_PrefersBoundOverSticky(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		getBoundFn: func(string) (string, error) { return "bound-session", nil },
		getLastFn:  func(string) (string, error) { return "sticky-session", nil },
	}

	mgr := &Manager{}
	if got := mgr.defaultSessionID(dmScope("staff123")); got != "bound-session" {
		t.Fatalf("defaultSessionID = %q, want the bound session", got)
	}
}

func TestDefaultSessionID_FallsBackToSticky(t *testing.T) {
	origDB := db
	defer func() { db = origDB }()
	db = &mockDBWithCallback{
		getBoundFn: func(string) (string, error) { return "", nil },
		getLastFn:  func(string) (string, error) { return "sticky-session", nil },
	}

	mgr := &Manager{}
	if got := mgr.defaultSessionID(dmScope("staff123")); got != "sticky-session" {
		t.Fatalf("defaultSessionID = %q, want the sticky session", got)
	}
}

// Bidirectional sync follows only an explicit @短ID. A message that merely
// lands in the sticky session must not turn that session into a mirrored one,
// while naming a session with @ must replace the previous marker.
func TestOnChatBotMessage_SyncMarkerOnlyOnExplicitAt(t *testing.T) {
	const sticky = "a1b2c3d4-1111-1111-1111-111111111111"
	const named = "deadbeef-2222-2222-2222-222222222222"
	mgr, _, _, _ := richTextEnv(t)

	var syncSession string
	var mu sync.Mutex
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
		setLastFn: func(_, _ string) error { return nil },
		setSyncFn: func(_, sessionID string) error {
			mu.Lock()
			syncSession = sessionID
			mu.Unlock()
			return nil
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "plain message")); err != nil {
		t.Fatalf("plain message: %v", err)
	}
	waitInboundWork(t)
	mu.Lock()
	got := syncSession
	mu.Unlock()
	if got != "" {
		t.Fatalf("sticky-only message must not set sync marker, got %q", got)
	}

	if _, err := mgr.onChatBotMessage(context.Background(), stickyData(server.URL, "@deadbeef 看看")); err != nil {
		t.Fatalf("explicit @ message: %v", err)
	}
	waitInboundWork(t)
	mu.Lock()
	got = syncSession
	mu.Unlock()
	if got != named {
		t.Fatalf("explicit @ must set sync marker to %q, got %q", named, got)
	}
}
