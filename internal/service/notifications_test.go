package service

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "modernc.org/sqlite"
)

// setupNotificationsDB creates an in-memory DB with the notifications table
// plus the two source tables the existence probe reads (chat_sessions,
// scheduled_tasks), matching the columns the probe touches.
func setupNotificationsDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			path TEXT NOT NULL,
			UNIQUE(path)
		);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL DEFAULT ''
		);
	` + dbschema.NotificationsDDL)
	require.NoError(t, err)
	return db, func() { db.Close() }
}

// notificationsTestDB installs the in-memory DB as the package handle and seeds
// the project registry the list query joins against.
func notificationsTestDB(t *testing.T) func() {
	t.Helper()
	db, teardown := setupNotificationsDB(t)
	cleanup := store.SetDBForTest(db, db)
	store.SeedTestProjectsForTest(t)
	return func() {
		cleanup()
		teardown()
	}
}

func TestNotificationsTableCreated(t *testing.T) {
	db, teardown := setupNotificationsDB(t)
	defer teardown()

	for _, name := range []string{"notifications"} {
		var n int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name,
		).Scan(&n))
		assert.Equal(t, 1, n, "table %s should exist", name)
	}
	for _, idx := range []string{"idx_notifications_event", "idx_notifications_created", "idx_notifications_filter"} {
		var n int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", idx,
		).Scan(&n))
		assert.Equal(t, 1, n, "index %s should exist", idx)
	}

	// The read/unread column must NOT exist: notifications are an append-only
	// log with no read state. This is the core design decision, so pin it.
	var hasReadAt int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('notifications') WHERE name IN ('read_at','read')",
	).Scan(&hasReadAt))
	assert.Equal(t, 0, hasReadAt, "notifications must have no read-state column")
}

func TestStoreNotification_AppendsAndDedupes(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	first := StoreNotification(NotificationRecord{
		EventID: "evt-1", Kind: NotificationKindSession, EventType: "completed",
		Title: "Session A", Body: "done", SubjectID: "s1", AgentID: "claude",
	})
	second := StoreNotification(NotificationRecord{
		EventID: "evt-2", Kind: NotificationKindTask, EventType: "failed",
		Title: "Task B", SubjectID: "7",
	})

	// Same event id again — must be ignored, not duplicated.
	duplicate := StoreNotification(NotificationRecord{
		EventID: "evt-1", Kind: NotificationKindSession, EventType: "completed",
		Title: "Session A (retry)", Body: "done", SubjectID: "s1",
	})

	// 返回值是"这次真的新增了一条"：应用据此知道是重发，用户也不会被弹第二遍
	// （广播只在新增时发生，见 broadcastAppNotification）。
	assert.True(t, first, "the first write is a new row")
	assert.True(t, second, "a different event id is a new row")
	assert.False(t, duplicate, "a repeated event id must report 'not new'")

	rows, err := ListNotifications(NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 2, "duplicate event_id must not create a second row")
}

func TestStoreNotification_AppNotificationReachesPendingEvents(t *testing.T) {
	// 应用通知只能靠"推"到达用户，而推送那一刻可能一个客户端都没连着。
	// 没有 pending_events 这一行，那条通知就永久丢了——用户下次打开通知中心
	// 之前不会再有任何动静。这里断言落库与广播走的是同一条消息。
	db, teardown := setupNotificationsDB(t)
	defer teardown()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pending_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id TEXT NOT NULL UNIQUE,
		event_type TEXT NOT NULL,
		payload TEXT NOT NULL,
		expires_at DATETIME NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("pending_events ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	defer cleanup()
	store.SeedTestProjectsForTest(t)

	ok := StoreNotification(NotificationRecord{
		EventID: "app-evt-1", Kind: NotificationKindApp, EventType: "deploy_ok",
		Title: "部署完成", Body: "v1.2.3 已上线",
	})
	require.True(t, ok)

	var eventType, payload string
	err := db.QueryRow(`SELECT event_type, payload FROM pending_events WHERE event_type = ?`,
		AppNotificationEventType).Scan(&eventType, &payload)
	require.NoError(t, err, "app notification must be persisted for replay")
	assert.Equal(t, AppNotificationEventType, eventType)
	assert.Contains(t, payload, "部署完成")

	// The in-app card marks a reminder that belongs to another project, so the
	// event must carry the resolved path — the app only knows its project id.
	paths := store.SeedTestProjectPathsForTest()
	require.NotEmpty(t, paths)
	projectID, err := store.ProjectIDForPath(paths[0])
	require.NoError(t, err)
	require.True(t, StoreNotification(NotificationRecord{
		EventID: "app-evt-2", Kind: NotificationKindApp, EventType: "export_done",
		Title: "导出完成", ProjectID: projectID,
	}))
	var projectPayload string
	require.NoError(t, db.QueryRow(
		`SELECT payload FROM pending_events WHERE event_type = ? ORDER BY id DESC LIMIT 1`,
		AppNotificationEventType,
	).Scan(&projectPayload))
	assert.Contains(t, projectPayload, `"projectPath"`)

	// 事件名与广播用的常量必须一致，否则前端收不到（它按 msg.event 分发）。
	assert.Equal(t, "app_notification", AppNotificationEventType)
}

func TestStoreNotification_NonAppKindsAreNotBroadcast(t *testing.T) {
	// 其它 kind 各有自己的弹窗路径，如果它们也走 broadcastAppNotification，
	// 用户会收到两遍。这里用"没有 pending_events 行"来证明它没走那条路。
	db, teardown := setupNotificationsDB(t)
	defer teardown()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pending_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id TEXT NOT NULL UNIQUE,
		event_type TEXT NOT NULL,
		payload TEXT NOT NULL,
		expires_at DATETIME NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("pending_events ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	defer cleanup()
	store.SeedTestProjectsForTest(t)

	StoreNotification(NotificationRecord{
		EventID: "task-evt", Kind: NotificationKindTask, EventType: "failed", Title: "t",
	})
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM pending_events WHERE event_type = ?`,
		AppNotificationEventType).Scan(&n))
	assert.Zero(t, n)
}

