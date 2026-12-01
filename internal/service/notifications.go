package service

import (
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/push/dingtalk"
	"clawbench/internal/push/feishu"
	"clawbench/internal/push/wechat"
	"clawbench/internal/store"

	"clawbench/internal/ws"
)

// NotificationsDDL creates the notification-center log.
//
// This table is the notification center's ONLY source of truth: the list, the
// filters and the pagination all read from it and nothing else. It is an
// append-only log of "what happened" — deliberately WITHOUT a read/unread
// column. A notification is not an inbox item: it has either already been
// surfaced (the in-app completion card, a native/IM push) or the user is
// reading the log right now, so a second "read" flag would only create a second
// state to keep in sync with the three subject models (chat_sessions.last_read_at,
// task_executions.read_at, forge_events.read_at). See
// docs/plans/2026-10-15-notification-center-design.md.
//
// created_at is TEXT at sub-second precision, not the DATETIME the other tables
// use. A single forge poll drains a whole batch of events, so several rows can
// land in the same second; a second-precision timestamp cannot order them
// stably and keyset pagination would then repeat or skip rows. The value is
// written by the Go layer (notificationTimestamp) so the format is fixed-width
// and lexicographic ordering equals chronological ordering.
//
// No foreign keys to chat_sessions / scheduled_tasks: a notification
// legitimately outlives its source (that is the whole point of keeping it), and
// the list probes for the source's existence at render time instead.
//
// subject_id is the ONE identity column for every kind: a session id, a task
// id, a live_notes share token, a forge item key, or a mail message id (as
// decimal text). The per-kind columns this replaced (session_id / task_id /
// forge_item_key / meeting_token / mail_message_id) are migrated into it and
// dropped, so a new kind needs no schema change. See notification_subjects.go.
const NotificationsDDL = `
CREATE TABLE IF NOT EXISTS notifications (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	event_id       TEXT NOT NULL UNIQUE,
	kind           TEXT NOT NULL,
	event_type     TEXT NOT NULL,
	title          TEXT NOT NULL,
	body           TEXT NOT NULL DEFAULT '',
	project_id     INTEGER NOT NULL DEFAULT 0,
	subject_id     TEXT NOT NULL DEFAULT '',
	execution_id   TEXT NOT NULL DEFAULT '',
	agent_id       TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notifications_event ON notifications(event_id);
CREATE INDEX IF NOT EXISTS idx_notifications_created ON notifications(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_filter ON notifications(project_id, kind, created_at);
`

// Notification kinds. Kept as constants so the writer and the API filter agree.
const (
	NotificationKindSession = "session"
	NotificationKindTask    = "task"
	NotificationKindForge   = "forge"
	// NotificationKindUsage is a usage-meter threshold crossing. Unlike the
	// other three it has no subject row to navigate to: clicking it opens the
	// meter itself (wide screen) or the settings page (narrow screen).
	NotificationKindUsage = "usage"
	// NotificationKindMeeting is one thing that happened in a running meeting:
	// a remote-control request, a viewer joining, a member starting to share a
	// screen, or the post-meeting minutes finishing. It has no session: the
	// meeting is identified by its share token (live_notes.token), which is
	// what the click opens.
	NotificationKindMeeting = "meeting"
	// NotificationKindMail is newly arrived inbox mail. Its subject is the
	// cached mail_messages row, so the click opens that message in the mail
	// panel. Unlike forge/meeting it carries no project: a mailbox belongs to
	// the person, not to a repository.
	NotificationKindMail = "mail"
	// NotificationKindApp is one entry written by a hosted app on behalf of the
	// user (see internal/apphost). It has no local subject row: the app owns
	// its own domain, and the notification is only a log line the user asked
	// the app to leave. Declared like forge/usage so it is never probed.
	NotificationKindApp = "app"
)

