package feishu

import (
	"context"
	"fmt"
	"unicode/utf8"

	"clawbench/internal/push/common"
)

// feishuPreviewMaxRunes is the maximum number of runes for the response
// preview in Feishu post messages. Feishu post supports ~40000 bytes;
// 4000 runes (~12000 bytes for CJK) leaves room for the message template.
const feishuPreviewMaxRunes = 4000

// truncateForFeishu truncates text to feishuPreviewMaxRunes with
// ellipsis if needed.
func truncateForFeishu(text string) string {
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) <= feishuPreviewMaxRunes {
		return text
	}
	return string([]rune(text)[:feishuPreviewMaxRunes]) + "…"
}

// PushSessionEvent sends a Feishu push notification for a session event.
// Only processes completed/cancelled/permission_pending statuses.
// Returns true if the notification was sent to at least one subscriber.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	var title string

	switch status {
	case "completed", "cancelled":
		if status == "completed" {
			title = common.T("PushSessionCompleted")
		} else {
			title = common.T("PushSessionCancelled")
		}
		preview := truncateForFeishu(responsePreview)
		return sendToAllSubscribers(title, func(userID string) string {
			return fmt.Sprintf("%s\n\n%s\n\n%s\n\n---\n%s",
				common.LabelValue(common.T("PushLabelSession"), sessionTitle),
				common.LabelValue(common.T("PushLabelProject"), projectPath),
				preview,
				common.ReplyHint(userID, sessionID, "PushReplyHintSend"))
		})
	case "permission_pending":
		title = common.T("PushActionRequired")
		detail := common.PermissionDetailMarkdown(toolName, toolInput)
		return sendToAllSubscribers(title, func(userID string) string {
			return fmt.Sprintf("%s\n\n%s\n\n%s\n\n---\n%s",
				common.LabelValue(common.T("PushLabelSession"), sessionTitle),
				common.LabelValue(common.T("PushLabelProject"), projectPath),
				detail,
				common.ReplyHint(userID, sessionID, "PushReplyHintQueue"))
		})
	default:
		return false
	}
}

// PushTaskEvent sends a Feishu push notification for a task event.
func PushTaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	var title, content string

	switch status {
	case "running":
		title = common.T("PushTaskStarted")
		content = fmt.Sprintf("%s\n\n%s",
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath))
	case "completed":
		title = common.T("PushTaskCompleted")
		content = fmt.Sprintf("%s\n\n%s\n\n%s",
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForFeishu(responsePreview))
	case "failed":
		title = common.T("PushTaskFailed")
		content = fmt.Sprintf("%s\n\n%s\n\n%s",
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForFeishu(responsePreview))
	case "cancelled":
		title = common.T("PushTaskCancelled")
		content = fmt.Sprintf("%s\n\n%s\n\n%s",
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForFeishu(responsePreview))
	default:
		return false
	}

	return sendToAllSubscribers(title, func(string) string { return content })
}

// sendToAllSubscribers sends a notification to all subscribed users directly.
// Suppresses push when a WebSocket client is connected (user is viewing the UI).
// Returns true if at least one subscriber received the notification.
func sendToAllSubscribers(title string, render func(userID string) string) bool {
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	// Suppression, the subscriber list and the per-recipient loop live in
	// common.FanOut so all three channels behave identically.
	return common.FanOut(context.Background(), common.FanOutArgs{
		Channel:     channelName,
		Mode:        channelName,
		Title:       title,
		Clients:     clientChecker,
		Subscribers: db,
		Send: func(ctx context.Context, sub common.SubscriberInfo) error {
			// Rendered per recipient: "reply N" names the row THAT user holds.
			return mgr.SendPostMessage(ctx, sub.UserID, title, render(sub.UserID))
		},
	})
}

// PushMessage sends a Feishu notification whose wording the caller rendered.
//
// Feishu's interactive card carries the title in its own header, so the body
// must not repeat it. An empty body is allowed (the title alone is the
// message); the shared fan-out refuses empty content, so it is filled in here.
func PushMessage(title, body string) bool {
	if !IsStarted() || db == nil {
		return false
	}
	if title == "" {
		return false
	}
	content := body
	if content == "" {
		content = title
	}
	return sendToAllSubscribers(title, func(string) string { return content })
}
