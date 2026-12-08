package wechat

import (
	"context"
	"fmt"
	"log/slog"

	"clawbench/internal/push/common"
)

// PushSessionEvent sends a WeChat notification for a session event.
// Only processes completed/cancelled/permission_pending statuses.
// Returns true if the notification was sent to at least one subscriber.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	switch status {
	case "completed", "cancelled":
		head := common.T("PushSessionCompleted")
		if status == "cancelled" {
			head = common.T("PushSessionCancelled")
		}
		preview := truncateForWeChat(responsePreview)
		return sendToAllSubscribers(func(userID string) string {
			return fmt.Sprintf("%s\n%s\n%s\n\n%s\n\n---\n%s",
				head,
				common.LabelValuePlain(common.T("PushLabelSession"), sessionTitle),
				common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
				preview,
				common.ReplyHintPlain(userID, sessionID, "PushReplyHintSend"))
		})
	case "permission_pending":
		detail := common.PermissionDetailText(toolName, toolInput)
		return sendToAllSubscribers(func(userID string) string {
			return fmt.Sprintf("%s\n%s\n%s\n\n%s\n\n---\n%s",
				common.T("PushActionRequired"),
				common.LabelValuePlain(common.T("PushLabelSession"), sessionTitle),
				common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
				detail,
				common.ReplyHintPlain(userID, sessionID, "PushReplyHintQueue"))
		})
	default:
		return false
	}
}

// PushTaskEvent sends a WeChat notification for a task event.
func PushTaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	var body string

	switch status {
	case "running":
		body = fmt.Sprintf("%s\n%s\n%s",
			common.T("PushTaskStarted"),
			common.LabelValuePlain(common.T("PushLabelTask"), taskName),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath))
	case "completed":
		body = fmt.Sprintf("%s\n%s\n%s\n\n%s",
			common.T("PushTaskCompleted"),
			common.LabelValuePlain(common.T("PushLabelTask"), taskName),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			truncateForWeChat(responsePreview))
	case "failed":
		body = fmt.Sprintf("%s\n%s\n%s\n\n%s",
			common.T("PushTaskFailed"),
			common.LabelValuePlain(common.T("PushLabelTask"), taskName),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			truncateForWeChat(responsePreview))
	case "cancelled":
		body = fmt.Sprintf("%s\n%s\n%s\n\n%s",
			common.T("PushTaskCancelled"),
			common.LabelValuePlain(common.T("PushLabelTask"), taskName),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			truncateForWeChat(responsePreview))
	default:
		return false
	}

	// A task notification names no session, so there is no row to reply to.
	return sendToAllSubscribers(func(string) string { return body })
}

// PushMessage sends a WeChat notification whose wording the caller rendered.
//
// WeChat has no card header, so the title is prepended to the plain-text body.
// An empty body is allowed and must not leave the trailing blank line
// joinTitleBody would produce, so it is sent as the title alone.
func PushMessage(title, body string) bool {
	if !IsStarted() || db == nil {
		return false
	}
	if title == "" {
		return false
	}
	if body == "" {
		return sendToAllSubscribers(func(string) string { return stripMarkdownForWeChat(title) })
	}
	return sendToAllSubscribers(func(string) string { return joinTitleBody(title, body) })
}

// joinTitleBody composes a plain-text message from a service-provided title and
// body. WeChat has no card header to carry the title separately.
func joinTitleBody(title, content string) string {
	if title == "" {
		return stripMarkdownForWeChat(content)
	}
	return stripMarkdownForWeChat(title) + "\n\n" + stripMarkdownForWeChat(content)
}

// sendToAllSubscribers sends a notification to every subscribed user.
// Suppresses push when a WebSocket client is connected (the user is viewing the
// UI). Returns true if at least one subscriber received the notification.
func sendToAllSubscribers(render func(userID string) string) bool {
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	// Suppression, the subscriber list and the per-recipient loop live in
	// common.FanOut so all three channels behave identically. WeChat adds one
	// rule no other channel has: a subscriber without a context token cannot be
	// pushed to at all.
	return common.FanOut(context.Background(), common.FanOutArgs{
		Channel:     "wechat",
		Mode:        "wechat",
		Clients:     clientChecker,
		Subscribers: db,
		SkipUser: func(sub common.SubscriberInfo) bool {
			// A subscriber without a context token is unreachable by protocol,
			// not a bug: the platform only mints tokens on inbound messages, so
			// a row from before this user's first message (or one cleared by
			// logout) simply cannot be pushed to.
			if sub.ContextToken == "" {
				slog.Debug("wechat: skipping subscriber", "reason", "no_context_token", "user_id", sub.UserID)
				return true
			}
			return false
		},
		Send: func(ctx context.Context, sub common.SubscriberInfo) error {
			// Rendered per recipient: "reply N" names the row THAT user holds.
			return mgr.SendText(ctx, sub.UserID, render(sub.UserID), sub.ContextToken)
		},
	})
}