// AppNotificationEventType 是应用写通知时的 WS 事件名。
//
// 同时也是 pending_events 里的 event_type：应用通知的"弹一次"要靠客户端
// 连上时收到这条事件。两个字面量必须一致，所以只留这一处。
const AppNotificationEventType = "app_notification"

// notificationRetentionDays / notificationMaxRows are the two retention caps.
// Both apply: rows older than the window are dropped, and the total is capped
// at the row limit (oldest first). The cap is a backstop against a high-frequency
// forge feed filling the disk between TTL sweeps.
const (
	notificationRetentionDays = 30
	notificationMaxRows       = 500
)

// notificationStatusRunning is the in-progress status string. Declared here
// because only this file's recorders consult it (they skip "running" for
// sessions but record it for tasks).
const notificationStatusRunning = "running"

// notificationTimestamp renders the fixed-width, sub-second UTC timestamp used
// by notifications.created_at. Always exactly 3 fractional digits so string
// comparison is chronological and keyset pagination is stable.
func notificationTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// Notification is one row of the notification log, shaped for the API.
type Notification struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	EventType string `json:"eventType"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ProjectID int64  `json:"projectId"`
	// SubjectID is the identity of what this row points at, interpreted by
	// Kind: a session id, a task id, a live_notes share token, a forge item
	// key, or a mail message id (decimal). Empty for kinds with no local
	// subject (usage). The registry knows which table/key it lives in.
	SubjectID   string `json:"subjectId,omitempty"`
	ExecutionID string `json:"executionId,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
	ProjectPath string `json:"projectPath"`
	CreatedAt   string `json:"createdAt"`
	// SourceMissing is set by the API layer when the subject this notification
	// points at no longer exists. Forge items are never marked (they live
	// upstream, with no local delete semantics).
	SourceMissing bool `json:"sourceMissing,omitempty"`
}

// NotificationRecord is a row to append to the log.
type NotificationRecord struct {
	EventID     string
	Kind        string
	EventType   string
	Title       string
	Body        string
	ProjectID   int64
	SubjectID   string
	ExecutionID string
	AgentID     string
}

