package service_test

import (
	"errors"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateScheduledMessage_FieldCombinations 覆盖编辑口的每种字段组合。
//
// 编辑器保存正文与附件，改时间控件只保存时间——两者都不该被迫重发另一份，
// 所以 nil（不动）与空（清空）必须分开处理。
func TestUpdateScheduledMessage_FieldCombinations(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Editable")
	sendAt := time.Now().Add(time.Hour)

	id, err := service.AddScheduledMessage("/project", "claude", sid, "original", nil, sendAt)
	require.NoError(t, err)

	// 只改时间。
	later := sendAt.Add(time.Hour)
	found, err := service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{SendAt: &later})
	require.NoError(t, err)
	assert.True(t, found)

	// 只改附件（不动正文）。
	found, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{
		Files:    []model.FileEntry{{Path: "/project/a.txt"}},
		FilesSet: true,
	})
	require.NoError(t, err)
	assert.True(t, found)

	// 正文 + 附件一起改。
	text := "rewritten"
	found, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{
		Content:  &text,
		Files:    []model.FileEntry{},
		FilesSet: true,
	})
	require.NoError(t, err)
	assert.True(t, found)

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "rewritten", items[0].Text)
	assert.Empty(t, items[0].Files, "an explicit empty file list must clear the attachments")

	// 什么都没给：不动，但也不算找到（调用方据此报 400）。
	found, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{})
	require.NoError(t, err)
	assert.False(t, found)
}

// TestUpdateScheduledMessage_Validation 确认空正文与非法时间在写库前被拒。
func TestUpdateScheduledMessage_Validation(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Validate")
	id, err := service.AddScheduledMessage("/project", "claude", sid, "keep me", nil, time.Now().Add(time.Hour))
	require.NoError(t, err)

	empty := "   "
	_, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{Content: &empty, FilesSet: true})
	assert.ErrorIs(t, err, service.ErrScheduledEmpty)

	past := time.Now().Add(-time.Hour)
	_, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{SendAt: &past})
	assert.ErrorIs(t, err, service.ErrScheduledSendAtInPast)

	far := time.Now().AddDate(0, 0, 90)
	_, err = service.UpdateScheduledMessage(sid, id, service.ScheduledUpdate{SendAt: &far})
	assert.ErrorIs(t, err, service.ErrScheduledSendAtTooFar)
}

// TestScheduledMessage_MissingRowIsNotAnError 确认编辑/取消一条不存在的行
// 只返回 found=false，不返回错误（并发下"已发出"与"没这条"是同一件事）。
func TestScheduledMessage_MissingRowIsNotAnError(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Missing")

	text := "x"
	found, err := service.UpdateScheduledMessage(sid, 999999, service.ScheduledUpdate{Content: &text})
	require.NoError(t, err)
	assert.False(t, found)

	found, err = service.CancelScheduledMessage(sid, 999999)
	require.NoError(t, err)
	assert.False(t, found)
}

// TestScheduledMessage_StatusAndCleanup 覆盖状态查询与按会话清理。
func TestScheduledMessage_StatusAndCleanup(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Status")
	id, err := service.AddScheduledMessage("/project", "claude", sid, "later", nil, time.Now().Add(time.Hour))
	require.NoError(t, err)

	status, ok := service.GetScheduledMessageStatus(sid, id)
	require.True(t, ok)
	assert.Equal(t, service.ScheduledStatusPending, status)

	if _, ok := service.GetScheduledMessageStatus(sid, 999999); ok {
		t.Fatal("unknown id must report not-found")
	}

	require.NoError(t, service.CancelPendingScheduledMessages(sid, service.ScheduledReasonSessionArchived))
	status, ok = service.GetScheduledMessageStatus(sid, id)
	require.True(t, ok)
	assert.Equal(t, service.ScheduledStatusCancelled, status)

	require.NoError(t, service.DeleteScheduledMessagesForSession(sid))
	if _, ok := service.GetScheduledMessageStatus(sid, id); ok {
		t.Fatal("cleanup should delete the row")
	}
}

// TestScheduledMessage_ListEmptySession 确认空会话 id 直接返回空列表。
func TestScheduledMessage_ListEmptySession(t *testing.T) {
	setupDB(t)
	items, err := service.ListScheduledMessages("")
	require.NoError(t, err)
	assert.Empty(t, items)
}

// TestScheduledMessageErrorCode 确认每个哨兵错误都有稳定的客户端码。
func TestScheduledMessageErrorCode(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{service.ErrScheduledEmpty, "ScheduledEmpty"},
		{service.ErrScheduledSendAtInPast, "ScheduledSendAtInPast"},
		{service.ErrScheduledSendAtTooFar, "ScheduledSendAtTooFar"},
		{service.ErrScheduledSessionUnavailable, "ScheduledSessionUnavailable"},
		{service.ErrScheduledNotFound, "ScheduledNotFound"},
		{errors.New("something else"), "ScheduledFailed"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, service.ScheduledMessageErrorCode(c.err))
	}
}

