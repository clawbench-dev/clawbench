package dingtalk

import (
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

func TestResolveShortSessionID_NoMessenger(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()
	sessionMessenger = nil

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err == nil {
		t.Error("expected error when no session messenger")
	}
}

func TestResolveShortSessionID_RunningFirst(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Running Session"},
		},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Running Session"},
			{ID: "a1b2c3d4-2222-2222-2222-222222222222", Title: "Old Session"},
		},
	}

	id, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("expected running session, got %q", id)
	}
}

func TestResolveShortSessionID_ConflictInRunning(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111"},
			{ID: "a1b2c3d4-2222-2222-2222-222222222222"},
		},
	}

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err == nil {
		t.Error("expected error for conflicting short IDs in running sessions")
	}
}

func TestResolveShortSessionID_FallbackToAll(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-2222-2222-2222-222222222222", Title: "Old Session"},
		},
	}

	id, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "a1b2c3d4-2222-2222-2222-222222222222" {
		t.Errorf("expected all-sessions fallback, got %q", id)
	}
}

func TestResolveShortSessionID_NotFound(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions:     []common.SessionInfo{},
	}

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "deadbeef")
	if err == nil {
		t.Error("expected error for not found session")
	}
}

func TestResolveShortSessionID_CaseInsensitive(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111", Title: "Session"},
		},
	}

	id, _, err := common.ResolveShortSessionID(sessionMessenger, "A1B2C3D4")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "a1b2c3d4-1111-1111-1111-111111111111" {
		t.Errorf("expected case-insensitive match, got %q", id)
	}
}

func TestParseSessionCommand(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantID    string
		wantMsg   string
		wantMatch bool
	}{
		{"standard", "@a1b2c3d4 继续修改", "a1b2c3d4", "继续修改", true},
		{"no message", "@a1b2c3d4", "a1b2c3d4", "", true},
		{"extra spaces", "@a1b2c3d4   hello world", "a1b2c3d4", "hello world", true},
		{"not a command", "hello world", "", "", false},
		{"at but wrong format", "@abc hello", "", "", false},
		{"exactly 8 hex", "@deadbeef test", "deadbeef", "test", true},
		{"uppercase hex", "@A1B2C3D4 test", "A1B2C3D4", "test", true},
		{"7 chars not match", "@abcdef1 test", "", "", false},
		{"9 chars now matches", "@a1b2c3d4e test", "a1b2c3d4e", "test", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, msg, ok := common.ParseSessionCommand(tt.input)
			if ok != tt.wantMatch {
				t.Errorf("ParseSessionCommand(%q) ok = %v, want %v", tt.input, ok, tt.wantMatch)
			}
			if ok {
				if id != tt.wantID {
					t.Errorf("id = %q, want %q", id, tt.wantID)
				}
				if msg != tt.wantMsg {
					t.Errorf("msg = %q, want %q", msg, tt.wantMsg)
				}
			}
		})
	}
}

func TestResolveShortSessionID_ConflictInAllSessions(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessenger{
		runningSessions: []common.SessionInfo{},
		allSessions: []common.SessionInfo{
			{ID: "a1b2c3d4-1111-1111-1111-111111111111"},
			{ID: "a1b2c3d4-2222-2222-2222-222222222222"},
		},
	}

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err == nil {
		t.Error("expected error for conflicting short IDs in all sessions")
	}
}

func TestResolveShortSessionID_FindRunningError(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessengerWithErr{
		runningErr: fmt.Errorf("db error"),
	}

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err == nil {
		t.Error("expected error when FindSessionsByPrefix(running) fails")
	}
	if !strings.Contains(err.Error(), "find running sessions") {
		t.Errorf("expected 'find running sessions' in error, got %q", err.Error())
	}
}

func TestResolveShortSessionID_FindAllError(t *testing.T) {
	orig := sessionMessenger
	defer func() { sessionMessenger = orig }()

	sessionMessenger = &mockSessionMessengerWithErr{
		allErr: fmt.Errorf("db error"),
	}

	_, _, err := common.ResolveShortSessionID(sessionMessenger, "a1b2c3d4")
	if err == nil {
		t.Error("expected error when FindSessionsByPrefix(all) fails")
	}
	if !strings.Contains(err.Error(), "find sessions") {
		t.Errorf("expected 'find sessions' in error, got %q", err.Error())
	}
}

func TestFormatSessionLabel_EmptyTitle(t *testing.T) {
	label := common.FormatSessionLabel("a1b2c3d4-1111-1111-1111-111111111111", "")
	if label != "会话 a1b2c3d4" {
		t.Errorf("expected '会话 a1b2c3d4', got %q", label)
	}
}

func TestFormatSessionLabel_WithTitle(t *testing.T) {
	label := common.FormatSessionLabel("a1b2c3d4-1111-1111-1111-111111111111", "My Session")
	if label != "My Session" {
		t.Errorf("expected 'My Session', got %q", label)
	}
}