func TestStoreNotification_RefusesMissingIdentity(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	// No event_id, no kind: unusable rows are refused, not stored.
	StoreNotification(NotificationRecord{Kind: NotificationKindSession, Title: "no id"})
	StoreNotification(NotificationRecord{EventID: "e", Title: "no kind"})

	rows, err := ListNotifications(NotificationFilter{})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestStoreNotification_RecordsRegardlessOfPushGates(t *testing.T) {
	// The writer must NOT consult push_mode or WS subscriptions. Both gates are
	// correct for a push and wrong for a log; this test pins the writer itself,
	// independent of the emit sites (which the write-path tests cover).
	cleanup := notificationsTestDB(t)
	defer cleanup()

	StoreNotification(NotificationRecord{
		EventID: "evt-log", Kind: NotificationKindForge, EventType: "merged",
		Title: "repo · PR #1",
	})
	rows, err := ListNotifications(NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, NotificationKindForge, rows[0].Kind)
}

func TestListNotifications_Filters(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	p1 := store.ProjectIDForTest(t, "/proj1")
	p2 := store.ProjectIDForTest(t, "/proj2")
	old := notificationTimestamp(time.Now().AddDate(0, 0, -10))

	insert := func(eventID, kind string, projectID int64, createdAt string) {
		_, err := store.WriteExec(
			`INSERT INTO notifications (event_id, kind, event_type, title, body, project_id, created_at)
			 VALUES (?, ?, 'x', 't', '', ?, ?)`,
			eventID, kind, projectID, createdAt,
		)
		require.NoError(t, err)
	}
	now := notificationTimestamp(time.Now())
	insert("a", NotificationKindSession, p1, now)
	insert("b", NotificationKindTask, p1, now)
	insert("c", NotificationKindForge, p2, now)
	insert("d", NotificationKindSession, p1, old)

	t.Run("by project", func(t *testing.T) {
		rows, err := ListNotifications(NotificationFilter{ProjectID: p1})
		require.NoError(t, err)
		assert.Len(t, rows, 3)
	})
	t.Run("by kind", func(t *testing.T) {
		rows, err := ListNotifications(NotificationFilter{Kind: NotificationKindSession})
		require.NoError(t, err)
		assert.Len(t, rows, 2)
	})
	t.Run("by project and kind", func(t *testing.T) {
		rows, err := ListNotifications(NotificationFilter{ProjectID: p1, Kind: NotificationKindTask})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "b", eventIDOf(t, rows[0].ID))
	})
	t.Run("by since excludes old", func(t *testing.T) {
		since := notificationTimestamp(time.Now().AddDate(0, 0, -1))
		rows, err := ListNotifications(NotificationFilter{Since: since})
		require.NoError(t, err)
		assert.Len(t, rows, 3, "the 10-day-old row must be excluded")
	})
	t.Run("count matches filter", func(t *testing.T) {
		n, err := CountNotifications(NotificationFilter{ProjectID: p1})
		require.NoError(t, err)
		assert.Equal(t, 3, n)
	})
}

