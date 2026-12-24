package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createQueueSession creates a real session in the test DB and returns its ID.
func createQueueSession(t *testing.T, env *testEnv, sessionID string) {
	t.Helper()
	_, err := service.CreateSession(env.ProjectDir, "claude", "Queue Session", "", "", "default", "chat")
	if err != nil {
		// Fallback: insert directly if CreateSession signature changed
		_, err2 := store.UnsafeDBForTest().Exec(
			`INSERT OR IGNORE INTO chat_sessions (id, project_id, backend, title) VALUES (?, ?, 'claude', 'Queue Session')`,
			sessionID, store.ProjectIDForTest(t, env.ProjectDir),
		)
		assert.NoError(t, err2)
		return
	}
	// Use the requested session id directly.
	_, _ = store.UnsafeDBForTest().Exec(
		`INSERT OR IGNORE INTO chat_sessions (id, project_id, backend, title) VALUES (?, ?, 'claude', 'Queue Session')`,
		sessionID, store.ProjectIDForTest(t, env.ProjectDir),
	)
}

func TestQueueHandler_Enqueue_Success(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-1"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "hello world",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	assert.Equal(t, true, result["ok"])
	// Session not running → the handler starts a goroutine. Verify started flag.
	assert.Equal(t, true, result["started"])

	// Message persisted in DB (queued=1, will be drained by the goroutine).
	msgs, err := service.GetQueuedMessages(sessionID)
	assert.NoError(t, err)
	assert.LessOrEqual(t, len(msgs), 1)

	// Cancel to stop the started goroutine before teardown.
	service.CancelSession(sessionID)
}

func TestDelegateMemberQueueAndChatUseSameScheduler(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	lead, err := service.CreateSession(env.ProjectDir, "claude", "Lead", "claude", "", "default", store.SessionTypeChat)
	require.NoError(t, err)
	member, err := service.CreateSession(env.ProjectDir, "claude", "Writer", "claude", "", "default", store.SessionTypeDelegateMember)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET group_id=? WHERE id=?", lead, member)
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO delegate_sessions(session_id,group_id,group_name,snapshot_json) VALUES(?,'g','g','{}')", lead)
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO delegate_members(session_id,lead_session_id,member_id) VALUES(?,?,'writer')", member, lead)
	require.NoError(t, err)

	oldWake, oldPause := service.WakeDelegateQueue, service.QueuePaused
	t.Cleanup(func() { service.WakeDelegateQueue, service.QueuePaused = oldWake, oldPause })
	wakes := 0
	service.WakeDelegateQueue = func() { wakes++ }
	service.QueuePaused = func(id string) bool { return id == member }
	path := "/api/ai/queue?session_id=" + member
	send := func(agent string) *httptest.ResponseRecorder {
		req := newRequest(t, http.MethodPost, path, map[string]string{"message": "review", "agentId": agent})
		return callHandler(QueueHandler, withProjectCookie(req, env.ProjectDir))
	}
	require.Equal(t, http.StatusConflict, send("").Code)
	service.QueuePaused = nil
	const other = "queue-other-delegate"
	model.Agents[other] = &model.Agent{ID: other, Backend: "claude"}
	t.Cleanup(func() { delete(model.Agents, other) })
	require.Equal(t, http.StatusForbidden, send(other).Code)
	require.Zero(t, wakes)
	require.Zero(t, service.GetQueuedCount(member))
	require.JSONEq(t, `{"ok":true,"started":false}`, send("").Body.String())

	// A reply from the cross-project popover still belongs to the member's project.
	target := "/api/ai/chat?session_id=" + member + "&project_path=" + url.QueryEscape(env.ProjectDir)
	req := newRequest(t, http.MethodPost, target, map[string]string{"message": "follow up"})
	w := callHandler(AIChat, withProjectCookie(req, t.TempDir()))
	require.JSONEq(t, `{"running":true,"queued":true}`, w.Body.String())
	require.Equal(t, 2, wakes)
	require.Equal(t, 2, service.GetQueuedCount(member))
	require.Zero(t, service.GetQueuedCount(lead))
	require.False(t, service.IsSessionRunning(member))
}

func TestQueueHandler_Enqueue_FilePathsMissing(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-file-missing"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message":   "with file",
		"filePaths": []string{"does-not-exist.txt"},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusNotFound)
}

func TestQueueHandler_Enqueue_FilesEntryMissing(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-files-missing"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "with structured file",
		"files": []map[string]any{
			{"path": "no-such-file.txt"},
		},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusNotFound)
}

func TestQueueHandler_Get_DBError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-get-db-error"
	createQueueSession(t, env, sessionID)

	db := store.UnsafeDBForTest()
	require.NoError(t, db.Close())

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusInternalServerError)
}

func TestQueueHandler_Delete_QueueID_DBError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-delete-db-error"
	createQueueSession(t, env, sessionID)

	db := store.UnsafeDBForTest()
	require.NoError(t, db.Close())

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID+"&queueId=q-1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusInternalServerError)
}

func TestQueueHandler_Delete_ClearAll_DBError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-clear-db-error"
	createQueueSession(t, env, sessionID)

	db := store.UnsafeDBForTest()
	require.NoError(t, db.Close())

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusInternalServerError)
}

func TestQueueHandler_Enqueue_WithFilePaths(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-paths"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// Create real files under the project so path validation passes.
	mainGo := filepath.Join(env.ProjectDir, "main.go")
	utilGo := filepath.Join(env.ProjectDir, "util.go")
	require.NoError(t, os.WriteFile(mainGo, []byte("package main"), 0o644))
	require.NoError(t, os.WriteFile(utilGo, []byte("package util"), 0o644))

	body := map[string]any{
		"message":   "check this file",
		"filePaths": []string{"main.go", "util.go"},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)

	// The idle session starts a drain goroutine that claims the message, so the
	// queue may already be empty by the time we look. Claim the row ourselves
	// to inspect it deterministically; if the goroutine got it first, read the
	// materialized chat_history row instead.
	row, _, ok, err := service.ClaimNextAndMaterialize(sessionID)
	if ok {
		require.NoError(t, err)
		assert.Equal(t, "check this file", row.Content)
		require.Len(t, row.Files, 2, "both file paths must be attached")
	} else {
		messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
		require.NoError(t, err)
		msg := enqueuedUserMessage(t, messages)
		require.Len(t, msg.Files, 2, "both file paths must be attached")
		assert.Equal(t, "check this file", msg.Content)
	}

	service.CancelSession(sessionID)
}