// mockSessionMessengerWithErr supports error returns for FindSessionsByPrefix.
type mockSessionMessengerWithErr struct {
	runningSessions []common.SessionInfo
	allSessions     []common.SessionInfo
	runningErr      error
	allErr          error
}

func (m *mockSessionMessengerWithErr) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	if runningOnly && m.runningErr != nil {
		return nil, m.runningErr
	}
	if !runningOnly && m.allErr != nil {
		return nil, m.allErr
	}
	src := m.allSessions
	if runningOnly {
		src = m.runningSessions
	}
	lowerPrefix := strings.ToLower(prefix)
	var result []common.SessionInfo
	for _, s := range src {
		if len(s.ID) >= len(lowerPrefix) && strings.ToLower(s.ID[:len(lowerPrefix)]) == lowerPrefix {
			result = append(result, s)
		}
	}
	return result, nil
}

func (m *mockSessionMessengerWithErr) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	return m.allSessions, nil
}

func (m *mockSessionMessengerWithErr) IsSessionRunning(sessionID string) bool {
	for _, s := range m.runningSessions {
		if s.ID == sessionID {
			return true
		}
	}
	return false
}

func (m *mockSessionMessengerWithErr) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	for _, s := range m.allSessions {
		if s.ID == sessionID {
			return s, nil
		}
	}
	return common.SessionInfo{}, fmt.Errorf("session %s not found", sessionID)
}

func (m *mockSessionMessengerWithErr) SendMessageToSession(sessionID, message string, files []model.FileEntry) error {
	return nil
}

// mockSessionMessenger implements SessionMessenger for testing.
type mockSessionMessenger struct {
	runningSessions []common.SessionInfo
	allSessions     []common.SessionInfo
	sendErr         error
	listErr         error
	SendMessageFn   func(sid, msg string, files []model.FileEntry) error

	// Capabilities for /show, /stop and /new.
	lastReply       string
	lastReplyOK     bool
	lastReplyErr    error
	wasRunning      bool
	cleared         int
	stopFn          func(sessionID string) (bool, int, error)
	projects        []common.ProjectRef
	projectsErr     error
	newSessionID    string
	newSessionTitle string
	createErr       error
	createFn        func(path string) (string, string, error)

	// Optional common.ModelSwitcher capability, used by the "/model" command.
	models       []common.ModelOption
	currentModel string
	modelSet     string
	setModelErr  error
}

// ListSessionModels and SetSessionModel satisfy common.ModelSwitcher so the
// "/model" command can be driven through the router.
func (m *mockSessionMessenger) ListSessionModels(string) ([]common.ModelOption, string, error) {
	return m.models, m.currentModel, nil
}

func (m *mockSessionMessenger) SetSessionModel(_, modelID string) error {
	if m.setModelErr != nil {
		return m.setModelErr
	}
	m.modelSet = modelID
	return nil
}

func (m *mockSessionMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	src := m.allSessions
	if runningOnly {
		src = m.runningSessions
	}
	lowerPrefix := strings.ToLower(prefix)
	var result []common.SessionInfo
	for _, s := range src {
		if len(s.ID) >= len(lowerPrefix) && strings.ToLower(s.ID[:len(lowerPrefix)]) == lowerPrefix {
			result = append(result, s)
		}
	}
	return result, nil
}

func (m *mockSessionMessenger) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.allSessions, nil
}

func (m *mockSessionMessenger) IsSessionRunning(sessionID string) bool {
	for _, s := range m.runningSessions {
		if s.ID == sessionID {
			return true
		}
	}
	return false
}

func (m *mockSessionMessenger) SendMessageToSession(sessionID, message string, files []model.FileEntry) error {
	if m.SendMessageFn != nil {
		return m.SendMessageFn(sessionID, message, files)
	}
	return m.sendErr
}

// GetSessionInfo returns metadata for a session in allSessions.
func (m *mockSessionMessenger) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	for _, s := range m.allSessions {
		if s.ID == sessionID {
			return s, nil
		}
	}
	return common.SessionInfo{}, fmt.Errorf("session %s not found", sessionID)
}

// ---- capabilities added for /show /stop /new ----

func (m *mockSessionMessengerWithErr) LastAssistantReply(string) (string, bool, error) {
	return "", false, nil
}

func (m *mockSessionMessengerWithErr) StopAndClearSession(string) (bool, int, error) {
	return false, 0, nil
}

func (m *mockSessionMessengerWithErr) ListProjects() ([]common.ProjectRef, error) {
	return nil, nil
}

func (m *mockSessionMessengerWithErr) CreateSessionInProject(string) (string, string, error) {
	return "", "", nil
}

func (m *mockSessionMessenger) LastAssistantReply(sessionID string) (string, bool, error) {
	if m.lastReplyErr != nil {
		return "", false, m.lastReplyErr
	}
	return m.lastReply, m.lastReplyOK, nil
}

func (m *mockSessionMessenger) StopAndClearSession(sessionID string) (bool, int, error) {
	if m.stopFn != nil {
		return m.stopFn(sessionID)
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
