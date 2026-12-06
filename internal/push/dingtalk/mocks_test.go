package dingtalk

import (
	"fmt"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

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
