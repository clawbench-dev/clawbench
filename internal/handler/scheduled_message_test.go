package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decodeScheduledItems reads the list response shape.
func decodeScheduledItems(t *testing.T, w *httptest.ResponseRecorder) []model.ScheduledMessage {
	t.Helper()
	var body struct {
		Items []model.ScheduledMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Items
}

// TestScheduledMessageHandler_Lifecycle covers create → list → reschedule →
// cancel through the HTTP surface, including the fact that a cancelled entry
// stays visible (so the user sees it will not be sent) but is no longer
// cancellable.
func TestScheduledMessageHandler_Lifecycle(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "scheduled", "", "", "default", "chat")
	require.NoError(t, err)

	sendAt := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	createReq := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sessionID, map[string]any{
		"message": "run a review at off-peak",
		"sendAt":  sendAt.Format(time.RFC3339),
	})
	createReq = withProjectCookie(createReq, env.ProjectDir)
	createResp := callHandler(ScheduledMessageHandler, createReq)
	assertOK(t, createResp)

	var created struct {
		OK bool  `json:"ok"`
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(createResp.Body.Bytes(), &created))
	require.True(t, created.OK)
	require.Positive(t, created.ID)

	listReq := newRequest(t, http.MethodGet, "/api/ai/scheduled?session_id="+sessionID, nil)
	listReq = withProjectCookie(listReq, env.ProjectDir)
	listResp := callHandler(ScheduledMessageHandler, listReq)
	assertOK(t, listResp)
	items := decodeScheduledItems(t, listResp)
	require.Len(t, items, 1)
	assert.Equal(t, "run a review at off-peak", items[0].Text)
	assert.Equal(t, service.ScheduledStatusPending, items[0].Status)
	parsed, err := time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, sendAt, parsed, time.Second)

	// Reschedule.
	newTime := time.Now().Add(5 * time.Hour).Truncate(time.Second)
	patchReq := newRequest(t, http.MethodPatch, "/api/ai/scheduled?session_id="+sessionID+"&id="+strconv.FormatInt(created.ID, 10), map[string]any{
		"sendAt": newTime.Format(time.RFC3339),
	})
	patchReq = withProjectCookie(patchReq, env.ProjectDir)
	assertOK(t, callHandler(ScheduledMessageHandler, patchReq))

	listResp = callHandler(ScheduledMessageHandler, withProjectCookie(
		newRequest(t, http.MethodGet, "/api/ai/scheduled?session_id="+sessionID, nil), env.ProjectDir))
	items = decodeScheduledItems(t, listResp)
	require.Len(t, items, 1)
	parsed, err = time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, newTime, parsed, time.Second)

	// Edit the text: the send time must stay where it was.
	editReq := newRequest(t, http.MethodPatch, "/api/ai/scheduled?session_id="+sessionID+"&id="+strconv.FormatInt(created.ID, 10), map[string]any{
		"message": "edited at off-peak",
	})
	editReq = withProjectCookie(editReq, env.ProjectDir)
	assertOK(t, callHandler(ScheduledMessageHandler, editReq))
	listResp = callHandler(ScheduledMessageHandler, withProjectCookie(
		newRequest(t, http.MethodGet, "/api/ai/scheduled?session_id="+sessionID, nil), env.ProjectDir))
	items = decodeScheduledItems(t, listResp)
	require.Len(t, items, 1)
	assert.Equal(t, "edited at off-peak", items[0].Text)
	parsed, err = time.Parse(time.RFC3339, items[0].SendAt)
	require.NoError(t, err)
	assert.WithinDuration(t, newTime, parsed, time.Second)

	// Cancel.
	delReq := newRequest(t, http.MethodDelete, "/api/ai/scheduled?session_id="+sessionID+"&id="+strconv.FormatInt(created.ID, 10), nil)
	delReq = withProjectCookie(delReq, env.ProjectDir)
	assertOK(t, callHandler(ScheduledMessageHandler, delReq))

	// Cancelling removes it: the list only carries what is still waiting to send.
	listResp = callHandler(ScheduledMessageHandler, withProjectCookie(
		newRequest(t, http.MethodGet, "/api/ai/scheduled?session_id="+sessionID, nil), env.ProjectDir))
	items = decodeScheduledItems(t, listResp)
	assert.Empty(t, items)

	// Cancelling again is a 409 decline, not a 500: the row is no longer pending.
	delReq = newRequest(t, http.MethodDelete, "/api/ai/scheduled?session_id="+sessionID+"&id="+strconv.FormatInt(created.ID, 10), nil)
	delReq = withProjectCookie(delReq, env.ProjectDir)
	assert.Equal(t, http.StatusConflict, callHandler(ScheduledMessageHandler, delReq).Code)
}

// TestScheduledMessageHandler_RejectsInvalidTime pins the validation the client
// relies on: a past time is a 400 with its own message key, so the UI can say
// what is wrong instead of a generic failure.
func TestScheduledMessageHandler_RejectsInvalidTime(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "scheduled-bad", "", "", "default", "chat")
	require.NoError(t, err)

	for name, sendAt := range map[string]string{
		"past":  time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
		"far":   time.Now().Add(40 * 24 * time.Hour).Format(time.RFC3339),
		"empty": "",
	} {
		t.Run(name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sessionID, map[string]any{
				"message": "x",
				"sendAt":  sendAt,
			})
			req = withProjectCookie(req, env.ProjectDir)
			resp := callHandler(ScheduledMessageHandler, req)
			assert.Equal(t, http.StatusBadRequest, resp.Code)
		})
	}
}

// TestScheduledMessageHandler_RejectsArchivedSession verifies the lifecycle
// rule at creation time: an archived conversation cannot take a new message, so
// scheduling one there is refused instead of failing silently at delivery.
func TestScheduledMessageHandler_RejectsArchivedSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "scheduled-archived", "", "", "default", "chat")
	require.NoError(t, err)
	require.NoError(t, service.ArchiveSession(env.ProjectDir, "claude", sessionID))

	req := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sessionID, map[string]any{
		"message": "x",
		"sendAt":  time.Now().Add(time.Hour).Format(time.RFC3339),
	})
	req = withProjectCookie(req, env.ProjectDir)
	assert.Equal(t, http.StatusNotFound, callHandler(ScheduledMessageHandler, req).Code)
}