// TestDeliverDueScheduledMessages_WithoutDB 确认没库时扫描直接返回（启动早期
// 的那几秒不该报错刷屏）。
func TestDeliverDueScheduledMessages_WithoutDB(t *testing.T) {
	// setupDB 之前 GlobalDB 是空的；直接调用不能 panic。
	service.DeliverDueScheduledMessages(time.Now())
}

// TestUpdateScheduledSendAt_Wrapper 确认"只改时间"的便捷入口也走同一条校验。
func TestUpdateScheduledSendAt_Wrapper(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Wrapper")
	id, err := service.AddScheduledMessage("/project", "claude", sid, "later", nil, time.Now().Add(time.Hour))
	require.NoError(t, err)

	found, err := service.UpdateScheduledSendAt(sid, id, time.Now().Add(2*time.Hour))
	require.NoError(t, err)
	assert.True(t, found)

	_, err = service.UpdateScheduledSendAt(sid, id, time.Now().Add(-2*time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledSendAtInPast)
}

// TestDeliverDueScheduledMessages_SkipsRowsAlreadyClaimed 确认扫描时遇到
// 已经被别人认领（sending）的行直接跳过，不重复投递。
func TestDeliverDueScheduledMessages_SkipsRowsAlreadyClaimed(t *testing.T) {
	db := setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Claimed")

	// 一条已经进入 sending 的到期行：另一个扫描已经认领了它。
	_, err := db.Exec(
		`INSERT INTO scheduled_messages (session_id, project_id, backend, content, files, send_at, status, error, created_at)
		 VALUES (?, 1, 'claude', 'already claimed', '', ?, ?, '', ?)`,
		sid, time.Now().Add(-time.Minute).Unix(), service.ScheduledStatusSending, time.Now().Unix(),
	)
	require.NoError(t, err)

	// 扫描不应 panic，也不应把它改成 sent。
	service.DeliverDueScheduledMessages(time.Now())

	var status string
	require.NoError(t, db.QueryRow(
		`SELECT status FROM scheduled_messages WHERE session_id = ?`, sid,
	).Scan(&status))
	assert.Equal(t, service.ScheduledStatusSending, status)
}

// TestScheduledRowToModel_Timestamps 确认已发送的行带 sent_at，未发送的不带。
func TestScheduledRowToModel_Timestamps(t *testing.T) {
	now := time.Now()
	row := service.ScheduledMessageRow{
		ID:        1,
		SessionID: "s",
		SendAt:    now,
		CreatedAt: now.Add(-time.Minute),
		SentAt:    now.Add(time.Second),
	}
	out := row.ToModel()
	assert.NotEmpty(t, out.CreatedAt)
	assert.NotEmpty(t, out.SentAt)

	row.SentAt = time.Time{}
	row.CreatedAt = time.Time{}
	out = row.ToModel()
	assert.Empty(t, out.SentAt)
	assert.Empty(t, out.CreatedAt)
}

// TestAddScheduledMessage_ArchivedSessionIsUnavailable 确认归档的会话收不了
// 新消息——与"归档后不能继续聊"是同一条规则。
func TestAddScheduledMessage_ArchivedSessionIsUnavailable(t *testing.T) {
	db := setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Archived")
	if _, err := db.Exec("UPDATE chat_sessions SET archived = 1 WHERE id = ?", sid); err != nil {
		t.Fatal(err)
	}

	_, err := service.AddScheduledMessage("/project", "claude", sid, "too late", nil, time.Now().Add(time.Hour))
	assert.ErrorIs(t, err, service.ErrScheduledSessionUnavailable)
}

// TestListScheduledMessages_ReportsSentAt 确认已带 sent_at 的行把时间带出来
// （列表只回 pending 行，但该列仍然可能已被写入）。
func TestListScheduledMessages_ReportsSentAt(t *testing.T) {
	db := setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "SentAt")
	sentAt := time.Now().Add(-time.Minute).Unix()
	if _, err := db.Exec(
		`INSERT INTO scheduled_messages (session_id, project_id, backend, content, files, send_at, status, error, created_at, sent_at)
		 VALUES (?, 1, 'claude', 'x', '', ?, 'pending', '', ?, ?)`,
		sid, time.Now().Add(time.Hour).Unix(), time.Now().Unix(), sentAt,
	); err != nil {
		t.Fatal(err)
	}

	items, err := service.ListScheduledMessages(sid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.NotEmpty(t, items[0].SentAt)
}