func TestQueueHandler_Enqueue_WithFiles(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-files"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// Create real files under the project so path validation passes.
	aPng := filepath.Join(env.ProjectDir, "a.png")
	bJpg := filepath.Join(env.ProjectDir, "b.jpg")
	require.NoError(t, os.WriteFile(aPng, []byte("png"), 0o644))
	require.NoError(t, os.WriteFile(bJpg, []byte("jpg"), 0o644))

	body := map[string]any{
		"files": []map[string]any{{"path": "a.png", "isDir": false}, {"path": "b.jpg", "isDir": false}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	service.CancelSession(sessionID)
}

// enqueuedUserMessage returns the first user-role row from a session's history,
// failing the test if none was persisted.
//
// The enqueue handler asynchronously starts a real AI backend execution
// (LaunchSessionExecution → ExecuteStream). When the `claude` CLI is absent that
// turn fails and persists an extra assistant row (reason=backend_exit) at an
// arbitrary point relative to the test's history read. Asserting on the total
// history length therefore races; the enqueued user message is the only row
// these tests care about, so locate it by role instead.
func enqueuedUserMessage(t *testing.T, messages []model.ChatMessage) model.ChatMessage {
	t.Helper()
	for _, m := range messages {
		if m.Role == "user" {
			return m
		}
	}
	t.Fatalf("no user message persisted; history has %d message(s)", len(messages))
	return model.ChatMessage{}
}

// TestQueueHandler_Enqueue_DedupesAttachmentAcrossChannels pins the fix for
// "the same image appears twice in the user bubble, then three times after the
// next queued message".
//
// The frontend sends a fresh upload through BOTH channels — `filePaths` (legacy)
// and `files` (structured) — so validateQueueFiles' concatenation stored one
// duplicate per enqueue, and the duplicates accumulated as the queue advanced.
// The direct-send path already cross-deduped; this endpoint did not.
func TestQueueHandler_Enqueue_DedupesAttachmentAcrossChannels(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-dedupe"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// A real upload under .clawbench/uploads, as the picker produces it.
	uploads := filepath.Join(env.ProjectDir, ".clawbench", "uploads")
	require.NoError(t, os.MkdirAll(uploads, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(uploads, "shot.png"), []byte("png"), 0o644))

	// The exact payload enqueueMessage sends: same attachment in both channels.
	body := map[string]any{
		"message":   "看看这个",
		"filePaths": []string{".clawbench/uploads/shot.png"},
		"files": []map[string]any{
			{"path": ".clawbench/uploads/shot.png", "isDir": false},
		},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	msg := enqueuedUserMessage(t, messages)
	require.Len(t, msg.Files, 1, "the same attachment must be stored once, not once per channel: %+v", msg.Files)

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_KeepsDistinctLineRanges: dedupe must key on the
// entry identity (path + line range), not the path alone. Two ranges of one
// file are two genuinely different attachments.
func TestQueueHandler_Enqueue_KeepsDistinctLineRanges(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-ranges"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "main.go"), []byte("package main"), 0o644))

	body := map[string]any{
		"message": "compare these two regions",
		"files": []map[string]any{
			{"path": "main.go", "isDir": false, "startLine": 1, "endLine": 5},
			{"path": "main.go", "isDir": false, "startLine": 20, "endLine": 30},
		},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	msg := enqueuedUserMessage(t, messages)
	require.Len(t, msg.Files, 2, "distinct line ranges must both survive dedupe: %+v", msg.Files)

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_URLAttachment verifies a URL attachment survives the
// queue endpoint.
//
// Regression: validateQueueFiles had no URL branch, so a kind=url entry was run
// through path resolution and rejected with 404 "File not found:
// acme/widgets#7" — silently dropping the attachment whenever a send went
// through the queue (i.e. whenever the session was already running).
func TestQueueHandler_Enqueue_URLAttachment(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-url"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "look at this",
		"files": []map[string]any{{
			"path": "acme/widgets#7", "kind": "url", "url": "https://github.com/acme/widgets/issues/7",
		}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	// The label and the address must both survive, and the entry must still be
	// marked as a URL (not turned into a resolved filesystem path).
	//
	// Assert on the persisted row rather than the live queue: the handler starts
	// a drain goroutine that may consume the queue entry concurrently. Locate
	// the enqueued user row by role — a failed backend turn may append an
	// assistant row concurrently, so the total length is not deterministic.
	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	msg := enqueuedUserMessage(t, messages)
	assert.Equal(t, "look at this", msg.Content)
	require.Len(t, msg.Files, 1, "the URL entry must survive validation")
	got := msg.Files[0]
	assert.Equal(t, "url", got.Kind)
	assert.Equal(t, "https://github.com/acme/widgets/issues/7", got.URL)
	assert.Equal(t, "acme/widgets#7", got.Path, "the chip label must be preserved")

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_QuoteAttachment verifies a quote attachment survives
// the queue endpoint without touching the filesystem.
//
// A quote's Path is only a label (and is empty for a quote taken from a chat
// message), so running it through path resolution would 404 the enqueue and
// silently drop the quote — exactly the regression the URL branch guards
// against.
func TestQueueHandler_Enqueue_QuoteAttachment(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-quote"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "解释一下",
		"files": []map[string]any{{
			"path": "src/a.go", "kind": "quote", "id": "quote-1",
			"text": "x := 1", "note": "为什么这样写？", "language": "go",
			"startLine": 3, "endLine": 3,
			// The queue endpoint is the other inbound decoder for file entries;
			// it runs the same validatedQuoteEntry, so a locator dropped there
			// makes a queued meeting quote unjumpable the moment it drains.
			"locators": map[string]string{"meeting": "tok-9", "dir": ".clawbench/notes/x"},
		}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	// Assert on the persisted row rather than the live queue: the handler starts
	// a drain goroutine that may consume the queue entry concurrently. Locate
	// the enqueued user row by role — a failed backend turn may append an
	// assistant row concurrently, so the total length is not deterministic.
	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	msg := enqueuedUserMessage(t, messages)
	assert.Equal(t, "解释一下", msg.Content)
	require.Len(t, msg.Files, 1, "the quote entry must survive validation")
	got := msg.Files[0]
	assert.Equal(t, "quote", got.Kind)
	assert.Equal(t, "quote-1", got.ID)
	assert.Equal(t, "x := 1", got.Text)
	assert.Equal(t, "为什么这样写？", got.Note)
	assert.Equal(t, "go", got.Language)
	assert.Equal(t, "src/a.go", got.Path, "the label must be preserved verbatim, not resolved")
	assert.Equal(t, 3, got.StartLine)
	assert.Equal(t, map[string]string{"meeting": "tok-9", "dir": ".clawbench/notes/x"}, got.Locators,
		"the locator bag must survive the queue path too")

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_QuoteAttachment_EmptyPath verifies a chat-message
// quote (no path at all) is accepted. Path resolution on "" would fail.
func TestQueueHandler_Enqueue_QuoteAttachment_EmptyPath(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-quote-empty"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"files": []map[string]any{{
			"kind": "quote", "id": "quote-2", "text": "quoted chat text",
		}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(QueueHandler, req)
	assertOK(t, w) // a quote with no path is valid

	// Locate the enqueued user row by role: the async backend turn may append an
	// assistant row concurrently, so the total history length is not deterministic.
	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	msg := enqueuedUserMessage(t, messages)
	require.Len(t, msg.Files, 1)
	assert.Equal(t, "quoted chat text", msg.Files[0].Text)

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_URLAttachment_RejectsUnsafeScheme verifies the queue
// endpoint applies the same scheme restriction as the chat endpoint.
func TestQueueHandler_Enqueue_URLAttachment_RejectsUnsafeScheme(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	for _, raw := range []string{"javascript:alert(1)", "data:text/html,x", "file:///etc/passwd", "not a url"} {
		t.Run(raw, func(t *testing.T) {
			sessionID := "q-enqueue-url-unsafe"
			createQueueSession(t, env, sessionID)
			defer service.ClearQueuedMessages(sessionID)

			body := map[string]any{
				"message": "x",
				"files":   []map[string]any{{"path": "label", "kind": "url", "url": raw}},
			}
			req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
			req = withProjectCookie(req, env.ProjectDir)

			w := callHandler(QueueHandler, req)
			assert.Equal(t, http.StatusBadRequest, w.Code,
				"a non-http(s) URL must be rejected, got %s", w.Body.String())

			messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
			require.NoError(t, err)
			assert.Empty(t, messages, "a rejected request must not persist a message")
		})
	}
}

func TestQueueHandler_Enqueue_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"message": "test"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

func TestQueueHandler_Enqueue_SessionNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// No session created — handler must 404.
	body := map[string]any{"message": "test"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id=no-such-session", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusNotFound)
}

func TestQueueHandler_Enqueue_InvalidJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-badjson"
	createQueueSession(t, env, sessionID)
	req := httptest.NewRequest(http.MethodPost, "/api/ai/queue?session_id="+sessionID, http.NoBody)
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

func TestQueueHandler_Enqueue_EmptyMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-empty"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

func TestQueueHandler_Get_Success(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-get-1"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// Persist a queued message directly (no goroutine start).
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "hello", nil, "q-1", "")
	assert.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	queue, _ := result["queue"].([]any)
	assert.Len(t, queue, 1)
}

func TestQueueHandler_Get_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/queue", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

func TestQueueHandler_Get_EmptyQueue(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-get-empty"
	createQueueSession(t, env, sessionID)

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	queue, _ := result["queue"].([]any)
	assert.Len(t, queue, 0)
}

func TestQueueHandler_Delete_ByQueueID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-delete-qid"
	createQueueSession(t, env, sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "msg", nil, "q-1", "")
	assert.NoError(t, err)
	_, err = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "msg2", nil, "q-2", "")
	assert.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID+"&queueId=q-1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)

	// q-1 cancelled — its row is truly deleted (not merely un-queued), so it
	// can never resurface as a formal message. q-2 still queued.
	assert.Equal(t, 1, service.GetQueuedCount(sessionID))
	var q1Rows int
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM queued_messages WHERE session_id = ? AND queue_id = ?",
		sessionID, "q-1",
	).Scan(&q1Rows)
	require.NoError(t, err)
	assert.Zero(t, q1Rows, "canceled queued message must be deleted from the queue table")
	// The cancel must not have materialized anything into chat_history.
	var historyRows int
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID,
	).Scan(&historyRows)
	require.NoError(t, err)
	assert.Zero(t, historyRows, "a canceled queued message must never reach chat_history")
}

func TestQueueHandler_Delete_ClearAll(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-delete-all"
	createQueueSession(t, env, sessionID)

	_, _ = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "msg", nil, "q-1", "")
	_, _ = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "msg2", nil, "q-2", "")

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	assert.Equal(t, 0, service.GetQueuedCount(sessionID))
	// Clear-all deletes the queued rows outright — they must not remain as
	// formal messages in the session history.
	var remaining int
	err := store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID,
	).Scan(&remaining)
	require.NoError(t, err)
	assert.Zero(t, remaining, "cleared queued messages must never reach chat_history")
}

func TestQueueHandler_Delete_InvalidIndex(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-delete-index"
	createQueueSession(t, env, sessionID)

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID+"&index=0", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	// Legacy index-based delete is no longer supported.
	assertStatus(t, w, http.StatusBadRequest)
}

func TestQueueHandler_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPut, "/api/ai/queue?session_id=x", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusMethodNotAllowed)
}

