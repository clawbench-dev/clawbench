package handler

import (
	"net/http"
	"testing"
	"time"

	"clawbench/internal/service"

	"github.com/stretchr/testify/require"
)

// scheduledSession 建一个属于测试项目的会话，返回会话 id。
func scheduledSession(t *testing.T, projectDir string) string {
	t.Helper()
	sessionID, err := service.CreateSession(projectDir, "claude", "scheduled-errors", "", "", "default", "chat")
	require.NoError(t, err)
	return sessionID
}

// TestScheduledMessageHandler_MethodNotAllowed 确认不认识的方法被拒。
func TestScheduledMessageHandler_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPut, "/api/ai/scheduled?session_id=x", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}

// TestScheduledCreate_Validation 覆盖创建口的每一条拒绝路径。
func TestScheduledCreate_Validation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)
	future := time.Now().Add(time.Hour).Truncate(time.Second).Format(time.RFC3339)

	cases := []struct {
		name   string
		target string
		body   any
		status int
	}{
		{"missing session", "/api/ai/scheduled", map[string]any{"message": "hi", "sendAt": future}, http.StatusBadRequest},
		{
			"unknown session", "/api/ai/scheduled?session_id=no-such-session",
			map[string]any{"message": "hi", "sendAt": future},
			http.StatusNotFound,
		},
		{
			"missing sendAt", "/api/ai/scheduled?session_id=" + sessionID,
			map[string]any{"message": "hi"},
			http.StatusBadRequest,
		},
		{
			"invalid sendAt", "/api/ai/scheduled?session_id=" + sessionID,
			map[string]any{"message": "hi", "sendAt": "not-a-time"},
			http.StatusBadRequest,
		},
		{
			"empty message", "/api/ai/scheduled?session_id=" + sessionID,
			map[string]any{"sendAt": future},
			http.StatusBadRequest,
		},
		{
			"in the past", "/api/ai/scheduled?session_id=" + sessionID,
			map[string]any{"message": "hi", "sendAt": time.Now().Add(-time.Hour).Format(time.RFC3339)},
			http.StatusBadRequest,
		},
		{
			"too far ahead", "/api/ai/scheduled?session_id=" + sessionID,
			map[string]any{"message": "hi", "sendAt": time.Now().AddDate(10, 0, 0).Format(time.RFC3339)},
			http.StatusBadRequest,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, c.target, c.body)
			req = withProjectCookie(req, env.ProjectDir)
			w := callHandler(ScheduledMessageHandler, req)
			assertStatus(t, w, c.status)
		})
	}
}

// TestScheduledCreate_RejectsMalformedJSON 确认坏请求体是 400。
func TestScheduledCreate_RejectsMalformedJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sessionID, nil)
	req.Body = http.NoBody
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestScheduledList_RequiresSession 确认列表必须点名会话。
func TestScheduledList_RequiresSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/scheduled", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusBadRequest)

	req = newRequest(t, http.MethodGet, "/api/ai/scheduled?session_id=no-such-session", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusNotFound)
}

// TestScheduledUpdate_Validation 覆盖编辑口的拒绝路径。
func TestScheduledUpdate_Validation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)

	cases := []struct {
		name   string
		target string
		body   any
		status int
	}{
		{"missing session", "/api/ai/scheduled?id=1", map[string]any{"message": "x"}, http.StatusBadRequest},
		{"missing id", "/api/ai/scheduled?session_id=" + sessionID, map[string]any{"message": "x"}, http.StatusBadRequest},
		{
			"non-numeric id", "/api/ai/scheduled?session_id=" + sessionID + "&id=abc",
			map[string]any{"message": "x"},
			http.StatusBadRequest,
		},
		{"no fields", "/api/ai/scheduled?session_id=" + sessionID + "&id=1", map[string]any{}, http.StatusBadRequest},
		{
			"unknown id", "/api/ai/scheduled?session_id=" + sessionID + "&id=999999",
			map[string]any{"message": "x"},
			http.StatusConflict,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := newRequest(t, http.MethodPatch, c.target, c.body)
			req = withProjectCookie(req, env.ProjectDir)
			w := callHandler(ScheduledMessageHandler, req)
			assertStatus(t, w, c.status)
		})
	}
}

// TestScheduledUpdate_RejectsMalformedJSON 确认坏请求体是 400。
func TestScheduledUpdate_RejectsMalformedJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPatch, "/api/ai/scheduled?session_id="+sessionID+"&id=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestScheduledCancel_UnknownIsConflict 确认取消一条不存在的条目是 409
// （不是 404：用户的目标"别发出去"已经成立，客户端只需刷新列表）。
func TestScheduledCancel_UnknownIsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)

	req := newRequest(t, http.MethodDelete, "/api/ai/scheduled?session_id="+sessionID+"&id=999999", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusConflict)

	req = newRequest(t, http.MethodDelete, "/api/ai/scheduled?id=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestScheduledUpdate_RejectsBadFiles 确认改内容时附件仍走同一套路径校验。
func TestScheduledUpdate_RejectsBadFiles(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPatch, "/api/ai/scheduled?session_id="+sessionID+"&id=1", map[string]any{
		"message":   "with a file",
		"filePaths": []string{"../../etc/passwd"},
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusForbidden)
}

// TestScheduledCreate_RejectsBadFiles 确认创建时附件越界被拒。
func TestScheduledCreate_RejectsBadFiles(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := scheduledSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sessionID, map[string]any{
		"message":   "with a file",
		"sendAt":    time.Now().Add(time.Hour).Format(time.RFC3339),
		"filePaths": []string{"../../etc/passwd"},
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)
	assertStatus(t, w, http.StatusForbidden)
}