// StoreNotification appends one notification to the log.
//
// INSERT OR IGNORE on the UNIQUE event_id makes this idempotent: the same
// underlying event re-emitted (retry, duplicate hook) cannot double-log.
//
// Deliberately NOT gated by anything. In particular it must not reuse
// pending_events' gates — StoreNotifiableEvent skips when push_mode is
// "disabled" and when every connected client already subscribes to the session.
// Both are correct for a PUSH (don't notify) and wrong for a LOG (still record):
// a user who disabled push still wants to browse what happened, and nobody
// watching a session does not mean the event should vanish from the history.
// 返回值表示这次是否**真的新增了一条**。重复的 event_id 返回 false——调用方
// 据此区分"记下了"与"早就有了"，而不是一律回报成功。
func StoreNotification(rec NotificationRecord) bool {
	if !store.DBReady() {
		return false
	}
	if rec.EventID == "" || rec.Kind == "" {
		// Both are structural: event_id is the dedup identity and kind drives
		// every filter. A row without them is unusable, so refuse loudly rather
		// than log something the API can never show correctly.
		slog.Warn("notifications: refusing to store record without event_id/kind",
			slog.String("kind", rec.Kind), slog.String("event_id", rec.EventID))
		return false
	}
	// A kind nobody registered is either a typo or a writer that skipped the
	// registry entry. Store it anyway (the log must not lose a fact), but say
	// so where the mistake is made: the client can only render such a row as
	// "other", so without this warning the defect would surface as a vague UI
	// oddity instead of a log line naming the kind.
	if _, known := notificationSubjectFor(rec.Kind); !known {
		slog.Warn("notifications: unregistered kind; client will show it as 'other'",
			slog.String("kind", rec.Kind), slog.String("event_id", rec.EventID))
	}
	res, err := store.WriteExec(
		`INSERT OR IGNORE INTO notifications
			(event_id, kind, event_type, title, body, project_id, subject_id, execution_id, agent_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.EventID, rec.Kind, rec.EventType, rec.Title, rec.Body,
		rec.ProjectID, rec.SubjectID, rec.ExecutionID, rec.AgentID,
		notificationTimestamp(time.Now()),
	)
	if err != nil {
		slog.Warn("notifications: store failed", "error", err, "kind", rec.Kind)
		return false
	}
	// 只有真的插进去了才广播：INSERT OR IGNORE 命中已有 event_id 时影响行数是 0，
	// 那说明这是一次重复投递，再弹一次就成了用户会抱怨的"同一个东西弹两遍"。
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	broadcastAppNotification(rec)
	return true
}

// broadcastAppNotification 把一条应用写的通知推给已连接的客户端。
//
// 只在**应用写的**这一路广播：其它 kind（会话完成、任务、邮件）各有自己的弹窗
// 路径，再广播一次会让它们弹两遍。应用写的通知没有"会话运行态"可跟，如果不推，
// 用户就只能在下次打开通知中心时才知道——那样它就不算一条通知了。
//
// **先落 pending_events 再广播**：写入这一刻很可能一个客户端都没连着（服务刚
// 起、用户关掉了页面），而 BroadcastEvent 只投给此刻存在的订阅槽，没人接就
// 直接丢了，事后也无从补发。与其它四类可通知事件保持一致，走
// StoreNotifiableEvent 也就是同一个重建入口。
//
// 与其它通知一样再走一遍 IM 渠道（钉钉/飞书/微信）：页面开着时那条路会被
// "有客户端连着就抑制"挡掉，于是只有界面上的卡片；页面关掉时它才会真正发出去。
// 少了这一步，应用通知就成了唯一一种"界面关着就彻底收不到"的通知。
func broadcastAppNotification(rec NotificationRecord) {
	if rec.Kind != NotificationKindApp {
		return
	}
	data := map[string]any{
		"eventId":   rec.EventID,
		"title":     rec.Title,
		"body":      rec.Body,
		"eventType": rec.EventType,
		"projectId": rec.ProjectID,
	}
	// 跨项目的卡片要显示"这不是本项目"，所以带上路径；取不到就留空，
	// 客户端按本项目处理。项目 id 0 是全局哨兵，不去查。
	if rec.ProjectID > 0 {
		if path, ok, err := store.ProjectPathForID(rec.ProjectID); err == nil && ok {
			data["projectPath"] = path
		}
	}
	msg := ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    ws.GenerateEventID(),
		Event: AppNotificationEventType,
		Data:  data,
	}
	StoreNotifiableEvent(msg)
	if mgr := ws.GetManager(); mgr != nil {
		mgr.BroadcastEvent(msg)
	}
	pushAppNotificationToIM(msg.ID, rec.Title, rec.Body)
}

// pushAppNotificationToIM forwards an app-written notification to the
// configured IM channel.
//
// Same shape as pushMailToIM: the backends own only the transport, and a
// successful push deletes the pending event so an Android reconnect does not
// raise the same reminder a second time. The IM fan-out itself suppresses the
// send while a WS client is connected — that is exactly the "page open ⇒ card,
// page closed ⇒ IM" split, so it must not be re-implemented here.
func pushAppNotificationToIM(eventID, title, body string) {
	if dingtalk.IsStarted() && dingtalk.PushAppNotification(title, body) {
		_ = DeletePendingEvent(eventID)
		return
	}
	if feishu.IsStarted() && feishu.PushAppNotification(title, body) {
		_ = DeletePendingEvent(eventID)
		return
	}
	if wechat.IsStarted() && wechat.PushAppNotification(title, body) {
		_ = DeletePendingEvent(eventID)
	}
}

// NotificationFilter narrows ListNotifications. Zero values mean "no filter".
type NotificationFilter struct {
	// ProjectID > 0 restricts to one project.
	ProjectID int64
	// Kind is one of the NotificationKind* constants, or "" for all.
	Kind string
	// Since is an inclusive lower bound on created_at (same format as stored),
	// or "" for no lower bound. The API derives it from the time-range filter.
	Since string
	// BeforeCreatedAt/BeforeID are the keyset cursor: return rows strictly older
	// than this (created_at, id) pair. Both empty means "from the newest".
	BeforeCreatedAt string
	BeforeID        int64
	// Limit caps the page. <= 0 falls back to a sane default.
	Limit int
}

const (
	defaultNotificationPageLimit = 50
	maxNotificationPageLimit     = 200
)

// ListNotifications returns a page of the log, newest first.
//
// Keyset pagination on (created_at DESC, id DESC) rather than OFFSET: rows are
// appended continuously, so an OFFSET page would shift under the reader and
// repeat or skip entries.
func ListNotifications(f NotificationFilter) ([]Notification, error) {
	if !store.DBReady() || !store.ReadDBReady() {
		return nil, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultNotificationPageLimit
	}
	if limit > maxNotificationPageLimit {
		limit = maxNotificationPageLimit
	}

	query := `SELECT n.id, n.kind, n.event_type, n.title, n.body, n.project_id,
			COALESCE(p.path, ''), n.subject_id, n.execution_id, n.agent_id, n.created_at
		FROM notifications n
		LEFT JOIN projects p ON p.id = n.project_id
		WHERE 1 = 1`
	args := []any{}
	if f.ProjectID > 0 {
		query += " AND n.project_id = ?"
		args = append(args, f.ProjectID)
	}
	if f.Kind != "" {
		query += " AND n.kind = ?"
		args = append(args, f.Kind)
	}
	if f.Since != "" {
		query += " AND n.created_at >= ?"
		args = append(args, f.Since)
	}
	if f.BeforeCreatedAt != "" {
		// Strictly older, with id as the tiebreaker inside the same timestamp.
		query += " AND (n.created_at < ? OR (n.created_at = ? AND n.id < ?))"
		args = append(args, f.BeforeCreatedAt, f.BeforeCreatedAt, f.BeforeID)
	}
	query += " ORDER BY n.created_at DESC, n.id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []Notification{}
	for rows.Next() {
		var n Notification
		if err := rows.Scan(
			&n.ID, &n.Kind, &n.EventType, &n.Title, &n.Body, &n.ProjectID,
			&n.ProjectPath, &n.SubjectID, &n.ExecutionID, &n.AgentID, &n.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// CountNotifications returns how many rows match the filter, ignoring paging.
// Used by the panel's "N items" readout so it reflects the filter, not the page.
func CountNotifications(f NotificationFilter) (int, error) {
	if !store.DBReady() || !store.ReadDBReady() {
		return 0, nil
	}
	query := "SELECT COUNT(*) FROM notifications WHERE 1 = 1"
	args := []any{}
	if f.ProjectID > 0 {
		query += " AND project_id = ?"
		args = append(args, f.ProjectID)
	}
	if f.Kind != "" {
		query += " AND kind = ?"
		args = append(args, f.Kind)
	}
	if f.Since != "" {
		query += " AND created_at >= ?"
		args = append(args, f.Since)
	}
	var n int
	if err := store.ReadDB().QueryRow(query, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// ClearNotifications deletes the whole log and reports how many rows went.
func ClearNotifications() (int64, error) {
	if !store.DBReady() {
		return 0, nil
	}
	res, err := store.WriteExec("DELETE FROM notifications")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CleanupNotifications enforces both retention caps: drop rows past the TTL,
// then trim the total to the row cap (oldest first).
//
// Called from the same periodic sweep as CleanupPendingEvents.
func CleanupNotifications() {
	if !store.DBReady() {
		return
	}
	cutoff := notificationTimestamp(time.Now().AddDate(0, 0, -notificationRetentionDays))
	if res, err := store.WriteExec(
		"DELETE FROM notifications WHERE created_at < ?", cutoff,
	); err != nil {
		slog.Warn("notifications: TTL cleanup failed", "error", err)
	} else if n, _ := res.RowsAffected(); n > 0 {
		slog.Debug("notifications: cleaned up expired", "count", n)
	}

	// Row cap. Order by (created_at, id) DESC so "keep the newest" is
	// unambiguous even within one timestamp.
	if res, err := store.WriteExec(
		`DELETE FROM notifications WHERE id NOT IN (
			SELECT id FROM notifications ORDER BY created_at DESC, id DESC LIMIT ?
		)`,
		notificationMaxRows,
	); err != nil {
		slog.Warn("notifications: row cap failed", "error", err)
	} else if n, _ := res.RowsAffected(); n > 0 {
		slog.Warn("notifications: evicted rows to cap", "count", n, "max", notificationMaxRows)
	}
}

// NotificationRangeSince maps the API's time-range token to an inclusive
// created_at lower bound. Unknown or empty tokens mean "no lower bound", which
// is the safe direction (show more, never silently hide).
func NotificationRangeSince(token string, now time.Time) string {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "today":
		y, m, d := now.Date()
		return notificationTimestamp(time.Date(y, m, d, 0, 0, 0, 0, now.Location()))
	case "7d":
		return notificationTimestamp(now.AddDate(0, 0, -7))
	case "30d":
		return notificationTimestamp(now.AddDate(0, 0, -30))
	default:
		return ""
	}
}

// ── Emit-site adapters ──────────────────────────────────────────────────────
//
// These build a NotificationRecord from a ws event at the point it is emitted,
// so the three producers (session / task / forge) share one shaping rule. They
// are called next to StoreNotifiableEvent but are NOT gated like it.

// notificationEventBody picks the body for a session/task notification from
// the event's own preview fields, matching what the completion card shows.
func notificationEventBody(data *ws.SessionUpdateData) string {
	if data == nil {
		return ""
	}
	if data.ResponsePreviewPlain != "" {
		return data.ResponsePreviewPlain
	}
	return data.ResponsePreview
}

// RecordSessionNotification logs a session terminal event (completed /
// cancelled / permission_pending).
//
// eventID is the emit site's own WS event id (the same one stored in
// pending_events), NOT a freshly minted one: that is what makes the UNIQUE
// event_id constraint a real dedup key. Minting a new id here would make
// INSERT OR IGNORE inert and let a re-emitted terminal event log twice.
//
// Only the three notifiable statuses are recorded — "running"/"read"/"rewound"
// are state transitions, not notifications, matching IsNotifiableEvent and the
// system-notification set so the log and the popups cover the same events.
func RecordSessionNotification(eventID, sessionID, status string, data *ws.SessionUpdateData) {
	if sessionID == "" || eventID == "" || !isNotifiableSessionStatus(status) {
		return
	}
	// Guard before any DB access (GetSessionProjectPath / ProjectIDForPath touch
	// the handle). Recording is best-effort: no DB means no history, never a
	// panic on a path that used to be DB-free.
	if !store.DBReady() {
		return
	}

	// A group MEMBER row is an internal connection binding (no title, hidden
	// from the session list). Its ACP connection is keyed by the member id, so
	// the permission_pending callback in cmd/server/main.go reaches this with a
	// MEMBER id — and clicking such a row in the log opened an empty standalone
	// "Claude" chat instead of the group. Log the group timeline, which is what
	// the user actually sees and can navigate to.
	sessionID = ResolveGroupTimelineID(sessionID)

	projectID := int64(0)
	if path := GetSessionProjectPath(sessionID); path != "" {
		if id, err := store.ProjectIDForPath(path); err == nil {
			projectID = id
		}
	}
	title, err := GetSessionTitle(sessionID)
	if err != nil {
		title = ""
	}
	rec := NotificationRecord{
		EventID:   eventID,
		Kind:      NotificationKindSession,
		EventType: status,
		Title:     title,
		Body:      notificationEventBody(data),
		ProjectID: projectID,
		SubjectID: sessionID,
		AgentID:   GetSessionAgentID(sessionID),
	}
	StoreNotification(rec)
}

// isNotifiableSessionStatus mirrors the set that raises a popup / system
// notification: completed, cancelled, permission_pending. Kept as a local
// predicate (rather than reusing IsNotifiableEvent, which also matches
// user_message chat-stream events and reads a different data shape) so the
// notification log's coverage is stated in one place.
func isNotifiableSessionStatus(status string) bool {
	switch status {
	case statusCompleted, statusCancelled, ws.StatusPermissionPending:
		return true
	default:
		return false
	}
}

// RecordTaskNotification logs a task terminal event. "running" is included on
// purpose: the completion card and system notification both cover it, so the
// log must too (the log mirrors the notification set exactly).
//
// eventID is the emit site's own WS event id, so a re-emitted task event is
// deduped by the UNIQUE event_id rather than logged twice.
func RecordTaskNotification(eventID, taskID, status, executionID, sessionID, projectPath, taskName string, data *ws.TaskUpdateData) {
	if taskID == "" || eventID == "" {
		return
	}
	if status != notificationStatusRunning && status != statusCompleted && status != statusFailed && status != statusCancelled {
		return
	}
	// See RecordSessionNotification: guard before any DB access.
	if !store.DBReady() {
		return
	}
	projectID := int64(0)
	if projectPath != "" {
		if id, err := store.ProjectIDForPath(projectPath); err == nil {
			projectID = id
		}
	}
	title := taskName
	if title == "" && data != nil {
		title = data.SessionTitle
	}
	if title == "" {
		title = sessionID
	}
	body := ""
	if data != nil {
		if data.ResponsePreviewPlain != "" {
			body = data.ResponsePreviewPlain
		} else {
			body = data.ResponsePreview
		}
	}
	StoreNotification(NotificationRecord{
		EventID:     eventID,
		Kind:        NotificationKindTask,
		EventType:   status,
		Title:       title,
		Body:        body,
		ProjectID:   projectID,
		SubjectID:   taskID,
		ExecutionID: executionID,
	})
}

// RecordForgeNotification logs one derived forge change.
//
// eventID is the change's stable dedup identity (forge.DedupeKey), so a change
// re-dispatched is deduped rather than logged twice.
//
// projectID comes from the binding that owns the repository (repo.ProjectPath),
// resolved at write time so the list can filter by project without re-deriving
// the binding later. itemKey is the opaque read key (e.g. "issue/12",
// "pipeline/run:99"); it is stored for deep-linking, not for read state (the log
// has none).
func RecordForgeNotification(eventID string, repo ForgeRepoRef, eventType, title, body, itemKey string) {
	// See RecordSessionNotification: guard before any DB access.
	if eventID == "" || !store.DBReady() {
		return
	}
	projectID := int64(0)
	if repo.ProjectPath != "" {
		if id, err := store.ProjectIDForPath(repo.ProjectPath); err == nil {
			projectID = id
		}
	}
	StoreNotification(NotificationRecord{
		EventID:   eventID,
		Kind:      NotificationKindForge,
		EventType: eventType,
		Title:     title,
		Body:      body,
		ProjectID: projectID,
		SubjectID: itemKey,
	})
}

// RecordUsageNotification logs a usage-meter threshold crossing.
//
// Title and body arrive pre-rendered (see renderUsageMeterMessage) because they
// carry numbers, which no client-side enum can produce. projectID stays 0: the
// meter aggregates ALL projects, so attributing the row to one of them would
// make the notification center's project filter lie.
func RecordUsageNotification(eventID, stage, title, body string) {
	if eventID == "" || title == "" {
		return
	}
	if !store.DBReady() {
		return
	}
	StoreNotification(NotificationRecord{
		EventID:   eventID,
		Kind:      NotificationKindUsage,
		EventType: stage,
		Title:     title,
		Body:      body,
	})
}