func TestQueueHandler_Enqueue_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Session in another project.
	otherProject := t.TempDir()
	_ = otherProject
	sessionID := "q-cross-project"
	// Register the foreign project first, then point the session at it: the
	// subquery returns NULL for an unknown path and the NOT NULL constraint
	// would reject the row.
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO projects (path) VALUES ('/other/project') ON CONFLICT(path) DO NOTHING`,
	)
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, (SELECT id FROM projects WHERE path = '/other/project'), 'claude', 'Other')`,
		sessionID,
	)
	assert.NoError(t, err)

	body := map[string]any{"message": "test"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

func TestQueueHandler_Get_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-cross-project-get"
	// Register the foreign project first, then point the session at it: the
	// subquery returns NULL for an unknown path and the NOT NULL constraint
	// would reject the row.
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO projects (path) VALUES ('/other/project') ON CONFLICT(path) DO NOTHING`,
	)
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, (SELECT id FROM projects WHERE path = '/other/project'), 'claude', 'Other')`,
		sessionID,
	)
	assert.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

func TestQueueHandler_Delete_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-cross-project-del"
	// Register the foreign project first, then point the session at it: the
	// subquery returns NULL for an unknown path and the NOT NULL constraint
	// would reject the row.
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO projects (path) VALUES ('/other/project') ON CONFLICT(path) DO NOTHING`,
	)
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, (SELECT id FROM projects WHERE path = '/other/project'), 'claude', 'Other')`,
		sessionID,
	)
	assert.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID+"&queueId=q-1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

func TestQueueHandler_Enqueue_MissingProjectCookie(t *testing.T) {
	sessionID := "q-no-cookie"

	body := map[string]any{"message": "test"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

// TestQueueHandler_Enqueue_InvalidAgentID verifies that POST /api/ai/queue
// rejects an unknown agentId with 400 instead of silently falling back to the
// CLI backend with the wrong agent/config (ISS-246).
func TestQueueHandler_Enqueue_InvalidAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-bad-agent"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "hello",
		"agentId": "nonexistent-agent",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
	// The message must not be persisted (nothing enqueued).
	assert.Zero(t, service.GetQueuedCount(sessionID))
}

// TestQueueHandler_Enqueue_ValidAgentID verifies that POST /api/ai/queue
// accepts a registered agentId and runs the normal enqueue flow (ISS-246).
func TestQueueHandler_Enqueue_ValidAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Register an agent so resolveAgentConfig succeeds, mirroring
	// TestServeForkSession_WithAgentID.
	model.Agents["queue-test-agent"] = &model.Agent{ID: "queue-test-agent", Backend: "claude"}
	t.Cleanup(func() { delete(model.Agents, "queue-test-agent") })

	sessionID := "q-enqueue-good-agent"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{
		"message": "hello",
		"agentId": "queue-test-agent",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	assert.Equal(t, true, result["ok"])

	service.CancelSession(sessionID)
}

// TestQueueHandler_Enqueue_OmittedAgentID_InheritsSessionAgentID verifies that
// when POST /api/ai/queue omits agentId, the turn is launched with the SESSION's
// configured agentId — not an empty string and not the default agent.
//
// This is the behavior the fix exists for: an empty agentId reaches
// NewBackendForAgentWithTransport, skips the ACP branch, and fails outright for
// a pure-ACP backend. Asserting only `ok:true` would not catch that, because the
// failure happens asynchronously after the HTTP response. We therefore observe
// the resolved LaunchConfig directly.
func TestQueueHandler_Enqueue_OmittedAgentID_InheritsSessionAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	model.Agents["inherited-agent"] = &model.Agent{ID: "inherited-agent", Backend: "claude"}
	t.Cleanup(func() { delete(model.Agents, "inherited-agent") })

	// Capture what the enqueue path hands to the executor instead of starting a
	// real AI backend. EnqueueAndMaybeStart calls this synchronously when the
	// session is idle, so no goroutine/timing is involved.
	var launched []service.LaunchConfig
	restore := service.SetLaunchSessionExecutionForTest(func(cfg service.LaunchConfig) {
		launched = append(launched, cfg)
	})
	t.Cleanup(func() { service.SetLaunchSessionExecutionForTest(restore) })

	sessionID := "q-enqueue-inherit-agent"
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT OR IGNORE INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, ?, 'claude', 'Queue Session', 'inherited-agent')`,
		sessionID, store.ProjectIDForTest(t, env.ProjectDir),
	)
	assert.NoError(t, err)
	defer service.ClearQueuedMessages(sessionID)
	defer service.FinishSessionRun(sessionID)

	body := map[string]any{
		"message": "hello without agent id",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	assert.Equal(t, true, result["ok"])

	require.Len(t, launched, 1, "idle session must launch exactly one execution")
	assert.Equal(t, "inherited-agent", launched[0].AgentID,
		"an omitted agentId must inherit the session's agent, not fall back to empty/default")
}

// TestQueueHandler_Enqueue_ExplicitAgentID_NotOverridden pins the other half of
// the resolution order: an explicit agentId in the request always wins over the
// session's stored agent.
func TestQueueHandler_Enqueue_ExplicitAgentID_NotOverridden(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	model.Agents["session-agent"] = &model.Agent{ID: "session-agent", Backend: "claude"}
	model.Agents["request-agent"] = &model.Agent{ID: "request-agent", Backend: "claude"}
	t.Cleanup(func() {
		delete(model.Agents, "session-agent")
		delete(model.Agents, "request-agent")
	})

	var launched []service.LaunchConfig
	restore := service.SetLaunchSessionExecutionForTest(func(cfg service.LaunchConfig) {
		launched = append(launched, cfg)
	})
	t.Cleanup(func() { service.SetLaunchSessionExecutionForTest(restore) })

	sessionID := "q-enqueue-explicit-agent"
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT OR IGNORE INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, ?, 'claude', 'Queue Session', 'session-agent')`,
		sessionID, store.ProjectIDForTest(t, env.ProjectDir),
	)
	assert.NoError(t, err)
	defer service.ClearQueuedMessages(sessionID)
	defer service.FinishSessionRun(sessionID)

	body := map[string]any{
		"message": "hello with explicit agent",
		"agentId": "request-agent",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)

	require.Len(t, launched, 1)
	assert.Equal(t, "request-agent", launched[0].AgentID,
		"an explicit request agentId must win over the session's stored agent")
}