func eventIDOf(t *testing.T, id int64) string {
	t.Helper()
	var eventID string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT event_id FROM notifications WHERE id = ?", id,
	).Scan(&eventID))
	return eventID
}

func TestListNotifications_KeysetPagination(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	// Five rows, ALL in the same millisecond — the case that a second-precision
	// timestamp cannot page through stably.
	ts := notificationTimestamp(time.Now())
	for i := range 5 {
		_, err := store.WriteExec(
			`INSERT INTO notifications (event_id, kind, event_type, title, created_at)
			 VALUES (?, 'session', 'x', ?, ?)`,
			fmt.Sprintf("e%d", i), fmt.Sprintf("t%d", i), ts,
		)
		require.NoError(t, err)
	}

	seen := map[string]bool{}
	var cursorAt string
	var cursorID int64
	for range 5 {
		rows, err := ListNotifications(NotificationFilter{
			Limit: 2, BeforeCreatedAt: cursorAt, BeforeID: cursorID,
		})
		require.NoError(t, err)
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			eventID := eventIDOf(t, r.ID)
			require.False(t, seen[eventID], "row %s returned twice", eventID)
			seen[eventID] = true
		}
		last := rows[len(rows)-1]
		cursorAt, cursorID = last.CreatedAt, last.ID
	}
	assert.Len(t, seen, 5, "paging must return every row exactly once")
}

func TestCleanupNotifications_TTLAndRowCap(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	// One row well past the TTL.
	_, err := store.WriteExec(
		`INSERT INTO notifications (event_id, kind, event_type, title, created_at)
		 VALUES ('old', 'session', 'x', 't', ?)`,
		notificationTimestamp(time.Now().AddDate(0, 0, -(notificationRetentionDays+5))),
	)
	require.NoError(t, err)
	// One fresh row.
	_, err = store.WriteExec(
		`INSERT INTO notifications (event_id, kind, event_type, title, created_at)
		 VALUES ('fresh', 'session', 'x', 't', ?)`,
		notificationTimestamp(time.Now()),
	)
	require.NoError(t, err)

	CleanupNotifications()

	rows, err := ListNotifications(NotificationFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "fresh", eventIDOf(t, rows[0].ID), "expired row must be dropped")
}

func TestCleanupNotifications_RowCap(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	// Insert more rows than the cap allows, all fresh, with increasing ids.
	base := time.Now().Add(-time.Hour)
	for i := range notificationMaxRows + 10 {
		_, err := store.WriteExec(
			`INSERT INTO notifications (event_id, kind, event_type, title, created_at)
			 VALUES (?, 'session', 'x', 't', ?)`,
			fmt.Sprintf("e%d", i),
			notificationTimestamp(base.Add(time.Duration(i)*time.Millisecond)),
		)
		require.NoError(t, err)
	}

	CleanupNotifications()

	n, err := CountNotifications(NotificationFilter{})
	require.NoError(t, err)
	assert.Equal(t, notificationMaxRows, n, "row cap must trim to the limit")

	// The newest rows survive, the oldest are evicted.
	var newestEvent string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT event_id FROM notifications ORDER BY created_at DESC, id DESC LIMIT 1",
	).Scan(&newestEvent))
	assert.Equal(t, fmt.Sprintf("e%d", notificationMaxRows+9), newestEvent)
}

