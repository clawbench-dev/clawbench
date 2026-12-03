package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// setupDeliveryTestDB builds the two DingTalk target tables plus the chat row
// table the answer-strip path touches. Mirrors the production schema.
func setupDeliveryTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		CREATE TABLE dingtalk_subscribers (
			id INTEGER PRIMARY KEY AUTOINCREMENT, user_id TEXT NOT NULL UNIQUE,
			conversation_id TEXT NOT NULL DEFAULT '', user_name TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'stream', last_session_id TEXT NOT NULL DEFAULT '',
			bound_session_id TEXT NOT NULL DEFAULT '', sync_session_id TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE dingtalk_group_targets (
			id INTEGER PRIMARY KEY AUTOINCREMENT, conversation_id TEXT NOT NULL UNIQUE,
			group_name TEXT NOT NULL DEFAULT '', last_session_id TEXT NOT NULL DEFAULT '',
			bound_session_id TEXT NOT NULL DEFAULT '', sync_session_id TEXT NOT NULL DEFAULT '',
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '', content TEXT NOT NULL DEFAULT ''
		);
	`)
	require.NoError(t, err)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	return db
}

// Delivery targets are sync ∪ bound ∪ last; writing sync_session_id is the
// simplest way to give a test session one unique chat.
func bindUser(t *testing.T, db *sql.DB, userID, sessionID string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO dingtalk_subscribers (user_id, sync_session_id) VALUES (?, ?)`, userID, sessionID)
	require.NoError(t, err)
}