func TestQueueHandler_Get_MissingProjectCookie(t *testing.T) {
	sessionID := "q-no-cookie-get"

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

func TestQueueHandler_Delete_MissingProjectCookie(t *testing.T) {
	sessionID := "q-no-cookie-del"

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID, nil)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

// TestQueueHandler_Enqueue_RejectsPathTraversal verifies the unified
// POST /api/ai/queue endpoint validates attached file paths (path traversal
// outside the project must be rejected with 403), matching the legacy
// POST /api/ai/chat path (R3).
func TestQueueHandler_Enqueue_RejectsPathTraversal(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-traversal"
	createQueueSession(t, env, sessionID)

	body := map[string]any{
		"message":   "read this",
		"filePaths": []string{"../../../etc/passwd"},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

// TestQueueHandler_Enqueue_EmitsQueueAdded verifies the unified POST
// /api/ai/queue endpoint, when a turn is already running, broadcasts a
// queue_added event carrying the queue entry's identity (queueId), text, files
// and the sender's clientId — so other devices render it in the queue panel.
//
// A still-queued message has no chat_history row, so it must NOT be announced
// as a user_message: that would make clients render a bubble with no DB row
// behind it (a duplicate once the real drain materializes it).
func TestQueueHandler_Enqueue_EmitsQueueAdded(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-emit"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// Set up a WS manager with a real connection so EmitToSession buffers the
	// event (conn != nil path in broadcastToSubscription).
	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	conn := newTestWSConn(t)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(conn, &writeMu, "test-queue-client", "")
	mgr.StreamHub().Subscribe("test-queue-client", sessionID)
	require.NotNil(t, sub)

	// Mark the session running so the message is queued rather than started.
	service.TrySetSessionRunning(sessionID)
	defer service.SetSessionRunning(sessionID, false)

	body := map[string]any{
		"message":  "queue emit me",
		"clientId": "sender-device-1",
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	// The handler must have broadcast queue_added with the entry's queueId.
	var found *ws.ServerMessage
	assert.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "chat_stream" {
				continue
			}
			data, ok := ev.Data.(ws.ChatStreamData)
			if !ok || data.EventType != "queue_added" {
				continue
			}
			found = &ev
			return true
		}
		return false
	}, 2*time.Second, 20*time.Millisecond)

	require.NotNil(t, found, "expected a queue_added chat_stream event in the subscriber buffer")
	data := found.Data.(ws.ChatStreamData)
	payload, ok := data.Payload.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "sender-device-1", payload["senderClientId"])
	assert.Equal(t, "queue emit me", payload["text"])
	// The request sent no queueId, so the backend minted one. It must be
	// present — it is the entry's only identity (cancel/inject address it).
	assert.NotEmpty(t, payload["queueId"], "queue_added must carry the entry's queueId")
	_, hasMsgID := payload["messageId"]
	assert.False(t, hasMsgID, "queue_added must not carry a messageId — no chat_history row exists yet")

	// The message must NOT be announced as a real user message: it has no
	// chat_history row, so a bubble would be a duplicate with no DB backing.
	for _, ev := range sub.GetBufferedEvents() {
		if ev.Event != "chat_stream" {
			continue
		}
		if d, ok := ev.Data.(ws.ChatStreamData); ok {
			assert.NotEqual(t, "user_message", d.EventType,
				"a queued message must not be announced as a real user message")
		}
	}

	// It is genuinely queued, not persisted.
	messages, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	assert.Empty(t, messages, "a queued message must not be a chat_history row")
	assert.Equal(t, 1, service.GetQueuedCount(sessionID))
}

// ── QueueInjectHandler ──────────────────────────────────────────────────────

// TestQueueInjectHandler_MethodNotAllowed pins the method guard.
func TestQueueInjectHandler_MethodNotAllowed(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/api/ai/queue/inject?session_id=s&queueId=q", nil)
	w := callHandler(QueueInjectHandler, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestQueueInjectHandler_RequiresQueueID verifies the queueId is mandatory: it
// is the identity of the bubble being acted on.
func TestQueueInjectHandler_RequiresQueueID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?session_id=s1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInjectHandler, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, "QueueIdRequired", body["msgKey"])
}

// TestQueueInjectHandler_DeclinedIsConflictNotError verifies the benign path:
// the backend cannot inject (no live ACP conn), the message stays queued, and
// the response is a 409 decline — NOT a 500 and NOT a claim of success.
func TestQueueInjectHandler_DeclinedIsConflictNotError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-inject-decline"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-inj-1", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?session_id="+sessionID+"&queueId=q-inj-1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInjectHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, false, body["inserted"])
	assert.Equal(t, true, body["queued"], "a decline must report the message is still queued")

	// The message must still be deliverable.
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
}

// TestQueueInjectHandler_StaleQueueIDIsConflict verifies a queueId that is no
// longer queued (its turn already ran, or it was cancelled) is reported as a
// decline rather than injecting an unrelated row.
func TestQueueInjectHandler_StaleQueueIDIsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-inject-stale"
	createQueueSession(t, env, sessionID)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?session_id="+sessionID+"&queueId=does-not-exist", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInjectHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// ── QueueInterruptHandler ───────────────────────────────────────────────────

// TestQueueInterruptHandler_MethodNotAllowed pins the method guard.
func TestQueueInterruptHandler_MethodNotAllowed(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/api/ai/queue/interrupt?session_id=s&queueId=q", nil)
	w := callHandler(QueueInterruptHandler, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestQueueInterruptHandler_RequiresQueueID verifies queueId is mandatory — it
// is the freshness check that stops a stale click from killing an unrelated
// turn.
func TestQueueInterruptHandler_RequiresQueueID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id=s1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, "QueueIdRequired", body["msgKey"])
}

// TestQueueInterruptHandler_NotQueuedRefuses verifies the guard: interrupting
// with a message that is not queued would stop the current reply and have
// nothing to run, so it must be refused (409, reason=not_queued) and the turn
// must be left alone.
func TestQueueInterruptHandler_NotQueuedRefuses(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-not-queued"
	createQueueSession(t, env, sessionID)

	// A turn IS running, so the only thing stopping the interrupt is the
	// freshness check — that is what this test isolates.
	service.SetSessionRunning(sessionID, true, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false, true) })

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id="+sessionID+"&queueId=stale", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, false, body["interrupted"])
	assert.Equal(t, "not_queued", body["reason"])
	assert.True(t, service.IsSessionRunning(sessionID),
		"a refused interrupt must not stop the session")
}