func TestClearNotifications(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	StoreNotification(NotificationRecord{EventID: "x", Kind: NotificationKindSession, Title: "t"})
	StoreNotification(NotificationRecord{EventID: "y", Kind: NotificationKindSession, Title: "t"})

	n, err := ClearNotifications()
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	rows, err := ListNotifications(NotificationFilter{})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestMarkMissingSources(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	// One session exists, one was hard-deleted.
	_, err := store.WriteExec("INSERT INTO chat_sessions (id, archived) VALUES ('s-live', 0)")
	require.NoError(t, err)
	// An archived session still exists — it must NOT be reported missing.
	_, err = store.WriteExec("INSERT INTO chat_sessions (id, archived) VALUES ('s-archived', 1)")
	require.NoError(t, err)
	// A task exists; another does not.
	_, err = store.WriteExec("INSERT INTO scheduled_tasks (id, name) VALUES (3, 'live')")
	require.NoError(t, err)

	rows := []Notification{
		{ID: 1, Kind: NotificationKindSession, SubjectID: "s-live"},
		{ID: 2, Kind: NotificationKindSession, SubjectID: "s-archived"},
		{ID: 3, Kind: NotificationKindSession, SubjectID: "s-gone"},
		{ID: 4, Kind: NotificationKindTask, SubjectID: "3"},
		{ID: 5, Kind: NotificationKindTask, SubjectID: "99"},
		{ID: 6, Kind: NotificationKindForge, SubjectID: "issue/1"},
	}
	MarkMissingSources(rows)

	assert.False(t, rows[0].SourceMissing, "existing session")
	assert.False(t, rows[1].SourceMissing, "archived session still exists")
	assert.True(t, rows[2].SourceMissing, "hard-deleted session")
	assert.False(t, rows[3].SourceMissing, "existing task")
	assert.True(t, rows[4].SourceMissing, "deleted task")
	assert.False(t, rows[5].SourceMissing, "forge items are never probed")
}

// TestMarkMissingSources_ProbesTheKindsOwnTable pins that the probe follows the
// kind's registry entry, not "whichever id happens to be set". Both rows carry
// the same subject id; only the task table has it.
//
// This replaces two older guards (a task whose scheduled session had been
// purged, and a session with a stray task id): the per-kind columns that made
// those mixes possible are gone, and subject_id is a single value, so the
// hazard is now structural. What still needs guarding is the table choice.
func TestMarkMissingSources_ProbesTheKindsOwnTable(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	_, err := store.WriteExec("INSERT INTO scheduled_tasks (id, name) VALUES (7, 'live task')")
	require.NoError(t, err)

	rows := []Notification{
		{ID: 1, Kind: NotificationKindTask, SubjectID: "7"},
		{ID: 2, Kind: NotificationKindSession, SubjectID: "7"},
	}
	MarkMissingSources(rows)

	assert.False(t, rows[0].SourceMissing, "task 7 exists in scheduled_tasks")
	assert.True(t, rows[1].SourceMissing, "session 7 does not exist in chat_sessions")
}

func TestMarkMissingSources_ProbeFailureFailsOpen(t *testing.T) {
	// With no read DB installed, the probe cannot run. It must treat ids as
	// present so a transient DB problem does not mark the entire list deleted.
	db, teardown := setupNotificationsDB(t)
	defer teardown()
	// Deliberately do NOT install the handle: ReadDBReady() is false.
	_ = db

	rows := []Notification{{ID: 1, Kind: NotificationKindSession, SubjectID: "s1"}}
	MarkMissingSources(rows)
	assert.False(t, rows[0].SourceMissing)
}

func TestNotificationTimeRangeSince(t *testing.T) {
	now := time.Date(2026, 10, 15, 14, 30, 0, 0, time.UTC)

	today := NotificationRangeSince("today", now)
	assert.Equal(t, "2026-10-15T00:00:00.000Z", today)

	week := NotificationRangeSince("7d", now)
	assert.Equal(t, "2026-10-08T14:30:00.000Z", week)

	month := NotificationRangeSince("30d", now)
	assert.Equal(t, "2026-09-15T14:30:00.000Z", month)

	// Unknown / empty tokens mean "no lower bound" (show more, never hide).
	assert.Equal(t, "", NotificationRangeSince("", now))
	assert.Equal(t, "", NotificationRangeSince("bogus", now))
}

func TestNotificationTimestamp_FixedWidthSubSecond(t *testing.T) {
	// Two times 1ms apart must format to lexicographically ordered strings,
	// which is what makes keyset pagination stable within a second.
	a := notificationTimestamp(time.Date(2026, 10, 15, 1, 2, 3, 100*int(time.Millisecond), time.UTC))
	b := notificationTimestamp(time.Date(2026, 10, 15, 1, 2, 3, 200*int(time.Millisecond), time.UTC))
	assert.Less(t, a, b)
	assert.Len(t, a, len("2006-01-02T15:04:05.000Z"))
}

// A probe that cannot run (here: the mail table is not part of the fixture)
// must treat every id as present — marking a whole page deleted would disable
// its navigation for a transient DB problem.
func TestMarkMissingSources_MailProbeFailureFailsOpen(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	rows := []Notification{{ID: 1, Kind: NotificationKindMail, SubjectID: "42"}}
	MarkMissingSources(rows)
	assert.False(t, rows[0].SourceMissing)
}

func TestExistingIDs_ProbeFailureFailsOpen(t *testing.T) {
	cleanup := notificationsTestDB(t)
	defer cleanup()

	present := existingIDs("no_such_table", "id", []string{"a", "b"})
	assert.Equal(t, map[string]bool{"a": true, "b": true}, present)
}