func bindGroup(t *testing.T, db *sql.DB, conversationID, sessionID string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO dingtalk_group_targets (conversation_id, sync_session_id) VALUES (?, ?)`, conversationID, sessionID)
	require.NoError(t, err)
}

func TestResolveDeliveryTarget_UniqueBoundUser(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")

	target, status := resolveDeliveryTarget("s1")
	assert.Empty(t, status)
	assert.Equal(t, DeliveryTarget{UserID: "u1"}, target)
}

func TestResolveDeliveryTarget_UniqueSyncedGroup(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindGroup(t, db, "cid-1", "s1")

	target, status := resolveDeliveryTarget("s1")
	assert.Empty(t, status)
	assert.Equal(t, DeliveryTarget{ConversationID: "cid-1"}, target)
}

func TestResolveDeliveryTarget_FailsClosed(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "other", "other-session")

	// No target at all.
	_, status := resolveDeliveryTarget("s1")
	assert.Equal(t, "no_target", status)

	// Two distinct chats bound to the same session: refuse to pick one.
	bindUser(t, db, "u1", "s1")
	bindUser(t, db, "u2", "s1")
	_, status = resolveDeliveryTarget("s1")
	assert.Equal(t, "ambiguous_target", status)

	// A user and a group both bound: also ambiguous.
	_, err := db.Exec(`DELETE FROM dingtalk_subscribers WHERE user_id = 'u2'`)
	require.NoError(t, err)
	bindGroup(t, db, "cid-1", "s1")
	_, status = resolveDeliveryTarget("s1")
	assert.Equal(t, "ambiguous_target", status)
}

func TestDeliverTaskResult_TextOnly(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")

	var gotTarget DeliveryTarget
	var gotText, gotTitle string
	var gotFiles []string
	prev := SetTaskDeliverySenderForTest(func(_ context.Context, target DeliveryTarget, title, text string, files []string) (bool, error) {
		gotTarget, gotText, gotTitle, gotFiles = target, text, title, files
		return text != "", nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	out := DeliverTaskResult(context.Background(), "s1", "My session", ai.DeliverResultRequest{Text: "Report is ready."})
	assert.Equal(t, "delivered", out.Status)
	assert.Equal(t, "user:u1", out.Target)
	assert.True(t, out.TextSent)
	assert.Empty(t, out.FilesSent)
	assert.Equal(t, DeliveryTarget{UserID: "u1"}, gotTarget)
	assert.Equal(t, "Report is ready.", gotText)
	assert.Equal(t, "My session", gotTitle)
	assert.Empty(t, gotFiles)
}

func TestDeliverTaskResult_NoTargetAndEmptyContent(t *testing.T) {
	db := setupDeliveryTestDB(t) // no bound chats at all
	senderCalled := false
	prev := SetTaskDeliverySenderForTest(func(context.Context, DeliveryTarget, string, string, []string) (bool, error) {
		senderCalled = true
		return false, nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	out := DeliverTaskResult(context.Background(), "s1", "", ai.DeliverResultRequest{Text: "hello"})
	assert.Equal(t, "no_target", out.Status)
	assert.False(t, senderCalled, "must not guess a recipient")

	bindUser(t, db, "u1", "s1")
	out = DeliverTaskResult(context.Background(), "s1", "", ai.DeliverResultRequest{})
	assert.Equal(t, "no_content", out.Status)
	assert.False(t, senderCalled)
}

func TestDeliverTaskResult_FilesWithBudget(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindGroup(t, db, "cid-1", "s1")

	dir := t.TempDir()
	makeFile := func(name string, size int64) string {
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(size))
		require.NoError(t, f.Close())
		return path
	}

	// 11 small files -> the 11th is rejected; duplicate and missing paths are
	// silently skipped and do not count as rejections.
	paths := make([]string, 0, 13)
	for i := 0; i < 11; i++ {
		paths = append(paths, makeFile(fmt.Sprintf("f%02d.txt", i), 1024))
	}
	paths = append(paths, paths[0], filepath.Join(dir, "missing.txt"))

	var gotTarget DeliveryTarget
	var gotFiles []string
	prev := SetTaskDeliverySenderForTest(func(_ context.Context, target DeliveryTarget, _ string, _ string, files []string) (bool, error) {
		gotTarget, gotFiles = target, files
		return false, nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	out := DeliverTaskResult(context.Background(), "s1", "", ai.DeliverResultRequest{Files: paths})
	assert.Equal(t, "delivered", out.Status)
	assert.Equal(t, 1, out.FilesRejected)
	assert.Len(t, out.FilesSent, maxDeliveryFiles)
	assert.Equal(t, DeliveryTarget{ConversationID: "cid-1"}, gotTarget)
	assert.Equal(t, paths[:maxDeliveryFiles], gotFiles, "budget keeps the caller's order")

	// A single oversized file is rejected, so an files-only request with no
	// usable files reports no_content instead of sending an empty message.
	huge := makeFile("huge.pdf", deliveryFileMaxBytes+1)
	senderCalled := false
	prev = SetTaskDeliverySenderForTest(func(context.Context, DeliveryTarget, string, string, []string) (bool, error) {
		senderCalled = true
		return false, nil
	})
	defer SetTaskDeliverySenderForTest(prev)
	out = DeliverTaskResult(context.Background(), "s1", "", ai.DeliverResultRequest{Files: []string{huge}})
	assert.Equal(t, "no_content", out.Status)
	assert.Equal(t, 1, out.FilesRejected)
	assert.False(t, senderCalled)
}

func TestDeliverTaskResult_ImagesInlineAndFileCardsUseSameBudget(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	f, err := os.Create(img)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(deliveryImageMaxBytes))
	require.NoError(t, f.Close())
	bigImg := filepath.Join(dir, "big.png")
	f, err = os.Create(bigImg)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(deliveryImageMaxBytes+1))
	require.NoError(t, f.Close())

	files, rejected := selectDeliveryFiles([]string{img, bigImg}, "")
	assert.Equal(t, []string{img}, files, "a 10 MiB image is allowed")
	assert.Equal(t, 1, rejected, "an image over 10 MiB is rejected")
}

func TestDeliverTurnResult_StripsTagAndDeliversScheduledTurn(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")

	var gotText string
	var gotFiles []string
	prev := SetTaskDeliverySenderForTest(func(_ context.Context, _ DeliveryTarget, _ string, text string, files []string) (bool, error) {
		gotText, gotFiles = text, files
		return text != "", nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	// Scheduled tasks run as ModeScheduled in a normal session; the hook must
	// not gate on interactive mode.
	spec := TurnSpec{Mode: ModeScheduled, SessionID: "s1"}
	blocks := []model.ContentBlock{{Type: "text", Text: `<clawbench-deliver-result>nightly build passed</clawbench-deliver-result>`}}
	cleaned := deliverTurnResult(spec, blocks, 0, "", "")
	deliveryWork.Wait()

	assert.Equal(t, "nightly build passed", gotText)
	assert.Empty(t, gotFiles)
	require.Len(t, cleaned, 1)
	assert.NotContains(t, cleaned[0].Text, ai.DeliverResultTagOpen, "tag must be stripped from the visible answer")
	assert.Equal(t, "nightly build passed", cleaned[0].Text)
	// Caller's slice is untouched.
	assert.Contains(t, blocks[0].Text, ai.DeliverResultTagOpen)
}

func TestDeliverTurnResult_CancelledTurnDoesNotDeliver(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")
	called := false
	prev := SetTaskDeliverySenderForTest(func(context.Context, DeliveryTarget, string, string, []string) (bool, error) {
		called = true
		return false, nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	// A user-owned chat must not receive a cancelled turn's half-written result.
	spec := TurnSpec{Mode: ModeInteractive, SessionID: "s1"}
	blocks := []model.ContentBlock{{Type: "text", Text: `<clawbench-deliver-result>partial</clawbench-deliver-result>`}}
	deliverTurnResult(spec, blocks, 0, "user", "")

	assert.False(t, called)
}

func TestStripDeliveredTagsFromRow(t *testing.T) {
	db := setupDeliveryTestDB(t)
	content := map[string]any{
		"blocks": []any{
			map[string]any{"type": "text", "text": `<clawbench-deliver-result files="/tmp/a.png">weekly result</clawbench-deliver-result>`},
			map[string]any{"type": "text", "text": "plain answer"},
		},
		"metadata": map[string]any{"wall_ms": 42},
	}
	raw, err := json.Marshal(content)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chat_history (id, session_id, role, content) VALUES (7, 's1', 'assistant', ?)`, string(raw))
	require.NoError(t, err)

	stripDeliveredTagsFromRow(7, "s1")

	var updated string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = 7`).Scan(&updated))
	assert.NotContains(t, updated, ai.DeliverResultTagOpen)
	assert.Contains(t, updated, "weekly result")
	assert.Contains(t, updated, "plain answer")
	assert.Contains(t, updated, `"wall_ms":42`, "metadata must survive the read-modify-write")

	got, err := GetMessageContent(7, "s1")
	require.NoError(t, err)
	assert.NotContains(t, got, ai.DeliverResultTagClose)
}

// TestDeliverTurnResult_UsesBoundSessionScope pins the cross-session rule: a
// delivery triggered in session s2 must not reach the chat bound to s1.
func TestDeliverTurnResult_UsesBoundSessionScope(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")

	called := false
	prev := SetTaskDeliverySenderForTest(func(context.Context, DeliveryTarget, string, string, []string) (bool, error) {
		called = true
		return false, nil
	})
	defer SetTaskDeliverySenderForTest(prev)

	blocks := []model.ContentBlock{{Type: "text", Text: `<clawbench-deliver-result>for s2</clawbench-deliver-result>`}}
	cleaned := deliverTurnResult(TurnSpec{Mode: ModeInteractive, SessionID: "s2"}, blocks, 0, "", "")
	deliveryWork.Wait()
	assert.False(t, called, "a different session must fail closed")
	assert.Equal(t, "for s2", strings.TrimSpace(cleaned[0].Text))
}

// The files attribute is model output: an injected instruction must not be
// able to upload the database or a home-directory secret. Only absolute paths
// inside the session's project directory are accepted.
func TestSelectDeliveryFiles_RejectsOutsideProject(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "ok.txt")
	require.NoError(t, os.WriteFile(inside, []byte("ok"), 0o644))
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))

	files, rejected := selectDeliveryFiles([]string{inside, outside, "relative.txt", "../../etc/passwd"}, root)
	assert.Equal(t, []string{inside}, files)
	assert.Equal(t, 0, rejected, "a rejected path is not a budget rejection")
}

// A file failure after the text landed must report TextSent=true: a caller
// retrying on "send_failed" would otherwise duplicate the text.
func TestDeliverTaskResult_PartialSendReportsTextSent(t *testing.T) {
	db := setupDeliveryTestDB(t)
	bindUser(t, db, "u1", "s1")
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))

	prev := SetTaskDeliverySenderForTest(func(context.Context, DeliveryTarget, string, string, []string) (bool, error) {
		return true, fmt.Errorf("file upload failed")
	})
	defer SetTaskDeliverySenderForTest(prev)

	out := DeliverTaskResult(context.Background(), "s1", "", ai.DeliverResultRequest{
		Text:  "report",
		Files: []string{file},
	})
	assert.Equal(t, "send_failed", out.Status)
	assert.True(t, out.TextSent, "the text was already delivered before the file failed")
}