// TestQueueInterruptHandler_NoTurnIsIdle verifies that a queued message with no
// running turn reports idle (200) rather than an error: the drain loop will run
// the queue on its own, so nothing is wrong.
func TestQueueInterruptHandler_NoTurnIsIdle(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-idle"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-int-idle", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id="+sessionID+"&queueId=q-int-idle", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, false, body["interrupted"])
	assert.Equal(t, "idle", body["reason"])

	// The message must survive — an interrupt never drops the queue.
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
}

// TestQueueInterruptHandler_StopsRegisteredTurn verifies the happy path: with a
// queued message and a registered turn, the turn is cancelled and the queue is
// left intact for the drain loop.
func TestQueueInterruptHandler_StopsRegisteredTurn(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-happy"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-int-happy", "")
	require.NoError(t, err)

	// Register a live runner, then a turn on it so CurrentTurnID finds one.
	// (A turn belongs to an execution; registering one without a runner is not a
	// state production can reach.)
	_, claimed := service.TryClaimSessionRun(sessionID)
	require.True(t, claimed)
	t.Cleanup(func() { service.FinishSessionRun(sessionID) })

	turnCtx, turnCancel := context.WithCancel(context.Background())
	t.Cleanup(turnCancel)
	turnID := service.RegisterSessionTurnCancel(sessionID, turnCancel)
	t.Cleanup(func() { service.UnregisterSessionTurnCancel(sessionID) })

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id="+sessionID+"&queueId=q-int-happy", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, true, body["interrupted"])

	// The turn was stopped...
	select {
	case <-turnCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("the registered turn must be cancelled")
	}
	// ...but the queue survived, which is what separates interrupt from cancel.
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1, "interrupt must keep the queue")
	assert.NotZero(t, turnID)
}

// TestQueueInterruptHandler_StaleTurnIDDoesNotKillReplacement is the handler-level
// guard for the check-then-act race: the turn read at check time is replaced
// before the interrupt lands, so nothing must be interrupted.
func TestQueueInterruptHandler_StaleTurnIDDoesNotKillReplacement(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-race"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-int-race", "")
	require.NoError(t, err)

	// Register a live runner for the turns below (a turn belongs to an execution).
	_, claimed := service.TryClaimSessionRun(sessionID)
	require.True(t, claimed)
	t.Cleanup(func() { service.FinishSessionRun(sessionID) })

	// T1 is registered, then replaced by T2 before the handler's interrupt runs.
	_, t1Cancel := context.WithCancel(context.Background())
	t.Cleanup(t1Cancel)
	t1 := service.RegisterSessionTurnCancel(sessionID, t1Cancel)

	t2Ctx, t2Cancel := context.WithCancel(context.Background())
	t.Cleanup(t2Cancel)
	service.RegisterSessionTurnCancel(sessionID, t2Cancel) // replaces T1
	t.Cleanup(func() { service.UnregisterSessionTurnCancel(sessionID) })

	// A stale id must be refused at the service level.
	if service.InterruptSessionTurnIfCurrent(sessionID, t1) {
		t.Fatal("a stale turn id must not interrupt the replacement turn")
	}
	select {
	case <-t2Ctx.Done():
		t.Fatal("the replacement turn must be left running")
	default:
	}
}

// ── QueueMergeHandler ───────────────────────────────────────────────────────

// TestQueueMergeHandler_MethodNotAllowed pins the method guard.
func TestQueueMergeHandler_MethodNotAllowed(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/api/ai/queue/merge?session_id=s", nil)
	w := callHandler(QueueMergeHandler, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestQueueMergeHandler_RequiresSessionID verifies the session is mandatory.
func TestQueueMergeHandler_RequiresSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueMergeHandler, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, "SessionIdRequired", body["msgKey"])
}

// TestQueueMergeHandler_MergesAndBroadcasts verifies the happy path: the merged
// entry is returned, the old queue ids are announced as cancelled, and the
// merged entry is announced as added so other devices converge.
func TestQueueMergeHandler_MergesAndBroadcasts(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-merge-happy"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "alpha", nil, "q-a", "")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "beta", nil, "q-b", "")
	require.NoError(t, err)

	// Set up a WS manager with a real connection so EmitToSession buffers the
	// events (the same pattern the enqueue test uses).
	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	conn := newTestWSConn(t)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(conn, &writeMu, "test-queue-merge", "")
	mgr.StreamHub().Subscribe("test-queue-merge", sessionID)
	require.NotNil(t, sub)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueMergeHandler, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, true, body["merged"])
	assert.Equal(t, "alpha\n\nbeta", body["text"])
	mergedQueueID, _ := body["queueId"].(string)
	require.NotEmpty(t, mergedQueueID)

	// The queue now holds exactly the merged entry.
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Equal(t, "alpha\n\nbeta", queued[0].Text)
	assert.Equal(t, mergedQueueID, queued[0].QueueID)

	// Both events must be broadcast: queue_cancel for the old ids, then
	// queue_added for the merged one.
	var cancelIDs []string
	var addedQueueID string
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "chat_stream" {
				continue
			}
			data, ok := ev.Data.(ws.ChatStreamData)
			if !ok {
				continue
			}
			payload, _ := data.Payload.(map[string]any)
			switch data.EventType {
			case "queue_cancel":
				if ids, ok := payload["queueIds"].([]string); ok {
					cancelIDs = ids
				}
			case "queue_added":
				if qid, ok := payload["queueId"].(string); ok {
					addedQueueID = qid
				}
			}
		}
		return len(cancelIDs) > 0 && addedQueueID != ""
	}, 2*time.Second, 20*time.Millisecond, "expected queue_cancel + queue_added")

	assert.ElementsMatch(t, []string{"q-a", "q-b"}, cancelIDs)
	assert.Equal(t, mergedQueueID, addedQueueID)
}

// TestQueueMergeHandler_NotEnoughIsConflict verifies a queue with fewer than two
// entries is a benign 409 decline (the UI only offers merge at 2+), not a 500.
func TestQueueMergeHandler_NotEnoughIsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-merge-not-enough"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "only", nil, "q-only", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueMergeHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	assert.Equal(t, false, body["merged"])
	assert.Equal(t, "not_enough", body["reason"])

	// The single message must be untouched.
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Equal(t, "only", queued[0].Text)
}

// TestQueueMergeHandler_MissingProjectCookie verifies the project scope is
// mandatory: without it the handler must not touch another project's queue.
func TestQueueMergeHandler_MissingProjectCookie(t *testing.T) {
	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge?session_id=s", nil)
	w := callHandler(QueueMergeHandler, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestQueueMergeHandler_CrossProject_403 verifies a session owned by another
// project cannot be merged from this one, even though the merge primitive
// itself is session-id based.
func TestQueueMergeHandler_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-merge-cross-project"
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO projects (path) VALUES ('/other/project') ON CONFLICT(path) DO NOTHING`,
	)
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, (SELECT id FROM projects WHERE path = '/other/project'), 'claude', 'Other')`,
		sessionID,
	)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueMergeHandler, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── Ownership checks must not be bypassed by an unresolvable project ─────
//
// Regression for the project-registry migration: GetSessionProjectPath resolves
// the path through a LEFT JOIN on projects, and an unmappable path is backfilled
// to the 0 sentinel — which never has a projects row (the table is
// AUTOINCREMENT). Such a session resolves to "", and the old inline check
// `sp != "" && sp != projectPath` read that as "no project to compare" and let
// the request through. The pre-migration column was NOT NULL, so "" could only
// mean "not found"; the JOIN made it reachable for a real session.

// createOrphanedSession inserts a session whose project_id has no matching
// projects row, reproducing the 0 sentinel an unmappable path leaves behind.
func createOrphanedSession(t *testing.T, sessionID string) {
	t.Helper()
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, archived)
		 VALUES (?, 0, 'claude', 'orphan', '', 'default', '', 'chat', 0)`,
		sessionID,
	)
	require.NoError(t, err)
}

func TestQueueOwnership_OrphanedSessionIsRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-orphan-ownership"
	createOrphanedSession(t, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// Sanity: the session really does resolve to "" (the bypass precondition).
	require.Equal(t, "", store.GetSessionProjectPath(sessionID),
		"an orphaned session must resolve to an empty project path")

	// Enqueue from a normal project cookie: must be forbidden, not accepted.
	body := map[string]any{"message": "should be rejected"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestQueueGet_OrphanedSessionIsRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-orphan-get"
	createOrphanedSession(t, sessionID)

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestMarkChatRead_OrphanedSessionIsRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "mark-read-orphan"
	createOrphanedSession(t, sessionID)

	req := newRequest(t, http.MethodPost, "/api/ai/chat/read?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(MarkChatRead, req)
	assertStatus(t, w, http.StatusForbidden)
}

// POST /api/ai/queue must recognize a GROUP session and route it to the group
// orchestrator, never to the single-agent launcher. Without this branch the
// host answers alone and its reply lands on the group timeline unattributed,
// while the other members never participate — the exact degradation decision
// #76 fixed for the IM path but left open here (review B3).
//
// Reachable: the session picker loads /api/ai/sessions (which includes groups)
// and "send to session" goes through this endpoint.
func TestQueueHandler_GroupSessionRoutesToGroupDrain(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "g", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)

	// The group drain loop must be launched; the single-agent launcher must NOT.
	launched := make(chan struct{}, 1)
	restore := service.SetRunGroupDrainLoopForTest(func(_ context.Context, gid, _ string, _ int64, _ string, _ []model.FileEntry) {
		if gid == groupID {
			select {
			case launched <- struct{}{}:
			default:
			}
		}
	})
	t.Cleanup(func() { service.SetRunGroupDrainLoopForTest(restore) })

	restoreLaunch := service.SetLaunchSessionExecutionForTest(func(service.LaunchConfig) {
		t.Error("a group message must not start a single-agent execution")
	})
	t.Cleanup(func() { service.SetLaunchSessionExecutionForTest(restoreLaunch) })

	body := map[string]any{"message": "群里的第一条"}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+groupID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(QueueHandler, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, true, resp["ok"])
	assert.Equal(t, true, resp["started"], "an idle group must start a group drain run")

	select {
	case <-launched:
	case <-time.After(2 * time.Second):
		t.Fatal("the group drain loop was never launched for a group session")
	}
}

// The group branch of the queue endpoint must carry the VALIDATED file entries,
// not the raw request ones. validateQueueFiles resolves paths and enforces
// containment (R3); using req.Files directly would silently accept a traversal
// path for groups only (review B-4).
//
// A path outside the project must be rejected (403) before the group branch
// runs — proving the group path goes through validation, not around it.
func TestQueueHandler_GroupSessionRejectsOutOfProjectAttachment(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "g", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)

	// A traversal path that escapes the project root must be refused. Use "../"
	// so validateAndResolvePath rejects it (a nonexistent absolute path would
	// instead 404 at the os.Stat step, which also proves validation ran, but the
	// traversal case is the security-relevant one).
	body := map[string]any{
		"message": "看看这个",
		"files":   []map[string]any{{"path": "../../etc/passwd"}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+groupID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(QueueHandler, req)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// The group branch must pass the validated (resolved, absolute) entries through.
// A project-relative attachment is accepted and reaches the group enqueue as an
// absolute path — the marker of validateQueueFiles having run.
func TestQueueHandler_GroupSessionPassesValidatedFiles(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "g", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)

	// A real project-relative file, as the frontend sends it.
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "report.pdf"), []byte("x"), 0o644))

	var gotFiles []model.FileEntry
	restore := service.SetRunGroupDrainLoopForTest(func(_ context.Context, _ string, _ string, _ int64, _ string, files []model.FileEntry) {
		gotFiles = files
	})
	t.Cleanup(func() { service.SetRunGroupDrainLoopForTest(restore) })

	body := map[string]any{
		"message": "看看这个",
		"files":   []map[string]any{{"path": "report.pdf"}},
	}
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+groupID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(QueueHandler, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Eventually(t, func() bool { return len(gotFiles) == 1 }, 2*time.Second, 20*time.Millisecond,
		"the group enqueue must receive the attachment")
	require.True(t, filepath.IsAbs(gotFiles[0].Path),
		"the group branch must carry the VALIDATED (absolute) path, not the raw relative one: %q", gotFiles[0].Path)
}

// A /cb-* command sent to a GROUP must be accepted (not rejected) and the
// persisted user message must stay the LITERAL command — the rendered template
// is injected into the host prompt by the drain loop, never written to the
// timeline (decision #79 revision / review B6).
//
// The injection itself is pinned in the service package
// (TestGroupTurn_ClawbenchCommandInjectsFirstHostPromptOnly); here we pin the
// handler contract: accepted, and the timeline stays clean.
func TestAIChat_GroupClawbenchCommandKeepsTimelineClean(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "g", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)

	// The renderer is not wired in this test binary, so the drain loop runs with
	// no injection — the point is only that the send is accepted and the
	// persisted content is the literal command.
	req := newRequest(t, http.MethodPost, "/api/ai/chat", map[string]any{"message": "/cb-task 每天下午6点"})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: groupID})
	w := callHandlerWithAuth(AIChat, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// The persisted user message is the literal command, not a rendered template.
	msgs, err := store.GetMessagesBySessionIDRaw(groupID)
	require.NoError(t, err)
	found := false
	for _, m := range msgs {
		if m.Role == "user" {
			found = true
			require.Equal(t, "/cb-task 每天下午6点", m.Content)
		}
	}
	require.True(t, found, "the user message must be persisted")
}

// --- PATCH /api/ai/queue (edit a queued message's text) ---------------------

// TestQueueUpdate_RewritesTextInPlace pins the whole point of in-place editing:
// the text changes, the queue id and the queue POSITION do not. A queued message
// can wait many minutes, so anything that re-queues it costs the user the wait.
func TestQueueUpdate_RewritesTextInPlace(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-happy"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "first", nil, "q-1", "")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "second", nil, "q-2", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-2", "message": "second, revised"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, true, resp["ok"])

	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 2, "editing must not add or remove queue rows")
	assert.Equal(t, "first", queued[0].Text)
	assert.Equal(t, "second, revised", queued[1].Text, "position is preserved: the edited entry is still second")
	assert.Equal(t, "q-2", queued[1].QueueID)
}

// TestQueueUpdate_AlreadyDrainedIsConflict: the drain loop may claim the row
// between the panel rendering and the save. Reporting 200 there would tell the
// user an edit landed on a message that already went out with the old text.
func TestQueueUpdate_AlreadyDrainedIsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-drained"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	// No row with this queue id exists — indistinguishable from "already drained".
	body := map[string]any{"queueId": "q-gone", "message": "too late"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusConflict)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "QueueAlreadyDrained", resp["msgKey"])
}

// TestQueueUpdate_BroadcastsQueueAdded: other devices (and this one, which does
// not update optimistically) converge through the same upsert event the enqueue
// path already emits — no new event type, no last-write-wins bookkeeping.
func TestQueueUpdate_BroadcastsQueueAdded(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-broadcast"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	files := []model.FileEntry{{Path: filepath.Join(env.ProjectDir, "shot.png"), IsDir: false}}
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "shot.png"), []byte("png"), 0o644))
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "original", files, "q-1", "")
	require.NoError(t, err)

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(origMgr)

	conn := newTestWSConn(t)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(conn, &writeMu, "test-queue-update", "")
	mgr.StreamHub().Subscribe("test-queue-update", sessionID)
	require.NotNil(t, sub)

	body := map[string]any{"queueId": "q-1", "message": "revised text"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	var addedText string
	var addedFiles []model.FileEntry
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "chat_stream" {
				continue
			}
			data, ok := ev.Data.(ws.ChatStreamData)
			if !ok || data.EventType != "queue_added" {
				continue
			}
			payload, _ := data.Payload.(map[string]any)
			if qid, ok := payload["queueId"].(string); ok && qid == "q-1" {
				addedText, _ = payload["text"].(string)
				// The payload carries the Go slice, not a JSON-decoded one.
				addedFiles, _ = payload["files"].([]model.FileEntry)
			}
		}
		return addedText != ""
	}, 2*time.Second, 20*time.Millisecond, "expected a queue_added upsert carrying the new text")

	assert.Equal(t, "revised text", addedText)
	assert.Len(t, addedFiles, 1, "the broadcast must carry the untouched attachments so other devices do not lose them")
}

// TestQueueUpdate_EmptyTextWithAttachmentsAllowed: clearing the words while
// keeping the file is legitimate.
func TestQueueUpdate_EmptyTextWithAttachmentsAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-empty-with-files"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "shot.png"), []byte("png"), 0o644))
	files := []model.FileEntry{{Path: filepath.Join(env.ProjectDir, "shot.png"), IsDir: false}}
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "describe this", files, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-1", "message": "   "}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Equal(t, "", queued[0].Text)
	assert.Len(t, queued[0].Files, 1)
}

// TestQueueUpdate_EmptyTextWithoutAttachmentsRejected: an entry with neither
// text nor attachments is unsendable — it would drain as an empty turn.
func TestQueueUpdate_EmptyTextWithoutAttachmentsRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-empty-no-files"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "keep me", nil, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-1", "message": "  "}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Equal(t, "keep me", queued[0].Text, "a rejected edit must leave the row untouched")
}

// TestQueueUpdate_QueueIDRequired: without an id there is nothing to address.
func TestQueueUpdate_QueueIDRequired(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-no-id"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	body := map[string]any{"message": "no target"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

// TestQueueUpdate_InvalidBodyIs400: a malformed body must not reach the service.
func TestQueueUpdate_InvalidBodyIs400(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-bad-body"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	req := httptest.NewRequest(http.MethodPatch, "/api/ai/queue?session_id="+sessionID, strings.NewReader("{not json"))
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

// TestQueueUpdate_MissingSessionIDIs400: the queue is addressed by session, so
// without one there is nothing to update.
func TestQueueUpdate_MissingSessionIDIs400(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"queueId": "q-1", "message": "x"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
}

// TestQueueUpdate_CrossProjectIs403: another project's session must not be
// editable from here, even though the queue primitive is session-id based.
func TestQueueUpdate_CrossProjectIs403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := filepath.Join(filepath.Dir(env.ProjectDir), "other-project")
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	sessionID := "q-update-cross"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "keep me", nil, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-1", "message": "hijacked"}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, otherDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
	assert.Equal(t, "keep me", queuedText(t, sessionID))
}

// TestQueueUpdate_TrimsWhitespace: leading/trailing space is not content.
func TestQueueUpdate_TrimsWhitespace(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-trim"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "original", nil, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "  q-1  ", "message": "  padded  "}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertOK(t, w)
	assert.Equal(t, "padded", queuedText(t, sessionID))
}

// queuedText returns the text of a session's single queued message.
func queuedText(t *testing.T, sessionID string) string {
	t.Helper()
	msgs, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	return msgs[0].Text
}

// TestQueueUpdate_MissingProjectCookieIs403: the project scope is mandatory —
// without it the handler must not touch any project's queue.
func TestQueueUpdate_MissingProjectCookieIs403(t *testing.T) {
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id=s", map[string]any{
		"queueId": "q-1", "message": "x",
	})
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
}

// TestQueueUpdate_ReadFailureIs500: a broken database is an outage, not a
// decline. It must not be reported as 409 (which would tell the user their
// message had already been sent).
func TestQueueUpdate_ReadFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-broken-db"
	createQueueSession(t, env, sessionID)

	// Drop the queue table AFTER the session exists, so ownership still resolves
	// but the update's own reads fail.
	_, err := store.UnsafeDBForTest().Exec("DROP TABLE queued_messages")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, map[string]any{
		"queueId": "q-1", "message": "text",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusInternalServerError)
}

// --- PATCH /api/ai/queue (attachments) --------------------------------------

// TestQueueUpdate_ReplacesAttachments: `files` is a full replacement, and the
// replacement is what the drain loop will later read. The queue position must
// not move — the whole point of editing in place.
func TestQueueUpdate_ReplacesAttachments(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-files"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	for _, name := range []string{"keep.md", "old.png", "new.pdf"} {
		require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, name), []byte("x"), 0o644))
	}
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "look", []model.FileEntry{
		{Path: filepath.Join(env.ProjectDir, "old.png")},
		{Path: filepath.Join(env.ProjectDir, "keep.md")},
	}, "q-1", "")
	require.NoError(t, err)
	_, err = service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "later", nil, "q-2", "")
	require.NoError(t, err)

	body := map[string]any{
		"queueId": "q-1",
		"message": "look at these",
		"files": []map[string]any{
			{"path": filepath.Join(env.ProjectDir, "keep.md")},
			{"path": filepath.Join(env.ProjectDir, "new.pdf")},
		},
	}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 2, "an attachment edit must not add or remove queue rows")
	assert.Equal(t, "q-1", queued[0].QueueID, "position is preserved")
	require.Len(t, queued[0].Files, 2)
	assert.Equal(t, filepath.Join(env.ProjectDir, "keep.md"), queued[0].Files[0].Path)
	assert.Equal(t, filepath.Join(env.ProjectDir, "new.pdf"), queued[0].Files[1].Path,
		"the removed attachment must be gone and the new one stored")
}

// TestQueueUpdate_EmptyFilesArrayRemovesAttachments: `[]` means "remove them
// all", which must stay distinguishable from omitting the key (keep them).
func TestQueueUpdate_EmptyFilesArrayRemovesAttachments(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-clear-files"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "shot.png"), []byte("png"), 0o644))
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "with a file", []model.FileEntry{
		{Path: filepath.Join(env.ProjectDir, "shot.png")},
	}, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-1", "message": "text only now", "files": []map[string]any{}}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertOK(t, w)

	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Empty(t, queued[0].Files)
	assert.Equal(t, "text only now", queued[0].Text)
}

// TestQueueUpdate_RejectsPathOutsideProject: the update endpoint accepts paths
// from the client, so it must apply the same containment check as enqueue. A
// traversal must be refused outright, not stored and resolved later.
func TestQueueUpdate_RejectsPathOutsideProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-traversal"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "keep me", nil, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{
		"queueId": "q-1",
		"message": "keep me",
		"files":   []map[string]any{{"path": "../../etc/passwd"}},
	}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusForbidden)
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Empty(t, queued[0].Files, "a rejected edit must leave the row untouched")
}

// TestQueueUpdate_RejectsMissingAttachment: a path that no longer exists would
// make the drain fail (or send a dangling reference), so it is a 404 like the
// enqueue path.
func TestQueueUpdate_RejectsMissingAttachment(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-missing-file"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "keep me", nil, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{
		"queueId": "q-1",
		"message": "keep me",
		"files":   []map[string]any{{"path": filepath.Join(env.ProjectDir, "nope.png")}},
	}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusNotFound)
}

// TestQueueUpdate_EmptyTextWithEmptyFilesRejected: removing the text AND every
// attachment leaves nothing to send — the entry would drain into an empty turn.
func TestQueueUpdate_EmptyTextWithEmptyFilesRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-empty-both"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "shot.png"), []byte("png"), 0o644))
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "text", []model.FileEntry{
		{Path: filepath.Join(env.ProjectDir, "shot.png")},
	}, "q-1", "")
	require.NoError(t, err)

	body := map[string]any{"queueId": "q-1", "message": "   ", "files": []map[string]any{}}
	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)

	assertStatus(t, w, http.StatusBadRequest)
	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1)
	assert.Equal(t, "text", queued[0].Text)
	assert.Len(t, queued[0].Files, 1, "a rejected edit must not clear the attachments either")
}

// ── Guard and failure branches ─────────────────────────────────────────────
//
// Each of these is a distinct status code the queued-bubble UI branches on:
// 400 = the caller forgot a parameter, 403 = wrong project, 404 = the session
// is gone, 409 = benign race (nothing lost), 500 = the server failed and the
// caller should retry. They are pinned one by one so a refactor cannot merge
// two of them without a test going red.

// assertQueueErrorKey pins the status and the localized message key.
func assertQueueErrorKey(t *testing.T, w *httptest.ResponseRecorder, status int, key string) {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	assert.Equal(t, key, body["msgKey"], w.Body.String())
}

func TestQueueInjectHandler_RequiresProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	_ = env

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?session_id=s1&queueId=q1", nil)
	w := callHandler(QueueInjectHandler, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestQueueInjectHandler_RequiresSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?queueId=q1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInjectHandler, req)
	assertQueueErrorKey(t, w, http.StatusBadRequest, "SessionIdRequired")
}

// A token-free request for a session in another project must be refused before
// anything is claimed: injection mutates the queue.
func TestQueueInjectHandler_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-inject-foreign"
	createQueueSession(t, env, sessionID)
	defer service.ClearQueuedMessages(sessionID)

	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-foreign", "")
	require.NoError(t, err)

	other, err := os.MkdirTemp("", "other-project")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(other) })

	req := newRequest(t, http.MethodPost, "/api/ai/queue/inject?session_id="+sessionID+"&queueId=q-foreign", nil)
	req = withProjectCookie(req, other)
	w := callHandler(QueueInjectHandler, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	queued, qerr := service.GetQueuedMessages(sessionID)
	require.NoError(t, qerr)
	require.Len(t, queued, 1, "a refused request must not touch the queue")
}

func TestQueueInterruptHandler_RequiresProject(t *testing.T) {
	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id=s&queueId=q", nil)
	w := callHandler(QueueInterruptHandler, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestQueueInterruptHandler_RequiresSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?queueId=q", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)
	assertQueueErrorKey(t, w, http.StatusBadRequest, "SessionIdRequired")
}

func TestQueueInterruptHandler_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-foreign"
	createQueueSession(t, env, sessionID)

	other, err := os.MkdirTemp("", "other-project")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(other) })

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id="+sessionID+"&queueId=q", nil)
	req = withProjectCookie(req, other)
	w := callHandler(QueueInterruptHandler, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// Reading the queue can fail on its own (the table is gone) while the session
// lookup still works: that is an outage, not a permission problem.
func TestQueueInterruptHandler_QueueReadFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-interrupt-read-error"
	createQueueSession(t, env, sessionID)
	_, err := store.UnsafeDBForTest().Exec("DROP TABLE queued_messages")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/interrupt?session_id="+sessionID+"&queueId=q", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueInterruptHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueReadFailed")
}

func TestQueueMergeHandler_MergeFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// The invariant this test exists to protect: once it is over, the broken
	// write handle must be gone and the global handles released. Cleanups run
	// after the deferred teardown, so this is the only place that can observe
	// the state the NEXT test starts from.
	t.Cleanup(func() {
		// A teardown whose wait timed out kept the handles installed ON PURPOSE
		// (the leaked goroutine would otherwise dereference nil) and already
		// reported why. Asserting here would report the same leak a second time,
		// as a red this test did not cause.
		if env.handlesLeftInstalled != nil && *env.handlesLeftInstalled {
			return
		}
		assert.Nil(t, store.UnsafeDBForTest(), "the broken write handle must not outlive the test")
		assert.Nil(t, store.UnsafeReadDBForTest(), "the read handle must not outlive the test")
	})

	sessionID := "q-merge-write-error"
	createQueueSession(t, env, sessionID)
	restoreWrites := breakWrites(t, env.ProjectDir)
	defer restoreWrites()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/merge?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueMergeHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueMergeFailed")
}

// A row that passes the ownership check but cannot be resolved into a session
// (a NULL column the scan cannot fill) is reported as "no such session" rather
// than falling through to a default backend and running the turn wrongly.
func TestQueueHandler_Enqueue_UnresolvableSessionIs404(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-null-model"
	createQueueSession(t, env, sessionID)
	_, err := store.UnsafeDBForTest().Exec(`UPDATE chat_sessions SET model = NULL WHERE id = ?`, sessionID)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, map[string]any{"message": "hi"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertStatus(t, w, http.StatusNotFound)
}

func TestQueueHandler_Enqueue_PersistFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-enqueue-write-error"
	createQueueSession(t, env, sessionID)
	restoreWrites := breakWrites(t, env.ProjectDir)
	defer restoreWrites()

	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sessionID, map[string]any{"message": "hi"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "EnqueueFailed")
}

// The group branch persists through EnqueueGroupMessage; a failure there must
// be reported as such, not answered with "ok" and a message that never runs.
func TestQueueHandler_GroupEnqueueFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "g", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)
	restoreWrites := breakWrites(t, env.ProjectDir)
	defer restoreWrites()

	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+groupID, map[string]any{"message": "群消息"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "EnqueueFailed")
}

func TestQueueHandler_Get_QueueReadFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-get-read-error"
	createQueueSession(t, env, sessionID)
	_, err := store.UnsafeDBForTest().Exec("DROP TABLE queued_messages")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueReadFailed")
}

// A text-only edit has to read the stored row to decide whether anything would
// be left to send. That read failing is a server error, not "already drained".
func TestQueueUpdate_TextOnlyReadFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-text-read-error"
	createQueueSession(t, env, sessionID)
	_, err := store.UnsafeDBForTest().Exec("DROP TABLE queued_messages")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, map[string]any{
		"queueId": "q-gone",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueUpdateFailed")
}

// Clearing the text of a row that no longer exists must not pretend to have
// saved it: the caller has to learn the message already ran.
func TestQueueUpdate_EmptyTextForDrainedMessageIs409(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-update-text-drained"
	createQueueSession(t, env, sessionID)

	req := newRequest(t, http.MethodPatch, "/api/ai/queue?session_id="+sessionID, map[string]any{
		"queueId": "q-never-existed",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusConflict, "QueueAlreadyDrained")
}

func TestQueueHandler_Delete_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodDelete, "/api/ai/queue", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusBadRequest, "SessionIdRequired")
}

func TestQueueHandler_Delete_QueueIDWriteFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-delete-write-error"
	createQueueSession(t, env, sessionID)
	restoreWrites := breakWrites(t, env.ProjectDir)
	defer restoreWrites()

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID+"&queueId=q-1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueDeleteFailed")
}

func TestQueueHandler_Delete_ClearAllWriteFailureIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-clear-write-error"
	createQueueSession(t, env, sessionID)
	restoreWrites := breakWrites(t, env.ProjectDir)
	defer restoreWrites()

	req := newRequest(t, http.MethodDelete, "/api/ai/queue?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assertQueueErrorKey(t, w, http.StatusInternalServerError, "QueueClearFailed")
}
